package envdlink

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/VaalaCat/openvaala/internal/desktopwire"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/utils/syncmap"
)

const ProtocolVersion = 1
const RemovedMessage = "this machine was removed from serve"

// ErrMachineRemoved 表示配置已不再接收这台机器。
var ErrMachineRemoved = errors.New(RemovedMessage)

// Hello 报告拨号方的机器信息、构建版本和上次收包位置。
type Hello struct {
	ProtocolVersion int
	LinkID          string
	Received        uint64
	Machine         defs.EnvdMachineInfo
	BuildVersion    string `json:",omitempty"`
	DesktopID       string
	PreviewLane     uint8 `json:",omitempty"`
}

// HelloReply 返回续接位置、本次连接的设置或拒绝原因。
type HelloReply struct {
	LinkID      string
	Received    uint64
	OfflineKeep time.Duration
	Error       *HelloError
}

// HelloError 是建立连接失败时发送的错误。
type HelloError struct {
	Code                 string
	ExecutorID           string `json:",omitempty"`
	ServeProtocolVersion int    `json:",omitempty"`
}

// EnvdConnectionConfig 是 Runtime 当前接受的单个机器配置。
type EnvdConnectionConfig struct {
	ExecutorID         string
	Token              string
	Shell              string
	OfflineKeep        time.Duration
	OfflineWait        time.Duration
	HasMachine         bool
	Capabilities       []defs.ExecutorCapability
	WorkspaceDirectory string
}

// EnvdConnections 保存 Runtime 的反向连接及其状态通知。
type EnvdConnections interface {
	// SetEnvdConnections 更新配置，关闭被删除的连接。
	SetEnvdConnections(configs []EnvdConnectionConfig)
	// GetConnectionByToken 查找已启用的令牌。
	GetConnectionByToken(token string) (EnvdConnection, bool)
	// GetConnection 查找已启用的执行器连接。
	GetConnection(executorID string) (EnvdConnection, bool)
	// GetOnlineChanges 返回新上线机器的合并通知，不承载机器状态。
	GetOnlineChanges() <-chan struct{}
	// Run 等待 Runtime 停止，检查超时并关闭全部连接。
	Run(ctx context.Context) error
}

// EnvdConnection 是一个执行器的连接，跨普通断线和配置重载复用。
type EnvdConnection interface {
	GetExecutorID() string
	// Run 处理已认证连接上的 Hello，然后收发 Link 消息。
	Run(ctx context.Context, conn Conn, token string, saveMachine func(context.Context, string, defs.EnvdMachineInfo) error) error
	// Call 在当次 Link 上构造请求；未发出的请求可随新 Link 重发。
	Call(ctx context.Context, request func(Link) *Request) (*Reply, error)
	// RunDesktop 打开不可续接的桌面，直到客户端或采集端退出。
	RunDesktop(ctx context.Context, version uint32, app io.ReadWriteCloser, preview desktopwire.DesktopPreview) error
	// GetStatus 返回机器的在线状态及下次变化的通知。
	GetStatus() (defs.EnvdStatus, <-chan struct{})
	// GetOfflineWait 返回调用最多等待重连的时间。
	GetOfflineWait() time.Duration
	// GetCapabilities 返回正在生效的执行器权限。
	GetCapabilities() (capabilities []defs.ExecutorCapability, workspaceDirectory string)
	// GetShell 返回当前配置指定的 shell。
	GetShell() string
}

type envdConnectionsImpl struct {
	mu            sync.Mutex
	connections   map[string]*envdConnectionImpl
	onlineChanges chan struct{}
	isClosed      bool
}

type envdConnectionImpl struct {
	mu              sync.Mutex
	buildVersion    string
	config          EnvdConnectionConfig
	link            *linkImpl
	linkID          string
	connected       bool
	hasConnected    bool
	changed         chan struct{}
	onlineChanges   chan<- struct{}
	closed          bool
	executorID      string
	token           string
	handshakeMu     sync.Mutex
	cancelTransport context.CancelFunc
	desktops        syncmap.SyncMap[string, *envdDesktop]
}

// NewEnvdConnections 建立空的执行器连接集合。
func NewEnvdConnections() EnvdConnections {
	// 1. 初始化按执行器 ID 登记的连接集合。
	return &envdConnectionsImpl{connections: make(map[string]*envdConnectionImpl), onlineChanges: make(chan struct{}, 1)}
}

func (c *envdConnectionsImpl) GetOnlineChanges() <-chan struct{} { return c.onlineChanges }

// SetEnvdConnections 保留同 ID、同令牌的连接，更新设置并关闭被移除的连接。
func (c *envdConnectionsImpl) SetEnvdConnections(configs []EnvdConnectionConfig) {
	// 1. 按 ID 组装新的配置，更新或替换现有连接。
	c.mu.Lock()
	if c.isClosed {
		c.mu.Unlock()
		return
	}
	remaining := make(map[string]*envdConnectionImpl, len(configs))
	for _, config := range configs {
		connection := c.connections[config.ExecutorID]
		if connection == nil || connection.token != config.Token {
			connection = &envdConnectionImpl{executorID: config.ExecutorID, token: config.Token, config: config, changed: make(chan struct{}), hasConnected: config.HasMachine, onlineChanges: c.onlineChanges}
			connection.link = connection.newLink()
		} else {
			connection.mu.Lock()
			if connection.config.OfflineKeep != config.OfflineKeep && connection.cancelTransport != nil {
				connection.cancelTransport()
			}
			connection.hasConnected = connection.hasConnected || config.HasMachine
			connection.config = config
			connection.mu.Unlock()
			delete(c.connections, config.ExecutorID)
		}
		remaining[config.ExecutorID] = connection
	}
	removed := c.connections
	c.connections = remaining
	c.mu.Unlock()
	// 2. 已不在集合中的机器立即停止。
	for _, connection := range removed {
		connection.close(ErrMachineRemoved)
	}
}

func (c *envdConnectionsImpl) GetConnection(executorID string) (EnvdConnection, bool) {
	// 1. 读取已启用的执行器。
	c.mu.Lock()
	defer c.mu.Unlock()
	connection, ok := c.connections[executorID]
	return connection, ok
}

func (c *envdConnectionsImpl) GetConnectionByToken(token string) (EnvdConnection, bool) {
	// 1. 在已启用配置中按令牌查找机器。
	if token == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, connection := range c.connections {
		if subtle.ConstantTimeCompare([]byte(connection.token), []byte(token)) == 1 {
			return connection, true
		}
	}
	return nil, false
}

// Run 检查各机器的离线保留期。
func (c *envdConnectionsImpl) Run(ctx context.Context) error {
	// 1. 定期检查保留期。
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			// 2. 不再接受配置；关闭连接。
			c.mu.Lock()
			c.isClosed = true
			connections := c.connections
			c.connections = nil
			c.mu.Unlock()
			for _, connection := range connections {
				connection.close(context.Cause(ctx))
			}
			return context.Cause(ctx)
		case <-ticker.C:
		}
		c.mu.Lock()
		connections := make([]*envdConnectionImpl, 0, len(c.connections))
		for _, connection := range c.connections {
			connections = append(connections, connection)
		}
		c.mu.Unlock()
		for _, connection := range connections {
			connection.mu.Lock()
			expired, expiry := connection.expireLink()

			connection.mu.Unlock()
			if expired != nil {
				expired.Close(expiry)
			}
		}
	}
}

// Run 处理一次已认证的底层连接。
func (c *envdConnectionImpl) Run(ctx context.Context, conn Conn, token string, saveMachine func(context.Context, string, defs.EnvdMachineInfo) error) error {
	// 1. 读取并检查握手，保存上报的机器信息。
	defer conn.Close()
	handshake, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	payload, err := conn.ReadMessage(handshake)
	if err != nil {
		return err
	}
	var hello Hello
	if err := json.Unmarshal(payload, &hello); err != nil {
		return err
	}
	if hello.ProtocolVersion != ProtocolVersion {
		return writeHelloError(handshake, conn, &HelloError{Code: "protocol_version", ServeProtocolVersion: ProtocolVersion})
	}
	if hello.DesktopID != "" {
		return c.runDesktopPreview(ctx, handshake, conn, token, &hello)
	}
	if hello.Machine.HomeDirectory == "" || (hello.Machine.PathStyle != defs.PathStylePOSIX && hello.Machine.PathStyle != defs.PathStyleWindows) {
		return errors.New("invalid envd hello")
	}
	c.handshakeMu.Lock()
	handshakeLocked := true
	defer func() {
		if handshakeLocked {
			c.handshakeMu.Unlock()
		}
	}()
	c.mu.Lock()
	closed, conflicts := c.closed || c.token != token, c.connected && hello.LinkID != c.linkID
	c.mu.Unlock()
	if closed {
		return writeHelloError(handshake, conn, &HelloError{Code: "removed"})
	}
	if conflicts {
		id := c.executorID
		if strings.Contains(id, token) {
			id = ""
		}
		return writeHelloError(handshake, conn, &HelloError{Code: "already_connected", ExecutorID: id})
	}
	if saveMachine != nil {
		if err := saveMachine(handshake, c.executorID, hello.Machine); err != nil {
			if errors.Is(err, ErrMachineRemoved) {
				return writeHelloError(handshake, conn, &HelloError{Code: "removed"})
			}
			return writeHelloError(handshake, conn, &HelloError{Code: "machine_config"})
		}
	}

	// 2. 选定 Link，锁外关闭过期链路并写握手回复。
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return writeHelloError(handshake, conn, &HelloError{Code: "removed"})
	}
	old, cause := c.expireLink()
	if c.linkID == "" || hello.LinkID != c.linkID {
		if c.linkID != "" {
			old, c.link = c.link, c.newLink()
			cause = &MachineEndedError{ExecutorID: c.executorID}
		}
		var id [16]byte
		rand.Read(id[:])
		c.linkID, hello.Received = hex.EncodeToString(id[:]), 0
	}
	link, linkID, keep := c.link, c.linkID, c.config.OfflineKeep
	c.mu.Unlock()
	if old != nil {
		old.Close(cause)
	}
	reply, _ := json.Marshal(HelloReply{LinkID: linkID, Received: link.GetReceived(), OfflineKeep: keep})
	if err := conn.WriteMessage(handshake, reply); err != nil {
		return err
	}
	cancel()

	// 3. 接管前核对连接和保留设置；只有生效的底层连接能发布离线。
	c.mu.Lock()
	if c.closed || c.link != link || c.config.OfflineKeep != keep {
		c.mu.Unlock()
		return context.Canceled
	}
	transportCtx, cancelTransport := context.WithCancel(ctx)
	defer cancelTransport()
	registered := false
	err = link.run(transportCtx, conn, hello.Received, func() {
		registered = true
		c.cancelTransport = cancelTransport
		c.buildVersion = hello.BuildVersion
		if !c.connected {
			c.connected, c.hasConnected = true, true
			c.signalChanged()
			select {
			case c.onlineChanges <- struct{}{}:
			default:
			}
		}
		c.mu.Unlock()
		c.handshakeMu.Unlock()
		handshakeLocked = false
	})
	if !registered {
		c.mu.Unlock()
		return err
	}
	c.mu.Lock()
	if c.link == link && c.connected && !link.GetDisconnectedAt().IsZero() {
		c.cancelTransport = nil
		c.connected = false
		c.signalChanged()
	}
	c.mu.Unlock()
	return err
}

// Call 使用当次 Link 发请求；旧 Link 上确定未执行的请求可在新 Link 上重试。
func (c *envdConnectionImpl) Call(ctx context.Context, request func(Link) *Request) (*Reply, error) {
	// 1. 取得本次使用的 Link。
	c.mu.Lock()
	link := c.link
	c.mu.Unlock()
	for {
		// 2. 没有换 Link 或请求可能执行时，直接交回结果。
		req := request(link)
		if req.AbandonPolicy == AbandonCancel {
			req.AbandonPolicy = AbandonKeepReceived
		}
		reply, err := link.Call(ctx, req)
		var closed *ClosedError
		if !errors.As(err, &closed) || closed.IsSent || ctx.Err() != nil {
			return reply, err
		}
		c.mu.Lock()
		replacement := c.link
		c.mu.Unlock()
		if replacement == link {
			return reply, err
		}
		link = replacement
	}
}

// GetExecutorID 返回机器在 serve 上的名字。
func (c *envdConnectionImpl) GetExecutorID() string { return c.executorID }

func (c *envdConnectionImpl) GetStatus() (defs.EnvdStatus, <-chan struct{}) {
	// 1. 读取在线状态及其变化通知。
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.connected {
		return defs.EnvdOnline, c.changed
	}
	if !c.hasConnected && !c.closed {
		return defs.EnvdNeverConnected, c.changed
	}
	return defs.EnvdOffline, c.changed
}

func (c *envdConnectionImpl) GetCapabilities() (capabilities []defs.ExecutorCapability, workspaceDirectory string) {
	// 1. 读取当前生效的配置。
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.config.Capabilities, c.config.WorkspaceDirectory
}

// GetShell 返回当前配置指定的 shell。
func (c *envdConnectionImpl) GetShell() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.config.Shell
}

// newLink 以机器的当前断线等待设置构造新链路。
func (c *envdConnectionImpl) newLink() *linkImpl {
	// 1. 创建接受连接的一端。
	return NewLink(&LinkOpt{IsAccepting: true, ExecutorID: c.executorID, OfflineWait: c.GetOfflineWait})
}

// GetOfflineWait 返回当前配置指定的断线等待时间。
func (c *envdConnectionImpl) GetOfflineWait() time.Duration {
	// 1. 读取当前生效的配置。
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.config.OfflineWait
}

// expireLink 移除已过保留期的 Link，调用者关闭返回的链路。
func (c *envdConnectionImpl) expireLink() (*linkImpl, error) {
	// 1. 未连接过、仍在线或未超过断线保留期时保留原 Link。
	if c.closed || c.linkID == "" || c.connected || time.Since(c.link.GetDisconnectedAt().Round(0)) < c.config.OfflineKeep {
		return nil, nil
	}
	old := c.link
	c.link, c.linkID = c.newLink(), ""
	return old, &MachineEndedError{ExecutorID: c.executorID, OfflineKeep: c.config.OfflineKeep}
}

// close 停止这个执行器的所有网络操作。
func (c *envdConnectionImpl) close(cause error) {
	// 1. 发布离线并关闭链路。
	c.mu.Lock()
	c.closed, c.connected = true, false
	c.signalChanged()
	link := c.link
	c.mu.Unlock()
	link.Close(cause)
}

func (c *envdConnectionImpl) signalChanged() { close(c.changed); c.changed = make(chan struct{}) }

func writeHelloError(ctx context.Context, conn Conn, rejection *HelloError) error {
	payload, _ := json.Marshal(HelloReply{Error: rejection})
	if err := conn.WriteMessage(ctx, payload); err != nil {
		return err
	}
	return fmt.Errorf("envd handshake rejected: %s", rejection.Code)
}
