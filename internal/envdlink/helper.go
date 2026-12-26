package envdlink

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"

	"github.com/VaalaCat/openvaala/pkg/defs"
)

var (
	// ErrNotExecuted 表示附带此流的请求未执行。
	ErrNotExecuted  = errors.New("envd request was not executed")
	errDisconnected = errors.New("envd link disconnected")
	errReplaced     = errors.New("envd connection replaced")
	errInvalidFrame = errors.New("invalid envd link frame")
	errRPCTooLarge  = errors.New("envd RPC exceeds size limit")
)

var standardErrors = []struct {
	code string
	err  error
}{
	{"not_exist", fs.ErrNotExist},
	{"exist", fs.ErrExist},
	{"permission", fs.ErrPermission},
	{"invalid", fs.ErrInvalid},
	{"closed", fs.ErrClosed},
	{"closed_pipe", io.ErrClosedPipe},
	{"disconnected", errDisconnected},
	{"canceled", context.Canceled},
	{"not_executed", ErrNotExecuted},
	{"rpc_too_large", errRPCTooLarge},
}

func (e *RemoteError) Error() string { return e.Message }

// Unwrap 返回错误码对应的标准错误。
func (e *RemoteError) Unwrap() error {
	// 1. 查找当前错误码对应的标准错误。
	for _, entry := range standardErrors {
		if entry.code == e.Code {
			return entry.err
		}
	}
	return nil
}

func (e *OfflineError) Error() string { return e.GetToolError().Message }

// GetToolError 按请求发送状态和用途返回 Agent 可见的断线结果。
func (e *OfflineError) GetToolError() *defs.ToolError {
	switch {
	case e.IsStop:
		return &defs.ToolError{Code: "executor_offline", Message: fmt.Sprintf("%s is offline (waited %s). The stop request will be sent after it reconnects.", e.ExecutorID, e.Waited)}
	case e.IsSent:
		return &defs.ToolError{Code: "outcome_unknown", Message: fmt.Sprintf("%s disconnected and no result arrived within %s. The operation may or may not have run.", e.ExecutorID, e.Waited)}
	default:
		return &defs.ToolError{Code: "executor_offline", Message: fmt.Sprintf("%s is offline (waited %s). The operation was not sent.", e.ExecutorID, e.Waited)}
	}
}

func (e *MachineEndedError) Error() string {
	if e.OfflineKeep != 0 {
		keep := e.OfflineKeep.String()
		if e.OfflineKeep >= time.Minute && e.OfflineKeep%time.Minute == 0 {
			keep = strings.TrimSuffix(keep, "0s")
			if e.OfflineKeep%time.Hour == 0 {
				keep = strings.TrimSuffix(keep, "0m")
			}
		}
		return fmt.Sprintf("%s stayed offline for %s; its commands were stopped", e.ExecutorID, keep)
	}
	return fmt.Sprintf("openvaala-envd on %s restarted; its commands were stopped", e.ExecutorID)
}

// GetToolError 返回已发出但机器重启前没有收到结果的错误。
func (e *ClosedError) GetToolError() *defs.ToolError {
	var ended *MachineEndedError
	if e.IsSent && errors.As(e.Cause, &ended) {
		if ended.OfflineKeep == 0 {
			return &defs.ToolError{Code: "outcome_unknown", Message: fmt.Sprintf("openvaala-envd on %s restarted before a result arrived. The operation may or may not have run.", ended.ExecutorID)}
		}
		return &defs.ToolError{Code: "outcome_unknown", Message: e.Cause.Error()}
	}
	return &defs.ToolError{Code: "executor_offline", Message: e.Cause.Error()}
}

// Error 返回 Link 关闭的原因。
func (e *ClosedError) Error() string {
	// 1. 读取关闭原因的原文。
	return e.Cause.Error()
}

// Unwrap 返回 Link 关闭时传入的原因。
func (e *ClosedError) Unwrap() error {
	// 1. 交出原始错误。
	return e.Cause
}

// encodeResetMetadata 编码流结束原因。
func encodeResetMetadata(cause error) []byte {
	// 1. 编码错误，过长时使用短文本。
	remote := GetRemoteError(cause)
	metadata, _ := json.Marshal(frameMetadata{Error: remote})
	if len(metadata) > maxChunkSize-frameHeaderSize {
		metadata = []byte(`{"error":{"message":"envd stream closed"}}`)
	}
	return metadata
}

// GetRemoteError 编码链路和标准库错误，保留已编码的错误类别。
func GetRemoteError(err error) *RemoteError {
	// 1. 已编码的错误原样返回，否则查找对应错误码。
	var remote *RemoteError
	if errors.As(err, &remote) {
		return remote
	}
	remote = &RemoteError{Message: err.Error()}
	for _, entry := range standardErrors {
		if errors.Is(err, entry.err) {
			remote.Code = entry.code
			break
		}
	}
	return remote
}

// splitRPC 将请求或回复切成首片和连续的正文片。
func splitRPC(kind frameKind, target uint64, metadata frameMetadata, body []byte) (*linkFrame, error) {
	// 1. 将 JSON 头和能放入首片的正文一起装入首片。
	header, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	if len(header) > maxChunkSize-frameHeaderSize {
		return nil, errors.New("envd RPC metadata exceeds frame size")
	}
	if len(body) > maxRPCBytes-len(header) {
		return nil, errRPCTooLarge
	}
	if kind == frameRequest {
		body = bytes.Clone(body)
	}
	size := min(len(body), maxChunkSize-frameHeaderSize-len(header))
	first := &linkFrame{
		kind:     kind,
		target:   target,
		metadata: header,
		body:     body[:size],
	}

	// 2. 分出后续正文片并标记最后一片。
	last := first
	for remain := body[size:]; len(remain) > 0; {
		size := min(len(remain), maxChunkSize-frameHeaderSize)
		last.next = &linkFrame{
			kind:   kind + 1,
			target: target,
			body:   remain[:size],
		}
		last = last.next
		remain = remain[size:]
	}
	last.isLast = true
	return first, nil
}

// encodeFrame 写入固定二进制头、JSON 头和正文。
func encodeFrame(frame *linkFrame, received uint64) []byte {
	// 1. 写入版本、种类和末片标记、编号、确认位置、目标编号和 JSON 头长度。
	payload := make([]byte, frameHeaderSize+len(frame.metadata)+len(frame.body))
	payload[0], payload[1] = frameVersion, byte(frame.kind)
	if frame.isLast {
		payload[1] |= frameLastFlag
	}
	binary.BigEndian.PutUint64(payload[2:10], frame.seq)
	binary.BigEndian.PutUint64(payload[10:18], received)
	binary.BigEndian.PutUint64(payload[18:26], frame.target)
	binary.BigEndian.PutUint32(payload[26:30], uint32(len(frame.metadata)))

	// 2. 复制 JSON 头和正文。
	copy(payload[frameHeaderSize:], frame.metadata)
	copy(payload[frameHeaderSize+len(frame.metadata):], frame.body)
	return payload
}

// decodeFrame 解析二进制头并校验分段格式。
func decodeFrame(payload []byte) (linkFrame, uint64, error) {
	// 1. 读取帧类型、编号、目标和正文范围。
	if len(payload) < frameHeaderSize || len(payload) > maxChunkSize || payload[0] != frameVersion {
		return linkFrame{}, 0, errInvalidFrame
	}
	headerEnd := frameHeaderSize + int64(binary.BigEndian.Uint32(payload[26:30]))
	if headerEnd > int64(len(payload)) {
		return linkFrame{}, 0, errInvalidFrame
	}
	frame := linkFrame{
		kind:     frameKind(payload[1] &^ frameLastFlag),
		seq:      binary.BigEndian.Uint64(payload[2:10]),
		target:   binary.BigEndian.Uint64(payload[18:26]),
		isLast:   payload[1]&frameLastFlag != 0,
		metadata: payload[frameHeaderSize:headerEnd],
		body:     payload[headerEnd:],
	}

	// 2. 校验种类对应的头部、正文和编号。
	if frame.kind >= frameRequest && frame.kind <= frameReplyChunk {
		isFirst := frame.kind == frameRequest || frame.kind == frameReply
		if frame.seq == 0 || (frame.target == 0) != (frame.kind == frameRequest) ||
			(len(frame.metadata) > 0) != isFirst || (!isFirst && len(frame.body) == 0) {
			return linkFrame{}, 0, errInvalidFrame
		}
	} else {
		if frame.isLast || (len(frame.metadata) > 0) != (frame.kind == frameReset) ||
			(len(frame.body) > 0) != (frame.kind == frameData) {
			return linkFrame{}, 0, errInvalidFrame
		}
		switch frame.kind {
		case frameAck, framePing, framePong:
			if frame.seq != 0 || frame.target != 0 {
				return linkFrame{}, 0, errInvalidFrame
			}
		case frameSkip:
			if frame.seq == 0 || frame.target != 0 {
				return linkFrame{}, 0, errInvalidFrame
			}
		case frameCancel:
			if frame.seq == 0 || frame.target == 0 {
				return linkFrame{}, 0, errInvalidFrame
			}
		case frameData, frameCredit, frameFIN, frameReset:
			if frame.target == 0 {
				return linkFrame{}, 0, errInvalidFrame
			}
		default:
			return linkFrame{}, 0, errInvalidFrame
		}
	}
	return frame, binary.BigEndian.Uint64(payload[10:18]), nil
}
