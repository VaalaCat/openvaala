package app

import (
	"cmp"
	"context"
	"errors"
	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/mygo/ui/editor"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"path"
	"slices"
	"strings"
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
	if c.selectedPane == pane && pane.selectedTabIndex == index {
		return
	}
	defer c.tabListChanged.Notify()
	if pane.selectedTabIndex != index {
		c.layoutChanged = true
	}
	if root := c.getRootSessionTab(); root != nil && pane.tabs[index] != root {
		root.composer.focusOnMount = false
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
						tab.itemsChanged.Notify()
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
	if conversation.lastSessionTab == tab {
		conversation.lastSessionTab = conversation.getRootSessionTab()
	}
	conversation.removePaneTab(pane, index)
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
	defer c.tabListChanged.Notify()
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
	if len(from.tabs) == 0 {
		c.layout = c.layout.replacePane(from, nil)
	}
	to.selectedTabIndex = -1
	c.activateTab(to, insertIndex)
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

// paneView 挂载分屏树，分支变化时只替换对应的子树。
func (d *Desktop) paneView(conversation *desktopConversation, pane *desktopPane) {
	// 1. 根节点随拆分和收拢改变，叶子仅跟随自己选中的标签。
	var draw func(*desktopPane)
	draw = func(group *desktopPane) {
		if group.first == nil {
			ui.DynamicOn(func() desktopTab {
				conversation.tabListChanged.Get()
				if len(group.tabs) == 0 {
					return nil
				}
				return group.getSelectedTab()
			}, func(selected desktopTab) {
				if selected != nil {
					d.paneLeafView(conversation, group)
				}
			})
			return
		}
		ratio := ui.NewSignal(group.ratio)
		ui.Watch(ratio.Get, func(value, _ float32) { group.ratio = value; d.queueLayoutSave() })
		kit.SplitPercent(group.direction, ratio, func() {
			ui.DynamicOn(func() *desktopPane { conversation.tabListChanged.Get(); return group.first }, draw)
		}, func() {
			ui.DynamicOn(func() *desktopPane { conversation.tabListChanged.Get(); return group.second }, draw)
		}).Key(group).Style(s.Width(s.Fill), s.Height(s.Fill))
	}
	if pane != conversation.layout {
		draw(pane)
		return
	}
	ui.DynamicOn(func() *desktopPane { conversation.tabListChanged.Get(); return conversation.layout }, draw)
}

// getPaneTabs 按分栏内顺序生成标题、执行器、未保存状态和标签动作。
func (d *Desktop) getPaneTabs(conversation *desktopConversation, pane *desktopPane, showConversationTitle bool) []kit.TabOpt {
	options := make([]kit.TabOpt, len(pane.tabs))
	titles := make([]string, len(pane.tabs))
	for i, item := range pane.tabs {
		if tab, ok := item.(*terminalTab); ok {
			titles[i] = d.getTerminalTitle(tab)
		}
	}
	titles = getUniqueTitles(titles)
	for i, item := range pane.tabs {
		opt := kit.TabOpt{Selected: i == pane.selectedTabIndex}
		switch tab := item.(type) {
		case *sessionTab:
			opt.Icon, opt.Title = kit.IconBot, d.t("root.session")
			if conversation.record.ID == "" {
				opt.Title = d.t("new.conversation")
				// 组件形态选择：标签面板按对话名称列出根会话。
			} else if (showConversationTitle || d.isTouchPlatform()) && tab.sessionID == conversation.record.RootSessionID {
				opt.Title = conversationTitle(conversation.record)
				opt.TitleFont = d.preferences.TitleFont
				if agent := d.getExternalAgent(tab); agent != nil {
					opt.Icon = agentBrandIcon(agent.Icon)
				}
				opt.OnDoubleClick = func() {
					if !d.isConversationOpening(conversation) {
						d.startTitleEdit(conversation.record)
						conversation.tabListChanged.Notify()
					}
				}
				if d.titleEditingID == conversation.record.ID {
					opt.TitleEditor = func() {
						d.titleEditor(tab)
					}
				}
			} else if tab.sessionID != conversation.record.RootSessionID {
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
		case *browserTab:
			opt.Icon, opt.Title, opt.CloseLabel = kit.IconGlobe, cmp.Or(tab.pageTitle, d.t("browser.new")), d.t("close")
			opt.TitleSuffix = conversation.executorSuffix(tab.executorID)
		case *remoteDesktopTab:
			opt.Icon, opt.Title, opt.CloseLabel = kit.IconScreenShare, d.t("desktop.title"), d.t("close")
			opt.TitleSuffix = conversation.executorSuffix(tab.executorID)
		case *terminalTab:
			opt.Icon, opt.Title, opt.CloseLabel = kit.IconTerminal, titles[i], d.t("terminal.close")
			opt.TitleSuffix = conversation.executorSuffix(tab.executorID)
			if opt.TitleSuffix != "" {
				base := d.getTerminalTitle(tab)
				opt.Title = strings.TrimSuffix(base, opt.TitleSuffix) + strings.TrimPrefix(titles[i], base)
			}
		}
		opt.OnClick = func() {
			if conversation.selectedPane == pane && pane.selectedTabIndex == i {
				return
			}
			if d.isTouchPlatform() {
				conversation.selectTab(pane, i)
				return
			}
			conversation.activateTab(pane, i)
		}
		opt.OnClose = func() { d.closePaneTab(conversation, pane, i) }
		options[i] = opt
	}
	return options
}

// paneActionKey 是决定新建标签菜单结构的分栏与执行器能力。
type paneActionKey struct {
	pane              *desktopPane
	defaultExecutor   string
	terminalExecutors []string
	browserExecutors  []string
	executorsLoading  bool
	executorsFailed   bool
	desktopExecutors  []string
}

// isEqual 比较两次的新建菜单是否需要替换？
func (key paneActionKey) isEqual(other paneActionKey) bool {
	// 1. 比较分栏及按显示顺序排列的入口。
	return key.pane == other.pane && key.defaultExecutor == other.defaultExecutor && key.executorsLoading == other.executorsLoading && key.executorsFailed == other.executorsFailed && slices.Equal(key.terminalExecutors, other.terminalExecutors) && slices.Equal(key.browserExecutors, other.browserExecutors) && slices.Equal(key.desktopExecutors, other.desktopExecutors)
}

// getActionExecutors 返回支持操作的可用执行器，工作位置优先，其余沿用服务端顺序。
func (w *desktopConversation) getActionExecutors(capability defs.ExecutorCapability, conversationOnly bool) []string {
	// 1. 按入口能力筛选，终端和浏览器同时受对话范围限制。
	preferred, _ := getWorkLocation(w.record)
	var ids []string
	for _, e := range w.server.executors {
		if !slices.Contains(e.Capabilities, capability) || conversationOnly && !w.record.ExecutorSettings.IsExecutorAvailable(e.ID) {
			continue
		}
		if e.ID == preferred {
			ids = slices.Insert(ids, 0, e.ID)
		} else {
			ids = append(ids, e.ID)
		}
	}
	return ids
}

// openTerminalWithoutExecutorChoice 用默认或唯一可用的机器打开终端。
func (d *Desktop) openTerminalWithoutExecutorChoice(w *desktopConversation, pane *desktopPane) {
	// 1. 没有可用机器时保持当前分栏；有多台且不含默认机器时提示选择。
	if w.record.ID == "" {
		return
	}
	ids := w.getActionExecutors(defs.ExecutorCapabilityTerminal, true)
	if len(ids) == 0 {
		return
	}
	executorID, _ := getWorkLocation(w.record)
	if len(ids) == 1 {
		executorID = ids[0]
	} else if !slices.Contains(ids, executorID) {
		d.showFailure(errors.New(d.t("terminal.choose.executor")))
		return
	}
	// 2. 在选定的机器上打开终端。
	d.openTerminal(w, pane, executorID)
}

// getPaneActionKey 读取分栏的新建动作条件。
func (d *Desktop) getPaneActionKey(w *desktopConversation, pane *desktopPane) paneActionKey {
	// 1. 读取入口状态，内置移动服务仍不提供桌面入口。
	if w.record.ID == "" {
		return paneActionKey{}
	}
	executorID, _ := getWorkLocation(w.record)
	embeddedMobile := d.isMobile() && w.server.profileID == localServerID
	key := paneActionKey{pane: pane,
		defaultExecutor:   executorID,
		terminalExecutors: w.getActionExecutors(defs.ExecutorCapabilityTerminal, true),
		browserExecutors:  w.getActionExecutors(defs.ExecutorCapabilityBrowser, true),
		executorsLoading:  w.server.executors == nil && w.server.executorsError == nil,
		executorsFailed:   w.server.executors == nil && w.server.executorsError != nil,
	}
	if !embeddedMobile {
		key.desktopExecutors = w.getActionExecutors(defs.ExecutorCapabilityDesktop, false)
	}
	return key
}

// getPaneActions 按工作位置生成标签栏与触控面板共用的新建动作。
func (d *Desktop) getPaneActions(w *desktopConversation, key paneActionKey) []kit.MenuItem {
	// 1. 列表尚未取得时，保留终端和浏览器的禁用与重试入口。
	var actions []kit.MenuItem
	retryExecutors := func() {
		if w.server.executors != nil || w.server.executorsError == nil {
			return
		}
		d.showFailure(w.server.executorsError)
		if w.server.executorsRead == nil {
			w.server.executorsRequested = false
			d.loadExecutors(w.server)
		}
	}
	// 2. 一台直接打开，多台从子菜单选；只标记非默认执行器。
	add := func(item kit.MenuItem, ids []string, pending bool, open func(string)) {
		switch len(ids) {
		case 0:
			if !pending || !key.executorsLoading && !key.executorsFailed {
				return
			}
			item.Disabled, item.OnSelect = key.executorsLoading, retryExecutors
		case 1:
			id := ids[0]
			if id != key.defaultExecutor {
				item.Value = "@" + id
				if pending {
					if label, truncated := getMessagePreviewText(item.Value, 1, 32); truncated {
						item.Value, item.Tooltip = label+"…", item.Value
					}
				}
			}
			item.OnSelect = func() { open(id) }
		default:
			for _, id := range ids {
				child := kit.MenuItem{Title: id, OnSelect: func() { open(id) }}
				if pending {
					if label, truncated := getMessagePreviewText(id, 1, 32); truncated {
						child.Title, child.Tooltip = label+"…", id
					}
				}
				item.Children = append(item.Children, child)
			}
		}
		actions = append(actions, item)
	}
	add(kit.MenuItem{Title: d.t("terminal"), Shortcut: shortcutHint(ui.Ctrl|ui.Shift, "`"), Icon: kit.IconTerminal}, key.terminalExecutors, true, func(id string) {
		d.openTerminal(w, key.pane, id)
	})
	add(kit.MenuItem{Title: d.t("browser.new"), Icon: kit.IconGlobe}, key.browserExecutors, true, func(id string) {
		w.openBrowser(key.pane, id, w.record.ID.GetBrowserSessionName())
	})
	add(kit.MenuItem{Title: d.t("desktop.title"), Icon: kit.IconScreenShare}, key.desktopExecutors, false, func(id string) {
		w.openRemoteDesktop(key.pane, id)
	})
	return actions
}

// paneLeafView 绘制一个标签组，标签条和阅读区接收不同的拖放操作。
func (d *Desktop) paneLeafView(conversation *desktopConversation, pane *desktopPane) {
	// 1. 按当前标签选择卡片表面，绘制标签和操作。
	t := kit.GetTheme()
	session, isSession := pane.getSelectedTab().(*sessionTab)
	island := t.Style.WorkspaceStyle == kit.WorkspaceStyleIsland && conversation.record.ID != ""
	rootTab := isSession && !d.isReadingChildSession(session)
	surface := t.Colors.Canvas
	if isSession {
		surface = t.Colors.Conversation
	}
	group := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(0), s.Background(t.Colors.Canvas))
	isShortPane := kit.IsCompactConversationPane(group)
	var compactTitle bool
	compact := ui.NewMemo(func() bool {
		conversation.tabListChanged.Get()
		// 改名期间标题输入留在原处，提交或取消之后再应用新的布局。
		if !rootTab || d.titleEditingID == "" || d.titleEditingID != conversation.record.ID {
			compactTitle = isShortPane()
		}
		return compactTitle
	}).Get
	group.Children(func() {
		if conversation.record.ID != "" {
			tabs := ui.NewMemoFunc(func() []kit.TabOpt {
				conversation.tabListChanged.Get()
				conversation.getRootSessionTab().optionsChanged.Get()
				d.filesChanged.Get()
				d.terminalChanged.Get()
				for _, item := range pane.tabs {
					if page, ok := item.(*sessionTab); ok {
						page.optionsChanged.Get()
					}
				}
				return d.getPaneTabs(conversation, pane, island || compact())
			}, func(a, b []kit.TabOpt) bool {
				return slices.EqualFunc(a, b, func(x, y kit.TabOpt) bool {
					return x.Title == y.Title && x.TitleSuffix == y.TitleSuffix && x.DirtyLabel == y.DirtyLabel && x.Icon == y.Icon && x.Selected == y.Selected && (x.TitleEditor == nil) == (y.TitleEditor == nil)
				})
			})
			tail := kit.TabStrip(func() ([]ui.Element, int) {
				options := tabs.Get()
				tabs := make([]ui.Element, len(pane.tabs))
				selected := pane.selectedTabIndex
				for i, opt := range options {
					item := pane.tabs[i]
					element := kit.Tab(opt).Key(item).Drag(desktopTabDrag{conversation, pane, item})
					tabs[i] = element
					tabInsertionDrop(element, conversation, pane, func() int { return i }, t.Colors.BorderFocused)
				}
				return tabs, selected
			}, kit.TabStripOpt{Pane: group, Surface: surface, NewTab: func() {
				key := ui.NewMemoFunc(func() paneActionKey {
					d.connectionChanged.Get()
					conversation.getRootSessionTab().optionsChanged.Get()
					return d.getPaneActionKey(conversation, pane)
				}, paneActionKey.isEqual)
				ui.Dynamic(func() {
					if actions := d.getPaneActions(conversation, key.Get()); len(actions) > 0 {
						trigger := kit.IconButtonWith(kit.IconPlus, d.t("pane.new"), kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: d.t("pane.new")}).Key("pane-new")
						trigger.Disabled(func() bool { return d.isConversationOpening(conversation) })
						kit.MenuButton(trigger, actions)
					}
				})
			}, Actions: func() {
				d.paneSplitMenu(conversation, pane)
				if rootTab {
					ui.Show(func() bool { return island || compact() }, func() { d.sessionTabActions(session) })
				}
			}})
			if tail.Valid() {
				tabInsertionDrop(tail, conversation, pane, func() int { return len(pane.tabs) }, t.Colors.BorderFocused)
			}
		}
		// 2. 画本组选中页；右边和下边有独立的分屏落点。
		selected := pane.getSelectedTab()
		file, isFile := selected.(*fileTab)
		hasToolbar := func() bool {
			_, browser := selected.(*browserTab)
			_, remoteDesktop := selected.(*remoteDesktopTab)
			// 触控顶栏承载根会话、焦点浏览器和桌面的操作。
			if d.isTouchPlatform() {
				if rootTab {
					return false
				}
				if browser || remoteDesktop {
					conversation.tabListChanged.Get()
					return pane != conversation.selectedPane
				}
			}
			if isFile {
				d.filesChanged.Get()
				return file.image == nil
			}
			return !((island || compact() && conversation.record.ID != "") && rootTab)
		}
		body := ui.Column().Key(selected).Style(s.Grow(1), s.MinHeight(0), s.Gap(0))
		if island && conversation.record.ID != "" {
			// 浮卡上沿由标签组向卡片内描边，正文工具栏从描边内侧开始排版。
			const cardStroke = 1
			body.Style(s.Padding(func() s.Edges {
				if hasToolbar() {
					return s.Pad(cardStroke, 0, 0, 0)
				}
				return s.Pad(0)
			}))
		}
		body.Children(func() {
			ui.Show(hasToolbar, func() {
				if tab, ok := selected.(*browserTab); ok {
					d.browserToolbar(pane, tab)
					return
				}
				// 图片预览已有同一行的路径和缩放操作。
				drawToolbar := func() {
					switch tab := selected.(type) {
					case *sessionTab:
						d.sessionTabTitle(tab)
						d.sessionTabActions(tab)
					case *remoteDesktopTab:
						d.remoteDesktopToolbar(tab, false, nil)
					case *terminalTab:
						d.terminalTabToolbar(tab)
					case *fileTab:
						d.fileToolbar(tab)
					case *diffTab:
						d.filePathLabel(tab.location.Path)
						t.TextRole(ui.Text("HEAD").Style(s.SingleLine(true)), kit.TextUI)
						ui.Icon(kit.IconChevronRight).Style(s.Width(kit.IconSizeSmall), s.Height(kit.IconSizeSmall), s.NoShrink(true))
						t.TextRole(ui.Text(d.t("files.disk")).Style(s.SingleLine(true)), kit.TextUI)
						ui.DynamicOn(func() *editor.DiffState { d.filesChanged.Get(); return tab.state }, func(state *editor.DiffState) {
							if state == nil {
								return
							}
							previous := kit.IconButtonWith(kit.IconArrowUp, d.t("files.previousChange"), kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: d.t("files.previousChange")})
							following := kit.IconButtonWith(kit.IconArrowDown, d.t("files.nextChange"), kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: d.t("files.nextChange")})
							previous.Disabled(func() bool { d.filesChanged.Get(); i, inside := state.CurrentHunk(); return i < 0 || i == 0 && inside }).OnClick(func() { d.moveDiffHunk(state, false) })
							following.Disabled(func() bool { d.filesChanged.Get(); i, _ := state.CurrentHunk(); return i+1 >= len(state.Hunks()) }).OnClick(func() { d.moveDiffHunk(state, true) })
						})
						kit.IconButtonWith(kit.IconRefresh, d.t("files.refreshDiff"), kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: d.t("files.refreshDiff")}).OnClick(func() { tab.loaded = false; d.filesChanged.Notify() })
					}
				}
				if conversation.record.ID == "" {
					kit.PageTopBar(drawToolbar).Style(s.TextColor(t.Colors.TextSecondary))
				} else {
					_, remoteDesktop := selected.(*remoteDesktopTab)
					toolbar := paneToolbar(remoteDesktop, drawToolbar)
					if island {
						toolbar.Style(s.Background(surface))
					}
					kit.PaneToolbarDivider()
				}
			})
			reading := ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Gap(0))
			size := reading.Size()
			pane.noticeAnchor = func() ui.Rect {
				size.Get()
				return reading.LayoutBounds()
			}
			reading.Children(func() {
				switch tab := selected.(type) {
				case *sessionTab:
					d.sessionTabView(tab)
				case *fileTab:
					d.fileView(tab)
				case *diffTab:
					d.diffTabView(tab)
				case *browserTab:
					d.browserView(tab)
				case *remoteDesktopTab:
					d.remoteDesktopView(tab)
				case *terminalTab:
					d.terminalTabView(tab)
				}
			})
		})
		if island {
			clip := s.Clip
			// 平台行为：触屏根对话由 Kit 判断是否紧贴浮栏，正文可向上延伸。
			if rootTab && d.isTouchPlatform() {
				clip = s.ClipX
			}
			body.Style(s.Radius(t.Metrics.RadiusLarge), s.Overflow(clip))
		}
		body.Style(s.Background(surface))
		body.ObserveInput(func(event ui.InputEvent) {
			if event.Kind == ui.InputPointerDown {
				conversation.selectTab(pane, pane.selectedTabIndex)
			}
		})
		ui.Watch(body.FocusWithin, func(focused, _ bool) {
			if focused {
				conversation.selectTab(pane, pane.selectedTabIndex)
			}
		})
		if conversation.record.ID != "" {
			paneSplitDrop(body, conversation, pane, t.Space(6), t.Colors.BorderFocused)
		}
	})
}

// paneSplitMenu 显示当前标签组的分屏方向。
func (d *Desktop) paneSplitMenu(conversation *desktopConversation, pane *desktopPane) {
	// 1. 按选择的方向拆分当前标签。
	split := func(direction kit.SplitDirection) { d.splitSelectedTab(conversation, pane, direction) }
	trigger := kit.IconButtonWith(kit.IconColumns2, d.t("pane.split"), kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: d.t("pane.split")}).Key("pane-split")
	trigger.Disabled(func() bool { return d.isConversationOpening(conversation) })
	kit.MenuButton(trigger, []kit.MenuItem{
		{Title: d.t("pane.split.right"), Shortcut: shortcutHint(ui.Cmd, "\\"), Icon: kit.IconColumns2, OnSelect: func() { split(kit.SplitRow) }},
		{Title: d.t("pane.split.down"), Icon: kit.IconRows2, OnSelect: func() { split(kit.SplitColumn) }},
	})
}

// paneToolbar 绘制紧接标签下缘的正文工具栏。
func paneToolbar(browser bool, content func()) ui.Element {
	t := kit.GetTheme()
	// 1. 浮卡路径与消息列共用左边距，右侧给图标按钮留出操作区外距。
	left, right := t.Space(2), t.Space(2)
	if t.Style.WorkspaceStyle == kit.WorkspaceStyleIsland {
		left, right = t.Space(4), t.Metrics.TabActionInset
		// 浏览器两端都是操作按钮，统一使用操作区外距。
		if browser {
			left = right
		}
	}
	row := ui.Row().Key("pane-toolbar").Style(s.Height(t.Metrics.PaneToolbarHeight), s.NoShrink(true), s.Padding(0, right, 0, left), s.Gap(t.Space(1)), s.Align(s.Center), s.Background(t.Colors.Canvas), s.TextColor(t.Colors.TextSecondary))
	return row.Children(content)
}

// paneCrumbButton 绘制可导航或编辑的面包屑热区。
func paneCrumbButton(title string) ui.Element {
	t := kit.GetTheme()
	button := ui.ButtonBase().Label(title).Style(s.Shrink(1), s.MinWidth(0), s.Height(t.Metrics.ControlHeight), s.Padding(0, t.ControlInset()), s.Gap(t.Space(1)), s.Align(s.Center), s.Justify(s.Start))
	kit.StyleControlFocus(button)
	button.Style(s.Pressed(s.Background(t.Colors.ActiveOverlay)), s.Hover(s.Background(t.Colors.HoverOverlay)))
	return button
}

// tabInsertionDrop 在标签前标出插入线，松手时移动标签。
func tabInsertionDrop(element ui.Element, conversation *desktopConversation, pane *desktopPane, index func() int, color s.Color) {
	// 1. 只接收同一对话的标签。
	over := false
	element.OnDragOver(func(drag desktopTabDrag, in bool) { over = in && drag.conversation == conversation; element.Repaint() })
	element.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if over {
			r.W = 2
			p.Fill(r, color, 0)
		}
	})
	element.OnDrop(func(drag desktopTabDrag, _ ui.Point) {
		if drag.conversation == conversation {
			conversation.moveTab(drag.tab, drag.from, pane, index())
		}
	})
}

// paneSplitDrop 按指针位置高亮分屏边缘，在松手时移入新组。
func paneSplitDrop(body ui.Element, conversation *desktopConversation, pane *desktopPane, edgeWidth float32, color s.Color) {
	// 1. 窗口坐标与阅读区的右边、下边比较。
	directionAt := func(drag desktopTabDrag, at ui.Point) kit.SplitDirection {
		if drag.conversation != conversation || drag.from == pane && len(pane.tabs) == 1 {
			return ""
		}
		bounds := body.Bounds()
		if at.Y >= bounds.Y+bounds.H-edgeWidth {
			return kit.SplitColumn
		}
		if at.X >= bounds.X+bounds.W-edgeWidth {
			return kit.SplitRow
		}
		return ""
	}
	// 2. 拖动时只重绘提示，松手时提交布局。
	var direction kit.SplitDirection
	body.OnDragMove(func(drag desktopTabDrag, at ui.Point) { direction = directionAt(drag, at); body.Repaint() })
	body.OnDragOver(func(_ desktopTabDrag, over bool) {
		if !over {
			direction = ""
			body.Repaint()
		}
	})
	body.OnDrop(func(drag desktopTabDrag, at ui.Point) {
		if dir := directionAt(drag, at); dir != "" {
			conversation.splitTab(drag.tab, drag.from, pane, dir)
		}
	})
	body.DrawOver(func(p *ui.Painter, r ui.Rect) {
		switch direction {
		case kit.SplitRow:
			r.X, r.W = r.X+r.W-edgeWidth, edgeWidth
		case kit.SplitColumn:
			r.Y, r.H = r.Y+r.H-edgeWidth, edgeWidth
		default:
			return
		}
		p.Fill(r, color.Alpha(.25), 0)
	})
}

// displayConversation 提交已就绪的布局，已有对话的草稿随根标签保留。
func (d *Desktop) displayConversation(workspace *desktopConversation, server *serverConnection) {
	old := d.workspace.getRootSessionTab()
	if d.workspace != workspace {
		old.composer.focusOnMount = false
	}
	if d.workspace != workspace {
		d.clearWorkLocation()
		if d.workspace.record.ID == "" && old.composer.draft != nil {
			d.parkedDrafts[draftKey{ServerID: cmp.Or(d.serverID, d.profileID)}] = old.composer.draft
			old.composer.draft = nil
		}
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
	d.navigationChanged.Notify()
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

// closePaneTab 关闭可移除的标签，保留主会话及其来源文件。
func (d *Desktop) closePaneTab(conversation *desktopConversation, pane *desktopPane, index int) {
	// 1. 终端显式结束进程，其他标签统一处理未保存的文件。
	item := pane.tabs[index]
	switch tab := item.(type) {
	case *sessionTab:
		if tab.sessionID == conversation.record.RootSessionID {
			return
		}
	case *browserTab:
		d.hideBrowser(tab)
		conversation.removePaneTab(pane, index)
		return
	case *remoteDesktopTab:
		d.hideRemoteDesktop(tab)
		conversation.removePaneTab(pane, index)
		return
	case *terminalTab:
		d.closeTerminal(pane, index, tab)
		return
	}
	d.requestFileClose(conversation, item)
}

// getAdjacentTabKeys 返回输入框和工作区共用的前后标签键。
func getAdjacentTabKeys() (mods ui.Modifiers, previous, next ui.Key) {
	// 1. macOS 用组合方向键，其他系统用翻页键。
	if ui.Cmd == ui.Super {
		return ui.Cmd | ui.Alt, ui.KeyLeft, ui.KeyRight
	}
	return ui.Ctrl, ui.KeyPageUp, ui.KeyPageDown
}

// handleTabShortcuts 在选中组内切换标签，macOS 还可直接切换分屏。
func (d *Desktop) handleTabShortcuts() {
	// 1. 快捷键始终作用于按下时的对话和分屏。
	bind := func(mods ui.Modifiers, key ui.Key, action func(*desktopConversation, *desktopPane)) {
		ui.Shortcut(mods, key, func() {
			if !d.isDialogOpen() && d.page == "" && d.workspace.record.ID != "" {
				action(d.workspace, d.workspace.selectedPane)
			}
		})
	}
	previous := func(w *desktopConversation, p *desktopPane) { w.activateTab(p, p.selectedTabIndex-1) }
	next := func(w *desktopConversation, p *desktopPane) { w.activateTab(p, p.selectedTabIndex+1) }
	mods, prevKey, nextKey := getAdjacentTabKeys()
	bind(mods, prevKey, previous)
	bind(mods, nextKey, next)
	digitMods := ui.Alt
	if ui.Cmd == ui.Super {
		digitMods = ui.Ctrl
		bind(ui.Cmd|ui.Shift, ui.KeyBracketLeft, previous)
		bind(ui.Cmd|ui.Shift, ui.KeyBracketRight, next)
	}
	bind(digitMods, ui.Key0, func(w *desktopConversation, p *desktopPane) { w.activateTab(p, len(p.tabs)-1) })
	for i := range 9 {
		key := ui.Key1 + ui.Key(i)
		bind(digitMods, key, func(w *desktopConversation, p *desktopPane) {
			if i < len(p.tabs) {
				w.activateTab(p, i)
			}
		})
		if ui.Cmd == ui.Super {
			bind(ui.Cmd, key, func(w *desktopConversation, _ *desktopPane) {
				index := 0
				for group := range w.layout.leaves {
					if index == i {
						w.activateTab(group, group.selectedTabIndex)
						return
					}
					index++
				}
			})
		}
	}
	// 2. 在选中的差异页跳转到相邻修改块。
	for _, forward := range []bool{false, true} {
		move := func(_ *desktopConversation, p *desktopPane) {
			tab, ok := p.getSelectedTab().(*diffTab)
			if !ok || tab.state == nil {
				return
			}
			d.moveDiffHunk(tab.state, forward)
		}
		var shift ui.Modifiers
		if !forward {
			shift = ui.Shift
		}
		bind(shift, ui.KeyF7, move)
		bind(ui.Cmd|shift, ui.KeyF8, move)
	}
}

// moveDiffHunk 从当前光标跳到相邻的修改块。
func (d *Desktop) moveDiffHunk(state *editor.DiffState, forward bool) {
	// 1. 光标在修改块之间时，向前跳转到紧靠光标上方的修改块。
	index, inside := state.CurrentHunk()
	if forward {
		index++
	} else if inside {
		index--
	}
	if index >= 0 && index < len(state.Hunks()) {
		state.GoToHunk(index)
		d.filesChanged.Notify()
	}
}

// activateTab 选中键盘切换的目标，将焦点交给目标标签。
func (w *desktopConversation) activateTab(pane *desktopPane, index int) {
	// 1. 越过首尾时循环到另一端。
	index = (index + len(pane.tabs)) % len(pane.tabs)
	defer w.selectTab(pane, index)
	switch tab := pane.tabs[index].(type) {
	case *fileTab:
		tab.focusRequested = true
	case *diffTab:
		tab.focusRequested = true
	case *terminalTab:
		tab.focusRequested = true
	case *sessionTab:
		if tab.composer != nil {
			tab.composer.focusOnActivation()
		}
	}
}

// splitSelectedTab 移动选中标签，单文件组则打开同一文档的另一份视图。
func (d *Desktop) splitSelectedTab(w *desktopConversation, pane *desktopPane, direction kit.SplitDirection) {
	// 1. 只有一个标签时保留原视图，新视图独立滚动和选择。
	item := pane.getSelectedTab()
	if len(pane.tabs) == 1 {
		switch tab := item.(type) {
		case *fileTab:
			item = &fileTab{workspace: w, location: tab.location, fileDocument: tab.fileDocument}
			pane.tabs = append(pane.tabs, item)
		case *diffTab:
			view := &diffTab{workspace: w, location: tab.location, change: tab.change, cwd: tab.cwd}
			if tab.state != nil {
				view.loaded = true
				view.state = &editor.DiffState{LineSelection: true, Old: tab.state.Old, New: tab.state.New}
			}
			item = view
			pane.tabs = append(pane.tabs, item)
		default:
			d.openTerminalWithoutExecutorChoice(w, pane)
			if len(pane.tabs) == 1 {
				return
			}
			item = pane.getSelectedTab()
		}
	}
	// 2. 放到分屏的新组中。
	w.splitTab(item, pane, pane, direction)
}
