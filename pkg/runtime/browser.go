package runtime

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/workspace"
	"github.com/coder/websocket"
	"github.com/sourcegraph/conc/pool"
)

// BrowserAttachment 是到一个浏览器会话的独立串流接入。
type BrowserAttachment interface {
	// Run 读写上游消息并处理画面确认，返回前关闭事件通道。
	Run(ctx context.Context) (err error)
	// Send 提交来自本次接入的输入和画面确认。
	Send(ctx context.Context, payload json.RawMessage) (err error)
	// PickElement 在本次接入的浏览器会话里查坐标处的元素。
	PickElement(ctx context.Context, params *PickBrowserElementParams) (element *BrowserElementInfo, err error)
	// GetEvents 返回本次接入的事件流。
	GetEvents() (events <-chan BrowserAttachmentEvent)
	// Close 取消接入并等待释放借用，未开始运行时也可关闭。
	Close() (err error)
}

type browserAttachmentImpl struct {
	// workspace 是本次接入借用的执行器工作区。
	workspace workspace.Workspace
	// sessionName 是本次接入的浏览器会话名。
	sessionName string
	// picks 交给串流循环启动本次接入的元素拾取。
	picks chan browserPickRequest
	// upstream 是工作区回环上的串流连接。
	upstream *websocket.Conn
	// release 归还对话工作区。
	release func()
	// ctx 随连接和对话结束。
	ctx context.Context
	// cancel 记录首次结束原因并取消网络操作。
	cancel context.CancelCauseFunc
	// claimed 是否已由 Run 或启动前的 Close 接管收尾？
	claimed atomic.Bool
	// done 在归还工作区后关闭。
	done chan struct{}
	// config 是首次发给上游的串流配置。
	config json.RawMessage
	// inputs 保存等待发送的输入。
	inputs chan browserMessage
	// events 交付筛选后的上游消息。
	events chan BrowserAttachmentEvent
}

const maxBrowserFramesInFlight = 3

var browserTabIDPattern = regexp.MustCompile(`^t[1-9][0-9]*$`)
var browserSessionPattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_-]{0,63}$`)

// borrowBrowserWorkspace 在已打开对话中选择本机或 SSH 执行器并登记借用。
func (r *runtimeImpl) borrowBrowserWorkspace(ctx context.Context, id defs.ConversationID, executorID string, isStream bool) (workspace.Workspace, context.Context, func(), string, error) {
	// 1. 查找已打开的对话和默认执行器。
	if id.GetBrowserSessionName() == "" {
		return nil, nil, nil, "", ErrInvalidBrowserConversationID
	}
	running, err := r.getRunningConversation(ctx, id)
	if err != nil {
		return nil, nil, nil, "", err
	}
	details, defaultID := running.conversation.GetExecutorDetails()
	executorID = cmp.Or(executorID, defaultID)
	// 2. 只借用目标执行器上已经装配的工作区。
	for _, detail := range details {
		if detail.ID == executorID && slices.Contains(detail.Capabilities, defs.ExecutorCapabilityBrowser) {
			ws, commandCtx, release, err := running.conversation.BorrowExecutorWorkspace(ctx, executorID, isStream)
			if err != nil {
				return nil, nil, nil, "", ErrBrowserExecutorUnavailable
			}
			return ws, commandCtx, release, executorID, nil
		}
	}
	return nil, nil, nil, "", ErrInvalidBrowserExecutor
}

// ListBrowserSessions 查询活跃名称并并发读取串流状态。
func (r *runtimeImpl) ListBrowserSessions(ctx context.Context, p *ListBrowserSessionsParams) (*ListBrowserSessionsResult, error) {
	// 1. 借用指定工作区并查询会话列表。
	ws, ctx, release, id, err := r.borrowBrowserWorkspace(ctx, p.ConversationID, p.ExecutorID, false)
	if err != nil {
		return nil, err
	}
	defer release()
	names, err := getBrowserSessions(ctx, ws)
	if err != nil {
		return nil, err
	}
	// 2. 过滤无效名称，并发读取最多四个会话的状态。
	names = slices.DeleteFunc(names, func(name string) bool { return !browserSessionPattern.MatchString(name) })
	statuses := make([]BrowserSessionInfo, len(names))
	tasks := pool.New().WithMaxGoroutines(4).WithErrors()
	for i, name := range names {
		tasks.Go(func() error {
			info, _, err := getBrowserStatus(ctx, ws, name)
			if errors.Is(err, ErrBrowserSessionNotFound) {
				return nil
			}
			statuses[i] = info
			return err
		})
	}
	if err := tasks.Wait(); err != nil {
		return nil, err
	}
	// 3. 按列表顺序返回仍存在的会话。
	result := &ListBrowserSessionsResult{ExecutorID: id, DefaultSessionName: p.ConversationID.GetBrowserSessionName(), Sessions: []BrowserSessionInfo{}}
	for _, info := range statuses {
		if info.SessionName != "" {
			result.Sessions = append(result.Sessions, info)
		}
	}
	return result, nil
}

// ControlBrowser 校验操作后在所选工作区执行一次命令。
func (r *runtimeImpl) ControlBrowser(ctx context.Context, p *ControlBrowserParams) error {
	// 1. 检查参数，生成固定操作命令。
	command, err := getBrowserControlArgs(p)
	if err != nil {
		return err
	}
	// 2. 借用工作区执行操作并归还。
	ws, ctx, release, _, err := r.borrowBrowserWorkspace(ctx, p.ConversationID, p.ExecutorID, false)
	if err != nil {
		return err
	}
	defer release()
	_, err = runBrowserCommand(ctx, ws, command, nil, 30*time.Second)
	return err
}

// getBrowserControlArgs 按动作校验参数并生成 CLI 参数。
func getBrowserControlArgs(p *ControlBrowserParams) ([]string, error) {
	// 1. 校验会话名称、宽高和页面地址的适用范围。
	if !browserSessionPattern.MatchString(p.SessionName) {
		return nil, ErrInvalidBrowserSession
	}
	if p.Width != 0 || p.Height != 0 || p.Action == BrowserActionViewport {
		if p.Action != BrowserActionViewport || p.Width < 1 || p.Width > 8192 || p.Height < 1 || p.Height > 8192 {
			return nil, ErrInvalidBrowserViewport
		}
	}
	// 2. 只允许切换和关闭标签页时传入稳定标识。
	if p.Action == BrowserActionTabSelect || p.Action == BrowserActionTabClose {
		if !browserTabIDPattern.MatchString(p.TabID) {
			return nil, ErrInvalidBrowserTabID
		}
	} else if p.TabID != "" {
		return nil, ErrInvalidBrowserTabID
	}
	// 3. 打开页面必须提供地址，新建标签页时可留空。
	if p.Action == BrowserActionOpen || p.URL != "" {
		parsed, err := url.Parse(p.URL)
		if (p.Action != BrowserActionOpen && p.Action != BrowserActionTabNew) || err != nil || parsed.Hostname() == "" || (!strings.HasPrefix(p.URL, "https://") && !strings.HasPrefix(p.URL, "http://")) || strings.IndexFunc(p.URL, unicode.IsControl) >= 0 {
			return nil, ErrInvalidBrowserURL
		}
	}
	// 4. 映射允许的操作，将动态参数逐项传给 CLI。
	args := []string{"--session", p.SessionName}
	switch p.Action {
	case BrowserActionTabNew:
		args = append(args, "tab", "new")
		if p.URL != "" {
			args = append(args, p.URL)
		}
	case BrowserActionTabSelect:
		args = append(args, "tab", p.TabID)
	case BrowserActionTabClose:
		args = append(args, "tab", "close", p.TabID)
	case BrowserActionOpen:
		args = append(args, "open", p.URL)
	case BrowserActionViewport:
		args = append(args, "set", "viewport", strconv.Itoa(p.Width), strconv.Itoa(p.Height))
	case BrowserActionBack, BrowserActionForward, BrowserActionReload, BrowserActionClose:
		args = append(args, string(p.Action))
	default:
		return nil, ErrInvalidBrowserAction
	}
	return args, nil
}

// runBrowserCommand 在工作区根目录启动命令，等待退出并转换错误。
func runBrowserCommand(ctx context.Context, ws workspace.Workspace, args, environment []string, timeout time.Duration) ([]byte, error) {
	// 1. 限时启动进程，只收集标准输出。
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var out bytes.Buffer
	process, err := ws.StartProcess(ctx, &workspace.ProcessRequest{Directory: ws.GetRootDirectory(), Program: "agent-browser", Args: args, Env: environment, Stdout: &out, Stderr: io.Discard})
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, ErrBrowserOperationTimedOut
		}
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
			return nil, ErrBrowserUnavailable
		}
		if errors.Is(err, fs.ErrPermission) {
			return nil, ErrBrowserNotExecutable
		}
		return nil, ErrBrowserExecutorUnavailable
	}
	// 2. 取消时终止进程，等待进程和终止操作全部结束。
	code, err := waitRequestProcess(ctx, process)
	// 3. 将命令和连接错误映射到浏览器错误。
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, ErrBrowserOperationTimedOut
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case err != nil:
		return nil, ErrBrowserExecutorUnavailable
	case code == 127:
		return nil, ErrBrowserUnavailable
	case code == 126:
		return nil, ErrBrowserNotExecutable
	case code != 0:
		var failure struct {
			// Error 是 CLI 返回的失败原因。
			Error string `json:"error"`
		}
		if json.Unmarshal(out.Bytes(), &failure) == nil && strings.EqualFold(failure.Error, "session not found") {
			return nil, ErrBrowserSessionNotFound
		}
		return nil, ErrBrowserCommandFailed
	}
	return out.Bytes(), nil
}

// getBrowserSessions 解析目标机器的活跃会话名列表。
func getBrowserSessions(ctx context.Context, ws workspace.Workspace) ([]string, error) {
	// 1. 查询列表并检查响应结构。
	out, err := runBrowserCommand(ctx, ws, []string{"session", "list", "--json"}, nil, 10*time.Second)
	if err != nil {
		return nil, err
	}
	var result struct {
		// Data 是 CLI 列表结果。
		Data struct {
			// Sessions 是活跃会话名。
			Sessions []string `json:"sessions"`
		} `json:"data"`
	}
	if json.Unmarshal(out, &result) != nil || result.Data.Sessions == nil {
		return nil, ErrUnsupportedBrowserResponse
	}
	return result.Data.Sessions, nil
}

// getBrowserStatus 读取指定会话的串流状态，分开返回公开信息与拨号端口。
func getBrowserStatus(ctx context.Context, ws workspace.Workspace, name string) (BrowserSessionInfo, int, error) {
	// 1. 运行状态查询并检查启用标记。
	out, err := runBrowserCommand(ctx, ws, []string{"--session", name, "stream", "status", "--json"}, nil, 10*time.Second)
	if err != nil {
		return BrowserSessionInfo{}, 0, err
	}
	var result struct {
		// Data 是 CLI 串流状态。
		Data struct {
			// Enabled 是串流启用标记。
			Enabled *bool `json:"enabled"`
			// Port 是本机回环端口。
			Port int `json:"port"`
			// Connected 是客户端连接状态。
			Connected bool `json:"connected"`
			// Screencasting 是画面传输状态。
			Screencasting bool `json:"screencasting"`
		} `json:"data"`
	}
	if json.Unmarshal(out, &result) != nil || result.Data.Enabled == nil {
		return BrowserSessionInfo{}, 0, ErrUnsupportedBrowserResponse
	}
	// 2. 拼装公开状态。
	data := result.Data
	return BrowserSessionInfo{SessionName: name, Enabled: *data.Enabled, Connected: data.Connected, Screencasting: data.Screencasting}, data.Port, nil
}

// AttachBrowser 校验接入参数，按需导航后连接执行器的回环串流。
func (r *runtimeImpl) AttachBrowser(ctx context.Context, p *AttachBrowserParams) (attachment BrowserAttachment, err error) {
	// 1. 在执行命令前检查名称、配置和初次导航参数。
	if !browserSessionPattern.MatchString(p.SessionName) {
		return nil, ErrInvalidBrowserSession
	}
	config, err := getBrowserConfig(p.Config)
	if err != nil {
		return nil, err
	}
	quality := cmp.Or(p.Quality, 85)
	if quality < 50 || quality > 95 {
		return nil, ErrInvalidBrowserConfig
	}
	var command []string
	if p.OpenURL != "" {
		command, err = getBrowserControlArgs(&ControlBrowserParams{SessionName: p.SessionName, Action: BrowserActionOpen, URL: p.OpenURL})
		if err != nil {
			return nil, err
		}
	}
	// 2. 打开页面或确认会话仍存在，接入失败时归还工作区。
	ws, ctx, release, _, err := r.borrowBrowserWorkspace(ctx, p.ConversationID, p.ExecutorID, true)
	if err != nil {
		return nil, err
	}
	ctx, stopOnline := workspace.WithEnvdOnline(ctx, ws)
	releaseWorkspace := release
	release = func() { stopOnline(); releaseWorkspace() }
	defer func() {
		if err != nil {
			release()
		}
	}()
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	if len(command) != 0 {
		if _, err = runBrowserCommand(ctx, ws, command, []string{"AGENT_BROWSER_STREAM_QUALITY=" + strconv.Itoa(quality)}, 30*time.Second); err != nil {
			return nil, err
		}
	} else {
		names, err := getBrowserSessions(ctx, ws)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(names, p.SessionName) {
			return nil, ErrBrowserSessionNotFound
		}
	}
	// 3. 重新查询端口，只向工作区回环根路径发起握手。
	info, port, err := getBrowserStatus(ctx, ws, p.SessionName)
	if err != nil {
		return nil, err
	}
	if !info.Enabled || port < 1 || port > 65535 {
		return nil, ErrBrowserStreamUnavailable
	}
	address := "127.0.0.1:" + strconv.Itoa(port)
	handshake, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return workspace.DialInteractive(handshake, ws, "tcp", address, defs.ExecutorCapabilityBrowser)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	upstream, _, err := websocket.Dial(handshake, "ws://"+address+"/", &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		if errors.Is(handshake.Err(), context.DeadlineExceeded) {
			return nil, ErrBrowserOperationTimedOut
		}
		return nil, ErrBrowserStreamUnavailable
	}
	// 4. 交给接入持有连接和借用，跟随对话取消。
	upstream.SetReadLimit(8 << 20)
	streamCtx, stop := context.WithCancelCause(ctx)
	a := &browserAttachmentImpl{
		workspace: ws, sessionName: p.SessionName, picks: make(chan browserPickRequest),
		upstream: upstream, release: release, ctx: streamCtx, cancel: stop, done: make(chan struct{}),
		config: config, inputs: make(chan browserMessage, 64), events: make(chan BrowserAttachmentEvent),
	}
	context.AfterFunc(streamCtx, func() {
		if a.claimed.CompareAndSwap(false, true) {
			a.finish()
		}
	})
	return a, nil
}

// getBrowserConfig 检查串流配置并补齐帧率和确认方式。
func getBrowserConfig(payload json.RawMessage) (json.RawMessage, error) {
	// 1. 只接受上游支持的配置字段。
	config := struct {
		// Type 是串流配置消息类型。
		Type string `json:"type"`
		// MaxFPS 是每秒允许的帧数。
		MaxFPS int `json:"maxFps"`
		// Pacing 是帧发送方式。
		Pacing string `json:"pacing"`
	}{"config", 30, "push"}
	if len(payload) > 0 && jsonv2.Unmarshal(payload, &config, jsonv2.RejectUnknownMembers(true)) != nil {
		return nil, ErrInvalidBrowserConfig
	}
	// 2. 按允许范围检查取值并输出完整配置。
	if config.Type != "config" || config.MaxFPS < 1 || config.MaxFPS > 60 || config.Pacing != "push" {
		return nil, ErrInvalidBrowserConfig
	}
	return json.Marshal(config)
}

type browserMessage struct {
	// kind 是消息顶层的类型。
	kind string
	// seq 是画面和确认共用的序号。
	seq uint64
	// payload 是原始消息正文。
	payload json.RawMessage
}

// getBrowserMessage 读取单个对象的类型和画面序号，跳过其余字段。
func getBrowserMessage(payload json.RawMessage) browserMessage {
	// 1. 逐个读取顶层字段，拒绝重复键和混淆的类型名。
	decoder := jsontext.NewDecoder(bytes.NewReader(payload))
	if token, err := decoder.ReadToken(); err != nil || token.Kind() != '{' {
		return browserMessage{}
	}
	message := browserMessage{payload: payload}
	var hasSeq bool
	for decoder.PeekKind() == '"' {
		key, err := decoder.ReadToken()
		if err != nil {
			return browserMessage{}
		}
		name := key.String()
		switch name {
		case "type":
			value, err := decoder.ReadToken()
			if err != nil || value.Kind() != '"' {
				return browserMessage{}
			}
			message.kind = value.String()
		case "seq":
			value, err := decoder.ReadValue()
			if err != nil {
				return browserMessage{}
			}
			message.seq, err = strconv.ParseUint(string(value), 10, 64)
			hasSeq = err == nil
		default:
			if strings.EqualFold(name, "type") || decoder.SkipValue() != nil {
				return browserMessage{}
			}
		}
	}
	// 2. 检查对象结束和确认所需的序号。
	if token, err := decoder.ReadToken(); err != nil || token.Kind() != '}' {
		return browserMessage{}
	}
	if _, err := decoder.ReadToken(); err != io.EOF {
		return browserMessage{}
	}
	if (message.kind == "frame" || message.kind == "ack") && !hasSeq {
		return browserMessage{}
	}
	return message
}

// Send 筛选上行消息并提交输入，队列过载时结束接入。
func (a *browserAttachmentImpl) Send(ctx context.Context, payload json.RawMessage) error {
	// 1. 过滤消息类型并检查配置。
	message := getBrowserMessage(payload)
	switch message.kind {
	case "config":
		config, err := getBrowserConfig(payload)
		if err != nil {
			return err
		}
		message.payload = config
	case "ack", "input_mouse", "input_keyboard", "input_insert_text", "input_read_clipboard", "input_touch":
	default:
		return nil
	}
	// 2. 提交到有限队列，写满时取消本次接入。
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if a.ctx.Err() != nil {
		return context.Cause(a.ctx)
	}
	select {
	case a.inputs <- message:
		return nil
	default:
		a.cancel(ErrBrowserInputOverloaded)
		return ErrBrowserInputOverloaded
	}
}

//go:embed browser_pick.js
var browserPickScript string

// browserPickRequest 由 PickElement 提交，接入退出前等待已接收的拾取完成。
type browserPickRequest struct {
	ctx   context.Context
	point PickBrowserElementParams
	reply chan browserPickResult
}

type browserPickResult struct {
	element *BrowserElementInfo
	err     error
}

// PickElement 检查页面坐标，提交拾取并等待本次命令的结果。
func (a *browserAttachmentImpl) PickElement(ctx context.Context, params *PickBrowserElementParams) (*BrowserElementInfo, error) {
	// 1. 坐标以浏览器支持的最大视口为限。
	if params.X < 0 || params.Y < 0 || params.X > 8192 || params.Y > 8192 {
		return nil, ErrInvalidBrowserCoordinates
	}
	// 2. 接入循环接单后，命令随请求或接入取消。
	request := browserPickRequest{ctx: ctx, point: *params, reply: make(chan browserPickResult, 1)}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-a.ctx.Done():
		return nil, ErrBrowserSessionEnded
	case a.picks <- request:
	}
	result := <-request.reply
	return result.element, result.err
}

// pickElement 在已接入的会话执行固定脚本，读取坐标处的元素。
func (a *browserAttachmentImpl) pickElement(ctx context.Context, point PickBrowserElementParams) (*BrowserElementInfo, error) {
	// 1. 仅把两个整数坐标代入脚本，命令使用接入时的工作区和会话名。
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(a.ctx, cancel)
	defer stop()
	script := fmt.Sprintf("(%s)(%d,%d)", browserPickScript, point.X, point.Y)
	args := []string{"--session", a.sessionName, "eval", "-b", base64.StdEncoding.EncodeToString([]byte(script)), "--json"}
	out, err := runBrowserCommand(ctx, a.workspace, args, nil, 10*time.Second)
	if err != nil {
		return nil, err
	}
	// 2. 只向客户端返回元素信息或可展示的短错误。
	var response struct {
		Data struct {
			Result struct {
				BrowserElementInfo
				Error string `json:"error"`
			} `json:"result"`
		} `json:"data"`
	}
	if json.Unmarshal(out, &response) != nil {
		return nil, ErrUnsupportedBrowserResponse
	}
	result := response.Data.Result
	switch result.Error {
	case "subframe":
		return nil, ErrBrowserInSubframe
	case "not_found":
		return nil, ErrBrowserElementNotFound
	}
	if result.Selector == "" || result.URL == "" || result.ViewportWidth <= 0 || result.ViewportHeight <= 0 {
		return nil, ErrUnsupportedBrowserResponse
	}
	return &result.BrowserElementInfo, nil
}

// GetEvents 返回本次接入的下行事件流。
func (a *browserAttachmentImpl) GetEvents() (events <-chan BrowserAttachmentEvent) {
	// 1. 返回单个消费者读取的事件通道。
	return a.events
}

// Run 发送初始配置，串行处理输入、上游事件与画面确认。
func (a *browserAttachmentImpl) Run(ctx context.Context) error {
	// 1. 接管收尾并跟随运行上下文取消。
	if !a.claimed.CompareAndSwap(false, true) {
		return ErrBrowserSessionEnded
	}
	defer a.finish()
	stop := context.AfterFunc(ctx, func() { a.cancel(ErrBrowserSessionEnded) })
	defer stop()
	if err := a.upstream.Write(a.ctx, websocket.MessageText, a.config); err != nil {
		return ErrBrowserStreamDisconnected
	}
	// 2. 独立读取上游，退出时取消读取并等待任务结束。
	var tasks sync.WaitGroup
	upstream := make(chan browserMessage)
	go a.readUpstream(upstream)
	defer func() {
		a.cancel(ErrBrowserSessionEnded)
		for range upstream {
		}
		tasks.Wait()
	}()
	// 3. 用确认释放窗口位置，满窗时只保留最新的候选帧。
	var inFlightSeqs []uint64
	var pending browserMessage
	for {
		var event browserMessage
		select {
		case <-a.ctx.Done():
			return context.Cause(a.ctx)
		case request := <-a.picks:
			tasks.Go(func() {
				element, err := a.pickElement(request.ctx, request.point)
				request.reply <- browserPickResult{element: element, err: err}
			})
			continue
		case input := <-a.inputs:
			if input.kind != "ack" {
				if err := a.upstream.Write(a.ctx, websocket.MessageText, input.payload); err != nil {
					a.cancel(ErrBrowserStreamDisconnected)
					return context.Cause(a.ctx)
				}
				continue
			}
			index := slices.Index(inFlightSeqs, input.seq)
			if index < 0 {
				continue
			}
			inFlightSeqs = slices.Delete(inFlightSeqs, index, index+1)
			if pending.payload == nil {
				continue
			}
			event, pending = pending, browserMessage{}
		case message, ok := <-upstream:
			if !ok {
				return context.Cause(a.ctx)
			}
			switch message.kind {
			case "frame":
				if len(inFlightSeqs) == maxBrowserFramesInFlight {
					pending = message
					continue
				}
			case "frame_clear":
				pending = browserMessage{}
			case "command", "result":
				var command browserCommandEvent
				if json.Unmarshal(message.payload, &command) != nil || command.Action == "" || command.ID == "" {
					continue
				}
				if message.kind == "command" {
					command.Success, command.DurationMS = nil, nil
				}
				message.payload, _ = json.Marshal(command)
			case "status", "tabs", "url", "error", "clipboard", "console", "page_error":
			default:
				continue
			}
			event = message
		}
		// 4. 仅解码选中交付的图片，记录已交付画面的序号。
		var attachmentEvent BrowserAttachmentEvent
		if event.kind == "frame" {
			var image struct {
				Metadata json.RawMessage `json:"metadata"`
				Data     []byte          `json:"data"`
			}
			if err := json.Unmarshal(event.payload, &image); err != nil || len(image.Data) == 0 {
				continue
			}
			attachmentEvent = BrowserFrameEvent{Seq: event.seq, Metadata: image.Metadata, JPEG: image.Data}
		} else {
			attachmentEvent = BrowserJSONEvent{Type: event.kind, Payload: event.payload}
		}
		select {
		case a.events <- attachmentEvent:
			if event.kind == "frame" {
				inFlightSeqs = append(inFlightSeqs, event.seq)
			}
		case <-a.ctx.Done():
			return context.Cause(a.ctx)
		}
	}
}

// readUpstream 读取文本消息，连接结束或消息超限时取消接入。
func (a *browserAttachmentImpl) readUpstream(messages chan<- browserMessage) {
	// 1. 读取单条消息，转换断线和超限错误。
	defer close(messages)
	for {
		kind, payload, err := a.upstream.Read(a.ctx)
		if err != nil {
			switch {
			case errors.Is(err, websocket.ErrMessageTooBig):
				a.cancel(ErrBrowserFrameTooLarge)
			case websocket.CloseStatus(err) == websocket.StatusNormalClosure:
				a.cancel(ErrBrowserSessionEnded)
			default:
				a.cancel(ErrBrowserStreamDisconnected)
			}
			return
		}
		if kind != websocket.MessageText {
			continue
		}
		// 2. 将消息交给接入循环。
		select {
		case messages <- getBrowserMessage(payload):
		case <-a.ctx.Done():
			return
		}
	}
}

// Close 取消串流，尚未进入 Run 时直接收尾，否则等待 Run 返回。
func (a *browserAttachmentImpl) Close() error {
	// 1. 取消网络操作并等待工作区归还。
	a.cancel(ErrBrowserSessionEnded)
	<-a.done
	return nil
}

// finish 关闭上游和事件流并归还工作区。
func (a *browserAttachmentImpl) finish() {
	// 1. 断开上游并通知消费者和关闭调用方。
	a.cancel(ErrBrowserSessionEnded)
	_ = a.upstream.CloseNow()
	close(a.events)
	a.release()
	close(a.done)
}
