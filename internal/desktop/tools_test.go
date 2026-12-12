package desktop

import (
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/egoist/mygo/ui"
)

// TestProcessGroupToolImages 检查配对和未配对的结果均可从收起的过程组预览图片。
func TestProcessGroupToolImages(t *testing.T) {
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
			rows, results := buildMessageRows(d.getSelectedSessionTab().items, nil, d.preferences.ProcessAggregation)
			if got := getProcessGroupImages(rows[0].ProcessGroupIndexes, d.getSelectedSessionTab().items, results); !slices.Equal(got, []*defs.ImageContent{preview}) {
				t.Fatalf("group images = %v", got)
			}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() { d.itemsView(d.getSelectedSessionTab(), c) })
			}, 640, 600)
			imageBounds, visible := tester.Find(preview.Alt)
			if !visible || imageBounds.W <= 0 || imageBounds.H <= 0 || tt.paired && tester.HasText(tt.memberTitle) {
				t.Fatalf("collapsed group image=%+v visible=%v texts=%q", imageBounds, visible, tester.Texts())
			}
			tester.ClickAt(imageBounds.X+imageBounds.W/2, imageBounds.Y+imageBounds.H/2)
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
				group, _ := tester.Find(tt.groupTitle)
				tester.ClickAt(group.X+48, group.Y+group.H+18)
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

// TestGetToolIcon 检查协作工具与普通工具使用各自的图标。
func TestGetToolIcon(t *testing.T) {
	for _, tt := range []struct {
		name string
		want *ui.SVG
	}{
		{name: "list_executors", want: kit.IconBot},
		{name: "custom_tool", want: kit.IconWrench},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := getToolIcon(tt.name); got != tt.want {
				t.Errorf("getToolIcon(%q) = %p, want %p", tt.name, got, tt.want)
			}
		})
	}
}

// TestToolOutputContent 检查真实字符串进度及各种合法 JSON 根值不丢失。
func TestToolOutputContent(t *testing.T) {
	// 1. 命令进度使用工具实际发送的 JSON 字符串。
	t.Run("command progress", func(t *testing.T) {
		d := testDesktop()
		d.getSelectedSessionTab().applyToolProgress(&runtimeclient.ToolProgress{Progress: agent.AgentToolProgress{CallID: "call", Content: json.RawMessage(`"hello native\n"`)}})
		call := &defs.ToolCall{CallID: "call", Name: "bash", Arguments: `{"command":"echo hello"}`, Status: defs.ToolCallReady}
		d.getSelectedSessionTab().itemExpanded["tool-call"] = true
		tester := ui.NewTester(func(c *ui.Context) {
			d.applyAppearance(c)
			ui.Column(c).Fill().Children(func() {
				d.toolView(d.getSelectedSessionTab(), c, call, nil, viewItem{Item: &defs.Item{ToolCall: call}})
			})
		}, 640, 800)
		if !tester.HasText("hello native") {
			t.Fatalf("missing live output: %q", tester.Texts())
		}
	})
	// 2. MCP 与未知工具允许对象、列表和标量；复制保留完整 JSON。
	for _, tt := range []struct{ name, raw, want string }{{"object", `{"value":"object output"}`, "object output"}, {"array", `["array output",1]`, "array output"}, {"string", `"string output"`, "string output"}, {"number", `42`, "42"}, {"null", `null`, "null"}} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			call := &defs.ToolCall{CallID: "unknown-call", Name: "mcp__fixture__unknown", Arguments: `{"argument":"input"}`, Status: defs.ToolCallReady}
			result := &defs.ToolResult{CallID: call.CallID, Content: json.RawMessage(tt.raw)}
			d.getSelectedSessionTab().itemExpanded["tool-"+call.CallID] = true
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() {
					d.toolView(d.getSelectedSessionTab(), c, call, result, viewItem{Item: &defs.Item{ToolCall: call}})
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

// TestCommandFailurePresentation 检查非零退出影响工具标题，不将主动停止判为失败。
func TestCommandFailurePresentation(t *testing.T) {
	for _, tt := range []struct {
		name, raw string
		failed    bool
	}{{"exit failure", `{"status":"exited","exit_code":1}`, true}, {"stopped", `{"status":"exited","exit_code":137,"stop_reason":"stopped"}`, false}, {"transport failure", `{"status":"failed"}`, true}, {"success", `{"status":"exited","exit_code":0}`, false}} {
		t.Run(tt.name, func(t *testing.T) {
			d := testDesktop()
			call := &defs.ToolCall{CallID: "call", Name: "bash", Arguments: `{}`, Status: defs.ToolCallReady}
			result := &defs.ToolResult{CallID: "call", Content: json.RawMessage(tt.raw)}
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() {
					d.toolView(d.getSelectedSessionTab(), c, call, result, viewItem{Item: &defs.Item{ToolCall: call}})
				})
			}, 640, 480)
			tester.SetLocale("zh-Hans")
			if tester.HasText("失败") != tt.failed {
				t.Fatalf("texts=%q", tester.Texts())
			}
		})
	}
}

// TestToolDetailLayout 检查命令、路径详情先给等宽标签，再用两列事实行显示参数和结果字段。
func TestToolDetailLayout(t *testing.T) {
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
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() {
					d.toolView(d.getSelectedSessionTab(), c, call, result, viewItem{Item: &defs.Item{ToolCall: call}})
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
			var result *defs.ToolResult
			tester := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				ui.Column(c).Fill().Children(func() {
					d.toolView(d.getSelectedSessionTab(), c, call, result, viewItem{Item: &defs.Item{ToolCall: call}})
				})
			}, 800, 600)
			call.Arguments = tt.updatedArgs
			result = &defs.ToolResult{CallID: "call", Content: json.RawMessage(tt.updatedResult)}
			tester.Frame()
			if !tester.HasText(tt.wantSummary) {
				t.Fatalf("updated summary %q missing in %q", tt.wantSummary, tester.Texts())
			}
			if err := tester.Click(tt.wantSummary); err != nil {
				t.Fatal(err)
			}
			tester.Advance(300 * time.Millisecond)
			if !tester.HasText(tt.wantDetailValue) {
				t.Fatalf("updated detail %q missing in %q", tt.wantDetailValue, tester.Texts())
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			w := newDesktopConversation(readingTarget{ConversationID: "c", SessionID: "root", server: d.serverConnection}, defs.Conversation{RootSessionID: "root", ExecutorSettings: defs.ExecutorSettings{WorkspaceDirectories: map[string]string{"local": "/local", "remote": "/remote", "moved": "/new"}}})
			tab := newSessionTab(w, "child", 0)
			tab.turns["turn"] = defs.Turn{ID: "turn", ConversationID: "c", SessionID: "child", Executors: []defs.TurnExecutor{{ID: "local", WorkspaceDirectory: "/local"}, {ID: "remote", WorkspaceDirectory: "/remote"}, {ID: "moved", WorkspaceDirectory: "/old"}}}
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
		{"binary", "read_file", `{"path":"pic"}`, &defs.ToolResult{Images: []*defs.ImageContent{{}}}, []toolFilePath{{"pic", false}}},
		{"large", "read_file", `{"path":"large"}`, &defs.ToolResult{Content: json.RawMessage(`{"size":4194305}`)}, []toolFilePath{{"large", false}}},
		{"error", "write_file", `{"path":"a"}`, &defs.ToolResult{Error: &defs.ToolError{}}, []toolFilePath{{"a", false}}},
		{"multiple files", "apply_patch", `{"patch":"*** Begin Patch\n*** Add File: src/a\n+text\n*** Delete File: src/b\n*** End Patch"}`, &defs.ToolResult{}, []toolFilePath{{"src/a", true}, {"src/b", false}}},
		{"command", "bash", `{"command":"cat a","cwd":"tmp","path":"a"}`, &defs.ToolResult{}, nil},
		{"directory", "glob", `{"path":"src"}`, &defs.ToolResult{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := getToolFilePaths(&defs.ToolCall{Name: tc.tool, Arguments: tc.args}, tc.result)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// TestDelegationSummary 检查收起的工具行分别显示模型、推理强度和任务名。
func TestDelegationSummary(t *testing.T) {
	d := testDesktop()
	call := &defs.ToolCall{Name: "spawn_agent", CallID: "delegate", Status: defs.ToolCallReady, Arguments: `{"model":"review-model","reasoning_effort":"high","task_name":"inspect files"}`}
	tt := ui.NewTester(func(c *ui.Context) {
		d.applyAppearance(c)
		d.toolView(d.getSelectedSessionTab(), c, call, &defs.ToolResult{CallID: "delegate"}, viewItem{Item: &defs.Item{ToolCall: call}})
	}, 640, 180)
	if !tt.HasText("review-model high inspect files") {
		t.Fatal(tt.Texts())
	}
}

// TestToolSummaryTypography 用实际控件绘制工具单卡和折叠过程组；卡片内含可跳转文件和混合文字。
func TestToolSummaryTypography(t *testing.T) {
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
			tt := ui.NewTester(func(c *ui.Context) {
				d.applyAppearance(c)
				th := kit.GetTheme(c)
				ui.Column(c).Fill().Padding(16).Background(th.Colors.Panel).Children(func() {
					for i, tc := range cases {
						result := &defs.ToolResult{CallID: tc.name, Content: json.RawMessage(`{}`)}
						if tc.readable {
							result.Executor = "local"
						}
						d.toolView(tab, c.Key(tc.name), items[i].Item.ToolCall, result, items[i])
					}
					kit.Divider(c, kit.DividerHorizontal)
					kit.ActivityCard(c, new(bool), d.getProcessSummary(tab, messageRow{Index: 0, ProcessGroupIndexes: []int{0}}, items, nil, true), nil, func() {})
				})
			}, 680, 360)
			if !tt.HasText("执行 1 次工具 执行 go test ./parser/...") {
				t.Fatal(tt.Texts())
			}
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
