package app

import (
	"cmp"
	"context"
	"encoding/base64"
	"fmt"
	kit "github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/google/uuid"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
				defer draft.draftChanged.Notify()
				if d.closed || draft.Files[part] != state {
					return
				}
				defer state.changed.Notify()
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
					d.cacheImageAttachment(img)
				}
				if data == nil {
					delete(draft.Files, part)
				}
			})
		})
	}
}

// cacheImageAttachment 缓存新附件的位图，已有图片沿用同一份加载状态。
func (d *Desktop) cacheImageAttachment(attachment imageAttachment) {
	// 1. 仅首次加入这个地址时写入已解码的位图。
	key := imageResourceKey{url: attachment.Content.Image.DataURL}
	if d.images[key] == nil {
		d.images[key] = &imageResource{Source: attachment.Bitmap}
	}
}

// attachmentStrip 横向展示用户消息的附件。
func (d *Desktop) attachmentStrip(tab *sessionTab, content []*defs.Content) {
	var parts []*defs.Content
	for _, part := range content {
		if part != nil && (part.Image != nil || part.File != nil) {
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return
	}
	t := kit.GetTheme()
	color := t.Colors.Panel
	if t.Style.FitBubbleContent && t.Style.MessageStyle == kit.MessageStyleBubble {
		color = t.Colors.Inset
	}
	// 1. 横向滚动区随最高的附件卡片撑开。
	strip := ui.Box().Key("attachment-strip").Style(s.MinWidth(0), s.Overflow(s.Clip))
	scroll := ui.NewScrollState()

	strip.Children(func() {
		scroller := ui.ScrollView().Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Width(s.Fill)).ScrollbarInsets(s.Pad(0, 0, -16, 0)).TrackScroll(scroll)
		scroller.OnScroll(func(ev ui.ScrollEvent) bool {
			if ev.DX != 0 || ev.DY == 0 || scroll.MaxX() == 0 {
				return false
			}
			x := max(0, min(scroll.MaxX(), scroll.X()+ev.DY))
			if x == scroll.X() {
				return false
			}
			scroll.ScrollTo(x, scroll.Y())
			return true
		})
		scroller.Children(func() {
			ui.Row().Style(s.Gap(kit.GetTheme().Space(2))).Children(func() {
				for _, part := range parts {
					d.attachmentCard(tab, part, nil, nil)
				}
			})
		})
	})

	strip.DrawOver(func(p *ui.Painter, r ui.Rect) {
		left, right := r, r
		left.W = 16
		right.X += right.W - 16
		right.W = 16
		if scroll.X() > 0 {
			p.FillGradient(left, ui.LinearGradient{From: color, To: color.Alpha(0), Angle: 90}, 0)
		}
		if scroll.X() < scroll.MaxX() {
			p.FillGradient(right, ui.LinearGradient{From: color.Alpha(0), To: color, Angle: 90}, 0)
		}
	})
}

// attachmentCard 绘制图片缩略图或文件卡片，并处理草稿附件的删除。
func (d *Desktop) attachmentCard(tab *sessionTab, part *defs.Content, draft *conversationDraft, state *draftFile) ui.Element {
	t := kit.GetTheme()
	// 1. 用附件身份作为节点键，草稿未发送时提供删除按钮。
	key := fmt.Sprintf("attachment-%p", part)
	opt := kit.ThumbnailOpt{InBubble: draft == nil}
	if draft != nil {
		opt.OnRemove = func() {
			if draft.Pending {
				return
			}
			draft.Content = slices.DeleteFunc(draft.Content, func(item *defs.Content) bool { return item == part })
			draft.InputID = ""
			delete(draft.Files, part)
			draft.draftChanged.Notify()
		}
	}
	// 2. 图片打开预览，文件显示上传进度、大小或错误。
	var hint string
	var card ui.Element
	var photo conversationImage
	if part.Image != nil {
		photo = conversationImage{attachment: part.Image, source: part.Image.DataURL, alt: part.Image.Alt}
		opt.Label = cmp.Or(part.Image.Alt, d.t("image.files"))
		opt.Image = func() ui.ImageSource {
			return d.getImageResource(tab, part.Image.DataURL, opt.Label).Source
		}
		opt.OnOpen = func() {
			d.openImagePreview(tab, photo, draft == nil, card)
		}
	} else {
		file := part.File
		name := file.Name
		opt.Label = name
		hint = file.Path
		if state != nil && state.err != nil {
			hint = externalErrorText(state.err)
		}
		opt.Content = func() {
			ui.Row().Style(s.Gap(t.Space(2)), s.Align(s.Center), s.MinWidth(0), s.Shrink(1)).Children(func() {
				if state != nil && state.loading && (draft == nil || tab.workspace.record.ID != "") {
					kit.Spinner(kit.IconSizeDefault)
				} else {
					ui.Icon(fileIcon(file.MIME)).Style(s.Width(kit.IconSizeLarge), s.Height(kit.IconSizeLarge))
				}
				ui.Column().Style(s.MinWidth(0), s.Shrink(1)).Children(func() {
					t.TextRole(ui.Text(name).Style(s.SingleLine(true), s.MinWidth(0), s.Ellipsis("…")), kit.TextUI)
					detail := attachmentSize(file.Size)
					ink := t.Colors.TextSecondary
					if state != nil && state.err != nil {
						detail, ink = hint, t.Colors.Danger
					}
					t.TextRole(ui.Text(detail).Style(s.SingleLine(true), s.MinWidth(0), s.Ellipsis("…")), kit.TextCaption).Style(s.TextColor(ink))
				})
			})
		}
	}
	if part.Image != nil {
		card = kit.AttachmentThumbnail(opt)
		d.registerImagePreviewAnchor(tab, photo, card, true)
	} else {
		card = kit.ComposerChip(kit.ComposerChipOpt{Label: opt.Label, InBubble: opt.InBubble, Content: opt.Content, OnRemove: opt.OnRemove})
	}
	card.Key(key)
	if hint != "" {
		kit.Tooltip(card, hint)
	}
	return card.Style(kit.ComposerTransition(t))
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
