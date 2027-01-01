package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"io"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/VaalaCat/openvaala/internal/desktopwire"

	"github.com/VaalaCat/go-desktop/codec/video"
	"github.com/VaalaCat/go-desktop/desktop"
	"github.com/VaalaCat/go-desktop/frame"
	"github.com/VaalaCat/go-desktop/media"
	"github.com/VaalaCat/go-desktop/protocol/session"
	"github.com/VaalaCat/mygo"
	kit "github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/transfer"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
)

const remoteDesktopTileSize = 256

// remoteDesktopTab 持有桌面接入及其按顺序绘制的画面。
type remoteDesktopTab struct {
	workspace         *desktopConversation
	executorID        string
	visible           bool
	generation        uint64
	attached          bool
	failureCause      *desktopwire.DesktopError
	waitingPermission bool
	videoProvider     video.Provider
	statusChanged     ui.Signal[struct{}]
	// 编码选择和统计随标签保留，不写入布局。
	encoding                 media.Codec
	decodeCodecs             []media.Codec
	offeredVideo             bool
	streamInfoOpen, viewOpen ui.Signal[bool]
	streamBytes              atomic.Uint64
	streamUpdates            uint64
	streamMode               session.VisualMode
	streamCodec              media.Codec

	screen                                  image.Rectangle
	tiles                                   []*ui.Bitmap
	previewTiles                            map[image.Rectangle]*ui.Bitmap
	canvas                                  *ui.Canvas
	canvasDirty                             bool
	canvasSequence, displayedSequence       uint64
	canvasDeliveryID                        uint32
	canvasSession                           *session.Client
	firstDesktopDraw                        func()
	canPauseVisual, awaitingVisualResume    bool
	visualPauseRequest                      uint64
	canvasResumeID, drawnResumeID, resumeID uint32
	pausedUntil                             *time.Timer
	visualResumeTimer                       *time.Timer
	view                                    ui.Element
	cursor                                  *ui.Bitmap
	cursorHardToSee                         bool
	cursorShapeID                           uint64
	cursorHotspot                           image.Point
	pointer                                 *image.Point
	separateCursor                          bool
	canResize                               ui.Signal[bool]
	displays                                ui.Signal[[]desktop.Display]
	displayModes                            ui.Signal[[]desktop.DisplayMode]
	displayID                               ui.Signal[string]
	noticeTimes                             map[string]time.Time
	remoteIMEWarned                         bool
	hostVersionMismatch                     ui.Signal[*runtimeprotocol.DesktopHostVersionMismatchParams]
	hostVersionNoticeHeight                 ui.Signal[float32]
	hostVersionNoticeDismissed              bool
	canSetOutputSize, canSetPictureLatency  bool
	canSetColorDepth                        bool
	colorDepth                              frame.ColorDepth
	remotePictureSize                       image.Point
	lastOutputSize                          remoteDesktopOutputSize
	outputSizeTimer                         func()
	viewContext                             *ui.Context
	viewScale                               float32
	outputViewSize                          ui.Size
	outputTouches                           map[uint64]struct{}
	outputMouseDown                         bool

	sendQueue       *remoteDesktopInputQueue
	cancelSession   context.CancelFunc
	readOnly        ui.Signal[bool]
	focused         bool
	clipboard       ui.Clipboard
	heldKeys        map[ui.KeyCode]remoteDesktopKey
	remoteIME       ui.Signal[bool]
	canPhysicalKeys bool
	reverseScroll   ui.Signal[bool]
	mobileKeyboard  bool
	mouse           remoteDesktopInput
	wheel           ui.Point
	scrollUnits     desktop.ScrollUnit
	scrollFrame     desktop.Event
	cancelScrollEnd func()
	pendingMove     remoteDesktopInput
	cancelMove      func()
	localPointer    *ui.Point
	preedit         string
	selection       ui.TextInputRange
	caret           ui.Point

	viewSize                ui.Size
	zoom                    float32
	pan                     ui.Point
	panBeforeKeyboard       ui.Point
	touches                 map[uint64]remoteDesktopTouch
	gesture                 remoteDesktopGesture
	touchpad                bool
	nativeTouch             bool
	touchpadCursor          *ui.Point
	touchpadButtonModifiers ui.Modifiers
	cancelTapRelease        func()

	moreOpen, presetsOpen, displayOpen, keysOpen, resolutionOpen ui.Signal[bool]
	resolutionPending, resolutionRejected                        ui.Signal[bool]
	keyboardFocused                                              ui.Signal[bool]
	keyboardModifiers                                            ui.Signal[ui.Modifiers]
	lastClick                                                    *image.Point
}

func (*remoteDesktopTab) isDesktopTab() {}

// newRemoteDesktopTab 创建默认只读的执行器桌面标签。
func newRemoteDesktopTab(w *desktopConversation, executorID string) *remoteDesktopTab {
	tab := &remoteDesktopTab{workspace: w, executorID: executorID, mobileKeyboard: isMobilePlatform()}
	tab.readOnly.Set(true)
	return tab
}

// openRemoteDesktop 选中此执行器的桌面，或添加一个新标签。
func (w *desktopConversation) openRemoteDesktop(pane *desktopPane, executorID string) {
	// 1. 查找同一执行器的桌面标签。
	for group := range w.layout.leaves {
		for i, item := range group.tabs {
			if tab, ok := item.(*remoteDesktopTab); ok && tab.executorID == executorID {
				w.selectTab(group, i)
				return
			}
		}
	}
	// 2. 添加标签并交给可见性变化触发接入。
	pane.tabs = append(pane.tabs, newRemoteDesktopTab(w, executorID))
	w.selectTab(pane, len(pane.tabs)-1)
	w.layoutChanged = true
}

// syncRemoteDesktopVisibility 按窗口、工作区、连接和分栏选择更新桌面接入。
func (d *Desktop) syncRemoteDesktopVisibility() {
	// 1. 隐藏不再显示的工作区里的桌面。
	if paused := d.pausedRemoteDesktop; paused != nil && !d.canRetainRemoteDesktop(paused) {
		d.hideRemoteDesktop(paused)
	}
	w := d.workspace
	if d.windowHidden || d.screenLocked || d.page != "" || d.getVisibleConversationOpening() != nil || w == nil || w.server != d.serverConnection || w.server == nil || w.server.connectionState != runtimeclient.ConnectionConnected || w.server.clientStopped || w.server.client == nil {
		w = nil
	}
	// 2. 切回已保留的桌面时，先取出它，再处理这次离开的桌面。
	if tab := d.pausedRemoteDesktop; tab != nil && tab.workspace == w {
		for pane := range w.layout.leaves {
			if i := pane.selectedTabIndex; i >= 0 && i < len(pane.tabs) && pane.tabs[i] == tab {
				d.pausedRemoteDesktop = nil
				tab.pausedUntil.Stop()
				tab.pausedUntil = nil
				tab.visible = true
				tab.visualPauseRequest++
				generation, request := tab.generation, tab.visualPauseRequest
				tab.visualResumeTimer = time.AfterFunc(10*time.Second, func() {
					d.window.Update(func() {
						if tab.generation == generation && tab.visualPauseRequest == request && tab.awaitingVisualResume {
							d.reconnectRemoteDesktopAfterVisualPause(tab)
						}
					})
				})
				tab.sendQueue.enqueue(remoteDesktopInput{Kind: "visualPause", VisualPauseRequest: tab.visualPauseRequest})
				tab.view.Repaint()
				break
			}
		}
	}
	if old := d.remoteDesktopWorkspace; old != nil && old != w {
		for pane := range old.layout.leaves {
			for _, item := range pane.tabs {
				if tab, ok := item.(*remoteDesktopTab); ok && tab.visible {
					d.leaveRemoteDesktop(tab)
				}
			}
		}
	}
	d.remoteDesktopWorkspace = w
	if w == nil {
		return
	}
	// 3. 为各分栏选中的桌面建立接入。
	for pane := range w.layout.leaves {
		for i, item := range pane.tabs {
			tab, ok := item.(*remoteDesktopTab)
			if !ok || tab.visible == (i == pane.selectedTabIndex) {
				continue
			}
			if tab.visible {
				d.leaveRemoteDesktop(tab)
			} else {
				tab.visible = true
				tab.touchpad = d.isTouchPlatform() && !d.preferences.DesktopDirectTouch
				d.attachRemoteDesktop(tab)
			}
		}
	}
}

// canRetainRemoteDesktop 当前窗口与服务器仍允许保留这个接入吗？
func (d *Desktop) canRetainRemoteDesktop(tab *remoteDesktopTab) bool {
	server := tab.workspace.server
	return !d.windowHidden && !d.screenLocked && server != nil && server == d.serverConnection && server.connectionState == runtimeclient.ConnectionConnected && !server.clientStopped && server.client != nil
}

// leaveRemoteDesktop 松开输入并保留最近离开的已出图会话。
func (d *Desktop) leaveRemoteDesktop(tab *remoteDesktopTab) {
	if previous := d.pausedRemoteDesktop; previous != nil && previous != tab {
		d.hideRemoteDesktop(previous)
	}
	if !d.canRetainRemoteDesktop(tab) || !tab.canPauseVisual || !tab.attached || tab.sendQueue == nil || tab.canvas == nil {
		d.hideRemoteDesktop(tab)
		return
	}
	tab.closeRemoteDesktopKeyboard()
	tab.stopOutputSizeTimer()
	tab.visible = false
	tab.stopVisualResumeTimer()
	tab.canvasDeliveryID = 0
	tab.awaitingVisualResume = true
	tab.resumeID = 0
	tab.visualPauseRequest++
	request := tab.visualPauseRequest
	tab.sendQueue.enqueue(remoteDesktopInput{Kind: "visualPause", VisualPaused: true, VisualPauseRequest: request})
	d.pausedRemoteDesktop = tab
	tab.pausedUntil = time.AfterFunc(2*time.Minute, func() {
		d.window.Update(func() {
			if d.pausedRemoteDesktop == tab && tab.visualPauseRequest == request {
				d.hideRemoteDesktop(tab)
			}
		})
	})
}

// hideRemoteDesktop 松开键鼠，隐藏画面并结束这次接入。
func (d *Desktop) hideRemoteDesktop(tab *remoteDesktopTab) {
	// 1. 松键和原有输入排在同一队列，给它们留出发送时间。
	if d.pausedRemoteDesktop == tab {
		d.pausedRemoteDesktop = nil
		tab.pausedUntil.Stop()
		tab.pausedUntil = nil
	}
	tab.canPauseVisual, tab.awaitingVisualResume = false, false
	tab.stopVisualResumeTimer()
	tab.canvasResumeID, tab.drawnResumeID, tab.resumeID = 0, 0, 0
	tab.closeRemoteDesktopKeyboard()
	tab.scrollUnits = 0
	tab.stopOutputSizeTimer()
	if queue, cancel := tab.sendQueue, tab.cancelSession; queue != nil {
		queue.finish()
		d.tasks.Go(func() {
			timer := time.NewTimer(5 * time.Second)
			defer timer.Stop()
			select {
			case <-queue.done:
			case <-timer.C:
			case <-d.ctx.Done():
			}
			cancel()
		})
	} else if tab.cancelSession != nil {
		tab.cancelSession()
	}
	// 2. 撤销旧接入，清空画面和弹层。
	tab.sendQueue, tab.cancelSession = nil, nil
	tab.canPhysicalKeys = false
	tab.canvasDeliveryID, tab.canvasSession = 0, nil
	tab.moreOpen.Set(false)
	tab.viewOpen.Set(false)
	tab.presetsOpen.Set(false)
	tab.displayOpen.Set(false)
	tab.keysOpen.Set(false)
	tab.resolutionOpen.Set(false)
	tab.resolutionPending.Set(false)
	tab.resolutionRejected.Set(false)
	tab.lastClick = nil
	tab.visible = false
	tab.generation++
	tab.attached = false
	tab.failureCause, tab.waitingPermission = nil, false
	tab.screen, tab.tiles, tab.canvas = image.Rectangle{}, nil, nil
	tab.previewTiles = nil
	tab.canvasSequence, tab.displayedSequence, tab.nativeTouch = 0, 0, false
	tab.remotePictureSize, tab.lastOutputSize = image.Point{}, remoteDesktopOutputSize{}
	tab.canSetOutputSize, tab.canSetPictureLatency, tab.canSetColorDepth = false, false, false
	tab.cursor, tab.cursorShapeID, tab.cursorHotspot, tab.pointer = nil, 0, image.Point{}, nil
	tab.localPointer, tab.touchpadCursor, tab.canvasDirty = nil, nil, false
	tab.firstDesktopDraw = nil
	tab.zoom, tab.pan = 1, ui.Point{}
	tab.canResize.Set(false)
	tab.separateCursor = false
	tab.displays.Set(nil)
	tab.displayModes.Set(nil)
	tab.displayID.Set("")
	tab.view.Repaint()
	tab.statusChanged.Notify()
}

// stopVisualResumeTimer 停止等待本次画面恢复。
func (tab *remoteDesktopTab) stopVisualResumeTimer() {
	if tab.visualResumeTimer != nil {
		tab.visualResumeTimer.Stop()
		tab.visualResumeTimer = nil
	}
}

// reconnectRemoteDesktopAfterVisualPause 放弃恢复失败的流，仍可见时重新接入。
func (d *Desktop) reconnectRemoteDesktopAfterVisualPause(tab *remoteDesktopTab) {
	visible := tab.visible
	d.hideRemoteDesktop(tab)
	if visible {
		tab.visible = true
		d.attachRemoteDesktop(tab)
	}
}

// attachRemoteDesktop 连接可见桌面，接收画面并交付操作。
func (d *Desktop) attachRemoteDesktop(tab *remoteDesktopTab) {
	d.connectRemoteDesktop(tab, false)
}

// connectRemoteDesktop 建立新接入，切换画面编码时保留旧帧。
func (d *Desktop) connectRemoteDesktop(tab *remoteDesktopTab, keepFrame bool) {
	// 1. 每次接入使用独立上下文，旧接入不能再更新本标签。
	tab.stopVisualResumeTimer()
	tab.awaitingVisualResume = false
	tab.canvasResumeID, tab.drawnResumeID, tab.resumeID = 0, 0, 0
	client, generation, executorID := tab.workspace.server.client, tab.generation, tab.executorID
	tab.offeredVideo, tab.canSetColorDepth = false, false
	if !tab.colorDepth.Valid() {
		tab.colorDepth = d.preferences.DesktopColorDepth
		if !tab.colorDepth.Valid() {
			tab.colorDepth = defaultDesktopColorDepth
		}
	}
	clear(tab.previewTiles)
	encoding, provider, colorDepth := tab.encoding, tab.videoProvider, tab.colorDepth
	if provider == nil {
		provider = newRemoteDesktopVideoDecoder()
	}
	ctx, cancel := context.WithCancel(d.ctx)
	tab.cancelSession = cancel
	tab.failureCause, tab.waitingPermission = nil, false
	tab.hostVersionMismatch.Set(nil)
	tab.statusChanged.Notify()
	d.tasks.Go(func() {
		defer cancel()
		showFailure := func(err error) {
			if ctx.Err() != nil {
				return
			}
			d.window.Update(func() {
				if tab.generation != generation {
					return
				}
				var failure *desktopwire.DesktopError
				if !errors.As(err, &failure) {
					failure = &desktopwire.DesktopError{Message: err.Error()}
				}
				switch failure.Code {
				case desktopwire.DesktopErrorEnvdMissing, desktopwire.DesktopErrorEnvironmentMissing, desktopwire.DesktopErrorPermissionRequired,
					desktopwire.DesktopErrorPasswordRejected, desktopwire.DesktopErrorVersionMismatch, desktopwire.DesktopErrorConnectFailed,
					desktopwire.DesktopErrorConnectionLost, desktopwire.DesktopErrorNotSupported:
				default:
					code := desktopwire.DesktopErrorConnectFailed
					if !tab.screen.Empty() {
						code = desktopwire.DesktopErrorConnectionLost
					}
					failure = &desktopwire.DesktopError{Code: code, Message: failure.Message}
				}
				visible := tab.visible
				d.hideRemoteDesktop(tab)
				if !visible {
					return
				}
				tab.visible, tab.failureCause = true, failure
				tab.statusChanged.Notify()
			})
		}
		// 2. 十秒还没有画面时提醒检查共享屏幕的授权窗口。
		permissionTimer := time.AfterFunc(10*time.Second, func() {
			d.window.Update(func() {
				if tab.generation == generation && tab.screen.Empty() && tab.failureCause == nil {
					tab.waitingPermission = true
					tab.statusChanged.Notify()
				}
			})
		})
		defer permissionTimer.Stop()

		// 3. 只声明能够输出 CPU 像素的解码格式。
		var codecs []media.Codec
		if provider != nil {
			probeCtx, stopProbe := context.WithTimeout(ctx, 10*time.Second)
			capabilities, _ := provider.Probe(probeCtx)
			stopProbe()
			for _, cap := range capabilities {
				if cap.Decode && !cap.NativeOnly && !slices.Contains(codecs, cap.Codec) {
					codecs = append(codecs, cap.Codec)
				}
			}
		}
		decodeCodecs := codecs
		switch encoding {
		case "":
		case "none":
			codecs = nil
		default:
			codecs = []media.Codec{encoding}
		}
		// 4. 解码失败时保留画面，只重连一次且不再声明视频。
		err := d.runRemoteDesktopSession(ctx, client, tab, generation, executorID, provider, codecs, decodeCodecs, &colorDepth, keepFrame, permissionTimer)
		if errors.Is(err, errRemoteDesktopVideoDecode) && len(codecs) != 0 && ctx.Err() == nil {
			d.window.Update(func() {
				if tab.generation == generation {
					tab.canSetColorDepth = false
					tab.resolutionPending.Set(false)
					tab.resolutionOpen.Set(false)
					tab.sendQueue = nil
					tab.closeRemoteDesktopKeyboard()
					tab.canResize.Set(false)
					tab.displays.Set(nil)
					tab.displayModes.Set(nil)
					tab.displayID.Set("")
					tab.hostVersionMismatch.Set(nil)
					clear(tab.previewTiles)
					tab.cursor, tab.cursorShapeID, tab.cursorHotspot, tab.pointer = nil, 0, image.Point{}, nil
					tab.touchpadCursor = nil
					tab.statusChanged.Notify()
					tab.view.Repaint()
				}
			})
			err = d.runRemoteDesktopSession(ctx, client, tab, generation, executorID, provider, nil, decodeCodecs, &colorDepth, true, permissionTimer)
		}
		if err != nil {
			showFailure(err)
		}
	})
}

// runRemoteDesktopSession 建立一次接入并管理同一条流上的画面和输入。
func (d *Desktop) runRemoteDesktopSession(ctx context.Context, client runtimeclient.Client, tab *remoteDesktopTab, generation uint64, executorID string, provider video.Provider, codecs, decodeCodecs []media.Codec, colorDepth *frame.ColorDepth, keepFrame bool, permissionTimer *time.Timer) (sessionErr error) {
	// 1. 建立独立的桌面流，等远端完成握手。
	parentCtx := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	startup := time.Now()
	logger := telemetry.GetLogger(d.ctx)
	var desktopID string
	var sequence uint64
	var mode session.VisualMode
	defer func() {
		if sessionErr != nil && parentCtx.Err() == nil && !errors.Is(sessionErr, context.Canceled) && !errors.Is(sessionErr, io.EOF) && !errors.Is(sessionErr, session.ErrClosed) {
			logger.Warn("desktop viewer session ended", "executor", executorID, "desktop_id", desktopID, "visual_mode", mode, "visual_sequence", sequence, "error", sessionErr)
		}
	}()
	var startupStage atomic.Int32
	startupStages := [...]string{"attach", "handshake", "first_frame", "draw", "done"}
	slowStartup := time.AfterFunc(10*time.Second, func() {
		if stage := startupStage.Load(); ctx.Err() == nil && stage < 4 {
			logger.Info("desktop startup waiting", "client", "native", "stage", startupStages[stage], "elapsed_ms", time.Since(startup).Milliseconds())
		}
	})
	defer slowStartup.Stop()
	attachCtx, stopAttach := context.WithTimeout(ctx, 120*time.Second)
	attachment, err := client.AttachDesktop(attachCtx, executorID, &tab.streamBytes)
	stopAttach()
	if err != nil {
		return err
	}
	desktopID = attachment.DesktopID
	attachedAfter := time.Since(startup)
	startupStage.Store(1)
	attachment.Control = remoteDesktopCountedStream{attachment.Control, &tab.streamBytes}
	peer, err := session.ConnectLanes(ctx, attachment.Lanes, session.ClientConfig{
		TrustedStream: true, HandshakeTimeout: 120 * time.Second, VideoCodecs: codecs,
		PictureWindow: 8, PictureBytesTarget: 256 << 10,
		Requested: session.FeatureFrames | session.FeatureInput | session.FeaturePhysicalKeys | session.FeatureTypeText | session.FeatureClipboard |
			session.FeatureCursor | session.FeatureResize | session.FeatureHybridVisual | session.FeatureVisualRaster | session.FeatureRegionVisual |
			session.FeatureDisplays | session.FeatureDisplayManagement | session.FeatureTouch |
			session.FeatureOutputSize | session.FeaturePictureLatency | session.FeatureColorDepth | session.FeatureVisualPause | session.FeatureRasterAfterVideo,
	})
	if err != nil {
		return err
	}
	handshakeAfter := time.Since(startup)
	startupStage.Store(2)

	// 2. 请求首帧前应用标签的颜色档位。
	features := peer.Features()
	if *colorDepth != frame.ColorDepthOriginal && features.Has(session.FeatureColorDepth) {
		setup, stopSetup := context.WithTimeout(ctx, 120*time.Second)
		err := peer.SetColorDepth(setup, *colorDepth)
		stopSetup()
		if err != nil {
			_ = peer.Close()
			return err
		}
	}

	// 3. 声明本标签的输入队列；输入、操作失败和远端状态各自持续读取。
	queue := &remoteDesktopInputQueue{wake: make(chan struct{}, 1), done: make(chan struct{}), imageOnlyClipboard: tab.mobileKeyboard}
	attachControls := func() {
		if tab.generation == generation {
			tab.sendQueue = queue
			tab.remoteIMEWarned = false
			tab.canPhysicalKeys = features.Has(session.FeaturePhysicalKeys)
			tab.remoteIME.Set(d.preferences.DesktopRemoteIME)
			tab.reverseScroll.Set(d.preferences.DesktopReverseScroll)
			tab.decodeCodecs = decodeCodecs
			tab.offeredVideo = tab.offeredVideo || peer.VideoCodec() != ""
			tab.attached = true
			tab.canResize.Set(features.Has(session.FeatureResize))
			tab.separateCursor = features.Has(session.FeatureCursor)
			tab.nativeTouch = features.Has(session.FeatureTouch)
			tab.scrollUnits = peer.ScrollCapabilities()
			tab.canSetOutputSize = features.Has(session.FeatureOutputSize)
			tab.canSetPictureLatency = features.Has(session.FeaturePictureLatency)
			tab.lastOutputSize = remoteDesktopOutputSize{}
			d.sendRemoteDesktopQuality(tab)
			tab.canSetColorDepth = features.Has(session.FeatureColorDepth)
			tab.canPauseVisual = features.Has(session.FeatureVisualPause)
			tab.statusChanged.Notify()
			d.warnRemoteIME(tab)
		}
	}
	if !keepFrame {
		d.window.Update(attachControls)
	}

	// 文案由窗口线程读取已选语言，后台只转发提示键。
	showInputNotice := func(notice string) {
		if ctx.Err() == nil {
			d.window.Update(func() {
				if ctx.Err() == nil && tab.sendQueue == queue {
					d.showRemoteDesktopNotice(tab, notice)
				}
			})
		}
	}
	var tasks sync.WaitGroup
	tasks.Go(func() {
		select {
		case mismatch := <-attachment.HostVersionMismatch:
			d.window.Update(func() {
				if ctx.Err() == nil && tab.generation == generation && !tab.hostVersionNoticeDismissed {
					tab.hostVersionMismatch.Set(&mismatch)
				}
			})
		case <-ctx.Done():
		}
	})
	if features.Has(session.FeatureTouch) {
		queue.digitizerWake = make(chan struct{}, 1)
		tasks.Go(func() { queue.runDigitizer(ctx, peer) })
	}
	tasks.Go(func() {
		defer close(queue.done)
		var displays []desktop.Display
		var displayID string
		for {
			input, ok := queue.next(ctx)
			if !ok {
				return
			}
			if input.Kind == "visualPause" {
				id, err := peer.SetVisualPaused(ctx, input.VisualPaused)
				d.window.Update(func() {
					if tab.generation != generation || tab.visualPauseRequest != input.VisualPauseRequest {
						return
					}
					if err != nil {
						d.reconnectRemoteDesktopAfterVisualPause(tab)
					} else if !input.VisualPaused {
						tab.resumeID = id
						if tab.drawnResumeID == id {
							tab.awaitingVisualResume = false
							tab.stopVisualResumeTimer()
						}
					}
				})
				continue
			}
			notice := "desktop.inputRejected"
			switch input.Kind {
			case "colorDepth":
				*colorDepth = input.ColorDepth
			case "displays":
				displays, _ = peer.ListDisplays(ctx)
				// 多屏时只在切换确认后记录选中项。
				if len(displays) == 1 {
					displayID = displays[0].ID
				}
			case "switchDisplay":
				notice = "desktop.displayRejected"
			case "displayMode", "resize", "customResize":
				notice = "desktop.resolutionRejected"
			}
			var sendingImage *time.Timer
			if input.PasteImage != nil {
				sendingImage = time.AfterFunc(500*time.Millisecond, func() { showInputNotice("desktop.clipboardSendingImage") })
			}
			err := input.write(ctx, peer, queue)
			if sendingImage != nil {
				sendingImage.Stop()
			}
			if input.Kind == "customResize" || (err != nil && (input.Kind == "switchDisplay" || input.Kind == "displayMode" || input.Kind == "resize")) {
				d.window.Update(func() {
					if tab.sendQueue != queue {
						return
					}
					if input.Kind == "customResize" {
						tab.resolutionPending.Set(false)
						if tab.resolutionOpen.Peek() {
							tab.resolutionRejected.Set(err != nil)
							if err == nil {
								tab.resolutionOpen.Set(false)
							}
							return
						}
					}
					if err != nil && input.Kind != "customResize" && ctx.Err() == nil {
						d.showRemoteDesktopNotice(tab, notice)
					}
				})
				if err != nil {
					continue
				}
			}
			if err != nil {
				switch {
				case errors.Is(err, errDesktopClipboardTooLarge):
					notice = "desktop.clipboardImageTooLarge"
				case errors.Is(err, errDesktopClipboardFile):
					notice = "desktop.clipboardFilesUnsupported"
				case errors.Is(err, errDesktopClipboardRead):
					notice = "desktop.clipboardReadFailed"
				case errors.Is(err, errRemoteDesktopClipboard):
					notice = "desktop.clipboardRejected"
					if input.PasteImage != nil {
						notice = "desktop.clipboardImageSendFailed"
					}
				}
				showInputNotice(notice)
				continue
			}
			if input.Kind == "switchDisplay" {
				displayID = input.DisplayID
			}
			if input.Kind == "displays" || input.Kind == "switchDisplay" || input.Kind == "displayMode" || (input.Kind == "resize" || input.Kind == "customResize") {
				if input.Kind != "displays" {
					d.window.Update(func() {
						if tab.sendQueue == queue {
							tab.displayModes.Set(nil)
						}
					})
				}
				var modes []desktop.DisplayMode
				if displayID != "" && features.Has(session.FeatureDisplayManagement) {
					modes, _ = peer.DisplayModes(ctx, displayID)
				}
				display := displayID
				d.window.Update(func() {
					if tab.sendQueue == queue {
						tab.displayID.Set(display)
						tab.displayModes.Set(modes)
						if input.Kind == "displays" && features.Has(session.FeatureDisplayManagement) {
							tab.displays.Set(displays)
						}
					}
				})
			}
		}
	})
	tasks.Go(func() {
		for err := range peer.InputErrors() {
			if errors.Is(err, desktop.ErrStaleInputGeometry) {
				queue.rejectTouchGeometry()
				continue
			}
			showInputNotice("desktop.inputRejected")
		}
	})
	tasks.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-peer.ClipboardUpdates():
				clip, err := peer.Clipboard(ctx)
				if err == nil && queue.receiveClipboard(clip.Content) {
					d.window.Update(func() {
						if tab.sendQueue != queue || !tab.focused {
							return
						}
						content := clip.Content
						var formats []transfer.Representation
						if len(content.PNG) != 0 {
							formats = append(formats, transfer.Bytes(transfer.PNG, content.PNG))
							// 手机宿主只能保留一种表示；有图时保留图片。
							if tab.mobileKeyboard {
								content.Text = ""
							}
						}
						if len(formats) == 0 {
							tab.clipboard.SetText(content.Text)
							return
						}
						if content.Text != "" {
							formats = append(formats, transfer.Bytes(transfer.Text, []byte(content.Text)))
						}
						tab.clipboard.SetData(transfer.New(transfer.NewItem(formats...)))
					})
				}
			case <-peer.CursorUpdates():
				cursor, err := peer.Cursor(ctx)
				if err == nil {
					d.window.Update(func() {
						if tab.sendQueue != queue {
							return
						}
						tab.pointer = nil
						if cursor.Visible {
							tab.pointer = &cursor.Position
						}
						if cursor.ShapeID != tab.cursorShapeID || tab.cursor == nil && cursor.Shape != nil {
							tab.cursorShapeID, tab.cursorHotspot = cursor.ShapeID, cursor.Hotspot
							tab.cursor = nil
							if cursor.Shape != nil {
								tab.cursor = ui.NewBitmap(cursor.Shape)
								tab.cursorHardToSee = isRemoteDesktopCursorHardToSee(cursor.Shape)
							}
						}
						tab.view.Repaint()
					})
				}
			}
		}
	})
	defer func() { cancel(); _ = peer.Close(); tasks.Wait() }()

	// 4. 顺序合成画面；窗口线程收下当前变化后才取下一帧。
	var decoder *session.CodecDecoder
	if len(codecs) != 0 && peer.VideoCodec() != "" {
		decoder = &session.CodecDecoder{Provider: provider}
		defer decoder.Close()
	}
	var screen *image.RGBA
	for {
		visual, err := peer.NextVisual(ctx)
		if err != nil {
			return err
		}
		bounds := image.Rectangle{Max: visual.Size()}
		var preview map[image.Rectangle]image.Image
		if visual.Preview != nil {
			preview = make(map[image.Rectangle]image.Image, len(visual.Preview.Rects))
			for _, tile := range visual.Preview.Rects {
				if pixels, err := tile.Decode(); err == nil {
					preview[tile.Rect] = pixels
				}
			}
		}
		if visual.Mode == session.VisualPreview {
			d.window.Update(func() {
				if tab.generation == generation && tab.screen == bounds {
					tab.updateRemoteDesktopPreview(visual.Preview, preview)
					tab.view.Repaint()
				}
			})
			continue
		}
		if visual.Mode == session.VisualUnchanged {
			d.window.Update(func() {
				if tab.generation == generation {
					tab.canvasResumeID = visual.ResumeID
					tab.view.Repaint()
				}
			})
			continue
		}
		var firstDraw func()
		if sequence == 0 {
			received := visual.ReceivedAt
			if received.IsZero() {
				received = time.Now()
			}
			startupStage.Store(3)
			firstDraw = func() {
				startupStage.Store(4)
				slowStartup.Stop()
				logger.Debug("desktop startup complete", "client", "native", "desktop_id", attachment.DesktopID,
					"attach_ms", attachedAfter.Milliseconds(), "handshake_ms", handshakeAfter.Milliseconds(),
					"first_frame_ms", received.Sub(startup).Milliseconds(), "draw_ms", time.Since(startup).Milliseconds())
			}
		}
		resized := screen == nil || screen.Bounds() != bounds
		if visual.Mode == session.VisualLossless || visual.Mode == session.VisualRegion {
			sameBaseline := visual.Frame.DamageBase == sequence && (mode == session.VisualLossless || visual.Mode == session.VisualRegion && mode == session.VisualRegion)
			visual.Reset = visual.Reset || !sameBaseline
		}
		var damage []image.Rectangle
		screen, damage, err = drawRemoteDesktopVisual(ctx, screen, visual, decoder)
		if err != nil {
			return err
		}
		columns := (bounds.Dx() + remoteDesktopTileSize - 1) / remoteDesktopTileSize
		rows := (bounds.Dy() + remoteDesktopTileSize - 1) / remoteDesktopTileSize
		changed := make(map[int]*image.RGBA)
		for _, area := range damage {
			for y := area.Min.Y / remoteDesktopTileSize; y*remoteDesktopTileSize < area.Max.Y; y++ {
				for x := area.Min.X / remoteDesktopTileSize; x*remoteDesktopTileSize < area.Max.X; x++ {
					i := y*columns + x
					if _, ok := changed[i]; ok {
						continue
					}
					origin := image.Pt(x*remoteDesktopTileSize, y*remoteDesktopTileSize)
					tile := image.Rectangle{Min: origin, Max: origin.Add(image.Pt(remoteDesktopTileSize, remoteDesktopTileSize))}.Intersect(bounds)
					pixels := image.NewRGBA(image.Rectangle{Max: tile.Size()})
					draw.Draw(pixels, pixels.Bounds(), screen, origin, draw.Src)
					changed[i] = pixels
				}
			}
		}
		presented := make(chan struct{})
		d.window.Update(func() {
			defer close(presented)
			if tab.generation != generation {
				return
			}
			if firstDraw != nil {
				tab.firstDesktopDraw = firstDraw
			}
			if tab.waitingPermission {
				tab.waitingPermission = false
				tab.statusChanged.Notify()
			}
			if resized {
				clear(tab.previewTiles)
				tab.displayedSequence = 0
				if !tab.screen.Empty() {
					// 保留光标与点击锚点在画面中的相对位置。
					sx, sy := float32(bounds.Dx())/float32(tab.screen.Dx()), float32(bounds.Dy())/float32(tab.screen.Dy())
					if p := tab.touchpadCursor; p != nil {
						p.X, p.Y = p.X*sx, p.Y*sy
					}
					for _, p := range []*image.Point{tab.lastClick, tab.pointer} {
						if p != nil {
							p.X, p.Y = int(float32(p.X)*sx), int(float32(p.Y)*sy)
						}
					}
				}
				tab.screen = bounds
				tab.tiles = make([]*ui.Bitmap, columns*rows)
				tab.canvas = ui.NewCanvas(bounds.Dx(), bounds.Dy())
				tab.statusChanged.Notify()
			}
			tab.updateRemoteDesktopPreview(visual.Preview, preview)
			for i, pixels := range changed {
				if tab.tiles[i] == nil {
					tab.tiles[i] = ui.NewBitmap(pixels)
				} else {
					tab.tiles[i].Update(pixels)
				}
			}
			if keepFrame && sequence == 0 {
				attachControls()
			}
			tab.streamMode, tab.streamCodec = visual.Mode, visual.Video.Codec
			if visual.Mode == session.VisualRaster && !slices.ContainsFunc(visual.Raster.Rects, func(tile session.RasterRect) bool {
				return tile.Codec == session.RasterJPEG
			}) {
				tab.streamMode = session.VisualLossless
			}
			tab.canvasDirty = tab.canvasDirty || len(changed) != 0
			tab.canvasSequence = visual.Sequence()
			if tab.visible {
				tab.canvasDeliveryID, tab.canvasSession = visual.DeliveryID, peer
			}
			tab.canvasResumeID = visual.ResumeID
			previousPictureSize := tab.remotePictureSize
			if tab.lastOutputSize == (remoteDesktopOutputSize{}) || tab.lastOutputSize == (remoteDesktopOutputSize{percent: 100}) {
				tab.remotePictureSize = bounds.Size()
			} else if resized && tab.remotePictureSize != (image.Point{}) {
				viewport, err := frame.NewScaledViewport(tab.remotePictureSize, tab.lastOutputSize.percent, tab.lastOutputSize.limit)
				if err != nil || viewport.Output != bounds.Size() {
					tab.remotePictureSize = image.Point{}
				}
			}
			if tab.remotePictureSize != previousPictureSize {
				tab.statusChanged.Notify()
			}
			if sequence == 0 {
				d.updateRemoteDesktopOutputSize(tab, true)
			}
			tab.view.Repaint()
		})
		select {
		case <-presented:
		case <-ctx.Done():
			return ctx.Err()
		}
		if sequence == 0 && features.Has(session.FeatureDisplays) {
			queue.enqueue(remoteDesktopInput{Kind: "displays"})
		}
		permissionTimer.Stop()
		mode, sequence = visual.Mode, visual.Sequence()
	}
}

// updateRemoteDesktopPreview 应用解码后的透明上层变更，不修改清晰画面。
func (tab *remoteDesktopTab) updateRemoteDesktopPreview(update *session.PreviewUpdate, pixels map[image.Rectangle]image.Image) {
	if update == nil {
		return
	}
	if update.Reset {
		clear(tab.previewTiles)
	}
	for _, area := range update.Clear {
		delete(tab.previewTiles, area)
	}
	if len(pixels) > 0 && tab.previewTiles == nil {
		tab.previewTiles = make(map[image.Rectangle]*ui.Bitmap)
	}
	for area, tile := range pixels {
		tab.previewTiles[area] = ui.NewBitmap(tile)
	}
}

var errRemoteDesktopVideoDecode = errors.New("desktop video decode failed")

// drawRemoteDesktopVisual 合成一条更新到 App 自有的画面，不写 Session 的无损基线。
func drawRemoteDesktopVisual(ctx context.Context, screen *image.RGBA, update session.VisualUpdate, decoder *session.CodecDecoder) (*image.RGBA, []image.Rectangle, error) {
	// 1. 先解码视频；解码失败时保留已显示的画面。
	bounds := image.Rectangle{Max: update.Size()}
	var picture *video.Picture
	if update.Mode == session.VisualVideo || update.Mode == session.VisualRegion {
		if decoder == nil {
			return screen, nil, errRemoteDesktopVideoDecode
		}
		var err error
		picture, err = decoder.Decode(ctx, update.Video)
		if err != nil {
			return screen, nil, fmt.Errorf("%w: %w", errRemoteDesktopVideoDecode, err)
		}
		defer picture.Close()
	}
	if update.Mode == session.VisualRaster {
		// 2. JPEG 和 PNG 分块只覆盖已有画面的指定区域。
		if screen == nil || screen.Bounds() != bounds {
			return screen, nil, session.ErrProtocol
		}
		damage := make([]image.Rectangle, 0, len(update.Raster.Rects))
		for _, tile := range update.Raster.Rects {
			pixels, err := tile.Decode()
			if err != nil {
				return screen, nil, err
			}
			draw.Draw(screen, tile.Rect, pixels, image.Point{}, draw.Src)
			damage = append(damage, tile.Rect)
		}
		return screen, damage, nil
	}

	// 3. 无损帧写变化区域或补齐整屏；视频覆盖整屏或无损底图上的指定区域。
	resized := screen == nil || screen.Bounds() != bounds
	if resized {
		screen = image.NewRGBA(bounds)
	}
	damage := []image.Rectangle{bounds}
	switch update.Mode {
	case session.VisualLossless, session.VisualRegion:
		partial := !resized && !update.Reset && update.Frame.Damage != nil
		if partial {
			damage = update.Frame.Damage
		}
		for _, area := range damage {
			copyRemoteDesktopPixels(screen, area, update.Frame.Buffer, area.Min)
		}
		if update.Mode == session.VisualRegion {
			copyRemoteDesktopPixels(screen, update.Region, picture.Buffer, image.Point{})
			if partial {
				damage = append(slices.Clone(damage), update.Region)
			}
		}
	case session.VisualVideo:
		copyRemoteDesktopPixels(screen, bounds, picture.Buffer, image.Point{})
	default:
		return screen, nil, session.ErrProtocol
	}
	return screen, damage, nil
}

// copyRemoteDesktopPixels 将 BGRA 行复制到窗口使用的 RGBA 画面。
func copyRemoteDesktopPixels(screen *image.RGBA, area image.Rectangle, pixels *frame.Buffer, origin image.Point) {
	// 1. 逐行复制可见像素并交换两个色彩通道。
	for row := range area.Dy() {
		src := pixels.Row(origin.Y+row, origin.X, area.Dx())
		offset := screen.PixOffset(area.Min.X, area.Min.Y+row)
		dst := screen.Pix[offset:][:len(src)]
		for j := 0; j < len(src); j += 4 {
			dst[j], dst[j+1], dst[j+2], dst[j+3] = src[j+2], src[j+1], src[j], 255
		}
	}
}

// openDesktopInstallTerminal 在桌面所属的 Executor 上预填一条命令，不执行。
func (d *Desktop) openDesktopInstallTerminal(tab *remoteDesktopTab, pane *desktopPane, command string) {
	// 1. 只向新终端提交单行文本，禁止可直接执行的控制字符。
	command = strings.TrimSpace(command)
	if command == "" || strings.ContainsFunc(command, unicode.IsControl) || tab.workspace.record.ID == "" {
		return
	}
	workspace := tab.workspace
	terminal := newTerminalTab(workspace, tab.executorID, "")
	terminal.initialInput, terminal.focusRequested = command, true
	pane.tabs = append(pane.tabs, terminal)
	workspace.layoutChanged = true
	workspace.selectTab(pane, len(pane.tabs)-1)
	d.startTerminal(terminal)
}

// remoteDesktopView 显示连接状态或等比居中的桌面。
func (d *Desktop) remoteDesktopView(tab *remoteDesktopTab) {
	// 1. 故障和正在连接的提示不随画面变化重建。
	t := kit.GetTheme()
	viewContext := ui.Current()
	executor := tab.executorID
	canPrepareCommand := func() bool {
		return slices.ContainsFunc(tab.workspace.server.executors, func(item conversation.ExecutorDetails) bool {
			return item.ID == executor && slices.Contains(item.Capabilities, defs.ExecutorCapabilityTerminal)
		})
	}
	prepareCommand := func(command string, canOpenTerminal bool) {
		if !canOpenTerminal {
			viewContext.WriteClipboard(command)
			d.showSuccess(d.t("executor.envd.copied"), "")
			return
		}
		for pane := range tab.workspace.layout.leaves {
			if slices.Contains(pane.tabs, desktopTab(tab)) {
				d.openDesktopInstallTerminal(tab, pane, command)
				return
			}
		}
	}
	ui.DynamicOn(func() string {
		tab.statusChanged.Get()
		d.connectionChanged.Get()
		if tab.workspace != nil && tab.workspace.server != nil && tab.workspace.server.isDisconnected() {
			return ""
		}
		if tab.failureCause != nil {
			return string(tab.failureCause.Code)
		}
		if tab.waitingPermission {
			return "desktop.checkCapturePermission"
		}
		if tab.attached {
			return ""
		}
		if tab.visible {
			return "desktop.connecting"
		}
		return "desktop.disconnected"
	}, func(status string) {
		if status == "" {
			return
		}
		ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Grow(1), s.MinWidth(0), s.Gap(t.Space(2)), s.Padding(t.Space(3))).Children(func() {
			failure := tab.failureCause
			if failure == nil {
				t.TextRole(ui.Text(d.t(status)).Style(s.TextColor(t.Colors.TextSecondary), s.TextAlign(s.Center)), kit.TextUI)
				return
			}
			var title, hint, install string
			retry := d.t("retry")
			command := strings.TrimSpace(failure.InstallCommand)
			switch failure.Code {
			case desktopwire.DesktopErrorEnvdMissing:
				title, install = "desktop.envdMissing", "desktop.installHost"
			case desktopwire.DesktopErrorEnvironmentMissing:
				title, install = "desktop.environmentMissing", "desktop.installEnvironment"
			case desktopwire.DesktopErrorPermissionRequired:
				title, hint = "desktop.permissionRequired", d.t("desktop.permissionRequiredHint")
			case desktopwire.DesktopErrorPasswordRejected:
				title, hint = "desktop.passwordRejected", d.t("desktop.passwordRejectedHint")
			case desktopwire.DesktopErrorVersionMismatch:
				title, hint = "desktop.versionMismatch", d.t("desktop.versionMismatchHint")
			case desktopwire.DesktopErrorConnectionLost:
				title, retry = "desktop.connectionLost", d.t("desktop.reconnect")
			case desktopwire.DesktopErrorNotSupported:
				title, hint = "desktop.notSupported", d.t("desktop.notSupportedHint")
			default:
				title, hint = "desktop.connectFailed", d.t("desktop.connectFailedHint")
			}
			if command == "" || strings.ContainsFunc(command, unicode.IsControl) {
				install = ""
			}
			canOpenTerminal := canPrepareCommand()
			if install != "" {
				hint = fmt.Sprintf(d.t("desktop.installHint"), executor)
				if !canOpenTerminal {
					install = "desktop.copyInstallCommand"
					hint = fmt.Sprintf(d.t("desktop.copyInstallHint"), executor)
				}
			}
			ui.Column().Style(s.Align(s.Center), s.MinWidth(0), s.Gap(t.Space(1))).Children(func() {
				t.TextRole(ui.Text(fmt.Sprintf(d.t(title), executor)).Style(s.TextAlign(s.Center), s.MinWidth(0)), kit.TextHeading3)
				if hint != "" {
					t.TextRole(ui.Text(hint).Style(s.TextColor(t.Colors.TextSecondary), s.TextAlign(s.Center), s.MinWidth(0)), kit.TextUI)
				}
			})
			if failure.Message != "" {
				t.TextRole(ui.Text(failure.Message).Selectable().Style(s.TextColor(t.Colors.TextTertiary), s.TextAlign(s.Center), s.MinWidth(0), s.BreakAll(true), s.MarginY(t.Space(1))), kit.TextCaption)
			}
			openSettings := goruntime.GOOS == "darwin" && failure.Code == desktopwire.DesktopErrorPermissionRequired && executor == defs.LocalExecutorID && tab.workspace.server.profileID == localServerID
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Wrap(true), s.Reverse(true), s.Justify(s.Center), s.Align(s.Center), s.Gap(t.Space(2))).Children(func() {
				if install == "" && !openSettings {
					kit.PrimaryButton(retry).OnClick(func() { d.attachRemoteDesktop(tab) })
					return
				}
				if openSettings {
					kit.PrimaryButton(d.t("desktop.openSystemSettings")).OnClick(func() {
						if err := mygo.Shell.OpenExternal("x-apple.systempreferences:com.apple.preference.security?Privacy"); err != nil {
							d.showFailure(err)
						}
					})
				} else {
					kit.PrimaryButton(d.t(install)).OnClick(func() { prepareCommand(command, canOpenTerminal) })
				}
				ui.Box().Style(s.Background(t.Colors.Raised), s.BorderWidth(1), s.BorderColor(t.Colors.Border), s.Radius(t.Metrics.Radius)).Children(func() {
					kit.Button(retry).OnClick(func() { d.attachRemoteDesktop(tab) })
				})
			})
		})
	})
	// 2. 在画面上接收焦点、指针和输入法。
	c := ui.Current()
	view := ui.Box().Key("remote-desktop-screen").Label(fmt.Sprintf(d.t("desktop.canvas"), executor)).
		Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Overflow(s.Clip), s.Cursor(func() s.CursorShape {
			if tab.readOnly.Get() {
				return s.CursorDefault
			}
			return s.CursorNone
		})).
		Hidden(func() bool {
			tab.statusChanged.Get()
			return !tab.attached || tab.waitingPermission
		}).FocusRing(false)
	tab.view, tab.clipboard = view, c.Clipboard()
	ui.Watch(tab.readOnly.Get, func(_, _ bool) { view.Repaint() })
	active := c.WindowActive()
	ui.Effect(func() {
		focused, windowActive := view.Focused(), active.Get()
		if tab.focused && !(focused && windowActive) || !windowActive && (tab.nativeTouch || tab.touchpad && (len(tab.touches) != 0 || tab.cancelTapRelease != nil)) {
			tab.releaseInputs()
			clear(tab.outputTouches)
			tab.outputMouseDown = false
			d.updateRemoteDesktopOutputSize(tab, false)
		}
		tab.focused = focused && windowActive
	})
	size := view.Size()
	ui.Watch(size.Get, func(next, _ ui.Size) {
		tab.resizeRemoteDesktopView(next)
		if !tab.keyboardFocused.Peek() {
			tab.outputViewSize = next
			d.updateRemoteDesktopOutputSize(tab, false)
		}
	})
	ui.Watch(c.Scale().Get, func(next, _ float32) {
		tab.viewScale = next
		d.updateRemoteDesktopOutputSize(tab, false)
	})
	tab.viewSize = size.Peek()
	tab.viewContext, tab.viewScale, tab.outputViewSize = c, c.Scale().Peek(), tab.viewSize
	ui.OnCleanup(func() {
		if tab.view == view {
			tab.stopOutputSizeTimer()
			tab.viewContext = nil
			clear(tab.outputTouches)
			tab.outputMouseDown = false
			tab.releaseInputs()
			tab.focused, tab.localPointer = false, nil
			tab.view, tab.clipboard = ui.Element{}, ui.Clipboard{}
		}
	})
	if d.isTouchPlatform() {
		view.KeepFocus().FocusBind(&tab.keyboardFocused, true)
		ui.Watch(tab.keyboardFocused.Get, func(focused, _ bool) {
			if focused {
				tab.panBeforeKeyboard = tab.pan
				return
			}
			tab.keyboardModifiers.Set(0)
			tab.releaseInputs()
			if tab.attached {
				tab.pan = tab.panBeforeKeyboard
				view.Repaint()
			}
		})
	}
	view.TextInputClient(tab).OnPointer(func(event ui.PointerEvent) {
		if event.Pointer != ui.PointerTouch && event.Kind != ui.PointerMove {
			tab.outputMouseDown = event.Kind == ui.PointerPress
		}
		tab.handleRemotePointer(c, event)
		if !tab.outputMouseDown && event.Kind != ui.PointerMove {
			d.updateRemoteDesktopOutputSize(tab, false)
		}
	}).OnPointerMove(func(x, y float32) {
		tab.handleRemotePointer(c, ui.PointerEvent{Kind: ui.PointerMove, X: x, Y: y})
	}).OnHover(func(in bool) {
		if !in {
			tab.localPointer = nil
			view.Repaint()
		}
	}).OnScroll(func(event ui.ScrollEvent) bool {
		if len(tab.touches) != 0 {
			return true
		}
		if tab.handleRemoteDesktopScroll(event) {
			d.updateRemoteDesktopOutputSize(tab, false)
			return true
		}
		return false
	}).OnKey(func(event ui.KeyEvent) bool {
		return tab.handleRemoteKey(event, false)
	}).OnKeyUp(func(event ui.KeyEvent) bool {
		return tab.handleRemoteKey(event, true)
	}).OnTouch(func(event ui.Touch) {
		if event.Phase == ui.TouchBegan {
			if tab.outputTouches == nil {
				tab.outputTouches = make(map[uint64]struct{})
			}
			tab.outputTouches[event.ID] = struct{}{}
		} else if event.Phase == ui.TouchCanceled {
			clear(tab.outputTouches)
		} else if event.Phase == ui.TouchEnded {
			delete(tab.outputTouches, event.ID)
		}
		tab.handleRemoteTouch(c, event, c.Now())
		d.updateRemoteDesktopOutputSize(tab, false)
	})
	d.remoteDesktopDialogs(tab)
	view.Children(func() {
		gap := t.Space(2)
		ui.Column().Style(s.Position(s.Absolute), s.Left(gap), s.Right(gap), s.Top(gap), s.Align(s.End), s.Gap(gap)).PassThrough(true).Children(func() {
			ui.DynamicOn(tab.hostVersionMismatch.Get, func(mismatch *runtimeprotocol.DesktopHostVersionMismatchParams) {
				if mismatch == nil {
					return
				}
				command := mismatch.UpgradeCommand
				message, action := d.t("desktop.hostVersionManual"), ""
				canOpenTerminal := canPrepareCommand()
				if command != "" && !strings.ContainsFunc(command, unicode.IsControl) {
					message, action = fmt.Sprintf(d.t("desktop.hostVersionNotice"), executor), "desktop.copyUpgradeCommand"
					if canOpenTerminal {
						action = "desktop.upgradeHost"
					}
				}
				notice := ui.Row().Style(s.MinWidth(0), s.Padding(t.Space(1), gap), s.Gap(gap), s.Align(s.Start), s.Background(t.Colors.Raised), s.BorderWidth(1), s.BorderColor(t.Colors.Border)).PassThrough(true)
				noticeSize := notice.Size()
				ui.Effect(func() { tab.hostVersionNoticeHeight.Set(noticeSize.Get().Height + gap) })
				notice.Children(func() {
					textInset := (t.Metrics.ControlHeight - t.Typography.UILineHeight) / 2
					ui.Row().Style(s.Shrink(1), s.MinWidth(0), s.Wrap(true), s.Gap(gap), s.Align(s.Start)).PassThrough(true).Children(func() {
						t.TextRole(ui.Text(message).Style(s.MinWidth(0), s.PaddingY(textInset)), kit.TextUI).PassThrough(true)
						if action != "" {
							label := d.t(action)
							ui.Box().Style(s.NoShrink(true), s.Background(t.Colors.ComposerControl), s.Radius(t.Metrics.Radius)).PassThrough(true).Children(func() {
								kit.SurfaceButton(label).OnClick(func() { prepareCommand(command, canOpenTerminal) }).Children(func() {
									t.TextRole(ui.Text(label), kit.TextUI)
								})
							})
						}
					})
					kit.IconButton(kit.IconX, d.t("desktop.dismissHostVersionNotice")).OnClick(func() {
						tab.hostVersionNoticeDismissed = true
						tab.hostVersionMismatch.Set(nil)
					})
				})
			})
			d.remoteDesktopStreamInfo(tab)
		})
	})
	if d.isTouchPlatform() {
		ui.Show(tab.keyboardFocused.Get, func() { d.remoteDesktopKeyboardBar(tab) })
	}
	// 3. 拼接变化的画块，显示画面与光标。
	view.Draw(func(p *ui.Painter, rect ui.Rect) {
		if tab.canvas == nil || rect.W <= 0 || rect.H <= 0 {
			return
		}
		if tab.canvasDirty {
			tab.canvas.Draw(p, func(p *ui.Painter) {
				width, _ := tab.canvas.Size()
				columns := (width + remoteDesktopTileSize - 1) / remoteDesktopTileSize
				for i, bitmap := range tab.tiles {
					w, h := bitmap.Size()
					p.Image(bitmap, ui.Rect{X: float32(i % columns * remoteDesktopTileSize), Y: float32(i / columns * remoteDesktopTileSize), W: float32(w), H: float32(h)}, ui.Contain)
				}
			})
			tab.canvasDirty = false
			tab.streamUpdates++
		}
		screen := tab.getRemoteScreenRect(rect)
		p.Clip(rect, 0, func() {
			p.Image(tab.canvas.Bitmap(), screen, ui.Contain)
			sx, sy := screen.W/float32(tab.screen.Dx()), screen.H/float32(tab.screen.Dy())
			for tile, bitmap := range tab.previewTiles {
				p.Image(bitmap, ui.Rect{X: screen.X + float32(tile.Min.X)*sx, Y: screen.Y + float32(tile.Min.Y)*sy, W: float32(tile.Dx()) * sx, H: float32(tile.Dy()) * sy}, ui.Contain)
			}
			tab.drawRemoteDesktopCursor(p, rect, screen)
		})
		if tab.visible && tab.canvasDeliveryID != 0 {
			// 画布已提交，本次绘制还没有到屏幕扫描输出。
			deliveryID := tab.canvasDeliveryID
			tab.canvasDeliveryID = 0
			_ = tab.canvasSession.ReportPresentation(deliveryID, session.VisualSubmitted)
		}
		if report := tab.firstDesktopDraw; report != nil {
			tab.firstDesktopDraw = nil
			report()
		}
		if tab.visible && tab.canvasResumeID != 0 {
			tab.drawnResumeID = tab.canvasResumeID
			if tab.resumeID == tab.drawnResumeID {
				tab.awaitingVisualResume = false
				tab.stopVisualResumeTimer()
			}
		}
		if tab.displayedSequence != tab.canvasSequence {
			tab.displayedSequence = tab.canvasSequence
			if tab.nativeTouch && tab.sendQueue != nil {
				tab.sendQueue.presentTouchFrame(tab.displayedSequence)
			}
		}
	})
}

var remoteDesktopDefaultCursor = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M1 1v11l3-3 3 6 2-1-3-6h5z" fill="black" stroke="white" stroke-linejoin="round"/></svg>`))

// isRemoteDesktopCursorHardToSee 图案是否短于 16 像素或完全透明？
func isRemoteDesktopCursorHardToSee(shape *image.NRGBA) bool {
	// 1. 新图案按最长边和可见像素判断。
	bounds := shape.Bounds()
	if max(bounds.Dx(), bounds.Dy()) < 16 {
		return true
	}
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			if shape.NRGBAAt(x, y).A != 0 {
				return false
			}
		}
	}
	return true
}

// drawRemoteDesktopCursor 在本地鼠标或远端报告的位置画光标。
func (tab *remoteDesktopTab) drawRemoteDesktopCursor(p *ui.Painter, view, screen ui.Rect) {
	// 1. 只读时由系统显示本地鼠标，画布只处理远端的独立光标。
	readOnly := tab.readOnly.Peek()
	if readOnly && !tab.separateCursor {
		return
	}
	var x, y float32
	var useDefault bool
	if point := tab.localPointer; point != nil && !readOnly {
		x, y = view.X+point.X, view.Y+point.Y
	} else if point := tab.touchpadCursor; tab.touchpad && point != nil && !readOnly {
		if !tab.separateCursor {
			return
		}
		x = screen.X + point.X*screen.W/float32(tab.screen.Dx())
		y = screen.Y + point.Y*screen.H/float32(tab.screen.Dy())
		useDefault = tab.cursorHardToSee
	} else if point := tab.pointer; point != nil {
		x = screen.X + float32(point.X)*screen.W/float32(tab.screen.Dx())
		y = screen.Y + float32(point.Y)*screen.H/float32(tab.screen.Dy())
	} else {
		return
	}
	// 2. 画面内只叠加独立光标；黑边仍画本地箭头。
	inside := x >= screen.X && x < screen.X+screen.W && y >= screen.Y && y < screen.Y+screen.H
	if inside && !tab.separateCursor {
		return
	}
	if tab.cursor == nil || useDefault || !inside {
		side := float32(kit.IconSizeLarge)
		p.Image(remoteDesktopDefaultCursor, ui.Rect{X: x - side/16, Y: y - side/16, W: side, H: side}, ui.Contain)
		return
	}
	w, h := tab.cursor.Size()
	p.Image(tab.cursor, ui.Rect{X: x - float32(tab.cursorHotspot.X), Y: y - float32(tab.cursorHotspot.Y), W: float32(w), H: float32(h)}, ui.Contain)
}

// remoteDesktopToolbar 显示桌面操作，窄分栏和触控顶栏使用「更多」菜单。
func (d *Desktop) remoteDesktopToolbar(tab *remoteDesktopTab, isCompact bool, nav *kit.NavBarOpt) {
	// 1. 准备宽窄布局共用的菜单项和禁用条件。
	t := kit.GetTheme()
	disabled := func() bool {
		tab.statusChanged.Get()
		return tab.readOnly.Get() || !tab.attached || tab.sendQueue == nil || tab.screen.Empty()
	}
	resolutionItems, sizeMenus, availability := d.remoteDesktopSizeMenus(tab, disabled)
	displayItems := []kit.MenuItem{{Rows: func() []kit.MenuItem {
		var rows []kit.MenuItem
		for _, display := range tab.displays.Get() {
			rows = append(rows, kit.MenuItem{Title: cmp.Or(display.Name, display.ID), State: func() kit.MenuItemState {
				return kit.MenuItemState{Checked: tab.displayID.Get() == display.ID, Disabled: disabled()}
			}, OnSelect: func() {
				tab.sendInput(remoteDesktopInput{Kind: "switchDisplay", DisplayID: display.ID})
			}})
		}
		return rows
	}}}
	isResolutionAvailable := func() bool { return availability.Get() != 0 }
	var keyItems []kit.MenuItem
	for _, combination := range remoteDesktopKeyCombinations {
		keyItems = append(keyItems, kit.MenuItem{Title: combination.label, State: func() kit.MenuItemState { return kit.MenuItemState{Disabled: disabled()} }, OnSelect: func() { tab.sendRemoteDesktopChord(combination.keys) }})
	}
	choiceMenu := func(title string, labels, values [2]string, get func() bool, set func(bool)) kit.MenuItem {
		menu := kit.MenuItem{Title: d.t(title), State: func() kit.MenuItemState {
			value := values[0]
			if get() {
				value = values[1]
			}
			return kit.MenuItemState{Value: d.t(value)}
		}}
		for index, label := range labels {
			selected := index == 1
			menu.Children = append(menu.Children, kit.MenuItem{Title: d.t(label), State: func() kit.MenuItemState {
				return kit.MenuItemState{Checked: get() == selected}
			}, OnSelect: func() { set(selected) }})
		}
		return menu
	}
	imes := [2]string{"desktop.localIME", "desktop.remoteIME"}
	scroll := [2]string{"desktop.scrollDefault", "desktop.scrollReverse"}
	imeMenu := choiceMenu("desktop.inputMethod", imes, [2]string{"desktop.localIMEShort", "desktop.remoteIMEShort"}, tab.remoteIME.Get, func(value bool) { d.setRemoteDesktopIME(tab, value) })
	scrollMenu := choiceMenu("desktop.scrollDirection", scroll, scroll, tab.reverseScroll.Get, func(value bool) { d.setRemoteDesktopScrollDirection(tab, value) })
	readOnlyLabel, resolutionLabel, keysLabel := d.t("desktop.readOnly"), d.t("desktop.resolution"), d.t("desktop.keys")
	keyMenu := kit.MenuItem{Title: keysLabel, Icon: kit.IconCommand, Children: keyItems, State: func() kit.MenuItemState { return kit.MenuItemState{Disabled: disabled()} }}
	displayLabel := d.t("desktop.display")
	viewLabel := d.t("desktop.view")
	viewItems := d.remoteDesktopViewMenu(tab)
	toggleReadOnly := func() { tab.setReadOnly(!tab.readOnly.Peek()) }
	readOnlyTip := func() string {
		if tab.readOnly.Get() {
			return d.t("desktop.readOnlyOn")
		}
		return d.t("desktop.readOnlyOff")
	}
	// 2. 窄栏菜单依次放置工具面板、输入操作和画面设置。
	mergeNavMenu := nav != nil && d.preferences.Workspace.IsNarrow()
	moreLabel := d.t("desktop.more")
	var moreItems []kit.MenuItem
	if mergeNavMenu {
		ws := &d.preferences.Workspace
		moreItems = append(moreItems, kit.MenuItem{Title: d.t("mobile.panels"), Icon: kit.IconPanelRight, OnSelect: func() { ws.ToggleDock(&ws.Right) }}, kit.MenuItem{Separator: true})
	}
	if d.isTouchPlatform() {
		choices := make([]kit.MenuItem, 0, 2)
		for _, choice := range []struct {
			label    string
			touchpad bool
		}{{"desktop.touchpad", true}, {"desktop.directTouch", false}} {
			choices = append(choices, kit.MenuItem{Title: d.t(choice.label),
				State: func() kit.MenuItemState {
					return kit.MenuItemState{Checked: d.preferences.DesktopDirectTouch != choice.touchpad}
				},
				OnSelect: func() { d.setRemoteDesktopTouchpad(tab, choice.touchpad) },
			})
		}
		moreItems = append(moreItems, kit.MenuItem{Title: d.t("desktop.touchMode"), Icon: kit.IconHand, Children: choices})
	}
	moreIME, moreScroll := imeMenu, scrollMenu
	moreIME.Icon, moreScroll.Icon = kit.IconKeyboard, kit.IconFold
	moreItems = append(moreItems, moreIME, moreScroll, keyMenu, kit.MenuItem{Separator: true}, kit.MenuItem{Rows: func() []kit.MenuItem {
		var rows []kit.MenuItem
		if len(tab.displays.Get()) > 1 {
			rows = append(rows, displayItems[0].Rows()...)
		}

		return rows
	}}, kit.MenuItem{Rows: sizeMenus}, kit.MenuItem{Title: viewLabel, Icon: kit.IconActivity, Children: viewItems})
	// 3. 按实际宽度切换入口；弹层信号与标签同寿命。
	draw := func() {
		row := ui.Row().Style(s.Align(s.Center), s.Justify(s.End), s.Gap(t.Space(1)))
		if nav != nil {
			row.Style(s.NoShrink(true))
		} else {
			row.Style(s.Grow(1), s.MinWidth(0))
		}
		size := row.Size()
		compact := ui.NewMemo(func() bool {
			w := size.Get().Width
			return isCompact || w > 0 && w < t.Space(105)
		})
		ui.Watch(compact.Get, func(_, _ bool) {
			tab.moreOpen.Set(false)
			tab.viewOpen.Set(false)
			tab.keysOpen.Set(false)
			tab.presetsOpen.Set(false)
			tab.displayOpen.Set(false)
		})
		row.Children(func() {
			readOnlyButton := kit.IconButtonOpt{Size: kit.IconButtonToolbar, ActiveFunc: tab.readOnly.Get}
			if !d.isTouchPlatform() {
				readOnlyButton.ActiveLabel = readOnlyLabel
			}
			eye := kit.IconButtonWith(kit.IconEye, readOnlyLabel, readOnlyButton).Checked(&tab.readOnly).OnClick(toggleReadOnly)
			kit.TooltipWith(eye, kit.TooltipOpt{DynamicText: readOnlyTip})
			if !isCompact {
				display := kit.IconButtonWith(kit.IconMonitor, displayLabel, kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: d.t("desktop.switchDisplay")}).Disabled(disabled).
					Hidden(func() bool { return compact.Get() || len(tab.displays.Get()) < 2 })
				kit.MenuButtonWith(display, &tab.displayOpen, displayItems)
				resolution := kit.IconButtonWith(kit.IconJSONTaller, resolutionLabel, kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: d.t("desktop.changeResolution")}).Disabled(func() bool { return disabled() && availability.Get()&desktopSizeTransfer == 0 }).
					Hidden(func() bool { return compact.Get() || !isResolutionAvailable() })
				kit.MenuButtonWith(resolution, &tab.presetsOpen, resolutionItems)
				view := kit.IconButtonWith(kit.IconActivity, viewLabel, kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: viewLabel}).Hidden(compact.Get)
				kit.MenuButtonWith(view, &tab.viewOpen, viewItems)
				keys := kit.IconButtonWith(kit.IconCommand, keysLabel, kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: keysLabel}).Hidden(compact.Get)
				kit.MenuButtonWith(keys, &tab.keysOpen, append([]kit.MenuItem{imeMenu, scrollMenu, {Separator: true}}, keyItems...))
			}
			if d.isTouchPlatform() {
				label := d.t("desktop.keyboard")
				kit.IconButtonWith(kit.IconKeyboard, label, kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: label}).Disabled(disabled).OnClick(func() { tab.keyboardFocused.Set(true) })
			}
			if !mergeNavMenu {
				more := kit.IconButtonWith(kit.IconEllipsis, moreLabel, kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: moreLabel}).Hidden(func() bool { return !compact.Get() })
				kit.MenuButtonWith(more, &tab.moreOpen, moreItems)
			}
		})
	}
	if nav != nil {
		nav.Center = func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(t.Space(1))).Children(func() {
				t.TextRole(ui.Text(d.t("desktop.title")).Style(s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.Basis(0), s.MinWidth(0)), kit.TextNavTitle)
				draw()
			})
		}
		if mergeNavMenu {
			nav.Trailing[1] = kit.IconAction{Icon: kit.IconEllipsis, Label: moreLabel, Menu: moreItems}
		}
		kit.NavBar(*nav)
		return
	}
	draw()
}

// showRemoteDesktopNotice 在接入有效时显示一次性操作提示。
func (d *Desktop) showRemoteDesktopNotice(tab *remoteDesktopTab, key string) {
	if tab.sendQueue == nil || tab.workspace != nil && tab.workspace.server != nil && tab.workspace.server.isDisconnected() {
		return
	}
	now := time.Now()
	if now.Sub(tab.noticeTimes[key]) < 8*time.Second {
		return
	}
	if tab.noticeTimes == nil {
		tab.noticeTimes = make(map[string]time.Time)
	}
	tab.noticeTimes[key] = now
	text, kind := d.t(key), kit.ToastError
	switch key {
	case "desktop.inputRejected", "desktop.displayRejected", "desktop.resolutionRejected":
		text = fmt.Sprintf(text, tab.executorID)
	case "desktop.clipboardSendingImage", "desktop.remoteIMEUnavailable":
		kind = kit.ToastInfo
	}
	d.showToast(kit.ToastOpt{Title: text, Kind: kind})
}

func (d *Desktop) warnRemoteIME(tab *remoteDesktopTab) {
	if tab.sendQueue != nil && tab.remoteIME.Peek() && !tab.canPhysicalKeys && !tab.remoteIMEWarned {
		tab.remoteIMEWarned = true
		delete(tab.noticeTimes, "desktop.remoteIMEUnavailable")
		d.showRemoteDesktopNotice(tab, "desktop.remoteIMEUnavailable")
	}
}

// forEachDesktopTab 对本标签和工作区内的其他桌面应用偏好。
func (tab *remoteDesktopTab) forEachDesktopTab(set func(*remoteDesktopTab)) {
	set(tab)
	if tab.workspace == nil {
		return
	}
	for pane := range tab.workspace.layout.leaves {
		for _, item := range pane.tabs {
			if other, ok := item.(*remoteDesktopTab); ok && other != tab {
				set(other)
			}
		}
	}
}

// setRemoteDesktopIME 保存设备偏好并在切换发送方式前松开已有按键。
func (d *Desktop) setRemoteDesktopIME(tab *remoteDesktopTab, remote bool) {
	set := func(tab *remoteDesktopTab) {
		if tab.remoteIME.Peek() != remote {
			tab.releaseInputs()
			tab.keyboardModifiers.Set(0)
			tab.remoteIME.Set(remote)
			d.warnRemoteIME(tab)
			tab.view.Repaint()
		}
	}
	tab.forEachDesktopTab(set)
	d.preferences.DesktopRemoteIME = remote
	d.savePreferencesWithToast()
}

// setRemoteDesktopScrollDirection 保存方向并结束旧方向的滚动手势。
func (d *Desktop) setRemoteDesktopScrollDirection(tab *remoteDesktopTab, reverse bool) {
	set := func(tab *remoteDesktopTab) {
		if tab.reverseScroll.Peek() != reverse {
			tab.endRemoteDesktopScroll()
			tab.wheel = ui.Point{}
			tab.reverseScroll.Set(reverse)
		}
	}
	tab.forEachDesktopTab(set)
	d.preferences.DesktopReverseScroll = reverse
	d.savePreferencesWithToast()
}

// setRemoteDesktopTouchpad 保存触摸模式，并结束可见桌面上的旧手势。
func (d *Desktop) setRemoteDesktopTouchpad(tab *remoteDesktopTab, touchpad bool) {
	// 1. 切换入口所在标签和同一工作区的其他桌面。
	tab.forEachDesktopTab(func(other *remoteDesktopTab) {
		if other != tab && !other.visible || other.touchpad == touchpad {
			return
		}
		other.releaseInputs()
		other.touchpad, other.touchpadCursor = touchpad, nil
		if touchpad && !other.screen.Empty() && other.viewSize.Width > 0 && other.viewSize.Height > 0 {
			other.seedTouchpadCursor()
			other.centerTouchpadView()
		}
		other.view.Repaint()
	})
	// 2. 新接入的桌面沿用本机偏好。
	d.preferences.DesktopDirectTouch = !touchpad
	d.savePreferencesWithToast()
}

const (
	desktopSizeDisplay = 1 << iota
	desktopSizeTransfer
)

// remoteDesktopSizeMenus 准备工具栏与紧凑菜单共用的分辨率项，值在原位更新。
func (d *Desktop) remoteDesktopSizeMenus(tab *remoteDesktopTab, disabled func() bool) ([]kit.MenuItem, func() []kit.MenuItem, *ui.Memo[int]) {
	availability := ui.NewMemo(func() int {
		tab.statusChanged.Get()
		var available int
		if tab.canResize.Get() || len(tab.displayModes.Get()) != 0 {
			available |= desktopSizeDisplay
		}
		if tab.canSetOutputSize {
			available |= desktopSizeTransfer
		}
		return available
	})
	displayLabel, transferLabel := d.t("desktop.remoteDisplay"), d.t("desktop.transferSize")
	autoLabel, ratioLabel := d.t("desktop.transferAutomatic"), d.t("desktop.transferRatio")
	formatSize := func(size image.Point) string {
		if size == (image.Point{}) {
			return ""
		}
		return fmt.Sprintf("%d×%d", size.X, size.Y)
	}
	displayItems := []kit.MenuItem{{Rows: func() []kit.MenuItem {
		main, more := selectRemoteDesktopModes(tab.displayModes.Get())
		displayID := tab.displayID.Get()
		rowsFor := func(modes []desktop.DisplayMode) []kit.MenuItem {
			var rows []kit.MenuItem
			for _, mode := range modes {
				rows = append(rows, kit.MenuItem{Title: formatSize(mode.PixelSize), State: func() kit.MenuItemState {
					return kit.MenuItemState{Checked: mode.Current, Disabled: disabled()}
				}, OnSelect: func() { tab.sendInput(remoteDesktopInput{Kind: "displayMode", DisplayID: displayID, ModeID: mode.ID}) }})
			}
			return rows
		}
		rows := rowsFor(main)
		if len(more) > 0 {
			rows = append(rows, kit.MenuItem{Title: d.t("desktop.more"), Children: rowsFor(more), State: func() kit.MenuItemState { return kit.MenuItemState{Disabled: disabled()} }})
		}
		if tab.canResize.Get() {
			rows = append(rows, kit.MenuItem{Title: d.t("desktop.customResolution"), State: func() kit.MenuItemState { return kit.MenuItemState{Disabled: disabled()} }, OnSelect: func() { tab.resolutionOpen.Set(true) }})
		}
		return rows
	}}}
	percent := ui.NewMemo(func() int {
		tab.statusChanged.Get()
		return parseRemoteDesktopTransferSize(d.preferences.DesktopTransferSize)
	})
	dragging := ui.NewSignal(false)
	sliderValue := ui.NewSignal(100.0)
	ui.Effect(func() {
		value := percent.Get()
		if !dragging.Get() {
			if value == 0 {
				value = 100
			}
			sliderValue.Set(float64(value))
		}
	})
	manual := func() bool { return dragging.Get() || percent.Get() != 0 }
	commit := func(value float64) { d.setRemoteDesktopPicturePreference(tab, true, strconv.Itoa(int(value))) }
	transferItems := []kit.MenuItem{
		{Title: autoLabel, KeepOpen: true, State: func() kit.MenuItemState { return kit.MenuItemState{Checked: !manual()} }, OnSelect: func() { d.setRemoteDesktopPicturePreference(tab, true, "") }},
		{Title: ratioLabel, KeepOpen: true, State: func() kit.MenuItemState {
			tab.statusChanged.Get()
			value := int(sliderValue.Get())
			label := fmt.Sprintf("%d%%", value)
			if size := tab.getRemoteDisplaySize(); size != (image.Point{}) {
				if viewport, err := frame.NewScaledViewport(size, value, image.Point{}); err == nil {
					label += "  " + formatSize(viewport.Output)
				}
			}
			return kit.MenuItemState{Checked: manual(), Value: label}
		}, OnSelect: func() { commit(sliderValue.Peek()) }},
		{Title: ratioLabel, Slider: &kit.MenuSlider{Value: sliderValue, Dragging: dragging, Min: 20, Max: 100, Step: 5, OnCommit: commit}},
	}
	sizeMenus := func() []kit.MenuItem {
		var items []kit.MenuItem
		available := availability.Get()
		if available&desktopSizeDisplay != 0 {
			items = append(items, kit.MenuItem{Title: displayLabel, Icon: kit.IconMonitor, Children: displayItems, State: func() kit.MenuItemState {
				tab.statusChanged.Get()
				return kit.MenuItemState{Value: formatSize(tab.getRemoteDisplaySize()), Disabled: disabled()}
			}})
		}
		if available&desktopSizeTransfer != 0 {
			items = append(items, kit.MenuItem{Title: transferLabel, Icon: kit.IconJSONTaller, Children: transferItems, State: func() kit.MenuItemState {
				if value := percent.Get(); value != 0 {
					return kit.MenuItemState{Value: fmt.Sprintf("%d%%", value)}
				}
				return kit.MenuItemState{Value: autoLabel}
			}})
		}
		return items
	}
	return []kit.MenuItem{{Rows: func() []kit.MenuItem {
		switch availability.Get() {
		case desktopSizeDisplay:
			return displayItems
		case desktopSizeTransfer:
			return transferItems
		default:
			return sizeMenus()
		}
	}}}, sizeMenus, availability
}

// selectRemoteDesktopModes 按像素大小合并模式，再分出常用项及「更多」。
func selectRemoteDesktopModes(modes []desktop.DisplayMode) (main, more []desktop.DisplayMode) {
	var current desktop.DisplayMode
	for _, m := range modes {
		if m.Current {
			current = m
			break
		}
	}
	logical := func(m desktop.DisplayMode) image.Point {
		if m.LogicalSize.X > 0 && m.LogicalSize.Y > 0 {
			return m.LogicalSize
		}
		return m.PixelSize
	}
	matchesScale := func(m desktop.DisplayMode) bool {
		p, l, c, cl := m.PixelSize, logical(m), current.PixelSize, logical(current)
		return current.Current && int64(p.X)*int64(cl.X) == int64(c.X)*int64(l.X) && int64(p.Y)*int64(cl.Y) == int64(c.Y)*int64(l.Y)
	}
	bySize := make(map[image.Point]int)
	var unique []desktop.DisplayMode
	for _, m := range modes {
		i, found := bySize[m.PixelSize]
		if !found {
			bySize[m.PixelSize] = len(unique)
			unique = append(unique, m)
			continue
		}
		prev := unique[i]
		if m.Current && !prev.Current || m.Current == prev.Current && (matchesScale(m) && !matchesScale(prev) || matchesScale(m) == matchesScale(prev) && m.RefreshMilliHz > prev.RefreshMilliHz) {
			unique[i] = m
		}
	}
	slices.SortStableFunc(unique, func(a, b desktop.DisplayMode) int {
		x, y := a.PixelSize, b.PixelSize
		return cmp.Or(cmp.Compare(int64(y.X)*int64(y.Y), int64(x.X)*int64(x.Y)), cmp.Compare(y.X, x.X), cmp.Compare(y.Y, x.Y))
	})
	if len(unique) <= 6 {
		return unique, nil
	}
	shortlisted := 0
	for _, m := range unique {
		long, short := max(m.PixelSize.X, m.PixelSize.Y), min(m.PixelSize.X, m.PixelSize.Y)
		selected := shortlisted < 6 && long >= 1280 && int64(long)*2 >= int64(short)*3
		if selected {
			shortlisted++
		}
		if selected || m.Current {
			main = append(main, m)
		} else {
			more = append(more, m)
		}
	}
	return main, more
}

type remoteDesktopOutputSize struct {
	percent int
	limit   image.Point
}

// parseRemoteDesktopTransferSize 返回保存的百分比；零表示自动。
func parseRemoteDesktopTransferSize(choice string) int {
	percent, err := strconv.Atoi(choice)
	if err != nil || percent < 20 || percent > 100 {
		return 0
	}
	return percent
}

// getRemoteDesktopOutputSize 计算当前设备的传输尺寸请求。
func getRemoteDesktopOutputSize(choice string, view ui.Size, density, zoom float32) remoteDesktopOutputSize {
	if percent := parseRemoteDesktopTransferSize(choice); percent != 0 {
		return remoteDesktopOutputSize{percent: percent}
	}
	if view.Width <= 0 || view.Height <= 0 {
		return remoteDesktopOutputSize{}
	}
	scale := max(1, zoom) * density
	return remoteDesktopOutputSize{percent: 100, limit: image.Pt(max(1, int(view.Width*scale+.5)), max(1, int(view.Height*scale+.5)))}
}

// isRemoteDesktopOutputChange 尺寸变化是否达到上次请求的 10%？
func isRemoteDesktopOutputChange(previous, next remoteDesktopOutputSize) bool {
	if previous.percent != next.percent || (previous.limit == (image.Point{})) != (next.limit == (image.Point{})) {
		return true
	}
	x, y := (next.limit.X-previous.limit.X)*10, (next.limit.Y-previous.limit.Y)*10
	return next != previous && (max(x, -x) >= previous.limit.X || max(y, -y) >= previous.limit.Y)
}

func (tab *remoteDesktopTab) stopOutputSizeTimer() {
	if tab.outputSizeTimer != nil {
		tab.outputSizeTimer()
		tab.outputSizeTimer = nil
	}
}

// updateRemoteDesktopOutputSize 首次连接立即请求传输尺寸，后续合并为静止后的最后一次请求。
func (d *Desktop) updateRemoteDesktopOutputSize(tab *remoteDesktopTab, initial bool) {
	tab.stopOutputSizeTimer()
	if !tab.visible || !tab.canSetOutputSize || tab.sendQueue == nil || tab.screen.Empty() {
		return
	}
	next := getRemoteDesktopOutputSize(d.preferences.DesktopTransferSize, tab.outputViewSize, tab.viewScale, tab.zoom)
	if next.percent == 0 {
		return
	}
	auto := next.limit != (image.Point{})
	if auto {
		if !isRemoteDesktopOutputChange(tab.lastOutputSize, next) || tab.outputMouseDown || len(tab.outputTouches) > 0 || tab.keyboardFocused.Peek() {
			return
		}
	} else if next == tab.lastOutputSize {
		return
	}
	send := func() {
		tab.outputSizeTimer = nil
		if !tab.visible || tab.sendQueue == nil || auto && (tab.outputMouseDown || len(tab.outputTouches) > 0 || tab.keyboardFocused.Peek()) {
			return
		}
		tab.lastOutputSize = next
		tab.sendQueue.enqueue(remoteDesktopInput{Kind: "outputSize", OutputSize: next})
	}
	if initial || tab.lastOutputSize == (remoteDesktopOutputSize{}) {
		send()
	} else if tab.viewContext != nil {
		tab.outputSizeTimer = tab.viewContext.After(300*time.Millisecond, send)
	}
}

func (d *Desktop) sendRemoteDesktopQuality(tab *remoteDesktopTab) {
	if !tab.canSetPictureLatency || tab.sendQueue == nil {
		return
	}
	target := 120 * time.Millisecond
	switch d.preferences.DesktopQuality {
	case "smooth":
		target = 60 * time.Millisecond
	case "clear":
		target = 0
	}
	tab.sendQueue.enqueue(remoteDesktopInput{Kind: "pictureLatency", PictureLatency: target})
}

// getRemoteDisplaySize 优先使用当前显示模式，未取得时使用原始画面的尺寸。
func (tab *remoteDesktopTab) getRemoteDisplaySize() image.Point {
	for _, mode := range tab.displayModes.Get() {
		if mode.Current {
			return mode.PixelSize
		}
	}
	return tab.remotePictureSize
}

// setRemoteDesktopPicturePreference 保存一项设备偏好，并应用到所有可见桌面。
func (d *Desktop) setRemoteDesktopPicturePreference(tab *remoteDesktopTab, transfer bool, value string) {
	preference := &d.preferences.DesktopQuality
	if transfer {
		preference = &d.preferences.DesktopTransferSize
	}
	if *preference == value {
		return
	}
	*preference = value
	apply := func(tab *remoteDesktopTab) {
		if transfer {
			d.updateRemoteDesktopOutputSize(tab, false)
		} else {
			d.sendRemoteDesktopQuality(tab)
		}
		tab.statusChanged.Notify()
	}
	apply(tab)
	if w := d.remoteDesktopWorkspace; w != nil {
		for pane := range w.layout.leaves {
			for _, item := range pane.tabs {
				if other, ok := item.(*remoteDesktopTab); ok && other != tab && other.visible {
					apply(other)
				}
			}
		}
	}
	d.savePreferencesWithToast()
}

// remoteDesktopDialogs 挂载自定义分辨率弹窗。
func (d *Desktop) remoteDesktopDialogs(tab *remoteDesktopTab) {
	// 1. 自定义尺寸以当前远端尺寸为默认值，限制输入范围。
	var width, height ui.Signal[string]
	ui.Watch(tab.resolutionOpen.Get, func(open, _ bool) {
		if open {
			size := tab.getRemoteDisplaySize()
			tab.resolutionRejected.Set(false)
			width.Set(strconv.Itoa(size.X))
			height.Set(strconv.Itoa(size.Y))
		}
	})
	parseDimension := func(value string) int {
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || n < 1 || n > 8192 {
			return 0
		}
		return n
	}
	disabled := func() bool {
		return tab.resolutionPending.Get() || parseDimension(width.Get()) == 0 || parseDimension(height.Get()) == 0
	}
	confirm := func() {
		if disabled() || tab.sendQueue == nil || tab.readOnly.Peek() {
			return
		}
		tab.resolutionPending.Set(true)
		tab.resolutionRejected.Set(false)
		tab.sendInput(remoteDesktopInput{Kind: "customResize", Width: parseDimension(width.Peek()), Height: parseDimension(height.Peek())})
	}
	kit.DialogWith(&tab.resolutionOpen, kit.DialogOpt{
		Title: d.t("desktop.resolution"), FocusInput: true, ConfirmDisabled: disabled, OnConfirm: confirm, KeepOpenOnConfirm: true,
	}, func(submit func()) {
		kit.SettingSection(kit.SettingSectionOpt{}, func() {
			kit.FormRow(kit.FormRowOpt{Title: d.t("desktop.width"), Text: &width, Input: kit.InputOpt{OnSubmit: submit, AutoFocus: true}})
			kit.FormRow(kit.FormRowOpt{Title: d.t("desktop.height"), Text: &height, Input: kit.InputOpt{OnSubmit: submit}})
		})
		ui.Show(tab.resolutionRejected.Get, func() { kit.RowDescription(fmt.Sprintf(d.t("desktop.resolutionRejected"), tab.executorID)) })
	})
}

// remoteDesktopCountedStream 只累计接入收到的字节，不统计写出的输入。
type remoteDesktopCountedStream struct {
	io.ReadWriteCloser
	bytes *atomic.Uint64
}

func (s remoteDesktopCountedStream) Read(p []byte) (int, error) {
	// 1. 读到的字节计入标签累计量，包括握手。
	n, err := s.ReadWriteCloser.Read(p)
	s.bytes.Add(uint64(n))
	return n, err
}

// remoteDesktopViewMenu 提供统计开关和本机支持的编码选择。
func (d *Desktop) remoteDesktopViewMenu(tab *remoteDesktopTab) []kit.MenuItem {
	// 1. 统计开关不改变接入；只在编码选择改变时重连。
	return []kit.MenuItem{{Title: d.t("desktop.streamInfo"), State: func() kit.MenuItemState {
		return kit.MenuItemState{Checked: tab.streamInfoOpen.Get()}
	}, OnSelect: func() { tab.streamInfoOpen.Set(!tab.streamInfoOpen.Peek()) }}, {Rows: func() []kit.MenuItem {
		tab.statusChanged.Get()
		var rows []kit.MenuItem
		if tab.canSetPictureLatency {
			rows = append(rows, kit.MenuItem{Separator: true}, kit.MenuItem{Section: d.t("desktop.quality")})
			for _, option := range []struct{ value, label string }{{"", "desktop.qualityBalanced"}, {"smooth", "desktop.qualitySmooth"}, {"clear", "desktop.qualityClear"}} {
				rows = append(rows, kit.MenuItem{Title: d.t(option.label), Checked: d.preferences.DesktopQuality == option.value,
					OnSelect: func() { d.setRemoteDesktopPicturePreference(tab, false, option.value) }})
			}
		}
		if tab.canSetColorDepth {
			rows = append(rows, kit.MenuItem{Separator: true}, kit.MenuItem{Section: d.t("desktop.color")})
			for _, option := range []struct {
				depth frame.ColorDepth
				label string
			}{
				{frame.ColorDepthOriginal, "desktop.colorOriginal"},
				{frame.ColorDepthRGB565, "desktop.color16"},
				{frame.ColorDepthOffice, "desktop.colorOffice"},
				{frame.ColorDepthEconomy, "desktop.colorEconomy"},
			} {
				rows = append(rows, kit.MenuItem{Title: d.t(option.label), Checked: tab.colorDepth == option.depth,
					OnSelect: func() {
						if tab.sendQueue == nil || !tab.canSetColorDepth || tab.colorDepth == option.depth {
							return
						}
						tab.colorDepth = option.depth
						tab.sendQueue.enqueue(remoteDesktopInput{Kind: "colorDepth", ColorDepth: option.depth})
						tab.statusChanged.Notify()
						d.preferences.DesktopColorDepth = option.depth
						d.savePreferencesWithToast()
					}})
			}
		}
		if len(tab.decodeCodecs) == 0 || tab.encoding == "" && !tab.offeredVideo {
			return rows
		}
		rows = append(rows, kit.MenuItem{Separator: true}, kit.MenuItem{Section: d.t("desktop.encoding")})
		add := func(codec media.Codec, title string) {
			rows = append(rows, kit.MenuItem{Title: title, Checked: tab.encoding == codec, OnSelect: func() {
				if tab.encoding == codec {
					return
				}
				tab.encoding = codec
				tab.statusChanged.Notify()
				server := tab.workspace.server
				if !tab.visible || server.client == nil || server.clientStopped || server.connectionState != runtimeclient.ConnectionConnected {
					return
				}
				tab.closeRemoteDesktopKeyboard()
				tab.resolutionPending.Set(false)
				tab.resolutionOpen.Set(false)
				if tab.cancelSession != nil {
					tab.cancelSession()
				}
				tab.sendQueue = nil
				tab.generation++
				tab.canResize.Set(false)
				tab.displays.Set(nil)
				tab.displayModes.Set(nil)
				tab.displayID.Set("")
				tab.cursor, tab.pointer = nil, nil
				d.connectRemoteDesktop(tab, !tab.screen.Empty())
			}})
		}
		add("", d.t("desktop.encodingAuto"))
		for _, codec := range []media.Codec{media.H265, media.H264, media.AV1} {
			if slices.Contains(tab.decodeCodecs, codec) {
				add(codec, remoteDesktopCodecName(codec))
			}
		}
		add("none", d.t("desktop.encodingNone"))
		return rows
	}}}
}

// remoteDesktopCodecName 返回画面菜单和统计使用的格式名。
func remoteDesktopCodecName(codec media.Codec) string {
	// 1. H 系列使用惯用的小数点写法，其余保留格式名。
	switch codec {
	case media.H265:
		return "H.265"
	case media.H264:
		return "H.264"
	default:
		return strings.ToUpper(string(codec))
	}
}

// remoteDesktopStreamInfo 仅在画面可见且勾选时采样。
func (d *Desktop) remoteDesktopStreamInfo(tab *remoteDesktopTab) {
	// 1. 走界面定时器；隐藏、断线或取消时由视图撤销。
	c, theme := ui.Current(), kit.GetTheme()
	ui.Show(func() bool {
		tab.statusChanged.Get()
		return tab.streamInfoOpen.Get() && tab.visible && tab.attached && tab.sendQueue != nil && !tab.screen.Empty()
	}, func() {
		type streamSample struct {
			frames, bits float64
			total        uint64
			mode         session.VisualMode
			codec        media.Codec
		}
		sampleValue := ui.NewSignal(streamSample{total: tab.streamBytes.Load(), mode: tab.streamMode, codec: tab.streamCodec})
		var cancel func()
		previousUpdates, previousBytes := tab.streamUpdates, tab.streamBytes.Load()
		lastSample := c.Now()
		var sample func()
		sample = func() {
			bytes := tab.streamBytes.Load()
			now := c.Now()
			seconds := now.Sub(lastSample).Seconds()
			sampleValue.Set(streamSample{float64(tab.streamUpdates-previousUpdates) / seconds, float64(bytes-previousBytes) * 8 / seconds, bytes, tab.streamMode, tab.streamCodec})
			lastSample = now
			previousUpdates, previousBytes = tab.streamUpdates, bytes
			cancel = c.After(time.Second, sample)
		}
		cancel = c.After(time.Second, sample)
		ui.OnCleanup(func() { cancel() })
		// 2. 五行用等宽小字，不挡住远端指针操作。
		ui.Column().Style(s.Padding(theme.Space(1), theme.Space(2)), s.Radius(theme.Metrics.Radius), s.Background(theme.Colors.Raised.Alpha(.88))).PassThrough(true).Children(func() {
			lines := []func() string{
				func() string {
					value := sampleValue.Get()
					switch value.mode {
					case session.VisualVideo:
						return fmt.Sprintf(d.t("desktop.streamVideo"), remoteDesktopCodecName(value.codec))
					case session.VisualRegion:
						return fmt.Sprintf(d.t("desktop.streamPartialVideo"), remoteDesktopCodecName(value.codec))
					case session.VisualRaster:
						return "JPEG"
					default:
						return d.t("desktop.streamLossless")
					}
				},
				func() string { tab.statusChanged.Get(); return fmt.Sprintf("%d×%d", tab.screen.Dx(), tab.screen.Dy()) },
				func() string { return fmt.Sprintf(d.t("desktop.streamFPS"), sampleValue.Get().frames) },
				func() string {
					if b := sampleValue.Get().bits; b >= 1_000_000 {
						return fmt.Sprintf("%.1f Mbps", b/1_000_000)
					}
					return fmt.Sprintf("%.0f kbps", sampleValue.Get().bits/1_000)
				},
				func() string {
					return fmt.Sprintf(d.t("desktop.streamTotal"), float64(sampleValue.Get().total)/1_000_000)
				},
			}
			for _, line := range lines {
				theme.TextRole(ui.Text(line), kit.TextCodeLabel).PassThrough(true)
			}
		})
	})
}

// remoteDesktopKeyboardBar 挂载桌面软键盘的辅助按键。
func (d *Desktop) remoteDesktopKeyboardBar(tab *remoteDesktopTab) {
	// 1. 主行保留快捷键和四向键，其他按键放入横向滚动行。
	key := func(label, name string) kit.AccessoryKey {
		return kit.AccessoryKey{Label: label, OnClick: func() { tab.sendRemoteDesktopKeyboardKey(name) }}
	}
	modifier := func(label string, mod ui.Modifiers) kit.AccessoryKey {
		return kit.AccessoryKey{Label: label, Selected: func() bool { return tab.keyboardModifiers.Get()&mod != 0 }, OnClick: func() { tab.keyboardModifiers.Set(tab.keyboardModifiers.Peek() ^ mod) }}
	}
	more := []kit.AccessoryKey{
		{Label: d.t("terminal.paste"), OnClick: func() {
			tab.keyboardModifiers.Set(0)
			tab.pasteRemoteDesktop("v", true)
		}},
		key("Enter", "Enter"), key("Del", "Delete"), key("Home", "Home"), key("End", "End"), key("PgUp", "PageUp"), key("PgDn", "PageDown"),
		key("←", "ArrowLeft"), key("↑", "ArrowUp"), key("↓", "ArrowDown"), key("→", "ArrowRight"),
	}
	for i := 1; i <= 12; i++ {
		name := fmt.Sprintf("F%d", i)
		more = append(more, key(name, name))
	}
	for _, combination := range remoteDesktopKeyCombinations {
		more = append(more, kit.AccessoryKey{Label: combination.label, OnClick: func() { tab.keyboardModifiers.Set(0); tab.sendRemoteDesktopChord(combination.keys) }})
	}
	kit.KeyboardAccessoryBar(kit.KeyboardAccessoryBarOpt{
		MoreLabel: d.t("desktop.moreKeys"),
		CanSwipe: func() bool {
			tab.statusChanged.Get()
			return tab.keyboardFocused.Get() && !tab.readOnly.Get() && tab.sendQueue != nil
		},
		Keys: []kit.AccessoryKey{
			{Label: d.t("terminal.hide.keyboard"), Icon: kit.IconChevronDown, OnClick: func() { tab.keyboardFocused.Set(false) }},
			key("Esc", "Escape"), key("Tab", "Tab"), modifier("Ctrl", ui.Ctrl),
			{Label: d.t("terminal.arrow.keys"), OnSwipe: func(k ui.Key) { tab.sendRemoteDesktopKeyboardKey(remoteDesktopNamedKeys[k]) }},
			modifier("Alt", ui.Alt), modifier("Super", ui.Super),
		},
		MoreKeys: append([]kit.AccessoryKey{modifier("Shift", ui.Shift)}, more...),
	})
}
