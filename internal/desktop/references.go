package desktop

import (
	"fmt"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// fileReference 保存已显示的整行，不从磁盘重新读文件。
func fileReference(loc defs.FileLocation, cwd, rev string, b *editor.Buffer, start, end int) *defs.ReferenceContent {
	if b == nil || start < 0 || end < start || end >= b.LineCount() || !path.IsAbs(cwd) || loc.ExecutorID == "" || !validFilePath(loc.Path) {
		return nil
	}
	first, last := start+1, end+1
	u := url.URL{Scheme: "file", Path: path.Join(cwd, loc.Path), Fragment: fmt.Sprintf("L%d:%d", first, last)}
	a := b.Offset(editor.Pos{Line: start})
	z := b.Offset(editor.Pos{Line: end, Col: len(b.Line(end))})
	return &defs.ReferenceContent{Source: defs.ReferenceSource{Kind: "file", Location: &loc, Ref: rev, URI: u.String(), StartLine: first, EndLine: last}, Excerpt: b.Slice(a, z)}
}

// referenceRange 标识选区，不保存摘录。文件使用缓冲区版本与整行范围，回复使用段落 ID 和字符范围。
type referenceRange struct {
	buffer             *editor.Buffer
	version, paragraph uint64
	start, end         int
}

func selectedFileRanges(f *fileTab) []referenceRange {
	var ranges []referenceRange
	b := f.state.Buffer
	if b == nil || f.conflict != nil {
		return nil
	}
	for _, s := range f.state.Selections() {
		if !s.Empty() {
			first, last := b.Pos(s.Start()), b.Pos(s.End())
			if last.Col == 0 && last.Line > first.Line {
				last.Line--
			}
			ranges = append(ranges, referenceRange{buffer: b, version: b.Version(), start: first.Line, end: last.Line})
		}
	}
	return ranges
}

func fileReferences(loc defs.FileLocation, cwd, rev string, ranges []referenceRange) []*defs.ReferenceContent {
	var refs []*defs.ReferenceContent
	for _, r := range ranges {
		if r.buffer.Version() == r.version {
			if ref := fileReference(loc, cwd, rev, r.buffer, r.start, r.end); ref != nil {
				refs = append(refs, ref)
			}
		}
	}
	return refs
}

// addReferences 将引用加入来源工作区的根草稿，切回该输入框但不发送。
func (w *desktopConversation) addReferences(refs []*defs.ReferenceContent) {
	root := w.getRootSessionTab()
	if root == nil || len(refs) == 0 {
		return
	}
	if root.composer.draft == nil {
		root.composer.draft = &conversationDraft{}
	}
	for _, ref := range refs {
		root.composer.draft.Content = append(root.composer.draft.Content, &defs.Content{Kind: defs.ContentReference, Reference: ref})
	}
	pane, index := w.getSessionPane(root.sessionID)
	w.selectTab(pane, index)
	root.composer.composerFocusRequested = true
}

// referencePointer 只记录来源控件的主键抬起位置；键盘重新选择后使用选区末端。
type referencePointer struct {
	point               ui.Point
	released, selecting bool
}

func (p *referencePointer) observe(ev ui.InputEvent) bool {
	switch ev.Kind {
	case ui.InputPointerUp:
		if ev.Button == 0 {
			p.point = ui.Point{X: ev.X, Y: ev.Y}
			p.released, p.selecting = true, false
		}
	case ui.InputPointerDown:
		if ev.Button == 0 {
			p.released, p.selecting = false, true
		}
	case ui.InputKeyDown:
		if ev.Mods&ui.Shift != 0 || ev.Key == ui.KeyA && ev.Mods&ui.Cmd != 0 {
			p.released = false
		}
	}
	return false
}

type referenceActionKey struct{}
type referenceActionState struct {
	selection     []referenceRange
	origin        ui.Point
	hidden, focus bool
	pending       []*defs.ReferenceContent
	comment       string
	button        ui.Rect
}

// referenceAction 在选区附近显示引用按钮，按下时捕获选区而不读取剪贴板。
func (d *Desktop) referenceAction(c *ui.Context, source ui.Element, ranges []referenceRange, pointer *referencePointer, fallback ui.Point, viewport ui.Rect, label string, icon *ui.SVG, w *desktopConversation, capture func() []*defs.ReferenceContent) func() {
	state := ui.Local(source, referenceActionKey{}, func() referenceActionState { return referenceActionState{} })
	begin := func() {
		if capture != nil {
			state.pending = capture()
			state.comment = ""
			state.focus = true
			state.hidden = false
			c.AnimationFrame()
		}
	}
	closeEditor := func() { state.pending = nil; state.hidden = true }
	confirm := func() {
		for _, r := range state.pending {
			r.Comment = state.comment
		}
		w.addReferences(state.pending)
		closeEditor()
	}
	b := source.Bounds()
	if b.W <= 0 || b.H <= 0 {
		return begin
	}
	if state.pending == nil {
		if len(ranges) == 0 {
			state.hidden = false
			state.selection = nil
			return begin
		}
		if !slices.Equal(state.selection, ranges) {
			state.hidden = false
			state.selection = ranges
			state.origin = fallback
			if pointer == nil {
				if x, y, ok := source.PointerPosition(); ok {
					state.origin = ui.Point{X: x, Y: y}
				}
			}
		}
		if source.Pressed() || pointer != nil && pointer.selecting {
			return begin
		}
		if pointer != nil {
			state.origin = fallback
			if pointer.released {
				state.origin = pointer.point
			}
		}
	}
	if state.hidden {
		return begin
	}
	if c.Shortcut(0, ui.KeyEscape) {
		closeEditor()
		return begin
	}
	ui.Overlay(c, func() {
		width, height := c.Size()
		t := kit.GetTheme(c)
		gap := t.Space(2)
		left, right := max(float32(0), b.X, viewport.X), min(width, b.X+b.W, viewport.X+viewport.W)
		upper, lower := max(float32(0), viewport.Y), min(height, viewport.Y+viewport.H)
		if right <= left || lower <= upper {
			return
		}
		clamp := func(v, lo, hi float32) float32 { return max(lo, min(v, hi)) }
		place := func(box ui.Element, w, h float32) {
			p := ui.Point{X: b.X + state.origin.X, Y: b.Y + state.origin.Y}
			x, y := p.X+gap, p.Y+gap
			if x+w > right {
				x = p.X - gap - w
			}
			if y+h > lower {
				y = p.Y - gap - h
			}
			if state.pending != nil && state.button.W > 0 {
				x, y = state.button.X, state.button.Y
			}
			x, y = clamp(x, left, right-w), clamp(y, upper, lower-h)
			box.Absolute().Left(x).Top(y)
			if state.pending == nil {
				state.button = ui.Rect{X: x, Y: y, W: w, H: h}
			}
		}

		if state.pending != nil {
			entryWidth := min(float32(300), right-left)
			lineHeight := t.Space(4)
			const border = 1
			inset := t.Space(1)
			panel := kit.StyleMenuPanel(c, ui.Row(c.Key("reference-entry").Key(source.ID()))).Row().Margin(0).Role(ui.RoleGroup).Width(entryWidth).AlignItems(ui.End).Padding(inset-border, inset-border, inset-border, t.Space(3)-border).Gap(inset).Radius(t.Metrics.Radius)
			place(panel, entryWidth, max(panel.Bounds().H, t.Metrics.ControlHeight+2*inset))
			panel.Children(func() {
				input := kit.TextAreaWith(c.Key("reference-input"), &state.comment, kit.InputOpt{Borderless: true, Placeholder: d.t("reference.comment")}).Label(d.t("reference.comment")).Grow(1).MinWidth(0).MinHeight(lineHeight).Lines(1, 4).Margin((t.Metrics.ControlHeight-lineHeight)/2, 0)
				t.TextRole(input, kit.TextCaption)
				if input.Changed() {
					c.AnimationFrame()
				}
				if state.focus {
					state.focus = false
					input.Focus()
				}
				input.OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEnter && k.Mods == 0 {
						state.comment = k.Text()
						confirm()
						return true
					}
					if k.Key == ui.KeyEscape {
						closeEditor()
						return true
					}
					return false
				})
				if kit.IconButtonWith(c, kit.IconCheck, d.t("reference.confirm"), kit.IconButtonOpt{Size: kit.IconButtonRegular}).Clicked() {
					confirm()
				}
			})
			if panel.PressedOutside() {
				closeEditor()
			}
			return
		}
		// 外框保留菜单浮层样式，按钮在框内绘制悬停和按下底色。
		surface := kit.StyleMenuPanel(c, ui.Row(c.Key(source.ID()))).Row().Padding(0).Margin(0).Radius(t.Metrics.Radius)
		labelWidth, _ := c.MeasureText(0, ui.Span{Text: label, Font: t.Typography.Font, Size: t.Typography.CaptionSize})
		place(surface, max(surface.Bounds().W, labelWidth+kit.IconSizeDefault+t.Space(1)+2*t.Space(3)+2), t.Metrics.ControlHeight)
		surface.Children(func() {
			btn := kit.SurfaceButton(c, label).Height(t.Metrics.ControlHeight-2).Padding(0, t.Space(3)).Gap(t.Space(1)).AlignItems(ui.Center)
			btn.Children(func() {
				ui.Icon(c, icon).Size(kit.IconSizeDefault, kit.IconSizeDefault)
				t.TextRole(ui.Text(c, label).SingleLine(), kit.TextCaption)
			})
			if btn.Clicked() {
				begin()
			} else if btn.PressedOutside() {
				state.hidden = true
			}
		})
	})
	return begin
}

// referenceChips 将引用与附件一样按行换行，历史和草稿共用标题、预览和尺寸。
func (d *Desktop) referenceChips(c *ui.Context, tab *sessionTab, content []*defs.Content, draft *conversationDraft) {
	if !slices.ContainsFunc(content, func(p *defs.Content) bool { return p != nil && p.Reference != nil }) {
		return
	}
	t := kit.GetTheme(c)
	row := ui.Row(c.Key("reference-chips")).Wrap().Gap(t.Space(1)).MinWidth(0)
	if draft == nil {
		row.Padding(0, t.Space(2))
	}
	row.Children(func() {
		for i, p := range content {
			if p != nil && p.Reference != nil {
				d.referenceChip(c.Key(i), tab, p, draft)
			}
		}
	})
}

// referenceChip 的标题只描述来源；打开浮层后才绘制摘录、评论。
func (d *Desktop) referenceChip(c *ui.Context, tab *sessionTab, part *defs.Content, draft *conversationDraft) {
	r := part.Reference
	s := r.Source
	t := kit.GetTheme(c)
	title, detail, icon := "", "", kit.IconQuote
	role := kit.TextUI
	if s.Kind == "file" && s.Location != nil {
		role = kit.TextCode
		suffix := ":" + s.LineRange()
		title, detail, icon = path.Base(s.Location.Path)+suffix, s.Location.Path+suffix, kit.IconFileText
	} else {
		var truncated bool
		title, truncated = getMessagePreviewText(getSingleLine(r.Excerpt), 1, 16)
		if truncated {
			title += "…"
		}
	}
	inset := t.Space(1)
	chip := ui.Row(c).Role(ui.RoleGroup).Padding(inset-1).Height(40).MaxWidthPercent(100).MinWidth(0).AlignItems(ui.Center).Radius(t.Metrics.Radius).Border(1, t.Colors.Border).Background(t.Colors.InsetControl)
	open := ui.Local(chip, "open", func() bool { return false })
	chip.Children(func() {
		button := kit.SurfaceButton(c, title).Height(t.Space(8)).Shrink(1).MinWidth(0).Description(r.Comment)
		button.Children(func() {
			ui.Row(c).Shrink(1).MinWidth(0).AlignItems(ui.Center).Gap(t.Space(1)).Children(func() {
				ui.Icon(c, icon).Size(14, 14).Shrink(0)
				t.TextRole(ui.Text(c, title).SingleLine().MinWidth(0).Shrink(1).Ellipsis("…"), role)
				if s.Ref == "HEAD" {
					kit.Badge(c, "HEAD", kit.BadgeNeutral)
				}
			})
		})
		if button.Clicked() {
			*open = !*open
		}
		if draft == nil {
			return
		}
		label := d.t("reference.remove")
		remove := kit.SurfaceButton(c, label).Padding(0).Size(t.Space(8), t.Space(8)).Shrink(0).Center()
		remove.Children(func() { ui.Icon(c, kit.IconX).Size(kit.IconSizeDefault, kit.IconSizeDefault) })
		kit.Tooltip(c, remove, label).Margin(inset+t.Space(1), 0, 0, 0)
		if remove.Clicked() {
			draft.Content = slices.DeleteFunc(draft.Content, func(p *defs.Content) bool { return p == part })
			*open = false
		}
	})
	ui.PopoverBase(c, chip, open, func(panel ui.Element) {
		width, _ := c.Size()
		inset := t.Space(2)
		kit.StyleMenuPanel(c, panel).Selectable().Width(min(float32(320), width-16)).Padding(0).Gap(0)
		if draft != nil {
			panel.AttachTo(chip, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(0, 0, t.Space(1), 0)
		}
		panel.Children(func() {
			ui.Row(c).Unselectable().Padding(t.Space(1), inset).AlignItems(ui.Center).Gap(t.Space(1)).Children(func() {
				ui.Icon(c, icon).Size(kit.IconSizeDefault, kit.IconSizeDefault).TextColor(t.Colors.Muted).Shrink(0)
				if detail != "" {
					t.TextRole(kit.TextWithMutedSuffix(c, detail, tab.workspace.executorSuffix(s.Location.ExecutorID)).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0), kit.TextCode).TextColor(t.Colors.Text)
				} else {
					t.TextRole(ui.Text(c, d.t("reference.add")).SingleLine(), kit.TextUI).TextColor(t.Colors.Muted)
				}
				ui.Spacer(c)
				if kit.ToolButton(c, kit.IconArrowUpRight, d.t("reference.jump"), false).Shrink(0).Clicked() {
					*open = false
					d.openReferenceSource(tab, r)
				}
			})
			kit.ContentDivider(c, kit.DividerHorizontal)
			ui.Column(c).Padding(inset).Gap(inset).Children(func() {
				kit.MarkdownQuote(c, func() {
					role := kit.TextCaption
					if s.Kind == "file" {
						role = kit.TextCode
					}
					t.TextRole(ui.Text(c, r.Excerpt).MaxLines(6).Ellipsis("…"), role).TextColor(t.Colors.Muted)
				})
				if draft == nil {
					if r.Comment != "" {
						t.TextRole(ui.Text(c, r.Comment), kit.TextCaption).TextColor(t.Colors.Text)
					}
					return
				}
				comment := r.Comment
				const border = 1
				input := kit.TextAreaWith(c.Key("comment"), &comment, kit.InputOpt{Borderless: true, Placeholder: d.t("reference.comment")}).Label(d.t("reference.comment")).MinHeight(t.Space(8)).Lines(1, 4).Radius(t.Metrics.Radius).Background(t.Colors.Editor).Border(border, t.Colors.Border).Padding(t.Space(2)-border, t.Space(3)-border)
				if input.Focused() {
					input.Border(border, t.Colors.BorderFocused)
				}
				if t.TextRole(input, kit.TextCaption).Changed() {
					if i := slices.Index(draft.Content, part); i >= 0 {
						next := *r
						next.Comment = comment
						draft.Content[i] = &defs.Content{Kind: defs.ContentReference, Reference: &next}
					}
				}
			})
		})
	})
}

func (d *Desktop) openReferenceSource(tab *sessionTab, ref *defs.ReferenceContent) {
	s := ref.Source
	w := tab.workspace
	if s.Kind == "reply" {
		if s.ConversationID != w.record.ID {
			return
		}
		pane, _ := w.getSessionPane(tab.sessionID)
		if dest := d.openSessionTab(w, pane, s.SessionID); dest != nil {
			dest.replyJump, dest.replyLocated = ref, false
		}
		return
	}
	loc := s.Location
	if loc == nil || loc.SessionID == "" || loc.ConversationID == "" || loc.ExecutorID == "" || !validFilePath(loc.Path) {
		return
	}
	u, err := url.Parse(s.URI)
	if err != nil || u.Scheme != "file" {
		return
	}
	cwd, ok := strings.CutSuffix(u.Path, "/"+loc.Path)
	if !ok {
		return
	}
	if cwd == "" {
		cwd = "/"
	}
	d.openReplyFile(tab, replyFileLink{location: *loc, cwd: cwd, line: s.StartLine, lastLine: s.EndLine, highlight: true})
}

// referenceFlash 显示一秒选区底色，随后在一秒内淡出。
func referenceFlash(c *ui.Context, since time.Time) ui.Color {
	elapsed := c.Now().Sub(since)
	if elapsed >= 2*time.Second {
		return ui.Transparent
	}
	alpha := float32(1)
	if elapsed < time.Second {
		c.After(time.Second - elapsed)
	} else {
		alpha = float32(2*time.Second-elapsed) / float32(time.Second)
		c.After(time.Second / 60)
	}
	return kit.GetTheme(c).Colors.Selection.Alpha(alpha)
}
