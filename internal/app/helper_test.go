package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/storage"
)

// getTestTranslator 返回指定界面语言的文案查询函数。
func getTestTranslator(language string) func(string) string {
	translations := loadTranslations()[language]
	return func(key string) string { return translations[key] }
}

// TestFormatRelativeTime 检查相对时间按档位和界面语言本地化。
func TestFormatRelativeTime(t *testing.T) {
	now := time.Date(2026, 10, 31, 15, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }
	for _, tt := range []struct {
		name      string
		updatedAt int64
		zh, en    string
	}{
		{"seconds", ago(10 * time.Second), "刚刚", "just now"},
		{"future clock skew", now.Add(time.Minute).UnixMilli(), "刚刚", "just now"},
		{"minutes", ago(3 * time.Minute), "3 分钟前", "3m ago"},
		{"hours", ago(2 * time.Hour), "2 小时前", "2h ago"},
		{"yesterday", ago(30 * time.Hour), "昨天", "yesterday"},
		{"days", ago(3 * 24 * time.Hour), "3 天前", "3d ago"},
		{"weeks", ago(15 * 24 * time.Hour), "2 周前", "2w ago"},
		{"years", ago(800 * 24 * time.Hour), "2 年前", "2y ago"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatRelativeTime(tt.updatedAt, now, getTestTranslator("zh-CN")); got != tt.zh {
				t.Fatalf("zh=%q want %q", got, tt.zh)
			}
			if got := formatRelativeTime(tt.updatedAt, now, getTestTranslator("en")); got != tt.en {
				t.Fatalf("en=%q want %q", got, tt.en)
			}
		})
	}
}

// TestGetErrorMessage 检查已知错误映射成本地化说明，其余落到通用说明。
func TestGetErrorMessage(t *testing.T) {
	d := &Desktop{translations: loadTranslations(), preferences: preferences{Language: "zh-CN"}}
	for _, tt := range []struct {
		name string
		err  error
		want string
	}{
		{"no model", &runtimeclient.ResponseError{Code: -32000, Message: "no model is configured; run openvaala to set up a model provider"}, "还没有模型服务"},
		{"default model missing", &runtimeclient.ResponseError{Code: -32000, Message: `configuration: /test/config.yaml: models.default_model: default model foo/bar is not configured; restore it in /test/models/foo.yaml, or change or remove this setting`}, "默认模型找不到了。请恢复它所在的服务配置文件，或者改掉 config.yaml 里的 models.default_model，然后重试"},
		{"executor not found", &runtimeclient.ResponseError{Code: -32000, Message: `executor "ssh" is not configured; available: local`}, "找不到这个 Executor，请检查工作位置"},
		{"conversation not found", fmt.Errorf("conversation/archive: %w", runtime.ErrConversationNotFound), "对话不存在，可能已在别处被删除"},
		{"session busy", fmt.Errorf("x: %w", session.ErrSessionBusy), "对话正在运行，请稍后再试"},
		{"connection lost", fmt.Errorf("conversation/create: %w", runtimeclient.ErrConnectionLost), "与本机服务的连接已断开"},
		{"timeout", fmt.Errorf("wait: %w", context.DeadlineExceeded), "请求超时"},
		{"unknown", &runtimeclient.ResponseError{Code: -32000, Message: "disk is full"}, "操作失败"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := d.getErrorMessage(tt.err); got != tt.want {
				t.Fatalf("message=%q want %q", got, tt.want)
			}
		})
	}
	d.preferences.Language = "en"
	if got := d.getErrorMessage(runtimeclient.ErrConnectionLost); !strings.Contains(got, "connection") {
		t.Fatalf("english message=%q", got)
	}
}

func TestGetConnectionErrorSummary(t *testing.T) {
	d := &Desktop{translations: loadTranslations(), preferences: preferences{Language: "zh-CN"}}
	for _, tt := range []struct {
		name string
		code syscall.Errno
	}{
		{"ECONNREFUSED", syscall.ECONNREFUSED},
		{"WSAECONNREFUSED", 10061},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := &net.OpError{Op: "dial", Net: "tcp", Err: tt.code}
			if got := d.getConnectionErrorSummary(err); got != "连接被拒绝" {
				t.Fatalf("summary = %q, want 连接被拒绝", got)
			}
		})
	}
}

// TestGetFirstStringArgument 检查通用工具摘要按书写顺序取第一个字符串参数。
func TestGetFirstStringArgument(t *testing.T) {
	for _, tt := range []struct{ name, arguments, want string }{
		{"first string", `{"query":"find me","limit":3}`, "find me"},
		{"skips non strings", `{"limit":3,"flags":["a"],"path":"/tmp/x","name":"y"}`, "/tmp/x"},
		{"no string", `{"limit":3}`, ""},
		{"not an object", `[1,2]`, ""},
		{"empty", ``, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := getFirstStringArgument(tt.arguments); got != tt.want {
				t.Fatalf("got %q want %q", got, tt.want)
			}
		})
	}
}

// TestGetFacts 检查事实行按给定顺序只保留存在且非空的字段。
func TestGetFacts(t *testing.T) {
	// 1. 缺失和 null 字段不出现，数字与布尔按原值格式化。
	source := map[string]any{"cwd": "/work", "size": float64(42), "eof": true, "missing": nil}
	for _, tt := range []struct {
		name string
		keys []string
		want []kit.Fact
	}{
		{"ordered", []string{"size", "cwd", "eof"}, []kit.Fact{{Label: "size", Value: "42"}, {Label: "cwd", Value: "/work"}, {Label: "eof", Value: "true"}}},
		{"skips absent and null", []string{"missing", "absent", "cwd"}, []kit.Fact{{Label: "cwd", Value: "/work"}}},
		{"none", []string{"absent"}, []kit.Fact{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := getFacts(source, tt.keys...); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("facts=%v want %v", got, tt.want)
			}
		})
	}
}

// TestGetSlashQuery 检查只有光标所在的词以 / 开头时才触发技能补全，并取到光标为止的部分。
func TestGetSlashQuery(t *testing.T) {
	for _, tt := range []struct {
		name      string
		text      string
		caret     int
		wantQuery string
		wantSlash bool
	}{
		{"slash only", "/", 1, "", true},
		{"prefix", "/re", 3, "re", true},
		{"caret inside word", "/review", 3, "re", true},
		{"second word", "check /pd", 9, "pd", true},
		{"after slash word", "/pdf ", 5, "", false},
		{"path is not a trigger", "see a/b", 7, "", false},
		{"absolute path still starts with slash", "/usr/bin", 8, "usr/bin", true},
		{"plain text", "hello", 5, "", false},
		{"chinese before slash", "中文 /re 后文", 6, "re", true},
		{"empty", "", 0, "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			query, isSlash := getSlashQuery(tt.text, tt.caret)
			if query != tt.wantQuery || isSlash != tt.wantSlash {
				t.Fatalf("query=%q isSlash=%v want %q %v", query, isSlash, tt.wantQuery, tt.wantSlash)
			}
		})
	}
}

// TestGetSkillMatches 检查技能按名称或命名空间后的短名前缀匹配，保持目录顺序。
func TestGetSkillMatches(t *testing.T) {
	skills := []skill.SkillInfo{{Name: "pdf-reader"}, {Name: "plugin:review"}, {Name: "Release-Notes"}}
	for _, tt := range []struct {
		name  string
		query string
		want  []string
	}{
		{"all", "", []string{"pdf-reader", "plugin:review", "Release-Notes"}},
		{"prefix", "pd", []string{"pdf-reader"}},
		{"short name after namespace", "rev", []string{"plugin:review"}},
		{"case insensitive", "rel", []string{"Release-Notes"}},
		{"none", "zzz", []string{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := []string{}
			for _, match := range getSkillMatches(skills, tt.query) {
				got = append(got, match.Name)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("matches=%v want %v", got, tt.want)
			}
		})
	}
}

// TestGetSkillCatalogKey 检查已有对话只按对话缓存，草稿按 Agent、Executor 和目录各自缓存。
func TestGetSkillCatalogKey(t *testing.T) {
	for _, tt := range []struct {
		name string
		a, b skillCatalogKey
		same bool
	}{
		{"conversation ignores draft fields", getSkillCatalogKey("c1", "default", "local", "/a"), getSkillCatalogKey("c1", "other", "ssh", "/b"), true},
		{"different conversations", getSkillCatalogKey("c1", "", "", ""), getSkillCatalogKey("c2", "", "", ""), false},
		{"same draft", getSkillCatalogKey("", "default", "local", "/a"), getSkillCatalogKey("", "default", "local", "/a"), true},
		{"draft directory differs", getSkillCatalogKey("", "default", "local", "/a"), getSkillCatalogKey("", "default", "local", "/b"), false},
		{"draft executor differs", getSkillCatalogKey("", "default", "local", "/a"), getSkillCatalogKey("", "default", "sandbox", "/a"), false},
		{"draft agent differs", getSkillCatalogKey("", "default", "local", "/a"), getSkillCatalogKey("", "reviewer", "local", "/a"), false},
		{"draft differs from conversation", getSkillCatalogKey("", "default", "local", ""), getSkillCatalogKey("c1", "default", "local", ""), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if (tt.a == tt.b) != tt.same {
				t.Fatalf("%+v == %+v is %v, want %v", tt.a, tt.b, tt.a == tt.b, tt.same)
			}
		})
	}
}

// TestSplitTargetDirectory 检查目录输入拆成要列出的上级目录和同层名称前缀。
func TestSplitTargetDirectory(t *testing.T) {
	for _, tt := range []struct{ input, wantParent, wantPrefix string }{
		{"", ".", ""},
		{"pro", ".", "pro"},
		{"/home/user/pro", "/home/user/", "pro"},
		{"/home/user/", "/home/user/", ""},
		{"~", "~/", ""},
		{"..", "../", ""},
		{" /tmp/x ", "/tmp/", "x"},
		{`C:\Users\al`, `C:\Users\`, "al"},
		{`D:/repo/a`, `D:/repo/`, "a"},
		{`\\host\share\new`, `\\host\share\`, "new"},
	} {
		t.Run(tt.input, func(t *testing.T) {
			parent, prefix := splitTargetDirectory(tt.input)
			if parent != tt.wantParent || prefix != tt.wantPrefix {
				t.Fatalf("parent=%q prefix=%q want %q %q", parent, prefix, tt.wantParent, tt.wantPrefix)
			}
		})
	}
}

// TestWorkLocationDisplay 验证目录、项目和机器分层展示，类型不由标识符推断。
func TestWorkLocationDisplay(t *testing.T) {
	for _, tc := range []struct {
		name                                   string
		kind                                   defs.ExecutorKind
		dir, description, project, label, host string
		temporary                              bool
	}{
		{"local", defs.ExecutorKindLocal, "/work/app", "My computer", "", "app", "", false},
		{"ssh", defs.ExecutorKindSSH, "/work/app", "Studio Mac", "", "app", "Studio Mac", false},
		{"empty", defs.ExecutorKindLocal, "", "", "", "", "", false},
		{"virtual", defs.ExecutorKindVirtual, "/data", "Sandbox", "", "临时空间", "Sandbox", true},
		{"memory", defs.ExecutorKindMemory, "", "Memory", "", "临时空间", "Memory", true},
		{"project", defs.ExecutorKindSSH, "/work/app", "Studio Mac", "Fieldnotes", "Fieldnotes", "Studio Mac", false},
		{"client", defs.ExecutorKindClient, "/work/中文项目目录名字很长很长", "", "", "中文项目目录名字很长很长", "target", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesktop()
			d.preferences.Language = "zh-CN"
			d.newExecutor, d.newDirectory = "target", tc.dir
			d.executors = []conversation.ExecutorDetails{{ID: "target", Kind: tc.kind, Description: tc.description, WorkspaceDirectory: "/fallback"}}
			d.projects = []runtimeprotocol.Project{{ExecutorID: "other", Directory: tc.dir, Name: "Other"}, {ExecutorID: "target", Directory: tc.dir, Name: tc.project}}
			label, host, icon := d.getWorkLocationDisplay(d.serverConnection, d.getVisibleConversation().record)
			if label != tc.label || host != tc.host || (icon == kit.IconFiles) != tc.temporary || !tc.temporary && icon != kit.IconFolder {
				t.Fatalf("目录=%q，机器=%q，临时空间=%t", label, host, icon == kit.IconFiles)
			}
		})
	}
}

// TestGetModelOptions 检查模型按服务分组，不插入空值选项。
func TestGetModelOptions(t *testing.T) {
	models := []*defs.ModelDefinition{
		{Ref: defs.ModelRef{ProviderID: "a", ModelID: "one"}},
		{Ref: defs.ModelRef{ProviderID: "b", ModelID: "x"}, DisplayName: "X Model"},
		{Ref: defs.ModelRef{ProviderID: "a", ModelID: "two"}, DisplayName: "Two"},
	}
	choices := []sessionModelChoice{
		{Agent: runtime.AgentInfo{Name: "default"}, Model: models[0]},
		{Agent: runtime.AgentInfo{Name: "writer"}, Model: models[1]},
		{Agent: runtime.AgentInfo{Name: "default"}, Model: models[2]},
		{Agent: runtime.AgentInfo{Name: "writer"}, Model: models[0]},
	}
	got, byKey := getModelOptions(choices)
	var headers []string
	for _, row := range got {
		if row.Header {
			headers = append(headers, row.Label)
			continue
		}
		if row.Value == "" || byKey[row.Value].Model == nil {
			t.Fatalf("无模型选项：%+v", row)
		}
	}
	if want := []string{"a", "writer / b", "writer / a"}; !reflect.DeepEqual(headers, want) || len(byKey) != len(choices) {
		t.Fatalf("分组 = %v，选项 = %v", headers, got)
	}
}

// TestGetReasoningEfforts 检查推理强度取所选模型的档位，没选模型时取 Agent 默认模型的。
func TestGetReasoningEfforts(t *testing.T) {
	list := runtime.ModelList{
		AgentDefaultModel: defs.ModelRef{ProviderID: "a", ModelID: "think"},
		Models: []*defs.ModelDefinition{
			{Ref: defs.ModelRef{ProviderID: "a", ModelID: "think"}, ReasoningEfforts: []string{"low", "high"}},
			{Ref: defs.ModelRef{ProviderID: "a", ModelID: "plain"}},
		},
	}
	for _, tt := range []struct {
		name, model string
		list        runtime.ModelList
		want        []string
	}{
		{"selected model", "a/think", list, []string{"low", "high"}},
		{"model without levels", "a/plain", list, nil},
		{"agent default model", "", list, []string{"low", "high"}},
		{"unknown model", "a/gone", list, nil},
		{"no agent default", "", runtime.ModelList{Models: list.Models}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := getReasoningEfforts(tt.list, tt.model); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("efforts=%v want %v", got, tt.want)
			}
		})
	}
}

// TestGetPreviousUserMessage 检查从最近一条往前取自己发的文字消息。
func TestGetPreviousUserMessage(t *testing.T) {
	user := func(text string) viewItem {
		return viewItem{Item: &defs.Item{Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: text}}}}}}
	}
	reply := viewItem{Item: &defs.Item{Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "assistant"}}}}}}
	items := []viewItem{user("first"), reply, user("second"), reply}
	for _, tt := range []struct {
		offset int
		want   string
		found  bool
	}{{1, "second", true}, {2, "first", true}, {3, "", false}} {
		got, found := getPreviousUserMessage(items, tt.offset)
		if got != tt.want || found != tt.found {
			t.Fatalf("offset %d: got %q %v want %q %v", tt.offset, got, found, tt.want, tt.found)
		}
	}
}

// TestGetDirectoryErrorDetail 检查目录错误只保留 serve 给出的原因。
func TestGetDirectoryErrorDetail(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		want string
	}{
		{"prefixed", errors.New("executor/resolveDirectory: invalid executor settings: not a directory: /tmp/x"), "not a directory: /tmp/x"},
		{"other", errors.New("connection lost"), "connection lost"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := getDirectoryErrorDetail(tt.err); got != tt.want {
				t.Fatalf("detail=%q want %q", got, tt.want)
			}
		})
	}
}

// TestGetUniqueTitles 检查同名标题从第二个起追加序号，已带后缀的标题也不会撞名。
func TestGetUniqueTitles(t *testing.T) {
	for _, tt := range []struct {
		name   string
		titles []string
		want   []string
	}{
		{"no titles", nil, []string{}},
		{"all different", []string{"local  a", "local  b"}, []string{"local  a", "local  b"}},
		{"two the same", []string{"local  001", "local  001"}, []string{"local  001", "local  001 (2)"}},
		{"three the same around another", []string{"x", "y", "x", "x"}, []string{"x", "y", "x (2)", "x (3)"}},
		{"explicit suffix is taken", []string{"x", "x (2)", "x"}, []string{"x", "x (2)", "x (3)"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := getUniqueTitles(tt.titles); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("titles=%q want %q", got, tt.want)
			}
		})
	}
}

// TestGetSessionCrumbs 检查面包屑从主 Agent 排到当前 Session：中间各级用任务名，其次 Agent 名；父链断开或成环时不死循环。
func TestGetSessionCrumbs(t *testing.T) {
	info := func(id, parent, task, agent string) runtime.SessionRuntimeInfo {
		return runtime.SessionRuntimeInfo{Session: defs.Session{ID: defs.SessionID(id), ParentSessionID: defs.SessionID(parent), TaskName: task, AgentName: agent}}
	}
	tree := []runtime.SessionRuntimeInfo{info("root", "", "", "default"), info("a", "root", "review", "worker"), info("b", "a", "", "helper")}
	for _, tt := range []struct {
		name    string
		infos   []runtime.SessionRuntimeInfo
		current defs.SessionID
		want    []string
	}{
		{"root only", tree, "root", []string{"主 Agent"}},
		{"child", tree, "a", []string{"主 Agent", "review"}},
		{"grandchild falls back to agent name", tree, "b", []string{"主 Agent", "review", "helper"}},
		{"unknown current", tree, "missing", []string{}},
		{"broken parent chain starts at the highest known level", []runtime.SessionRuntimeInfo{info("b", "gone", "", "helper")}, "b", []string{"helper"}},
		{"cyclic parents stop", []runtime.SessionRuntimeInfo{info("x", "y", "x-task", ""), info("y", "x", "y-task", "")}, "x", []string{"y-task", "x-task"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			names := []string{}
			for _, crumb := range getSessionCrumbs(tt.infos, "root", tt.current, "主 Agent") {
				names = append(names, crumb.Name)
			}
			if !reflect.DeepEqual(names, tt.want) {
				t.Fatalf("crumbs=%q want %q", names, tt.want)
			}
		})
	}
}

// TestGetTurnInputSummary 检查 Turn 的输入摘要：范围内第一条用户消息优先，排队插入在范围之前时取之前最近的一条，过长截断。
func TestGetTurnInputSummary(t *testing.T) {
	user := func(ordinal storage.Ordinal, text string) viewItem {
		return viewItem{Ordinal: ordinal, Item: &defs.Item{ID: defs.ItemID(fmt.Sprint(ordinal)), Kind: defs.ItemMessage, Message: &defs.Message{From: &defs.Address{Kind: defs.IdentityUser}, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: text}}}}}}
	}
	assistant := viewItem{Ordinal: 3, Item: &defs.Item{ID: "reply", Kind: defs.ItemMessage, Message: &defs.Message{Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "回复"}}}}}}
	items := []viewItem{user(1, "第一问\n换行"), assistant, user(4, "第二问"), user(8, "第三问")}
	for _, tt := range []struct {
		name string
		turn defs.Turn
		max  int
		want string
	}{
		{"first turn", defs.Turn{ItemsRange: defs.TurnItemRange{FirstOrdinal: 1, LastOrdinal: 3}}, 60, "第一问 换行"},
		{"second turn", defs.Turn{ItemsRange: defs.TurnItemRange{FirstOrdinal: 4, LastOrdinal: 7}}, 60, "第二问"},
		{"running turn has no last ordinal", defs.Turn{ItemsRange: defs.TurnItemRange{FirstOrdinal: 8}}, 60, "第三问"},
		{"input queued before the turn range", defs.Turn{ItemsRange: defs.TurnItemRange{FirstOrdinal: 5, LastOrdinal: 7}}, 60, "第二问"},
		{"turn without saved items", defs.Turn{}, 60, ""},
		{"truncated", defs.Turn{ItemsRange: defs.TurnItemRange{FirstOrdinal: 1, LastOrdinal: 3}}, 2, "第一…"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := getTurnInputSummary(tt.turn, items, tt.max); got != tt.want {
				t.Fatalf("summary=%q want %q", got, tt.want)
			}
		})
	}
}

// TestGetProtocolLabel 检查协议枚举显示成可读名称，未知协议原样显示。
func TestGetProtocolLabel(t *testing.T) {
	for _, tt := range []struct{ protocol, want string }{
		{"openai_chat", "OpenAI Chat"}, {"openai_responses", "OpenAI Responses"}, {"claude", "Claude"}, {"other", "other"},
	} {
		t.Run(tt.protocol, func(t *testing.T) {
			if got := getProtocolLabel(tt.protocol); got != tt.want {
				t.Fatalf("label = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestGetWorkLocation 检查对话的工作位置：默认 Executor 为空时是 local，没有记录目录时目录为空。
func TestGetWorkLocation(t *testing.T) {
	for _, tt := range []struct {
		name                        string
		settings                    defs.ExecutorSettings
		wantExecutor, wantDirectory string
	}{
		{"default executor with directory", defs.ExecutorSettings{DefaultExecutorID: "ssh-a", WorkspaceDirectories: map[string]string{"ssh-a": "/srv/app", "local": "/home"}}, "ssh-a", "/srv/app"},
		{"empty default executor is local", defs.ExecutorSettings{WorkspaceDirectories: map[string]string{"local": "/home", "ssh-a": "/srv/app"}}, "local", "/home"},
		{"default executor without directory", defs.ExecutorSettings{DefaultExecutorID: "ssh-a", WorkspaceDirectories: map[string]string{"local": "/home"}}, "ssh-a", ""},
		{"no settings", defs.ExecutorSettings{}, "local", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			executor, directory := getWorkLocation(defs.Conversation{ExecutorSettings: tt.settings})
			if executor != tt.wantExecutor || directory != tt.wantDirectory {
				t.Fatalf("location = %q %q, want %q %q", executor, directory, tt.wantExecutor, tt.wantDirectory)
			}
		})
	}
}

// TestGetRecentDirectories 检查最近用过的目录只取默认 Executor 是所选 Executor 的对话，保持从新到旧的顺序、去重并受数量限制。
func TestGetRecentDirectories(t *testing.T) {
	withDirectories := func(directories map[string]string) defs.Conversation {
		return defs.Conversation{ExecutorSettings: defs.ExecutorSettings{WorkspaceDirectories: directories}}
	}
	withSSH := func(directories map[string]string) defs.Conversation {
		return defs.Conversation{ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: "ssh", WorkspaceDirectories: directories}}
	}
	conversations := []defs.Conversation{
		withDirectories(map[string]string{"local": "/a", "ssh": "/s0"}),
		withDirectories(map[string]string{"local": "/b"}),
		withSSH(map[string]string{"local": "/root", "ssh": "/s1"}),
		withSSH(map[string]string{"ssh": "/s2"}),
		withDirectories(map[string]string{"local": "/a"}),
		withDirectories(map[string]string{"local": ""}),
		withDirectories(nil),
		withDirectories(map[string]string{"local": "/c"}),
		withDirectories(map[string]string{"local": "/d"}),
	}
	for _, tt := range []struct {
		name     string
		executor string
		limit    int
		want     []string
	}{
		{"dedupes and skips empty directories", "local", 5, []string{"/a", "/b", "/c", "/d"}},
		{"stops at the limit", "local", 2, []string{"/a", "/b"}},
		{"only conversations whose default executor is the chosen one", "ssh", 5, []string{"/s1", "/s2"}},
		{"executor without directories", "other", 5, []string{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := getRecentDirectories(conversations, tt.executor, tt.limit); !slices.Equal(got, tt.want) {
				t.Fatalf("directories = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestParseRemoteServerInput 检查连接串解析：支持 web 链接、ws 链接、裸 host:port 及非法 scheme 报错。
func TestParseRemoteServerInput(t *testing.T) {
	tests := []struct {
		name           string
		rawURL         string
		fallbackToken  string
		wantURL        string
		wantToken      string
		wantDefault    string
		wantExtracted  bool
		wantErrContain string
	}{
		{
			name:          "http web url with hash token",
			rawURL:        "http://10.0.0.5:8790/web/v1/#token=secret-abc",
			fallbackToken: "old-token",
			wantURL:       "ws://10.0.0.5:8790/api/v1/openvaala",
			wantToken:     "secret-abc",
			wantDefault:   "10.0.0.5",
			wantExtracted: true,
		},
		{
			name:          "https web url with hash token",
			rawURL:        "https://gpu.vaala.dev/web/v1/#token=tok%201",
			wantURL:       "wss://gpu.vaala.dev/api/v1/openvaala",
			wantToken:     "tok 1",
			wantDefault:   "gpu.vaala.dev",
			wantExtracted: true,
		},
		{
			name:          "ws url with query token",
			rawURL:        "ws://10.0.0.5:8790/api/v1/openvaala?token=qtok",
			wantURL:       "ws://10.0.0.5:8790/api/v1/openvaala",
			wantToken:     "qtok",
			wantDefault:   "10.0.0.5",
			wantExtracted: true,
		},
		{
			name:          "wss custom path keeps path and fallback token",
			rawURL:        "wss://proxy.example.com/custom/ws",
			fallbackToken: "manual-token",
			wantURL:       "wss://proxy.example.com/custom/ws",
			wantToken:     "manual-token",
			wantDefault:   "proxy.example.com",
			wantExtracted: false,
		},
		{
			name:          "bare host port defaults to ws",
			rawURL:        "10.0.0.8:8790",
			fallbackToken: "t1",
			wantURL:       "ws://10.0.0.8:8790/api/v1/openvaala",
			wantToken:     "t1",
			wantDefault:   "10.0.0.8",
			wantExtracted: false,
		},
		{
			name:           "empty url rejected",
			rawURL:         "   ",
			wantErrContain: "required",
		},
		{
			name:           "unsupported scheme rejected",
			rawURL:         "ftp://10.0.0.5:21",
			wantErrContain: "unsupported",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input, err := parseRemoteServerInput(tt.rawURL, tt.fallbackToken)
			if tt.wantErrContain != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErrContain) {
					t.Fatalf("err = %v, want containing %q", err, tt.wantErrContain)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if input.URL != tt.wantURL || input.Token != tt.wantToken || input.DefaultName != tt.wantDefault || input.ExtractedToken != tt.wantExtracted {
				t.Fatalf("got (%q, %q, %q, %v), want (%q, %q, %q, %v)", input.URL, input.Token, input.DefaultName, input.ExtractedToken, tt.wantURL, tt.wantToken, tt.wantDefault, tt.wantExtracted)
			}
		})
	}
}

// TestSidebarProjectOrder 检查真实项目键和自动、手动顺序。
func TestSidebarProjectOrder(t *testing.T) {
	a, b := &serverConnection{serverID: "a"}, &serverConnection{serverID: "b"}
	projects := []sidebarProject{
		{a, runtimeprotocol.Project{Name: "first", ExecutorID: "local", Directory: "/same", LatestUpdatedAt: 20}},
		{b, runtimeprotocol.Project{Name: "tie", ExecutorID: "local", Directory: "/same", LatestUpdatedAt: 20}},
		{a, runtimeprotocol.Project{Name: "new", ExecutorID: "ssh", Directory: "/same", CreatedAt: 30}},
		{a, runtimeprotocol.Project{Name: "unassigned", LatestUpdatedAt: 100}},
	}
	for _, tc := range []struct {
		name        string
		order, want []string
	}{
		{"recent and stable ties", nil, []string{"new", "first", "tie", "unassigned"}},
		{"new first and unassigned last", []string{projects[3].key(), projects[1].key(), projects[0].key()}, []string{"new", "tie", "first", "unassigned"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var names []string
			for _, group := range sortSidebarProjects(projects, tc.order) {
				names = append(names, group.project.Name)
			}
			if !slices.Equal(names, tc.want) {
				t.Fatalf("projects=%v want %v", names, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		a, b  defs.WorkLocation
		equal bool
	}{
		{defs.WorkLocation{ExecutorID: "ssh"}, defs.WorkLocation{ExecutorID: "local"}, true},
		{defs.WorkLocation{ExecutorID: "x,'y", Directory: "z"}, defs.WorkLocation{ExecutorID: "x", Directory: "'y,z"}, false},
	} {
		if got := getSidebarProjectKey("a", tc.a) == getSidebarProjectKey("a", tc.b); got != tc.equal {
			t.Fatalf("key equality=%t for %v / %v", got, tc.a, tc.b)
		}
	}
}

// TestMergeVisibleProjectOrder 检查隐藏项保位，新增项目先获得可见位置。
func TestMergeVisibleProjectOrder(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		saved, visible, want []string
	}{
		{"offline middle", []string{"A", "X", "B"}, []string{"B", "A"}, []string{"B", "X", "A"}},
		{"new slot at front", []string{"A", "X", "B"}, []string{"A", "B", "N"}, []string{"A", "B", "X", "N"}},
		{"all visible move down", []string{"A", "B", "C"}, []string{"B", "A", "C"}, []string{"B", "A", "C"}},
		{"duplicate saved keys", []string{"A", "X", "A", "B", "X"}, []string{"B", "A"}, []string{"B", "X", "A"}},
		{"duplicate visible keys", []string{"A", "X"}, []string{"B", "B", "A", "A"}, []string{"B", "A", "X"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := mergeVisibleProjectOrder(tc.saved, tc.visible); !slices.Equal(got, tc.want) {
				t.Fatalf("order=%v want %v", got, tc.want)
			}
		})
	}
}

// TestTargetPath 检查跨平台绝对路径和候选拼接。
func TestTargetPath(t *testing.T) {
	for _, tc := range []struct {
		dir, child, joined string
		abs                bool
	}{
		{"/", "home", "/home", true},
		{`C:\repo`, "docs", `C:\repo\docs`, true},
		{`c:/repo/`, "docs", `c:\repo\docs`, true},
		{`\\host\share\`, "docs", `\\host\share\docs`, true},
		{`C:`, "docs", `C:\docs`, false},
		{`repo`, "docs", `repo/docs`, false},
	} {
		t.Run(tc.dir, func(t *testing.T) {
			if got := isTargetAbsPath(tc.dir); got != tc.abs {
				t.Fatalf("absolute = %t", got)
			}
			if got := joinTargetPath(tc.dir, tc.child); got != tc.joined {
				t.Fatalf("join = %q, want %q", got, tc.joined)
			}
		})
	}
}

// TestShouldShowLoadError 区分断连期间的传输错误和业务错误。
func TestShouldShowLoadError(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state runtimeclient.ConnectionState
		err   error
		want  bool
	}{
		{"no error", runtimeclient.ConnectionReconnecting, nil, false},
		{"wrapped connection error", runtimeclient.ConnectionReconnecting, fmt.Errorf("read: %w", runtimeclient.ErrConnectionLost), false},
		{"stopped request", runtimeclient.ConnectionReconnecting, runtimeclient.ErrClientStopped, false},
		{"transport op", runtimeclient.ConnectionReconnecting, &net.OpError{Op: "read", Err: io.EOF}, false},
		{"connected failure", runtimeclient.ConnectionConnected, runtimeclient.ErrConnectionLost, true},
		{"business failure", runtimeclient.ConnectionReconnecting, runtime.ErrConversationNotFound, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldShowLoadError(&serverConnection{connectionState: tc.state}, tc.err); got != tc.want {
				t.Fatalf("show error = %t, want %t", got, tc.want)
			}
		})
	}
}
