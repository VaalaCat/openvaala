package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
)

// sidebarArchiveView 绘制当前服务器独立的归档列表。
func (d *Desktop) sidebarArchiveView(minute func() time.Time) {
	// 1. 展示读错和首次加载，保留已有记录。
	t := kit.GetTheme()
	type archiveState struct {
		empty, loading bool
		failure        string
	}
	ui.DynamicOn(func() archiveState {
		d.sidebarChanged.Get()
		d.connectionChanged.Get()
		state := archiveState{empty: len(d.conversations) == 0, loading: d.archivedRead != nil || d.connectionState != runtimeclient.ConnectionConnected}
		if d.conversationError != nil && (state.empty || shouldShowLoadError(d.serverConnection, d.conversationError)) {
			state.failure = d.conversationError.Error()
		}
		return state
	}, func(state archiveState) {
		if state.failure != "" {
			d.errorMessageView(d.conversationError)
			kit.Button(d.t("retry.list")).OnClick(func() {
				d.archivedRequested = false
				d.loadArchivedConversations(true)
			})
		}
		if state.empty && state.failure == "" {
			if state.loading {
				kit.SkeletonLine().Label(d.t("loading"))
			} else {
				kit.EmptyState(d.t("no.archived.conversations"), d.t("no.archived.conversations.hint"))
			}
			return
		}
	})
	rows := func() []sidebarRow {
		d.sidebarChanged.Get()
		return buildSidebarRows(d.conversations, minute().In(time.Local))
	}
	d.conversationList = ui.List(rows, func(row sidebarRow) string { return row.Key }, func(row sidebarRow, r ui.ListRow) {
		if row.Group != "" {
			sidebarRowColumns(ui.Row().Style(s.Height(t.Metrics.ControlHeight), s.Padding(0, t.Space(3))), nil, func() {
				t.TextRole(ui.Text(d.t(row.Group)), kit.TextCaption).Style(s.SingleLine(true)).Style(s.TextColor(t.Colors.TextSecondary))
			})
			return
		}
		d.conversationRowView(d.serverConnection, func() dao.ConversationListEntry { return row.Entry }, minute, false, "")
	})
	list := d.conversationList
	panelListViewport(list.Key("archived-conversations"), 0)
	scroll := ui.NewScrollState()
	list.TrackScroll(scroll)
	ui.Effect(func() {
		d.sidebarChanged.Get()
		scroll.Y()
		scroll.MaxY()
		if d.archivedRead == nil && d.conversationError == nil && d.conversationCursor != (dao.RecordCursor[defs.ConversationID]{}) {
			_, last := list.Visible()
			if last >= len(rows())-3 {
				d.loadArchivedConversations(false)
			}
		}
	})
}

// sidebarHeaderView 绘制归档开关、搜索、显示菜单和新对话。
func (d *Desktop) sidebarHeaderView() ui.Element {
	// 1. 标题从侧栏左内边距起排，操作按钮共用右对齐线。

	t := kit.GetTheme()
	left, right := t.Space(3), t.Space(3)
	if t.Style.WorkspaceStyle == kit.WorkspaceStyleIsland {
		right = t.Metrics.TabActionInset
	}
	header := ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.Padding(0, right, 0, left), s.Gap(t.Space(1)), s.Align(s.Center))
	return header.Children(func() {
		title := func() string {
			d.sidebarChanged.Get()
			if d.archived {
				return d.t("archived")
			}
			return d.t("conversations")
		}
		titleWidth := ui.ShapeText(title(), s.Of(s.Font(t.Typography.Font), s.FontSize(t.Typography.BodySize)), 0).Width
		ui.DynamicOn(func() bool {
			return header.Size().Get().Width < titleWidth+left+right+4*(t.Metrics.TabActionSize+t.Space(1))
		}, func(compact bool) {
			t.TextRole(ui.Text(title).Style(s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(0)), kit.TextUI).Style(s.TextColor(t.Colors.Text))
			// 2. 保持归档独立，切换后安排对应分页。
			if !compact {
				toggle := kit.IconButtonWith(kit.IconArchive, d.t("archive.show"), kit.IconButtonOpt{Size: kit.IconButtonToolbar, ActiveFunc: func() bool { d.sidebarChanged.Get(); return d.archived }}).Label(func() string {
					d.sidebarChanged.Get()
					if d.archived {
						return d.t("archive.hide")
					}
					return d.t("archive.show")
				})
				toggle.OnClick(func() {
					d.toggleSidebarArchive()
				})
			}
			kit.IconButtonWith(kit.IconSearch, d.t("search.conversations"), kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: d.t("search.conversations")}).OnClick(func() {
				d.openSidebarSearch()
			})
			displayLabel := d.t("sidebar.display")
			icon := kit.IconListTree
			archiveAction := d.t("archive.show")
			if compact {
				icon = kit.IconEllipsis

			}
			d.sidebarDisplayMenu(kit.IconButtonWith(icon, displayLabel, kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: displayLabel}), archiveAction)
			kit.IconButtonWith(kit.IconPlus, d.t("new.conversation"), kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: d.t("new.conversation")}).OnClick(func() {
				d.startNewConversation()
			})
		})
	})
}

// toggleSidebarArchive 在归档与普通对话列表之间切换。
func (d *Desktop) toggleSidebarArchive() {
	defer d.sidebarChanged.Notify()
	d.archived = !d.archived
	if d.archived {
		d.loadArchivedConversations(true)
	} else {
		d.scheduleSidebarPages(false, nil, nil)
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
		d.dialogsChanged.Notify()
		return
	}
	d.closeSidebarDrawer()
	d.navigate("")
	if d.opening == nil && d.workspace.server == server && d.workspace.record.ID == conv.ID {
		d.openSessionTab(d.workspace, d.workspace.selectedPane, d.workspace.record.RootSessionID)
		return
	}
	d.beginConversationReading(server, conv.ID, conv.RootSessionID, conv)
}

// handleMenuClosed 在桌面菜单关闭后恢复编辑，打开其他弹窗时保留弹窗焦点。
// tab 为空时聚焦关闭菜单时选中的会话。
func (d *Desktop) handleMenuClosed(tab *sessionTab, open *ui.Signal[bool]) {
	// 1. 触控关闭菜单不进入编辑。
	if d.isTouchPlatform() {
		return
	}
	ui.Watch(open.Get, func(next, previous bool) {
		if !previous || next || d.isDialogOpen() {
			return
		}
		menuTab := tab
		if menuTab == nil {
			menuTab = d.getSelectedSessionTab()
		}
		if menuTab.composer != nil {
			menuTab.composer.composerHandle.Focus()
		}
	})
}

// conversationMenuItems 返回对话操作菜单：重命名、分叉、导出（仅当前对话）、归档或恢复、删除。
func (d *Desktop) conversationMenuItems(tab *sessionTab, server *serverConnection, conversation func() defs.Conversation, withExport bool) []kit.MenuItem {
	// 1. 重命名与删除只打开确认框，真正写入仍在确认之后。
	// 手测（Linux X11）：点对话行的「⋯」和在对话行上右键，菜单应出现在指针或按钮旁、不越出窗口；
	// 菜单外观跟主题（不是 GTK 原生菜单）；按上下方向键移动高亮，Enter 执行，Esc 关闭后焦点回到输入框。
	archiveLabel := d.t("archive")
	if ui.Untrack(conversation).ArchivedAt != 0 {
		archiveLabel = d.t("restore")
	}
	items := []kit.MenuItem{
		{Title: d.t("rename"), OnSelect: func() { d.requestRename(server, conversation()) }},
		{Title: d.t("fork"), OnSelect: func() { d.forkConversation(server, conversation(), "") }},
	}
	if withExport {
		items = append(items, kit.MenuItem{Title: d.t("export.markdown"), OnSelect: func() { d.exportConversation(tab, conversation()) }})
	}
	return append(items,
		kit.MenuItem{Title: archiveLabel, OnSelect: func() { d.archiveConversation(server, conversation()) }},
		kit.MenuItem{Separator: true},
		kit.MenuItem{Title: d.t("delete"), Danger: true, OnSelect: func() { d.requestDelete(server, conversation()) }},
	)
}

// requestRename 打开重命名确认框。
func (d *Desktop) requestRename(server *serverConnection, conv defs.Conversation) {
	d.confirm = confirmation{Kind: "rename", Server: server, Conversation: conv}
	d.renameText = conv.Title
	d.confirmOpen = true
	d.dialogsChanged.Notify()
}

// requestDelete 打开删除确认框，确认之后才真正删除。
func (d *Desktop) requestDelete(server *serverConnection, conv defs.Conversation) {
	d.confirm = confirmation{Kind: "delete-conversation", Server: server, Conversation: conv, Name: conversationTitle(conv)}
	d.confirmOpen = true
	d.dialogsChanged.Notify()
}

// startNewConversation 离开设置页并打开空白新对话；未保存的 Provider 原文需要确认放弃。
func (d *Desktop) startNewConversation() {
	// 1. 未保存的设置草稿先确认，确认后由确认框继续导航。
	if d.isProviderDirty() || d.isWorldDirty() {
		d.confirm = confirmation{Kind: "navigate-conversation"}
		d.confirmOpen = true
		d.dialogsChanged.Notify()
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
	d.closeSidebarDrawer()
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
		win.Update(func() {
			d.receiveServerLists(server)
			d.sidebarChanged.Notify()
			d.sidebarChanged.Notify()
			d.dialogsChanged.Notify()
		})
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

// beginConversationReading 登记服务器和阅读目标，立即显示已有工作台，首次打开等待首屏或加载反馈。
func (d *Desktop) beginConversationReading(server *serverConnection, conversationID defs.ConversationID, sessionID defs.SessionID, selected defs.Conversation) {
	defer d.navigationChanged.Notify()
	defer d.sidebarChanged.Notify()
	// 1. 保存已显示的标题，取消上一次尚未提交的请求。
	d.commitTitleEdit()
	d.readingSequence = max(d.readingSequence, d.getSelectedReadingTarget().Request) + 1
	sequence := d.readingSequence
	previousOpening := d.opening
	reuseOpening := previousOpening != nil && previousOpening.tab.workspace.server == server && previousOpening.tab.workspace.record.ID == conversationID
	d.cancelOpeningConversation(!reuseOpening)
	if previous := d.workspace.record; previous.ID != "" && previous.ID != conversationID && server == d.serverConnection {
		d.previousConversation = previous
	}
	// 2. 复用目标工作台，空白新对话直接显示草稿。
	target := readingTarget{server: server, ConversationID: conversationID, SessionID: sessionID, Request: sequence}
	rootTarget := target
	rootTarget.SessionID = selected.RootSessionID
	if server == d.serverConnection && d.workspace.record.ID != "" {
		if opened := cancelConversationReading(d.workspace); len(opened) != 0 {
			d.releaseServerSubscriptions(server, false, opened...)
		}
	}
	workspace := d.prepareConversationReading(server, conversationID, sequence)
	cached := workspace != nil
	if !cached && reuseOpening {
		workspace = previousOpening.tab.workspace
		previousOpening.tab.readingRequest = sequence
	}
	if workspace == nil {
		workspace = newDesktopConversation(rootTarget, selected)
		// 列表已经知道根会话绑定了外部 Agent 时先用上，加载中就显示品牌图标。
		if root := d.getSidebarEntry(server, conversationID).RootSession; root.ID != "" {
			workspace.sessionInfos = []runtime.SessionRuntimeInfo{{Session: root}}
		}
	}
	if conversationID == "" {
		d.opening = nil
		d.displayConversation(workspace, server)
		d.draftProbe, d.importDialog = nil, nil
		tab := workspace.getRootSessionTab()
		if !d.isTouchPlatform() {
			tab.composer.focusOnActivation()
		}
		d.loadModels(tab, target)
		return
	}
	// 已停放的草稿在目标输入框挂载前移回对应的根标签。
	tab := workspace.getRootSessionTab()
	key := draftKey{cmp.Or(server.serverID, server.profileID), conversationID}
	if draft := d.parkedDrafts[key]; draft != nil {
		tab.composer.draft = draft
		delete(d.parkedDrafts, key)
	}
	opening := &conversationOpening{tab: tab}
	if sessionID != "" && sessionID != selected.RootSessionID {
		opening.requestedSessionID = sessionID
	}
	d.opening = opening
	opening.tab.readingCtx, opening.tab.cancelReading = context.WithCancel(d.ctx)
	// 3. 先切入缓存，首次打开则在缓冲到期时更新标题和消息区。
	if cached {
		d.displayOpeningWorkspace(opening)
	} else if d.window != nil {
		ctx, stop := context.WithCancel(opening.tab.readingCtx)
		opening.stopLoading = stop
		timer := time.NewTimer(150 * time.Millisecond)
		d.tasks.Go(func() {
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			d.window.Update(func() {
				if ctx.Err() != nil || d.closed || d.opening != opening || d.readingSequence != sequence {
					return
				}
				d.showOpeningPage(opening)
				if ctx.Err() == nil {
					opening.showLoading = true
					d.navigationChanged.Notify()
				}
			})
		})
	}
	if server.clientStopped && d.window != nil {
		// 4. 在原侧栏档案上重试已经停止的客户端。
		d.connect(server)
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
		// 1. 停止旧分页，保留消息和详情直到新首屏返回。
		tab.historyPageRequest++
		tab.historyRestoring, tab.historySyncing, tab.historyLoading = false, false, false
		tab.contextLoading, tab.sessionDetailsLoading, tab.turnsLoading, tab.modelLoading = false, false, false, false
		tab.historyError, tab.readingRequest = nil, request
		if tab.composer == nil {
			tab.readingReady = false
			tab.itemCursor = 0
			if tab.displayedHistory == nil {
				tab.displayedHistory = tab.items
			}
		}
		tab.itemsChanged.Notify()
	}
	return workspace
}

// displayOpeningWorkspace 显示目标工作台并交接前台服务器。
func (d *Desktop) displayOpeningWorkspace(opening *conversationOpening) {
	// 1. 跨服时先归还旧服务器的订阅，再交接前台。
	workspace := opening.tab.workspace
	server := workspace.server
	crossServer := server != d.serverConnection
	if crossServer {
		d.releaseDisplayedConversation()
	}
	d.displayConversation(workspace, server)
	if crossServer {
		d.setServerProfile(server.profileID)
		d.installForegroundServer(server)
		d.updateServerConnections()
		if d.serverConnection == server && server.connectionState == runtimeclient.ConnectionConnected {
			d.activateForegroundServer(server)
		}
		d.savePreferencesWithToast()
	}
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
		if opening.stopLoading != nil {
			opening.stopLoading()
		}
		opening.tab.cancelReading()
		opening.tab = d.prepareConversationReading(server, key.ConversationID, opening.tab.readingRequest).getRootSessionTab()
		opening.tab.readingCtx, opening.tab.cancelReading = context.WithCancel(d.ctx)
		d.displayOpeningWorkspace(opening)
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
			d.window.Update(func() {
				defer d.navigationChanged.Notify()

				if errors.Is(err, runtimeclient.ErrClientStopped) {
					return
				}
				if errors.Is(err, runtimeclient.ErrConnectionLost) {
					// 客户端尚未登记阅读意图，连接成功后重新登记。
					if d.opening == opening && opening.tab.openDone == done {
						opening.tab.openDone = nil
						d.startOpeningSubscription(opening)
					}
					return
				}
				d.handleReadingFailed(target, err)
			})
		}
	})
}

// cancelOpeningConversation 取消准备中的首屏，并退订后台服务器上借用的阅读内容。
func (d *Desktop) cancelOpeningConversation(parkDraft bool) {
	// 1. 取消正在准备的阅读并归还其订阅。
	if opening := d.opening; opening != nil {
		// 未提交的工作台不会进入缓存；此处交还草稿及选区。
		tab := opening.tab
		if draft := tab.composer.draft; parkDraft && tab.workspace != d.workspace && draft != nil {
			if tab.composer.composerHandle.Valid() {
				start, end := tab.composer.composerSelection()
				draft.resumeSelection = &[2]int{start, end}
			}
			server := tab.workspace.server
			key := draftKey{cmp.Or(server.serverID, server.profileID), tab.workspace.record.ID}
			d.parkedDrafts[key] = draft
			tab.composer.draft = nil
		}
		if opening.stopLoading != nil {
			opening.stopLoading()
		}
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
	tab.displayedHistory = nil
	tab.historySyncing = false
	tab.historyPageRequest++
	tab.historyPageSeams = nil
	tab.itemCursor = 0
	tab.historyError = nil
	tab.historyLoading = false
	tab.contextLoading = false
	tab.sessionDetailsLoading = false
	tab.turnsLoading = false
	tab.contextUsage = nil
	tab.sessionDetails = nil
	tab.turnIDs = nil
	tab.turnCursor = dao.RecordCursor[defs.TurnID]{}
	tab.turnRecordsError, tab.turnListError, tab.contextUsageError, tab.sessionDetailsError = nil, nil, nil, nil
	tab.readErrorsChanged.Notify()
	tab.inspectedItem = ""
	tab.inspectedJSONTab, tab.contextPage = 0, contextUsagePage
	tab.inspectionChanged.Notify()
	tab.messageList = nil
	tab.messageMenuItem = viewItem{}
}

// handleReadingFailed 将打开请求或订阅返回的错误保留在当前聊天区，直到用户重新打开。
func (d *Desktop) handleReadingFailed(target readingTarget, err error) {
	defer d.navigationChanged.Notify()
	defer d.sidebarChanged.Notify()
	if d.closed {
		return
	}
	if opening := d.opening; opening != nil {
		if opening.tab.readingRequest == target.Request && opening.tab.workspace.server == target.server {
			d.cancelOpeningConversation(false)
			tab := opening.tab
			if tab.workspace == d.workspace {
				tab.readingReady, tab.historyLoading, tab.historySyncing = false, false, false
				tab.historyError = err
				tab.itemsChanged.Notify()
				tab.optionsChanged.Notify()
				return
			}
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

// loadOpeningPage 在订阅快照到达后读取最近一页历史。
func (d *Desktop) loadOpeningPage(opening *conversationOpening) {
	// 1. 只请求本次订阅的尾页。
	ctx, target, client := opening.tab.readingCtx, opening.tab.getReadingTarget(), opening.tab.workspace.server.client
	result := make(chan conversationFirstPage, 1)
	opening.firstPage = result
	d.tasks.Go(func() {
		history, err := client.ListItems(ctx, &runtimeclient.ListItemsRequest{ConversationID: target.ConversationID, SessionID: target.SessionID, Limit: 50, Order: storage.DirectionDesc})
		if ctx.Err() != nil {
			return
		}
		// 2. 在窗口线程提交仍属于本次打开的尾页。
		result <- conversationFirstPage{history: history, historyErr: err}
		d.window.Update(func() {
			if d.opening == opening && opening.firstPage == result && opening.tab.readingRequest == target.Request && ctx.Err() == nil {
				d.showOpeningPage(opening)
			}
		})
	})
}

// showOpeningPage 在绘制前接收当前目标的首屏结果，合并订阅期间的变化并替换阅读区域。
func (d *Desktop) showOpeningPage(opening *conversationOpening) {
	// 1. 就绪之前保留原页面，已失效的请求不再参与绘制。
	server := opening.tab.workspace.server
	if opening.openError != nil {
		return
	}
	var page conversationFirstPage
	select {
	case page = <-opening.firstPage:
	default:
		return
	}
	if opening.stopLoading != nil {
		opening.stopLoading()
	}
	if page.historyErr != nil {
		d.handleReadingFailed(opening.tab.getReadingTarget(), page.historyErr)
		return
	}
	opening.tab.mergeSavedItems(page.history.Items, false)
	opening.tab.displayedHistory = nil
	opening.tab.rebuildTrajectory()
	opening.tab.historyPageSeams = nil
	defer opening.tab.itemsChanged.Notify()
	defer opening.tab.optionsChanged.Notify()
	defer d.sidebarChanged.Notify()
	// 2. 首次进入恢复布局，并把最后一次提问定位到消息区顶部。
	workspace := opening.tab.workspace
	if d.openedConversations[draftKey{cmp.Or(server.serverID, server.profileID), workspace.record.ID}] == nil {
		if saved, ok := d.preferences.ConversationLayouts[server.serverID][workspace.record.ID]; ok {
			d.restoreLayout(workspace, saved)
		}
		tab := opening.tab
		if tab.pinnedTurn == "" && tab.messageReading == nil {
			for _, view := range slices.Backward(tab.items) {
				if isUserMessage(view.Item) {
					tab.pinnedTurn, tab.pinRequested = string(view.Item.ID), true
					break
				}
			}
		}
	}
	opening.tab.readingReady, opening.tab.historyRestoring, opening.tab.historyLoading = true, false, false
	opening.tab.itemCursor, opening.tab.historyError = page.history.NextCursor, nil
	if d.workspace != workspace {
		d.displayOpeningWorkspace(opening)
	}
	d.opening = nil
	d.navigationChanged.Notify()
	opening.tab.externalMoreOpen.Set(false)
	d.draftProbe, d.importDialog = nil, nil
	delete(d.unreadConversations, opening.tab.workspace.record.ID)
	// 桌面端仍在对话页时，首屏交给当前主标签编辑。
	if d.page == "" && !d.isTouchPlatform() && opening.requestedSessionID == "" && workspace.selectedPane.getSelectedTab() == opening.tab {
		opening.tab.composer.focusOnActivation()
	}
	// 3. 回到已打开过的工作区时，子会话重新读取内容。
	for tab := range d.workspace.sessionTabs {
		if tab != opening.tab {
			d.subscribeSessionTab(tab)
		}
	}
	if id := opening.requestedSessionID; id != "" && id != opening.tab.sessionID {
		opening.requestedSessionID = ""
		d.openSessionTab(d.workspace, d.workspace.selectedPane, id)
	}
	// 4. 历史已提交，补齐轮次与模型。
	d.loadVisibleTurns(opening.tab)
	d.loadModels(opening.tab, opening.tab.getReadingTarget())
}

// loadHistory 倒序读取最近一页或当前游标之前的一页。
func (d *Desktop) loadHistory(tab *sessionTab) {
	// 1. 一次只请求一页，失败可重试同一游标。
	client := tab.workspace.server.client
	if tab.historySyncing || tab.historyLoading || client == nil || !tab.readingReady {
		return
	}
	tab.historyLoading = true
	tab.historyError = nil
	tab.itemsChanged.Notify()
	ctx, target, cursor := tab.readingCtx, tab.getReadingTarget(), tab.itemCursor
	pageRequest := tab.historyPageRequest
	win := d.window
	d.tasks.Go(func() {
		page, err := client.ListItems(ctx, &runtimeclient.ListItemsRequest{ConversationID: target.ConversationID, SessionID: target.SessionID, Cursor: cursor, Limit: 50, Order: storage.DirectionDesc})
		win.Update(func() {
			if pageRequest == tab.historyPageRequest {
				d.handleHistoryPage(tab, target, page, err)
			}
		})
	})
}

// handleHistoryPage 仅接收当前历史库的分页结果，保留请求发出后收到的实时条目。
func (d *Desktop) handleHistoryPage(tab *sessionTab, target readingTarget, page runtimeclient.ListItemsResult, err error) {
	// 1. 接收当前阅读目标的分页结果。
	if d.closed || tab.getReadingTarget() != target || !tab.readingReady || tab.historySyncing {
		return
	}
	defer tab.itemsChanged.Notify()
	tab.historyLoading = false
	tab.historyError = err
	if err != nil {
		return
	}
	if tab.displayedHistory != nil {
		tab.historyPageSeams = nil
	}
	tab.displayedHistory = nil
	// 2. 向前翻页后记录原页首，再加载可见轮次。
	var previousFirstItemID defs.ItemID
	if tab.itemCursor != 0 && len(tab.items) > 0 {
		previousFirstItemID = tab.items[0].Item.ID
	}
	tab.mergeSavedItems(page.Items, false)
	tab.rebuildTrajectory()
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
	if realtime && len(items) == 1 && items[0].Item != nil && items[0].Ordinal != 0 {
		logged := items[0]
		saved := sort.Search(len(tab.items), func(i int) bool { return tab.items[i].Ordinal == 0 })
		if saved == 0 || tab.items[saved-1].Ordinal < logged.Ordinal {
			view := viewItem{Item: logged.Item.Clone(), Ordinal: logged.Ordinal}
			for i := saved; i < len(tab.items); i++ {
				draft := tab.items[i]
				if draft.Item.ID == logged.Item.ID || logged.Item.HookRun != nil && draft.Item.HookRun != nil && draft.Item.HookRun.ID == logged.Item.HookRun.ID {
					view.reasoningDuration = draft.reasoningDuration
					tab.items = slices.Delete(tab.items, i, i+1)
					break
				}
			}
			tab.items = slices.Insert(tab.items, saved, view)
			tab.refreshTrajectoryTail(saved)
			return
		}
	}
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
		if found < 0 {
			tab.items = append(tab.items, view)
		} else {
			view.reasoningDuration = tab.items[found].reasoningDuration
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
	if realtime {
		tab.rebuildTrajectory()
	}
}

// mergeStreamingItem 保留真实 Item 身份与生成位置。
func (tab *sessionTab) mergeStreamingItem(item *defs.Item, index int) {
	// 1. 已保存记录不被迟到草稿覆盖。
	if item == nil {
		return
	}
	// 同步可能带回已结束但尚未写入历史的思考。
	streaming := true
	if reasoning := item.Reasoning; item.Kind == defs.ItemReasoning && reasoning != nil {
		streaming = reasoning.Status != defs.ReasoningCompleted && reasoning.Status != defs.ReasoningInterrupted
	}
	for i := range tab.items {
		if tab.items[i].Item.ID == item.ID {
			if tab.items[i].Ordinal == 0 {
				tab.items[i].Item = item.Clone()
				tab.items[i].Streaming = streaming
			}
			return
		}
	}
	view := viewItem{Item: item.Clone(), ItemIndex: index, Streaming: streaming}
	if item.ToolCall != nil {
		view.toolArgumentsChanged = ui.NewSignal(struct{}{})
	}
	tab.items = append(tab.items, view)
}

// applyItemChange 将原始增量交给 Agent 已有转换逻辑。
func (tab *sessionTab) applyItemChange(event *runtimeclient.ItemChanged) {
	// 1. 完整事件替换原条目，增量只修改对应 Turn 和位置。
	if event.Item != nil {
		oldLen := len(tab.items)
		tab.mergeStreamingItem(event.Item, event.ItemIndex)
		for i := len(tab.items) - 1; i >= 0 && tab.items[i].Ordinal == 0; i-- {
			v := &tab.items[i]
			if v.Item.ID != event.Item.ID {
				continue
			}
			switch event.Type {
			case agent.AgentEventItemStarted:
				if event.Item.Reasoning != nil && v.Ordinal == 0 {
					v.reasoningStarted = time.Now()
				}
			case agent.AgentEventItemCompleted, agent.AgentEventItemInterrupted:
				v.Streaming = false
				if event.Type == agent.AgentEventItemCompleted && !v.reasoningStarted.IsZero() {
					v.reasoningDuration = time.Since(v.reasoningStarted)
				}
				v.reasoningStarted = time.Time{}
			}
			if tr := tab.trajectory; tr != nil && tab.displayedHistory == nil {
				if i == oldLen && v.Item.ToolResult == nil {
					tr.appendItems(tab.items[i:], i)
				} else {
					tab.refreshTrajectoryTail(i)
				}
			}
			break
		}
		return
	}
	if event.Type == agent.AgentEventItemInterrupted {
		for i := len(tab.items) - 1; i >= 0 && tab.items[i].Ordinal == 0; i-- {
			if v := tab.items[i]; v.Item.TurnID == event.TurnID && v.ItemIndex == event.ItemIndex {
				tab.items = slices.Delete(tab.items, i, i+1)
				// 删除后尾项可能属于另一轮，重建时从被删除那轮开始。
				if tr := tab.trajectory; tr != nil && tab.displayedHistory == nil {
					if turn := tr.turns[v.Item.TurnID]; turn != nil {
						tab.refreshTrajectoryTurn(turn)
					}
				}
				break
			}
		}
		return
	}
	for i := len(tab.items) - 1; i >= 0 && tab.items[i].Ordinal == 0; i-- {
		view := &tab.items[i]
		if view.Item.TurnID == event.TurnID && view.ItemIndex == event.ItemIndex {
			if event.Delta != nil {
				agent.ApplyItemDelta(view.Item, event.Delta)
				tab.updateTrajectoryItem(*view)
				if view.toolArgumentsChanged != nil {
					view.toolArgumentsChanged.Notify()
				} else {
					view.revision++
				}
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
	if len(ids) == 0 || tab.workspace.server.client == nil {
		return
	}
	target, client, ctx := tab.getReadingTarget(), tab.workspace.server.client, cmp.Or(tab.readingCtx, d.ctx)
	d.tasks.Go(func() {
		turns, err := client.GetTurns(ctx, &runtimeclient.GetTurnsRequest{ConversationID: target.ConversationID, SessionID: target.SessionID, TurnIDs: ids})
		d.window.Update(func() {
			if d.closed || tab.getReadingTarget() != target || ctx.Err() != nil {
				return
			}
			defer tab.itemsChanged.Notify()
			tab.turnRecordsError = err
			tab.readErrorsChanged.Notify()
			for _, turn := range turns {
				if newer, ok := tab.turns[turn.ID]; ok && newer.Status != defs.TurnStatusRunning {
					turn.Status, turn.Error = newer.Status, newer.Error
				}
				tab.turns[turn.ID] = turn
			}
		})
	})
}

// conversationView 绘制对话的整棵分屏树。
func (d *Desktop) conversationView() {
	// 1. 显示的对话换了才重建分屏树，首屏就绪时保留标签和标题。
	ui.DynamicOn(d.getVisibleConversation, func(conversation *desktopConversation) {
		d.paneView(conversation, conversation.layout)
		// 2. 移动端评论卡与分屏树同寿命，切换标签不卸载。
		if d.isTouchPlatform() {
			d.referenceComposer(conversation)
		}
	})
}

// getVisibleConversation 返回中间区正在显示的对话，包括正在打开的目标。
func (d *Desktop) getVisibleConversation() *desktopConversation {
	d.navigationChanged.Get()
	if open := d.getVisibleConversationOpening(); open != nil {
		return open.tab.workspace
	}
	return d.workspace
}

// isConversationOpening 中间区显示的这个对话是否还没读到首屏？读取失败时也算。
func (d *Desktop) isConversationOpening(conversation *desktopConversation) bool {
	d.navigationChanged.Get()
	open := d.getVisibleConversationOpening()
	return open != nil && open.tab.workspace == conversation
}

// getVisibleConversationOpening 返回已经占用中央阅读区的打开请求。
func (d *Desktop) getVisibleConversationOpening() *conversationOpening {
	// 1. 缓存工作台一直显示自己的内容；首次打开超过缓冲或失败时替换正文。
	if open := d.opening; open != nil && d.workspace != open.tab.workspace && (open.showLoading || open.openError != nil || d.workspace.record.ID == "") {
		return open
	}
	return nil
}

// conversationOpeningView 显示首次读取的骨架或原位错误和重试。
func (d *Desktop) conversationOpeningView(opening *conversationOpening) {
	// 1. 失败时直接重试原服务器与会话。
	if err := opening.openError; err != nil {
		conv := opening.tab.workspace.record
		message := fmt.Sprintf(d.t("conversation.openFailed"), conversationTitle(conv)) + "\n" + err.Error()
		kit.LoadingState(message, kit.LoadingStateOpt{RetryLabel: d.t("retry"), OnRetry: func() {
			d.beginConversationReading(opening.tab.workspace.server, conv.ID, opening.requestedSessionID, conv)
			// 重试时中间区已经停在这个对话上，直接显示骨架，不再等缓冲时间。
			d.opening.showLoading = true
		}})
		return
	}
	// 2. 按消息列的位置显示正文占位。
	kit.ConversationSkeleton().Label(d.t("loading.history"))
}

// sessionTabTitle 绘制对话标题或子会话的面包屑。
func (d *Desktop) sessionTabTitle(tab *sessionTab) {
	ui.Dynamic(func() {
		tab.workspace.tabListChanged.Get()
		d.navigationChanged.Get()

		// 1. 主会话的标题可行内编辑，子会话的面包屑可导航。
		if d.isReadingChildSession(tab) {
			d.sessionCrumbsView(tab)
		} else {
			d.conversationTitleView(tab)
		}
	})
}

// sessionTabActions 绘制会话及对话可用的操作。
func (d *Desktop) sessionTabActions(tab *sessionTab) {
	// 1. 外部绑定或转出状态变化时刷新工具栏动作。
	type sessionActionsKey struct {
		external *defs.ExternalSession
		detached defs.ConversationID
	}
	ui.DynamicOn(func() sessionActionsKey {
		tab.optionsChanged.Get()
		record := tab.getSessionInfo().Session
		return sessionActionsKey{record.External, record.DetachedConversationID}
	}, func(_ sessionActionsKey) {
		reload, detach := d.externalSessionActions(tab, tab.getSessionInfo().Session)
		label := d.t("session.actions")
		var menu []kit.MenuItem
		if reload != nil {
			menu = append(menu, *reload)
		}
		if detach != nil {
			kit.IconButtonWith(detach.Icon, detach.Title, kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: detach.Title}).Disabled(detach.Disabled).OnClick(func() {
				detach.OnSelect()
			})
		}
		// 2. 主会话菜单还包含整条对话的操作。
		if !d.isReadingChildSession(tab) && tab.workspace.record.ID != "" {
			label = d.t("conversation.actions")
			if reload != nil {
				menu[0].Icon = nil
			}
			menu = append(menu, d.conversationMenuItems(tab, tab.workspace.server, func() defs.Conversation { return tab.workspace.record }, true)...)
		}
		if len(menu) > 0 {
			trigger := kit.IconButtonWith(kit.IconEllipsis, label, kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: label})
			trigger.Disabled(func() bool { return d.isConversationOpening(tab.workspace) })
			closed := kit.MenuButton(trigger, menu)
			d.handleMenuClosed(tab, closed)
		}
	})
}

// sessionTabView 绘制指定会话的阅读内容和主会话的输入区。
func (d *Desktop) sessionTabView(tab *sessionTab) {
	// 1. 阅读区占用输入框以上的剩余空间，包括没有正文可画的错误状态。
	var body ui.Element
	reading := func(composerInset func() float32) {
		body = ui.Column().Key("session-body").Style(s.Grow(1), s.MinHeight(0))
		body.Children(func() {
			if tab.workspace.record.ID != "" {
				type openingBody struct {
					opening *conversationOpening
					failed  bool
				}
				ui.DynamicOn(func() openingBody {
					d.navigationChanged.Get()
					if open := d.getVisibleConversationOpening(); open != nil && open.tab == tab {
						return openingBody{open, open.openError != nil}
					}
					return openingBody{}
				}, func(state openingBody) {
					if state.opening != nil {
						opening := ui.Column().Style(s.Grow(1), s.MinHeight(0))
						d.preferences.Workspace.TrackSideSheetSwipe(opening)
						opening.Children(func() { d.conversationOpeningView(state.opening) })
						return
					}
					ui.DynamicOn(tab.trajectoryMode.Get, func(trajectory bool) {
						if trajectory {
							d.trajectoryView(tab, composerInset)
							return
						}
						messages := ui.Column().Style(s.Grow(1), s.MinHeight(0))
						d.preferences.Workspace.TrackSideSheetSwipe(messages)
						messages.Children(func() { d.itemsView(tab, composerInset) })
					})
				})
				return
			}
			d.preferences.Workspace.TrackSideSheetSwipe(body)
			ui.DynamicOn(func() string {
				d.navigationChanged.Get()
				d.connectionChanged.Get()
				tab.optionsChanged.Get()
				if d.isProviderMissing(tab) {
					return "provider"
				}
				return "welcome"
			}, func(_ string) {
				d.newConversationEmptyView(tab)
			})
		})
	}
	// 抽屉挂在会话而非轨迹分支，返回时仍能带原内容滑出。
	kit.TrajectoryDetailsDrawer(&tab.trajectoryReading.detailsOpen, func() float32 { return body.Size().Get().Width }, d.t("trajectory.title"), func() { d.trajectoryDetails(tab) })

	// 2. 子会话只提供会话设置，不创建主会话的输入草稿。
	if !d.isReadingChildSession(tab) {
		kit.ConversationStage(reading, func(availableHeight func() float32) { d.composerView(tab, availableHeight) })
		return
	}
	reading(nil)
	sheet := ui.NewSignal(false)
	// 组件形态选择：触控面板独立于会随通知重绘的触发器。
	if d.isTouchPlatform() {
		kit.BottomSheet(sheet, d.t("model"), func() { d.modelOptionsContent(tab, sheet) })
	}
	size := body.Size()
	narrow := ui.NewMemo(func() bool { w := size.Get().Width; return w > 0 && w < composerFoldWidth })
	ui.DynamicOn(func() sessionControlKey {
		k := d.getSessionControlKey(tab)
		k.narrow = narrow.Get()
		return k
	}, func(k sessionControlKey) {
		info := tab.getSessionInfo()
		if info.Session.AgentName == "" || info.Session.DetachedConversationID != "" {
			sheet.Set(false)
			return
		}
		t := kit.GetTheme()
		m := t.Metrics
		ui.Row().Style(s.Justify(s.Center), s.NoShrink(true), s.Padding(t.Space(2), m.MessageInset)).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.MaxWidth(m.MessageMaxWidth)).Children(func() {
				d.sessionControls(tab, k.narrow, sheet)
			})
		})
	})
}

// newConversationEmptyView 绘制新对话的空状态，居中在对话区；连上服务但没有任何模型时改成引导添加模型服务，带「添加模型服务」主按钮。
func (d *Desktop) newConversationEmptyView(tab *sessionTab) {
	// 组件形态选择：触控欢迎页提供可点按的建议。
	if d.isTouchPlatform() {
		d.touchWelcome(tab)
		return
	}
	// 1. 没有模型服务：标题、说明和主按钮。
	if d.isProviderMissing(tab) {
		kit.EmptyStateWith(d.t("error.no.model"), d.t("onboarding.detail"), kit.EmptyStateOpt{ActionLabel: d.t("onboarding.add"), OnAction: d.openProviderOnboarding})
		return
	}
	// 2. 其余情况只显示提示和说明。
	kit.EmptyState(d.t("what.would.you.like.to.work.on"), d.t("no.conversations.hint"))
}

// isProviderMissing 是否已连上本机服务、并确认没有任何可用的模型？
func (d *Desktop) isProviderMissing(tab *sessionTab) bool {
	return d.connectionState == runtimeclient.ConnectionConnected && tab.modelsLoaded && len(tab.models.Models) == 0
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
func (d *Desktop) conversationTitleView(tab *sessionTab) {
	// 1. 首屏未就绪时，空工作台只显示新对话或所选对话的标题。

	t := kit.GetTheme()
	font := cmp.Or(d.preferences.TitleFont, t.Typography.Font)
	if tab.workspace.record.ID == "" {
		title := d.t("new.conversation")

		t.TextRole(ui.Text(title), kit.TextUI).Style(s.Font(font)).Style(s.SingleLine(true)).Style(s.Grow(1))
		return
	}
	// 2. 在工具栏内编辑标题。
	if d.titleEditingID == tab.workspace.record.ID {
		d.titleEditor(tab)
		return
	}
	// 3. 点击标题进入编辑，被截断时提示完整标题。
	title := conversationTitle(tab.workspace.record)
	opening := d.isConversationOpening(tab.workspace)
	button := paneCrumbButton(title).Disabled(opening).DimDisabled(false)
	var titleText ui.Element
	button.Children(func() {
		if agent := d.getExternalAgent(tab); agent != nil {
			ui.Icon(agentBrandIcon(agent.Icon)).Style(s.Width(kit.IconSizeLarge), s.Height(kit.IconSizeLarge), s.NoShrink(true))
		}
		titleText = t.TextRole(ui.Text(title), kit.TextUI).Style(s.Font(font)).Style(s.SingleLine(true)).Style(s.Ellipsis("…")).Style(s.Shrink(1)).Style(s.MinWidth(0))
	})
	if !opening {
		kit.TooltipWith(button, kit.TooltipOpt{DynamicText: func() string {
			hint := d.t("rename.conversation")
			if titleText.Truncated().Get() {
				return title + "\n" + hint
			}
			return hint
		}})
		button.OnClick(func() {
			d.startTitleEdit(tab.workspace.record)
		})
	}
	ui.Spacer()
}

// startTitleEdit 打开标题编辑框并请求焦点。
func (d *Desktop) startTitleEdit(conversation defs.Conversation) {
	defer d.workspace.tabListChanged.Notify()
	defer d.sidebarChanged.Notify()
	// 1. 使用对话原始标题开始编辑。
	d.titleEditingID, d.titleDraft = conversation.ID, conversation.Title
	d.titleFocusRequested, d.titleWasFocused = true, false
}

// titleEditor 绘制标签和工具栏共用的标题输入框。
func (d *Desktop) titleEditor(tab *sessionTab) {
	// 1. 回车或失焦提交，Esc 取消。
	role := kit.InputRoleField
	if kit.GetTheme().Style.WorkspaceStyle == kit.WorkspaceStyleIsland {
		role = kit.InputRoleEmbedded
	}
	value := ui.NewSignal(d.titleDraft)
	input := kit.TextInputWith(value, kit.InputOpt{Role: role})
	input.OnChange(func() { d.titleDraft = value.Peek() })
	input.Label(d.t("rename.conversation")).Style(s.Grow(1), s.MinWidth(0))
	input.OnTextKey(func(k ui.TextKey) bool {
		switch {
		case k.Key == ui.KeyEnter && k.Mods == 0:
			d.titleDraft = k.Text()
			d.commitTitleEdit()
			if !d.isTouchPlatform() {
				tab.composer.composerHandle.Focus()
			}
			return true
		case k.Key == ui.KeyEscape && k.Mods == 0:
			d.titleEditingID = ""
			tab.workspace.tabListChanged.Notify()
			if !d.isTouchPlatform() {
				tab.composer.composerHandle.Focus()
			}
			return true
		}
		return false
	})
	if d.titleFocusRequested {
		d.titleFocusRequested = false
		input.AutoFocus()
	}
	input.OnFocus(func(focused bool) {
		if !focused && d.titleEditingID == tab.workspace.record.ID {
			d.commitTitleEdit()
		}
	})
}

// commitTitleEdit 结束行内改名：标题有改动且不为空时保存。
func (d *Desktop) commitTitleEdit() {
	defer d.workspace.tabListChanged.Notify()
	defer d.sidebarChanged.Notify()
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
			defer d.workspace.tabListChanged.Notify()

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
func (d *Desktop) sessionCrumbsView(tab *sessionTab) {
	// 1. 子 Agent 订阅还没到时，先显示主 Agent 加当前 Session ID。
	t := kit.GetTheme()
	rootName := d.t("root.session")
	crumbs := getSessionCrumbs(tab.workspace.sessionInfos, tab.workspace.record.RootSessionID, tab.sessionID, rootName)
	if len(crumbs) == 0 {
		crumbs = []sessionCrumb{{SessionID: tab.workspace.record.RootSessionID, Name: rootName}, {SessionID: tab.sessionID, Name: string(tab.sessionID)}}
	}
	// 2. 每级都可点；标题使用工具栏正文样式。
	ui.Row().Key("session-crumbs").Style(s.Grow(1), s.MinWidth(0), s.Gap(t.Space(1)), s.Align(s.Center)).Children(func() {
		for index, crumb := range crumbs {
			last := index == len(crumbs)-1
			button := paneCrumbButton(crumb.Name)
			button.Children(func() {
				if last {
					if agent := d.getExternalAgent(tab); agent != nil {
						ui.Icon(agentBrandIcon(agent.Icon)).Style(s.Width(kit.IconSizeLarge), s.Height(kit.IconSizeLarge), s.NoShrink(true))
					}
				}
				t.TextRole(ui.Text(crumb.Name), kit.TextUI).Style(s.SingleLine(true)).Style(s.Ellipsis("…")).Style(s.Shrink(1)).Style(s.MinWidth(0))
			})
			kit.Tooltip(button, crumb.Name)
			button.OnClick(func() {
				pane, _ := tab.workspace.getSessionPane(tab.sessionID)
				d.openSessionTab(tab.workspace, pane, crumb.SessionID)
			})
			if !last {
				ui.Icon(kit.IconChevronRight).Style(s.Width(kit.IconSizeSmall), s.Height(kit.IconSizeSmall), s.NoShrink(true), s.TextColor(t.Colors.TextTertiary))
			}
		}
	})
}

// loadModels 按真实 Agent 查询模型目录，不发送空 Agent 的目标请求。
func (d *Desktop) loadModels(tab *sessionTab, target readingTarget) {
	// 1. 读取原目标 Agent 名称。
	client := target.server.client
	if client == nil {
		return
	}
	params := tab.getModelCatalogRequest()
	if target.ConversationID == "" {
		params = runtime.ListModelsRequest{AgentName: d.newAgent, ExecutorID: d.newExecutor, Cwd: d.newDirectory}
		d.draftCatalogLocation = runtime.ExternalAgentLocation{AgentName: d.newAgent, ExecutorID: d.newExecutor, Cwd: d.newDirectory}
	}
	if params.AgentName == "" {
		tab.models, tab.modelError = runtime.ModelList{}, nil
		return
	}
	// 2. 保留现有目录，原位接收失败或更新。
	tab.modelRequest++
	sequence := tab.modelRequest
	tab.modelLoading = !tab.modelsLoaded
	tab.optionsChanged.Notify()
	server, foreground := target.server, d.foregroundRequest
	ctx := cmp.Or(tab.readingCtx, d.foregroundCtx, d.ctx)
	d.tasks.Go(func() {
		models, err := client.ListModels(ctx, &params)
		d.window.Update(func() {
			defer tab.optionsChanged.Notify()

			if !d.isForegroundServerRequest(server, foreground) || sequence != tab.modelRequest || tab.readingRequest != target.Request || ctx.Err() != nil {
				return
			}
			if target.ConversationID == "" && d.newAgent != params.AgentName {
				return
			}
			tab.modelLoading, tab.modelError = false, err
			if err != nil {
				return
			}
			tab.models, tab.modelsLoaded = models, true
		})
	})
}

// composerFoldWidth 是输入区的折叠阈值：窄于此宽度时模型与选项在同一面板展示。
const composerFoldWidth float32 = 480

// sessionControls 绘制上下文、模型和推理强度控件，窄栏合并模型与推理强度。
func (d *Desktop) sessionControls(tab *sessionTab, narrow bool, sheet *ui.Signal[bool]) {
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
	ready := d.connectionState == runtimeclient.ConnectionConnected && !tab.modelLoading
	if tab.workspace.record.ID != "" {
		ready = ready && tab.readingReady
	}
	// 2. 窄屏合并模型和生效的推理强度。
	gap := kit.GetTheme().Metrics.ComposerGap

	ui.Row().Key("model-controls").Style(s.Shrink(1), s.MinWidth(0), s.Overflow(s.ClipX), s.Gap(gap), s.Align(s.Center)).Children(func() {
		// 组件形态选择：桌面输入栏保留上下文圆环。
		if !narrow && !d.isTouchPlatform() && tab.workspace.record.ID != "" && tab.composer != nil {
			d.contextRingView(tab, info)
		}
		if narrow {
			t := kit.GetTheme()
			icon := func() *ui.SVG {
				tab.optionsChanged.Get()
				if external := d.getExternalAgent(tab); external != nil {
					return agentBrandIcon(external.Icon)
				}
				return nil
			}
			label := func() string {
				tab.optionsChanged.Get()
				model, _ := d.getModelSelection(tab)
				external := d.getExternalAgent(tab)
				if external == nil && model == "" && tab.models.AgentDefaultModel.ProviderID != "" {
					model = tab.models.AgentDefaultModel.String()
				}
				if model == "" {
					if !ready {
						return d.t("model")
					}
					return d.t("mobile.auto")
				}
				for _, choice := range d.getModelChoices(tab, true) {
					if choice.Model.Ref.String() == model {
						return cmp.Or(choice.Model.DisplayName, choice.Model.Ref.ModelID)
					}
				}
				if ref, err := defs.ParseModelRef(model); err == nil {
					return ref.ModelID
				}
				return model
			}
			button := kit.ComposerChoiceButton(icon, d.t("model"), label, func() string {
				tab.optionsChanged.Get()
				if d.getExternalAgent(tab) != nil {
					if opts := tab.externalOptions; opts != nil && opts.Thought != nil {
						return d.getExternalOptionValue(tab, opts.Thought)
					}
					return ""
				}
				model, requested := d.getModelSelection(tab)
				if definition := getSelectedModelDefinition(tab.models, model); definition != nil {
					return definition.GetReasoningEffort(requested)
				}
				return ""
			}).Expanded(sheet).Disabled(!ready || tab.agentSwitching).OnClick(func() { sheet.Set(!sheet.Peek()) })
			// 组件形态选择：桌面窄分栏的选项浮层贴着模型按钮打开。
			if !d.isTouchPlatform() {
				kit.Popover(button, sheet, func(panel ui.Element, _ *ui.Signal[ui.Element]) {
					panel.Children(func() {
						size := ui.Current().Size()
						ui.ScrollView().Style(s.MaxHeight(func() float32 { return size.Get().Height / 2 }), s.MinWidth(t.Space(48))).Children(func() { d.modelOptionsContent(tab, sheet) })
					})
				})
			}
			return
		}
		// 3. 宽屏分别选择模型与推理强度。
		getModelValue := func() string {
			tab.optionsChanged.Get()
			return d.getModelChoiceKey(tab)
		}
		modelValue := ui.NewSignal(ui.Untrack(getModelValue))
		ui.Watch(getModelValue, func(v, _ string) { modelValue.Set(v) })
		options, choices := getModelOptions(d.getModelChoices(tab, info.ActiveTurnID != ""))
		const retryCatalog = "retry-model-catalog"
		modelFailed := len(options) == 0 && tab.modelError != nil
		if modelFailed {
			options = []kit.SelectOption{{Value: retryCatalog, Label: d.t("retry"), Description: tab.modelError.Error(), Icon: kit.IconRefresh}}
		}
		selectOpt := kit.SelectOpt{Options: options, Label: d.t("model"), Placeholder: d.t("model"), Searchable: !modelFailed,
			SearchPlaceholder: d.t("filter.provider.model"), EmptyText: d.t("no.matching.models"), Disabled: func() bool { return !ready || tab.agentSwitching },
			FallbackLabel: func(string) string {
				model, _ := d.getModelSelection(tab)
				if ref, err := defs.ParseModelRef(model); err == nil {
					return ref.ModelID
				}
				return model
			},
		}
		if agent != nil {
			selectOpt.TriggerIcon = agentBrandIcon(agent.Icon)
		}
		modelSelect := kit.Select(modelValue, selectOpt)
		kit.StylePillButton(modelSelect)
		kit.TooltipWith(modelSelect, kit.TooltipOpt{DynamicText: func() string {
			d.connectionChanged.Get()
			if ready {
				modelValue.Get()
				model, _ := d.getModelSelection(tab)
				if model == "" && tab.models.AgentDefaultModel != (defs.ModelRef{}) {
					model = tab.models.AgentDefaultModel.String()
				}
				return getModelTooltip(tab.models.Models, model, d.t("agent.default"))
			}
			if d.connectionError != nil {
				return d.getConnectionTooltip()
			}
			if d.connectionState != runtimeclient.ConnectionConnected {
				return d.t("connecting")
			}
			return d.t("loading")
		}})
		modelSelect.OnChange(func() {
			_, effort := d.getModelSelection(tab)
			model := getModelValue()
			next := modelValue.Peek()
			modelValue.Set(model)
			if next == retryCatalog {
				d.loadModels(tab, tab.getReadingTarget())
				return
			}
			if choice, ok := choices[next]; ok && next != model {
				d.selectModelOrAgent(tab, choice, effort)
				tab.optionsChanged.Notify()
			}
		})
		if agent != nil {
			d.externalSessionControls(tab, agent, ready)
		} else {
			ui.DynamicOn(func() *defs.ModelDefinition {
				tab.optionsChanged.Get()
				model, _ := d.getModelSelection(tab)
				return getSelectedModelDefinition(tab.models, model)
			}, func(definition *defs.ModelDefinition) {
				if definition == nil || len(definition.ReasoningEfforts) == 0 {
					return
				}
				value := d.modelEffortValue(tab, definition)
				isDraft := tab.workspace.record.ID == ""
				automatic := kit.SelectOption{Label: d.t("automatic"), Disabled: !isDraft && definition.DefaultReasoningEffort == ""}
				options := append([]kit.SelectOption{automatic}, getModelEffortOptions(definition)...)
				kit.StylePillButton(kit.Select(value, kit.SelectOpt{
					Options: options, Label: d.t("reasoning.effort"),
					Disabled: func() bool { return !ready || tab.agentSwitching },
				})).Style(s.NoShrink(true)).OnChange(func() {
					// 4. 草稿保留原模型引用；已有会话改回自动时提交模型声明的默认档位。
					effort := value.Peek()
					model := definition.Ref.String()
					if isDraft {
						model, _ = d.getModelSelection(tab)
					} else if effort == "" {
						effort = definition.DefaultReasoningEffort
					}
					value.Set(definition.GetReasoningEffort(effort))
					d.setModelSelection(tab, model, effort)
					tab.optionsChanged.Notify()
				})
			})
		}
		if agent != nil && tab.workspace.record.ID == "" {
			kit.IconButtonTip(kit.IconDownload, d.t("import.session")).OnClick(func() { d.openSessionImport(agent); d.dialogsChanged.Notify() })
		}
	})
}

// selectModelOrAgent 同一 Agent 只改模型，跨 Agent 时将所选模型随交接请求一次提交。
func (d *Desktop) selectModelOrAgent(tab *sessionTab, choice sessionModelChoice, effort string) {
	// 1. 草稿同时更新 Agent 和模型；同一 Agent 的档位沿用其模型支持的值。
	name, ref, external := choice.Agent.Name, choice.Model.Ref, choice.Agent.Type.IsExternal()
	if !slices.Contains(choice.Model.ReasoningEfforts, effort) {
		effort = ""
	}
	if tab.workspace.record.ID == "" {
		if d.newAgent != name {
			d.draftOptions = nil
		}
		d.newAgent = name
		d.setModelSelection(tab, ref.String(), effort)
		return
	}
	// 2. 当前会话的模型仍由原有模型或外部选项接口保存。
	info := tab.getSessionInfo()
	record := info.Session
	if name == d.getModelAgentName(tab) {
		d.setModelSelection(tab, ref.String(), effort)
		return
	}
	if name == "" || info.ActiveTurnID != "" {
		return
	}
	// 3. 涉及外部驱动先确认，确认期间保留原模型和历史。
	request := runtimeprotocol.SetSessionAgentParams{ConversationID: tab.workspace.record.ID, SessionID: tab.sessionID, AgentName: name}
	if external {
		if ref.ModelID != "default" {
			request.InitialOptions = []defs.ExternalOptionSelection{{Kind: "model", Value: ref.ModelID}}
		}
	} else {
		request.Model = defs.ModelSelection{Ref: ref, ReasoningEffort: effort}
	}
	if record.External != nil || external {
		d.confirm = confirmation{Kind: "session-agent", agentTab: tab, previousAgent: record.AgentName, Name: name, agentRequest: request}
		d.confirmError = nil
		d.confirmOpen = true
		d.dialogsChanged.Notify()
		return
	}
	d.setSessionAgent(tab, record.AgentName, request)
}

// setSessionAgent 只替换发起切换的会话记录；订阅已先到时保留其运行状态。
func (d *Desktop) setSessionAgent(tab *sessionTab, previous string, request runtimeprotocol.SetSessionAgentParams) {
	info := tab.getSessionInfo()
	target := tab.getReadingTarget()
	client := target.server.client
	if client == nil || tab.agentSwitching || info.ActiveTurnID != "" || info.Session.AgentName != previous || tab.workspace != d.workspace || tab.workspace.getSessionTab(target.ConversationID, target.SessionID) != tab {
		return
	}
	tab.agentSwitching = true
	tab.optionsChanged.Notify()
	ctx := cmp.Or(tab.readingCtx, d.ctx)
	d.tasks.Go(func() {
		record, err := client.SetSessionAgent(ctx, &request)
		d.window.Update(func() {
			tab.agentSwitching = false
			if d.closed || d.workspace != tab.workspace || tab.workspace.getSessionTab(target.ConversationID, target.SessionID) != tab || tab.workspace.server != target.server {
				return
			}
			defer tab.optionsChanged.Notify()
			if err != nil {
				d.showFailure(err)
				return
			}
			latest := tab.getSessionInfo()
			if latest.Session.AgentName != previous {
				return
			}
			latest.Session = record
			d.handleConversationEvent(target.server, &runtimeclient.SessionStatusChanged{ConversationID: target.ConversationID, Info: latest})
		})
	})
}

// refreshSessionAgent 使上一任的选项、模型请求和技能缓存失效，不修改已提交历史。
func (d *Desktop) refreshSessionAgent(tab *sessionTab) {
	tab.externalOptions, tab.externalCommands, tab.externalCapabilities = nil, nil, nil
	tab.externalMoreOpen.Set(false)
	tab.models = runtime.ModelList{}
	tab.modelsLoaded = false
	tab.sessionDetails = nil
	tab.contextUsage = nil
	d.loadModels(tab, tab.getReadingTarget())
	for key := range d.skillCatalogs {
		if key.ConversationID == tab.workspace.record.ID {
			delete(d.skillCatalogs, key)
			d.loadSkillCatalog(key)
		}
	}
	if tab == d.getSelectedSessionTab() {
		d.loadPanel(d.getShownRightPanelID(), tab)
	}
}

// getModelChoiceKey 返回当前 Agent 和生效模型的选择键。
func (d *Desktop) getModelChoiceKey(tab *sessionTab) string {
	// 1. 从草稿或会话读取模型，空值使用目录中的该 Agent 默认模型。
	model, _ := d.getModelSelection(tab)
	ref := tab.models.AgentDefaultModel
	if model != "" {
		var err error
		ref, err = defs.ParseModelRef(model)
		if err != nil {
			ref = defs.ModelRef{ModelID: model}
		}
	}
	return modelChoiceKey(d.getModelAgentName(tab), ref)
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
	if model == "" && tab.models.AgentDefaultModel.ProviderID != "" {
		model = tab.models.AgentDefaultModel.String()
	}
	d.setSessionModel(tab, model, effort)
}

// getModelEffortOptions 返回模型声明的推理档位。
func getModelEffortOptions(definition *defs.ModelDefinition) []kit.SelectOption {
	// 1. 按定义顺序列出原始档位值。
	options := make([]kit.SelectOption, 0, len(definition.ReasoningEfforts))
	for _, effort := range definition.ReasoningEfforts {
		options = append(options, kit.SelectOption{Value: effort, Label: effort})
	}
	return options
}

// modelEffortValue 将所选模型的生效档位同步到选择控件。
func (d *Desktop) modelEffortValue(tab *sessionTab, definition *defs.ModelDefinition) *ui.Signal[string] {
	// 1. 按会话或草稿的最新选择解析生效档位。
	getEffort := func() string {
		tab.optionsChanged.Get()
		_, requested := d.getModelSelection(tab)
		return definition.GetReasoningEffort(requested)
	}
	value := ui.NewSignal(ui.Untrack(getEffort))
	ui.Watch(getEffort, func(effort, _ string) { value.Set(effort) })
	return value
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

// workLocationButton 绘制工作位置按钮：显示项目名或末级目录名，点击打开工作位置设置。
func (d *Desktop) workLocationButton(tab *sessionTab, narrow func() bool) {
	// 1. 同步目录按钮的图标、文字和悬停说明。
	server := tab.workspace.server
	if tab.workspace.record.ID == "" {
		server = d.serverConnection
	}
	readLocation := func() {
		d.sidebarChanged.Get()
		d.dialogsChanged.Get()
		tab.optionsChanged.Get()
	}
	button := kit.ComposerChoiceButton(func() *ui.SVG {
		readLocation()
		_, _, icon := d.getWorkLocationDisplay(server, tab.workspace.record)
		return icon
	}, d.t("workspace"), func() string {
		readLocation()
		label, _, _ := d.getWorkLocationDisplay(server, tab.workspace.record)
		return cmp.Or(label, d.t("workspace.chooseFolder"))
	}, func() string { return "" })
	open := &d.newWorkLocationOpen
	kit.TooltipWith(button, kit.TooltipOpt{Suppressed: open.Get, DynamicText: func() string {
		readLocation()
		executorID, directory := d.getWorkLocationExecutor()
		hint := strings.TrimSpace(executorID + "\n" + directory)
		if tab.workspace.record.ID != "" {
			hint += "\n" + fmt.Sprintf(d.t("agent.hint"), tab.getSessionInfo().Session.AgentName)
		}
		return hint
	}})
	// 2. 已有对话打开设置；新对话将表单挂到目录按钮。
	button.OnClick(func() { d.openWorkLocationFor(!open.Peek()) })
	if tab.workspace.record.ID != "" {
		button.Hidden(narrow).Disabled(func() bool { return d.isConversationOpening(tab.workspace) })
		return
	}
	button.Expanded(open)
	d.newConversationWorkLocation(button)
}

// openWorkLocationFor 打开已有对话的设置弹窗，或者改变新对话工作位置表单的开关。
func (d *Desktop) openWorkLocationFor(open bool) {
	// 1. 已有对话使用设置弹窗。
	if d.workspace.record.ID != "" {
		d.openWorkLocation()
		return
	}
	if open {
		d.newLocationPage.Set("")
	}
	d.newWorkLocationOpen.Set(open)
}

// newConversationWorkLocation 挂载新对话的工作位置表单。
func (d *Desktop) newConversationWorkLocation(button ui.Element) {
	// 1. 随新对话根输入区挂载；切走时关闭表单。
	open := &d.newWorkLocationOpen
	ui.OnCleanup(func() {
		if open.Peek() {
			open.Set(false)
		}
	})
	d.workLocationLayer(open, button, true)
}

type contextUsageReading struct {
	detail, value string
	ratio         float32
	known         bool
}

// getContextUsageReading 订阅会话用量，生成环形读数和详情。
func (d *Desktop) getContextUsageReading(tab *sessionTab) *ui.Memo[contextUsageReading] {
	// 1. 从会话记录取用量并计算百分比。
	return ui.NewMemo(func() contextUsageReading {
		tab.contextUsageChanged.Get()
		info := tab.getSessionInfo()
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
		return contextUsageReading{detail, value, float32(ratio), measured && usage.Window > 0}
	})
}

// contextRingView 绘制桌面宽栏的用量按钮和文字。
func (d *Desktop) contextRingView(tab *sessionTab, info runtime.SessionRuntimeInfo) {
	// 1. 同一份读数用于环、文字和详情。
	t := kit.GetTheme()
	usage := d.getContextUsageReading(tab)
	ring := kit.GhostButton("").Style(s.Align(s.Center)).Children(func() {
		ui.DynamicOn(usage.Get, func(reading contextUsageReading) {
			if reading.known {
				kit.ToolbarProgressRing(reading.ratio, kit.IconSizeDefault)
			}
			t.TextRole(ui.Text(reading.value).Style(s.SingleLine(true)), kit.TextUI)
		})
	})
	d.bindContextUsageMenu(tab, info, ring, usage.Get)
}

// bindContextUsageMenu 给用量按钮挂载读数和压缩命令。
func (d *Desktop) bindContextUsageMenu(tab *sessionTab, info runtime.SessionRuntimeInfo, ring ui.Element, usage func() contextUsageReading) {
	// 1. 显示详情和根会话的压缩操作。
	t := kit.GetTheme()
	ring.Label(d.t("context.usage")).Description(func() string { return usage().detail }).Disabled(info.Session.ID == "")
	open := ui.NewSignal(false)
	ring.OnClick(func() { open.Set(!open.Peek()) })
	kit.PopoverWith(ring, open, ui.Placement{Side: ui.SideTop}, func(panel ui.Element, _ *ui.Signal[ui.Element]) {
		panel.Children(func() {
			kit.StyleSelectOption(ui.Row(), false, func() {
				t.TextRole(ui.Text(func() string { return usage().detail }).Style(s.SingleLine(true)), kit.TextToken)
			})
			if info.Session.External != nil {
				return
			}
			kit.MenuSeparator()
			reason := d.compactDisabledReason(tab)
			title := d.t("compact.context")
			item := ui.Row().Role(ui.RoleMenuItem).Label(title).Description(reason).Disabled(reason != "").OnClick(func() { open.Set(false); d.compactContext(tab) })
			kit.StyleSelectOption(item, false, func() { kit.RowTitle(title).Style(s.SingleLine(true)) })
			if reason != "" {
				kit.StyleSelectOption(ui.Row(), false, func() { kit.RowDescription(reason).Style(s.SingleLine(true)) })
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
			defer tab.optionsChanged.Notify()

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
			defer tab.optionsChanged.Notify()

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
			defer d.sidebarChanged.Notify()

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
	// 1. 一次只提交一个分叉请求。
	if d.conversationForking {
		return
	}
	if !d.isPooledServer(server) || server.client == nil {
		d.showFailure(runtimeclient.ErrConnectionLost)
		return
	}
	d.conversationForking = true
	client, ctx := server.client, cmp.Or(server.ctx, d.ctx)
	d.tasks.Go(func() {
		created, err := client.ForkConversation(ctx, &runtimeclient.ForkConversationRequest{ConversationID: conv.ID, BeforeTurnID: beforeTurnID, ExecutorSettings: conv.ExecutorSettings})
		d.window.Update(func() {
			// 2. 接收结果后解除等待状态，再打开创建的对话。
			d.conversationForking = false
			defer d.sidebarChanged.Notify()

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
func (d *Desktop) buildMarkdownExport(tab *sessionTab, title, userLabel, assistantLabel string) string {
	// 1. 标题之后按 Item 顺序输出；同一角色的连续消息共用一个小节标题。
	var b strings.Builder
	b.WriteString("# " + title + "\n")
	section, afterTool := "", false
	for _, view := range tab.items {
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
			_, parts := d.getToolAction(tab, item.ToolCall, false)
			for _, part := range parts {
				line += " " + part.Text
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
