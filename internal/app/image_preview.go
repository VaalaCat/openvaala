package app

import (
	"encoding/json"
	"net/url"
	"path"
	"slices"
	"strings"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/mygo/ui/markdown/parser"
	"github.com/VaalaCat/openvaala/pkg/defs"
)

type conversationImage struct {
	attachment *defs.ImageContent
	itemID     defs.ItemID
	source     string
	alt        string
	offset     int
}

type imagePreviewAnchorKey struct {
	tab   *sessionTab
	image conversationImage
}

// registerImagePreviewAnchor 记录已挂载的图片缩略图。
func (d *Desktop) registerImagePreviewAnchor(tab *sessionTab, image conversationImage, element ui.Element, cover bool) {
	// 1. 登记可作为触控动画落点的图片，卸载时移除。
	t := kit.GetTheme()
	if !t.Touch {
		return
	}
	key := imagePreviewAnchorKey{tab, image}
	if d.imagePreviewAnchors == nil {
		d.imagePreviewAnchors = make(map[imagePreviewAnchorKey]map[ui.Element]kit.ImagePreviewAnchor)
	}
	anchors := d.imagePreviewAnchors[key]
	if anchors == nil {
		anchors = make(map[ui.Element]kit.ImagePreviewAnchor)
		d.imagePreviewAnchors[key] = anchors
	}
	anchors[element] = kit.NewImagePreviewAnchor(element, cover, func() bool {
		d.dialogsChanged.Get()
		return d.imagePreviewOpen && d.imagePreviewTab == tab && image == d.imagePreviewImages[d.imagePreviewIndex]
	})
	ui.OnCleanup(func() {
		delete(anchors, element)
		if len(anchors) == 0 {
			delete(d.imagePreviewAnchors, key)
		}
	})
}

// openImagePreview 保存已加载图片的顺序和缩略图的位置。
func (d *Desktop) openImagePreview(tab *sessionTab, image conversationImage, inConversation bool, thumbnail ui.Element) {
	// 1. 从当前消息读出顺序，草稿等独立入口只显示选中的图片。
	images, index := []conversationImage{image}, 0
	if inConversation {
		rows, results := buildMessageRows(tab.items, tab.historyPageSeams, d.preferences.ProcessAggregation, tab.itemCursor != 0)
		loaded := getConversationImages(rows, tab.items, results)
		if found := slices.IndexFunc(loaded, func(candidate conversationImage) bool {
			if image.attachment != nil {
				return image.attachment == candidate.attachment
			}
			return candidate == image
		}); found >= 0 {
			images, index = loaded, found
		}
	}
	d.imagePreviewImages, d.imagePreviewIndex, d.imagePreviewOpen = images, index, true
	d.imagePreviewTab = tab
	d.imagePreviewThumbnail = thumbnail
	d.imagePreviewState = kit.ImagePreviewState{}
	d.dialogsChanged.Notify()
}

// imagePreviewView 使用桌面图片弹窗显示选中图片，并在多张时提供导航。
func (d *Desktop) imagePreviewView() {
	open := ui.NewSignal(d.imagePreviewOpen)
	ui.Watch(func() bool { d.dialogsChanged.Get(); return d.imagePreviewOpen }, func(v, _ bool) { open.Set(v) })

	ui.Watch(open.Get, func(visible, _ bool) {
		if !visible {
			d.imagePreviewOpen = false
			d.imagePreviewImages = nil
			d.imagePreviewTab = nil
			d.imagePreviewThumbnail = ui.Element{}
			d.dialogsChanged.Notify()
		}
	})

	index := ui.NewMemo(func() int { d.dialogsChanged.Get(); return d.imagePreviewIndex })
	resourceAt := func(i int) kit.ImageResource {
		// 1. 保留图片标题、缩放与原有关闭操作。
		if i < 0 || i >= len(d.imagePreviewImages) {
			return kit.ImageResource{}
		}
		image := d.imagePreviewImages[i]
		title := strings.TrimSpace(image.alt)
		if title == "" {
			if address, err := url.Parse(image.source); err == nil && address.Scheme != "data" && !strings.HasSuffix(address.Path, "/") && address.Path != "" {
				title = path.Base(address.Path)
			}
		}
		return d.getImageResource(d.imagePreviewTab, image.source, title)
	}
	if kit.GetTheme().Touch {
		kit.MobileImagePreview(open, kit.MobileImagePreviewOpt{
			Page: index.Get, Count: func() int { d.dialogsChanged.Get(); return len(d.imagePreviewImages) },
			SelectPage: func(i int) { d.imagePreviewIndex = i; d.dialogsChanged.Notify() },
			Image:      resourceAt,
			Anchor: func(i int) kit.ImagePreviewAnchor {
				anchors := d.imagePreviewAnchors[imagePreviewAnchorKey{d.imagePreviewTab, d.imagePreviewImages[i]}]
				if anchor, ok := anchors[d.imagePreviewThumbnail]; ok && !anchor.Element.Shown().Empty() {
					return anchor
				}
				for _, anchor := range anchors {
					if !anchor.Element.Shown().Empty() {
						return anchor
					}
				}
				return kit.ImagePreviewAnchor{}
			},
		})
		return
	}
	resource := func() kit.ImageResource { return resourceAt(index.Get()) }
	// 2. 保持弹窗与缩放状态，只在切图时替换图片内容。
	move := func(delta int) {
		if target := d.imagePreviewIndex + delta; target >= 0 && target < len(d.imagePreviewImages) {
			d.imagePreviewIndex = target
			d.dialogsChanged.Notify()
		}
	}
	ui.Effect(func() {
		d.dialogsChanged.Get()
		if d.imagePreviewOpen {
			d.imagePreviewState.PageIndex = index.Get
			d.imagePreviewState.PageCount = len(d.imagePreviewImages)
			d.imagePreviewState.Navigate = move
			d.imagePreviewState.Image = resource
		}
	})
	kit.ImagePreviewDialog(open, ui.Untrack(resource), &d.imagePreviewState)
}

// getConversationImages 从已加载的消息展示行按顺序读取图片。
func getConversationImages(rows []messageRow, items []viewItem, results map[string]*defs.ToolResult) []conversationImage {
	// 1. 展开过程组；配对结果出现在调用行而非第二次出现。
	var images []conversationImage
	for _, row := range rows {
		indexes := row.ProcessGroupIndexes
		if len(indexes) == 0 {
			indexes = []int{row.Index}
		}
		for _, index := range indexes {
			view := items[index]
			item := view.Item
			var markdown string
			var streaming bool
			var attachments []*defs.ImageContent
			switch {
			case item.Message != nil:
				user := isUserMessage(item)
				if !user {
					markdown, streaming = messageMarkdown(item.Message.Content), item.ModelCallID != "" && view.Streaming
				}
				for _, part := range item.Message.Content {
					if part != nil && part.Image != nil && (!user || part.Text == nil || !part.Text.IsContext) {
						attachments = append(attachments, part.Image)
					}
				}
			case item.ToolCall != nil:
				call := item.ToolCall
				switch normalizeToolName(call.Name) {
				case "spawn_agent", "send_message":
					var args map[string]any
					if json.Unmarshal([]byte(call.Arguments), &args) == nil {
						markdown = stringField(args, "message")
					}
				}
				if result := results[call.CallID]; result != nil {
					attachments = result.Images
				}
			case item.ToolResult != nil:
				attachments = item.ToolResult.Images
			case item.Reasoning != nil:
				markdown, streaming = reasoningText(item.Reasoning), view.Streaming
			case item.ContextSummary != nil:
				markdown = item.ContextSummary.Text
			case item.ClientInstruction != nil:
				markdown = item.ClientInstruction.Text
			case item.AgentsInstruction != nil:
				markdown = item.AgentsInstruction.Text
			case item.SkillInstruction != nil:
				markdown = item.SkillInstruction.Text
			case item.MemoryIndex != nil:
				markdown = item.MemoryIndex.Text
			}
			// 2. 正文 Markdown 图片先于二进制附件。
			images = appendMarkdownImages(images, item.ID, markdown, streaming)
			for _, image := range attachments {
				if image != nil && image.DataURL != "" {
					images = append(images, conversationImage{attachment: image, source: image.DataURL, alt: image.Alt})
				}
			}
		}
	}
	return images
}

// appendMarkdownImages 从桌面 Markdown 解析树按原序追加图片节点。
func appendMarkdownImages(images []conversationImage, itemID defs.ItemID, text string, streaming bool) []conversationImage {
	// 1. 使用与原生正文相同的解析器；代码块不产生图片节点。
	if !strings.Contains(text, "![") {
		return images
	}
	document := parser.Parse(text)
	document.SetStreaming(streaming)
	for block := 1; block < document.Len(); block++ {
		inlines := document.Inlines(block)
		for index, inline := range inlines {
			if inline.Kind == parser.Image && inline.Dest != "" && !inline.Pending {
				alt := parser.PlainText(inlines[index+1 : inline.Next])
				images = append(images, conversationImage{itemID: itemID, source: inline.Dest, alt: alt, offset: inline.Start})
			}
		}
	}
	return images
}

// messageMarkdown 按 Web 的正文顺序以换行连接文字块。
func messageMarkdown(content []*defs.Content) string {
	// 1. 只合并文字，附图由各自的入口处理。
	var parts []string
	for _, part := range content {
		if part != nil && part.Text != nil {
			parts = append(parts, part.Text.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// reasoningText 取推理有内容的摘要，否则取正文。
func reasoningText(reasoning *defs.Reasoning) string {
	// 1. 摘要和正文都使用原有的分段拼接方式。
	if text := strings.TrimSpace(strings.Join(reasoning.Summary, "")); text != "" {
		return text
	}
	return strings.TrimSpace(strings.Join(reasoning.Content, ""))
}
