package desktop

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math/rand/v2"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type unavailableReadingClient struct{ runtimeclient.Client }

// TestComposerRefreshesAfterSkillToggle 检查补全与设置目录分开查询，写入及配置生效后重读已打开的补全。
func TestComposerRefreshesAfterSkillToggle(t *testing.T) {
	for _, tt := range []struct {
		name    string
		pending bool
	}{
		{"immediate", false},
		{"after conversation is reconfigured", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := newWorkLocationTestDesktop()
			conversation := d.workspace.record
			win := &testUpdateWindow{updates: make(chan func(), 16)}
			d.window = win
			oldReadStarted := make(chan struct{})
			finishOldRead := make(chan struct{})
			var completionReads atomic.Int32
			var applied atomic.Bool
			d.client = &skillSettingsTestClient{
				listSkills: func(request runtimeclient.GetSkillsRequest) []skill.SkillInfo {
					if request.ConversationID != conversation.ID {
						t.Errorf("wrong skill/list conversation: %+v", request)
					}
					if request.IncludeDisabled {
						return []skill.SkillInfo{{Name: "review", Disabled: applied.Load()}, {Name: "unavailable", Disabled: true}}
					}
					if completionReads.Add(1) == 1 {
						close(oldReadStarted)
						<-finishOldRead
						return []skill.SkillInfo{{Name: "expired"}}
					}
					if !applied.Load() {
						return []skill.SkillInfo{{Name: "review"}}
					}
					return []skill.SkillInfo{{Name: "other"}}
				},
				saveSkill: func(runtimeprotocol.SetSkillDisabledParams) (runtime.SetDefinitionsResult, error) {
					if tt.pending {
						return runtime.SetDefinitionsResult{PendingConversationIDs: []defs.ConversationID{conversation.ID}}, nil
					}
					applied.Store(true)
					return runtime.SetDefinitionsResult{}, nil
				},
			}
			tab := d.getSelectedSessionTab()
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() {
					d.conversationSkillsTab(c)
					ui.Box(c).Grow(1)
					d.composerView(tab, c)
				})
			}, 1280, 820)
			d.tasks.Wait()
			win.dispatch()
			tester.Frame()
			if err := tester.Click("启用 review"); err != nil {
				t.Fatal(err)
			}
			d.tasks.Wait()
			if err := tester.Click("消息输入"); err != nil {
				t.Fatal(err)
			}
			tester.Type("/")
			defer func() {
				close(finishOldRead)
				d.tasks.Wait()
				win.dispatch()
				if !t.Failed() {
					tester.Frame()
					if tester.HasText("/expired") || !tester.HasText("/other") {
						t.Errorf("late response replaced the current completion catalog: %q", tester.Texts())
					}
				}
			}()
			select {
			case <-oldReadStarted:
			case <-time.After(time.Second):
				t.Fatalf("completion did not separately read the enabled catalog: %q", tester.Texts())
			}
			if tester.HasText("/unavailable") {
				t.Fatalf("completion rendered a disabled skill from the management list: %q", tester.Texts())
			}
			select {
			case writeResult := <-win.updates:
				writeResult()
			default:
				t.Fatal("toggle did not queue a window update")
			}
			expectCompletion := func(want string) {
				t.Helper()
				deadline := time.After(time.Second)
				for !tester.HasText(want) {
					select {
					case update := <-win.updates:
						update()
						tester.Frame()
					case <-deadline:
						t.Fatalf("completion did not refresh to %s: %q", want, tester.Texts())
					}
				}
			}
			tester.Frame()
			if tt.pending {
				expectCompletion("/review")
				d.handleClientEvent(d.serverConnection, &runtimeclient.RunningConversationsChanged{IsKnown: true})
				tester.Frame()
				if !tester.HasText("/review") {
					t.Fatal("idle notification arrived before the skill configuration was applied")
				}
				applied.Store(true)
				d.handleConversationEvent(d.serverConnection, &runtimeclient.ConversationSynced{ConversationID: conversation.ID, Conversation: conversation})
				tester.Frame()
			}
			expectCompletion("/other")
			if tester.HasText("/review") || tester.HasText("/unavailable") {
				t.Fatalf("completion still shows a disabled skill: %q", tester.Texts())
			}
		})
	}
}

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
				part.Image = &defs.ImageContent{DataURL: "data:image/png;base64,fixture", Alt: pictureName}
				d.images[imageResourceKey{url: part.Image.DataURL}] = &imageResource{Source: ui.NewBitmap(bitmap)}
			case defs.ContentFile:
				part.File = &defs.FileRef{Name: fileName}
			case defs.ContentReference:
				part.Reference = &defs.ReferenceContent{Excerpt: "引用标题"}
			}
			draft := &conversationDraft{InputID: "unconfirmed", Content: []*defs.Content{part}}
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
			if len(draft.Content) != 0 || draft.InputID != "" || d.imagePreviewOpen {
				t.Fatal("删除操作应移除草稿条目和旧编号，不打开原图")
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
		name, style string
		width       int
		reduced     bool
	}{
		{"宽窗口", "workbench", 1280, false},
		{"窄窗口", "workbench", 900, false},
		{"内容列收缩且减少动画", "workbench", 720, true},
		{"浮卡", "floating", 900, false},
		{"浮卡且减少动画", "floating", 720, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.workspace.record.ID = "conversation"
			d.getSelectedSessionTab().sessionID = "root"
			d.getSelectedSessionTab().pendingInputs.Inputs = []session.PendingInput{{ItemID: "1", Preview: "排队一"}, {ItemID: "2", Preview: "排队二"}, {ItemID: "3", Preview: "排队三"}}
			theme, _ := kit.BuildTheme(tt.style, "one", false)
			tester := ui.NewTester(func(c *ui.Context) { kit.ApplyTheme(c, theme); d.composerView(d.getSelectedSessionTab(), c) }, tt.width, 420)
			tester.SetPreferences(ui.Preferences{ReduceMotion: tt.reduced})
			before, _ := tester.Find("消息输入")
			header, _ := tester.Find("排队 3")
			if tt.style == "workbench" {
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
			}
			d.getSelectedSessionTab().pendingInputs.Inputs = append(d.getSelectedSessionTab().pendingInputs.Inputs, session.PendingInput{ItemID: "4", Preview: "排队四"})
			tester.Frame()
			input, _ := tester.Find("消息输入")
			queueTitle, _ := tester.Find("排队 4")
			first, firstShown := tester.Find("排队一")
			visible := func(label string) bool {
				r, ok := tester.Find(label)
				return ok && r.W > 0 && r.H > 0
			}
			if !firstShown || visible("排队四") || before != input {
				t.Fatalf("第 4 条应在滚动区外，且输入框不移动：%+v → %+v；%q", before, input, tester.Texts())
			}
			tester.Scroll(first.X+4, first.Y+first.H/2, 0, theme.Metrics.ControlHeight)
			if after, _ := tester.Find("消息输入"); after != input || visible("排队一") || !visible("排队四") {
				t.Fatalf("滚动应只移动队列条目：%+v → %+v；%q", input, after, tester.Texts())
			}
			if after, _ := tester.Find("排队 4"); after != queueTitle {
				t.Fatalf("队列标题随条目滚动：%v → %v", queueTitle, after)
			}
			closedInputY := input.Y - 3*theme.Metrics.ControlHeight
			for _, transition := range []struct {
				name       string
				fromY, toY float32
				step       time.Duration
			}{{"收起", input.Y, closedInputY, 40 * time.Millisecond}, {"展开", closedInputY, input.Y, 60 * time.Millisecond}} {
				if err := tester.Click("排队 4"); err != nil {
					t.Fatal(err)
				}
				if !tt.reduced {
					tester.Advance(transition.step)
				}
				part, _ := tester.Find("消息输入")
				if tt.reduced && part.Y != transition.toY || !tt.reduced && (part.Y <= min(transition.fromY, transition.toY) || part.Y >= max(transition.fromY, transition.toY)) {
					t.Fatalf("%s时输入框位置=%g；起点=%g，终点=%g，减少动画=%t", transition.name, part.Y, transition.fromY, transition.toY, tt.reduced)
				}
				tester.Advance(time.Second)
				if after, _ := tester.Find("消息输入"); after.Y != transition.toY {
					t.Fatalf("%s后输入框位置=%g，期望 %g", transition.name, after.Y, transition.toY)
				}
			}
			if err := tester.Click("排队 4"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(time.Second)
			if visible("排队四") {
				t.Fatalf("点击标题后应折叠：%q", tester.Texts())
			}
			d.getSelectedSessionTab().workspace.record.ID = "another"
			tester.Frame()
			if !tester.HasText("排队一") {
				t.Fatalf("切换会话后队列应默认展开：%q", tester.Texts())
			}
		})
	}
}

// TestComposerSurface 检查悬浮和停靠输入区的外框、主按钮和队列接缝。
func TestComposerSurface(t *testing.T) {
	const height = 400
	rgba := func(c ui.Color) color.RGBA { return color.RGBA{R: c.R, G: c.G, B: c.B, A: c.A} }
	for _, tt := range []struct {
		style, palette string
		width, inset   int
		dark           bool
	}{
		{"floating", "one", 1040, 120, false},
		{"floating", "neutral", 720, 16, false},
		{"floating", "catppuccin", 960, 80, true},
		{"workbench", "one", 1040, 0, false},
		{"sharp", "one", 900, 0, false},
	} {
		t.Run(tt.style+"/"+tt.palette, func(t *testing.T) {
			// 1. 将输入区放在阅读区下方，检查宽度、底部留白及绘制颜色。
			d := testDesktop()
			d.connectionState = runtimeclient.ConnectionConnected
			tab := d.getSelectedSessionTab()
			tab.composer.draft = &conversationDraft{Content: replaceDraftText(nil, "下一条消息")}
			theme, _ := kit.BuildTheme(tt.style, tt.palette, tt.dark)
			tester := ui.NewTester(func(c *ui.Context) {
				kit.ApplyTheme(c, theme)
				ui.Column(c).Fill().Background(theme.Colors.Panel).Children(func() {
					ui.Spacer(c)
					d.composerView(tab, c)
				})
			}, tt.width, height)
			find := func(label string) ui.Rect {
				t.Helper()
				bounds, ok := tester.Find(label)
				if !ok {
					t.Fatalf("未找到 %q：%q", label, tester.Texts())
				}
				return bounds
			}
			input, send := find("消息输入"), find("发送")
			floating := tt.style == "floating"
			left, middle, right := tt.inset, tt.width/2, tt.width-tt.inset-1
			top := int(input.Y) - 9
			bottom := height - 1
			if floating {
				bottom -= 16
				if input.X != float32(left+9) || input.X+input.W != float32(right-8) {
					t.Fatalf("悬浮输入区没有居中或没有用足可用宽度：输入框=%+v，外框=%d–%d", input, left, right)
				}
			}
			border, background := rgba(theme.Colors.Border), rgba(theme.Colors.Editor)
			if floating {
				background = rgba(theme.Colors.Elevated)
				border = rgba(theme.Colors.Border.Over(theme.Colors.Elevated))
			}
			frame := tester.Image()
			if frame.RGBAAt(middle, top) != border || frame.RGBAAt(middle, top+1) != background {
				t.Fatalf("输入区顶边或底色不正确：顶边=%v（期望 %v），内侧=%v（期望 %v）", frame.RGBAAt(middle, top), border, frame.RGBAAt(middle, top+1), background)
			}
			if floating {
				if frame.RGBAAt(left, top+10) == border || frame.RGBAAt(right, top+10) == border || frame.RGBAAt(left, top+14) != border || frame.RGBAAt(right, top+14) != border || frame.RGBAAt(middle, bottom) != border {
					t.Error("悬浮外框应有左右边、圆角以及距底部 16 点的底边")
				}
				if frame.RGBAAt(left-3, top+20) == frame.RGBAAt(0, top+20) {
					t.Error("悬浮外框旁没有阴影")
				}
			} else if frame.RGBAAt(left, top) != border || frame.RGBAAt(right, top) != border || frame.RGBAAt(middle, bottom) != background {
				t.Error("停靠输入区应继续以横贯整行的顶边贴住窗口底部")
			}

			// 2. 运行中的空草稿显示停止；队列接在输入卡上方，折叠不移动输入框。
			tab.workspace.sessionInfos = []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "root"}, ActiveTurnID: "turn"}}
			tab.sessionID = "root"
			tab.composer.draft.Content = nil
			tab.pendingInputs.Inputs = []session.PendingInput{{ItemID: "1", Preview: "排队预览"}}
			tester.Frame()
			stop, queuedInput := find("停止"), find("消息输入")
			find("排队预览")
			if input != queuedInput || send != stop {
				t.Errorf("队列和停止按钮不应移动底部控件：输入 %v → %v，按钮 %v → %v", input, queuedInput, send, stop)
			}
			queuedFrame := tester.Image()
			if floating {
				for _, action := range []struct {
					name   string
					bounds ui.Rect
					frame  *image.RGBA
				}{{"发送", send, frame}, {"停止", stop, queuedFrame}} {
					x, y := int(action.bounds.X), int(action.bounds.Y)
					if action.bounds.W != action.bounds.H || action.frame.RGBAAt(x+2, y+2) != background || action.frame.RGBAAt(x+int(action.bounds.W)/2, y+2) != rgba(theme.Colors.Accent) {
						t.Errorf("%s按钮没有绘制成圆形强调色", action.name)
					}
				}
				queueTop := int(find("排队 1").Y) - 4
				queueLeft, queueRight := left+12, right-12
				if queuedFrame.RGBAAt(middle, queueTop) != border || queuedFrame.RGBAAt(middle, queueTop+1) != background {
					t.Error("队列抽屉的顶边应是 1 点细线")
				}
				for _, edge := range []struct{ x, inward int }{{queueLeft, 1}, {queueRight, -1}} {
					if queuedFrame.RGBAAt(edge.x, queueTop+6) == border || queuedFrame.RGBAAt(edge.x, queueTop+10) != border ||
						queuedFrame.RGBAAt(edge.x+edge.inward, queueTop+10) != background || queuedFrame.RGBAAt(edge.x-edge.inward, queueTop+10) != rgba(theme.Colors.Panel) ||
						queuedFrame.RGBAAt(edge.x, top-1) == queuedFrame.RGBAAt(edge.x+edge.inward, top-1) {
						t.Errorf("队列边缘 x=%d 应向内缩 12 点、仅上角圆弧，并延伸至输入卡顶边", edge.x)
					}
				}
				// 3. 卡片投影盖到抽屉下缘，接缝仅在卡片顶边出现一条实线。
				if queuedFrame.RGBAAt(middle, top-1) == border || queuedFrame.RGBAAt(middle, top) != border || queuedFrame.RGBAAt(middle, top+1) != background || queuedFrame.RGBAAt(left, top) == border || queuedFrame.RGBAAt(right, top) == border {
					t.Error("队列底边不应和输入卡保留的圆角顶边形成双线")
				}
			}
			if err := tester.Click("排队 1"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(time.Second)
			if tester.HasText("排队预览") || find("消息输入") != input {
				t.Fatal("折叠队列后，条目应隐藏但输入框不应移动")
			}
			tab.pendingInputs.Inputs = nil
			tester.Frame()
			if tester.HasText("排队 1") || tester.Image().RGBAAt(middle, top-1) != frame.RGBAAt(middle, top-1) {
				t.Fatal("空队列不应占高度或留下接缝")
			}
		})
	}
}

// TestComposerPopupAnchors 检查工作位置和斜杠补全浮层对齐输入区且不占布局。
func TestComposerPopupAnchors(t *testing.T) {
	const width = 1040
	for _, tt := range []struct {
		style, palette  string
		workLocationEnd float32
		completionX     float32
		completionW     float32
	}{
		{"floating", "one", 915, 125, 790},
		{"floating", "neutral", 915, 125, 790},
		{"floating", "catppuccin", 915, 125, 790},
		{"workbench", "one", 1023, 121, 798},
	} {
		t.Run(tt.palette, func(t *testing.T) {
			d := testDesktop()
			theme, _ := kit.BuildTheme(tt.style, tt.palette, false)
			tester := ui.NewTester(func(c *ui.Context) {
				kit.ApplyTheme(c, theme)
				ui.Column(c).Fill().Children(func() {
					ui.Spacer(c)
					d.composerView(d.getSelectedSessionTab(), c)
				})
			}, width, 420)
			input, _ := tester.Find(d.t("message"))
			if err := tester.Click(d.t("workspace")); err != nil {
				t.Fatal(err)
			}
			field, ok := tester.Find(d.t("executor"))
			if !ok || field.Y+field.H >= input.Y || field.X+field.W != tt.workLocationEnd {
				t.Fatalf("工作位置应在输入区上方并靠齐右边：输入框=%+v，Executor=%+v，期望右边=%v", input, field, tt.workLocationEnd)
			}
			if err := tester.Click(d.t("workspace")); err != nil {
				t.Fatal(err)
			}
			if err := tester.Click(d.t("message")); err != nil {
				t.Fatal(err)
			}
			d.skillCatalogs[getSkillCatalogKey("", d.newAgent, d.newExecutor, d.newDirectory)] = &skillCatalog{Skills: []skill.SkillInfo{{Name: "review"}}}
			tester.Type("/")
			completion, ok := tester.Find("/review")
			if !ok || completion.Y+completion.H >= input.Y || completion.X != tt.completionX || completion.W != tt.completionW {
				t.Fatalf("补全应在输入区上方并跟随输入区的宽度：输入框=%+v，补全=%+v，期望 x=%v、w=%v", input, completion, tt.completionX, tt.completionW)
			}
			if after, _ := tester.Find(d.t("message")); after != input {
				t.Errorf("浮层打开后输入框移动：%v → %v", input, after)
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

// draftSubmissionClient 记录创建和提交，第一次提交模拟已发出但回包丢失。
type draftSubmissionClient struct {
	sidebarInvalidationClient
	creates, uploads int
	inputs           []runtimeclient.SubmitInputRequest
}

func (c *draftSubmissionClient) CreateConversation(context.Context, *runtimeclient.CreateConversationRequest) (defs.Conversation, error) {
	c.creates++
	return defs.Conversation{ID: "conversation", RootSessionID: "root"}, nil
}

func (c *draftSubmissionClient) UploadAttachmentChunk(_ context.Context, params *runtimeprotocol.UploadAttachmentChunkParams) (runtimeprotocol.UploadAttachmentChunkResult, error) {
	c.uploads++
	return runtimeprotocol.UploadAttachmentChunkResult{Attachment: &defs.FileRef{Name: params.FileName, Path: "/uploaded"}}, nil
}

func (c *draftSubmissionClient) SubmitInput(_ context.Context, request *runtimeclient.SubmitInputRequest) (defs.ItemID, error) {
	c.inputs = append(c.inputs, *request)
	if len(c.inputs) == 1 {
		return "", runtimeclient.ErrConnectionLost
	}
	return "accepted", nil
}

// TestComposerDraftRetry 验证丢回包后手动重发、发送期间编辑和成功后再次提交。
func TestComposerDraftRetry(t *testing.T) {
	for _, tc := range []struct {
		name                                        string
		first, editBeforeFailure, editBeforeSuccess bool
	}{
		{name: "first input with staged file", first: true},
		{name: "existing conversation"},
		{name: "edit while creating", first: true, editBeforeFailure: true},
		{name: "edit before error", editBeforeFailure: true},
		{name: "append before success", editBeforeSuccess: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 发送原稿，在 UI 收到失败回执前编辑或离开新建页。
			d := testDesktop()
			window := &testUpdateWindow{updates: make(chan func(), 16)}
			client := &draftSubmissionClient{}
			d.client, d.window = client, window
			draft := &conversationDraft{Content: replaceDraftText(nil, "hello")}
			if tc.first {
				file := &defs.Content{Kind: defs.ContentFile, File: &defs.FileRef{Name: "note.txt"}}
				draft.Content = append(draft.Content, file)
				draft.Files = map[*defs.Content]*draftFile{file: {uploadID: "upload", data: []byte("note")}}
			} else {
				openIdleConversation(d, "")
			}
			tab := d.getSelectedSessionTab()
			tab.composer.draft = draft
			key := draftKey{d.serverID, d.workspace.record.ID}
			d.submitDraft(tab, key, session.SessionInputModeSteer)
			if tc.editBeforeFailure {
				draft.setText("revised")
			}
			if tc.first {
				d.displayConversation(newDesktopConversation(readingTarget{server: d.serverConnection, ConversationID: "other", Request: 1}, defs.Conversation{}), d.serverConnection)
			}
			d.tasks.Wait()
			window.dispatch()
			if tc.first {
				key.ConversationID = "conversation"
				d.displayConversation(newDesktopConversation(readingTarget{server: d.serverConnection, ConversationID: key.ConversationID, SessionID: "root"}, defs.Conversation{RootSessionID: "root"}), d.serverConnection)
				tab = d.getSelectedSessionTab()
				tab.readingReady = true
			}
			if tab.composer.draft != draft || draft.Pending || draft.Error != d.t("result.not.confirmed.check.the.latest.conversation.before.sending.again") || len(client.inputs) != 1 {
				t.Fatalf("unconfirmed draft: %+v, requests: %+v", tab.composer.draft, client.inputs)
			}
			first := client.inputs[0]
			if first.ConversationID != "conversation" || first.InputID == "" || draftText(first.Content) != "hello" {
				t.Fatalf("first input: %+v", first)
			}
			// 2. 未编辑的草稿沿用编号；成功回执只清除本次提交的内容。
			wantText := "hello"
			if tc.editBeforeFailure {
				wantText = "revised"
			}
			if draftText(draft.Content) != wantText || tc.editBeforeFailure && draft.InputID != "" {
				t.Fatalf("draft after failure: %q, input_id=%q", draftText(draft.Content), draft.InputID)
			}
			tester := ui.NewTester(func(c *ui.Context) {
				text := draftText(draft.Content)
				d.composerInput(tab, c, key, draft, &text)
			}, 400, 100)
			if err := tester.Click("消息输入"); err != nil {
				t.Fatal(err)
			}
			tester.Key(ui.Cmd, ui.KeyEnter)
			remaining := ""
			if tc.editBeforeSuccess {
				tester.Key(0, ui.KeyEnd)
				tester.Type(" next")
				remaining = "next"
			}
			d.tasks.Wait()
			window.dispatch()
			d.tasks.Wait()
			if len(client.inputs) != 2 || draft.Pending || draft.InputID != "" || draftText(draft.Content) != remaining || draft.Error != "" {
				t.Fatalf("after retry: %+v, requests: %+v", draft, client.inputs)
			}
			retry := client.inputs[1]
			if retry.ConversationID != first.ConversationID || retry.InputID == "" || (retry.InputID == first.InputID) == tc.editBeforeFailure || draftText(retry.Content) != wantText {
				t.Fatalf("first input: %+v, retry: %+v", first, retry)
			}
			if tc.first && (client.creates != 1 || client.uploads != 1 || len(retry.Content) != 2 || retry.Content[1].File.Path != "/uploaded") {
				t.Fatalf("creates=%d uploads=%d retry=%+v", client.creates, client.uploads, retry)
			}
			// 3. 成功后再发送相同文字也是新的输入。
			draft.setText(wantText)
			d.submitDraft(tab, key, session.SessionInputModeNormal)
			d.tasks.Wait()
			window.dispatch()
			d.tasks.Wait()
			if len(client.inputs) != 3 || client.inputs[2].InputID == "" || client.inputs[2].InputID == retry.InputID {
				t.Fatalf("new submission: %+v", client.inputs)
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

// TestPrepareImageAttachments 核对送入草稿的实际图片字节与透明度。
func TestPrepareImageAttachments(t *testing.T) {
	for _, tc := range []struct {
		name, mime             string
		width, height          int
		transparent, unchanged bool
	}{
		{"small stays unchanged", "image/png", 160, 120, false, true},
		{"large opaque becomes JPEG", "image/jpeg", 2500, 1200, false, false},
		{"large PNG keeps alpha", "image/png", 1200, 2500, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			img := image.NewNRGBA(image.Rect(0, 0, tc.width, tc.height))
			random := rand.NewChaCha8([32]byte{1})
			_, _ = random.Read(img.Pix)
			for i := 3; i < len(img.Pix); i += 4 {
				img.Pix[i] = 255
				if tc.transparent && i < len(img.Pix)/2 {
					img.Pix[i] = 96
				}
			}
			var original bytes.Buffer
			if err := png.Encode(&original, img); err != nil {
				t.Fatal(err)
			}
			got, err := prepareImageAttachments(t.Context(), [][]byte{original.Bytes()}, []string{"image.png"})
			if err != nil || len(got) != 1 {
				t.Fatalf("prepare image: count=%d, err=%v", len(got), err)
			}
			header, encoded, _ := strings.Cut(got[0].Content.Image.DataURL, ",")
			payload, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil || header != "data:"+tc.mime+";base64" || len(payload) > 1<<20 || got[0].Bytes != len(payload) {
				t.Fatalf("prepared image: header=%q, bytes=%d, err=%v", header, len(payload), err)
			}
			if tc.unchanged && !bytes.Equal(payload, original.Bytes()) {
				t.Fatal("small image was re-encoded")
			}
			decoded, _, err := image.Decode(bytes.NewReader(payload))
			if err != nil || max(decoded.Bounds().Dx(), decoded.Bounds().Dy()) > 2048 {
				t.Fatalf("image dimensions: %v", err)
			}
			if _, _, _, alpha := decoded.At(0, 0).RGBA(); (alpha < 0xffff) != tc.transparent {
				t.Fatalf("image alpha = %d", alpha)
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
			draft := &conversationDraft{Pending: true, InputID: "sending"}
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
			if !draft.Pending || draft.InputID != "" || !isContentPresent(draft.Content) {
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
