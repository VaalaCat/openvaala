package app

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/storage"
)

// loadShownPanels 在 Dock 里新显示的面板按需读取数据，与上一帧相比未变化时不重复读取。
func (d *Desktop) loadShownPanels() {
	// 1. 比较右 Dock 本帧显示的面板与上一帧。
	right, previousRight := d.getShownRightPanelID(), d.shownRightPanel
	d.shownRightPanel = right
	tab := d.workspace.lastSessionTab
	changedTarget := tab != d.shownPanelSession
	d.shownPanelSession = tab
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
func (d *Desktop) panelBody(tab *sessionTab, panelID, emptyTitle string, body func()) {
	// 1. 详情读取失败显示在面板顶部，没有对话时显示各面板自己的空状态。
	t := kit.GetTheme()
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(0), s.Background(t.Colors.Panel)).Children(func() {
		// 2. 每项错误只订阅对应读取结果，重试时重新发同一查询。
		showError := func(server func() *serverConnection, read func() (error, bool), retry func()) {
			ui.DynamicOn(func() string {
				d.connectionChanged.Get()
				err, cached := read()
				if err != nil && (!cached || shouldShowLoadError(server(), err)) {
					return err.Error()
				}
				return ""
			}, func(message string) {
				if message != "" {
					kit.LoadingState(message, kit.LoadingStateOpt{Inline: true, RetryLabel: d.t("retry"), OnRetry: retry})
				}
			})
		}
		if tab == nil {
			showError(func() *serverConnection { return d.serverConnection }, func() (error, bool) {
				d.rpcChanged.Get()
				return d.rpcError, d.rpcFrames != nil
			}, d.loadRPCFrames)
		} else {
			server := func() *serverConnection { return tab.workspace.server }
			switch panelID {
			case panelTurns:
				showError(server, func() (error, bool) {
					tab.readErrorsChanged.Get()
					return tab.turnRecordsError, len(tab.turns) != 0
				}, func() { d.loadVisibleTurns(tab) })
				showError(server, func() (error, bool) {
					tab.readErrorsChanged.Get()
					return tab.turnListError, tab.turnIDs != nil
				}, func() { d.loadTurns(tab, tab.turnListRetryReset) })
			case panelContext, panelDebug:
				if panelID == panelContext {
					showError(server, func() (error, bool) {
						tab.readErrorsChanged.Get()
						return tab.contextUsageError, tab.contextUsage != nil
					}, func() { d.loadContext(tab, false) })
				}
				showError(server, func() (error, bool) {
					tab.readErrorsChanged.Get()
					return tab.sessionDetailsError, tab.sessionDetails != nil
				}, func() { d.loadContext(tab, true) })
			}
		}
		if tab != nil && tab.workspace.record.ID == "" {
			kit.EmptyState(emptyTitle, "")
			return
		}
		ui.Show(func() bool {
			if tab != nil {
				if panelID != panelContext && panelID != panelDebug {
					return false
				}
				tab.contextUsageChanged.Get()
				return tab.contextLoading && tab.contextUsage == nil || tab.sessionDetailsLoading && tab.sessionDetails == nil
			}
			d.rpcChanged.Get()
			return d.rpcLoading && d.rpcFrames == nil
		}, func() {
			ui.Column().Style(s.Padding(t.Space(3))).Children(func() { kit.SkeletonBlock() })
		})
		body()
	})
}

// panelListViewport 在面板内容和页头之间留出列表外距。
func panelListViewport(viewport ui.Element, horizontalInset float32) ui.Element {
	// 1. 侧栏已有水平外距，Dock 列表由视口统一留出。
	return viewport.Style(s.Grow(1)).Style(s.MinHeight(0)).Style(s.Padding(kit.GetTheme().PanelListInset(), horizontalInset))
}

// panelScroll 绘制可滚动的面板内容，文字起点与 Dock 标题同在 x=12；body 里每个块是一个自己 0 间距的列，块与块之间 12。
func (d *Desktop) panelScroll(panelID string, body func()) {
	t := kit.GetTheme()
	panelListViewport(ui.ScrollView().Key(panelID), t.Space(3)).Style(s.Gap(t.Space(3))).Children(body)
}

// agentPanel 右 Dock 的 Agent 面板：Session 层级树。
func (d *Desktop) agentPanel(tab *sessionTab) {
	d.panelBody(tab, panelAgent, d.t("panel.agent.empty"), func() {
		panelListViewport(ui.ScrollView().Key(panelAgent), kit.GetTheme().PanelListInset()).Style(s.Gap(0)).Children(func() { d.agentsTreeView(tab) })
	})
}

// contextPanel 显示用量摘要或一份可独立滚动的原始数据。
func (d *Desktop) contextPanel(tab *sessionTab) {
	d.panelBody(tab, panelContext, d.t("panel.context.empty"), func() {
		t := kit.GetTheme()
		selected := ui.NewSignal(tab.contextJSONTab)
		kit.Segmented(selected, []string{d.t("context"), d.t("raw.data"), d.t("settings.executors")}).Style(s.Margin(t.Space(1), t.Space(3))).Style(s.Shrink(0))
		ui.Watch(selected.Get, func(value, _ int) {
			if tab.contextJSONTab == value {
				return
			}
			tab.contextJSONTab = value
			tab.contextUsageChanged.Notify()
			if value == 2 && tab.sessionDetails == nil {
				d.loadContext(tab, true)
			}
		})
		ui.DynamicOn(selected.Get, func(index int) {
			if index == 0 {
				d.panelScroll(panelContext, func() { d.contextView(tab) })
				return
			}
			ui.DynamicOn(func() any {
				tab.contextUsageChanged.Get()
				if index == 1 {
					return tab.contextUsage
				}
				return tab.sessionDetails
			}, func(_ any) {
				if tab.contextJSONTab == 1 && tab.contextUsage == nil || tab.contextJSONTab == 2 && tab.sessionDetails == nil {
					kit.EmptyState(d.t("context.has.not.been.loaded"), "")
					return
				}
				ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
					if tab.contextJSONTab == 1 {
						d.jsonView("raw-context", d.t("raw.context.data"), tab.contextUsage, kit.JSONOpt{HeightMode: kit.JSONFill})
					} else {
						d.jsonView("executors-details", d.t("executors.skills.and.tools"), tab.sessionDetails, kit.JSONOpt{HeightMode: kit.JSONFill})
					}
				})
			})
		})
	})
}

// turnsPanel 右 Dock 的 Turn 面板：游标分页的 Turn 历史。
func (d *Desktop) turnsPanel(tab *sessionTab) {
	d.panelBody(tab, panelTurns, d.t("panel.turns.empty"), func() { d.turnsView(tab) })
}

// rpcPanel 右 Dock 的 RPC 面板：全局日志，不依赖当前对话。
func (d *Desktop) rpcPanel() {
	d.panelBody(nil, panelRPC, "", func() { d.rpcLogView() })
}

// debugPanel 在单个阅读器中显示 Item、配对结果或 Turn。
func (d *Desktop) debugPanel(session *sessionTab) {
	type inspection struct {
		item    string
		turn    defs.TurnID
		index   int
		record  *defs.Item
		result  *defs.Item
		updated int64
	}
	ui.DynamicOn(func() inspection {
		session.itemsChanged.Get()
		session.activeTurnChanged.Get()
		key := inspection{item: session.inspectedItem, turn: session.inspectedTurn, index: session.inspectedJSONTab}
		if key.item != "" {
			for _, v := range session.items {
				if string(v.Item.ID) == key.item {
					key.record = v.Item
					if v.Item.ToolCall != nil {
						for _, r := range session.items {
							if r.Item.ToolResult != nil && r.Item.ToolResult.CallID == v.Item.ToolCall.CallID {
								key.result = r.Item
								break
							}
						}
					}
					break
				}
			}
		}
		if key.turn != "" {
			key.updated = session.turns[key.turn].UpdatedAt
		}
		return key
	}, func(_ inspection) {
		d.panelBody(session, panelDebug, d.t("panel.debug.empty"), func() {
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
					kit.EmptyState(d.t("item.is.outside.loaded.history"), "")
				} else {
					kit.EmptyState(d.t("choose.an.item.or.turn.to.inspect"), d.t("panel.debug.none.detail"))
				}
				return
			}
			t := kit.GetTheme()
			ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
				selected := min(session.inspectedJSONTab, len(tabs)-1)
				if session.inspectedJSONTab < 0 {
					selected = len(tabs) - 1
				}
				if len(tabs) > 1 {
					labels := make([]string, 0, len(tabs))
					for _, tab := range tabs {
						labels = append(labels, tab.label)
					}
					choice := ui.NewSignal(selected)
					kit.Segmented(choice, labels).Style(s.Margin(t.Space(1), t.Space(3)), s.Shrink(0)).OnChange(func() { session.inspectedJSONTab = choice.Peek(); session.itemsChanged.Notify() })
				}
				tab := tabs[selected]
				label := tab.label
				if len(tabs) > 1 {
					label = ""
				}
				d.jsonView(tab.key, label, tab.data, kit.JSONOpt{HeightMode: kit.JSONFill})
			})
		})
	})
}

// agentsTreeView 从完整对话订阅构建父子层级，不为 Session 另开分页。
func (d *Desktop) agentsTreeView(tab *sessionTab) {
	// 1. 按树的顺序收集会话；连续的后台会话共用一个折叠段。
	t := kit.GetTheme()
	type groupKey struct {
		first      defs.SessionID
		background bool
	}
	type group struct {
		key  groupKey
		rows []runtime.SessionRuntimeInfo
	}
	groups := ui.NewMemoFunc(func() []group {
		tab.workspace.sessionInfosChanged.Get()
		infos := orderedSessionInfos(tab.workspace.sessionInfos)
		var groups []group
		for len(infos) > 0 {
			first := infos[0].Session
			end := 1
			for end < len(infos) && infos[end].Session.Background == first.Background {
				end++
			}
			groups = append(groups, group{groupKey{first.ID, first.Background}, infos[:end]})
			infos = infos[end:]
		}
		return groups
	}, nil)
	showActionColumn := ui.NewMemo(func() bool {
		tab.workspace.sessionInfosChanged.Get()
		return slices.ContainsFunc(tab.workspace.sessionInfos, func(info runtime.SessionRuntimeInfo) bool {
			return info.Session.External != nil && info.Session.DetachedConversationID == ""
		})
	})
	expanded := ui.NewSignal(tab.backgroundExpanded)
	// 2. 按 Session ID 挂载行，分别更新行内状态与用量。
	ui.Show(func() bool { return len(groups.Get()) == 0 }, func() { kit.EmptyState(d.t("panel.agent.none"), "") })
	ui.ForStore(groups, func(group group) groupKey { return group.key }, func(group *ui.Store[group]) {
		rows := func() {
			ui.ForStore(func() []runtime.SessionRuntimeInfo { return group.Get().rows }, func(info runtime.SessionRuntimeInfo) defs.SessionID {
				return info.Session.ID
			}, func(info *ui.Store[runtime.SessionRuntimeInfo]) {
				d.agentTreeRow(tab, info.Get, showActionColumn.Get)
			})
		}
		if group.Peek().key.background {
			kit.DisclosureBody(expanded, func() { ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Children(rows) })
		} else {
			rows()
		}
	})

	// 3. 在会话列表末尾显示后台会话的共用开关。
	backgroundCount := ui.NewMemo(func() int {
		tab.workspace.sessionInfosChanged.Get()
		count := 0
		for _, info := range tab.workspace.sessionInfos {
			if info.Session.Background {
				count++
			}
		}
		return count
	})
	ui.Show(func() bool { return backgroundCount.Get() > 0 }, func() {
		label := func() string { return fmt.Sprintf(d.t("background.agents"), backgroundCount.Get()) }
		button := ui.ButtonBase().Key("background-agents").Style(s.Width(s.Fill), s.Height(t.Metrics.ControlHeight), s.Padding(0, t.Space(3)), s.Justify(s.Start), s.Align(s.Center)).Label(label).Expanded(expanded)
		kit.StylePanelListRow(button, expanded.Get)
		button.Children(func() { t.TextRole(ui.Text(label), kit.TextCaption).Style(s.TextColor(t.Colors.TextSecondary)) })
		button.OnClick(func() {
			tab.backgroundExpanded = !tab.backgroundExpanded
			expanded.Set(tab.backgroundExpanded)
		})
	})
}

// agentTreeRow 绘制单条 Agent 会话及其状态、用量和操作。
func (d *Desktop) agentTreeRow(tab *sessionTab, getInfo func() runtime.SessionRuntimeInfo, showActionColumn func() bool) {
	// 1. 行的图标、动作和缩进随会话记录变化。
	type rowLayout struct {
		id                     defs.SessionID
		parent                 defs.SessionID
		conversation, detached defs.ConversationID
		name, title, model     string
		background, external   bool
		depth                  int
		icon                   *ui.SVG
	}
	ui.DynamicOn(func() rowLayout {
		info := getInfo()
		record := info.Session
		d.connectionChanged.Get()
		tab.workspace.sessionInfosChanged.Get()
		depth := 0
		seen := map[defs.SessionID]bool{}
		for parent := record.ParentSessionID; parent != "" && !seen[parent]; {
			seen[parent] = true
			depth++
			idx := slices.IndexFunc(tab.workspace.sessionInfos, func(candidate runtime.SessionRuntimeInfo) bool { return candidate.Session.ID == parent })
			if idx < 0 {
				break
			}
			parent = tab.workspace.sessionInfos[idx].Session.ParentSessionID
		}
		title := record.TaskName
		if title == "" {
			title = string(record.ID)
			if record.ID == tab.workspace.record.RootSessionID {
				title = d.t("root.session")
			}
		}
		icon := kit.IconBot
		if record.External != nil {
			icon = d.sessionBrandIcon(record.AgentName)
		}
		if record.DetachedConversationID != "" {
			icon = kit.IconGitFork
			title += " ↗"
		}
		model := cmp.Or(info.ActiveTurnModel.Ref.ModelID, record.Model.Ref.ModelID)
		if model == "" && record.TaskName == "" {
			model = record.AgentName
		}
		return rowLayout{record.ID, record.ParentSessionID, record.ConversationID, record.DetachedConversationID, record.AgentName, title, model, record.Background, record.External != nil, depth, icon}
	}, func(layout rowLayout) {
		// 2. 分别绑定用量、运行图标与行操作。
		t := kit.GetTheme()
		record := getInfo().Session
		title, model, icon, depth := layout.title, layout.model, layout.icon, layout.depth
		detached := layout.detached != ""
		var titleText, modelText ui.Element
		usage := func() string {
			tokens := getInfo().Usage
			return fmt.Sprintf("↑%s ↓%s", tokenNumber(tokens.Input), tokenNumber(tokens.Output))
		}
		reload, detach := d.externalSessionActions(tab, record)
		var menu []kit.MenuItem
		if reload != nil {
			menu = append(menu, *reload)
		}
		if detach != nil {
			menu = append(menu, *detach)
		}
		selected := record.ID == tab.sessionID
		var row ui.Element
		// 组件形态选择：触控使用 Agent 列表行，桌面保留悬停提示。
		if d.isTouchPlatform() {
			opt := kit.ListRowOpt{Title: title, Description: model, Depth: depth, Selected: selected, LiveMeta: usage}
			opt.Leading = func() {
				ui.DynamicOn(func() bool { return getInfo().State == session.SessionStateRunning }, func(running bool) {
					if running {
						kit.Spinner(t.Metrics.IconRow).Label(d.t("running"))
					} else {
						icons := t.RowIcons()
						ui.Icon(icon).Style(s.Width(icons.Leading), s.Height(icons.Leading), s.NoShrink(true), s.TextColor(icons.Foreground))
					}
				})
			}
			if len(menu) > 0 {
				opt.Buttons = []kit.IconAction{{Icon: kit.IconEllipsis, Label: d.t("session.actions"), Menu: menu}}
			}
			row = kit.PanelListRow(opt).Key(record.ID).Label("Session " + string(record.ID))
		} else {
			actionLayout := t.RowActionLayout(t.Metrics.ControlHeight, 0, t.Metrics.PanelListRadius)
			actionColumn := func() bool { return len(menu) > 0 || showActionColumn() }
			actionPadding := s.Dynamic(func() s.Attr {
				width := float32(0)
				if actionColumn() {
					width = t.IconButtonStyle(kit.IconButtonRow).Target + t.Space(1)
				}
				return s.Padding(0, width, 0, kit.IconSizeLarge+t.Space(2))
			})
			row = ui.ButtonBase().Key(record.ID).Style(s.Width(s.Fill), s.Height(t.Metrics.ControlHeight+t.Space(5)), s.Padding(0, t.RowInset(), 0, t.RowInset()+float32(depth)*t.Space(4)), s.When(actionColumn, s.PaddingEnd(actionLayout.EndInset)), s.Justify(s.Start), s.Align(s.Stretch)).Label("Session " + string(record.ID))
			kit.StylePanelListRow(row, selected)
			hovered := ui.NewSignal(false)
			row.OnHover(hovered.Set)
			showActions := func() bool { return selected || hovered.Get() || row.FocusWithin() }
			row.Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(0)).Children(func() {
					ui.Row().Style(s.Height(t.Metrics.ControlHeight), s.Gap(t.Space(1)), s.Align(s.Center)).Children(func() {
						ui.Icon(icon).Style(s.Width(kit.IconSizeLarge), s.Height(kit.IconSizeLarge), s.Margin(0, t.Space(1), 0, 0), s.NoShrink(true), s.TextColor(t.Colors.TextSecondary))
						titleColor := t.Colors.Text
						if record.Background && !selected {
							titleColor = t.Colors.TextSecondary
						}
						titleText = t.TextRole(ui.Text(title).Style(s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.Shrink(1), s.MinWidth(0)), kit.TextUI).Style(s.TextColor(titleColor))
						ui.Row().Style(s.Width(kit.IconSizeLarge), s.Height(kit.IconSizeLarge), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							type rowStatus struct {
								state    session.SessionState
								lastTurn defs.TurnStatus
							}
							ui.DynamicOn(func() rowStatus {
								info := getInfo()
								switch info.State {
								case session.SessionStateRunning, session.SessionStateStopping:
									return rowStatus{state: info.State}
								default:
									return rowStatus{info.State, info.LastTurnStatus}
								}
							}, func(status rowStatus) {
								switch {
								case status.state == session.SessionStateRunning:
									kit.Spinner(kit.IconSizeLarge).Label(d.t("running"))
								case status.state == session.SessionStateStopping:
									ui.Icon(kit.IconCirclePause).Style(s.Width(kit.IconSizeLarge), s.Height(kit.IconSizeLarge), s.TextColor(t.Colors.Warning)).Label(d.getSessionStateLabel(status.state))
								case status.lastTurn == defs.TurnStatusFailed:
									ui.Icon(kit.IconCircleX).Style(s.Width(kit.IconSizeLarge), s.Height(kit.IconSizeLarge), s.TextColor(t.Colors.Danger)).Label(d.t("error.operation.failed"))
								case status.lastTurn == defs.TurnStatusInterrupted:
									ui.Icon(kit.IconCirclePause).Style(s.Width(kit.IconSizeLarge), s.Height(kit.IconSizeLarge), s.TextColor(t.Colors.Warning)).Label(d.t("turn.interrupted"))
								case status.lastTurn == defs.TurnStatusCompleted:
									ui.Icon(kit.IconCircleCheck).Style(s.Width(kit.IconSizeLarge), s.Height(kit.IconSizeLarge), s.TextColor(t.Colors.TextSecondary)).Label(d.t("completed"))
								case status.state == session.SessionStateStopped:
									ui.Icon(kit.IconCircleStop).Style(s.Width(kit.IconSizeLarge), s.Height(kit.IconSizeLarge), s.TextColor(t.Colors.TextSecondary)).Label(d.getSessionStateLabel(status.state))
								}
							})
						})
						if len(menu) == 0 {
							ui.Show(showActionColumn, func() { ui.Box().Style(s.Width(t.IconButtonStyle(kit.IconButtonRow).Target), s.NoShrink(true)) })
						} else {
							label := d.t("session.actions")
							action := kit.IconButtonWith(kit.IconEllipsis, label, kit.IconButtonOpt{Size: kit.IconButtonRow, Tooltip: label})
							actionLayout.StyleButton(action)
							action.Style(ui.LiveOpacity(func() float32 {
								if showActions() {
									return 1
								}
								return 0
							})).PassThrough(func() bool { return !showActions() })
							d.handleMenuClosed(tab, kit.MenuButton(action, menu))
						}
					})
					ui.Row().Style(actionPadding, s.Gap(t.Space(2)), s.Align(s.Start)).Children(func() {
						if model != "" {
							modelText = t.TextRole(ui.Text(model).Style(s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0)), kit.TextCaption).Style(s.TextColor(t.Colors.TextSecondary))
						} else {
							ui.Spacer()
						}
						t.TextRole(ui.Text(usage).Style(s.SingleLine(true), s.NoShrink(true)), kit.TextCodeLabel).Style(s.TextColor(t.Colors.TextSecondary))
					})
				})
			})
			// 3. 在面板左侧补充被省略的文字和状态说明。
			kit.TooltipWith(row, kit.TooltipOpt{Placement: ui.Placement{Side: ui.SideLeft, Align: s.Start}, DynamicText: func() string {
				var lines []string
				for _, field := range []struct {
					text  string
					label ui.Element
				}{{title, titleText}, {model, modelText}} {
					if field.label.Truncated().Get() {
						lines = append(lines, field.text)
					}
				}
				if record.AgentName != "" && record.AgentName != title && record.AgentName != model {
					lines = append(lines, fmt.Sprintf(d.t("agent.panel.name"), record.AgentName))
				}
				if state := getInfo().State; state != "" {
					lines = append(lines, fmt.Sprintf(d.t("agent.panel.state"), d.getSessionStateLabel(state)))
				}
				if detached {
					lines = append(lines, d.t("session.detached"))
				}
				return strings.Join(lines, "\n")
			}})
		}
		// 4. 显示会话菜单或打开选中的会话。
		if len(menu) > 0 {
			d.handleMenuClosed(tab, kit.ContextMenu(row, menu))
		}
		row.OnClick(func() {
			if detached {
				d.openConversation(record.DetachedConversationID, "")
			} else {
				d.openSession(d.workspace, d.workspace.selectedPane, record.ID)
			}
		})
	})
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
	params := runtimeprotocol.SessionParams{ConversationID: record.ConversationID, SessionID: record.ID}
	reload = &kit.MenuItem{Title: d.t("reload.agent"), Icon: kit.IconRefresh, OnSelect: func() { d.reloadExternalSession(params) }}
	if record.ParentSessionID != "" {
		detach = &kit.MenuItem{Title: d.t("detach.session"), Icon: kit.IconGitFork, OnSelect: func() {
			client := d.client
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

// getSessionStateLabel 返回 Session 状态的本地化短词。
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
func (d *Desktop) sessionLink(tab *sessionTab, sessionID defs.SessionID) ui.Element {
	// 1. 已订阅 Session 直接切换；其他 Session 先查询所属对话。
	if sessionID == "" {
		return ui.Element{}
	}
	name := d.getSessionName(tab.workspace, sessionID)
	role := kit.TextUI
	if name == string(sessionID) {
		role = kit.TextCode
	}
	link := kit.LinkWithRole(name, role).Label("Session " + string(sessionID))
	link.OnClick(func() {
		pane, _ := tab.workspace.getSessionPane(tab.sessionID)
		d.openSession(tab.workspace, pane, sessionID)
	})
	return link
}

// getSessionName 返回 Session 的显示名：主 Session 是「主 Session」，子 Agent 优先用任务名，否则是 Session ID。
func (d *Desktop) getSessionName(workspace *desktopConversation, sessionID defs.SessionID) string {
	name := string(sessionID)
	if sessionID == workspace.record.RootSessionID {
		name = d.t("root.session")
	}
	for _, info := range workspace.sessionInfos {
		if info.Session.ID == sessionID && info.Session.TaskName != "" {
			name = info.Session.TaskName
		}
	}
	return name
}

// openSession 切换到已订阅的 Session；未订阅时先查询所属对话再打开。
func (d *Desktop) openSession(workspace *desktopConversation, pane *desktopPane, sessionID defs.SessionID) {
	// 1. 新点击取代来自同一分屏的等待请求。
	pane.sessionOpenSeq++
	sequence := pane.sessionOpenSeq
	for _, info := range workspace.sessionInfos {
		if info.Session.ID == sessionID {
			d.openConversationFromPane(pane, info.Session.ConversationID, sessionID)
			return
		}
	}
	// 2. 查询陌生 Session，只有原工作台和分屏里的最后一次点击能切换。
	client := workspace.server.client
	d.tasks.Go(func() {
		session, err := client.GetSessionByID(d.ctx, sessionID)
		d.window.Update(func() {
			if d.closed || d.workspace != workspace || pane.sessionOpenSeq != sequence {
				return
			}
			for group := range workspace.layout.leaves {
				if group != pane {
					continue
				}
				if err != nil {
					d.showFailure(err)
					return
				}
				d.openConversationFromPane(pane, session.ConversationID, sessionID)
				return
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
		tab.sessionDetailsLoading, tab.sessionDetailsError = true, nil
	} else {
		tab.contextLoading, tab.contextUsageError = true, nil
	}
	tab.contextUsageChanged.Notify()
	tab.readErrorsChanged.Notify()
	if details {
		win := d.window
		d.tasks.Go(func() {
			details, err := client.GetSessionDetails(ctx, target.ConversationID, target.SessionID)
			win.Update(func() {
				if !d.closed && ctx.Err() == nil && tab.getReadingTarget() == target {
					defer tab.contextUsageChanged.Notify()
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
			defer tab.contextUsageChanged.Notify()
			tab.contextLoading, tab.contextUsageError = false, err
			defer tab.readErrorsChanged.Notify()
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
	tab.sessionDetailsLoading, tab.sessionDetailsError = false, err
	defer tab.readErrorsChanged.Notify()
	if err == nil {
		tab.sessionDetails = &details
	}
}

// contextView 展示下一次请求的预计用量、阈值与最近模型上报用量；事实用两列，估算加「≈」，未知写「未知」。
// 每个块（下一次请求、最近一次请求、会话配置、原始数据）是 0 间距的列，事实行 28 高紧挨着，块与块之间由 panelScroll 隔开。
func (d *Desktop) contextView(tab *sessionTab) {
	// 1. 挂载用量区和配置区。
	getUsage := func() *runtime.SessionContextUsage { tab.contextUsageChanged.Get(); return tab.contextUsage }
	d.contextUsageView(tab, getUsage)

	// 2. 已读取用量时挂载会话配置，详情内容随查询结果更新。
	ui.Show(func() bool { return getUsage() != nil }, func() {
		open := ui.NewSignal(tab.sessionDetailsOpen)
		kit.Disclosure(d.t("session.configuration"), open, func() {
			ui.DynamicOn(func() *conversation.SessionDetails { tab.contextUsageChanged.Get(); return tab.sessionDetails }, func(details *conversation.SessionDetails) {
				if details == nil {
					return
				}
				ui.Column().Style(s.Gap(0)).Children(func() {
					d.contextFact(d.t("agent"), details.Session.AgentName, "")
					if details.Model != nil {
						d.contextFact(d.t("model"), details.Model.Ref.String(), "")
					}
					if details.CompactModel != nil {
						d.contextFact(d.t("summary.model"), details.CompactModel.Ref.String(), "")
					}
				})
			})
		})
		ui.Watch(open.Get, func(value, _ bool) {
			if value == tab.sessionDetailsOpen {
				return
			}
			tab.sessionDetailsOpen = value
			if value {
				d.loadContext(tab, true)
			}
		})
	})
}

// contextUsageView 显示下一次请求估算和最近一次模型请求的用量。
func (d *Desktop) contextUsageView(tab *sessionTab, getUsage func() *runtime.SessionContextUsage) {
	// 1. 小节标题保持挂载，只替换下一次请求的用量数据。
	t := kit.GetTheme()
	ui.Column().Style(s.Gap(0), s.NoShrink(true)).Children(func() {
		d.contextSection(tab, d.t("next.request"), true)
		ui.DynamicOn(getUsage, func(usage *runtime.SessionContextUsage) {
			if usage == nil {
				t.TextRole(ui.Text(d.t("context.has.not.been.loaded")), kit.TextUI).Style(s.TextColor(t.Colors.TextSecondary))
				return
			}
			next := usage.NextRequest
			estimated := "≈"
			if next.Source == runtime.ContextUsageSourceActual {
				estimated = ""
			}
			if next.Source == runtime.ContextUsageSourceUnknown {
				d.contextFact(d.t("estimated.tokens"), d.t("unknown"), "")
			} else {
				if next.Window > 0 {
					ratio := min(float32(next.Tokens)/float32(next.Window), 1)
					ui.Row().Style(s.Height(t.Metrics.ControlHeight), s.Gap(t.Space(2)), s.Align(s.Center)).Children(func() {
						kit.ProgressBar(ratio).Style(s.Grow(1))
						t.TextRole(ui.Textf("%.1f%%", float64(next.Tokens)*100/float64(next.Window)), kit.TextToken).Style(s.TextColor(t.Colors.TextSecondary))
					})
				}
				d.contextFact(d.t("estimated.tokens"), estimated+tokenNumber(next.Tokens), fmt.Sprint(next.Tokens))
				d.contextTokenFact(d.t("context.window"), "", next.Window)
			}
			d.contextFact(d.t("source"), d.t("context.source."+string(next.Source)), "")
			d.contextTokenFact(d.t("compaction.threshold"), "", usage.ThresholdTokens)
			d.contextTokenFact(d.t("system.prompt.tokens"), "≈", usage.SystemTokens)
			d.contextTokenFact(d.t("tool.definition.tokens"), "≈", usage.ToolTokens)
		})
	})

	// 2. 显示最近一次模型请求实际报告的用量。
	ui.DynamicOn(func() *runtime.LastRequestUsage {
		if usage := getUsage(); usage != nil {
			return usage.LastRequest
		}
		return nil
	}, func(last *runtime.LastRequestUsage) {
		if last == nil {
			return
		}
		ui.Column().Style(s.Gap(0), s.NoShrink(true)).Children(func() {
			d.contextSection(tab, d.t("last.request"), false)
			d.contextFact(d.t("model"), last.Model.String(), "")
			d.contextTokenFact(d.t("input"), "", last.Usage.Input)
			d.contextTokenFact(d.t("cache.read"), "", last.Usage.CacheRead)
			d.contextTokenFact(d.t("output"), "", last.Usage.Output)
		})
	})

}

// contextSection 绘制面板内的小节标题；withRefresh 时右侧是刷新上下文的图标按钮。
func (d *Desktop) contextSection(tab *sessionTab, title string, withRefresh bool) {
	t := kit.GetTheme()
	ui.Row().Key(title).Style(s.Height(t.Metrics.ControlHeight), s.NoShrink(true), s.Align(s.Center)).Children(func() {
		t.TextRole(ui.Text(title).Style(s.SingleLine(true), s.Grow(1)), kit.TextUI)
		if !withRefresh {
			return
		}
		refresh := kit.IconButtonWith(kit.IconRefresh, d.t("refresh.context"), kit.IconButtonOpt{Size: kit.IconButtonRow, Tooltip: d.t("refresh.context")}).Disabled(func() bool {
			tab.contextUsageChanged.Get()
			return tab.contextLoading || tab.sessionDetailsLoading
		})
		refresh.OnClick(func() {
			d.loadContext(tab, false)
			if tab.sessionDetailsOpen {
				d.loadContext(tab, true)
			}
		})
	})
}

// contextFact 绘制两列事实：标签次要色靠左，值靠右用等宽数字；tooltip 非空时悬停显示完整值。
func (d *Desktop) contextFact(label, value, tooltip string) {
	t := kit.GetTheme()
	row := ui.Row().Key(label).Style(s.Height(t.Metrics.ControlHeight), s.NoShrink(true), s.Padding(0, 0, 0, t.Space(6)), s.Gap(t.Space(2)), s.Align(s.Center))
	row.Children(func() {
		ui.Row().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(t.Space(2)), s.Align(s.Baseline)).Children(func() {
			t.TextRole(ui.Text(label).Style(s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(0)), kit.TextUI).Style(s.TextColor(t.Colors.TextSecondary))
			t.TextRole(ui.Text(value).Style(s.SingleLine(true), s.NoShrink(true)).Selectable(), kit.TextToken)
		})
	})
	if tooltip != "" {
		kit.Tooltip(row, tooltip)
	}
}

// contextTokenFact 绘制 token 数事实；prefix 是估算标记，数值不大于 0 时写「未知」。
func (d *Desktop) contextTokenFact(label, prefix string, value int) {
	if value <= 0 {
		d.contextFact(label, d.t("unknown"), "")
		return
	}
	d.contextFact(label, prefix+tokenNumber(value), fmt.Sprint(value))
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
	tab.turnsLoading, tab.turnListError = true, nil
	tab.readErrorsChanged.Notify()
	tab.itemsChanged.Notify()
	d.tasks.Go(func() {
		page, err := client.ListTurns(ctx, &runtimeclient.ListTurnsRequest{ConversationID: target.ConversationID, SessionID: target.SessionID, Cursor: cursor, Limit: 30, Order: storage.Order{Direction: storage.DirectionDesc}})
		d.window.Update(func() {
			defer tab.itemsChanged.Notify()
			if d.closed || ctx.Err() != nil || tab.getReadingTarget() != target {
				return
			}
			tab.turnsLoading, tab.turnListError = false, err
			tab.turnListRetryReset = reset
			defer tab.readErrorsChanged.Notify()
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
func (d *Desktop) turnsRefreshView(tab *sessionTab) {
	label := d.t("refresh.turns")
	refresh := kit.IconButtonWith(kit.IconRefresh, label, kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: label}).Disabled(func() bool { tab.itemsChanged.Get(); return tab.turnsLoading || d.workspace.record.ID == "" })
	refresh.OnClick(func() {
		d.loadTurns(tab, true)
	})
}

// turnsView 虚拟绘制 Turn，用服务端游标在列表尾部加载下一页。
func (d *Desktop) turnsView(tab *sessionTab) {
	// 1. 加载或空状态与稳定的列表分开显示。
	type historySection struct {
		request uint64
		section string
	}
	ui.DynamicOn(func() historySection {
		tab.itemsChanged.Get()
		section := historySection{request: tab.readingRequest}
		switch {
		case len(tab.turnIDs) > 0 || tab.turnCursor.ID != "":
			section.section = "history"
		case tab.turnsLoading:
			section.section = "loading"
		case tab.turnListError == nil:
			section.section = "empty"
		}
		return section
	}, func(section historySection) {
		switch section.section {
		case "loading":
			ui.Column().Style(s.Padding(kit.GetTheme().Space(3))).Children(func() { kit.SkeletonBlock() })
			return
		case "empty":
			kit.EmptyState(d.t("panel.turns.none"), "")
			return
		case "":
			return
		}
		// 2. 历史全部加载后显示序号，尾部按游标续读。
		list := ui.List(func() []defs.TurnID { tab.itemsChanged.Get(); return tab.turnIDs }, func(id defs.TurnID) defs.TurnID { return id }, func(id defs.TurnID, row ui.ListRow) {
			d.turnRow(tab, id, func() int {
				if tab.turnCursor.ID == "" {
					return len(tab.turnIDs) - row.Index()
				}
				return 0
			})
		}).NearEnd(2).EndReached(func(int) {
			if tab.readingRequest == section.request && tab.turnCursor.ID != "" && !tab.turnsLoading && tab.turnListError == nil {
				d.loadTurns(tab, false)
			}
		})
		tab.turnList = list
		panelListViewport(list.Element.Key("turn-history").Style(s.Gap(0)), kit.GetTheme().PanelListInset())
		ui.Show(func() bool { tab.itemsChanged.Get(); return tab.turnsLoading && tab.turnIDs != nil }, func() { kit.LoadingState(d.t("loading"), kit.LoadingStateOpt{Inline: true}) })
	})
}

// turnRow 绘制一个 Turn：28 高的行显示「#序号 首条输入摘要」、非成功状态图标和右侧相对时间；点击跳到该 Turn 的消息，行尾的调试按钮打开 Turn 原文。
func (d *Desktop) turnRow(tab *sessionTab, id defs.TurnID, getNumber func() int) {
	// 1. 标题是序号加输入摘要；摘要读不到（历史未加载）时用输入输出用量代替。
	t := kit.GetTheme()
	title := ui.NewMemo(func() string {
		tab.itemsChanged.Get()
		turn := tab.turns[id]
		tokens := tokenNumber(turn.Usage.Input) + " / " + tokenNumber(turn.Usage.Output)
		title := cmp.Or(getTurnInputSummary(turn, tab.items, 60), tokens)
		if number := getNumber(); number > 0 {
			title = fmt.Sprintf("#%d %s", number, title)
		}
		return title
	})
	row := kit.PanelListRow(kit.ListRowOpt{
		LiveTitle: title.Get,
		Leading: func() {
			ui.DynamicOn(func() kit.ActivityStatus {
				tab.itemsChanged.Get()
				tab.activeTurnChanged.Get()
				return getTurnActivityStatus(tab.turns[id].Status)
			}, kit.StatusIcon)
		},
		Trailing: func() {
			ui.DynamicOn(func() int64 { tab.itemsChanged.Get(); return tab.turns[id].UpdatedAt }, func(updatedAt int64) {
				if updatedAt == 0 {
					return
				}
				when := ui.Text(formatRelativeTime(updatedAt, ui.Current().Now(), d.t)).Style(s.SingleLine(true), s.NoShrink(true))
				t.TextRole(when, kit.TextCaption).Style(s.TextColor(t.Colors.TextTertiary))
				kit.Tooltip(when, time.UnixMilli(updatedAt).Local().Format("2006-01-02 15:04:05"))
			})
		},
		Buttons: []kit.IconAction{{Icon: kit.IconBug, Label: d.t("inspect.turn"), OnClick: func() {
			tab.inspectedTurn = id
			tab.inspectedJSONTab = -1
			tab.itemsChanged.Notify()
			d.openPanel(panelDebug)
		}}},
	}).Style(s.Width(s.Fill))
	// 2. 悬停提示用量；失败的 Turn 带上错误原文。
	hint := func() string {
		tab.itemsChanged.Get()
		tab.activeTurnChanged.Get()
		turn := tab.turns[id]
		hint := d.t("input") + " " + tokenNumber(turn.Usage.Input) + "  " + d.t("output") + " " + tokenNumber(turn.Usage.Output)
		if turn.Error != "" {
			hint += "\n" + turn.Error
		}
		return hint
	}
	kit.TooltipWith(row, kit.TooltipOpt{DynamicText: hint, Placement: ui.Placement{Side: ui.SideLeft, Align: s.Start}})
	row.OnClick(func() {
		tab.turnJumpRequested = id
		tab.itemsChanged.Notify()
	})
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
