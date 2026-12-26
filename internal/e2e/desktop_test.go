//go:build desktop_e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/internal/vnctest"
	"github.com/VaalaCat/openvaala/pkg/defs"
	ovruntime "github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/stretchr/testify/require"
)

const desktopWaitTimeout = 10 * time.Second

// buildDesktopOnce 编译带原生自动化入口和完整 CLI 的桌面程序，本包测试共用该产物。
var buildDesktopOnce = sync.OnceValues(func() (string, error) {
	// 1. 并行开发可显式指定已构建的真实程序；默认始终编译当前源码。
	if binary := os.Getenv("OPENVAALA_DESKTOP_E2E_BINARY"); binary != "" {
		absolute, err := filepath.Abs(binary)
		if err != nil {
			return "", err
		}
		info, err := os.Stat(absolute)
		if err != nil {
			return "", fmt.Errorf("desktop test binary: %w", err)
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("desktop test binary is not a regular file: %s", absolute)
		}
		return absolute, nil
	}
	// 2. 使用已有测试构建目录和 race 设置，自动化只进入本次测试程序。
	binary := filepath.Join(e2eBuildDirectory, "openvaala-app")
	arguments := []string{"build", "-tags", "desktop_e2e", "-ldflags", "-X github.com/VaalaCat/openvaala/pkg/defs.buildVersion=desktop-e2e", "-o", binary}
	if isRaceEnabled() {
		arguments = append(arguments, "-race")
	}
	if output, err := exec.Command("go", append(arguments, "../../cmd/openvaala-app")...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("build desktop: %w\n%s", err, output)
	}
	return binary, nil
})

// TestDesktopCLI 检查真实桌面程序在没有图形会话时保留完整命令树、配置查询和退出状态。
func TestDesktopCLI(t *testing.T) {
	// 1. 编译一次，并关闭显示与自动化环境；每个命令使用独立临时 HOME。
	binary, err := buildDesktopOnce()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("MYGO_AUTOMATION", "")
	cases := []struct {
		name      string
		arguments []string
		want      []string
		exitCode  int
	}{
		{"help", []string{"--help"}, []string{"app", "tui", "serve", "acp", "app-server", "codex", "web", "config", "plugin", "reindex"}, 0},
		{"version", []string{"--version"}, []string{"openvaala version "}, 0},
		{"configuration", []string{"config", "show"}, []string{"agent_name: assistant", "127.0.0.1:"}, 0},
		{"unknown_command", []string{"not-a-command"}, []string{"unknown command"}, 1},
		{"unknown_flag", []string{"--not-a-flag"}, []string{"unknown flag: --not-a-flag"}, 1},
	}
	for _, command := range []string{"app", "tui", "serve", "acp", "app-server", "codex", "web", "config", "plugin", "reindex", "completion"} {
		cases = append(cases, struct {
			name      string
			arguments []string
			want      []string
			exitCode  int
		}{command + "_help", []string{command, "--help"}, []string{"openvaala " + command}, 0})
	}
	// 2. 执行实际进程，检查输出和退出码，不启动 GUI。
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			config := writeE2EConfig(t, "http://127.0.0.1:1")
			ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
			defer cancel()
			command := exec.CommandContext(ctx, binary, append([]string{"--config-file", config}, test.arguments...)...)
			command.Env = getE2EEnvironment(filepath.Dir(config))
			command.Dir = filepath.Dir(config)
			output, err := command.CombinedOutput()
			exitCode := 0
			if err != nil {
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatalf("execute desktop CLI: %v\n%s", err, output)
				}
				exitCode = exit.ExitCode()
			}
			if ctx.Err() != nil || exitCode != test.exitCode {
				t.Fatalf("exit = %d, timeout = %v; want %d\n%s", exitCode, ctx.Err(), test.exitCode, output)
			}
			for _, want := range test.want {
				if !strings.Contains(string(output), want) {
					t.Fatalf("output lacks %q:\n%s", want, output)
				}
			}
		})
	}
}

// TestDesktopCLIProtocols 检查桌面程序真正运行 serve、ACP 和 app-server，标准输出保持线上协议。
func TestDesktopCLIProtocols(t *testing.T) {
	// 1. 不提供显示服务，复用真实后台与协议测试夹具。
	binary, err := buildDesktopOnce()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("MYGO_AUTOMATION", "")
	for _, protocol := range []string{"serve", "acp", "app-server"} {
		t.Run(protocol, func(t *testing.T) {
			model := newE2EModel(t)
			config := writeE2EConfig(t, model.server.URL)
			// 2. serve 用真实 Go Client 查询配置，两个 stdio 协议完成初始化后正常关闭。
			switch protocol {
			case "serve":
				startE2EServe(t, binary, config)
				client, stop := newE2ERuntimeClient(t, config)
				defer stop()
				eventsDone := make(chan struct{})
				go func() {
					defer close(eventsDone)
					for range client.Events() {
					}
				}()
				ctx, cancel := context.WithTimeout(t.Context(), e2eTimeout)
				defer cancel()
				models, err := client.ListModels(ctx, &ovruntime.ListModelsRequest{AgentName: "assistant"})
				if err != nil || len(models.Models) != 2 {
					t.Fatalf("serve model list = %+v, %v", models, err)
				}
				stop()
				<-eventsDone
			case "acp":
				wire := startACPWire(t, binary, config)
				wire.wire.close(t)
				wire.wire.process.stop(t)
			case "app-server":
				wire := startAppServer(t, binary, config, "stdio")
				var initialized struct {
					UserAgent string `json:"userAgent"`
					CodexHome string `json:"codexHome"`
				}
				wire.call(t, "initialize", codexClientInfo, &initialized)
				if !strings.HasPrefix(initialized.UserAgent, "openvaala/") || initialized.CodexHome != filepath.Dir(config) {
					t.Fatalf("app-server initialize = %+v", initialized)
				}
				wire.notify(t, "initialized", nil)
				wire.close(t)
				wire.process.stop(t)
			}
		})
	}
}

// desktopAutomation 是测试进程到 MyGo 原生自动化 socket 的顺序 NDJSON 连接。
type desktopAutomation struct {
	connection net.Conn
	encoder    *json.Encoder
	decoder    *json.Decoder
	nextID     int
}

// desktopAutomationNode 保存原生无障碍树里的可见状态和操作目标。
type desktopAutomationNode struct {
	ID     string `json:"id"`
	Parent string `json:"parent"`
	Bounds struct {
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		Width  float64 `json:"width"`
		Height float64 `json:"height"`
	} `json:"bounds"`
	Role        string   `json:"role"`
	Key         any      `json:"key"`
	Label       string   `json:"label"`
	Value       string   `json:"value"`
	Description string   `json:"description"`
	States      []string `json:"states"`
	Actions     []string `json:"actions"`
	WebView     bool     `json:"webView"`
}

// connectDesktopAutomation 等待本测试启动的桌面提供自动化连接，进程提前退出时报告 stderr。
func connectDesktopAutomation(t *testing.T, process *e2eProcess, socketPath string) *desktopAutomation {
	t.Helper()
	// 1. 在有限期限内拨号，路径必须由测试临时目录提供。
	deadline := time.Now().Add(desktopWaitTimeout)
	for {
		connection, err := net.DialTimeout("unix", socketPath, 100*time.Millisecond)
		if err == nil {
			t.Cleanup(func() { _ = connection.Close() })
			return &desktopAutomation{connection: connection, encoder: json.NewEncoder(connection), decoder: json.NewDecoder(connection)}
		}
		if time.Now().After(deadline) {
			t.Fatalf("desktop automation not ready: %v\n%s", err, process.stderr)
		}
		select {
		case <-process.exited:
			t.Fatalf("desktop exited before automation: %v\n%s", process.exitErr, process.stderr)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// call 发送一条 MyGo 自动化请求，校验响应身份并解码公开结果。
func (a *desktopAutomation) call(t *testing.T, method string, params, result any) {
	t.Helper()
	// 1. 发送实际请求并把协议错误报告为验收失败。
	payload, err := a.request(method, params)
	if err != nil {
		t.Fatal(err)
	}
	if result != nil {
		if err := json.Unmarshal(payload, result); err != nil {
			t.Fatalf("automation %s result: %v\n%s", method, err, payload)
		}
	}
}

// request 通过顺序 NDJSON 校验请求身份，返回完整结果或普通错误，供正常断开时的清理使用。
func (a *desktopAutomation) request(method string, params any) (json.RawMessage, error) {
	// 1. 每次调用设置期限，截图等大结果不使用 Scanner 限额。
	a.nextID++
	if err := a.connection.SetDeadline(time.Now().Add(desktopWaitTimeout)); err != nil {
		return nil, err
	}
	request := struct {
		ID     int    `json:"id"`
		Method string `json:"method"`
		Params any    `json:"params,omitempty"`
	}{a.nextID, method, params}
	if err := a.encoder.Encode(request); err != nil {
		return nil, fmt.Errorf("automation %s write: %w", method, err)
	}
	// 2. 检查身份和框架错误，不把未完成动作当成成功。
	var response struct {
		ID     int             `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := a.decoder.Decode(&response); err != nil {
		return nil, fmt.Errorf("automation %s read: %w", method, err)
	}
	if response.ID != request.ID {
		return nil, fmt.Errorf("automation %s response id %d, want %d", method, response.ID, request.ID)
	}
	if response.Error != nil {
		return nil, fmt.Errorf("automation %s: %s: %s", method, response.Error.Code, response.Error.Message)
	}
	return response.Result, nil
}

// writeDesktopE2EConfig 在既有 E2E 配置里补齐桌面默认 Agent，不修改共用 fixture 的 assistant。
func writeDesktopE2EConfig(t *testing.T, modelURL string) string {
	t.Helper()
	// 1. 复用原配置和模型，复制 assistant 的真实模型设置，只换 Agent 名称。
	config := writeE2EConfig(t, modelURL)
	definition, err := os.ReadFile(filepath.Join(filepath.Dir(config), "agents", "assistant.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	definition = []byte(strings.Replace(string(definition), "name: assistant", "name: default", 1))
	if err := os.WriteFile(filepath.Join(filepath.Dir(config), "agents", "default.yaml"), definition, 0600); err != nil {
		t.Fatal(err)
	}
	return config
}

// startDesktopGUI 启动独立 HOME 的原生桌面，等待唯一内容窗口和自动化连接。
func startDesktopGUI(t *testing.T, binary, config string, arguments ...string) (*e2eProcess, *desktopAutomation, int) {
	t.Helper()
	// 自动化 socket 使用短的私有临时目录。
	directory, err := os.MkdirTemp("", "ov-desktop-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	socketPath := filepath.Join(directory, "automation.sock")
	t.Setenv("TMPDIR", directory)
	t.Setenv("MYGO_AUTOMATION", socketPath)
	t.Setenv("GSETTINGS_BACKEND", "memory")
	stopServeOnCleanup(t, binary, config)
	process, _ := startE2EProcess(t, binary, config, arguments, false)
	automation := connectDesktopAutomation(t, process, socketPath)
	// 失败验收也通过真实确认按钮放弃本测试草稿，再由共用进程夹具检查退出码。
	t.Cleanup(func() {
		select {
		case <-process.exited:
			return
		default:
		}
		defer func() {
			select {
			case <-process.exited:
			case <-time.After(5 * time.Second):
			}
		}()
		_, err := automation.request("menu", map[string]any{"path": desktopQuitMenuPath()})
		if err != nil {
			_ = process.command.Process.Signal(syscall.SIGTERM)
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case <-process.exited:
				return
			default:
			}
			raw, err := automation.request("tree", nil)
			if err != nil {
				return
			}
			var tree struct {
				Nodes []desktopAutomationNode `json:"nodes"`
			}
			if json.Unmarshal(raw, &tree) != nil {
				return
			}
			for _, node := range tree.Nodes {
				if node.Role == "button" && (node.Label == "放弃并退出" || node.Label == "Discard and quit") {
					_, _ = automation.request("act", map[string]any{"id": node.ID, "action": "press"})
					select {
					case <-process.exited:
					case <-time.After(5 * time.Second):
					}
					return
				}
			}
			time.Sleep(30 * time.Millisecond)
		}
	})
	// 2. 等待真实原生窗口；不把 WebView 或多个主窗口当成成功。
	deadline := time.Now().Add(desktopWaitTimeout)
	for {
		var result struct {
			Windows []struct {
				ID   int    `json:"id"`
				Kind string `json:"kind"`
			} `json:"windows"`
		}
		automation.call(t, "windows", nil, &result)
		if len(result.Windows) > 0 {
			if len(result.Windows) != 1 || result.Windows[0].Kind != "content" {
				t.Fatalf("native windows = %+v", result.Windows)
			}
			return process, automation, result.Windows[0].ID
		}
		if time.Now().After(deadline) {
			t.Fatal("desktop window did not appear")
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// waitNode 读取真实原生树，等待指定可见控件状态出现。
func (a *desktopAutomation) waitNode(t *testing.T, window int, matches func(desktopAutomationNode) bool) desktopAutomationNode {
	t.Helper()
	// 1. 使用树里的实际状态等待，不调用业务 handler。
	deadline := time.Now().Add(desktopWaitTimeout)
	for {
		var tree struct {
			Nodes []desktopAutomationNode `json:"nodes"`
		}
		a.call(t, "tree", map[string]any{"window": window}, &tree)
		for _, node := range tree.Nodes {
			if matches(node) {
				return node
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("native node did not reach expected state; native controls:\n%s", formatDesktopNodes(tree.Nodes))
		}
		time.Sleep(40 * time.Millisecond)
	}
}

// capture 保存真实原生截图与树；未指定验收目录时只留在测试临时目录。
func (a *desktopAutomation) capture(t *testing.T, window int, name string, exactSize ...image.Point) string {
	t.Helper()
	// 1. 等待最近输入的绘制；持续流式动画不要求完全停止。
	if _, err := a.request("idle", map[string]any{"window": window, "timeout": 250}); err != nil && !strings.Contains(err.Error(), "timeout") {
		t.Fatal(err)
	}
	var capture struct {
		PNG    string `json:"png"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	}
	a.call(t, "capture", map[string]any{"window": window}, &capture)
	png, err := base64.StdEncoding.DecodeString(capture.PNG)
	validSize := capture.Width >= 640 && capture.Height >= 480
	if len(exactSize) != 0 {
		validSize = capture.Width == exactSize[0].X && capture.Height == exactSize[0].Y
	}
	if err != nil || len(png) == 0 || !validSize {
		t.Fatalf("native capture %dx%d: %v", capture.Width, capture.Height, err)
	}
	directory := os.Getenv("OPENVAALA_DESKTOP_E2E_ARTIFACTS")
	if directory == "" {
		directory = t.TempDir()
	}
	directory = filepath.Join(directory, strings.ReplaceAll(t.Name(), "/", "-"))
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, name+".png"), png, 0600); err != nil {
		t.Fatal(err)
	}
	// 2. 同时保留无障碍树，报告截图具体位置。
	var tree json.RawMessage
	a.call(t, "tree", map[string]any{"window": window}, &tree)
	if err := os.WriteFile(filepath.Join(directory, name+".json"), tree, 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, name+".png")
	t.Logf("native capture: %s", path)
	return path
}

// setText 按当前树中的输入控件 ID 编辑完整文本。
func (a *desktopAutomation) setText(t *testing.T, window int, key, value string) {
	t.Helper()
	// 1. 选取输入角色，使用当前帧实际 ID，不复用旧节点值。
	node := a.waitNode(t, window, func(n desktopAutomationNode) bool { return n.Role == "textField" && fmt.Sprint(n.Key) == key })
	a.call(t, "act", map[string]any{"window": window, "id": node.ID, "action": "setValue", "text": value}, nil)
	a.waitNode(t, window, func(n desktopAutomationNode) bool {
		return n.Role == "textField" && fmt.Sprint(n.Key) == key && n.Value == value
	})
	// 树里先出现新文字，应用要再画一帧才把它记入草稿；等画完，后面的切换才不会抢在记录之前。
	if _, err := a.request("idle", map[string]any{"window": window, "timeout": 500}); err != nil && !strings.Contains(err.Error(), "timeout") {
		t.Fatal(err)
	}
}

// press 等待实际按钮可用，滚到可见位置并通过无障碍动作按下。
func (a *desktopAutomation) press(t *testing.T, window int, label string) {
	t.Helper()
	// 1. 虚拟行可能在切换后失效；仅当框架确认尚未执行动作时重新定位。
	deadline := time.Now().Add(desktopWaitTimeout)
	for {
		node := a.waitNode(t, window, func(n desktopAutomationNode) bool {
			return (n.Role == "button" || n.Role == "menuButton" || n.Role == "tab" || n.Role == "radio") && n.Label == label && !slices.Contains(n.States, "disabled")
		})
		_, err := a.request("act", map[string]any{"window": window, "id": node.ID, "action": "scrollIntoView"})
		if err == nil {
			_, err = a.request("act", map[string]any{"window": window, "id": node.ID, "action": "press"})
		}
		if err == nil {
			return
		}
		if !strings.Contains(err.Error(), ": no_element:") || time.Now().After(deadline) {
			t.Fatalf("press %q: %v", label, err)
		}
	}
}

// getNodes 读取当前窗口的无障碍树节点。
func (a *desktopAutomation) getNodes(t *testing.T, window int) []desktopAutomationNode {
	t.Helper()
	var tree struct {
		Nodes []desktopAutomationNode `json:"nodes"`
	}
	a.call(t, "tree", map[string]any{"window": window}, &tree)
	return tree.Nodes
}

// sendInput 向窗口内容发送输入事件，和 desktopdrive 的 click、key 一样。
func (a *desktopAutomation) sendInput(t *testing.T, window int, events ...map[string]any) {
	t.Helper()
	a.call(t, "input", map[string]any{"window": window, "events": events}, nil)
}

// clickNode 在控件中心点击；菜单条目没有按压动作，只能点击。
func (a *desktopAutomation) clickNode(t *testing.T, window int, node desktopAutomationNode, button string) {
	t.Helper()
	event := map[string]any{"type": "click", "x": node.Bounds.X + node.Bounds.Width/2, "y": node.Bounds.Y + node.Bounds.Height/2}
	if button != "" {
		event["button"] = button
	}
	a.sendInput(t, window, event)
}

// settle 等窗口画完已请求的帧；持续动画不要求完全停止。
func (a *desktopAutomation) settle(t *testing.T, window int) {
	t.Helper()
	if _, err := a.request("idle", map[string]any{"window": window, "timeout": 500}); err != nil && !strings.Contains(err.Error(), "timeout") {
		t.Fatal(err)
	}
}

// waitSettledNode 返回 matches 选中的控件，位置取自窗口画完已请求的帧之后：
// 列表刷新的结果先请求一帧、帧画完才重排，不等这一帧就读边界，读到的是重排前的位置，坐标点击会落空。
func (a *desktopAutomation) waitSettledNode(t *testing.T, window int, matches func(desktopAutomationNode) bool) desktopAutomationNode {
	t.Helper()
	deadline := time.Now().Add(desktopWaitTimeout)
	for {
		// 持续动画（运行中的转圈）让窗口一直有待画的帧，idle 超时时按已有位置继续，由两次读取一致来确认。
		a.settle(t, window)
		first := a.waitNode(t, window, matches)
		a.settle(t, window)
		second := a.waitNode(t, window, matches)
		if first.Bounds == second.Bounds {
			return second
		}
		if time.Now().After(deadline) {
			t.Fatalf("node bounds keep moving: %+v -> %+v", first.Bounds, second.Bounds)
		}
	}
}

// clickMenuItem 点击已打开的主题菜单里的条目。
func (a *desktopAutomation) clickMenuItem(t *testing.T, window int, label string) {
	t.Helper()
	item := a.waitNode(t, window, func(n desktopAutomationNode) bool { return n.Role == "menuItem" && n.Label == label })
	a.clickNode(t, window, item, "")
}

// typeText 把文字输入给当前焦点控件。
func (a *desktopAutomation) typeText(t *testing.T, window int, text string) {
	t.Helper()
	a.sendInput(t, window, map[string]any{"type": "text", "text": text})
}

// pressKey 按一个键，写法同 desktopdrive 的 key，例如 Enter、Tab、ctrl+Enter。
func (a *desktopAutomation) pressKey(t *testing.T, window int, key string) {
	t.Helper()
	a.sendInput(t, window, map[string]any{"type": "key", "key": key})
}

// desktopQuitMenuPath 返回中文原生系统菜单中的应用退出项。
func desktopQuitMenuPath() []string {
	// 1. macOS 的应用角色把应用名拼入退出标签。
	label := "退出"
	if runtime.GOOS == "darwin" {
		label += "OpenVaala"
	}
	return []string{"OpenVaala", label}
}

// waitNodeAbsent 等待树里不再有满足条件的节点。
func (a *desktopAutomation) waitNodeAbsent(t *testing.T, window int, matches func(desktopAutomationNode) bool) {
	t.Helper()
	deadline := time.Now().Add(desktopWaitTimeout)
	for {
		nodes := a.getNodes(t, window)
		if !slices.ContainsFunc(nodes, matches) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("native node is still present; native controls:\n%s", formatDesktopNodes(nodes))
		}
		time.Sleep(40 * time.Millisecond)
	}
}

// waitFocusedNode 等待焦点进入指定的原生控件。
func (a *desktopAutomation) waitFocusedNode(t *testing.T, window int, match func(desktopAutomationNode) bool) {
	t.Helper()
	deadline := time.Now().Add(desktopWaitTimeout)
	for {
		var tree struct {
			Focus string                  `json:"focus"`
			Nodes []desktopAutomationNode `json:"nodes"`
		}
		a.call(t, "tree", map[string]any{"window": window}, &tree)
		for _, node := range tree.Nodes {
			if node.ID == tree.Focus && match(node) {
				return
			}
		}
		if time.Now().After(deadline) {
			focused := "none"
			for _, node := range tree.Nodes {
				if node.ID == tree.Focus {
					focused = fmt.Sprintf("%s %q key=%v", node.Role, node.Label, node.Key)
				}
			}
			t.Fatalf("focus did not reach expected control: %s %s; native controls:\n%s", tree.Focus, focused, formatDesktopNodes(tree.Nodes))
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// waitLabel 等待有指定标签的控件出现并返回它。
func (a *desktopAutomation) waitLabel(t *testing.T, window int, label string) desktopAutomationNode {
	t.Helper()
	return a.waitNode(t, window, func(n desktopAutomationNode) bool { return n.Label == label })
}

// requireDesktopDisplay 没有图形会话时跳过。
func requireDesktopDisplay(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		t.Skip("run with xvfb-run or a graphical session")
	}
	binary, err := buildDesktopOnce()
	if err != nil {
		t.Fatal(err)
	}
	return binary
}

// TestDesktopGUIRemoteDesktop 从原生 App 接入真实 serve 上的本机、SSH 和 VNC 桌面。
func TestDesktopGUIRemoteDesktop(t *testing.T) {
	if runtime.GOOS != "linux" || os.Getenv("DISPLAY") == "" {
		t.Skip("run with xvfb-run in the Linux GTK test environment")
	}
	app := requireDesktopDisplay(t)
	for _, tt := range []struct {
		name, executor, lang, theme string
		windowSize, screenSize      image.Point
	}{
		{"local", "local", "zh-CN", "light", image.Pt(1280, 820), image.Pt(1920, 1080)},
		{"ssh", "desktop-ssh", "en", "dark", image.Pt(390, 844), image.Pt(1920, 1080)},
		{"vnc", "local", "en", "dark", image.Pt(390, 844), image.Pt(640, 400)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 1. 让 App 和被控制的桌面位于不同的显示会话。
			if tt.name == "ssh" && os.Getenv("OV_DESKTOP_E2E_PORT") == "" {
				t.Skip("run ssh.sh with the tagged GUI test command")
			}
			if tt.name == "local" {
				for _, tool := range []string{"Xvfb", "xterm", "xsetroot", "xev", "xdotool", "stdbuf"} {
					if _, err := exec.LookPath(tool); err != nil {
						t.Skipf("local X11 fixture needs %s", tool)
					}
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
			defer cancel()
			model := newE2EModel(t)
			cfg := writeDesktopE2EConfig(t, model.server.URL)
			home := filepath.Dir(cfg)
			if tt.name == "ssh" {
				config := "id: desktop-ssh\nkind: ssh\ndescription: Desktop test\nworkspace_directory: /home/test\nssh:\n  address: test@127.0.0.1:" + os.Getenv("OV_DESKTOP_E2E_PORT") + "\n  identity_file: " + os.Getenv("OV_DESKTOP_E2E_KEY") + "\n"
				require.NoError(t, os.MkdirAll(filepath.Join(home, "executors"), 0700))
				require.NoError(t, os.WriteFile(filepath.Join(home, "executors", "desktop-ssh.yaml"), []byte(config), 0600))
			}
			display, authority := os.Getenv("DISPLAY"), os.Getenv("XAUTHORITY")
			if tt.name == "local" {
				startDesktopE2EXvfb(t)
			}
			sourceDisplay := os.Getenv("DISPLAY")
			var server string
			if bin := os.Getenv("OV_DESKTOP_E2E_BIN"); bin != "" {
				server = filepath.Join(bin, "openvaala")
			} else {
				server = buildOpenVaala(t)
			}
			startE2EServe(t, server, cfg)
			tp := func(name string) string { return filepath.Join(home, name) }
			var sourceCommand func(string) string
			switch tt.name {
			case "local":
				sourceCommand = func(command string) string {
					t.Helper()
					cmd := exec.CommandContext(ctx, "bash", "-ec", command)
					cmd.Dir = home
					cmd.Env = append(getE2EEnvironment(home), "DISPLAY="+sourceDisplay, "XAUTHORITY=", "LANG=C.UTF-8")
					out, err := cmd.CombinedOutput()
					require.NoError(t, err, "%s", out)
					return strings.TrimSpace(string(out))
				}
			case "ssh":
				sourceCommand = func(command string) string {
					t.Helper()
					return desktopSSHCommand(t, ctx, `set -e; cd "$HOME"; `+command)
				}
			}
			t.Setenv("DISPLAY", display)
			t.Setenv("XAUTHORITY", authority)
			client, stop := newE2ERuntimeClient(t, cfg)
			waitWorldConnection(t, client)
			eventsDone := make(chan struct{})
			defer func() { stop(); <-eventsDone }()
			terminalIDs := make(chan string, 1)
			terminalOutput := make(chan []byte, 128)
			go func() {
				defer close(eventsDone)
				for event := range client.Events() {
					switch e := event.(type) {
					case *runtimeclient.TerminalsChanged:
						for _, term := range e.Terminals {
							if term.ExecutorID == tt.executor && term.Directory == "/home/test" {
								select {
								case terminalIDs <- term.TerminalID:
								default:
								}
							}
						}
					case *runtimeclient.TerminalOutput:
						select {
						case terminalOutput <- e.Data:
						default:
						}
					}
				}
			}()
			first, second := color.RGBA{40, 64, 96, 255}, color.RGBA{46, 87, 58, 255}
			var vnc *vnctest.Server
			if tt.name == "vnc" {
				vnc = vnctest.NewServer(t, vnctest.ServerOpt{Width: tt.screenSize.X, Height: tt.screenSize.Y})
				vnc.Fill(image.Rectangle{Max: tt.screenSize}, first)
				_, err := client.SetLocalDesktop(ctx, &defs.DesktopConfig{VNCAddress: vnc.Address()})
				require.NoError(t, err)
			}
			conversation, err := client.CreateConversation(ctx, &runtimeclient.CreateConversationRequest{AgentName: "default", ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: tt.executor}})
			require.NoError(t, err)
			_, err = client.SubmitInput(ctx, &runtimeclient.SubmitInputRequest{ConversationID: conversation.ID, Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "Open the test workspace"}}}})
			require.NoError(t, err)
			model.next(t).reply <- e2eModelReply{text: "Test workspace ready"}
			require.NoError(t, client.SetConversationTitle(ctx, conversation.ID, "Native desktop E2E"))
			prefs, err := json.Marshal(map[string]any{"language": tt.lang, "theme": tt.theme, "width": tt.windowSize.X, "height": tt.windowSize.Y})
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(tp(".config/OpenVaala"), 0700))
			require.NoError(t, os.WriteFile(tp(".config/OpenVaala/preferences.json"), prefs, 0600))
			_, a, window := startDesktopGUI(t, app, cfg)
			if tt.windowSize.X < 640 {
				a.press(t, window, "Toggle sidebar")
			}
			a.press(t, window, "Native desktop E2E")
			l := func(zh, en string) string {
				if tt.lang == "en" {
					return en
				}
				return zh
			}
			open := func() {
				t.Helper()
				a.press(t, window, l("新建标签", "New tab"))
				a.clickMenuItem(t, window, l("桌面", "Desktop"))
				if tt.name == "ssh" {
					a.clickMenuItem(t, window, tt.executor)
				}
			}
			open()
			// 2. 确认安装按钮只在原 SSH 终端预填，未执行；由测试进程单独准备容器。
			if tt.name == "ssh" {
				a.waitLabel(t, window, "The desktop host is not installed on desktop-ssh.")
				a.capture(t, window, "release-native-en-390-install", tt.windowSize)
				require.NoError(t, client.SubscribeTerminals(ctx))
				a.press(t, window, "Install desktop host")
				var terminalID string
				select {
				case terminalID = <-terminalIDs:
				case <-time.After(e2eTimeout):
					t.Fatal("SSH install terminal did not open")
				}
				_, err := client.AttachTerminal(ctx, terminalID, 0)
				require.NoError(t, err)
				var output strings.Builder
				deadline := time.After(e2eTimeout)
				for !strings.Contains(output.String(), "curl -fL") || !strings.Contains(output.String(), "chmod +x") {
					select {
					case chunk := <-terminalOutput:
						output.Write(chunk)
					case <-deadline:
						t.Fatalf("install terminal did not echo the command: %q", output.String())
					}
				}
				require.Equal(t, "not-installed", sourceCommand(`test ! -e ~/.local/bin/openvaala-envd && printf not-installed`))
				a.capture(t, window, "release-native-en-390-prefill", tt.windowSize)
				require.NoError(t, client.CloseTerminal(ctx, terminalID))
				sourceCommand(`install /fixture/openvaala-envd ~/.local/bin/openvaala-envd; sudo env DEBIAN_FRONTEND=noninteractive apt install -y xvfb xfce4 xfce4-terminal dbus-x11 && sudo apt install -y xterm x11-utils xdotool`)
				a.press(t, window, l("桌面", "Desktop"))
				raw := sourceCommand(`~/.local/bin/openvaala-envd envd desktop env`)
				remote := sourceCommand
				sourceCommand = func(command string) string { return remote(raw + "\n" + command) }
			}
			if sourceCommand != nil {
				sourceCommand(`xsetroot -solid '#284060';
nohup stdbuf -oL xev -geometry 240x200+600+120 -event button </dev/null >t25c-mouse.log 2>&1 &
LC_ALL=C.UTF-8 nohup xterm -u8 -title ov-t25c-input -geometry 60x15+40+60 -bg '#284060' -e sh -c 'while IFS= read -r line; do printf "%s\n" "$line" >> t25c-input.log; done' </dev/null >t25c-term.log 2>&1 &
echo $! >t25c-term.pid
timeout 15 xdotool search --sync --onlyvisible --name '^Event Tester$' | head -n1
terminal=$(timeout 15 xdotool search --sync --onlyvisible --name '^ov-t25c-input$' | head -n1)
xdotool windowfocus --sync "$terminal"`)
			}
			// 3. 验像素、键鼠、中文输入和只读；释放标签后换背景色再打开。
			canvas := func(n desktopAutomationNode) bool {
				return fmt.Sprint(n.Key) == "remote-desktop-screen" || n.Label == l(tt.executor+" 的桌面画面", "Desktop of "+tt.executor)
			}
			point := func(p image.Point) map[string]any {
				b := a.waitSettledNode(t, window, canvas).Bounds
				scale := min(b.Width/float64(tt.screenSize.X), b.Height/float64(tt.screenSize.Y))
				return map[string]any{"type": "click", "x": b.X + (b.Width-float64(tt.screenSize.X)*scale)/2 + float64(p.X)*scale, "y": b.Y + (b.Height-float64(tt.screenSize.Y)*scale)/2 + float64(p.Y)*scale}
			}
			expectFrame := func(want color.RGBA) {
				t.Helper()
				frameCtx, end := context.WithTimeout(ctx, 35*time.Second)
				defer end()
				desktopEventually(t, frameCtx, "expected desktop pixels", func() bool {
					var frame struct {
						PNG string `json:"png"`
					}
					a.call(t, "capture", map[string]any{"window": window}, &frame)
					raw, err := base64.StdEncoding.DecodeString(frame.PNG)
					require.NoError(t, err)
					img, err := png.Decode(bytes.NewReader(raw))
					require.NoError(t, err)
					count := 0
					b := img.Bounds()
					for y := b.Min.Y; y < b.Max.Y; y += 4 {
						for x := b.Min.X; x < b.Max.X; x += 4 {
							if color.RGBAModel.Convert(img.At(x, y)) == want {
								count++
							}
						}
					}
					return count > 80
				})
			}
			expectFrame(first)
			inputCtx, stopInput := context.WithTimeout(ctx, e2eTimeout)
			defer stopInput()
			mouse := image.Pt(680, 200)
			if vnc != nil {
				mouse = image.Pt(100, 100)
			}
			readOnly := l("只读", "Read-only")
			showReadOnly := func() desktopAutomationNode {
				t.Helper()
				if tt.windowSize.X < 640 {
					a.press(t, window, l("更多", "More"))
				}
				return a.waitLabel(t, window, readOnly)
			}
			toggle := func() {
				t.Helper()
				if tt.windowSize.X < 640 {
					a.press(t, window, l("更多", "More"))
					a.clickMenuItem(t, window, readOnly)
				} else {
					a.press(t, window, readOnly)
				}
			}
			require.Equal(t, tt.executor == "local", slices.Contains(showReadOnly().States, "checked"))
			if tt.windowSize.X < 640 {
				a.pressKey(t, window, "Escape")
			}
			if tt.executor == "local" {
				a.sendInput(t, window, point(mouse))
				if vnc == nil {
					require.NotContains(t, sourceCommand(`sleep 0.3; cat t25c-mouse.log`), "ButtonPress")
				} else {
					quiet := time.NewTimer(300 * time.Millisecond)
					defer quiet.Stop()
				waitForNoClick:
					for {
						select {
						case event := <-vnc.Events():
							require.False(t, event.Kind == vnctest.EventPointer && event.Buttons != 0, "默认只读转发了点击：%+v", event)
						case <-quiet.C:
							break waitForNoClick
						}
					}
				}
				toggle()
			}
			a.sendInput(t, window, point(mouse))
			if vnc != nil {
				waitDesktopGUIVNCEvent(t, ctx, vnc, func(e vnctest.Event) bool {
					return e.Kind == vnctest.EventPointer && e.Buttons == 1 && absDesktopGUI(e.X-mouse.X) <= 6 && absDesktopGUI(e.Y-mouse.Y) <= 6
				})
			} else {
				desktopEventually(t, inputCtx, "X11 pointer click", func() bool { return strings.Contains(sourceCommand(`cat t25c-mouse.log`), "ButtonPress") })
				a.sendInput(t, window, point(image.Pt(170, 120)))
			}
			a.waitFocusedNode(t, window, canvas)
			a.typeText(t, window, "中文")
			a.pressKey(t, window, "Enter")
			if vnc != nil {
				for _, key := range []uint32{0x01004e2d, 0x01006587, 0xff0d} {
					waitDesktopGUIVNCEvent(t, ctx, vnc, func(e vnctest.Event) bool { return e.Kind == vnctest.EventKey && e.Keysym == key && e.IsDown })
				}
			} else {
				desktopEventually(t, inputCtx, "X11 UTF-8 input", func() bool { return sourceCommand(`cat t25c-input.log 2>/dev/null || true`) == "中文" })
			}
			a.capture(t, window, l("release-native-zh-CN-1280-focused", "release-native-en-390-focused"), tt.windowSize)
			toggle()
			a.sendInput(t, window, point(mouse))
			a.typeText(t, window, "blocked")
			a.pressKey(t, window, "Enter")
			a.capture(t, window, l("release-native-zh-CN-1280-readonly", "release-native-en-390-readonly"), tt.windowSize)
			toggle()
			if vnc == nil {
				a.sendInput(t, window, point(image.Pt(170, 120)))
			} else {
				// 用焦点动作，不再发送鼠标，下一次键入是判断只读的顺序标记。
				n := a.waitNode(t, window, canvas)
				a.call(t, "act", map[string]any{"window": window, "id": n.ID, "action": "focus"}, nil)
			}
			a.typeText(t, window, "ok")
			a.pressKey(t, window, "Enter")
			if vnc != nil {
				e := waitDesktopGUIVNCEvent(t, ctx, vnc, func(e vnctest.Event) bool {
					return e.Kind == vnctest.EventKey && e.IsDown || e.Kind == vnctest.EventPointer && e.Buttons != 0
				})
				require.Equal(t, vnctest.EventKey, e.Kind)
				require.EqualValues(t, 'o', e.Keysym)
			} else {
				desktopEventually(t, inputCtx, "read-only did not reach X11 terminal", func() bool { return sourceCommand(`cat t25c-input.log`) == "中文\nok" })
				require.Equal(t, 1, strings.Count(sourceCommand(`cat t25c-mouse.log`), "ButtonPress"))
			}
			// 4. 用桌面标签自己的关闭按钮释放接入，再开标签检查新画面。
			tab := a.waitNode(t, window, func(n desktopAutomationNode) bool {
				return n.Role == "button" && n.Label == l("桌面", "Desktop") && n.Parent != ""
			})
			closeButton := a.waitNode(t, window, func(n desktopAutomationNode) bool {
				return n.Parent == tab.Parent && n.Role == "button" && n.Label == l("关闭", "Close")
			})
			a.call(t, "act", map[string]any{"window": window, "id": closeButton.ID, "action": "press"}, nil)
			a.waitNodeAbsent(t, window, canvas)
			if vnc != nil {
				vnc.Fill(image.Rectangle{Max: tt.screenSize}, second)
			} else {
				// XFCE 的桌面窗口会盖住根窗口；用独立 X11 窗口呈现重连后的颜色。
				sourceCommand(`kill "$(cat t25c-term.pid)";
nohup xterm -title ov-t25c-reconnect -geometry 90x30+40+60 -bg '#2e573a' -e sleep 60 </dev/null >t25c-reconnect.log 2>&1 &
timeout 15 xdotool search --sync --onlyvisible --name '^ov-t25c-reconnect$' | head -n1`)
			}
			open()
			expectFrame(second)
			a.capture(t, window, l("release-native-zh-CN-1280-reconnected", "release-native-en-390-reconnected"), tt.windowSize)
		})
	}
}

// waitDesktopGUIVNCEvent 跳过画面请求，只等待测试正在验收的 RFB 输入。
func waitDesktopGUIVNCEvent(t *testing.T, ctx context.Context, vnc *vnctest.Server, match func(vnctest.Event) bool) vnctest.Event {
	t.Helper()
	// 1. 订阅真实发到测试 RFB 端点的事件，报告最近一条事件。
	timer := time.NewTimer(e2eTimeout)
	defer timer.Stop()
	var e vnctest.Event
	for {
		select {
		case e = <-vnc.Events():
			if match(e) {
				return e
			}
		case <-timer.C:
			t.Fatalf("RFB input missing, last event %+v", e)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func absDesktopGUI(n int) int { return max(n, -n) }

// TestDesktopGUIChat 验证原生 App 发给真实 serve 的消息在模型结束前已经出现在窗口中。
func TestDesktopGUIChat(t *testing.T) {
	// 1. 打开原生 App，从编辑器发送一条消息。
	binary := requireDesktopDisplay(t)
	model := newE2EModel(t)
	config := writeDesktopE2EConfig(t, model.server.URL)
	_, a, window := startDesktopGUI(t, binary, config, "app")
	const prompt = "native desktop 中文消息"
	a.submitMessage(t, window, prompt)
	request := a.waitModelRequest(t, window, model)
	if got := getModelLastUserText(request.body); got != prompt {
		t.Fatalf("model received %q, want %q", got, prompt)
	}
	// 2. 保持模型流打开，等待两次增量各自显示。
	chunks := make(chan string, 2)
	defer close(chunks)
	request.reply <- e2eModelReply{stream: chunks}
	chunks <- "原生流式回复"
	a.waitLabel(t, window, "原生流式回复")
	chunks <- " 已继续"
	a.waitLabel(t, window, "原生流式回复 已继续")
}

// TestDesktopGUIConversationSwitch 验证打开另一条对话再返回时，窗口显示各自的历史。
func TestDesktopGUIConversationSwitch(t *testing.T) {
	// 1. 从原生 App 建立两条独立对话。
	binary := requireDesktopDisplay(t)
	model := newE2EModel(t)
	config := writeDesktopE2EConfig(t, model.server.URL)
	_, a, window := startDesktopGUI(t, binary, config)
	for i, name := range []string{"Alpha workspace", "Bravo workspace"} {
		if i > 0 {
			a.press(t, window, "新对话")
		}
		a.submitMessage(t, window, name)
		a.waitModelRequest(t, window, model).reply <- e2eModelReply{text: "Reply for " + name}
		a.waitLabel(t, window, "Reply for "+name)
	}
	// 2. 先切回第一条，再重开第二条。
	for _, name := range []string{"Alpha workspace", "Bravo workspace"} {
		a.press(t, window, name)
		a.waitLabel(t, window, "Reply for "+name)
	}
}

// TestDesktopGUITerminal 通过标签栏启动真实 PTY，在终端里执行命令并读取结果。
func TestDesktopGUITerminal(t *testing.T) {
	// 1. 建立对话并从标签菜单启动终端。
	binary := requireDesktopDisplay(t)
	t.Setenv("SHELL", "/bin/sh")
	model := newE2EModel(t)
	config := writeDesktopE2EConfig(t, model.server.URL)
	_, a, window := startDesktopGUI(t, binary, config)
	a.submitMessage(t, window, "Terminal workspace")
	a.waitModelRequest(t, window, model).reply <- e2eModelReply{text: "Terminal workspace ready"}
	a.waitLabel(t, window, "Terminal workspace ready")
	a.press(t, window, "新建标签")
	a.clickMenuItem(t, window, "终端")
	terminal := a.waitNode(t, window, func(n desktopAutomationNode) bool {
		return n.Role == "group" && n.Label == "终端" && strings.ContainsAny(n.Value, "$#")
	})
	// 2. 只接受 shell 算出的结果，不匹配命令回显。
	a.call(t, "act", map[string]any{"window": window, "id": terminal.ID, "action": "focus"}, nil)
	a.typeText(t, window, "echo native-$((40+2))")
	a.pressKey(t, window, "Enter")
	a.waitNode(t, window, func(n desktopAutomationNode) bool {
		return n.ID == terminal.ID && strings.Contains(n.Value, "native-42")
	})
}

// TestDesktopGUIFiles 从真实 serve 的工作目录打开文件，在编辑器中读取内容。
func TestDesktopGUIFiles(t *testing.T) {
	// 1. 给对话一个实际文件所在的目录。
	binary := requireDesktopDisplay(t)
	model := newE2EModel(t)
	config := writeDesktopE2EConfig(t, model.server.URL)
	root := t.TempDir()
	appendE2EConfig(t, config, fmt.Sprintf("  workspace_directory: %q\n", root))
	const name, content = "greeting.txt", "Hello from the workspace\n"
	require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(content), 0600))
	_, a, window := startDesktopGUI(t, binary, config)
	a.submitMessage(t, window, "File workspace")
	a.waitModelRequest(t, window, model).reply <- e2eModelReply{text: "File workspace ready"}
	a.waitLabel(t, window, "File workspace ready")
	// 2. 从文件面板打开文件，等待 serve 读回的内容。
	a.press(t, window, "文件")
	a.press(t, window, name)
	a.waitNode(t, window, func(n desktopAutomationNode) bool {
		return n.Role == "textField" && n.Label == name && n.Value == content
	})
}

// TestDesktopGUIBrowser 从对话打开浏览器标签，并切回仍在的对话。
func TestDesktopGUIBrowser(t *testing.T) {
	// 1. 在真实对话的标签菜单打开浏览器；不访问外部网页。
	binary := requireDesktopDisplay(t)
	model := newE2EModel(t)
	config := writeDesktopE2EConfig(t, model.server.URL)
	_, a, window := startDesktopGUI(t, binary, config)
	a.submitMessage(t, window, "Browser workspace")
	a.waitModelRequest(t, window, model).reply <- e2eModelReply{text: "Browser workspace ready"}
	a.waitLabel(t, window, "Browser workspace ready")
	a.press(t, window, "新建标签")
	a.clickMenuItem(t, window, "浏览器")
	a.waitNode(t, window, func(n desktopAutomationNode) bool { return n.Role == "textField" && n.Key == "address" })
	// 2. 返回对话后仍能读到原先的回复。
	a.press(t, window, "Browser workspace")
	a.waitLabel(t, window, "Browser workspace ready")
}

// TestDesktopGUISettingsPages 打开原生设置，读取真实配置，再返回对话。
func TestDesktopGUISettingsPages(t *testing.T) {
	// 1. 从设置打开模型服务，等待 serve 提供配置里的本地 Provider。
	binary := requireDesktopDisplay(t)
	model := newE2EModel(t)
	config := writeDesktopE2EConfig(t, model.server.URL)
	_, a, window := startDesktopGUI(t, binary, config)
	a.waitModelControls(t, window)
	a.press(t, window, "设置")
	a.press(t, window, "模型服务")
	a.press(t, window, "local")
	a.waitNode(t, window, func(n desktopAutomationNode) bool { return n.Role == "textField" && n.Value == model.server.URL })
	// 2. 返回对话后输入仍可用。
	a.pressKey(t, window, "Escape")
	a.waitModelControls(t, window)
}

// waitModelControls 等待已连接的 serve 提供可用模型。
func (a *desktopAutomation) waitModelControls(t *testing.T, window int) {
	t.Helper()
	// 1. 模型按钮必须可用，只有外框出现还不算连上。
	a.waitNode(t, window, func(n desktopAutomationNode) bool {
		return n.Role == "popUpButton" && n.Key == "model-controls" && !slices.Contains(n.States, "disabled")
	})
}

// submitMessage 从对话输入框发送消息。
func (a *desktopAutomation) submitMessage(t *testing.T, window int, prompt string) {
	t.Helper()
	// 1. 等待模型可用，再编辑并提交。
	a.waitModelControls(t, window)
	a.setText(t, window, "composer-text", prompt)
	a.press(t, window, "发送")
}

// waitModelRequest 等待模型收到消息，失败时打印可操作的控件。
func (a *desktopAutomation) waitModelRequest(t *testing.T, window int, model *e2eModel) e2eModelRequest {
	t.Helper()
	// 1. 模型迟迟未收到请求时记录当前界面。
	select {
	case request := <-model.requests:
		return request
	case <-time.After(desktopWaitTimeout):
		t.Fatalf("model request timed out; native controls:\n%s", formatDesktopNodes(a.getNodes(t, window)))
		return e2eModelRequest{}
	}
}

// formatDesktopNodes 列出当前树中的角色、键、标签和值。
func formatDesktopNodes(nodes []desktopAutomationNode) string {
	var text strings.Builder
	// 1. 每个控件占一行，记录实际可供测试使用的选择器和状态。
	for _, n := range nodes {
		fmt.Fprintf(&text, "%s key=%v label=%q value=%q description=%q states=%v webView=%t\n", n.Role, n.Key, n.Label, n.Value, n.Description, n.States, n.WebView)
	}
	return text.String()
}
