package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
	"net/url"
	"strings"

	kit "github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
)

// getBrowserPageURL 从实际页面地址移除凭据。
func getBrowserPageURL(raw string) string {
	// 1. 不使用地址栏里尚未提交的文本。
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u.User = nil
	return u.String()
}

// getBrowserElementTitle 用最内层组件名或标签和 ID 描述网页元素。
func getBrowserElementTitle(component, selector, text string) string {
	// 1. 只有缺少组件信息时才从定位路径取标签，忽略属性值和转义里的分隔符。
	name := strings.TrimSpace(component[strings.LastIndex(component, ">")+1:])
	if name == "" {
		start, end := 0, len(selector)
		escaped, attribute := false, false
		var quote rune
		for i, ch := range selector {
			switch {
			case escaped:
				escaped = false
			case ch == '\\':
				escaped = true
			case quote != 0:
				if ch == quote {
					quote = 0
				}
			case ch == '\'' || ch == '"':
				quote = ch
			case ch == '[':
				attribute = true
				end = min(end, i)
			case ch == ']':
				attribute = false
			case ch == '>' && !attribute:
				start, end = i+1, len(selector)
			case ch == '.' || ch == ':':
				end = min(end, i)
			}
		}
		name = strings.TrimSpace(selector[start:end])
	}
	// 2. 收起时只保留一行可见文字，完整定位在展开卡片中显示。
	snippet, truncated := getMessagePreviewText(strings.Join(strings.Fields(text), " "), 1, 16)
	if snippet == "" {
		return name
	}
	if truncated {
		snippet = strings.TrimSpace(snippet) + "…"
	}
	return name + "「" + snippet + "」"
}

// displayBrowserFrame 同步替换预览、像素与坐标系。
func (tab *browserTab) displayBrowserFrame(frame browserFrame) {
	// 1. 复用画布纹理。
	if tab.bitmap == nil {
		tab.bitmap = ui.NewBitmap(frame.pixels)
	} else {
		tab.bitmap.Update(frame.pixels)
	}
	if frame.device.Width <= 0 || frame.device.Height <= 0 {
		frame.device = browserDevice{Width: float32(frame.pixels.Rect.Dx()), Height: float32(frame.pixels.Rect.Dy())}
	}
	tab.frame, tab.frameVisible = frame, true
	tab.canvas.Repaint()
}

// cancelPick 取消本次请求，恢复定帧期间的最新画面。
func (tab *browserTab) cancelPick() {
	// 1. 点击前和评论阶段都可取消。
	if p := tab.pick; p != nil {
		if p.cancel != nil {
			p.cancel()
		}
		if p.latest.pixels != nil {
			tab.displayBrowserFrame(p.latest)
		}
		tab.pick = nil
		tab.pressed = false
		if edit := tab.workspace.referenceEdit; edit != nil && edit.browser == tab {
			tab.workspace.referenceOpen.Set(false)
		}
	}
}

// handleSelectionEscape 取消待确认矩形时继续定帧，其余阶段退出选取。
func (tab *browserTab) handleSelectionEscape() {
	// 1. 吞掉本次长按，直到按键释放。
	tab.consumeEscape = true
	tab.pickError = ""
	if p := tab.pick; p != nil && p.phase == browserAreaPending {
		p.phase = browserSelectingFrozen
		return
	}
	tab.cancelPick()
}

// handleBrowserSelection 接管画布输入，在本地完成一次选择。
func (d *Desktop) handleBrowserSelection(tab *browserTab, ev ui.PointerEvent) {
	// 1. 选择期间不向浏览器转发任何输入。
	p := tab.pick
	if p.phase == browserPickingElement || p.phase == browserCommenting || p.phase == browserCapturing {
		return
	}

	if ev.Kind == ui.PointerMove && p.phase != browserDragging {
		return
	}
	defer d.browserChanged.Notify()
	switch ev.Kind {
	case ui.PointerCancel:
		tab.pressed = false
		p.phase = browserSelectingFrozen
	case ui.PointerPress:
		if x, y, ok := tab.getBrowserPoint(ev.X, ev.Y); ev.Button == 0 && ok {
			r := p.area
			if p.phase == browserAreaPending && float64(x) >= r.X && float64(x) <= r.X+r.Width && float64(y) >= r.Y && float64(y) <= r.Y+r.Height {
				return
			}
			p.start = ui.Point{X: ev.X, Y: ev.Y}
			p.area = runtime.BrowserRect{}
			p.phase = browserDragging
			tab.pressed = true
		}
	case ui.PointerMove, ui.PointerRelease:
		if p.phase != browserDragging {
			return
		}
		// 2. 画面外的移动不计入阈值，待确认和裁图共用松手时的页面矩形。
		r := tab.getBrowserImageRect()
		end := ui.Point{X: max(r.X, min(ev.X, r.X+r.W)), Y: max(r.Y, min(ev.Y, r.Y+r.H))}
		p.area = runtime.BrowserRect{}
		if math.Hypot(float64(end.X-p.start.X), float64(end.Y-p.start.Y)) >= 16 {
			p.area = tab.getSelectionRect(r, p.start, end)
		}
		if ev.Kind != ui.PointerRelease {
			return
		}

		tab.pressed = false
		// 3. 点选只交付 CSS 坐标；框选等待用户确认。
		if p.area == (runtime.BrowserRect{}) {
			x, y, ok := tab.getBrowserPoint(p.start.X, p.start.Y)
			if !ok {
				tab.cancelPick()
				return
			}
			p.phase = browserPickingElement
			d.pickBrowserElement(tab, int(math.Round(float64(x))), int(math.Round(float64(y))))
			return
		}
		p.start = ui.Point{}
		p.phase = browserAreaPending
	}
}

// captureBrowserArea 在原始画面中裁图，按确认顺序将引用和图片一起加入草稿。
func (d *Desktop) captureBrowserArea(tab *browserTab, rect runtime.BrowserRect, ref *defs.ReferenceContent) {
	// 1. 编码期间保留画面，退出选取后丢弃迟到的截图。
	p, frame := tab.pick, tab.frame
	p.phase = browserCapturing
	d.browserChanged.Notify()
	alt := fmt.Sprintf(d.t("browser.screenshotAlt"), frame.url)
	d.tasks.Go(func() {
		attachment, err := cropBrowserFrame(frame.pixels, frame.device, rect, alt)
		d.window.Update(func() {
			if tab.pick != p {
				return
			}
			defer d.browserChanged.Notify()
			defer tab.cancelPick()
			w := tab.workspace
			root := w.getRootSessionTab()
			if root == nil {
				return
			}
			// 2. 引用先入草稿，截图失败或超出预算时仍保留评论。
			draft := root.composer.getDraft()
			if ref != nil {
				part := draft.appendReferences([]*defs.ReferenceContent{ref})
				if d.isTouchPlatform() {
					w.landingPart.Set(part)
				}
			}
			added := false
			if err != nil {
				d.showFailure(err)
			} else {
				added = d.acceptImageAttachments(draft, []imageAttachment{attachment}, nil)
			}
			// 3. 整批内容写入后才切换标签。
			if ref != nil || added {
				d.showDraft(root)
			}
		})
	})
}

// pickBrowserElement 读取点击元素，用点击时的像素准备可选截图。
func (d *Desktop) pickBrowserElement(tab *browserTab, x, y int) {
	// 1. 固定这次选择、接入以及点击画面。
	p, frame, id, generation, client := tab.pick, tab.frame, tab.attachmentID, tab.generation, tab.workspace.server.client
	ctx, cancel := context.WithCancel(d.ctx)
	p.cancel = cancel
	d.tasks.Go(func() {
		defer cancel()
		info, err := client.PickBrowserElement(ctx, &runtimeprotocol.BrowserPickParams{AttachmentID: id, X: x, Y: y})
		d.window.Update(func() {
			// 2. 不让迟到的回复覆盖下一次选择，页面变化时仅提示重试。
			if tab.pick != p || generation != tab.generation || id != tab.attachmentID {
				return
			}
			defer d.browserChanged.Notify()
			if err != nil {
				tab.cancelPick()
				tab.pickError = fmt.Sprintf(d.t("browser.pickFailed"), err.Error())
				if strings.Contains(err.Error(), runtime.ErrBrowserInSubframe.Error()) {
					tab.pickError = d.t("browser.subframe")
				}
				return
			}
			if info.URL != frame.url || tab.pageURL != frame.url || float32(info.ViewportWidth) != frame.device.Width || float32(info.ViewportHeight) != frame.device.Height || p.latest.pixels != nil && p.latest.device != frame.device {
				tab.cancelPick()
				tab.pickError = d.t("browser.changed")
				return
			}
			p.phase = browserCommenting
			p.element = info
			if d.isTouchPlatform() {
				origin := tab.getBrowserSelectionBounds(tab.getBrowserImageBounds(tab.canvas.Bounds()), info.Rect)
				tab.workspace.beginReferenceEdit(&referenceEdit{origin: origin, browser: tab, refs: []*defs.ReferenceContent{tab.getBrowserReference()}})
				return
			}
			p.editor.focus = true
		})
	})
}

// getBrowserImageRect 取等比居中后网页在画布内的矩形。
func (tab *browserTab) getBrowserImageRect() ui.Rect {
	return tab.browserFrameRect(tab.bounds)
}

func (tab *browserTab) browserFrameRect(bounds ui.Rect) ui.Rect {
	iw, ih := tab.bitmap.Size()
	scale := min(bounds.W/float32(iw), bounds.H/float32(ih))
	w, h := float32(iw)*scale, float32(ih)*scale
	y := (bounds.H - h) / 2
	if tab.alignFrameTop {
		y = 0
	}
	return ui.Rect{X: (bounds.W - w) / 2, Y: y, W: w, H: h}
}

// getSelectionRect 将本地拖动范围换算为页面坐标。
func (tab *browserTab) getSelectionRect(r ui.Rect, a, b ui.Point) runtime.BrowserRect {
	// 1. 反向拖动同样从左上角开始裁剪。
	w, h := float64(tab.frame.device.Width), float64(tab.frame.device.Height)

	return runtime.BrowserRect{X: float64(min(a.X, b.X)-r.X) * w / float64(r.W), Y: float64(min(a.Y, b.Y)-r.Y) * h / float64(r.H), Width: math.Abs(float64(a.X-b.X)) * w / float64(r.W), Height: math.Abs(float64(a.Y-b.Y)) * h / float64(r.H)}
}

// cropBrowserFrame 按原图像素裁剪网页，不包含留白及标注。
func cropBrowserFrame(frame *image.RGBA, device browserDevice, rect runtime.BrowserRect, alt string) (imageAttachment, error) {
	// 1. 起点向下取整，终点向上取整，再与实际画面求交。
	sx, sy := float64(frame.Rect.Dx())/float64(device.Width), float64(frame.Rect.Dy())/float64(device.Height)
	box := image.Rect(int(math.Floor(rect.X*sx)), int(math.Floor(rect.Y*sy)), int(math.Ceil((rect.X+rect.Width)*sx)), int(math.Ceil((rect.Y+rect.Height)*sy))).Intersect(frame.Rect)
	if box.Empty() {
		return imageAttachment{}, errors.New("empty browser screenshot")
	}
	// 2. 只保留独立的裁图和它的预览。
	var data bytes.Buffer
	if err := png.Encode(&data, frame.SubImage(box)); err != nil {
		return imageAttachment{}, err
	}
	return newImageAttachment(data.Bytes(), alt)
}

// getBrowserReference 将选中元素在定帧中的位置和文字加入引用。
func (tab *browserTab) getBrowserReference() *defs.ReferenceContent {
	// 1. 选取时只记来源和摘录，确认时再填入评论。
	info := tab.pick.element
	loc := &defs.BrowserElementLocation{ExecutorID: tab.executorID, SessionName: tab.sessionName, Selector: info.Selector, Component: info.Component}
	return &defs.ReferenceContent{Source: defs.ReferenceSource{Kind: "browser_element", BrowserElement: loc, URI: info.URL}, Excerpt: info.Text}
}

// getBrowserImageBounds 把画布内的图片矩形平移到窗口坐标。
func (tab *browserTab) getBrowserImageBounds(canvas ui.Rect) ui.Rect {
	// 1. 叠加画布在窗口中的偏移。
	r := tab.getBrowserImageRect()
	r.X += canvas.X
	r.Y += canvas.Y
	return r
}

// getBrowserSelectionBounds 将网页矩形映射到窗口内可见的画面。
func (tab *browserTab) getBrowserSelectionBounds(r ui.Rect, rect runtime.BrowserRect) ui.Rect {
	// 1. 按定帧的设备尺寸换算，并裁掉画面外的部分。
	sx, sy := r.W/tab.frame.device.Width, r.H/tab.frame.device.Height
	return r.Intersect(ui.Rect{X: r.X + float32(rect.X)*sx, Y: r.Y + float32(rect.Y)*sy, W: float32(rect.Width) * sx, H: float32(rect.Height) * sy})
}

// browserSelectionView 在可见网页上标注选区与评论，不改动截图像素。
func (d *Desktop) browserSelectionView(tab *browserTab, root ui.Element) {
	// 1. 把浏览器中的 CSS 坐标换算为窗口中的显示矩形。
	p, b := tab.pick, root.Bounds()
	if p == nil && tab.pickError == "" || !tab.frameVisible || b.W <= 0 || b.H <= 0 {
		return
	}
	t := kit.GetTheme()
	gap := t.Space(2)
	r := tab.getBrowserImageBounds(b)
	ui.Overlay(func() {
		label := func(text string, x, y float32, loading bool) {
			bar := ui.Row().Key("browser-hint").Style(s.Position(s.Absolute), s.Padding(t.Space(1), gap), s.Gap(gap), s.Align(s.Center), s.Background(t.Colors.Raised), s.Radius(t.Metrics.Radius), s.MaxWidth(r.W), s.BorderWidth(t.Space(1)/4), s.BorderColor(t.Colors.Border)).PassThrough(true)
			size := bar.Size()
			bar.Style(s.Left(func() float32 { return max(r.X, min(x, r.X+r.W-size.Get().Width)) }), s.Top(func() float32 { return max(r.Y, min(y, r.Y+r.H-size.Get().Height)) })).Children(func() {
				if loading {
					kit.Spinner(kit.IconSizeDefault)
				}
				t.TextRole(ui.Text(text).Style(s.MinWidth(0), s.Shrink(1)), kit.TextCaption).Style(s.TextColor(t.Colors.Text))
			})
		}
		if p == nil {
			label(tab.pickError, r.X+gap, r.Y+gap, false)
			return
		}
		if p.phase == browserPickingElement {
			label(d.t("browser.picking"), b.X+p.start.X+gap, b.Y+p.start.Y+gap, true)
			return
		}
		var rect runtime.BrowserRect
		switch {
		case p.phase == browserCommenting:
			rect = p.element.Rect
		case p.phase == browserAreaPending || p.phase == browserDragging && p.area != (runtime.BrowserRect{}):
			rect = p.area
		default:
			return
		}
		selected := tab.getBrowserSelectionBounds(r, rect)
		x, y := selected.X, selected.Y
		right, bottom := x+selected.W, y+selected.H
		ui.Box().Style(s.Position(s.Absolute), s.Left(x), s.Top(y), s.Width(selected.W), s.Height(selected.H), s.Background(t.Colors.BorderFocused.Alpha(0.12)), s.BorderWidth(t.Space(1)/2), s.BorderColor(t.Colors.BorderFocused)).PassThrough(true)
		if p.phase == browserDragging {
			return
		}
		// 2. 评论和框选操作共享定位：下方空间不足时翻到上方。
		above, below := y, bottom
		info := p.element
		if info != nil {
			labelHeight, labelGap := t.Space(6), t.Space(1)
			labelTop := y - labelHeight - labelGap
			if labelTop < r.Y {
				labelTop = bottom + labelGap
				below = labelTop + labelHeight
			} else {
				above = labelTop
			}
			label(getBrowserElementTitle(info.Component, info.Selector, info.Text), x, labelTop, false)
			if d.isTouchPlatform() {
				return
			}
		}
		place := func(box ui.Element, w, h float32) {
			left, top := x, below+gap
			if p.phase == browserAreaPending {
				left = right - w
			}
			if top+h > r.Y+r.H && above-gap-h >= r.Y {
				top = above - gap - h
			}
			box.Style(s.Position(s.Absolute), s.Left(max(r.X+gap, min(left, r.X+r.W-w-gap))), s.Top(max(r.Y, min(top, r.Y+r.H-h))))
		}
		if p.phase == browserAreaPending {
			inset := t.Space(1)
			panel := kit.StyleMenuPanel(ui.Row().Key("area-actions")).Role(ui.RoleGroup).Style(s.Direction(s.Horizontal), s.Margin(0), s.Padding(inset-1), s.Gap(inset), s.Radius(t.Metrics.Radius))
			place(panel, 2*t.Metrics.ControlHeight+3*inset, t.Metrics.ControlHeight+2*inset)
			panel.Children(func() {
				d.browserSelectionButton(kit.IconCheck, "browser.add").OnClick(func() {
					d.captureBrowserArea(tab, rect, nil)
				})
				d.browserSelectionButton(kit.IconX, "cancel").OnClick(func() {
					p.phase = browserSelectingFrozen
					tab.canvas.Focus()
					d.browserChanged.Notify()
				})
			})
			return
		}
		confirm := func(screenshot bool) {
			if tab.pick != p || p.phase != browserCommenting {
				return
			}
			ref := tab.getBrowserReference()
			ref.Comment = p.editor.comment
			if screenshot {
				d.captureBrowserArea(tab, info.Rect, ref)
				return
			}
			tab.cancelPick()
			d.addReferences(tab.workspace, []*defs.ReferenceContent{ref})
			d.browserChanged.Notify()
		}
		d.referenceComment(root, &p.editor, max(0, r.W-2*gap), false, place, func() { confirm(false) }, func() { tab.cancelPick(); d.browserChanged.Notify() }, func() { confirm(true) })
	})
}

// browserSelectionButton 绘制评论与框选共用的纯图标操作。
func (d *Desktop) browserSelectionButton(icon *ui.SVG, key string) ui.Element {
	label := d.t(key)
	return kit.IconButtonWith(icon, label, kit.IconButtonOpt{Size: kit.IconButtonNav, Tooltip: label}).Key(key)
}
