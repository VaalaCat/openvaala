package desktop

import (
	"bytes"
	"cmp"
	"errors"
	"image"
	"path"
	"slices"
	"strings"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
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
	var item desktopTab = &fileTab{workspace: w, location: loc}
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
	for p := range w.layout.leaves {
		for _, item := range p.tabs {
			if f, ok := item.(*fileTab); ok && fileCloseIncludes(target, item) && f.isDirty() {
				d.confirm = confirmation{Kind: "close-file-tabs", closingWorkspace: w, closingTab: target}
				d.confirmOpen = true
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

// newFileBuffer 保留磁盘换行，混合换行文件保留每一行自己的 CR。
func newFileBuffer(name, text string) *editor.Buffer {
	b := editor.NewBuffer(text)
	if strings.Contains(text, "\r\n") && strings.Count(text, "\n") != strings.Count(text, "\r\n") {
		b.SetLineEnding("\n")
		var edits []editor.Edit
		for offset := 0; offset < len(text); {
			i := strings.Index(text[offset:], "\r\n")
			if i < 0 {
				break
			}
			offset += i
			pos := offset - len(edits)
			edits = append(edits, editor.Edit{Start: pos, End: pos, Text: "\r"})
			offset += 2
		}
		b.Edit(edits...)
		b.MarkSaved()
	}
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
	if f.state.Buffer == nil {
		return false
	}
	v := f.state.Buffer.Version()
	if v != f.checkedVersion {
		f.checkedVersion = v
		f.dirty = fileText(f.state.Buffer) != f.disk.Content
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
		f.state.Buffer = newFileBuffer(f.location.Path, r.Content)
		f.checkedVersion = f.state.Buffer.Version()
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
	client, loc, ctx := f.workspace.server.client, f.location, d.ctx
	if client == nil {
		f.err = errors.New(d.t("files.disconnected"))
		return
	}
	text := fileText(f.state.Buffer)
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
			f.checkedVersion = f.state.Buffer.Version()
			f.dirty = fileText(f.state.Buffer) != text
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
func (d *Desktop) filePathLabel(c *ui.Context, name string) {
	t := kit.GetTheme(c)
	row := ui.Row(c).Grow(1).MinWidth(0).Gap(t.Space(1)).Clip().AlignItems(ui.Center).Children(func() {
		for i, segment := range strings.Split(name, "/") {
			if i > 0 {
				ui.Icon(c, kit.IconChevronRight).Size(kit.IconSizeSmall, kit.IconSizeSmall).Shrink(0).TextColor(t.Colors.Muted)
			}
			t.TextRole(ui.Text(c, segment).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0), kit.TextUI).TextColor(t.Colors.Muted)
		}
	})
	kit.Tooltip(c, row, name)
}

// fileToolbar 将保存路由到这个编辑器，不改变右栏跟随的会话。
func (d *Desktop) fileToolbar(c *ui.Context, f *fileTab) {
	d.filePathLabel(c, f.location.Path)
	if !f.disk.ReadOnly && kit.ToolButton(c, kit.IconCheck, d.t("save"), false).Disabled(f.busy || !f.isDirty() || f.conflict != nil).Clicked() {
		d.saveFileTab(f, f.disk.Revision)
	}
}

// fileView 在同一页内切换编辑与只读冲突比较。
func (d *Desktop) fileView(c *ui.Context, f *fileTab) {
	if !f.loaded {
		d.readFileTab(f)
	}
	if f.err != nil {
		if d.fileNotice(c, "", f.err, f.state.Buffer == nil) {
			f.loaded = false
		}
		if f.state.Buffer == nil {
			return
		}
	}
	if f.disk.ReadOnly {
		d.fileNotice(c, d.t("files.readOnly"), nil, false)
	}
	if f.image != nil {
		kit.ImageFilePreview(c, kit.ImageResource{Source: f.image, Alt: path.Base(f.location.Path)}, &f.preview, func() { d.filePathLabel(c, f.location.Path) }).Grow(1).MinHeight(0)
		return
	}
	if reason := unavailableFile(f.disk); reason != "" {
		d.fileNotice(c, d.t(reason), nil, false)
		return
	}
	if f.state.Buffer == nil {
		d.fileNotice(c, d.t("loading"), nil, false)
		return
	}
	if disk := f.conflict; disk != nil {
		t := kit.GetTheme(c)
		ui.Column(c).FillWidth().Padding(t.Space(2)).Gap(t.Space(1)).Background(t.Colors.Panel).Children(func() {
			ui.Text(c, d.t("files.conflict")).TextColor(t.Colors.Warning)
			if reason := unavailableFile(*disk); reason != "" {
				kit.FieldMessage(c, kit.MessageDescription, d.t(reason))
			}
			ui.Row(c).Wrap().Children(func() {
				toggle := "files.compare"
				if f.comparison != nil {
					toggle = "files.back"
				}
				if kit.ToolButton(c, kit.IconBranch, d.t(toggle), false).Disabled(disk.IsBinary || disk.TooLarge).Clicked() {
					if f.comparison != nil {
						f.comparison = nil
					} else {
						f.comparison = &editor.DiffState{Old: newFileBuffer(f.location.Path, disk.Content), New: f.state.Buffer}
					}
				}
				if kit.ToolButton(c, kit.IconDownload, d.t("files.useDisk"), false).Disabled(f.busy).Clicked() {
					f.acceptDisk(*disk)
				}
				if kit.ToolButton(c, kit.IconReplace, d.t("files.overwrite"), false).Disabled(f.busy || disk.Revision == "" || disk.ReadOnly).Clicked() {
					d.saveFileTab(f, disk.Revision)
				}
			})
		})
		if f.state.Buffer == nil {
			return
		}
	}
	if f.comparison != nil {
		kit.Diff(c.Key("compare"), f.comparison).Radius(0).Fill()
		return
	}
	t := kit.GetTheme(c)
	f.state.LineBackgrounds = nil
	if lines := f.referenceLines; lines != nil {
		lines.Color = t.Colors.Selection
		if !f.referenceSince.IsZero() {
			lines.Color = referenceFlash(c, f.referenceSince)
		}
		if lines.Color.A == 0 {
			f.referenceLines = nil
		} else {
			f.state.LineBackgrounds = []editor.LineBackground{*lines}
		}
	}
	f.state.Font = ui.Font{Family: t.Typography.MonoFont, Size: t.Typography.CodeSize}
	f.state.Theme = kit.CodeTheme(c)
	f.state.OnInput = func(ev ui.InputEvent) bool {
		f.referencePointer.observe(ev)
		if ev.Kind == ui.InputKeyDown && ev.Mods == ui.Cmd && (ev.Key == ui.KeyS || ev.PhysicalKey == ui.KeyS) {
			if f.conflict == nil {
				d.saveFileTab(f, f.disk.Revision)
			}
			return true
		}
		return false
	}
	ranges := selectedFileRanges(f)
	loc := f.location
	loc.ExecutorID = f.disk.ExecutorID
	fromMenu := false
	f.state.ContextMenu = func(m *ui.Menu) { fromMenu = len(ranges) > 0 && m.Item(d.t("reference.fileComment")).Chosen() }
	source := editor.View(c.Key("editor"), &f.state).Fill()
	if lines := f.referenceLines; lines != nil && f.referenceSince.IsZero() {
		h := source.Bounds().H
		if h > 0 && f.state.LineTop(lines.Last+1) > 0 {
			top := f.state.LineTop(lines.First)
			bottom := f.state.LineTop(lines.Last + 1)
			f.state.SetScrollY(max(0, min(top, (top+bottom-float64(h))/2)))
			f.referenceSince = c.Now()
		}
		c.Invalidate()
	}
	var end ui.Point
	if len(ranges) > 0 && !f.referencePointer.released {
		pos := f.state.CursorPos()
		prefix := f.state.Buffer.Line(pos.Line)[:pos.Col]
		x, _ := c.MeasureText(0, ui.Span{Text: prefix, Font: t.Typography.MonoFont, Size: t.Typography.CodeSize})
		// MyGo 未暴露光标矩形，横向按等宽文字和行号栏估算。
		end = ui.Point{X: x + 48, Y: float32(f.state.LineTop(pos.Line+1) - f.state.ScrollY())}
	}
	begin := d.referenceAction(c, source, ranges, &f.referencePointer, end, source.Bounds(), d.t("reference.fileComment"), kit.IconMessageSquare, f.workspace, func() []*defs.ReferenceContent { return fileReferences(loc, f.disk.Cwd, "worktree", ranges) })
	if fromMenu {
		begin()
	}
}

// diffTabView 显示磁盘比较，读取失败只在此标签提示。
func (d *Desktop) diffTabView(c *ui.Context, tab *diffTab) {
	if !tab.loaded {
		d.readDiffTab(tab)
	}
	switch {
	case tab.err != nil:
		if d.fileNotice(c, "", tab.err, true) {
			tab.loaded = false
		}
	case tab.unavailable != "":
		d.fileNotice(c, d.t(tab.unavailable), nil, false)
	case tab.state != nil:
		source := kit.Diff(c, tab.state).Radius(0).Fill()
		if r, ok := tab.state.SelectedLines(); ok {
			loc := tab.location
			b, version := tab.state.New, "worktree"
			if r.Side == editor.DiffOld {
				b, version = tab.state.Old, "HEAD"
				if tab.change.OldPath != "" {
					loc.Path = tab.change.OldPath
				}
			}
			ranges := []referenceRange{{buffer: b, version: b.Version(), start: r.Start, end: r.End}}
			begin := d.referenceAction(c, source, ranges, nil, ui.Point{}, source.Bounds(), d.t("reference.fileComment"), kit.IconMessageSquare, tab.workspace, func() []*defs.ReferenceContent { return fileReferences(loc, tab.cwd, version, ranges) })
			kit.ContextMenu(c, source, []kit.MenuItem{{Title: d.t("reference.fileComment"), OnSelect: begin}})
		} else {
			d.referenceAction(c, source, nil, nil, ui.Point{}, source.Bounds(), d.t("reference.fileComment"), kit.IconMessageSquare, tab.workspace, nil)
		}
	default:
		d.fileNotice(c, d.t("loading"), nil, false)
	}
}
