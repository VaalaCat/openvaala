package desktop

import (
	"errors"
	"path"
	"strings"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/egoist/mygo/ui"
)

// refreshFiles 重新列出当前展开的目录层，并更新此会话的磁盘改动。
func (d *Desktop) refreshFiles(tab *sessionTab) {
	if tab.workspace.record.ID == "" {
		return
	}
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
		f.statusError = errors.New(d.t("files.disconnected"))
		return
	}
	d.tasks.Go(func() {
		result, err := client.GetGitStatus(ctx, &runtime.GitStatusParams{Location: loc})
		d.window.Update(func() {
			if !d.closed && request == f.statusRequest {
				f.status = result
				f.statusError = err
			}
		})
	})
}

// readDirectory 用新的请求承接一层目录；迟到的结果只写回原来的列表。
func (d *Desktop) readDirectory(tab *sessionTab, dir string) {
	client, ctx := tab.workspace.server.client, d.ctx
	listing := &fileDirectory{loading: true}
	tab.files.directories[dir] = listing
	if client == nil {
		listing.err = errors.New(d.t("files.disconnected"))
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
			listing.result = r
			listing.err = err
			listing.loading = false
		})
	})
}

// filesPanel 分别滚动文件树和仓库改动，只由面板画中间的分隔线。
func (d *Desktop) filesPanel(c *ui.Context, tab *sessionTab) {
	t := kit.GetTheme(c)
	f := &tab.files
	if tab.workspace.record.ID == "" {
		d.fileNotice(c, d.t("files.noSession"), nil, false)
		return
	}
	panel := ui.Column(c.Key(tab)).Fill().Gap(0).Background(t.Colors.Panel)
	focused := panel.FocusWithin()
	panel.Children(func() {
		tree := func() {
			kit.ProjectTreeList(c.Key("tree"), func() { d.directoryRows(c, tab, "", 0, focused) }).Fill()
		}
		if !f.status.IsRepository && f.statusError == nil {
			tree()
			return
		}
		if f.treePercent == 0 {
			f.treePercent = 65
		}
		kit.SplitPercentMin(c.Key("file-sections"), kit.SplitColumn, &f.treePercent, t.Metrics.TabBarHeight+2*t.Space(6), tree, func() {
			ui.Column(c).Fill().Gap(0).Children(func() {
				ui.Row(c).Height(t.Metrics.TabBarHeight).Padding(0, t.Space(3)).AlignItems(ui.Center).Children(func() {
					t.TextRole(kit.TextWithMutedSuffix(c, d.t("files.changes"), tab.workspace.executorSuffix(f.status.ExecutorID)).SingleLine().Shrink(0), kit.TextUI)
					branch := t.TextRole(ui.Text(c, f.status.Branch).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).MarginStart(t.Space(2)).TextAlign(ui.End), kit.TextUI).TextColor(t.Colors.Muted)
					if f.status.Branch != "" {
						kit.Tooltip(c, branch, f.status.Branch)
					}
				})
				kit.ProjectTreeList(c.Key("changes"), func() {
					if f.statusError != nil {
						if d.fileNotice(c, "", f.statusError, true) {
							d.refreshFiles(tab)
						}
						return
					}
					if len(f.status.Files) == 0 {
						d.fileNotice(c, d.t("files.clean"), nil, false)
					}
					for _, change := range f.status.Files {
						selected := f.selectedChange && f.selectedPath == change.Path
						row := changedFileRow(c.Key(change.Path), change, selected, focused).Label(d.t("files.changes") + ": " + change.Path)
						if row.Clicked() {
							f.selectedChange, f.selectedPath = true, change.Path
							loc := defs.FileLocation{ConversationID: tab.workspace.record.ID, SessionID: tab.sessionID, ExecutorID: f.status.ExecutorID, Path: change.Path}
							diff := d.openWorkspaceFile(tab.workspace, tab.workspace.selectedPane, loc, &change).(*diffTab)
							diff.cwd = f.status.Cwd
						}
					}
				}).Basis(0).Grow(1)
			})
		}).Background(t.Colors.Panel)
	})
}

// changedFileRow 按文件树行的样式绘制改动行，行首显示 Git 状态，后接完整路径。
func changedFileRow(c *ui.Context, change runtime.GitFileChange, selected, panelFocused bool) ui.Element {
	t := kit.GetTheme(c)

	// 1. 按改动类型取状态字母和颜色。
	status, statusColor := "M", t.Colors.GitModified
	switch change.Kind {
	case "added":
		status, statusColor = "A", t.Colors.GitCreated
	case "deleted":
		status, statusColor = "D", t.Colors.GitDeleted
	case "renamed":
		status, statusColor = "R", t.Colors.Accent
	case "untracked":
		status, statusColor = "?", t.Colors.GitCreated
	}

	// 2. 测量完整路径，按文件树的行高、内边距和间距创建整行按钮。
	const inset float32 = 6
	const statusWidth = kit.IconSizeLarge
	pathWidth, _ := c.MeasureText(0, ui.Span{Text: change.Path, Font: t.Typography.Font, Size: t.Typography.BodySize})
	row := ui.ButtonBase(c).Checked(selected).Cursor(ui.CursorPointer).FocusRing(false).Radius(0).
		AlignSelf(ui.Stretch).Height(t.Space(6)).Shrink(0).AlignItems(ui.Center).Justify(ui.Start).
		Gap(inset).Padding(0, inset).MinWidth(pathWidth + 3*inset + statusWidth)

	// 3. 绘制行背景和焦点边线，再排列状态和路径。
	row.Draw(func(p *ui.Painter, r ui.Rect) {
		switch {
		case selected && panelFocused:
			p.Fill(r, t.Colors.Selected, 0)
		case selected:
			p.Fill(r, t.Colors.Selected.Alpha(.55), 0)
		case row.Hovered():
			p.Fill(r, t.Colors.Hover, 0)
		}
	}).DrawOver(func(p *ui.Painter, r ui.Rect) {
		if row.FocusVisible() {
			p.Stroke(r, t.Colors.BorderFocused, 0, 1)
		} else if selected && panelFocused {
			p.Stroke(r, t.Colors.BorderSelected, 0, 1)
		}
	}).Children(func() {
		t.TextRole(ui.Text(c, status).Width(statusWidth).Shrink(0).TextAlign(ui.Center), kit.TextCaption).TextColor(statusColor)
		t.TextRole(ui.Text(c, change.Path).SingleLine().NoWrap().Grow(1).Shrink(0), kit.TextUI).TextColor(t.Colors.Muted)
	})
	return row
}

// directoryRows 按可见层级排列文件，展开时才请求下一层。
func (d *Desktop) directoryRows(c *ui.Context, tab *sessionTab, dir string, depth int, focused bool) {
	listing := tab.files.directories[dir]
	if listing == nil {
		return
	}
	if listing.err != nil {
		if d.fileNotice(c, "", listing.err, true) {
			d.readDirectory(tab, dir)
		}
		return
	}
	if listing.loading {
		d.fileNotice(c, d.t("loading"), nil, false)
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
		row := kit.ProjectTreeRow(c.Key(name), kit.ProjectTreeRowOpt{Title: entry.Name, Icon: icon, Depth: depth, PanelFocused: focused, Selected: !tab.files.selectedChange && tab.files.selectedPath == name})
		if row.Clicked() {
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
		}
		if entry.IsDirectory && expanded {
			d.directoryRows(c, tab, name, depth+1, focused)
		}
	}
}

// fileNotice 对齐文件面板标题；文字和可选的重试动作共用一条左边线。
func (d *Desktop) fileNotice(c *ui.Context, message string, err error, retry bool) (clicked bool) {
	t := kit.GetTheme(c)
	kind := kit.MessageDescription
	if err != nil {
		message = d.getErrorText(err)
		kind = kit.MessageError
	}
	ui.Column(c).FillWidth().MinWidth(0).Padding(t.Space(2), t.Space(3)).Gap(t.Space(1)).Children(func() {
		kit.FieldMessage(c, kind, message).FillWidth().MinWidth(0).Selectable()
		if retry {
			clicked = kit.Link(c, d.t("retry")).AlignSelf(ui.Start).Clicked()
		}
	})
	return clicked
}
