package app

import (
	"slices"

	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/pkg/defs"
)

// touchWorkspaceHeader 顶栏只保留导航、当前阅读位置与工作区入口。
func (d *Desktop) touchWorkspaceHeader(location conversationLocationHeader, tabsOpen, settingsOpen, serversOpen *ui.Signal[bool]) {
	// 1. 导航操作之后追加服务器入口，设置页和对话页共用该操作。
	appendServerStatus := func(opt *kit.NavBarOpt) {
		if d.serverConnection.isDisconnected() {
			opt.Trailing = append(opt.Trailing, kit.IconAction{Icon: kit.IconTriangleAlert, Label: d.t("server.switch.menu"), OnClick: func() { serversOpen.Set(true) }, Active: serversOpen.Get})
		}
	}
	ws := &d.preferences.Workspace
	if d.page != "" {
		ui.Dynamic(func() {
			d.settingsChanged.Get()
			d.settingsDraftChanged.Get()
			d.connectionChanged.Get()
			opt := kit.NavBarOpt{Title: d.settingsContentTitle(), Leading: &kit.IconAction{Icon: kit.IconChevronLeft, Label: d.t("settings.back"), OnClick: d.backFromSettings}, OnTitleClick: func() { settingsOpen.Set(true) }}
			if d.isSettingsDetail() {
				opt.OnTitleClick = nil
			}
			if d.page == "executors" {
				opt.Title = d.executorSettingsTitle()
				if d.executorDraft != nil {
					opt.OnTitleClick = nil
					if d.executorDraft.Kind == defs.ExecutorKindEnvd && d.executorDraft.EditingID != "" {
						opt.Subtitle = d.envdStatusLabel(d.getEnvdStatus(d.executorDraft.EditingID))
					}
				}
			}
			d.settingsActionsView(&opt)
			appendServerStatus(&opt)
			kit.NavBar(opt)
		})

		return
	}
	sidebarIcon := kit.IconMenu
	if !ws.IsNarrow() {
		sidebarIcon = kit.IconPanelLeft
	}
	// 2. 标题跟随当前显示的阅读目标。
	w, opening := d.workspace, d.getVisibleConversationOpening()
	title := "OpenVaala"
	if opening != nil {
		title = conversationTitle(opening.tab.workspace.record)
	} else if w.record.ID != "" {
		title = conversationTitle(w.record)
	}
	countTabs := func() int {
		w.tabListChanged.Get()
		count := 0
		for pane := range w.layout.leaves {
			count += len(pane.tabs)
		}
		return count
	}

	opt := kit.NavBarOpt{Title: title, Subtitle: location.project, SubtitleBadge: location.location, SubtitleIcon: location.icon, Leading: &kit.IconAction{Icon: sidebarIcon, Label: d.t("toggle.sidebar"), OnClick: ws.ToggleSidebar}, Trailing: []kit.IconAction{{Count: countTabs, Size: kit.IconButtonNav, Label: d.t("mobile.tabs"), OnClick: func() { tabsOpen.Set(true) }}, {Icon: kit.IconEllipsis, Label: d.t("toggle.right.dock"), OnClick: func() { ws.ToggleDock(&ws.Right) }}}}
	appendServerStatus(&opt)
	if opening == nil {
		switch tab := w.selectedPane.getSelectedTab().(type) {
		case *browserTab:
			d.browserToolbarContent(w.selectedPane, tab, func() browserToolbarLayout { return browserToolbarNarrow }, &opt)
			return
		case *remoteDesktopTab:
			d.remoteDesktopToolbar(tab, true, &opt)
			return
		}
		if w.record.ID != "" {
			opt.OnTitleClick = d.openWorkLocation
		}
	}
	kit.NavBar(opt)
}

// touchNavigationSheets 面板跟随导航区域存活，页面或工作区改变时收起。
func (d *Desktop) touchNavigationSheets(tabsOpen, settingsOpen *ui.Signal[bool]) {
	type destination struct {
		workspace *desktopConversation
		page      string
	}
	ui.Watch(func() destination { d.navigationChanged.Get(); return destination{d.workspace, d.page} }, func(_, _ destination) { tabsOpen.Set(false); settingsOpen.Set(false) })
	kit.BottomSheet(settingsOpen, d.t("settings"), func() {
		for _, page := range settingsPages {
			kit.SheetItem(kit.ListRowOpt{Title: d.getSettingsPageTitle(page), Icon: settingsPageIcons[page], Selected: page == d.page}).OnClick(func() { settingsOpen.Set(false); d.navigate(page) })
		}
		kit.SheetSeparator()
		kit.SheetItem(kit.ListRowOpt{Title: d.t("server.manage"), Icon: kit.IconServer}).OnClick(func() { settingsOpen.Set(false); d.openServersDialog() })
	})
	kit.BottomSheet(tabsOpen, d.t("mobile.tabs"), func() {
		d.touchWorkspaceTabRows(d.workspace, nil, tabsOpen)
	})
}

// touchWorkspaceTabRows 列出工作区标签和新建入口，可排除已在当前面板显示的标签。
func (d *Desktop) touchWorkspaceTabRows(w *desktopConversation, excluded desktopTab, sheetOpen *ui.Signal[bool]) {
	// 1. 按标签对象更新列表，关闭回调按对象查找最新下标。
	type tabSheetRow struct {
		tab                               desktopTab
		pane                              *desktopPane
		title, suffix, description, close string
		icon                              *ui.SVG
		selected                          bool
	}
	ui.For(func() []tabSheetRow {
		w.tabListChanged.Get()
		w.sessionInfosChanged.Get()
		w.getRootSessionTab().optionsChanged.Get()
		d.filesChanged.Get()
		d.terminalChanged.Get()
		var rows []tabSheetRow
		for pane := range w.layout.leaves {
			for i, tab := range d.getPaneTabs(w, pane, false) {
				if pane.tabs[i] == excluded {
					continue
				}
				rows = append(rows, tabSheetRow{pane.tabs[i], pane, tab.Title, tab.TitleSuffix, tab.DirtyLabel, tab.CloseLabel, tab.Icon, pane == w.selectedPane && tab.Selected})
			}
		}
		return rows
	}, func(row tabSheetRow) desktopTab { return row.tab }, func(tab tabSheetRow) {
		row := kit.ListRowOpt{Title: tab.title, TitleSuffix: tab.suffix, Description: tab.description, Icon: tab.icon, Selected: tab.selected}
		if tab.close != "" {
			row.Buttons = []kit.IconAction{{Icon: kit.IconX, Label: tab.close, OnClick: func() {
				if i := slices.Index(tab.pane.tabs, tab.tab); i >= 0 {
					d.closePaneTab(w, tab.pane, i)
				}
			}}}
		}
		item := kit.SheetItem(row).OnClick(func() {
			if i := slices.Index(tab.pane.tabs, tab.tab); i >= 0 {
				sheetOpen.Set(false)
				w.selectTab(tab.pane, i)
			}
		})
		if tab.close != "" {
			item.Style(kit.SheetRowTransition())
		}
	})
	// 2. 新建操作跟随选中的分栏和工作位置。
	kit.SheetSeparator()
	kit.SheetItem(kit.ListRowOpt{Icon: kit.IconPlus, Title: d.t("new.conversation")}).OnClick(func() { sheetOpen.Set(false); d.startNewConversation() })
	keys := ui.NewMemoFunc(func() paneActionKey {
		w.tabListChanged.Get()
		w.getRootSessionTab().optionsChanged.Get()
		d.connectionChanged.Get()
		return d.getPaneActionKey(w, w.selectedPane)
	}, paneActionKey.isEqual)
	ui.Dynamic(func() {
		for _, action := range d.getPaneActions(w, keys.Get()) {
			opt := kit.ListRowOpt{Icon: action.Icon, Title: action.Title}
			if action.Value != "" {
				opt.Trailing = func() { kit.RowDescription(action.Value) }
			}
			row := kit.SheetItem(opt)
			if len(action.Children) != 0 {
				for i, child := range action.Children {
					action.Children[i].OnSelect = func() { sheetOpen.Set(false); child.OnSelect() }
				}
				kit.MenuButton(row, action.Children)
				continue
			}
			row.OnClick(func() { sheetOpen.Set(false); action.OnSelect() })
		}
	})
}

// 欢迎页使用应用图标中的 V 与终端光标。
var touchBrand = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1024 1024"><path fill="currentColor" d="M192 256h96l224 384 224-384h96L512 800z"/><path fill="#60a5fa" d="M640 720h192v80H640z"/></svg>`))

// touchWelcome 在阅读区居中显示下一步操作，首次使用时保留模型服务引导。
func (d *Desktop) touchWelcome(tab *sessionTab) {
	missing := d.isProviderMissing(tab)
	t := kit.GetTheme()
	title, detail := d.t("what.would.you.like.to.work.on"), d.t("no.conversations.hint")
	if missing {
		title, detail = d.t("error.no.model"), d.t("onboarding.detail")
	}
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center), s.Gap(t.Space(3)), s.Padding(0, t.Space(6))).Children(func() {
		ui.Icon(touchBrand).Style(s.Width(t.Space(9)), s.Height(t.Space(9)), s.Background(t.Colors.Text), s.TextColor(t.Colors.Panel), s.Radius(t.Space(5)/2))
		t.TextRole(ui.Text(title), kit.TextLargeTitle).Style(s.TextAlign(s.Center))
		t.TextRole(ui.Text(detail), kit.TextUI).Style(s.TextColor(t.Colors.TextSecondary), s.TextAlign(s.Center))
		if missing {
			kit.PrimaryButton(d.t("onboarding.add")).Style(s.MarginTop(t.Space(2))).OnClick(d.openProviderOnboarding)
			return
		}
		if len(tab.models.Models) == 0 || tab.composer.draft != nil && isContentPresent(tab.composer.draft.Content) {
			return
		}
		ui.Column().Style(s.Gap(0), s.Align(s.Start)).Children(func() {
			for _, suggestion := range []struct {
				key  string
				icon *ui.SVG
			}{{"mobile.explain", kit.IconBookOpen}, {"mobile.review", kit.IconBranch}, {"mobile.tests", kit.IconWrench}} {
				text := d.t(suggestion.key)
				ui.ButtonBase().Label(text).Style(s.Height(t.Space(10)), s.Radius(t.Metrics.Radius), s.Padding(0, t.Space(3)), s.Gap(t.Space(2)), s.Align(s.Center), s.Justify(s.Start), s.Pressed(s.Background(t.Colors.Active))).OnClick(func() {
					tab.composer.draft.setText(text)
					tab.composer.composerHandle.Focus()
					tab.composer.draft.draftChanged.Notify()
				}).Children(func() {
					ui.Icon(suggestion.icon).Style(s.Width(kit.IconSizeLarge), s.Height(kit.IconSizeLarge), s.TextColor(t.Colors.TextSecondary))
					t.TextRole(ui.Text(text), kit.TextUI).Style(s.TextColor(t.Colors.Text), s.SingleLine(true), s.Shrink(1))
				})
			}
		})
	})
}
