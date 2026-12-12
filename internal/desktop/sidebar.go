package desktop

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"github.com/egoist/mygo/ui"
)

const sidebarRequestTimeout = 10 * time.Second

// 侧栏的 Lucide 线性图标，描边宽度和颜色继承方式与组件库一致。
var (
	iconMail = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">
		<rect x="2" y="4" width="20" height="16" rx="2"/><path d="m22 7-8.97 5.7a1.94 1.94 0 0 1-2.06 0L2 7"/></svg>`))
	iconMonitor = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">
		<rect x="2" y="3" width="20" height="14" rx="2"/><path d="M8 21h8m-4-4v4"/></svg>`))
	iconServer = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">
		<rect x="2" y="2" width="20" height="8" rx="2"/><rect x="2" y="14" width="20" height="8" rx="2"/><path d="M6 6h.01M6 18h.01"/></svg>`))
)

// sidebarView 绘制设置导航或对话侧栏。
func (d *Desktop) sidebarView(c *ui.Context) {
	// 1. 设置使用单独的导航。
	if d.page != "" {
		d.settingsNavView(c)
		return
	}

	t := kit.GetTheme(c)
	minimal := t.Style.ChromeStyle == kit.ChromeStyleMinimal
	island := t.Style.WorkspaceStyle == kit.WorkspaceStyleIsland
	ui.Column(c).Fill().Gap(0).Children(func() {
		// 2. 绘制目录、时间或归档列表。
		if island {
			d.sidebarHeaderView(c).Grow(0).Shrink(0).Height(t.Metrics.TabBarHeight)
		} else {
			kit.PanelTopBar(c, func() ui.Element { return d.sidebarHeaderView(c) })
		}
		if !minimal {
			d.sidebarConversationsView(c)
			return
		}
		ui.Column(c).Grow(1).Shrink(1).MinHeight(0).Gap(0).Children(func() { d.sidebarConversationsView(c) })
		// 3. 精简外壳把服务器和设置入口放在侧栏底部。
		footer := ui.Row(c).Shrink(0).Height(t.Metrics.HeaderHeight).AlignItems(ui.Center).Gap(t.Space(1)).Padding(0, t.Space(2))
		if !island {
			footer.BorderWidth(1, 0, 0, 0).BorderColor(t.Colors.BorderVariant)
		}
		footer.Children(kit.IconButtonGroup(c, kit.IconButtonCompact, func() {
			d.serverStatusMenu(c)
			ui.Spacer(c)
			d.settingsButton(c)
		}))
	})
}

// sidebarConversationsView 显示当前对话列表。
func (d *Desktop) sidebarConversationsView(c *ui.Context) {
	// 1. 按当前视图选择归档、时间或目录列表。
	switch {
	case d.archived:
		d.sidebarArchiveView(c)
	case d.preferences.SidebarView == "time":
		d.sidebarTimeView(c)
	default:
		d.sidebarProjectsView(c)
	}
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
		d.window.Update(func() { d.handleSidebarProjects(server, request, projects, err) })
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
		d.window.Update(func() { d.handleSidebarPage(server, page, requestID, request, reset, result, err) })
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
				return entry.Conversation
			}
		}
	}
	if cached := server.runningLocations[id]; cached != nil {
		return cached.conversation
	}
	return defs.Conversation{}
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

// sidebarList 绘制可滚动的侧栏行；没有记录时，提示占满标题栏下方剩余空间。
func (d *Desktop) sidebarList(c *ui.Context, empty bool, rows func()) {
	if empty {
		kit.EmptyState(c, d.t("no.conversations"), "")
		return
	}
	panelListViewport(ui.Scroll(c.Key(d.preferences.SidebarView)), 0).FillWidth().Children(func() { ui.Column(c).FillWidth().Gap(0).Children(rows) })
}

// sidebarProjectsView 绘制全服项目、展开页和逐服状态。
func (d *Desktop) sidebarProjectsView(c *ui.Context) {
	// 1. 展开由活跃度和显式偏好决定，显示顺序独立。
	t := kit.GetTheme(c)
	projects := d.getSidebarProjects()
	d.sidebarList(c, len(projects) == 0 && !d.hasSidebarServerAttention(), func() {
		expanded := d.getExpandedSidebarProjects(projects)
		projects = sortSidebarProjects(projects, d.preferences.ProjectManualOrder)
		keys := make([]string, 0, len(projects))
		for _, group := range projects {
			if group.project.Directory != "" {
				keys = append(keys, group.key())
			}
		}
		keys = uniqueProjectOrder(keys)
		// 2. 按组绘制组头和对话，在相邻组之间留空白。
		for index, group := range projects {
			rowID := sidebarProjectRowID{profileID: group.server.profileID, projectKey: group.key()}
			groupRow := ui.Column(c.Key(rowID)).FillWidth().Gap(0)
			if index > 0 {
				groupRow.Margin(t.Space(2), 0, 0, 0)
			}
			groupRow.Children(func() {
				open := expanded[rowID.projectKey]
				d.sidebarProjectHeader(c, group, rowID, open, keys)
				location := group.location()
				page := group.server.projectPages[location]
				reading := d.workspace.record
				showReading := group.server == d.serverConnection && reading.ID != "" && isSidebarConversationVisible(reading, d.sidebarSource) && getSidebarWorkLocation(reading) == location
				showPage := open && group.project.LatestUpdatedAt != 0 && page != nil
				if showPage {
					for _, entry := range page.entries {
						d.conversationRowView(c, group.server, entry, c.Now(), true, "")
						if entry.Conversation.ID == reading.ID {
							showReading = false
						}
					}
					if d.isSidebarQueryable(group.server) {
						d.sidebarPageFooter(c, page, d.sidebarProjectName(group), func(reset bool) { d.loadSidebarProjectPage(group, reset) })
					}
				}
				if showReading {
					entry := dao.ConversationListEntry{Conversation: reading}
					for _, info := range d.workspace.sessionInfos {
						if info.Session.ID == reading.RootSessionID {
							entry.RootSession = info.Session
							break
						}
					}
					d.conversationRowView(c, group.server, entry, c.Now(), true, "")
				}
			})
		}
		d.sidebarServerFooters(c, false)
	})
}

// sidebarProjectHeader 绘制项目组头、机器和父目录，以及折叠、操作和拖动控件。
func (d *Desktop) sidebarProjectHeader(c *ui.Context, group sidebarProject, rowID sidebarProjectRowID, expanded bool, keys []string) {
	// 1. 取项目名，并按 Executor 选择机器名和图标。
	t := kit.GetTheme(c)
	location, key := group.location(), rowID.projectKey
	name := d.sidebarProjectName(group)
	machine := d.getServerProfileName(group.server)
	machineIcon := iconMonitor
	if location.Directory == "" && group.server.profileID != localServerID {
		machineIcon = iconServer
	}
	if location.ExecutorID != "" && location.ExecutorID != defs.LocalExecutorID {
		machineIcon = iconServer
		machine = location.ExecutorID
		if group.server.connectionState == runtimeclient.ConnectionConnected {
			d.loadExecutors(group.server)
		}
		for _, executor := range group.server.executors {
			if executor.ID == location.ExecutorID {
				machine = cmp.Or(getSingleLine(executor.Description), executor.ID)
				break
			}
		}
	}
	arrow := kit.IconChevronRight
	if expanded {
		arrow = kit.IconChevronDown
	}
	titleHeight, metadataHeight := t.Space(6), t.Space(4)
	header := ui.ButtonBase(c.Key("project-header")).FillWidth().Height(titleHeight+metadataHeight+t.Space(1)).
		Column().Gap(0).Padding(0, t.Space(3)).Justify(ui.Start).AlignItems(ui.Start).Label(name).Expanded(expanded)
	dropTarget := false
	if location.Directory != "" {
		// 2. 只让真实项目的组头接受组头拖拽。
		header.Drag(rowID)
		dragged, over := ui.DragOver[sidebarProjectRowID](header)
		dropTarget = over && dragged != rowID
		if dragged, dropped := ui.Drop[sidebarProjectRowID](header); dropped && dragged != rowID {
			d.moveSidebarProject(keys, dragged.projectKey, slices.Index(keys, key))
			c.AnimationFrame()
		}
	}
	kit.StyleListSectionHeader(c, header, titleHeight, dropTarget)
	items := d.sidebarProjectMenu(group, keys)
	header.Children(func() {
		// 3. 标题行显示折叠箭头、项目名和操作；元信息在下一行使用整列宽度。
		ui.Row(c).FillWidth().Height(titleHeight).Shrink(0).Gap(0).AlignItems(ui.Start).Children(func() {
			ui.Row(c).Size(kit.IconSizeLarge, t.Metrics.ControlHeight).Shrink(0).Margin(0, t.Space(2), 0, 0).Center().Children(func() {
				ui.Icon(c, arrow).Size(kit.IconSizeLarge, kit.IconSizeLarge).TextColor(t.Colors.TextMetadata)
			})
			ui.Row(c).Grow(1).MinWidth(0).Height(t.Metrics.CompactHeight).Margin(t.Space(1), 0, 0, 0).Gap(t.Space(2)).AlignItems(ui.Center).Children(func() {
				t.TextRole(ui.Text(c, name).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0), kit.TextUI).TextColor(t.Colors.TextSupporting)
				if !expanded && d.isSidebarProjectRunning(group) {
					sidebarStatusDot(c, t.Colors.Accent, d.t("running"))
				}
			})
			if location.Directory != "" {
				ui.Row(c).Height(t.Metrics.ControlHeight).Shrink(0).Gap(t.Space(1)).AlignItems(ui.Center).Children(kit.IconButtonGroup(c, kit.IconButtonCompact, func() {
					newButton := kit.IconButtonTip(c.Key("new"), kit.IconPlus, d.t("sidebar.project.new"))
					menuButton := kit.IconButtonTip(c.Key("actions"), kit.IconEllipsis, d.t("sidebar.project.actions"))
					kit.MenuButton(c, menuButton, items)
					kit.RevealListRowActions(header, newButton, menuButton)
					if newButton.Clicked() {
						d.startProjectConversation(group.server, location)
					}
				}))
			}
		})
		// 4. 先按原宽排机器名和父目录；两段都长时各留一半，短的一段把余量让给另一段。
		parent := getSidebarProjectParent(location.Directory)
		gap := t.Space(2)
		ui.Row(c).FillWidth().Height(metadataHeight).Shrink(0).PaddingStart(t.Space(6)).Gap(gap).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, machineIcon).Size(kit.IconSizeSmall, kit.IconSizeSmall).Shrink(0).TextColor(t.Colors.TextMetadata)
			metadata := ui.Row(c).Grow(1).MinWidth(0).Height(metadataHeight).Gap(gap).AlignItems(ui.Center)
			width := metadata.LayoutBounds().W
			if parent != "" {
				metadata.Draw(func(p *ui.Painter, r ui.Rect) {
					if r.W != width {
						p.AnimationFrame()
					}
				})
			}
			metadata.Children(func() {
				machineText := t.TextRole(ui.Text(c, machine).Height(metadataHeight).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0), kit.TextCaption).TextColor(t.Colors.TextMetadata)
				if parent == "" {
					return
				}
				span := ui.Span{Font: t.Typography.Font, Size: t.Typography.CaptionSize, Weight: 400, Color: t.Colors.TextMetadata}
				span.Text = parent
				pathWidth, _ := c.MeasureText(0, span)
				textWidth := max(0, width-gap)
				machineText.MaxWidth(textWidth - min(pathWidth, textWidth/2))
				ui.Box(c).Grow(1).MinWidth(0).Height(metadataHeight).Label(parent).Draw(func(p *ui.Painter, r ui.Rect) {
					span.Text = truncateSidebarWorkPath(parent, func(text string) bool {
						span.Text = text
						w, _ := p.MeasureText(0, span)
						return w <= r.W
					})
					_, h := p.MeasureText(0, span)
					p.RichText(r.X, r.Y+(r.H-h)/2, 0, span)
				})
			})
		})
	})
	// 5. 处理组头菜单、提示和展开切换。
	if location.Directory != "" {
		kit.ContextMenu(c, header, items)
		kit.Tooltip(c, header, location.Directory)
	}
	if header.Clicked() {
		if d.preferences.ProjectExpanded == nil {
			d.preferences.ProjectExpanded = make(map[string]bool)
		}
		d.preferences.ProjectExpanded[key] = !expanded
		if !expanded && group.project.LatestUpdatedAt != 0 && group.server.projectPages[location] == nil {
			d.loadSidebarProjectPage(group, true)
		}
		d.savePreferencesWithToast()
		c.AnimationFrame()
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
	_, directory := getWorkLocation(conv)
	search := searchProject != ""
	var timestamp, directoryLabel string
	if !search && conv.UpdatedAt != 0 {
		timestamp = formatRelativeTime(conv.UpdatedAt, now, d.t)
	}
	if !isProjectRow && !search {
		if directory != "" {
			directoryLabel = filepath.Base(directory)
		}
		if !d.archived && len(d.getServerProfiles()) > 1 {
			directoryLabel = strings.TrimSpace(d.getServerProfileName(server) + "  " + directoryLabel)
		}
	}
	twoLines := !isProjectRow && !search && (directoryLabel != "" || timestamp != "")
	if search {
		selected = d.sidebarSearchHighlight == rowKey
	}
	row := sidebarListRow(c.Key(rowKey), selected, search, false).Label(title).
		Description(strings.TrimSpace(searchProject + directoryLabel + "  " + timestamp))
	if twoLines {
		row.Height(sidebarRowHeight).AlignItems(ui.Stretch)
	}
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
	statusIcon := func() {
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
	}
	primaryLine := func() {
		titleText = t.TextRole(ui.Text(c, title).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0), kit.TextUI).TextColor(titleColor)

		// 3. 项目的相对时间和操作共用右对齐列，切换时标题宽度不变。
		if isProjectRow {
			trailing := ui.Row(c).MinWidth(t.Metrics.ControlHeight).MaxWidthPercent(50).Height(t.Metrics.ControlHeight).Shrink(0).Justify(ui.End).AlignItems(ui.Center)
			trailing.Children(func() {
				if timestamp != "" {
					stamp := t.TextRole(ui.Text(c, timestamp).SingleLine().Shrink(1).MinWidth(0), kit.TextCaption).TextColor(t.Colors.Muted)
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
		if search {
			t.TextRole(ui.Text(c, searchProject).SingleLine().Shrink(1).MinWidth(0).MaxWidthPercent(50), kit.TextCaption).TextColor(t.Colors.Muted)
		}
		actions := ui.Row(c).Shrink(0).AlignItems(ui.Center).Children(func() {
			action := kit.IconButtonTip(c, kit.IconEllipsis, d.t("conversation.actions"))
			closed = kit.MenuButton(c, action, items)
		})
		if !showActions {
			actions.Opacity(0).PassThrough()
			if search {
				actions.Absolute().Right(t.Space(3))
			}
		}
	}
	if twoLines {
		row.Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(0).Children(func() {
				sidebarRowColumns(c, ui.Row(c).Height(t.Space(7)), statusIcon, primaryLine)
				ui.Row(c).Padding(0, 0, 0, t.Space(6)).Gap(t.Space(2)).AlignItems(ui.Center).Children(func() {
					if directoryLabel != "" {
						t.TextRole(ui.Text(c, directoryLabel).SingleLine().Ellipsis("…").Grow(1).MinWidth(0), kit.TextCaption).TextColor(t.Colors.Muted)
					} else {
						ui.Spacer(c)
					}
					if timestamp != "" {
						t.TextRole(ui.Text(c, timestamp).SingleLine().Shrink(0), kit.TextCaption).TextColor(t.Colors.Muted)
					}
				})
			})
		})
	} else {
		sidebarRowColumns(c, row, statusIcon, primaryLine)
	}
	closed = kit.ContextMenu(c, row, items) || closed
	d.handleMenuClosed(tab, closed)

	// 4. 提示完整目录和被截断的标题，打开被选中的对话。
	full, _ := c.MeasureText(0, ui.Span{Text: title, Font: t.Typography.Font, Size: t.Typography.BodySize, Weight: 400})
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

// sidebarRowColumns 绘制侧栏行共用的图标列和内容列。
func sidebarRowColumns(c *ui.Context, row ui.Element, icon, content func()) {
	// 1. 固定图标列，即使没有图标也保留列宽。
	t := kit.GetTheme(c)
	row.Gap(t.Space(2)).AlignItems(ui.Center).Children(func() {
		slot := ui.Row(c).Size(t.Space(4), t.Space(4)).Shrink(0).Center()
		if icon != nil {
			slot.Children(icon)
		}
		kit.IconButtonGroup(c, kit.IconButtonCompact, content)()
	})
}

// sidebarListRow 绘制侧栏列表项；搜索弹窗沿用紧凑圆角行。
func sidebarListRow(c *ui.Context, selected, search, disabled bool) ui.Element {
	t := kit.GetTheme(c)
	row := ui.ButtonBase(c).FillWidth().Height(t.Metrics.ControlHeight).Padding(0, t.Space(3)).Justify(ui.Start).Disabled(disabled)
	if search {
		kit.StyleSelectableRow(c, row, selected)
	} else {
		kit.StylePanelListRow(c, row, selected)
	}
	return row
}

// sidebarStatusDot 绘制侧栏的六像素状态点。
func sidebarStatusDot(c *ui.Context, color ui.Color, label string) {
	// 1. 绘制固定大小的圆点并标明状态。
	ui.Box(c).Size(6, 6).Shrink(0).Radius(kit.RadiusFull).Background(color).Label(label)
}

// sidebarProjectMenu 列出项目写入和移动操作。
func (d *Desktop) sidebarProjectMenu(group sidebarProject, keys []string) []kit.MenuItem {
	// 1. 用同一次可见排序计算上下移目标；占用项目显示禁删原因。
	key, name := group.key(), d.sidebarProjectName(group)
	index := slices.Index(keys, key)
	deleteLabel := d.t("delete")
	if group.project.HasConversations {
		deleteLabel = d.t("sidebar.project.deleteUnavailable")
	}
	return []kit.MenuItem{
		{Title: d.t("rename"), OnSelect: func() {
			d.confirm = confirmation{Kind: "rename-project", Server: group.server, Location: group.location(), Name: name}
			d.renameText = name
			d.confirmOpen = true
		}},
		{Title: deleteLabel, Danger: true, Disabled: group.project.HasConversations, OnSelect: func() {
			d.confirm = confirmation{Kind: "delete-project", Server: group.server, Location: group.location(), Name: name}
			d.confirmOpen = true
		}},
		{Separator: true},
		{Title: d.t("sidebar.order.up"), Disabled: index <= 0, OnSelect: func() { d.moveSidebarProject(keys, key, index-1) }},
		{Title: d.t("sidebar.order.down"), Disabled: index < 0 || index >= len(keys)-1, OnSelect: func() { d.moveSidebarProject(keys, key, index+1) }},
	}
}

// moveSidebarProject 保存移动后的可见顺序。
func (d *Desktop) moveSidebarProject(keys []string, key string, to int) {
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
func (d *Desktop) sidebarPageFooter(c *ui.Context, page *sidebarConversationPage, name string, load func(bool)) {
	// 1. 错误仍显示已有结果；有游标时重试该次翻页。
	switch {
	case page.err != nil:
		if kit.Button(c.Key([2]any{page, "retry"}), fmt.Sprintf(d.t("sidebar.read.retry"), name)).Clicked() {
			load(page.retryReset)
		}
	case page.loading && len(page.entries) == 0:
		kit.InlineHint(c, d.t("loading"), true)
	case page.next != (dao.RecordCursor[defs.ConversationID]{}):
		t := kit.GetTheme(c)
		label := d.t("sidebar.showMore")
		row := sidebarListRow(c.Key([2]any{page, "more"}), false, false, page.loading).Label(label)
		sidebarRowColumns(c, row, nil, func() {
			t.TextRole(ui.Text(c, label).SingleLine().Shrink(1).MinWidth(0), kit.TextCaption).TextColor(t.Colors.Muted)
		})
		if row.Clicked() {
			load(false)
		}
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
func (d *Desktop) sidebarServerFooters(c *ui.Context, search bool) bool {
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
				kit.InlineHint(c.Key(profile.ID), fmt.Sprintf(d.t("sidebar.search.offline"), d.getServerProfileName(server)), false)
			}
			continue
		}
		if server.projectListUnsupported {
			continue
		}
		if server.projectsError != nil && (!search || server.searchPage == nil) {
			attention = true
			if kit.Button(c.Key("retry-projects-"+profile.ID), fmt.Sprintf(d.t("sidebar.read.retry"), d.getServerProfileName(server))).Clicked() {
				d.loadSidebarProjects(server)
			}
		} else if !server.projectsLoaded && server.projectsLoading && (!search || server.searchPage == nil) {
			attention = true
			kit.InlineHint(c.Key("loading-"+profile.ID), d.t("loading"), true)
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
func (d *Desktop) sidebarTimeView(c *ui.Context) {
	// 1. 合并之后才按窗口当地日期分组。
	rows := d.getSidebarConversations(false)
	empty := len(rows) == 0 && !d.hasSidebarServerAttention()
	if empty {
		for _, server := range d.serverConnections {
			if d.isSidebarQueryable(server) && server.timePage != nil && server.timePage.loading {
				empty = false
				break
			}
		}
	}
	d.sidebarList(c, empty, func() {
		group := ""
		t := kit.GetTheme(c)
		for _, row := range rows {
			if next := getConversationGroup(row.entry.Conversation.UpdatedAt, c.Now().In(time.Local)); next != group {
				group = next
				ui.Row(c.Key(group)).Height(t.Metrics.ControlHeight).Padding(0, 0, 0, t.Space(9)).AlignItems(ui.Center).Children(func() {
					t.TextRole(ui.Text(c, d.t(group)), kit.TextCaption).TextColor(t.Colors.Muted)
				})
			}
			d.conversationRowView(c, row.server, row.entry, c.Now(), false, "")
		}
		d.sidebarServerFooters(c, false)
		for _, profile := range d.getServerProfiles() {
			server := d.serverConnections[profile.ID]
			if server == nil || !d.isSidebarQueryable(server) || server.timePage == nil {
				continue
			}
			page := server.timePage
			d.sidebarPageFooter(c, page, d.getServerProfileName(server), func(reset bool) { d.loadSidebarPage(server, page, nil, "", reset) })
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
func (d *Desktop) sidebarSearchDialogView(c *ui.Context) {
	// 1. 输入框保持焦点，方向键移动结果高亮。
	if !d.sidebarSearchOpen {
		return
	}
	kit.Dialog(c.Key("sidebar-search"), &d.sidebarSearchOpen, d.t("search.conversations"), func() {
		input := kit.TextInputWith(c.Key("term"), &d.conversationSearch, kit.InputOpt{Placeholder: d.t("search.conversations")}).Label(d.t("search.conversations")).FillWidth()
		if d.sidebarSearchFocus {
			d.sidebarSearchFocus = false
			input.Focus()
		}
		if input.Changed() {
			d.refreshSidebarSearch()
		}
		input.OnTextKey(d.handleSidebarSearchKey)
		if strings.TrimSpace(d.conversationSearch) == "" {
			kit.InlineHint(c, d.t("sidebar.search.hint"), false)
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
			d.conversationRowView(c, row.server, row.entry, c.Now(), false, project)
		}
		attention := d.sidebarServerFooters(c, true)
		searched := false
		for _, profile := range d.getServerProfiles() {
			server := d.serverConnections[profile.ID]
			if server == nil || !d.isSidebarQueryable(server) || server.searchPage == nil {
				continue
			}
			page := server.searchPage
			searched = searched || page.loaded
			attention = attention || page.loading || page.err != nil
			d.sidebarPageFooter(c.Key("search-page-"+profile.ID), page, d.getServerProfileName(server), func(reset bool) { d.loadSidebarSearchPage(server, reset) })
		}
		if len(rows) == 0 && !attention {
			if searched {
				kit.InlineHint(c, d.t("no.matching.conversations"), false)
			} else {
				kit.InlineHint(c, d.t("sidebar.search.unavailable"), false)
			}
		}
	})
	// 3. 关闭只取消请求，保留搜索词。
	if !d.sidebarSearchOpen {
		d.refreshSidebarSearch()
	}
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
	d.sidebarSearchHighlight = draftKey{rows[index].server.profileID, rows[index].entry.Conversation.ID}
	return true
}
