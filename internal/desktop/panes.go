package desktop

import (
	"cmp"
	"context"
	"path"
	"slices"
	"strings"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/egoist/mygo/ui"
)

func (*sessionTab) isDesktopTab() {}
func (*fileTab) isDesktopTab()    {}
func (*diffTab) isDesktopTab()    {}

// newDesktopConversation 建立只有主会话标签的对话布局。
func newDesktopConversation(target readingTarget, record defs.Conversation) *desktopConversation {
	// 1. 根页和后续子页共享同一份对话记录。
	record.ID = target.ConversationID
	pane := &desktopPane{}
	conversation := &desktopConversation{server: target.server, record: record, layout: pane, selectedPane: pane}
	root := newSessionTab(conversation, target.SessionID, target.Request)
	root.composer = &sessionComposer{}
	pane.tabs = []desktopTab{root}
	conversation.lastSessionTab = root
	return conversation
}

// newSessionTab 准备一个会话的阅读页。
func newSessionTab(conversation *desktopConversation, sessionID defs.SessionID, request uint64) *sessionTab {
	// 1. 保存阅读目标和消息列表的可变状态。
	return &sessionTab{
		workspace:      conversation,
		sessionID:      sessionID,
		readingRequest: request,
		turns:          make(map[defs.TurnID]defs.Turn),
		itemExpanded:   make(map[string]bool),
		messageList:    &ui.ListState{},
		turnList:       &ui.ListState{},
	}
}

// getSelectedSessionTab 返回选中的会话；终端选中时继续使用最近进入的会话。
func (d *Desktop) getSelectedSessionTab() *sessionTab {
	if tab, ok := d.workspace.selectedPane.getSelectedTab().(*sessionTab); ok {
		return tab
	}
	return d.workspace.lastSessionTab
}

// getSelectedTab 返回本组显示的标签。
func (pane *desktopPane) getSelectedTab() desktopTab { return pane.tabs[pane.selectedTabIndex] }

// selectTab 进入指定组并选中标签；终端不改变会话面板的目标。
func (c *desktopConversation) selectTab(pane *desktopPane, index int) {
	if pane.selectedTabIndex != index {
		c.layoutChanged = true
	}
	c.selectedPane, pane.selectedTabIndex = pane, index
	if tab, ok := pane.tabs[index].(*sessionTab); ok && c.lastSessionTab != tab {
		c.lastSessionTab = tab
		c.layoutChanged = true
	}
}

// leaves 按画面顺序访问分屏树中的各组。
func (pane *desktopPane) leaves(yield func(*desktopPane) bool) {
	if pane.direction == "" {
		yield(pane)
		return
	}
	for group := range pane.first.leaves {
		if !yield(group) {
			return
		}
	}
	pane.second.leaves(yield)
}

// sessionTabs 遍历对话树上的全部会话标签，包括未选中的页。
func (c *desktopConversation) sessionTabs(yield func(*sessionTab) bool) {
	for pane := range c.layout.leaves {
		for _, item := range pane.tabs {
			if tab, ok := item.(*sessionTab); ok && !yield(tab) {
				return
			}
		}
	}
}

// getSessionPane 查找会话标签所在的组和位置。
func (c *desktopConversation) getSessionPane(id defs.SessionID) (*desktopPane, int) {
	for pane := range c.layout.leaves {
		for i, item := range pane.tabs {
			if tab, ok := item.(*sessionTab); ok && tab.sessionID == id {
				return pane, i
			}
		}
	}
	return nil, -1
}

// getSessionTab 按会话身份查找已打开的标签。
func (c *desktopConversation) getSessionTab(conversationID defs.ConversationID, id defs.SessionID) *sessionTab {
	if c.record.ID == conversationID {
		if pane, index := c.getSessionPane(id); pane != nil {
			return pane.tabs[index].(*sessionTab)
		}
	}
	return nil
}

// openSessionTab 选中已有标签，未打开时在指定组新增标签并订阅内容。
func (d *Desktop) openSessionTab(workspace *desktopConversation, pane *desktopPane, id defs.SessionID) *sessionTab {
	// 1. 在整棵树查找已有会话，只选中原来的标签。
	if group, index := workspace.getSessionPane(id); group != nil {
		workspace.selectTab(group, index)
		return group.tabs[index].(*sessionTab)
	}
	// 2. 将新标签绑定到原对话的客户端；快照和打开失败分别回到同一个标签。
	if d.opening != nil && d.opening.tab.workspace.server == workspace.server {
		return nil
	}
	tab := newSessionTab(workspace, id, workspace.getRootSessionTab().readingRequest)
	pane.tabs = append(pane.tabs, tab)
	workspace.layoutChanged = true
	workspace.selectTab(pane, len(pane.tabs)-1)
	d.subscribeSessionTab(tab)
	return tab
}

// subscribeSessionTab 订阅新增或重试的标签，错误只留在发起页。
func (d *Desktop) subscribeSessionTab(tab *sessionTab) {
	// 1. 更新标签的读取上下文和等待提示。
	if d.opening != nil && d.opening.tab.workspace.server == tab.workspace.server {
		return
	}
	if tab.cancelReading != nil {
		tab.cancelReading()
	}
	tab.readingCtx, tab.cancelReading = context.WithCancel(d.ctx)
	tab.historyError = nil
	tab.historyLoading = true
	// 2. 向所属服务器订阅该会话，快照由连接事件交付。
	target, ctx := tab.getReadingTarget(), tab.readingCtx
	if client := target.server.client; client != nil && d.window != nil {
		done := make(chan struct{})
		tab.openDone = done
		d.tasks.Go(func() {
			defer close(done)
			_, err := client.OpenConversationSession(ctx, &runtimeclient.OpenConversationRequest{ConversationID: target.ConversationID, SessionID: target.SessionID, OpenRequest: target.Request, SkipHistory: true})
			if err != nil && ctx.Err() == nil {
				d.window.Update(func() {
					if ctx.Err() == nil {
						tab.historyError, tab.historyLoading = err, false
					}
				})
			}
		})
	}
}

// closeSessionTab 移除子会话标签并归还内容订阅。
func (d *Desktop) closeSessionTab(tab *sessionTab) {
	// 1. 主会话不能关闭；移除子页后收拢空组。
	conversation := tab.workspace
	if tab.sessionID == conversation.record.RootSessionID {
		return
	}
	pane, index := conversation.getSessionPane(tab.sessionID)
	wasFollowed := conversation.lastSessionTab == tab
	conversation.removePaneTab(pane, index)
	if wasFollowed {
		conversation.lastSessionTab = conversation.getRootSessionTab()
	}
	// 2. 归还该页的读取，不影响其他会话或共享订阅。
	if tab.cancelReading != nil {
		tab.cancelReading()
	}
	target := tab.getReadingTarget()
	if client := target.server.client; client != nil {
		opened := tab.openDone
		d.tasks.Go(func() {
			if opened != nil {
				<-opened
			}
			_ = client.CloseConversationSession(d.ctx, target.ConversationID, target.SessionID)
		})
	}
}

// removePaneTab 从组中移除标签；空组收拢后回到主会话所在组。
func (c *desktopConversation) removePaneTab(pane *desktopPane, index int) {
	c.layoutChanged = true
	pane.removeTab(index)
	if len(pane.tabs) == 0 {
		c.layout = c.layout.replacePane(pane, nil)
		if c.selectedPane == pane {
			c.selectedPane, _ = c.getSessionPane(c.record.RootSessionID)
		}
	}
}

// removeTab 移除一项，原选中项被移除时改选相邻项。
func (pane *desktopPane) removeTab(index int) {
	pane.tabs = slices.Delete(pane.tabs, index, index+1)
	if index < pane.selectedTabIndex || pane.selectedTabIndex == len(pane.tabs) {
		pane.selectedTabIndex = max(0, pane.selectedTabIndex-1)
	}
}

// replacePane 替换指定叶子；替换为空时用另一侧的整棵子树接替父节点。
func (pane *desktopPane) replacePane(target, replacement *desktopPane) *desktopPane {
	if pane == target {
		return replacement
	}
	if pane.direction == "" {
		return pane
	}
	pane.first = pane.first.replacePane(target, replacement)
	if pane.first == nil {
		return pane.second
	}
	pane.second = pane.second.replacePane(target, replacement)
	if pane.second == nil {
		return pane.first
	}
	return pane
}

// moveTab 把标签插到目标组指定位置，并收拢空的来源组。
func (c *desktopConversation) moveTab(tab desktopTab, from, to *desktopPane, insertIndex int) {
	// 1. 从原组移除；同组插入位置换算为移除后的下标。
	index := slices.Index(from.tabs, tab)
	from.removeTab(index)
	if from == to && index < insertIndex {
		insertIndex--
	}
	// 2. 选中移入的标签，空来源组从树上移除。
	to.tabs = slices.Insert(to.tabs, insertIndex, tab)
	c.layoutChanged = true
	c.selectTab(to, insertIndex)
	if terminal, ok := tab.(*terminalTab); ok {
		terminal.focusRequested = true
	}
	if len(from.tabs) == 0 {
		c.layout = c.layout.replacePane(from, nil)
	}
}

// splitTab 在目标组右侧或下方新建一组，移入标签。
func (c *desktopConversation) splitTab(tab desktopTab, from, to *desktopPane, direction kit.SplitDirection) {
	// 1. 原组保留在第一侧，新组接到另一侧，再把标签移过去。
	newPane := &desktopPane{}
	c.layout = c.layout.replacePane(to, &desktopPane{direction: direction, ratio: 50, first: to, second: newPane})
	c.moveTab(tab, from, newPane, 0)
}

// desktopTabDrag 携带在同一对话中移动的标签和来源组。
type desktopTabDrag struct {
	conversation *desktopConversation
	from         *desktopPane
	tab          desktopTab
}

// paneView 绘制分屏树；每组只显示自己选中的内容，绘制结束后再应用标签操作。
func (d *Desktop) paneView(c *ui.Context, conversation *desktopConversation, pane *desktopPane) {
	// 1. 左右和上下分支都把百分比直接交给分隔控件。
	var edit func()
	var drawPane func(*desktopPane)
	drawPane = func(pane *desktopPane) {
		paneContext := c.Key(pane)
		first, second := func() { drawPane(pane.first) }, func() { drawPane(pane.second) }
		previousRatio := pane.ratio
		if pane.first == nil {
			d.paneLeafView(paneContext, conversation, pane, &edit)
		} else {
			kit.SplitPercent(paneContext, pane.direction, &pane.ratio, first, second).Fill()
		}
		if pane.ratio != previousRatio {
			conversation.layoutChanged = true
		}
	}
	drawPane(pane)
	// 2. 所有叶子画完后提交结构操作。
	if edit != nil {
		edit()
		c.AnimationFrame()
	}
}

type paneFocusKey struct{}

// paneLeafView 绘制一个标签组，标签条和阅读区接收不同的拖放操作。
func (d *Desktop) paneLeafView(c *ui.Context, conversation *desktopConversation, pane *desktopPane, edit *func()) {
	// 1. 浮岛中单独打开的会话用一行标题；其余页保留标签条。
	t := kit.GetTheme(c)
	session, isSession := pane.getSelectedTab().(*sessionTab)
	singleSessionHeader := t.Style.WorkspaceStyle == kit.WorkspaceStyleIsland && conversation.record.ID != "" && isSession && len(pane.tabs) == 1
	ui.Column(c).Fill().Gap(0).Background(t.Colors.Editor).Children(func() {
		if conversation.record.ID != "" && !singleSessionHeader {
			tail := kit.TabStrip(c.Key("tabs"), func() ([]ui.Element, int) {
				tabs := make([]ui.Element, len(pane.tabs))
				selected := pane.selectedTabIndex
				titles := make([]string, len(pane.tabs))
				for i, item := range pane.tabs {
					if tab, ok := item.(*terminalTab); ok {
						titles[i] = d.getTerminalTitle(tab)
					}
				}
				titles = getUniqueTitles(titles)
				for i, item := range pane.tabs {
					opt := kit.TabOpt{Selected: i == selected}
					switch tab := item.(type) {
					case *sessionTab:
						opt.Icon, opt.Title = kit.IconBot, d.t("root.session")
						if tab.sessionID != conversation.record.RootSessionID {
							info := tab.getSessionInfo().Session
							opt.Title = cmp.Or(info.TaskName, info.AgentName, string(tab.sessionID))
							opt.CloseLabel = d.t("close")
						}
					case *fileTab:
						opt.Icon, opt.Title, opt.CloseLabel = kit.IconFileText, path.Base(tab.location.Path), d.t("close")
						opt.TitleSuffix = conversation.executorSuffix(tab.location.ExecutorID)
						if tab.isDirty() {
							opt.DirtyLabel = d.t("files.unsaved")
						}
					case *diffTab:
						opt.Icon, opt.Title, opt.CloseLabel = kit.IconBranch, path.Base(tab.location.Path), d.t("close")
						opt.TitleSuffix = conversation.executorSuffix(tab.location.ExecutorID)
					case *terminalTab:
						opt.Icon, opt.Title, opt.CloseLabel = kit.IconTerminal, titles[i], d.t("terminal.close")
						opt.TitleSuffix = conversation.executorSuffix(tab.executorID)
						if opt.TitleSuffix != "" {
							base := d.getTerminalTitle(tab)
							opt.Title = strings.TrimSuffix(base, opt.TitleSuffix) + strings.TrimPrefix(titles[i], base)
						}
					}
					element, clicked, closed := kit.Tab(c.Key(item), opt)
					tabs[i] = element
					element.Drag(desktopTabDrag{conversation, pane, item})
					if clicked {
						conversation.selectTab(pane, i)
						if tab, ok := item.(*terminalTab); ok {
							tab.focusRequested = true
						}
					}
					if closed {
						*edit = func() {
							switch tab := item.(type) {
							case *sessionTab:
								d.requestFileClose(conversation, tab)
							case *fileTab, *diffTab:
								d.requestFileClose(conversation, item)
							case *terminalTab:
								d.closeTerminal(pane, i, tab)
							}
						}
					}
					if drag, ok := tabInsertionDrop(element, conversation, t.Colors.BorderFocused); ok {
						*edit = func() { conversation.moveTab(drag.tab, drag.from, pane, i) }
					}
				}
				return tabs, selected
			}, func() { d.paneTabActions(c, conversation, pane, edit) })
			if drag, ok := tabInsertionDrop(tail, conversation, t.Colors.BorderFocused); ok {
				*edit = func() { conversation.moveTab(drag.tab, drag.from, pane, len(pane.tabs)) }
			}
		}
		// 2. 画本组选中页；右边和下边有独立的分屏落点。
		selected := pane.getSelectedTab()
		body := ui.Column(c.Key(selected)).Grow(1).MinHeight(0).Gap(0).Children(func() {
			if singleSessionHeader {
				d.singleSessionHeader(c, session, pane, edit)
			} else if file, ok := selected.(*fileTab); !ok || file.image == nil {
				// 图片预览已有同一行的路径和缩放操作。
				drawToolbar := func() {
					switch tab := selected.(type) {
					case *sessionTab:
						tabContext := c.Key(tab.sessionID)
						d.sessionTabTitle(tabContext, tab)
						d.sessionTabActions(tabContext, tab, nil)
					case *terminalTab:
						d.terminalTabToolbar(c, tab)
					case *fileTab:
						d.fileToolbar(c, tab)
					case *diffTab:
						d.filePathLabel(c, tab.location.Path)
						t.TextRole(ui.Text(c, "HEAD").SingleLine(), kit.TextUI)
						ui.Icon(c, kit.IconChevronRight).Size(kit.IconSizeSmall, kit.IconSizeSmall).Shrink(0)
						t.TextRole(ui.Text(c, d.t("files.disk")).SingleLine(), kit.TextUI)
					}
				}
				if conversation.record.ID == "" {
					kit.PageTopBar(c, drawToolbar).TextColor(t.Colors.Muted)
				} else {
					paneToolbar(c, drawToolbar).Height(t.Metrics.PaneToolbarHeight)
					kit.Divider(c, kit.DividerHorizontal)
				}
			}
			if pane == conversation.selectedPane {
				d.conversationNotices(c)
			}
			switch tab := selected.(type) {
			case *sessionTab:
				d.sessionTabView(c.Key(tab.sessionID), tab)
			case *fileTab:
				d.fileView(c.Key(tab), tab)
			case *diffTab:
				d.diffTabView(c.Key(tab), tab)
			case *terminalTab:
				d.terminalTabView(c, tab)
			}
		})
		if _, ok := selected.(*sessionTab); ok {
			body.Background(t.Colors.Panel)
		}
		body.HandleInput(func(event ui.InputEvent) bool {
			if event.Kind == ui.InputPointerDown {
				conversation.selectTab(pane, pane.selectedTabIndex)
			}
			return false
		})
		focused := body.FocusWithin()
		previousFocus := ui.Local(body, paneFocusKey{}, func() bool { return false })
		if focused && !*previousFocus {
			conversation.selectTab(pane, pane.selectedTabIndex)
		}
		*previousFocus = focused
		if conversation.record.ID != "" {
			if drag, direction := paneSplitDrop(body, conversation, pane, t.Space(6), t.Colors.BorderFocused); direction != "" {
				*edit = func() { conversation.splitTab(drag.tab, drag.from, pane, direction) }
			}
		}
	})
}

// singleSessionHeader 在会话画布上绘制标题、标签组操作和会话菜单。
func (d *Desktop) singleSessionHeader(c *ui.Context, tab *sessionTab, pane *desktopPane, edit *func()) {
	// 1. 标题区沿用会话标题和面包屑，仍可拖动会话或接收其他组的标签。
	t := kit.GetTheme(c)
	conversation := tab.workspace
	row := ui.Row(c.Key("single-session-header")).Height(t.Metrics.TabBarHeight).Shrink(0).Padding(0, t.Space(3)).Gap(t.Space(1)).AlignItems(ui.Center)
	row.Children(kit.IconButtonGroup(c, kit.IconButtonTabAction, func() {
		title := ui.Row(c.Key("single-session-title")).MinWidth(0).Grow(1).AlignItems(ui.Center).Children(func() {
			d.sessionTabTitle(c, tab)
		})
		title.Drag(desktopTabDrag{conversation, pane, tab})
		if drag, ok := tabInsertionDrop(title, conversation, t.Colors.BorderFocused); ok && drag.from != pane {
			*edit = func() { conversation.moveTab(drag.tab, drag.from, pane, len(pane.tabs)) }
		}
		// 2. 关闭子会话与其他会话操作共用行尾菜单。
		d.paneTabActions(c, conversation, pane, edit)
		var closeSession *kit.MenuItem
		if d.isReadingChildSession(tab) {
			closeSession = &kit.MenuItem{Title: d.t("close"), Icon: kit.IconX, OnSelect: func() {
				*edit = func() { d.requestFileClose(conversation, tab) }
			}}
		}
		d.sessionTabActions(c, tab, closeSession)
	}))
}

// paneTabActions 绘制标签组的新增和分屏菜单。
func (d *Desktop) paneTabActions(c *ui.Context, conversation *desktopConversation, pane *desktopPane, edit *func()) {
	// 1. 新建终端标签，或将当前标签移入新的分屏。
	kit.MenuButton(c, kit.IconButtonTip(c.Key("pane-new"), kit.IconPlus, d.t("pane.new")), []kit.MenuItem{
		{Title: d.t("terminal.new"), Icon: kit.IconTerminal, OnSelect: func() { *edit = func() { d.openTerminal(conversation, pane) } }},
	})
	split := func(direction kit.SplitDirection) {
		*edit = func() {
			if len(pane.tabs) == 1 {
				d.openTerminal(conversation, pane)
			}
			conversation.splitTab(pane.getSelectedTab(), pane, pane, direction)
		}
	}
	kit.MenuButton(c, kit.IconButtonTip(c.Key("pane-split"), kit.IconColumns2, d.t("pane.split")), []kit.MenuItem{
		{Title: d.t("pane.split.right"), Icon: kit.IconColumns2, OnSelect: func() { split(kit.SplitRow) }},
		{Title: d.t("pane.split.down"), Icon: kit.IconRows2, OnSelect: func() { split(kit.SplitColumn) }},
	})
}

// paneToolbar 绘制紧接标签下缘的正文工具栏。
func paneToolbar(c *ui.Context, content func()) ui.Element {
	t := kit.GetTheme(c)
	row := ui.Row(c.Key("pane-toolbar")).Shrink(0).Padding(0, t.Space(2)).Gap(t.Space(1)).AlignItems(ui.Center).Background(t.Colors.Editor).TextColor(t.Colors.Muted)
	return row.Children(kit.IconButtonGroup(c, kit.IconButtonTabAction, content))
}

// paneCrumbButton 绘制可导航或编辑的面包屑热区。
func paneCrumbButton(c *ui.Context, title string) ui.Element {
	t := kit.GetTheme(c)
	button := ui.ButtonBase(c).Label(title).Shrink(1).MinWidth(0).Height(t.Metrics.ControlHeight).Padding(0, t.Space(1)).Gap(t.Space(1)).AlignItems(ui.Center)
	kit.StyleControlFocus(c, button)
	if button.Pressed() {
		button.Background(t.Colors.ActiveOverlay)
	} else if button.Hovered() {
		button.Background(t.Colors.HoverOverlay)
	}
	return button
}

// tabInsertionDrop 标出插入线，松手时返回拖来的标签。
func tabInsertionDrop(element ui.Element, conversation *desktopConversation, color ui.Color) (desktopTabDrag, bool) {
	if drag, over := ui.DragOver[desktopTabDrag](element); over && drag.conversation == conversation {
		element.DrawOver(func(p *ui.Painter, r ui.Rect) {
			r.W = 2
			p.Fill(r, color, 0)
		})
	}
	drag, dropped := ui.Drop[desktopTabDrag](element)
	return drag, dropped && drag.conversation == conversation
}

// paneSplitDrop 从阅读区的相对坐标区分右边和下边，阅读控件仍接收自己的指针事件。
func paneSplitDrop(body ui.Element, conversation *desktopConversation, pane *desktopPane, edgeWidth float32, color ui.Color) (desktopTabDrag, kit.SplitDirection) {
	// 1. 阅读区接收拖动；分屏只在有效边缘发生。
	hoverDrag, over := ui.DragOver[desktopTabDrag](body)
	dropDrag, dropped := ui.Drop[desktopTabDrag](body)
	if !over && !dropped {
		return desktopTabDrag{}, ""
	}
	drag := hoverDrag
	if dropped {
		drag = dropDrag
	}
	if drag.conversation != conversation || drag.from == pane && len(pane.tabs) == 1 {
		return desktopTabDrag{}, ""
	}
	x, y, inside := body.PointerPosition()
	bounds := body.LayoutBounds()
	var direction kit.SplitDirection
	switch {
	case !inside:
		return desktopTabDrag{}, ""
	case y >= bounds.H-edgeWidth:
		direction = kit.SplitColumn
	case x >= bounds.W-edgeWidth:
		direction = kit.SplitRow
	default:
		return desktopTabDrag{}, ""
	}
	// 2. 拖过时画高亮，松手时交回分屏操作。
	if dropped {
		return drag, direction
	}
	color.A = 64
	body.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if direction == kit.SplitRow {
			r.X, r.W = r.X+r.W-edgeWidth, edgeWidth
		} else {
			r.Y, r.H = r.Y+r.H-edgeWidth, edgeWidth
		}
		p.Fill(r, color, 0)
	})
	return desktopTabDrag{}, ""
}

// displayConversation 提交已就绪的布局，已有对话的草稿随根标签保留。
func (d *Desktop) displayConversation(workspace *desktopConversation, server *serverConnection) {
	old := d.workspace.getRootSessionTab()
	if d.workspace != workspace && d.workspace.record.ID == "" && old.composer.draft != nil {
		d.parkedDrafts[draftKey{ServerID: cmp.Or(d.serverID, d.profileID)}] = old.composer.draft
		old.composer.draft = nil
	}
	if server != nil {
		key := draftKey{cmp.Or(server.serverID, server.profileID), workspace.record.ID}
		if workspace.record.ID != "" {
			if d.openedConversations == nil {
				d.openedConversations = make(map[draftKey]*desktopConversation)
			}
			d.openedConversations[key] = workspace
		}
		if draft := d.parkedDrafts[key]; draft != nil {
			workspace.getRootSessionTab().composer.draft = draft
			delete(d.parkedDrafts, key)
		}
	}
	d.workspace = workspace
	if server != nil && server == d.serverConnection {
		for tab := range workspace.terminalTabs {
			d.attachTerminal(tab)
		}
		d.syncRunningTerminals(workspace)
	}
}

// cancelConversationReading 停止所有标签的读取，返回已发出的订阅操作。
func cancelConversationReading(workspace *desktopConversation) (opened []<-chan struct{}) {
	for tab := range workspace.sessionTabs {
		if tab.cancelReading != nil {
			tab.cancelReading()
			tab.cancelReading = nil
		}
		if tab.openDone != nil {
			opened = append(opened, tab.openDone)
			tab.openDone = nil
		}
	}
	return opened
}

// getRootSessionTab 返回对话的根会话标签，新建页的根 ID 为空。
func (c *desktopConversation) getRootSessionTab() *sessionTab {
	for tab := range c.sessionTabs {
		if tab.composer != nil {
			return tab
		}
	}
	return nil
}

// getReadingTarget 固定一次读取所用的服务器、对话和会话身份。
func (tab *sessionTab) getReadingTarget() readingTarget {
	return readingTarget{server: tab.workspace.server, ConversationID: tab.workspace.record.ID, SessionID: tab.sessionID, Request: tab.readingRequest}
}
