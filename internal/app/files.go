package app

import (
	"bytes"
	"cmp"
	"errors"
	"image"
	"path"
	"slices"
	"strings"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/mygo/ui/editor"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
)

// openWorkspaceFile 在原组选择已有标签；新标签打开在指定组，来源不随焦点改变。
func (d *Desktop) openWorkspaceFile(w *desktopConversation, pane *desktopPane, loc defs.FileLocation, change *runtime.GitFileChange) desktopTab {
	loc.Path = path.Clean(loc.Path)
	for group := range w.layout.leaves {
		for i, item := range group.tabs {
			switch tab := item.(type) {
			case *fileTab:
				if change != nil || tab.location != loc {
					continue
				}
			case *diffTab:
				if change == nil || tab.location != loc {
					continue
				}
				tab.change = *change
				tab.loaded = false
			default:
				continue
			}
			w.selectTab(group, i)
			return item
		}
	}
	var item desktopTab = &fileTab{workspace: w, location: loc, fileDocument: &fileDocument{}}
	if change != nil {
		item = &diffTab{workspace: w, location: loc, change: *change}
	}
	pane.tabs = append(pane.tabs, item)
	w.layoutChanged = true
	w.selectTab(pane, len(pane.tabs)-1)
	return item
}

// fileCloseIncludes 关闭来源会话时是否也要移除这个标签？
func fileCloseIncludes(target, item desktopTab) bool {
	if target == item {
		return true
	}
	s, ok := target.(*sessionTab)
	if !ok {
		return false
	}
	var loc defs.FileLocation
	switch t := item.(type) {
	case *fileTab:
		loc = t.location
	case *diffTab:
		loc = t.location
	default:
		return false
	}
	return loc.ConversationID == s.workspace.record.ID && loc.SessionID == s.sessionID
}

// requestFileClose 关闭普通文件或来源会话；涉及未保存的文件时先统一确认。
func (d *Desktop) requestFileClose(w *desktopConversation, target desktopTab) {
	// 1. 同一草稿尚有其他视图时，只关当前视图。
	if file, ok := target.(*fileTab); ok {
		for pane := range w.layout.leaves {
			for _, item := range pane.tabs {
				if other, ok := item.(*fileTab); ok && other != file && other.fileDocument == file.fileDocument {
					d.discardFileTabs(w, target)
					return
				}
			}
		}
	}
	// 2. 关闭最后一个视图或整个来源会话时确认未保存内容。
	for p := range w.layout.leaves {
		for _, item := range p.tabs {
			if f, ok := item.(*fileTab); ok && fileCloseIncludes(target, item) && f.isDirty() {
				d.confirm = confirmation{Kind: "close-file-tabs", closingWorkspace: w, closingTab: target}
				d.confirmOpen = true
				d.dialogsChanged.Notify()
				return
			}
		}
	}
	d.discardFileTabs(w, target)
}

// discardFileTabs 移除属于关闭目标的标签并收拢空组。
func (d *Desktop) discardFileTabs(w *desktopConversation, target desktopTab) {
	for _, p := range slices.Collect(w.layout.leaves) {
		for i := len(p.tabs) - 1; i >= 0; i-- {
			item := p.tabs[i]
			if _, ok := item.(*sessionTab); !ok && fileCloseIncludes(target, item) {
				w.removePaneTab(p, i)
			}
		}
	}
	if s, ok := target.(*sessionTab); ok {
		d.closeSessionTab(s)
	}
}

// newFileBuffer 使用编辑器保留原始换行，按文件名设置语言。
func newFileBuffer(name, text string) *editor.Buffer {
	b := editor.NewBuffer(text)
	b.SetLanguage(editor.LanguageFor(name))
	return b
}
func fileText(b *editor.Buffer) string {
	var out strings.Builder
	_, _ = b.WriteTo(&out)
	return out.String()
}

// isDirty 文档是否与上次接受的磁盘内容不同？
func (f *fileTab) isDirty() bool {
	if f.buffer == nil {
		return false
	}
	v := f.buffer.Version()
	if v != f.checkedVersion {
		f.checkedVersion = v
		f.dirty = fileText(f.buffer) != f.disk.Content
	}
	return f.dirty
}
func unavailableFile(r runtime.ReadFileResult) string {
	switch {
	case r.IsBinary:
		return "files.binary"
	case r.TooLarge:
		return "files.tooLarge"
	case r.Revision == runtime.MissingFileRevision:
		return "files.missing"
	}
	return ""
}

// acceptDisk 在打开文件或明确放弃草稿后重置编辑器。
func (f *fileTab) acceptDisk(r runtime.ReadFileResult) {
	f.disk = r
	f.conflict = nil
	f.comparison = nil
	f.err = nil
	f.buffer = nil
	f.state = editor.State{ReadOnly: r.ReadOnly, Label: f.location.Path}
	f.dirty = false
	f.image = nil
	if img := r.Image; img != nil {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(img.Data))
		if err == nil && (cfg.Height < 1 || cfg.Width < 1 || cfg.Width > (32<<20)/cfg.Height) {
			err = errors.New("image exceeds preview size limit")
		}
		if err == nil {
			f.image, err = ui.DecodeBitmap(img.Data)
		}
		f.err = err
		f.preview = kit.ImagePreviewState{}
		return
	}
	if unavailableFile(r) == "" {
		f.buffer = newFileBuffer(f.location.Path, r.Content)
		f.state.Buffer = f.buffer
		f.checkedVersion = f.buffer.Version()
	}
}
func fileErrorCode(err error) string {
	var rpc *runtimeclient.ResponseError
	if errors.As(err, &rpc) && rpc.Data != nil {
		return rpc.Data.Code
	}
	return ""
}

// readFileTab 在首次显示或重试时从来源会话读取磁盘内容。
func (d *Desktop) readFileTab(f *fileTab) {
	client, loc, ctx := f.workspace.server.client, f.location, d.ctx
	f.loaded = true
	if client == nil {
		f.err = errors.New(d.t("files.disconnected"))
		return
	}
	f.busy = true
	f.err = nil
	d.tasks.Go(func() {
		r, err := client.ReadFile(ctx, &runtime.ReadFileParams{Location: loc})
		d.window.Update(func() {
			if d.closed {
				return
			}
			defer d.filesChanged.Notify()
			f.busy = false
			f.err = err
			if err == nil {
				f.acceptDisk(r)
			}
		})
	})
}

// saveFileTab 只提交按下保存时的草稿；写入期间新输入的内容留在原编辑器。
func (d *Desktop) saveFileTab(f *fileTab, revision string) {
	if f.busy || f.state.ReadOnly || revision == "" || (f.conflict == nil && !f.isDirty()) {
		return
	}
	defer d.filesChanged.Notify()
	client, loc, ctx := f.workspace.server.client, f.location, d.ctx
	if client == nil {
		f.err = errors.New(d.t("files.disconnected"))
		return
	}
	text := fileText(f.buffer)
	f.busy = true
	f.err = nil
	d.tasks.Go(func() {
		result, err := client.WriteFile(ctx, &runtime.WriteFileParams{Location: loc, BaseRevision: revision, Content: text})
		var conflict *runtime.ReadFileResult
		if fileErrorCode(err) == "file_changed" {
			var disk runtime.ReadFileResult
			disk, err = client.ReadFile(ctx, &runtime.ReadFileParams{Location: loc})
			if fileErrorCode(err) == "file_not_found" {
				disk = runtime.ReadFileResult{Revision: runtime.MissingFileRevision}
				err = nil
			}
			if err == nil {
				conflict = &disk
			}
		}
		d.window.Update(func() {
			if d.closed {
				return
			}
			defer d.filesChanged.Notify()
			f.busy = false
			f.err = err
			if err != nil {
				return
			}
			f.conflict = conflict
			f.comparison = nil
			if conflict != nil {
				return
			}
			f.disk.Content, f.disk.Revision = text, result.Revision
			f.checkedVersion = f.buffer.Version()
			f.dirty = fileText(f.buffer) != text
			for p := range f.workspace.layout.leaves {
				for _, item := range p.tabs {
					if tab, ok := item.(*diffTab); ok && tab.location == loc {
						tab.loaded = false
						tab.request++
					}
				}
			}
			if s := f.workspace.lastSessionTab; d.workspace == f.workspace && s.sessionID == loc.SessionID && d.getShownRightPanelID() == panelFiles {
				d.refreshFiles(s)
			}
		})
	})
}

// readDiffTab 读取 HEAD 与磁盘；新增与删除的空侧不发请求。
func (d *Desktop) readDiffTab(tab *diffTab) {
	client, loc, change, ctx := tab.workspace.server.client, tab.location, tab.change, d.ctx
	tab.loaded = true
	tab.request++
	request := tab.request
	tab.err = nil
	tab.state = nil
	tab.unavailable = ""
	if client == nil {
		tab.err = errors.New(d.t("files.disconnected"))
		return
	}
	d.tasks.Go(func() {
		var old, newDisk runtime.ReadFileResult
		var err error
		oldLoc := loc
		if change.Kind == "renamed" {
			oldLoc.Path = change.OldPath
		}
		if change.Kind != "added" && change.Kind != "untracked" {
			old, err = client.ReadFile(ctx, &runtime.ReadFileParams{Location: oldLoc, Ref: "HEAD"})
		}
		if err == nil && change.Kind != "deleted" {
			newDisk, err = client.ReadFile(ctx, &runtime.ReadFileParams{Location: loc})
		}
		d.window.Update(func() {
			if d.closed || request != tab.request {
				return
			}
			defer d.filesChanged.Notify()
			tab.err = err
			tab.unavailable = cmp.Or(unavailableFile(old), unavailableFile(newDisk))
			if err == nil && tab.unavailable == "" {
				cwd := cmp.Or(tab.cwd, old.Cwd, newDisk.Cwd)
				if old.Cwd != "" && old.Cwd != cwd || newDisk.Cwd != "" && newDisk.Cwd != cwd {
					tab.unavailable = "files.workspaceChanged"
					return
				}
				tab.cwd = cwd
				tab.state = &editor.DiffState{LineSelection: true, Old: newFileBuffer(oldLoc.Path, old.Content), New: newFileBuffer(loc.Path, newDisk.Content)}
			}
		})
	})
}
func (d *Desktop) filePathLabel(name string) {
	t := kit.GetTheme()

	row := ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(t.Space(1)), style.Overflow(style.Clip), style.Align(style.Center))
	size := row.Size()
	row.Children(func() {
		ui.DynamicOn(func() bool { return size.Get().Width > 0 && size.Get().Width < 320 }, func(compact bool) {
			label := name
			if compact {
				label = path.Base(name)
			}
			for i, segment := range strings.Split(label, "/") {
				if i > 0 {
					ui.Icon(kit.IconChevronRight).Style(style.Width(kit.IconSizeSmall), style.Height(kit.IconSizeSmall), style.NoShrink(true), style.TextColor(t.Colors.TextSecondary))
				}
				t.TextRole(ui.Text(segment).Style(style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0)), kit.TextUI).Style(style.TextColor(t.Colors.TextSecondary))
			}
		})
	})
	kit.Tooltip(row, name)
}

// fileToolbar 将保存路由到这个编辑器，不改变右栏跟随的会话。
func (d *Desktop) fileToolbar(f *fileTab) {
	d.filePathLabel(f.location.Path)
	ui.Show(func() bool { d.filesChanged.Get(); return !f.disk.ReadOnly }, func() {
		kit.ToolButton(kit.IconCheck, d.t("save"), false).Disabled(func() bool { d.filesChanged.Get(); return f.busy || !f.isDirty() || f.conflict != nil }).OnClick(func() { d.saveFileTab(f, f.disk.Revision) })
	})
}

// fileView 在同一页内切换编辑与只读冲突比较。
func (d *Desktop) fileView(f *fileTab) {
	// 1. 首次挂载读取磁盘；报错与保存状态独立于编辑器更新。
	if !f.loaded {
		d.readFileTab(f)
	}
	ui.Dynamic(func() {
		d.filesChanged.Get()
		if f.err != nil {
			var retry func()
			if f.buffer == nil {
				retry = func() { d.readFileTab(f); d.filesChanged.Notify() }
			}
			d.fileNotice("", f.err, retry)
			if f.buffer == nil {
				return
			}
		}
		if f.disk.ReadOnly {
			d.fileNotice(d.t("files.readOnly"), nil, nil)
		}
		if f.image != nil {
			return
		}
		if reason := unavailableFile(f.disk); reason != "" {
			d.fileNotice(d.t(reason), nil, nil)
			return
		}
		if f.buffer == nil {
			d.fileNotice(d.t("loading"), nil, nil)
			return
		}
		if disk := f.conflict; disk != nil {
			t := kit.GetTheme()

			ui.Column().Style(style.Width(style.Fill), style.Padding(t.Space(2)), style.Gap(t.Space(1)), style.Background(t.Colors.Panel)).Children(func() {
				ui.Text(d.t("files.conflict")).Style(style.TextColor(t.Colors.Warning))
				if reason := unavailableFile(*disk); reason != "" {
					kit.FieldMessage(kit.MessageDescription, d.t(reason))
				}
				ui.Row().Style(style.Wrap(true)).Children(func() {
					toggle := "files.compare"
					if f.comparison != nil {
						toggle = "files.back"
					}
					kit.ToolButton(kit.IconBranch, d.t(toggle), false).Disabled(disk.IsBinary || disk.TooLarge).OnClick(func() {
						if f.comparison != nil {
							f.comparison = nil
						} else {
							f.comparison = &editor.DiffState{Old: newFileBuffer(f.location.Path, disk.Content), New: f.buffer}
						}
						d.filesChanged.Notify()
					})
					kit.ToolButton(kit.IconDownload, d.t("files.useDisk"), false).Disabled(f.busy).OnClick(func() {
						f.acceptDisk(*disk)
						d.filesChanged.Notify()
					})
					kit.ToolButton(kit.IconReplace, d.t("files.overwrite"), false).Disabled(f.busy || disk.Revision == "" || disk.ReadOnly).OnClick(func() {
						d.saveFileTab(f, disk.Revision)
					})
				})
			})
		}
	})
	// 2. 图片、比较和编辑器各自跟随对应的内容。
	ui.Show(func() bool { d.filesChanged.Get(); return f.image != nil }, func() {
		kit.ImageFilePreview(kit.ImageResource{Source: f.image, Alt: path.Base(f.location.Path)}, &f.preview, func() { d.filePathLabel(f.location.Path) }).Style(style.Grow(1), style.MinHeight(0))
	})
	ui.DynamicOn(func() *editor.Buffer { d.filesChanged.Get(); return f.buffer }, func(buffer *editor.Buffer) {
		if buffer == nil {
			return
		}
		if f.state.Buffer != buffer {
			f.state = editor.State{Buffer: buffer, ReadOnly: f.disk.ReadOnly, Label: f.location.Path}
			f.comparison = nil
		}
		ui.DynamicOn(func() *editor.DiffState {
			d.filesChanged.Get()
			if f.conflict == nil {
				return nil
			}
			return f.comparison
		}, func(comparison *editor.DiffState) {
			if comparison != nil {
				kit.Diff(comparison, kit.DiffOpt{Adaptive: true, Embedded: true}).Key("compare")
				ui.Effect(func() {
					f.workspace.tabListChanged.Get()
					d.filesChanged.Get()
					if f.focusRequested {
						f.focusRequested = false
						comparison.Focus()
					}
				})
				return
			}
			d.fileEditor(f)
		})
	})
}

// fileEditor 挂载文件正文，处理保存、选区评论和引用定位。
func (d *Desktop) fileEditor(f *fileTab) {
	// 1. 绑定文本输入、保存和评论菜单。
	f.state.OnInput = func(ev editor.InputEvent) bool {
		if ev.Kind == editor.InputKeyDown && ev.Mods == ui.Cmd && ev.Key == ui.KeyS {
			if f.conflict == nil {
				d.saveFileTab(f, f.disk.Revision)
			}
			return true
		}
		return false
	}
	label := d.t("reference.fileComment")
	var begin func()
	f.state.ContextMenu = func(m *ui.Menu) {
		if f.conflict == nil && len(selectedBufferRanges(f.state.Buffer, f.state.Selections())) > 0 {
			m.Item(label).OnClick(begin)
		}
	}
	source := kit.CodeEditor(&f.state).Key("editor")
	ui.Watch(f.state.Version, func(version, previous uint64) {
		if version != previous {
			d.filesChanged.Notify()
		}
	})
	ui.Effect(func() {
		f.workspace.tabListChanged.Get()
		d.filesChanged.Get()
		if f.focusRequested {
			f.focusRequested = false
			source.Focus()
		}
	})
	openReferenceEditor := d.referenceEditor(source, label, f.workspace)
	var ranges []referenceRange
	begin = kit.SelectionAction[referenceRange](source, kit.SelectionActionOpt[referenceRange]{
		Selection: func() ([]referenceRange, ui.SelectionGeometry, ui.Rect) {
			d.filesChanged.Get()
			ranges = nil
			if f.conflict == nil {
				ranges = selectedBufferRanges(f.state.Buffer, f.state.Selections())
			}
			return ranges, f.state.SelectionGeometry(), source.Bounds()
		},
		Icon:  kit.IconMessageSquare,
		Label: label,
		OnActivate: func(origin ui.Point, button ui.Rect) {
			loc := f.location
			loc.ExecutorID = f.disk.ExecutorID
			refs := fileReferences(loc, f.disk.Cwd, "worktree", ranges)
			if !d.isTouchPlatform() {
				button = ui.Rect{X: origin.X, Y: origin.Y}
			}
			openReferenceEditor(button, refs)
		},
	})
	// 2. 布局完成后将引用行滚到视口中央，随后淡出高亮。
	ui.Watch(func() *editor.LineBackground { d.filesChanged.Get(); return f.referenceLines }, func(lines, _ *editor.LineBackground) {
		if lines == nil {
			return
		}
		ui.OnFrame(func(frame ui.Frame) bool {
			if f.referenceSince.IsZero() {
				h := source.Bounds().H
				top, bottom := f.state.LineTop(lines.First), f.state.LineTop(lines.Last+1)
				if h <= 0 || bottom <= 0 {
					return true
				}
				f.state.SetScrollY(max(0, min(top, (top+bottom-float64(h))/2)))
				f.referenceSince = frame.Now
			}
			lines.Color = referenceFlash(f.referenceSince)
			if lines.Color.A == 0 {
				f.referenceLines = nil
				f.state.LineBackgrounds = nil
			} else {
				f.state.LineBackgrounds = []editor.LineBackground{*lines}
			}
			f.state.Refresh()
			return f.referenceLines != nil
		})
	})
}

// diffTabView 显示磁盘比较，读取失败只在此标签提示。
func (d *Desktop) diffTabView(tab *diffTab) {
	// 1. 首次显示、刷新或重试时读取比较内容。
	ui.Watch(func() bool { d.filesChanged.Get(); return tab.loaded }, func(loaded, _ bool) {
		if !loaded {
			d.readDiffTab(tab)
			d.filesChanged.Notify()
		}
	})
	ui.DynamicOn(func() *editor.DiffState { d.filesChanged.Get(); return tab.state }, func(state *editor.DiffState) {
		if state == nil {
			ui.Dynamic(func() {
				d.filesChanged.Get()
				switch {
				case tab.err != nil:
					d.fileNotice("", tab.err, func() { tab.loaded = false; d.filesChanged.Notify() })
				case tab.unavailable != "":
					d.fileNotice(d.t(tab.unavailable), nil, nil)
				default:
					d.fileNotice(d.t("loading"), nil, nil)
				}
			})
			return
		}
		source := kit.Diff(state, kit.DiffOpt{Adaptive: true, Embedded: true})
		label := d.t("reference.fileComment")
		var begin func()
		var ranges []referenceRange
		state.ContextMenu = func(m *ui.Menu) {
			if len(ranges) > 0 {
				m.Item(label).OnClick(begin)
			}
		}

		ui.Effect(func() {
			tab.workspace.tabListChanged.Get()
			d.filesChanged.Get()
			if tab.focusRequested {
				tab.focusRequested = false
				state.Focus()
			}
		})
		// 2. 正文和行号栏分别按各自选中的版本取整行。
		openReferenceEditor := d.referenceEditor(source, label, tab.workspace)
		var side editor.DiffSide
		begin = kit.SelectionAction[referenceRange](source, kit.SelectionActionOpt[referenceRange]{
			Selection: func() ([]referenceRange, ui.SelectionGeometry, ui.Rect) {
				var selections []editor.Selection
				selections, side = state.ActiveSelections()
				line, gutter := state.SelectedLines()
				if gutter {
					side = line.Side
				}
				buffer := state.New
				if side == editor.DiffOld {
					buffer = state.Old
				}
				if gutter {
					ranges = []referenceRange{{buffer: buffer, version: buffer.Version(), start: line.Start, end: line.End}}
				} else {
					ranges = selectedBufferRanges(buffer, selections)
				}
				return ranges, state.SelectionGeometry(), source.Bounds()
			},
			Icon:  kit.IconMessageSquare,
			Label: label,
			OnActivate: func(origin ui.Point, button ui.Rect) {
				// 3. 重命名文件的 HEAD 使用旧路径，工作区使用当前路径。
				loc, version := tab.location, "worktree"
				if side == editor.DiffOld {
					version = "HEAD"
					loc.Path = cmp.Or(tab.change.OldPath, loc.Path)
				}
				refs := fileReferences(loc, tab.cwd, version, ranges)
				if !d.isTouchPlatform() {
					button = ui.Rect{X: origin.X, Y: origin.Y}
				}
				openReferenceEditor(button, refs)
			},
		})
	})
}
