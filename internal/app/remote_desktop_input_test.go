package app

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/VaalaCat/go-desktop/backend/memory"
	"github.com/VaalaCat/go-desktop/desktop"
	"github.com/VaalaCat/go-desktop/protocol/session"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/transfer"
	"github.com/VaalaCat/mygo/ui"
	"github.com/stretchr/testify/require"
)

func TestRemoteDesktopPoint(t *testing.T) {
	for _, tc := range []struct {
		name      string
		point     ui.Point
		zoom      float32
		pan       ui.Point
		buttons   uint8
		want      image.Point
		wantValid bool
	}{
		{"黑边", ui.Point{X: 80, Y: 24}, 1, ui.Point{}, 0, image.Point{}, false},
		{"画面左上", ui.Point{X: 0, Y: 25}, 1, ui.Point{}, 0, image.Pt(0, 0), true},
		{"超过拖拽边界", ui.Point{X: 211, Y: 11}, 1, ui.Point{}, 1, image.Pt(199, 0), true},
		{"缩放与平移", ui.Point{X: 120, Y: 95}, 2, ui.Point{X: 20, Y: -5}, 0, image.Pt(100, 75), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tab := remoteDesktopTab{screen: image.Rect(0, 0, 200, 150), viewSize: ui.Size{Width: 200, Height: 200}, zoom: tc.zoom, pan: tc.pan}
			tab.mouse.Buttons = tc.buttons
			x, y, valid := tab.getRemotePoint(tc.point.X, tc.point.Y)
			if valid != tc.wantValid || image.Pt(x, y) != tc.want {
				t.Fatalf("坐标 (%d,%d), %t；期望 %v, %t", x, y, valid, tc.want, tc.wantValid)
			}
		})
	}
}

func TestRemoteDesktopMouse(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name string
		do   func(*ui.Tester, *remoteDesktopTab, *ui.Context)
		want []remoteDesktopInput
	}{
		{"左中右键", func(t *ui.Tester, _ *remoteDesktopTab, _ *ui.Context) {
			p := ui.Point{X: 40, Y: 40}
			for _, button := range []int{0, 2, 1} {
				t.PressButton(p, button, 1)
				t.ReleaseButton(p, button)
			}
		}, []remoteDesktopInput{{Kind: "mouse", X: 40, Y: 40, Buttons: 1}, {Kind: "mouse", X: 40, Y: 40}, {Kind: "mouse", X: 40, Y: 40, Buttons: 2}, {Kind: "mouse", X: 40, Y: 40}, {Kind: "mouse", X: 40, Y: 40, Buttons: 4}, {Kind: "mouse", X: 40, Y: 40}}},
		{"组合按钮首次松开结束捕获", func(t *ui.Tester, _ *remoteDesktopTab, _ *ui.Context) {
			p := ui.Point{X: 40, Y: 40}
			t.PressButton(p, 0, 1)
			t.PressButton(p, 1, 1)
			t.ReleaseButton(p, 1)
			t.ReleaseButton(p, 0)
		}, []remoteDesktopInput{{Kind: "mouse", X: 40, Y: 40, Buttons: 1}, {Kind: "mouse", X: 40, Y: 40, Buttons: 5}, {Kind: "mouse", X: 40, Y: 40}}},
		{"滚轮余量", func(t *ui.Tester, tab *remoteDesktopTab, _ *ui.Context) {
			p := ui.Point{X: 40, Y: 40}
			t.MoveTo(p)
			t.Advance(16 * time.Millisecond)
			tab.sendQueue.next(context.Background())
			t.Scroll(p, -12, 26)
			t.Scroll(p, -28, 25)
			t.Scroll(p, 0, 30)
		}, []remoteDesktopInput{{Kind: "mouse", X: 40, Y: 40, WheelX: -1, WheelY: 1}, {Kind: "mouse", X: 40, Y: 40, WheelY: 1}}},
		{"反向滚动回退两轴", func(t *ui.Tester, tab *remoteDesktopTab, _ *ui.Context) {
			tab.reverseScroll.Set(true)
			t.SendScroll(ui.Point{X: 40, Y: 40}, ui.ScrollEvent{DX: -40, DY: 80, Precise: true})
		}, []remoteDesktopInput{{Kind: "mouse", X: 40, Y: 40, WheelX: 1, WheelY: -2}}},
		{"反向精确滚动两轴", func(t *ui.Tester, tab *remoteDesktopTab, _ *ui.Context) {
			tab.scrollUnits = desktop.ScrollPixels
			tab.reverseScroll.Set(true)
			t.SendScroll(ui.Point{X: 50, Y: 50}, ui.ScrollEvent{DX: -3, DY: 8, Precise: true, Phase: ui.ScrollEnded})
		}, []remoteDesktopInput{{Kind: "scroll", Scroll: desktop.Event{Kind: desktop.Scroll, FrameSize: image.Pt(200, 200), Position: image.Pt(50, 50), ScrollUnit: desktop.ScrollPixels, ScrollX: 3, ScrollY: -8, ScrollEnd: true}}}},
		{"精确滚动保留像素、双轴与结束", func(t *ui.Tester, tab *remoteDesktopTab, _ *ui.Context) {
			tab.scrollUnits = desktop.ScrollPixels
			p := ui.Point{X: 50, Y: 50}
			t.SendScroll(p, ui.ScrollEvent{DX: -1, DY: 1, Precise: true, Phase: ui.ScrollMoved})
			t.SendScroll(p, ui.ScrollEvent{DY: 1, Precise: true, Phase: ui.ScrollEnded})
		}, []remoteDesktopInput{
			{Kind: "scroll", Scroll: desktop.Event{Kind: desktop.Scroll, Position: image.Pt(50, 50), FrameSize: image.Pt(200, 200), ScrollUnit: desktop.ScrollPixels, ScrollX: -1, ScrollY: 1}},
			{Kind: "scroll", Scroll: desktop.Event{Kind: desktop.Scroll, Position: image.Pt(50, 50), FrameSize: image.Pt(200, 200), ScrollUnit: desktop.ScrollPixels, ScrollY: 1, ScrollEnd: true}},
		}},
		{"仅像素宿主仍以整格接收鼠标滚轮", func(t *ui.Tester, tab *remoteDesktopTab, _ *ui.Context) {
			tab.scrollUnits = desktop.ScrollPixels
			p := ui.Point{X: 50, Y: 50}
			t.MoveTo(p)
			t.Advance(16 * time.Millisecond)
			tab.sendQueue.next(context.Background())
			t.SendScroll(p, ui.ScrollEvent{DX: -12, DY: 12})
			t.SendScroll(p, ui.ScrollEvent{DX: -28, DY: 28})
			t.Advance(time.Second)
		}, []remoteDesktopInput{{Kind: "mouse", X: 50, Y: 50, WheelX: -1, WheelY: 1}}},
		{"无阶段的触控板和惯性只补一次结束", func(t *ui.Tester, tab *remoteDesktopTab, _ *ui.Context) {
			tab.scrollUnits = desktop.ScrollPixels | desktop.ScrollWheel120
			p := ui.Point{X: 50, Y: 50}
			t.SendScroll(p, ui.ScrollEvent{DX: -1, DY: 1, Precise: true})
			t.Advance(50 * time.Millisecond)
			t.SendScroll(p, ui.ScrollEvent{DY: 1, Momentum: true})
			t.Advance(time.Second)
		}, []remoteDesktopInput{
			{Kind: "scroll", Scroll: desktop.Event{Kind: desktop.Scroll, Position: image.Pt(50, 50), FrameSize: image.Pt(200, 200), ScrollUnit: desktop.ScrollPixels, ScrollX: -1, ScrollY: 1}},
			{Kind: "scroll", Scroll: desktop.Event{Kind: desktop.Scroll, Position: image.Pt(50, 50), FrameSize: image.Pt(200, 200), ScrollUnit: desktop.ScrollPixels, ScrollY: 1}},
			{Kind: "scroll", Scroll: desktop.Event{Kind: desktop.Scroll, Position: image.Pt(50, 50), FrameSize: image.Pt(200, 200), ScrollUnit: desktop.ScrollPixels, ScrollEnd: true}},
		}},
		{"合并拖拽移动", func(t *ui.Tester, tab *remoteDesktopTab, c *ui.Context) {
			t.PressButton(ui.Point{X: 40, Y: 40}, 0, 1)
			tab.handleRemotePointer(c, ui.PointerEvent{Kind: ui.PointerMove, X: 60, Y: 41})
			tab.handleRemotePointer(c, ui.PointerEvent{Kind: ui.PointerMove, X: 80, Y: 42})
			t.Advance(16 * time.Millisecond)
			t.ReleaseButton(ui.Point{X: 80, Y: 42}, 0)
		}, []remoteDesktopInput{{Kind: "mouse", X: 40, Y: 40, Buttons: 1}, {Kind: "mouse", X: 80, Y: 42, Buttons: 1}, {Kind: "mouse", X: 80, Y: 42}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			tab := remoteDesktopTab{attached: true, sendQueue: &remoteDesktopInputQueue{wake: make(chan struct{}, 1)}, screen: image.Rect(0, 0, 200, 200)}
			var c *ui.Context
			tester := ui.NewTester(func() {
				c = ui.Current()
				d.themed(func() {
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.remoteDesktopView(&tab) })
				})
			}, 200, 200)
			tc.do(tester, &tab, c)
			assertRemoteDesktopInputs(t, tab.sendQueue, tc.want)
		})
	}
}

func TestRemoteDesktopKeyboard(t *testing.T) {
	ui.TakeTurn(t)
	shift := ui.KeyEvent{Code: ui.CodeShiftLeft, Mods: ui.Shift}
	control := ui.KeyEvent{Code: ui.CodeControlLeft, Mods: ui.Ctrl}
	shiftedText := func(key ui.KeyEvent, text string, releaseShiftFirst bool) func(*remoteDesktopTab, *ui.Tester) {
		return func(tab *remoteDesktopTab, tester *ui.Tester) {
			tab.handleRemoteKey(shift, false)
			tab.handleRemoteKey(key, false)
			tester.Type(text)
			if releaseShiftFirst {
				tab.handleRemoteKey(shift, true)
				key.Mods = 0
				tab.handleRemoteKey(key, true)
			} else {
				tab.handleRemoteKey(key, true)
				tab.handleRemoteKey(shift, true)
			}
		}
	}
	shiftDown, shiftUp := remoteDesktopInput{Kind: "key", Key: "Shift", Down: true}, remoteDesktopInput{Kind: "key", Key: "Shift"}
	physical := func(code ui.KeyCode, down bool) remoteDesktopInput {
		return remoteDesktopInput{Kind: "key", Usage: desktop.KeyUsage(code), Down: down}
	}
	for _, tc := range []struct {
		name string
		do   func(*remoteDesktopTab, *ui.Tester)
		want []remoteDesktopInput
	}{
		{"远端实体键使用键位，仍然发送重复按下", func(tab *remoteDesktopTab, tester *ui.Tester) {
			tab.canPhysicalKeys = true
			tab.remoteIME.Set(true)
			require.True(t, tab.NoInputMethod())
			tab.handleRemoteKey(shift, false)
			for _, code := range []ui.KeyCode{ui.CodeKeyA, ui.CodeSlash, ui.CodeSpace} {
				e := ui.KeyEvent{Code: code, Mods: ui.Shift}
				tab.handleRemoteKey(e, false)
				if code == ui.CodeKeyA {
					e.Repeat = true
					tab.handleRemoteKey(e, false)
					tester.Type("A") // 部分桌面宿主仍附送本机文字。
				}
				tab.handleRemoteKey(e, true)
			}
			tester.SetFocused(false)
		}, []remoteDesktopInput{physical(ui.CodeShiftLeft, true), physical(ui.CodeKeyA, true), physical(ui.CodeKeyA, true), physical(ui.CodeKeyA, false), physical(ui.CodeSlash, true), physical(ui.CodeSlash, false), physical(ui.CodeSpace, true), physical(ui.CodeSpace, false), physical(ui.CodeShiftLeft, false)}},
		{"手机实体字符和软键盘只走文字提交", func(tab *remoteDesktopTab, tester *ui.Tester) {
			tab.canPhysicalKeys, tab.mobileKeyboard = true, true
			tab.remoteIME.Set(true)
			require.False(t, tab.NoInputMethod())
			rightShift := ui.KeyEvent{Code: ui.CodeShiftRight, Mods: ui.Shift}
			tab.handleRemoteKey(rightShift, false)
			letter := ui.KeyEvent{Key: ui.KeyA, Code: ui.CodeKeyA, Mods: ui.Shift}
			require.False(t, tab.handleRemoteKey(letter, false))
			tester.Type("A a!中")
			require.False(t, tab.handleRemoteKey(letter, true))
			tab.handleRemoteKey(rightShift, true)
			tab.keyboardFocused.Set(true)
			tab.ReplaceText(&ui.TextInputRange{}, "")
			tab.ReplaceText(nil, "\n")
		}, []remoteDesktopInput{
			physical(ui.CodeShiftRight, true), physical(ui.CodeKeyA, true), physical(ui.CodeKeyA, false), physical(ui.CodeSpace, true), physical(ui.CodeSpace, false),
			physical(ui.CodeShiftRight, false), physical(ui.CodeKeyA, true), physical(ui.CodeKeyA, false), physical(ui.CodeShiftRight, true),
			physical(ui.CodeDigit1, true), physical(ui.CodeDigit1, false), physical(ui.CodeShiftRight, false), {Kind: "text", Text: "中"}, physical(ui.CodeShiftRight, true), physical(ui.CodeShiftRight, false),
			physical(ui.CodeBackspace, true), physical(ui.CodeBackspace, false), physical(ui.CodeEnter, true), physical(ui.CodeEnter, false),
		}},
		{"远端粘贴剪贴板和物理 V", func(tab *remoteDesktopTab, _ *ui.Tester) {
			tab.canPhysicalKeys = true
			tab.remoteIME.Set(true)
			tab.clipboard.SetText("a!中")
			tab.handleRemoteKey(control, false)
			v := ui.KeyEvent{Key: ui.KeyV, Code: ui.CodeKeyV, Mods: ui.Ctrl}
			tab.handleRemoteKey(v, false)
			tab.handleRemoteKey(v, true)
			tab.handleRemoteKey(control, true)
		}, []remoteDesktopInput{physical(ui.CodeControlLeft, true), {Kind: "paste", Usage: desktop.KeyUsage(ui.CodeKeyV), Text: "a!中"}, physical(ui.CodeControlLeft, false)}},
		{"不支持物理键时保留本机输入法", func(tab *remoteDesktopTab, tester *ui.Tester) {
			tab.remoteIME.Set(true)
			require.False(t, tab.NoInputMethod())
			tester.Type("a! 中")
		}, []remoteDesktopInput{{Kind: "text", Text: "a! 中"}}},
		{"普通字与直接上屏", func(_ *remoteDesktopTab, tester *ui.Tester) {
			tester.Key(0, ui.KeyA)
			tester.Type("a")
			tester.Type("，中")
			tester.Key(0, ui.KeyEnter)
		}, []remoteDesktopInput{{Kind: "text", Text: "a"}, {Kind: "text", Text: "，中"}, {Kind: "key", Key: "Enter", Down: true}, {Kind: "key", Key: "Enter"}}},
		{"Shift 加字母，先松字母", shiftedText(ui.KeyEvent{Key: ui.KeyA, Physical: ui.KeyA, Code: ui.CodeKeyA, Mods: ui.Shift}, "A", false),
			[]remoteDesktopInput{shiftDown, shiftUp, {Kind: "text", Text: "A"}, shiftDown, shiftUp}},
		{"Shift 加数字，先松 Shift", shiftedText(ui.KeyEvent{Key: ui.KeyUnknown, Physical: ui.Key1, Code: ui.CodeDigit1, Mods: ui.Shift}, "!", true),
			[]remoteDesktopInput{shiftDown, shiftUp, {Kind: "text", Text: "!"}, shiftDown, shiftUp}},
		{"CapsLock 大写", func(_ *remoteDesktopTab, tester *ui.Tester) { tester.Type("A") },
			[]remoteDesktopInput{{Kind: "text", Text: "A"}}},
		{"组字时松 Shift", func(tab *remoteDesktopTab, tester *ui.Tester) {
			tab.handleRemoteKey(shift, false)
			tester.Compose("zhong", 5)
			tab.handleRemoteKey(shift, true)
			tester.Type("中")
			tab.UnmarkText()
		}, []remoteDesktopInput{shiftDown, shiftUp, {Kind: "text", Text: "中"}}},
		{"先结束预编辑再提交", func(tab *remoteDesktopTab, tester *ui.Tester) {
			tester.Compose("zhong", 5)
			tab.UnmarkText()
			tester.Type("中")
		}, []remoteDesktopInput{{Kind: "text", Text: "中"}}},
		{"退格只删除候选中的一个字", func(tab *remoteDesktopTab, tester *ui.Tester) {
			tester.Compose("中😀文", 3)
			tab.ReplaceText(&ui.TextInputRange{Start: 1, End: 3}, "")
			marked, ok := tab.MarkedRange()
			text, _ := tab.TextForRange(marked)
			if !ok || text != "中文" || tab.Selection().Range != (ui.TextInputRange{Start: 1, End: 1}) {
				t.Errorf("退格后候选 %q，是否仍在组字 %t，选区 %v", text, ok, tab.Selection().Range)
			}
			tester.Type("中文")
		}, []remoteDesktopInput{{Kind: "text", Text: "中文"}}},
		{"取消组字只清除预编辑", func(tab *remoteDesktopTab, tester *ui.Tester) {
			tester.Compose("zhong", 5)
			tab.UnmarkText()
			tester.Key(0, ui.KeyEnter)
		}, []remoteDesktopInput{{Kind: "key", Key: "Enter", Down: true}, {Kind: "key", Key: "Enter"}}},
		{"Ctrl+V 与 Ctrl+Shift+V", func(tab *remoteDesktopTab, _ *ui.Tester) {
			tab.clipboard.SetText("X")
			tab.handleRemoteKey(control, false)
			v := ui.KeyEvent{Key: ui.KeyV, Code: ui.CodeKeyV, Mods: ui.Ctrl}
			tab.handleRemoteKey(v, false)
			tab.handleRemoteKey(v, true)
			tab.handleRemoteKey(shift, false)
			v.Mods |= ui.Shift
			tab.handleRemoteKey(v, false)
			tab.handleRemoteKey(v, true)
			tab.handleRemoteKey(shift, true)
			tab.handleRemoteKey(control, true)
		}, []remoteDesktopInput{
			{Kind: "key", Key: "Control", Down: true}, {Kind: "paste", Key: "v", Text: "X"},
			{Kind: "key", Key: "Shift", Down: true}, {Kind: "paste", Key: "V", Text: "X"}, {Kind: "key", Key: "Shift"}, {Kind: "key", Key: "Control"},
		}},
		{"Ctrl+Shift+C 松开沿用原大写", func(tab *remoteDesktopTab, _ *ui.Tester) {
			tab.handleRemoteKey(control, false)
			tab.handleRemoteKey(shift, false)
			tab.handleRemoteKey(ui.KeyEvent{Code: ui.CodeKeyC, Key: ui.KeyC, Mods: ui.Ctrl | ui.Shift}, false)
			tab.handleRemoteKey(shift, true)
			tab.handleRemoteKey(ui.KeyEvent{Code: ui.CodeKeyC, Key: ui.KeyC, Mods: ui.Ctrl}, true)
			tab.handleRemoteKey(control, true)
		}, []remoteDesktopInput{{Kind: "key", Key: "Control", Down: true}, shiftDown, {Kind: "key", Key: "C", Down: true}, shiftUp, {Kind: "key", Key: "C"}, {Kind: "key", Key: "Control"}}},
		{"窗口失焦松键", func(tab *remoteDesktopTab, tester *ui.Tester) {
			tab.handleRemoteKey(shift, false)
			tester.SetFocused(false)
		}, []remoteDesktopInput{{Kind: "key", Key: "Shift", Down: true}, {Kind: "key", Key: "Shift"}}},
		{"只读先松开再拦输入", func(tab *remoteDesktopTab, tester *ui.Tester) {
			tab.handleRemoteKey(shift, false)
			tab.sendInput(remoteDesktopInput{Kind: "mouse", X: 42, Y: 20, Buttons: 1})
			tab.setReadOnly(true)
			tester.Type("不能输入")
			tester.Key(0, ui.KeyEnter)
			tab.sendInput(remoteDesktopInput{Kind: "resize", Width: 640, Height: 480})
			tab.setReadOnly(false)
			tester.Type("恢复")
		}, []remoteDesktopInput{{Kind: "key", Key: "Shift", Down: true}, {Kind: "mouse", X: 42, Y: 20, Buttons: 1}, {Kind: "key", Key: "Shift"}, {Kind: "mouse", X: 42, Y: 20}, {Kind: "text", Text: "恢复"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			tab := remoteDesktopTab{executorID: "local", attached: true, screen: image.Rect(0, 0, 200, 200), sendQueue: &remoteDesktopInputQueue{wake: make(chan struct{}, 1)}}
			tester := ui.NewTester(func() { d.themed(func() { d.remoteDesktopView(&tab) }) }, 520, 400)
			if err := tester.Focus(fmt.Sprintf(d.t("desktop.canvas"), tab.executorID)); err != nil {
				t.Fatal(err)
			}
			tc.do(&tab, tester)
			assertRemoteDesktopInputs(t, tab.sendQueue, tc.want)
		})
	}
}

func TestRemoteDesktopTouch(t *testing.T) {
	type sample struct {
		at    time.Duration
		id    uint64
		phase ui.TouchPhase
		x, y  float32
	}
	for _, tc := range []struct {
		name string
		more []sample
		want []remoteDesktopInput
		zoom float32
		pan  ui.Point
	}{
		{"点按", []sample{{100, 1, ui.TouchEnded, 40, 80}}, []remoteDesktopInput{{Kind: "mouse", X: 40, Y: 80, Buttons: 1}, {Kind: "mouse", X: 40, Y: 80}}, 1, ui.Point{}},
		{"长按右键", []sample{{500, 1, ui.TouchEnded, 40, 80}}, []remoteDesktopInput{{Kind: "mouse", X: 40, Y: 80, Buttons: 4}, {Kind: "mouse", X: 40, Y: 80}}, 1, ui.Point{}},
		{"长按拖拽及出界松开", []sample{{550, 1, ui.TouchMoved, 60, 90}, {650, 1, ui.TouchEnded, 205, 95}}, []remoteDesktopInput{{Kind: "mouse", X: 40, Y: 80, Buttons: 1}, {Kind: "mouse", X: 60, Y: 90, Buttons: 1}, {Kind: "mouse", X: 199, Y: 95}}, 1, ui.Point{}},
		{"滑动积满一格", []sample{{50, 1, ui.TouchMoved, 40, 50}, {80, 1, ui.TouchMoved, 40, 35}, {100, 1, ui.TouchEnded, 40, 35}}, []remoteDesktopInput{{Kind: "mouse", X: 40, Y: 80, WheelY: 1}}, 1, ui.Point{}},
		{"双指放大不发键鼠", []sample{{50, 2, ui.TouchBegan, 80, 80}, {80, 2, ui.TouchMoved, 120, 80}, {100, 2, ui.TouchEnded, 120, 80}, {125, 1, ui.TouchEnded, 40, 80}}, nil, 2, ui.Point{X: 60, Y: 20}},
		{"第二指松开已有拖拽", []sample{{550, 1, ui.TouchMoved, 60, 90}, {600, 2, ui.TouchBegan, 80, 80}, {650, 1, ui.TouchCanceled, 60, 90}}, []remoteDesktopInput{{Kind: "mouse", X: 40, Y: 80, Buttons: 1}, {Kind: "mouse", X: 60, Y: 90, Buttons: 1}, {Kind: "mouse", X: 60, Y: 90}}, 1, ui.Point{}},
		{"系统取消不点击", []sample{{100, 1, ui.TouchCanceled, 40, 80}}, nil, 1, ui.Point{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tab := remoteDesktopTab{screen: image.Rect(0, 0, 200, 200), viewSize: ui.Size{Width: 200, Height: 200}, zoom: 1, sendQueue: &remoteDesktopInputQueue{wake: make(chan struct{}, 1)}}
			start := time.Now()
			tab.handleRemoteTouch(nil, ui.Touch{ID: 1, X: 40, Y: 80, Phase: ui.TouchBegan}, start)
			for _, event := range tc.more {
				tab.handleRemoteTouch(nil, ui.Touch{ID: event.id, X: event.x, Y: event.y, Phase: event.phase}, start.Add(event.at*time.Millisecond))
			}
			assertRemoteDesktopInputs(t, tab.sendQueue, tc.want)
			if tab.zoom != tc.zoom || tab.pan != tc.pan {
				t.Fatalf("缩放 %v 平移 %v；期望 %v %v", tab.zoom, tab.pan, tc.zoom, tc.pan)
			}
		})
	}
}

func assertRemoteDesktopInputs(t *testing.T, queue *remoteDesktopInputQueue, want []remoteDesktopInput) {
	t.Helper()
	var got []remoteDesktopInput
	queue.finish()
	for {
		input, ok := queue.next(t.Context())
		if !ok {
			break
		}
		input.mouseRelease = 0
		got = append(got, input)
	}
	for i := range want {
		if want[i].Kind == "mouse" && want[i].FrameSize == (image.Point{}) {
			want[i].FrameSize = image.Pt(200, 200)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("桌面输入 = %+v；期望 %+v", got, want)
	}
}

func remoteDesktopInputValues(inputs []remoteDesktopInput) []remoteDesktopInput {
	inputs = slices.Clone(inputs)
	for i := range inputs {
		inputs[i].mouseRelease = 0
	}
	return inputs
}

// TestRemoteDesktopNativeTouch 核对本地触点经真实 Session 到达远端的帧。
func TestRemoteDesktopNativeTouch(t *testing.T) {
	geometry := desktop.InputGeometry{Generation: 1, Size: image.Pt(200, 100)}
	event := func(id uint64, phase ui.TouchPhase, x, y float32) ui.Touch {
		return ui.Touch{ID: id, Phase: phase, X: x, Y: y}
	}
	contact := func(id uint32, phase desktop.ContactPhase, x, y int) []desktop.TouchContact {
		return []desktop.TouchContact{{ID: id, Phase: phase, Position: image.Pt(x, y)}}
	}
	for _, tc := range []struct {
		name   string
		events []ui.Touch
		end    func(*remoteDesktopTab)
		want   [][]desktop.TouchContact
	}{
		{"点按", []ui.Touch{event(41, ui.TouchBegan, 40, 80), event(41, ui.TouchEnded, 70, 80)}, nil, [][]desktop.TouchContact{contact(1, desktop.ContactDown, 60, 65), contact(1, desktop.ContactUp, 60, 65)}},
		{"滑动", []ui.Touch{event(41, ui.TouchBegan, 40, 80), event(41, ui.TouchMoved, 200, 20), event(41, ui.TouchEnded, 200, 20)}, nil, [][]desktop.TouchContact{contact(1, desktop.ContactDown, 60, 65), contact(1, desktop.ContactMove, 140, 35), contact(1, desktop.ContactUp, 140, 35)}},
		{"双指缩放忽略第三指", []ui.Touch{event(41, ui.TouchBegan, 40, 80), event(42, ui.TouchBegan, 80, 80), event(43, ui.TouchBegan, 90, 80), event(41, ui.TouchMoved, 10, 80), event(42, ui.TouchMoved, 120, 80), event(43, ui.TouchEnded, 90, 80), event(42, ui.TouchEnded, 120, 80), event(41, ui.TouchEnded, 10, 80)}, nil, [][]desktop.TouchContact{contact(1, desktop.ContactDown, 60, 65), contact(2, desktop.ContactDown, 80, 65), append(contact(1, desktop.ContactMove, 45, 65), contact(2, desktop.ContactMove, 100, 65)...), contact(2, desktop.ContactUp, 100, 65), contact(1, desktop.ContactUp, 45, 65)}},
		{"系统取消", []ui.Touch{event(41, ui.TouchBegan, 40, 80), event(42, ui.TouchBegan, 80, 80), event(41, ui.TouchCanceled, 0, 0)}, nil, [][]desktop.TouchContact{contact(1, desktop.ContactDown, 60, 65), contact(2, desktop.ContactDown, 80, 65), append(contact(1, desktop.ContactCancel, 60, 65), contact(2, desktop.ContactCancel, 80, 65)...)}},
		{"开启只读", []ui.Touch{event(41, ui.TouchBegan, 40, 80)}, func(tab *remoteDesktopTab) { tab.setReadOnly(true) }, [][]desktop.TouchContact{contact(1, desktop.ContactDown, 60, 65), contact(1, desktop.ContactCancel, 60, 65)}},
		{"关闭接入的输入阶段", []ui.Touch{event(41, ui.TouchBegan, 40, 80)}, (*remoteDesktopTab).closeRemoteDesktopKeyboard, [][]desktop.TouchContact{contact(1, desktop.ContactDown, 60, 65), contact(1, desktop.ContactCancel, 60, 65)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			base, err := memory.New(remoteDesktopSolidFrame(t, geometry.Size, color.RGBA{A: 255}))
			require.NoError(t, err)
			defer base.Close()
			source := &remoteDesktopTouchFixture{Desktop: base, geometry: geometry, frames: make(chan desktop.TouchFrame, 16)}
			local, remote := net.Pipe()
			serverDone := make(chan struct{})
			go func() {
				defer close(serverDone)
				_ = session.NewServer(source, session.ServerConfig{TrustedStream: true, AllowInput: true}).ServeConn(ctx, remote)
			}()
			defer func() { _ = local.Close(); <-serverDone }()
			peer, err := session.Connect(ctx, local, session.ClientConfig{TrustedStream: true, Requested: session.FeatureFrames | session.FeatureInput | session.FeatureTouch})
			require.NoError(t, err)
			defer peer.Close()
			visual, err := peer.NextVisual(ctx)
			require.NoError(t, err)
			tab := remoteDesktopTab{nativeTouch: true, displayedSequence: visual.Sequence(), screen: image.Rectangle{Max: geometry.Size}, viewSize: ui.Size{Width: 200, Height: 100}, zoom: 2, pan: ui.Point{X: 20}, sendQueue: &remoteDesktopInputQueue{wake: make(chan struct{}, 1)}}
			tab.sendQueue.digitizer, err = peer.Digitizer(ctx, visual.Sequence())
			require.NoError(t, err)
			for _, input := range tc.events {
				tab.handleRemoteTouch(nil, input, time.Now())
			}
			if tc.end != nil {
				tc.end(&tab)
			}
			tab.sendQueue.finish()
			for input, ok := tab.sendQueue.next(ctx); ok; input, ok = tab.sendQueue.next(ctx) {
				require.NoError(t, input.write(ctx, peer, tab.sendQueue))
			}
			for _, want := range tc.want {
				select {
				case frame := <-source.frames:
					require.Equal(t, desktop.TouchFrame{Geometry: geometry, Contacts: want}, frame)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			require.EqualValues(t, 2, tab.zoom)
			require.Equal(t, ui.Point{X: 20}, tab.pan)
		})
	}
}

type remoteDesktopTouchFixture struct {
	*memory.Desktop
	geometry desktop.InputGeometry
	frames   chan desktop.TouchFrame
	queries  atomic.Int32
	reject   atomic.Bool
}

func (f *remoteDesktopTouchFixture) PointerCapabilities() desktop.PointerCapabilities {
	f.queries.Add(1)
	return desktop.PointerCapabilities{MaxTouches: 2}
}

func (f *remoteDesktopTouchFixture) InputGeometry(context.Context) (desktop.InputGeometry, error) {
	return f.geometry, nil
}

func (f *remoteDesktopTouchFixture) Touch(_ context.Context, frame desktop.TouchFrame) error {
	if f.reject.Swap(false) {
		return desktop.ErrStaleInputGeometry
	}
	f.frames <- frame
	return nil
}

func (*remoteDesktopTouchFixture) ResetInput(context.Context) error { return nil }

// TestRemoteDesktopTouchPrefetch 验证触摸不等查询往返、报旧坐标后重新读取。
func TestRemoteDesktopTouchPrefetch(t *testing.T) {
	for _, latency := range []time.Duration{0, 150 * time.Millisecond} {
		t.Run(fmt.Sprintf("RTT %s", 2*latency), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			size := image.Pt(120, 80)
			base, err := memory.New(remoteDesktopSolidFrame(t, size, color.RGBA{A: 255}))
			require.NoError(t, err)
			defer base.Close()
			source := &remoteDesktopTouchFixture{Desktop: base, geometry: desktop.InputGeometry{Generation: 1, Size: size}, frames: make(chan desktop.TouchFrame, 16)}
			local, remote := net.Pipe()
			serverDone := make(chan struct{})
			go func() {
				defer close(serverDone)
				_ = session.NewServer(source, session.ServerConfig{TrustedStream: true, AllowInput: true}).ServeConn(ctx, newDesktopDelayedReplyConn(t, remote, latency))
			}()
			defer func() { _ = local.Close(); _ = remote.Close(); <-serverDone }()
			peer, err := session.Connect(ctx, newDesktopDelayedReplyConn(t, local, latency), session.ClientConfig{TrustedStream: true, Requested: session.FeatureFrames | session.FeatureInput | session.FeatureTouch})
			require.NoError(t, err)
			defer peer.Close()
			visual, err := peer.NextVisual(ctx)
			require.NoError(t, err)
			q := &remoteDesktopInputQueue{wake: make(chan struct{}, 1), digitizerWake: make(chan struct{}, 1)}
			queryDone := make(chan struct{})
			go func() { defer close(queryDone); q.runDigitizer(ctx, peer) }()
			defer func() { cancel(); <-queryDone }()
			before := source.queries.Load()
			q.presentTouchFrame(visual.Sequence())
			waitGeometry := func() {
				require.Eventually(t, func() bool {
					q.mu.Lock()
					defer q.mu.Unlock()
					return q.digitizer.Capabilities.MaxTouches == 2
				}, time.Second, 2*time.Millisecond)
			}
			waitGeometry()
			send := func(id uint64, phase desktop.ContactPhase, x int) {
				q.enqueue(remoteDesktopInput{Kind: "touch", TouchID: id, TouchPhase: phase, FrameSize: size, X: x})
				input, ok := q.next(ctx)
				require.True(t, ok)
				require.NoError(t, input.write(ctx, peer, q))
			}
			for id := uint64(1); id <= 2; id++ {
				started := time.Now()
				send(id, desktop.ContactDown, 20)
				require.Equal(t, desktop.ContactDown, waitBrowserValue(t, source.frames).Contacts[0].Phase)
				took := time.Since(started)
				t.Logf("按下到宿主收到：%s", took)
				require.Less(t, took, latency+120*time.Millisecond)
				send(id, desktop.ContactUp, 30)
				require.Equal(t, image.Pt(20, 0), waitBrowserValue(t, source.frames).Contacts[0].Position)
			}
			require.Equal(t, before+1, source.queries.Load())
			for id := uint64(3); id <= 4; id++ {
				send(id, desktop.ContactDown, int(id)*10)
				require.Equal(t, desktop.ContactDown, waitBrowserValue(t, source.frames).Contacts[0].Phase)
			}
			source.reject.Store(true)
			send(3, desktop.ContactMove, 31)
			require.ErrorIs(t, waitBrowserValue(t, peer.InputErrors()), desktop.ErrStaleInputGeometry)
			q.rejectTouchGeometry()
			input, ok := q.next(ctx)
			require.True(t, ok)
			require.NoError(t, input.write(ctx, peer, q))
			require.Equal(t, desktop.TouchFrame{Geometry: source.geometry, Contacts: []desktop.TouchContact{
				{ID: 3, Phase: desktop.ContactCancel, Position: image.Pt(31, 0)},
				{ID: 4, Phase: desktop.ContactCancel, Position: image.Pt(40, 0)},
			}}, waitBrowserValue(t, source.frames))
			waitGeometry()
			send(5, desktop.ContactDown, 60)
			require.Equal(t, image.Pt(60, 0), waitBrowserValue(t, source.frames).Contacts[0].Position)
			require.Equal(t, before+2, source.queries.Load())
		})
	}
}

// TestRemoteDesktopInputPipeline 检查经过 100 ms RTT 的真实 Session 不逐键等回执。
func TestRemoteDesktopInputPipeline(t *testing.T) {
	for _, tt := range []struct {
		name    string
		latency time.Duration
	}{{"100ms RTT", 100 * time.Millisecond}} {
		t.Run(tt.name, func(t *testing.T) {
			d, tab, client, window := newRemoteDesktopTestWindow(t)
			capture := newRemoteDesktopTestSource(t)
			stopped := startRemoteDesktopTestSession(t, client, capture, func(conn net.Conn) net.Conn {
				return newDesktopDelayedReplyConn(t, conn, tt.latency)
			})
			for !tab.attached {
				waitBrowserValue(t, window.updates)()
			}
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			const events = 200
			received := make(chan time.Time, 1)
			go func() {
				for i := range events {
					expected := desktop.Event{Kind: desktop.Key, Keysym: uint32('a' + (i/2)%26), Down: i%2 == 0}
					if i%20 == 18 || i%20 == 19 {
						expected = desktop.Event{Kind: desktop.Pointer, Position: image.Pt(i/20, 3), Buttons: uint8(1 - i%2)}
					}
					select {
					case got := <-capture.Events():
						if got != expected {
							t.Errorf("input %d = %+v, want %+v", i, got, expected)
						}
					case <-ctx.Done():
						return
					}
				}
				received <- time.Now()
			}()
			// 1. 每 25 ms 交一条输入，末尾同时覆盖按下和松开的鼠标按钮。
			start := time.Now()
			for i := range events {
				deadline := start.Add(time.Duration(i) * 25 * time.Millisecond)
				if delay := time.Until(deadline); delay > 0 {
					time.Sleep(delay)
				}
				if i%20 == 18 || i%20 == 19 {
					tab.sendInput(remoteDesktopInput{Kind: "mouse", X: i / 20, Y: 3, Buttons: uint8(1 - i%2)})
				} else {
					tab.sendInput(remoteDesktopInput{Kind: "key", Key: string(rune('a' + (i/2)%26)), Down: i%2 == 0})
				}
			}
			// 2. 离开标签也不能丢掉队列中最后的松键。
			d.closePaneTab(d.workspace, d.workspace.selectedPane, 1)
			select {
			case finished := <-received:
				require.LessOrEqual(t, finished.Sub(start.Add((events-1)*25*time.Millisecond)), 300*time.Millisecond)
			case <-ctx.Done():
				t.Fatal("没有按时收到 200 个事件")
			}
			waitBrowserValue(t, stopped)
		})
	}
}

// desktopDelayedReplyConn 按发送时间延迟服务端写入，不串行叠加延迟。
type desktopDelayedReplyConn struct {
	net.Conn
	ctx     context.Context
	latency time.Duration
	writes  chan desktopTimedWrite
}

type desktopTimedWrite struct {
	due  time.Time
	data []byte
}

func newDesktopDelayedReplyConn(t *testing.T, conn net.Conn, latency time.Duration) *desktopDelayedReplyConn {
	t.Helper()
	// 1. 排队保存服务端回包，逐个在到期时写入。
	ctx, cancel := context.WithCancel(t.Context())
	c := &desktopDelayedReplyConn{Conn: conn, ctx: ctx, latency: latency, writes: make(chan desktopTimedWrite, 256)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case w := <-c.writes:
				timer := time.NewTimer(time.Until(w.due))
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					return
				}
				if _, err := conn.Write(w.data); err != nil {
					return
				}
			}
		}
	}()
	t.Cleanup(func() { cancel(); _ = conn.Close(); <-done })
	return c
}

func (c *desktopDelayedReplyConn) Write(p []byte) (int, error) {
	// 1. 复制回包，交给延迟发送任务。
	select {
	case c.writes <- desktopTimedWrite{due: time.Now().Add(c.latency), data: append([]byte(nil), p...)}:
		return len(p), nil
	case <-c.ctx.Done():
		return 0, c.ctx.Err()
	}
}

// TestRemoteDesktopInput 检查剪贴板的写入顺序、去重和当场拒绝。
func TestRemoteDesktopInput(t *testing.T) {
	var imageBytes bytes.Buffer
	require.NoError(t, png.Encode(&imageBytes, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	for _, tc := range []struct {
		name, localText, remoteText                    string
		reject, inputRejected                          bool
		text, notice                                   string
		localImage, remoteImage, large, file, readOnly bool
		button, unreadableImage, mobile                bool
		want                                           []string
	}{
		{name: "本机新文字", localText: "local", want: []string{"clip:local", "v:true", "v:false", "a:true"}},
		{name: "已同步的远端文字", remoteText: "remote", want: []string{"v:true", "v:false", "a:true"}},
		{name: "按钮没有内容", button: true, notice: "desktop.clipboardReadFailed", want: []string{"a:true"}},
		{name: "快捷键读不到声明过的图片", unreadableImage: true, localText: "caption", notice: "desktop.clipboardReadFailed", want: []string{"a:true"}},
		{name: "本机没有文字", want: []string{"v:true", "v:false", "a:true"}},
		{name: "剪贴板拒绝", localText: "local", reject: true, notice: "desktop.clipboardRejected", want: []string{"clip:local", "a:true"}},
		{name: "图片", localImage: true, want: []string{"clip:", "v:true", "v:false", "a:true"}},
		{name: "图片和文字", localImage: true, localText: "local", want: []string{"clip:local", "v:true", "v:false", "a:true"}},
		{name: "图片拒绝不发送 V", localImage: true, reject: true, notice: "desktop.clipboardImageSendFailed", want: []string{"clip:", "a:true"}},
		{name: "远端图片和文字不回传", remoteImage: true, remoteText: "remote", want: []string{"v:true", "v:false", "a:true"}},
		{name: "手机原样粘贴不覆盖远端图文", mobile: true, button: true, remoteImage: true, remoteText: "caption", want: []string{"￣:true", "v:true", "v:false", "￣:false", "a:true"}},
		{name: "图片过大", large: true, notice: "desktop.clipboardImageTooLarge", want: []string{"a:true"}},
		{name: "文件", file: true, notice: "desktop.clipboardFilesUnsupported", want: []string{"a:true"}},
		{name: "只读", localImage: true, readOnly: true},
		{name: "同步输入拒绝", text: strings.Repeat("x", session.MaxControlBytes+1), inputRejected: true, want: []string{"a:true"}},
		{name: "异步输入拒绝", text: "reject", inputRejected: true, want: []string{"a:true"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 连接真实 Session 并把焦点留在桌面画面，远端通知可更新本机剪贴板。
			d, tab, client, window := newRemoteDesktopTestWindow(t)
			tab.mobileKeyboard = tc.mobile
			capture := &remoteDesktopClipboardTestSource{Desktop: newRemoteDesktopTestSource(t), remoteText: tc.remoteText, operations: make(chan string, 8)}
			capture.reject.Store(tc.reject)
			if tc.remoteImage {
				capture.remotePNG = imageBytes.Bytes()
			}
			startRemoteDesktopTestVisualSession(t, client, capture, nil, session.ServerConfig{TrustedStream: true, AllowInput: true, AllowClipboard: true})
			for !tab.attached {
				waitBrowserValue(t, window.updates)()
			}
			tester := ui.NewTester(func() { d.themed(func() { d.remoteDesktopView(tab) }) }, 520, 400)
			defer tester.Close()
			require.NoError(t, tester.Focus(fmt.Sprintf(d.t("desktop.canvas"), tab.executorID)))
			for !tc.mobile && tc.remoteText != "" && tab.clipboard.Text() != tc.remoteText {
				waitBrowserValue(t, window.updates)()
			}
			if tc.remoteImage {
				for {
					if data, err := tab.clipboard.Data(transfer.PNG).Read(transfer.PNG); err == nil {
						require.Equal(t, imageBytes.Bytes(), data)
						break
					}
					waitBrowserValue(t, window.updates)()
				}
				if tc.mobile {
					require.Empty(t, tab.clipboard.Text())
				}
			}
			var reps []transfer.Representation
			if tc.localText != "" {
				reps = append(reps, transfer.Bytes(transfer.Text, []byte(tc.localText)))
			}
			if tc.localImage {
				reps = append(reps, transfer.Bytes(transfer.PNG, imageBytes.Bytes()))
			}
			if tc.large {
				reps = append(reps, transfer.Bytes(transfer.PNG, make([]byte, desktop.MaxClipboardBytes+1)))
			}
			if tc.unreadableImage {
				reps = append(reps, transfer.Bytes(transfer.PNG, nil))
			}
			if tc.file {
				file := filepath.Join(t.TempDir(), "document.txt")
				require.NoError(t, os.WriteFile(file, []byte("not an image"), 0600))
				data, err := transfer.FileData(file)
				require.NoError(t, err)
				tab.clipboard.SetData(data)
				files, err := tab.clipboard.Data(transfer.FileList).Files()
				require.NoError(t, err)
				require.Equal(t, []string{file}, files)
			} else if len(reps) > 0 {
				tab.clipboard.SetData(transfer.New(transfer.NewItem(reps...)))
			}
			if tc.readOnly {
				tab.readOnly.Set(true)
			}
			// 2. 在前一条操作后提交一个普通键，检查失败不会改变后续输入。
			if tc.text != "" {
				tab.sendInput(remoteDesktopInput{Kind: "text", Text: tc.text})
			} else if tc.button {
				tab.keyboardFocused.Set(true)
				tab.pasteRemoteDesktop("v", true)
			} else {
				tab.handleRemoteKey(ui.KeyEvent{Key: ui.KeyV, Code: ui.CodeKeyV, Mods: ui.Ctrl}, false)
			}
			tab.sendInput(remoteDesktopInput{Kind: "key", Key: "a", Down: true})
			for _, want := range tc.want {
				require.Equal(t, want, waitBrowserValue(t, capture.operations))
			}
			if tc.notice != "" {
				for len(d.pendingToasts) == 0 {
					waitBrowserValue(t, window.updates)()
				}
				require.Equal(t, d.t(tc.notice), d.pendingToasts[0].Title)
			}
			if tc.readOnly {
				select {
				case op := <-capture.operations:
					t.Fatalf("只读发出了 %s", op)
				case <-time.After(25 * time.Millisecond):
				}
			}
			if tc.inputRejected {
				for len(d.pendingToasts) == 0 {
					waitBrowserValue(t, window.updates)()
				}
				require.Equal(t, fmt.Sprintf(d.t("desktop.inputRejected"), tab.executorID), d.pendingToasts[0].Title)
				require.NotNil(t, tab.sendQueue)
			}
		})
	}
}

// TestRemoteDesktopPasteConfirmation 检查真实 GDS1 回执前后的按键顺序。
func TestRemoteDesktopPasteConfirmation(t *testing.T) {
	var pngBytes bytes.Buffer
	require.NoError(t, png.Encode(&pngBytes, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	ctrlUp := fmt.Sprintf("%c:false", 0xffe3)
	for _, tt := range []struct {
		name string
		act  func(*Desktop, *remoteDesktopTab, *ui.Tester)
		want []string
	}{
		{"松键不取消", func(_ *Desktop, tab *remoteDesktopTab, _ *ui.Tester) {
			tab.handleRemoteKey(ui.KeyEvent{Code: ui.CodeControlLeft}, true)
		}, []string{"v:true", "v:false", ctrlUp, "a:true"}},
		{"实际失焦", func(_ *Desktop, _ *remoteDesktopTab, tester *ui.Tester) { tester.SetFocused(false) }, []string{ctrlUp}},
		{"只读保留已排队松键", func(_ *Desktop, tab *remoteDesktopTab, _ *ui.Tester) {
			tab.handleRemoteKey(ui.KeyEvent{Code: ui.CodeControlLeft}, true)
			tab.setReadOnly(true)
		}, []string{ctrlUp}},
		{"隐藏标签", func(d *Desktop, tab *remoteDesktopTab, _ *ui.Tester) { d.hideRemoteDesktop(tab) }, []string{ctrlUp}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, tab, client, window := newRemoteDesktopTestWindow(t)
			ack := make(chan struct{})
			src := &remoteDesktopClipboardTestSource{Desktop: newRemoteDesktopTestSource(t), operations: make(chan string, 16), ack: ack}
			startRemoteDesktopTestVisualSession(t, client, src, nil, session.ServerConfig{TrustedStream: true, AllowInput: true, AllowClipboard: true})
			for !tab.attached {
				waitBrowserValue(t, window.updates)()
			}
			tester := ui.NewTester(func() { d.themed(func() { d.remoteDesktopView(tab) }) }, 520, 400)
			defer tester.Close()
			require.NoError(t, tester.Focus(fmt.Sprintf(d.t("desktop.canvas"), tab.executorID)))
			tab.clipboard.SetData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngBytes.Bytes()))))
			ctrl := ui.KeyEvent{Code: ui.CodeControlLeft, Mods: ui.Ctrl}
			tab.handleRemoteKey(ctrl, false)
			tab.handleRemoteKey(ui.KeyEvent{Key: ui.KeyV, Code: ui.CodeKeyV, Mods: ui.Ctrl}, false)
			require.Equal(t, fmt.Sprintf("%c:true", 0xffe3), waitBrowserValue(t, src.operations))
			require.Equal(t, "clip:", waitBrowserValue(t, src.operations))
			if tt.name != "松键不取消" {
				tab.sendInput(remoteDesktopInput{Kind: "key", Key: "a", Down: true})
			}
			tt.act(d, tab, tester)
			if tt.name == "松键不取消" {
				tab.sendInput(remoteDesktopInput{Kind: "key", Key: "a", Down: true})
			}
			close(ack)
			for _, want := range tt.want {
				require.Equal(t, want, waitBrowserValue(t, src.operations))
			}
			select {
			case op := <-src.operations:
				t.Fatalf("unexpected input after acknowledgement: %s", op)
			case <-time.After(20 * time.Millisecond):
			}
		})
	}
}

// remoteDesktopClipboardTestSource 按到达远端的顺序记录剪贴板和按键。
type remoteDesktopClipboardTestSource struct {
	*memory.Desktop
	remoteText string
	remotePNG  []byte
	reject     atomic.Bool
	operations chan string
	ack        <-chan struct{}
}

func (d *remoteDesktopClipboardTestSource) ClipboardSnapshot(context.Context) (desktop.ClipboardSnapshot, <-chan struct{}, error) {
	return desktop.ClipboardSnapshot{Sequence: 1, Content: desktop.ClipboardContent{Text: d.remoteText, PNG: d.remotePNG}}, nil, nil
}
func (d *remoteDesktopClipboardTestSource) SetClipboard(ctx context.Context, content desktop.ClipboardContent) error {
	d.operations <- "clip:" + content.Text
	if d.ack != nil {
		select {
		case <-d.ack:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if d.reject.Load() {
		return desktop.ErrInvalidClipboard
	}
	return nil
}
func (d *remoteDesktopClipboardTestSource) Input(_ context.Context, event desktop.Event) error {
	d.operations <- fmt.Sprintf("%c:%t", event.Keysym, event.Down)
	return nil
}

func (d *remoteDesktopClipboardTestSource) TypeText(context.Context, string) error {
	// 1. 由远端拒绝文字，普通键照常记录。
	return desktop.ErrUnsupportedInput
}

// TestRemoteDesktopKeysym 验证键名到 X keysym 的换算。
func TestRemoteDesktopKeysym(t *testing.T) {
	// 1. 核对面板键名经过 Session 发送时使用的 X keysym。
	tests := []struct {
		key    string
		keysym uint32
		ok     bool
	}{
		{key: "Enter", keysym: 0xff0d, ok: true},
		{key: "Escape", keysym: 0xff1b, ok: true},
		{key: "Tab", keysym: 0xff09, ok: true},
		{key: "Backspace", keysym: 0xff08, ok: true},
		{key: "Delete", keysym: 0xffff, ok: true},
		{key: "Insert", keysym: 0xff63, ok: true},
		{key: "Home", keysym: 0xff50, ok: true},
		{key: "End", keysym: 0xff57, ok: true},
		{key: "PageUp", keysym: 0xff55, ok: true},
		{key: "PageDown", keysym: 0xff56, ok: true},
		{key: "ArrowLeft", keysym: 0xff51, ok: true},
		{key: "ArrowUp", keysym: 0xff52, ok: true},
		{key: "ArrowRight", keysym: 0xff53, ok: true},
		{key: "ArrowDown", keysym: 0xff54, ok: true},
		{key: "F1", keysym: 0xffbe, ok: true},
		{key: "F12", keysym: 0xffc9, ok: true},
		{key: "Shift", keysym: 0xffe1, ok: true},
		{key: "Control", keysym: 0xffe3, ok: true},
		{key: "Alt", keysym: 0xffe9, ok: true},
		{key: "Meta", keysym: 0xffeb, ok: true},
		{key: "c", keysym: 'c', ok: true},
		{key: " ", keysym: 0x20, ok: true},
		{key: "é", keysym: 0xe9, ok: true},
		{key: "你", keysym: 0x01004f60, ok: true},
		{key: "F13"},
		{key: "CapsLock"},
		{key: "ab"},
		{key: "\x01"},
		{key: ""},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			keysym, ok := getKeysym(tt.key)
			if keysym != tt.keysym || ok != tt.ok {
				t.Fatalf("getKeysym(%q) = %#x, %v; want %#x, %v", tt.key, keysym, ok, tt.keysym, tt.ok)
			}
		})
	}
}

// TestRemoteDesktopTouchpad 检查触摸板手势发送的远端操作和缩放结果。
func TestRemoteDesktopTouchpad(t *testing.T) {
	type step struct {
		id    uint64
		phase ui.TouchPhase
		x, y  float32
		ms    time.Duration
	}
	begin, move, end, cancel := ui.TouchBegan, ui.TouchMoved, ui.TouchEnded, ui.TouchCanceled
	click := func(button uint8) []remoteDesktopInput {
		return []remoteDesktopInput{{Kind: "mouse", X: 80, Y: 90, Buttons: button}, {Kind: "mouse", X: 80, Y: 90}}
	}
	drag := []step{{1, move, 52, 80, 550}}
	for _, tc := range []struct {
		name      string
		steps     []step
		interrupt string
		mods      ui.Modifiers
		readOnly  bool
		want      []remoteDesktopInput
		zoom      float32
	}{
		{name: "滑动不点击", steps: []step{{1, move, 50, 80, 20}, {1, move, 50.2, 80, 40}, {1, move, 50.4, 80, 60}, {1, move, 50.6, 80, 80}, {1, end, 50.6, 80, 90}}, want: []remoteDesktopInput{{Kind: "mouse", X: 96, Y: 90}}},
		{name: "光标处轻点", steps: []step{{1, end, 40, 80, 100}}, want: click(1)},
		{name: "长按松手点右键", steps: []step{{1, end, 40, 80, 500}}, want: click(4)},
		{name: "修饰键加点击", mods: ui.Ctrl, want: append([]remoteDesktopInput{{Kind: "key", Key: "Control", Down: true}}, append(click(1), remoteDesktopInput{Kind: "key", Key: "Control"})...), steps: []step{{1, end, 40, 80, 100}}},
		{name: "拖拽松手", steps: append(slices.Clone(drag), step{1, end, 52, 80, 650}), interrupt: "drag"},
		{name: "拖拽取消", steps: append(slices.Clone(drag), step{1, cancel, 52, 80, 650}), interrupt: "drag"},
		{name: "切换模式松键", steps: drag, interrupt: "mode"},
		{name: "失焦松键", steps: drag, interrupt: "blur"},
		{name: "开启只读松键", steps: drag, interrupt: "readonly"},
		{name: "第二指加入松键", steps: append(slices.Clone(drag), step{2, begin, 80, 80, 630}, step{1, cancel, 52, 80, 650}), interrupt: "drag"},
		{name: "双指轻点只点右键", steps: []step{{2, begin, 80, 80, 30}, {1, end, 40, 80, 70}, {2, end, 80, 80, 90}}, want: click(4)},
		{name: "沿两指连线同向滚动", steps: []step{{2, begin, 80, 80, 10}, {2, move, 98, 80, 20}, {1, move, 58, 80, 21}, {2, move, 124, 80, 30}, {1, move, 84, 80, 31}, {1, end, 84, 80, 60}, {2, end, 124, 80, 61}}, want: []remoteDesktopInput{{Kind: "mouse", X: 80, Y: 90, WheelX: -1}}},
		{name: "垂直两指连线同向滚动", steps: []step{{2, begin, 80, 80, 10}, {1, move, 40, 64, 20}, {2, move, 80, 64, 21}, {1, move, 40, 36, 30}, {2, move, 80, 36, 31}, {1, end, 40, 36, 60}, {2, end, 80, 36, 61}}, want: []remoteDesktopInput{{Kind: "mouse", X: 80, Y: 90, WheelY: 1}}},
		{name: "双指依次上滑二十五点", steps: []step{{2, begin, 40, 120, 10}, {1, move, 40, 55, 20}, {2, move, 40, 95, 35}, {1, move, 40, 30, 45}, {2, move, 40, 70, 55}, {1, end, 40, 30, 60}, {2, end, 40, 70, 65}}, want: []remoteDesktopInput{{Kind: "mouse", X: 80, Y: 90, WheelY: 1}}},
		{name: "快速同向上滑只发滚轮", steps: []step{{2, begin, 40, 120, 10}, {1, move, 40, 0, 100}, {2, move, 40, 40, 116}, {1, end, 40, 0, 130}, {2, end, 40, 40, 130}}, want: []remoteDesktopInput{{Kind: "mouse", X: 80, Y: 90, WheelY: 2}}},
		{name: "大幅移动后立即松手不误点", steps: []step{{2, begin, 80, 80, 10}, {2, move, 120, 80, 80}, {2, end, 120, 80, 95}, {1, end, 40, 80, 99}}},
		{name: "单指锚定时先不缩放", steps: []step{{2, begin, 80, 80, 10}, {2, move, 96, 80, 20}, {1, cancel, 40, 80, 60}, {2, end, 96, 80, 61}}},
		{name: "移动后加第二指不误点", steps: []step{{1, move, 50, 80, 20}, {2, begin, 80, 80, 30}, {1, end, 50, 80, 60}, {2, end, 80, 80, 61}}, want: []remoteDesktopInput{{Kind: "mouse", X: 95, Y: 90}}},
		{name: "移动后加第二指仍可滚动", steps: []step{{1, move, 50, 80, 20}, {2, begin, 80, 80, 30}, {1, move, 50, 36, 40}, {2, move, 80, 36, 41}, {1, end, 50, 36, 60}, {2, end, 80, 36, 61}}, want: []remoteDesktopInput{{Kind: "mouse", X: 95, Y: 90}, {Kind: "mouse", X: 95, Y: 90, WheelY: 1}}},
		{name: "双指同向滚动且加宽不再缩放", steps: []step{{2, begin, 80, 80, 30}, {1, move, 40, 30, 60}, {2, move, 80, 30, 70}, {2, move, 130, 30, 80}, {1, end, 40, 30, 100}, {2, end, 130, 30, 120}}, want: []remoteDesktopInput{{Kind: "mouse", X: 80, Y: 90, WheelY: 1}}},
		{name: "双指缩放后同向移动不滚动", steps: []step{{2, begin, 80, 80, 30}, {2, move, 100, 80, 60}, {2, move, 120, 80, 110}, {1, move, 40, 30, 120}, {2, move, 120, 30, 130}, {2, end, 120, 30, 140}, {1, move, 10, 30, 150}, {1, end, 10, 30, 160}}, zoom: 2},
		{name: "只读单指不动光标，双指仍放大", readOnly: true, steps: []step{{1, move, 80, 80, 30}, {1, end, 80, 80, 40}, {1, begin, 40, 80, 50}, {2, begin, 80, 80, 60}, {2, move, 120, 80, 80}, {2, end, 120, 80, 90}, {1, end, 40, 80, 100}}, zoom: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 远端光标与触点不在同一位置。
			d := testDesktop()
			pointer := image.Pt(80, 90)
			tab := &remoteDesktopTab{touchpad: true, pointer: &pointer, screen: image.Rect(0, 0, 200, 200), viewSize: ui.Size{Width: 200, Height: 200}, zoom: 1, sendQueue: &remoteDesktopInputQueue{wake: make(chan struct{}, 1)}}
			tab.setReadOnly(tc.readOnly)
			tab.keyboardModifiers.Set(tc.mods)
			if tc.interrupt != "" {
				tab.keyboardModifiers.Set(ui.Shift)
			}
			var c *ui.Context
			tt := ui.NewTester(func() { c = ui.Current(); ui.Box() }, 200, 200)
			defer tt.Close()
			start := tt.Now()
			tab.handleRemoteTouch(c, ui.Touch{ID: 1, X: 40, Y: 80, Phase: begin}, start)
			for _, e := range tc.steps {
				tab.handleRemoteTouch(c, ui.Touch{ID: e.id, X: e.x, Y: e.y, Phase: e.phase}, start.Add(e.ms*time.Millisecond))
			}
			// 2. 中断与正常松手都在原鼠标位置松键。
			want := tc.want
			if tc.interrupt != "" {
				switch tc.interrupt {
				case "mode":
					d.setRemoteDesktopTouchpad(tab, false)
				case "blur":
					tab.releaseInputs()
				case "readonly":
					tab.setReadOnly(true)
				}
				want = []remoteDesktopInput{{Kind: "key", Key: "Shift", Down: true}, {Kind: "mouse", X: 80, Y: 90, Buttons: 1}, {Kind: "mouse", X: 98, Y: 90, Buttons: 1}, {Kind: "mouse", X: 98, Y: 90}, {Kind: "key", Key: "Shift"}}
			}
			tt.Advance(201 * time.Millisecond)
			assertRemoteDesktopInputs(t, tab.sendQueue, want)
			require.Equal(t, max(float32(1), tc.zoom), tab.zoom)
			if tc.readOnly {
				require.Equal(t, pointer, tab.getTouchpadPixel())
			}
		})
	}
}

// TestRemoteDesktopTouchpadNextTap 检查下次轻点的位置不被迟到的远端坐标覆盖。
func TestRemoteDesktopTouchpadNextTap(t *testing.T) {
	for _, tc := range []struct {
		name      string
		interrupt func(*remoteDesktopTab)
		want      image.Point
	}{
		{"迟到的旧坐标", nil, image.Pt(110, 90)},
		{"失焦", (*remoteDesktopTab).releaseInputs, image.Pt(110, 90)},
		{"切换只读再恢复", func(tab *remoteDesktopTab) { tab.setReadOnly(true); tab.setReadOnly(false) }, image.Pt(60, 70)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c *ui.Context
			tt := ui.NewTester(func() { c = ui.Current(); ui.Box() }, 200, 200)
			defer tt.Close()
			pointer := image.Pt(80, 90)
			tab := &remoteDesktopTab{touchpad: true, pointer: &pointer, screen: image.Rect(0, 0, 200, 200), viewSize: ui.Size{Width: 200, Height: 200}, zoom: 1, sendQueue: &remoteDesktopInputQueue{}}
			start := tt.Now()
			tab.handleRemoteTouch(c, ui.Touch{ID: 1, X: 40, Y: 80, Phase: ui.TouchBegan}, start)
			tab.handleRemoteTouch(c, ui.Touch{ID: 1, X: 60, Y: 80, Phase: ui.TouchMoved}, start.Add(20*time.Millisecond))
			tab.handleRemoteTouch(c, ui.Touch{ID: 1, X: 60, Y: 80, Phase: ui.TouchCanceled}, start.Add(40*time.Millisecond))
			late := image.Pt(60, 70)
			tab.pointer = &late
			if tc.interrupt != nil {
				tc.interrupt(tab)
			}
			tab.handleRemoteTouch(c, ui.Touch{ID: 2, X: 40, Y: 80, Phase: ui.TouchBegan}, start.Add(60*time.Millisecond))
			tab.handleRemoteTouch(c, ui.Touch{ID: 2, X: 40, Y: 80, Phase: ui.TouchEnded}, start.Add(80*time.Millisecond))
			tt.Advance(250 * time.Millisecond)
			assertRemoteDesktopInputs(t, tab.sendQueue, []remoteDesktopInput{
				{Kind: "mouse", X: 110, Y: 90},
				{Kind: "mouse", X: tc.want.X, Y: tc.want.Y, Buttons: 1},
				{Kind: "mouse", X: tc.want.X, Y: tc.want.Y},
			})
		})
	}
}

// TestRemoteDesktopTouchpadPan 检查光标居中、贴边以及图像窄轴的显示位置。
func TestRemoteDesktopTouchpadPan(t *testing.T) {
	for _, tc := range []struct {
		name    string
		screen  image.Rectangle
		cursor  ui.Point
		display ui.Point
	}{
		{"居中", image.Rect(0, 0, 200, 200), ui.Point{X: 80, Y: 110}, ui.Point{X: 100, Y: 100}},
		{"左上角", image.Rect(0, 0, 200, 200), ui.Point{}, ui.Point{}},
		{"右上角", image.Rect(0, 0, 200, 200), ui.Point{X: 199}, ui.Point{X: 198}},
		{"左下角", image.Rect(0, 0, 200, 200), ui.Point{Y: 199}, ui.Point{Y: 198}},
		{"右下角", image.Rect(0, 0, 200, 200), ui.Point{X: 199, Y: 199}, ui.Point{X: 198, Y: 198}},
		{"窄轴不动", image.Rect(0, 0, 80, 200), ui.Point{X: 0, Y: 70}, ui.Point{X: 20, Y: 100}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 对照画面上的光标位置。
			tab := remoteDesktopTab{touchpad: true, touchpadCursor: &tc.cursor, screen: tc.screen, viewSize: ui.Size{Width: 200, Height: 200}, zoom: 2}
			tab.centerTouchpadView()
			r := tab.getRemoteScreenRect(ui.Rect{W: 200, H: 200})
			require.InDelta(t, tc.display.X, r.X+tc.cursor.X*r.W/float32(tc.screen.Dx()), .001)
			require.InDelta(t, tc.display.Y, r.Y+tc.cursor.Y*r.H/float32(tc.screen.Dy()), .001)
		})
	}
}

// TestRemoteDesktopTapDrag 检查窗口时钟和远端输入队列上的连续点按。
func TestRemoteDesktopTapDrag(t *testing.T) {
	ui.TakeTurn(t)
	down, up := remoteDesktopInput{Kind: "mouse", X: 80, Y: 90, Buttons: 1}, remoteDesktopInput{Kind: "mouse", X: 80, Y: 90}
	drag, dragUp := remoteDesktopInput{Kind: "mouse", X: 98, Y: 90, Buttons: 1}, remoteDesktopInput{Kind: "mouse", X: 98, Y: 90}
	for _, tc := range []struct {
		name   string
		second time.Duration
		action string
		ctrl   bool
		want   []remoteDesktopInput
	}{
		{"单击", 0, "", false, []remoteDesktopInput{down, up}},
		{"双击", 100 * time.Millisecond, "tap", false, []remoteDesktopInput{down, up, down, up}},
		{"第二下拖动", 100 * time.Millisecond, "drag", false, []remoteDesktopInput{down, drag, dragUp}},
		{"第二下按住不触发右键", 100 * time.Millisecond, "hold", false, []remoteDesktopInput{down, up, down, up}},
		{"超过期限", 201 * time.Millisecond, "tap", false, []remoteDesktopInput{down, up, down, up}},
		{"第二下改双指", 100 * time.Millisecond, "pair", false, []remoteDesktopInput{down, up}},
		{"触摸取消", 100 * time.Millisecond, "cancel", false, []remoteDesktopInput{down, up}},
		{"断开", 0, "disconnect", false, []remoteDesktopInput{down, up}},
		{"切模式", 100 * time.Millisecond, "mode", false, []remoteDesktopInput{down, up}},
		{"转只读", 0, "readonly", false, []remoteDesktopInput{down, up}},
		{"待发松开先于辅助键", 0, "key", false, []remoteDesktopInput{down, up, {Kind: "key", Key: "Enter", Down: true}, {Kind: "key", Key: "Enter"}}},
		{"Ctrl 持续到拖动结束", 100 * time.Millisecond, "drag", true, []remoteDesktopInput{{Kind: "key", Key: "Control", Down: true}, down, drag, dragUp, {Kind: "key", Key: "Control"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 模拟画面上的连续点按并核对第一下立即按住左键。
			d := testDesktop()
			pointer := image.Pt(80, 90)
			q := &remoteDesktopInputQueue{wake: make(chan struct{}, 1), done: make(chan struct{})}
			tab := &remoteDesktopTab{workspace: d.workspace, attached: true, touchpad: true, pointer: &pointer, screen: image.Rect(0, 0, 200, 200), sendQueue: q, cancelSession: func() {}}
			for i := range tc.want {
				if tc.want[i].Kind == "mouse" {
					tc.want[i].FrameSize = image.Pt(200, 200)
				}
			}
			tt := ui.NewTester(func() { d.themed(func() { d.remoteDesktopView(tab) }) }, 200, 200)
			defer tt.Close()
			if tc.ctrl {
				tab.keyboardModifiers.Set(ui.Ctrl)
			}
			touch := func(id uint64, phase ui.TouchPhase, x float32) { tt.Touch(id, phase, ui.Point{X: x, Y: 80}) }
			touch(1, ui.TouchBegan, 40)
			touch(1, ui.TouchEnded, 40)
			first := 1
			if tc.ctrl {
				first = 2
			}
			require.Equal(t, tc.want[:first], q.inputs)
			if tc.second > 0 {
				tt.Advance(tc.second)
				touch(1, ui.TouchBegan, 40)
			}
			// 2. 松手、发键或中断后检查输入顺序。
			switch tc.action {
			case "tap":
				touch(1, ui.TouchEnded, 40)
			case "hold":
				tt.Advance(time.Second)
				require.Equal(t, tc.want[:first], q.inputs)
				touch(1, ui.TouchEnded, 40)
			case "drag":
				touch(1, ui.TouchMoved, 52)
				touch(1, ui.TouchEnded, 52)
			case "pair":
				touch(2, ui.TouchBegan, 85)
				require.Equal(t, tc.want, remoteDesktopInputValues(q.inputs))
				touch(1, ui.TouchEnded, 40)
				touch(2, ui.TouchEnded, 85)
			case "cancel":
				touch(1, ui.TouchCanceled, 40)
			case "disconnect":
				d.ctx = t.Context()
				close(q.done)
				d.hideRemoteDesktop(tab)
				d.tasks.Wait()
				require.Equal(t, tc.want, remoteDesktopInputValues(q.inputs))
			case "readonly":
				tab.setReadOnly(true)
				require.Equal(t, tc.want, remoteDesktopInputValues(q.inputs))
			case "mode":
				d.setRemoteDesktopTouchpad(tab, false)
				require.Equal(t, tc.want, remoteDesktopInputValues(q.inputs))
			case "key":
				tab.sendRemoteDesktopKeyboardKey("Enter")
				require.Equal(t, tc.want, remoteDesktopInputValues(q.inputs))
			}
			tt.Advance(201 * time.Millisecond)
			assertRemoteDesktopInputs(t, q, tc.want)
		})
	}
}
