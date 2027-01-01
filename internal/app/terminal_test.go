package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/world"
)

// terminalClient 记录终端相关调用，其余 Client 方法不会被这些测试用到。
type terminalClient struct {
	runtimeclient.Client
	mu       sync.Mutex
	resized  []string
	written  []string
	closed   []string
	attached []string
	reset    []string
	opened   []*runtimeclient.TerminalOpenRequest
}

// 连上 serve 时 handleClientEvent 会加载列表并订阅；这些调用的结果不影响终端，返回空值。
func (c *terminalClient) SubscribeRunningConversations(context.Context) error { return nil }

func (c *terminalClient) GetWorldStatus(context.Context) (world.NodeStatus, error) {
	return world.NodeStatus{}, nil
}

func (c *terminalClient) SubscribeTerminals(context.Context) error { return nil }

func (c *terminalClient) ListProjects(context.Context, string) ([]runtimeprotocol.Project, error) {
	return nil, nil
}

func (c *terminalClient) ListConversations(context.Context, *runtimeclient.ListConversationsRequest) (runtimeclient.ListConversationsResult, error) {
	return runtimeclient.ListConversationsResult{}, nil
}

func (c *terminalClient) ListModels(context.Context, *runtime.ListModelsRequest) (runtime.ModelList, error) {
	return runtime.ModelList{}, nil
}

func (c *terminalClient) ListExecutors(context.Context) ([]conversation.ExecutorDetails, error) {
	return nil, nil
}

func (c *terminalClient) ListAgents(context.Context) ([]runtime.AgentInfo, error) { return nil, nil }

func (c *terminalClient) record(list *[]string, entry string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	*list = append(*list, entry)
}

func (c *terminalClient) OpenTerminal(_ context.Context, request *runtimeclient.TerminalOpenRequest) (*runtimeprotocol.TerminalOpenResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.opened = append(c.opened, request)
	return &runtimeprotocol.TerminalOpenResult{TerminalID: "opened", ExecutorID: request.ExecutorID, Directory: request.Directory}, nil
}

func (c *terminalClient) AttachTerminal(_ context.Context, terminalID string, cursor uint64) (*runtimeprotocol.TerminalAttachResult, error) {
	c.record(&c.attached, fmt.Sprintf("%s:%d", terminalID, cursor))
	return &runtimeprotocol.TerminalAttachResult{ExecutorID: "local", Directory: "/work/repo", Rows: 30, Cols: 100}, nil
}

func (c *terminalClient) ResetTerminal(_ context.Context, terminalID string) error {
	c.record(&c.reset, terminalID)
	return nil
}

func (c *terminalClient) CloseTerminal(_ context.Context, terminalID string) error {
	c.record(&c.closed, terminalID)
	return nil
}

func (c *terminalClient) WriteTerminal(terminalID string, data []byte) error {
	c.record(&c.written, terminalID+":"+string(data))
	return nil
}

func (c *terminalClient) ResizeTerminal(terminalID string, rows, cols uint16) error {
	c.record(&c.resized, fmt.Sprintf("%s:%dx%d", terminalID, rows, cols))
	return nil
}

// newTerminalTestDesktop 返回带终端记录客户端的 Desktop，并在测试结束时释放标签的屏幕。
func newTerminalTestDesktop(t *testing.T) (*Desktop, *terminalClient) {
	t.Helper()
	client := &terminalClient{}
	d := testDesktop()
	openIdleConversation(d, "")
	d.executors = []conversation.ExecutorDetails{{ID: "local", Capabilities: []defs.ExecutorCapability{defs.ExecutorCapabilityTerminal}}}
	d.openedConversations = map[draftKey]*desktopConversation{{d.serverID, d.workspace.record.ID}: d.workspace}
	d.client = client
	d.window = &mygo.Window{}
	t.Cleanup(func() { d.closeTerminalStates() })
	return d, client
}

// addTerminalTab 在当前组附加终端测试页并选中。
func addTerminalTab(d *Desktop, terminalID string, phase terminalPhase) *terminalTab {
	if d.workspace.record.ID == "" {
		openIdleConversation(d, "")
	}
	if d.openedConversations == nil {
		d.openedConversations = map[draftKey]*desktopConversation{{d.serverID, d.workspace.record.ID}: d.workspace}
	}
	pane := d.workspace.selectedPane
	tab := &terminalTab{workspace: d.workspace, terminalID: terminalID, executorID: "local", directory: "/work/repo", state: kit.NewTerminalState(24, 80), phase: phase}
	pane.tabs = append(pane.tabs, tab)
	d.workspace.selectTab(pane, len(pane.tabs)-1)
	return tab
}

// TestTerminalOpened 检查打开结果只落到等待它的标签：成功、失败、标签已关闭、连接已断开。
func TestTerminalOpened(t *testing.T) {
	ui.TakeTurn(t)
	result := &runtimeprotocol.TerminalOpenResult{TerminalID: "term-1", ExecutorID: "ssh-a", Directory: "/srv/app"}
	for _, tt := range []struct {
		name       string
		phase      terminalPhase
		removed    bool
		err        error
		wantPhase  terminalPhase
		wantID     string
		wantScreen string
		wantClosed bool
	}{
		{"success", terminalOpening, false, nil, terminalRunning, "term-1", "", false},
		{"failure shows error", terminalOpening, false, errors.New("this workspace does not support interactive commands"), terminalExited, "", "this workspace does not support interactive commands", false},
		{"closed while opening", terminalOpening, true, nil, terminalExited, "", "", true},
		{"disconnected while opening", terminalExited, false, nil, terminalExited, "", "", true},
		{"disconnected while opening then failed", terminalExited, false, errors.New("late failure"), terminalExited, "", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, client := newTerminalTestDesktop(t)
			d.serverConnection.openingTerminalRequests = 1
			tab := addTerminalTab(d, "", tt.phase)
			if tt.removed {
				pane := d.workspace.selectedPane
				d.closeTerminal(pane, pane.selectedTabIndex, tab)
			}
			var opened *runtimeprotocol.TerminalOpenResult
			if tt.err == nil {
				opened = result
			}
			d.handleTerminalOpened(d.serverConnection, client, tab, opened, tt.err)
			d.tasks.Wait()
			if tab.phase != tt.wantPhase || tab.terminalID != tt.wantID {
				t.Fatalf("phase=%v id=%q", tab.phase, tab.terminalID)
			}
			if !strings.Contains(tab.state.Text(), tt.wantScreen) || (tt.wantScreen == "" && tab.state.Text() != "") {
				t.Fatalf("screen = %q", tab.state.Text())
			}
			if tt.wantID != "" && (tab.executorID != "ssh-a" || tab.directory != "/srv/app" || !slices.Equal(client.resized, []string{"term-1:24x80"})) {
				t.Fatalf("executor=%q directory=%q resized=%v", tab.executorID, tab.directory, client.resized)
			}
			if tt.wantClosed != slices.Equal(client.closed, []string{"term-1"}) {
				t.Fatalf("closed = %v", client.closed)
			}
		})
	}
}

// TestTerminalEvents 检查输出按终端 ID 进入对应标签，退出把标签标为已结束并写入说明。
func TestTerminalEvents(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name       string
		event      runtimeclient.ClientEvent
		wantFirst  string
		wantSecond string
		wantPhases [2]terminalPhase
	}{
		{"output to first", &runtimeclient.TerminalOutput{TerminalID: "a", Data: []byte("hello")}, "hello", "", [2]terminalPhase{terminalRunning, terminalRunning}},
		{"output to second", &runtimeclient.TerminalOutput{TerminalID: "b", Data: []byte("world")}, "", "world", [2]terminalPhase{terminalRunning, terminalRunning}},
		{"output to unknown", &runtimeclient.TerminalOutput{TerminalID: "z", Data: []byte("lost")}, "", "", [2]terminalPhase{terminalRunning, terminalRunning}},
		{"exit code", &runtimeclient.TerminalExited{TerminalID: "b", ExitCode: 3}, "", "\n[进程已退出（代码 3）]", [2]terminalPhase{terminalRunning, terminalExited}},
		{"exit error", &runtimeclient.TerminalExited{TerminalID: "a", Error: "ssh session closed"}, "\n[ssh session closed]", "", [2]terminalPhase{terminalExited, terminalRunning}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, _ := newTerminalTestDesktop(t)
			first := addTerminalTab(d, "a", terminalRunning)
			second := addTerminalTab(d, "b", terminalRunning)
			d.handleClientEvent(d.serverConnection, tt.event)
			if got := first.state.Text(); got != tt.wantFirst {
				t.Fatalf("first screen = %q", got)
			}
			if got := second.state.Text(); got != tt.wantSecond {
				t.Fatalf("second screen = %q", got)
			}
			if first.phase != tt.wantPhases[0] || second.phase != tt.wantPhases[1] {
				t.Fatalf("phases = %v %v", first.phase, second.phase)
			}
		})
	}
}

// TestTerminalDisconnected 检查连接事件经 handleClientEvent 的接线：断开时运行中的标签进入重连且屏幕没有结束说明，其他标签不变；连上后重连中的标签从已收到的位置接回。
func TestTerminalDisconnected(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name       string
		phase      terminalPhase
		wantPhase  terminalPhase
		cursor     uint64
		wantAttach []string
	}{
		{"running keeps tab reconnecting", terminalRunning, terminalReconnecting, 42, []string{"a:42"}},
		{"opening is left to its request", terminalOpening, terminalOpening, 0, nil},
		{"exited stays exited", terminalExited, terminalExited, 0, nil},
	} {
		for _, state := range []runtimeclient.ConnectionState{runtimeclient.ConnectionReconnecting, runtimeclient.ConnectionConnecting} {
			t.Run(tt.name+"/"+string(state), func(t *testing.T) {
				d, client := newTerminalTestDesktop(t)
				tab := addTerminalTab(d, "a", tt.phase)
				tab.receivedCursor = tt.cursor
				d.handleClientEvent(d.serverConnection, &runtimeclient.ConnectionChanged{State: state})
				if tab.phase != tt.wantPhase || tab.state.Text() != "" {
					t.Fatalf("phase=%v screen=%q", tab.phase, tab.state.Text())
				}
				// 连上后只有重连中的标签接回，位置是已写进屏幕的输出位置。
				d.handleClientEvent(d.serverConnection, &runtimeclient.ConnectionChanged{State: runtimeclient.ConnectionConnected, ServerID: d.serverID})
				d.tasks.Wait()
				if !slices.Equal(client.attached, tt.wantAttach) {
					t.Fatalf("attached = %v, want %v", client.attached, tt.wantAttach)
				}
			})
		}
	}
}

// TestTerminalAttached 检查接入结果：成功后按 PTY 尺寸换新屏幕并开始接收输出；终端已不存在时标为已结束；断线继续等待重连；其他错误写进标签；结果到达时连接已断开则不改标签。
func TestTerminalAttached(t *testing.T) {
	ui.TakeTurn(t)
	result := &runtimeprotocol.TerminalAttachResult{ExecutorID: "ssh-a", Directory: "/srv/app", Rows: 30, Cols: 100}
	notFound := fmt.Errorf("terminal/attach: %w", &runtimeclient.ResponseError{Code: runtimeprotocol.ErrorCodeTerminalNotFound, Message: "terminal not found"})
	for _, tt := range []struct {
		name           string
		phase          terminalPhase
		cursor         uint64
		result         *runtimeprotocol.TerminalAttachResult
		err            error
		isDisconnected bool // 结果到达时连接已经断开
		wantPhase      terminalPhase
		wantScreen     string
		wantRows       int // 非零时屏幕按这个行数换了新的
		wantKept       bool
	}{
		{"missing terminal marks exited", terminalReconnecting, 0, nil, notFound, false, terminalExited, "\n[终端已结束]", 0, true},
		{"connection lost keeps waiting", terminalReconnecting, 0, nil, fmt.Errorf("terminal/attach: %w", runtimeclient.ErrConnectionLost), false, terminalReconnecting, "", 0, true},
		{"other error is shown", terminalReconnecting, 0, nil, errors.New("cursor 9 is after the latest output 3"), false, terminalExited, "cursor 9 is after the latest output 3", 0, true},
		{"first attach uses PTY size", terminalReconnecting, 0, result, nil, false, terminalRunning, "", 30, false},
		{"reconnect keeps the screen", terminalReconnecting, 42, result, nil, false, terminalRunning, "", 0, true},
		{"result for a closed tab is ignored", terminalExited, 0, result, nil, false, terminalExited, "", 0, true},
		{"result after disconnect keeps waiting", terminalReconnecting, 0, result, nil, true, terminalReconnecting, "", 0, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, _ := newTerminalTestDesktop(t)
			if tt.isDisconnected {
				d.connectionState = runtimeclient.ConnectionReconnecting
			}
			tab := addTerminalTab(d, "a", tt.phase)
			tab.receivedCursor = tt.cursor
			screen := tab.state
			d.handleTerminalAttached(tab, tt.result, tt.err)
			if tab.phase != tt.wantPhase || !strings.Contains(tab.state.Text(), tt.wantScreen) {
				t.Fatalf("phase=%v screen=%q", tab.phase, tab.state.Text())
			}
			if (tab.state == screen) != tt.wantKept {
				t.Fatalf("screen kept = %v", tab.state == screen)
			}
			if tt.wantRows != 0 {
				rows, cols := tab.state.Size()
				if rows != 30 || cols != 100 || tab.executorID != "ssh-a" || tab.directory != "/srv/app" || tab.attachedRows != 30 || tab.attachedCols != 100 {
					t.Fatalf("size=%dx%d executor=%q directory=%q attached=%dx%d", rows, cols, tab.executorID, tab.directory, tab.attachedRows, tab.attachedCols)
				}
			}
		})
	}
}

// TestTerminalInputAndResize 检查只有运行中的标签把输入和尺寸变化发给 serve。
func TestTerminalInputAndResize(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name      string
		phase     terminalPhase
		wantWrite bool
	}{{"running", terminalRunning, true}, {"opening", terminalOpening, false}, {"exited", terminalExited, false}} {
		t.Run(tt.name, func(t *testing.T) {
			d, client := newTerminalTestDesktop(t)
			tab := addTerminalTab(d, "a", tt.phase)
			d.handleTerminalInput(tab, []byte("ls\r"))
			d.handleTerminalResize(tab, 30, 100)
			if got := len(client.written) == 1 && client.written[0] == "a:ls\r"; got != tt.wantWrite {
				t.Fatalf("written = %q", client.written)
			}
			if got := len(client.resized) == 1 && client.resized[0] == "a:30x100"; got != tt.wantWrite {
				t.Fatalf("resized = %q", client.resized)
			}
		})
	}
}

// TestCloseTerminal 检查关闭标签后选中项落到相邻标签，只有运行中的终端请求 serve 结束。
func TestCloseTerminal(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name       string
		phases     []terminalPhase
		active     int
		closeIndex int
		wantKeys   []string
		wantActive string
		wantClosed []string
	}{
		{"close active middle", []terminalPhase{terminalRunning, terminalRunning, terminalRunning}, 1, 1, []string{"id-0", "id-2"}, "id-2", []string{"id-1"}},
		{"close active last", []terminalPhase{terminalRunning, terminalRunning}, 1, 1, []string{"id-0"}, "id-0", []string{"id-1"}},
		{"close inactive", []terminalPhase{terminalRunning, terminalRunning}, 1, 0, []string{"id-1"}, "id-1", []string{"id-0"}},
		{"close reconnecting ends the terminal", []terminalPhase{terminalReconnecting}, 0, 0, nil, "", []string{"id-0"}},
		{"close exited needs no request", []terminalPhase{terminalExited}, 0, 0, nil, "", nil},
		{"close opening needs no request", []terminalPhase{terminalOpening}, 0, 0, nil, "", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, client := newTerminalTestDesktop(t)
			var tabs []*terminalTab
			for i, phase := range tt.phases {
				id := ""
				if phase != terminalOpening {
					id = "id-" + string(rune('0'+i))
				}
				tabs = append(tabs, addTerminalTab(d, id, phase))
			}
			d.workspace.selectTab(d.workspace.selectedPane, tt.active+1)
			d.closeTerminal(d.workspace.selectedPane, tt.closeIndex+1, tabs[tt.closeIndex])
			d.tasks.Wait()
			var keys []string
			for tab := range d.workspace.terminalTabs {
				keys = append(keys, tab.terminalID)
			}
			selectedKey := ""
			if tab := d.getSelectedTerminal(); tab != nil {
				selectedKey = tab.terminalID
			}
			if !slices.Equal(keys, tt.wantKeys) || selectedKey != tt.wantActive || !slices.Equal(client.closed, tt.wantClosed) {
				t.Fatalf("keys=%v active=%q closed=%v", keys, selectedKey, client.closed)
			}
		})
	}
}

// TestTerminalTabView 检查终端在中间组显示的标题和进程状态。
func TestTerminalTabView(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name   string
		state  runtimeclient.ConnectionState
		phases []terminalPhase
		want   []string
		deny   []string
	}{
		{"no terminal", runtimeclient.ConnectionConnecting, nil, []string{"主 Agent"}, []string{"关闭终端"}},
		{"tab title", runtimeclient.ConnectionConnecting, []terminalPhase{terminalRunning}, []string{"repo", "/work/repo", "重置终端"}, []string{"重启终端", "repo (2)"}},
		{"duplicate titles get a suffix", runtimeclient.ConnectionConnecting, []terminalPhase{terminalRunning, terminalRunning}, []string{"repo", "repo (2)"}, []string{"重启终端"}},
		{"exited terminal offers a restart", runtimeclient.ConnectionConnecting, []terminalPhase{terminalExited}, []string{"重启终端"}, []string{"正在重连"}},
		{"reconnecting terminal explains the wait", runtimeclient.ConnectionReconnecting, []terminalPhase{terminalReconnecting}, []string{"连接已断开，正在重连"}, []string{"重启终端"}},
		{"attaching terminal on a live connection shows no notice", runtimeclient.ConnectionConnected, []terminalPhase{terminalReconnecting}, []string{"repo"}, []string{"正在重连", "重启终端"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, _ := newTerminalTestDesktop(t)
			d.connectionState = tt.state
			for index, phase := range tt.phases {
				addTerminalTab(d, fmt.Sprintf("id-%d", index+1), phase)
			}
			tester := ui.NewTester(d.view, 1280, 820)
			tester.SetLocale("zh-Hans")
			for _, want := range tt.want {
				if !tester.HasText(want) {
					t.Fatalf("missing %q in %q", want, tester.Texts())
				}
			}
			for _, deny := range tt.deny {
				if tester.HasText(deny) {
					t.Fatalf("unexpected %q in %q", deny, tester.Texts())
				}
			}
		})
	}
}

// TestRestartTerminal 检查点击「重启终端」：同一个标签换新的屏幕、清掉旧终端 ID，沿用 Executor 与目录；未连接时再次标为已结束并说明原因。
func TestRestartTerminal(t *testing.T) {
	ui.TakeTurn(t)
	d, _ := newTerminalTestDesktop(t)
	d.connectionState = runtimeclient.ConnectionConnecting
	tab := addTerminalTab(d, "old-id", terminalExited)
	oldState := tab.state
	tester := ui.NewTester(d.view, 1280, 820)
	tester.SetLocale("zh-Hans")
	tester.Advance(time.Second)
	if err := tester.Click("重启终端"); err != nil {
		t.Fatal(err)
	}
	if d.getSelectedTerminal() != tab || tab.state == oldState || tab.terminalID != "" || tab.executorID != "local" || tab.directory != "/work/repo" {
		t.Fatalf("restart did not reuse the tab: state replaced=%v id=%q executor=%q directory=%q", tab.state != oldState, tab.terminalID, tab.executorID, tab.directory)
	}
	if tab.phase != terminalExited || !strings.Contains(tab.state.Text(), "尚未连接到本机服务") {
		t.Fatalf("phase=%v screen=%q", tab.phase, tab.state.Text())
	}
}

// TestTerminalTabsClose 检查在界面里点击第一个标签的关闭按钮：关闭发生在遍历标签之后，不会 panic，
// 剩下第二、第三个标签，选中项按被关闭的是否为选中标签移动。
func TestTerminalTabsClose(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name         string
		firstPhase   terminalPhase
		selected     string
		wantSelected string
	}{
		{"close first while last selected", terminalRunning, "id-3", "id-3"},
		{"close first while first selected", terminalRunning, "id-1", "id-2"},
		{"close first while it waits to attach", terminalReconnecting, "id-3", "id-3"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, client := newTerminalTestDesktop(t)
			d.connectionState = runtimeclient.ConnectionConnecting
			addTerminalTab(d, "id-1", tt.firstPhase)
			for i := 2; i <= 3; i++ {
				addTerminalTab(d, fmt.Sprintf("id-%d", i), terminalRunning)
			}
			for index, item := range d.workspace.selectedPane.tabs {
				if tab, ok := item.(*terminalTab); ok && tab.terminalID == tt.selected {
					d.workspace.selectTab(d.workspace.selectedPane, index)
				}
			}
			tester := ui.NewTester(d.view, 1280, 820)
			tester.SetLocale("zh-Hans")
			tester.Advance(time.Second)
			// 第一个“关闭终端”按钮属于第一个标签。
			closeFirst, ok := tester.Find("关闭终端")
			if !ok {
				t.Fatalf("close button missing in %q", tester.Texts())
			}
			tester.ClickAt(ui.Point{X: closeFirst.X + closeFirst.W/2, Y: closeFirst.Y + closeFirst.H/2})
			for range 3 {
				tester.Frame()
			}
			d.tasks.Wait()
			var keys []string
			for tab := range d.workspace.terminalTabs {
				keys = append(keys, tab.terminalID)
			}
			if !slices.Equal(keys, []string{"id-2", "id-3"}) || d.getSelectedTerminal().terminalID != tt.wantSelected || !slices.Equal(client.closed, []string{"id-1"}) {
				t.Fatalf("keys=%v selected=%q closed=%v", keys, d.getSelectedTerminal().terminalID, client.closed)
			}
		})
	}
}

// TestTerminalOutput 检查输出写进对应标签并记下位置；截断且屏幕已有内容时换新屏幕，首次接入的截断只做标记；最后一批回放输出到达前后输入都被丢弃。
func TestTerminalOutput(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name         string
		cursor       uint64
		event        *runtimeclient.TerminalOutput
		wantScreen   string
		wantCursor   uint64
		wantSameness bool // 屏幕是否还是原来那一个
		wantTruncate bool
	}{
		{"live output advances the cursor", 5, &runtimeclient.TerminalOutput{Data: []byte("live"), NextCursor: 9}, "oldlive", 9, true, false},
		{"truncated first attach keeps the screen", 0, &runtimeclient.TerminalOutput{Data: []byte("new"), NextCursor: 3, Truncated: true}, "oldnew", 3, true, true},
		{"truncated reconnect starts a new screen", 5, &runtimeclient.TerminalOutput{Data: []byte("new"), NextCursor: 8, Truncated: true}, "new", 8, false, true},
		{"empty first batch", 0, &runtimeclient.TerminalOutput{NextCursor: 0}, "old", 0, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, _ := newTerminalTestDesktop(t)
			tab := addTerminalTab(d, "a", terminalRunning)
			tab.state.Write([]byte("old"))
			tab.receivedCursor = tt.cursor
			screen := tab.state
			tt.event.TerminalID = "a"
			d.handleTerminalOutput(d.serverConnection, tt.event)
			if got := tab.state.Text(); got != tt.wantScreen || tab.receivedCursor != tt.wantCursor || (tab.state == screen) != tt.wantSameness || tab.wasTruncated != tt.wantTruncate {
				t.Fatalf("screen=%q cursor=%d same=%v truncated=%v", got, tab.receivedCursor, tab.state == screen, tab.wasTruncated)
			}
		})
	}
}

// TestTerminalOutputTitle 验证短时间内只更新一次标题，且屏幕内容即时写入。
func TestTerminalOutputTitle(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, before, after, want string
	}{
		{"fish cd", "cd /tmp /work/repo", "/tmp", "/tmp"},
		{"empty title", "sleep 1 /tmp", "", "repo"},
		{"running command", "", "sleep 1 /tmp", "sleep 1 /tmp"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d, _ := newTerminalTestDesktop(t)
				window := &testUpdateWindow{updates: make(chan func(), 2)}
				d.window = window
				tab := addTerminalTab(d, "a", terminalRunning)
				output := func(title string) {
					d.handleTerminalOutput(d.serverConnection, &runtimeclient.TerminalOutput{TerminalID: "a", Data: []byte("\x1b]0;" + title + "\x07prompt")})
				}
				output("old title")
				time.Sleep(101 * time.Millisecond)
				synctest.Wait()
				window.dispatch()
				output(tc.before)
				time.Sleep(70 * time.Millisecond)
				output(tc.after)
				if got := tab.state.Text(); got != "promptpromptprompt" {
					t.Fatalf("screen = %q", got)
				}
				time.Sleep(99 * time.Millisecond)
				synctest.Wait()
				window.dispatch()
				if got := d.getTerminalTitle(tab); got != "old title" {
					t.Fatalf("title before quiet period = %q", got)
				}
				(<-window.updates)()
				if got := d.getTerminalTitle(tab); got != tc.want {
					t.Fatalf("title after quiet period = %q, want %q", got, tc.want)
				}
				d.tasks.Wait()
			})
		})
	}
}

// TestTerminalReplayDropsAutoReplies 检查回放期间终端产生的输入（自动应答）不发给 serve：回放的最后一批输出到达后仍然丢弃，等 100ms 的结束通知回到主线程后才恢复。
func TestTerminalReplayDropsAutoReplies(t *testing.T) {
	ui.TakeTurn(t)
	d, client := newTerminalTestDesktop(t)
	tab := addTerminalTab(d, "a", terminalRunning)
	tab.isReplaying = true
	d.handleTerminalInput(tab, []byte("\x1b[1;1R"))
	d.handleTerminalOutput(d.serverConnection, &runtimeclient.TerminalOutput{TerminalID: "a", Data: []byte("prompt$ "), NextCursor: 8, HasMore: true})
	d.handleTerminalOutput(d.serverConnection, &runtimeclient.TerminalOutput{TerminalID: "a", NextCursor: 8})
	d.tasks.Wait()
	d.handleTerminalInput(tab, []byte("\x1b[1;9R"))
	if !tab.isReplaying || len(client.written) != 0 {
		t.Fatalf("replaying=%v written=%q", tab.isReplaying, client.written)
	}
	d.handleTerminalReplayFinished(tab)
	d.handleTerminalInput(tab, []byte("ls\r"))
	if tab.isReplaying || !slices.Equal(client.written, []string{"a:ls\r"}) {
		t.Fatalf("replaying=%v written=%q", tab.isReplaying, client.written)
	}
}

// TestTerminalReplayFinished 检查回放结束时屏幕尺寸与 PTY 尺寸的处理：不同则发屏幕尺寸，相同且被截断才改两次尺寸重画，相同且没截断什么都不发。
func TestTerminalReplayFinished(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name         string
		attachedRows int
		attachedCols int
		truncated    bool
		phase        terminalPhase
		wantResized  []string
	}{
		{"screen differs from PTY", 30, 100, false, terminalRunning, []string{"a:24x80"}},
		{"same size and truncated redraws", 24, 80, true, terminalRunning, []string{"a:23x80", "a:24x80"}},
		{"same size and complete", 24, 80, false, terminalRunning, nil},
		{"exited during the quiet period", 30, 100, true, terminalExited, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, client := newTerminalTestDesktop(t)
			tab := addTerminalTab(d, "a", tt.phase)
			tab.isReplaying, tab.wasTruncated = true, tt.truncated
			tab.attachedRows, tab.attachedCols = tt.attachedRows, tt.attachedCols
			d.handleTerminalReplayFinished(tab)
			d.tasks.Wait()
			if !slices.Equal(client.resized, tt.wantResized) {
				t.Fatalf("resized = %v, want %v", client.resized, tt.wantResized)
			}
			if tt.phase == terminalRunning && tab.isReplaying {
				t.Fatal("replay did not finish")
			}
		})
	}
}

// TestRunningTerminalsBecomeTabs 检查运行列表中的终端按对话进组，已有标签不重复；列表未知时已有标签不受影响；
// 有 terminal/open 请求在进行时不加标签，打开完成后重新同步；已关掉的标签（打开中关掉、关闭请求进行中）不被列表加回来。
func TestRunningTerminalsBecomeTabs(t *testing.T) {
	ui.TakeTurn(t)
	items := func(ids ...string) []runtimeprotocol.TerminalItem {
		var list []runtimeprotocol.TerminalItem
		for _, id := range ids {
			list = append(list, runtimeprotocol.TerminalItem{TerminalID: id, ConversationID: "conversation", ExecutorID: "local", Directory: "/work/" + id})
		}
		return list
	}
	for _, tt := range []struct {
		name     string
		existing []string
		opening  bool
		// closeBefore 非空时先关掉这个标签（"opening" 是打开中的标签，其余是终端 ID），再收到列表。
		closeBefore  string
		event        *runtimeclient.TerminalsChanged
		wantIDs      []string
		wantAttached []string
		// wantFinalIDs 是打开请求返回之后（没有打开中的标签时不检查）的标签；wantClosed 是整个过程中请求 serve 结束的终端。
		wantFinalIDs []string
		wantClosed   []string
	}{
		{name: "new terminals get tabs", existing: []string{"a"}, event: &runtimeclient.TerminalsChanged{IsKnown: true, Terminals: items("a", "b", "c")}, wantIDs: []string{"a", "b", "c"}, wantAttached: []string{"b:0", "c:0"}},
		{name: "new tabs retain server order", existing: []string{"a"}, event: &runtimeclient.TerminalsChanged{IsKnown: true, Terminals: items("a", "c", "b")}, wantIDs: []string{"a", "c", "b"}, wantAttached: []string{"c:0", "b:0"}},
		{name: "same list adds nothing", existing: []string{"a"}, event: &runtimeclient.TerminalsChanged{IsKnown: true, Terminals: items("a")}, wantIDs: []string{"a"}},
		{name: "only terminals with matching conversation", event: &runtimeclient.TerminalsChanged{IsKnown: true, Terminals: append(items("a"), runtimeprotocol.TerminalItem{TerminalID: "no-conversation"}, runtimeprotocol.TerminalItem{TerminalID: "another", ConversationID: "other"})}, wantIDs: []string{"a"}, wantAttached: []string{"a:0"}},
		{name: "unknown list keeps tabs", existing: []string{"a"}, event: &runtimeclient.TerminalsChanged{Err: errors.New("lost")}, wantIDs: []string{"a"}},
		{name: "list_before_open_result", opening: true, event: &runtimeclient.TerminalsChanged{IsKnown: true, Terminals: items("opened")}, wantIDs: []string{""}, wantFinalIDs: []string{"opened"}},
		{name: "closed_while_opening_adds_no_tab", opening: true, closeBefore: "opening", event: &runtimeclient.TerminalsChanged{IsKnown: true, Terminals: items("opened")}, wantFinalIDs: []string{}, wantClosed: []string{"opened"}},
		{name: "closing_terminal_is_not_added_back", existing: []string{"a", "b"}, closeBefore: "a", event: &runtimeclient.TerminalsChanged{IsKnown: true, Terminals: items("a", "b")}, wantIDs: []string{"b"}, wantClosed: []string{"a"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, client := newTerminalTestDesktop(t)
			d.workspace.selectTab(d.workspace.selectedPane, 0)
			tabs := map[string]*terminalTab{}
			for _, id := range tt.existing {
				tabs[id] = addTerminalTab(d, id, terminalRunning)
			}
			if tt.opening {
				tabs["opening"] = addTerminalTab(d, "", terminalOpening)
				d.serverConnection.openingTerminalRequests = 1
			}
			if tt.closeBefore != "" {
				pane := d.workspace.selectedPane
				d.closeTerminal(pane, slices.Index(pane.tabs, desktopTab(tabs[tt.closeBefore])), tabs[tt.closeBefore])
			}
			d.handleClientEvent(d.serverConnection, tt.event)
			d.tasks.Wait()
			var ids []string
			for tab := range d.workspace.terminalTabs {
				ids = append(ids, tab.terminalID)
			}
			// 标签保持列表顺序；并发接入记录排序后比较，仍核对数量和每次接入的参数。
			attached := slices.Sorted(slices.Values(client.attached))
			wantAttached := slices.Sorted(slices.Values(tt.wantAttached))
			if tt.wantIDs != nil && (!slices.Equal(ids, tt.wantIDs) || !slices.Equal(attached, wantAttached)) {
				t.Fatalf("tabs=%v attached=%v", ids, client.attached)
			}
			for tab := range d.workspace.terminalTabs {
				if !tt.opening && !slices.Contains(tt.existing, tab.terminalID) && (tab.phase != terminalReconnecting || tab.directory != "/work/"+tab.terminalID) {
					t.Fatalf("new tab %s phase=%v directory=%q", tab.terminalID, tab.phase, tab.directory)
				}
			}
			// 打开请求返回后重新同步：列表里的终端已有这个标签，或者标签已被关掉，都不再多加。
			if tt.opening {
				d.handleTerminalOpened(d.serverConnection, client, tabs["opening"], &runtimeprotocol.TerminalOpenResult{TerminalID: "opened", ExecutorID: "local", Directory: "/work/opened"}, nil)
				d.tasks.Wait()
				ids = nil
				for tab := range d.workspace.terminalTabs {
					ids = append(ids, tab.terminalID)
				}
				if !slices.Equal(ids, tt.wantFinalIDs) || len(client.attached) != 0 || d.serverConnection.openingTerminalRequests != 0 {
					t.Fatalf("final tabs=%v attached=%v opening requests=%d", ids, client.attached, d.serverConnection.openingTerminalRequests)
				}
			}
			if !slices.Equal(client.closed, tt.wantClosed) {
				t.Fatalf("closed = %v, want %v", client.closed, tt.wantClosed)
			}
		})
	}
}

// TestTerminalTabSurvivesConversationSwitch 验证等待窗口处理的打开回执仍属于发起的标签。
func TestTerminalTabSurvivesConversationSwitch(t *testing.T) {
	ui.TakeTurn(t)
	for _, crossServer := range []bool{false, true} {
		t.Run(fmt.Sprint(crossServer), func(t *testing.T) {
			d, client := newTerminalTestDesktop(t)
			window := &testUpdateWindow{Window: &mygo.Window{}, updates: make(chan func(), 10)}
			d.window = window
			serverA, workspaceA := d.serverConnection, d.workspace
			d.openTerminal(workspaceA, workspaceA.selectedPane, "local")
			terminal := d.getSelectedTerminal()
			screen := terminal.state
			d.tasks.Wait()
			serverB := serverA
			if crossServer {
				serverB = &serverConnection{serverID: "other-server", profileID: "other-server", client: &terminalClient{}, connectionState: runtimeclient.ConnectionConnected}
				d.serverConnections[serverB.profileID] = serverB
			}
			workspaceB := newDesktopConversation(readingTarget{server: serverB, ConversationID: "other", SessionID: "other-root"}, defs.Conversation{RootSessionID: "other-root"})
			d.displayConversation(workspaceB, serverB)
			if crossServer {
				d.installForegroundServer(serverB)
			}
			window.dispatch()
			if d.workspace != workspaceB || d.getSelectedTerminal() != nil || d.getTerminalTab(serverA, "opened") != terminal || terminal.state != screen || serverA.openingTerminalRequests != 0 || len(client.closed) != 0 {
				t.Fatalf("打开回执离开了原标签：B=%p，终端=%+v，关闭=%v", d.workspace, terminal, client.closed)
			}
			if !crossServer {
				d.handleServerEvent(serverA, 1, &runtimeclient.TerminalOutput{TerminalID: "opened", NextCursor: 8, Data: []byte("A output")})
				if terminal.state.Text() != "A output" || terminal.receivedCursor != 8 {
					t.Fatalf("同服后台终端没有收到输出：%q，%d", terminal.state.Text(), terminal.receivedCursor)
				}
			}
			d.displayConversation(workspaceA, serverA)
			if crossServer {
				d.installForegroundServer(serverA)
				d.attachTerminal(terminal)
				d.tasks.Wait()
				window.dispatch()
			}
			if d.workspace != workspaceA || d.getSelectedTerminal() != terminal || len(client.attached) != map[bool]int{false: 0, true: 1}[crossServer] {
				t.Fatalf("回到 A 后终端不一致：%p，接入=%v", d.getSelectedTerminal(), client.attached)
			}
		})
	}
}

// TestTerminalTabDragAndCommands 验证真实拖动只搬标签，并用所在组决定命令目标。
func TestTerminalTabDragAndCommands(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name              string
		enterConversation bool
		wantReset         []string
	}{
		{"terminal group", false, []string{"pty"}},
		{"conversation group", true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, client := newTerminalTestDesktop(t)
			tab := addTerminalTab(d, "pty", terminalRunning)
			screen := tab.state
			screen.Write([]byte("terminal moved with its screen"))
			tab.receivedCursor = 30
			tester := ui.NewTester(func() {
				d.applyAppearance()
				d.conversationView()
			}, 1100, 700)
			from, ok := tester.Find(d.getTerminalTitle(tab))
			if !ok {
				t.Fatal(tester.Texts())
			}
			tester.Press(ui.Point{X: from.X + from.W/2, Y: from.Y + from.H/2}, 0)
			tester.MoveTo(ui.Point{X: 1090, Y: 320})
			tester.Release(ui.Point{X: 1090, Y: 320})
			tester.Frame()
			if d.workspace.layout.direction != kit.SplitRow || d.getSelectedTerminal() != tab || tab.state != screen || tab.receivedCursor != 30 || !strings.Contains(screen.Text(), "terminal moved with its screen") {
				t.Fatalf("移动后终端内容不对：%+v", tab)
			}
			if tc.enterConversation {
				if err := tester.Click(d.t("root.session")); err != nil {
					t.Fatal(err)
				}
			}
			d.runCommand(commandResetTerminal)
			d.tasks.Wait()
			if !slices.Equal(client.reset, tc.wantReset) || len(client.opened)+len(client.closed)+len(client.attached) != 0 {
				t.Fatalf("拖动改变了终端生命周期或命令作用组错误：reset=%v open=%v close=%v attach=%v", client.reset, client.opened, client.closed, client.attached)
			}
		})
	}
}

// TestOpenTerminalRequest 检查终端只在已有对话开，且使用该对话的 Executor 与目录。
func TestOpenTerminalRequest(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name                        string
		conversationID              defs.ConversationID
		wantExecutor, wantDirectory string
	}{
		{"no conversation", "", "", ""},
		{"saved directory on selected machine", "conversation", "ssh-a", "/srv/app"},
		{"no saved directory on selected machine", "conversation", "ssh-b", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, client := newTerminalTestDesktop(t)
			d.workspace.record.ID = tt.conversationID
			d.workspace.record.ExecutorSettings = defs.ExecutorSettings{DefaultExecutorID: "local", WorkspaceDirectories: map[string]string{"local": "/home/me", "ssh-a": "/srv/app"}}
			d.openTerminal(d.workspace, d.workspace.selectedPane, cmp.Or(tt.wantExecutor, "local"))
			d.tasks.Wait()
			if tt.conversationID == "" {
				if len(client.opened) != 0 || d.getSelectedTerminal() != nil {
					t.Fatal("空白新对话打开了终端")
				}
				return
			}
			if len(client.opened) != 1 || client.opened[0].ConversationID != tt.conversationID || client.opened[0].ExecutorID != tt.wantExecutor || client.opened[0].Directory != tt.wantDirectory {
				t.Fatalf("opened = %+v", client.opened)
			}
		})
	}
}

// TestQuitKeepsTerminals 检查退出时只释放本地屏幕，不请求 serve 结束运行中的终端。
func TestQuitKeepsTerminals(t *testing.T) {
	ui.TakeTurn(t)
	d, client := newTerminalTestDesktop(t)
	addTerminalTab(d, "a", terminalRunning)
	addTerminalTab(d, "b", terminalReconnecting)
	d.closeTerminalStates()
	d.tasks.Wait()
	if len(client.closed) != 0 {
		t.Fatalf("closed = %v", client.closed)
	}
}

// TestResetTerminal 检查命令面板的「重置终端」作用于选中的运行中终端：重置后隔 100ms 把行数减一再改回；其他阶段不发请求。
func TestResetTerminal(t *testing.T) {
	ui.TakeTurn(t)
	for _, tt := range []struct {
		name        string
		phase       terminalPhase
		wantReset   []string
		wantResized []string
	}{
		{"running", terminalRunning, []string{"a"}, []string{"a:23x80", "a:24x80"}},
		{"reconnecting", terminalReconnecting, nil, nil},
		{"exited", terminalExited, nil, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, client := newTerminalTestDesktop(t)
			addTerminalTab(d, "a", tt.phase)
			d.runCommand(commandResetTerminal)
			d.tasks.Wait()
			if !slices.Equal(client.reset, tt.wantReset) || !slices.Equal(client.resized, tt.wantResized) {
				t.Fatalf("reset=%v resized=%v", client.reset, client.resized)
			}
		})
	}
}

// TestTouchTerminalKeys 检查触控终端辅助条的输入和键盘焦点。
func TestTouchTerminalKeys(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name         string
		touch        bool
		width        int
		cursorMode   string
		cursorPrefix string
	}{
		{"desktop", false, 390, "", ""},
		{"touch normal cursor", true, 320, "", "\x1b["},
		{"touch application cursor", true, 390, "\x1b[?1h", "\x1bO"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 触碰终端只在触控模式显示主行，输入客户端接受键盘。
			d, client := newTerminalTestDesktop(t)
			d.mobilePlatform = &tc.touch
			d.preferences.Language = "en"
			window := &testUpdateWindow{updates: make(chan func(), 32)}
			d.window = window
			tab := addTerminalTab(d, "term", terminalRunning)
			tab.state.Write([]byte(tc.cursorMode))
			tester := ui.NewTester(func() { d.applyAppearance(); d.terminalTabView(tab) }, float32(tc.width), 400)
			defer tester.Close()
			bounds := func(label string) ui.Rect {
				t.Helper()
				button, found := tester.AccessByRole(ui.RoleButton, label)
				if !found {
					t.Fatalf("missing button %q", label)
				}
				return button.Bounds
			}
			tap := func(label string) {
				t.Helper()
				center := bounds(label).Center()
				tester.FingerDown(center)
				tester.FingerUp(center)
			}
			checkInput := func(want ...string) {
				t.Helper()
				window.dispatch()
				for i, seq := range want {
					want[i] = "term:" + seq
				}
				if !slices.Equal(client.written, want) {
					t.Fatalf("sent %q, want %q", client.written, want)
				}
				client.written = nil
			}
			if tester.HasText("Ctrl") {
				t.Fatal("未聚焦时显示了辅助键条")
			}
			screen := ui.Point{X: 100, Y: 100}
			tester.FingerDown(screen)
			tester.FingerUp(screen)
			if tester.HasText("Ctrl") != tc.touch || !tester.TextInputState().Active {
				t.Fatalf("focus: %v, buttons: %v", tester.TextInputState().Active, tester.Texts())
			}
			if !tc.touch {
				return
			}

			// 2. 主行点击和四向滑动分别发键，微抖、单击以及松开后都不发方向键。
			for _, key := range []struct{ label, output string }{{"Esc", "\x1b"}, {"Tab", "\t"}, {"Enter", "\r"}, {"Ctrl", "\x03"}} {
				tap(key.label)
				if key.label == "Ctrl" {
					tester.Type("c")
				}
				checkInput(key.output)
			}
			tester.Type("c")
			checkInput("c")
			arrow := bounds("Slide for arrow keys").Center()
			for _, swipe := range []struct {
				dx, dy float32
				code   string
			}{{0, -1, "A"}, {0, 1, "B"}, {1, 0, "C"}, {-1, 0, "D"}} {
				tester.FingerDown(arrow)
				tester.Touch(1, ui.TouchBegan, arrow)
				var end ui.Point
				for _, distance := range []float32{11, 12, 60, 100} {
					end = ui.Point{X: arrow.X + swipe.dx*distance, Y: arrow.Y + swipe.dy*distance}
					tester.Touch(1, ui.TouchMoved, end)
					tester.FingerMove(end)
					if distance == 12 {
						checkInput(tc.cursorPrefix + swipe.code)
					} else {
						checkInput()
					}
				}
				tester.Advance(300 * time.Millisecond)
				checkInput(tc.cursorPrefix + swipe.code)
				tester.Touch(1, ui.TouchEnded, end)
				tester.FingerUp(end)
				tester.Advance(400 * time.Millisecond)
				checkInput()
			}
			// 保持按住时切走标签或断线，回来后要重新落指才能连发。
			for _, leave := range []struct {
				name string
				stop func()
			}{
				{"switch tab", func() {
					pane := tab.workspace.selectedPane
					index := pane.selectedTabIndex
					tab.workspace.selectTab(pane, 0)
					tester.Frame()
					tab.workspace.selectTab(pane, index)
				}},
				{"disconnect", func() {
					d.handleTerminalsDisconnected(tab.workspace.server)
					tester.Frame()
					tab.phase = terminalRunning
					d.terminalChanged.Notify()
				}},
			} {
				t.Run(leave.name, func(t *testing.T) {
					end := ui.Point{X: arrow.X + 16, Y: arrow.Y}
					tester.Touch(1, ui.TouchBegan, arrow)
					tester.Touch(1, ui.TouchMoved, end)
					checkInput(tc.cursorPrefix + "C")
					leave.stop()
					tester.Frame()
					tester.Touch(1, ui.TouchMoved, end)
					tester.Advance(time.Second)
					checkInput()
					tester.Touch(1, ui.TouchEnded, end)
				})
			}

			// 3. 更多行在主行下方，展开后主行上移，横滑时主行保持不动。
			enter := bounds("Enter")
			tap("More terminal keys")
			openedEnter := bounds("Enter")
			if home := bounds("Home"); openedEnter.Y+openedEnter.H > home.Y || home.Y != enter.Y || openedEnter.Y >= enter.Y {
				t.Fatalf("两行位置变化：Home=%v Enter=%v 原 Enter=%v", home, bounds("Enter"), enter)
			}
			moreY := bounds("Home").Center().Y
			for _, key := range []struct{ label, output string }{
				{"Home", tc.cursorPrefix + "H"}, {"End", tc.cursorPrefix + "F"}, {"Ctrl+C", "\x03"}, {"Ctrl+D", "\x04"}, {"Ctrl+Z", "\x1a"},
				{"Left arrow", tc.cursorPrefix + "D"}, {"Up arrow", tc.cursorPrefix + "A"}, {"Down arrow", tc.cursorPrefix + "B"}, {"Right arrow", tc.cursorPrefix + "C"},
				{"PgUp", "\x1b[5~"}, {"PgDn", "\x1b[6~"}, {"Del", "\x1b[3~"}, {"Ctrl+R", "\x12"}, {"Ctrl+L", "\x0c"}, {"Ctrl+U", "\x15"}, {"Ctrl+W", "\x17"},
				{";", ";"}, {"|", "|"}, {"<", "<"}, {">", ">"}, {"&", "&"}, {"%", "%"}, {":", ":"}, {"*", "*"}, {"/", "/"}, {"-", "-"}, {"~", "~"}, {"$", "$"},
			} {
				for range 3 {
					if r := bounds(key.label); r.W >= 24 {
						break
					}
					start := ui.Point{X: float32(tc.width - 24), Y: moreY}
					end := ui.Point{X: start.X - 96, Y: moreY}
					tester.FingerDown(start)
					tester.FingerMove(end)
					tester.Advance(150 * time.Millisecond)
					tester.FingerUp(end)
					checkInput()
					if bounds("Enter") != openedEnter || !tester.TextInputState().Active {
						t.Fatal("更多行横滑移动了主行或导致终端失焦")
					}
				}
				tap(key.label)
				checkInput(key.output)
			}
			if !tester.TextInputState().Active {
				t.Fatal("辅助键导致终端失焦")
			}
			// 4. 向下滑过更多行，不触发经过的按键。
			arrow = bounds("Slide for arrow keys").Center()
			below := ui.Point{X: arrow.X, Y: moreY}
			tester.FingerDown(arrow)
			tester.Touch(1, ui.TouchBegan, arrow)
			tester.Touch(1, ui.TouchMoved, below)
			tester.FingerMove(below)
			// 5. 不松开继续向上拖入正文，终端仍停在最新输出。
			tab.state.Write([]byte(strings.Repeat("history\r\n", 80) + "\x1b[H\x1b[44m \x1b[0m\x1b[?25l"))
			tester.Frame()
			latest := tester.Image().RGBAAt(5, 5)
			body := ui.Point{X: below.X, Y: below.Y - 120}
			tester.Touch(1, ui.TouchMoved, body)
			tester.FingerMove(body)
			body.Y += 32
			tester.Touch(1, ui.TouchMoved, body)
			tester.FingerMove(body)
			tester.Touch(1, ui.TouchEnded, body)
			tester.FingerUp(body)
			if pixel := tester.Image().RGBAAt(5, 5); pixel != latest {
				t.Fatalf("方向键拖入正文后触发滚屏：像素 %v，原像素 %v", pixel, latest)
			}
			checkInput(tc.cursorPrefix+"B", tc.cursorPrefix+"A")
			// 从正文开始的下滑仍可回看历史，且不发方向键。
			start := ui.Point{X: 80, Y: 60}
			stop := ui.Point{X: 80, Y: 160}
			tester.FingerDown(start)
			tester.FingerMove(stop)
			tester.FingerUp(stop)
			tester.Advance(400 * time.Millisecond)
			if pixel := tester.Image().RGBAAt(5, 5); pixel == latest {
				t.Fatal("从终端正文下滑没有回看历史")
			}
			checkInput()
			// 6. 收起后两行和键盘关闭，重新聚焦不会保留待用 Ctrl。
			tap("Ctrl")
			tap("Hide keyboard")
			if tester.HasText("Ctrl") || tester.HasText("$") || tester.TextInputState().Active {
				t.Fatal("未同时收起键盘和两行辅助条")
			}
			tester.FingerDown(screen)
			tester.FingerUp(screen)
			if !tester.HasText("Ctrl") || tester.HasText("Home") || !tester.TextInputState().Active {
				t.Fatal("重新触碰终端没有恢复输入和主行")
			}
			tester.Type("c")
			checkInput("c")
			// 7. 鼠标模式下收起软键盘，辅助键不发鼠标字节；再点第一格恢复焦点并点击程序。
			tab.state.Write([]byte("\x1b[H\x1b[?1000h\x1b[?1006h"))
			tap("Hide keyboard")
			firstCell := ui.Point{X: 5, Y: 5}
			tester.FingerDown(firstCell)
			tester.FingerUp(firstCell)
			tab.state.Write([]byte("\x1b[6n"))
			wantMouse := "\x1b[<0;1;1M\x1b[<0;1;1m\x1b[1;1R"
			var input strings.Builder
			for !strings.HasSuffix(input.String(), "R") {
				select {
				case update := <-window.updates:
					update()
					for _, data := range client.written {
						input.WriteString(strings.TrimPrefix(data, "term:"))
					}
					client.written = nil
				case <-time.After(time.Second):
					t.Fatalf("终端未收到光标报告，输入 %q", input.String())
				}
			}
			if !tester.TextInputState().Active || input.String() != wantMouse {
				t.Fatalf("重新聚焦 %v，输入 %q，期望 %q", tester.TextInputState().Active, input.String(), wantMouse)
			}
		})
	}
}

// TestTouchTerminalPaste 检查窄屏下的按钮文字、多行粘贴和粘滞 Ctrl 的清除。
func TestTouchTerminalPaste(t *testing.T) {
	ui.TakeTurn(t)
	for _, tc := range []struct {
		name, lang, label, mode, clipboard, want string
		ctrl                                     bool
	}{
		{"English", "en", "Paste", "", "first\r\nsecond\nthird", "first\rsecond\rthird", false},
		{"Chinese bracketed", "zh-CN", "粘贴", "\x1b[?2004h", "first\r\nsecond\nthird", "\x1b[200~first\rsecond\rthird\x1b[201~", false},
		{"sticky Ctrl", "en", "Paste", "", "c", "c", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 聚焦移动终端并设置 shell 的粘贴模式。
			d, client := newTerminalTestDesktop(t)
			d.mobilePlatform = new(true)
			d.preferences.Language = tc.lang
			window := &testUpdateWindow{updates: make(chan func(), 32)}
			d.window = window
			tab := addTerminalTab(d, "paste", terminalRunning)
			tt := ui.NewTester(func() { d.applyAppearance(); d.terminalTabView(tab) }, 320, 400)
			defer tt.Close()
			d.handleTerminalOutput(d.serverConnection, &runtimeclient.TerminalOutput{TerminalID: tab.terminalID, Data: []byte(tc.mode)})
			tt.ClickAt(ui.Point{X: 100, Y: 100})
			if tc.ctrl {
				if err := tt.Click("Ctrl"); err != nil {
					t.Fatal(err)
				}
			}
			tt.SetClipboard(tc.clipboard)

			// 2. 点击辅助键，核对终端收到的字节并确认输入焦点仍在终端内。
			if err := tt.Click(tc.label); err != nil {
				t.Fatal(err, tt.Texts())
			}
			window.dispatch()
			if !slices.Equal(client.written, []string{tab.terminalID + ":" + tc.want}) || !tab.screen.FocusWithin() {
				t.Fatalf("终端收到 %q，期望 %q；终端焦点 %v", client.written, tc.want, tab.screen.FocusWithin())
			}
			if tc.ctrl {
				tt.Type("c")
				window.dispatch()
				if !slices.Equal(client.written, []string{"paste:c", "paste:c"}) {
					t.Fatalf("粘贴后不应保留 Ctrl，终端收到 %q", client.written)
				}
			}

		})
	}
}

// TestDesktopInstallTerminal 检查预填只进入桌面所属执行器的新终端一次。
func TestDesktopInstallTerminal(t *testing.T) {
	for _, tc := range []struct {
		name, command                                     string
		closeBeforeOpen, replay, rejected                 bool
		closeWhileWaiting, disconnectWhileWaiting, silent bool
		userInput                                         string
		autoReply                                         bool
	}{
		{name: "等待连续输出结束", command: "printf install"},
		{name: "等待时输入", command: "printf install", userInput: "type"},
		{name: "等待时粘贴", command: "printf install", userInput: "paste"},
		{name: "自动应答不取消预填", command: "printf install", autoReply: true},
		{name: "无输出也预填", command: "printf install", silent: true},
		{name: "等待时关闭", command: "printf install", closeWhileWaiting: true},
		{name: "等待时断开", command: "printf install", disconnectWhileWaiting: true},
		{name: "空命令"},
		{name: "多行命令", command: "printf first\nprintf second"},
		{name: "打开失败", command: "printf install", rejected: true},
		{name: "关闭后才打开", command: "printf install", closeBeforeOpen: true},
		{name: "正在回放", command: "printf install", replay: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1. 在对话已改回本机时打开 SSH 桌面的安装终端。
			d, recorded := newTerminalTestDesktop(t)
			d.ctx, d.cancel = context.WithCancel(t.Context())
			window := &testUpdateWindow{updates: make(chan func(), 16)}
			d.window = window
			t.Cleanup(func() { d.cancel(); d.tasks.Wait() })
			client := &desktopInstallTerminalTestClient{terminalClient: recorded}
			if tc.rejected {
				client.openErr = errors.New("terminal open rejected")
			}
			d.client = client
			d.executors = []conversation.ExecutorDetails{{ID: "local", WorkspaceDirectory: "/local"}, {ID: "ssh", Kind: defs.ExecutorKindSSH, WorkspaceDirectory: "/ssh/work"}}
			pane := d.workspace.selectedPane
			d.workspace.openRemoteDesktop(pane, "ssh")
			tab := pane.getSelectedTab().(*remoteDesktopTab)
			d.openDesktopInstallTerminal(tab, pane, tc.command)
			if tc.command == "" || strings.Contains(tc.command, "\n") {
				if pane.getSelectedTab() != tab {
					t.Fatal("无可用命令却打开了终端")
				}
				return
			}
			term, ok := pane.getSelectedTab().(*terminalTab)
			if !ok {
				t.Fatal("未选中新终端")
			}
			if tc.closeBeforeOpen {
				d.closeTerminal(pane, pane.selectedTabIndex, term)
			}
			term.isReplaying = tc.replay
			waitBrowserValue(t, window.updates)()
			d.tasks.Wait()
			if len(recorded.opened) != 1 || recorded.opened[0].ExecutorID != "ssh" || recorded.opened[0].Directory != "" {
				t.Fatalf("打开终端的执行器和目录不对: %+v", recorded.opened)
			}
			// 2. 只在首次打开且未回放时写入，无回车；重启不补发。
			want := []string(nil)
			if !tc.closeBeforeOpen && !tc.replay && !tc.rejected {
				if len(recorded.written) != 0 {
					t.Fatalf("终端刚打开就写入 %q", recorded.written)
				}
				opened := time.Now()
				if !tc.silent {
					d.handleTerminalOutput(d.serverConnection, &runtimeclient.TerminalOutput{TerminalID: "opened", Data: []byte("banner\r\n")})
					time.Sleep(150 * time.Millisecond)
					d.handleTerminalOutput(d.serverConnection, &runtimeclient.TerminalOutput{TerminalID: "opened", Data: []byte("$ ")})
				}
				switch {
				case tc.userInput != "" || tc.autoReply:
					tester := ui.NewTester(func() { d.themed(func() { d.terminalTabView(term) }) }, 640, 400)
					defer tester.Close()
					tester.ClickAt(ui.Point{X: 20, Y: 20})
					if tc.autoReply {
						term.state.Write([]byte("\x1b[6n"))
						waitBrowserValue(t, window.updates)()
						if len(recorded.written) != 1 || !strings.HasPrefix(recorded.written[0], "opened:\x1b[") {
							t.Fatalf("未收到自动应答：%q", recorded.written)
						}
						want = append(want, recorded.written[0], "opened:printf install")
						waitBrowserValue(t, window.updates)()
					} else {
						if tc.userInput == "paste" {
							tester.SetClipboard("mine")
							tester.Key(ui.Ctrl|ui.Shift, ui.KeyV)
						} else {
							tester.Type("mine")
						}
						waitBrowserValue(t, window.updates)()
						want = []string{"opened:mine"}
						// 等过预填原定的安静期，消费可能已经排队的回调。
						time.Sleep(350 * time.Millisecond)
						window.dispatch()
					}
				case tc.closeWhileWaiting:
					d.closeTerminal(pane, pane.selectedTabIndex, term)
					waitBrowserValue(t, window.updates)()
				case tc.disconnectWhileWaiting:
					d.handleTerminalsDisconnected(d.serverConnection)
				default:
					select {
					case update := <-window.updates:
						update()
					case <-time.After(5 * time.Second):
						t.Fatal("等待预填超时")
					}
					minimum := 450 * time.Millisecond
					if tc.silent {
						minimum = 2900 * time.Millisecond
					}
					if elapsed := time.Since(opened); elapsed < minimum {
						t.Fatalf("预填太早：%s", elapsed)
					}
					want = []string{"opened:printf install"}
				}
			}
			if !slices.Equal(want, recorded.written) {
				t.Fatalf("写入 %q，期望 %q", recorded.written, want)
			}
			if tc.closeBeforeOpen {
				if !slices.Equal(recorded.closed, []string{"opened"}) {
					t.Fatalf("迟到终端未关闭：%v", recorded.closed)
				}
				return
			}
			if term.phase == terminalRunning || term.phase == terminalReconnecting {
				if term.phase == terminalRunning {
					d.handleTerminalsDisconnected(d.serverConnection)
				}
				d.attachTerminal(term)
				waitBrowserValue(t, window.updates)()
				d.handleTerminalReplayFinished(term)
				d.setTerminalExited(term, "test", false)
			}
			client.openErr = nil
			d.restartTerminal(term)
			waitBrowserValue(t, window.updates)()
			if !slices.Equal(want, recorded.written) {
				t.Fatalf("重连或重启后重复输入 %q", recorded.written)
			}
		})
	}
}

type desktopInstallTerminalTestClient struct {
	*terminalClient
	openErr error
}

func (c *desktopInstallTerminalTestClient) OpenTerminal(ctx context.Context, req *runtimeclient.TerminalOpenRequest) (*runtimeprotocol.TerminalOpenResult, error) {
	result, err := c.terminalClient.OpenTerminal(ctx, req)
	if c.openErr != nil {
		return nil, c.openErr
	}
	return result, err
}
