package app

import (
	"cmp"
	"errors"
	"fmt"
	"iter"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
)

const (
	// terminalReplayQuietPeriod 是回放的最后一批输出到达后继续丢弃终端输入的时长。
	terminalReplayQuietPeriod = 100 * time.Millisecond
	terminalInitialInputQuiet = 300 * time.Millisecond
	terminalInitialInputLimit = 3 * time.Second
	// terminalRedrawInterval 是重画终端时两次改尺寸之间的间隔。
	terminalRedrawInterval = 100 * time.Millisecond
	// terminalTitleQuietPeriod 是标签标题最后一次变化到发布的间隔。
	terminalTitleQuietPeriod = 100 * time.Millisecond
	// terminalToolbarTitleWidth 是终端标题在面包屑中的最大宽度。
	terminalToolbarTitleWidth = 128
)

func (*terminalTab) isDesktopTab() {}

// terminalTabToolbar 绘制当前终端的工作位置和进程操作。
func (d *Desktop) terminalTabToolbar(tab *terminalTab) {
	// 1. 左侧显示工作位置，右侧按进程状态提供操作。
	ui.Dynamic(func() {
		d.terminalChanged.Get()
		d.connectionChanged.Get()
		t := kit.GetTheme()
		title := d.getTerminalTitle(tab)
		suffix := tab.workspace.executorSuffix(tab.executorID)
		titleText := t.TextRole(kit.TextWithMutedSuffix(strings.TrimSuffix(title, suffix), suffix), kit.TextUI).Style(s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.MaxWidth(terminalToolbarTitleWidth), s.Shrink(1))
		kit.Tooltip(titleText, title)

		if tab.directory != "" {
			ui.Icon(kit.IconChevronRight).Style(s.Width(kit.IconSizeSmall), s.Height(kit.IconSizeSmall), s.NoShrink(true), s.TextColor(t.Colors.TextTertiary))
			directory := t.TextRole(ui.Text(tab.directory), kit.TextUI).Style(s.SingleLine(true), s.Ellipsis("…"), s.Width(0), s.Grow(1), s.TextColor(t.Colors.TextSecondary))
			kit.Tooltip(directory, tab.directory)
		} else {
			ui.Spacer()
		}

		switch tab.phase {
		case terminalExited:
			kit.IconButtonWith(kit.IconRotateCcw, d.t("terminal.restart.command"), kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: d.t("terminal.restart.command")}).Key("terminal-restart").OnClick(func() { d.restartTerminal(tab) })
		case terminalRunning:
			kit.IconButtonWith(kit.IconRotateCcw, d.t("terminal.reset"), kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: d.t("terminal.reset")}).Disabled(tab.isReplaying).Key("terminal-reset").OnClick(func() { d.resetTerminal(tab) })
		case terminalReconnecting:
			if tab.workspace.server.connectionState != runtimeclient.ConnectionConnected {
				t.TextRole(ui.Text(d.t("terminal.reconnecting")), kit.TextCaption).Style(s.SingleLine(true), s.Shrink(0), s.TextColor(t.Colors.TextSecondary))
			}
		}
	})
}

// terminalTabView 在标签组的正文区显示终端屏幕。
func (d *Desktop) terminalTabView(tab *terminalTab) {
	// 1. 仅在终端重启或重放换屏时挂载新屏幕。
	ui.DynamicOn(func() *kit.TerminalState { d.terminalChanged.Get(); return tab.state }, func(state *kit.TerminalState) {
		ctrl := ui.NewSignal(false)
		tab.screen = kit.Terminal(state, kit.TerminalOpt{
			OnUserInput: tab.clearInitialInput,
			OnInput: func(data []byte) {
				// 终端自动应答可能来自后台，只在主线程消费下一次字母修饰。
				d.window.Update(func() {
					if len(data) == 1 && ctrl.Peek() {
						ch := data[0] | 0x20
						if ch >= 'a' && ch <= 'z' {
							data = []byte{ch - 'a' + 1}
							ctrl.Set(false)
						}
					}
					d.handleTerminalInput(tab, data)
				})
			},
			OnResize: func(rows, cols int) { d.handleTerminalResize(tab, rows, cols) },
		}).Key(tab)
		// 2. 触控终端聚焦时显示软键盘辅助条。
		if d.isTouchPlatform() {
			terminalFocused := ui.NewSignal(false)
			tab.screen.FocusBind(terminalFocused, true)
			ui.Show(tab.screen.FocusWithin, func() {
				sendKey := func(seq string) func() {
					return func() { tab.clearInitialInput(); d.handleTerminalInput(tab, []byte(seq)) }
				}
				kit.KeyboardAccessoryBar(kit.KeyboardAccessoryBarOpt{
					MoreLabel: d.t("terminal.more.keys"),
					CanSwipe: func() bool {
						d.terminalChanged.Get()
						d.connectionChanged.Get()
						tab.workspace.tabListChanged.Get()
						server := tab.workspace.server
						return tab.screen.FocusWithin() && d.getSelectedTerminal() == tab &&
							!d.closed && tab.phase == terminalRunning && !tab.isReplaying &&
							server.client != nil && server.connectionState == runtimeclient.ConnectionConnected
					},
					Keys: []kit.AccessoryKey{
						{Label: d.t("terminal.hide.keyboard"), Icon: kit.IconChevronDown, OnClick: func() {
							ctrl.Set(false)
							terminalFocused.Set(false)
						}},
						{Label: d.t("terminal.paste"), Icon: kit.IconClipboard, OnClick: func() {
							ctrl.Set(false)
							state.Paste()
						}},
						{Label: "Esc", OnClick: sendKey("\x1b")},
						{Label: "Tab", OnClick: sendKey("\t")},
						{Label: d.t("terminal.arrow.keys"), OnSwipe: state.SendKey},
						{Label: "Ctrl", Selected: ctrl.Get, OnClick: func() { ctrl.Set(!ctrl.Peek()) }},
						{Label: "Enter", OnClick: sendKey("\r")},
					},
					MoreKeys: []kit.AccessoryKey{
						{Label: "Home", OnClick: func() { state.SendKey(ui.KeyHome) }},
						{Label: "End", OnClick: func() { state.SendKey(ui.KeyEnd) }},
						{Label: "Ctrl+C", OnClick: sendKey("\x03")},
						{Label: "Ctrl+D", OnClick: sendKey("\x04")},
						{Label: "Ctrl+Z", OnClick: sendKey("\x1a")},
						{Label: "←", AccessLabel: d.t("terminal.key.left"), OnClick: func() { state.SendKey(ui.KeyLeft) }},
						{Label: "↑", AccessLabel: d.t("terminal.key.up"), OnClick: func() { state.SendKey(ui.KeyUp) }},
						{Label: "↓", AccessLabel: d.t("terminal.key.down"), OnClick: func() { state.SendKey(ui.KeyDown) }},
						{Label: "→", AccessLabel: d.t("terminal.key.right"), OnClick: func() { state.SendKey(ui.KeyRight) }},
						{Label: "PgUp", OnClick: func() { state.SendKey(ui.KeyPageUp) }},
						{Label: "PgDn", OnClick: func() { state.SendKey(ui.KeyPageDown) }},
						{Label: "Del", OnClick: func() { state.SendKey(ui.KeyDelete) }},
						{Label: "Ctrl+R", OnClick: sendKey("\x12")},
						{Label: "Ctrl+L", OnClick: sendKey("\x0c")},
						{Label: "Ctrl+U", OnClick: sendKey("\x15")},
						{Label: "Ctrl+W", OnClick: sendKey("\x17")},
						{Label: ";", OnClick: sendKey(";")},
						{Label: "|", OnClick: sendKey("|")},
						{Label: "<", OnClick: sendKey("<")},
						{Label: ">", OnClick: sendKey(">")},
						{Label: "&", OnClick: sendKey("&")},
						{Label: "%", OnClick: sendKey("%")},
						{Label: ":", OnClick: sendKey(":")},
						{Label: "*", OnClick: sendKey("*")},
						{Label: "/", OnClick: sendKey("/")},
						{Label: "-", OnClick: sendKey("-")},
						{Label: "~", OnClick: sendKey("~")},
						{Label: "$", OnClick: sendKey("$")},
					},
				})
			})
		}
		// 3. 分屏和关闭组合键先于终端按键处理，普通 Ctrl+W 仍交给 shell。
		tab.screen.OnShortcut(ui.Cmd, ui.KeyBackslash, func() {
			if !d.isDialogOpen() {
				d.runCommand(commandSplitRight)
			}
		})
		if ui.Cmd == ui.Ctrl {
			closeTab := func() {
				if !d.isDialogOpen() {
					d.runCommand(commandCloseTab)
				}
			}
			tab.screen.OnShortcut(ui.Ctrl|ui.Shift, ui.KeyW, closeTab).OnShortcut(ui.Ctrl, ui.KeyF4, closeTab)
		}
		// 4. 激活标签或执行聚焦命令后，将输入焦点交给屏幕。
		ui.Effect(func() {
			tab.workspace.tabListChanged.Get()
			d.terminalChanged.Get()
			if tab.focusRequested {
				tab.focusRequested = false
				tab.screen.Focus()
			}
		})
	})
}

// getSelectedTerminal 返回最近进入的组所选的终端；会话标签不算终端。
func (d *Desktop) getSelectedTerminal() *terminalTab {
	if d.page != "" {
		return nil
	}
	tab, _ := d.workspace.selectedPane.getSelectedTab().(*terminalTab)
	return tab
}

// terminalTabs 遍历此对话树中的终端，包括未选中的标签。
func (c *desktopConversation) terminalTabs(yield func(*terminalTab) bool) {
	for pane := range c.layout.leaves {
		for _, item := range pane.tabs {
			if tab, ok := item.(*terminalTab); ok && !yield(tab) {
				return
			}
		}
	}
}

// serverTerminalTabs 遍历一台服务器已打开过的对话中的终端。
func (d *Desktop) serverTerminalTabs(server *serverConnection) iter.Seq[*terminalTab] {
	return func(yield func(*terminalTab) bool) {
		for _, conversation := range d.openedConversations {
			if conversation.server != server {
				continue
			}
			for tab := range conversation.terminalTabs {
				if !yield(tab) {
					return
				}
			}
		}
	}
}

// getTerminalTab 按事件来源服务器和终端 ID 查找标签。
func (d *Desktop) getTerminalTab(server *serverConnection, terminalID string) *terminalTab {
	for tab := range d.serverTerminalTabs(server) {
		if tab.terminalID == terminalID {
			return tab
		}
	}
	return nil
}

// getTerminalTitle 优先用终端设置的标题，其次显示 Executor 与目录。
func (d *Desktop) getTerminalTitle(tab *terminalTab) string {
	title := tab.displayedTitle
	if title == "" && tab.directory != "" {
		title = filepath.Base(tab.directory)
	}
	return cmp.Or(title, d.t("terminal")) + tab.workspace.executorSuffix(tab.executorID)
}

// newTerminalTab 为对话分配独立的终端屏幕。
func newTerminalTab(conversation *desktopConversation, executor, directory string) *terminalTab {
	return &terminalTab{workspace: conversation, executorID: executor, directory: directory, state: kit.NewTerminalState(24, 80)}
}

// openTerminal 在所属对话的指定组新建终端并请求 PTY。
func (d *Desktop) openTerminal(conversation *desktopConversation, pane *desktopPane) {
	// 1. 已有对话才有终端标签；选中后下一帧聚焦屏幕。
	if conversation.record.ID == "" {
		return
	}
	executor := conversation.getActionExecutor(defs.ExecutorCapabilityTerminal)
	if executor == "" {
		return
	}
	directory := conversation.record.ExecutorSettings.WorkspaceDirectories[executor]
	tab := newTerminalTab(conversation, executor, directory)
	tab.focusRequested = true
	pane.tabs = append(pane.tabs, tab)
	conversation.layoutChanged = true
	conversation.selectTab(pane, len(pane.tabs)-1)
	// 2. 终端先按 24×80 打开，回执到达后补发可见尺寸。
	d.startTerminal(tab)
}

// restartTerminal 在已结束的标签里重新打开终端：沿用标签的 Executor 和目录，换新的屏幕和终端 ID。
func (d *Desktop) restartTerminal(tab *terminalTab) {
	if tab == nil || tab.phase != terminalExited {
		return
	}
	// 1. 旧屏幕释放，标签回到打开中；旧终端已结束，不会再有输出。
	tab.state.Close()
	defer d.terminalChanged.Notify()
	tab.state = kit.NewTerminalState(24, 80)
	tab.displayedTitle = ""
	tab.terminalID = ""
	d.queueLayoutSave()
	tab.receivedCursor = 0
	tab.isReplaying = false
	tab.wasTruncated = false
	tab.phase = terminalOpening
	tab.focusRequested = true
	d.startTerminal(tab)
}

// startTerminal 向 serve 请求标签所在的 Executor 与目录的终端；结果由 handleTerminalOpened 在主线程应用。
func (d *Desktop) startTerminal(tab *terminalTab) {
	// 1. 未连接时直接标为已结束，说明原因。
	server := tab.workspace.server
	client := server.client
	if client == nil || server.connectionState != runtimeclient.ConnectionConnected {
		d.setTerminalExited(tab, d.t("terminal.not.connected"), true)
		return
	}
	// 2. 向 serve 请求终端，local Executor 的 shell 继承 serve 的环境。
	server.openingTerminalRequests++
	request := &runtimeclient.TerminalOpenRequest{ExecutorID: tab.executorID, Directory: tab.directory, Rows: 24, Cols: 80, ConversationID: tab.workspace.record.ID}
	d.tasks.Go(func() {
		result, err := client.OpenTerminal(d.ctx, request)
		d.window.Update(func() {
			d.handleTerminalOpened(server, client, tab, result, err)
		})
	})
}

// handleTerminalOpened 应用 terminal/open 的结果；标签在等待期间已被关闭或已重新启动时，结束刚打开的终端。
func (d *Desktop) handleTerminalOpened(server *serverConnection, client runtimeclient.Client, tab *terminalTab, result *runtimeprotocol.TerminalOpenResult, err error) {
	initialInput := tab.initialInput
	tab.initialInput = ""
	// 1. 标签已不在等待这次请求的结果：失败不再提示，成功则关掉服务端多出来的终端；无论哪种结果，打开完成后都重新同步运行中的终端。
	if d.closed {
		return
	}
	defer d.terminalChanged.Notify()
	server.openingTerminalRequests--
	defer func() {
		if d.workspace.server == server {
			d.syncRunningTerminals(d.workspace)
		}
	}()
	if tab.phase != terminalOpening {
		if err == nil {
			d.requestTerminalClose(server, client, result.TerminalID)
		}
		return
	}
	// 2. 失败的原因写进标签，让用户看到（例如 virtual Executor 不支持终端）。
	if err != nil {
		d.setTerminalExited(tab, d.getErrorText(err), true)
		return
	}
	// 3. 成功后登记终端 ID，并把布局后的真实行列数发给终端。
	tab.terminalID = result.TerminalID
	d.queueLayoutSave()
	tab.executorID = result.ExecutorID
	tab.directory = result.Directory
	tab.phase = terminalReconnecting
	if tab.workspace.server != server || server != d.serverConnection || server.connectionState != runtimeclient.ConnectionConnected || server.client != client {
		if tab.workspace.server == d.serverConnection {
			d.attachTerminal(tab)
		}
		return
	}
	tab.phase = terminalRunning
	rows, cols := tab.state.Size()
	if err := client.ResizeTerminal(tab.terminalID, uint16(rows), uint16(cols)); err != nil {
		d.showFailure(err)
	}
	// 4. 仅本次打开等待 shell 输出，之后只预填一次。
	if initialInput != "" && !tab.isReplaying {
		tab.initialInput = initialInput
		tab.initialInputDeadline = time.Now().Add(terminalInitialInputLimit)
		tab.initialInputDue = tab.initialInputDeadline
		var timer *time.Timer
		timer = time.AfterFunc(terminalInitialInputLimit, func() {
			d.window.Update(func() {
				if tab.initialInputTimer != timer || time.Now().Before(tab.initialInputDue) {
					return
				}
				input := tab.initialInput
				tab.clearInitialInput()
				if server.client == client && server.connectionState == runtimeclient.ConnectionConnected {
					d.handleTerminalInput(tab, []byte(input))
				}
			})
		})
		tab.initialInputTimer = timer
	}
}

// clearInitialInput 丢弃未发出的预填命令。
func (tab *terminalTab) clearInitialInput() {
	// 1. 停止本次打开的定时器，忽略已经排到窗口的回调。
	if tab.initialInputTimer != nil {
		tab.initialInputTimer.Stop()
		tab.initialInputTimer = nil
	}
	tab.initialInput = ""
}

// handleTerminalInput 把键盘、粘贴或自动应答的字节写给运行中的终端；回放期间和其他阶段的标签忽略输入。
func (d *Desktop) handleTerminalInput(tab *terminalTab, data []byte) {
	if d.closed || tab.phase != terminalRunning || tab.isReplaying {
		return
	}
	if err := tab.workspace.server.client.WriteTerminal(tab.terminalID, data); err != nil {
		d.showFailure(err)
	}
}

// handleTerminalResize 终端区域的行列数变化时通知运行中的终端；回放期间和其他阶段只改本地模拟器，回放结束或打开完成后会补发。
func (d *Desktop) handleTerminalResize(tab *terminalTab, rows, cols int) {
	if tab.phase != terminalRunning || tab.isReplaying {
		return
	}
	if err := tab.workspace.server.client.ResizeTerminal(tab.terminalID, uint16(rows), uint16(cols)); err != nil {
		d.showFailure(err)
	}
}

// handleTerminalOutput 把终端的输出写进对应标签的屏幕并记下输出位置；回放的最后一批输出到达后，再等 100ms 恢复发送输入。
func (d *Desktop) handleTerminalOutput(server *serverConnection, event *runtimeclient.TerminalOutput) {
	tab := d.getTerminalTab(server, event.TerminalID)
	if tab == nil {
		return
	}
	// 1. 请求的位置已被 serve 丢弃：屏幕上的旧内容接不上，换一个空屏幕从最早保留处重放。
	title := tab.state.Title()
	if event.Truncated {
		tab.wasTruncated = true
		if tab.receivedCursor > 0 {
			rows, cols := tab.state.Size()
			tab.state.Close()
			tab.state = kit.NewTerminalState(rows, cols)
		}
	}
	// 2. 写入输出并记下下一次续读的位置。
	tab.state.Write(event.Data)
	tab.receivedCursor = event.NextCursor
	if tab.initialInputTimer != nil && len(event.Data) != 0 {
		tab.initialInputDue = time.Now().Add(terminalInitialInputQuiet)
		if tab.initialInputDue.After(tab.initialInputDeadline) {
			tab.initialInputDue = tab.initialInputDeadline
		}
		tab.initialInputTimer.Reset(time.Until(tab.initialInputDue))
	}
	if title != tab.state.Title() {
		wasScheduled := !tab.titlePublishAt.IsZero()
		tab.titlePublishAt = time.Now().Add(terminalTitleQuietPeriod)
		if !wasScheduled {
			d.scheduleTerminalTitle(tab, terminalTitleQuietPeriod)
		}
	}
	if event.Truncated {
		d.terminalChanged.Notify()
	}
	// 3. 已有输出发完后，等 100ms 再恢复发送输入。
	if !event.HasMore && tab.isReplaying {
		d.scheduleTerminalReplayFinish(tab)
	}
}

// scheduleTerminalTitle 在标题停止变化后发布终端最新标题。
func (d *Desktop) scheduleTerminalTitle(tab *terminalTab, delay time.Duration) {
	// 1. 等待标题到期，在窗口线程读取最新的发布时间和标题。
	d.tasks.Go(func() {
		select {
		case <-time.After(delay):
		case <-d.ctx.Done():
			return
		}
		d.window.Update(func() {
			if d.closed || tab.titlePublishAt.IsZero() {
				return
			}
			if remaining := time.Until(tab.titlePublishAt); remaining > 0 {
				d.scheduleTerminalTitle(tab, remaining)
				return
			}
			tab.titlePublishAt = time.Time{}
			if title := tab.state.Title(); title != tab.displayedTitle {
				tab.displayedTitle = title
				d.terminalChanged.Notify()
			}
		})
	})
}

// scheduleTerminalReplayFinish 回放的最后一批输出已写入屏幕：等待 100ms 后交回主线程结束回放。
func (d *Desktop) scheduleTerminalReplayFinish(tab *terminalTab) {
	request := tab.attachRequest
	d.tasks.Go(func() {
		select {
		case <-time.After(terminalReplayQuietPeriod):
		case <-d.ctx.Done():
			return
		}
		d.window.Update(func() {
			if tab.attachRequest == request {
				d.handleTerminalReplayFinished(tab)
			}
		})
	})
}

// handleTerminalReplayFinished 回放结束，恢复发送输入。屏幕尺寸与 PTY 不同时发屏幕尺寸；尺寸相同但回放被截断时改两次尺寸，让全屏程序重画。
func (d *Desktop) handleTerminalReplayFinished(tab *terminalTab) {
	// 1. 重复的通知、已关闭或断线后的标签忽略。
	if d.closed || !tab.isReplaying || tab.phase != terminalRunning {
		return
	}
	defer d.terminalChanged.Notify()
	tab.isReplaying = false
	// 2. 按屏幕尺寸与 PTY 尺寸的比较决定补发尺寸还是重画。
	rows, cols := tab.state.Size()
	switch {
	case rows != tab.attachedRows || cols != tab.attachedCols:
		d.handleTerminalResize(tab, rows, cols)
	case tab.wasTruncated:
		client, terminalID := tab.workspace.server.client, tab.terminalID
		d.tasks.Go(func() { d.redrawTerminal(client, terminalID, rows, cols) })
	}
}

// redrawTerminal 先把终端行数减一，隔 100ms 再改回，让全屏程序收到两次尺寸变化后重画；阻塞到两次都发出，在后台 goroutine 中调用。
func (d *Desktop) redrawTerminal(client runtimeclient.Client, terminalID string, rows, cols int) {
	err := client.ResizeTerminal(terminalID, uint16(max(rows-1, 1)), uint16(cols))
	if err == nil {
		select {
		case <-time.After(terminalRedrawInterval):
		case <-d.ctx.Done():
			return
		}
		err = client.ResizeTerminal(terminalID, uint16(rows), uint16(cols))
	}
	if err != nil {
		d.window.Update(func() { d.showFailure(err) })
	}
}

// resetTerminal 请求 serve 丢掉选中终端保留的输出，成功后重画；只对运行中的终端生效。
func (d *Desktop) resetTerminal(tab *terminalTab) {
	if tab == nil || tab.phase != terminalRunning {
		return
	}
	client, terminalID := tab.workspace.server.client, tab.terminalID
	rows, cols := tab.state.Size()
	d.tasks.Go(func() {
		if err := client.ResetTerminal(d.ctx, terminalID); err != nil {
			if !errors.Is(err, d.ctx.Err()) {
				d.window.Update(func() { d.showFailure(err) })
			}
			return
		}
		d.redrawTerminal(client, terminalID, rows, cols)
	})
}

// handleTerminalExited 终端进程结束：标签保留，末尾写一行淡色的退出说明或错误。
func (d *Desktop) handleTerminalExited(server *serverConnection, event *runtimeclient.TerminalExited) {
	tab := d.getTerminalTab(server, event.TerminalID)
	if tab == nil {
		return
	}
	message := event.Error
	if message == "" {
		message = fmt.Sprintf(d.t("terminal.exited"), event.ExitCode)
	}
	d.setTerminalExited(tab, message, false)
}

// handleTerminalsDisconnected 停止使用旧接入，保留终端屏幕和续读位置。
func (d *Desktop) handleTerminalsDisconnected(server *serverConnection) {
	defer d.terminalChanged.Notify()
	server.terminalsKnown = false
	for tab := range d.serverTerminalTabs(server) {
		tab.clearInitialInput()
		if tab.phase == terminalRunning || tab.phase == terminalReconnecting {
			tab.phase, tab.attachPending, tab.isReplaying = terminalReconnecting, false, false
			tab.attachRequest++
		}
	}
}

// attachTerminal 从标签已收到的输出位置接回终端。
func (d *Desktop) attachTerminal(tab *terminalTab) {
	// 1. 只有等待接入的终端可以发起一次接入请求。
	server := tab.workspace.server
	client := server.client
	if server != d.serverConnection || client == nil || server.connectionState != runtimeclient.ConnectionConnected || tab.phase != terminalReconnecting || tab.attachPending {
		return
	}
	tab.attachPending, tab.isReplaying, tab.wasTruncated = true, true, false
	// 2. 将结果交给原标签；断开连接后旧回执失效。
	ctx := cmp.Or(d.foregroundCtx, d.ctx)
	terminalID, cursor := tab.terminalID, tab.receivedCursor
	tab.attachRequest++
	request := tab.attachRequest
	d.tasks.Go(func() {
		result, err := client.AttachTerminal(ctx, terminalID, cursor)
		d.window.Update(func() {
			if tab.attachRequest == request {
				d.handleTerminalAttached(tab, result, err)
			}
		})
	})
}

// handleTerminalAttached 应用 terminal/attach 的结果：成功后按 PTY 当前尺寸准备屏幕并开始接收输出；终端已不存在时标签标为已结束；连接断开时继续等待重连。
func (d *Desktop) handleTerminalAttached(tab *terminalTab, result *runtimeprotocol.TerminalAttachResult, err error) {
	// 1. 标签已不在等待这次结果（已关闭或终端已结束），或结果到达时连接已断开（连上后重新接入）时忽略。
	defer d.terminalChanged.Notify()
	tab.attachPending = false
	if d.closed || tab.phase != terminalReconnecting || tab.workspace.server.connectionState != runtimeclient.ConnectionConnected {
		return
	}
	// 2. 终端已不存在：标为已结束；连接断开：留在重连中等下次连上；其他原因写进标签。
	if err != nil {
		var responseErr *runtimeclient.ResponseError
		switch {
		case errors.As(err, &responseErr) && responseErr.Code == runtimeprotocol.ErrorCodeTerminalNotFound:
			d.setTerminalExited(tab, d.t("terminal.ended"), false)
		case errors.Is(err, runtimeclient.ErrConnectionLost):
		default:
			d.setTerminalExited(tab, d.getErrorText(err), true)
		}
		return
	}
	// 3. 新屏幕按 PTY 当前尺寸回放；已有内容的屏幕接着写，回放结束时再比较尺寸。
	tab.executorID = result.ExecutorID
	tab.directory = result.Directory
	tab.attachedRows, tab.attachedCols = int(result.Rows), int(result.Cols)
	if tab.receivedCursor == 0 {
		tab.state.Close()
		tab.state = kit.NewTerminalState(tab.attachedRows, tab.attachedCols)
	}
	tab.phase = terminalRunning
}

// handleTerminalsChanged 保存服务器列表，只向已显示的所属对话补充终端。
func (d *Desktop) handleTerminalsChanged(server *serverConnection, event *runtimeclient.TerminalsChanged) {
	server.terminalsKnown = event.IsKnown
	if !event.IsKnown {
		return
	}
	server.runningTerminals = event.Terminals
	if d.workspace.server == server {
		d.syncRunningTerminals(d.workspace)
	}
}

// syncRunningTerminals 把本对话还没有标签的运行中终端追加到主标签所在的组。
func (d *Desktop) syncRunningTerminals(conversation *desktopConversation) {
	// 1. 等打开请求返回终端 ID，再对照服务器列表。
	server := conversation.server
	if conversation.record.ID == "" || !server.terminalsKnown || server.openingTerminalRequests > 0 {
		return
	}
	// 2. 不改变本组的选中项，也不再次接入已有的标签。
	pane, _ := conversation.getSessionPane(conversation.record.RootSessionID)
	for _, item := range server.runningTerminals {
		if item.ConversationID != conversation.record.ID || slices.Contains(server.closingTerminalIDs, item.TerminalID) || d.getTerminalTab(server, item.TerminalID) != nil {
			continue
		}
		tab := newTerminalTab(conversation, item.ExecutorID, item.Directory)
		tab.terminalID, tab.phase = item.TerminalID, terminalReconnecting
		pane.tabs = append(pane.tabs, tab)
		conversation.layoutChanged = true
		conversation.tabListChanged.Notify()
		d.attachTerminal(tab)
	}
}

// setTerminalExited 标签标为已结束并在屏幕末尾写一行说明；失败说明用红色，其余用淡色。
func (d *Desktop) setTerminalExited(tab *terminalTab, message string, failed bool) {
	defer d.terminalChanged.Notify()
	tab.phase = terminalExited
	tab.clearInitialInput()
	style := "\x1b[2m"
	if failed {
		style = "\x1b[31m"
	}
	tab.state.Write([]byte("\r\n" + style + "[" + message + "]\x1b[0m\r\n"))
}

// closeTerminal 从分屏树移除终端，运行中的进程由显式关闭操作结束。
func (d *Desktop) closeTerminal(pane *desktopPane, index int, tab *terminalTab) {
	// 1. 移除标签，选中项移到相邻标签，空组收拢。
	conversation, wasSelected := tab.workspace, pane.getSelectedTab() == tab
	conversation.removePaneTab(pane, index)
	if wasSelected && len(pane.tabs) != 0 {
		if next, ok := pane.getSelectedTab().(*terminalTab); ok {
			next.focusRequested = true
		}
	}
	// 2. 正在打开的终端在回执到达后关闭；已退出的只释放屏幕。
	if tab.phase == terminalRunning || tab.phase == terminalReconnecting {
		server := conversation.server
		if server.client != nil {
			d.requestTerminalClose(server, server.client, tab.terminalID)
		}
	}
	tab.phase = terminalExited
	tab.clearInitialInput()
	tab.titlePublishAt = time.Time{}
	tab.state.Close()
}

// requestTerminalClose 在原连接结束终端；请求进行时不从列表重新接入。
func (d *Desktop) requestTerminalClose(server *serverConnection, client runtimeclient.Client, terminalID string) {
	server.closingTerminalIDs = append(server.closingTerminalIDs, terminalID)
	d.tasks.Go(func() {
		err := client.CloseTerminal(d.ctx, terminalID)
		d.window.Update(func() {
			server.closingTerminalIDs = slices.DeleteFunc(server.closingTerminalIDs, func(id string) bool { return id == terminalID })
			if !d.closed && err != nil && !errors.Is(err, d.ctx.Err()) {
				d.showFailure(err)
			}
		})
	})
}

// closeTerminalStates 在退出桌面时释放本地屏幕；serve 上的进程继续运行。
func (d *Desktop) closeTerminalStates() {
	for _, conversation := range d.openedConversations {
		for tab := range conversation.terminalTabs {
			tab.clearInitialInput()
			tab.state.Close()
		}
	}
}
