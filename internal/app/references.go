package app

import (
	"fmt"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/mygo/ui/editor"
	"github.com/VaalaCat/openvaala/pkg/defs"
)

// fileReference 保存已显示的整行，不从磁盘重新读文件。
func fileReference(loc defs.FileLocation, cwd, rev string, b *editor.Buffer, start, end int) *defs.ReferenceContent {
	if b == nil || start < 0 || end < start || end >= b.LineCount() || !isTargetAbsPath(cwd) || loc.ExecutorID == "" || !validFilePath(loc.Path) {
		return nil
	}
	first, last := start+1, end+1
	// 1. 文件来源可在另一台机器上，按目标路径而非 App 宿主系统编码。
	filePath := path.Join(cwd, loc.Path)
	if hasTargetDrive(cwd) || strings.HasPrefix(cwd, `\\`) || strings.HasPrefix(cwd, "//") {
		filePath = "/" + path.Join(strings.ReplaceAll(cwd, `\`, "/"), loc.Path)
	}
	u := url.URL{Scheme: "file", Path: filePath, Fragment: fmt.Sprintf("L%d:%d", first, last)}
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

// selectedBufferRanges 将正文选区换算成缓冲区的整行范围。
func selectedBufferRanges(b *editor.Buffer, selections []editor.Selection) []referenceRange {
	var ranges []referenceRange
	// 1. 选区刚好结束于下一行行首时，只取前一行。
	for _, s := range selections {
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
func (d *Desktop) addReferences(w *desktopConversation, refs []*defs.ReferenceContent) *defs.Content {
	// 1. 按选取顺序追加，首张卡片作为落点。
	root := w.getRootSessionTab()
	if root == nil || len(refs) == 0 {
		return nil
	}
	first := root.composer.getDraft().appendReferences(refs)
	d.showDraft(root)
	return first
}

// showDraft 显示主会话草稿，桌面端继续编辑。
func (d *Desktop) showDraft(root *sessionTab) {
	// 1. 触控端只展示落入草稿的引用卡。
	w := root.workspace
	pane, index := w.getSessionPane(root.sessionID)
	if d.isTouchPlatform() || d.workspace != w || d.page != "" {
		w.selectTab(pane, index)
	} else {
		w.activateTab(pane, index)
	}
	root.composer.draft.draftChanged.Notify()
}

// appendReferences 把同一批选区写入草稿，返回第一张新卡。
func (draft *conversationDraft) appendReferences(refs []*defs.ReferenceContent) *defs.Content {
	// 1. 每张卡单独分配，重复摘录也保留各自的位置。
	draft.InputID = ""
	first := len(draft.Content)
	for _, ref := range refs {
		draft.Content = append(draft.Content, &defs.Content{Kind: defs.ContentReference, Reference: ref})
	}
	return draft.Content[first]
}

// beginReferenceEdit 开始一次独立的评论编辑。
func (w *desktopConversation) beginReferenceEdit(edit *referenceEdit) {
	// 1. 上一次编辑离场前不接受新的选区。
	if w.referenceEdit != nil {
		return
	}
	// 2. 已有引用从原评论开始，新引用从空白开始。
	if edit.existing != nil {
		edit.comment.Set(edit.existing.Reference.Comment)
	}
	w.referenceEdit = edit
	w.referenceOpen.Set(true)
}

// referenceComposer 在工作区底部显示引用预览、评论和确认操作。
func (d *Desktop) referenceComposer(w *desktopConversation) {
	// 1. 关闭来源视图时放弃未确认的评论和定帧。
	cancel := func() {
		if !w.referenceOpen.Peek() {
			return
		}
		if tab := w.referenceEdit.browser; tab != nil {
			tab.cancelPick()
			d.browserChanged.Notify()
			return
		}
		w.referenceOpen.Set(false)
	}
	ui.OnCleanup(func() { cancel(); w.landingPart.Set(nil); w.referenceEdit = nil })
	// 2. 离场后清除评论和落卡目标。
	kit.FloatingComposer(&w.referenceOpen, kit.FloatingComposerOpt{
		Origin:   func() ui.Rect { return w.referenceEdit.origin },
		Target:   func() (ui.Element, bool) { return w.referenceEdit.landingChip, w.landingPart.Peek() != nil },
		OnCancel: cancel,
		OnDismiss: func() {
			w.referenceEdit = nil
			w.landingPart.Set(nil)
		},
		Preview: func() string {
			// 3. 预览只显示一行，已有卡保留跳转到来源的入口。
			edit := w.referenceEdit
			var ref *defs.ReferenceContent
			if edit.existing != nil {
				ref = edit.existing.Reference
			} else {
				ref = edit.refs[0]
			}
			source := ref.Source
			label := getSingleLine(ref.Excerpt)
			if loc := source.Location; loc != nil {
				label = path.Base(loc.Path) + ":" + source.LineRange() + " · " + label
			}
			if el := source.BrowserElement; el != nil {
				label = getBrowserElementTitle(el.Component, el.Selector, ref.Excerpt)
			}
			if len(edit.refs) > 1 {
				label = fmt.Sprintf("%d × %s", len(edit.refs), label)
			}
			return label
		},
		Content: func(_, _ ui.Element) *ui.TextAreaElement {
			edit := w.referenceEdit
			input := kit.TextAreaWith(&edit.comment, kit.InputOpt{Role: kit.InputRoleEmbedded, Placeholder: d.t("reference.comment")})
			input.Label(d.t("reference.comment"))
			kit.ComposerToolbar(func() { kit.IconButton(kit.IconX, d.t("cancel")).OnClick(cancel) }, func() {
				if part := edit.existing; part != nil && part.Reference.Source.Kind != defs.ReferenceKindBrowserLog {
					kit.IconButton(kit.IconArrowUpRight, d.t("reference.jump")).OnClick(func() { cancel(); d.openReferenceSource(w.getRootSessionTab(), part.Reference) })
				}
			}, func() {
				action := d.t("reference.confirm")
				var camera ui.Element
				if edit.browser != nil {
					action = d.t("browser.add")
					camera = kit.IconButton(kit.IconCamera, d.t("browser.addScreenshot")).OnClick(func() { d.confirmReferenceEdit(w, true) })
				}
				confirm := kit.SendButton(kit.IconCheck, action, action, kit.IconButtonPrimary).OnClick(func() { d.confirmReferenceEdit(w, false) })
				if tab := edit.browser; tab != nil {
					capturing := func() bool {
						d.browserChanged.Get()
						return tab.pick == nil || tab.pick.phase == browserCapturing
					}
					input.Disabled(capturing)
					camera.Disabled(capturing)
					confirm.Disabled(capturing)
				}
			})
			return input
		},
	})
}

// confirmReferenceEdit 确认评论，写入本次编辑对应的根草稿项。
func (d *Desktop) confirmReferenceEdit(w *desktopConversation, withScreenshot bool) {
	// 1. 已有卡片在原位置替换，保留发送中的快照。
	edit := w.referenceEdit
	comment := edit.comment.Peek()
	if part := edit.existing; part != nil {
		draft := w.getRootSessionTab().composer.draft
		index := slices.Index(draft.Content, part)
		if index < 0 {
			d.showToast(kit.ToastOpt{Title: d.t("reference.missing"), Kind: kit.ToastError})
		} else {
			if part.Reference.Comment != comment {
				next := *part.Reference
				next.Comment = comment
				part = &defs.Content{Kind: defs.ContentReference, Reference: &next}
				draft.Content[index] = part
				draft.InputID = ""
				draft.draftChanged.Notify()
			}
			w.landingPart.Set(part)
		}
		w.referenceOpen.Set(false)
		return
	}
	// 2. 浏览器截图在定帧上完成后再切页，其余引用直接加入草稿。
	for _, ref := range edit.refs {
		ref.Comment = comment
	}
	if withScreenshot {
		d.captureBrowserArea(edit.browser, edit.browser.pick.element.Rect, edit.refs[0])
		return
	}
	w.landingPart.Set(d.addReferences(w, edit.refs))
	if edit.browser != nil {
		edit.browser.cancelPick()
		d.browserChanged.Notify()
		return
	}
	w.referenceOpen.Set(false)
}

type referenceActionState struct {
	focus   bool
	comment string
}

// referenceEditor 在会话或文件视图中保存选区快照，关闭前不再访问原文元素。
func (d *Desktop) referenceEditor(source ui.Element, label string, w *desktopConversation) func(ui.Rect, []*defs.ReferenceContent) {
	// 1. 移动端把选区快照交给工作区，桌面保留阅读区附近的编辑器。
	if d.isTouchPlatform() {
		return func(origin ui.Rect, refs []*defs.ReferenceContent) {
			if len(refs) > 0 {
				w.beginReferenceEdit(&referenceEdit{origin: origin, refs: refs})
			}
		}
	}
	// 2. 桌面按窗口宽度显示锚点浮层或底部面板。
	windowSize := ui.Current().Size()
	editing := ui.NewSignal(false)
	anchorRect := ui.NewSignal(ui.Rect{})
	anchorSize := kit.GetTheme().Space(1)
	var pendingRefs []*defs.ReferenceContent
	var commentEditor referenceActionState
	closeEditor := func() { editing.Set(false) }
	kit.AdaptivePopover(editing, kit.AdaptivePopoverOpt{
		AnchorRect:        anchorRect.Get,
		AlignContentStart: true,
		Placement:         ui.Placement{Side: ui.SideTop, Align: style.Start, Offset: kit.GetTheme().Space(2)},
		Title:             label,
		SheetBelow:        composerFoldWidth,
	}, func(sheet bool, panel ui.Element, _ *ui.Signal[ui.Element]) {
		// 3. 窄窗的模态面板退出后，再把键盘交给已确认的草稿。
		var confirmed bool
		if sheet {
			ui.OnCleanup(func() {
				if confirmed {
					w.getRootSessionTab().composer.composerHandle.AutoFocus()
				}
			})
		}
		confirm := func() {
			for _, ref := range pendingRefs {
				ref.Comment = commentEditor.comment
			}
			confirmed = true
			d.addReferences(w, pendingRefs)
			closeEditor()
		}
		content := func() {
			commentEditor.focus = true
			d.referenceComment(source, &commentEditor, windowSize.Peek().Width, !sheet, nil, confirm, closeEditor, nil)
		}
		if sheet {
			content()
		} else {
			panel.Children(content)
		}
	})
	// 4. 打开编辑器时保存本批引用和窗口坐标。
	return func(origin ui.Rect, refs []*defs.ReferenceContent) {
		pendingRefs = refs
		commentEditor.comment = ""
		anchorRect.Set(ui.Rect{X: origin.X, Y: origin.Y, W: anchorSize, H: max(anchorSize, origin.H)})
		editing.Set(true)
	}
}

// getBrowserLogLocation 返回控制台和引用使用的短位置与完整地址。
func getBrowserLogLocation(source defs.ReferenceSource) (label, full string) {
	// 1. 有脚本位置时显示文件名，否则显示地址路径。
	full = source.SourceURL
	if full == "" {
		full = source.URI
	}
	label, _, _ = strings.Cut(full, "#")
	label, _, _ = strings.Cut(label, "?")
	if u, err := url.Parse(full); err == nil && u.Scheme != "" {
		label = u.EscapedPath()
		if u.Opaque != "" {
			label = u.Opaque
		}
		if label == "" {
			label = "/"
		}
	}
	if source.StartLine > 0 {
		if label != "" && label != "/" {
			label = path.Base(label)
		}
		suffix := fmt.Sprintf(":%d", source.StartLine)
		if source.Column > 0 {
			suffix += fmt.Sprintf(":%d", source.Column)
		}
		label, full = label+suffix, full+suffix
	}
	return label, full
}

// fitBrowserLogLocation 保留长路径的末尾，完整版由悬停提示显示。
func fitBrowserLogLocation(label string) string {
	// 1. 保留最多 40 个字符的路径末尾。
	chars := []rune(label)
	if len(chars) <= 40 {
		return label
	}
	return "…" + string(chars[len(chars)-39:])
}

// referenceChips 将引用与附件一样按行换行，历史和草稿共用标题、预览和尺寸。
func (d *Desktop) referenceChips(tab *sessionTab, content []*defs.Content, draft *conversationDraft) {
	if !slices.ContainsFunc(content, func(p *defs.Content) bool { return p != nil && p.Reference != nil }) {
		return
	}
	t := kit.GetTheme()
	row := ui.Row().Key("reference-chips").Style(style.Wrap(true), style.Gap(t.Space(1)), style.MinWidth(0))
	if draft == nil {
		row.Style(style.Padding(0, t.Metrics.BubbleInset))
	}
	row.Children(func() {
		for _, p := range content {
			if p != nil && p.Reference != nil {
				d.referenceChip(tab, p, draft)
			}
		}
	})
}

// referenceChip 的标题只描述来源；打开浮层后才绘制摘录、评论。
func (d *Desktop) referenceChip(tab *sessionTab, part *defs.Content, draft *conversationDraft) ui.Element {
	// 1. 根据引用来源生成卡片标题和图标。
	r := part.Reference
	s := r.Source
	t := kit.GetTheme()
	title, detail, icon := "", "", kit.IconQuote
	var fullLogLocation string
	role := kit.TextUI
	browser := s.BrowserElement
	if s.Kind == defs.ReferenceKindBrowserLog {
		line, _, _ := strings.Cut(r.Excerpt, "\n")
		title, icon = strings.TrimSpace(line), kit.IconTerminal
		if title == "" {
			title = d.t("browser.console")
		}
		detail, fullLogLocation = getBrowserLogLocation(s)
	} else if browser != nil {
		title, icon = getBrowserElementTitle(browser.Component, browser.Selector, r.Excerpt), kit.IconCrosshair
	} else if s.Kind == "file" && s.Location != nil {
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
	opt := kit.ComposerChipOpt{Label: title, Icon: icon, InBubble: draft == nil, RemoveLabel: d.t("reference.remove")}
	if draft != nil {
		opt.OnRemove = func() {
			draft.Content = slices.DeleteFunc(draft.Content, func(p *defs.Content) bool { return p == part })
			draft.InputID = ""
			draft.draftChanged.Notify()
		}
	}
	if role == kit.TextCode || s.Ref == "HEAD" {
		opt.Content = func() {
			ui.Icon(icon).Style(style.Width(t.Metrics.IconRow), style.Height(t.Metrics.IconRow))
			t.TextRole(ui.Text(title).Style(style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0)), role)
			if s.Ref == "HEAD" {
				kit.Badge("HEAD", kit.BadgeNeutral)
			}
		}
	}
	// 2. 移动端草稿卡打开悬浮编辑器，确认后落回草稿。
	if draft != nil && d.isTouchPlatform() {
		w := tab.workspace
		var chip ui.Element
		opt.OnOpen = func() { w.beginReferenceEdit(&referenceEdit{origin: chip.Bounds(), existing: part}) }
		opt.Concealed = func() bool { return w.landingPart.Get() == part }
		chip = kit.ComposerChip(opt).Description(r.Comment)
		ui.Watch(opt.Concealed, func(landing, _ bool) {
			if landing {
				edit := w.referenceEdit
				edit.landingChip = chip
				ui.OnCleanup(func() {
					if edit.landingChip == chip {
						edit.landingChip = ui.Element{}
					}
				})
			}
		})
		return chip
	}
	// 3. 其他卡片使用自适应面板显示摘录和评论。
	open := ui.NewSignal(false)
	opt.OnOpen = func() { open.Set(true) }
	chip := kit.ComposerChip(opt).Description(r.Comment)
	if browser != nil {
		kit.Tooltip(chip, s.URI)
	}
	placement := ui.Placement{Side: ui.SideBottom}
	if draft != nil {
		placement.Side = ui.SideTop
	}
	inset := t.RowInset()
	content := func(sheet bool) {
		if sheet {
			ui.Row().Style(style.Align(style.Center), style.Padding(0, t.Metrics.HighlightInset)).Children(func() {
				t.TextRole(ui.Text(title).Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")), kit.TextNavTitle)
				if s.Kind != defs.ReferenceKindBrowserLog {
					kit.IconButtonWith(kit.IconArrowUpRight, d.t("reference.jump"), kit.IconButtonOpt{Size: kit.IconButtonToolbar}).OnClick(func() { open.Set(false); d.openReferenceSource(tab, r) })
				}
			})
		} else {
			ui.Row().Unselectable().Style(style.Padding(t.Space(1), inset), style.Align(style.Center), style.Gap(t.Space(1))).Children(func() {
				ui.Icon(icon).Style(style.Width(kit.IconSizeDefault), style.Height(kit.IconSizeDefault), style.TextColor(t.Colors.TextSecondary), style.NoShrink(true))
				if browser != nil {
					t.TextRole(ui.Text(s.URI).Style(style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0)), kit.TextCaption).Style(style.TextColor(t.Colors.TextSecondary))
				} else if s.Kind == defs.ReferenceKindBrowserLog {
					label := t.TextRole(ui.Text(fitBrowserLogLocation(detail)).Style(style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0)), kit.TextCaption).Style(style.TextColor(t.Colors.TextSecondary))
					kit.Tooltip(label, fullLogLocation)
				} else if detail != "" {
					t.TextRole(kit.TextWithMutedSuffix(detail, tab.workspace.executorSuffix(s.Location.ExecutorID)).Style(style.SingleLine(true)).Style(style.Ellipsis("…")).Style(style.Shrink(1)).Style(style.MinWidth(0)), kit.TextCode).Style(style.TextColor(t.Colors.Text))
				} else {
					t.TextRole(ui.Text(d.t("reference.add")).Style(style.SingleLine(true)), kit.TextUI).Style(style.TextColor(t.Colors.TextSecondary))
				}
				ui.Spacer()
				if s.Kind == defs.ReferenceKindBrowserLog {
					return
				}
				jump := "reference.jump"
				if browser != nil {
					jump = "browser.source"
				}
				kit.ToolButton(kit.IconArrowUpRight, d.t(jump), false).Style(style.Shrink(0)).OnClick(func() {
					open.Set(false)
					d.openReferenceSource(tab, r)
				})
			})
			kit.ContentDivider(kit.DividerHorizontal)
		}
		ui.Column().Style(style.Padding(inset), style.Gap(inset)).Children(func() {
			if browser != nil {
				t.TextRole(ui.Text(browser.Selector), kit.TextCode)
				if browser.Component != "" {
					t.TextRole(ui.Text(browser.Component), kit.TextCaption).Style(style.TextColor(t.Colors.TextSecondary))
				}
			}
			if r.Excerpt != "" {
				kit.MarkdownQuote(func() {
					role := kit.TextCaption
					if s.Kind == "file" {
						role = kit.TextCode
					}
					t.TextRole(ui.Text(r.Excerpt).Style(style.MaxLines(6), style.Ellipsis("…")), role).Style(style.TextColor(t.Colors.Text))
				})
			}
			if draft == nil {
				if r.Comment != "" {
					t.TextRole(ui.Text(r.Comment), kit.TextCaption).Style(style.TextColor(t.Colors.Text))
				}
				return
			}
			comment := ui.NewSignal(r.Comment)
			input := kit.TextAreaWith(comment, kit.InputOpt{Role: kit.InputRoleEmbedded, Placeholder: d.t("reference.autosave")}).Lines(1, 4)
			input.Label(d.t("reference.comment"))
			input.OnChange(func() {
				if i := slices.Index(draft.Content, part); i >= 0 {
					next := *r
					next.Comment = comment.Peek()
					if draft.Pending {
						part = &defs.Content{Kind: defs.ContentReference}
						draft.Content[i] = part
					}
					part.Reference = &next
					r = &next
					draft.InputID = ""
				}
			})
		})
	}
	kit.AdaptivePopover(open, kit.AdaptivePopoverOpt{
		Anchor:       chip,
		Placement:    placement,
		SheetBelow:   composerFoldWidth,
		SheetOnTouch: true,
	}, func(sheet bool, panel ui.Element, _ *ui.Signal[ui.Element]) {
		if sheet {
			content(true)
			return
		}
		panel.Selectable().Style(style.Width(t.Space(80)), style.Padding(0), style.Gap(0)).Children(func() { content(false) })
	})
	return chip
}

func (d *Desktop) openReferenceSource(tab *sessionTab, ref *defs.ReferenceContent) {
	s := ref.Source
	w := tab.workspace
	if loc := s.BrowserElement; loc != nil {
		pane, _ := w.getSessionPane(tab.sessionID)
		w.openBrowser(pane, loc.ExecutorID, loc.SessionName)
		return
	}
	if s.Kind == "reply" {
		if s.ConversationID != w.record.ID {
			return
		}
		pane, _ := w.getSessionPane(tab.sessionID)
		if dest := d.openSessionTab(w, pane, s.SessionID); dest != nil {
			dest.replyLocated = false
			dest.replyJump.Set(ref)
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
func referenceFlash(since time.Time) style.Color {
	c := ui.Current()
	elapsed := c.Now().Sub(since)
	if elapsed >= 2*time.Second {
		return style.Transparent
	}
	alpha := float32(1)
	if elapsed >= time.Second {
		alpha = float32(2*time.Second-elapsed) / float32(time.Second)
	}
	return kit.GetTheme().Colors.Selection.Alpha(alpha)
}

// referenceComment 在来源附近编辑评论，回车确认，Esc 或点外部取消。
func (d *Desktop) referenceComment(source ui.Element, state *referenceActionState, available float32, anchoredPopover bool, place func(ui.Element, float32, float32), confirm, closeEditor, capture func()) {
	// 1. 文件、回复与浏览器元素共享同一个评论浮层。
	t := kit.GetTheme()
	entryWidth := min(float32(300), available)

	inset := t.Space(1)
	panel := ui.Row().Key(source.ID()).Role(ui.RoleGroup).Style(style.Width(entryWidth), style.Align(style.End), style.Gap(inset))
	if !anchoredPopover {
		panel.Style(style.Padding(0, t.RowInset()))
	}
	if place != nil {
		place(panel, entryWidth, max(panel.Bounds().H, t.Metrics.ControlHeight+2*inset))
	}
	panel.Children(func() {
		comment := ui.NewSignal(state.comment)
		input := kit.TextAreaWith(comment, kit.InputOpt{Role: kit.InputRoleEmbedded, Placeholder: d.t("reference.comment")}).Lines(1, 4)
		input.Label(d.t("reference.comment")).Style(style.Grow(1), style.MinWidth(0), style.AlignSelf(style.Center))
		input.OnChange(func() { state.comment = comment.Peek() })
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
		if capture == nil {
			kit.IconButtonWith(kit.IconCheck, d.t("reference.confirm"), kit.IconButtonOpt{Size: kit.IconButtonNav}).OnClick(func() {
				confirm()
			})
			return
		}
		d.browserSelectionButton(kit.IconCheck, "browser.add").OnClick(func() {
			confirm()
		})
		d.browserSelectionButton(kit.IconCamera, "browser.addScreenshot").OnClick(func() {
			capture()
		})
	})
	panel.OnPressOutside(closeEditor)
}
