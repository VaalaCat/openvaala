package app

import (
	"path"
	"strings"

	kit "github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
)

// refreshFiles 重新列出当前展开的目录层，并更新此会话的磁盘改动。
func (d *Desktop) refreshFiles(tab *sessionTab) {
	if tab.workspace.record.ID == "" {
		return
	}
	defer d.filesChanged.Notify()
	f := &tab.files
	if f.directories == nil {
		f.directories = map[string]*fileDirectory{"": {}}
	}
	for dir := range f.directories {
		d.readDirectory(tab, dir)
	}
	client, ctx := tab.workspace.server.client, d.ctx
	loc := defs.FileLocation{ConversationID: tab.workspace.record.ID, SessionID: tab.sessionID}
	f.statusRequest++
	request := f.statusRequest
	if client == nil {
		f.statusError = runtimeclient.ErrConnectionLost
		return
	}
	d.tasks.Go(func() {
		result, err := client.GetGitStatus(ctx, &runtime.GitStatusParams{Location: loc})
		d.window.Update(func() {
			if !d.closed && request == f.statusRequest {
				if err == nil {
					f.status = result
				}
				f.statusError = err
				d.filesChanged.Notify()
			}
		})
	})
}

// readDirectory 用新的请求承接一层目录；迟到的结果只写回原来的列表。
func (d *Desktop) readDirectory(tab *sessionTab, dir string) {
	client, ctx := tab.workspace.server.client, d.ctx
	listing := &fileDirectory{loading: true}
	if previous := tab.files.directories[dir]; previous != nil {
		listing.result = previous.result
	}
	tab.files.directories[dir] = listing
	if client == nil {
		listing.err = runtimeclient.ErrConnectionLost
		listing.loading = false
		return
	}
	loc := defs.FileLocation{ConversationID: tab.workspace.record.ID, SessionID: tab.sessionID, Path: dir}
	d.tasks.Go(func() {
		r, err := client.ListFiles(ctx, &runtime.ListFilesParams{Location: loc})
		d.window.Update(func() {
			if d.closed {
				return
			}
			if err == nil {
				listing.result = r
			}
			listing.err = err
			listing.loading = false
			d.filesChanged.Notify()
		})
	})
}

// filesPanel 分别滚动文件树和仓库改动，由分栏和顶栏各自绘制分隔线。
func (d *Desktop) filesPanel(tab *sessionTab) {
	// 1. 两个列表各自保留视口，只在仓库状态变化时切换分栏。
	t := kit.GetTheme()
	f := &tab.files
	if tab.workspace.record.ID == "" {
		d.fileNotice(d.t("files.noSession"), nil, nil)
		return
	}
	panel := ui.Column().Key(tab).Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(0), s.Background(t.Colors.Panel))
	panel.Children(func() {
		tree := func() {
			kit.ProjectTreeList(func() {
				ui.Show(func() bool {
					d.filesChanged.Get()
					root := f.directories[""]
					return root != nil && root.loading && root.result.ExecutorID == ""
				}, func() {
					ui.Column().Style(s.Padding(t.Space(3))).Children(func() { kit.SkeletonBlock() })
				}, func() {
					ui.Dynamic(func() { d.filesChanged.Get(); d.directoryRows(tab, "", 0, panel.FocusWithin) })
				})
			}).Key("tree").Style(s.Width(s.Fill), s.Height(s.Fill))
		}
		showStatusError := func() bool {
			d.connectionChanged.Get()
			return f.statusError != nil && (f.status.ExecutorID == "" || shouldShowLoadError(tab.workspace.server, f.statusError))
		}
		ui.Show(func() bool { d.filesChanged.Get(); return f.status.IsRepository || showStatusError() }, func() {
			if f.treePercent == 0 {
				f.treePercent = 65
			}
			percent := ui.NewSignal(f.treePercent)
			ui.Watch(percent.Get, func(value, _ float32) { f.treePercent = value })
			kit.SplitPercentMin(kit.SplitColumn, percent, t.Metrics.TabBarHeight+2*t.Space(6), tree, func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(0)).Children(func() {
					kit.PanelTopBar(func() ui.Element {
						return ui.Row().Style(s.Padding(0, t.Space(3)), s.Align(s.Center)).Children(func() {
							ui.Dynamic(func() {
								d.filesChanged.Get()
								t.TextRole(kit.TextWithMutedSuffix(d.t("files.changes"), tab.workspace.executorSuffix(f.status.ExecutorID)).Style(s.SingleLine(true), s.Shrink(0)), kit.TextUI)
								branch := t.TextRole(ui.Text(f.status.Branch).Style(s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0), s.MarginStart(t.Space(2)), s.TextAlign(s.End)), kit.TextUI).Style(s.TextColor(t.Colors.TextSecondary))
								if f.status.Branch != "" {
									kit.Tooltip(branch, f.status.Branch)
								}
							})
						})
					})
					// 2. 改动列表按仓库返回的执行器和目录打开比较页。
					kit.ProjectTreeList(func() {
						ui.Dynamic(func() {
							d.filesChanged.Get()
							if showStatusError() {
								d.fileNotice("", f.statusError, func() { d.refreshFiles(tab) })
								if f.status.ExecutorID == "" {
									return
								}
							}
							if len(f.status.Files) == 0 {
								d.fileNotice(d.t("files.clean"), nil, nil)
							}
							focused := panel.FocusWithin
							for _, change := range f.status.Files {
								selected := f.selectedChange && f.selectedPath == change.Path
								row := changedFileRow(change, selected, focused).Key(change.Path).Label(d.t("files.changes") + ": " + change.Path)
								row.OnClick(func() {
									f.selectedChange, f.selectedPath = true, change.Path
									loc := defs.FileLocation{ConversationID: tab.workspace.record.ID, SessionID: tab.sessionID, ExecutorID: f.status.ExecutorID, Path: change.Path}
									diff := d.openWorkspaceFile(tab.workspace, tab.workspace.selectedPane, loc, &change).(*diffTab)
									diff.cwd = f.status.Cwd
									d.filesChanged.Notify()
								})
							}
						})
					}).Key("changes").Style(s.Basis(0), s.Grow(1))
				})
			}).Key("file-sections").Style(s.Background(t.Colors.Panel))
		}, tree)
	})
}

// changedFileRow 按文件树行的样式绘制改动行，行首显示 Git 状态，后接完整路径。
func changedFileRow(change runtime.GitFileChange, selected bool, panelFocusWithin func() bool) ui.Element {
	// 1. 将改动类型转换为行首状态。
	status := "M"
	switch change.Kind {
	case "added":
		status = "A"
	case "deleted":
		status = "D"
	case "renamed":
		status = "R"
	case "untracked":
		status = "?"
	}
	return kit.ProjectTreeRow(kit.ProjectTreeRowOpt{Title: change.Path, Status: status, Selected: selected, PanelFocusWithin: panelFocusWithin})
}

// directoryRows 按可见层级排列文件，展开时才请求下一层。
func (d *Desktop) directoryRows(tab *sessionTab, dir string, depth int, focused func() bool) {
	listing := tab.files.directories[dir]
	if listing == nil {
		return
	}
	d.connectionChanged.Get()
	cached := listing.result.ExecutorID != ""
	if listing.err != nil && (!cached || shouldShowLoadError(tab.workspace.server, listing.err)) {
		d.fileNotice("", listing.err, func() { d.readDirectory(tab, dir); d.filesChanged.Notify() })
	}
	if listing.loading && !cached {
		d.fileNotice(d.t("loading"), nil, nil)
		return
	}
	for _, entry := range listing.result.Entries {
		name := path.Join(dir, entry.Name)
		expanded := tab.files.directories[name] != nil
		icon := kit.IconFileText
		if entry.IsDirectory {
			icon = kit.IconChevronRight
			if expanded {
				icon = kit.IconChevronDown
			}
		}

		row := kit.ProjectTreeRow(kit.ProjectTreeRowOpt{Title: entry.Name, Icon: icon, Depth: depth, PanelFocusWithin: focused, Selected: !tab.files.selectedChange && tab.files.selectedPath == name})
		row.Key(name).OnClick(func() {
			tab.files.selectedChange, tab.files.selectedPath = false, name
			if entry.IsDirectory {
				if expanded {
					for p := range tab.files.directories {
						if p == name || strings.HasPrefix(p, name+"/") {
							delete(tab.files.directories, p)
						}
					}
				} else {
					d.readDirectory(tab, name)
				}
			} else {
				loc := defs.FileLocation{ConversationID: tab.workspace.record.ID, SessionID: tab.sessionID, ExecutorID: listing.result.ExecutorID, Path: name}
				d.openWorkspaceFile(tab.workspace, tab.workspace.selectedPane, loc, nil)
			}
			d.filesChanged.Notify()
		})
		if entry.IsDirectory && expanded {
			d.directoryRows(tab, name, depth+1, focused)
		}
	}
}

// fileNotice 对齐文件面板标题；文字和可选的重试动作共用一条左边线。
func (d *Desktop) fileNotice(message string, err error, retry func()) {
	t := kit.GetTheme()
	kind := kit.MessageDescription
	if err != nil {
		message = d.getErrorText(err)
		kind = kit.MessageError
	}

	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(t.Space(2), t.Space(3)), s.Gap(t.Space(1))).Children(func() {
		kit.FieldMessage(kind, message).Style(s.Width(s.Fill), s.MinWidth(0)).Selectable()
		if retry != nil {
			kit.Link(d.t("retry")).Style(s.AlignSelf(s.Start)).OnClick(retry)
		}
	})
}
