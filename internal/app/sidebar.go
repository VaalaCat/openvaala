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
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const sidebarRequestTimeout = 10 * time.Second

// sidebarView 绘制设置导航或对话侧栏。
func (d *Desktop) sidebarView() {
	// 1. 设置使用单独的导航。
	ui.Show(func() bool { d.navigationChanged.Get(); return d.page != "" }, d.settingsNavView, func() {
		// 组件形态选择：触控侧栏把显示菜单放入标题，桌面保留独立菜单。
		header := func() { d.sidebarHeaderView() }
		settings := d.settingsButton
		// 组件形态选择：侧栏标题与设置入口使用同一种导航方式。
		if d.isTouchPlatform() {
			header = d.touchSidebarHeader
			settings = func() {
				kit.IconButton(kit.IconSettings, d.t("settings")).OnClick(func() {
					d.navigate("general")
					if d.page != "" {
						d.closeSidebarDrawer()
					}
				})
			}
		}
		kit.Sidebar(header, d.sidebarConversationsView, func() { d.serverStatusMenu(); ui.Spacer(); settings() })
	})
}

// touchSidebarHeader 将显示菜单合并到标题，搜索和新建仍各有一个完整触控热区。
func (d *Desktop) touchSidebarHeader() {
	title := func() string {
		d.sidebarChanged.Get()
		if d.archived {
			return d.t("archived")
		}
		return d.t("conversations")
	}
	kit.NavBar(kit.NavBarOpt{Center: func() {
		t := kit.GetTheme()
		trigger := kit.GhostButton("").Label(title)
		trigger.Children(func() {
			t.TextRole(ui.Text(title), kit.TextNavTitle)
			size := t.RowIcons().Chevron
			ui.Icon(kit.IconChevronDown).Style(s.Width(size), s.Height(size))
		})
		d.sidebarDisplayMenu(trigger, d.t("archive.show"))
	}, Trailing: []kit.IconAction{{Icon: kit.IconSearch, Label: d.t("search.conversations"), OnClick: d.openSidebarSearch}, {Icon: kit.IconSquarePen, Size: kit.IconButtonNav, Label: d.t("new.conversation"), OnClick: d.startNewConversation}}})
}

// sidebarEmptyView 在触控侧栏提示新对话入口。
func (d *Desktop) sidebarEmptyView() {
	hint := ""
	// 平台行为：触控空列表提示用户点按新增入口。
	if d.isTouchPlatform() {
		hint = d.t("mobile.sidebarHint")
	}
	kit.EmptyState(d.t("no.conversations"), hint)
}

// sidebarConversationsView 显示当前对话列表。
func (d *Desktop) sidebarConversationsView() {
	// 1. 对话时间按分钟更新。
	minute := listMinuteClock()

	// 2. 按当前视图选择归档、时间或目录列表。
	ui.DynamicOn(func() string {
		d.sidebarChanged.Get()
		d.navigationChanged.Get()
		if d.archived {
			return "archive"
		}
		return d.preferences.SidebarView
	}, func(mode string) {
		if mode == "archive" {
			d.sidebarArchiveView(minute)
			return
		}
		list := panelListViewport(ui.ScrollView().Key(mode), 0).Style(s.Width(s.Fill))
		size := list.Size()
		list.Children(func() {
			column := ui.Column().Style(s.Width(s.Fill), s.Gap(0))
			column.Style(s.Dynamic(func() s.Attr { return s.MinHeight(size.Get().Height) }))
			column.Children(func() {
				if mode == "time" {
					d.sidebarTimeView(minute)
				} else {
					d.sidebarProjectsView(minute)
				}
			})
		})
	})
}

// loadSidebarProjects 读取单服项目，更新项目能力并安排侧栏分页。
func (d *Desktop) loadSidebarProjects(server *serverConnection) {
	// 1. 记录本次项目查询和来源。
	if server.client == nil || server.connectionState != runtimeclient.ConnectionConnected {
		return
	}
	server.projectsRequest++
	server.projectsLoading = true
	ctx, client, request, source := cmp.Or(server.ctx, d.ctx), server.client, server.projectsRequest, cmp.Or(d.sidebarSource, "local")
	d.tasks.Go(func() {
		ctx, cancel := context.WithTimeout(ctx, sidebarRequestTimeout)
		defer cancel()
		projects, err := client.ListProjects(ctx, source)
		d.window.Update(func() { defer d.sidebarChanged.Notify(); d.handleSidebarProjects(server, request, projects, err) })
	})
}

// handleSidebarProjects 接收项目列表并安排当前视图所需的查询。
func (d *Desktop) handleSidebarProjects(server *serverConnection, request uint64, projects []runtimeprotocol.Project, err error) {
	// 1. 接收最新请求；旧版本和普通读错分别处理。
	if !d.isPooledServer(server) || server.projectsRequest != request {
		return
	}
	server.projectsLoading = false
	var rpcErr *runtimeclient.ResponseError
	if errors.As(err, &rpcErr) && rpcErr.Code == runtimeprotocol.ErrorCodeMethodNotFound {
		server.projectListUnsupported, server.projectsError, server.searchPage = true, nil, nil
		return
	}
	server.projectsError = err
	if err == nil {
		server.projectListUnsupported, server.projectsLoaded, server.projects = false, true, projects
	}
	// 2. 只刷新当前需要的页；已经加载的记录在读错时保留。
	if server.refreshPagesOnConnect {
		server.refreshPagesOnConnect = false
		d.scheduleSidebarPages(true, server, nil)
	}
	d.scheduleSidebarPages(false, nil, nil)
	if d.sidebarSearchOpen && server.searchPage == nil {
		d.loadSidebarSearchPage(server, true)
	}
}

// getSidebarProjects 收集可见服务器已有的项目。
func (d *Desktop) getSidebarProjects() []sidebarProject {
	// 1. 以档案为稳定顺序，排除隐藏和旧服。
	var projects []sidebarProject
	for _, profile := range d.getServerProfiles() {
		server := d.serverConnections[profile.ID]
		if server == nil || slices.Contains(d.preferences.HiddenServers, profile.ID) || server.projectListUnsupported {
			continue
		}
		for _, project := range server.projects {
			projects = append(projects, sidebarProject{server: server, project: project})
		}
	}
	return projects
}

// getExpandedSidebarProjects 选择自动展开组并覆盖用户明确的展开状态。
func (d *Desktop) getExpandedSidebarProjects(projects []sidebarProject) map[string]bool {
	// 1. 取按真实活跃时间排前五的匹配组，不受手动顺序影响。
	recent := slices.Clone(projects)
	slices.SortStableFunc(recent, func(a, b sidebarProject) int {
		return cmp.Compare(b.project.LatestUpdatedAt, a.project.LatestUpdatedAt)
	})
	expanded := make(map[string]bool, len(recent))
	for i, project := range recent {
		key := project.key()
		if manual, ok := d.preferences.ProjectExpanded[key]; ok {
			expanded[key] = manual
			continue
		}
		expanded[key] = i < 5 && project.project.LatestUpdatedAt != 0
	}
	return expanded
}

// isSidebarListLoaded 当前会话列表的首页是否已加载？
func (d *Desktop) isSidebarListLoaded() bool {
	d.sidebarChanged.Get()
	d.connectionChanged.Get()
	if !d.serverConnection.projectsLoaded || d.archived {
		return false
	}
	if d.preferences.SidebarView == "time" {
		return d.serverConnection.timePage != nil && d.serverConnection.timePage.loaded
	}
	projects := d.getSidebarProjects()
	expanded := d.getExpandedSidebarProjects(projects)
	for _, group := range projects {
		if group.project.LatestUpdatedAt != 0 && expanded[group.key()] && d.isSidebarQueryable(group.server) {
			if page := group.server.projectPages[group.location()]; page == nil || !page.loaded && page.err == nil {
				return false
			}
		}
	}
	return true
}

// scheduleSidebarPages 安排目录或时间视图需要的每服分页。
func (d *Desktop) scheduleSidebarPages(refresh bool, target *serverConnection, locations []defs.WorkLocation) {
	// 1. 只加载当前视图对应且可见的页。
	if d.archived {
		return
	}
	if d.preferences.SidebarView == "time" {
		for _, profile := range d.getServerProfiles() {
			server := d.serverConnections[profile.ID]
			if server == nil || target != nil && target != server || !d.isSidebarQueryable(server) {
				continue
			}
			if server.timePage == nil {
				server.timePage = &sidebarConversationPage{}
			}
			if refresh || (!server.timePage.loaded && !server.timePage.loading && server.timePage.err == nil) {
				d.loadSidebarPage(server, server.timePage, nil, "", true)
			}
		}
		return
	}
	projects := d.getSidebarProjects()
	expanded := d.getExpandedSidebarProjects(projects)
	for _, group := range projects {
		location := group.location()
		if !d.isSidebarQueryable(group.server) || target != nil && target != group.server || len(locations) > 0 && !slices.Contains(locations, location) || !expanded[group.key()] || group.project.LatestUpdatedAt == 0 {
			continue
		}
		page := group.server.projectPages[location]
		if refresh || page == nil {
			d.loadSidebarProjectPage(group, true)
		}
	}
}

// isSidebarQueryable 档案是否可为跨服列表提供结果？
func (d *Desktop) isSidebarQueryable(server *serverConnection) bool {
	return server.connectionState == runtimeclient.ConnectionConnected && !server.projectListUnsupported && (server.projectsLoaded || server.projectsError != nil) && !slices.Contains(d.preferences.HiddenServers, server.profileID)
}

// loadSidebarProjectPage 为一个展开项目请求首页或续页。
func (d *Desktop) loadSidebarProjectPage(group sidebarProject, reset bool) {
	// 1. 项目持有自己独立的页与游标。
	location := group.location()
	server := group.server
	if server.projectPages == nil {
		server.projectPages = make(map[defs.WorkLocation]*sidebarConversationPage)
	}
	page := server.projectPages[location]
	if page == nil {
		page = &sidebarConversationPage{}
		server.projectPages[location] = page
	}
	d.loadSidebarPage(server, page, &location, "", reset)
}

// loadSidebarPage 请求一页时间、项目或搜索结果，合并到对应的页。
func (d *Desktop) loadSidebarPage(server *serverConnection, page *sidebarConversationPage, location *defs.WorkLocation, search string, reset bool) {
	// 1. 每个项目首 5 条，之后续 20；时间和搜索各自逐服分页。
	if server.client == nil || !d.isSidebarQueryable(server) || !reset && page.loading {
		return
	}
	limit, cursor := 20, page.next
	if reset {
		cursor = dao.RecordCursor[defs.ConversationID]{}
		if location != nil {
			limit = 5
		}
	}
	ctx := cmp.Or(server.ctx, d.ctx)
	if search != "" {
		ctx = d.sidebarSearchCtx
	}
	page.request++
	page.loading, page.err, page.retryReset = true, nil, reset
	requestID, client := page.request, server.client
	request := runtimeclient.ListConversationsRequest{Project: location, SearchTerm: search, Source: cmp.Or(d.sidebarSource, "local"), Cursor: cursor, Limit: limit, Order: storage.Order{By: storage.OrderByUpdatedAt, Direction: storage.DirectionDesc}}
	d.tasks.Go(func() {
		ctx, cancel := context.WithTimeout(ctx, sidebarRequestTimeout)
		defer cancel()
		result, err := client.ListConversations(ctx, &request)
		d.window.Update(func() {
			defer d.sidebarChanged.Notify()
			d.handleSidebarPage(server, page, requestID, request, reset, result, err)
		})
	})
}

// handleSidebarPage 接收仍属于当前搜索或分页的响应。
func (d *Desktop) handleSidebarPage(server *serverConnection, page *sidebarConversationPage, requestID uint64, request runtimeclient.ListConversationsRequest, reset bool, result runtimeclient.ListConversationsResult, err error) {
	// 1. 除了连接和编号，筛选切换后旧页也不能写回。
	if !d.isPooledServer(server) || page.request != requestID || server.connectionState != runtimeclient.ConnectionConnected {
		return
	}
	switch {
	case request.Project != nil:
		if server.projectPages[*request.Project] != page {
			return
		}
	case request.SearchTerm != "":
		if !d.sidebarSearchOpen || server.searchPage != page {
			return
		}
	default:
		if server.timePage != page {
			return
		}
	}
	page.loading, page.err = false, err
	if err != nil {
		return
	}
	if reset {
		page.entries = nil
	}
	for _, entry := range result.Conversations {
		if index := slices.IndexFunc(page.entries, func(old dao.ConversationListEntry) bool { return old.Conversation.ID == entry.Conversation.ID }); index >= 0 {
			page.entries[index] = entry
		} else {
			page.entries = append(page.entries, entry)
		}
	}
	page.loaded, page.next = true, result.NextCursor
}

// refreshSidebarServer 作废受写入影响的分页，立即重读当前视图需要的页。
func (d *Desktop) refreshSidebarServer(server *serverConnection, locations ...defs.WorkLocation) {
	// 1. 同一 Runtime 的其他档案也使用这份对话数据。
	if !d.isPooledServer(server) || server.client == nil {
		return
	}
	for _, peer := range d.serverConnections {
		if peer != server && (server.serverID == "" || peer.serverID != server.serverID) {
			continue
		}
		peer.archivedRequested, peer.recentRequested = false, false
		if peer == d.serverConnection && peer.recentConversations != nil {
			d.loadRecentConversations(peer)
		}
		// 2. 丢弃旧页和游标，已发出的旧响应不能填入新页。
		peer.timePage, peer.searchPage = nil, nil
		if len(locations) == 0 {
			peer.projectPages = nil
		}
		for _, location := range locations {
			if location.Directory == "" {
				location = defs.WorkLocation{}
			}
			delete(peer.projectPages, location)
		}
		// 3. 折叠组或另一个视图的首页等进入后再读。
		d.loadSidebarProjects(peer)
		d.scheduleSidebarPages(false, peer, nil)
		if d.archived && peer == d.serverConnection {
			d.loadArchivedConversations(true)
		}
		if d.sidebarSearchOpen {
			d.loadSidebarSearchPage(peer, true)
		}
	}
}

// getSidebarConversation 从该服已加载的数据取记录，不按裸 ID 跨服查询。
func (d *Desktop) getSidebarConversation(server *serverConnection, id defs.ConversationID) defs.Conversation {
	// 1. 优先用右侧，其次是当前服已载入的各类页。
	if server == d.serverConnection && d.workspace.record.ID == id {
		return d.workspace.record
	}
	if entry := d.getSidebarEntry(server, id); entry.Conversation.ID == id {
		return entry.Conversation
	}
	if cached := server.runningLocations[id]; cached != nil {
		return cached.conversation
	}
	return defs.Conversation{}
}

// getSidebarEntry 从该服已载入的各类列表页取对话条目，没有时返回零值。
func (d *Desktop) getSidebarEntry(server *serverConnection, id defs.ConversationID) dao.ConversationListEntry {
	// 1. 依次查时间页、搜索页和项目页。
	pages := []*sidebarConversationPage{server.timePage, server.searchPage}
	for _, page := range server.projectPages {
		pages = append(pages, page)
	}
	for _, page := range pages {
		if page == nil {
			continue
		}
		for _, entry := range page.entries {
			if entry.Conversation.ID == id {
				return entry
			}
		}
	}
	return dao.ConversationListEntry{}
}

// handleSidebarRunning 更新一台服务器的运行列表，补查这一轮缺失的对话位置。
func (d *Desktop) handleSidebarRunning(server *serverConnection, event *runtimeclient.RunningConversationsChanged) {
	// 1. 未知集合不视为结束，只在已知列表之间比较。
	if !event.IsKnown {
		server.runningKnown = false
		return
	}
	if server.runningLocations == nil {
		server.runningLocations = make(map[defs.ConversationID]*runningSidebarConversation)
	}
	if server.runningKnown {
		for _, id := range server.runningConversations {
			if !slices.Contains(event.ConversationIDs, id) && (server != d.serverConnection || id != d.getSelectedSessionTab().workspace.record.ID) {
				d.handleConversationFinished(server, id, "")
			}
		}
	}
	for id := range server.runningLocations {
		if !slices.Contains(event.ConversationIDs, id) {
			delete(server.runningLocations, id)
		}
	}
	server.runningKnown, server.runningConversations = true, event.ConversationIDs
	if server.projectListUnsupported || server.client == nil || server.connectionState != runtimeclient.ConnectionConnected {
		return
	}
	// 2. 同一对话只保留一次进行中的查询，失败后允许再次查询。
	for _, id := range event.ConversationIDs {
		if d.getSidebarConversation(server, id).ID != "" || server.runningLocations[id] != nil {
			continue
		}
		lookup := &runningSidebarConversation{}
		server.runningLocations[id] = lookup
		client, ctx := server.client, cmp.Or(server.ctx, d.ctx)
		d.tasks.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, sidebarRequestTimeout)
			defer cancel()
			conversation, err := client.GetConversation(ctx, id)
			d.window.Update(func() {
				defer d.sidebarChanged.Notify()
				if !d.isPooledServer(server) || server.runningLocations[id] != lookup {
					return
				}
				if err != nil {
					delete(server.runningLocations, id)
					return
				}
				lookup.conversation = conversation
			})
		})
	}
}

// sidebarProjectsView 绘制全服项目、展开页和逐服状态。
func (d *Desktop) sidebarProjectsView(minute func() time.Time) {
	// 1. 展开由活跃度和显式偏好决定，显示顺序独立。
	t := kit.GetTheme()
	type projectList struct {
		groups   []sidebarProject
		keys     []string
		expanded map[string]bool
	}
	projects := ui.NewMemoFunc(func() projectList {
		d.sidebarChanged.Get()
		d.navigationChanged.Get()
		d.connectionChanged.Get()
		d.settingsChanged.Get()
		groups := d.getSidebarProjects()
		expanded := d.getExpandedSidebarProjects(groups)
		groups = sortSidebarProjects(groups, d.preferences.ProjectManualOrder)
		var keys []string
		for _, group := range groups {
			if group.project.Directory != "" {
				keys = append(keys, group.key())
			}
		}
		return projectList{groups, uniqueProjectOrder(keys), expanded}
	}, nil)
	ui.Show(func() bool { return len(projects.Get().groups) == 0 && !d.hasSidebarServerAttention() }, d.sidebarEmptyView)
	id := func(group sidebarProject) sidebarProjectRowID {
		return sidebarProjectRowID{profileID: group.server.profileID, projectKey: group.key()}
	}
	ui.ForStore(func() []sidebarProject { return projects.Get().groups }, id, func(project *ui.Store[sidebarProject]) {
		group := project.Peek()
		rowID := id(group)
		expanded := ui.NewSignal(projects.Peek().expanded[rowID.projectKey])
		ui.Watch(func() bool { return projects.Get().expanded[rowID.projectKey] }, func(open, _ bool) { expanded.Set(open) })
		groupRow := ui.Column().Key(rowID).Style(s.Width(s.Fill), s.Gap(0))
		groupRow.Style(s.MarginTop(func() float32 {
			keys := projects.Get().keys
			if len(keys) > 0 && keys[0] != group.key() {
				return t.Space(2)
			}
			return 0
		}))
		groupRow.Children(func() {
			// 2. 组头只跟随自身的展示数据和项目次序。
			location := group.location()
			if location.ExecutorID != "" && location.ExecutorID != defs.LocalExecutorID {
				ui.Watch(func() bool {
					d.connectionChanged.Get()
					return group.server.connectionState == runtimeclient.ConnectionConnected
				}, func(connected, _ bool) {
					if connected {
						d.loadExecutors(group.server)
					}
				})
			}
			type projectHeaderDisplay struct {
				hasConversations, hasPage bool
				name, machine, order      string
			}
			ui.DynamicOn(func() projectHeaderDisplay {
				list := projects.Get()
				listed := project.Get()
				machine, _ := d.getSidebarProjectMachine(listed)
				return projectHeaderDisplay{listed.project.HasConversations, listed.project.LatestUpdatedAt != 0, d.sidebarProjectName(listed), machine, strings.Join(list.keys, "\x00")}
			}, func(display projectHeaderDisplay) {
				d.sidebarProjectHeader(project.Peek(), rowID, expanded.Get, projects.Peek().keys)
			})

			// 3. 收起时保留缓存页供退场，阅读行独立于折叠区域。
			page := func() *sidebarConversationPage {
				d.sidebarChanged.Get()
				d.connectionChanged.Get()
				if project.Get().project.LatestUpdatedAt == 0 {
					return nil
				}
				return group.server.projectPages[location]
			}
			type projectConversations struct {
				before, reading, after []dao.ConversationListEntry
			}
			readingID := ui.NewMemo(func() defs.ConversationID {
				d.navigationChanged.Get()
				d.sidebarChanged.Get()
				reading := d.workspace.record
				if group.server == d.serverConnection && isSidebarConversationVisible(reading, d.sidebarSource) && getSidebarWorkLocation(reading) == location {
					return reading.ID
				}
				return ""
			})
			// 展开时保持对话的挂载位置；收起时才切换需要保留的阅读行。
			pinnedReading := ui.NewSignal(readingID.Peek())
			type collapsedReading struct {
				collapsed bool
				id        defs.ConversationID
			}
			ui.Watch(func() collapsedReading {
				if expanded.Get() {
					return collapsedReading{}
				}
				return collapsedReading{collapsed: true, id: readingID.Get()}
			}, func(reading, _ collapsedReading) {
				if reading.collapsed {
					pinnedReading.Set(reading.id)
				}
			})
			conversations := ui.NewMemoFunc(func() projectConversations {
				var entries []dao.ConversationListEntry
				if listed := page(); listed != nil {
					entries = listed.entries
				}
				reading := readingID.Get()
				if reading != "" && !slices.ContainsFunc(entries, func(entry dao.ConversationListEntry) bool { return entry.Conversation.ID == reading }) {
					entry := dao.ConversationListEntry{Conversation: d.workspace.record, RootSession: d.workspace.getRootSessionTab().getSessionInfo().Session}
					entries = append(slices.Clone(entries), entry)
				}
				if pinned := pinnedReading.Get(); pinned != "" {
					if idx := slices.IndexFunc(entries, func(entry dao.ConversationListEntry) bool { return entry.Conversation.ID == pinned }); idx >= 0 {
						return projectConversations{entries[:idx], entries[idx : idx+1], entries[idx+1:]}
					}
				}
				return projectConversations{before: entries}
			}, nil)
			rows := func(entries func() []dao.ConversationListEntry) {
				ui.ForStore(entries, func(entry dao.ConversationListEntry) defs.ConversationID { return entry.Conversation.ID }, func(entry *ui.Store[dao.ConversationListEntry]) {
					d.conversationRowView(group.server, entry.Get, minute, true, "")
				})
			}
			footer := func() {
				ui.Dynamic(func() {
					if listed := page(); listed != nil && d.isSidebarQueryable(group.server) {
						d.sidebarPageFooter(listed, d.sidebarProjectName(project.Get()), func(reset bool) { d.loadSidebarProjectPage(project.Peek(), reset) })
					}
				})
			}
			hasReading := func() bool { return len(conversations.Get().reading) != 0 }
			kit.DisclosureBody(expanded, func() {
				ui.Column().Style(s.Gap(0)).Children(func() {
					rows(func() []dao.ConversationListEntry { return conversations.Get().before })
					ui.Show(func() bool { return !hasReading() }, footer)
				})
			})
			rows(func() []dao.ConversationListEntry { return conversations.Get().reading })
			// 即使展开时没有阅读行，后半段也随前半段保持展开进度。
			kit.DisclosureBody(expanded, func() {
				ui.Column().Style(s.Gap(0)).Children(func() {
					rows(func() []dao.ConversationListEntry { return conversations.Get().after })
					ui.Show(hasReading, footer)
				})
			})
		})
	})
	ui.Dynamic(func() { d.sidebarChanged.Get(); d.connectionChanged.Get(); d.sidebarServerFooters(false) })
}

// getSidebarProjectMachine 返回项目执行环境的机器名和图标。
func (d *Desktop) getSidebarProjectMachine(group sidebarProject) (string, *ui.SVG) {
	location := group.location()
	machine := d.getServerProfileName(group.server)
	machineIcon := kit.IconMonitor
	if location.Directory == "" && group.server.profileID != localServerID {
		machineIcon = kit.IconServer
	}
	if location.ExecutorID != "" && location.ExecutorID != defs.LocalExecutorID {
		machineIcon = kit.IconServer
		machine = location.ExecutorID
		for _, executor := range group.server.executors {
			if executor.ID == location.ExecutorID {
				machine = cmp.Or(getSingleLine(executor.Description), executor.ID)
				break
			}
		}
	}
	return machine, machineIcon
}

// sidebarProjectHeader 绘制项目组头、机器和父目录，以及折叠、操作和拖动控件。
func (d *Desktop) sidebarProjectHeader(group sidebarProject, rowID sidebarProjectRowID, expanded func() bool, keys []string) {
	// 1. 取项目名，并按 Executor 选择机器名和图标。

	t := kit.GetTheme()
	location, key := group.location(), rowID.projectKey
	name := d.sidebarProjectName(group)
	machine, machineIcon := d.getSidebarProjectMachine(group)
	items := d.sidebarProjectMenu(group, keys)
	showRunning := func() bool {
		d.sidebarChanged.Get()
		return !expanded() && d.isSidebarProjectRunning(group)
	}
	runningDot := func() { sidebarStatusDot(t.Colors.Accent, d.t("running")) }
	var header ui.Element
	// 组件形态选择：触控用分组行，桌面保留拖放排序与路径提示。
	if d.isTouchPlatform() {
		opt := kit.ListRowOpt{Group: true, Title: name, LiveExpanded: expanded, Trailing: func() { ui.Show(showRunning, runningDot) }}
		if group.server.profileID != localServerID || location.ExecutorID != "" && location.ExecutorID != defs.LocalExecutorID {
			opt.Description = machine
		}
		if location.Directory != "" {
			items = append([]kit.MenuItem{{Title: location.Directory, Disabled: true}, {Separator: true}}, items...)
			opt.Buttons = []kit.IconAction{{Icon: kit.IconPlus, Label: d.t("sidebar.project.new"), OnClick: func() { d.startProjectConversation(group.server, location) }}, {Icon: kit.IconEllipsis, Label: d.t("sidebar.project.actions"), Menu: items}}
		}
		header = kit.PanelListRow(opt).Key("project-header")
	} else {
		titleHeight, metadataHeight := t.Space(6), t.Space(4)
		inset, titleInset := t.RowInset(), t.Space(1)
		actionLayout := t.RowActionLayout(t.Metrics.ControlHeight, titleInset, t.Metrics.Radius)

		header = ui.ButtonBase().Key("project-header").Style(s.Width(s.Fill), s.Height(titleHeight+metadataHeight+t.Space(1)), s.Direction(s.Vertical), s.Gap(0), s.PaddingStart(inset), s.Justify(s.Start), s.Align(s.Start)).Label(name).Expanded(expanded)
		dropTarget := false
		if location.Directory != "" {
			// 2. 只让真实项目的组头接受组头拖拽。
			header.Drag(rowID)
			header.OnDragOver(func(dragged sidebarProjectRowID, over bool) { dropTarget = over && dragged != rowID; header.Repaint() })
			header.OnDrop(func(dragged sidebarProjectRowID, _ ui.Point) {
				if dragged != rowID {
					d.moveSidebarProject(keys, dragged.projectKey, slices.Index(keys, key))
				}
			})
		}
		kit.StyleListSectionHeader(header, t.Metrics.ControlHeight, false)
		header.Draw(func(p *ui.Painter, r ui.Rect) {
			if dropTarget {
				r.H = t.Metrics.ControlHeight
				r.X += titleInset
				r.W -= 2 * titleInset
				p.Fill(r, t.Colors.HoverOverlay, t.Metrics.Radius)
			}
		})

		// 桌面原有行分别使用组名和元信息颜色。
		header.Children(func() {
			// 3. 标题行显示折叠箭头、项目名和操作；元信息在下一行使用整列宽度。
			titleEndInset := inset
			if location.Directory != "" {
				titleEndInset = actionLayout.EndInset
			}
			ui.Row().Style(s.Width(s.Fill), s.Height(titleHeight), s.PaddingEnd(titleEndInset), s.NoShrink(true), s.Gap(0), s.Align(s.Start)).Children(func() {
				ui.Row().Style(s.Width(kit.IconSizeLarge), s.Height(t.Metrics.ControlHeight), s.NoShrink(true), s.Margin(0, t.Space(2), 0, 0), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					kit.DisclosureChevron(expanded)
				})
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(t.Metrics.CompactHeight), s.Margin(t.Space(1), 0, 0, 0), s.Gap(t.Space(2)), s.Align(s.Center)).Children(func() {
					t.TextRole(ui.Text(name).Style(s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0)), kit.TextUI).Style(s.TextColor(t.Colors.TextSupporting))
					ui.Show(showRunning, runningDot)
				})
				if location.Directory != "" {
					ui.Row().Style(s.Height(t.Metrics.ControlHeight), s.NoShrink(true), s.Gap(t.Space(1)), s.Align(s.Center)).Children(func() {
						newButton := kit.IconButtonWith(kit.IconPlus, d.t("sidebar.project.new"), kit.IconButtonOpt{Size: kit.IconButtonRow, Tooltip: d.t("sidebar.project.new")})
						menuButton := kit.IconButtonWith(kit.IconEllipsis, d.t("sidebar.project.actions"), kit.IconButtonOpt{Size: kit.IconButtonRow, Tooltip: d.t("sidebar.project.actions")})
						actionLayout.StyleButton(newButton)
						actionLayout.StyleButton(menuButton)
						kit.MenuButton(menuButton, items)
						kit.RevealListRowActions(header, newButton, menuButton)
						newButton.OnClick(func() {
							d.startProjectConversation(group.server, location)
						})
					})
				}
			})
			// 4. 机器名最多占文字区的一半，父目录占剩余空间。
			parent := getSidebarProjectParent(location.Directory)
			gap := t.Space(2)
			ui.Row().Style(s.Width(s.Fill), s.Height(metadataHeight), s.NoShrink(true), s.Padding(0, inset, 0, t.Space(6)), s.Gap(gap), s.Align(s.Center)).Children(func() {
				ui.Icon(machineIcon).Style(s.Width(kit.IconSizeSmall), s.Height(kit.IconSizeSmall), s.NoShrink(true), s.TextColor(t.Colors.TextMetadata))
				metadata := ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(metadataHeight), s.Gap(gap), s.Align(s.Center))
				metadata.Children(func() {
					machineText := t.TextRole(ui.Text(machine).Style(s.Height(metadataHeight), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0)), kit.TextCaption).Style(s.TextColor(t.Colors.TextMetadata))
					if parent == "" {
						return
					}
					span := ui.Span{Style: s.Of(s.Font(t.Typography.Font), s.FontSize(t.Typography.CaptionSize), s.TextColor(t.Colors.TextMetadata))}
					machineText.Style(s.NoShrink(true), s.MaxWidth(s.Percent(50)))
					ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(metadataHeight)).Label(parent).Draw(func(p *ui.Painter, r ui.Rect) {
						span.Text = truncateSidebarWorkPath(parent, func(text string) bool {
							span.Text = text
							w := p.ShapeText(span.Text, span.Style, 0).Width
							return w <= r.W
						})
						h := p.ShapeText(span.Text, span.Style, 0).Height
						p.RichText(r.X, r.Y+(r.H-h)/2, 0, span)
					})
				})
			})
		})
	}
	// 5. 处理组头菜单、提示和展开切换。
	if location.Directory != "" {
		kit.ContextMenu(header, items)
		kit.TooltipWith(header, kit.TooltipOpt{Text: location.Directory, Placement: ui.Placement{Side: ui.SideRight, Align: s.Start}})
	}
	header.OnClick(func() {
		if d.preferences.ProjectExpanded == nil {
			d.preferences.ProjectExpanded = make(map[string]bool)
		}
		open := !expanded()
		d.preferences.ProjectExpanded[key] = open
		if open && group.project.LatestUpdatedAt != 0 && group.server.projectPages[location] == nil {
			d.loadSidebarProjectPage(group, true)
		}
		d.savePreferencesWithToast()
		d.sidebarChanged.Notify()
	})
}

// conversationRowView 绘制侧栏对话的状态、标题、说明和操作菜单。
func (d *Desktop) conversationRowView(server *serverConnection, entry func() dao.ConversationListEntry, now func() time.Time, isProjectRow bool, searchProject string) {

	// 1. 设置网格行高和交互颜色。
	t := kit.GetTheme()
	conversationID := ui.Untrack(entry).Conversation.ID
	rowKey := draftKey{server.profileID, conversationID}
	selected := ui.NewMemo(func() bool {
		d.sidebarChanged.Get()
		d.navigationChanged.Get()
		if searchProject != "" {
			return d.sidebarSearchHighlight == rowKey
		}
		target := d.getSelectedReadingTarget()
		return server == cmp.Or(target.server, d.serverConnection) && conversationID == target.ConversationID && d.page == ""
	})
	title := ui.NewMemo(func() string { return conversationTitle(entry().Conversation) })
	directory := ui.NewMemo(func() string { _, dir := getWorkLocation(entry().Conversation); return dir })
	search := searchProject != ""
	timestamp := ui.NewMemo(func() string {
		if search {
			return ""
		}
		return formatRelativeTime(entry().Conversation.UpdatedAt, now(), d.t)
	})
	directoryLabel := ui.NewMemo(func() string {
		if isProjectRow || search {
			return ""
		}
		d.connectionChanged.Get()
		d.settingsChanged.Get()
		d.sidebarChanged.Get()
		var name string
		if dir := directory.Get(); dir != "" {
			name = filepath.Base(dir)
		}
		if !d.archived && len(d.getServerProfiles()) > 1 {
			name = strings.TrimSpace(d.getServerProfileName(server) + "  " + name)
		}
		return name
	})
	twoLines := ui.NewMemo(func() bool { return !isProjectRow && !search && (directoryLabel.Get() != "" || timestamp.Get() != "") })
	// 2. 标题左侧固定留位，依次显示运行、未读、World 或外部 Agent。
	items := d.conversationMenuItems(nil, server, func() defs.Conversation { return entry().Conversation }, false)
	type conversationStatus struct {
		kind      string
		agentIcon *ui.SVG
		agentName string
	}
	statusIcon := func() {
		ui.Watch(func() bool {
			d.connectionChanged.Get()
			return server.connectionState == runtimeclient.ConnectionConnected && entry().RootSession.External != nil
		}, func(external, _ bool) {
			if external {
				d.loadAgents(server)
			}
		})
		ui.DynamicOn(func() conversationStatus {
			d.sidebarChanged.Get()
			d.navigationChanged.Get()
			d.connectionChanged.Get()
			listed := entry()
			switch {
			case selected.Get() && d.opening != nil:
				if d.opening.openError != nil {
					return conversationStatus{kind: "failed"}
				}
				return conversationStatus{kind: "opening"}
			case slices.Contains(server.runningConversations, conversationID):
				return conversationStatus{kind: "running"}
			case server.unreadConversations[conversationID]:
				return conversationStatus{kind: "unread"}
			case listed.Conversation.Source == defs.ConversationSourceWorld:
				return conversationStatus{kind: "world"}
			case listed.RootSession.External != nil:
				if server.agents == nil && (server.agentsRead != nil || server.agentsError != nil) {
					break
				}
				for _, agent := range server.agents {
					if agent.Name == listed.RootSession.AgentName {
						return conversationStatus{agentIcon: agentBrandIcon(agent.Icon), agentName: agent.Name}
					}
				}
				return conversationStatus{agentIcon: kit.IconBot, agentName: listed.RootSession.AgentName}
			}
			return conversationStatus{}
		}, func(status conversationStatus) {
			switch {
			case status.kind == "failed":
				kit.StatusIcon(kit.ActivityFailed)
			case status.kind == "opening":
				kit.Spinner(kit.IconSizeLarge).Label(d.t("conversation.opening"))
			case status.kind == "running":
				kit.Spinner(kit.IconSizeLarge).Label(d.t("running"))
			case status.kind == "unread":
				sidebarStatusDot(t.Colors.Accent, d.t("unread"))
			case status.kind == "world":
				ui.Icon(kit.IconMail).Style(s.Width(kit.IconSizeSmall), s.Height(kit.IconSizeSmall), s.TextColor(t.Colors.TextSecondary)).Label(d.t("sidebar.source.world"))
			case status.agentIcon != nil:
				ui.Icon(status.agentIcon).Style(s.Width(kit.IconSizeDefault), s.Height(kit.IconSizeDefault), s.TextColor(t.Colors.TextSecondary)).Label(status.agentName)
			}
		})
	}
	activate := func() {
		if searchProject != "" {
			d.sidebarSearchOpen = false
			d.refreshSidebarSearch()
		}
		d.openSidebarConversation(server, entry().Conversation)
	}
	// 组件形态选择：触控使用整行菜单，桌面保留悬停和时间提示。
	if d.isTouchPlatform() {
		type rowContent struct {
			title, description string
			selected           bool
		}
		ui.DynamicOn(func() rowContent {
			desc := searchProject
			if twoLines.Get() {
				desc = strings.TrimSpace(directoryLabel.Get() + "  " + timestamp.Get())
			}
			return rowContent{title.Get(), desc, selected.Get()}
		}, func(content rowContent) {
			row := kit.PanelListRow(kit.ListRowOpt{Dialog: search, Title: content.title, Leading: statusIcon, Description: content.description, Selected: content.selected, Buttons: []kit.IconAction{{Icon: kit.IconEllipsis, Label: d.t("conversation.actions"), Menu: items}}}).OnClick(activate)
			if search && content.selected {
				row.ScrollIntoView(ui.ScrollIntoViewOptions{})
			}
			d.handleMenuClosed(nil, kit.ContextMenu(row, items))
		})
		return
	}
	highlightInset, highlightRadius := float32(0), t.Metrics.PanelListRadius
	if search {
		highlightInset, highlightRadius = t.Metrics.RowHighlightInset, t.Metrics.Radius
	}
	actionLayout := t.RowActionLayout(t.Metrics.ControlHeight, highlightInset, highlightRadius)
	row := sidebarListRow(selected.Get, search, false).Label(title).
		Description(func() string { return strings.TrimSpace(searchProject + directoryLabel.Get() + "  " + timestamp.Get()) }).
		Style(s.When(twoLines.Get, s.Height(sidebarRowHeight), s.Align(s.Stretch)))
	hovered := ui.NewSignal(false)
	row.OnHover(hovered.Set)
	titleColor := func() s.Color {
		if selected.Get() {
			return t.Colors.Text
		}
		return t.Colors.TextSecondary
	}
	var open *ui.Signal[bool]
	showActions := func() bool { return selected.Get() || hovered.Get() || row.FocusWithin() || open != nil && open.Get() }
	hidden := func() bool { return !showActions() }
	if search {
		row.Style(s.When(showActions, s.PaddingEnd(actionLayout.EndInset)))
	} else {
		row.Style(s.PaddingEnd(actionLayout.EndInset))
	}
	var titleText ui.Element
	drawTitle := func() {
		titleText = t.TextRole(ui.Text(title).Style(s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.Shrink(1), s.MinWidth(0)), kit.TextUI).Style(s.TextColor(titleColor))
	}
	primaryLine := func() {
		drawTitle()
		// 3. 项目的相对时间和操作共用右对齐列，切换时标题宽度不变。
		if isProjectRow {
			trailing := ui.Row().Style(s.MinWidth(t.Metrics.ControlHeight), s.MaxWidth(s.Percent(50)), s.Height(t.Metrics.ControlHeight), s.NoShrink(true), s.Justify(s.End), s.Align(s.Center))
			trailing.Children(func() {
				ui.Show(func() bool { return timestamp.Get() != "" }, func() {
					stamp := t.TextRole(ui.Text(timestamp).Style(s.SingleLine(true), s.Shrink(1), s.MinWidth(0), s.MarginEnd(t.RowInset()-actionLayout.EndInset)), kit.TextCaption).Style(s.TextColor(t.Colors.TextSecondary))
					stamp.Style(s.When(showActions, s.Opacity(0))).PassThrough(showActions)
				})
				action := kit.IconButtonWith(kit.IconEllipsis, d.t("conversation.actions"), kit.IconButtonOpt{Size: kit.IconButtonRow, Tooltip: d.t("conversation.actions")}).Style(s.Position(s.Absolute), s.Right(0), s.Top((t.Metrics.ControlHeight-t.IconButtonStyle(kit.IconButtonRow).Target)/2))
				actionLayout.StyleButton(action)
				action.Style(s.When(hidden, s.Opacity(0))).PassThrough(hidden)
				open = kit.MenuButton(action, items)
			})
			return
		}
		if search {
			t.TextRole(ui.Text(searchProject).Style(s.SingleLine(true), s.Shrink(1), s.MinWidth(0), s.MaxWidth(s.Percent(50))), kit.TextCaption).Style(s.TextColor(t.Colors.TextSecondary))
		}
		actions := ui.Row().Style(s.NoShrink(true), s.Align(s.Center)).Children(func() {
			action := kit.IconButtonWith(kit.IconEllipsis, d.t("conversation.actions"), kit.IconButtonOpt{Size: kit.IconButtonRow, Tooltip: d.t("conversation.actions")})
			actionLayout.StyleButton(action)
			open = kit.MenuButton(action, items)
		})
		actions.Style(s.When(hidden, s.Opacity(0))).PassThrough(hidden)
		if search {
			actions.Style(s.When(hidden, s.Position(s.Absolute), s.Right(actionLayout.EndInset)))
		}
	}
	if isProjectRow || search {
		sidebarRowColumns(row, statusIcon, primaryLine)
	} else {
		row.Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(0)).Children(func() {
				sidebarRowColumns(ui.Row().Style(s.Height(t.Metrics.ControlHeight), s.When(twoLines.Get, s.Height(t.Space(7)))), statusIcon, primaryLine)
				ui.Row().Hidden(func() bool { return !twoLines.Get() }).Style(s.Padding(0, t.RowInset()-actionLayout.EndInset, 0, t.Space(6)), s.Gap(t.Space(2)), s.Align(s.Center)).Children(func() {
					t.TextRole(ui.Text(directoryLabel).Style(s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0)), kit.TextCaption).Style(s.TextColor(t.Colors.TextSecondary))
					ui.Show(func() bool { return timestamp.Get() != "" }, func() {
						t.TextRole(ui.Text(timestamp).Style(s.SingleLine(true), s.NoShrink(true)), kit.TextCaption).Style(s.TextColor(t.Colors.TextSecondary))
					})
				})
			})
		})
	}
	d.handleMenuClosed(nil, kit.ContextMenu(row, items))
	d.handleMenuClosed(nil, open)
	// 4. 提示完整目录和被截断的标题，打开被选中的对话。
	placement := ui.Placement{}
	if !search {
		placement = ui.Placement{Side: ui.SideRight, Align: s.Start}
	}
	kit.TooltipWith(row, kit.TooltipOpt{Placement: placement, DynamicText: func() string {
		return getConversationTooltip(title.Get(), directory.Get(), titleText.Truncated().Get())
	}})
	if searchProject != "" && selected.Peek() {
		row.ScrollIntoView(ui.ScrollIntoViewOptions{})
	}
	row.OnClick(activate)
}

// listMinuteClock 在列表存续期间按分钟更新当前时间。
func listMinuteClock() func() time.Time {
	// 1. 侧栏时钟在每分钟开始时刷新侧栏日期和相对时间。
	c := ui.Current()
	minute := ui.NewSignal(c.Now())
	var cancelMinute func()
	var tickMinute func()
	tickMinute = func() {
		now := c.Now()
		minute.Set(now)
		cancelMinute = c.After(now.Truncate(time.Minute).Add(time.Minute).Sub(now), tickMinute)
	}
	tickMinute()
	ui.OnCleanup(func() { cancelMinute() })
	return minute.Get
}

// sidebarSectionTitle 绘制列表分段的辅助标题。
func sidebarSectionTitle(title func() string, indent float32) {
	// 1. 标题沿用列表行高，无交互底色。
	t := kit.GetTheme()
	ui.Row().Style(s.Height(t.Metrics.ControlHeight), s.PaddingStart(indent), s.Align(s.Center)).Children(func() {
		t.TextRole(ui.Text(title), kit.TextCaption).Style(s.TextColor(t.Colors.TextSecondary))
	})
}

// sidebarShowMore 绘制列表续页入口。
func sidebarShowMore(label func() string, loading bool, showNext func()) {
	// 1. 文字与列表主文字起点对齐。
	t := kit.GetTheme()
	row := sidebarListRow(false, false, loading).Label(label)
	sidebarRowColumns(row, nil, func() {
		t.TextRole(ui.Text(label).Style(s.SingleLine(true), s.Shrink(1), s.MinWidth(0)), kit.TextCaption).Style(s.TextColor(t.Colors.TextSecondary))
	})
	row.OnClick(showNext)
}

// sidebarRowColumns 绘制侧栏行共用的图标列和内容列。
func sidebarRowColumns(row ui.Element, icon, content func()) {
	// 1. 固定图标列，即使没有图标也保留列宽。
	t := kit.GetTheme()
	row.Style(s.Gap(t.Space(2))).Style(s.Align(s.Center)).Children(func() {
		slot := ui.Row().Style(s.Width(t.Space(4)), s.Height(t.Space(4)), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center))
		if icon != nil {
			slot.Children(icon)
		}
		content()
	})
}

// sidebarListRow 绘制侧栏列表项；搜索弹窗沿用紧凑圆角行。
func sidebarListRow[V bool | func() bool](selected V, search, disabled bool) ui.Element {
	t := kit.GetTheme()
	row := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(t.Metrics.ControlHeight), s.Padding(0, t.RowInset()), s.Justify(s.Start)).Disabled(disabled)
	if search {
		kit.StyleSelectableRow(row, selected)
	} else {
		kit.StylePanelListRow(row, selected)

	}
	return row
}

// sidebarStatusDot 绘制侧栏的六像素状态点。
func sidebarStatusDot(color s.Color, label string) {
	// 1. 绘制固定大小的圆点并标明状态。
	side := kit.GetTheme().Space(3) / 2
	ui.Box().Style(s.Width(side), s.Height(side), s.NoShrink(true), s.Radius(kit.RadiusFull), s.Background(color)).Label(label)
}

// sidebarProjectMenu 列出项目写入和移动操作。
func (d *Desktop) sidebarProjectMenu(group sidebarProject, keys []string) []kit.MenuItem {
	// 1. 用同一次可见排序计算上下移目标；占用项目显示禁删原因。
	key, name := group.key(), d.sidebarProjectName(group)
	index := slices.Index(keys, key)
	deleteItem := kit.MenuItem{Title: d.t("delete"), Danger: !group.project.HasConversations, Disabled: group.project.HasConversations, OnSelect: func() {
		d.confirm = confirmation{Kind: "delete-project", Server: group.server, Location: group.location(), Name: name}
		d.confirmOpen = true
		d.dialogsChanged.Notify()
	}}
	if group.project.HasConversations {
		reason := d.t("sidebar.project.deleteUnavailable")
		if d.isTouchPlatform() {
			deleteItem.State = func() kit.MenuItemState { return kit.MenuItemState{Disabled: true, Description: reason} }
		} else {
			deleteItem.Tooltip = reason
		}
	}
	return []kit.MenuItem{
		{Title: d.t("rename"), OnSelect: func() {
			d.confirm = confirmation{Kind: "rename-project", Server: group.server, Location: group.location(), Name: name}
			d.renameText = name
			d.confirmOpen = true
			d.dialogsChanged.Notify()
		}},
		deleteItem,
		{Separator: true},
		{Title: d.t("sidebar.order.up"), Disabled: index <= 0, OnSelect: func() { d.moveSidebarProject(keys, key, index-1) }},
		{Title: d.t("sidebar.order.down"), Disabled: index < 0 || index >= len(keys)-1, OnSelect: func() { d.moveSidebarProject(keys, key, index+1) }},
	}
}

// moveSidebarProject 保存移动后的可见顺序。
func (d *Desktop) moveSidebarProject(keys []string, key string, to int) {
	defer d.sidebarChanged.Notify()
	// 1. 没有发生移动时保留原偏好。
	from := slices.Index(keys, key)
	if from < 0 || to < 0 || to >= len(keys) || from == to {
		return
	}
	order := slices.Delete(slices.Clone(keys), from, from+1)
	order = slices.Insert(order, to, key)
	d.preferences.ProjectManualOrder = mergeVisibleProjectOrder(d.preferences.ProjectManualOrder, order)
	d.savePreferencesWithToast()
}

// sidebarProjectName 返回项目名或目录末段。
func (d *Desktop) sidebarProjectName(group sidebarProject) string {
	// 1. 未归属没有远端项目名称。
	if group.project.Directory == "" {
		return d.t("sidebar.project.unassigned")
	}
	return cmp.Or(group.project.Name, filepath.Base(group.project.Directory))
}

// isSidebarProjectRunning 项目是否含当前来源的运行对话？
func (d *Desktop) isSidebarProjectRunning(group sidebarProject) bool {
	// 1. 仅检查已知位置的未归档对话。
	for _, id := range group.server.runningConversations {
		conv := d.getSidebarConversation(group.server, id)
		if conv.ID != "" && isSidebarConversationVisible(conv, d.sidebarSource) && getSidebarWorkLocation(conv) == group.location() {
			return true
		}
	}
	return false
}

// sidebarPageFooter 为失败页和可翻页的列表显示操作。
func (d *Desktop) sidebarPageFooter(page *sidebarConversationPage, name string, load func(bool)) {
	// 1. 错误仍显示已有结果；有游标时重试该次翻页。
	switch {
	case page.err != nil:
		kit.Button(fmt.Sprintf(d.t("sidebar.read.retry"), name)).OnClick(func() {
			load(page.retryReset)
		})
	case page.loading && len(page.entries) == 0:
		kit.InlineHint(d.t("loading"), true)
	case page.next != (dao.RecordCursor[defs.ConversationID]{}):
		sidebarShowMore(func() string { return d.t("sidebar.showMore") }, page.loading, func() { load(false) })
	}
}

// hasSidebarServerAttention 是否有未能完整返回项目或时间列表的可见档案？
func (d *Desktop) hasSidebarServerAttention() bool {
	for _, profile := range d.getServerProfiles() {
		if slices.Contains(d.preferences.HiddenServers, profile.ID) {
			continue
		}
		server := d.serverConnections[profile.ID]
		if server != nil && server.connectionState == runtimeclient.ConnectionConnected && !server.projectListUnsupported && (server.projectsLoading || server.projectsError != nil || server.timePage != nil && server.timePage.err != nil) {
			return true
		}
	}
	return false
}

// sidebarServerFooters 在列表底部显示搜索范围和读取提示。
func (d *Desktop) sidebarServerFooters(search bool) bool {
	// 1. 未搜索的档案与无匹配分别呈现。
	attention := false
	for _, profile := range d.getServerProfiles() {
		if slices.Contains(d.preferences.HiddenServers, profile.ID) {
			continue
		}
		server := d.serverConnections[profile.ID]
		if server == nil {
			continue
		}
		if server.connectionState != runtimeclient.ConnectionConnected {
			if search {
				attention = true
				kit.InlineHint(fmt.Sprintf(d.t("sidebar.search.offline"), d.getServerProfileName(server)), false)
			}
			continue
		}
		if server.projectListUnsupported {
			continue
		}
		if server.projectsError != nil && (!search || server.searchPage == nil) {
			attention = true
			kit.Button(fmt.Sprintf(d.t("sidebar.read.retry"), d.getServerProfileName(server))).OnClick(func() {
				d.loadSidebarProjects(server)
			})
		} else if !server.projectsLoaded && server.projectsLoading && (!search || server.searchPage == nil) {
			attention = true
			kit.InlineHint(d.t("loading"), true)
		}
	}
	return attention
}

// getSidebarConversations 合并各服的时间页或搜索页，保留每项的服务器身份。
func (d *Desktop) getSidebarConversations(search bool) []sidebarConversation {
	// 1. 时间页使用可见档案已有的结果，搜索页只使用在线档案。
	var result []sidebarConversation
	for _, profile := range d.getServerProfiles() {
		server := d.serverConnections[profile.ID]
		if server == nil || server.projectListUnsupported || slices.Contains(d.preferences.HiddenServers, profile.ID) || search && !d.isSidebarQueryable(server) {
			continue
		}
		page := server.timePage
		if search {
			page = server.searchPage
		}
		if page == nil {
			continue
		}
		for _, entry := range page.entries {
			result = append(result, sidebarConversation{server: server, entry: entry})
		}
	}
	// 2. 从已知记录打开离线档案时，时间列表保留目标行的打开或重试状态。
	if opening := d.opening; !search && opening != nil && opening.tab.workspace.record.ID != "" && !slices.ContainsFunc(result, func(row sidebarConversation) bool {
		return row.server == opening.tab.workspace.server && row.entry.Conversation.ID == opening.tab.workspace.record.ID
	}) && !d.isSidebarQueryable(opening.tab.workspace.server) {
		result = append(result, sidebarConversation{server: opening.tab.workspace.server, entry: dao.ConversationListEntry{Conversation: opening.tab.workspace.record}})
	}
	slices.SortStableFunc(result, func(a, b sidebarConversation) int {
		return cmp.Compare(b.entry.Conversation.UpdatedAt, a.entry.Conversation.UpdatedAt)
	})
	return result
}

// sidebarTimeView 绘制混排的时间列表及每服分页按钮。
func (d *Desktop) sidebarTimeView(minute func() time.Time) {
	// 1. 合并之后才按窗口当地日期分组。
	rows := ui.NewMemoFunc(func() []sidebarConversation {
		d.sidebarChanged.Get()
		d.navigationChanged.Get()
		d.connectionChanged.Get()
		return d.getSidebarConversations(false)
	}, nil)
	ui.Show(func() bool {
		rows := rows.Get()
		empty := len(rows) == 0 && !d.hasSidebarServerAttention()
		if empty {
			for _, server := range d.serverConnections {
				if d.isSidebarQueryable(server) && server.timePage != nil && server.timePage.loading {
					empty = false
					break
				}
			}
		}
		return empty
	}, d.sidebarEmptyView)
	t := kit.GetTheme()
	key := func(row sidebarConversation) draftKey {
		return draftKey{row.server.profileID, row.entry.Conversation.ID}
	}
	groupNames := ui.NewMemoFunc(func() map[draftKey]string {
		now := minute().In(time.Local)
		names := make(map[draftKey]string)
		previous := ""
		for _, row := range rows.Get() {
			group := getConversationGroup(row.entry.Conversation.UpdatedAt, now)
			if group != previous {
				names[key(row)] = group
				previous = group
			}
		}
		return names
	}, nil)
	ui.ForStore(rows, key, func(row *ui.Store[sidebarConversation]) {
		listed := row.Peek()
		rowKey := key(listed)
		ui.DynamicOn(func() string { return groupNames.Get()[rowKey] }, func(group string) {
			if group == "" {
				return
			}
			sidebarSectionTitle(func() string { return d.t(group) }, t.Space(9))
		})
		d.conversationRowView(listed.server, func() dao.ConversationListEntry { return row.Get().entry }, minute, false, "")
	})
	ui.Dynamic(func() {
		d.sidebarChanged.Get()
		d.connectionChanged.Get()
		d.sidebarServerFooters(false)
		for _, profile := range d.getServerProfiles() {
			server := d.serverConnections[profile.ID]
			if server == nil || !d.isSidebarQueryable(server) || server.timePage == nil {
				continue
			}
			page := server.timePage
			d.sidebarPageFooter(page, d.getServerProfileName(server), func(reset bool) { d.loadSidebarPage(server, page, nil, "", reset) })
		}
	})
}

// openSidebarSearch 打开独立的跨服搜索对话框并恢复上次词。
func (d *Desktop) openSidebarSearch() {
	// 1. 保留输入，只重启本次搜索。
	d.sidebarSearchOpen, d.sidebarSearchFocus = true, true
	d.refreshSidebarSearch()
}

// refreshSidebarSearch 作废旧查询，为每台可用服务器并发安排首页。
func (d *Desktop) refreshSidebarSearch() {
	defer d.sidebarChanged.Notify()
	defer d.dialogsChanged.Notify()
	// 1. 换词或改变搜索范围时先取消旧请求和清空高亮。
	if d.sidebarSearchCancel != nil {
		d.sidebarSearchCancel()
		d.sidebarSearchCancel = nil
	}
	d.sidebarSearchHighlight = draftKey{}
	for _, server := range d.serverConnections {
		server.searchPage = nil
	}
	if !d.sidebarSearchOpen || strings.TrimSpace(d.conversationSearch) == "" {
		return
	}
	d.sidebarSearchCtx, d.sidebarSearchCancel = context.WithCancel(d.ctx)
	for _, server := range d.serverConnections {
		d.loadSidebarSearchPage(server, true)
	}
}

// loadSidebarSearchPage 给本次搜索的一台服务器请求首页或续页。
func (d *Desktop) loadSidebarSearchPage(server *serverConnection, reset bool) {
	// 1. 空词和不参与搜索的服务器不发请求。
	query := strings.TrimSpace(d.conversationSearch)
	if query == "" || d.sidebarSearchCtx == nil || !d.isSidebarQueryable(server) {
		return
	}
	if server.searchPage == nil {
		server.searchPage = &sidebarConversationPage{}
	}
	d.loadSidebarPage(server, server.searchPage, nil, query, reset)
}

// sidebarSearchDialogView 绘制跨服输入、结果、分页和逐服状态。
func (d *Desktop) sidebarSearchDialogView() {
	// 1. 输入框保持焦点，方向键移动结果高亮。
	open := ui.NewSignal(d.sidebarSearchOpen)
	ui.Watch(func() bool { d.dialogsChanged.Get(); return d.sidebarSearchOpen }, func(v, _ bool) { open.Set(v) })

	ui.Watch(open.Get, func(v, _ bool) {
		if !v {
			d.sidebarSearchOpen = false
			d.refreshSidebarSearch()
		}
	})
	kit.Dialog(open, d.t("search.conversations"), func() {
		ui.Dynamic(func() {
			d.sidebarChanged.Get()
			d.connectionChanged.Get()
			if strings.TrimSpace(d.conversationSearch) == "" {
				kit.InlineHint(d.t("sidebar.search.hint"), false)
				return
			}
			// 2. 搜索页独立于主列表，分开显示错误和空结果。
			rows := d.getSidebarConversations(true)
			servers := 0
			for _, profile := range d.getServerProfiles() {
				if !slices.Contains(d.preferences.HiddenServers, profile.ID) {
					servers++
				}
			}
			for _, row := range rows {
				location := getSidebarWorkLocation(row.entry.Conversation)
				project := d.t("sidebar.project.unassigned")
				if location.Directory != "" {
					project = filepath.Base(location.Directory)
					for _, record := range row.server.projects {
						if record.Directory == location.Directory && record.ExecutorID == location.ExecutorID {
							project = cmp.Or(record.Name, project)
							break
						}
					}
				}
				if servers > 1 {
					project = d.getServerProfileName(row.server) + "  " + project
				}
				d.conversationRowView(row.server, func() dao.ConversationListEntry { return row.entry }, nil, false, project)
			}
			attention := d.sidebarServerFooters(true)
			searched := false
			for _, profile := range d.getServerProfiles() {
				server := d.serverConnections[profile.ID]
				if server == nil || !d.isSidebarQueryable(server) || server.searchPage == nil {
					continue
				}
				page := server.searchPage
				searched = searched || page.loaded
				attention = attention || page.loading || page.err != nil
				d.sidebarPageFooter(page, d.getServerProfileName(server), func(reset bool) { d.loadSidebarSearchPage(server, reset) })
			}
			if len(rows) == 0 && !attention {
				if searched {
					kit.InlineHint(d.t("no.matching.conversations"), false)
				} else {
					kit.InlineHint(d.t("sidebar.search.unavailable"), false)
				}
			}
		})
	}, kit.DialogOpt{Body: kit.DialogBodyList, HeaderExtra: func() {
		value := ui.NewSignal(d.conversationSearch)
		input := kit.SearchField(value, kit.SearchFieldOpt{Placeholder: d.t("search.conversations"), FocusOnOpen: true})
		input.OnChange(func() { d.conversationSearch = value.Peek(); d.refreshSidebarSearch() })
		input.OnTextKey(d.handleSidebarSearchKey)
	}})
}

// handleSidebarSearchKey 处理对话框选择键，返回是否消费按键？
func (d *Desktop) handleSidebarSearchKey(key ui.TextKey) bool {
	// 1. Esc 关闭；方向键和 Enter 使用当前搜索结果。
	if key.Mods != 0 {
		return false
	}
	if key.Key == ui.KeyEscape {
		d.sidebarSearchOpen = false
		d.refreshSidebarSearch()
		return true
	}
	if key.Key != ui.KeyUp && key.Key != ui.KeyDown && key.Key != ui.KeyEnter {
		return false
	}
	rows := d.getSidebarConversations(true)
	if len(rows) == 0 {
		return false
	}
	index := slices.IndexFunc(rows, func(row sidebarConversation) bool {
		return d.sidebarSearchHighlight == (draftKey{row.server.profileID, row.entry.Conversation.ID})
	})
	if key.Key == ui.KeyEnter {
		row := rows[max(0, index)]
		d.sidebarSearchOpen = false
		d.refreshSidebarSearch()
		d.openSidebarConversation(row.server, row.entry.Conversation)
		return true
	}
	if key.Key == ui.KeyDown {
		index = min(index+1, len(rows)-1)
	} else if index < 0 {
		index = len(rows) - 1
	} else {
		index = max(0, index-1)
	}
	defer d.sidebarChanged.Notify()
	d.sidebarSearchHighlight = draftKey{rows[index].server.profileID, rows[index].entry.Conversation.ID}
	return true
}
