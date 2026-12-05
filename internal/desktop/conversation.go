package desktop

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"github.com/egoist/mygo/ui"
)

// sidebarView 绘制设置导航、目录、时间和归档视图。
func (d *Desktop) sidebarView(c *ui.Context) {
	// 1. 设置保留原导航；归档独立于普通侧栏。
	if d.page != "" {
		d.settingsNavView(c)
		return
	}
	ui.Column(c).Fill().Gap(0).Children(func() {
		kit.PanelTopBar(c, func() ui.Element { return d.sidebarHeaderView(c) })
		if d.archived {
			d.sidebarArchiveView(c)
			return
		}
		if d.preferences.SidebarView == "time" {
			d.sidebarTimeView(c)
		} else {
			d.sidebarProjectsView(c)
		}
	})
}

// sidebarArchiveView 绘制当前服务器独立的归档列表。
func (d *Desktop) sidebarArchiveView(c *ui.Context) {
	// 1. 展示读错和首次加载，保留已有记录。
	t := kit.GetTheme(c)
	if d.conversationError != nil {
		d.errorMessageView(c, d.conversationError)
		if kit.Button(c, d.t("retry.list")).Clicked() {
			d.archivedRequested = false
			d.loadArchivedConversations(true)
		}
	}
	if len(d.conversations) == 0 {
		if d.archivedRead != nil || d.connectionState != runtimeclient.ConnectionConnected {
			kit.LoadingState(c, d.t("loading"), kit.LoadingStateOpt{})
		} else if d.conversationError == nil {
			kit.EmptyState(c, d.t("no.archived.conversations"), d.t("no.archived.conversations.hint"))
		}
		return
	}
	now := c.Now().In(time.Local)
	rows := buildSidebarRows(d.conversations, now)
	d.conversationList.Key = func(i int) any { return rows[i].Key }
	list := ui.List(c.Key("archived-conversations"), &d.conversationList, len(rows), func(i int) {
		row := rows[i]
		if row.Group != "" {
			sidebarRowColumns(c, ui.Row(c).Height(t.Metrics.ControlHeight).Padding(0, t.Space(3)), nil, func() {
				t.TextRole(ui.Text(c, d.t(row.Group)), kit.TextCaption).SingleLine().TextColor(t.Colors.Muted)
			})
			return
		}
		d.conversationRowView(c, d.serverConnection, row.Entry, now, false, "")
	})
	panelListViewport(list, 0)
	if d.archivedRead == nil && d.conversationError == nil && d.conversationCursor != (dao.RecordCursor[defs.ConversationID]{}) {
		_, last := d.conversationList.Visible()
		if last >= len(rows)-3 {
			d.loadArchivedConversations(false)
		}
	}
}

// sidebarHeaderView 绘制归档开关、搜索、显示菜单和新对话。
func (d *Desktop) sidebarHeaderView(c *ui.Context) ui.Element {
	// 1. 标题从侧栏左内边距起排，操作按钮共用右对齐线。
	t := kit.GetTheme(c)
	title, toggleLabel := d.t("conversations"), d.t("archive.show")
	if d.archived {
		title, toggleLabel = d.t("archived"), d.t("archive.hide")
	}
	header := ui.Row(c).FillWidth().Grow(1).Padding(0, t.Space(3)).Gap(t.Space(1)).AlignItems(ui.Center)
	titleWidth, _ := c.MeasureText(0, ui.Span{Text: title, Font: t.Typography.Font, Size: t.Typography.BodySize})
	compact := header.Bounds().W < titleWidth+2*t.Space(3)+4*(t.Metrics.TabActionSize+t.Space(1))
	return header.Children(kit.IconButtonGroup(c, kit.IconButtonTabAction, func() {
		t.TextRole(ui.Text(c, title).SingleLine().Grow(1).Shrink(1).MinWidth(0), kit.TextUI).TextColor(t.Colors.Text)
		// 2. 保持归档独立，切换后安排对应分页。
		if !compact {
			toggle := kit.IconButtonWith(c.Key("archive-toggle"), kit.IconArchive, toggleLabel, kit.IconButtonOpt{Active: d.archived, Tooltip: toggleLabel})
			if toggle.Clicked() {
				d.toggleSidebarArchive()
			}
		}
		if kit.IconButtonTip(c.Key("sidebar-search"), kit.IconSearch, d.t("search.conversations")).Clicked() {
			d.openSidebarSearch()
		}
		displayLabel := d.t("sidebar.display")
		icon := kit.IconListTree
		archiveAction := ""
		if compact {
			icon = kit.IconEllipsis
			archiveAction = toggleLabel
		}
		d.sidebarDisplayMenu(c, kit.IconButtonWith(c.Key("display"), icon, displayLabel, kit.IconButtonOpt{Active: d.sidebarMenuOpen, Tooltip: displayLabel}), archiveAction)
		if kit.IconButtonTip(c.Key("new"), kit.IconPlus, d.t("new.conversation")).Clicked() {
			d.startNewConversation()
		}
	}))
}

// toggleSidebarArchive 在归档与普通对话列表之间切换。
func (d *Desktop) toggleSidebarArchive() {
	d.archived = !d.archived
	if d.archived {
		d.loadArchivedConversations(true)
	} else {
		d.scheduleSidebarPages(false, nil, nil)
	}
}

// conversationRowView 绘制侧栏对话的状态、标题、说明和操作菜单。
func (d *Desktop) conversationRowView(c *ui.Context, server *serverConnection, entry dao.ConversationListEntry, now time.Time, isProjectRow bool, searchProject string) {
	tab := d.getSelectedSessionTab()
	// 1. 设置网格行高和交互颜色。
	t := kit.GetTheme(c)
	conv := entry.Conversation
	rowKey := draftKey{server.profileID, conv.ID}
	selectedTarget := d.getSelectedReadingTarget()
	opening := d.opening
	selected := server == cmp.Or(selectedTarget.server, d.serverConnection) && conv.ID == selectedTarget.ConversationID && d.page == ""
	openingRow := selected && opening != nil
	title := conversationTitle(conv)
	metadata := searchProject
	switch {
	case isProjectRow:
		if conv.UpdatedAt != 0 {
			metadata = formatRelativeTime(conv.UpdatedAt, now, d.t)
		}
	case searchProject != "":
		selected = d.sidebarSearchHighlight == rowKey
	default:
		metadata = getConversationSubtitle(conv, now, d.t)
		if !d.archived && len(d.getServerProfiles()) > 1 {
			metadata = d.getServerProfileName(server) + "  " + metadata
		}
	}
	search := searchProject != ""
	row := sidebarListRow(c.Key(rowKey), selected, search, false).Label(title).Description(metadata)
	hovered := row.Hovered()
	titleColor := t.Colors.Muted
	if selected {
		titleColor = t.Colors.Text
	}

	// 2. 标题左侧固定留位，依次显示运行、未读、World 或外部 Agent。
	items := d.conversationMenuItems(tab, server, conv, false)
	showActions := selected || hovered || row.FocusWithin()
	closed := false
	var titleText ui.Element
	sidebarRowColumns(c, row, func() {
		switch {
		case openingRow && opening.openError != nil:
			kit.StatusIcon(c, kit.ActivityFailed)
		case openingRow:
			kit.Spinner(c, kit.IconSizeLarge).Label(d.t("conversation.opening"))
		case slices.Contains(server.runningConversations, conv.ID):
			kit.Spinner(c, kit.IconSizeLarge).Label(d.t("running"))
		case server.unreadConversations[conv.ID]:
			sidebarStatusDot(c, t.Colors.Accent, d.t("unread"))
		case conv.Source == defs.ConversationSourceWorld:
			ui.Icon(c, iconMail).Size(kit.IconSizeDefault, kit.IconSizeDefault).TextColor(t.Colors.Muted).Label(d.t("sidebar.source.world"))
		case entry.RootSession.External != nil:
			name := entry.RootSession.AgentName
			d.loadAgents(server)
			if server.agents == nil && (server.agentsRead != nil || server.agentsError != nil) {
				return
			}
			icon := kit.IconBot
			for _, agent := range server.agents {
				if agent.Name == name {
					icon = agentBrandIcon(agent.Icon)
					break
				}
			}
			ui.Icon(c, icon).Size(kit.IconSizeDefault, kit.IconSizeDefault).TextColor(t.Colors.Muted).Label(name)
		}
	}, func() {
		titleText = t.TextRole(ui.Text(c, title).SingleLine().Grow(1).Shrink(1).MinWidth(0), kit.TextUI).TextColor(titleColor)

		// 3. 项目的相对时间和操作共用右对齐列，切换时标题宽度不变。
		if isProjectRow {
			trailing := ui.Row(c).MinWidth(t.Metrics.ControlHeight).MaxWidthPercent(50).Height(t.Metrics.ControlHeight).Shrink(0).Justify(ui.End).AlignItems(ui.Center)
			trailing.Children(func() {
				if metadata != "" {
					stamp := t.TextRole(ui.Text(c, metadata).SingleLine().Shrink(1).MinWidth(0), kit.TextCaption).TextColor(t.Colors.Muted)
					if showActions {
						stamp.Opacity(0).PassThrough()
					}
				}
				action := kit.IconButtonTip(c, kit.IconEllipsis, d.t("conversation.actions")).Absolute().Right(0).Top(t.Space(1))
				if !showActions {
					action.Opacity(0).PassThrough()
				}
				closed = kit.MenuButton(c, action, items)
			})
			return
		}
		if metadata != "" {
			t.TextRole(ui.Text(c, metadata).SingleLine().Shrink(1).MinWidth(0).MaxWidthPercent(50), kit.TextCaption).TextColor(t.Colors.Muted)
		}
		actions := ui.Row(c).Shrink(0).AlignItems(ui.Center).Children(func() {
			action := kit.IconButtonTip(c, kit.IconEllipsis, d.t("conversation.actions"))
			closed = kit.MenuButton(c, action, items)
		})
		if !showActions {
			actions.Opacity(0).PassThrough()
			if metadata != "" {
				actions.Absolute().Right(t.Space(3))
			}
		}
	})
	closed = kit.ContextMenu(c, row, items) || closed
	d.handleMenuClosed(tab, closed)

	// 4. 提示完整目录和被截断的标题，打开被选中的对话。
	full, _ := c.MeasureText(0, ui.Span{Text: title, Font: t.Typography.Font, Size: t.Typography.BodySize, Weight: 400})
	_, directory := getWorkLocation(conv)
	width := titleText.Bounds().W
	if tip := getConversationTooltip(title, directory, width > 0 && full > width); tip != "" {
		kit.Tooltip(c, row, tip)
	}
	if searchProject != "" && selected {
		row.ScrollIntoView()
	}
	if row.Clicked() {
		if searchProject != "" {
			d.sidebarSearchOpen = false
			c.AnimationFrame()
		}
		d.openSidebarConversation(server, conv)
		d.closeSidebarDrawer()
	}
}

// openSidebarConversation 切到所选对话的服务器并打开已知的阅读目标。
func (d *Desktop) openSidebarConversation(server *serverConnection, conv defs.Conversation) {
	// 1. 未保存设置先确认，确认后仍使用原目标。
	if !d.isPooledServer(server) {
		d.showFailure(runtimeclient.ErrConnectionLost)
		return
	}
	if d.isProviderDirty() || d.isExecutorDirty() || d.isAgentDirty() || d.isWorldDirty() {
		d.confirm = confirmation{Kind: "navigate-conversation", Server: server, Conversation: conv}
		d.confirmOpen = true
		return
	}
	d.navigate("")
	if d.opening == nil && d.workspace.server == server && d.workspace.record.ID == conv.ID {
		d.openSessionTab(d.workspace, d.workspace.selectedPane, d.workspace.record.RootSessionID)
		return
	}
	d.beginConversationReading(server, conv.ID, conv.RootSessionID, conv)
}

// handleMenuClosed 菜单关闭的那一帧把键盘焦点还给输入框；选项打开了弹窗或表单浮层时让它们保留焦点。
func (d *Desktop) handleMenuClosed(tab *sessionTab, closed bool) {
	if closed && tab.composer != nil && !d.confirmOpen && !d.locationOpen && !d.workLocationPopoverOpen {
		tab.composer.composerFocusRequested = true
	}
}

// conversationMenuItems 返回对话操作菜单：重命名、分叉、导出（仅当前对话）、归档或恢复、删除。
func (d *Desktop) conversationMenuItems(tab *sessionTab, server *serverConnection, conv defs.Conversation, withExport bool) []kit.MenuItem {
	// 1. 重命名与删除只打开确认框，真正写入仍在确认之后。
	// 手测（Linux X11）：点对话行的「⋯」和在对话行上右键，菜单应出现在指针或按钮旁、不越出窗口；
	// 菜单外观跟主题（不是 GTK 原生菜单）；按上下方向键移动高亮，Enter 执行，Esc 关闭后焦点回到输入框。
	archiveLabel := d.t("archive")
	if conv.ArchivedAt != 0 {
		archiveLabel = d.t("restore")
	}
	items := []kit.MenuItem{
		{Title: d.t("rename"), OnSelect: func() { d.requestRename(server, conv) }},
		{Title: d.t("fork"), OnSelect: func() { d.forkConversation(server, conv, "") }},
	}
	if withExport {
		items = append(items, kit.MenuItem{Title: d.t("export.markdown"), OnSelect: func() { d.exportConversation(tab, conv) }})
	}
	return append(items,
		kit.MenuItem{Title: archiveLabel, OnSelect: func() { d.archiveConversation(server, conv) }},
		kit.MenuItem{Separator: true},
		kit.MenuItem{Title: d.t("delete"), Danger: true, OnSelect: func() { d.requestDelete(server, conv) }},
	)
}

// requestRename 打开重命名确认框。
func (d *Desktop) requestRename(server *serverConnection, conv defs.Conversation) {
	d.confirm = confirmation{Kind: "rename", Server: server, Conversation: conv}
	d.renameText = conv.Title
	d.confirmOpen = true
}

// requestDelete 打开删除确认框，确认之后才真正删除。
func (d *Desktop) requestDelete(server *serverConnection, conv defs.Conversation) {
	d.confirm = confirmation{Kind: "delete-conversation", Server: server, Conversation: conv, Name: conversationTitle(conv)}
	d.confirmOpen = true
}

// startNewConversation 离开设置页并打开空白新对话；未保存的 Provider 原文需要确认放弃。
func (d *Desktop) startNewConversation() {
	// 1. 未保存的设置草稿先确认，确认后由确认框继续导航。
	if d.isProviderDirty() || d.isWorldDirty() {
		d.confirm = confirmation{Kind: "navigate-conversation"}
		d.confirmOpen = true
		return
	}
	d.openNewConversation()
}

// openNewConversation 打开空白新对话：正在看对话时，新对话的 Executor 和目录照抄它；同时刷新最近对话。
func (d *Desktop) openNewConversation() {
	// 1. 正在看对话时照抄它的默认 Executor 和目录。
	if d.workspace.record.ID != "" {
		d.setNewLocation(getWorkLocation(d.workspace.record))
	}
	// 2. 刷新最近对话；已经照抄的预填不会被覆盖。
	d.loadRecentConversations(d.serverConnection)
	// 3. 离开设置页，打开空白新对话。
	d.navigate("")
	d.openConversation("", "")
}

// loadArchivedConversations 读取当前档案的归档首页或下一页。
func (d *Desktop) loadArchivedConversations(reset bool) {
	server := d.serverConnection
	if server.client == nil || server.archivedRead != nil || reset && server.archivedRequested {
		return
	}
	cursor := server.conversationCursor
	if reset {
		cursor = dao.RecordCursor[defs.ConversationID]{}
	}
	server.archivedFromStart = reset
	request := runtimeclient.ListConversationsRequest{Archived: true, Source: "all", Cursor: cursor, Limit: 40, Order: storage.Order{By: storage.OrderByUpdatedAt, Direction: storage.DirectionDesc}}
	client, ctx, win := server.client, cmp.Or(server.ctx, d.ctx), d.window
	result := make(chan serverListResult[runtimeclient.ListConversationsResult], 1)
	server.archivedRequested, server.archivedRead = true, result
	d.tasks.Go(func() {
		page, err := client.ListConversations(ctx, &request)
		result <- serverListResult[runtimeclient.ListConversationsResult]{page, err}
		win.Invalidate()
	})
}

// getSelectedReadingTarget 返回侧栏所选目标，未在切换时就是工作台显示的目标。
func (d *Desktop) getSelectedReadingTarget() readingTarget {
	// 1. 打开请求比上一份已显示内容更新。
	if d.opening != nil {
		return d.opening.tab.getReadingTarget()
	}
	return d.workspace.getRootSessionTab().getReadingTarget()
}

// openConversation 在同一对话内选择标签，或开始打开另一个对话。
func (d *Desktop) openConversation(conversationID defs.ConversationID, sessionID defs.SessionID, known ...defs.Conversation) {
	d.openConversationFromPane(d.workspace.selectedPane, conversationID, sessionID, known...)
}

// openConversationFromPane 将同一对话的新会话标签放进发起操作的组。
func (d *Desktop) openConversationFromPane(pane *desktopPane, conversationID defs.ConversationID, sessionID defs.SessionID, known ...defs.Conversation) {
	if conversationID != "" && conversationID == d.workspace.record.ID && sessionID != "" {
		d.openSessionTab(d.workspace, pane, sessionID)
		return
	}
	// 1. 优先使用调用方或侧栏已有的记录。
	var selected defs.Conversation
	if len(known) != 0 {
		selected = known[0]
	} else if conversationID != "" {
		selected = d.getSidebarConversation(d.serverConnection, conversationID)
		if selected.ID == "" {
			for _, entry := range d.conversations {
				if entry.Conversation.ID == conversationID {
					selected = entry.Conversation
					break
				}
			}
		}
	}
	d.beginConversationReading(d.serverConnection, conversationID, sessionID, selected)
}

// beginConversationReading 登记服务器和阅读目标，等待订阅与首屏就绪后再切换工作台。
func (d *Desktop) beginConversationReading(server *serverConnection, conversationID defs.ConversationID, sessionID defs.SessionID, selected defs.Conversation) {
	// 1. 保存已显示的标题，取消上一次尚未提交的请求。
	d.commitTitleEdit()
	d.readingSequence = max(d.readingSequence, d.getSelectedReadingTarget().Request) + 1
	sequence := d.readingSequence
	d.cancelOpeningConversation()
	if previous := d.workspace.record; previous.ID != "" && previous.ID != conversationID && server == d.serverConnection {
		d.previousConversation = previous
	}
	// 2. 新对话直接显示草稿；已有对话只登记订阅，原页面仍使用自己的身份和内容。
	target := readingTarget{server: server, ConversationID: conversationID, SessionID: sessionID, Request: sequence}
	rootTarget := target
	rootTarget.SessionID = selected.RootSessionID
	if server == d.serverConnection && d.workspace.record.ID != "" {
		d.releaseServerSubscriptions(server, false, cancelConversationReading(d.workspace)...)
	}
	workspace := d.prepareConversationReading(server, conversationID, sequence)
	if workspace == nil {
		workspace = newDesktopConversation(rootTarget, selected)
	}
	if conversationID == "" {
		d.opening = nil
		d.displayConversation(workspace, server)
		d.draftProbe, d.importDialog = nil, nil
		workspace.getRootSessionTab().composer.composerFocusRequested, d.showReadingWithoutMotion = true, true
		d.loadModels(workspace.getRootSessionTab(), target)
		return
	}
	opening := &conversationOpening{tab: workspace.getRootSessionTab()}
	if sessionID != "" && sessionID != selected.RootSessionID {
		opening.requestedSessionID = sessionID
	}
	d.opening = opening
	opening.tab.readingCtx, opening.tab.cancelReading = context.WithCancel(d.ctx)
	if server.clientStopped && server != d.serverConnection && d.window != nil {
		// 3. 认证失败的客户端已退出，重试在同一个侧栏档案上建立连接。
		server.client, server.clientStopped, server.connectionError = nil, false, nil
		server.connectionState = runtimeclient.ConnectionConnecting
		d.startServerConnection(server, []<-chan struct{}{server.done})
		return
	}
	d.startOpeningSubscription(opening)
}

// prepareConversationReading 复用已打开的分屏和草稿；本次阅读由全新的首屏和流式快照开始。
func (d *Desktop) prepareConversationReading(server *serverConnection, id defs.ConversationID, request uint64) *desktopConversation {
	workspace := d.openedConversations[draftKey{cmp.Or(server.serverID, server.profileID), id}]
	if workspace == nil {
		return nil
	}
	workspace.server = server
	for tab := range workspace.sessionTabs {
		tab.resetHistoryPage()
		clear(tab.turns)
		clear(tab.toolProgress)
		tab.historyRestoring, tab.readingReady, tab.readingRequest = false, false, request
	}
	return workspace
}

// startOpeningSubscription 在目标服务器连接后打开根会话订阅。
func (d *Desktop) startOpeningSubscription(opening *conversationOpening) {
	// 1. 等待连接成功；同一个打开请求只登记一次。
	server := opening.tab.workspace.server
	if opening.openError != nil || opening.tab.openDone != nil || server.client == nil || server.connectionState != runtimeclient.ConnectionConnected {
		return
	}
	// 标识握手前只知道档案 ID；恢复连接池中的服务器后，用真实 ID 查回打开过的树。
	key := draftKey{cmp.Or(server.serverID, server.profileID), opening.tab.workspace.record.ID}
	if workspace := d.openedConversations[key]; workspace != nil && workspace != opening.tab.workspace {
		opening.tab.cancelReading()
		opening.tab = d.prepareConversationReading(server, key.ConversationID, opening.tab.readingRequest).getRootSessionTab()
		opening.tab.readingCtx, opening.tab.cancelReading = context.WithCancel(d.ctx)
	}
	ctx, target, client, release := opening.tab.readingCtx, opening.tab.getReadingTarget(), server.client, server.foregroundRelease
	done := make(chan struct{})
	opening.tab.openDone = done
	server.foregroundEvents.Store(target.Request)
	// 2. 等待原订阅归还后在本服务器打开根会话。
	d.tasks.Go(func() {
		defer close(done)
		if release != nil {
			select {
			case <-release:
			case <-ctx.Done():
				return
			}
		}
		if ctx.Err() != nil {
			return
		}
		_, err := client.OpenConversationSession(ctx, &runtimeclient.OpenConversationRequest{ConversationID: target.ConversationID, SessionID: target.SessionID, OpenRequest: target.Request, SkipHistory: true})
		if err != nil && ctx.Err() == nil {
			d.window.Update(func() { d.handleReadingFailed(target, err) })
		}
	})
}

// cancelOpeningConversation 取消准备中的首屏，并退订后台服务器上借用的阅读内容。
func (d *Desktop) cancelOpeningConversation() {
	// 1. 取消正在准备的阅读并归还其订阅。
	if opening := d.opening; opening != nil {
		if opening.tab.cancelReading != nil {
			opening.tab.cancelReading()
		}
		if server := opening.tab.workspace.server; server != nil && opening.tab.openDone != nil {
			d.releaseServerSubscriptions(server, false, opening.tab.openDone)
			opening.tab.openDone = nil
		}
	}
	d.opening = nil
}

// resetHistoryPage 移除上一份阅读历史及其关联的游标、选择与详情。
func (tab *sessionTab) resetHistoryPage() {
	tab.items = nil
	tab.historyPageSeams = nil
	tab.itemCursor = 0
	tab.historyError = nil
	tab.historyLoading = false
	tab.contextLoading = false
	tab.sessionDetailsLoading = false
	tab.turnsLoading = false
	tab.turnList = &ui.ListState{}
	tab.contextUsage = nil
	tab.sessionDetails = nil
	tab.turnIDs = nil
	tab.turnCursor = dao.RecordCursor[defs.TurnID]{}
	tab.detailsError = nil
	tab.inspectedItem = ""
	tab.inspectedTurn = ""
	tab.inspectedJSONTab, tab.contextJSONTab = 0, 0
	tab.messageList = &ui.ListState{}
	tab.messageMenuItem, tab.turnJumpRequested = viewItem{}, ""
}

// handleReadingFailed 将打开请求或订阅返回的错误保留在当前聊天区，直到用户重新打开。
func (d *Desktop) handleReadingFailed(target readingTarget, err error) {
	if d.closed {
		return
	}
	if opening := d.opening; opening != nil {
		if opening.tab.readingRequest == target.Request && opening.tab.workspace.server == target.server {
			d.cancelOpeningConversation()
			opening.openError = err
			d.opening = opening
		}
		return
	}
	tab := d.workspace.getSessionTab(target.ConversationID, target.SessionID)
	if tab == nil || tab.getReadingTarget() != target {
		return
	}
	tab.readingReady = false
	tab.historyRestoring = false
	tab.historyLoading = false
	tab.historyError = err
}

// loadOpeningPage 在订阅就绪后并行读取最近一页和模型，历史返回后按其中的轮次读取最终回复信息。
func (d *Desktop) loadOpeningPage(opening *conversationOpening) {
	// 1. 固定订阅身份和窗口线程外使用的参数。
	ctx, target, client := opening.tab.readingCtx, opening.tab.getReadingTarget(), opening.tab.workspace.server.client
	if target.server != d.serverConnection {
		d.loadAgents(target.server)
		d.loadExecutors(target.server)
	}
	result := make(chan conversationFirstPage, 1)
	opening.firstPage = result
	agentName := opening.tab.getSessionInfo().Session.AgentName
	d.tasks.Go(func() {
		// 2. 独立的请求同时发送；轮次查询的 ID 来自实际返回的历史页。
		var page conversationFirstPage
		var tasks sync.WaitGroup
		var turnErr error
		tasks.Go(func() {
			page.history, page.historyErr = client.ListItems(ctx, &runtimeclient.ListItemsRequest{ConversationID: target.ConversationID, SessionID: target.SessionID, Limit: 50, Order: storage.DirectionDesc})
			var ids []defs.TurnID
			for _, entry := range page.history.Items {
				if entry.Item != nil && entry.Item.TurnID != "" && !slices.Contains(ids, entry.Item.TurnID) {
					ids = append(ids, entry.Item.TurnID)
				}
			}
			if len(ids) > 0 {
				page.turns, turnErr = client.GetTurns(ctx, &runtimeclient.GetTurnsRequest{ConversationID: target.ConversationID, SessionID: target.SessionID, TurnIDs: ids})
			}
		})
		if agentName != "" {
			tasks.Go(func() {
				page.models, page.modelErr = client.ListModels(ctx, &runtime.ListModelsRequest{AgentName: agentName, ConversationID: target.ConversationID, SessionID: target.SessionID})
			})
		}
		tasks.Wait()
		if ctx.Err() != nil {
			return
		}
		page.detailsErr = turnErr
		// 3. 将结果交还本次请求并唤醒窗口；已被替换的请求没有读取方。
		result <- page
		d.window.Invalidate()
	})
}

// showOpeningPage 在绘制前接收当前目标的首屏结果，合并订阅期间的变化并替换阅读区域。
func (d *Desktop) showOpeningPage(opening *conversationOpening) {
	// 1. 就绪之前保留原页面，已失效的请求不再参与绘制。
	server := opening.tab.workspace.server
	if opening.openError != nil || server != d.serverConnection && (server.agentsRead != nil || server.executorsRead != nil) {
		return
	}
	var page conversationFirstPage
	select {
	case page = <-opening.firstPage:
	default:
		return
	}

	crossServer := opening.tab.workspace.server != d.serverConnection
	if crossServer && page.historyErr != nil {
		d.handleReadingFailed(opening.tab.getReadingTarget(), page.historyErr)
		return
	}
	opening.tab.mergeSavedItems(page.history.Items, false)
	for _, turn := range page.turns {
		if newer, ok := opening.tab.turns[turn.ID]; ok && newer.Status != defs.TurnStatusRunning {
			turn.Status, turn.Error = newer.Status, newer.Error
		}
		opening.tab.turns[turn.ID] = turn
	}
	// 2. 首次进入才读磁盘；已经打开过的对话保留原树和标签。
	workspace := opening.tab.workspace
	if d.openedConversations[draftKey{cmp.Or(server.serverID, server.profileID), workspace.record.ID}] == nil {
		if saved, ok := d.preferences.ConversationLayouts[server.serverID][workspace.record.ID]; ok {
			d.restoreLayout(workspace, saved)
		}
	}
	if crossServer {
		d.releaseDisplayedConversation()
	}
	d.displayConversation(workspace, server)
	d.opening = nil
	if crossServer {
		opening.tab.workspace.server.foregroundRelease = nil // 本次打开已等到该连接的上一次退订结束。
		d.setServerProfile(opening.tab.workspace.server.profileID)
		d.installForegroundServer(opening.tab.workspace.server)
	}
	opening.tab.readingReady, opening.tab.historyRestoring = true, false
	opening.tab.itemCursor, opening.tab.historyError = page.history.NextCursor, page.historyErr
	opening.tab.composer.models, opening.tab.composer.modelsLoaded, opening.tab.composer.modelLoading = page.models, page.modelErr == nil, false
	opening.tab.detailsError = page.detailsErr
	opening.tab.composer.externalMoreOpen = false
	d.draftProbe, d.importDialog = nil, nil
	delete(d.unreadConversations, opening.tab.workspace.record.ID)
	opening.tab.composer.composerFocusRequested = workspace.lastSessionTab == opening.tab && workspace.selectedPane.getSelectedTab() == opening.tab
	d.showReadingWithoutMotion = true
	if crossServer {
		d.updateServerConnections()
		d.activateForegroundServer(d.serverConnection, true)
		d.savePreferencesWithToast()
	}
	// 3. 回到已打开过的工作区时，分屏和终端保留，子会话重新读取内容。
	for tab := range d.workspace.sessionTabs {
		if tab != opening.tab {
			d.subscribeSessionTab(tab)
		}
	}
	if id := opening.requestedSessionID; id != "" && id != opening.tab.sessionID {
		opening.requestedSessionID = ""
		d.openSessionTab(d.workspace, d.workspace.selectedPane, id)
	}
	if page.modelErr != nil {
		d.showFailure(page.modelErr)
	}
}

// loadHistory 倒序读取最近一页或当前游标之前的一页。
func (d *Desktop) loadHistory(tab *sessionTab) {
	// 1. 一次只请求一页，失败可重试同一游标。
	client := tab.workspace.server.client
	if tab.historyLoading || client == nil || !tab.readingReady {
		return
	}
	tab.historyLoading = true
	tab.historyError = nil
	ctx, target, cursor := tab.readingCtx, tab.getReadingTarget(), tab.itemCursor
	win := d.window
	d.tasks.Go(func() {
		page, err := client.ListItems(ctx, &runtimeclient.ListItemsRequest{ConversationID: target.ConversationID, SessionID: target.SessionID, Cursor: cursor, Limit: 50, Order: storage.DirectionDesc})
		win.Update(func() { d.handleHistoryPage(tab, target, page, err) })
	})
}

// handleHistoryPage 仅接收当前历史库的分页结果，保留请求发出后收到的实时条目。
func (d *Desktop) handleHistoryPage(tab *sessionTab, target readingTarget, page runtimeclient.ListItemsResult, err error) {
	// 1. 接收当前阅读目标的分页结果。
	if d.closed || tab.getReadingTarget() != target || !tab.readingReady {
		return
	}
	tab.historyLoading = false
	tab.historyError = err
	if err != nil {
		return
	}
	// 2. 向前翻页后记录原页首，再加载可见轮次。
	var previousFirstItemID defs.ItemID
	if tab.itemCursor != 0 && len(tab.items) > 0 {
		previousFirstItemID = tab.items[0].Item.ID
	}
	tab.mergeSavedItems(page.Items, false)
	if previousFirstItemID != "" && tab.items[0].Item.ID != previousFirstItemID {
		if tab.historyPageSeams == nil {
			tab.historyPageSeams = make(map[defs.ItemID]bool)
		}
		tab.historyPageSeams[previousFirstItemID] = true
	}
	tab.itemCursor = page.NextCursor
	d.loadVisibleTurns(tab)
}

// mergeSavedItems 将保存记录与实时条目按 Item 身份合并。
func (tab *sessionTab) mergeSavedItems(items []runtimeprotocol.LoggedItem, realtime bool) {
	// 1. 保存事实覆盖生成内容，同一 ordinal 或 ID 不重复。
	for _, logged := range items {
		if logged.Item == nil {
			continue
		}
		found := -1
		for i := range tab.items {
			if tab.items[i].Item.ID == logged.Item.ID || tab.items[i].Ordinal == logged.Ordinal && logged.Ordinal != 0 {
				found = i
				break
			}
			if logged.Item.HookRun != nil && tab.items[i].Item.HookRun != nil && logged.Item.HookRun.ID == tab.items[i].Item.HookRun.ID {
				found = i
				break
			}
		}
		if !realtime && found >= 0 && tab.items[found].Ordinal != 0 {
			continue
		}
		view := viewItem{Item: logged.Item.Clone(), Ordinal: logged.Ordinal}
		if realtime {
			view.ArrivedAt = time.Now()
			if found >= 0 {
				view.ArrivedAt = tab.items[found].ArrivedAt
			}
		}
		if found < 0 {
			tab.items = append(tab.items, view)
		} else {
			tab.items[found] = view
		}
	}
	slices.SortStableFunc(tab.items, func(a, b viewItem) int {
		if a.Ordinal == 0 {
			if b.Ordinal == 0 {
				return 0
			}
			return 1
		}
		if b.Ordinal == 0 {
			return -1
		}
		if a.Ordinal < b.Ordinal {
			return -1
		}
		if a.Ordinal > b.Ordinal {
			return 1
		}
		return 0
	})
}

// mergeStreamingItem 保留真实 Item 身份与生成位置。
func (tab *sessionTab) mergeStreamingItem(item *defs.Item, index int, realtime bool) {
	// 1. 已保存记录不被迟到草稿覆盖。
	if item == nil {
		return
	}
	for i := range tab.items {
		if tab.items[i].Item.ID == item.ID {
			if tab.items[i].Ordinal == 0 {
				tab.items[i].Item = item.Clone()
				tab.items[i].Streaming = true
				if !realtime {
					tab.items[i].ArrivedAt = time.Time{}
				}
			}
			return
		}
	}
	view := viewItem{Item: item.Clone(), ItemIndex: index, Streaming: true}
	if realtime {
		view.ArrivedAt = time.Now()
	}
	tab.items = append(tab.items, view)
}

// applyItemChange 将原始增量交给 Agent 已有转换逻辑。
func (tab *sessionTab) applyItemChange(event *runtimeclient.ItemChanged, realtime bool) {
	// 1. 完整事件替换原条目，增量只修改对应 Turn 和位置。
	if event.Item != nil {
		tab.mergeStreamingItem(event.Item, event.ItemIndex, realtime)
		if event.Type == agent.AgentEventItemCompleted || event.Type == agent.AgentEventItemInterrupted {
			for i := range tab.items {
				if tab.items[i].Item.ID == event.Item.ID {
					tab.items[i].Streaming = false
				}
			}
		}
		return
	}
	if event.Type == agent.AgentEventItemInterrupted {
		tab.items = slices.DeleteFunc(tab.items, func(view viewItem) bool {
			return view.Ordinal == 0 && view.Item.TurnID == event.TurnID && view.ItemIndex == event.ItemIndex
		})
		return
	}
	for i := range tab.items {
		view := &tab.items[i]
		if view.Ordinal == 0 && view.Item.TurnID == event.TurnID && view.ItemIndex == event.ItemIndex {
			if event.Delta != nil {
				agent.ApplyItemDelta(view.Item, event.Delta)
			}
			return
		}
	}
}

// loadVisibleTurns 查询已显示内容涉及的 Turn 事实。
func (d *Desktop) loadVisibleTurns(tab *sessionTab) {
	ids := []defs.TurnID{}
	for _, view := range tab.items {
		if view.Item.TurnID != "" && !slices.Contains(ids, view.Item.TurnID) {
			ids = append(ids, view.Item.TurnID)
		}
	}
	d.loadTurnRecords(tab, ids)
}

// loadTurnRecords 补齐最终回复识别需要的完整 Turn 记录。
func (d *Desktop) loadTurnRecords(tab *sessionTab, ids []defs.TurnID) {
	// 1. 绑定原目标，返回后合并记录。
	if len(ids) == 0 || d.client == nil {
		return
	}
	target, client := tab.getReadingTarget(), d.client
	d.tasks.Go(func() {
		turns, err := client.GetTurns(d.ctx, &runtimeclient.GetTurnsRequest{ConversationID: target.ConversationID, SessionID: target.SessionID, TurnIDs: ids})
		d.window.Update(func() {
			if d.closed || tab.readingRequest != target.Request || err != nil {
				return
			}
			for _, turn := range turns {
				tab.turns[turn.ID] = turn
			}
		})
	})
}

// conversationView 绘制对话的整棵分屏树。
func (d *Desktop) conversationView(c *ui.Context) {
	// 1. 当前布局直接占满工作台中间区。
	d.paneView(c.Key("conversation-main"), d.workspace, d.workspace.layout)
}

// conversationNotices 在选中组的正文开头显示连接和打开错误。
func (d *Desktop) conversationNotices(c *ui.Context) {
	// 1. 每条提示只在当前组出现一次。
	d.connectionBannerView(c)
	open := d.opening
	if open != nil && open.openError != nil {
		title := cmp.Or(open.tab.workspace.record.Title, string(open.tab.workspace.record.ID))
		message := fmt.Sprintf(d.t("conversation.openFailed"), title, open.openError)
		kit.LoadingState(c, message, kit.LoadingStateOpt{Inline: true, RetryLabel: d.t("retry"), OnRetry: func() {
			if d.isPooledServer(open.tab.workspace.server) {
				d.beginConversationReading(open.tab.workspace.server, open.tab.workspace.record.ID, open.tab.sessionID, open.tab.workspace.record)
			}
		}})
	}
}

// sessionTabToolbar 绘制当前会话的标题、面包屑和可用操作。
func (d *Desktop) sessionTabToolbar(c *ui.Context, tab *sessionTab) {
	// 1. 只有主会话提供整条对话的操作。
	isChild := d.isReadingChildSession(tab)
	if isChild {
		d.sessionCrumbsView(tab, c)
	} else {
		d.conversationTitleView(tab, c)
	}
	reload, detach := d.externalSessionActions(tab, tab.getSessionInfo().Session)
	if detach != nil && kit.IconButtonTip(c.Key(detach.Title), detach.Icon, detach.Title).Disabled(detach.Disabled).Clicked() {
		detach.OnSelect()
	}
	label := d.t("session.actions")
	var menu []kit.MenuItem
	if reload != nil {
		menu = append(menu, *reload)
	}
	if !isChild && tab.workspace.record.ID != "" {
		label = d.t("conversation.actions")
		menu = append(menu, d.conversationMenuItems(tab, tab.workspace.server, tab.workspace.record, true)...)
	}
	if len(menu) > 0 {
		closed := kit.MenuButton(c, kit.IconButtonTip(c.Key("pane-session-menu"), kit.IconEllipsis, label), menu)
		d.handleMenuClosed(tab, closed)
	}
}

// sessionTabView 绘制指定会话的阅读内容和主会话的输入区。
func (d *Desktop) sessionTabView(c *ui.Context, tab *sessionTab) {
	// 1. 先绘制阅读区，再放置主会话的输入区。
	open := d.opening
	hasPage := tab.workspace.record.ID != ""
	switch {
	case hasPage:
		d.itemsView(tab, c)
	case open == nil:
		d.newConversationEmptyView(tab, c)
	case open.openError == nil:
		kit.LoadingState(c, d.t("loading.history"), kit.LoadingStateOpt{})
	}
	if !d.isReadingChildSession(tab) {
		d.composerView(tab, c)
	}
}

// newConversationEmptyView 绘制新对话的空状态，居中在对话区；连上服务但没有任何模型时改成引导添加模型服务，带「添加模型服务」主按钮。
func (d *Desktop) newConversationEmptyView(tab *sessionTab, c *ui.Context) {
	// 1. 没有模型服务：标题、说明和主按钮。
	if d.isProviderMissing(tab) {
		kit.EmptyStateWith(c, d.t("error.no.model"), d.t("onboarding.detail"), kit.EmptyStateOpt{ActionLabel: d.t("onboarding.add"), OnAction: d.openProviderOnboarding})
		return
	}
	// 2. 其余情况只显示提示和说明。
	kit.EmptyState(c, d.t("what.would.you.like.to.work.on"), d.t("no.conversations.hint"))
}

// isProviderMissing 是否已连上本机服务、并确认没有任何可用的模型？
func (d *Desktop) isProviderMissing(tab *sessionTab) bool {
	return d.connectionState == runtimeclient.ConnectionConnected && tab.composer.modelsLoaded && len(tab.composer.models.Models) == 0
}

// openProviderOnboarding 打开设置里的模型服务页和新增表单。
func (d *Desktop) openProviderOnboarding() {
	d.navigate("providers")
	if d.page == "providers" {
		d.openProvider(defs.ProviderConfig{Protocol: "openai_chat"}, "", "")
	}
}

// isReadingChildSession 当前阅读的是不是子 Agent 的 Session？
func (d *Desktop) isReadingChildSession(tab *sessionTab) bool {
	return tab.workspace.record.ID != "" && tab.sessionID != "" && tab.sessionID != tab.workspace.record.RootSessionID
}

// conversationTitleView 绘制标题栏左侧的对话标题：点击进入行内改名，Enter 保存、Esc 取消、失焦保存；新对话只显示文字。
func (d *Desktop) conversationTitleView(tab *sessionTab, c *ui.Context) {
	// 1. 新对话没有标题可改，只显示文字。
	t := kit.GetTheme(c)
	font := cmp.Or(d.preferences.TitleFont, t.Typography.Font)
	if tab.workspace.record.ID == "" {
		t.TextRole(ui.Text(c, d.t("new.conversation")), kit.TextUI).Font(font).SingleLine().Grow(1)
		return
	}
	// 2. 行内编辑：输入框占满标题位置，获得焦点后才开始判断失焦。
	if d.titleEditingID == tab.workspace.record.ID {
		input := kit.TextInputWith(c.Key("title-edit"), &d.titleDraft, kit.InputOpt{}).Label(d.t("rename.conversation")).Grow(1)
		input.OnTextKey(func(k ui.TextKey) bool {
			switch {
			case k.Key == ui.KeyEnter && k.Mods == 0:
				d.titleDraft = k.Text()
				d.commitTitleEdit()
				tab.composer.composerFocusRequested = true
				return true
			case k.Key == ui.KeyEscape && k.Mods == 0:
				d.titleEditingID = ""
				tab.composer.composerFocusRequested = true
				return true
			}
			return false
		})
		if d.titleFocusRequested {
			d.titleFocusRequested = false
			input.Focus()
		}
		focused := input.Focused()
		if d.titleWasFocused && !focused {
			d.commitTitleEdit()
		}
		d.titleWasFocused = focused
		return
	}
	// 3. 点击标题进入编辑，被截断时提示完整标题。
	title := conversationTitle(tab.workspace.record)
	button := paneCrumbButton(c.Key("title-rename"), title)
	var titleText ui.Element
	button.Children(func() {
		if agent := d.getExternalAgent(tab); agent != nil {
			ui.Icon(c, agentBrandIcon(agent.Icon)).Size(kit.IconSizeLarge, kit.IconSizeLarge).Shrink(0)
		}
		titleText = t.TextRole(ui.Text(c, title), kit.TextUI).Font(font).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
	})
	hint := d.t("rename.conversation")
	if full, _ := c.MeasureText(0, ui.Span{Text: title, Size: t.Typography.BodySize, Font: font}); titleText.Bounds().W > 0 && full > titleText.Bounds().W {
		hint = title + "\n" + hint
	}
	kit.Tooltip(c, button, hint)
	if button.Clicked() {
		d.titleEditingID, d.titleDraft = tab.workspace.record.ID, tab.workspace.record.Title
		d.titleFocusRequested, d.titleWasFocused = true, false
	}
	ui.Spacer(c)
}

// commitTitleEdit 结束行内改名：标题有改动且不为空时保存。
func (d *Desktop) commitTitleEdit() {
	// 1. 编辑目标已切走、没改或清空的标题都当作取消。
	conversationID := d.titleEditingID
	d.titleEditingID, d.titleWasFocused = "", false
	title := strings.TrimSpace(d.titleDraft)
	if conversationID == "" || conversationID != d.workspace.record.ID || title == "" || title == d.workspace.record.Title || d.client == nil {
		return
	}
	// 2. 写入后由标题事件更新界面；成功和失败都用通知反馈。
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	location := getSidebarWorkLocation(d.workspace.record)
	d.tasks.Go(func() {
		err := client.SetConversationTitle(ctx, conversationID, title)
		d.window.Update(func() {
			if err == nil {
				d.refreshSidebarServer(server, location)
			}
			if !d.isForegroundServerRequest(server, foreground) {
				return
			}
			if err != nil {
				d.showFailure(err)
				return
			}
			d.showSuccess(d.t("conversation.renamed"), title)
		})
	})
}

// sessionCrumbsView 绘制子 Session 标题栏的面包屑「主 Agent › … › 当前」：祖先每一级都能点，最后一级是当前 Session。
func (d *Desktop) sessionCrumbsView(tab *sessionTab, c *ui.Context) {
	// 1. 子 Agent 订阅还没到时，先显示主 Agent 加当前 Session ID。
	t := kit.GetTheme(c)
	rootName := d.t("root.session")
	crumbs := getSessionCrumbs(tab.workspace.sessionInfos, tab.workspace.record.RootSessionID, tab.sessionID, rootName)
	if len(crumbs) == 0 {
		crumbs = []sessionCrumb{{SessionID: tab.workspace.record.RootSessionID, Name: rootName}, {SessionID: tab.sessionID, Name: string(tab.sessionID)}}
	}
	// 2. 每级都可点；标题使用工具栏正文样式。
	ui.Row(c.Key("session-crumbs")).Grow(1).MinWidth(0).Gap(t.Space(1)).AlignItems(ui.Center).Children(func() {
		for index, crumb := range crumbs {
			last := index == len(crumbs)-1
			button := paneCrumbButton(c.Key("crumb-"+string(crumb.SessionID)), crumb.Name)
			button.Children(func() {
				if last {
					if agent := d.getExternalAgent(tab); agent != nil {
						ui.Icon(c, agentBrandIcon(agent.Icon)).Size(kit.IconSizeLarge, kit.IconSizeLarge).Shrink(0)
					}
				}
				t.TextRole(ui.Text(c, crumb.Name), kit.TextUI).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			})
			kit.Tooltip(c, button, crumb.Name)
			if button.Clicked() {
				pane, _ := tab.workspace.getSessionPane(tab.sessionID)
				d.openSessionTab(tab.workspace, pane, crumb.SessionID)
			}
			if !last {
				ui.Icon(c, kit.IconChevronRight).Size(kit.IconSizeSmall, kit.IconSizeSmall).Shrink(0).TextColor(t.Colors.Placeholder)
			}
		}
	})
}

// loadModels 按真实 Agent 查询模型目录，不发送空 Agent 的目标请求。
func (d *Desktop) loadModels(tab *sessionTab, target readingTarget) {
	// 1. 读取原目标 Agent 名称。
	if tab.composer == nil || d.client == nil {
		return
	}
	agentName := d.newAgent
	if agentName == "" && target.ConversationID == "" {
		tab.composer.models = runtime.ModelList{}
		return
	}
	if target.ConversationID != "" {
		agentName = tab.getSessionInfo().Session.AgentName
		if agentName == "" {
			return
		}
	}
	params := runtime.ListModelsRequest{AgentName: agentName, ConversationID: target.ConversationID, SessionID: target.SessionID}
	if target.ConversationID == "" {
		params.ExecutorID, params.Cwd = d.newExecutor, d.newDirectory
		d.draftCatalogLocation = runtime.ExternalAgentLocation{AgentName: agentName, ExecutorID: params.ExecutorID, Cwd: params.Cwd}
	}
	tab.composer.modelRequest++
	sequence := tab.composer.modelRequest
	tab.composer.modelLoading = !tab.composer.modelsLoaded
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	d.tasks.Go(func() {
		models, err := client.ListModels(ctx, &params)
		d.window.Update(func() {
			if !d.isForegroundServerRequest(server, foreground) || sequence != tab.composer.modelRequest || tab.readingRequest != target.Request {
				return
			}
			if target.ConversationID == "" && d.newAgent != agentName {
				return
			}
			tab.composer.modelLoading = false
			if err != nil {
				d.showFailure(err)
				return
			}
			tab.composer.models, tab.composer.modelsLoaded = models, true
		})
	})
}

// composerFoldWidth 是输入区的折叠阈值：输入区比它窄时，推理强度和工作位置收进「更多」菜单。
const composerFoldWidth float32 = 480

// sessionControls 按上下文圆环、模型、推理强度、工作位置的顺序显示输入区右侧控件；composer 是输入区容器，窄时折叠、新对话的浮层也靠它定位。
func (d *Desktop) sessionControls(tab *sessionTab, c *ui.Context, composer ui.Element) {
	// 1. 新目标未同步时保留中性禁用控件。
	info := tab.getSessionInfo()
	agent := d.getExternalAgent(tab)
	if tab.workspace.record.ID == "" && d.client != nil && d.connectionState == runtimeclient.ConnectionConnected {
		location := runtime.ExternalAgentLocation{AgentName: d.newAgent, ExecutorID: d.newExecutor, Cwd: d.newDirectory}
		if location != d.draftCatalogLocation && d.newAgent != "" {
			d.loadModels(tab, tab.getReadingTarget())
		}
		d.probeDraftOptions(tab, agent, false)
	}
	model, effort := d.getModelSelection(tab)
	ready := d.connectionState == runtimeclient.ConnectionConnected && !tab.composer.modelLoading
	if tab.workspace.record.ID != "" {
		ready = ready && tab.readingReady
	}
	setModel := func(model, effort string) { d.setModelSelection(tab, model, effort) }
	// 2. 推理强度只列所选模型支持的档位；没有档位时不显示这个控件。
	efforts := getReasoningEfforts(tab.composer.models, model)
	if !slices.Contains(efforts, effort) {
		effort = ""
	}
	isFolded := composer.Valid() && composer.Bounds().W > 0 && composer.Bounds().W < composerFoldWidth
	// 3. 顺序固定：上下文圆环、模型、推理强度、工作位置；输入区太窄时后两项折进「更多」。
	ui.Row(c.Key("model-controls")).Gap(kit.GetTheme(c).Space(1)).AlignItems(ui.Center).Children(func() {
		if tab.workspace.record.ID != "" {
			d.contextRingView(tab, c, info)
		}
		modelSelect := d.modelSelect(tab, c, &model, agent, ready)
		hint := getModelTooltip(tab.composer.models.Models, model, d.t("agent.default"))
		if !ready {
			hint = d.t("loading")
			if d.connectionState != runtimeclient.ConnectionConnected {
				hint = d.t("connecting")
			}
			if d.connectionError != nil {
				hint = d.getConnectionTooltip()
			}
		}
		kit.Tooltip(c, modelSelect, hint)
		if modelSelect.Changed() {
			setModel(model, effort)
		}

		if agent != nil {
			d.externalSessionControls(tab, c, agent, ready)
		} else if isFolded {
			d.moreControls(tab, c, composer, efforts, effort, ready, func(next string) { setModel(model, next) })
		} else if len(efforts) > 0 {
			// 选项只写档位，触发器显示「推理：档位」。
			values, labels := []string{""}, []string{d.t("automatic")}
			for _, v := range efforts {
				values, labels = append(values, v), append(labels, d.getEffortLabel(v))
			}
			triggerLabel := func(selected kit.SelectOption) string { return fmt.Sprintf(d.t("reasoning.label"), selected.Label) }
			if kit.Select(c.Key("reasoning"), &effort, kit.SelectOpt{Options: selectOptions(values, labels), Label: d.t("reasoning.effort"), Placeholder: d.t("reasoning.effort"), TriggerLabel: triggerLabel, Disabled: !ready}).Changed() {
				setModel(model, effort)
			}
		}
		if agent != nil || !isFolded {
			d.workLocationButton(tab, c, composer)
		}
		if agent != nil && tab.workspace.record.ID == "" && kit.IconButtonTip(c.Key("import-session"), kit.IconDownload, d.t("import.session")).Clicked() {
			d.openSessionImport(agent)
		}
	})
}

// getModelSelection 返回输入区当前的模型和推理强度：已有对话取正在阅读的 Session 的选择，新对话取表单里的；空模型表示 Agent 默认。
func (d *Desktop) getModelSelection(tab *sessionTab) (model, effort string) {
	if tab.workspace.record.ID == "" {
		if agent := d.getExternalAgent(tab); agent != nil {
			ref, _ := defs.ParseModelRef(d.newModel)
			if ref.ModelID == "" || ref.ModelID == "default" {
				current := runtimeclient.GetExternalModelRef(agent.Name, tab.externalOptions)
				if current.ModelID != "" {
					return current.String(), ""
				}
				return agent.Name + "/default", ""
			}
		}
		return d.newModel, d.newEffort
	}
	record := tab.getSessionInfo().Session
	selection := record.Model
	if record.External != nil {
		ref := runtimeclient.GetExternalModelRef(record.AgentName, tab.externalOptions)
		if ref.ModelID == "" {
			return record.AgentName + "/default", ""
		}
		selection = defs.ModelSelection{Ref: ref}
	}
	if selection.Ref.ProviderID != "" && selection.Ref.ModelID != "" {
		model = selection.Ref.String()
	} else {
		model = selection.Ref.ModelID
	}
	return model, selection.ReasoningEffort
}

// setModelSelection 保存模型和推理强度：新对话记在表单里，已有对话写入 Session。
func (d *Desktop) setModelSelection(tab *sessionTab, model, effort string) {
	if tab.workspace.record.ID == "" {
		if model != d.newModel {
			d.draftOptions = nil
		}
		d.newModel, d.newEffort = model, effort
		return
	}
	if tab.getSessionInfo().Session.External != nil {
		ref, err := defs.ParseModelRef(model)
		if err == nil {
			d.changeExternalOption(tab, defs.ExternalOptionSelection{Kind: "model", Value: ref.ModelID})
		}
		return
	}
	d.setSessionModel(tab, model, effort)
}

// getEffortLabel 返回推理强度档位的本地化名称；没有对应翻译的档位原样显示。
func (d *Desktop) getEffortLabel(effort string) string {
	key := "effort." + effort
	if text := d.t(key); text != key {
		return text
	}
	return effort
}

// getWorkLocationExecutor 返回输入区当前的工作位置：已有对话取它的默认 Executor 和目录，新对话取表单里选的；目录为空时用 Executor 的默认根目录。
func (d *Desktop) getWorkLocationExecutor() (executorID, directory string) {
	// 1. 新对话用表单的值。
	executorID, directory = d.newExecutor, d.newDirectory
	if d.workspace.record.ID != "" {
		executorID, directory = getWorkLocation(d.workspace.record)
	}
	if directory == "" {
		directory = getDefaultDirectory(d.executors, executorID)
	}
	return executorID, directory
}

// workLocationButton 绘制工作位置按钮：显示 Executor 和目录名；已有对话打开设置弹窗，新对话在输入区上方展开表单。
func (d *Desktop) workLocationButton(tab *sessionTab, c *ui.Context, composer ui.Element) {
	// 1. 按钮文字截断目录名，悬停显示完整目录和（已有对话的）Agent。
	executorID, directory := d.getWorkLocationExecutor()
	button := kit.ToolButton(c.Key("work-location"), kit.IconFolder, getWorkLocationLabel(executorID, directory, 16), true).Label(d.t("workspace"))
	hint := executorID
	if directory != "" {
		hint += "  " + directory
	}
	if tab.workspace.record.ID != "" {
		hint += "\n" + fmt.Sprintf(d.t("agent.hint"), tab.getSessionInfo().Session.AgentName)
	}
	kit.Tooltip(c, button, hint)
	if button.Clicked() {
		d.openWorkLocationFor(!d.workLocationPopoverOpen)
	}
	d.newConversationPopover(c, button, composer)
}

// openWorkLocationFor 打开工作位置：已有对话是设置弹窗，新对话是输入区上方的表单浮层，isOpen 为假时关闭浮层。
func (d *Desktop) openWorkLocationFor(isOpen bool) {
	// 1. 已有对话没有浮层，只有弹窗。
	if d.workspace.record.ID != "" {
		d.openWorkLocation()
		return
	}
	d.workLocationPopoverOpen = isOpen
}

// newConversationPopover 在新对话时显示工作位置表单：浮层贴着输入区上缘、右缘与输入区对齐，不盖住输入区；anchor 是打开它的按钮。
func (d *Desktop) newConversationPopover(c *ui.Context, anchor, composer ui.Element) {
	// 1. 已有对话没有浮层；窄屏折叠时锚点是「更多」按钮。
	if d.workspace.record.ID != "" {
		d.workLocationPopoverOpen = false
		return
	}
	t := kit.GetTheme(c)
	ui.PopoverBase(c, anchor, &d.workLocationPopoverOpen, func(panel ui.Element) {
		panel.AttachTo(composer, ui.AnchorTopEnd, ui.AnchorBottomEnd).Margin(0, t.Space(3), t.Space(1), 0)
		panel.Radius(t.Metrics.RadiusLarge).Padding(t.Space(1)).Background(t.Colors.Elevated).Border(1, t.Colors.Border)
		panel.Children(func() { d.newConversationFields(c) })
	})
}

// moreControls 绘制窄输入区里的「更多」菜单：推理强度（有档位时）和工作位置；setEffort 保存所选推理强度。
func (d *Desktop) moreControls(tab *sessionTab, c *ui.Context, composer ui.Element, efforts []string, effort string, ready bool, setEffort func(string)) {
	// 1. 推理强度逐档一项，当前档打勾。
	items := []kit.MenuItem{}
	if len(efforts) > 0 && ready {
		for _, value := range append([]string{""}, efforts...) {
			label := d.getEffortLabel(value)
			if value == "" {
				label = d.t("automatic")
			}
			item := kit.MenuItem{Title: fmt.Sprintf(d.t("reasoning.label"), label), OnSelect: func() { setEffort(value) }}
			if value == effort {
				item.Icon = kit.IconCheck
			}
			items = append(items, item)
		}
	}
	if len(items) > 0 {
		items = append(items, kit.MenuItem{Separator: true})
	}
	executorID, directory := d.getWorkLocationExecutor()
	items = append(items, kit.MenuItem{Title: fmt.Sprintf(d.t("label.detail"), d.t("workspace"), getWorkLocationLabel(executorID, directory, 16)), Icon: kit.IconFolder, OnSelect: func() { d.openWorkLocationFor(true) }})
	trigger := kit.IconButtonTip(c, kit.IconEllipsis, d.t("more"))
	closed := kit.MenuButton(c, trigger, items)
	d.newConversationPopover(c, trigger, composer)
	d.handleMenuClosed(tab, closed)
}

// contextRingView 在输入区显示用量，点击查看读数及根会话的压缩操作。
func (d *Desktop) contextRingView(tab *sessionTab, c *ui.Context, info runtime.SessionRuntimeInfo) {
	t := kit.GetTheme(c)
	usage := info.Context
	measured := usage.Source != "" && usage.Source != runtime.ContextUsageSourceUnknown
	value := d.t("unknown.context")
	detail := d.t("context.source.unknown")
	var ratio float64
	if measured {
		detail = "≈" + tokenNumber(usage.Tokens)
		value = detail
	}
	if usage.Window > 0 {
		detail += " / " + tokenNumber(usage.Window)
		if measured {
			ratio = float64(usage.Tokens) / float64(usage.Window)
			value = fmt.Sprintf("%.0f%%", math.Round(ratio*100))
			if ratio > 0 && ratio < 0.005 {
				value = "<1%"
			}
			detail += "  (" + value + ")"
		}
	}
	ring := kit.Button(c.Key(tab.getReadingTarget()), "").AlignItems(ui.Center).Label(d.t("context.usage")).Description(detail).Disabled(info.Session.ID == "")
	ring.Children(func() {
		if measured && usage.Window > 0 {
			kit.ToolbarProgressRing(c, float32(ratio), kit.IconSizeDefault)
		}
		t.TextRole(ui.Text(c, value).SingleLine(), kit.TextUI)
	})
	open := ui.Local(ring, "context-open", func() bool { return false })
	if ring.Clicked() {
		*open = !*open
	}
	ring.Expanded(*open)
	kit.Popover(c, ring, open, func() {
		ui.Column(c).Width(224).Gap(t.Space(2)).Padding(t.Space(2)).Children(func() {
			t.TextRole(ui.Text(c, detail), kit.TextToken)
			if info.Session.External != nil {
				return
			}
			kit.ContentDivider(c, kit.DividerHorizontal)
			reason := d.compactDisabledReason(tab)
			if kit.Button(c, d.t("compact.context")).AlignSelf(ui.Start).Disabled(reason != "").Clicked() {
				*open = false
				d.compactContext(tab)
			}
			if reason != "" {
				t.TextRole(ui.Text(c, reason), kit.TextCaption).TextColor(t.Colors.Muted)
			}
		})
	})
}

// compactContext 请求压缩当前对话的主 Session 上下文；进度由对话中的压缩记录显示。
func (d *Desktop) compactContext(tab *sessionTab) {
	if d.compactDisabledReason(tab) != "" || d.client == nil {
		return
	}
	tab.composer.compacting = true
	target, client := tab.getReadingTarget(), d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	d.tasks.Go(func() {
		_, err := client.CompactContext(ctx, target.ConversationID)
		d.window.Update(func() {
			if !d.isForegroundServerRequest(server, foreground) || tab.getReadingTarget() != target {
				return
			}
			d.handleCompactResponse(tab, err)
		})
	})
}

// handleCompactResponse 收到压缩请求的回执后解除禁用，只通知服务返回的错误。
func (d *Desktop) handleCompactResponse(tab *sessionTab, err error) {
	tab.composer.compacting = false
	if err != nil {
		d.showFailure(err)
	}
}

// setSessionModel 保存原目标的模型与推理选择。
func (d *Desktop) setSessionModel(tab *sessionTab, model, effort string) {
	// 1. 空模型由后端采用 Agent 默认。
	var ref defs.ModelRef
	if model != "" {
		ref, _ = defs.ParseModelRef(model)
	}
	selection := defs.ModelSelection{Ref: ref, ReasoningEffort: effort}
	if d.client == nil {
		return
	}
	target, client := tab.getReadingTarget(), d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	d.tasks.Go(func() {
		_, err := client.SetSessionModel(ctx, &runtimeclient.SetSessionModelRequest{ConversationID: target.ConversationID, SessionID: target.SessionID, Model: selection})
		d.window.Update(func() {
			if d.isForegroundServerRequest(server, foreground) && err != nil {
				d.showFailure(err)
			}
		})
	})
}

// archiveConversation 切换归档标志，不停止运行中的 Turn；归档成功的通知带「撤销」。
func (d *Desktop) archiveConversation(server *serverConnection, conv defs.Conversation) {
	d.setConversationArchived(server, conv, conv.ArchivedAt == 0)
}

// setConversationArchived 把对话设为已归档或已恢复，成功后刷新列表并提示。
func (d *Desktop) setConversationArchived(server *serverConnection, conv defs.Conversation, archived bool) {
	if !d.isPooledServer(server) || server.client == nil {
		d.showFailure(runtimeclient.ErrConnectionLost)
		return
	}
	client, ctx := server.client, cmp.Or(server.ctx, d.ctx)
	d.tasks.Go(func() {
		updated, err := client.SetConversationArchived(ctx, &runtimeclient.SetConversationArchivedRequest{ConversationID: conv.ID, Archived: archived})
		d.window.Update(func() {
			if !d.isPooledServer(server) {
				return
			}
			if err != nil {
				d.showFailure(err)
				return
			}
			if server == d.serverConnection && d.workspace.record.ID == updated.ID {
				d.workspace.record = updated
			}
			if running := server.runningLocations[conv.ID]; running != nil {
				running.conversation = updated
			}
			d.refreshSidebarServer(server, getSidebarWorkLocation(conv))
			if !archived {
				d.showSuccess(d.t("conversation.restored"), conversationTitle(conv))
				return
			}
			d.showToast(kit.ToastOpt{Title: d.t("conversation.archived"), Description: conversationTitle(conv), Kind: kit.ToastSuccess, Action: d.t("undo"), OnAction: func() { d.setConversationArchived(server, conv, false) }})
		})
	})
}

// forkConversation 建立新对话：beforeTurnID 为空时复制到最后一条已保存的内容，否则复制到该 Turn 之前（不含）。
func (d *Desktop) forkConversation(server *serverConnection, conv defs.Conversation, beforeTurnID defs.TurnID) {
	if !d.isPooledServer(server) || server.client == nil {
		d.showFailure(runtimeclient.ErrConnectionLost)
		return
	}
	client, ctx := server.client, cmp.Or(server.ctx, d.ctx)
	d.tasks.Go(func() {
		created, err := client.ForkConversation(ctx, &runtimeclient.ForkConversationRequest{ConversationID: conv.ID, BeforeTurnID: beforeTurnID, ExecutorSettings: conv.ExecutorSettings})
		d.window.Update(func() {
			if !d.isPooledServer(server) {
				return
			}
			if err != nil {
				d.showFailure(err)
				return
			}
			d.openSidebarConversation(server, created)
			d.refreshSidebarServer(server, getSidebarWorkLocation(created))
			d.showSuccess(d.t("conversation.forked"), conversationTitle(conv))
		})
	})
}

// buildMarkdownExport 把已加载的 Item 导出为 Markdown：用户和助手消息分节，工具调用为列表项。
func buildMarkdownExport(title, userLabel, assistantLabel string, items []viewItem) string {
	// 1. 标题之后按 Item 顺序输出；同一角色的连续消息共用一个小节标题。
	var b strings.Builder
	b.WriteString("# " + title + "\n")
	section, afterTool := "", false
	for _, view := range items {
		item := view.Item
		switch {
		case isUserMessage(item):
			if section != userLabel {
				b.WriteString("\n## " + userLabel + "\n")
				section = userLabel
			}
			b.WriteString("\n" + contentText(item.Message.Content) + "\n")
			afterTool = false
		case item.Kind == defs.ItemMessage && item.Message != nil && (item.Message.From == nil || item.ModelCallID != ""):
			if section != assistantLabel {
				b.WriteString("\n## " + assistantLabel + "\n")
				section = assistantLabel
			}
			b.WriteString("\n" + contentText(item.Message.Content) + "\n")
			afterTool = false
		case item.ToolCall != nil:
			// 2. 工具调用紧跟在所属小节之后，只保留工具名与参数摘要。
			line := "- `" + item.ToolCall.Name + "`"
			if preview := getToolPreview(item.ToolCall.Name, item.ToolCall.Arguments); preview != "" {
				line += " " + preview
			}
			if section != assistantLabel {
				b.WriteString("\n## " + assistantLabel + "\n")
				section = assistantLabel
			}
			if !afterTool {
				b.WriteString("\n")
			}
			b.WriteString(line + "\n")
			afterTool = true
		}
	}
	return b.String()
}

// buildSidebarRows 把按更新时间倒序的对话插入分组标题，得到侧栏列表行。
func buildSidebarRows(entries []dao.ConversationListEntry, now time.Time) []sidebarRow {
	rows := make([]sidebarRow, 0, len(entries)+4)
	group := ""
	for _, entry := range entries {
		if next := getConversationGroup(entry.Conversation.UpdatedAt, now); next != group {
			group = next
			rows = append(rows, sidebarRow{Key: "group:" + group, Group: group})
		}
		rows = append(rows, sidebarRow{Key: string(entry.Conversation.ID), Entry: entry})
	}
	return rows
}

// getConversationGroup 按本地日历划分今天、昨天、本周和更早。
func getConversationGroup(updatedAt int64, now time.Time) string {
	// 1. 昨天和本周一都从本地零点起算。
	updated := time.UnixMilli(updatedAt).In(now.Location())
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	yesterday := today.AddDate(0, 0, -1)
	monday := today.AddDate(0, 0, -(int(today.Weekday())+6)%7)
	switch {
	case !updated.Before(today):
		return "group.today"
	case !updated.Before(yesterday):
		return "group.yesterday"
	case !updated.Before(monday):
		return "group.week"
	default:
		return "group.earlier"
	}
}

// getConversationSubtitle 返回侧栏对话的工作目录名与相对时间。
func getConversationSubtitle(conv defs.Conversation, now time.Time, translate func(string) string) string {
	// 1. 没有记录目录时只显示相对时间。
	relative := formatRelativeTime(conv.UpdatedAt, now, translate)
	_, directory := getWorkLocation(conv)
	if directory == "" {
		return relative
	}
	return filepath.Base(directory) + "  " + relative
}

// getConversationTooltip 返回侧栏对话行的悬停提示：完整目录；标题被截断时第一行是完整标题；两者都没有时为空串。
func getConversationTooltip(title, directory string, isTitleTruncated bool) string {
	if !isTitleTruncated {
		return directory
	}
	if directory == "" {
		return title
	}
	return title + "\n" + directory
}
