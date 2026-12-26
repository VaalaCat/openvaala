package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
)

func (*browserTab) isDesktopTab() {}

// getBrowserSessionLabel 只替换菜单和确认中显示的本对话会话名。
func (d *Desktop) getBrowserSessionLabel(tab *browserTab, name string) string {
	// 1. 用对话 ID 比较真实会话名，保留其他会话的原名。
	if name == tab.workspace.record.ID.GetBrowserSessionName() {
		return d.t("browser.thisConversation")
	}
	return name
}

// openBrowser 在对话内选中已有浏览器会话或在指定分栏新建标签。
func (w *desktopConversation) openBrowser(pane *desktopPane, executorID, sessionName string) {
	// 1. 查找同一执行器、同一会话的标签。
	for group := range w.layout.leaves {
		for i, item := range group.tabs {
			if tab, ok := item.(*browserTab); ok && tab.executorID == executorID && tab.sessionName == sessionName {
				w.selectTab(group, i)
				return
			}
		}
	}
	// 2. 创建标签并选中，接入随可见性变化。
	pane.tabs = append(pane.tabs, &browserTab{workspace: w, executorID: executorID, sessionName: sessionName})
	w.selectTab(pane, len(pane.tabs)-1)
	w.layoutChanged = true
}

// getBrowserLinkTarget 返回可复用的浏览器或对话默认执行器上的新会话。
func (w *desktopConversation) getBrowserLinkTarget() (executorID, sessionName string) {
	// 1. 本机和 SSH 执行器还须在当前对话的授权范围中。
	settings := w.record.ExecutorSettings
	available := func(id string) bool {
		if !settings.IsExecutorAvailable(id) {
			return false
		}
		for _, executor := range w.server.executors {
			if executor.ID == id {
				return slices.Contains(executor.Capabilities, defs.ExecutorCapabilityBrowser)
			}
		}
		return id == defs.LocalExecutorID && len(w.server.executors) == 0
	}
	// 2. 优先复用已有标签，其次选默认执行器，再取其他可用执行器。
	for pane := range w.layout.leaves {
		for _, item := range pane.tabs {
			if tab, ok := item.(*browserTab); ok && available(tab.executorID) {
				return tab.executorID, tab.sessionName
			}
		}
	}
	id, _ := getWorkLocation(w.record)
	if available(id) {
		return id, w.record.ID.GetBrowserSessionName()
	}
	for _, executor := range w.server.executors {
		if slices.Contains(executor.Capabilities, defs.ExecutorCapabilityBrowser) && settings.IsExecutorAvailable(executor.ID) {
			return executor.ID, w.record.ID.GetBrowserSessionName()
		}
	}
	return "", ""
}

// openWorkspaceLink 激活对话的浏览器，已接入时新建 Chrome 标签，否则等待发现结果。
func (d *Desktop) openWorkspaceLink(w *desktopConversation, address string) {
	// 1. 无执行器时只提示用户，不自动交给系统浏览器。
	executor, sessionName := w.getBrowserLinkTarget()
	if executor == "" {
		c := ui.Current()
		d.showToast(kit.ToastOpt{Title: d.t("links.unavailable"), Action: d.t("links.fallback"), OnAction: func() { c.OpenURL(address) }})
		return
	}
	// 2. 新选中的标签由可见性副作用接入；已显示的空标签重新查询会话。
	w.openBrowser(w.selectedPane, executor, sessionName)
	tab := w.selectedPane.getSelectedTab().(*browserTab)
	tab.failedLink = ""
	if tab.attachmentID != "" {
		d.controlBrowser(tab, runtime.ControlBrowserParams{Action: runtime.BrowserActionTabNew, URL: address})
		return
	}
	tab.pendingLink = address
	if tab.visible {
		d.refreshBrowser(tab)
	}
}

// syncBrowserVisibility 按窗口、服务器、对话和各分栏选中项接入或停流。
func (d *Desktop) syncBrowserVisibility() {
	// 1. 切换对话或隐藏窗口时，释放原对话的接入。
	w := d.workspace
	if d.windowHidden || d.page != "" || w == nil || w.server == nil || w.server != d.serverConnection || w.server.connectionState != runtimeclient.ConnectionConnected || w.server.clientStopped || w.server.client == nil {
		w = nil
	}
	if old := d.browserWorkspace; old != nil && old != w && old.layout != nil {
		for group := range old.layout.leaves {
			for _, item := range group.tabs {
				if tab, ok := item.(*browserTab); ok && tab.visible {
					d.hideBrowser(tab)
				}
			}
		}
	}
	d.browserWorkspace = w
	if w == nil || w.layout == nil {
		return
	}
	// 2. 分屏独立判断可见性，恢复时仅查询并接入已有会话。
	for group := range w.layout.leaves {
		for index, item := range group.tabs {
			tab, ok := item.(*browserTab)
			if !ok || tab.visible == (index == group.selectedTabIndex) {
				continue
			}
			if tab.visible {
				d.hideBrowser(tab)
				continue
			}
			tab.visible = true
			d.refreshBrowser(tab)
		}
	}
}

// hideBrowser 断开本地接入并作废等待中的响应。
func (d *Desktop) hideBrowser(tab *browserTab) {
	// 1. 取走发送回调，再补发松键并停止接收新输入。
	tab.visible = false
	stopSending := tab.stopSending
	tab.stopSending = nil
	tab.releaseKeys()
	tab.sendQueue = nil

	// 2. 作废本次接入的界面状态。
	tab.pendingLink, tab.failedLink = "", ""
	tab.clipboardReads = 0
	tab.generation++
	tab.loading = false
	tab.cancelPick()
	tab.pageURL = ""
	tab.commandID, tab.commandAction = "", ""
	tab.frame = browserFrame{}
	tab.pickError = ""
	tab.bitmap = nil
	tab.frameVisible = false
	tab.frameVersion++
	tab.pendingFrame = nil
	tab.move = nil
	tab.pressed = false
	tab.pressedMouse = nil
	tab.touchPoints = nil
	tab.preedit = ""
	tab.selection = ui.TextInputRange{}
	tab.addressFocused = false
	tab.tabs = nil
	tab.viewport = ""
	tab.viewportSize = [2]int{}
	tab.tabsOpen.Set(false)
	tab.moreOpen.Set(false)
	tab.devicesOpen.Set(false)
	tab.customViewportOpen.Set(false)
	tab.streamSettingsOpen.Set(false)
	tab.executorsOpen.Set(false)
	tab.canvas.Repaint()
	defer d.browserChanged.Notify()
	// 3. 正常接入由发送回调排空后断开，其余直接释放接入。
	id := tab.attachmentID
	server := tab.workspace.server
	if stopSending != nil {
		stopSending()
	} else if id != "" && server.connectionState == runtimeclient.ConnectionConnected && server.client != nil {
		d.detachBrowser(server.client, id, nil, nil)
	}
	tab.attachmentID = ""
}

// detachBrowser 限时等待输入发完，再通知服务器移除指定接入。
func (d *Desktop) detachBrowser(client runtimeclient.Client, id string, sendingDone <-chan struct{}, cancelSending context.CancelFunc) {
	d.tasks.Go(func() {
		// 1. 等队列排空，超时则取消发送。
		if sendingDone != nil {
			drainCtx, cancelDrain := context.WithTimeout(d.ctx, 5*time.Second)
			select {
			case <-sendingDone:
			case <-drainCtx.Done():
			}
			cancelDrain()
			cancelSending()
		}
		// 2. 单独限时等待服务器完成断开。
		ctx, cancel := context.WithTimeout(d.ctx, 5*time.Second)
		defer cancel()
		_ = client.DetachBrowser(ctx, &runtimeprotocol.BrowserDetachParams{AttachmentID: id})
	})
}

// refreshBrowser 查询本机或 SSH 的会话列表，仅接入已选中的会话。
func (d *Desktop) refreshBrowser(tab *browserTab) {
	// 1. 合并重复查询，固定工作区与接入代次。
	if tab.loading || !tab.visible {
		return
	}
	defer d.browserChanged.Notify()
	tab.loading = true
	tab.failure = ""
	generation, client := tab.generation, tab.workspace.server.client
	params := &runtime.ListBrowserSessionsParams{ConversationID: tab.workspace.record.ID, ExecutorID: tab.executorID}
	// 2. 保存列表，未创建会话时等用户提交地址。
	d.tasks.Go(func() {
		result, err := client.ListBrowserSessions(d.ctx, params)
		d.window.Update(func() {
			if generation != tab.generation {
				return
			}
			defer d.browserChanged.Notify()
			tab.loading = false
			if err != nil {
				tab.failure = getBrowserFailure(err)
				tab.failedLink, tab.pendingLink = tab.pendingLink, ""
				return
			}
			tab.sessions = result.Sessions
			if tab.attachmentID != "" {
				return
			}
			for _, info := range result.Sessions {
				if info.SessionName == tab.sessionName {
					if !info.Enabled {
						tab.failure = "browser.disabled"
						tab.failedLink, tab.pendingLink = tab.pendingLink, ""
						return
					}
					d.attachBrowser(tab, "")
					return
				}
			}
			if tab.pendingLink != "" {
				d.attachBrowser(tab, tab.pendingLink)
			}
		})
	})
}

// attachBrowser 请求指定会话，接入成功后依次发送输入并交付先到的通知。
func (d *Desktop) attachBrowser(tab *browserTab, address string) {
	// 1. 只有显式导航才携带页面地址。
	if !tab.visible || tab.loading || tab.attachmentID != "" {
		return
	}
	if address != "" {
		tab.pendingLink, tab.failedLink = "", ""
	}
	tab.generation++
	defer d.browserChanged.Notify()
	tab.loading = true
	tab.failure = ""
	server := tab.workspace.server
	server.browserAttaches++
	client, generation := server.client, tab.generation
	params := &runtime.AttachBrowserParams{ConversationID: tab.workspace.record.ID, ExecutorID: tab.executorID, SessionName: tab.sessionName, OpenURL: address, Config: json.RawMessage(fmt.Sprintf(`{"type":"config","maxFps":%d,"pacing":"push"}`, d.preferences.BrowserStream.MaxFPS))}
	if address != "" {
		params.Quality = d.preferences.BrowserStream.Quality
	}
	// 2. 迟到的成功响应只释放原接入。
	d.tasks.Go(func() {
		result, err := client.AttachBrowser(d.ctx, params)
		d.window.Update(func() {
			server.browserAttaches--
			defer func() {
				if server.browserAttaches == 0 {
					server.earlyBrowserEvents = nil
				}
			}()
			if generation != tab.generation || client != server.client || d.closed {
				if err == nil {
					d.detachBrowser(client, result.AttachmentID, nil, nil)
				}
				return
			}
			defer d.browserChanged.Notify()
			tab.loading = false
			if err != nil {
				tab.failure = getBrowserFailure(err)
				tab.failedLink, tab.pendingLink = cmp.Or(tab.pendingLink, address), ""
				return
			}
			tab.failedLink = ""
			id := result.AttachmentID
			tab.attachmentID = id
			tab.frameVersion++
			if target := tab.pendingLink; target != "" {
				d.controlBrowser(tab, runtime.ControlBrowserParams{Action: runtime.BrowserActionTabNew, URL: target})
			}
			// 3. 单个发送任务保持输入顺序，不在 UI 线程等待网络。
			ctx, cancel := context.WithCancel(d.ctx)
			queue, sendingDone := make(chan json.RawMessage, 64), make(chan struct{})
			tab.sendQueue = queue
			tab.stopSending = func() {
				if tab.visible {
					cancel()
					d.stopBrowser(tab, "browser.overload")
				} else if tab.attachmentID == id && server.client == client && server.connectionState == runtimeclient.ConnectionConnected {
					close(queue)
					d.detachBrowser(client, id, sendingDone, cancel)
				} else {
					cancel()
				}
			}
			d.tasks.Go(func() {
				defer close(sendingDone)
				for {
					select {
					case <-ctx.Done():
						return
					case payload, open := <-queue:
						if !open {
							return
						}
						if err := client.SendBrowser(ctx, &runtimeprotocol.BrowserMessageParams{AttachmentID: id, Payload: payload}); err != nil {
							if ctx.Err() != nil {
								return
							}
							d.window.Update(func() {
								if tab.attachmentID == id {
									d.stopBrowser(tab, cmp.Or(tab.failure, "browser.disconnected"))
								}
							})
							return
						}
					}
				}
			})
			// 4. 按到达顺序处理接入响应前已经送到主线程的通知。
			for _, event := range server.earlyBrowserEvents {
				switch e := event.(type) {
				case *runtimeclient.BrowserEventReceived:
					if e.AttachmentID == id {
						d.handleBrowserEvent(tab, e.Payload)
					}
				case *runtimeclient.BrowserFrameReceived:
					if e.AttachmentID == id {
						d.handleBrowserFrame(tab, e)
					}
				case *runtimeclient.BrowserClosedEvent:
					if e.AttachmentID == id {
						d.stopBrowser(tab, getBrowserFailure(errors.New(e.Reason)))
					}
				}
			}
		})
	})
}

// stopBrowser 结束当前接入并保留可重试的错误提示。
func (d *Desktop) stopBrowser(tab *browserTab, failure string) {
	// 1. 清除接入，保持当前可见标签等待手动重试。
	d.hideBrowser(tab)
	tab.visible = true
	tab.failure = failure
	d.browserChanged.Notify()
}

// routeBrowserEvent 按服务器和接入标识将通知交给可见分栏。
func (d *Desktop) routeBrowserEvent(server *serverConnection, id string, event runtimeclient.ClientEvent) {
	// 1. 查找选中的接入，已切换的页面不接收旧帧。
	if w := d.browserWorkspace; w != nil && w.server == server {
		for pane := range w.layout.leaves {
			tab, ok := pane.getSelectedTab().(*browserTab)
			if !ok || id == "" || tab.attachmentID != id {
				continue
			}
			switch e := event.(type) {
			case *runtimeclient.BrowserEventReceived:
				d.handleBrowserEvent(tab, e.Payload)
			case *runtimeclient.BrowserFrameReceived:
				d.handleBrowserFrame(tab, e)
			case *runtimeclient.BrowserClosedEvent:
				tab.attachmentID = ""
				d.stopBrowser(tab, getBrowserFailure(errors.New(e.Reason)))
			}
			return
		}
	}
	// 2. 接入响应尚未回到主线程时暂存同连接通知。
	if server.browserAttaches > 0 {
		server.earlyBrowserEvents = append(server.earlyBrowserEvents, event)
	}
}

// handleBrowserEvent 更新页面信息、剪贴板或清屏。
func (d *Desktop) handleBrowserEvent(tab *browserTab, payload json.RawMessage) {
	// 1. 读取事件类型和控制字段。
	var header struct {
		// Type 是串流事件类别。
		Type string `json:"type"`
	}
	if json.Unmarshal(payload, &header) != nil {
		return
	}
	var event struct {
		// Tabs 是远端标签页列表。
		Tabs []chromeTab `json:"tabs"`
		// URL 是当前地址。
		URL string `json:"url"`
	}
	if (header.Type == "tabs" || header.Type == "url") && json.Unmarshal(payload, &event) != nil {
		return
	}
	switch header.Type {
	case "clipboard":
		if tab.clipboardReads == 0 {
			return
		}
		tab.clipboardReads--
		var data struct {
			Text  string          `json:"text"`
			Error json.RawMessage `json:"error"`
		}
		if json.Unmarshal(payload, &data) == nil && data.Text != "" && (len(data.Error) == 0 || string(data.Error) == "null") {
			tab.clipboard.SetText(data.Text)
		}
	case "tabs":
		defer d.browserChanged.Notify()
		tab.tabs = event.Tabs
		for _, item := range event.Tabs {
			if !item.Active {
				continue
			}
			tab.pageURL = getBrowserPageURL(item.URL)
			if !tab.addressFocused {
				tab.address.Set(item.URL)
			}
			title := strings.TrimSpace(item.Title)
			if title == "" {
				if address, err := url.Parse(item.URL); err == nil && !(address.Scheme == "chrome" && address.Hostname() == "newtab") {
					title = address.Hostname()
				}
			}
			if title != tab.pageTitle {
				tab.pageTitle = title
				tab.workspace.tabListChanged.Notify()
			}
			break
		}
	case "url":
		defer d.browserChanged.Notify()
		tab.pageURL = getBrowserPageURL(event.URL)
		if !tab.addressFocused {
			tab.address.Set(event.URL)
		}
		for i := range tab.tabs {
			if tab.tabs[i].Active {
				tab.tabs[i].URL = event.URL
			}
		}
	case "command", "result":
		var command struct {
			ID     string `json:"id"`
			Action string `json:"action"`
		}
		if json.Unmarshal(payload, &command) != nil || command.ID == "" || strings.Contains(strings.ToLower(command.Action), "viewport") {
			return
		}
		id := command.ID
		if header.Type == "command" {
			tab.commandID, tab.commandAction = id, command.Action
			d.browserChanged.Notify()
		} else if tab.commandID == id {
			tab.commandID, tab.commandAction = "", ""
			d.browserChanged.Notify()
		}
	case "console", "page_error":
		var log struct {
			Level  *string `json:"level"`
			Text   string  `json:"text"`
			URL    string  `json:"url"`
			Line   int     `json:"line"`
			Column int     `json:"column"`
		}
		if json.Unmarshal(payload, &log) != nil {
			return
		}
		level := ""
		if log.Level != nil {
			level = *log.Level
		} else if header.Type == "page_error" {
			level = "error"
		}
		if len(tab.logs) == 200 {
			copy(tab.logs, tab.logs[1:])
			tab.logs = tab.logs[:199]
		}
		tab.logs = append(tab.logs, browserLog{
			reference: &defs.ReferenceContent{
				Source: defs.ReferenceSource{
					Kind:      defs.ReferenceKindBrowserLog,
					URI:       tab.pageURL,
					LogLevel:  level,
					SourceURL: log.URL,
					StartLine: log.Line,
					Column:    log.Column,
				},
				Excerpt: log.Text,
			},
			isError: header.Type == "page_error" || level == "error",
		})
		d.browserChanged.Notify()
	case "error":
		defer d.browserChanged.Notify()
		tab.failure = "browser.failed"
	case "frame_clear":
		defer d.browserChanged.Notify()
		tab.releaseKeys()
		tab.canvas.Repaint()
		tab.cancelPick()
		tab.move = nil
		tab.pressedMouse = nil
		tab.touchPoints = nil
		tab.frame = browserFrame{}
		tab.pickError = ""
		tab.frameVersion++
		tab.frameVisible = false
		tab.pendingFrame = nil
	}
}

// handleBrowserFrame 记录随图片到达的视口和地址，提交最新候选。
func (d *Desktop) handleBrowserFrame(tab *browserTab, frame *runtimeclient.BrowserFrameReceived) {
	// 1. 读取设备尺寸并检查正在等待的拾取。
	var device browserDevice
	if len(frame.Metadata) > 0 && json.Unmarshal(frame.Metadata, &device) != nil {
		return
	}
	if pick := tab.pick; pick != nil && pick.phase == browserPickingElement && device.Width > 0 && device.Height > 0 && device != tab.frame.device {
		tab.cancelPick()
		tab.pickError = d.t("browser.changed")
		d.browserChanged.Notify()
	}
	// 2. 保存最新候选并安排解码。
	tab.pendingFrame = &browserFrameCandidate{jpeg: frame.JPEG, device: device, pageURL: tab.pageURL}
	d.decodeLatestBrowserFrame(tab)
}

// decodeLatestBrowserFrame 串行解码最新候选，在主线程交付仍有效的画面。
func (d *Desktop) decodeLatestBrowserFrame(tab *browserTab) {
	// 1. 解码空闲时取走最新候选并记录接入代次。
	if tab.decodingFrame || tab.pendingFrame == nil {
		return
	}
	frame := tab.pendingFrame
	tab.pendingFrame = nil
	tab.decodingFrame = true
	version := tab.frameVersion
	d.tasks.Go(func() {
		// 2. 在后台解码 JPEG 并转换为 RGBA。
		var rgba *image.RGBA
		if img, err := jpeg.Decode(bytes.NewReader(frame.jpeg)); err == nil {
			rgba = image.NewRGBA(img.Bounds())
			draw.Draw(rgba, rgba.Bounds(), img, image.Point{}, draw.Src)
		}
		// 3. 只更新仍有效的画面，再处理最新候选。
		d.window.Update(func() {
			tab.decodingFrame = false
			defer d.decodeLatestBrowserFrame(tab)
			if version != tab.frameVersion || rgba == nil {
				return
			}
			decoded := browserFrame{pixels: rgba, url: frame.pageURL, device: frame.device}
			if pick := tab.pick; pick != nil && pick.phase != browserSelecting {
				pick.latest = decoded
				return
			}
			first := !tab.frameVisible
			tab.displayBrowserFrame(decoded)
			if first {
				d.browserChanged.Notify()
			}
		})
	})
}

// setReadOnly 切换网页输入模式，开启前先松开远端输入。
func (tab *browserTab) setReadOnly(readOnly bool) {
	// 1. 结束远端手势并清空尚未提交的移动与组字。
	if readOnly {
		tab.releaseKeys()
		tab.releasePointerInput()
		tab.move = nil
		tab.preedit = ""
		tab.selection = ui.TextInputRange{}
	}
	// 2. 更新本标签页的工具栏和输入模式。
	tab.readOnly.Set(readOnly)
}

// releaseKeys 松开已发出但还未释放的键盘按键。
func (tab *browserTab) releaseKeys() {
	// 1. 取出并清空待补发的松键事件。
	keyUps := make([]map[string]any, 0, len(tab.pressedKeys))
	for _, keyUp := range tab.pressedKeys {
		keyUps = append(keyUps, keyUp)
	}
	clear(tab.pressedKeys)
	// 2. 补发每个按键的松开事件。
	for _, keyUp := range keyUps {
		tab.send(keyUp)
	}
}

// releasePointerInput 松开已发出的鼠标按键和触摸手势。
func (tab *browserTab) releasePointerInput() {
	// 1. 在最近发送的位置松开按钮。
	if mouse := tab.pressedMouse; mouse != nil {
		tab.pressedMouse = nil
		mouse["eventType"], mouse["buttons"] = "mouseReleased", 0
		tab.send(mouse)
	}
	// 2. 取消整组触摸。
	if len(tab.touchPoints) > 0 {
		tab.touchPoints = tab.touchPoints[:0]
		tab.send(map[string]any{"type": "input_touch", "eventType": "touchCancel", "touchPoints": tab.touchPoints})
	}
}

// send 将浏览器消息编码后送往本接入，队列过载时停止发送。
func (tab *browserTab) send(message map[string]any) {
	// 1. 只读时丢弃网页输入，保留配置消息。
	if tab.readOnly.Peek() {
		switch message["type"] {
		case "input_mouse", "input_keyboard", "input_insert_text", "input_touch", "input_read_clipboard":
			return
		}
	}
	// 2. 未接入时忽略消息，正常时按序入队。
	if tab.sendQueue == nil {
		return
	}
	payload, err := json.Marshal(message)
	if err != nil {
		return
	}
	select {
	case tab.sendQueue <- payload:
		if message["type"] == "input_read_clipboard" {
			tab.clipboardReads++
		}
	default:
		stopSending := tab.stopSending
		tab.sendQueue, tab.stopSending = nil, nil
		if stopSending != nil {
			stopSending()
		}
	}
}

// controlBrowser 将页面操作交给当前执行器，按接入代次更新结果。
func (d *Desktop) controlBrowser(tab *browserTab, p runtime.ControlBrowserParams) {
	// 1. 固定本次操作的会话和执行位置。
	if p.Action == runtime.BrowserActionTabNew || p.Action == runtime.BrowserActionOpen {
		tab.pendingLink, tab.failedLink = "", ""
	}
	p.ConversationID = tab.workspace.record.ID
	p.ExecutorID = tab.executorID
	p.SessionName = tab.sessionName
	generation, client := tab.generation, tab.workspace.server.client
	// 2. 操作失败时显示本地化提示，结束会话后移除接入。
	d.tasks.Go(func() {
		err := client.ControlBrowser(d.ctx, &p)
		d.window.Update(func() {
			if generation != tab.generation {
				return
			}
			defer d.browserChanged.Notify()
			if err != nil {
				tab.failure = getBrowserFailure(err)
				if p.Action == runtime.BrowserActionTabNew {
					tab.failedLink = p.URL
				}
				return
			}
			tab.failure = ""
			if p.Action == runtime.BrowserActionClose {
				d.stopBrowser(tab, "browser.ended")
			}
		})
	})
}

// getBrowserFailure 按服务端错误文本选择本地化提示。
func getBrowserFailure(err error) string {
	// 1. 读取协议错误消息，未知错误只显示操作失败。
	reason := err.Error()
	var response *runtimeclient.ResponseError
	if errors.As(err, &response) {
		reason = response.Message
	}
	switch reason {
	case runtime.ErrBrowserUnavailable.Error(), runtime.ErrBrowserNotExecutable.Error(), runtime.ErrUnsupportedBrowserResponse.Error():
		return "browser.install"
	case runtime.ErrBrowserStreamUnavailable.Error():
		return "browser.disabled"
	case runtime.ErrInvalidBrowserURL.Error():
		return "browser.invalidURL"
	case runtime.ErrBrowserSessionEnded.Error(), runtime.ErrBrowserSessionNotFound.Error():
		return "browser.ended"
	case runtime.ErrBrowserInputOverloaded.Error():
		return "browser.overload"
	case runtime.ErrBrowserStreamDisconnected.Error(), runtime.ErrBrowserExecutorUnavailable.Error(), runtime.ErrBrowserOperationTimedOut.Error():
		return "browser.disconnected"
	default:
		return "browser.failed"
	}
}

var browserBareDomain = regexp.MustCompile(`^[^:/?#\s]+\.[^:/?#\s]+(?::[0-9]+)?(?:[/?#]|$)`)
var browserLocalPort = regexp.MustCompile(`^:[0-9]+(?:[/?#]|$)`)

// normalizeBrowserURL 补全地址栏的主机或本机端口，只返回 HTTP(S) 地址。
func normalizeBrowserURL(address string) string {
	// 1. 提取未带协议的主机，识别回环、IPv4 和 IPv6。
	address = strings.TrimSpace(address)
	host := address
	if end := strings.IndexAny(host, "/?#"); end >= 0 {
		host = host[:end]
	}
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	switch {
	case browserLocalPort.MatchString(address):
		address = "http://localhost" + address
	case strings.EqualFold(host, "localhost") || net.ParseIP(strings.Trim(host, "[]")) != nil:
		address = "http://" + address
	case browserBareDomain.MatchString(address):
		address = "https://" + address
	}
	// 2. 保留已校验地址的路径、查询和片段。
	parsed, err := url.Parse(address)
	if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || strings.IndexFunc(address, unicode.IsSpace) >= 0 {
		return ""
	}
	return parsed.Scheme + address[strings.IndexByte(address, ':'):]
}

var browserQualities = [...]int{70, 85, 92}
var browserFrameRates = [...]int{15, 30, 60}

// browserToolbar 显示导航、地址栏、标签页列表、视口和会话菜单。
func (d *Desktop) browserToolbar(pane *desktopPane, tab *browserTab) {
	// 1. 按分栏实际宽度切换布局，窗口与分屏变化都只在跨过断点时重建。
	t := kit.GetTheme()
	row := ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(t.Space(2)))
	size := row.Size()
	threshold := kit.GetTheme().Space(105)
	row.Children(func() {
		ui.DynamicOn(func() bool { return size.Get().Width > 0 && size.Get().Width < threshold }, func(compact bool) { d.browserToolbarContent(pane, tab, compact, nil) })
	})
}

func (d *Desktop) browserToolbarContent(pane *desktopPane, tab *browserTab, compact bool, nav *kit.NavBarOpt) {
	// 1. 导航按钮和独立接收回车的单行地址栏。
	t := kit.GetTheme()
	actionSize := t.IconButtonStyle(kit.IconButtonToolbar).Target
	disconnected := func() bool { d.browserChanged.Get(); return tab.attachmentID == "" }
	picking := func() bool { d.browserChanged.Get(); return tab.pick != nil }

	navigationActions := [...]struct {
		action runtime.BrowserAction
		icon   *ui.SVG
	}{{runtime.BrowserActionBack, kit.IconChevronLeft}, {runtime.BrowserActionForward, kit.IconChevronRight}, {runtime.BrowserActionReload, kit.IconRefresh}}
	navigation := func() {
		ui.Row().Style(s.Gap(t.Metrics.ActionGap), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			for _, item := range navigationActions {
				if compact && item.action != runtime.BrowserActionBack {
					continue
				}
				label := d.t("browser." + string(item.action))
				kit.IconButtonWith(item.icon, label, kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: label}).Key(item.action).Disabled(disconnected).OnClick(func() { d.controlBrowser(tab, runtime.ControlBrowserParams{Action: item.action}) })
			}
		})
	}
	addressBar := func() {
		ui.Show(picking, func() {
			t.TextRole(ui.Text(d.t("browser.pickHint")).Style(s.Grow(1), s.MinWidth(0), s.Shrink(1), s.SingleLine(true), s.Ellipsis("…")), kit.TextCaption).Style(s.TextColor(t.Colors.TextSecondary))
		}, func() {
			address := &tab.address
			if compact {
				address = ui.NewSignal(compactBrowserAddress(tab.address.Peek()))
				ui.Watch(tab.address.Get, func(raw, _ string) {
					if !tab.addressFocused {
						address.Set(compactBrowserAddress(raw))
					}
				})
			}
			input := kit.ToolbarInput(address, kit.InputOpt{Placeholder: d.t("browser.address")})
			if compact {
				input.OnChange(func() {
					if tab.addressFocused {
						tab.address.Set(address.Peek())
					}
				})
			}
			if nav != nil {
				input.Style(s.Width(s.Fill))
			} else {
				input.Style(s.Width(0))
			}
			input.Key("address").Label(d.t("browser.address")).OnFocus(func(focused bool) {
				tab.addressFocused = focused
				if compact {
					raw := tab.address.Peek()
					if !focused {
						raw = compactBrowserAddress(raw)
					}
					address.Set(raw)
				}
			})
			ui.OnCleanup(func() { tab.addressFocused = false })
			input.OnTextKey(func(k ui.TextKey) bool {
				if k.Key != ui.KeyEnter {
					return false
				}
				address := normalizeBrowserURL(k.Text())
				if address == "" {
					tab.failure = "browser.invalidURL"
					d.browserChanged.Notify()
					return true
				}
				if tab.attachmentID == "" {
					d.attachBrowser(tab, address)
				} else {
					d.controlBrowser(tab, runtime.ControlBrowserParams{Action: runtime.BrowserActionOpen, URL: address})
				}
				return true
			})
		})
	}
	pickLabel := d.t("browser.pick")
	togglePick := func() {
		tab.pickError = ""
		if tab.pick != nil {
			tab.cancelPick()
		} else {
			tab.releaseKeys()
			tab.releasePointerInput()
			tab.pick = &browserSelection{phase: browserSelecting}
			tab.move = nil
			tab.pressed = false
			tab.preedit = ""
			tab.selection = ui.TextInputRange{}
			tab.canvas.Focus()
		}
		d.browserChanged.Notify()
	}
	// 2. 两种宽度共用标签、视口和串流操作。
	tabsMenu := func(panel ui.Element, highlight *ui.Signal[ui.Element]) {
		panel.Key("tabs-menu").Style(s.Width(kit.GetTheme().Space(76)))
		ui.ScrollView().Style(s.MaxHeight(320), s.Shrink(1)).Children(func() {
			ui.For(func() []chromeTab { d.browserChanged.Get(); return slices.Clone(tab.tabs) }, func(item chromeTab) chromeTab { return item }, func(item chromeTab) {
				ui.Row().Key(item.ID).Style(s.Align(s.Center)).Children(func() {
					kit.ListRow(kit.ListRowOpt{PopoverHighlight: highlight, Title: cmp.Or(item.Title, item.URL), Description: item.URL, Selected: item.Active}).Key(item.ID).Style(s.Grow(1), s.MinWidth(0)).OnClick(func() {
						tab.tabsOpen.Set(false)
						d.controlBrowser(tab, runtime.ControlBrowserParams{Action: runtime.BrowserActionTabSelect, TabID: item.ID})
					})
					kit.IconButtonTip(kit.IconX, d.t("browser.closeTab")).Key("close-" + item.ID).OnClick(func() {
						d.controlBrowser(tab, runtime.ControlBrowserParams{Action: runtime.BrowserActionTabClose, TabID: item.ID})
					})
				})
			})
		})
		kit.MenuSeparator()
		kit.ListRow(kit.ListRowOpt{PopoverHighlight: highlight, Title: d.t("browser.newTab")}).OnClick(func() {
			tab.tabsOpen.Set(false)
			d.controlBrowser(tab, runtime.ControlBrowserParams{Action: runtime.BrowserActionTabNew})
		})
	}
	selectDevice := func(preset string) {
		tab.devicesOpen.Set(false)
		if preset == "custom" {
			tab.moreOpen.Set(false)
			tab.customViewportOpen.Set(true)
			return
		}
		defer d.browserChanged.Notify()
		tab.viewport = preset
		tab.viewportSize = [2]int{}
		if preset != "auto" {
			width, height := 1920, 1080
			if preset == "phone" {
				width, height = 390, 844
			}
			d.controlBrowser(tab, runtime.ControlBrowserParams{Action: runtime.BrowserActionViewport, Width: width, Height: height})
		}
	}
	deviceMenu := func(panel ui.Element, highlight *ui.Signal[ui.Element]) {
		panel.Key("device-menu").Style(s.Width(kit.GetTheme().Space(62)))
		for _, preset := range []string{"auto", "desktop", "phone", "custom"} {
			kit.ListRow(kit.ListRowOpt{PopoverHighlight: highlight, Title: d.t("browser." + preset), Selected: tab.viewport == preset}).Key(preset).OnClick(func() { selectDevice(preset) })
		}
		kit.InlineHint(d.t("browser.shared"), false)
	}
	// 2. 两种布局共用串流选项及其保存和发送操作。
	streamChanged := ui.NewSignal(struct{}{})
	streamGroups := []struct {
		title, hint, menuTitle string
		options                []kit.MenuItem
	}{
		{title: "browser.frameRate", hint: "browser.frameRateImmediate", menuTitle: "browser.frameRateGroup"},
		{title: "browser.quality", hint: "browser.qualityNextLaunch", menuTitle: "browser.qualityGroup"},
	}
	for _, fps := range browserFrameRates {
		streamGroups[0].options = append(streamGroups[0].options, kit.MenuItem{Title: fmt.Sprintf("%d FPS", fps), KeepOpen: true,
			State: func() kit.MenuItemState {
				streamChanged.Get()
				return kit.MenuItemState{Checked: d.preferences.BrowserStream.MaxFPS == fps}
			}, OnSelect: func() {
				d.preferences.BrowserStream.MaxFPS = fps
				streamChanged.Notify()
				d.savePreferencesWithToast()
				tab.send(map[string]any{"type": "config", "maxFps": fps, "pacing": "push"})
			}})
	}
	for i, quality := range browserQualities {
		label := [...]string{"browser.qualityLow", "browser.qualityStandard", "browser.qualityHigh"}[i]
		streamGroups[1].options = append(streamGroups[1].options, kit.MenuItem{Title: d.t(label), KeepOpen: true,
			State: func() kit.MenuItemState {
				streamChanged.Get()
				return kit.MenuItemState{Checked: d.preferences.BrowserStream.Quality == quality}
			}, OnSelect: func() {
				d.preferences.BrowserStream.Quality = quality
				streamChanged.Notify()
				d.savePreferencesWithToast()
			}})
	}
	streamMenu := func(panel ui.Element, highlight *ui.Signal[ui.Element]) {
		panel.Style(s.Width(t.Space(59)))
		for i, group := range streamGroups {
			if i > 0 {
				kit.MenuSeparator()
			}
			ui.Row().Style(s.Height(actionSize), s.Padding(0, t.Space(2)), s.Gap(t.Space(2)), s.Align(s.Center)).Children(func() {
				t.TextRole(ui.Text(d.t(group.title)), kit.TextUI)
				t.TextRole(ui.Text(d.t(group.hint)), kit.TextCaption).Style(s.TextColor(t.Colors.TextSecondary))
			})
			for _, option := range group.options {
				ui.DynamicOn(func() bool { return option.State().Checked }, func(checked bool) {
					kit.ListRow(kit.ListRowOpt{PopoverHighlight: highlight, Title: option.Title, Selected: checked}).OnClick(option.OnSelect)
				})
			}
		}
	}
	toggleMore := func() {
		tab.confirmEnd.Set(false)
		tab.executorsOpen.Set(false)
		tab.moreOpen.Set(!tab.moreOpen.Peek())
		if tab.moreOpen.Peek() {
			d.refreshBrowser(tab)
		}
	}
	var more ui.Element
	readOnlyLabel := d.t("browser.readOnly")
	toggleReadOnly := func() { tab.setReadOnly(!tab.readOnly.Peek()) }
	rightActions := func() {
		kit.IconButtonWith(kit.IconCrosshair, pickLabel, kit.IconButtonOpt{Size: kit.IconButtonToolbar, ActiveFunc: picking, Tooltip: pickLabel}).Key("browser.pick").Disabled(func() bool { d.browserChanged.Get(); return !tab.frameVisible || tab.frame.pixels == nil }).OnClick(togglePick)
		if !compact {
			count := kit.CountIconButton(func() int { d.browserChanged.Get(); return len(tab.tabs) }, d.t("browser.tabs"), kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: d.t("browser.tabs"), ActiveFunc: tab.tabsOpen.Get}).Key("tabs").Disabled(disconnected)
			count.OnClick(func() { tab.tabsOpen.Set(!tab.tabsOpen.Peek()) })
			kit.Popover(count, &tab.tabsOpen, tabsMenu)
			device := kit.IconButtonWith(kit.IconMonitor, d.t("browser.viewport"), kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: d.t("browser.viewport"), ActiveFunc: tab.devicesOpen.Get}).Key("devices").Disabled(disconnected)
			device.OnClick(func() { tab.devicesOpen.Set(!tab.devicesOpen.Peek()) })
			kit.Popover(device, &tab.devicesOpen, deviceMenu)
			stream := kit.IconButtonWith(kit.IconSettings, d.t("browser.streamSettings"), kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: d.t("browser.streamSettings"), ActiveFunc: tab.streamSettingsOpen.Get}).Key("stream-settings")
			stream.OnClick(func() { tab.streamSettingsOpen.Set(!tab.streamSettingsOpen.Peek()) })
			kit.Popover(stream, &tab.streamSettingsOpen, streamMenu)
			readOnly := kit.IconButtonWith(kit.IconEye, readOnlyLabel, kit.IconButtonOpt{Size: kit.IconButtonToolbar, ActiveFunc: tab.readOnly.Get, ActiveLabel: readOnlyLabel}).Key("browser.readOnly").Checked(&tab.readOnly).OnClick(toggleReadOnly)
			kit.TooltipWith(readOnly, kit.TooltipOpt{DynamicText: func() string {
				if tab.readOnly.Get() {
					return d.t("browser.readOnlyOn")
				}
				return d.t("browser.readOnlyOff")
			}})
		}
		d.browserConsoleButton(tab)
		more = kit.IconButtonWith(kit.IconEllipsis, d.t("browser.more"), kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: d.t("browser.more"), ActiveFunc: tab.moreOpen.Get}).Key("more")
		if !compact {
			more.OnClick(toggleMore)
		}
	}
	if nav != nil {
		if !d.preferences.Workspace.IsNarrow() && d.preferences.Workspace.SidebarOpen {
			nav.Leading = nil
			if tab.attachmentID != "" {
				nav.Leading = &kit.IconAction{Icon: kit.IconChevronLeft, Label: d.t("browser.back"), OnClick: func() { d.controlBrowser(tab, runtime.ControlBrowserParams{Action: runtime.BrowserActionBack}) }}
			}
		}
		nav.Center = addressBar
		nav.Title = ""
	} else {
		navigation()
		addressBar()
		ui.Row().Style(s.Gap(t.Metrics.ActionGap), s.Align(s.Center), s.NoShrink(true)).Children(rightActions)
	}
	if compact {
		// 3. 菜单与工具栏共用开关，标签、执行器和会话各自更新菜单行。
		var actions []kit.IconAction
		for _, item := range navigationActions {
			if nav == nil && item.action == runtime.BrowserActionBack {
				continue
			}
			actions = append(actions, kit.IconAction{Icon: item.icon, Label: d.t("browser." + string(item.action)), Disabled: disconnected, OnClick: func() { d.controlBrowser(tab, runtime.ControlBrowserParams{Action: item.action}) }})
		}
		entries := []kit.MenuItem{{IconActions: actions}, {Separator: true}}
		if nav != nil {
			entries = append(entries, kit.MenuItem{Title: d.t("mobile.panels"), Icon: kit.IconPanelRight, OnSelect: func() { ws := &d.preferences.Workspace; ws.ToggleDock(&ws.Right) }})
		}
		needsConnection := func() kit.MenuItemState { return kit.MenuItemState{Disabled: disconnected()} }
		pages := ui.NewMemoFunc(func() []chromeTab {
			d.browserChanged.Get()
			return slices.Clone(tab.tabs)
		}, slices.Equal[[]chromeTab])
		tabs := kit.MenuItem{Title: d.t("browser.tabs"), State: needsConnection, Children: []kit.MenuItem{{Rows: func() []kit.MenuItem {
			var rows []kit.MenuItem
			var activeID string
			for _, page := range pages.Get() {
				if page.Active {
					activeID = page.ID
				}
				rows = append(rows, kit.MenuItem{Title: cmp.Or(page.Title, page.URL), Checked: page.Active, OnSelect: func() {
					d.controlBrowser(tab, runtime.ControlBrowserParams{Action: runtime.BrowserActionTabSelect, TabID: page.ID})
				}})
			}
			rows = append(rows, kit.MenuItem{Title: d.t("browser.newTab"), OnSelect: func() { d.controlBrowser(tab, runtime.ControlBrowserParams{Action: runtime.BrowserActionTabNew}) }})
			if activeID != "" {
				rows = append(rows, kit.MenuItem{Title: d.t("browser.closeTab"), KeepOpen: true, OnSelect: func() {
					d.controlBrowser(tab, runtime.ControlBrowserParams{Action: runtime.BrowserActionTabClose, TabID: activeID})
				}})
			}
			return rows
		}}}}
		devices := kit.MenuItem{Title: d.t("browser.viewport"), State: needsConnection}
		for _, preset := range []string{"auto", "desktop", "phone", "custom"} {
			devices.Children = append(devices.Children, kit.MenuItem{Title: d.t("browser." + preset), State: func() kit.MenuItemState {
				d.browserChanged.Get()
				return kit.MenuItemState{Checked: tab.viewport == preset}
			}, OnSelect: func() { selectDevice(preset) }})
		}
		browserExecutorIDs := ui.NewMemoFunc(func() []string {
			d.connectionChanged.Get()
			tab.workspace.getRootSessionTab().optionsChanged.Get()
			var ids []string
			for _, e := range tab.workspace.server.executors {
				if slices.Contains(e.Capabilities, defs.ExecutorCapabilityBrowser) && tab.workspace.record.ExecutorSettings.IsExecutorAvailable(e.ID) {
					ids = append(ids, e.ID)
				}
			}
			return ids
		}, slices.Equal[[]string])
		executors := kit.MenuItem{Title: d.t("browser.executor"), State: func() kit.MenuItemState {
			return kit.MenuItemState{Value: tab.executorID, Disabled: len(browserExecutorIDs.Get()) == 0}
		}, Children: []kit.MenuItem{{Rows: func() []kit.MenuItem {
			var rows []kit.MenuItem
			for _, id := range browserExecutorIDs.Get() {
				rows = append(rows, kit.MenuItem{Title: id, Checked: id == tab.executorID, OnSelect: func() {
					tab.workspace.openBrowser(pane, id, tab.workspace.record.ID.GetBrowserSessionName())
				}})
			}
			return rows
		}}}}
		separator := kit.MenuItem{Separator: true}
		entries = append(entries, tabs, separator, kit.MenuItem{Title: readOnlyLabel, Icon: kit.IconEye, State: func() kit.MenuItemState {
			return kit.MenuItemState{Checked: tab.readOnly.Get()}
		}, OnSelect: toggleReadOnly})
		if nav != nil {
			entries = append(entries, kit.MenuItem{Title: pickLabel, Icon: kit.IconCrosshair, State: func() kit.MenuItemState {
				return kit.MenuItemState{Checked: picking(), Disabled: !tab.frameVisible || tab.frame.pixels == nil}
			}, OnSelect: togglePick}, kit.MenuItem{Title: d.t("browser.console"), Icon: kit.IconTerminal, State: func() kit.MenuItemState { return kit.MenuItemState{Checked: tab.consoleOpen.Get()} }, OnSelect: func() { tab.consoleOpen.Set(!tab.consoleOpen.Peek()) }})
		}
		sessions := kit.MenuItem{Title: d.t("browser.sessions"), Children: []kit.MenuItem{{Rows: func() []kit.MenuItem {
			d.browserChanged.Get()
			var rows []kit.MenuItem
			for _, session := range tab.sessions {
				rows = append(rows, kit.MenuItem{Title: d.getBrowserSessionLabel(tab, session.SessionName), Checked: session.SessionName == tab.sessionName, OnSelect: func() { tab.workspace.openBrowser(pane, tab.executorID, session.SessionName) }})
			}
			if len(rows) > 0 {
				rows = append(rows, separator)
			}
			return rows
		}}, {Title: d.t("browser.refresh"), KeepOpen: true, State: func() kit.MenuItemState { d.browserChanged.Get(); return kit.MenuItemState{Disabled: tab.loading} }, OnSelect: func() { d.refreshBrowser(tab) }}}}
		stream := kit.MenuItem{Title: d.t("browser.streamSettings")}
		for _, group := range streamGroups {
			stream.Children = append(stream.Children, kit.MenuItem{Section: d.t(group.menuTitle)})
			stream.Children = append(stream.Children, group.options...)
		}
		entries = append(entries, separator, devices, stream, separator, executors, sessions, kit.MenuItem{Title: d.t("browser.end"), State: needsConnection, Children: []kit.MenuItem{{Title: d.t("browser.confirmEnd"), Value: d.getBrowserSessionLabel(tab, tab.sessionName), Danger: true, OnSelect: func() { d.controlBrowser(tab, runtime.ControlBrowserParams{Action: runtime.BrowserActionClose}) }}}})
		if nav != nil {
			nav.Trailing[1] = kit.IconAction{Icon: kit.IconEllipsis, Label: d.t("browser.more"), Menu: entries, MenuOpen: &tab.moreOpen}
			kit.NavBar(*nav)
			ui.Watch(tab.moreOpen.Get, func(open, _ bool) {
				if open {
					d.refreshBrowser(tab)
				}
			})
		} else {
			kit.MenuButtonWith(more, &tab.moreOpen, entries)
		}
		return
	}
	kit.Popover(more, &tab.moreOpen, func(panel ui.Element, highlight *ui.Signal[ui.Element]) {
		panel.Key("more-menu").Style(s.Width(kit.GetTheme().Space(60)))
		executor := kit.ListRow(kit.ListRowOpt{PopoverHighlight: highlight, Title: d.t("browser.executor"), TitleSuffix: "  " + tab.executorID, Trailing: func() {
			size := t.RowIcons().Leading
			ui.Icon(kit.IconChevronRight).Style(s.Width(size), s.Height(size))
		}}).Key("executor")
		executor.OnClick(func() { tab.executorsOpen.Set(!tab.executorsOpen.Peek()) })
		kit.PopoverWith(executor, &tab.executorsOpen, ui.Placement{Side: ui.SideRight}, func(panel ui.Element, _ *ui.Signal[ui.Element]) {
			panel.Key("executors").Style(s.Width(kit.GetTheme().Space(50)))
			executorHighlight := ui.NewSignal(ui.Element{})
			ui.For(func() []string {
				d.connectionChanged.Get()
				tab.workspace.getRootSessionTab().optionsChanged.Get()
				var ids []string
				for _, item := range tab.workspace.server.executors {
					if !slices.Contains(item.Capabilities, defs.ExecutorCapabilityBrowser) || !tab.workspace.record.ExecutorSettings.IsExecutorAvailable(item.ID) {
						continue
					}
					ids = append(ids, item.ID)
				}
				return ids
			}, func(id string) string { return id }, func(id string) {
				kit.ListRow(kit.ListRowOpt{PopoverHighlight: executorHighlight, Title: id, Selected: id == tab.executorID}).Key(id).OnClick(func() {
					tab.moreOpen.Set(false)
					tab.executorsOpen.Set(false)
					tab.workspace.openBrowser(pane, id, tab.workspace.record.ID.GetBrowserSessionName())
				})
			})
		})
		kit.MenuSeparator()
		ui.ScrollView().Style(s.MaxHeight(240), s.Shrink(1)).Children(func() {
			ui.For(func() []runtime.BrowserSessionInfo { d.browserChanged.Get(); return tab.sessions }, func(session runtime.BrowserSessionInfo) string { return session.SessionName }, func(session runtime.BrowserSessionInfo) {
				kit.ListRow(kit.ListRowOpt{PopoverHighlight: highlight, Title: d.getBrowserSessionLabel(tab, session.SessionName), Selected: session.SessionName == tab.sessionName}).Key(session.SessionName).OnClick(func() {
					tab.moreOpen.Set(false)
					tab.workspace.openBrowser(pane, tab.executorID, session.SessionName)
				})
			})
		})
		kit.ListRow(kit.ListRowOpt{PopoverHighlight: highlight, Title: d.t("browser.refresh")}).Key("refresh").Disabled(func() bool { d.browserChanged.Get(); return tab.loading }).OnClick(func() { d.refreshBrowser(tab) })
		kit.MenuSeparator()
		// 5. 在原菜单中确认结束共享的远端会话。
		ui.Show(&tab.confirmEnd, func() {
			kit.InlineHint(fmt.Sprintf(d.t("browser.endPrompt"), d.getBrowserSessionLabel(tab, tab.sessionName)), false)
			ui.Row().Style(s.Gap(t.Space(2)), s.Justify(s.End)).Children(func() {
				kit.GhostButton(d.t("cancel")).Key("cancel-end").OnClick(func() { tab.confirmEnd.Set(false) })
				kit.DangerButton(d.t("browser.confirmEnd")).Key("confirm-end").OnClick(func() {
					tab.moreOpen.Set(false)
					tab.confirmEnd.Set(false)
					d.controlBrowser(tab, runtime.ControlBrowserParams{Action: runtime.BrowserActionClose})
				})
			})
		}, func() {
			label := d.t("browser.end")
			row := ui.ButtonBase().Key("end").Label(label).Style(s.Height(t.Space(6)), s.Padding(0, t.Space(2)), s.Align(s.Center), s.Justify(s.Start), s.Radius(t.Metrics.Radius), s.NoShrink(true)).Disabled(disconnected).OnClick(func() { tab.confirmEnd.Set(true) })
			kit.StylePopoverRow(row, false, highlight)
			row.Children(func() { kit.RowTitle(label).Style(s.TextColor(t.Colors.Danger), s.SingleLine(true)) })
		})
	})

}

// compactBrowserAddress 仅在非编辑状态省略网页协议。
func compactBrowserAddress(raw string) string {
	return strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
}

// getBrowserErrorCount 统计浏览器面板保留的报错。
func (tab *browserTab) getBrowserErrorCount() int {
	// 1. 只计仍在日志列表的报错。
	count := 0
	for _, log := range tab.logs {
		if log.isError {
			count++
		}
	}
	return count
}

// browserConsoleButton 显示控制台入口和保留的报错数。
func (d *Desktop) browserConsoleButton(tab *browserTab) {
	button := kit.IconButtonWith(kit.IconTerminal, d.t("browser.console"), kit.IconButtonOpt{Size: kit.IconButtonToolbar, ActiveFunc: tab.consoleOpen.Get, BadgeCount: func() int { d.browserChanged.Get(); return tab.getBrowserErrorCount() }}).Key("browser-console")
	kit.TooltipWith(button, kit.TooltipOpt{DynamicText: func() string {
		if tab.consoleOpen.Get() {
			return d.t("browser.closeConsole")
		}
		return d.t("browser.openConsole")
	}})
	button.OnClick(func() { tab.consoleOpen.Set(!tab.consoleOpen.Peek()) })
}

// browserCustomViewportDialog 编辑浏览器的固定视口宽高。
func (d *Desktop) browserCustomViewportDialog(tab *browserTab) {
	// 1. 以最近的自定义尺寸或画面尺寸初始化表单。
	width, height := ui.NewSignal(""), ui.NewSignal("")
	open := &tab.customViewportOpen
	ui.OnCleanup(func() { open.Set(false) })
	ui.Watch(open.Get, func(opened, _ bool) {
		if !opened {
			return
		}
		dimensions := tab.viewportSize
		if tab.viewport != "custom" {
			dimensions = [2]int{cmp.Or(int(tab.frame.device.Width), 1920), cmp.Or(int(tab.frame.device.Height), 1080)}
		}
		width.Set(strconv.Itoa(dimensions[0]))
		height.Set(strconv.Itoa(dimensions[1]))
	})
	kit.DialogDynamic(open, func() kit.DialogOpt {
		return kit.DialogOpt{
			Title: d.t("browser.customViewport"), Description: d.t("browser.viewportRange"), FocusInput: true,
			ConfirmDisabled: func() bool {
				d.browserChanged.Get()
				_, valid := getBrowserViewportSize(width.Get(), height.Get())
				return !valid || tab.attachmentID == ""
			},
			OnConfirm: func() {
				// 2. 固定视口并通过浏览器连接发送尺寸。
				dimensions, _ := getBrowserViewportSize(width.Peek(), height.Peek())
				tab.viewport, tab.viewportSize = "custom", dimensions
				d.browserChanged.Notify()
				d.controlBrowser(tab, runtime.ControlBrowserParams{Action: runtime.BrowserActionViewport, Width: dimensions[0], Height: dimensions[1]})
			},
		}
	}, func(confirm func()) {
		kit.SettingSection(kit.SettingSectionOpt{}, func() {
			kit.FormRow(kit.FormRowOpt{Title: d.t("browser.viewportWidth"), Text: width, Input: kit.InputOpt{OnSubmit: confirm, AutoFocus: true}})
			kit.FormRow(kit.FormRowOpt{Title: d.t("browser.viewportHeight"), Text: height, Input: kit.InputOpt{OnSubmit: confirm}})
		})
	})
}

// getBrowserViewportSize 将表单输入解析为服务端接受的视口尺寸。
func getBrowserViewportSize(width, height string) ([2]int, bool) {
	// 1. 校验宽高都是 1–8192 之间的整数。
	w, widthErr := strconv.Atoi(strings.TrimSpace(width))
	h, heightErr := strconv.Atoi(strings.TrimSpace(height))
	return [2]int{w, h}, widthErr == nil && heightErr == nil && w >= 1 && w <= 8192 && h >= 1 && h <= 8192
}

// browserConsoleDrawer 在浏览器画面下方展示日志和附入操作。
func (d *Desktop) browserConsoleDrawer(tab *browserTab) {
	// 1. 筛选来源有效的日志，再附入根草稿。
	t := kit.GetTheme()
	add := func(logs []browserLog, onlyErrors bool) {
		var refs []*defs.ReferenceContent
		for _, log := range logs {
			part := &defs.Content{Kind: defs.ContentReference, Reference: log.reference}
			if (!onlyErrors || log.isError) && part.Validate() == nil {
				refs = append(refs, part.Clone().Reference)
			}
		}
		if len(refs) == 0 {
			return
		}
		tab.consoleOpen.Set(false)
		d.addReferences(tab.workspace, refs)
	}
	// 2. 日志区单独滚动，网页继续接收输入。
	consolePadding := s.Padding(t.Space(1), t.Space(2))
	ui.Show(&tab.consoleOpen, func() {
		kit.Divider(kit.DividerHorizontal)
		ui.Column().Style(s.MaxHeight(228), s.Shrink(1), s.MinHeight(0), s.Background(t.Colors.Panel)).Children(func() {
			ui.Row().Style(consolePadding, s.Align(s.Center)).Children(func() {
				t.TextRole(ui.Text(d.t("browser.console")), kit.TextTitle)
				ui.Spacer()
				kit.GhostButton(d.t("browser.addErrors")).Disabled(func() bool { d.browserChanged.Get(); return tab.getBrowserErrorCount() == 0 }).OnClick(func() { add(tab.logs, true) })
				kit.IconButtonTip(kit.IconX, d.t("browser.closeConsole")).OnClick(func() { tab.consoleOpen.Set(false) })
			})
			kit.Divider(kit.DividerHorizontal)
			ui.Show(func() bool { d.browserChanged.Get(); return len(tab.logs) == 0 }, func() {
				ui.Column().Style(consolePadding, s.NoShrink(true)).Children(func() {
					t.TextRole(ui.Text(d.t("browser.noLogs")), kit.TextCaption)
				})
			}, func() {
				ui.List(func() []browserLog { d.browserChanged.Get(); return slices.Clone(tab.logs) }, func(log browserLog) *defs.ReferenceContent { return log.reference }, func(log browserLog, _ ui.ListRow) {
					ui.Row().Style(s.Gap(t.Space(2)), s.Align(s.Start)).Children(func() {
						ui.Column().Style(s.Width(kit.IconSizeSmall), s.NoShrink(true), s.Padding((t.Typography.UILineHeight-kit.IconSizeSmall)/2, 0, 0)).Children(func() {
							if log.isError {
								ui.Icon(kit.IconAlert).Style(s.Width(kit.IconSizeSmall), s.Height(kit.IconSizeSmall), s.TextColor(t.Colors.Danger))
							}
						})
						ui.Column().Style(s.Width(0), s.MinWidth(0), s.Grow(1)).Children(func() {
							t.TextRole(ui.Text(log.reference.Excerpt).Style(s.MinWidth(0)), kit.TextCode)
							label, full := getBrowserLogLocation(log.reference.Source)
							if label != "" {
								location := t.TextRole(ui.Text(fitBrowserLogLocation(label)).Style(s.SingleLine(true), s.Ellipsis("…")), kit.TextCaption).Style(s.TextColor(t.Colors.TextSecondary))
								kit.Tooltip(location, full)
							}
						})
						kit.GhostButton(d.t("browser.addLog")).Style(s.NoShrink(true)).OnClick(func() { add([]browserLog{log}, false) })
					})
				}).Style(s.Grow(1), s.MinHeight(0), consolePadding, s.Gap(t.Space(2)))
			})

		})
	})
}

// browserView 绘制画面和状态，合并移动及视口变化，绘制后调度确认。
func (d *Desktop) browserView(tab *browserTab) {
	// 1. 加载、空会话和错误提示。
	c := ui.Current()
	t := kit.GetTheme()
	d.browserCustomViewportDialog(tab)
	ui.Dynamic(func() {
		d.browserChanged.Get()
		if tab.failure != "" || tab.attachmentID == "" {
			ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Grow(1), s.Gap(t.Space(2)), s.Padding(t.Space(3))).Children(func() {
				key := tab.failure
				if key == "" {
					key = "browser.empty"
					if tab.loading {
						key = "browser.loading"
					}
				}
				t.TextRole(ui.Text(tab.executorID+"  "+d.t(key)), kit.TextUI).Style(s.TextColor(t.Colors.TextSecondary))
				if !tab.loading {
					if address := tab.failedLink; address != "" && tab.failure != "" {
						kit.Button(d.t("links.fallback")).OnClick(func() { tab.failedLink = ""; c.OpenURL(address); d.browserChanged.Notify() })
					}
					kit.Button(d.t("retry")).OnClick(func() {
						if tab.attachmentID != "" {
							d.hideBrowser(tab)
							tab.visible = true
						}
						d.refreshBrowser(tab)
					})
				}
			})
		}
	})
	// 2. 在画布上接收指针与输入法事件。
	root := ui.Box().Key("screen").Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Overflow(s.Clip)).Focusable().FocusRing(false).Label(d.t("browser.screen"))
	root.Children(func() {
		type browserCommand struct{ id, action string }
		ui.DynamicOn(func() browserCommand {
			d.browserChanged.Get()
			return browserCommand{tab.commandID, tab.commandAction}
		}, func(command browserCommand) {
			if command.action != "" {
				kit.Banner(fmt.Sprintf(d.t("browser.runningCommand"), command.action))
			}
		})
	})
	tab.alignFrameTop = t.Style.BrowserAlign == s.Start
	tab.clipboard = c.Clipboard()
	root.Ref(&tab.canvas).Hidden(func() bool {
		d.browserChanged.Get()
		return !tab.frameVisible && (tab.failure != "" || tab.attachmentID == "")
	}).Style(s.When(func() bool { d.browserChanged.Get(); return tab.pick != nil }, s.Cursor(s.CursorCrosshair)))
	active := c.WindowActive()
	wasFocused := false
	ui.Effect(func() {
		focused, windowActive := root.Focused(), active.Get()
		if wasFocused && !(focused && windowActive) {
			tab.releaseKeys()
		}
		wasFocused = focused && windowActive
	})
	var cancelMove func()
	ui.OnCleanup(func() {
		if cancelMove != nil {
			cancelMove()
		}
		if tab.canvas == root {
			tab.releaseKeys()
			tab.canvas = ui.Element{}
			tab.clipboard = ui.Clipboard{}
			tab.move = nil
		}
	})
	// 平台行为：触屏直接转发多点触控，桌面使用鼠标。
	touch := d.isTouchPlatform()
	if touch {
		root.OnTouch(func(f ui.Touch) {
			if tab.readOnly.Peek() || tab.pick != nil || !tab.frameVisible || tab.attachmentID == "" {
				return
			}
			points := tab.touchPoints
			index := -1
			for i, p := range points {
				if p.ID == f.ID {
					index = i
					break
				}
			}
			event := "touchStart"
			switch f.Phase {
			case ui.TouchBegan:
				x, y, ok := tab.getBrowserPoint(f.X, f.Y)
				if !ok || index >= 0 {
					return
				}
				root.Focus()
				tab.caret = ui.Rect{X: f.X, Y: f.Y, W: 1, H: 18}
				points = append(points, browserTouchPoint{f.ID, x, y})
			case ui.TouchMoved:
				if index < 0 {
					return
				}
				r := tab.getBrowserImageRect()
				x, y, ok := tab.getBrowserPoint(min(r.X+r.W-0.01, max(r.X, f.X)), min(r.Y+r.H-0.01, max(r.Y, f.Y)))
				if !ok {
					return
				}
				points[index] = browserTouchPoint{f.ID, x, y}
				event = "touchMove"
			case ui.TouchEnded, ui.TouchCanceled:
				if index < 0 {
					return
				}
				points = append(points[:index], points[index+1:]...)
				event = "touchEnd"
				if f.Phase == ui.TouchCanceled {
					points = points[:0]
					event = "touchCancel"
				}
			}
			tab.touchPoints = points
			tab.send(map[string]any{"type": "input_touch", "eventType": event, "touchPoints": points})
		})
	}
	pointer := func(ev ui.PointerEvent) {
		if tab.pick != nil {
			d.handleBrowserSelection(tab, ev)
			return
		}
		if tab.readOnly.Peek() || touch && (ev.Pointer == ui.PointerTouch || len(tab.touchPoints) > 0) {
			return
		}
		if ev.Kind == ui.PointerMove {
			if tab.move == nil {
				if cancelMove != nil {
					cancelMove()
				}
				cancelMove = c.After(16*time.Millisecond, func() {
					if tab.move != nil {
						tab.sendMouse(*tab.move, nil)
						tab.move = nil
					}
				})
			}
			tab.move = &ev
			return
		}
		if cancelMove != nil {
			cancelMove()
			cancelMove = nil
		}
		tab.move = nil
		if ev.Kind == ui.PointerPress && tab.pickError != "" {
			tab.pickError = ""
			d.browserChanged.Notify()
		}
		tab.sendMouse(ev, nil)
	}
	root.TextInputClient(tab).OnPointer(pointer).OnPointerMove(func(x, y float32) { pointer(ui.PointerEvent{Kind: ui.PointerMove, X: x, Y: y, Mods: c.Modifiers()}) }).OnScroll(func(ev ui.ScrollEvent) bool {
		if tab.readOnly.Peek() || tab.pick != nil || len(tab.touchPoints) > 0 {
			return true
		}
		if cancelMove != nil {
			cancelMove()
			cancelMove = nil
		}
		tab.move = nil
		return tab.sendMouse(ui.PointerEvent{X: ev.X, Y: ev.Y, Mods: ev.Mods}, &ev)
	}).OnKey(func(ev ui.KeyEvent) bool {
		if ev.Key == ui.KeyEscape && (tab.consumeEscape || tab.pick != nil || tab.pickError != "") {
			if !tab.consumeEscape {
				tab.handleSelectionEscape()
				d.browserChanged.Notify()
			}
			return true
		}
		if p := tab.pick; p != nil {
			if ev.Key == ui.KeyEnter && p.phase == browserAreaPending {
				d.captureBrowserArea(tab, p.area, nil)
			}
			return true
		}
		return tab.handleBrowserKey(ev, false)
	}).OnKeyUp(func(ev ui.KeyEvent) bool {
		if ev.Key == ui.KeyEscape && tab.consumeEscape {
			tab.consumeEscape = false
			return true
		}
		return tab.pick != nil || tab.handleBrowserKey(ev, true)
	})
	size := root.Size()
	ui.Effect(func() { bounds := size.Get(); tab.bounds = ui.Rect{W: bounds.Width, H: bounds.Height} })
	type selectionLayout struct {
		pick    *browserSelection
		phase   browserSelectionPhase
		area    runtime.BrowserRect
		message string
		size    ui.Size
	}
	ui.DynamicOn(func() selectionLayout {
		d.browserChanged.Get()
		layout := selectionLayout{pick: tab.pick, message: tab.pickError, size: size.Get()}
		if tab.pick != nil {
			layout.phase, layout.area = tab.pick.phase, tab.pick.area
		}
		return layout
	}, func(_ selectionLayout) { d.browserSelectionView(tab, root) })
	// 3. 自适应尺寸稳定后再请求改变远端视口。
	// 平台行为：平板连接后按实际面板请求远端视口，显式设备选择优先。
	auto := ui.NewMemo(func() bool {
		d.browserChanged.Get()
		// 平台行为：平板首次连接时自动调整远端视口。
		return tab.viewport == "auto" || tab.viewport == "" && d.isTouchPlatform() && !d.preferences.Workspace.IsNarrow() && tab.attachmentID != "" && tab.workspace.server.client != nil
	})
	ui.Effect(func() {
		bounds := size.Get()
		if !auto.Get() || bounds.Width <= 0 || bounds.Height <= 0 {
			return
		}
		viewport := [2]int{min(8192, max(1, int(bounds.Width))), min(8192, max(1, int(bounds.Height)))}
		if tab.viewportSize == viewport {
			return
		}
		ui.OnCleanup(c.After(150*time.Millisecond, func() {
			tab.viewportSize = viewport
			d.controlBrowser(tab, runtime.ControlBrowserParams{Action: runtime.BrowserActionViewport, Width: viewport[0], Height: viewport[1]})
		}))
	})
	// 4. 按实际绘制尺寸显示图片。
	root.Draw(func(p *ui.Painter, r ui.Rect) {
		if !tab.frameVisible || r.W <= 0 || r.H <= 0 {
			return
		}
		frame := tab.browserFrameRect(r)
		frame.X += r.X
		frame.Y += r.Y
		p.Image(tab.bitmap, frame, ui.Contain)
	})
	d.browserConsoleDrawer(tab)
}

// getBrowserPoint 按居中等比绘制矩形将本地点换算为远端页面坐标。
func (tab *browserTab) getBrowserPoint(x, y float32) (float32, float32, bool) {
	// 1. 从 JPEG 宽高计算两侧或上下留白。
	if !tab.frameVisible || tab.bounds.W <= 0 || tab.bounds.H <= 0 {
		return 0, 0, false
	}
	r := tab.getBrowserImageRect()
	w, h := r.W, r.H
	x -= r.X
	y -= r.Y
	// 2. 忽略留白，拖动越界时将释放位置限制在画面边缘。
	if !tab.pressed && tab.pressedMouse == nil && (x < 0 || y < 0 || x >= w || y >= h) {
		return 0, 0, false
	}
	width, height := tab.frame.device.Width, tab.frame.device.Height
	return min(width-1, max(0, x/w*width)), min(height-1, max(0, y/h*height)), true
}

// sendMouse 发送指针或滚轮事件，映射按键和坐标。
func (tab *browserTab) sendMouse(ev ui.PointerEvent, scroll *ui.ScrollEvent) bool {
	// 1. 在画面内按下后跟踪到释放。
	x, y, ok := tab.getBrowserPoint(ev.X, ev.Y)
	if !ok {
		return false
	}
	kind, button, buttons, clicks := "mouseMoved", "none", 0, 0
	var dx, dy float32
	if scroll != nil {
		kind = "mouseWheel"
		dx, dy = scroll.DX, scroll.DY
	} else {
		switch ev.Kind {
		case ui.PointerPress:
			kind = "mousePressed"
			tab.caret = ui.Rect{X: ev.X, Y: ev.Y, W: 1, H: 18}
		case ui.PointerRelease, ui.PointerCancel:
			if tab.pressedMouse == nil {
				return false
			}
			kind = "mouseReleased"
			tab.pressedMouse = nil
		}
	}
	// 2. 编码 Chrome 按钮与修饰键。
	if scroll == nil && ev.Button >= 0 && ev.Button < 3 {
		if kind == "mousePressed" || tab.pressedMouse != nil {
			buttons = 1 << ev.Button
		}
		if ev.Kind != ui.PointerMove {
			button = []string{"left", "right", "middle"}[ev.Button]
			clicks = max(1, ev.Clicks)
		}
	}
	message := map[string]any{"type": "input_mouse", "eventType": kind, "x": x, "y": y, "button": button, "buttons": buttons, "clickCount": clicks, "deltaX": dx, "deltaY": dy, "modifiers": getBrowserModifiers(ev.Mods)}
	if kind == "mousePressed" {
		tab.pressedMouse = message
	} else if kind == "mouseMoved" && tab.pressedMouse != nil {
		tab.pressedMouse["x"], tab.pressedMouse["y"] = x, y
	}
	tab.send(message)
	return true
}

// getBrowserModifiers 将原生修饰键换算成 Chrome 位掩码。
func getBrowserModifiers(mods ui.Modifiers) int {
	// 1. 按 Alt、Control、Meta、Shift 顺序编码。
	mask := 0
	for i, key := range []ui.Modifiers{ui.Alt, ui.Ctrl, ui.Super, ui.Shift} {
		if mods&key != 0 {
			mask |= 1 << i
		}
	}
	return mask
}

// handleBrowserKey 发送功能键和快捷键，普通字符由输入法提交。
func (tab *browserTab) handleBrowserKey(ev ui.KeyEvent, released bool) bool {
	// 1. 只读不转发；松开前面已发送的键。
	if tab.readOnly.Peek() {
		return true
	}
	if released {
		if keyUp := tab.pressedKeys[ev.Key]; keyUp != nil {
			delete(tab.pressedKeys, ev.Key)
			keyUp["modifiers"] = getBrowserModifiers(ev.Mods)
			tab.send(keyUp)
			return true
		}
	}
	// 2. 组字期间不发新的按键，普通字符交给输入法。
	if tab.preedit != "" {
		return true
	}
	key, code, vk := getBrowserKey(ev.Key)
	if key == "" || len(key) == 1 && ev.Mods&(ui.Super|ui.Ctrl|ui.Alt) == 0 {
		return false
	}
	if released || tab.sendQueue == nil {
		return true
	}
	// 3. 粘贴只插入本机文字，复制和剪切按顺序请求远端剪贴板。
	if ev.Mods == ui.Cmd && ev.Key == ui.KeyV {
		if text := tab.clipboard.Text(); text != "" {
			tab.send(map[string]any{"type": "input_insert_text", "text": text})
		}
		return true
	}
	copyOrCut := ev.Mods == ui.Cmd && (ev.Key == ui.KeyC || ev.Key == ui.KeyX)
	kind := "keyDown"
	if copyOrCut {
		kind = "rawKeyDown"
	}
	msg := map[string]any{"type": "input_keyboard", "eventType": kind, "key": key, "code": code, "windowsVirtualKeyCode": vk, "modifiers": getBrowserModifiers(ev.Mods)}
	if ev.Key == ui.KeyEnter {
		msg["text"] = "\r"
	}
	if tab.pressedKeys == nil {
		tab.pressedKeys = make(map[ui.Key]map[string]any)
	}
	tab.pressedKeys[ev.Key] = map[string]any{"type": "input_keyboard", "eventType": "keyUp", "key": key, "code": code, "windowsVirtualKeyCode": vk, "modifiers": 0}
	tab.send(msg)
	if copyOrCut {
		read := map[string]any{"type": "input_read_clipboard"}
		if ev.Key == ui.KeyX {
			read["cut"] = true
			read["modifiers"] = getBrowserModifiers(ev.Mods)
		}
		tab.send(read)
	}
	return true
}

// getBrowserKey 返回原生键对应的 Chrome 键名、编码和虚拟键码。
func getBrowserKey(key ui.Key) (string, string, int) {
	// 1. 字母、数字与功能键按连续键位换算。
	switch {
	case key >= ui.KeyA && key <= ui.KeyZ:
		v := int(key-ui.KeyA) + 'A'
		return strings.ToLower(string(rune(v))), "Key" + string(rune(v)), v
	case key >= ui.Key0 && key <= ui.Key9:
		v := int(key-ui.Key0) + '0'
		return string(rune(v)), "Digit" + string(rune(v)), v
	case key >= ui.KeyF1 && key <= ui.KeyF12:
		v := int(key - ui.KeyF1)
		name := fmt.Sprintf("F%d", v+1)
		return name, name, 112 + v
	}
	// 2. 编辑和导航键使用固定编码。
	for _, item := range []struct {
		// key 是原生按键。
		key ui.Key
		// name 是页面接收的键名。
		name string
		// vk 是虚拟键码。
		vk int
	}{{ui.KeyEnter, "Enter", 13}, {ui.KeyEscape, "Escape", 27}, {ui.KeyTab, "Tab", 9}, {ui.KeyBackspace, "Backspace", 8}, {ui.KeyDelete, "Delete", 46}, {ui.KeyLeft, "ArrowLeft", 37}, {ui.KeyRight, "ArrowRight", 39}, {ui.KeyUp, "ArrowUp", 38}, {ui.KeyDown, "ArrowDown", 40}, {ui.KeyHome, "Home", 36}, {ui.KeyEnd, "End", 35}, {ui.KeyPageUp, "PageUp", 33}, {ui.KeyPageDown, "PageDown", 34}, {ui.KeyInsert, "Insert", 45}} {
		if key == item.key {
			return item.name, item.name, item.vk
		}
	}
	return "", "", 0
}

// ReplaceText 提交输入法确认的文字，清除本地预编辑。
func (tab *browserTab) ReplaceText(_ *ui.TextInputRange, text string) {
	if tab.pick != nil {
		return
	}
	// 1. 过滤已由功能键处理的控制字符。
	tab.preedit = ""
	tab.selection = ui.TextInputRange{}
	text = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, text)
	if text != "" {
		tab.send(map[string]any{"type": "input_insert_text", "text": text})
	}
}

// SetMarkedText 保存输入法组字和选区。
func (tab *browserTab) SetMarkedText(_ *ui.TextInputRange, text string, selected ui.TextInputRange) {
	if tab.readOnly.Peek() || tab.pick != nil {
		return
	}
	// 1. 更新本地候选区。
	tab.preedit, tab.selection = text, selected
}

// UnmarkText 确认当前组字并结束预编辑。
func (tab *browserTab) UnmarkText() {
	// 1. 只提交仍在预编辑的内容。
	tab.ReplaceText(nil, tab.preedit)
}

// TextForRange 返回输入法查询的预编辑片段。
func (tab *browserTab) TextForRange(r ui.TextInputRange) (string, ui.TextInputRange) {
	// 1. 将 UTF-16 范围限制在当前组字内。
	r.Start = min(ui.UTF16Len(tab.preedit), max(0, r.Start))
	r.End = max(r.Start, min(ui.UTF16Len(tab.preedit), r.End))
	return tab.preedit[ui.UTF16ByteOffset(tab.preedit, r.Start):ui.UTF16ByteOffset(tab.preedit, r.End)], r
}

// Selection 返回输入法组字中的当前选择。
func (tab *browserTab) Selection() ui.TextInputSelection {
	// 1. 读取本地选区。
	return ui.TextInputSelection{Range: tab.selection}
}

// MarkedRange 返回当前组字范围及是否正在组字。
func (tab *browserTab) MarkedRange() (ui.TextInputRange, bool) {
	// 1. 组字范围以 UTF-16 计数。
	return ui.TextInputRange{End: ui.UTF16Len(tab.preedit)}, tab.preedit != ""
}

// BoundsForRange 返回输入法候选框的定位区域。
func (tab *browserTab) BoundsForRange(r ui.TextInputRange) (ui.Rect, ui.TextInputRange, bool) {
	// 1. 以最近一次点击处定位。
	return tab.caret, r, tab.caret.H > 0
}

// IndexForPoint 返回候选框对应的组字位置。
func (tab *browserTab) IndexForPoint(_ ui.Point) (int, bool) {
	// 1. 采用当前选择末尾。
	return tab.selection.End, tab.preedit != ""
}

// KeyboardOnly 浏览器是否只接收软键盘输入而不使用原生文本选区？
func (tab *browserTab) KeyboardOnly() bool { return true }
