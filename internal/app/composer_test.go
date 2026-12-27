package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type unavailableReadingClient struct{ runtimeclient.Client }

// TestComposerRefreshesAfterSkillToggle 检查补全与设置目录分开查询，写入及配置生效后重读已打开的补全。
func TestComposerRefreshesAfterSkillToggle(t *testing.T) {
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					ui.Dynamic(func() {
						d.workspace.getRootSessionTab().optionsChanged.Get()
						d.settingsChanged.Get()
						d.conversationSkillsTab()
					})
					ui.Box().Style(s.Grow(1))
					d.composerView(tab, nil)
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
	ui.TakeTurn(t)
	const pictureName = "thumbnail.png"
	const fileName = "a-long-file-name-that-must-not-run-under-the-remove-button.txt"
	for _, tt := range []struct {
		name, theme, label, cardLabel string
		kind                          defs.ContentKind
		imageColor                    color.Color
		keyboard, touch               bool
	}{
		{"浅色主题黑图片", "light", "Remove attachment", pictureName, defs.ContentImage, color.Black, false, false},
		{"深色主题白图片", "dark", "Remove attachment", pictureName, defs.ContentImage, color.White, true, false},
		{"触控图片", "light", "Remove attachment", pictureName, defs.ContentImage, color.Black, false, true},
		{"长文件名", "light", "Remove attachment", "文件卡片", defs.ContentFile, nil, true, false},
		{"引用", "light", "删除引用", "引用标题", defs.ContentReference, nil, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tt.touch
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				if tt.kind == defs.ContentFile {
					d.attachmentCard(d.getSelectedSessionTab(), part, draft, nil).Label(tt.cardLabel)
					return
				}
				d.attachmentsView(d.getSelectedSessionTab(), draft)
			}, 320, 120)
			card, foundCard := tester.Find(tt.cardLabel)
			remove, foundRemove := tester.Find(tt.label)
			height := float32(40)
			if tt.touch {
				height = 56
			}
			if !foundCard || !foundRemove || card.H != height || remove.Empty() || remove.Y < card.Y || remove.Y+remove.H > card.Y+card.H {
				t.Fatalf("卡片或删除按钮尺寸不正确：%+v / %+v；%q", card, remove, tester.Texts())
			}
			switch tt.kind {
			case defs.ContentImage:
				if card.W != height || remove.Center().X < card.Center().X || remove.X+remove.W > card.X+card.W {
					t.Fatal(card, remove)
				}
				tester.MoveTo(card.Center())
			case defs.ContentFile:
				fileNameBounds, foundName := tester.Find(fileName)
				if !foundName || fileNameBounds.W <= 0 || remove.X < fileNameBounds.X+fileNameBounds.W || remove.X+remove.W > card.X+card.W {
					t.Fatalf("删除按钮应位于附件内且不遮住文件名：%+v / %+v / %+v", card, fileNameBounds, remove)
				}
			case defs.ContentReference:
				if remove.X < card.X+card.W {
					t.Fatalf("删除按钮应与引用预览分列：%+v / %+v", card, remove)
				}
			}
			tester.MoveTo(card.Center())
			if tt.keyboard {
				tester.MoveTo(ui.Point{X: 0, Y: 0})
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() { d.applyAppearance(); d.composerView(d.getSelectedSessionTab(), nil) }, 900, 420)
			if err := tester.Click("排队 1"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(time.Second)
			if tt.keyboard {
				tester.SetFocused(false)
				tester.SetFocused(true)
				tester.Focus("排队 1")
			} else {
				tester.MoveTo(ui.Point{})
			}
			preview, shown := tester.Find("排队预览")
			if !shown {
				t.Fatalf("展开后应可见队列项：%q", tester.Texts())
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
				if !tester.Focused("取回") {
					t.Fatalf("Tab 没有到达取回按钮：%q", tester.Texts())
				}
			} else {
				tester.MoveTo(ui.Point{X: preview.X + 4, Y: preview.Y + preview.H/2})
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() { kit.ApplyTheme(theme); d.composerView(d.getSelectedSessionTab(), nil) }, float32(tt.width), float32(420))
			tester.SetPreferences(ui.Preferences{ReduceMotion: tt.reduced})
			if err := tester.Click("排队 3"); err != nil {
				t.Fatal(err)
			}
			tester.MoveTo(ui.Point{})
			tester.Advance(time.Second)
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
				if firstPreview.X != header.X+d.getAppearance(false).RowInset()+16+8 {
					t.Errorf("队列预览应继承行内边距、图标位和间距：标题=%+v，预览=%+v", header, firstPreview)
				}
				rowY := int(firstPreview.Y + firstPreview.H/2)
				beforeHover := frame.RGBAAt(left+4, rowY)
				leftOutside, rightOutside := frame.RGBAAt(left+3, rowY), frame.RGBAAt(right-3, rowY)
				tester.MoveTo(ui.Point{X: float32(middle), Y: float32(rowY)})
				hover := tester.Image()
				if hover.RGBAAt(left+4, rowY) != hover.RGBAAt(right-4, rowY) || hover.RGBAAt(left+4, rowY) == beforeHover ||
					hover.RGBAAt(left+3, rowY) != leftOutside || hover.RGBAAt(right-3, rowY) != rightOutside {
					t.Error("悬停底色应距抽屉两侧各 4 点")
				}
			}
			d.getSelectedSessionTab().pendingInputs.Inputs = append(d.getSelectedSessionTab().pendingInputs.Inputs, session.PendingInput{ItemID: "4", Preview: "排队四"})
			d.getSelectedSessionTab().pendingInputsChanged.Notify()
			tester.Advance(time.Second)
			input, _ := tester.Find("消息输入")
			queueTitle, _ := tester.Find("排队 4")
			first, firstShown := tester.Find("排队一")
			visible := func(label string) bool {
				r, ok := tester.Find(label)
				return ok && r.W > 0 && r.H > 0 && r.Y >= queueTitle.Y+queueTitle.H && r.Y+r.H <= input.Y
			}
			if !firstShown || visible("排队四") || before != input {
				t.Fatalf("第 4 条应在滚动区外，且输入框不移动：%+v → %+v；%q", before, input, tester.Texts())
			}
			tester.Scroll(ui.Point{X: first.X + 4, Y: first.Y + first.H/2}, 0, theme.Metrics.ControlHeight)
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
			d.getSelectedSessionTab().pendingInputs.Inputs = d.getSelectedSessionTab().pendingInputs.Inputs[:3]
			d.getSelectedSessionTab().pendingInputsChanged.Notify()
			tester.Frame()
			if !tester.HasText("排队一") || tester.HasText("排队二") || !tester.HasText("排队 3") {
				t.Fatalf("同一会话队列变化后应保持折叠：%q", tester.Texts())
			}
		})
	}
}

// TestComposerQueueDisclosure 验证首次出现和新一批待发默认折叠，同一批保留手动展开。
func TestComposerQueueDisclosure(t *testing.T) {
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		restored bool
	}{
		{"first queue update", false},
		{"already queued when opening", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Language, d.preferences.Style = "en", "floating"
			openIdleConversation(d, "turn")
			tab := d.getSelectedSessionTab()
			setQueue := func(inputs ...session.PendingInput) {
				d.handleClientEvent(d.serverConnection, &runtimeclient.SessionPendingInputsChanged{
					ConversationID: "conversation", SessionID: "root",
					PendingInputs: session.SessionPendingInputs{SteerTurnID: "turn", Inputs: inputs},
				})
			}
			first := session.PendingInput{ItemID: "q1", Preview: "Next queued message"}
			second := session.PendingInput{ItemID: "q2", Preview: "Second queued message"}
			if tc.restored {
				setQueue(first, second)
			}
			tester := ui.NewTester(d.view, 390, 844)
			defer tester.Close()
			tester.SetInsets(48, 0, 34, 0)
			settle := func() { tester.Advance(time.Second); tester.Advance(time.Second) }
			settle()
			if !tc.restored {
				setQueue(first, second)
				settle()
			}
			find := func(label string) ui.Rect {
				t.Helper()
				r, ok := tester.Find(label)
				if !ok || r.W <= 0 || r.H <= 0 {
					t.Fatalf("missing %q: %v", label, tester.Texts())
				}
				return r
			}
			tap := func(label string) {
				point := find(label).Center()
				tester.FingerDown(point)
				tester.FingerUp(point)
				settle()
			}
			checkCollapsed := func(title, preview, hidden string) {
				t.Helper()
				header, ok := tester.AccessByRole(ui.RoleButton, title)
				if !ok || header.Expanded || tester.HasExactText(d.t("retrieve")) || hidden != "" && tester.HasText(hidden) {
					t.Fatalf("want collapsed %q with no queue actions: %v", title, tester.Texts())
				}
				bounds := find(preview)
				if !header.Bounds.Contains(bounds.Center()) {
					t.Fatalf("preview %+v not in header %+v", bounds, header.Bounds)
				}
			}
			title := func(count int) string { return fmt.Sprintf(d.t("queued.count"), count) }
			checkCollapsed(title(2), first.Preview, second.Preview)
			tap(title(2))
			if find(second.Preview).Y < find(title(2)).Y+find(title(2)).H {
				t.Fatal("second row did not appear under the title")
			}
			find(d.t("retrieve"))
			tap(d.t("message"))
			input := find(d.t("message"))
			for i, ch := range "draft" {
				first.Preview = fmt.Sprintf("Updated queued message %d", i)
				setQueue(first, second)
				tester.Type(string(ch))
				tester.Advance(32 * time.Millisecond)
				if header, _ := tester.AccessByRole(ui.RoleButton, title(2)); !header.Expanded || find(d.t("message")) != input {
					t.Fatalf("queue update or typing broke manual expansion or moved input: %v", tester.Texts())
				}
			}
			// 切到新建对话不显示已有队列，切回保留同一批队列的展开状态。
			d.openNewConversation()
			settle()
			if tester.HasText(title(2)) {
				t.Fatal("new conversation displayed the old queue")
			}
			d.displayConversation(tab.workspace, d.serverConnection)
			settle()
			resyncQueue := func(steerTurnID defs.TurnID, inputs ...session.PendingInput) {
				d.handleClientEvent(d.serverConnection, &runtimeclient.SessionSyncing{ConversationID: "conversation", SessionID: "root"})
				d.handleClientEvent(d.serverConnection, &runtimeclient.SessionSynced{
					ConversationID: "conversation", SessionID: "root",
					PendingInputs: session.SessionPendingInputs{SteerTurnID: steerTurnID, Inputs: inputs},
				})
				settle()
			}
			added := session.PendingInput{ItemID: "q3", Preview: "Added during disconnect"}
			resyncQueue("another-turn", second, added)
			if header, _ := tester.AccessByRole(ui.RoleButton, title(2)); !header.Expanded {
				t.Fatalf("resync with a surviving entry lost expansion: %v", tester.Texts())
			}
			resyncQueue("another-turn", session.PendingInput{ItemID: "q4", Preview: "Replaced while disconnected"})
			checkCollapsed(title(1), "Replaced while disconnected", added.Preview)
			tap(title(1))
			setQueue()
			settle()
			if tester.HasText(title(1)) {
				t.Fatal("empty batch remained visible")
			}
			setQueue(session.PendingInput{ItemID: "q5", Preview: "Fresh batch"})
			settle()
			checkCollapsed(title(1), "Fresh batch", "")
			if message, _ := tester.AccessByRole(ui.RoleTextField, d.t("message")); message.Value != "draft" {
				t.Fatalf("composer draft = %q", message.Value)
			}
		})
	}
}

// TestComposerCollapsedQueuePreview 验证折叠标题预览下一条，保留队列顺序和展开行操作。
func TestComposerCollapsedQueuePreview(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name  string
		width float32
		touch bool
	}{{"手机", 390, true}, {"桌面窄列", 480, false}, {"桌面宽列", 900, false}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			tab := d.getSelectedSessionTab()
			attachment := session.PendingInput{ItemID: "ref", IsSteer: true, Preview: "src/main.go:8-12 检查返回值", ImageCount: 1}
			images := session.PendingInput{ItemID: "images", ImageCount: 2}
			fallback := session.PendingInput{ItemID: "empty"}
			setQueue := func(inputs ...session.PendingInput) {
				tab.setPendingInputs(session.SessionPendingInputs{Inputs: inputs})
			}
			setQueue(attachment, images, fallback)
			theme, _ := kit.BuildTheme("floating", "one", false, kit.ThemeOptions{Touch: tc.touch})
			tt := ui.NewTester(func() { kit.ApplyTheme(theme); d.composerView(tab, nil) }, tc.width, 440)
			defer tt.Close()
			tt.Advance(time.Second)
			click := func(label string) {
				t.Helper()
				if tc.touch {
					r, ok := tt.Find(label)
					if !ok {
						t.Fatal(label, tt.Texts())
					}
					tt.FingerDown(r.Center())
					tt.FingerUp(r.Center())
				} else if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
				tt.Advance(time.Second)
			}
			checkHeader := func(count, detail, preview string) {
				t.Helper()
				header, _ := tt.Find(count)
				p, ok := tt.Find(preview)
				if !ok || p.W <= 0 || p.Y < header.Y || p.Y+p.H > header.Y+header.H || p.X+p.W > header.X+header.W {
					t.Fatalf("%s 缺少单行预览 %q：%v；%v", count, preview, p, tt.Texts())
				}
				if detail != "" {
					badge, ok := tt.Find(detail)
					if !ok || badge.X+badge.W >= p.X || badge.Y < header.Y || badge.Y+badge.H > header.Y+header.H {
						t.Fatalf("补充标记应在预览之前：%v，%v", badge, p)
					}
				}
			}
			checkHeader("排队 3", "补充", attachment.Preview)
			if tt.HasText("图片 × 1") || tt.HasText("图片 × 2") || tt.HasText(d.t("retrieve")) {
				t.Fatalf("折叠后只显示首条文字：%v", tt.Texts())
			}
			collapsedInput, _ := tt.Find(d.t("message"))
			setQueue(images, fallback, attachment)
			tt.Frame()
			checkHeader("排队 3", "", "图片 × 2")
			if input, _ := tt.Find(d.t("message")); input != collapsedInput {
				t.Fatalf("队列重排改变了折叠高度：%v → %v", collapsedInput, input)
			}
			setQueue(fallback, attachment)
			tt.Frame()
			checkHeader("排队 2", "", "消息输入")
			if tt.HasText(attachment.Preview) || tt.HasText("图片 × 2") || tt.HasText("补充") {
				t.Fatalf("首条移除后预览没有更新：%v", tt.Texts())
			}
			click("排队 2")
			header, _ := tt.Find("排队 2")
			p, ok := tt.Find(attachment.Preview)
			if !ok || p.Y < header.Y+header.H || !tt.HasText(d.t("retrieve")) {
				t.Fatalf("展开后缺少原有队列行或操作：%v", tt.Texts())
			}
		})
	}
}

// TestComposerSurface 检查悬浮和停靠输入区的外框、主按钮和队列接缝。
func TestComposerSurface(t *testing.T) {
	ui.TakeTurn(t)
	const height = 400
	rgba := func(c s.Color) color.RGBA { return color.RGBA{R: c.R, G: c.G, B: c.B, A: c.A} }
	for _, tt := range []struct {
		style, palette string
		width, inset   int
		dark           bool
	}{
		{"floating", "one", 1040, 112, false},
		{"floating", "neutral", 720, 8, false},
		{"floating", "catppuccin", 960, 72, true},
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
			tester := ui.NewTester(func() {
				kit.ApplyTheme(theme)
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(theme.Colors.Panel)).Children(func() {
					ui.Spacer()
					d.composerView(tab, nil)
				})
			}, float32(tt.width), float32(height))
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
				top++
				bottom -= 8
				if input.X != float32(left+4) || input.X+input.W != float32(right-3) {
					t.Fatalf("悬浮输入区没有居中或没有用足可用宽度：输入框=%+v，外框=%d–%d", input, left, right)
				}
			}
			border, background := rgba(theme.Colors.Border.Over(theme.Colors.Panel)), rgba(theme.Colors.Canvas)
			if floating {
				surface := theme.Colors.Inset
				if theme.Dark {
					surface = theme.Colors.Raised
				}
				background = rgba(surface)
				border = rgba(theme.Colors.Border.Over(surface))
			}
			frame := tester.Image()
			if !floating && (frame.RGBAAt(middle, top) != border || frame.RGBAAt(middle, top+1) != background) {
				t.Fatalf("输入区顶边或底色不正确：顶边=%v（期望 %v），内侧=%v（期望 %v）", frame.RGBAAt(middle, top), border, frame.RGBAAt(middle, top+1), background)
			}
			if floating {
				if frame.RGBAAt(middle, top) != background || frame.RGBAAt(left, top+14) != background || frame.RGBAAt(middle, bottom) != background || frame.RGBAAt(left-3, top+20) != frame.RGBAAt(0, top+20) {
					t.Fatal("常态输入区应只用底色，无边框与投影")
				}
				tester.ClickAt(ui.Point{X: input.X + 8, Y: input.Y + 8})
				tester.Frame()
				if tester.Image().RGBAAt(middle, top) != rgba(theme.Colors.BorderFocused.Over(s.RGB(background.R, background.G, background.B))) || find("消息输入") != input {
					t.Fatal("聚焦应只增加焦点线，不移动输入区")
				}
				tester.ClickAt(ui.Point{X: 10, Y: 10})
				tester.Frame()
			} else if frame.RGBAAt(left, top) != border || frame.RGBAAt(right, top) != border || frame.RGBAAt(middle, bottom) != background {
				t.Error("停靠输入区应继续以横贯整行的顶边贴住窗口底部")
			}
			// 2. 运行中的空草稿显示停止；队列接在输入卡上方，折叠不移动输入框。
			tab.workspace.sessionInfos = []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "root"}, ActiveTurnID: "turn"}}
			tab.sessionID = "root"
			tab.composer.draft.Content = nil
			tab.activeTurnChanged.Notify()
			tab.pendingInputs.Inputs = []session.PendingInput{{ItemID: "1", Preview: "排队预览"}}
			d.getSelectedSessionTab().pendingInputsChanged.Notify()
			d.workspace.getRootSessionTab().composer.draft.draftChanged.Notify()
			tester.Advance(time.Second)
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
				queueLeft, queueRight := left+8, right-8
				if queuedFrame.RGBAAt(middle, queueTop) != border || queuedFrame.RGBAAt(middle, queueTop+1) != background {
					t.Error("队列抽屉的顶边应是 1 点细线")
				}
				for _, edge := range []struct{ x, inward int }{{queueLeft, 1}, {queueRight, -1}} {
					if queuedFrame.RGBAAt(edge.x, queueTop+3) == border || queuedFrame.RGBAAt(edge.x, queueTop+10) != border ||
						queuedFrame.RGBAAt(edge.x+edge.inward, queueTop+10) != background || queuedFrame.RGBAAt(edge.x-edge.inward, queueTop+10) != rgba(theme.Colors.Panel) ||
						queuedFrame.RGBAAt(edge.x, top-1) == queuedFrame.RGBAAt(edge.x+edge.inward, top-1) {
						t.Errorf("队列边缘 x=%d 应向内缩 8 点、仅上角圆弧，并延伸至输入卡顶边", edge.x)
					}
				}
				// 3. 队列与输入区接合处只保留连续底色。
				if queuedFrame.RGBAAt(middle, top-1) != background || queuedFrame.RGBAAt(middle, top) != background {
					t.Error("队列下方不应出现重复边线")
				}
			}
			if err := tester.Click("排队 1"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(time.Second)
			if !tester.HasText(d.t("retrieve")) || find("消息输入") != input {
				t.Fatal("展开队列后应显示操作，输入框位置不变")
			}
			if err := tester.Click("排队 1"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(time.Second)
			if !tester.HasText("排队预览") || tester.HasText(d.t("retrieve")) || find("消息输入") != input {
				t.Fatal("折叠队列后，只保留首条预览，输入框位置不变")
			}
			tab.pendingInputs.Inputs = nil
			d.getSelectedSessionTab().pendingInputsChanged.Notify()
			tester.Advance(time.Second)
			if tester.HasText("排队 1") || tester.Image().RGBAAt(middle, top-1) != frame.RGBAAt(middle, top-1) {
				t.Fatal("空队列不应占高度或留下接缝")
			}
		})
	}
}

// TestComposerNarrowError 验证英文错误和添加模型服务按钮不会互相挤压。
func TestComposerNarrowError(t *testing.T) {
	ui.TakeTurn(t)
	for _, width := range []float32{320, 390} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Language = "en"
			tab := d.getSelectedSessionTab()
			draft := tab.composer.getDraft()
			draft.Error = strings.TrimSpace(strings.Repeat("No provider can run this conversation. ", 3))
			draft.NeedsProvider = true
			tester := ui.NewTester(func() { d.applyAppearance(); d.composerView(tab, nil) }, width, 600)
			defer tester.Close()
			tester.Advance(time.Second)
			message, _ := tester.Find(draft.Error)
			button, _ := tester.Find(d.t("onboarding.add"))
			if message.H < 32 || message.X+message.W > width || button.W <= 0 || button.X+button.W > width || button.Y < message.Y+message.H {
				t.Fatalf("错误和按钮没有在窗口中分行：错误=%+v，按钮=%+v", message, button)
			}
		})
	}
}

// TestComposerControlGap 检查窄栏桌面和触控输入控件的间距。
func TestComposerControlGap(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name  string
		touch bool
		gap   float32
	}{{"desktop", false, 4}, {"touch", true, 8}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			d.preferences.Language = "en"
			tab := d.getSelectedSessionTab()
			tester := ui.NewTester(func() { d.applyAppearance(); d.composerView(tab, nil) }, 390, 600)
			defer tester.Close()
			tester.Advance(time.Second)
			model, _ := tester.Find(d.t("model"))
			folder, _ := tester.Find(d.t("workspace"))
			if model.W <= 0 || folder.W <= 0 || folder.X-(model.X+model.W) != tc.gap {
				t.Fatalf("模型、目录间距应为 %v：%+v %+v", tc.gap, model, folder)
			}
		})
	}
}

// TestComposerModelTooltip 验证换模型后再悬停显示最新模型，而不是创建按钮时的默认值。
func TestComposerModelTooltip(t *testing.T) {
	ui.TakeTurn(t)
	for _, label := range []string{"Second", "Third"} {
		t.Run(label, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			tab := d.getSelectedSessionTab()
			first := defs.ModelRef{ProviderID: "first", ModelID: "model"}
			tab.models = runtime.ModelList{AgentDefaultModel: first, Models: []*defs.ModelDefinition{{Ref: first, DisplayName: "First"}, {Ref: defs.ModelRef{ProviderID: "alternate", ModelID: "model"}, DisplayName: label}}}
			tester := ui.NewTester(func() { d.applyAppearance(); d.composerView(tab, nil) }, 900, 600)
			defer tester.Close()
			for _, name := range []string{d.t("model"), label} {
				if err := tester.Click(name); err != nil {
					t.Fatal(err)
				}
				tester.Advance(time.Second)
			}
			tester.MoveTo(ui.Point{X: 5, Y: 500})
			if err := tester.Hover(d.t("model")); err != nil {
				t.Fatal(err)
			}
			tester.Advance(time.Second)
			if !tester.HasText("alternate / "+label) || tester.HasText("first / First") {
				t.Fatalf("模型提示未更新：%v", tester.Texts())
			}
		})
	}
}

// TestComposerModelChoicesWhileRunning 验证开始轮次后不再提供切换 Agent，结束后恢复。
func TestComposerModelChoicesWhileRunning(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	d.preferences.Language = "en"
	openIdleConversation(d, "")
	tab := d.getSelectedSessionTab()
	info := tab.getSessionInfo()
	info.Session.AgentName = "default"
	info.Session.Model.Ref = defs.ModelRef{ProviderID: "local", ModelID: "one"}
	d.workspace.sessionInfos[0] = info
	d.agents = []runtime.AgentInfo{{Name: "external", Type: defs.AgentTypeACP}}
	tab.models.Models = []*defs.ModelDefinition{{Ref: info.Session.Model.Ref, DisplayName: "Local model"}, {Ref: defs.ModelRef{ProviderID: "external", ModelID: "default"}, DisplayName: "External agent"}}
	tester := ui.NewTester(func() { d.applyAppearance(); d.composerView(tab, nil) }, 900, 650)
	defer tester.Close()
	for _, tc := range []struct {
		name     string
		turn     defs.TurnID
		external bool
	}{{"idle", "", true}, {"running", "turn", false}, {"finished", "", true}} {
		t.Run(tc.name, func(t *testing.T) {
			info.ActiveTurnID = tc.turn
			d.handleConversationEvent(d.serverConnection, &runtimeclient.SessionStatusChanged{ConversationID: d.workspace.record.ID, Info: info})
			tester.Frame()
			if err := tester.Click(d.t("model")); err != nil {
				t.Fatal(err, tester.Texts())
			}
			tester.Advance(time.Second)
			if !tester.HasText(d.t("filter.provider.model")) || tester.HasExactText("External agent") != tc.external {
				t.Fatalf("模型列表未跟随轮次更新：%v", tester.Texts())
			}
			tester.KeyPress(0, ui.KeyEscape)
			tester.Advance(time.Second)
		})
	}
}

// TestComposerPopupAnchors 检查工作位置与目录按钮对齐，斜杠补全与输入区对齐。
func TestComposerPopupAnchors(t *testing.T) {
	ui.TakeTurn(t)
	const width = 1040
	for _, tt := range []struct {
		style, palette string
		completionX    float32
		completionW    float32
	}{
		{"floating", "one", 117, 806},
		{"floating", "neutral", 117, 806},
		{"floating", "catppuccin", 117, 806},
		{"workbench", "one", 121, 798},
	} {
		t.Run(tt.palette, func(t *testing.T) {
			d := testDesktop()
			theme, _ := kit.BuildTheme(tt.style, tt.palette, false)
			tester := ui.NewTester(func() {
				kit.ApplyTheme(theme)
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					ui.Spacer()
					d.composerView(d.getSelectedSessionTab(), nil)
				})
			}, float32(width), float32(420))
			input, _ := tester.Find(d.t("message"))
			button, _ := tester.Find(d.t("workspace"))
			if err := tester.Click(d.t("workspace")); err != nil {
				t.Fatal(err)
			}
			tester.Advance(time.Second)
			row, ok := tester.AccessByRole(ui.RoleButton, d.t("directory"))
			if !ok || row.Bounds.Y+row.Bounds.H >= button.Y {
				t.Fatalf("工作位置不在目录按钮上方：按钮=%v，目录行=%v", button, row.Bounds)
			}
			if err := tester.Click(d.t("directory")); err != nil {
				t.Fatal(err)
			}
			tester.Type("/new-location")
			d.getSelectedSessionTab().optionsChanged.Notify()
			tester.Frame()
			field, ok := tester.AccessByRole(ui.RoleTextField, d.t("directory"))
			if !ok || !d.newWorkLocationOpen.Peek() || field.Value != "/new-location" || d.newDirectory != "" {
				t.Fatalf("目录草稿未保留: %+v", field)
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
	ui.TakeTurn(t)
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
	ui.TakeTurn(t)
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				text := draftText(draft.Content)
				d.composerInput(d.getSelectedSessionTab(), key, draft, &text)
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
	createStarted    chan struct{}
	createResult     chan error
	submitResult     *error
}

func (c *draftSubmissionClient) CreateConversation(ctx context.Context, _ *runtimeclient.CreateConversationRequest) (defs.Conversation, error) {
	c.creates++
	if c.createResult != nil {
		select {
		case c.createStarted <- struct{}{}:
		case <-ctx.Done():
			return defs.Conversation{}, ctx.Err()
		}
		select {
		case err := <-c.createResult:
			if err != nil {
				return defs.Conversation{}, err
			}
		case <-ctx.Done():
			return defs.Conversation{}, ctx.Err()
		}
	}
	return defs.Conversation{ID: "conversation", RootSessionID: "root", Title: "Created conversation"}, nil
}

func (*draftSubmissionClient) ListModels(context.Context, *runtime.ListModelsRequest) (runtime.ModelList, error) {
	return runtime.ModelList{}, nil
}
func (*draftSubmissionClient) OpenConversationSession(_ context.Context, req *runtimeclient.OpenConversationRequest) (defs.Conversation, error) {
	return defs.Conversation{ID: req.ConversationID, RootSessionID: req.SessionID}, nil
}
func (*draftSubmissionClient) CloseConversation(context.Context) error { return nil }

func (c *draftSubmissionClient) UploadAttachmentChunk(_ context.Context, params *runtimeprotocol.UploadAttachmentChunkParams) (runtimeprotocol.UploadAttachmentChunkResult, error) {
	c.uploads++
	return runtimeprotocol.UploadAttachmentChunkResult{Attachment: &defs.FileRef{Name: params.FileName, Path: "/uploaded"}}, nil
}

func (c *draftSubmissionClient) SubmitInput(_ context.Context, request *runtimeclient.SubmitInputRequest) (defs.ItemID, error) {
	c.inputs = append(c.inputs, *request)
	if c.submitResult != nil {
		return "accepted", *c.submitResult
	}
	if len(c.inputs) == 1 {
		return "", runtimeclient.ErrConnectionLost
	}
	return "accepted", nil
}

// TestComposerDraftRetry 验证丢回包后手动重发、发送期间编辑和成功后再次提交。
func TestComposerDraftRetry(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name                                        string
		first, editBeforeFailure, editBeforeSuccess bool
		returnBeforeCreate                          bool
		createError, submitError                    error
	}{
		{name: "first input with staged file", first: true},
		{name: "existing conversation"},
		{name: "edit while creating", first: true, editBeforeFailure: true},
		{name: "edit before error", editBeforeFailure: true},
		{name: "append before success", editBeforeSuccess: true},
		{name: "return to new page before create then submit succeeds", returnBeforeCreate: true},
		{name: "return to new page before create then submit fails", returnBeforeCreate: true, submitError: runtimeclient.ErrConnectionLost},
		{name: "return to new page before create then create fails", returnBeforeCreate: true, createError: runtimeclient.ErrConnectionLost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.returnBeforeCreate {
				testDraftReturnBeforeCreate(t, tc.createError, tc.submitError)
				return
			}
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
			tester := ui.NewTester(func() {
				text := draftText(draft.Content)
				d.composerInput(tab, key, draft, &text)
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

// testDraftReturnBeforeCreate 模拟首次创建还在等待时离开新建页再回来。
func testDraftReturnBeforeCreate(t *testing.T, createError, submitError error) {
	d := testDesktop()
	d.ctx = t.Context()
	d.preferences.Language = "en"
	window := &testUpdateWindow{updates: make(chan func(), 32)}
	client := &draftSubmissionClient{createStarted: make(chan struct{}, 4), createResult: make(chan error, 4), submitResult: &submitError}
	d.window, d.client = window, client
	view := ui.NewTester(d.view, 1100, 660)
	defer view.Close()
	const text = "First unsent message"
	field, send, sending := d.t("message"), d.t("send"), d.t("sending")
	failure := d.t("result.not.confirmed.check.the.latest.conversation.before.sending.again")
	check := func(value, action string, disabled, failed bool) {
		t.Helper()
		editor, _ := view.AccessByRole(ui.RoleTextField, field)
		button, ok := view.AccessByRole(ui.RoleButton, action)
		if editor.Value != value || !ok || button.Disabled != disabled || view.HasText(failure) != failed {
			t.Errorf("editor=%q; %q exists=%v disabled=%v, texts=%q", editor.Value, action, ok, button.Disabled, view.Texts())
		}
	}
	if err := view.Focus(field); err != nil {
		t.Fatal(err)
	}
	view.Type(text)
	view.Key(0, ui.KeyEnter)
	select {
	case <-client.createStarted:
	case <-time.After(time.Second):
		t.Fatal("create did not start")
	}
	draft := d.workspace.getRootSessionTab().composer.draft
	d.displayConversation(newDesktopConversation(readingTarget{server: d.serverConnection, ConversationID: "other", Request: 1}, defs.Conversation{Title: "Other conversation"}), d.serverConnection)
	view.Frame()
	d.openConversation("", "")
	view.Frame()
	check(text, sending, true, false)
	view.Key(0, ui.KeyEnter)
	// 多放行一条以便错误实现若发出重复请求也能退出并报告次数。
	client.createResult <- createError
	client.createResult <- createError
	d.tasks.Wait()
	window.dispatch()
	view.Advance(time.Second)
	wantSubmits := 1
	if createError != nil {
		wantSubmits = 0
		check(text, send, false, true)
		if d.workspace.getRootSessionTab().composer.draft != draft || d.parkedDrafts[draftKey{d.serverID, "conversation"}] != nil {
			t.Error("failed create moved the original draft")
		}
	} else {
		check("", send, true, false)
		if d.workspace.record.ID != "" || d.getSelectedReadingTarget().ConversationID != "" || d.workspace.getRootSessionTab().composer.draft == draft {
			t.Error("creation reclaimed the route or left its draft on the new page")
		}
		if err := view.Focus(field); err != nil {
			t.Fatal(err)
		}
		view.Key(0, ui.KeyEnter)
		d.tasks.Wait()
		window.dispatch()
		destination := newDesktopConversation(readingTarget{server: d.serverConnection, ConversationID: "conversation", SessionID: "root"}, defs.Conversation{Title: "Created conversation", RootSessionID: "root"})
		destination.getRootSessionTab().readingReady = true
		d.displayConversation(destination, d.serverConnection)
		view.Frame()
		value := ""
		if submitError != nil {
			value = text
		}
		check(value, send, submitError == nil, submitError != nil)
		if destination.getRootSessionTab().composer.draft != draft || d.parkedDrafts[draftKey{ServerID: d.serverID}] == draft || d.parkedDrafts[draftKey{d.serverID, "conversation"}] == draft {
			t.Error("the created conversation does not exclusively hold the original draft")
		}
	}
	if client.creates != 1 || len(client.inputs) != wantSubmits || wantSubmits == 1 && client.inputs[0].ConversationID != "conversation" {
		t.Fatalf("creates=%d, submits=%+v", client.creates, client.inputs)
	}
}

// composerOpeningClient 记录输入框所请求的附件、技能和停止操作。
type composerOpeningClient struct {
	draftSubmissionClient
	requests chan string
}

func (c *composerOpeningClient) UploadAttachmentChunk(_ context.Context, req *runtimeprotocol.UploadAttachmentChunkParams) (runtimeprotocol.UploadAttachmentChunkResult, error) {
	c.requests <- "attachment:" + string(req.ConversationID)
	return runtimeprotocol.UploadAttachmentChunkResult{Attachment: &defs.FileRef{Name: req.FileName, Path: "/uploaded"}}, nil
}

func (c *composerOpeningClient) GetSkills(_ context.Context, req *runtimeclient.GetSkillsRequest) ([]skill.SkillInfo, error) {
	c.requests <- "skills:" + string(req.ConversationID)
	return []skill.SkillInfo{{Name: "verify"}}, nil
}

func (c *composerOpeningClient) InterruptTurn(_ context.Context, id defs.ConversationID) (defs.TurnID, error) {
	c.requests <- "stop:" + string(id)
	return "running", nil
}

// TestOpeningComposerOnlyEditsText 检查首屏等待时只编辑文字，就绪后操作只发往新目标。
func TestOpeningComposerOnlyEditsText(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name        string
		crossServer bool
	}{{"same server", false}, {"another server", true}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.ctx = t.Context()
			d.preferences.Language = "en"
			clientA := &composerOpeningClient{requests: make(chan string, 16)}
			clientB := &composerOpeningClient{requests: make(chan string, 16)}
			serverA := d.serverConnection
			serverA.client = clientA
			serverB, targetClient := serverA, clientA
			if tc.crossServer {
				serverB = &serverConnection{profileID: "other", serverID: "other-server", connectionState: runtimeclient.ConnectionConnected, client: clientB}
				targetClient = clientB
			}
			window := &testUpdateWindow{updates: make(chan func(), 32)}
			d.window = window
			view := ui.NewTester(d.view, 1100, 660)
			defer view.Close()
			const id = "target"
			d.beginConversationReading(serverB, id, "root", defs.Conversation{ID: id, RootSessionID: "root", Title: "Target conversation"})
			tab := d.opening.tab
			tab.workspace.sessionInfos = []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "root", AgentName: "default"}, ActiveTurnID: "running"}}
			view.Frame()
			field, add := d.t("message"), d.t("add.files")
			editor, present := view.AccessByRole(ui.RoleTextField, field)
			attach, hasAttach := view.AccessByRole(ui.RoleButton, add)
			send, hasSend := view.AccessByRole(ui.RoleButton, d.t("send"))
			if !present || !hasAttach || !attach.Disabled || !hasSend || !send.Disabled || view.HasText(d.t("stop")) {
				t.Errorf("waiting state should offer only text editing: %q", view.Texts())
			}
			path := filepath.Join(t.TempDir(), "attachment.txt")
			if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			if view.DragFiles(editor.Bounds.Center()) {
				t.Error("waiting editor accepted the drag")
			}
			view.DragFilesOut()
			if view.DropFiles(editor.Bounds.Center(), path) {
				t.Error("waiting editor accepted the attachment")
			}
			if err := view.Focus(field); err != nil {
				t.Fatal(err)
			}
			view.Key(0, ui.KeyEscape)
			view.SetClipboard("/ve")
			view.Command("paste")
			if got, _ := view.AccessByRole(ui.RoleTextField, field); got.Value != "/ve" {
				t.Errorf("plain paste = %q", got.Value)
			}
			if view.HasText("/verify") {
				t.Error("opening editor displayed skill candidates")
			}
			for _, client := range []*composerOpeningClient{clientA, clientB} {
				select {
				case got := <-client.requests:
					t.Errorf("waiting editor sent %s", got)
				default:
				}
			}
			// 模拟首屏可显示且服务器已经交接，保持同一个输入框。
			d.displayConversation(tab.workspace, serverB)
			d.serverConnection, d.opening, tab.readingReady = serverB, nil, true
			d.navigationChanged.Notify()
			tab.optionsChanged.Notify()
			view.Frame()
			if got, _ := view.AccessByRole(ui.RoleTextField, field); got.Value != "/ve" || got.ID != editor.ID {
				t.Errorf("editor not preserved at handover: %+v", got)
			}
			if got, _ := view.AccessByRole(ui.RoleButton, add); got.Disabled || got.Bounds != attach.Bounds {
				t.Errorf("attachment button did not resume in place: %v -> %v", attach.Bounds, got.Bounds)
			}
			want := map[string]bool{"attachment:target": true, "skills:target": true, "stop:target": true}
			if err := view.Focus(field); err != nil {
				t.Fatal(err)
			}
			view.Type("r")
			view.Key(ui.Cmd, ui.KeyA)
			view.Key(0, ui.KeyBackspace)
			view.Key(0, ui.KeyEscape)
			if !view.DropFiles(editor.Bounds.Center(), path) {
				t.Fatal("ready editor did not accept the attachment")
			}
			for range len(want) {
				select {
				case got := <-targetClient.requests:
					delete(want, got)
				case <-time.After(time.Second):
					t.Fatalf("missing target requests: %v", want)
				}
			}
			if len(want) != 0 {
				t.Errorf("missing target requests: %v", want)
			}
			d.tasks.Wait()
			window.dispatch()
			if tc.crossServer && len(clientA.requests) != 0 {
				t.Fatal("previous server received an operation after handover")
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
	ui.TakeTurn(t)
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
	ui.TakeTurn(t)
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
	ui.TakeTurn(t)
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
// 模型没有推理档位时不显示推理强度，输入区窄于 480 时仅显示模型入口及收发操作。
func TestComposerToolbarOrder(t *testing.T) {
	ui.TakeTurn(t)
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
		{"narrow model sheet", reasoningModels, 440, []string{"添加附件", "模型", "上下文用量", "发送"}, []string{"推理强度", "更多"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			d.workspace.record.ID = "conversation"
			d.getSelectedSessionTab().sessionID = "root"
			d.workspace.record = defs.Conversation{ID: "conversation", RootSessionID: "root"}
			d.getSelectedSessionTab().readingReady = true
			d.getSelectedSessionTab().models = tt.models
			d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "root", ConversationID: "conversation", AgentName: "default", Model: defs.ModelSelection{Ref: defs.ModelRef{ProviderID: "p", ModelID: "m"}}}}}
			d.workspace.sessionInfos[0].Context = runtime.ContextUsage{Source: runtime.ContextUsageSourceActual, Tokens: 4096, Window: 16384}
			tester := ui.NewTester(d.view, float32(tt.width), float32(820))
			tester.SetLocale("zh-Hans")
			tester.Frame()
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

// TestReasoningPicker 检查推理强度触发器只显示档位原文并保留可访问名称。
func TestReasoningPicker(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	d.workspace.record.ID = "conversation"
	d.getSelectedSessionTab().sessionID = "root"
	d.workspace.record = defs.Conversation{ID: "conversation", RootSessionID: "root"}
	d.getSelectedSessionTab().readingReady = true
	d.getSelectedSessionTab().models = runtime.ModelList{Models: []*defs.ModelDefinition{{Ref: defs.ModelRef{ProviderID: "p", ModelID: "m"}, ReasoningEfforts: []string{"low", "high"}}}}
	d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "root", ConversationID: "conversation", AgentName: "default", Model: defs.ModelSelection{Ref: defs.ModelRef{ProviderID: "p", ModelID: "m"}}}}}
	tester := ui.NewTester(d.view, 1600, 820)
	tester.SetLocale("zh-Hans")
	if !tester.HasExactText("自动") || tester.HasText("推理：自动") {
		t.Fatalf("trigger label missing: %q", tester.Texts())
	}
	if err := tester.Click(d.t("reasoning.effort")); err != nil {
		t.Fatal(err)
	}
	for _, option := range []string{"自动", "low", "high"} {
		if !slices.Contains(tester.Texts(), option) {
			t.Fatalf("option %q missing in %q", option, tester.Texts())
		}
	}
	if slices.Contains(tester.Texts(), "推理：low") {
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
	ui.TakeTurn(t)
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
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.composerView(d.getSelectedSessionTab(), nil) })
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
	ui.TakeTurn(t)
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
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.composerView(d.getSelectedSessionTab(), nil) })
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
						tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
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

// TestComposerNarrowPane 检查窄分栏的工作位置与发送按钮之间仍有间隔。
func TestComposerNarrowPane(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		style string
		width float32
	}{{"floating", 501}, {"workbench", 480}, {"floating", 496}} {
		t.Run(tc.style, func(t *testing.T) {
			// 1. 在折叠阈值附近显示英文模型名与工作目录。
			d := testDesktop()
			openIdleConversation(d, "")
			d.preferences.Style = tc.style
			d.preferences.Language = "en"
			d.workspace.record.ExecutorSettings = defs.ExecutorSettings{DefaultExecutorID: defs.LocalExecutorID, WorkspaceDirectories: map[string]string{defs.LocalExecutorID: "/work/openvaala"}}
			tt := ui.NewTester(func() { d.applyAppearance(); d.composerView(d.workspace.lastSessionTab, nil) }, tc.width, 220)
			defer tt.Close()
			tt.Advance(time.Second)
			// 2. 工作位置不能侵入发送按钮的点击范围。
			location, ok := tt.Find(d.t("workspace"))
			send, found := tt.Find(d.t("send"))
			if !ok || !found || location.W <= 0 || location.X+location.W >= send.X || send.X+send.W > tc.width {
				t.Fatalf("width=%v workspace=%+v send=%+v", tc.width, location, send)
			}
		})
	}
}

func TestDraftThumbnailTargets(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		touch bool
		side  float32
	}{{false, 40}, {true, 56}} {
		for _, remove := range []bool{false, true} {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			part := &defs.Content{Kind: defs.ContentImage, Image: &defs.ImageContent{DataURL: "data:image/png;base64,fixture", Alt: "photo.png"}}
			d.images[imageResourceKey{url: part.Image.DataURL}] = &imageResource{Source: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 40, 40)))}
			draft := &conversationDraft{Content: []*defs.Content{part}}
			tt := ui.NewTester(func() { d.applyAppearance(); d.attachmentsView(d.getSelectedSessionTab(), draft) }, 320, 140)
			card, _ := tt.Find("photo.png")
			button, _ := tt.Find("Remove attachment")
			if card.W != tc.side || card.H != tc.side || button.Empty() || button.Center().X < card.Center().X || button.X+button.W > card.X+card.W || button.Y < card.Y || button.Y+button.H > card.Y+card.H {
				t.Fatal(card, button)
			}
			tt.MoveTo(card.Center())
			if remove {
				tt.ClickAt(button.Center())
			} else {
				tt.ClickAt(ui.Point{X: card.X + card.W/4, Y: card.Center().Y})
			}
			tt.Frame()
			if d.imagePreviewOpen == remove || (len(draft.Content) == 0) != remove {
				t.Fatal(tc, remove, d.imagePreviewOpen, len(draft.Content))
			}
			tt.Close()
		}
	}
}

// TestRunningQueueStable 验证连续输入不重播排队按钮进场，空草稿时仅禁用。
func TestRunningQueueStable(t *testing.T) {
	ui.TakeTurn(t)
	for _, width := range []float32{390, 820} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(width == 390)
			openIdleConversation(d, "busy")
			tab := d.getSelectedSessionTab()
			tt := ui.NewTester(func() { d.applyAppearance(); d.composerView(tab, nil) }, width, 250)
			defer tt.Close()
			tt.Advance(time.Second)
			queueID := func() uint64 {
				for _, node := range tt.AccessAll() {
					if node.Name == d.t("queue") {
						return node.ID
					}
				}
				return 0
			}
			id := queueID()
			q, ok := tt.AccessNamed(d.t("queue"))
			if !ok || !q.Disabled || q.Bounds.W == 0 {
				t.Fatal(q)
			}
			if err := tt.Click(d.t("message")); err != nil {
				t.Fatal(err)
			}
			for _, letter := range []string{"a", "b", "c", "d"} {
				tt.Type(letter)
				tt.Advance(time.Millisecond * 20)
				v, ok := tt.AccessNamed(d.t("queue"))
				if !ok || v.Disabled || v.Bounds != q.Bounds || id == 0 || queueID() != id {
					t.Fatal(letter, v, q)
				}
			}
			for _, opening := range []bool{true, false} {
				d.opening = nil
				if opening {
					d.opening = &conversationOpening{tab: tab}
				}
				d.navigationChanged.Notify()
				tt.Frame()
				v, ok := tt.AccessNamed(d.t("queue"))
				if !ok || v.Disabled != opening {
					t.Fatal(opening, v)
				}
			}
			d.workspace.sessionInfos[0].ActiveTurnID = ""
			d.getSelectedSessionTab().activeTurnChanged.Notify()
			tt.Advance(time.Second)
			if tt.HasText(d.t("queue")) {
				t.Fatal(tt.Texts())
			}
		})
	}
}

// TestSessionControlsContinuity 模型面板、权限子选择和输入焦点不受正文到达影响。
func TestSessionControlsContinuity(t *testing.T) {
	ui.TakeTurn(t)
	for _, kind := range []string{"input", "model", "acp", "mobile-mode"} {
		t.Run(kind, func(t *testing.T) {
			d := testDesktop()
			mobile := kind == "mobile-mode"
			d.mobilePlatform = &mobile
			openIdleConversation(d, "busy")
			tab := d.getSelectedSessionTab()
			d.workspace.sessionInfos[0].Session.AgentName = "default"
			if kind == "acp" || mobile {
				d.workspace.sessionInfos[0].Session.AgentName = "Codex"
				d.workspace.sessionInfos[0].Session.External = &defs.ExternalSession{AgentType: defs.AgentTypeACP}
				tab.externalOptions = &defs.ExternalOptions{Mode: &defs.ExternalOptionGroup{ID: "mode", Kind: "mode", Label: "Permission", CurrentValue: "plan", Options: []defs.ExternalOptionChoice{{Value: "plan", Label: "Plan"}, {Value: "edit", Label: "Edit files"}}}}
			}
			width := float32(820)
			if mobile {
				width = 390
			}
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.End)).Children(func() { d.composerView(tab, nil) })
			}, width, 720)
			defer tt.Close()
			tt.Advance(time.Second)
			click := func(l string) {
				t.Helper()
				if err := tt.Click(l); err != nil {
					t.Fatal(err, tt.Texts())
				}
				tt.Advance(time.Second)
			}
			marker := d.t("filter.provider.model")
			switch kind {
			case "input":
				marker = d.t("message")
				click(marker)
			case "model":
				click(d.t("model"))
			case "acp":
				click(d.t("more"))
				marker = "Permission"
			case "mobile-mode":
				click(d.t("model"))
				click("Permission")
				marker = "Edit files"
			}
			for i := range 20 {
				if kind == "input" {
					tt.Type("x")
				}
				notifyWorkspaceActivity(d, i)
				tt.Advance(time.Millisecond * 60)
				if !tt.HasText(marker) || kind == "input" && !tt.Focused(marker) {
					t.Fatal(i, tt.Texts())
				}
			}
		})
	}
}

// TestTouchQueueActions 在触控端不悬停即可打开队列操作。
func TestTouchQueueActions(t *testing.T) {
	ui.TakeTurn(t)
	for _, width := range []float32{390, 820} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			openIdleConversation(d, "busy")
			tab := d.getSelectedSessionTab()
			tab.pendingInputs.Inputs = []session.PendingInput{{ItemID: "q", Preview: "Queued"}}
			tt := ui.NewTester(func() { d.applyAppearance(); d.composerView(tab, nil) }, width, 400)
			defer tt.Close()
			tt.Advance(time.Second)
			header, ok := tt.Find(fmt.Sprintf(d.t("queued.count"), 1))
			if !ok {
				t.Fatal("missing queue header")
			}
			tt.FingerDown(header.Center())
			tt.FingerUp(header.Center())
			tt.Advance(time.Second)
			r, found := tt.Find(d.t("pending.actions"))
			if !found || header.H < 44 || header.X < 25 || r.H < 44 {
				t.Fatal(header, r)
			}
			tt.FingerDown(r.Center())
			tt.FingerUp(r.Center())
			tt.Advance(time.Second)
			if !tt.HasText(d.t("withdraw")) {
				t.Fatal(tt.Texts())
			}
		})
	}
}

// TestSendPinsQuestion 提问回执和正文按任意顺序到达时，只定位一次。
func TestSendPinsQuestion(t *testing.T) {
	ui.TakeTurn(t)
	for _, early := range []bool{true, false} {
		t.Run(fmt.Sprintf("receiptFirst=%t", early), func(t *testing.T) {
			d := testDesktop()
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			win := &testUpdateWindow{updates: make(chan func(), 16)}
			client := &historyPageClient{Client: &sidebarInvalidationClient{}}
			d.client, d.window = client, win
			defer d.tasks.Wait()
			for i := 1; i <= 80; i++ {
				m := fingerMessage(i)
				tab.items = append(tab.items, viewItem{Item: m.Item, Ordinal: m.Ordinal})
			}
			tab.composer.draft = &conversationDraft{Content: replaceDraftText(nil, "Send this message")}
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.sessionTabView(tab) })
			}, 640, 520)
			defer tt.Close()
			tt.Advance(time.Second)
			up := func() {
				t.Helper()
				tt.Scroll(ui.Point{X: 200, Y: 180}, 0, -650)
				tt.Advance(time.Second)
				if tab.messageList.AtEnd() {
					t.Fatal("上滑后仍在底部")
				}
			}
			up()
			if err := tt.Click(d.t("send")); err != nil {
				t.Fatal(err)
			}
			d.tasks.Wait()
			if len(client.inputs) != 1 {
				t.Fatal(len(client.inputs))
			}
			if early {
				win.dispatch()
				tt.Frame()
			}
			m := fingerMessage(81)
			m.Item.ID = "queued"
			m.Item.TurnID = "reply"
			m.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
			m.Item.Message.Content = client.inputs[0].Content
			d.handleClientEvent(d.serverConnection, &runtimeclient.ItemsSaved{ConversationID: "conversation", SessionID: "root", Items: []runtimeprotocol.LoggedItem{m}})
			if !early {
				win.dispatch()
			}
			for range 40 {
				tt.Advance(time.Millisecond * 25)
			}
			r, ok := tt.Find("Send this message")
			input, _ := tt.Find(d.t("message"))
			if !ok || r.Y < 0 || r.Y > 60 || r.Y+r.H > input.Y {
				t.Fatal("新提问未滚到顶部", r, input, tt.Texts())
			}
			up()
			first, _ := tab.messageList.Visible()
			if !early {
				win.dispatch()
			}
			reply := fingerMessage(82).Item
			reply.TurnID = "reply"
			reply.ModelCallID = "call"
			for range 3 {
				reply.Message.Content[0].Text.Text += " more"
				d.handleClientEvent(d.serverConnection, &runtimeclient.ItemChanged{ConversationID: "conversation", SessionID: "root", Item: reply})
				tt.Advance(time.Second)
				if now, _ := tab.messageList.Visible(); tab.messageList.AtEnd() || now != first {
					t.Fatal(first, now)
				}
			}
		})
	}
}

// TestTouchContextRing 点击既有会话用量入口的留白也能查看详情。
func TestTouchContextRing(t *testing.T) {
	ui.TakeTurn(t)
	for _, turn := range []defs.TurnID{"", "busy"} {
		t.Run(string(turn), func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			openIdleConversation(d, turn)
			tab := d.getSelectedSessionTab()
			tt := ui.NewTester(func() { d.applyAppearance(); d.composerView(tab, nil) }, 390, 400)
			defer tt.Close()
			tt.Advance(time.Second)
			ring, ok := tt.Find(d.t("context.usage"))
			if !ok || ring.W <= 0 || ring.H <= 0 {
				t.Fatal("用量入口不可见", ring)
			}
			point := ui.Point{X: ring.X + 2, Y: ring.Center().Y}
			tt.FingerDown(point)
			tt.FingerUp(point)
			tt.Advance(time.Second)
			if !tt.HasText(d.t("compact.context")) {
				t.Fatal(tt.Texts())
			}
		})
	}
}

// TestComposerIdleContinuity 上下文、同步快照和输入焦点不能重建历史正文、队列和工具栏。
func TestComposerIdleContinuity(t *testing.T) {
	ui.TakeTurn(t)
	for _, test := range []string{"idle", "typing", "context"} {
		t.Run(test, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			m := fingerMessage(1)
			m.Item.Message.From = nil
			m.Item.TurnID = "earlier"
			m.Item.ModelCallID = "call"
			tab.items = []viewItem{{Item: m.Item, Ordinal: m.Ordinal}}
			tab.pendingInputs.Inputs = []session.PendingInput{{ItemID: "pending", Preview: "排队预览"}}
			tt := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.sessionTabView(tab) })
			}, 390, 844)
			defer tt.Close()
			tt.SetInsets(40, 0, 300, 0)
			tt.Advance(time.Second)
			click := func(label string) {
				t.Helper()
				r, ok := tt.Find(label)
				if !ok {
					t.Fatal(label, tt.Texts())
				}
				tt.FingerDown(r.Center())
				tt.FingerUp(r.Center())
				tt.Advance(time.Second)
			}
			click(d.t("message"))
			type node struct {
				id uint64
				x  float32
			}
			initial := map[string]node{}
			check := func() {
				t.Helper()
				for _, label := range []string{"排队 1", m.Item.Message.Content[0].Text.Text, d.t("add.files"), d.t("model"), d.t("context.usage"), d.t("send")} {
					r, ok := tt.Find(label)
					var id uint64
					for _, n := range tt.AccessAll() {
						if n.Name == label {
							id = n.ID
							break
						}
					}
					found := id != 0
					if !ok || !found {
						t.Fatal(label, tt.Texts())
					}
					now := node{id, r.X}
					if old, seen := initial[label]; seen && old != now {
						t.Fatal(label, old, now)
					}
					initial[label] = now
				}
				if !tt.HasText("排队预览") || tt.HasText(d.t("retrieve")) {
					t.Fatal("队列应保持折叠并显示首条预览")
				}
			}
			check()
			update := func() {
				info := tab.getSessionInfo()
				info.Context = runtime.ContextUsage{Tokens: 12345, Window: 100000, Source: "estimated"}
				d.handleClientEvent(d.serverConnection, &runtimeclient.SessionStatusChanged{ConversationID: "conversation", Info: info})
				tt.Advance(time.Second)
			}
			switch test {
			case "typing":
				for range 20 {
					tt.Type("字")
					tt.Frame()
					check()
				}
				tt.Compose("zhong", 5)
				check()
				tt.Compose("", 0)
				tt.Type("\n")
				check()
			case "idle":
				tab.composer.composerHandle.Focus()
				tt.Frame()
				check()
				update()
				check()
				d.handleClientEvent(d.serverConnection, &runtimeclient.SessionSynced{ConversationID: "conversation", SessionID: "root", PendingInputs: tab.pendingInputs, Items: []runtimeprotocol.LoggedItem{m}})
				tt.Advance(time.Second)
				check()
			case "context":
				click(d.t("context.usage"))
				for range 2 {
					r, ok := tt.Find(d.t("compact.context"))
					if !ok || r.Y+r.H > 544 {
						t.Fatal(r, tt.Texts())
					}
					update()
				}
			}
		})
	}
}

// TestPhonePinAcrossSync 外部会话替换历史、键盘收起和视图重挂不应丢失本机提问位置。
func TestPhonePinAcrossSync(t *testing.T) {
	ui.TakeTurn(t)
	for _, stage := range []string{"before", "after", "stream", "queue", "reading"} {
		t.Run(stage, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Workspace.Right.Open = false
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			tab.readingCtx = t.Context()
			win := &testUpdateWindow{updates: make(chan func(), 64)}
			client := &historyPageClient{Client: &sidebarInvalidationClient{}}
			d.client, d.window = client, win
			defer d.tasks.Wait()
			history := []runtimeprotocol.LoggedItem{}
			for i := 1; i < 24; i++ {
				history = append(history, fingerMessage(i))
			}
			tab.mergeSavedItems(history, false)
			tab.composer.draft = &conversationDraft{Content: replaceDraftText(nil, "New question")}
			queued := stage == "queue" || stage == "reading"
			if queued {
				d.workspace.sessionInfos[0].ActiveTurnID = "previous"
			}
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			tt.SetInsets(40, 0, 300, 0)
			wait := func() {
				for range 28 {
					tt.Advance(30 * time.Millisecond)
				}
			}
			wait()
			if stage == "reading" {
				tab.messageList.ScrollTo(0, s.Start)
				wait()
			}
			key := "send"
			if queued {
				key = "queue"
			}
			button, ok := tt.Find(d.t(key))
			if !ok {
				t.Fatal(tt.Texts())
			}
			tt.FingerDown(button.Center())
			tt.FingerUp(button.Center())
			d.tasks.Wait()
			if len(client.inputs) != 1 {
				t.Fatal(tt.Texts())
			}
			m := fingerMessage(24)
			m.Item.ID = "queued"
			m.Item.TurnID = "new"
			m.Item.Message.From = &defs.Address{Kind: defs.IdentityUser}
			m.Item.Message.Content = client.inputs[0].Content
			history = append(history, m)
			sync := func() {
				d.handleClientEvent(d.serverConnection, &runtimeclient.SessionSynced{ConversationID: "conversation", SessionID: "root", External: true, HistoryAction: runtimeclient.HistoryReplace, Items: history})
				d.tasks.Wait()
				win.dispatch()
				wait()
			}
			if stage == "before" {
				sync()
			} else {
				win.dispatch()
				if stage == "after" {
					sync()
				} else {
					d.handleClientEvent(d.serverConnection, &runtimeclient.ItemsSaved{ConversationID: "conversation", SessionID: "root", Items: []runtimeprotocol.LoggedItem{m}})
				}
			}
			for i := range 13 {
				tt.SetInsets(40, 0, float32(300-23*i), 0)
				tt.Advance(25 * time.Millisecond)
			}
			wait()
			if stage == "reading" {
				if tab.pinnedTurn != "" {
					t.Fatal(tab.pinnedTurn)
				}
				return
			}
			check := func() {
				t.Helper()
				r, ok := tt.Find("New question")
				if !ok || r.Y < 90 || r.Y > 165 {
					t.Fatal(r, tab.pinnedTurn, tt.Texts())
				}
			}
			check()
			reply := fingerMessage(25)
			reply.Item.TurnID = "new"
			reply.Item.ModelCallID = "call"
			d.handleClientEvent(d.serverConnection, &runtimeclient.ItemChanged{ConversationID: "conversation", SessionID: "root", Item: reply.Item})
			if stage == "stream" {
				sync()
			}
			d.handleClientEvent(d.serverConnection, &runtimeclient.ItemsSaved{ConversationID: "conversation", SessionID: "root", Items: []runtimeprotocol.LoggedItem{reply}})
			wait()
			check()
			d.preferences.Theme = "dark"
			d.appearanceChanged.Notify()
			wait()
			check()
		})
	}
}

func (*historyPageClient) GetTurns(context.Context, *runtimeclient.GetTurnsRequest) ([]defs.Turn, error) {
	return nil, nil
}

// TestComposerPreviewInsets 验证预览外框和输入文字共用内距，换行后仍对齐。
func TestComposerPreviewInsets(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name  string
		width float32
		kinds string
	}{
		{"photo", 364, "p"}, {"file", 364, "f"}, {"reference", 364, "r"}, {"context", 364, "c"}, {"wrapped", 310, "pfrpc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Theme = "dark"
			d.preferences.Style = "workbench"
			d.preferences.Palette = "one"
			d.preferences.Workspace.Right.Open = false
			openIdleConversation(d, "")
			draft := d.getSelectedSessionTab().composer.getDraft()
			const dataURL = "data:image/png;base64,fixture"
			bitmap := image.NewRGBA(image.Rect(0, 0, 56, 56))
			ink := color.RGBA{R: 233, G: 61, B: 79, A: 255}
			draw.Draw(bitmap, bitmap.Bounds(), image.NewUniform(ink), image.Point{}, draw.Src)
			d.images[imageResourceKey{url: dataURL}] = &imageResource{Source: ui.NewBitmap(bitmap)}
			var first string
			photoCount := 0
			for _, kind := range tc.kinds {
				var part defs.Content
				var label string
				switch kind {
				case 'p':
					photoCount++
					label = fmt.Sprintf("photo-%d.png", photoCount)
					part = defs.Content{Kind: defs.ContentImage, Image: &defs.ImageContent{DataURL: dataURL, Alt: label}}
				case 'f':
					label = "notes.md"
					part = defs.Content{Kind: defs.ContentFile, File: &defs.FileRef{Name: label, Size: 123}}
				case 'r':
					label = "引用示例"
					part = defs.Content{Reference: &defs.ReferenceContent{Excerpt: label}}
				case 'c':
					label = d.t("context.material")
					part = defs.Content{Kind: defs.ContentText, Text: &defs.TextContent{Text: "Expanded material", IsContext: true}}
				}
				if first == "" {
					first = label
				}
				draft.Content = append(draft.Content, &part)
			}
			tt := ui.NewTester(d.view, tc.width, 844)
			defer tt.Close()
			tt.SetInsets(40, 0, 24, 0)
			tt.Advance(time.Second)
			find := func(label string) ui.Rect {
				t.Helper()
				r, ok := tt.Find(label)
				if !ok {
					t.Fatalf("未找到 %q：%v", label, tt.Texts())
				}
				return r
			}
			input, preview := find(d.t("message")), find(first)
			// 在外框中心扫描 1pt 描边，不把阴影或圆角空白当作顶边。
			theme, _ := kit.BuildTheme("workbench", "one", true, kit.ThemeOptions{Touch: true})
			border := theme.Colors.Border.Over(theme.Colors.Composer)
			pixels := tt.Image()
			top := int(preview.Y) - 1
			for ; top >= int(preview.Y)-40; top-- {
				if c := pixels.RGBAAt(int(tc.width/2), top); c.R == border.R && c.G == border.G && c.B == border.B {
					break
				}
			}
			if preview.X != input.X || preview.Y-float32(top) != 17 {
				t.Fatalf("预览未沿正文线等距：预览=%v 正文=%v 卡顶=%d", preview, input, top)
			}
			if tc.kinds == "pfrpc" {
				wrapped := find("引用示例")
				if wrapped.Y <= preview.Y || wrapped.X != input.X {
					t.Fatalf("换行未沿正文线：%v → %v，正文 %v", preview, wrapped, input)
				}
			}
			if tc.kinds == "p" {
				remove := find("Remove attachment")
				if preview.W != 56 || preview.H != 56 || remove.W != 22 || remove.H != 22 {
					t.Fatalf("缩略图或移除热区变小：%v %v", preview, remove)
				}
				if c := pixels.RGBAAt(int(preview.X)+8, int(preview.Y)+2); c != ink {
					t.Fatalf("缩略图圆角未按输入卡计算：%v", c)
				}
			}
			if tc.kinds == "pfrpc" {
				last := find("photo-2.png")
				// 按末张缩略图删除热区的外沿，不命中缩略图或同排引用。
				p := ui.Point{X: last.X + last.W - 3, Y: last.Y + 3}
				tt.FingerDown(p)
				tt.FingerUp(p)
				tt.Advance(time.Second)
				if tt.HasText("photo-2.png") || !tt.HasText("photo-1.png") || !tt.HasText("引用示例") || !tt.HasText(d.t("context.material")) {
					t.Fatalf("末项删除有误：%v", tt.Texts())
				}
			}
		})
	}
}

// TestComposerAttachmentContinuity 输入正文、拼音和换行时保留缩略图、文件卡及展开的材料。
func TestComposerAttachmentContinuity(t *testing.T) {
	ui.TakeTurn(t)
	for _, theme := range []string{"light", "dark"} {
		t.Run(theme, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = new(true)
			d.preferences.Theme = theme
			d.preferences.Workspace.Right.Open = false
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			bitmap := image.NewRGBA(image.Rect(0, 0, 40, 40))
			ink := color.RGBA{R: 233, G: 61, B: 79, A: 255}
			draw.Draw(bitmap, bitmap.Bounds(), image.NewUniform(ink), image.Point{}, draw.Src)
			photo := &defs.Content{Kind: defs.ContentImage, Image: &defs.ImageContent{DataURL: "data:image/png;base64,fixture", Alt: "photo.png"}}
			d.images[imageResourceKey{url: photo.Image.DataURL}] = &imageResource{Source: ui.NewBitmap(bitmap)}
			file := &defs.Content{Kind: defs.ContentFile, File: &defs.FileRef{Name: "notes.md", Size: 123}}
			material := &defs.Content{Kind: defs.ContentText, Text: &defs.TextContent{Text: "Expanded material", IsContext: true}}
			tab.composer.draft = &conversationDraft{Content: []*defs.Content{photo, file, material}}
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			tt.SetInsets(40, 0, 24, 0)
			tt.Advance(time.Second)
			for _, label := range []string{d.t("context.material"), d.t("message")} {
				r, ok := tt.Find(label)
				if !ok {
					t.Fatal(label, tt.Texts())
				}
				tt.FingerDown(r.Center())
				tt.FingerUp(r.Center())
				tt.Advance(time.Second)
			}
			ids := map[string]uint64{}
			check := func() {
				t.Helper()
				for _, label := range []string{photo.Image.Alt, file.File.Name, d.t("context.material")} {
					var id uint64
					for _, node := range tt.AccessAll() {
						if node.Name == label {
							id = node.ID
							break
						}
					}
					if id == 0 {
						t.Fatal(label, tt.Texts())
					}
					if old := ids[label]; old != 0 && old != id {
						t.Fatalf("%s 节点重建：%d → %d", label, old, id)
					}
					ids[label] = id
				}
				r, _ := tt.Find(photo.Image.Alt)
				center := r.Center()
				if pixel := tt.Image().RGBAAt(int(center.X), int(center.Y)); pixel != ink {
					t.Fatal("缩略图闪烁", pixel, r)
				}
				if !tt.HasText(material.Text.Text) {
					t.Fatal("材料意外收起", tt.Texts())
				}
			}
			check()
			for range 20 {
				tt.Type("字")
				tt.Frame()
				check()
				tt.Advance(16 * time.Millisecond)
				check()
			}
			tt.Compose("zhong", 5)
			check()
			tt.Compose("", 0)
			tt.Type("\n")
			check()
		})
	}
}

// TestComposerReferenceEdit 验证评论与运行中的正式草稿、附件和发送快照隔离。
func TestComposerReferenceEdit(t *testing.T) {
	ui.TakeTurn(t)
	for _, action := range []string{"cancel", "confirm", "unchanged", "sent"} {
		t.Run(action, func(t *testing.T) {
			// 1. 正式消息包含多行正文、引用与文件。
			d := testDesktop()
			d.mobilePlatform = new(true)
			openIdleConversation(d, "running")
			tab := d.getSelectedSessionTab()
			text := &defs.Content{Kind: defs.ContentText, Text: &defs.TextContent{Text: "first\nsecond"}}
			quote := &defs.Content{Kind: defs.ContentReference, Reference: &defs.ReferenceContent{Excerpt: "original excerpt", Comment: "before"}}
			file := &defs.Content{Kind: defs.ContentFile, File: &defs.FileRef{Name: "sample.txt"}}
			draft := &conversationDraft{Content: []*defs.Content{text, quote, file}, InputID: "retained", Pending: true}
			tab.composer.draft = draft
			tt := ui.NewTester(d.view, 390, 844)
			defer tt.Close()
			tt.Advance(time.Second)
			if err := tt.Click("original excerpt"); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Type("/")
			tt.Key(0, ui.KeyEnter)
			tt.SetClipboard("pasted")
			tt.Key(ui.Cmd, ui.KeyV)
			if action == "unchanged" {
				tt.Key(ui.Cmd, ui.KeyA)
				tt.Type("before")
			}
			if tt.HasText(d.t("no.matching.skills")) || draft.InputID != "retained" || draft.Content[1] != quote || quote.Reference.Comment != "before" {
				t.Fatal("提前改写草稿或响应了补全", tt.Texts())
			}
			// 2. 发送成功移除原引用时，不用临时评论复活它。
			if action == "sent" {
				draft.Content = removeSentContent(draft.Content, []*defs.Content{quote})
				draft.draftChanged.Notify()
				tt.Frame()
			}
			button := d.t("reference.confirm")
			if action == "cancel" {
				button = d.t("cancel")
			}
			if err := tt.Click(button); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
			if draft.Content[len(draft.Content)-1] != file || draftText(draft.Content) != "first\nsecond" || quote.Reference.Comment != "before" || !draft.Pending {
				t.Fatal("改写了原正文、文件或发送快照", draft.Content)
			}
			switch action {
			case "cancel", "unchanged":
				if draft.InputID != "retained" || draft.Content[1] != quote {
					t.Fatal("原引用未修改却重置了草稿")
				}
			case "confirm":
				if len(draft.Content) != 3 || draft.InputID != "" || draft.Content[1].Reference.Comment != "/\npasted" {
					t.Fatal(draft.Content[1].Reference, draft.InputID)
				}
			case "sent":
				if len(draft.Content) != 2 || !tt.HasText(d.t("reference.missing")) {
					t.Fatal(tt.Texts(), draft.Content)
				}
			}
		})
	}
}
