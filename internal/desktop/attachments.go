package desktop

import (
	"cmp"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"
)

const attachmentLimit = 10 << 20

func (draft *conversationDraft) filesReady() bool {
	for _, file := range draft.Files {
		if file.loading || file.err != nil && file.data == nil {
			return false
		}
	}
	return true
}

// uploadDraftFile 依次发送分片，按服务端回执推进或校正偏移。
func uploadDraftFile(ctx context.Context, client runtimeclient.Client, conversationID defs.ConversationID, executorID string, file defs.FileRef, uploadID string, data []byte) (defs.FileRef, error) {
	// 1. 每次只发送一片；空文件也发送带 Final 的分片。
	const chunkSize = 512 << 10
	size := int64(len(data))
	for offset := int64(0); ; {
		end := min(offset+chunkSize, size)
		result, err := client.UploadAttachmentChunk(ctx, &runtimeprotocol.UploadAttachmentChunkParams{
			ConversationID: conversationID,
			ExecutorID:     executorID,
			UploadID:       uploadID,
			FileName:       file.Name,
			MimeType:       file.MIME,
			Offset:         offset,
			Data:           data[offset:end],
			Final:          end == size,
		})
		if err != nil {
			return defs.FileRef{}, err
		}
		// 2. 最后一片已提交就返回引用，否则从服务端确认的位置继续。
		if result.Attachment != nil {
			return *result.Attachment, nil
		}
		if result.ReceivedSize < 0 || result.ReceivedSize > size || result.ReceivedSize == offset {
			return defs.FileRef{}, fmt.Errorf("invalid attachment upload offset: %d", result.ReceivedSize)
		}
		offset = result.ReceivedSize
	}
}

// addDraftFiles 保留选择顺序；已有对话立即上传普通文件，新建时保存本地内容直到发送。
func (d *Desktop) addDraftFiles(key draftKey, draft *conversationDraft, executorID string, paths []string) {
	if len(paths) == 0 {
		return
	}
	if draft.Files == nil {
		draft.Files = make(map[*defs.Content]*draftFile)
	}
	client := d.client
	limitError := fmt.Errorf("%s", d.t("file.too.large"))
	regularError := fmt.Errorf("%s", d.t("file.not.regular"))
	for _, path := range paths {
		part := &defs.Content{Kind: defs.ContentFile, File: &defs.FileRef{Name: filepath.Base(path)}}
		state := &draftFile{loading: true, uploadID: uuid.NewString()}
		draft.Files[part] = state
		draft.Content = append(draft.Content, part)
		draft.InputID = ""
		name := part.File.Name
		d.tasks.Go(func() {
			file := defs.FileRef{Name: name, MIME: mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))}
			var data []byte
			var images []imageAttachment
			info, err := os.Stat(path)
			if err == nil {
				file.Size = info.Size()
				switch {
				case !info.Mode().IsRegular():
					err = regularError
				case file.Size > attachmentLimit:
					err = limitError
				default:
					var f *os.File
					f, err = os.Open(path)
					if err == nil {
						data, err = io.ReadAll(io.LimitReader(f, attachmentLimit+1))
						_ = f.Close()
						file.Size = int64(len(data))
						if file.Size > attachmentLimit {
							err = limitError
						}
					}
				}
			}
			if err == nil {
				detected := http.DetectContentType(data)
				if file.MIME == "" || strings.HasPrefix(detected, "image/") {
					file.MIME = detected
				}
				if strings.HasPrefix(file.MIME, "image/") {
					images, err = prepareImageAttachments(d.ctx, [][]byte{data}, []string{name})
					data = nil
				} else if key.ConversationID != "" && client != nil {
					uploaded, uploadErr := uploadDraftFile(d.ctx, client, key.ConversationID, executorID, file, state.uploadID, data)
					err = uploadErr
					if err == nil {
						file = uploaded
						data = nil
					}
				}
			} else {
				data = nil
			}
			d.window.Update(func() {
				if d.closed || draft.Files[part] != state {
					return
				}
				state.loading, state.err, state.data = false, err, data
				part.File = &file
				if err != nil {
					return
				}
				if len(images) > 0 {
					img := images[0]
					if draftImageBytes(draft.Content)+img.Bytes > attachmentLimit {
						state.err = fmt.Errorf("%s", d.t("images.exceed.10.mib"))
						return
					}
					*part = *img.Content
					d.images[imageResourceKey{url: part.Image.DataURL}] = &imageResource{Source: img.Bitmap}
				}
				if data == nil {
					delete(draft.Files, part)
				}
			})
		})
	}
}

// attachmentStrip 在草稿和用户消息中使用同一行附件，图片保留原图预览。
func (d *Desktop) attachmentStrip(tab *sessionTab, c *ui.Context, content []*defs.Content, draft *conversationDraft) {
	var parts []*defs.Content
	for _, part := range content {
		if part != nil && (part.Image != nil || part.File != nil) {
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return
	}
	t := kit.GetTheme(c)
	color := t.Colors.Panel
	if draft != nil {
		color = t.Colors.Editor
	}
	strip := ui.Box(c.Key("attachment-strip")).Height(40).MinWidth(0).Clip()
	scroll := ui.Local(strip, "scroll", func() ui.ScrollState { return ui.ScrollState{} })
	last := ui.Local(strip, "last-file", func() *defs.Content { return nil })
	strip.Children(func() {
		scroller := ui.ScrollHorizontal(c).Fill().ScrollbarInsets(0, 0, -16, 0).TrackScroll(scroll)
		scroller.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind != ui.InputScroll || ev.DX != 0 || ev.DY == 0 || scroll.MaxX == 0 {
				return false
			}
			x := max(0, min(scroll.MaxX, scroll.X+ev.DY))
			if x == scroll.X {
				return false
			}
			scroll.X = x
			return true
		})
		scroller.Children(func() {
			ui.Row(c).Gap(8).Children(func() {
				for _, part := range parts {
					var state *draftFile
					if draft != nil {
						state = draft.Files[part]
					}
					card := d.attachmentCard(tab, c, part, draft, state)
					if draft != nil && part == parts[len(parts)-1] && part != *last {
						card.ScrollIntoView()
					}
				}
			})
		})
	})
	*last = parts[len(parts)-1]
	strip.DrawOver(func(p *ui.Painter, r ui.Rect) {
		left, right := r, r
		left.W = 16
		right.X += right.W - 16
		right.W = 16
		if scroll.X > 0 {
			p.FillGradient(left, ui.LinearGradient{From: color, To: color.Alpha(0), Angle: 90}, 0)
		}
		if scroll.X < scroll.MaxX {
			p.FillGradient(right, ui.LinearGradient{From: color.Alpha(0), To: color, Angle: 90}, 0)
		}
	})
}

// attachmentCard 绘制图片缩略图或文件卡片，并处理草稿附件的删除。
func (d *Desktop) attachmentCard(tab *sessionTab, c *ui.Context, part *defs.Content, draft *conversationDraft, state *draftFile) ui.Element {
	t := kit.GetTheme(c)
	// 1. 用附件身份作为节点键，草稿未发送时提供删除按钮。
	key := fmt.Sprintf("attachment-%p", part)
	canRemove := draft != nil && !draft.Pending
	var card ui.Element
	var remove ui.Element
	// 2. 图片的删除按钮叠在缩略图内，文件的删除按钮在名称右侧独立占位。
	if part.Image != nil {
		name := cmp.Or(part.Image.Alt, d.t("image.files"))
		card = ui.ButtonBase(c.Key(key)).Size(40, 40).Padding(0).Radius(t.Metrics.Radius).Clip().Background(t.Colors.InsetControl).Border(1, t.Colors.Border).Label(name)
		kit.StyleControlFocus(c, card)
		image := d.getImageResource(nil, part.Image.DataURL, name)
		card.Children(func() {
			if image.Source != nil {
				ui.Image(c, image.Source).Fill().Fit(ui.Cover)
			} else {
				ui.Icon(c, kit.IconImagePlus).Size(16, 16)
			}
			if canRemove {
				label := fmt.Sprintf(d.t("remove.file"), name)
				remove = draftChipRemoveButton(c, label).Absolute().Top(2).Right(2).
					Background(t.Colors.Editor).TextColor(t.Colors.Text)
				kit.Tooltip(c, remove, label)
			}
		})
		if card.Clicked() {
			d.openImagePreview(tab, conversationImage{attachment: part.Image, source: part.Image.DataURL, alt: part.Image.Alt}, draft == nil)
		}
	} else {
		file := part.File
		name := file.Name
		card = ui.Row(c.Key(key)).Role(ui.RoleListItem).Label(name).Height(40).Shrink(0).MaxWidth(200).Padding(0, 8).Gap(8).AlignItems(ui.Center).Radius(t.Metrics.Radius).Background(t.Colors.InsetControl).Border(1, t.Colors.Border)
		hint := file.Path
		if state != nil && state.err != nil {
			hint = externalErrorText(state.err)
		}
		card.Children(func() {
			if state != nil && state.loading && (draft == nil || tab.workspace.record.ID != "") {
				kit.Spinner(c, 16)
			} else {
				ui.Icon(c, fileIcon(file.MIME)).Size(16, 16)
			}
			ui.Column(c).MinWidth(0).Shrink(1).Children(func() {
				t.TextRole(ui.Text(c, name).SingleLine().MinWidth(0).Ellipsis("…"), kit.TextUI)
				detail := attachmentSize(file.Size)
				ink := t.Colors.Muted
				if state != nil && state.err != nil {
					detail, ink = hint, t.Colors.Danger
				}
				t.TextRole(ui.Text(c, detail).SingleLine().MinWidth(0).Ellipsis("…"), kit.TextCaption).TextColor(ink)
			})
			if canRemove {
				label := fmt.Sprintf(d.t("remove.file"), name)
				remove = draftChipRemoveButton(c, label)
				kit.Tooltip(c, remove, label)
			}
		})
		if hint != "" {
			kit.Tooltip(c, card, hint)
		}
	}
	// 3. 悬停或聚焦时显示删除按钮，点击后从草稿移除附件及上传记录。
	if canRemove {
		kit.RevealListRowActions(card, remove)
		if remove.Clicked() {
			draft.Content = slices.DeleteFunc(draft.Content, func(item *defs.Content) bool { return item == part })
			draft.InputID = ""
			delete(draft.Files, part)
		}
	}
	return card.Transition(composerTransition)
}

// draftChipRemoveButton 绘制草稿附件和引用共用的删除按钮。
func draftChipRemoveButton(c *ui.Context, label string) ui.Element {
	// 1. 在 18 点见方的控件内居中绘制 12 点叉号。
	button := kit.SurfaceButton(c, label).Padding(0).Size(18, 18).Shrink(0).Center()
	button.Children(func() { ui.Icon(c, kit.IconX).Size(kit.IconSizeSmall, kit.IconSizeSmall) })
	return button
}

func draftImageBytes(content []*defs.Content) int {
	total := 0
	for _, part := range content {
		if part != nil && part.Image != nil {
			_, encoded, _ := strings.Cut(part.Image.DataURL, ",")
			total += base64.RawStdEncoding.DecodedLen(len(strings.TrimRight(encoded, "=")))
		}
	}
	return total
}

func attachmentSize(bytes int64) string {
	if bytes >= 1<<20 {
		return fmt.Sprintf("%.1f MB", float64(bytes)/(1<<20))
	}
	if bytes >= 1<<10 {
		return fmt.Sprintf("%.1f KB", float64(bytes)/(1<<10))
	}
	return fmt.Sprintf("%d B", bytes)
}

func fileIcon(mime string) *ui.SVG {
	switch {
	case strings.Contains(mime, "zip") || strings.Contains(mime, "compressed") || strings.Contains(mime, "tar"):
		return kit.IconArchive
	case strings.Contains(mime, "json") || strings.Contains(mime, "xml") || strings.Contains(mime, "javascript"):
		return kit.IconBraces
	case strings.Contains(mime, "sheet") || strings.Contains(mime, "csv"):
		return kit.IconListTree
	case strings.HasPrefix(mime, "text/"):
		return kit.IconFileText
	default:
		return kit.IconFiles
	}
}
