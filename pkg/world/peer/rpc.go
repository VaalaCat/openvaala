package peer

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/coder/websocket"
)

const (
	rpcDialTimeout = 10 * time.Second
	// maxRPCFrameBytes 是 WebSocket 单帧读取上限。
	maxRPCFrameBytes = 32 << 20
)

// ErrUnauthorized 表示服务端拒绝了令牌。
var ErrUnauthorized = errors.New("runtime server rejected the token")

// worldAuthenticationError 保存 World 认证回执中的拒绝原因。
type worldAuthenticationError struct{ message string }

func (e worldAuthenticationError) Error() string {
	// 1. 返回回执中的错误原文。
	return e.message
}

func (e worldAuthenticationError) Unwrap() error {
	// 1. 返回认证拒绝的哨兵错误。
	return ErrUnauthorized
}

// DialRPC 拨通普通 WebSocket 或 World。普通 WebSocket 在升级时发送令牌；World 令牌由调用方在握手后发送。
func (d *PeerDialer) DialRPC(ctx context.Context, url, token string, target *RemoteAccessTarget) (channel SecureChannel, route PeerRoute, err error) {
	// 1. World 连接直接用节点拨号，返回实际命中的路线。
	if target != nil {
		return d.DialPeer(ctx, *target, nil, ChannelPurposeRPC)
	}
	// 2. 设置 Bearer token，按拨号超时建立连接。
	header := http.Header{}
	if token != "" {
		header.Set("Authorization", "Bearer "+token)
	}
	dialCtx, cancel := context.WithTimeout(ctx, rpcDialTimeout)
	defer cancel()
	conn, response, err := websocket.Dial(dialCtx, url, &websocket.DialOptions{
		HTTPHeader:           header,
		CompressionMode:      websocket.CompressionContextTakeover,
		CompressionThreshold: WebSocketCompressionThreshold,
	})
	// 3. 将 401 转为 ErrUnauthorized，其他拨号错误隐藏地址中的认证信息。
	if err != nil {
		if response != nil && response.StatusCode == http.StatusUnauthorized {
			return nil, PeerRoute{}, ErrUnauthorized
		}
		return nil, PeerRoute{}, redactDialError(err)
	}
	// 4. 设置单帧读取上限并返回连接。
	conn.SetReadLimit(maxRPCFrameBytes)
	return WebSocketMessages{Conn: conn}, PeerRoute{}, nil
}

// WriteRPCToken 在 World 通道上发送首条令牌消息。
func WriteRPCToken(ctx context.Context, channel SecureChannel, token string) error {
	// 1. 编码并发送令牌消息，调用方可在读回执前写入下一条消息。
	data, _ := json.Marshal(struct {
		Token string `json:"token"`
	}{token})
	return channel.WriteMessage(ctx, data)
}

// ReadRPCAuthentication 读取 World 通道上的令牌认证回执。
func ReadRPCAuthentication(ctx context.Context, channel SecureChannel) error {
	// 1. 读取并解析回执。
	data, err := channel.ReadMessage(ctx)
	if err != nil {
		return err
	}
	var auth struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(data, &auth); err != nil {
		return err
	}
	// 2. 认证被拒绝时返回原文，其余回执必须确认成功。
	if auth.Error == "unauthorized" {
		return worldAuthenticationError{message: auth.Error}
	}
	if !auth.OK {
		return errors.New("invalid World authentication response")
	}
	return nil
}
