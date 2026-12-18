package app

import (
	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
)

// touchWorkspaceHeader 顶栏只保留导航、当前阅读位置与工作区入口。
func (d *Desktop) touchWorkspaceHeader(host string, tabsOpen, settingsOpen *ui.Signal[bool]) {
	ws := &d.preferences.Workspace
	if d.page != "" {

		ui.Dynamic(func() {
			d.settingsChanged.Get()
			d.settingsDraftChanged.Get()
			d.connectionChanged.Get()
			opt := kit.NavBarOpt{Title: d.getSettingsPageTitle(d.page), Leading: &kit.IconAction{Icon: kit.IconChevronLeft, Label: d.t("settings.back"), OnClick: func() { d.navigate("") }}, OnTitleClick: func() { settingsOpen.Set(true) }}
			d.settingsActionsView(&opt)
			kit.NavBar(opt)
		})

		return
	}
	sidebarIcon := kit.IconMenu
	if !ws.IsNarrow() {
		sidebarIcon = kit.IconPanelLeft
	}
	w := d.workspace
	title := "OpenVaala"
	if w.record.ID != "" {
		title = conversationTitle(w.record)
	}
	count := 0
	for pane := range w.layout.leaves {
		count += len(pane.tabs)
	}

	opt := kit.NavBarOpt{Title: title, Subtitle: host, Leading: &kit.IconAction{Icon: sidebarIcon, Label: d.t("toggle.sidebar"), OnClick: ws.ToggleSidebar}, Trailing: []kit.IconAction{{Count: func() int { return count }, Label: d.t("mobile.tabs"), OnClick: func() { tabsOpen.Set(true) }}, {Icon: kit.IconEllipsis, Label: d.t("toggle.right.dock"), OnClick: func() { ws.ToggleDock(&ws.Right) }}}}
	if tab, ok := w.selectedPane.getSelectedTab().(*browserTab); ok {
		d.browserToolbarContent(w.selectedPane, tab, true, &opt)
	} else {
		kit.NavBar(opt)
	}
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
		ui.Dynamic(func() {
			d.navigationChanged.Get()
			w := d.workspace
			w.tabListChanged.Get()
			d.filesChanged.Get()
			d.terminalChanged.Get()

			for pane := range w.layout.leaves {
				for _, tab := range d.getPaneTabs(w, pane, false) {
					row := kit.ListRowOpt{Title: tab.Title, TitleSuffix: tab.TitleSuffix, Description: tab.DirtyLabel, Icon: tab.Icon, Selected: pane == w.selectedPane && tab.Selected}
					if tab.CloseLabel != "" {
						row.Buttons = []kit.IconAction{{Icon: kit.IconX, Label: tab.CloseLabel, OnClick: tab.OnClose}}
					}
					kit.SheetItem(row).OnClick(func() { tabsOpen.Set(false); tab.OnClick() })
				}
			}
			kit.SheetSeparator()
			kit.SheetItem(kit.ListRowOpt{Icon: kit.IconPlus, Title: d.t("new.conversation")}).OnClick(func() { tabsOpen.Set(false); d.startNewConversation() })
			for _, action := range d.getPaneActions(w, w.selectedPane) {
				kit.SheetItem(kit.ListRowOpt{Icon: action.Icon, Title: action.Title}).OnClick(func() { tabsOpen.Set(false); action.OnSelect() })
			}
		})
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
				ui.ButtonBase().Label(text).Style(s.Height(t.Space(10)), s.Radius(t.Metrics.Radius), s.Padding(0, t.Space(3)), s.Gap(t.Space(3)), s.Align(s.Center), s.Justify(s.Start), s.Pressed(s.Background(t.Colors.Active))).OnClick(func() {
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
