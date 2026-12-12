package desktop

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strings"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
)

type conversationImage struct {
	attachment *defs.ImageContent
	itemID     defs.ItemID
	source     string
	alt        string
	occurrence int
}

// openImagePreview 保存已加载图片的顺序和缩略图的位置。
func (d *Desktop) openImagePreview(tab *sessionTab, image conversationImage, inConversation bool) {
	// 1. 从当前消息读出顺序，草稿等独立入口只显示选中的图片。
	images, index := []conversationImage{image}, 0
	if inConversation {
		rows, results := buildMessageRows(tab.items, tab.historyPageSeams, d.preferences.ProcessAggregation)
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
	d.imagePreviewState = kit.ImagePreviewState{}
}

// imagePreviewView 使用桌面图片弹窗显示选中图片，并在多张时提供导航。
func (d *Desktop) imagePreviewView(c *ui.Context) {
	if !d.imagePreviewOpen {
		return
	}
	// 1. 保留图片标题、缩放与原有关闭操作。
	image := d.imagePreviewImages[d.imagePreviewIndex]
	title := strings.TrimSpace(image.alt)
	if title == "" {
		if address, err := url.Parse(image.source); err == nil && address.Scheme != "data" && !strings.HasSuffix(address.Path, "/") && address.Path != "" {
			title = path.Base(address.Path)
		}
	}
	t := kit.GetTheme(c)
	width, height := c.Size()
	margin := 2 * t.Space(6)
	panel := kit.ImagePreviewDialog(c, &d.imagePreviewOpen, d.getImageResource(d.imagePreviewTab, image.source, title), &d.imagePreviewState).
		Width(width - margin).MaxWidth(width - margin).Height(height - margin).MaxHeight(height - margin)
	if !d.imagePreviewOpen {
		d.imagePreviewImages = nil
		d.imagePreviewTab = nil
		return
	}
	// 2. 弹窗内的左右键用于切图，优先于缩放分段控件的焦点导航。
	previous := panel.Shortcut(0, ui.KeyLeft)
	next := panel.Shortcut(0, ui.KeyRight)
	count := len(d.imagePreviewImages)
	if count == 1 {
		return
	}
	// 3. 侧边按钮与方向键共用同一次位置更新；计数独立于图片滚动区。
	footerHeight := t.Space(6)
	panel.Padding(0, 0, footerHeight, 0)
	index := d.imagePreviewIndex
	panel.Children(func() {
		ui.Row(c).Absolute().Top(t.Metrics.HeaderHeight).Bottom(footerHeight).Left(t.Space(2)).Right(t.Space(2)).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			previous = kit.IconButtonTip(c.Key("previous-image"), kit.IconChevronLeft, d.t("image.previous")).Background(t.Colors.Panel).Disabled(index == 0).Clicked() || previous
			next = kit.IconButtonTip(c.Key("next-image"), kit.IconChevronRight, d.t("image.next")).Background(t.Colors.Panel).Disabled(index == count-1).Clicked() || next
		})
		ui.Row(c).Absolute().Bottom(0).Left(0).Right(0).Height(footerHeight).Center().Children(func() {
			t.TextRole(ui.Text(c, fmt.Sprintf("%d / %d", index+1, count)), kit.TextCaption).TextColor(t.Colors.Muted)
		})
	})
	if previous && index > 0 {
		d.imagePreviewIndex--
		c.AnimationFrame()
	} else if next && index < count-1 {
		d.imagePreviewIndex++
		c.AnimationFrame()
	}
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
				if call.Name == "spawn_agent" || call.Name == "send_message" {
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
	occurrences := make(map[string]int)
	for block := 1; block < document.Len(); block++ {
		inlines := document.Inlines(block)
		for index, inline := range inlines {
			if inline.Kind == parser.Image && inline.Dest != "" && !inline.Pending {
				occurrences[inline.Dest]++
				alt := parser.PlainText(inlines[index+1 : inline.Next])
				images = append(images, conversationImage{itemID: itemID, source: inline.Dest, alt: alt, occurrence: occurrences[inline.Dest]})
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
