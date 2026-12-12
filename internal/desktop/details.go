package desktop

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"github.com/egoist/mygo/ui"
)

type rightPanelSessionKey struct{}

// loadShownPanels 在 Dock 里新显示的面板按需读取数据，与上一帧相比未变化时不重复读取。
func (d *Desktop) loadShownPanels(c *ui.Context) {
	// 1. 比较右 Dock 本帧显示的面板与上一帧。
	right, previousRight := d.getShownRightPanelID(), d.shownRightPanel
	d.shownRightPanel = right
	tab := d.workspace.lastSessionTab
	previousTab := ui.Local(c.Root(), rightPanelSessionKey{}, func() *sessionTab { return nil })
	changedTarget := tab != *previousTab
	*previousTab = tab
	if right != previousRight || changedTarget && (right == panelContext || right == panelTurns || right == panelFiles) {
		d.loadPanel(right, tab)
	}
}

// loadPanel 读取面板显示所需的数据；Agent 与调试面板直接使用已订阅的数据。
func (d *Desktop) loadPanel(panelID string, tab *sessionTab) {
	switch panelID {
	case panelContext:
		if tab.contextUsage == nil {
			d.loadContext(tab, false)
		}
		if tab.sessionDetails == nil && (tab.sessionDetailsOpen || tab.contextJSONTab == 2) {
			d.loadContext(tab, true)
		}
	case panelFiles:
		d.refreshFiles(tab)
	case panelTurns:
		if tab.turnIDs == nil {
			d.loadTurns(tab, false)
		}
	case panelRPC:
		d.loadRPCFrames()
	}
}

// getShownRightPanelID 返回右侧当前显示的面板 ID（宽窗口为 Dock，窄窗口为抽屉）；没有显示时返回空字符串。
func (d *Desktop) getShownRightPanelID() string {
	workspace := &d.preferences.Workspace
	for _, panelID := range rightPanelIDs {
		if workspace.IsPanelShown(&workspace.Right, panelID) {
			return panelID
		}
	}
	return ""
}

// panelBody 绘制面板共有的错误行与无对话空状态；emptyTitle 非空表示面板依赖当前对话，没有对话时显示它，为空（RPC）时始终显示内容。
func (d *Desktop) panelBody(c *ui.Context, tab *sessionTab, emptyTitle string, body func()) {
	// 1. 详情读取失败显示在面板顶部，没有对话时显示各面板自己的空状态。
	t := kit.GetTheme(c)
	ui.Column(c).Fill().Gap(0).Background(t.Colors.Panel).Children(func() {
		err := d.rpcError
		if tab != nil {
			err = tab.detailsError
		}
		if err != nil {
			d.errorMessageView(c, err).Margin(t.Space(2), t.Space(3), 0, t.Space(3))
		}
		if tab != nil && tab.workspace.record.ID == "" {
			kit.EmptyState(c, emptyTitle, "")
			return
		}
		body()
	})
}

// panelListViewport 让面板滚动内容从标题线下直接开始，水平内边距由内容决定。
func panelListViewport(viewport ui.Element, horizontalInset float32) ui.Element {
	return viewport.Grow(1).MinHeight(0).Padding(0, horizontalInset)
}

// panelScroll 绘制可滚动的面板内容，文字起点与 Dock 标题同在 x=12；body 里每个块是一个自己 0 间距的列，块与块之间 12。
func (d *Desktop) panelScroll(c *ui.Context, panelID string, body func()) {
	t := kit.GetTheme(c)
	panelListViewport(ui.Scroll(c.Key(panelID)), t.Space(3)).Gap(t.Space(3)).Children(body)
}

// agentPanel 右 Dock 的 Agent 面板：Session 层级树。
func (d *Desktop) agentPanel(c *ui.Context, tab *sessionTab) {
	d.panelBody(c, tab, d.t("panel.agent.empty"), func() {
		if len(d.workspace.sessionInfos) == 0 {
			kit.EmptyState(c, d.t("panel.agent.none"), "")
			return
		}
		panelListViewport(ui.Scroll(c.Key(panelAgent)), 0).Gap(0).Children(func() { d.agentsTreeView(c, tab) })
	})
}

// contextPanel 显示用量摘要或一份可独立滚动的原始数据。
func (d *Desktop) contextPanel(c *ui.Context, tab *sessionTab) {
	d.panelBody(c, tab, d.t("panel.context.empty"), func() {
		t := kit.GetTheme(c)
		previous := tab.contextJSONTab
		kit.Segmented(c.Key("context-tabs"), &tab.contextJSONTab, []string{d.t("context"), d.t("raw.data"), d.t("settings.executors")}).Margin(t.Space(1), t.Space(3)).Shrink(0)
		if tab.contextJSONTab == 2 && previous != 2 && tab.sessionDetails == nil {
			d.loadContext(tab, true)
		}
		if tab.contextJSONTab == 0 {
			d.panelScroll(c, panelContext, func() { d.contextView(c, tab) })
			return
		}
		if tab.contextJSONTab == 1 && tab.contextUsage == nil || tab.contextJSONTab == 2 && tab.sessionDetails == nil {
			kit.EmptyState(c, d.t("context.has.not.been.loaded"), "")
			return
		}
		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			if tab.contextJSONTab == 1 {
				d.jsonView(c, "raw-context", d.t("raw.context.data"), tab.contextUsage, kit.JSONOpt{HeightMode: kit.JSONFill})
			} else {
				d.jsonView(c, "executors-details", d.t("executors.skills.and.tools"), tab.sessionDetails, kit.JSONOpt{HeightMode: kit.JSONFill})
			}
		})
	})
}

// turnsPanel 右 Dock 的 Turn 面板：游标分页的 Turn 历史。
func (d *Desktop) turnsPanel(c *ui.Context, tab *sessionTab) {
	d.panelBody(c, tab, d.t("panel.turns.empty"), func() { d.turnsView(c, tab) })
}

// rpcPanel 右 Dock 的 RPC 面板：全局日志，不依赖当前对话。
func (d *Desktop) rpcPanel(c *ui.Context) {
	d.panelBody(c, nil, "", func() { d.rpcLogView(c) })
}

// debugPanel 在单个阅读器中显示 Item、配对结果或 Turn。
func (d *Desktop) debugPanel(c *ui.Context, session *sessionTab) {
	d.panelBody(c, session, d.t("panel.debug.empty"), func() {
		type debugJSON struct {
			key, label string
			data       any
		}
		var tabs []debugJSON
		for _, view := range session.items {
			if session.inspectedItem == "" || string(view.Item.ID) != session.inspectedItem {
				continue
			}
			tabs = append(tabs, debugJSON{"item-" + string(view.Item.ID), "Item", view.Item})
			if view.Item.ToolCall != nil {
				for _, result := range session.items {
					if call := result.Item.ToolResult; call != nil && call.CallID == view.Item.ToolCall.CallID {
						tabs = append(tabs, debugJSON{"result-" + string(result.Item.ID), d.t("associated.result"), result.Item})
						break
					}
				}
			}
			break
		}
		if turn, ok := session.turns[session.inspectedTurn]; ok && session.inspectedTurn != "" {
			tabs = append(tabs, debugJSON{"turn-" + string(turn.ID), "Turn", turn})
		}
		if len(tabs) == 0 {
			if session.inspectedItem != "" {
				kit.EmptyState(c, d.t("item.is.outside.loaded.history"), "")
			} else {
				kit.EmptyState(c, d.t("choose.an.item.or.turn.to.inspect"), d.t("panel.debug.none.detail"))
			}
			return
		}
		t := kit.GetTheme(c)
		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			selected := min(session.inspectedJSONTab, len(tabs)-1)
			if session.inspectedJSONTab < 0 {
				selected = len(tabs) - 1
			}
			if len(tabs) > 1 {
				labels := make([]string, 0, len(tabs))
				for _, tab := range tabs {
					labels = append(labels, tab.label)
				}
				before := selected
				kit.Segmented(c.Key("debug-tabs"), &selected, labels).Margin(t.Space(1), t.Space(3)).Shrink(0)
				if selected != before {
					session.inspectedJSONTab = selected
				}
			}
			tab := tabs[selected]
			label := tab.label
			if len(tabs) > 1 {
				label = ""
			}
			d.jsonView(c, tab.key, label, tab.data, kit.JSONOpt{HeightMode: kit.JSONFill})
		})
	})
}

// agentsTreeView 从完整对话订阅构建父子层级，不为 Session 另开分页。
func (d *Desktop) agentsTreeView(c *ui.Context, tab *sessionTab) {
	// 1. 保留深度优先顺序，仅对连续的后台会话行做高度过渡。
	t := kit.GetTheme(c)
	showActionColumn := slices.ContainsFunc(tab.workspace.sessionInfos, func(info runtime.SessionRuntimeInfo) bool {
		return info.Session.External != nil && info.Session.DetachedConversationID == ""
	})
	infos := orderedSessionInfos(tab.workspace.sessionInfos)
	backgroundCount := 0
	for len(infos) > 0 {
		info := infos[0]
		if !info.Session.Background {
			d.agentTreeRow(c, tab, info, showActionColumn)
			infos = infos[1:]
			continue
		}
		end := 1
		for end < len(infos) && infos[end].Session.Background {
			end++
		}
		backgroundCount += end
		kit.DisclosureBody(c.Key([2]string{"background-agents-body", string(info.Session.ID)}), tab.backgroundExpanded, func() {
			ui.Column(c).FillWidth().Gap(0).Children(func() {
				for _, info := range infos[:end] {
					d.agentTreeRow(c, tab, info, showActionColumn)
				}
			})
		})
		infos = infos[end:]
	}
	if backgroundCount == 0 {
		return
	}

	// 2. 在会话列表末尾显示共用开关，点击后请求下一帧更新各段。
	label := fmt.Sprintf(d.t("background.agents"), backgroundCount)
	button := ui.ButtonBase(c.Key("background-agents")).FillWidth().Height(t.Metrics.ControlHeight).Padding(0, t.Space(3)).Justify(ui.Start).AlignItems(ui.Center).Label(label).Expanded(tab.backgroundExpanded)
	kit.StylePanelListRow(c, button, tab.backgroundExpanded)
	button.Children(func() { t.TextRole(ui.Text(c, label), kit.TextCaption).TextColor(t.Colors.Muted) })
	if button.Clicked() {
		tab.backgroundExpanded = !tab.backgroundExpanded
		c.Invalidate()
	}
}

// agentTreeRow 绘制单条 Agent 会话及其状态、用量和操作。
func (d *Desktop) agentTreeRow(c *ui.Context, tab *sessionTab, info runtime.SessionRuntimeInfo, showActionColumn bool) {
	// 1. 深度从真实父 Session 链计算。
	t := kit.GetTheme(c)
	record := info.Session
	depth := 0
	parent := info.Session.ParentSessionID
	seen := map[defs.SessionID]bool{}
	for parent != "" && !seen[parent] {
		seen[parent] = true
		depth++
		next := defs.SessionID("")
		for _, candidate := range tab.workspace.sessionInfos {
			if candidate.Session.ID == parent {
				next = candidate.Session.ParentSessionID
				break
			}
		}
		parent = next
	}
	// 2. 按图标、名称、状态、模型、用量和操作排列 Agent 行。
	meta := info.Session.AgentName + "  " + string(info.State)
	if info.LastTurnStatus != "" {
		meta += "  " + string(info.LastTurnStatus)
	}
	title := d.getSessionName(record.ID)
	var labels []string
	for k, v := range record.Labels {
		labels = append(labels, k+"="+v)
	}
	slices.Sort(labels)
	description := strings.Join(labels, " ")
	icon := kit.IconBot
	if record.External != nil {
		icon = d.sessionBrandIcon(record.AgentName)
	}
	detached := record.DetachedConversationID != ""
	if detached {
		icon = kit.IconGitFork
		title += " ↗"
	}
	reload, detach := d.externalSessionActions(tab, record)
	var menu []kit.MenuItem
	if reload != nil {
		menu = append(menu, *reload)
	}
	if detach != nil {
		menu = append(menu, *detach)
	}
	model := cmp.Or(info.ActiveTurnModel.Ref.ModelID, record.Model.Ref.ModelID)
	if model == "" && record.TaskName == "" {
		model = record.AgentName
	}
	selected := record.ID == tab.sessionID
	row := ui.ButtonBase(c.Key(record.ID)).FillWidth().Height(t.Metrics.ControlHeight+t.Space(5)).
		Padding(0, t.Space(2), 0, t.Space(3)+float32(depth)*t.Space(4)).
		Justify(ui.Start).AlignItems(ui.Stretch).Label("Session " + string(record.ID))
	kit.StylePanelListRow(c, row, selected)
	showActions := selected || row.Hovered() || row.FocusWithin()
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(0).Children(func() {
			ui.Row(c).Height(t.Metrics.ControlHeight).Gap(t.Space(1)).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icon).Size(kit.IconSizeLarge, kit.IconSizeLarge).Margin(0, t.Space(1), 0, 0).Shrink(0).TextColor(t.Colors.Muted)
				titleColor := t.Colors.Text
				if record.Background && !selected {
					titleColor = t.Colors.Muted
				}
				t.TextRole(ui.Text(c, title).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0), kit.TextUI).TextColor(titleColor)
				ui.Row(c).Size(kit.IconSizeLarge, kit.IconSizeLarge).Shrink(0).Center().Children(func() {
					switch {
					case info.State == session.SessionStateRunning:
						kit.Spinner(c, kit.IconSizeLarge).Label(d.t("running"))
					case info.State == session.SessionStateStopping:
						ui.Icon(c, kit.IconCirclePause).Size(kit.IconSizeLarge, kit.IconSizeLarge).TextColor(t.Colors.Warning).Label(d.getSessionStateLabel(info.State))
					case info.LastTurnStatus == defs.TurnStatusFailed:
						ui.Icon(c, kit.IconCircleX).Size(kit.IconSizeLarge, kit.IconSizeLarge).TextColor(t.Colors.Danger).Label(d.t("error.operation.failed"))
					case info.LastTurnStatus == defs.TurnStatusInterrupted:
						ui.Icon(c, kit.IconCirclePause).Size(kit.IconSizeLarge, kit.IconSizeLarge).TextColor(t.Colors.Warning).Label(d.t("turn.interrupted"))
					case info.LastTurnStatus == defs.TurnStatusCompleted:
						ui.Icon(c, kit.IconCircleCheck).Size(kit.IconSizeLarge, kit.IconSizeLarge).TextColor(t.Colors.Muted).Label(d.t("completed"))
					case info.State == session.SessionStateStopped:
						ui.Icon(c, kit.IconCircleStop).Size(kit.IconSizeLarge, kit.IconSizeLarge).TextColor(t.Colors.Muted).Label(d.getSessionStateLabel(info.State))
					}
				})
				if showActionColumn {
					if len(menu) == 0 {
						ui.Box(c).Width(t.Metrics.CompactHeight).Shrink(0)
						return
					}
					label := d.t("session.actions")
					action := kit.IconButtonWith(c, kit.IconEllipsis, label, kit.IconButtonOpt{Size: kit.IconButtonCompact, Tooltip: label})
					if !showActions {
						action.Opacity(0).PassThrough()
					}
					d.handleMenuClosed(tab, kit.MenuButton(c, action, menu))
				}
			})
			ui.Row(c).Padding(0, 0, 0, kit.IconSizeLarge+t.Space(2)).Gap(t.Space(2)).AlignItems(ui.Center).Children(func() {
				if model != "" {
					t.TextRole(ui.Text(c, model).SingleLine().Ellipsis("…").Grow(1).MinWidth(0), kit.TextCaption).TextColor(t.Colors.Muted)
				} else {
					ui.Spacer(c)
				}
				usage := fmt.Sprintf("↑%s ↓%s", tokenNumber(info.Usage.Input), tokenNumber(info.Usage.Output))
				t.TextRole(ui.Text(c, usage).SingleLine().Shrink(0), kit.TextToken).FixedLineHeight(t.Space(4)).TextColor(t.Colors.Muted)
			})
		})
	})
	hint := fmt.Sprintf("%s  %s %s  %s %s", meta, d.t("input.tokens"), tokenNumber(info.Usage.Input), d.t("output.tokens"), tokenNumber(info.Usage.Output))
	if description != "" {
		hint += "\n" + description
	}
	if detached {
		hint = d.t("session.detached") + "\n" + description
	}
	kit.Tooltip(c, row, hint)
	// 3. 显示会话菜单或打开选中的会话。
	if len(menu) > 0 {
		d.handleMenuClosed(tab, kit.ContextMenu(c, row, menu))
	}
	if row.Clicked() {
		if detached {
			d.openConversation(record.DetachedConversationID, "")
		} else {
			d.openSession(d.workspace, d.workspace.selectedPane, record.ID)
		}
	}
}

func (d *Desktop) sessionBrandIcon(name string) *ui.SVG {
	for _, a := range d.agents {
		if a.Name == name {
			return agentBrandIcon(a.Icon)
		}
	}
	return kit.IconBot
}

// externalSessionActions 返回会话树与工具栏共用的重载、转出动作。
func (d *Desktop) externalSessionActions(tab *sessionTab, record defs.Session) (reload, detach *kit.MenuItem) {
	if record.External == nil || record.DetachedConversationID != "" {
		return nil, nil
	}
	client := d.client
	params := runtimeprotocol.SessionParams{ConversationID: record.ConversationID, SessionID: record.ID}
	reload = &kit.MenuItem{Title: d.t("reload.agent"), Icon: kit.IconRefresh, OnSelect: func() { d.reloadExternalSession(params) }}
	if record.ParentSessionID != "" {
		detach = &kit.MenuItem{Title: d.t("detach.session"), Icon: kit.IconGitFork, OnSelect: func() {
			d.tasks.Go(func() {
				_, err := client.DetachSession(d.ctx, &params)
				d.window.Update(func() {
					if d.closed || d.client != client {
						return
					}
					if err != nil {
						d.showFailure(err)
						return
					}
					d.refreshSidebarServer(d.serverConnection, getSidebarWorkLocation(tab.workspace.record))
				})
			})
		}}
	}
	return reload, detach
}

func (d *Desktop) reloadExternalSession(params runtimeprotocol.SessionParams) {
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	d.tasks.Go(func() {
		err := client.ReloadSession(ctx, &params)
		d.window.Update(func() {
			if !d.isForegroundServerRequest(server, foreground) {
				return
			}
			if err != nil {
				d.showFailure(err)
			}
		})
	})
}

// getSessionStateLabel 返回非空闲 Session 状态的本地化短词。
func (d *Desktop) getSessionStateLabel(state session.SessionState) string {
	key := "agent.state." + string(state)
	if label := d.t(key); label != key {
		return label
	}
	return string(state)
}

// orderedSessionInfos 按父子关系深度优先排列，同级使用稳定 Session ID。
func orderedSessionInfos(infos []runtime.SessionRuntimeInfo) []runtime.SessionRuntimeInfo {
	// 1. 原记录只读，父节点紧邻其全部后代。
	sorted := slices.Clone(infos)
	slices.SortFunc(sorted, func(a, b runtime.SessionRuntimeInfo) int {
		return strings.Compare(string(a.Session.ID), string(b.Session.ID))
	})
	known := map[defs.SessionID]bool{}
	for _, info := range infos {
		known[info.Session.ID] = true
	}
	visited := map[defs.SessionID]bool{}
	result := []runtime.SessionRuntimeInfo{}
	var appendSession func(runtime.SessionRuntimeInfo)
	appendSession = func(info runtime.SessionRuntimeInfo) {
		if visited[info.Session.ID] {
			return
		}
		visited[info.Session.ID] = true
		result = append(result, info)
		for _, candidate := range sorted {
			if candidate.Session.ParentSessionID == info.Session.ID {
				appendSession(candidate)
			}
		}
	}
	for _, info := range sorted {
		if info.Session.ParentSessionID == "" || !known[info.Session.ParentSessionID] {
			appendSession(info)
		}
	}
	for _, info := range sorted {
		appendSession(info)
	}
	return result
}

// sessionLink 导航至工具、来信或层级树指向的真实 Session。
func (d *Desktop) sessionLink(c *ui.Context, tab *sessionTab, sessionID defs.SessionID) ui.Element {
	// 1. 已订阅 Session 直接切换；其他 Session 先查询所属对话。
	if sessionID == "" {
		return ui.Element{}
	}
	name := d.getSessionName(sessionID)
	role := kit.TextUI
	if name == string(sessionID) {
		role = kit.TextCode
	}
	link := kit.LinkWithRole(c, name, role).Label("Session " + string(sessionID))
	if link.Clicked() {
		pane, _ := tab.workspace.getSessionPane(tab.sessionID)
		d.openSession(tab.workspace, pane, sessionID)
	}
	return link
}

// getSessionName 返回 Session 的显示名：主 Session 是「主 Session」，子 Agent 优先用任务名，否则是 Session ID。
func (d *Desktop) getSessionName(sessionID defs.SessionID) string {
	name := string(sessionID)
	if sessionID == d.workspace.record.RootSessionID {
		name = d.t("root.session")
	}
	for _, info := range d.workspace.sessionInfos {
		if info.Session.ID == sessionID && info.Session.TaskName != "" {
			name = info.Session.TaskName
		}
	}
	return name
}

// openSession 切换到已订阅的 Session；未订阅时先查询所属对话再打开。
func (d *Desktop) openSession(workspace *desktopConversation, pane *desktopPane, sessionID defs.SessionID) {
	for _, info := range workspace.sessionInfos {
		if info.Session.ID == sessionID {
			d.openConversationFromPane(pane, info.Session.ConversationID, sessionID)
			return
		}
	}
	client := workspace.server.client
	d.tasks.Go(func() {
		session, err := client.GetSessionByID(d.ctx, sessionID)
		d.window.Update(func() {
			if d.closed || d.workspace != workspace {
				return
			}
			if err != nil {
				d.showFailure(err)
				return
			}
			// 查询期间来源组可能已收拢，此时不再往其他组加页。
			for group := range workspace.layout.leaves {
				if group == pane {
					d.openConversationFromPane(pane, session.ConversationID, sessionID)
					break
				}
			}
		})
	})
}

// loadContext 按需读取用量和静态详情，刷新时保留已显示值。
func (d *Desktop) loadContext(tab *sessionTab, details bool) {
	// 1. 绑定原阅读目标和本次详情查询。
	client := tab.workspace.server.client
	if client == nil || !tab.readingReady || details && tab.sessionDetailsLoading || !details && tab.contextLoading {
		return
	}
	target, ctx := tab.getReadingTarget(), cmp.Or(tab.readingCtx, d.ctx)
	if details {
		tab.sessionDetailsLoading = true
	} else {
		tab.contextLoading = true
	}
	tab.detailsError = nil
	if details {
		win := d.window
		d.tasks.Go(func() {
			details, err := client.GetSessionDetails(ctx, target.ConversationID, target.SessionID)
			win.Update(func() {
				if !d.closed && ctx.Err() == nil {
					tab.handleSessionDetails(target, details, err)
				}
			})
		})
		return
	}
	d.tasks.Go(func() {
		usage, err := client.GetContextUsage(ctx, target.ConversationID, target.SessionID)
		d.window.Update(func() {
			if d.closed || ctx.Err() != nil || tab.getReadingTarget() != target {
				return
			}
			tab.contextLoading = false
			tab.detailsError = err
			if err == nil {
				tab.contextUsage = &usage
			}
		})
	})
}

// handleSessionDetails 把静态详情交还发起查询的阅读页。
func (tab *sessionTab) handleSessionDetails(target readingTarget, details conversation.SessionDetails, err error) {
	// 1. 历史替换前的旧请求不改变本次查询状态。
	if tab.getReadingTarget() != target {
		return
	}
	tab.sessionDetailsLoading = false
	tab.detailsError = err
	if err == nil {
		tab.sessionDetails = &details
	}
}

// contextView 展示下一次请求的预计用量、阈值与最近模型上报用量；事实用两列，估算加「≈」，未知写「未知」。
// 每个块（下一次请求、最近一次请求、会话配置、原始数据）是 0 间距的列，事实行 28 高紧挨着，块与块之间由 panelScroll 隔开。
func (d *Desktop) contextView(c *ui.Context, tab *sessionTab) {
	// 1. 第一块：小节标题右侧是刷新图标按钮。
	t := kit.GetTheme(c)
	usage := tab.contextUsage
	ui.Column(c).Gap(0).Shrink(0).Children(func() {
		d.contextSection(c, tab, d.t("next.request"), true)
		if usage == nil {
			t.TextRole(ui.Text(c, d.t("context.has.not.been.loaded")), kit.TextUI).TextColor(t.Colors.Muted)
			return
		}
		// 2. 来源未知时不画进度也不写 0。
		next := usage.NextRequest
		estimated := "≈"
		if next.Source == runtime.ContextUsageSourceActual {
			estimated = ""
		}
		if next.Source == runtime.ContextUsageSourceUnknown {
			d.contextFact(c, d.t("estimated.tokens"), d.t("unknown"), "")
		} else {
			if next.Window > 0 {
				ratio := min(float32(next.Tokens)/float32(next.Window), 1)
				ui.Row(c).Height(t.Metrics.ControlHeight).Gap(t.Space(2)).AlignItems(ui.Center).Children(func() {
					kit.ProgressBar(c, ratio).Grow(1)
					t.TextRole(ui.Text(c, fmt.Sprintf("%.1f%%", float64(next.Tokens)*100/float64(next.Window))), kit.TextToken).TextColor(t.Colors.Muted)
				})
			}
			d.contextFact(c, d.t("estimated.tokens"), estimated+tokenNumber(next.Tokens), fmt.Sprint(next.Tokens))
			d.contextTokenFact(c, d.t("context.window"), "", next.Window)
		}
		d.contextFact(c, d.t("source"), d.t("context.source."+string(next.Source)), "")
		d.contextTokenFact(c, d.t("compaction.threshold"), "", usage.ThresholdTokens)
		d.contextTokenFact(c, d.t("system.prompt.tokens"), "≈", usage.SystemTokens)
		d.contextTokenFact(c, d.t("tool.definition.tokens"), "≈", usage.ToolTokens)
	})
	if usage == nil {
		return
	}
	// 3. 第二块：最近一次模型请求实际上报的用量。
	if last := usage.LastRequest; last != nil {
		ui.Column(c).Gap(0).Shrink(0).Children(func() {
			d.contextSection(c, tab, d.t("last.request"), false)
			d.contextFact(c, d.t("model"), last.Model.String(), "")
			d.contextTokenFact(c, d.t("input"), "", last.Usage.Input)
			d.contextTokenFact(c, d.t("cache.read"), "", last.Usage.CacheRead)
			d.contextTokenFact(c, d.t("output"), "", last.Usage.Output)
		})
	}
	// 4. 第三块：会话配置，展开时才读取；Agent 和模型同样是事实行。
	wasOpen := tab.sessionDetailsOpen
	kit.Disclosure(c, d.t("session.configuration"), &tab.sessionDetailsOpen, func() {
		details := tab.sessionDetails
		if details == nil {
			return
		}
		ui.Column(c).Gap(0).Children(func() {
			d.contextFact(c, d.t("agent"), details.Session.AgentName, "")
			if details.Model != nil {
				d.contextFact(c, d.t("model"), details.Model.Ref.String(), "")
			}
			if details.CompactModel != nil {
				d.contextFact(c, d.t("summary.model"), details.CompactModel.Ref.String(), "")
			}
		})
	})
	if !wasOpen && tab.sessionDetailsOpen {
		d.loadContext(tab, true)
	}
}

// contextSection 绘制面板内的小节标题；withRefresh 时右侧是刷新上下文的图标按钮。
func (d *Desktop) contextSection(c *ui.Context, tab *sessionTab, title string, withRefresh bool) {
	t := kit.GetTheme(c)
	ui.Row(c.Key(title)).Height(t.Metrics.ControlHeight).Shrink(0).AlignItems(ui.Center).Children(kit.IconButtonGroup(c, kit.IconButtonCompact, func() {
		t.TextRole(ui.Text(c, title).SingleLine().Grow(1), kit.TextUI)
		if !withRefresh {
			return
		}
		refresh := kit.IconButtonTip(c, kit.IconRefresh, d.t("refresh.context")).Disabled(tab.contextLoading || tab.sessionDetailsLoading)
		if refresh.Clicked() {
			d.loadContext(tab, false)
			if tab.sessionDetailsOpen {
				d.loadContext(tab, true)
			}
		}
	}))
}

// contextFact 绘制两列事实：标签次要色靠左，值靠右用等宽数字；tooltip 非空时悬停显示完整值。
func (d *Desktop) contextFact(c *ui.Context, label, value, tooltip string) {
	t := kit.GetTheme(c)
	row := ui.Row(c.Key(label)).Height(t.Metrics.ControlHeight).Shrink(0).Padding(0, 0, 0, t.Space(6)).Gap(t.Space(2)).AlignItems(ui.Center)
	row.Children(func() {
		ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Gap(t.Space(2)).AlignItems(ui.Baseline).Children(func() {
			t.TextRole(ui.Text(c, label).SingleLine().Grow(1).Shrink(1).MinWidth(0), kit.TextUI).TextColor(t.Colors.Muted)
			t.TextRole(ui.Text(c, value).SingleLine().Shrink(0).Selectable(), kit.TextToken)
		})
	})
	if tooltip != "" {
		kit.Tooltip(c, row, tooltip)
	}
}

// contextTokenFact 绘制 token 数事实；prefix 是估算标记，数值不大于 0 时写「未知」。
func (d *Desktop) contextTokenFact(c *ui.Context, label, prefix string, value int) {
	if value <= 0 {
		d.contextFact(c, label, d.t("unknown"), "")
		return
	}
	d.contextFact(c, label, prefix+tokenNumber(value), fmt.Sprint(value))
}

// loadTurns 按游标读取新到旧的 Turn 页。
func (d *Desktop) loadTurns(tab *sessionTab, reset bool) {
	client := tab.workspace.server.client
	if client == nil || !tab.readingReady || tab.turnsLoading {
		return
	}
	target, ctx := tab.getReadingTarget(), cmp.Or(tab.readingCtx, d.ctx)
	cursor := tab.turnCursor
	if reset {
		cursor.ID = ""
		cursor.UpdatedAt = 0
	}
	tab.turnsLoading = true
	d.tasks.Go(func() {
		page, err := client.ListTurns(ctx, &runtimeclient.ListTurnsRequest{ConversationID: target.ConversationID, SessionID: target.SessionID, Cursor: cursor, Limit: 30, Order: storage.Order{Direction: storage.DirectionDesc}})
		d.window.Update(func() {
			if d.closed || ctx.Err() != nil || tab.getReadingTarget() != target {
				return
			}
			tab.turnsLoading = false
			tab.detailsError = err
			if err != nil {
				return
			}
			// 已加载的空页也保留为空切片；nil 才表示尚未查询。
			if reset || tab.turnIDs == nil {
				tab.turnIDs = make([]defs.TurnID, 0, len(page.Turns))
			}
			for _, turn := range page.Turns {
				if !slices.Contains(tab.turnIDs, turn.ID) {
					tab.turnIDs = append(tab.turnIDs, turn.ID)
				}
				tab.turns[turn.ID] = turn
			}
			tab.turnCursor = page.NextCursor
		})
	})
}

// turnsRefreshView 在 Turn 面板标题栏右端绘制刷新按钮。
func (d *Desktop) turnsRefreshView(c *ui.Context, tab *sessionTab) {
	refresh := kit.IconButtonTip(c.Key("turns-refresh"), kit.IconRefresh, d.t("refresh.turns")).Disabled(tab.turnsLoading || d.workspace.record.ID == "")
	if refresh.Clicked() {
		d.loadTurns(tab, true)
	}
}

// turnsView 虚拟绘制 Turn，用服务端游标在列表尾部加载下一页。
func (d *Desktop) turnsView(c *ui.Context, tab *sessionTab) {
	// 1. 刷新不清空旧页，选择与滚动跟随稳定 Turn ID。
	if tab.turnsLoading && len(tab.turnIDs) == 0 {
		kit.LoadingState(c, d.t("loading"), kit.LoadingStateOpt{})
		return
	}
	if len(tab.turnIDs) == 0 && tab.turnCursor.ID == "" {
		if tab.detailsError == nil {
			kit.EmptyState(c, d.t("panel.turns.none"), "")
		}
		return
	}
	if tab.turnList == nil {
		tab.turnList = &ui.ListState{}
	}
	listState := tab.turnList
	ids := tab.turnIDs
	target := tab.getReadingTarget()
	// 2. 序号从最早一轮数起；历史还没读完时不知道总数，不显示序号。
	hasMore := tab.turnCursor.ID != ""
	listState.Key = func(index int) any { return ids[index] }
	list := ui.List(c.Key("turn-history"), listState, len(ids), func(index int) {
		if tab.readingRequest != target.Request {
			return
		}
		number := 0
		if !hasMore {
			number = len(ids) - index
		}
		d.turnRow(c, tab, tab.turns[ids[index]], number)
	}).Gap(0)
	panelListViewport(list, 0)
	// 3. 一次只请求下一游标页，不循环读取全部历史。
	if tab.readingRequest != target.Request {
		return
	}
	_, last := listState.Visible()
	if hasMore && last >= len(tab.turnIDs)-2 && !tab.turnsLoading && tab.detailsError == nil {
		d.loadTurns(tab, false)
	}
	if tab.turnsLoading {
		kit.LoadingState(c, d.t("loading"), kit.LoadingStateOpt{Inline: true})
	}
}

// turnRow 绘制一个 Turn：28 高的行显示「#序号 首条输入摘要」、非成功状态图标和右侧相对时间；点击跳到该 Turn 的消息，行尾的调试按钮打开 Turn 原文。
func (d *Desktop) turnRow(c *ui.Context, tab *sessionTab, turn defs.Turn, number int) {
	// 1. 标题是序号加输入摘要；摘要读不到（历史未加载）时用输入输出用量代替。
	t := kit.GetTheme(c)
	tokens := tokenNumber(turn.Usage.Input) + " / " + tokenNumber(turn.Usage.Output)
	title := cmp.Or(getTurnInputSummary(turn, tab.items, 60), tokens)
	if number > 0 {
		title = fmt.Sprintf("#%d %s", number, title)
	}
	row := kit.PanelListRow(c.Key(turn.ID), kit.ListRowOpt{
		Title:   title,
		Leading: func() { kit.StatusIcon(c, getTurnActivityStatus(turn.Status)) },
		Trailing: func() {
			if turn.UpdatedAt != 0 {
				when := ui.Text(c, formatRelativeTime(turn.UpdatedAt, c.Now(), d.t)).SingleLine().Shrink(0)
				t.TextRole(when, kit.TextCaption).TextColor(t.Colors.Placeholder)
				kit.Tooltip(c, when, time.UnixMilli(turn.UpdatedAt).Local().Format("2006-01-02 15:04:05"))
			}
		},
		Actions: func() {
			if kit.IconButtonTip(c.Key("inspect-"+string(turn.ID)), kit.IconBug, d.t("inspect.turn")).Clicked() {
				tab.inspectedTurn = turn.ID
				tab.inspectedJSONTab = -1
				d.openPanel(panelDebug)
			}
		},
	}).FillWidth().Label(title)
	// 2. 悬停提示用量；失败的 Turn 带上错误原文。
	hint := d.t("input") + " " + tokenNumber(turn.Usage.Input) + "  " + d.t("output") + " " + tokenNumber(turn.Usage.Output)
	if turn.Error != "" {
		hint += "\n" + turn.Error
	}
	kit.Tooltip(c, row, hint)
	if row.Clicked() {
		tab.turnJumpRequested = turn.ID
	}
}

// getTurnActivityStatus 返回 Turn 状态对应的状态图标；完成显示为空。
func getTurnActivityStatus(status defs.TurnStatus) kit.ActivityStatus {
	switch status {
	case defs.TurnStatusRunning:
		return kit.ActivityRunning
	case defs.TurnStatusFailed:
		return kit.ActivityFailed
	case defs.TurnStatusInterrupted:
		return kit.ActivityInterrupted
	}
	return ""
}
