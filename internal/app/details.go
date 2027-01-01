package app

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/agent/agent_context"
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
	if right != previousRight || changedTarget && (right == panelContext || right == panelFiles) {
		d.loadPanel(right, tab)
	}
}

// loadPanel 读取面板显示所需的数据；Agent 与调试面板直接使用已订阅的数据。
func (d *Desktop) loadPanel(panelID string, tab *sessionTab) {
	switch panelID {
	case panelContext:
		details := tab.contextPage == contextSessionPage
		if details && tab.sessionDetails == nil || !details && tab.contextUsage == nil {
			d.loadContext(tab, details)
		}
	case panelFiles:
		d.refreshFiles(tab)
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
			case panelContext, panelDebug:
				if panelID == panelContext {
					showError(server, func() (error, bool) {
						tab.readErrorsChanged.Get()
						if tab.contextPage == contextSessionPage {
							return nil, false
						}
						return tab.contextUsageError, tab.contextUsage != nil
					}, func() { d.loadContext(tab, false) })
				}
				showError(server, func() (error, bool) {
					tab.readErrorsChanged.Get()
					if panelID != panelContext || tab.contextPage != contextSessionPage {
						return nil, false
					}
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
				if panelID == panelDebug {
					return false
				}
				if tab.contextPage == contextSessionPage {
					return tab.sessionDetailsLoading && tab.sessionDetails == nil
				}
				return tab.contextLoading && tab.contextUsage == nil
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

// agentPanel 绘制 Agent 搜索框与可滚动的会话树。
func (d *Desktop) agentPanel(tab *sessionTab) {
	d.panelBody(tab, panelAgent, d.t("panel.agent.empty"), func() {
		// 1. 搜索框在滚动区外随搜索开关挂载并聚焦。
		t := kit.GetTheme()
		workspace := tab.workspace
		ui.Show(workspace.agentSearchOpen.Get, func() {
			closeSearch := func() { workspace.agentSearch.Set(""); workspace.agentSearchOpen.Set(false) }
			ui.Row().Style(s.Width(s.Fill), s.Padding(t.Space(2))).Children(func() {
				kit.SearchField(&workspace.agentSearch, kit.SearchFieldOpt{Placeholder: d.t("panel.agent.search"), FocusOnOpen: true, OnClear: closeSearch}).OnTextKey(func(key ui.TextKey) bool {
					if key.Key != ui.KeyEscape {
						return false
					}
					closeSearch()
					return true
				})
			})
		})
		panelListViewport(ui.ScrollView().Key(panelAgent), t.PanelListInset()).Style(s.Gap(0)).Children(func() { d.agentsTreeView(tab) })
	})
}

// agentPanelActions 绘制位于面板标题右侧的搜索与显示设置。
func (d *Desktop) agentPanelActions() {
	// 1. 搜索词留在所属对话；显示选择保存为本机偏好。
	search := d.t("panel.agent.search")
	kit.IconButtonWith(kit.IconSearch, search, kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: search, ActiveFunc: func() bool {
		return d.getDockSession().workspace.agentSearchOpen.Get()
	}}).OnClick(func() {
		workspace := d.getDockSession().workspace
		workspace.agentSearch.Set("")
		workspace.agentSearchOpen.Set(!workspace.agentSearchOpen.Peek())
	})
	label := d.t("sidebar.display")
	display := kit.IconButtonWith(kit.IconListTree, label, kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: label})
	items := []kit.MenuItem{{Section: d.t("panel.agent.sort")}}
	for _, option := range []struct {
		created bool
		label   string
	}{{false, d.t("panel.agent.activity")}, {true, d.t("panel.agent.created")}} {
		items = append(items, kit.MenuItem{Title: option.label, State: func() kit.MenuItemState {
			d.agentDisplayChanged.Get()
			return kit.MenuItemState{Checked: d.preferences.AgentCreatedOrder == option.created}
		}, OnSelect: func() {
			d.preferences.AgentCreatedOrder = option.created
			d.savePreferencesWithToast()
			d.agentDisplayChanged.Notify()
		}})
	}
	items = append(items, kit.MenuItem{Separator: true}, kit.MenuItem{Title: d.t("panel.agent.showBackground"), State: func() kit.MenuItemState {
		d.agentDisplayChanged.Get()
		return kit.MenuItemState{Checked: d.preferences.ShowBackgroundAgents}
	}, OnSelect: func() {
		d.preferences.ShowBackgroundAgents = !d.preferences.ShowBackgroundAgents
		d.savePreferencesWithToast()
		d.agentDisplayChanged.Notify()
	}})
	kit.MenuButton(display, items)
}

// contextPanel 显示用量摘要或一份可独立滚动的原始数据。
func (d *Desktop) contextPanel(tab *sessionTab) {
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Gap(0)).Children(func() {
		if tab.workspace.record.ID != "" {
			t := kit.GetTheme()
			ui.Row().Style(s.Padding(t.Space(1), t.Space(3)), s.Align(s.Center)).Children(func() {
				kit.ToolButton(kit.IconActivity, d.t("trajectory.title"), false).OnClick(func() { d.showTrajectory(tab) })
				ui.Spacer()
				label := d.t("refresh.context")
				kit.IconButtonWith(kit.IconRefresh, label, kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: label}).OnClick(func() { d.loadContext(tab, tab.contextPage == contextSessionPage) })
			})
			selected := ui.NewSignal(int(tab.contextPage))
			kit.Segmented(selected, []string{d.t("context.usage"), d.t("session.configuration"), d.t("raw.data")}).Style(s.Margin(t.Space(1), t.Space(3)), s.NoShrink(true)).OnChange(func() {
				tab.contextPage = contextPage(selected.Peek())
				tab.readErrorsChanged.Notify()
				tab.contextUsageChanged.Notify()
				d.loadPanel(panelContext, tab)
			})
		}
		d.panelBody(tab, panelContext, d.t("panel.context.empty"), func() {
			ui.DynamicOn(func() contextPage { tab.contextUsageChanged.Get(); return tab.contextPage }, func(page contextPage) {
				switch page {
				case contextSessionPage:
					d.panelScroll(panelContext, func() {
						ui.DynamicOn(func() *conversation.SessionDetails { tab.contextUsageChanged.Get(); return tab.sessionDetails }, func(details *conversation.SessionDetails) {
							if details == nil {
								kit.EmptyState(d.t("context.has.not.been.loaded"), "")
								return
							}
							d.contextFact(d.t("agent"), details.Session.AgentName, "")
							if details.Model != nil {
								d.contextFact(d.t("model"), details.Model.Ref.String(), "")
							}
							if details.CompactModel != nil {
								d.contextFact(d.t("summary.model"), details.CompactModel.Ref.String(), "")
							}
							var executors, tools []string
							for _, e := range details.Executors {
								executors = append(executors, e.ID)
							}
							for _, tool := range details.Tools {
								tools = append(tools, tool.Name)
							}
							kit.Facts(kit.Fact{Label: d.t("settings.executors"), Value: strings.Join(executors, ", ")}, kit.Fact{Label: d.t("context.skills"), Value: fmt.Sprintf("%d  %s", len(details.Skills), strings.Join(details.Skills, ", "))}, kit.Fact{Label: d.t("context.tools"), Value: fmt.Sprintf("%d  %s", len(tools), strings.Join(tools, ", "))})
							kit.Disclosure(d.t("raw.data"), ui.NewSignal(false), func() { d.jsonView("session-config", "", details, kit.JSONOpt{}) })
						})
					})
				case contextRawPage:
					ui.DynamicOn(func() *runtime.SessionContextUsage { tab.contextUsageChanged.Get(); return tab.contextUsage }, func(usage *runtime.SessionContextUsage) {
						if usage == nil {
							kit.EmptyState(d.t("context.has.not.been.loaded"), "")
							return
						}
						d.jsonView("raw-context", d.t("raw.context.data"), usage, kit.JSONOpt{HeightMode: kit.JSONFill})
					})
				default:
					kit.ContextUsageBody(func() { d.contextView(tab) })
				}
			})
		})
	})
}

// rpcPanel 右 Dock 的 RPC 面板：全局日志，不依赖当前对话。
func (d *Desktop) rpcPanel() {
	d.panelBody(nil, panelRPC, "", func() { d.rpcLogView() })
}

// debugPanel 在单个阅读器中显示 Item 或配对结果。
func (d *Desktop) debugPanel(session *sessionTab) {
	type inspection struct {
		item   string
		index  int
		record *defs.Item
		result *defs.Item
	}
	ui.DynamicOn(func() inspection {
		session.itemsChanged.Get()
		session.inspectionChanged.Get()
		key := inspection{item: session.inspectedItem, index: session.inspectedJSONTab}
		if session.trajectoryMode.Get() && session.trajectory != nil {
			tr := session.trajectory
			tr.changed.Get()
			if r := tr.byItem[defs.ItemID(key.item)]; r != nil {
				key.record, key.result = r.item, r.result
			}
		} else {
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
		}
		return key
	}, func(inspected inspection) {
		d.panelBody(session, panelDebug, d.t("panel.debug.empty"), func() {
			type debugJSON struct {
				key, label string
				data       any
			}
			var tabs []debugJSON
			if item := inspected.record; item != nil {
				tabs = append(tabs, debugJSON{"item-" + string(item.ID), "Item", item})
			}
			if item := inspected.result; item != nil {
				tabs = append(tabs, debugJSON{"result-" + string(item.ID), d.t("associated.result"), item})
			}
			if inspected.item != "" && (inspected.record != nil || session.itemCursor != 0) {
				kit.TrajectoryDetailAction(d.t("trajectory.in.trajectory"), func() {
					session.trajectoryReading.detailsOpen.Set(false)
					session.itemLocation.Set(sessionItemLocation{item: defs.ItemID(inspected.item)})
					d.showTrajectory(session)
				})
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
				selected := min(inspected.index, len(tabs)-1)
				if len(tabs) > 1 {
					labels := make([]string, 0, len(tabs))
					for _, tab := range tabs {
						labels = append(labels, tab.label)
					}
					choice := ui.NewSignal(selected)
					kit.Segmented(choice, labels).Style(s.Margin(t.Space(1), t.Space(3)), s.Shrink(0)).OnChange(func() { session.inspectedJSONTab = choice.Peek(); session.inspectionChanged.Notify() })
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

// agentsTreeView 绘制分组及按会话编号挂载的 Agent 行。
func (d *Desktop) agentsTreeView(tab *sessionTab) {
	// 1. 采集列表布局；运行次序与对话一起保留。
	workspace := tab.workspace
	t := kit.GetTheme()
	c := ui.Current()
	now := listMinuteClock()
	const recentPage = 10
	limit := ui.NewSignal(recentPage)
	query := ui.NewMemo(func() string { return strings.TrimSpace(workspace.agentSearch.Get()) })
	rows := ui.NewMemoFunc(func() []agentPanelRow {
		workspace.sessionInfosChanged.Get()
		d.agentDisplayChanged.Get()
		rows, starts := orderedSessionInfos(workspace.sessionInfos, workspace.record.RootSessionID, d.preferences.AgentCreatedOrder, d.preferences.ShowBackgroundAgents, query.Get(), limit.Get(), workspace.agentRunStarts, c.Now().UnixMilli(), d.t("root.session"))
		workspace.agentRunStarts = starts
		return rows
	}, nil)
	showActionColumn := ui.NewMemo(func() bool {
		workspace.sessionInfosChanged.Get()
		return slices.ContainsFunc(workspace.sessionInfos, func(info runtime.SessionRuntimeInfo) bool {
			return info.Session.External != nil && info.Session.DetachedConversationID == ""
		})
	})
	// 2. 标题、会话行和「显示更多」都使用独立的列表键。
	ui.Show(func() bool { return len(rows.Get()) == 0 && query.Get() == "" }, func() {
		kit.EmptyState(d.t("panel.agent.none"), "")
	})
	ui.Show(func() bool { return len(rows.Get()) == 0 && query.Get() != "" }, func() {
		kit.EmptyState(d.t("panel.agent.noMatch"), "")
	})
	ui.ForStore(rows, func(row agentPanelRow) string {
		if row.section != "" {
			return row.section
		}
		return string(row.info.Session.ID)
	}, func(row *ui.Store[agentPanelRow]) {
		switch row.Peek().section {
		case "running", "recent":
			sidebarSectionTitle(func() string {
				section := d.t("panel.agent.recent")
				if row.Get().section == "running" {
					section = d.t("panel.agent.running")
				}
				return fmt.Sprintf("%s  %d", section, row.Get().count)
			}, t.RowInset())
		case "more":
			sidebarShowMore(func() string { return fmt.Sprintf(d.t("panel.agent.more"), row.Get().count) }, false, func() { limit.Set(limit.Peek() + recentPage) })
		default:
			d.agentTreeRow(tab, row.Get, showActionColumn.Get, query.Get, now)
		}
	})
}

// agentTreeRow 绘制单条会话的状态、用量和操作。
func (d *Desktop) agentTreeRow(tab *sessionTab, getRow func() agentPanelRow, showActionColumn func() bool, query func() string, now func() time.Time) {
	// 1. 会话操作和图标只在行结构发生变化时重新挂载。
	type rowLayout struct {
		id                   defs.SessionID
		detached             defs.ConversationID
		background, external bool
		depth                int
		icon                 *ui.SVG
	}
	ui.DynamicOn(func() rowLayout {
		row := getRow()
		record := row.info.Session
		d.connectionChanged.Get()
		icon := kit.IconBot
		if record.External != nil {
			icon = d.sessionBrandIcon(record.AgentName)
		}
		if record.DetachedConversationID != "" {
			icon = kit.IconGitFork
		}
		return rowLayout{record.ID, record.DetachedConversationID, record.Background, record.External != nil, row.depth, icon}
	}, func(layout rowLayout) {
		// 2. 把名字、模型、相对时间和用量绑定到该会话。
		getInfo := func() runtime.SessionRuntimeInfo { return getRow().info }
		record := getInfo().Session
		title := ui.NewMemo(func() string {
			name := agentPanelSessionName(getInfo().Session, tab.workspace.record.RootSessionID, d.t("root.session"))
			if layout.detached != "" {
				name += " ↗"
			}
			return name
		})
		model := ui.NewMemo(func() string {
			info := getInfo()
			return cmp.Or(info.ActiveTurnModel.Ref.ModelID, info.Session.Model.Ref.ModelID, info.Session.AgentName)
		})
		details := ui.NewMemo(func() string {
			info := getInfo().Session
			needle := strings.ToLower(query())
			var parts []string
			for _, name := range []string{info.AgentName, info.Model.Ref.ModelID} {
				if needle != "" && name != title.Get() && name != model.Get() && strings.Contains(strings.ToLower(name), needle) {
					parts = append(parts, name)
				}
			}
			keys := make([]string, 0, len(info.Labels))
			for key := range info.Labels {
				keys = append(keys, key)
			}
			slices.Sort(keys)
			for _, key := range keys {
				if value := info.Labels[key]; value != "" {
					key += "=" + value
				}
				parts = append(parts, key)
			}
			return strings.Join(parts, " ")
		})
		usage := ui.NewMemo(func() string {
			tokens := getInfo().Usage
			if tokens.Input == 0 && tokens.Output == 0 {
				return ""
			}
			return fmt.Sprintf("↑%s ↓%s", tokenNumber(tokens.Input), tokenNumber(tokens.Output))
		})
		activity := ui.NewMemo(func() string {
			info := getInfo()
			if info.Session.UpdatedAt == 0 || info.State == session.SessionStateRunning || info.State == session.SessionStateStopping {
				return ""
			}
			return formatRelativeTime(info.Session.UpdatedAt, now(), d.t)
		})
		t := kit.GetTheme()
		type rowStatus struct {
			state    session.SessionState
			lastTurn defs.TurnStatus
		}
		status := ui.NewMemo(func() rowStatus {
			info := getInfo()
			if info.State == session.SessionStateRunning || info.State == session.SessionStateStopping {
				return rowStatus{state: info.State}
			}
			return rowStatus{info.State, info.LastTurnStatus}
		})
		statusIcon := func() {
			ui.DynamicOn(status.Get, func(status rowStatus) {
				var icon *ui.SVG
				ink, label := t.Colors.TextSecondary, ""
				switch {
				case status.state == session.SessionStateRunning:
					kit.Spinner(kit.IconSizeLarge).Label(d.t("running"))
					return
				case status.state == session.SessionStateStopping:
					icon, ink, label = kit.IconCirclePause, t.Colors.Warning, d.getSessionStateLabel(status.state)
				case status.lastTurn == defs.TurnStatusFailed:
					icon, ink, label = kit.IconCircleX, t.Colors.Danger, d.t("error.operation.failed")
				case status.lastTurn == defs.TurnStatusInterrupted:
					icon, ink, label = kit.IconCirclePause, t.Colors.Warning, d.t("turn.interrupted")
				case status.lastTurn == defs.TurnStatusCompleted:
					icon, label = kit.IconCircleCheck, d.t("completed")
				case status.state == session.SessionStateStopped:
					icon, label = kit.IconCircleStop, d.getSessionStateLabel(status.state)
				}
				if icon != nil {
					ui.Icon(icon).Style(s.Width(kit.IconSizeLarge), s.Height(kit.IconSizeLarge), s.TextColor(ink)).Label(label)
				}
			})
		}
		// 3. 挂载操作菜单和省略内容提示，再绑定打开动作。
		reload, detach := d.externalSessionActions(tab, record)
		var menu []kit.MenuItem
		if reload != nil {
			menu = append(menu, *reload)
		}
		if detach != nil {
			menu = append(menu, *detach)
		}
		opt := kit.ListRowOpt{Icon: layout.icon, LiveTitle: title.Get, Depth: layout.depth, Selected: layout.id == tab.sessionID, LiveMeta: usage.Get}
		opt.Detail = &kit.ListRowDetailOpt{Muted: layout.background, Query: query, LiveDescription: model.Get, SecondaryText: details.Get, TitleEnd: activity.Get, Status: statusIcon, ReserveAction: showActionColumn, Tooltip: func(titleLabel, modelLabel, detailsLabel ui.Element) string {
			var lines []string
			for _, field := range []struct {
				value   string
				element ui.Element
			}{{title.Get(), titleLabel}, {model.Get(), modelLabel}, {details.Get(), detailsLabel}} {
				if field.element.Truncated().Get() {
					lines = append(lines, field.value)
				}
			}
			if record.AgentName != "" && record.AgentName != title.Get() && record.AgentName != model.Get() {
				lines = append(lines, fmt.Sprintf(d.t("agent.panel.name"), record.AgentName))
			}
			if state := getInfo().State; state != "" {
				lines = append(lines, fmt.Sprintf(d.t("agent.panel.state"), d.getSessionStateLabel(state)))
			}
			if layout.detached != "" {
				lines = append(lines, d.t("session.detached"))
			}
			return strings.Join(lines, "\n")
		}}
		if len(menu) > 0 {
			open := ui.NewSignal(false)
			opt.Buttons = []kit.IconAction{{Icon: kit.IconEllipsis, Label: d.t("session.actions"), Menu: menu, MenuOpen: open}}
			d.handleMenuClosed(tab, open)
		}
		row := kit.PanelListRow(opt).Key(layout.id).Label("Session " + string(layout.id))
		if len(menu) > 0 {
			d.handleMenuClosed(tab, kit.ContextMenu(row, menu))
		}
		row.OnClick(func() {
			if layout.detached != "" {
				d.openConversation(layout.detached, "")
				return
			}
			d.openSession(tab.workspace, d.workspace.selectedPane, layout.id)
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

// agentPanelRow 是一个可见会话行、段标题或显示更多入口。
type agentPanelRow struct {
	info    runtime.SessionRuntimeInfo
	depth   int
	section string
	count   int
}

// agentPanelSessionName 返回 Agent 行实际显示的名字。
func agentPanelSessionName(record defs.Session, rootID defs.SessionID, rootName string) string {
	if record.ID == rootID {
		return rootName
	}
	return cmp.Or(record.TaskName, record.AgentName, string(record.ID))
}

// orderedSessionInfos 按父子关系排列整组 Agent，并保留搜索命中的上级。
func orderedSessionInfos(infos []runtime.SessionRuntimeInfo, rootID defs.SessionID, created, showBackground bool, query string, recentLimit int, previousStarts map[defs.SessionID]int64, observedAt int64, rootName string) ([]agentPanelRow, map[defs.SessionID]int64) {
	// 1. 按创建顺序挂接父子关系，并记录缺少轮次的运行首次可见时间。
	type branch struct {
		info                      runtime.SessionRuntimeInfo
		children                  []*branch
		updatedAt, startedAt      int64
		turnID                    defs.TurnID
		running, matched, visible bool
	}
	starts := make(map[defs.SessionID]int64)
	nodes := make(map[defs.SessionID]*branch, len(infos))
	ordered := make([]*branch, 0, len(infos))
	for _, info := range infos {
		record := info.Session
		if info.State == session.SessionStateRunning || info.State == session.SessionStateStopping {
			starts[record.ID] = cmp.Or(previousStarts[record.ID], observedAt)
		}
		node := &branch{info: info, visible: record.ID == rootID || showBackground || !record.Background}
		nodes[record.ID] = node
		ordered = append(ordered, node)
	}
	slices.SortFunc(ordered, func(a, b *branch) int { return cmp.Compare(a.info.Session.ID, b.info.Session.ID) })
	root := nodes[rootID]
	var groups []*branch
	for _, node := range ordered {
		if node == root {
			continue
		}
		if parent := nodes[node.info.Session.ParentSessionID]; parent != nil && parent != root {
			parent.children = append(parent.children, node)
		} else {
			groups = append(groups, node)
		}
	}

	// 2. 自底向上汇总子树活动及搜索命中，再排列同级子树。
	needle := strings.ToLower(strings.TrimSpace(query))
	matches := func(info runtime.SessionRuntimeInfo) bool {
		if needle == "" {
			return true
		}
		record := info.Session
		for _, value := range []string{agentPanelSessionName(record, rootID, rootName), record.TaskName, record.AgentName, record.Model.Ref.ModelID, info.ActiveTurnModel.Ref.ModelID} {
			if strings.Contains(strings.ToLower(value), needle) {
				return true
			}
		}
		for key, value := range record.Labels {
			if value != "" {
				key += "=" + value
			}
			if strings.Contains(strings.ToLower(key), needle) {
				return true
			}
		}
		return false
	}
	compare := func(a, b *branch) int {
		if !a.running && !b.running {
			return cmp.Compare(b.updatedAt, a.updatedAt)
		}
		if order := cmp.Compare(b.startedAt, a.startedAt); order != 0 {
			return order
		}
		return cmp.Compare(b.turnID, a.turnID)
	}
	var collect func(*branch)
	collect = func(node *branch) {
		info := node.info
		if node.visible {
			node.matched = matches(info)
			node.updatedAt = info.Session.UpdatedAt
			node.startedAt, node.running = starts[info.Session.ID]
			if node.running && len(info.ActiveTurnID) >= 13 {
				if millis, err := strconv.ParseInt(strings.ReplaceAll(string(info.ActiveTurnID[:13]), "-", ""), 16, 64); err == nil {
					node.startedAt, node.turnID = millis, info.ActiveTurnID
				}
			}
		}
		for _, child := range node.children {
			collect(child)
			node.matched = node.matched || child.matched
			node.updatedAt = max(node.updatedAt, child.updatedAt)
			if child.running && (!node.running || child.startedAt > node.startedAt || child.startedAt == node.startedAt && child.turnID > node.turnID) {
				node.running, node.startedAt, node.turnID = true, child.startedAt, child.turnID
			}
		}
		if !created {
			slices.SortStableFunc(node.children, compare)
		}
	}
	for _, group := range groups {
		collect(group)
	}
	if !created {
		slices.SortStableFunc(groups, compare)
	}

	// 3. 主 Agent 单独置顶；默认视图按组截取最近段，搜索不截取。
	var rows []agentPanelRow
	var appendBranch func(*branch, int)
	appendBranch = func(node *branch, depth int) {
		if !node.matched {
			return
		}
		if node.visible {
			rows = append(rows, agentPanelRow{info: node.info, depth: depth})
		}
		for _, child := range node.children {
			appendBranch(child, depth+1)
		}
	}
	if root != nil && matches(root.info) {
		rows = append(rows, agentPanelRow{info: root.info})
	}
	var running, recent []*branch
	for _, group := range groups {
		if !group.matched {
			continue
		}
		if created {
			appendBranch(group, 0)
			continue
		}
		if group.running {
			running = append(running, group)
		} else {
			recent = append(recent, group)
		}
	}
	if len(running) > 0 {
		rows = append(rows, agentPanelRow{section: "running", count: len(running)})
		for _, group := range running {
			appendBranch(group, 0)
		}
	}
	if len(recent) > 0 {
		rows = append(rows, agentPanelRow{section: "recent", count: len(recent)})
		if needle != "" {
			recentLimit = len(recent)
		}
		for _, group := range recent[:min(recentLimit, len(recent))] {
			appendBranch(group, 0)
		}
		if len(recent) > recentLimit {
			rows = append(rows, agentPanelRow{section: "more", count: len(recent) - recentLimit})
		}
	}
	return rows, starts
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
		tab.processDetailsOpen.Set(false)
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

// getContextGroups 汇总各类总量，按用量从高到低保留最多五条记录。
func getContextGroups(usage *runtime.SessionContextUsage) [6]contextGroup {
	groups := [6]contextGroup{{tokens: usage.SystemTokens}, {tokens: usage.ToolTokens}}
	total := usage.SystemTokens + usage.ToolTokens
	for _, item := range usage.Items {
		at := 5
		switch item.Category {
		case agent_context.ContextCategoryToolCall, agent_context.ContextCategoryToolResult:
			at = 2
		case agent_context.ContextCategoryUserInput, agent_context.ContextCategoryAgentMessage, agent_context.ContextCategoryAssistantText:
			at = 3
		case agent_context.ContextCategoryReasoning:
			at = 4
		}
		g := &groups[at]
		g.tokens += item.Tokens
		total += item.Tokens
		if item.ItemID != "" {
			i := slices.IndexFunc(g.items, func(v agent_context.ItemTokens) bool { return item.Tokens > v.Tokens })
			if i < 0 {
				i = len(g.items)
			}
			if i < 5 {
				g.items = slices.Insert(g.items, i, item)
				g.items = g.items[:min(5, len(g.items))]
			}
		}
	}
	groups[5].tokens += max(0, usage.NextRequest.Tokens-total)
	return groups
}

// contextView 显示下一次请求的分类估算和最近一次模型上报的用量。
func (d *Desktop) contextView(tab *sessionTab) {
	ui.DynamicOn(func() *runtime.SessionContextUsage { tab.contextUsageChanged.Get(); return tab.contextUsage }, func(usage *runtime.SessionContextUsage) {
		if usage == nil {
			kit.EmptyState(d.t("context.has.not.been.loaded"), "")
			return
		}
		next := usage.NextRequest
		window := cmp.Or(usage.Window, next.Window)
		measured := next.Source != runtime.ContextUsageSourceUnknown
		percent, used := "—", d.t("unknown")
		if measured {
			used = "≈" + tokenNumber(next.Tokens)
			if window > 0 {
				percent = fmt.Sprintf("%.0f%%", float64(next.Tokens)*100/float64(window))
			}
		}
		width := d.t("unknown")
		if window > 0 {
			width = tokenNumber(window)
		}
		groups := getContextGroups(usage)
		var parts [6]int
		for i, g := range groups {
			parts[i] = g.tokens
		}
		kit.ContextUsageMeter(percent, used+" / "+width, parts, window, usage.ThresholdTokens, fmt.Sprintf(d.t("context.auto.compact"), tokenNumber(usage.ThresholdTokens)))
		keys := [6]string{"context.system", "context.definitions", "context.tool.io", "context.messages", "context.reasoning", "context.other"}
		// 请求某条尚未显示的记录时，在当前阅读模式中定位。
		for i, g := range groups {
			label := d.t(keys[i])
			value := "≈" + tokenNumber(g.tokens)
			ui.Column().Style(s.Gap(0), s.NoShrink(true)).Children(func() {
				expanded := ui.NewSignal(tab.contextExpanded[i])
				kit.ContextUsageGroup(i, label, value, expanded, len(g.items) > 0, func() { tab.contextExpanded[i] = expanded.Peek() })
				ui.Show(func() bool { return expanded.Get() }, func() {
					for _, record := range g.items {
						title := d.t("context.earlier.record")
						for j, v := range tab.items {
							if v.Item.ID == record.ItemID {
								item := v.Item
								if result := item.ToolResult; result != nil {
									for k := j - 1; k >= 0; k-- {
										if call := tab.items[k].Item.ToolCall; call != nil && call.CallID == result.CallID {
											item = tab.items[k].Item
											break
										}
									}
								}
								name, summary, _ := d.getTrajectoryText(tab, &trajectoryRow{item: item, kind: getTrajectoryKind(item)})
								title = cmp.Or(trajectoryExcerpt(strings.TrimSpace(name+" "+summary), 70), string(getTrajectoryKind(item)))
								break
							}
						}
						kit.ContextUsageItem(title, "≈"+tokenNumber(record.Tokens), true, func() { d.locateSessionItem(tab, record.ItemID) })
					}
				})
			})
		}
		if last := usage.LastRequest; last != nil {
			kit.ContextUsageSection(d.t("last.request"))
			kit.ContextUsageItem(d.t("model"), last.Model.String(), false, nil)
			kit.ContextUsageItem(d.t("input"), tokenNumber(last.Usage.Input), false, nil)
			cache := tokenNumber(last.Usage.CacheRead)
			if last.Usage.Input > 0 {
				cache += fmt.Sprintf("  %.0f%%", 100*float64(last.Usage.CacheRead)/float64(last.Usage.Input))
			}
			kit.ContextUsageItem(d.t("cache.read"), cache, false, nil)
			kit.ContextUsageItem(d.t("output"), tokenNumber(last.Usage.Output), false, nil)
		}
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

// loadTurns 按游标读取新到旧的 Turn 页。
func (d *Desktop) loadTurns(tab *sessionTab) {
	client := tab.workspace.server.client
	if client == nil || !tab.readingReady || tab.turnsLoading {
		return
	}
	target, ctx := tab.getReadingTarget(), cmp.Or(tab.readingCtx, d.ctx)
	cursor := tab.turnCursor
	tab.turnsLoading, tab.turnListError = true, nil
	tab.readErrorsChanged.Notify()
	tab.itemsChanged.Notify()
	d.tasks.Go(func() {
		page, err := client.ListTurns(ctx, &runtimeclient.ListTurnsRequest{ConversationID: target.ConversationID, SessionID: target.SessionID, Cursor: cursor, Limit: 30, Order: storage.Order{Direction: storage.DirectionDesc}})
		d.window.Update(func() {
			defer tab.itemsChanged.Notify()
			defer tab.trajectoryTurnsChanged.Notify()
			if d.closed || ctx.Err() != nil || tab.getReadingTarget() != target {
				return
			}
			tab.turnsLoading, tab.turnListError = false, err
			defer tab.readErrorsChanged.Notify()
			if err != nil {
				return
			}
			// 已加载的空页也保留为空切片；nil 才表示尚未查询。
			if tab.turnIDs == nil {
				tab.turnIDs = make([]defs.TurnID, 0, len(page.Turns))
			}
			numbered := make(map[defs.TurnID]bool, len(tab.turnIDs)+len(page.Turns))
			for _, id := range tab.turnIDs {
				numbered[id] = true
			}
			for _, turn := range page.Turns {
				if !numbered[turn.ID] {
					numbered[turn.ID] = true
					tab.turnIDs = append(tab.turnIDs, turn.ID)
				}
				tab.turns[turn.ID] = turn
			}
			tab.turnCursor = page.NextCursor
		})
	})
}
