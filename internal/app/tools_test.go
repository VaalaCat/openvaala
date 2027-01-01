package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
)

// TestProcessGroupToolImages 检查配对和未配对的结果均可从收起的过程组预览图片。
func TestProcessGroupToolImages(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name, groupTitle, memberTitle string
		paired                        bool
	}{
		{"paired", "执行 1 次工具", "读取", true},
		{"orphan", "工具结果（调用在更早的记录里）", "工具结果（调用在更早的记录里）", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			preview := &defs.ImageContent{DataURL: "data:image/png;base64,fixture", Alt: "tool image preview"}
			d.images[imageResourceKey{url: preview.DataURL}] = &imageResource{Source: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 16, 16)))}
			if tt.paired {
				d.getSelectedSessionTab().items = append(d.getSelectedSessionTab().items, viewItem{Item: &defs.Item{ID: "call", TurnID: "turn", Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: "call", Name: "read_file"}}})
			}
			d.getSelectedSessionTab().items = append(d.getSelectedSessionTab().items, viewItem{Item: &defs.Item{ID: "result", TurnID: "turn", Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: "call", Images: []*defs.ImageContent{nil, preview}}}})
			rows, results := buildMessageRows(d.getSelectedSessionTab().items, nil, d.preferences.ProcessAggregation, false)
			if got := getProcessGroupImages(rows[0].ProcessGroupIndexes, d.getSelectedSessionTab().items, results); !slices.Equal(got, []*defs.ImageContent{preview}) {
				t.Fatalf("group images = %v", got)
			}
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(d.getSelectedSessionTab(), nil) })
			}, 640, 600)
			imageBounds, visible := tester.Find(preview.Alt)
			if !visible || imageBounds.W <= 0 || imageBounds.H <= 0 || tt.paired && tester.HasText(tt.memberTitle) {
				t.Fatalf("collapsed group image=%+v visible=%v texts=%q", imageBounds, visible, tester.Texts())
			}
			tester.ClickAt(ui.Point{X: imageBounds.X + imageBounds.W/2, Y: imageBounds.Y + imageBounds.H/2})
			if !d.imagePreviewOpen || d.imagePreviewImages[d.imagePreviewIndex].source != preview.DataURL {
				t.Fatal("thumbnail did not open the original image")
			}
			if err := tester.Click(tt.groupTitle); err != nil {
				t.Fatal(err)
			}
			tester.Advance(300 * time.Millisecond)
			if _, visible := tester.Find(preview.Alt); visible || !tester.HasText(tt.memberTitle) {
				t.Fatalf("expanded group did not replace thumbnail with its item: %q", tester.Texts())
			}
			if tt.paired {
				if err := tester.Click(tt.memberTitle); err != nil {
					t.Fatal(err)
				}
			} else {
				// 组标题和未配对条目同名，点击组头下方的展开按钮。
				nodes := tester.AccessAll()
				index := slices.IndexFunc(nodes, func(node ui.AccessInfo) bool {
					return node.Name == tt.memberTitle && node.Focusable && !node.Expanded
				})
				if index < 0 {
					t.Fatal("找不到组内工具结果的展开按钮", nodes)
				}
				tester.ClickAt(nodes[index].Bounds.Center())
			}
			tester.Advance(300 * time.Millisecond)
			if _, visible := tester.Find(preview.Alt); !visible {
				t.Fatal("image unavailable in expanded tool details")
			}
			if err := tester.Click(tt.groupTitle); err != nil {
				t.Fatal(err)
			}
			tester.Advance(300 * time.Millisecond)
			if _, visible := tester.Find(preview.Alt); !visible || tt.paired && tester.HasText(tt.memberTitle) {
				t.Fatalf("re-collapsed group lost preview: %q", tester.Texts())
			}
		})
	}
}

// TestToolImagesLoadAsynchronously 检查工具图片解码回调更新当前显示的缩略图。
func TestToolImagesLoadAsynchronously(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name          string
		expand, touch bool
	}{
		{name: "collapsed-process-group"},
		{name: "expanded-tool-content", expand: true},
		{name: "touch-collapsed-process-group", touch: true},
		{name: "touch-expanded-tool-content", expand: true, touch: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 1. 打开包含两张 PNG 和一张损坏图片的工具结果，先保留加载占位。
			d := testDesktop()
			if tt.touch {
				d.mobilePlatform = new(true)
				d.preferences.Style = "floating"
				openIdleConversation(d, "")
			}
			window := &testUpdateWindow{updates: make(chan func(), 8)}
			d.window = window
			defer d.tasks.Wait()
			tab := d.getSelectedSessionTab()
			images := []*defs.ImageContent{{Alt: "First tool image"}, {Alt: "Second tool image"}}
			const imageWidth, imageHeight, widthStep = 720, 1440, 9
			for i, toolImage := range images {
				var pngData bytes.Buffer
				bitmap := image.NewPaletted(image.Rect(0, 0, imageWidth+i*widthStep, imageHeight), color.Palette{color.Black})
				if err := png.Encode(&pngData, bitmap); err != nil {
					t.Fatal(err)
				}
				toolImage.DataURL = "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngData.Bytes())
			}
			resultImages := append(slices.Clone(images), &defs.ImageContent{DataURL: "data:image/png;base64,bm90IGEgcG5n", Alt: "Damaged tool image"})
			tab.items = append(tab.items,
				viewItem{Item: &defs.Item{ID: "call", TurnID: "turn", Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: "call", Name: "read_file", Arguments: `{"path":"example.png"}`}}},
				viewItem{Item: &defs.Item{ID: "result", TurnID: "turn", Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: "call", Images: resultImages}}},
			)
			view := func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { d.itemsView(tab, nil) })
			}
			width, height := float32(640), float32(800)
			if tt.touch {
				view, width, height = d.view, 390, 844
			}
			tester := ui.NewTester(view, width, height)
			defer tester.Close()
			tap := func(at ui.Point) {
				tester.FingerDown(at)
				tester.FingerUp(at)
			}
			tapLabel := func(label string) {
				t.Helper()
				bounds, visible := tester.Find(label)
				if !visible {
					t.Fatalf("cannot tap %q; texts=%q", label, tester.Texts())
				}
				tap(bounds.Center())
			}
			if tt.expand {
				for _, label := range []string{"执行 1 次工具", "读取"} {
					if tt.touch {
						tapLabel(label)
					} else if err := tester.Click(label); err != nil {
						t.Fatal(err)
					}
					tester.Advance(300 * time.Millisecond)
				}
			}
			assertLoadingCount := func(want int) {
				t.Helper()
				texts := tester.Texts()
				count := 0
				for _, text := range texts {
					if text == "Loading image…" {
						count++
					}
				}
				if count != want {
					t.Fatalf("loading placeholders = %d, want %d; texts=%q", count, want, texts)
				}
			}
			assertLoadingCount(len(resultImages))

			// 2. 逐个执行解码回调，每次只结束一张图的加载，不刷新消息列表。
			for remaining := len(resultImages) - 1; remaining >= 0; remaining-- {
				select {
				case complete := <-window.updates:
					complete()
				case <-time.After(3 * time.Second):
					t.Fatal("image decode did not post a window update")
				}
				tester.Frame()
				assertLoadingCount(remaining)
			}
			if !tester.HasText(d.t("image.load.failed")) {
				t.Fatalf("damaged image did not show its error; texts=%q", tester.Texts())
			}

			// 3. 检查触屏缩略图同排等比显示，再逐张点击预览原图。
			tester.Advance(time.Second)
			var previousThumbnail ui.Rect
			for i, toolImage := range images {
				bounds, visible := tester.Find(toolImage.Alt)
				if !visible || bounds.W <= 0 || bounds.H <= 0 {
					t.Fatalf("image %q is not visible at %v; texts=%q", toolImage.Alt, bounds, tester.Texts())
				}
				if tt.touch {
					const thumbnailHeight = 160
					wantWidth := float32(imageWidth+i*widthStep) * thumbnailHeight / imageHeight
					if bounds.W != wantWidth || bounds.H != thumbnailHeight {
						t.Fatalf("thumbnail %q dimensions = %g×%g, want %g×%d", toolImage.Alt, bounds.W, bounds.H, wantWidth, thumbnailHeight)
					}
					if i > 0 && (bounds.Y != previousThumbnail.Y || bounds.X < previousThumbnail.X+previousThumbnail.W) {
						t.Fatalf("thumbnails are not in one horizontal row: first %v, second %v", previousThumbnail, bounds)
					}
					previousThumbnail = bounds
					tap(bounds.Center())
				} else {
					tester.ClickAt(bounds.Center())
				}
				if !d.imagePreviewOpen || d.imagePreviewImages[d.imagePreviewIndex].source != toolImage.DataURL {
					t.Fatalf("thumbnail %q did not open its original image", toolImage.Alt)
				}
				if tt.touch {
					tester.Advance(450 * time.Millisecond)
					previewImage, visible := tester.AccessByRole(ui.RoleImage, toolImage.Alt)
					if !visible || previewImage.Bounds.Empty() {
						t.Fatal("preview has no visible image", tester.AccessAll())
					}
					wantRatio := float32(imageWidth+i*widthStep) / imageHeight
					if b := previewImage.Bounds; max(b.W-b.H*wantRatio, b.H*wantRatio-b.W) > 1 {
						t.Fatalf("preview dimensions = %g×%g; want ratio %g", b.W, b.H, wantRatio)
					}
					tapLabel("Close")
					tester.Advance(450 * time.Millisecond)
				}
			}
		})
	}
}

// TestFileToolAction 检查工具卡片和过程摘要使用本地化动作及目标文件路径。
func TestFileToolAction(t *testing.T) {
	const withPath = `{"content":"file body","path":"/repo/project/src/main.go"}`
	const withoutPath = `{"content":"draft"}`
	const shortPath = ".../project/src/main.go"
	for _, tt := range []struct{ language, tool, arguments, title, summary string }{
		{"zh-CN", "read_file", withPath, "读取", shortPath},
		{"en", "read_file", withPath, "Read", shortPath},
		{"zh-CN", "edit_file", withPath, "修改", shortPath},
		{"en", "edit_file", withPath, "Edit", shortPath},
		{"zh-CN", "write_file", withPath, "写入", shortPath},
		{"en", "write_file", withPath, "Write", shortPath},
		{"zh-CN", "write_file", withoutPath, "写入文件", ""},
		{"en", "write_file", withoutPath, "Write file", ""},
	} {
		t.Run(tt.language+"/"+tt.tool, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = tt.language
			call := &defs.ToolCall{Name: tt.tool, Arguments: tt.arguments}
			title, parts := d.getToolAction(d.getSelectedSessionTab(), call, false)
			var want []kit.ActivityPart
			if tt.summary != "" {
				want = []kit.ActivityPart{{Text: tt.summary, Code: true}}
			}
			if title != tt.title || !slices.Equal(want, parts) {
				t.Fatalf("tool action = %q %+v", title, parts)
			}
		})
	}
}

// TestToolPreviewOrder 检查折叠卡片与导出使用同一份参数预览。
func TestToolPreviewOrder(t *testing.T) {
	for _, tc := range []struct{ name, tool, arguments, want string }{
		{"specialized", "send_world_message", `{"to":"peer","message":"Hello","toolSummary":"summary"}`, "peer Hello"},
		{"explicit summary", "mcp__other__tool", `{"a":"request","toolSummary":"summary"}`, "summary"},
		{"unknown first string", "mcp__other__tool", `{"nil":null,"z":"first","a":"second"}`, "first"},
		{"registered with no main argument", "list_agents", `{"label":"private"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			tab := d.getSelectedSessionTab()
			call := &defs.ToolCall{Name: tc.tool, Arguments: tc.arguments}
			_, parts := d.getToolAction(tab, call, false)
			var previews []string
			for _, part := range parts {
				previews = append(previews, part.Text)
			}
			if got := strings.Join(previews, " "); got != tc.want {
				t.Fatalf("预览 = %q，期望 %q", got, tc.want)
			}
			tab.items = []viewItem{{Item: &defs.Item{ID: "tool", Kind: defs.ItemToolCall, ToolCall: call}}}
			want := "- `" + tc.tool + "`"
			if tc.want != "" {
				want += " " + tc.want
			}
			if got := d.buildMarkdownExport(tab, "Summary", "User", "Agent"); !strings.HasSuffix(got, want+"\n") {
				t.Fatalf("导出内容 = %s，期望包含 %s", got, want)
			}
		})
	}
}

// TestWaitAgentResultText 检查展开工具结果后可见正文、补充消息和转出信息。
func TestWaitAgentResultText(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, result string
		want         []string
	}{
		{"completed", `{"reason":"subagent_result","from":["worker","helper"],"text":"Final report","messages":[{"from":"worker","text":"Final report"},{"from":"helper","task_name":"Review","text":"Additional message"}],"detached_session_id":"detached","detached_conversation_id":"new-conversation"}`, []string{"Final report", "Session worker", "Session helper", "Additional message", "Review", "new-conversation", "Session detached"}},
		{"fallback", `{"reason":"subagent_result","from":["worker"],"text":"Final report","messages":[]}`, []string{"Final report", "Session worker"}},
		{"no agents", `{"reason":"no_running_subagents","hint":"Check the latest status"}`, []string{"Check the latest status"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "en"
			tab := d.getSelectedSessionTab()
			call := &defs.ToolCall{Name: "wait_agent", CallID: "wait", Arguments: `{}`}
			result := &defs.ToolResult{CallID: "wait", Content: json.RawMessage(tc.result)}
			view := viewItem{Item: &defs.Item{ID: "call", Kind: defs.ItemToolCall, ToolCall: call}}
			tester := ui.NewTester(func() { d.applyAppearance(); d.toolView(tab, call, result, view) }, 900, 700)
			defer tester.Close()
			if err := tester.Click(d.t("process.actions.wait_agent")); err != nil {
				t.Fatal(err, tester.Texts())
			}
			tester.Advance(time.Second)
			for _, text := range tc.want {
				count := 0
				for _, visible := range tester.Texts() {
					if strings.Contains(visible, text) {
						count++
					}
				}
				if count != 1 {
					t.Fatalf("期望一处 %q，实际 %d 处：%v", text, count, tester.Texts())
				}
			}
		})
	}
}

// TestGetToolIcon 检查协作工具与普通工具使用各自的图标。
func TestGetToolIcon(t *testing.T) {
	for _, tt := range []struct {
		name string
		want *ui.SVG
	}{
		{name: "list_executors", want: kit.IconTerminal},
		{name: "read_session_history", want: kit.IconRotateCcw},
		{name: "interrupt_agent", want: kit.IconBan},
		{name: "openvaala:bash", want: kit.IconTerminal},
		{name: "custom_tool", want: kit.IconWrench},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := getToolIcon(normalizeToolName(tt.name)); got != tt.want {
				t.Errorf("getToolIcon(%q) = %p, want %p", tt.name, got, tt.want)
			}
		})
	}
}

// TestExternalToolCard 检查外部工具的准备预览、动作图标和展开详情。
func TestExternalToolCard(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name, action, preparing, args, result string
		icon                                  *ui.SVG
		details                               []string
	}{
		{"MCP Tool send_message", "发送消息", "准备发送消息", `{"session_id":"receiver","message":"Message body","mode":"steer"}`, `{}`, kit.IconArrowUpRight, []string{"Session receiver", "Message body"}},
		{"MCP Tool wait_agent", "等待消息", "准备等待消息", `{"timeout_seconds":10}`, `{"reason":"message","from":["sender"]}`, kit.IconCirclePause, []string{"Session sender", "message"}},
		{"MCP Tool custom_tool", "MCP Tool custom_tool", "准备MCP Tool custom_tool", `{}`, `"Custom tool result"`, kit.IconWrench, []string{"Custom tool result"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			tab := d.getSelectedSessionTab()
			call := &defs.ToolCall{CallID: "call", Name: tt.name}
			if action, _ := d.getToolAction(tab, call, false); action != tt.action {
				t.Fatalf("action = %q, want %q", action, tt.action)
			}
			if preparing, _ := d.getToolAction(tab, call, true); preparing != tt.preparing {
				t.Fatalf("preparing = %q, want %q", preparing, tt.preparing)
			}
			if icon := getToolIcon(normalizeToolName(call.Name)); icon != tt.icon {
				t.Fatalf("icon = %p, want %p", icon, tt.icon)
			}
			call.Arguments, call.Status = tt.args, defs.ToolCallReady
			result := &defs.ToolResult{CallID: call.CallID, Content: json.RawMessage(tt.result)}
			tab.itemExpanded["tool-call"] = true
			tester := ui.NewTester(func() {
				d.applyAppearance()
				d.toolView(tab, call, result, viewItem{Item: &defs.Item{ToolCall: call}})
			}, 800, 600)
			defer tester.Close()
			for _, detail := range tt.details {
				if !tester.HasText(detail) {
					t.Errorf("missing detail %q in %q", detail, tester.Texts())
				}
			}
			if call.Name != tt.name {
				t.Errorf("rendering changed the original call name to %q", call.Name)
			}
		})
	}
}

// TestMCPToolResultPresentation 检查原生工具卡解包 MCP 结果并保留无法专用显示的原文。
func TestMCPToolResultPresentation(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name, tool, args, result string
		want                     []string
		failed                   bool
	}{
		{"send accepted", "MCP Tool send_message", `{"session_id":"receiver","message":"Message body"}`, `[{"type":"text","text":"{\"status\":\"accepted\"}"}]`, []string{"accepted"}, false},
		{"wait reason", "MCP Tool wait_agent", `{}`, `[{"type":"text","text":"{\"reason\":\"timeout\"}"}]`, []string{"timeout"}, false},
		{"command fails", "MCP Tool bash", `{"command":"exit 7"}`, `[{"type":"content","content":{"type":"text","text":"{\"status\":\"exited\",\"exit_code\":7,\"output\":\"command output\"}"}}]`, []string{"输出", "command output", "exit_code"}, true},
		{"plain text fallback", "MCP Tool wait_agent", `{}`, `[{"type":"text","text":"unstructured result"}]`, []string{"结果", "unstructured result"}, false},
		{"unexpected object fallback", "MCP Tool wait_agent", `{}`, `[{"type":"text","text":"{\"unexpected\":\"new result\"}"}]`, []string{"结果", "new result"}, false},
		{"mixed blocks fallback", "MCP Tool wait_agent", `{}`, `[{"type":"text","text":"mixed result"},{"type":"resource","uri":"fixture://item"}]`, []string{"结果", "mixed result", "fixture://item"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			tab := d.getSelectedSessionTab()
			call := &defs.ToolCall{CallID: "call", Name: tt.tool, Arguments: tt.args, Status: defs.ToolCallReady}
			result := &defs.ToolResult{CallID: call.CallID, Content: json.RawMessage(tt.result)}
			tab.itemExpanded["tool-call"] = true
			tester := ui.NewTester(func() {
				d.applyAppearance()
				d.toolView(tab, call, result, viewItem{Item: &defs.Item{ToolCall: call}})
			}, 800, 600)
			defer tester.Close()
			tester.SetLocale("zh-Hans")
			for _, want := range tt.want {
				if !tester.HasText(want) {
					t.Errorf("missing %q in %q", want, tester.Texts())
				}
			}
			if tester.HasText("失败") != tt.failed || (getToolActivityStatus(call, result, false) == kit.ActivityFailed) != tt.failed {
				t.Errorf("failure status = %q, want failed=%t", tester.Texts(), tt.failed)
			}
		})
	}
}

// TestToolOutputContent 检查真实字符串进度及各种合法 JSON 根值不丢失。
func TestToolOutputContent(t *testing.T) {
	ui.TakeTurn(t)
	// 1. 命令进度使用工具实际发送的 JSON 字符串。
	t.Run("command progress", func(t *testing.T) {
		d := testDesktop()
		d.getSelectedSessionTab().applyToolProgress(&runtimeclient.ToolProgress{Progress: agent.AgentToolProgress{CallID: "call", Content: json.RawMessage(`"hello native\n"`)}})
		call := &defs.ToolCall{CallID: "call", Name: "openvaala:bash", Arguments: `{"command":"echo hello"}`, Status: defs.ToolCallReady}
		d.getSelectedSessionTab().itemExpanded["tool-call"] = true
		tester := ui.NewTester(func() {
			d.applyAppearance()
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				d.toolView(d.getSelectedSessionTab(), call, nil, viewItem{Item: &defs.Item{ToolCall: call}})
			})
		}, 640, 800)
		if !tester.HasText("hello native") {
			t.Fatalf("missing live output: %q", tester.Texts())
		}
		d.getSelectedSessionTab().applyToolProgress(&runtimeclient.ToolProgress{Progress: agent.AgentToolProgress{CallID: "call", Content: json.RawMessage(`"next line\n"`)}})
		tester.Frame()
		if !tester.HasText("hello native") || !tester.HasText("next line") {
			t.Fatalf("live output did not append: %q", tester.Texts())
		}
	})
	// 2. MCP 与未知工具允许对象、列表和标量；复制保留完整 JSON。
	for _, tt := range []struct{ name, raw, want string }{{"object", `{"value":"object output"}`, "object output"}, {"array", `["array output",1]`, "array output"}, {"string", `"string output"`, "string output"}, {"number", `42`, "42"}, {"null", `null`, "null"}} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			call := &defs.ToolCall{CallID: "unknown-call", Name: "mcp__fixture__unknown", Arguments: `{"argument":"input"}`, Status: defs.ToolCallReady}
			result := &defs.ToolResult{CallID: call.CallID, Content: json.RawMessage(tt.raw)}
			d.getSelectedSessionTab().itemExpanded["tool-"+call.CallID] = true
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					ui.Dynamic(func() {
						d.getSelectedSessionTab().itemsChanged.Get()
						d.toolView(d.getSelectedSessionTab(), call, result, viewItem{Item: &defs.Item{ToolCall: call}})
					})
				})
			}, 640, 900)
			if !tester.HasText(tt.want) {
				t.Fatalf("missing %s: %q", tt.want, tester.Texts())
			}
			if err := tester.Click("复制 JSON"); err != nil {
				t.Fatal(err)
			}
			var got, want any
			if err := json.Unmarshal([]byte(tester.Clipboard()), &got); err != nil {
				t.Fatal(err)
			}
			_ = json.Unmarshal([]byte(tt.raw), &want)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("copy=%s", tester.Clipboard())
			}
		})
	}
}

// TestCommandOutputKeepsReadingPosition 检查完成事件更新已有输出，不重置阅读位置。
func TestCommandOutputKeepsReadingPosition(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name          string
		touch, follow bool
	}{
		{"mobile follows", true, true}, {"mobile reads line 83", true, false},
		{"desktop follows", false, true}, {"desktop reads line 83", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &tc.touch
			d.preferences.Language = "en"
			d.preferences.ProcessAggregation.Tools = false
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			call := &defs.ToolCall{CallID: "command", Name: "bash", Arguments: `{"command":"run job"}`, Status: defs.ToolCallReady}
			view := viewItem{Item: &defs.Item{ID: "call", TurnID: "turn", Kind: defs.ItemToolCall, ToolCall: call}, Ordinal: 1}
			tab.items = []viewItem{view}
			lines := make([]string, 120)
			for i := range lines {
				lines[i] = fmt.Sprintf("Log line %03d", i+1)
			}
			progress := tab.getToolProgress(call.CallID)
			progress.Set(strings.Join(lines, "\n"))
			width := float32(800)
			if tc.touch {
				width = 390
			}
			tt := ui.NewTester(func() { d.applyAppearance(); d.itemsView(tab, nil) }, width, 844)
			defer tt.Close()
			action, _ := d.getToolAction(tab, call, false)
			if err := tt.Click(action); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
			find := func(text string) ui.Rect {
				t.Helper()
				if r, ok := tt.Find(text); ok {
					return r
				}
				t.Fatalf("missing %q in %q", text, tt.Texts())
				return ui.Rect{}
			}
			if tc.touch {
				panel := find(d.t("process.open.details"))
				y := panel.Y + 8
				tt.FingerDown(ui.Point{X: 195, Y: y})
				for i := 1; i <= 14; i++ {
					tt.FingerMove(ui.Point{X: 195, Y: y - float32(i)*19})
					tt.Advance(22 * time.Millisecond)
				}
				tt.FingerUp(ui.Point{X: 195, Y: y - 266})
				tt.Advance(time.Second)
			}
			title := find("Output")
			scrollAt := ui.Point{X: title.X + 60, Y: title.Y + 130}
			if !tc.touch {
				tt.Scroll(scrollAt, 0, 5000)
				tt.Advance(time.Second)
			}
			marker := lines[119]
			before := find(marker)
			if before.Y <= title.Y || before.Y >= 844 {
				t.Fatalf("last line not visible: %v (title %v)", before, title)
			}
			if !tc.follow {
				pitch := before.Y - find(lines[118]).Y
				tt.Scroll(scrollAt, 0, -37*pitch)
				tt.Advance(time.Second)
				marker = lines[82]
				before = find(marker)
				if before.Y <= title.Y || before.Y >= 844 {
					t.Fatalf("line 83 not visible: %v (title %v)", before, title)
				}
			}
			lines[119] += " (complete)"
			if tc.follow {
				marker = lines[119]
			}
			content, _ := json.Marshal(map[string]any{"output": strings.Join(lines, "\n")})
			tab.items = append(tab.items, viewItem{Item: &defs.Item{ID: "result", TurnID: "turn", Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: call.CallID, Content: content}}, Ordinal: 2})
			tab.itemsChanged.Notify()
			tt.Advance(time.Second)
			after, ok := tt.Find(marker)
			newTitle := find("Output")
			t.Logf("%s offset: %.1fpt → %.1fpt (mounted=%t; first line mounted=%t)", marker, before.Y-title.Y, after.Y-newTitle.Y, ok, tt.HasText(lines[0]))
			if !ok || math.Abs(float64((before.Y-title.Y)-(after.Y-newTitle.Y))) > 1 {
				t.Fatal("output reset when final result arrived")
			}
		})
	}
}

// TestCopyToolProgress 检查复制卡只显示最新字节进度，完成时改为最终大小。
func TestCopyToolProgress(t *testing.T) {
	ui.TakeTurn(t)
	if err := registerFonts(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, want, reason string
		result             *defs.ToolResult
	}{
		{name: "running", want: "117 / 191 MB"},
		{name: "completed", want: "190.7 MB", result: &defs.ToolResult{Content: json.RawMessage(`{"bytes":200000000}`)}},
		{name: "failed", reason: "Target exists", result: &defs.ToolResult{Error: &defs.ToolError{Message: "Target exists"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, screen := range []struct {
				name  string
				width float32
				touch bool
			}{{"desktop", 820, false}, {"phone", 390, true}} {
				t.Run(screen.name, func(t *testing.T) {
					d := testDesktop()
					d.mobilePlatform = &screen.touch
					if screen.touch {
						openIdleConversation(d, "turn")
						d.preferences.ProcessAggregation.Tools = false
					}
					tab := d.getSelectedSessionTab()
					call := &defs.ToolCall{CallID: "copy", Name: "copy_file", Status: defs.ToolCallReady,
						Arguments: `{"source_path":"dist/setup.exe","source_executor":"local","executor":"vaadesk","target_path":"Downloads/setup.exe"}`}
					if screen.touch {
						call.Arguments = `{"source_path":"dist/folder/folder/folder/folder/official_ttgo_shell_long_file_name.png","source_executor":"local","executor":"vaadesk","target_path":"Downloads/folder/folder/folder/folder/.tmp_official_ttgo_shell_long_file_name.png"}`
					}
					report := func(n, total string) {
						tab.applyToolProgress(&runtimeclient.ToolProgress{Progress: agent.AgentToolProgress{CallID: call.CallID,
							Stream: executor.ExecutionStreamTypeFileCopy, Content: json.RawMessage(`{"bytes":` + n + `,"total":` + total + `}`)}})
					}
					if tc.result != nil {
						report("123000000", "200000000")
					}
					if screen.touch {
						tab.items = []viewItem{{Item: &defs.Item{ID: "copy-item", TurnID: "turn", Kind: defs.ItemToolCall, ToolCall: call}}}
						if tc.result != nil {
							result := *tc.result
							result.CallID = call.CallID
							tab.items = append(tab.items, viewItem{Item: &defs.Item{ID: "copy-result", TurnID: "turn", Kind: defs.ItemToolResult, ToolResult: &result}})
						}
					}

					tester := ui.NewTester(func() {
						d.applyAppearance()
						if screen.touch {
							d.itemsView(tab, nil)
							return
						}
						d.toolCard(tab, call.Name, call.CallID, func() toolCallRow {
							return toolCallRow{view: viewItem{Item: &defs.Item{ToolCall: call}}, result: tc.result, running: tc.result == nil}
						})
					}, screen.width, 450)
					defer tester.Close()
					if tc.result == nil {
						if !tester.HasText("Running") {
							t.Fatal("expected spinner before progress", tester.Texts())
						}
						report("12000000", "200000000")
						tester.Advance(time.Second)
						before, ok := tester.Find("11 / 191 MB")
						if !ok {
							t.Fatal(tester.Texts())
						}
						report("123000000", "200000000")
						tester.Advance(time.Second)
						after, ok := tester.Find(tc.want)
						bar, progress := tester.AccessByRole(ui.RoleProgress, d.t("process.actions.copy_file"))
						if !ok || !progress || bar.Value != "62%" || before != after || tester.HasText("Running") {
							t.Fatal(before, after, bar, tester.Texts())
						}
						for _, size := range []struct{ bytes, total, want string }{{"3355443", "8388608", "3.2 / 8.0 MB"}, {"1288490189", "3650722202", "1.2 / 3.4 GB"}} {
							report(size.bytes, size.total)
							tester.Advance(time.Second)
							if !tester.HasText(size.want) {
								t.Fatal(tester.Texts())
							}
						}
						report("123000000", "200000000")
						tester.Advance(time.Second)
					} else if _, ok := tester.AccessByRole(ui.RoleProgress, d.t("process.actions.copy_file")); ok {
						t.Fatal("completed or failed tool still has progress")
					}
					route := "local:setup.exe → vaadesk"
					if screen.touch {
						route = "local:official_ttgo_shell_long_file_name.png → vaadesk:.tmp_official_ttgo_shell_long_file_name.png"
					}
					path, ok := tester.Find(route)
					if !ok || tester.HasText("11 / 191 MB") {
						t.Fatal(tester.Texts())
					}
					if tc.reason != "" {
						if tester.HasText(tc.reason) || !tester.HasText("Failed") {
							t.Fatal(tester.Texts())
						}
					} else {
						status, found := tester.Find(tc.want)
						if !found {
							t.Fatal(tester.Texts())
						}
						const previewGap = 8
						if gap := status.X - path.X - path.W; math.Abs(float64(gap-previewGap)) > 1 {
							t.Fatalf("path %v status %v gap %g, want %g", path, status, gap, float32(previewGap))
						}
						if status.W < float32(len(tc.want))*5 || status.X+status.W > screen.width {
							t.Fatalf("status clipped: %v", status)
						}
					}
					if dir := os.Getenv("OV_NATIVE_TRAJ_SHOTS"); dir != "" {
						f, err := os.Create(filepath.Join(dir, "copy-"+screen.name+"-"+tc.name+".png"))
						if err != nil {
							t.Fatal(err)
						}
						defer f.Close()
						tester.SetScale(2)
						if err := png.Encode(f, tester.Image()); err != nil {
							t.Fatal(err)
						}
					}
					if tc.reason != "" {
						if err := tester.Click(d.t("process.actions.copy_file")); err != nil {
							t.Fatal(err)
						}
						tester.Advance(time.Second)
						if !tester.HasText(tc.reason) {
							t.Fatal(tester.Texts())
						}
					}
				})
			}
		})
	}
	for _, screen := range []struct {
		name, theme string
		width       float32
		touch       bool
		step        float32
	}{{"desktop", "light", 820, false, 32}, {"desktop", "dark", 820, false, 32}, {"phone", "light", 390, true, 36}, {"phone", "dark", 390, true, 36}} {
		t.Run("same-list/"+screen.name+"/"+screen.theme, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &screen.touch
			d.preferences.Language, d.preferences.Theme = "zh-CN", screen.theme
			openIdleConversation(d, "turn")
			d.preferences.ProcessAggregation.Tools = false
			tab := d.getSelectedSessionTab()
			for i, state := range []string{"completed", "failed", "interrupted", "running"} {
				file := fmt.Sprintf("copy-%d.zip", i)
				id := defs.ItemID(file)
				route := fmt.Sprintf(`{"source_path":%q,"source_executor":"local","executor":"vaadesk","target_path":%q}`, file, file)
				status := defs.ToolCallReady
				if state == "interrupted" {
					status = defs.ToolCallInterrupted
				}
				tab.items = append(tab.items, viewItem{Item: &defs.Item{ID: id, Kind: defs.ItemToolCall, TurnID: "turn", ToolCall: &defs.ToolCall{CallID: file, Name: "copy_file", Status: status, Arguments: route}}})
				if state == "failed" || state == "completed" {
					result := &defs.ToolResult{CallID: file, Content: json.RawMessage(`{"bytes":209715200}`)}
					if state == "failed" {
						result.Error = &defs.ToolError{Message: "Target exists"}
					}
					tab.items = append(tab.items, viewItem{Item: &defs.Item{ID: id + "-result", Kind: defs.ItemToolResult, TurnID: "turn", ToolResult: result}})
				}
				if state == "running" {
					tab.applyToolProgress(&runtimeclient.ToolProgress{Progress: agent.AgentToolProgress{CallID: file, Stream: executor.ExecutionStreamTypeFileCopy, Content: json.RawMessage(`{"bytes":123000000,"total":209715200}`)}})
				}
			}
			ordinary := &defs.Item{ID: "read-item", TurnID: "turn", Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: "read", Name: "read_file", Status: defs.ToolCallReady, Arguments: `{"path":"readme.txt"}`}}
			tab.items = append(tab.items, viewItem{Item: ordinary}, viewItem{Item: &defs.Item{ID: "read-result", TurnID: "turn", Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: "read"}}})
			view := ui.NewTester(func() { d.applyAppearance(); d.itemsView(tab, nil) }, screen.width, 272)
			defer view.Close()
			view.Advance(time.Second)
			var previous float32
			for i, label := range []string{"local:copy-0.zip → vaadesk", "local:copy-1.zip → vaadesk", "local:copy-2.zip → vaadesk", "local:copy-3.zip → vaadesk", "readme.txt"} {
				r, ok := view.Find(label)
				if !ok {
					t.Fatal(view.Texts())
				}
				y := r.Center().Y
				if i > 0 && i < 4 && math.Abs(float64(y-previous-screen.step)) > .25 {
					t.Fatalf("row %d gap %g, want %g", i, y-previous, screen.step)
				}
				previous = y
			}

			bar, ok := view.AccessByRole(ui.RoleProgress, d.t("process.actions.copy_file"))
			numbers, visible := view.Find("117 / 200 MB")
			if !ok || !visible || bar.Bounds.H != 2 || math.Abs(float64(bar.Bounds.W-numbers.W)) > .5 || bar.Bounds.Y < numbers.Y+numbers.H {
				t.Fatalf("进度线 %v 数字 %v，文字 %q", bar.Bounds, numbers, view.Texts())
			}
			saveTrajectoryShot(t, view, "copy-progress-"+screen.name+"-"+screen.theme)
			// 同一行接到结果马上释放进度槽，不移动剩余工具行。
			tab.mergeSavedItems([]runtimeprotocol.LoggedItem{{Ordinal: 100, Item: &defs.Item{ID: "copy-finish", TurnID: "turn", Kind: defs.ItemToolResult, ToolResult: &defs.ToolResult{CallID: "copy-3.zip", Content: json.RawMessage(`{"bytes":209715200}`)}}}}, true)
			tab.itemsChanged.Notify()
			view.Advance(time.Second)
			if _, found := view.AccessByRole(ui.RoleProgress, d.t("process.actions.copy_file")); found || view.HasText("117 / 200 MB") {
				t.Fatal(view.Texts())
			}
		})
	}
}

func TestCopyFileRoute(t *testing.T) {
	for _, tc := range []struct{ source, origin, target, dest, want string }{
		{"dist/setup.exe", "local", "Downloads/setup.exe", "vaadesk", "local:setup.exe → vaadesk"},
		{"screens/official_ttgo_shell.png", "vaamini.local", "cache/.tmp_official_ttgo_shell.png", "local", "vaamini.local:official_ttgo_shell.png → local:.tmp_official_ttgo_shell.png"},
		{"src/a.txt", "local", "dst/b.txt", "local", "local:a.txt → b.txt"},
		{"src/a.txt", "", "dst/b.txt", "", "local:a.txt → b.txt"},
		{`C:\work\a.txt`, "vaadesk", `D:\backup\a.txt`, "vaadesk", "vaadesk:a.txt → a.txt"},
	} {
		if got := getCopyFileRoute(map[string]any{"source_path": tc.source, "source_executor": tc.origin, "target_path": tc.target}, tc.dest, "local"); got != tc.want {
			t.Errorf("%q → %q: got %q; want %q", tc.source, tc.target, got, tc.want)
		}
	}
}

// TestCommandFailurePresentation 检查非零退出影响工具标题，不将主动停止判为失败。
func TestCommandFailurePresentation(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name, raw, code string
		failed          bool
	}{{"exit failure", `{"status":"exited","exit_code":1}`, "", true}, {"stopped", `{"status":"exited","exit_code":137,"stop_reason":"stopped"}`, "", false}, {"transport failure", `{"status":"failed"}`, "", true}, {"success", `{"status":"exited","exit_code":0}`, "", false}, {"canceled", `{"status":"failed","exit_code":137}`, "canceled", false}, {"outcome unknown", "", "outcome_unknown", false}} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			call := &defs.ToolCall{CallID: "call", Name: "bash", Arguments: `{}`, Status: defs.ToolCallReady}
			result := &defs.ToolResult{CallID: "call", Content: json.RawMessage(tt.raw)}
			switch tt.code {
			case "outcome_unknown":
				result = defs.NewUnknownToolResult("call")
			case "canceled":
				result.Error = &defs.ToolError{Code: tt.code, Message: "Canceled by user"}
			}
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					ui.Dynamic(func() {
						d.getSelectedSessionTab().itemsChanged.Get()
						d.toolView(d.getSelectedSessionTab(), call, result, viewItem{Item: &defs.Item{ToolCall: call}})
					})
				})
			}, 640, 480)
			tester.SetLocale("zh-Hans")
			if tester.HasText("失败") != tt.failed {
				t.Fatalf("texts=%q", tester.Texts())
			}
			if tt.code != "" && !tester.HasText(d.t("process.interrupted")) {
				t.Fatalf("command did not show interrupted status: %q", tester.Texts())
			}
		})
	}
}

// TestTouchToolCopyHeader 检查窄屏的复制热区留在标题行，正文不被整列操作挤窄。
func TestTouchToolCopyHeader(t *testing.T) {
	ui.TakeTurn(t)
	const path = "user/further-directories/nested/long-path/paseo-subagents.md"
	for _, tc := range []struct {
		name, args, result, title, body, raw string
	}{
		{"read_file", `{"path":"` + path + `"}`, `{"content":"first file line\nsecond line"}`, path, "first file line", "first file line\nsecond line"},
		{"bash", `{"command":"echo ready"}`, `{"output":"\u001b[32mready\u001b[0m\ndone"}`, "Output", "ready", "ready\ndone"},
		{"bash", `{"command":"echo ready"}`, "", "Output", "live line", "live line\nnext line"},
		{"write_stdin", `{"chars":"line one"}`, `{"output":"prompt\nready"}`, "Output", "prompt", "prompt\nready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			touch := true
			d.mobilePlatform = &touch
			d.preferences.Language = "en"
			d.preferences.Theme, d.preferences.Style, d.preferences.Palette = "dark", "workbench", "one"
			openIdleConversation(d, "")
			tab := d.getSelectedSessionTab()
			row := toolCallRow{view: viewItem{Item: &defs.Item{ID: "item", Kind: defs.ItemToolCall, TurnID: "turn", ToolCall: &defs.ToolCall{CallID: "call", Name: tc.name, Arguments: tc.args}}}}
			if tc.result != "" {
				row.result = &defs.ToolResult{CallID: "call", Content: json.RawMessage(tc.result), Executor: "local"}
			}
			d.workspace.record.ExecutorSettings.WorkspaceDirectories = map[string]string{"local": "/workspace"}
			tab.turns["turn"] = defs.Turn{ID: "turn", SessionID: tab.sessionID, ConversationID: d.workspace.record.ID, Executors: []defs.TurnExecutor{{ID: "local", WorkspaceDirectory: "/workspace"}}}
			tab.items = []viewItem{row.view}
			if row.result != nil {
				tab.items = append(tab.items, viewItem{Item: &defs.Item{ID: "result", Kind: defs.ItemToolResult, TurnID: "turn", ToolResult: row.result}})
			}
			d.preferences.ProcessAggregation.Tools = false
			tt := ui.NewTester(func() {
				d.applyAppearance()
				if row.result == nil {
					tab.getToolProgress("call").Set("\x1b[32m" + tc.raw + "\x1b[0m")
				}
				d.itemsView(tab, nil)
			}, 364, 640)
			defer tt.Close()
			tt.Advance(time.Second)
			find := func(name string) ui.Rect {
				t.Helper()
				r, ok := tt.Find(name)
				if !ok {
					t.Fatalf("missing %q", name)
				}
				return r
			}
			action, _ := d.getToolAction(tab, row.view.Item.ToolCall, false)
			if err := tt.Click(action); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
			panel, body := find(d.t("process.open.details")), find(tc.body)
			var title ui.Rect
			for _, node := range tt.AccessAll() {
				if node.Name == tc.title && node.Bounds.Y > panel.Y {
					title = node.Bounds
					break
				}
			}
			var copy, inputCopy ui.Rect
			for _, action := range tt.AccessAll() {
				if action.Role == ui.RoleButton && action.Name == "Copy output" {
					if action.Bounds.Center().Y < title.Y {
						inputCopy = action.Bounds
					} else {
						copy = action.Bounds
					}
				}
			}
			if title.W == 0 || title.Center().Y != copy.Center().Y || title.X+title.W > copy.X || copy.W != 44 || copy.H != 44 || body.Y < copy.Y+copy.H || body.W < 320 {
				t.Fatalf("title=%v copy=%v panel=%v body=%v", title, copy, panel, body)
			}
			tap := func(p ui.Point) { tt.FingerDown(p); tt.FingerUp(p); tt.Advance(100 * time.Millisecond) }
			if tc.name == "bash" {
				tap(find("Copy command").Center())
				if tt.Clipboard() != "echo ready" {
					t.Fatalf("command copy=%q", tt.Clipboard())
				}
			}
			if tc.name == "write_stdin" {
				tap(inputCopy.Center())
				if tt.Clipboard() != "line one" {
					t.Fatalf("input copy=%q", tt.Clipboard())
				}
			}
			tap(copy.Center())
			if tt.Clipboard() != tc.raw || !tt.HasText("Copied") {
				t.Fatalf("output copy=%q, feedback=%v", tt.Clipboard(), tt.Texts())
			}
			tap(find("Full arguments").Center())
			tap(find("Copy JSON").Center())
			if tt.Clipboard() != tc.args {
				t.Fatalf("arguments copy=%q", tt.Clipboard())
			}
			if tc.name == "read_file" {
				tap(find(tc.title).Center())
				pane, _ := d.workspace.getSessionPane(tab.sessionID)
				file, ok := pane.getSelectedTab().(*fileTab)
				if !ok || file.location.Path != path {
					t.Fatal("path title did not open the file")
				}
			}
		})
	}
}

// TestToolDetailLayout 检查命令、路径详情先给等宽标签，再用两列事实行显示参数和结果字段。
func TestToolDetailLayout(t *testing.T) {
	ui.TakeTurn(t)
	// 1. 各工具展开后的小节标签与事实行都按公开文字出现。
	for _, tt := range []struct {
		name, args, result string
		want               []string
	}{
		{"bash", `{"command":"go test","cwd":"/work"}`, `{"command_id":"cmd-1","status":"exited","exit_code":0,"output":"PASS"}`, []string{"运行命令", "go test", "cwd", "/work", "command_id", "cmd-1", "输出", "PASS"}},
		{"read_file", `{"path":"a.go"}`, `{"content":"package a","offset":0,"next_offset":9,"size":9,"eof":true}`, []string{"a.go", "内容", "package a", "next_offset", "eof"}},
		{"spawn_agent", `{"message":"review","agent_name":"reviewer","model":"gpt"}`, `{}`, []string{"agent_name", "reviewer", "model", "gpt"}},
		{"send_message", `{"session_id":"s","message":"hi","mode":"steer"}`, `{}`, []string{"mode", "steer"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			call := &defs.ToolCall{CallID: "call", Name: tt.name, Arguments: tt.args, Status: defs.ToolCallReady}
			result := &defs.ToolResult{CallID: "call", Content: json.RawMessage(tt.result)}
			d.getSelectedSessionTab().itemExpanded["tool-call"] = true
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					ui.Dynamic(func() {
						d.getSelectedSessionTab().itemsChanged.Get()
						d.toolView(d.getSelectedSessionTab(), call, result, viewItem{Item: &defs.Item{ToolCall: call}})
					})
				})
			}, 800, 1200)
			tester.SetLocale("zh-Hans")
			for _, want := range tt.want {
				if !tester.HasText(want) {
					t.Fatalf("missing %q in %q", want, tester.Texts())
				}
			}
		})
	}
}

// TestToolViewCacheRefresh 检查工具调用参数和结果变化后，折叠摘要、失败状态与展开详情都会同步更新。
func TestToolViewCacheRefresh(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name            string
		initialArgs     string
		updatedArgs     string
		updatedResult   string
		wantSummary     string
		wantDetailValue string
	}{
		{"bash command and failure", `{"command":"echo first"}`, `{"command":"echo second"}`, `{"status":"failed","exit_code":1,"output":"boom"}`, "echo second", "boom"},
		{"read_file path and content", `{"path":"old.go"}`, `{"path":"new.go"}`, `{"content":"package updated"}`, "new.go", "package updated"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			call := &defs.ToolCall{CallID: "call", Name: strings.Split(tt.name, " ")[0], Arguments: tt.initialArgs, Status: defs.ToolCallReady}
			row := ui.NewSignal(toolCallRow{view: viewItem{Item: &defs.Item{ToolCall: call}}, running: true})
			tester := ui.NewTester(func() {
				d.applyAppearance()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					d.toolCallRow(d.getSelectedSessionTab(), row.Get)
				})
			}, 800, 600)
			defer tester.Close()
			title, _ := d.getToolAction(d.getSelectedSessionTab(), call, false)
			if err := tester.Focus(title); err != nil {
				t.Fatal(err)
			}
			updatedCall := *call
			updatedCall.Arguments = tt.updatedArgs
			row.Set(toolCallRow{view: viewItem{Item: &defs.Item{ToolCall: &updatedCall}}, result: &defs.ToolResult{CallID: "call", Content: json.RawMessage(tt.updatedResult)}})
			tester.Frame()
			if !tester.HasText(tt.wantSummary) {
				t.Fatalf("updated summary %q missing in %q", tt.wantSummary, tester.Texts())
			}
			if !tester.Focused(title) {
				t.Fatal("结果到达后工具标题失去焦点", tester.Texts())
			}
			tester.Key(0, ui.KeyEnter)
			tester.Advance(300 * time.Millisecond)
			if !tester.HasText(tt.wantDetailValue) {
				t.Fatalf("updated detail %q missing in %q", tt.wantDetailValue, tester.Texts())
			}
		})
	}
}

// TestToolArgumentsBecomeStructured 验证参数生成结束后保留标题和展开状态，显示结构化节点操作。
func TestToolArgumentsBecomeStructured(t *testing.T) {
	ui.TakeTurn(t)
	for _, touch := range []bool{false, true} {
		name := "desktop"
		if touch {
			name = "touch"
		}
		t.Run(name, func(t *testing.T) {
			d := testDesktop()
			d.mobilePlatform = &touch
			d.preferences.Language = "en"
			call := &defs.ToolCall{Name: "example", CallID: "call", Arguments: `{"nested":{"value":1}`}
			row := ui.NewSignal(toolCallRow{view: viewItem{Item: &defs.Item{ToolCall: call}, Streaming: true}, running: true})
			tab := d.getSelectedSessionTab()
			tester := ui.NewTester(func() {
				d.applyAppearance()
				d.toolCallRow(tab, row.Get)
				kit.ActivityDetailsSheet(&tab.processDetailsOpen, d.t("process.open.details"), func() bool { return true }, func() {
					d.toolCallRow(tab, func() toolCallRow { detail := row.Get(); detail.view.processDetailsSheet = true; return detail })
				})
			}, 800, 600)
			defer tester.Close()
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatal(err, tester.Texts())
				}
				tester.Advance(time.Second)
			}
			click("example")
			if touch {
				click(d.t("full.arguments"))
			}
			hasNode := func() bool { return tester.HasText("Collapse node") || tester.HasText("Expand node") }
			titleID := func() uint64 {
				for _, node := range tester.AccessAll() {
					if node.Name == "example" {
						return node.ID
					}
				}
				return 0
			}
			id := titleID()
			if id == 0 || hasNode() || !tester.HasText(d.t("copy.json")) {
				t.Fatal(tester.Texts())
			}
			complete := *call
			complete.Status, complete.Arguments = defs.ToolCallReady, call.Arguments+"}"
			row.Set(toolCallRow{view: viewItem{Item: &defs.Item{ToolCall: &complete}}, running: true})
			tester.Advance(time.Second)
			if titleID() != id || !hasNode() {
				t.Fatalf("生成完成后标题或参数面板不符：%v", tester.Texts())
			}
		})
	}
}

// TestFileToolStreamingPreview 验证文件路径不等结果返回即可出现，无路径时显示摘要。
func TestFileToolStreamingPreview(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct{ name, partial, suffix, want string }{
		{"path", `{"path":"src/`, `main.go"}`, "src/main.go"},
		{"summary only", `{"toolSummary":"Reading `, `the source"}`, "Reading the source"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			var argumentsChanged ui.Signal[struct{}]
			call := &defs.ToolCall{Name: "read_file", CallID: "call", Arguments: tc.partial}
			row := toolCallRow{view: viewItem{Item: &defs.Item{ToolCall: call}, Streaming: true, toolArgumentsChanged: &argumentsChanged}, running: true}
			tester := ui.NewTester(func() {
				d.applyAppearance()
				d.toolCallRow(d.getSelectedSessionTab(), func() toolCallRow { return row })
			}, 800, 400)
			defer tester.Close()
			if tester.HasExactText(tc.want) {
				t.Fatal(tester.Texts())
			}
			call.Arguments += tc.suffix
			argumentsChanged.Notify()
			tester.Frame()
			if !tester.HasExactText(tc.want) {
				t.Fatalf("缺失 %q：%v", tc.want, tester.Texts())
			}
		})
	}
}

// TestToolFileLocation 同名文件只在来源 Session 的实际 Executor 里打开，目录不明时不生成链接。
func TestToolFileLocation(t *testing.T) {
	for _, tc := range []struct{ name, input, actual, requested, externalCwd, wantID, wantPath string }{
		{"actual beats argument", "code/a.go", "remote", "local", "", "remote", "code/a.go"},
		{"explicit beats external", "/local/code/a.go", "", "local", "/review", "", ""},
		{"external default", "/review/code/a.go", "", "", "/review", "remote", "code/a.go"},
		{"external relative cwd", "/remote/review/code/a.go", "remote", "", "review", "", ""},
		{"missing result executor", "code/a.go", "", "", "", "", ""},
		{"external relative path", "code/a.go", "remote", "", "/review", "", ""},
		{"other executor absolute", "/local/code/a.go", "remote", "", "", "", ""},
		{"sibling directory", "/review-other/a.go", "remote", "", "/review", "", ""},
		{"outside cwd", "../code/a.go", "remote", "", "/review", "", ""},
		{"unknown executor", "code/a.go", "unknown", "", "", "", ""},
		{"changed workspace", "code/a.go", "moved", "", "", "", ""},
		{"directory", "code/", "local", "", "", "", ""},
		{"Windows absolute across slashes and drive case", `c:/repo/code/a.go`, "win", "", "", "win", "code/a.go"},
		{"Windows relative backslashes", `code\a.go`, "win", "", "", "win", "code/a.go"},
		{"Windows different directory", `C:\repo-other\a.go`, "win", "", "", "", ""},
		{"UNC external", `\\host\share\code\a.go`, "remote", "", `\\HOST\share`, "remote", "code/a.go"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			w := newDesktopConversation(readingTarget{ConversationID: "c", SessionID: "root", server: d.serverConnection}, defs.Conversation{RootSessionID: "root", ExecutorSettings: defs.ExecutorSettings{WorkspaceDirectories: map[string]string{"local": "/local", "remote": "/remote", "moved": "/new", "win": `C:/repo`}}})
			tab := newSessionTab(w, "child", 0)
			tab.turns["turn"] = defs.Turn{ID: "turn", ConversationID: "c", SessionID: "child", Executors: []defs.TurnExecutor{{ID: "local", WorkspaceDirectory: "/local"}, {ID: "remote", WorkspaceDirectory: "/remote"}, {ID: "moved", WorkspaceDirectory: "/old"}, {ID: "win", WorkspaceDirectory: `C:\Repo`}}}
			w.sessionInfos = []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "child"}}}
			if tc.externalCwd != "" {
				w.sessionInfos[0].Session.External = &defs.ExternalSession{ExecutorID: "remote", Cwd: tc.externalCwd}
			}
			got := tab.getToolFileLocation("turn", "read_file", tc.requested, &defs.ToolResult{Executor: tc.actual, Content: json.RawMessage(`{"path":"a","content":"text"}`)}, tc.input)
			want := defs.FileLocation{}
			if tc.wantID != "" {
				want = defs.FileLocation{ConversationID: "c", SessionID: "child", ExecutorID: tc.wantID, Path: tc.wantPath}
			}
			if got != want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}

// TestToolFilePaths 只给结构化的文件参数提供入口，一份补丁里已删的文件仍是普通文字。
func TestToolFilePaths(t *testing.T) {
	for _, tc := range []struct {
		name, tool, args string
		result           *defs.ToolResult
		want             []toolFilePath
	}{
		{"read", "read_file", `{"path":"a","executor":"remote"}`, &defs.ToolResult{}, []toolFilePath{{"a", true}}},
		{"prefixed read", "MCP Tool read_file", `{"path":"a"}`, &defs.ToolResult{}, []toolFilePath{{"a", true}}},
		{"binary", "read_file", `{"path":"pic"}`, &defs.ToolResult{Images: []*defs.ImageContent{{}}}, []toolFilePath{{"pic", false}}},
		{"large", "read_file", `{"path":"large"}`, &defs.ToolResult{Content: json.RawMessage(`{"size":4194305}`)}, []toolFilePath{{"large", false}}},
		{"error", "write_file", `{"path":"a"}`, &defs.ToolResult{Error: &defs.ToolError{}}, []toolFilePath{{"a", false}}},
		{"multiple files", "apply_patch", `{"patch":"*** Begin Patch\n*** Add File: src/a\n+text\n*** Delete File: src/b\n*** End Patch"}`, &defs.ToolResult{}, []toolFilePath{{"src/a", true}, {"src/b", false}}},
		{"command", "bash", `{"command":"cat a","cwd":"tmp","path":"a"}`, &defs.ToolResult{}, nil},
		{"directory", "glob", `{"path":"src"}`, &defs.ToolResult{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := getToolFilePaths(normalizeToolName(tc.tool), tc.args, tc.result)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// TestDelegationSummary 检查收起的工具行分别显示模型、推理强度和任务名。
func TestDelegationSummary(t *testing.T) {
	ui.TakeTurn(t)
	d := testDesktop()
	call := &defs.ToolCall{Name: "spawn_agent", CallID: "delegate", Status: defs.ToolCallReady, Arguments: `{"model":"review-model","reasoning_effort":"high","task_name":"inspect files"}`}
	tt := ui.NewTester(func() {
		d.applyAppearance()
		d.toolView(d.getSelectedSessionTab(), call, &defs.ToolResult{CallID: "delegate"}, viewItem{Item: &defs.Item{ToolCall: call}})
	}, 640, 180)
	if !tt.HasText("review-model high inspect files") {
		t.Fatal(tt.Texts())
	}
}

// TestToolSummaryTypography 用实际控件绘制工具单卡和折叠过程组；卡片内含可跳转文件和混合文字。
func TestToolSummaryTypography(t *testing.T) {
	ui.TakeTurn(t)
	if err := kit.RegisterFonts(); err != nil {
		t.Fatal(err)
	}
	for _, theme := range []string{"light", "dark"} {
		t.Run(theme, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Theme = theme
			d.workspace.record.ID = "project"
			d.workspace.record.ExecutorSettings.WorkspaceDirectories = map[string]string{"local": "/workspace"}
			tab := d.getSelectedSessionTab()
			tab.sessionID = "root"
			d.workspace.sessionInfos = []runtime.SessionRuntimeInfo{{Session: defs.Session{ID: "root"}}}
			tab.turns["turn"] = defs.Turn{ID: "turn", SessionID: "root", ConversationID: "project", Status: defs.TurnStatusRunning, Executors: []defs.TurnExecutor{{ID: "local", WorkspaceDirectory: "/workspace"}}}
			const file = "parser/will_match.go"
			cases := []struct {
				name, args string
				readable   bool
			}{
				{"bash", `{"command":"go test ./parser/... -run TestMatch"}`, false},
				{"read_file", `{"path":"parser/will_match.go"}`, true},
				{"edit_file", `{"path":"parser/will_match.go"}`, true},
				{"glob", `{"pattern":"**/*.go","path":"parser"}`, false},
				{"grep", `{"pattern":"func (.*) Match","path":"parser"}`, false},
				{"terminal_capture", `{"terminal_id":"term_0123","lines":40}`, false},
				{"spawn_agent", `{"agent_name":"reviewer","model":"gpt-6.2-sol","reasoning_effort":"high","task_name":"Review parser changes"}`, false},
				{"inspect_world_peer", `{"to":"remote-peer"}`, false},
				{"get_skill", `{"name":"coding","file":"guides/format.md"}`, false},
				{"web_fetch", `{"url":"https://example.org/docs"}`, false},
			}
			var items []viewItem
			for _, tc := range cases {
				call := &defs.ToolCall{CallID: tc.name, Name: tc.name, Status: defs.ToolCallReady, Arguments: tc.args}
				items = append(items, viewItem{Item: &defs.Item{ID: defs.ItemID(tc.name), Kind: defs.ItemToolCall, ToolCall: call, TurnID: "turn"}})
			}
			const windowHeight, summaryHeight = 400, 32
			tt := ui.NewTester(func() {
				d.applyAppearance()
				th := kit.GetTheme()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Background(th.Colors.Panel)).Children(func() {
					for i, tc := range cases {
						result := &defs.ToolResult{CallID: tc.name, Content: json.RawMessage(`{}`)}
						if tc.readable {
							result.Executor = "local"
						}
						d.toolView(tab, items[i].Item.ToolCall, result, items[i])
					}
					kit.Divider(kit.DividerHorizontal)
					kit.ActivityLine(kit.ActivityLineOpt{Open: ui.NewSignal(false), Summary: func() kit.ActivityCardOpt {
						return d.getProcessSummary(tab, messageRow{Index: 0, ProcessGroupIndexes: []int{0}}, items, nil)
					}, Details: func() {}})
				})
			}, 680, windowHeight)
			tt.SetPreferences(ui.Preferences{ReduceMotion: true})
			tt.Frame()
			defer tt.Close()
			const command = "go test ./parser/... -run TestMatch"
			const summary = "执行 1 次工具 执行 " + command
			row, ok := tt.AccessNamed(summary)
			if !ok {
				t.Fatal(tt.Texts())
			}
			if row.Bounds.Y+summaryHeight > windowHeight || row.Bounds.Y+row.Bounds.H > windowHeight {
				t.Fatalf("测试窗口放不下这一行：%v，完整行高 %d，窗口高 %d", row.Bounds, summaryHeight, windowHeight)
			}
			if row.Bounds.H != summaryHeight {
				t.Fatalf("摘要行高 = %g，期望 %d", row.Bounds.H, summaryHeight)
			}
			assertToolText(t, d, tt, summary, "执行", command)
			if !tt.HasText("term_0123 最近 40 行") {
				t.Fatal(tt.Texts())
			}
			if dir := os.Getenv("OPENVAALA_DESKTOP_TEST_CAPTURE"); dir != "" {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				f, err := os.Create(filepath.Join(dir, "tool-summaries-"+theme+".png"))
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if err := png.Encode(f, tt.Image()); err != nil {
					t.Fatal(err)
				}
			}
			if err := tt.Click(file); err != nil {
				t.Fatal(err)
			}
			if opened, ok := d.workspace.selectedPane.getSelectedTab().(*fileTab); !ok || opened.location.Path != file {
				t.Fatal("clickable path did not open its source")
			}
		})
	}
}

const toolTextPhases = 64

// renderToolTextReference 单独渲染摘要文字，返回文字墨迹所在区域。
func renderToolTextReference(d *Desktop, bounds ui.Rect, bg color.RGBA, text string, role kit.TextRole, phase int) (*image.RGBA, image.Rectangle) {
	ref := ui.NewTester(func() {
		d.applyAppearance()
		theme := kit.GetTheme()
		ty := theme.Typography
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.RGBA(bg.R, bg.G, bg.B, 1)), s.Align(s.Center), s.Padding(0, 0, 0, float32(phase)/toolTextPhases)).Children(func() {
			var element ui.Element
			if role == kit.TextCode {
				spans := []ui.Span{{Text: text, Style: s.Of(s.Font(ty.MonoFont), s.FontSize(ty.CodeSize))}}
				element = ui.Spans(func() []ui.Span { return spans })
			} else {
				element = ui.Text(text)
			}
			theme.TextRole(element, kit.TextUI).Style(s.TextColor(theme.Colors.TextSecondary))
		})
	}, bounds.W, bounds.H)
	want := ref.Image()
	ref.Close()
	return want, toolTextInk(want, want.Bounds(), bg)
}

// toolTextInk 包住矩形内所有非背景像素。
func toolTextInk(frame *image.RGBA, area image.Rectangle, bg color.RGBA) (ink image.Rectangle) {
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			if frame.RGBAAt(x, y) != bg {
				ink = ink.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return ink
}

// assertToolText 在实际摘要行内匹配完整字形，动作使用界面文字，路径或命令使用代码文字。
func assertToolText(t *testing.T, d *Desktop, tt *ui.Tester, label, action, argument string) {
	t.Helper()
	row, ok := tt.AccessNamed(label)
	if !ok {
		t.Fatal(label)
	}
	bounds := row.Bounds
	frame := tt.Image()
	x0, y0 := int(math.Floor(float64(bounds.X))), int(math.Floor(float64(bounds.Y)))
	x1, y1 := int(math.Ceil(float64(bounds.X+bounds.W))), int(math.Ceil(float64(bounds.Y+bounds.H)))
	bg := frame.RGBAAt(x0, y0)
	// 1. 同一主题下单独排版，不限制宽度，保留末字和各段真实字号、字重、颜色。
	for _, part := range []struct {
		text string
		role kit.TextRole
	}{{action, kit.TextUI}, {argument, kit.TextCode}} {
		matched := false
		bestDiff := math.MaxInt
		var referenceWidth int
		// 整段文字的字距可以是小数；逐个采样起点，仍要求整段字形和颜色逐像素匹配。
		const phases = toolTextPhases
		for phase := range phases {
			want, ink := renderToolTextReference(d, bounds, bg, part.text, part.role, phase)
			if ink.Empty() {
				t.Fatal(part.text)
			}
			// 2. 不依赖控件拆分方式，只要求完整文字在同一行按序出现。
			for x := x0; x+ink.Dx() <= x1 && !matched; x++ {
			next:
				for y := y0; y+ink.Dy() <= y1; y++ {
					diff := 0
					for j := range ink.Dy() {
						for i := range ink.Dx() {
							if frame.RGBAAt(x+i, y+j) != want.RGBAAt(ink.Min.X+i, ink.Min.Y+j) {
								diff++
								if diff >= bestDiff {
									continue next
								}
							}
						}
					}
					if diff != 0 {
						bestDiff, referenceWidth = diff, ink.Dx()
						continue
					}
					matched = true
					x0 = x + ink.Dx()
					break
				}
			}
			if matched {
				break
			}
		}
		if !matched {
			if bestDiff == math.MaxInt {
				t.Fatalf("%q 字形、颜色或末字不完整：%v；参考文字放不进摘要行的比较区域", part.text, bounds)
			}
			ink := toolTextInk(frame, image.Rect(x0, y0, x1, y1), bg)
			t.Fatalf("%q 字形、颜色或末字不完整：%v；剩余墨迹宽度=%d px，完整参考宽度=%d px，最少差异=%d 像素", part.text, bounds, ink.Dx(), referenceWidth, bestDiff)
		}
	}
}
