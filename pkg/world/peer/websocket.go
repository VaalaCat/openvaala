package peer

import (
	"context"
	"errors"

	"github.com/coder/websocket"
)

// WebSocketCompressionThreshold 与 World 通道使用相同的 16 KiB 门槛，小消息不进压缩流程。
const WebSocketCompressionThreshold = 16 << 10

// MuxVersion 是多路二进制消息的首字节。
const MuxVersion byte = 1

// WebSocketMessages 通过普通 WebSocket 收发 RPC 文本和多路二进制帧。
type WebSocketMessages struct{ *websocket.Conn }

func (s WebSocketMessages) ReadMessage(ctx context.Context) ([]byte, error) {
	_, frame, err := s.Read(ctx)
	return frame, err
}

// WriteMessage 按消息格式写入 WebSocket 文本帧或二进制帧。
func (s WebSocketMessages) WriteMessage(ctx context.Context, frame []byte) error {
	// 1. 多路帧写为二进制，其余沿用文本。
	if len(frame) > 0 && frame[0] == MuxVersion {
		return s.Write(ctx, websocket.MessageBinary, frame)
	}
	return s.Write(ctx, websocket.MessageText, frame)
}

// WriteMessageRaw 将原始消息写入 WebSocket 二进制帧。
func (s WebSocketMessages) WriteMessageRaw(ctx context.Context, frame []byte) error {
	// 1. 写入二进制消息。
	return s.Write(ctx, websocket.MessageBinary, frame)
}

func (s WebSocketMessages) Close() error { return s.CloseNow() }

// WebSocketFrames 将单帧映射成一条二进制 WebSocket 消息。
type WebSocketFrames struct{ Conn *websocket.Conn }

func (t *WebSocketFrames) ReadFrame(ctx context.Context) ([]byte, error) {
	// 1. 只接收二进制帧。
	kind, data, err := t.Conn.Read(ctx)
	if err == nil && kind != websocket.MessageBinary {
		return nil, errors.New("expected binary world frame")
	}
	return data, err
}
func (t *WebSocketFrames) WriteFrame(ctx context.Context, frame []byte) error {
	// 1. 写入完整二进制帧。
	return t.Conn.Write(ctx, websocket.MessageBinary, frame)
}
func (t *WebSocketFrames) Close() error {
	// 1. 立即唤醒阻塞的收发。
	return t.Conn.CloseNow()
}
