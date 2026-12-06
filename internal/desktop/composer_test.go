package desktop

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"slices"
	"testing"

	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type unavailableReadingClient struct{ runtimeclient.Client }

// TestComposerRemoveChip 检查草稿删除按钮的占位、对比度和交互。
func TestComposerRemoveChip(t *testing.T) {
	const pictureName = "thumbnail.png"
	const fileName = "a-long-file-name-that-must-not-run-under-the-remove-button.txt"
	for _, tt := range []struct {
		name, theme, label, cardLabel string
		kind                          defs.ContentKind
		imageColor                    color.Color
		keyboard                      bool
	}{
		{"浅色主题黑图片", "light", "移除 " + pictureName, pictureName, defs.ContentImage, color.Black, false},
		{"深色主题白图片", "dark", "移除 " + pictureName, pictureName, defs.ContentImage, color.White, true},
		{"长文件名", "light", "移除 " + fileName, "文件卡片", defs.ContentFile, nil, true},
		{"引用", "light", "删除引用", "引用标题", defs.ContentReference, nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Theme = tt.theme
			part := &defs.Content{Kind: tt.kind}
			switch tt.kind {
			case defs.ContentImage:
				bitmap := image.NewRGBA(image.Rect(0, 0, 40, 40))
				draw.Draw(bitmap, bitmap.Bounds(), image.NewUniform(tt.imageColor), image.Point{}, draw.Src)
				part.Image = &defs.ImageContent{DataURL: "test-thumbnail", Alt: pictureName}
				d.images[part.Image.DataURL] = &imageResource{Source: ui.NewBitmap(bitmap)}
			case defs.ContentFile:
				part.File = &defs.FileRef{Name: fileName}
			case defs.ContentReference:
				part.Reference = &defs.ReferenceContent{Excerpt: "引用标题"}
			}
			draft := &conversationDraft{Content: []*defs.Content{part}}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				if tt.kind == defs.ContentFile {
					d.attachmentCard(d.getSelectedSessionTab(), c, part, draft, nil).Label(tt.cardLabel)
					return
				}
				d.attachmentsView(d.getSelectedSessionTab(), c, draft)
			}, 320, 120)
			card, foundCard := tester.Find(tt.cardLabel)
			remove, foundRemove := tester.Find(tt.label)
			if !foundCard || !foundRemove || remove.W != 18 || remove.H != 18 {
				t.Fatalf("卡片或删除按钮尺寸不正确：%+v / %+v；%q", card, remove, tester.Texts())
			}
			switch tt.kind {
			case defs.ContentImage:
				if card.W != 40 || card.H != 40 || remove.Y-card.Y != 3 || card.X+card.W-remove.X-remove.W != 3 {
					t.Fatalf("删除按钮应在缩略图内侧右上角：%+v / %+v", card, remove)
				}
				tester.Move(card.X+4, card.Y+card.H/2)
				frame := tester.Image()
				x, y := int(remove.X+9), int(remove.Y+9)
				if background := frame.RGBAAt(x, y-7); background == frame.RGBAAt(x, y) || background == frame.RGBAAt(x, y+12) {
					t.Fatal("缩略图、按钮底色与叉号应可区分")
				}
			case defs.ContentFile:
				fileNameBounds, foundName := tester.Find(fileName)
				if !foundName || fileNameBounds.W <= 0 || fileNameBounds.X+fileNameBounds.W > remove.X || remove.Y != card.Y+(card.H-remove.H)/2 {
					t.Fatalf("删除按钮应垂直居中，不遮挡文件名：%+v / %+v / %+v", card, fileNameBounds, remove)
				}
			case defs.ContentReference:
				if remove.X != card.X+card.W+4 || remove.Y != card.Y+(card.H-remove.H)/2 {
					t.Fatalf("删除按钮应与引用标题保持 4pt 间距并垂直居中：%+v / %+v", card, remove)
				}
			}
			if tt.keyboard {
				tester.Move(0, 0)
				tester.Key(0, ui.KeyTab)
				if tt.kind == defs.ContentImage {
					tester.Key(0, ui.KeyTab)
				}
				if !tester.Focused(tt.label) {
					t.Fatalf("Tab 应到达 %q", tt.label)
				}
				tester.Key(0, ui.KeyEnter)
			} else if err := tester.Click(tt.label); err != nil {
				t.Fatal(err)
			}
			if len(draft.Content) != 0 || d.imagePreviewOpen {
				t.Fatal("删除操作应移除草稿条目，不打开原图")
			}
		})
	}
}

// TestComposerPendingInputActions 检查排队项在悬停或键盘聚焦后提供的操作。
func TestComposerPendingInputActions(t *testing.T) {
	for _, tt := range []struct {
		name                          string
		merged, unsupported, keyboard bool
		join, prioritize              bool
	}{
		{name: "普通排队", join: true, prioritize: true},
		{name: "键盘进入操作", keyboard: true, join: true, prioritize: true},
		{name: "已加入本轮", merged: true},
		{name: "不支持加入本轮", unsupported: true, prioritize: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.workspace.record.ID = "conversation"
			d.getSelectedSessionTab().sessionID = "root"
			d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "root"}, ActiveTurnID: "turn"}}
			if tt.unsupported {
				d.getSelectedSessionTab().externalCapabilities = &defs.ExternalCapabilities{SupportsSteer: false}
			}
			d.getSelectedSessionTab().pendingInputs = session.SessionPendingInputs{SteerTurnID: "turn", Inputs: []session.PendingInput{{ItemID: "queued", Preview: "排队预览", IsSteer: tt.merged}}}
			tester := ui.NewTester(func(c *ui.Context) { d.applyAppearance(c); d.composerView(d.getSelectedSessionTab(), c) }, 900, 420)
			preview, shown := tester.Find("排队预览")
			if !shown {
				t.Fatalf("有队列时应默认展开：%q", tester.Texts())
			}
			menu, hasMenu := tester.Find("待处理操作")
			actionsPainted := func() bool {
				frame := tester.Image()
				x, y := int(menu.X), int(menu.Y)
				background := frame.RGBAAt(x-1, y)
				for dy := 2; dy < int(menu.H)-2; dy++ {
					for dx := 2; dx < int(menu.W)-2; dx++ {
						if frame.RGBAAt(x+dx, y+dy) != background {
							return true
						}
					}
				}
				return false
			}
			if tester.HasText("补充") != tt.merged || !hasMenu || actionsPainted() {
				t.Fatalf("未交互的队列项状态：%q", tester.Texts())
			}
			if tt.keyboard {
				tester.Key(0, ui.KeyTab)
				tester.Key(0, ui.KeyTab)
				if !tester.Focused("取回") {
					t.Fatalf("Tab 没有到达取回按钮：%q", tester.Texts())
				}
			} else {
				tester.Move(preview.X+4, preview.Y+preview.H/2)
			}
			if after, _ := tester.Find("排队预览"); after != preview || !actionsPainted() || !tester.HasText("取回") || tester.HasText("加入本轮") != tt.join {
				t.Fatalf("行内操作或预览位置不正确：%+v → %+v，%q", preview, after, tester.Texts())
			}
			if err := tester.Click("待处理操作"); err != nil {
				t.Fatal(err)
			}
			if !tester.HasText("撤回") || tester.HasText("优先执行") != tt.prioritize || tester.HasText("加入本轮") != tt.join {
				t.Fatalf("更多操作不正确：%q", tester.Texts())
			}
		})
	}
}

// TestComposerPendingInputViewport 检查队列折叠、内部滚动和输入框位置。
func TestComposerPendingInputViewport(t *testing.T) {
	for _, tt := range []struct {
		name  string
		width int
	}{
		{"宽窗口", 1280}, {"窄窗口", 900}, {"内容列收缩", 720},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.workspace.record.ID = "conversation"
			d.getSelectedSessionTab().sessionID = "root"
			d.getSelectedSessionTab().pendingInputs.Inputs = []session.PendingInput{{ItemID: "1", Preview: "排队一"}, {ItemID: "2", Preview: "排队二"}, {ItemID: "3", Preview: "排队三"}}
			tester := ui.NewTester(func(c *ui.Context) { d.applyAppearance(c); d.composerView(d.getSelectedSessionTab(), c) }, tt.width, 420)
			before, _ := tester.Find("消息输入")
			header, _ := tester.Find("排队 3")
			// 抽屉四周共用 4 点内缩，顶边和侧边各 1pt；底部只用父布局的分隔线。
			frame := tester.Image()
			left, right := int(before.X)+4, int(before.X+before.W)-5
			middle := tt.width / 2
			dividerY := int(before.Y) - 9
			border := frame.RGBAAt(0, dividerY)
			inside := frame.RGBAAt(middle, dividerY-1)
			if header.X != float32(left+4) || header.X+header.W != float32(right-3) || header.Y != 4 || dividerY != 120 ||
				frame.RGBAAt(middle, 0) != border || frame.RGBAAt(left, 14) != border || frame.RGBAAt(right, 14) != border || frame.RGBAAt(left, dividerY) != border || frame.RGBAAt(right, dividerY) != border ||
				frame.RGBAAt(left, 0) == border || inside == border || inside != frame.RGBAAt(middle, dividerY+1) {
				t.Errorf("抽屉应沿输入列对齐，并以同色的单线接缝连接输入区：标题=%+v，输入框=%+v", header, before)
			}
			firstPreview, _ := tester.Find("排队一")
			if firstPreview.X != header.X+8+16+8 {
				t.Errorf("队列预览应继承行内边距、图标位和间距：标题=%+v，预览=%+v", header, firstPreview)
			}
			rowY := int(firstPreview.Y + firstPreview.H/2)
			beforeHover := frame.RGBAAt(left+4, rowY)
			leftOutside, rightOutside := frame.RGBAAt(left+3, rowY), frame.RGBAAt(right-3, rowY)
			tester.Move(float32(middle), float32(rowY))
			hover := tester.Image()
			if hover.RGBAAt(left+4, rowY) != hover.RGBAAt(right-4, rowY) || hover.RGBAAt(left+4, rowY) == beforeHover ||
				hover.RGBAAt(left+3, rowY) != leftOutside || hover.RGBAAt(right-3, rowY) != rightOutside {
				t.Error("悬停底色应距抽屉两侧各 4 点")
			}
			d.getSelectedSessionTab().pendingInputs.Inputs = append(d.getSelectedSessionTab().pendingInputs.Inputs, session.PendingInput{ItemID: "4", Preview: "排队四"})
			tester.Frame()
			input, _ := tester.Find("消息输入")
			first, firstShown := tester.Find("排队一")
			visible := func(label string) bool {
				r, ok := tester.Find(label)
				return ok && r.W > 0 && r.H > 0
			}
			if !firstShown || visible("排队四") || before != input {
				t.Fatalf("第 4 条应在滚动区外，且输入框不移动：%+v → %+v；%q", before, input, tester.Texts())
			}
			tester.Scroll(first.X+4, first.Y+first.H/2, 0, 28)
			if after, _ := tester.Find("消息输入"); after != input || visible("排队一") || !visible("排队四") {
				t.Fatalf("滚动应只移动队列条目：%+v → %+v；%q", input, after, tester.Texts())
			}
			if err := tester.Click("排队 4"); err != nil {
				t.Fatal(err)
			}
			if visible("排队四") {
				t.Fatalf("点击标题后应折叠：%q", tester.Texts())
			}
			if after, _ := tester.Find("消息输入"); after.Y != 36+1+8 {
				t.Fatalf("抽屉收起后应仅占 36 点：输入框=%+v", after)
			}
			d.getSelectedSessionTab().workspace.record.ID = "another"
			tester.Frame()
			if !tester.HasText("排队一") {
				t.Fatalf("切换会话后队列应默认展开：%q", tester.Texts())
			}
		})
	}
}

// TestUnsyncedComposerSubmit 检查键盘发送与按钮同样等待当前目标完成同步。
func TestUnsyncedComposerSubmit(t *testing.T) {
	// 1. 尚未同步时真实键盘和按钮均不进入 RPC。
	for _, keyboard := range []bool{false, true} {
		name := "button"
		if keyboard {
			name = "keyboard"
		}
		t.Run(name, func(t *testing.T) {
			d := testDesktop()
			d.client = unavailableReadingClient{}
			d.workspace.record.ID = "conversation"
			d.getSelectedSessionTab().sessionID = "root"
			d.workspace.record = defs.Conversation{ID: "conversation", RootSessionID: "root"}
			tester := ui.NewTester(d.view, 1280, 820)
			if err := tester.Click("消息输入"); err != nil {
				t.Fatal(err)
			}
			tester.Type("preserved unsynced draft")
			if keyboard {
				tester.Key(0, ui.KeyEnter)
			} else {
				_ = tester.Click("发送")
			}
			draft := d.getSelectedSessionTab().composer.draft
			if draft.Pending || draftText(draft.Content) != "preserved unsynced draft" {
				t.Fatal("unsynced composer submitted or lost draft")
			}
		})
	}
}

// TestComposerInput 验证 IME 组字与换行由原生输入控件处理。
func TestComposerInput(t *testing.T) {
	// 1. 原生组字不触发发送，Shift+Enter 保留换行。
	for _, name := range []string{"composition", "newline"} {
		t.Run(name, func(t *testing.T) {
			d := testDesktop()
			tester := ui.NewTester(d.view, 1280, 820)
			if err := tester.Click("消息输入"); err != nil {
				t.Fatal(err)
			}
			if name == "composition" {
				tester.Compose("中文", 2)
				tester.Key(0, ui.KeyEnter)
			} else {
				tester.Type("line")
				tester.Key(ui.Shift, ui.KeyEnter)
				tester.Type("two")
			}
			draft := d.getSelectedSessionTab().composer.draft
			if draft.Pending {
				t.Fatal("IME/newline submitted")
			}
			if name == "newline" && draftText(draft.Content) != "line\ntwo" {
				t.Fatalf("draft=%q", draftText(draft.Content))
			}
		})
	}
}

// TestComposerSendAfterCompletion 在补全写回草稿后、输入框重绘前按回车，验证实际发送的正文。
func TestComposerSendAfterCompletion(t *testing.T) {
	for _, tt := range []struct {
		name string
		mods ui.Modifiers
	}{{"send", 0}, {"queue", ui.Cmd}} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			client := &historyPageClient{}
			d.client, d.window, d.getSelectedSessionTab().readingReady = client, &mygo.Window{}, true
			d.workspace.record.ID = "c1"
			d.getSelectedSessionTab().sessionID = "root"
			key := draftKey{d.serverID, "c1"}
			draft := &conversationDraft{Content: replaceDraftText(nil, "/stat")}
			d.getSelectedSessionTab().composer.draft = draft
			tester := ui.NewTester(func(c *ui.Context) {
				text := draftText(draft.Content)
				d.composerInput(d.getSelectedSessionTab(), c, key, draft, &text)
			}, 400, 100)
			if err := tester.Click("消息输入"); err != nil {
				t.Fatal(err)
			}
			completed, _ := insertSlashSkillAt("/stat", "status", 5)
			draft.Content = replaceDraftText(draft.Content, completed)
			tester.Key(tt.mods, ui.KeyEnter)
			d.tasks.Wait()
			if len(client.inputs) != 1 {
				t.Fatalf("submitted %d inputs, want 1", len(client.inputs))
			}
			if got := draftText(client.inputs[0].Content); got != "/status " {
				t.Fatalf("submitted %q, want %q", got, "/status ")
			}
		})
	}
}

// TestDraftCompletion 检查迟到发送只清理原内容，保留图片和新文字。
func TestDraftCompletion(t *testing.T) {
	// 1. 发送材料用真实指针身份，不将图片降成纯文本。
	image := &defs.Content{Kind: defs.ContentImage, Image: &defs.ImageContent{DataURL: "first"}}
	laterImage := &defs.Content{Kind: defs.ContentImage, Image: &defs.ImageContent{DataURL: "second"}}
	sent := []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "sent"}}, image}
	for _, tt := range []struct{ name, text, want string }{{"append", "sent next", "next"}, {"rewrite", "changed", "changed"}, {"same", "sent", ""}} {
		t.Run(tt.name, func(t *testing.T) {
			content := []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: tt.text}}, image, laterImage}
			got := removeSentContent(content, sent)
			if draftText(got) != tt.want {
				t.Fatalf("text=%q", draftText(got))
			}
			count := 0
			for _, part := range got {
				if part.Image != nil {
					count++
					if part != laterImage {
						t.Fatal("wrong image retained")
					}
				}
			}
			if count != 1 {
				t.Fatalf("images=%d", count)
			}
		})
	}
}

// TestMigratedDraftImage 检查异步图片返回仍进入创建前发起的同一草稿对象。
func TestMigratedDraftImage(t *testing.T) {
	// 1. 对话创建只迁移草稿键，图片任务握有原对象。
	for _, name := range []string{"text draft", "image only"} {
		t.Run(name, func(t *testing.T) {
			d := testDesktop()
			draft := &conversationDraft{Pending: true}
			if name == "text draft" {
				draft.Content = replaceDraftText(nil, "keep")
			}
			d.getSelectedSessionTab().composer.draft = draft
			d.parkedDrafts[draftKey{"fixture", "created"}] = draft
			d.getSelectedSessionTab().composer.draft = nil
			var data bytes.Buffer
			if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
				t.Fatal(err)
			}
			attachments, err := prepareImageAttachments(d.ctx, [][]byte{data.Bytes()}, []string{"image.png"})
			d.acceptImageAttachments(draft, attachments, err)
			if d.getSelectedSessionTab().composer.draft != nil {
				t.Fatal("old draft key recreated")
			}
			if !draft.Pending || !isContentPresent(draft.Content) {
				t.Fatal("draft lifecycle or image lost")
			}
			if draft.Content[len(draft.Content)-1].Image == nil {
				t.Fatal("image lost")
			}
		})
	}
}

// TestSkillCompletionAtCaret 检查光标位于正文中间时的键盘补全保留后缀。
func TestSkillCompletionAtCaret(t *testing.T) {
	// 1. 使用原生输入、移动光标及 Tab，不直接调用补全 handler。
	for _, tt := range []struct {
		name, text, want string
		caret            int
	}{{"middle", "before /re after", "before /read  after", 10}, {"Chinese", "中文 /re 后文", "中文 /read  后文", 6}} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.skillCatalogs[getSkillCatalogKey("", d.newAgent, d.newExecutor, d.newDirectory)] = &skillCatalog{Skills: []skill.SkillInfo{{Name: "read"}}}
			tester := ui.NewTester(d.view, 1280, 820)
			if err := tester.Click("消息输入"); err != nil {
				t.Fatal(err)
			}
			tester.Type(tt.text)
			tester.Key(0, ui.KeyHome)
			for range tt.caret {
				tester.Key(0, ui.KeyRight)
			}
			tester.Key(0, ui.KeyTab)
			got := draftText(d.getSelectedSessionTab().composer.draft.Content)
			if got != tt.want {
				t.Fatalf("draft=%q want=%q", got, tt.want)
			}
		})
	}
}

// TestSlashCompletionMenu 检查输入 / 时技能补全浮层的内容和状态，且打开浮层不改变输入区布局。
func TestSlashCompletionMenu(t *testing.T) {
	// 1. 每个用例预置一个来源的技能目录状态，再在输入框里输入文字。
	skills := []skill.SkillInfo{{Name: "pdf-reader", Description: "读取 PDF 文件"}, {Name: "release-notes", Description: "整理发布说明"}}
	for _, tt := range []struct {
		name    string
		typed   string
		catalog *skillCatalog
		want    []string
		missing []string
	}{
		{"names and descriptions", "/", &skillCatalog{Skills: skills}, []string{"/pdf-reader", "读取 PDF 文件", "/release-notes", "整理发布说明"}, nil},
		{"prefix filters", "/pd", &skillCatalog{Skills: skills}, []string{"/pdf-reader"}, []string{"/release-notes"}},
		{"no match", "/zzz", &skillCatalog{Skills: skills}, []string{"没有匹配的 Skill"}, []string{"/pdf-reader"}},
		{"loading", "/", &skillCatalog{Loading: true}, []string{"加载中…"}, []string{"没有匹配的 Skill"}},
		{"error", "/", &skillCatalog{Err: runtimeclient.ErrConnectionLost}, []string{"与本机服务的连接已断开"}, []string{"没有匹配的 Skill"}},
		{"path is not a trigger", "a/b", &skillCatalog{Skills: skills}, nil, []string{"/pdf-reader", "没有匹配的 Skill"}},
		{"word after space", "查看 /re", &skillCatalog{Skills: skills}, []string{"/release-notes"}, []string{"/pdf-reader"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			tester := ui.NewTester(d.view, 1280, 820)
			tester.SetLocale("zh-Hans")
			before, found := tester.Find("发送")
			if !found {
				t.Fatalf("missing send button: %q", tester.Texts())
			}
			if err := tester.Click("消息输入"); err != nil {
				t.Fatal(err)
			}
			// 失败的目录不缓存，浮层关闭时会被清掉，所以在输入框获得焦点之后再放入。
			d.skillCatalogs[getSkillCatalogKey("", d.newAgent, d.newExecutor, d.newDirectory)] = tt.catalog
			tester.Type(tt.typed)
			texts := tester.Texts()
			for _, name := range tt.want {
				if !slices.Contains(texts, name) {
					t.Fatalf("%q is missing in %q", name, texts)
				}
			}
			for _, name := range tt.missing {
				if slices.Contains(texts, name) {
					t.Fatalf("%q must not be shown in %q", name, texts)
				}
			}
			// 2. 浮层不占布局：发送按钮的位置和打开之前相同。
			if after, _ := tester.Find("发送"); after != before {
				t.Fatalf("send button moved from %+v to %+v", before, after)
			}
		})
	}
}

// TestComposerRecallPreviousMessage 检查输入框为空时按 Up 取回自己发的上一条消息，再按 Up 取更早的一条。
func TestComposerRecallPreviousMessage(t *testing.T) {
	user := func(text string) viewItem {
		return viewItem{Ordinal: storage.Ordinal(len(text)), Item: &defs.Item{ID: defs.ItemID(text), Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: text}}}}}}
	}
	for _, tt := range []struct {
		name  string
		typed string
		ups   int
		want  string
	}{
		{"one up", "", 1, "second"},
		{"two ups", "", 2, "first"},
		{"stops at oldest", "", 3, "first"},
		{"typed text is kept", "draft", 1, "draft"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.workspace.record.ID = "conversation"
			d.getSelectedSessionTab().sessionID = "root"
			d.workspace.record = defs.Conversation{ID: "conversation", RootSessionID: "root"}
			d.getSelectedSessionTab().readingReady = true
			d.getSelectedSessionTab().items = []viewItem{user("first"), user("second")}
			tester := ui.NewTester(d.view, 1280, 820)
			if err := tester.Click("消息输入"); err != nil {
				t.Fatal(err)
			}
			tester.Type(tt.typed)
			for range tt.ups {
				tester.Key(0, ui.KeyUp)
			}
			if got := draftText(d.getSelectedSessionTab().composer.draft.Content); got != tt.want {
				t.Fatalf("draft=%q want %q", got, tt.want)
			}
		})
	}
}

// TestComposerToolbarOrder 检查输入区工具栏左侧是添加附件，右侧依次为上下文圆环、模型、推理强度、工作位置和发送；
// 模型没有推理档位时不显示推理强度，输入区窄于 480 时推理强度和工作位置收进「更多」。
func TestComposerToolbarOrder(t *testing.T) {
	// 1. 用真实对话绘制输入区，按可访问名称比较控件的水平位置。
	reasoningModels := runtime.ModelList{Models: []*defs.ModelDefinition{{Ref: defs.ModelRef{ProviderID: "p", ModelID: "m"}, ReasoningEfforts: []string{"low", "high"}}}}
	plainModels := runtime.ModelList{Models: []*defs.ModelDefinition{{Ref: defs.ModelRef{ProviderID: "p", ModelID: "m"}}}}
	for _, tt := range []struct {
		name    string
		models  runtime.ModelList
		width   int
		want    []string
		missing []string
	}{
		{"reasoning", reasoningModels, 1600, []string{"添加附件", "上下文用量", "模型", "推理强度", "工作位置", "发送"}, []string{"更多"}},
		{"no reasoning levels", plainModels, 1600, []string{"添加附件", "上下文用量", "模型", "工作位置", "发送"}, []string{"推理强度", "更多"}},
		{"narrow folds into more", reasoningModels, 440, []string{"添加附件", "上下文用量", "模型", "更多", "发送"}, []string{"推理强度"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.workspace.record.ID = "conversation"
			d.getSelectedSessionTab().sessionID = "root"
			d.workspace.record = defs.Conversation{ID: "conversation", RootSessionID: "root"}
			d.getSelectedSessionTab().readingReady = true
			d.getSelectedSessionTab().composer.models = tt.models
			d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "root", ConversationID: "conversation", AgentName: "default", Model: defs.ModelSelection{Ref: defs.ModelRef{ProviderID: "p", ModelID: "m"}}}}}
			d.workspace.sessionInfos[0].Context = runtime.ContextUsage{Source: runtime.ContextUsageSourceActual, Tokens: 4096, Window: 16384}
			tester := ui.NewTester(d.view, tt.width, 820)
			tester.SetLocale("zh-Hans")
			texts := tester.Texts()
			next := slices.Index(texts, "消息输入")
			if next < 0 {
				t.Fatalf("missing composer: %q", texts)
			}
			for _, name := range tt.want {
				found := slices.Index(texts[next:], name)
				if found < 0 {
					t.Fatalf("%q is missing or out of order after index %d in %q", name, next, texts)
				}
				next += found + 1
			}
			model, _ := tester.Find("模型")
			for _, label := range []string{"添加附件", "发送"} {
				button, ok := tester.Find(label)
				if !ok || button.H != model.H || button.W != button.H {
					t.Fatalf("%s=%+v, 模型选择器=%+v", label, button, model)
				}
			}
			for _, name := range tt.missing {
				if slices.Contains(texts, name) {
					t.Fatalf("%q must not be shown in %q", name, texts)
				}
			}
		})
	}
}

// TestReasoningPicker 检查推理强度下拉：触发器显示「推理：自动」，打开后选项只写档位（自动、低、高）。
func TestReasoningPicker(t *testing.T) {
	d := testDesktop()
	d.workspace.record.ID = "conversation"
	d.getSelectedSessionTab().sessionID = "root"
	d.workspace.record = defs.Conversation{ID: "conversation", RootSessionID: "root"}
	d.getSelectedSessionTab().readingReady = true
	d.getSelectedSessionTab().composer.models = runtime.ModelList{Models: []*defs.ModelDefinition{{Ref: defs.ModelRef{ProviderID: "p", ModelID: "m"}, ReasoningEfforts: []string{"low", "high"}}}}
	d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "root", ConversationID: "conversation", AgentName: "default", Model: defs.ModelSelection{Ref: defs.ModelRef{ProviderID: "p", ModelID: "m"}}}}}
	tester := ui.NewTester(d.view, 1600, 820)
	tester.SetLocale("zh-Hans")
	if !tester.HasText("推理：自动") {
		t.Fatalf("trigger label missing: %q", tester.Texts())
	}
	if err := tester.Click("推理：自动"); err != nil {
		t.Fatal(err)
	}
	for _, option := range []string{"自动", "低", "高"} {
		if !slices.Contains(tester.Texts(), option) {
			t.Fatalf("option %q missing in %q", option, tester.Texts())
		}
	}
	if slices.Contains(tester.Texts(), "推理：低") {
		t.Fatal("options repeat the 推理： prefix")
	}
}

// composerCompactClient 记录真实输入区触发的压缩 RPC。
type composerCompactClient struct {
	runtimeclient.Client
	calls     []defs.ConversationID
	submitted string
}

func (c *composerCompactClient) CompactContext(_ context.Context, id defs.ConversationID) (defs.TurnID, error) {
	c.calls = append(c.calls, id)
	return "compact", nil
}

func (c *composerCompactClient) SubmitInput(_ context.Context, request *runtimeclient.SubmitInputRequest) (defs.ItemID, error) {
	c.submitted = draftText(request.Content)
	return "submitted", nil
}

func TestComposerExternalCompact(t *testing.T) {
	for _, tc := range []struct {
		name     string
		commands []defs.ExternalCommand
	}{
		{name: "announced", commands: []defs.ExternalCommand{{Name: "compact", Description: "Agent command"}}},
		{name: "not announced"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := sessionFooterFixture("root")
			d.workspace.sessionInfos[0].Session.External = &defs.ExternalSession{AgentType: defs.AgentTypeACP}
			d.getSelectedSessionTab().externalCommands = tc.commands
			client := &composerCompactClient{}
			d.client = client
			d.window = &mygo.Window{}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.composerView(d.getSelectedSessionTab(), c) })
			}, 900, 360)
			if err := tester.Click(d.t("message")); err != nil {
				t.Fatal(err)
			}
			tester.Type("/compact")
			if tester.HasText(d.t("compact.description")) || tester.HasText("Agent command") != (len(tc.commands) != 0) {
				t.Errorf("unexpected completion: %v", tester.Texts())
			}
			if err := tester.Click(d.t("send")); err != nil {
				t.Fatal(err)
			}
			d.tasks.Wait()
			if client.submitted != "/compact" || len(client.calls) != 0 {
				t.Fatalf("input = %q, compact calls = %v", client.submitted, client.calls)
			}
			if err := tester.Click(d.t("context.usage")); err != nil {
				t.Fatal(err)
			}
			if tester.HasText(d.t("compact.context")) {
				t.Fatal("ACP context menu shows native compact")
			}
		})
	}
}

// TestComposerCompact 验证圆环浮层与斜杠命令使用同一压缩入口；运行和子会话不可压缩。
func TestComposerCompact(t *testing.T) {
	for _, tc := range []struct {
		name, entry             string
		running, child, unknown bool
		calls                   int
	}{{"root popover", "menu", false, false, false, 1}, {"unknown usage", "menu", false, false, true, 1}, {"running menu", "menu", true, false, false, 0}, {"exact command", "slash", false, false, false, 1}, {"completed command", "complete", false, false, false, 1}, {"running command", "slash", true, false, false, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			kind := "root"
			if tc.child {
				kind = "idle"
			}
			d := sessionFooterFixture(kind)
			cl := &composerCompactClient{}
			d.client = cl
			d.window = &mygo.Window{}
			if tc.running {
				d.workspace.sessionInfos[0].ActiveTurnID = "running"
			}
			if tc.unknown {
				d.workspace.sessionInfos[0].Context = runtime.ContextUsage{}
			}
			d.skillCatalogs[skillCatalogKey{ConversationID: d.workspace.record.ID}] = &skillCatalog{}
			tt := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.composerView(d.getSelectedSessionTab(), c) })
			}, 900, 360)
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			if tt.HasText(d.t("compact.context")) {
				t.Fatal("standalone compact button")
			}
			ring, ok := tt.Find(d.t("context.usage"))
			model, _ := tt.Find(d.t("model"))
			if !ok || ring.H != 28 || ring.H != model.H || ring.Y != model.Y {
				t.Fatalf("ring=%+v model=%+v", ring, model)
			}
			switch tc.entry {
			case "menu":
				click(d.t("context.usage"))
				detail := "≈4.1K / 16.4K  (25%)"
				if tc.unknown {
					detail = d.t("context.source.unknown")
				}
				if !tt.HasText(detail) || tt.HasText(d.t("compact.context")) == tc.child {
					t.Fatal(tt.Texts())
				}
				if !tc.child {
					if tc.running {
						if !tt.HasText(d.t("compact.while.running")) {
							t.Fatal(tt.Texts())
						}
						r, _ := tt.Find(d.t("compact.context"))
						tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
					} else {
						click(d.t("compact.context"))
					}
				}
			default:
				click(d.t("message"))
				if tc.entry == "complete" {
					tt.Type("/com")
					click("/compact")
				} else {
					tt.Type("/compact")
					if !tt.HasText(d.t("compact.description")) {
						t.Fatal("exact match disappeared before selection")
					}
					tt.Key(0, ui.KeyEnter)
				}
				d.tasks.Wait()
				draft := d.getSelectedSessionTab().composer.draft
				if got := draftText(draft.Content); got != "/compact " || len(cl.calls) != 0 {
					t.Fatalf("selection: draft=%q calls=%v", got, cl.calls)
				}
				tt.Key(0, ui.KeyEnter)
				if !tc.running && draftText(draft.Content) != "" {
					t.Fatal("submitted command left in draft")
				}

				if tc.running && !tt.HasText(d.t("compact.while.running")) {
					t.Fatal(tt.Texts())
				}
			}
			d.tasks.Wait()
			if len(cl.calls) != tc.calls || tc.calls == 1 && cl.calls[0] != d.workspace.record.ID {
				t.Fatal(cl.calls)
			}
			if tc.calls != 0 {
				d.handleCompactResponse(d.getSelectedSessionTab(), nil)
			}
			if len(d.pendingToasts) != 0 {
				t.Fatalf("unexpected compact notification: %+v", d.pendingToasts)
			}

		})
	}
}
