package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/VaalaCat/go-desktop/desktop"
	"github.com/VaalaCat/go-desktop/frame"
	"github.com/VaalaCat/go-desktop/protocol/session"
	"github.com/VaalaCat/mygo/transfer"
	"github.com/VaalaCat/mygo/ui"
	_ "golang.org/x/image/webp"
)

const (
	remoteDesktopLongPress    = 500 * time.Millisecond
	remoteDesktopTapDragDelay = 200 * time.Millisecond
	remoteDesktopPinchDelay   = 50 * time.Millisecond
	remoteDesktopTouchSlop    = 8
	remoteDesktopWheelDIP     = 40
	remoteDesktopTouchpadGain = 1.5
)

type remoteDesktopTouch struct {
	point, start ui.Point
	started      time.Time
	firstMove    time.Time
}

type remoteDesktopGesture string

const (
	remoteDesktopPress              remoteDesktopGesture = "press"
	remoteDesktopTapWaiting         remoteDesktopGesture = "tap-waiting"
	remoteDesktopTapDragPress       remoteDesktopGesture = "tap-drag-press"
	remoteDesktopDrag               remoteDesktopGesture = "drag"
	remoteDesktopScroll             remoteDesktopGesture = "scroll"
	remoteDesktopPinch              remoteDesktopGesture = "pinch"
	remoteDesktopMove               remoteDesktopGesture = "move"
	remoteDesktopTwoFingerPress     remoteDesktopGesture = "two-finger-press"
	remoteDesktopTwoFingerAfterMove remoteDesktopGesture = "two-finger-after-move"
	remoteDesktopTwoFingerTap       remoteDesktopGesture = "two-finger-tap"
	remoteDesktopTwoFingerScroll    remoteDesktopGesture = "two-finger-scroll"
	remoteDesktopTouchConsumed      remoteDesktopGesture = "consumed"
)

// getRemoteScreenRect 返回等比居中后应用本地缩放和平移的画面区域。
func (tab *remoteDesktopTab) getRemoteScreenRect(view ui.Rect) ui.Rect {
	// 1. 使用远端整屏尺寸计算显示比例。
	if tab.screen.Empty() {
		return ui.Rect{}
	}
	w, h := float32(tab.screen.Dx()), float32(tab.screen.Dy())
	scale := min(view.W/w, view.H/h) * max(tab.zoom, 1)
	w, h = w*scale, h*scale
	pan := clampRemoteDesktopPan(view.W, view.H, w, h, tab.pan)
	return ui.Rect{X: view.X + (view.W-w)/2 + pan.X, Y: view.Y + (view.H-h)/2 + pan.Y, W: w, H: h}
}

// getRemotePoint 将画面坐标换为远端像素；拖拽出界时落在屏幕边缘。
func (tab *remoteDesktopTab) getRemotePoint(x, y float32) (int, int, bool) {
	return tab.getRemotePixel(x, y, tab.mouse.Buttons != 0)
}

// getRemotePixel 将面板坐标映射到远端像素。
func (tab *remoteDesktopTab) getRemotePixel(x, y float32, clamp bool) (int, int, bool) {
	// 1. 把面板局部坐标映射到画面；没有按下按钮时忽略黑边。
	r := tab.getRemoteScreenRect(ui.Rect{W: tab.viewSize.Width, H: tab.viewSize.Height})
	if r.W <= 0 || r.H <= 0 || !clamp && (x < r.X || x >= r.X+r.W || y < r.Y || y >= r.Y+r.H) {
		return 0, 0, false
	}
	w, h := tab.screen.Dx(), tab.screen.Dy()
	return min(w-1, max(0, int((x-r.X)/r.W*float32(w)))), min(h-1, max(0, int((y-r.Y)/r.H*float32(h)))), true
}

// sendInput 排入一条远端输入，并记下按住的鼠标按钮和位置。
func (tab *remoteDesktopTab) sendInput(input remoteDesktopInput) {
	// 1. 只读和未接入的标签不发出操作。
	if tab.sendQueue == nil || tab.readOnly.Peek() || tab.awaitingVisualResume {
		return
	}
	if tab.gesture == remoteDesktopTapWaiting && (input.Kind == "key" || input.Kind == "text" || input.Kind == "paste") {
		tab.releaseRemoteTouchButton()
	}
	if input.Kind == "mouse" || input.Kind == "move" {
		if input.FrameSize == (image.Point{}) {
			input.FrameSize = tab.screen.Size()
		}
		input.mouseRelease = tab.mouse.Buttons &^ input.Buttons
		tab.mouse = input
	}
	switch input.Kind {
	case "switchDisplay", "displayMode", "resize", "customResize":
		tab.cancelNativeTouches()
		tab.remotePictureSize = image.Point{}
	}
	tab.sendQueue.enqueue(input)
}

// remoteDesktopInput 携带本机手势或一个面板操作。
type remoteDesktopInput struct {
	Kind, Key, Text, DisplayID, ModeID  string
	Usage                               desktop.KeyUsage
	PasteImage                          *remoteDesktopPasteImage
	PasteControl                        bool
	PasteReadError                      bool
	mouseRelease                        uint8
	X, Y, WheelX, WheelY, Width, Height int
	Buttons                             uint8
	Down                                bool
	FrameSize                           image.Point
	OutputSize                          remoteDesktopOutputSize
	PictureLatency                      time.Duration
	Scroll                              desktop.Event
	VisualPaused                        bool
	VisualPauseRequest                  uint64
	ColorDepth                          frame.ColorDepth
	TouchID                             uint64
	TouchPhase                          desktop.ContactPhase
	touchMoves                          *remoteDesktopTouchMoves
	touchGeometry                       session.DigitizerInfo
}

type remoteDesktopTouchMoves struct{ inputs []remoteDesktopInput }

type remoteDesktopContact struct {
	id      uint64
	contact desktop.TouchContact
}

// remoteDesktopInputQueue 按窗口线程的提交顺序交付键鼠、触摸和剪贴板操作。
type remoteDesktopInputQueue struct {
	mu                 sync.Mutex
	inputs             []remoteDesktopInput
	closed             bool
	wake               chan struct{}
	done               chan struct{}
	imageOnlyClipboard bool
	confirmedClipboard *desktop.ClipboardContent
	runningPaste       *remoteDesktopPaste
	// 坐标查询读取最近绘制的帧，发送任务独占已经发出的触点。
	digitizer         session.DigitizerInfo
	digitizerWake     chan struct{}
	digitizerEpoch    uint64
	displayedSequence uint64
	geometryChanging  bool
	contactGeometry   desktop.InputGeometry
	contacts          []remoteDesktopContact
	nextContactID     uint32
}

// enqueue 排队并唤醒发送方，只合并相邻且按钮未变化的移动。
func (q *remoteDesktopInputQueue) enqueue(input remoteDesktopInput) {
	// 1. 不越过点击、滚轮或其他操作。
	q.mu.Lock()
	if input.Kind == "cancelTouches" && q.digitizer.Capabilities.MaxTouches == 0 {
		q.inputs = slices.DeleteFunc(q.inputs, func(input remoteDesktopInput) bool { return input.Kind == "touch" || input.Kind == "touchMoves" })
	}
	if input.Kind == "touch" && input.TouchPhase == desktop.ContactMove {
		if n := len(q.inputs); n > 0 && q.inputs[n-1].Kind == "touchMoves" {
			moves := &q.inputs[n-1].touchMoves.inputs
			if i := slices.IndexFunc(*moves, func(move remoteDesktopInput) bool { return move.TouchID == input.TouchID }); i >= 0 {
				(*moves)[i] = input
			} else {
				*moves = append(*moves, input)
			}
			q.mu.Unlock()
			q.signal()
			return
		}
		input = remoteDesktopInput{Kind: "touchMoves", touchMoves: &remoteDesktopTouchMoves{inputs: []remoteDesktopInput{input}}}
	}
	if n := len(q.inputs); n > 0 && input.Kind == "move" && q.inputs[n-1].Kind == "move" && q.inputs[n-1].Buttons == input.Buttons && q.inputs[n-1].FrameSize == input.FrameSize {
		q.inputs[n-1] = input
	} else {
		q.inputs = append(q.inputs, input)
	}
	q.mu.Unlock()
	q.signal()
}

// presentTouchFrame 登记已绘制的画面，供首次查询和坐标失效后使用。
func (q *remoteDesktopInputQueue) presentTouchFrame(sequence uint64) {
	q.mu.Lock()
	q.displayedSequence = sequence
	q.mu.Unlock()
	q.wakeDigitizer()
}

func (q *remoteDesktopInputQueue) invalidateTouchGeometryLocked() {
	q.digitizer = session.DigitizerInfo{}
	q.digitizerEpoch++
	q.inputs = slices.DeleteFunc(q.inputs, func(input remoteDesktopInput) bool {
		return input.Kind == "touch" || input.Kind == "touchMoves"
	})
}

// wakeDigitizer 合并画面和坐标失效通知。
func (q *remoteDesktopInputQueue) wakeDigitizer() {
	select {
	case q.digitizerWake <- struct{}{}:
	default:
	}
}

// runDigitizer 在独立任务中缓存已绘制画面的触摸坐标。
func (q *remoteDesktopInputQueue) runDigitizer(ctx context.Context, peer *session.Client) {
	var attemptedSequence, attemptedEpoch uint64
	for {
		select {
		case <-ctx.Done():
			return
		case <-q.digitizerWake:
		}
		q.mu.Lock()
		sequence, epoch := q.displayedSequence, q.digitizerEpoch
		fetch := !q.geometryChanging && q.digitizer.Capabilities.MaxTouches == 0 && sequence != 0 && (sequence != attemptedSequence || epoch != attemptedEpoch)
		q.mu.Unlock()
		if !fetch {
			continue
		}
		attemptedSequence, attemptedEpoch = sequence, epoch
		info, err := peer.Digitizer(ctx, sequence)
		q.mu.Lock()
		if err == nil && epoch == q.digitizerEpoch {
			q.digitizer = info
		}
		q.mu.Unlock()
		q.signal()
	}
}

// changeTouchGeometry 暂停查询，等改画面的请求结束再读取坐标。
func (q *remoteDesktopInputQueue) changeTouchGeometry(changing bool) {
	q.mu.Lock()
	q.geometryChanging = changing
	if changing {
		q.invalidateTouchGeometryLocked()
	}
	q.mu.Unlock()
	if !changing {
		q.wakeDigitizer()
	}
}

// rejectTouchGeometry 先排入取消，再重新查询最新画面的坐标。
func (q *remoteDesktopInputQueue) rejectTouchGeometry() {
	q.mu.Lock()
	if q.digitizer.Capabilities.MaxTouches != 0 && (len(q.inputs) == 0 || q.inputs[0].Kind != "cancelStaleTouches") {
		q.inputs = slices.Insert(q.inputs, 0, remoteDesktopInput{Kind: "cancelStaleTouches"})
	}
	q.mu.Unlock()
	q.signal()
}

// signal 唤醒发送方检查队列。
func (q *remoteDesktopInputQueue) signal() {
	// 1. 已有唤醒时不重复写入。
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

type remoteDesktopPaste struct {
	cancelled bool
	upload    *desktop.ClipboardContent
}

func equalRemoteClipboard(a desktop.ClipboardContent, b *desktop.ClipboardContent) bool {
	return b != nil && a.Text == b.Text && bytes.Equal(a.PNG, b.PNG)
}

// receiveClipboard 确认通知的内容；回声不再写回本机。
func (q *remoteDesktopInputQueue) receiveClipboard(content desktop.ClipboardContent) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	echo := equalRemoteClipboard(content, q.confirmedClipboard) || q.runningPaste != nil && equalRemoteClipboard(content, q.runningPaste.upload)
	q.confirmedClipboard = &content
	return !echo
}

// cancelPaste 丢弃粘贴及其后的普通输入，保留松开和会话操作。
func (q *remoteDesktopInputQueue) cancelPaste() {
	q.mu.Lock()
	defer q.mu.Unlock()
	discard := q.runningPaste != nil
	if discard {
		q.runningPaste.cancelled = true
	}
	kept := q.inputs[:0]
	for _, input := range q.inputs {
		if input.Kind == "paste" {
			discard = true
			continue
		}
		if discard {
			switch input.Kind {
			case "key":
				if input.Down {
					continue
				}
			case "mouse", "move":
				if input.mouseRelease == 0 {
					continue
				}
				input.Buttons, input.WheelX, input.WheelY = 0, 0, 0
			case "scroll":
				if !input.Scroll.ScrollEnd {
					continue
				}
			case "touch":
				if input.TouchPhase == desktop.ContactDown || input.TouchPhase == desktop.ContactMove {
					continue
				}
			case "text", "touchMoves":
				continue
			}
		}
		kept = append(kept, input)
	}
	clear(q.inputs[len(kept):])
	q.inputs = kept
}

var (
	errDesktopClipboardRead     = errors.New("desktop clipboard could not be read")
	errRemoteDesktopClipboard   = errors.New("desktop clipboard was not sent")
	errDesktopClipboardTooLarge = errors.New("desktop clipboard image is too large")
	errDesktopClipboardFile     = errors.New("desktop clipboard files are unsupported")
)

type remoteDesktopPasteImage struct {
	data []byte
	path string
}

// png 读取并转换这一条粘贴里的图片，不跨过输入队列里的后续操作。
func (i *remoteDesktopPasteImage) png(textBytes int) ([]byte, error) {
	limit := desktop.MaxClipboardBytes - textBytes
	data := i.data
	if i.path != "" {
		info, err := os.Stat(i.path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, errDesktopClipboardFile
		}
		file, err := os.Open(i.path)
		if err != nil {
			return nil, errDesktopClipboardFile
		}
		defer file.Close()
		data, err = io.ReadAll(io.LimitReader(file, int64(max(0, limit))+1))
		if err != nil {
			return nil, errRemoteDesktopClipboard
		}
	}
	if len(data) == 0 {
		return nil, errDesktopClipboardFile
	}
	if len(data) > limit {
		return nil, errDesktopClipboardTooLarge
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		if i.path != "" {
			return nil, errDesktopClipboardFile
		}
		return nil, errRemoteDesktopClipboard
	}
	if int64(cfg.Width)*int64(cfg.Height) > desktop.MaxClipboardImagePixels {
		return nil, errDesktopClipboardTooLarge
	}
	if format == "png" {
		return data, nil
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errRemoteDesktopClipboard
	}
	var out bytes.Buffer
	if err := png.Encode(&out, decoded); err != nil {
		return nil, errRemoteDesktopClipboard
	}
	if out.Len() > limit {
		return nil, errDesktopClipboardTooLarge
	}
	return out.Bytes(), nil
}

func (tab *remoteDesktopTab) readRemoteDesktopClipboard() (string, *remoteDesktopPasteImage, bool) {
	formats := []transfer.Format{transfer.Text, transfer.PNG}
	var offered []transfer.Format
	if !tab.mobileKeyboard {
		offered = tab.clipboard.Formats()
		formats = append(formats, transfer.FileList, transfer.URIList)
		for _, format := range offered {
			if format != transfer.PNG && strings.HasPrefix(string(format), "image/") {
				formats = append(formats, format)
			}
		}
	}
	data := tab.clipboard.Data(formats...)
	text, _ := data.Read(transfer.Text)
	for _, format := range formats {
		if strings.HasPrefix(string(format), "image/") {
			if pixels, err := data.Read(format); err == nil && len(pixels) != 0 {
				return string(text), &remoteDesktopPasteImage{data: pixels}, false
			}
		}
	}
	for _, format := range offered {
		if strings.HasPrefix(string(format), "image/") {
			return "", nil, true
		}
	}
	if files, _ := data.Files(); len(files) != 0 {
		if len(files) == 1 {
			return string(text), &remoteDesktopPasteImage{path: files[0]}, false
		}
		return "", &remoteDesktopPasteImage{}, false
	}
	return string(text), nil, slices.Contains(offered, transfer.FileList)
}

// next 取最早的操作，队列收尾时读完剩余操作。
func (q *remoteDesktopInputQueue) next(ctx context.Context) (remoteDesktopInput, bool) {
	// 1. 没有待发操作时等入队、收尾或取消。
	for ctx.Err() == nil {
		q.mu.Lock()
		index := slices.IndexFunc(q.inputs, func(input remoteDesktopInput) bool {
			return input.Kind != "touch" && input.Kind != "touchMoves" || q.digitizer.Capabilities.MaxTouches != 0
		})
		if index >= 0 {
			input := q.inputs[index]
			q.inputs = slices.Delete(q.inputs, index, index+1)
			if input.Kind == "touch" || input.Kind == "touchMoves" {
				input.touchGeometry = q.digitizer
			}
			if input.Kind == "paste" {
				q.runningPaste = &remoteDesktopPaste{}
			}
			q.mu.Unlock()
			if input.Kind == "move" {
				input.Kind = "mouse"
			}
			return input, true
		}
		closed := q.closed
		q.mu.Unlock()
		if closed {
			break
		}
		select {
		case <-q.wake:
		case <-ctx.Done():
		}
	}
	return remoteDesktopInput{}, false
}

// finish 结束输入队列，已排入的最后一批操作仍照常发送。
func (q *remoteDesktopInputQueue) finish() {
	// 1. 标记收尾并唤醒发送方。
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.signal()
}

// write 将一个面板操作写入 GDS1，不等待键鼠或文本处理结果。
func (i remoteDesktopInput) write(ctx context.Context, peer *session.Client, queue *remoteDesktopInputQueue) error {
	// 1. 依次发送键、指针及轮动，剪贴板和尺寸请求保留操作结果。
	switch i.Kind {
	case "switchDisplay", "displayMode", "resize", "customResize":
		queue.changeTouchGeometry(true)
		defer queue.changeTouchGeometry(false)
	}
	switch i.Kind {
	case "touch", "touchMoves", "cancelTouches", "cancelStaleTouches":
		return queue.writeTouch(ctx, peer, i)
	case "key":
		if i.Usage != 0 {
			return peer.KeyPhysical(ctx, i.Usage, i.Down)
		}
		if key, ok := getKeysym(i.Key); ok {
			return peer.Input(ctx, desktop.Event{Kind: desktop.Key, Keysym: key, Down: i.Down})
		}
	case "scroll":
		return peer.Input(ctx, i.Scroll)
	case "mouse":
		pointer := desktop.Event{Kind: desktop.Pointer, Position: image.Pt(i.X, i.Y), Buttons: i.Buttons, FrameSize: i.FrameSize}
		if err := peer.Input(ctx, pointer); err != nil {
			return err
		}
		for _, wheel := range []struct {
			amount   int
			up, down uint8
		}{{i.WheelY, 8, 16}, {i.WheelX, 32, 64}} {
			button, ticks := wheel.down, wheel.amount
			if ticks < 0 {
				button, ticks = wheel.up, -ticks
			}
			for range min(ticks, 20) {
				pointer.Buttons = i.Buttons | button
				if err := peer.Input(ctx, pointer); err != nil {
					return err
				}
				pointer.Buttons = i.Buttons
				if err := peer.Input(ctx, pointer); err != nil {
					return err
				}
			}
		}
	case "text":
		return peer.TypeText(ctx, i.Text)
	case "paste":
		defer func() { queue.mu.Lock(); queue.runningPaste = nil; queue.mu.Unlock() }()
		if i.PasteReadError {
			return errDesktopClipboardRead
		}
		content := desktop.ClipboardContent{Text: i.Text}
		if i.PasteImage != nil {
			png, err := i.PasteImage.png(len(i.Text))
			if err != nil {
				return err
			}
			content.PNG = png
		}
		queue.mu.Lock()
		if queue.runningPaste.cancelled || ctx.Err() != nil {
			queue.mu.Unlock()
			return nil
		}
		confirmed := queue.confirmedClipboard
		// 手机端只留图片时，相同 PNG 仍代表远端完整的图文。
		sameImage := queue.imageOnlyClipboard && content.Text == "" && len(content.PNG) != 0 && confirmed != nil && bytes.Equal(content.PNG, confirmed.PNG)
		if (content.Text != "" || len(content.PNG) != 0) && !sameImage && !equalRemoteClipboard(content, confirmed) {
			queue.confirmedClipboard, queue.runningPaste.upload = nil, &content
			queue.mu.Unlock()
			err := peer.SetClipboard(ctx, content)
			queue.mu.Lock()
			if err == nil && queue.confirmedClipboard == nil {
				queue.confirmedClipboard = &content
			}
			if err != nil && !queue.runningPaste.cancelled {
				queue.mu.Unlock()
				return fmt.Errorf("%w: %w", errRemoteDesktopClipboard, err)
			}
		}
		cancelled := queue.runningPaste.cancelled || ctx.Err() != nil
		queue.mu.Unlock()
		if cancelled {
			return nil
		}
		if i.PasteControl {
			ctrl := remoteDesktopKey{name: "Control"}
			if i.Usage != 0 {
				ctrl = remoteDesktopKey{usage: desktop.KeyUsageLeftControl}
			}
			if err := ctrl.input(true).write(ctx, peer, queue); err != nil {
				return err
			}
			defer func() { _ = ctrl.input(false).write(ctx, peer, queue) }()
		}
		key := remoteDesktopKey{name: i.Key, usage: i.Usage}
		if err := key.input(true).write(ctx, peer, queue); err != nil {
			return err
		}
		return key.input(false).write(ctx, peer, queue)
	case "switchDisplay":
		return peer.SwitchDisplay(ctx, i.DisplayID)
	case "displayMode":
		return peer.SetDisplayMode(ctx, i.DisplayID, i.ModeID)
	case "resize", "customResize":
		return peer.ResizeDesktop(ctx, image.Pt(i.Width, i.Height))
	case "outputSize":
		return peer.SetOutputSize(ctx, i.OutputSize.percent, i.OutputSize.limit)
	case "pictureLatency":
		return peer.SetPictureLatency(ctx, i.PictureLatency)
	case "colorDepth":
		return peer.SetColorDepth(ctx, i.ColorDepth)
	}
	return nil
}

// writeTouch 用手势开始时显示的帧绑定触点，依序发出变化。
func (q *remoteDesktopInputQueue) writeTouch(ctx context.Context, peer *session.Client, input remoteDesktopInput) error {
	if input.Kind == "cancelStaleTouches" {
		defer func() {
			q.mu.Lock()
			q.invalidateTouchGeometryLocked()
			q.mu.Unlock()
			q.wakeDigitizer()
		}()
	}
	if input.Kind == "cancelTouches" || input.Kind == "cancelStaleTouches" {
		if len(q.contacts) == 0 {
			return nil
		}
		contacts := make([]desktop.TouchContact, 0, len(q.contacts))
		for _, finger := range q.contacts {
			contact := finger.contact
			contact.Phase = desktop.ContactCancel
			contacts = append(contacts, contact)
		}
		if err := peer.Touch(ctx, desktop.TouchFrame{Geometry: q.contactGeometry, Contacts: contacts}); err != nil {
			return err
		}
		q.contacts = q.contacts[:0]
		return nil
	}
	var inputs []remoteDesktopInput
	if input.Kind == "touch" {
		inputs = []remoteDesktopInput{input}
	} else {
		inputs = input.touchMoves.inputs
	}
	var contacts []desktop.TouchContact
	for _, update := range inputs {
		index := slices.IndexFunc(q.contacts, func(finger remoteDesktopContact) bool { return finger.id == update.TouchID })
		if update.TouchPhase == desktop.ContactDown {
			if index >= 0 || len(q.contacts) >= int(input.touchGeometry.Capabilities.MaxTouches) {
				continue
			}
			if len(q.contacts) == 0 {
				q.contactGeometry = input.touchGeometry.Geometry
			}
			q.nextContactID++
			q.contacts = append(q.contacts, remoteDesktopContact{id: update.TouchID, contact: desktop.TouchContact{ID: q.nextContactID}})
			index = len(q.contacts) - 1
		} else if index < 0 {
			continue
		}
		contact := q.contacts[index].contact
		contact.Phase = update.TouchPhase
		if contact.Phase == desktop.ContactUp {
			q.contacts = slices.Delete(q.contacts, index, index+1)
		} else {
			size := q.contactGeometry.Size
			contact.Position = image.Pt(update.X*size.X/update.FrameSize.X, update.Y*size.Y/update.FrameSize.Y)
			q.contacts[index].contact = contact
		}
		contacts = append(contacts, contact)
	}
	if len(contacts) == 0 {
		return nil
	}
	return peer.Touch(ctx, desktop.TouchFrame{Geometry: q.contactGeometry, Contacts: contacts})
}

// releaseInputs 松开远端按键和鼠标按钮，清除未发出的移动和触点。
func (tab *remoteDesktopTab) releaseInputs() {
	if tab.sendQueue != nil {
		tab.sendQueue.cancelPaste()
	}
	// 1. 原地松开键鼠，再清空本地输入记录。
	if tab.cancelMove != nil {
		tab.cancelMove()
		tab.cancelMove = nil
	}
	if tab.gesture == remoteDesktopTapWaiting {
		tab.releaseRemoteTouchButton()
	}
	tab.releaseRemoteKeys()
	tab.releaseRemoteTouchButton()
	tab.cancelNativeTouches()
	tab.endRemoteDesktopScroll()
	clear(tab.touches)
	tab.mouse, tab.wheel = remoteDesktopInput{}, ui.Point{}
	tab.preedit, tab.selection = "", ui.TextInputRange{}
}

// releaseRemoteKeys 松开远端已按下的键。
func (tab *remoteDesktopTab) releaseRemoteKeys() {
	// 1. 在清空记录前将松开事件排入同一队列。
	for _, key := range tab.heldKeys {
		tab.sendInput(key.input(false))
	}
	clear(tab.heldKeys)
}

// closeRemoteDesktopKeyboard 收起软键盘并清理本地和远端输入。
func (tab *remoteDesktopTab) closeRemoteDesktopKeyboard() {
	// 1. 在断开队列或开启只读前排入松键。
	tab.releaseInputs()
	tab.keyboardFocused.Set(false)
	tab.keyboardModifiers.Set(0)
}

// setReadOnly 更新只读开关，先松开仍按住的键鼠。
func (tab *remoteDesktopTab) setReadOnly(readOnly bool) {
	// 1. 最后一批松开操作仍通过输入队列发送。
	if readOnly {
		tab.closeRemoteDesktopKeyboard()
		tab.resolutionOpen.Set(false)
	} else if tab.readOnly.Peek() {
		tab.releaseInputs()
	}
	if tab.readOnly.Peek() != readOnly {
		tab.touchpadCursor = nil
	}
	tab.readOnly.Set(readOnly)
}

// handleRemotePointer 移动本地光标并按节奏发送远端鼠标事件。
func (tab *remoteDesktopTab) handleRemotePointer(c *ui.Context, event ui.PointerEvent) {
	// 1. 真实触点只走手势路径；鼠标在黑边上仍画本地箭头。
	if event.Pointer == ui.PointerTouch {
		return
	}
	tab.localPointer = &ui.Point{X: event.X, Y: event.Y}
	tab.view.Repaint()
	if tab.readOnly.Peek() || tab.sendQueue == nil || tab.awaitingVisualResume {
		return
	}
	x, y, inside := tab.getRemotePoint(event.X, event.Y)
	if event.Kind == ui.PointerMove {
		// 2. 每 16ms 发送最近位置；离开画面时清除之前排队的位置。
		if !inside {
			if tab.cancelMove != nil {
				tab.cancelMove()
				tab.cancelMove = nil
			}
			return
		}
		frameSize := tab.screen.Size()
		if tab.cancelMove != nil && frameSize != tab.pendingMove.FrameSize {
			tab.cancelMove()
			tab.cancelMove = nil
			tab.pendingMove.Buttons = tab.mouse.Buttons
			tab.sendInput(tab.pendingMove)
		}
		tab.pendingMove = remoteDesktopInput{Kind: "move", X: x, Y: y, FrameSize: frameSize}
		if tab.cancelMove == nil {
			tab.cancelMove = c.After(16*time.Millisecond, func() {
				tab.cancelMove = nil
				tab.pendingMove.Buttons = tab.mouse.Buttons
				tab.sendInput(tab.pendingMove)
			})
		}
		return
	}
	// 3. 按下时增加对应按钮位；MyGo 首次松开或取消时结束整个捕获。
	if !inside {
		return
	}
	var buttons uint8
	if event.Kind == ui.PointerPress {
		if event.Button < 0 || event.Button > 2 {
			return
		}
		buttons = tab.mouse.Buttons | [...]uint8{1, 4, 2}[event.Button]
		tab.caret = ui.Point{X: event.X, Y: event.Y}
		point := image.Pt(x, y)
		tab.lastClick = &point
	} else if tab.mouse.Buttons == 0 {
		return
	}
	if tab.cancelMove != nil {
		tab.cancelMove()
		tab.cancelMove = nil
	}
	tab.sendInput(remoteDesktopInput{Kind: "mouse", X: x, Y: y, Buttons: buttons})
}

// handleRemoteDesktopScroll 转发系统滚动，保留双轴、精度和系统报告的结束。
func (tab *remoteDesktopTab) handleRemoteDesktopScroll(event ui.ScrollEvent) bool {
	point := ui.Point{X: event.X, Y: event.Y}
	x, y, ok := tab.getRemotePoint(point.X, point.Y)
	end := event.Phase == ui.ScrollEnded || event.Phase == ui.ScrollCanceled
	if !ok {
		if end {
			tab.endRemoteDesktopScroll()
		}
		return false
	}
	if event.Mods&ui.Ctrl != 0 {
		tab.endRemoteDesktopScroll()
		if event.DY != 0 {
			factor := float32(math.Exp(-float64(event.DY) / 500))
			tab.zoomRemoteDesktopAt(max(1, tab.zoom)*factor, point, point)
		}
		return true
	}
	dx, dy := event.DX, event.DY
	if event.Mods&ui.Shift != 0 && dx == 0 {
		dx, dy = dy, 0
	}
	unit := desktop.ScrollWheel120
	if event.Precise || event.Momentum || event.Phase != ui.ScrollNoPhase {
		unit = desktop.ScrollPixels
	} else {
		tab.endRemoteDesktopScroll()
	}
	tab.sendRemoteDesktopScroll(image.Pt(x, y), dx, dy, unit, end)
	if unit == desktop.ScrollPixels && tab.scrollFrame.Kind == desktop.Scroll && tab.viewContext != nil {
		if tab.cancelScrollEnd != nil {
			tab.cancelScrollEnd()
			tab.cancelScrollEnd = nil
		}
		if event.Phase == ui.ScrollNoPhase && (dx != 0 || dy != 0) {
			tab.cancelScrollEnd = tab.viewContext.After(100*time.Millisecond, tab.endRemoteDesktopScroll)
		}
	}
	return true
}

// scrollRemoteDesktop 转发手指的双轴位移；坐标换算不改变滚动量。
func (tab *remoteDesktopTab) scrollRemoteDesktop(point ui.Point, dx, dy float32) bool {
	// 1. 画面内收到的滚动量攒满一格后发送。
	x, y, ok := tab.getRemotePoint(point.X, point.Y)
	if !ok {
		return false
	}
	tab.scrollRemoteDesktopAt(image.Pt(x, y), dx, dy)
	return true
}

// scrollRemoteDesktopAt 累积滚动位移，在指定的远端像素发送整格滚轮。
func (tab *remoteDesktopTab) scrollRemoteDesktopAt(point image.Point, dx, dy float32) {
	tab.sendRemoteDesktopScroll(point, dx, dy, desktop.ScrollPixels, false)
}

// sendRemoteDesktopScroll 按宿主能力发送原始像素或轮格，两轴分别保留未发余量。
func (tab *remoteDesktopTab) sendRemoteDesktopScroll(point image.Point, dx, dy float32, unit desktop.ScrollUnit, end bool) {
	if tab.readOnly.Peek() || tab.sendQueue == nil || tab.awaitingVisualResume {
		return
	}
	if !tab.scrollUnits.Has(unit) {
		if tab.scrollUnits.Has(desktop.ScrollWheel120) {
			unit = desktop.ScrollWheel120
		} else {
			unit = 0
		}
	}
	perUnit := float32(1)
	if unit == desktop.ScrollWheel120 {
		perUnit = remoteDesktopWheelDIP / float32(120)
	} else if unit == 0 {
		perUnit = remoteDesktopWheelDIP
	}
	if tab.reverseScroll.Peek() {
		dx, dy = -dx, -dy
	}
	tab.wheel.X += dx
	tab.wheel.Y += dy
	limit := 32767
	if unit == 0 {
		limit = 20
	}
	deltaX := max(-limit, min(limit, int(tab.wheel.X/perUnit)))
	deltaY := max(-limit, min(limit, int(tab.wheel.Y/perUnit)))
	end = end && unit == desktop.ScrollPixels && (tab.scrollFrame.Kind == desktop.Scroll || deltaX != 0 || deltaY != 0)
	if deltaX == 0 && deltaY == 0 && !end {
		return
	}
	tab.wheel.X -= float32(deltaX) * perUnit
	tab.wheel.Y -= float32(deltaY) * perUnit
	if tab.cancelMove != nil {
		tab.cancelMove()
		tab.cancelMove = nil
	}
	if unit == 0 {
		tab.sendInput(remoteDesktopInput{Kind: "mouse", X: point.X, Y: point.Y, Buttons: tab.mouse.Buttons, WheelX: deltaX, WheelY: deltaY})
		return
	}
	event := desktop.ScrollEvent(point, unit, int32(deltaX), int32(deltaY))
	event.FrameSize, event.ScrollEnd = tab.screen.Size(), end
	tab.sendInput(remoteDesktopInput{Kind: "scroll", Scroll: event})
	if end {
		tab.scrollFrame = desktop.Event{}
		tab.endRemoteDesktopScroll()
	} else if unit == desktop.ScrollPixels {
		tab.scrollFrame = event
	}
}

// endRemoteDesktopScroll 结束已发送的像素手势，即使手指已离开画面。
func (tab *remoteDesktopTab) endRemoteDesktopScroll() {
	if tab.cancelScrollEnd != nil {
		tab.cancelScrollEnd()
		tab.cancelScrollEnd = nil
	}
	event := tab.scrollFrame
	tab.scrollFrame = desktop.Event{}
	if event.Kind != desktop.Scroll {
		return
	}
	event.ScrollX, event.ScrollY, event.ScrollEnd = 0, 0, true
	tab.sendInput(remoteDesktopInput{Kind: "scroll", Scroll: event})
}

type remoteDesktopKey struct {
	name  string
	usage desktop.KeyUsage
}

func (k remoteDesktopKey) input(down bool) remoteDesktopInput {
	return remoteDesktopInput{Kind: "key", Key: k.name, Usage: k.usage, Down: down}
}

// handleRemoteKey 处理实体键，松开和重复按下沿用首次发送的键。
func (tab *remoteDesktopTab) handleRemoteKey(event ui.KeyEvent, released bool) bool {
	// 1. 按物理键追踪已经发送的按下事件，组字期间仍然松开。
	if tab.sendQueue == nil || tab.readOnly.Peek() || tab.awaitingVisualResume {
		return false
	}
	code := event.Code
	if code == ui.CodeUnknown {
		code = ui.KeyCode(event.Key) + 0x100
	}
	held := tab.heldKeys[code]
	if released {
		if held == (remoteDesktopKey{}) {
			return false
		}
		delete(tab.heldKeys, code)
		for _, key := range tab.heldKeys {
			if key == held {
				return true
			}
		}
		tab.sendInput(held.input(false))
		if ui.Cmd == ui.Super && (held.name == "Meta" || held.usage == desktop.KeyUsageLeftGUI || held.usage == desktop.KeyUsageRightGUI) {
			tab.releaseRemoteKeys()
		}
		return true
	}
	if tab.preedit != "" {
		return false
	}
	if tab.usesRemoteIME() {
		return tab.handleRemotePhysicalKey(event, code, held)
	}

	// 2. 快捷键粘贴先同步本机剪贴板，再发送对应大小写的 V。
	physical := event.Physical
	if physical == ui.KeyUnknown {
		physical = event.Key
	}
	if event.Code == ui.CodeKeyV {
		physical = ui.KeyV
	}
	if mods := tab.keyboardModifiers.Peek(); held.name == "" && mods != 0 {
		pendingEvent := event
		pendingEvent.Mods |= mods
		if key := getRemoteDesktopKey(pendingEvent, physical); key != "" && key != "Control" && key != "Alt" && key != "Meta" && key != "Shift" {
			tab.sendRemoteDesktopKeyboardKey(key)
			return true
		}
	}
	if physical == ui.KeyV && event.Mods&(ui.Ctrl|ui.Cmd) != 0 && event.Mods&ui.Alt == 0 {
		key := "v"
		if event.Mods&ui.Shift != 0 {
			key = "V"
		}
		tab.pasteRemoteDesktop(key, false)
		return true
	}

	// 3. 重复按下沿用原键名；普通字母、数字和标点由 ReplaceText 提交。
	key := held.name
	if key == "" {
		key = getRemoteDesktopKey(event, physical)
	}
	if key == "" {
		return false
	}
	if tab.heldKeys == nil {
		tab.heldKeys = make(map[ui.KeyCode]remoteDesktopKey)
	}
	tab.heldKeys[code] = remoteDesktopKey{name: key}
	tab.sendInput(remoteDesktopInput{Kind: "key", Key: key, Down: true})
	return true
}

// handleRemotePhysicalKey 转发 USB 键位；手机可见字符由系统的文字提交处理。
func (tab *remoteDesktopTab) handleRemotePhysicalKey(event ui.KeyEvent, code ui.KeyCode, held remoteDesktopKey) bool {
	usage := desktop.KeyUsage(event.Code) // MyGo Code 已采用 USB HID 键盘页。
	if usage == 0 {
		usage, _ = getRemoteDesktopKeyUsage(remoteDesktopNamedKeys[event.Key])
	}
	if held.usage != 0 {
		tab.sendInput(held.input(true))
		return true
	}
	if usage == 0 || tab.mobileKeyboard && event.Mods&(ui.Ctrl|ui.Alt|ui.Super) == 0 &&
		(usage >= 0x04 && usage <= 0x27 || usage >= 0x2c && usage <= 0x38 || usage >= 0x59 && usage <= 0x63 || event.Key == ui.KeySpace) {
		return false
	}
	if usage == desktop.KeyUsageA+'v'-'a' && event.Mods&(ui.Ctrl|ui.Cmd) != 0 && event.Mods&ui.Alt == 0 {
		tab.pasteRemoteDesktop("v", false)
		return true
	}
	if pending := tab.keyboardModifiers.Peek(); pending != 0 && (usage < 0xe0 || usage > 0xe7) {
		tab.keyboardModifiers.Set(0)
		tab.tapRemotePhysicalKey(usage, pending, false)
		return true
	}
	if event.Repeat {
		return true
	}
	if tab.heldKeys == nil {
		tab.heldKeys = make(map[ui.KeyCode]remoteDesktopKey)
	}
	key := remoteDesktopKey{usage: usage}
	tab.heldKeys[code] = key
	tab.sendInput(key.input(true))
	return true
}

// pasteRemoteDesktop 读取剪贴板后只向原接入排入一次粘贴。
func (tab *remoteDesktopTab) pasteRemoteDesktop(key string, button bool) {
	queue := tab.sendQueue
	if queue == nil || tab.readOnly.Peek() || !(button && tab.keyboardFocused.Peek() || !button && tab.focused) {
		return
	}
	text, image, failed := tab.readRemoteDesktopClipboard()
	if tab.sendQueue != queue || !(button && tab.keyboardFocused.Peek() || !button && tab.focused) {
		return
	}
	input := remoteDesktopInput{Kind: "paste", Key: key, Text: text, PasteImage: image, PasteReadError: failed || button && text == "" && image == nil, PasteControl: button}
	if tab.usesRemoteIME() {
		input.Key, input.Usage = "", desktop.KeyUsageA+'v'-'a'
	}
	if button {
		for _, held := range tab.heldKeys {
			if held.name == "Control" || held.usage == desktop.KeyUsageLeftControl || held.usage == desktop.KeyUsageRightControl {
				input.PasteControl = false
				break
			}
		}
	}
	tab.sendInput(input)
}

// getRemoteDesktopKey 返回远端协议键名；没有快捷修饰键的文字没有键名。
func getRemoteDesktopKey(event ui.KeyEvent, physical ui.Key) string {
	// 1. 修饰键按物理键识别，功能键按原生键名识别。
	switch event.Code {
	case ui.CodeShiftLeft, ui.CodeShiftRight:
		return "Shift"
	case ui.CodeControlLeft, ui.CodeControlRight:
		return "Control"
	case ui.CodeAltLeft, ui.CodeAltRight:
		return "Alt"
	case ui.CodeSuperLeft, ui.CodeSuperRight:
		return "Meta"
	}
	if event.Key >= ui.KeyF1 && event.Key <= ui.KeyF12 {
		return fmt.Sprintf("F%d", event.Key-ui.KeyF1+1)
	}
	if key := remoteDesktopNamedKeys[event.Key]; key != "" {
		return key
	}
	if event.Mods&(ui.Ctrl|ui.Alt|ui.Super) == 0 {
		return ""
	}
	// 2. 快捷键使用物理字母或数字，按着 Shift 的字母用大写。
	switch {
	case physical >= ui.KeyA && physical <= ui.KeyZ:
		base := 'a'
		if event.Mods&ui.Shift != 0 {
			base = 'A'
		}
		return string(base + rune(physical-ui.KeyA))
	case physical >= ui.Key0 && physical <= ui.Key9:
		return string('0' + rune(physical-ui.Key0))
	}
	return remoteDesktopShortcutPunctuation[event.Key]
}

var remoteDesktopNamedKeys = map[ui.Key]string{
	ui.KeyEnter: "Enter", ui.KeyEscape: "Escape", ui.KeyTab: "Tab", ui.KeyBackspace: "Backspace",
	ui.KeyDelete: "Delete", ui.KeyInsert: "Insert", ui.KeyHome: "Home", ui.KeyEnd: "End",
	ui.KeyPageUp: "PageUp", ui.KeyPageDown: "PageDown", ui.KeyLeft: "ArrowLeft", ui.KeyRight: "ArrowRight",
	ui.KeyUp: "ArrowUp", ui.KeyDown: "ArrowDown",
}

var remoteDesktopShortcutPunctuation = map[ui.Key]string{
	ui.KeySpace: " ", ui.KeyMinus: "-", ui.KeyEqual: "=", ui.KeyComma: ",", ui.KeyPeriod: ".", ui.KeySlash: "/",
	ui.KeySemicolon: ";", ui.KeyQuote: "'", ui.KeyBracketLeft: "[", ui.KeyBracketRight: "]", ui.KeyBackslash: "\\", ui.KeyBackquote: "`",
}

// ReplaceText 提交普通字符和输入法确认的文本。
func (tab *remoteDesktopTab) ReplaceText(replace *ui.TextInputRange, text string) {
	if tab.NoInputMethod() {
		// 桌面宿主仍可能提交实体键产生的文字；原始按键已转发。
		return
	}
	// 1. 软键盘删除和换行有时以文本编辑提交。
	marked := tab.preedit != ""
	if marked && text == "" && replace != nil {
		start := min(ui.UTF16Len(tab.preedit), max(0, replace.Start))
		end := min(ui.UTF16Len(tab.preedit), max(start, replace.End))
		a, b := ui.UTF16ByteOffset(tab.preedit, start), ui.UTF16ByteOffset(tab.preedit, end)
		tab.preedit = tab.preedit[:a] + tab.preedit[b:]
		caret := ui.UTF16Len(tab.preedit[:a])
		tab.selection = ui.TextInputRange{Start: caret, End: caret}
		return
	}
	tab.UnmarkText()
	if tab.keyboardFocused.Peek() && !marked {
		if text == "" && replace != nil {
			tab.sendRemoteDesktopKeyboardKey("Backspace")
			return
		}
		if text == "\n" || text == "\r" {
			tab.sendRemoteDesktopKeyboardKey("Enter")
			return
		}
	}
	// 2. 确认后的文本仅在单个字母、数字或符号时应用待用修饰键。
	text = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, text)
	if text == "" {
		return
	}
	if tab.usesRemoteIME() {
		tab.sendRemotePhysicalText(text)
		return
	}
	if tab.keyboardModifiers.Peek() != 0 {
		r, n := utf8.DecodeRuneInString(text)
		if n == len(text) && r <= unicode.MaxASCII && unicode.IsPrint(r) {
			tab.sendRemoteDesktopKeyboardKey(text)
			return
		}
		tab.keyboardModifiers.Set(0)
	}
	// 3. 只按住实体 Shift 时，临时松开远端 Shift，提交文本后恢复。
	onlyShiftHeld := len(tab.heldKeys) > 0
	for _, key := range tab.heldKeys {
		if key.name != "Shift" {
			onlyShiftHeld = false
			break
		}
	}
	if onlyShiftHeld {
		tab.sendInput(remoteDesktopInput{Kind: "key", Key: "Shift"})
	}
	tab.sendInput(remoteDesktopInput{Kind: "text", Text: text})
	if onlyShiftHeld {
		tab.sendInput(remoteDesktopInput{Kind: "key", Key: "Shift", Down: true})
	}
}

// SetMarkedText 保存输入法的预编辑和选区。
func (tab *remoteDesktopTab) SetMarkedText(_ *ui.TextInputRange, text string, selected ui.TextInputRange) {
	if tab.readOnly.Peek() {
		return
	}
	// 1. 输入法接管按键时松开远端按键；组字更新只留在本地。
	if text != "" && tab.preedit == "" {
		tab.releaseRemoteKeys()
	}
	tab.preedit, tab.selection = text, selected
}

// UnmarkText 结束预编辑，不提交文字。
func (tab *remoteDesktopTab) UnmarkText() {
	// 1. 清除组字暂存和选区。
	tab.preedit, tab.selection = "", ui.TextInputRange{}
}

// TextForRange 返回输入法查询的 UTF-16 文本片段。
func (tab *remoteDesktopTab) TextForRange(r ui.TextInputRange) (string, ui.TextInputRange) {
	// 1. 把查询限制在当前组字范围内。
	n := ui.UTF16Len(tab.preedit)
	r.Start = min(n, max(0, r.Start))
	r.End = min(n, max(r.Start, r.End))
	return tab.preedit[ui.UTF16ByteOffset(tab.preedit, r.Start):ui.UTF16ByteOffset(tab.preedit, r.End)], r
}

// Selection 返回输入法组字中的当前选择。
func (tab *remoteDesktopTab) Selection() ui.TextInputSelection {
	return ui.TextInputSelection{Range: tab.selection}
}

// MarkedRange 返回当前组字的范围。
func (tab *remoteDesktopTab) MarkedRange() (ui.TextInputRange, bool) {
	return ui.TextInputRange{End: ui.UTF16Len(tab.preedit)}, tab.preedit != ""
}

// BoundsForRange 用最近一次点击定位输入法候选框。
func (tab *remoteDesktopTab) BoundsForRange(r ui.TextInputRange) (ui.Rect, ui.TextInputRange, bool) {
	return ui.Rect{X: tab.caret.X, Y: tab.caret.Y, W: 1, H: 1}, r, true
}

// IndexForPoint 返回输入法组字中选区的末尾。
func (tab *remoteDesktopTab) IndexForPoint(ui.Point) (int, bool) {
	return tab.selection.End, tab.preedit != ""
}

// KeyboardOnly 桌面画面是否只提供文本输入，不使用原生文本选区？
func (*remoteDesktopTab) KeyboardOnly() bool { return true }

// NoInputMethod 桌面实体键是否直接交给远端，不在本机组字？
func (tab *remoteDesktopTab) NoInputMethod() bool { return !tab.mobileKeyboard && tab.usesRemoteIME() }

// ReadOnly 输入客户端是否停用本机文字输入？只读接入由面板拦截发送。
func (*remoteDesktopTab) ReadOnly() bool { return false }

func (tab *remoteDesktopTab) usesRemoteIME() bool {
	return tab.canPhysicalKeys && tab.remoteIME.Peek()
}

// handleRemoteTouch 识别手势并更新远端鼠标或本地画面。
func (tab *remoteDesktopTab) handleRemoteTouch(c *ui.Context, event ui.Touch, now time.Time) {
	// 1. 收集触点。第二根手指加入时结束已有拖拽。
	if tab.screen.Empty() || tab.viewSize.Width <= 0 || tab.viewSize.Height <= 0 {
		return
	}
	if tab.nativeTouch && !tab.touchpad && !tab.readOnly.Peek() {
		tab.handleNativeTouch(event)
		return
	}
	position := ui.Point{X: event.X, Y: event.Y}
	if event.Phase == ui.TouchBegan {
		if tab.touches == nil {
			tab.touches = make(map[uint64]remoteDesktopTouch)
		}
		if len(tab.touches) == 0 {
			if tab.gesture == remoteDesktopTapWaiting {
				tab.cancelTapRelease()
				tab.cancelTapRelease = nil
				tab.gesture = remoteDesktopTapDragPress
			} else {
				tab.gesture = remoteDesktopPress
			}
			tab.wheel = ui.Point{}
			if tab.touchpad {
				tab.localPointer = nil
				tab.seedTouchpadCursor()
				tab.view.Repaint()
			}
		} else if !tab.touchpad {
			tab.endRemoteDesktopScroll()
			if tab.gesture == remoteDesktopDrag {
				tab.releaseRemoteTouchButton()
			}
			tab.gesture = remoteDesktopPinch
		} else if len(tab.touches) == 1 {
			switch tab.gesture {
			case remoteDesktopPress, remoteDesktopMove, remoteDesktopDrag, remoteDesktopTapDragPress:
				tab.releaseRemoteTouchButton()
				for id, other := range tab.touches {
					other.start = other.point
					other.firstMove = time.Time{}
					tab.touches[id] = other
				}
				if tab.gesture == remoteDesktopPress {
					tab.gesture = remoteDesktopTwoFingerPress
				} else {
					tab.gesture = remoteDesktopTwoFingerAfterMove
				}
				if tab.readOnly.Peek() {
					tab.gesture = remoteDesktopPinch
				}
			case remoteDesktopTwoFingerTap:
				tab.gesture = remoteDesktopTouchConsumed
			}
		} else if tab.gesture == remoteDesktopTwoFingerPress || tab.gesture == remoteDesktopTwoFingerAfterMove {
			tab.gesture = remoteDesktopTouchConsumed
		}
		tab.touches[event.ID] = remoteDesktopTouch{point: position, start: position, started: now}
		return
	}
	finger, ok := tab.touches[event.ID]
	if !ok {
		return
	}

	// 2. 松手时结束拖拽，或执行尚未被移动消费的点按。
	if event.Phase != ui.TouchMoved {
		delete(tab.touches, event.ID)
		if tab.gesture == remoteDesktopScroll || tab.gesture == remoteDesktopTwoFingerScroll {
			tab.endRemoteDesktopScroll()
		}
		if tab.touchpad && event.Phase == ui.TouchCanceled {
			tab.releaseRemoteTouchButton()
			tab.gesture = remoteDesktopTouchConsumed
			return
		}
		switch tab.gesture {
		case remoteDesktopDrag:
			if tab.touchpad {
				tab.releaseRemoteTouchButton()
			} else {
				tab.sendRemoteTouchMouse(position, 0)
			}
		case remoteDesktopTapDragPress:
			mouse := tab.mouse
			tab.sendInput(remoteDesktopInput{Kind: "mouse", X: mouse.X, Y: mouse.Y, FrameSize: mouse.FrameSize})
			tab.sendInput(mouse)
			tab.releaseRemoteTouchButton()
		case remoteDesktopPress:
			if event.Phase != ui.TouchEnded {
				return
			}
			button := uint8(1)
			if now.Sub(finger.started) >= remoteDesktopLongPress {
				button = 4
			}
			if tab.touchpad {
				tab.pressTouchpadButton(button)
				if button == 1 && tab.mouse.Buttons == 1 {
					tab.gesture = remoteDesktopTapWaiting
					tab.cancelTapRelease = c.After(remoteDesktopTapDragDelay, tab.releaseRemoteTouchButton)
				} else {
					tab.releaseRemoteTouchButton()
				}
			} else {
				if x, y, ok := tab.getRemotePoint(finger.start.X, finger.start.Y); ok {
					tab.caret = finger.start
					point := image.Pt(x, y)
					tab.lastClick = &point
				}
				tab.sendRemoteTouchMouse(finger.start, button)
				tab.sendRemoteTouchMouse(finger.start, 0)
			}
		case remoteDesktopTwoFingerPress, remoteDesktopTwoFingerTap:
			if now.Sub(finger.started) >= remoteDesktopLongPress {
				tab.gesture = remoteDesktopTouchConsumed
			} else if len(tab.touches) == 0 {
				tab.pressTouchpadButton(4)
				tab.releaseRemoteTouchButton()
			} else {
				tab.gesture = remoteDesktopTwoFingerTap
			}
		}
		return
	}

	// 3. 双指手势一旦判定，直到全部松手都按同一种方式处理。
	previous := finger.point
	finger.point = position
	if previous != position && finger.firstMove.IsZero() {
		finger.firstMove = now
	}
	tab.touches[event.ID] = finger
	switch tab.gesture {
	case remoteDesktopPinch, remoteDesktopTwoFingerPress, remoteDesktopTwoFingerAfterMove, remoteDesktopTwoFingerScroll:
		if len(tab.touches) == 2 {
			for id, other := range tab.touches {
				if id != event.ID {
					tab.handleRemoteDesktopPair(previous, finger, other, now)
					break
				}
			}
		}
		return
	case remoteDesktopTwoFingerTap:
		if remoteDesktopDistance(position, finger.start) > remoteDesktopTouchSlop {
			tab.gesture = remoteDesktopTouchConsumed
		}
		return
	case remoteDesktopTouchConsumed:
		return
	}

	// 4. 单指超出点按范围后，按停留时间与模式选择拖拽、移动或滚动。
	if tab.touchpad && (tab.readOnly.Peek() || tab.sendQueue == nil) {
		return
	}
	if tab.gesture == remoteDesktopPress || tab.gesture == remoteDesktopTapDragPress {
		if remoteDesktopDistance(position, finger.start) <= remoteDesktopTouchSlop {
			return
		}
		if tab.gesture == remoteDesktopTapDragPress {
			tab.gesture = remoteDesktopDrag
		} else if now.Sub(finger.started) >= remoteDesktopLongPress {
			tab.gesture = remoteDesktopDrag
			if tab.touchpad {
				tab.pressTouchpadButton(1)
			} else {
				tab.sendRemoteTouchMouse(finger.start, 1)
			}
		} else if tab.touchpad {
			tab.gesture = remoteDesktopMove
		} else {
			tab.gesture = remoteDesktopScroll
		}
		if tab.touchpad || tab.gesture == remoteDesktopScroll {
			previous = finger.start
		}
	}
	if tab.touchpad {
		tab.moveTouchpadCursor(position.X-previous.X, position.Y-previous.Y)
	} else if tab.gesture == remoteDesktopDrag {
		tab.sendRemoteTouchMouse(position, 1)
	} else {
		tab.scrollRemoteDesktop(finger.start, previous.X-position.X, previous.Y-position.Y)
	}
}

// handleNativeTouch 转发手指变化，不调整本地缩放和平移。
func (tab *remoteDesktopTab) handleNativeTouch(event ui.Touch) {
	if event.Phase == ui.TouchCanceled {
		tab.cancelNativeTouches()
		return
	}
	if tab.displayedSequence == 0 {
		return
	}
	input := remoteDesktopInput{Kind: "touch", TouchID: event.ID, FrameSize: tab.screen.Size()}
	switch event.Phase {
	case ui.TouchEnded:
		input.TouchPhase = desktop.ContactUp
	case ui.TouchBegan, ui.TouchMoved:
		began := event.Phase == ui.TouchBegan
		x, y, ok := tab.getRemotePixel(event.X, event.Y, !began)
		if !ok {
			return
		}
		input.TouchPhase, input.X, input.Y = desktop.ContactMove, x, y
		if began {
			input.TouchPhase = desktop.ContactDown
			point := image.Pt(x, y)
			tab.lastClick, tab.caret = &point, ui.Point{X: event.X, Y: event.Y}
		}
	}
	tab.sendInput(input)
}

// cancelNativeTouches 让发送任务按最后写入的位置取消尚未抬起的触点。
func (tab *remoteDesktopTab) cancelNativeTouches() {
	if tab.nativeTouch && tab.sendQueue != nil {
		tab.sendQueue.enqueue(remoteDesktopInput{Kind: "cancelTouches"})
	}
}

// handleRemoteDesktopPair 按双指中点与距离变化滚动或缩放。
func (tab *remoteDesktopTab) handleRemoteDesktopPair(previous ui.Point, finger, other remoteDesktopTouch, now time.Time) {
	// 1. 两指都有位移时按方向分类；单指移动先等待另一指的事件。
	if tab.gesture == remoteDesktopTwoFingerPress || tab.gesture == remoteDesktopTwoFingerAfterMove {
		a := ui.Point{X: finger.point.X - finger.start.X, Y: finger.point.Y - finger.start.Y}
		b := ui.Point{X: other.point.X - other.start.X, Y: other.point.Y - other.start.Y}
		da, db := remoteDesktopDistance(ui.Point{}, a), remoteDesktopDistance(ui.Point{}, b)
		if max(da, db) > remoteDesktopTouchSlop {
			tab.gesture = remoteDesktopTwoFingerAfterMove
		}
		if min(da, db) > remoteDesktopTouchSlop/2 && max(da, db) > remoteDesktopTouchSlop {
			if a.X*b.X+a.Y*b.Y > 0 {
				tab.gesture = remoteDesktopTwoFingerScroll
			} else {
				tab.gesture = remoteDesktopPinch
			}
		} else {
			if finger.firstMove.IsZero() || !other.firstMove.IsZero() || now.Sub(finger.firstMove) < remoteDesktopPinchDelay {
				return
			}
			spread := math.Abs(float64(remoteDesktopDistance(finger.point, other.point) - remoteDesktopDistance(finger.start, other.start)))
			if spread <= 2.5*remoteDesktopTouchSlop || spread < float64(max(da, db))*.65 {
				return
			}
			tab.gesture = remoteDesktopPinch
		}
		if tab.gesture == remoteDesktopPinch {
			tab.zoomRemoteDesktop(finger.start, finger.point, other.start, other.point)
		} else {
			tab.scrollRemoteDesktopAt(tab.getTouchpadPixel(), -(a.X+b.X)/2, -(a.Y+b.Y)/2)
		}
		return
	}
	// 2. 已判定的手势只使用本次触点的增量。
	if tab.gesture == remoteDesktopPinch {
		tab.zoomRemoteDesktop(previous, finger.point, other.point, other.point)
	} else {
		tab.scrollRemoteDesktopAt(tab.getTouchpadPixel(), (previous.X-finger.point.X)/2, (previous.Y-finger.point.Y)/2)
	}
}

// seedTouchpadCursor 初始化本地光标；只读时每次按下都重新取远端位置。
func (tab *remoteDesktopTab) seedTouchpadCursor() {
	// 1. 可操作时保留本地位置。没有远端坐标时从可见画面中心开始。
	if tab.touchpadCursor != nil && !tab.readOnly.Peek() {
		return
	}
	if point := tab.pointer; point != nil {
		tab.touchpadCursor = &ui.Point{X: float32(point.X), Y: float32(point.Y)}
	} else {
		view := ui.Rect{W: tab.viewSize.Width, H: tab.viewSize.Height}
		r := tab.getRemoteScreenRect(view)
		tab.touchpadCursor = &ui.Point{
			X: (view.W/2 - r.X) / r.W * float32(tab.screen.Dx()),
			Y: (view.H/2 - r.Y) / r.H * float32(tab.screen.Dy()),
		}
	}
}

// getTouchpadPixel 返回触摸板光标所在的远端像素。
func (tab *remoteDesktopTab) getTouchpadPixel() image.Point {
	// 1. 只在发包时取整。
	return image.Pt(min(tab.screen.Dx()-1, max(0, int(math.Round(float64(tab.touchpadCursor.X))))), min(tab.screen.Dy()-1, max(0, int(math.Round(float64(tab.touchpadCursor.Y))))))
}

// moveTouchpadCursor 累积浮点位移、跟随光标平移，再发送移动。
func (tab *remoteDesktopTab) moveTouchpadCursor(dx, dy float32) {
	// 1. 以显示比例换算手指位移，钳制在远端图像内。
	view := ui.Rect{W: tab.viewSize.Width, H: tab.viewSize.Height}
	r := tab.getRemoteScreenRect(view)
	before := tab.getTouchpadPixel()
	w, h := float32(tab.screen.Dx()), float32(tab.screen.Dy())
	point := tab.touchpadCursor
	point.X = min(w-1, max(0, point.X+remoteDesktopTouchpadGain*dx*w/r.W))
	point.Y = min(h-1, max(0, point.Y+remoteDesktopTouchpadGain*dy*h/r.H))
	tab.centerTouchpadView()
	tab.view.Repaint()
	if after := tab.getTouchpadPixel(); after != before {
		tab.sendInput(remoteDesktopInput{Kind: "move", X: after.X, Y: after.Y, Buttons: tab.mouse.Buttons})
	}
}

// pressTouchpadButton 在光标位置按下按钮，并保留待用修饰键至松手。
func (tab *remoteDesktopTab) pressTouchpadButton(button uint8) {
	// 1. 只读不消耗修饰键，也不记下点击位置。
	if tab.readOnly.Peek() || tab.sendQueue == nil {
		return
	}
	point := tab.getTouchpadPixel()
	tab.lastClick = &point
	tab.resizeRemoteDesktopView(tab.viewSize)
	tab.touchpadButtonModifiers = tab.keyboardModifiers.Peek()
	tab.keyboardModifiers.Set(0)
	for _, key := range getRemoteDesktopModifiers(tab.touchpadButtonModifiers) {
		tab.sendInput(remoteDesktopInput{Kind: "key", Key: key, Down: true})
	}
	tab.sendInput(remoteDesktopInput{Kind: "mouse", X: point.X, Y: point.Y, Buttons: button})
}

// releaseRemoteTouchButton 原地松开按钮，再松开同一次按下使用的修饰键。
func (tab *remoteDesktopTab) releaseRemoteTouchButton() {
	// 1. 取消待发的松开，再将按钮和修饰键依次松开。
	if tab.cancelTapRelease != nil {
		tab.cancelTapRelease()
		tab.cancelTapRelease = nil
	}
	if tab.gesture == remoteDesktopTapWaiting {
		tab.gesture = remoteDesktopTouchConsumed
	}
	if mouse := tab.mouse; mouse.Buttons != 0 {
		tab.sendInput(remoteDesktopInput{Kind: "mouse", X: mouse.X, Y: mouse.Y, FrameSize: mouse.FrameSize})
	}
	keys := getRemoteDesktopModifiers(tab.touchpadButtonModifiers)
	for i := len(keys) - 1; i >= 0; i-- {
		tab.sendInput(remoteDesktopInput{Kind: "key", Key: keys[i]})
	}
	tab.touchpadButtonModifiers = 0
}

func (tab *remoteDesktopTab) sendRemoteTouchMouse(point ui.Point, buttons uint8) {
	if x, y, ok := tab.getRemotePoint(point.X, point.Y); ok {
		tab.sendInput(remoteDesktopInput{Kind: "mouse", X: x, Y: y, Buttons: buttons})
	}
}

func remoteDesktopDistance(a, b ui.Point) float32 {
	return float32(math.Hypot(float64(a.X-b.X), float64(a.Y-b.Y)))
}

// zoomRemoteDesktop 根据两指距离缩放，按模式跟随两指中点或鼠标。
func (tab *remoteDesktopTab) zoomRemoteDesktop(previous, position, otherPrevious, otherPosition ui.Point) {
	// 1. 算出新比例，并取缩放后画面的实际宽高。
	before, after := remoteDesktopDistance(previous, otherPrevious), remoteDesktopDistance(position, otherPosition)
	zoom := max(1, tab.zoom)
	if before > 0 {
		zoom = zoom * after / before
	}
	tab.zoomRemoteDesktopAt(zoom, ui.Point{X: (previous.X + otherPrevious.X) / 2, Y: (previous.Y + otherPrevious.Y) / 2}, ui.Point{X: (position.X + otherPosition.X) / 2, Y: (position.Y + otherPosition.Y) / 2})
}

// zoomRemoteDesktopAt 缩放本地视图，让原锚点移动到新锚点。
func (tab *remoteDesktopTab) zoomRemoteDesktopAt(next float32, before, after ui.Point) {
	zoom := max(1, tab.zoom)
	tab.zoom = min(4, max(1, next))
	if tab.touchpad && tab.touchpadCursor != nil {
		tab.centerTouchpadView()
	} else {
		view := ui.Rect{W: tab.viewSize.Width, H: tab.viewSize.Height}
		r := tab.getRemoteScreenRect(view)
		ratio := tab.zoom / zoom
		pan := func(size, offset, oldMid, newMid float32) float32 {
			return newMid - size/2 - (oldMid-size/2-offset)*ratio
		}
		tab.pan = clampRemoteDesktopPan(view.W, view.H, r.W, r.H, ui.Point{
			X: pan(view.W, tab.pan.X, before.X, after.X),
			Y: pan(view.H, tab.pan.Y, before.Y, after.Y),
		})
	}
	tab.view.Repaint()
}

// clampRemoteDesktopPan 限制平移在实际画面超出视口的范围内。
func clampRemoteDesktopPan(viewW, viewH, width, height float32, pan ui.Point) ui.Point {
	// 1. 比视口窄的轴保持居中。
	x, y := max(0, width-viewW)/2, max(0, height-viewH)/2
	return ui.Point{X: min(x, max(-x, pan.X)), Y: min(y, max(-y, pan.Y))}
}

// centerTouchpadView 放大后让鼠标尽量位于视口中央。
func (tab *remoteDesktopTab) centerTouchpadView() {
	// 1. 居中需要的平移受画面四边限制。
	view := ui.Rect{W: tab.viewSize.Width, H: tab.viewSize.Height}
	r := tab.getRemoteScreenRect(view)
	point := tab.touchpadCursor
	tab.pan = clampRemoteDesktopPan(view.W, view.H, r.W, r.H, ui.Point{
		X: r.W * (.5 - point.X/float32(tab.screen.Dx())),
		Y: r.H * (.5 - point.Y/float32(tab.screen.Dy())),
	})
	if tab.keyboardFocused.Peek() {
		tab.resizeRemoteDesktopView(tab.viewSize)
	}
}

// desktopNamedKeysyms 按 DOM KeyboardEvent.key 的名字给出功能键的 X keysym。
var desktopNamedKeysyms = map[string]uint32{
	"Enter":      0xff0d,
	"Escape":     0xff1b,
	"Tab":        0xff09,
	"Backspace":  0xff08,
	"Delete":     0xffff,
	"Insert":     0xff63,
	"Home":       0xff50,
	"End":        0xff57,
	"PageUp":     0xff55,
	"PageDown":   0xff56,
	"ArrowLeft":  0xff51,
	"ArrowUp":    0xff52,
	"ArrowRight": 0xff53,
	"ArrowDown":  0xff54,
	"F1":         0xffbe,
	"F2":         0xffbf,
	"F3":         0xffc0,
	"F4":         0xffc1,
	"F5":         0xffc2,
	"F6":         0xffc3,
	"F7":         0xffc4,
	"F8":         0xffc5,
	"F9":         0xffc6,
	"F10":        0xffc7,
	"F11":        0xffc8,
	"F12":        0xffc9,
	"Shift":      0xffe1,
	"Control":    0xffe3,
	"Alt":        0xffe9,
	"Meta":       0xffeb,
}

// getKeysym 把 面板键名 换成 X keysym：功能键查名字，单个可打印字符按码点换算。
func getKeysym(key string) (keysym uint32, ok bool) {
	// 1. 功能键查表。
	if keysym, ok = desktopNamedKeysyms[key]; ok {
		return keysym, true
	}

	// 2. 其余只接受单个可打印字符。
	characters := []rune(key)
	if len(characters) != 1 || characters[0] < 0x20 {
		return 0, false
	}
	keysym = uint32(characters[0])
	if keysym > 0xff {
		keysym |= 0x01000000
	}
	return keysym, true
}

// remoteDesktopKeyCombinations 供桌面菜单和软键盘共同使用。
var remoteDesktopKeyCombinations = []struct {
	label string
	keys  []string
}{
	{"Ctrl+Alt+Del", []string{"Control", "Alt", "Delete"}}, {"Alt+Tab", []string{"Alt", "Tab"}},
	{"Alt+F4", []string{"Alt", "F4"}}, {"Super", []string{"Meta"}}, {"Ctrl+Esc", []string{"Control", "Escape"}},
}

// sendRemoteDesktopChord 依序按下组合键，再逆序松开。
func (tab *remoteDesktopTab) sendRemoteDesktopChord(keys []string) {
	physical := tab.usesRemoteIME()
	var pressed []remoteDesktopKey
	for _, name := range keys {
		key := remoteDesktopKey{name: name}
		if physical {
			usage, _ := getRemoteDesktopKeyUsage(name)
			key = remoteDesktopKey{usage: usage}
			if usage == 0 || tab.isRemoteUsageHeld(usage) || slices.Contains(pressed, key) {
				continue
			}
		}
		pressed = append(pressed, key)
		tab.sendInput(key.input(true))
	}
	for _, key := range slices.Backward(pressed) {
		tab.sendInput(key.input(false))
	}
}

// sendRemoteDesktopKeyboardKey 消费手机按键条待用的修饰键。
func (tab *remoteDesktopTab) sendRemoteDesktopKeyboardKey(key string) {
	// 1. 只对下一个键应用修饰键。
	mods := tab.keyboardModifiers.Peek()
	tab.keyboardModifiers.Set(0)
	if tab.usesRemoteIME() {
		if usage, shift := getRemoteDesktopKeyUsage(key); usage != 0 {
			if shift {
				mods |= ui.Shift
			}
			tab.tapRemotePhysicalKey(usage, mods, false)
		}
		return
	}
	tab.sendRemoteDesktopChord(append(getRemoteDesktopModifiers(mods), key))
}

var remoteDesktopNamedUsages = map[string]ui.KeyCode{
	"Enter": ui.CodeEnter, "Escape": ui.CodeEscape, "Backspace": ui.CodeBackspace, "Tab": ui.CodeTab,
	"Delete": ui.CodeDelete, "Insert": ui.CodeInsert, "Home": ui.CodeHome, "End": ui.CodeEnd,
	"PageUp": ui.CodePageUp, "PageDown": ui.CodePageDown, "ArrowRight": ui.CodeArrowRight, "ArrowLeft": ui.CodeArrowLeft,
	"ArrowDown": ui.CodeArrowDown, "ArrowUp": ui.CodeArrowUp, "PrintScreen": ui.CodePrintScreen,
	"Control": ui.CodeControlLeft, "Shift": ui.CodeShiftLeft, "Alt": ui.CodeAltLeft, "Meta": ui.CodeSuperLeft,
}

// getRemoteDesktopKeyUsage 由按钮键名或美式布局字符查找键位和 Shift 状态。
func getRemoteDesktopKeyUsage(key string) (desktop.KeyUsage, bool) {
	if len(key) == 1 {
		for _, row := range [...]struct {
			base, shifted string
			start         ui.KeyCode
		}{
			{"abcdefghijklmnopqrstuvwxyz", "ABCDEFGHIJKLMNOPQRSTUVWXYZ", ui.CodeKeyA},
			{"1234567890", "!@#$%^&*()", ui.CodeDigit1},
			{" -=[]\\", " _+{}|", ui.CodeSpace},
			{";'`,./", ":\"~<>?", ui.CodeSemicolon},
		} {
			if i := strings.IndexByte(row.base, key[0]); i >= 0 {
				return desktop.KeyUsage(row.start) + desktop.KeyUsage(i), false
			}
			if i := strings.IndexByte(row.shifted, key[0]); i >= 0 {
				return desktop.KeyUsage(row.start) + desktop.KeyUsage(i), true
			}
		}
	}
	if n, ok := strings.CutPrefix(key, "F"); ok {
		if number, err := strconv.Atoi(n); err == nil && number >= 1 && number <= 12 {
			return desktop.KeyUsageF1 + desktop.KeyUsage(number-1), false
		}
	}
	return desktop.KeyUsage(remoteDesktopNamedUsages[key]), false
}

func (tab *remoteDesktopTab) isRemoteUsageHeld(usage desktop.KeyUsage) bool {
	for _, key := range tab.heldKeys {
		if key.usage == usage {
			return true
		}
	}
	return false
}

// tapRemotePhysicalKey 只临时改变点按所需的修饰键，再还原实际按住的键。
func (tab *remoteDesktopTab) tapRemotePhysicalKey(usage desktop.KeyUsage, mods ui.Modifiers, exactShift bool) {
	var suspended, added []desktop.KeyUsage
	if exactShift && mods&ui.Shift == 0 {
		for _, shift := range []desktop.KeyUsage{desktop.KeyUsageLeftShift, desktop.KeyUsageRightShift} {
			if tab.isRemoteUsageHeld(shift) {
				tab.sendInput(remoteDesktopKey{usage: shift}.input(false))
				suspended = append(suspended, shift)
			}
		}
	}
	for _, name := range getRemoteDesktopModifiers(mods) {
		mod := desktop.KeyUsage(remoteDesktopNamedUsages[name])
		if !tab.isRemoteUsageHeld(mod) && !tab.isRemoteUsageHeld(mod+4) {
			tab.sendInput(remoteDesktopKey{usage: mod}.input(true))
			added = append(added, mod)
		}
	}
	key := remoteDesktopKey{usage: usage}
	tab.sendInput(key.input(true))
	tab.sendInput(key.input(false))
	if tab.isRemoteUsageHeld(usage) {
		tab.sendInput(key.input(true))
	}
	for _, mod := range slices.Backward(added) {
		tab.sendInput(remoteDesktopKey{usage: mod}.input(false))
	}
	for _, mod := range suspended {
		tab.sendInput(remoteDesktopKey{usage: mod}.input(true))
	}
}

// sendRemotePhysicalText 依次点按可转换的字符，其余按原文字提交。
func (tab *remoteDesktopTab) sendRemotePhysicalText(text string) {
	pending := tab.keyboardModifiers.Peek()
	tab.keyboardModifiers.Set(0)
	var fallback strings.Builder
	flush := func() {
		if fallback.Len() == 0 {
			return
		}
		for _, key := range tab.heldKeys {
			tab.sendInput(key.input(false))
		}
		tab.sendInput(remoteDesktopInput{Kind: "text", Text: fallback.String()})
		for _, key := range tab.heldKeys {
			tab.sendInput(key.input(true))
		}
		fallback.Reset()
	}
	for _, r := range text {
		usage, shift := getRemoteDesktopKeyUsage(string(r))
		if usage == 0 {
			fallback.WriteRune(r)
			pending = 0
			continue
		}
		flush()
		if shift {
			pending |= ui.Shift
		}
		tab.tapRemotePhysicalKey(usage, pending, r != ' ')
		pending = 0
	}
	flush()
}

// getRemoteDesktopModifiers 返回待用修饰键的发送顺序。
func getRemoteDesktopModifiers(mods ui.Modifiers) []string {
	// 1. 按固定顺序加入已选的修饰键。
	var keys []string
	for _, item := range []struct {
		mod  ui.Modifiers
		name string
	}{{ui.Ctrl, "Control"}, {ui.Alt, "Alt"}, {ui.Super, "Meta"}, {ui.Shift, "Shift"}} {
		if mods&item.mod != 0 {
			keys = append(keys, item.name)
		}
	}
	return keys
}

// resizeRemoteDesktopView 保留放大比例，并在高度缩小时让最后点的位置可见。
func (tab *remoteDesktopTab) resizeRemoteDesktopView(next ui.Size) {
	// 1. 弹出辅助条或键盘时，按远端像素定位上次点击。
	tab.viewSize = next
	if tab.screen.Empty() || next.Width <= 0 || next.Height <= 0 {
		return
	}
	rect := tab.getRemoteScreenRect(ui.Rect{W: next.Width, H: next.Height})
	tab.pan = clampRemoteDesktopPan(next.Width, next.Height, rect.W, rect.H, tab.pan)
	if tab.lastClick == nil {
		return
	}
	x := rect.X + float32(tab.lastClick.X)*rect.W/float32(tab.screen.Dx())
	y := rect.Y + float32(tab.lastClick.Y)*rect.H/float32(tab.screen.Dy())
	if tab.keyboardFocused.Peek() {
		if y < 0 || y >= next.Height {
			visibleY := max(next.Height/10, min(y, next.Height*9/10))
			previous := tab.pan.Y
			tab.pan.Y += visibleY - y
			tab.pan = clampRemoteDesktopPan(next.Width, next.Height, rect.W, rect.H, tab.pan)
			y += tab.pan.Y - previous
		}
	}
	tab.caret = ui.Point{X: x, Y: y}
}
