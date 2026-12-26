// Command webuifixture 为 WebUI 的 Playwright 端到端测试准备真实环境：用 --openvaala 指定的已编译二进制
// （嵌入 www/out/web 里刚构建的页面），在临时 HOME 启动 serve 和可控的假模型，把连接信息写进 --out 指定的状态文件，阻塞到收到 SIGTERM、SIGINT 或 stdin 管道关闭，
// 退出前停掉 serve 并删除临时目录。只给 Playwright 用，不进 go test。
package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/internal/vnctest"
	"github.com/VaalaCat/openvaala/pkg/defs"
)

const (
	desktopWidth  = 640
	desktopHeight = 400

	// serveStartTimeout 是等 serve 健康检查通过的最长时间。
	serveStartTimeout = 30 * time.Second
	// healthzTimeout 是单次健康检查请求的超时。
	healthzTimeout = time.Second
	// serveStopTimeout 是 SIGTERM 之后等 serve 退出的最长时间，超时后 SIGKILL。
	serveStopTimeout = 10 * time.Second
)

// fixtureState 是写进状态文件的连接信息，由 www/e2e/fixture.ts 读取。
type fixtureState struct {
	// URL 是 serve 的回环地址。
	URL string `json:"url"`
	// Token 是 serve 的访问令牌。
	Token string `json:"token"`
	// Control 是控制接口和假模型所在的地址；假模型的 base_url 是 Control + "/v1"。
	Control string `json:"control"`
	// WorkspaceDirectory 和 SandboxDirectory 是两个本地 Executor 的默认根目录。
	WorkspaceDirectory string `json:"workspaceDirectory"`
	SandboxDirectory   string `json:"sandboxDirectory"`
}

// webUIFixture 拥有临时目录和正在运行的 serve 进程。
type webUIFixture struct {
	// binary 是调用方编译好的 openvaala，多份 fixture 共用。
	binary string
	home   string
	// token 是本次运行随机生成的 serve 访问令牌。
	token  string
	config string
	// serveLog 是 serve 的 stdout、stderr，重启后接着写。
	serveLog *os.File
	// servePort 是 serve 监听的端口，重启后不变。
	servePort int
	// desktop 是 local Executor 连接的假 VNC server。
	desktop *vnctest.Server

	// serveLock 串行化 serve 的启动、重启和停止。
	serveLock sync.Mutex
	// serveCommand 是正在运行的 serve，停止后为 nil；serveExited 在它退出时关闭。
	serveCommand *exec.Cmd
	serveExited  chan struct{}
}

// main 读取 --openvaala、--out 并运行 fixture，出错时以非零状态退出。
func main() {
	binary := flag.String("openvaala", "", "path of the compiled openvaala binary")
	out := flag.String("out", "", "path of the JSON state file to write once serve is ready")
	flag.Parse()
	if *binary == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "webuifixture: --openvaala and --out are required")
		os.Exit(2)
	}
	if err := run(*binary, *out); err != nil {
		fmt.Fprintln(os.Stderr, "webuifixture:", err)
		os.Exit(1)
	}
}

// run 准备环境、写状态文件并阻塞到被要求退出：起假模型和控制接口，写配置，用 binary 起 serve；
// 退出时依次停 serve、关控制接口、删临时目录。
func run(binary string, out string) error {
	// 1. SIGTERM、SIGINT 时退出；stdin 是管道或 socket 时它关闭（Playwright 进程没了）也退出。
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if info, err := os.Stdin.Stat(); err == nil && info.Mode()&(os.ModeNamedPipe|os.ModeSocket) != 0 {
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			stop()
		}()
	}
	// 2. 建临时目录。
	root, err := os.MkdirTemp("", "openvaala-webui-e2e-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(root) }()
	fixture := &webUIFixture{
		binary:  binary,
		home:    filepath.Join(root, "home"),
		token:   rand.Text(),
		desktop: vnctest.NewServer(nil, vnctest.ServerOpt{Width: desktopWidth, Height: desktopHeight, EnableResize: true}),
	}
	fixture.config = filepath.Join(fixture.home, ".config", "openvaala", "config.yaml")
	// 3. 在回环地址起假模型和控制接口。
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	control := "http://" + listener.Addr().String()
	model := newFakeModel()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", model.handleChatCompletions)
	mux.HandleFunc("GET /v1/models", model.handleListModels)
	mux.HandleFunc("POST /replies", model.handleAppendReplies)
	mux.HandleFunc("POST /replies/finish", model.handleFinishHeldReply)
	mux.HandleFunc("POST /replies/reset", model.handleResetReplies)
	mux.HandleFunc("POST /models", model.handleSetModels)
	mux.HandleFunc("POST /restart", fixture.handleRestart)
	mux.HandleFunc("POST /input", fixture.handleInput)
	mux.HandleFunc("GET /vnc/events", fixture.handleDesktopEvents)
	server := &http.Server{Handler: mux}
	go func() { _ = server.Serve(listener) }()
	defer func() { _ = server.Close() }()
	// 4. 选端口，写配置，起 serve；serve 停在 run 返回之前。
	if fixture.servePort, err = getFreePort(); err != nil {
		return err
	}
	if err := fixture.writeConfig(root, control+"/v1"); err != nil {
		return err
	}
	if fixture.serveLog, err = os.Create(filepath.Join(root, "serve.log")); err != nil {
		return err
	}
	defer func() { _ = fixture.serveLog.Close() }()
	defer fixture.stopServe()
	if err := fixture.startServe(); err != nil {
		return err
	}
	// 5. 写状态文件，等待退出。
	state := fixtureState{
		URL:                "http://127.0.0.1:" + strconv.Itoa(fixture.servePort),
		Token:              fixture.token,
		Control:            control,
		WorkspaceDirectory: filepath.Join(root, "workspace"),
		SandboxDirectory:   filepath.Join(root, "sandbox"),
	}
	payload, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := os.WriteFile(out+".tmp", payload, 0600); err != nil {
		return err
	}
	if err := os.Rename(out+".tmp", out); err != nil {
		return err
	}
	<-ctx.Done()
	return nil
}

// handleDesktopEvents 取走假 VNC server 已收到的消息。
func (f *webUIFixture) handleDesktopEvents(w http.ResponseWriter, _ *http.Request) {
	// 1. 读空事件通道。
	events := []vnctest.Event{}
	for {
		select {
		case event := <-f.desktop.Events():
			events = append(events, event)
		default:
			writeJSON(w, map[string]any{"events": events})
			return
		}
	}
}

// writeConfig 在临时 HOME 写 config.yaml（默认模型固定为 local/default，新增的模型服务不会顶替它）、
// 指向假模型的 models/local.yaml 和空的 models.dev 缓存（不联网）。
func (f *webUIFixture) writeConfig(root, modelBaseURL string) error {
	// 1. 准备工作目录和各文件内容。
	workspace := filepath.Join(root, "workspace")
	sandbox := filepath.Join(root, "sandbox")
	for _, directory := range []string{filepath.Join(workspace, "projects", "project-one"), filepath.Join(workspace, "manual"), filepath.Join(sandbox, "saved"), filepath.Join(sandbox, "next")} {
		if err := os.MkdirAll(directory, 0700); err != nil {
			return err
		}
	}
	configDirectory := filepath.Dir(f.config)
	files := map[string]string{
		f.config: fmt.Sprintf("models:\n  default_model: local/default\nserver:\n  listen: %q\n  token: %q\n  workspace_directory: %q\n  desktop:\n    vnc_address: %q\n",
			"127.0.0.1:"+strconv.Itoa(f.servePort), f.token, workspace, f.desktop.Address()),
		filepath.Join(configDirectory, "models", "local.yaml"): fmt.Sprintf(
			"id: local\nprotocol: openai_chat\nbase_url: %s\nmodels:\n  default:\n    context_window: 32000\n", modelBaseURL),
		filepath.Join(f.home, ".cache", "openvaala", "models-dev.json"): "{}",
		filepath.Join(workspace, "readme.txt"):                          "workspace fixture",
	}
	// 2. 建父目录并写入。
	for path, content := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			return err
		}
	}
	return nil
}

// startServe 启动 serve 并等到健康检查通过；serve 先退出或超时时返回带日志的错误。
func (f *webUIFixture) startServe() error {
	f.serveLock.Lock()
	defer f.serveLock.Unlock()
	// 1. 用临时 HOME 和清理过的环境启动 serve，后台等待退出。
	command := exec.Command(f.binary, "--config-file", f.config, "serve")
	command.Env = getServeEnvironment(f.home)
	command.Dir = f.home
	command.Stdout = f.serveLog
	command.Stderr = f.serveLog
	if err := command.Start(); err != nil {
		return err
	}
	exited := make(chan struct{})
	go func() {
		_ = command.Wait()
		close(exited)
	}()
	f.serveCommand, f.serveExited = command, exited
	// 2. 轮询健康检查。
	healthz := "http://127.0.0.1:" + strconv.Itoa(f.servePort) + "/api/v1/healthz"
	client := &http.Client{Timeout: healthzTimeout}
	deadline := time.After(serveStartTimeout)
	for {
		if response, err := client.Get(healthz); err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-exited:
			return fmt.Errorf("serve exited before serving\n%s", f.readServeLog())
		case <-deadline:
			return fmt.Errorf("serve did not become healthy in %s\n%s", serveStartTimeout, f.readServeLog())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// stopServe 给 serve 发 SIGTERM 并等它退出，超时后 SIGKILL；没有运行时什么都不做。
func (f *webUIFixture) stopServe() {
	f.serveLock.Lock()
	defer f.serveLock.Unlock()
	// 1. 发 SIGTERM，等退出或超时。
	if f.serveCommand == nil {
		return
	}
	_ = f.serveCommand.Process.Signal(syscall.SIGTERM)
	select {
	case <-f.serveExited:
	case <-time.After(serveStopTimeout):
		_ = f.serveCommand.Process.Kill()
		<-f.serveExited
	}
	f.serveCommand, f.serveExited = nil, nil
}

// handleRestart 停掉 serve 再在同一端口启动，健康检查通过后返回。
func (f *webUIFixture) handleRestart(w http.ResponseWriter, _ *http.Request) {
	// 1. 依次停止、启动。
	f.stopServe()
	if err := f.startServe(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{})
}

// inputRequest 指定要读取消息的对话。
type inputRequest struct {
	ConversationID defs.ConversationID `json:"conversationID"`
}

// handleInput 经真实客户端提交、取回输入或读取消息内容。
func (f *webUIFixture) handleInput(w http.ResponseWriter, r *http.Request) {
	// 1. 解析请求并启动本次独占的客户端。
	var request inputRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	client, err := runtimeclient.NewClient(runtimeclient.NewClientOpt("ws://127.0.0.1:"+strconv.Itoa(f.servePort)+"/api/v1/openvaala", f.token))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	runDone, eventsDone := make(chan struct{}), make(chan struct{})
	go func() { defer close(runDone); _ = client.Run(ctx) }()
	go func() {
		defer close(eventsDone)
		for range client.Events() {
		}
	}()
	defer func() { cancel(); <-runDone; <-eventsDone }()
	// 2. 查询根会话已保存的消息。
	conversation, err := client.GetConversation(ctx, request.ConversationID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	items, err := client.ListItems(ctx, &runtimeclient.ListItemsRequest{ConversationID: request.ConversationID, SessionID: conversation.RootSessionID, Limit: 1000})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	messages := []*defs.Message{}
	for _, logged := range items.Items {
		if logged.Item.Message != nil {
			messages = append(messages, logged.Item.Message)
		}
	}
	writeJSON(w, map[string]any{"messages": messages})
}

// readServeLog 返回 serve 日志的内容，用于启动失败的错误信息。
func (f *webUIFixture) readServeLog() string {
	// 1. 读整个日志文件。
	content, _ := os.ReadFile(f.serveLog.Name())
	return string(content)
}

// getServeEnvironment 返回 serve 的环境：HOME 换成临时目录，SHELL 固定为 /bin/sh（终端里的 shell 不受开发机配置影响，
// 临时 HOME 里没有 rc 文件，zsh 会弹出新用户向导），去掉 OPENVAALA_*、XDG_*、CODEX_HOME 和 PASEO_HOME。
func getServeEnvironment(home string) []string {
	// 1. 复制当前环境并过滤。
	environment := []string{"HOME=" + home, "SHELL=/bin/sh"}
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if name == "HOME" || name == "SHELL" || name == "CODEX_HOME" || name == "PASEO_HOME" || strings.HasPrefix(name, "OPENVAALA_") || strings.HasPrefix(name, "XDG_") {
			continue
		}
		environment = append(environment, entry)
	}
	return environment
}

// getFreePort 返回系统分配的一个空闲 TCP 端口。
func getFreePort() (int, error) {
	// 1. 监听 0 端口，记下端口后关闭。
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer func() { _ = listener.Close() }()
	return listener.Addr().(*net.TCPAddr).Port, nil
}
