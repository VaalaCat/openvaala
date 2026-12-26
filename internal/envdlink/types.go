package envdlink

import (
	"context"
	"encoding/json"
	"time"
)

// ---- Link 请求与结果 ----

// Request 是发往对方的调用。Body 不进 JSON；Streams 随请求登记到对方。
type Request struct {
	Method        string
	Params        json.RawMessage
	Body          []byte
	Streams       []Stream
	AbandonPolicy AbandonPolicy
}

// AbandonPolicy 决定调用方不再等待后，请求和附带的流怎么处理。
type AbandonPolicy uint8

const (
	// AbandonCancel 对方没收到就不再发；收到了就取消执行并结束附带的流。默认值。
	AbandonCancel AbandonPolicy = iota
	// AbandonKeepReceived 仅断线等待到时生效：已收齐的请求继续，未收齐的请求不再发，流收到 ErrNotExecuted。
	AbandonKeepReceived
	// AbandonSend 仍然补发，不取消。停止命令使用。
	AbandonSend
)

// Reply 是 Handler 返回的结果和正文。
type Reply struct {
	Result json.RawMessage
	Body   []byte
}

// RemoteError 是对方返回的错误。Code 对应可用 errors.Is 判断的标准错误。
type RemoteError struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

// OfflineError 表示断线等待到时。IsSent 表示请求最后一片已分配编号。
type OfflineError struct {
	IsSent     bool
	Waited     time.Duration
	ExecutorID string
	IsStop     bool
}

// ClosedError 表示 Link 已关闭。IsSent 为 false 时确定没有执行，可以换新的 Link 重发。
type ClosedError struct {
	IsSent bool
	Cause  error
}

// MachineEndedError 是无法续接的旧链路终态。
type MachineEndedError struct {
	ExecutorID string
	// OfflineKeep 非零时表示超过保留期，否则表示 envd 已重启。
	OfflineKeep time.Duration
}

// ---- Stream 配置 ----

// Priority 按 P0 到 P3 的顺序写出待发消息。
type Priority uint8

const (
	P0 Priority = 0
	P1 Priority = 1
	P2 Priority = 2
	P3 Priority = 3
)

// StreamOpt 配置流写出优先级和断线时是否继续保留流。
type StreamOpt struct {
	Priority    Priority
	IsResumable bool
}

// ---- Link 运行记录 ----

type linkConnection struct {
	ctx    context.Context
	cancel context.CancelCauseFunc

	lastReceivedAt time.Time
	isPingSent     bool
	isPongPending  bool
	ackDueAt       time.Time
	ackBytes       int
	lastWritten    uint64
}

type linkCall struct {
	ctx             context.Context
	streams         []*streamImpl
	abandonPolicy   AbandonPolicy
	isAbandoned     bool
	firstSeq        uint64
	lastSeq         uint64
	reply           *Reply
	replyBytes      int
	err             error
	isReplyComplete bool
}

// linkRequest 收集请求分片，保留首片的 JSON 头长度。
type linkRequest struct {
	Request
	metadataBytes int
}

// ---- Link 帧 ----

type frameKind byte

const (
	frameAck          frameKind = 1
	framePing         frameKind = 2
	framePong         frameKind = 3
	frameSkip         frameKind = 4
	frameRequest      frameKind = 5
	frameRequestChunk frameKind = 6
	frameReply        frameKind = 7
	frameReplyChunk   frameKind = 8
	frameCancel       frameKind = 9
	frameData         frameKind = 10
	frameCredit       frameKind = 11
	frameFIN          frameKind = 12
	frameReset        frameKind = 13
)

const (
	frameVersion    byte = 1
	frameLastFlag   byte = 1 << 7
	frameHeaderSize      = 30
	maxChunkSize         = 64 << 10
	// maxRPCBytes 容纳补丁工具的 16 MiB 文件、一次多读的一个字节和 JSON 头；大文件另走流。
	maxRPCBytes   = 17 << 20
	streamWindow  = 1 << 20
	creditStep    = 256 << 10
	ackDelay      = 200 * time.Millisecond
	heartbeatIdle = 15 * time.Second
	heartbeatWait = 10 * time.Second
)

type linkFrame struct {
	kind     frameKind
	seq      uint64
	target   uint64
	isLast   bool
	body     []byte
	metadata []byte

	// sendCall 和 next 只由发送队列和补发记录使用。
	sendCall   *linkCall
	next       *linkFrame
	isVolatile bool
}

type streamDescriptor struct {
	ID          uint64   `json:"id"`
	Priority    Priority `json:"priority"`
	IsResumable bool     `json:"resumable"`
	IsEnded     bool     `json:"ended"`
}

type frameMetadata struct {
	Method  string             `json:"method,omitempty"`
	Params  json.RawMessage    `json:"params,omitempty"`
	Streams []streamDescriptor `json:"streams,omitempty"`
	Result  json.RawMessage    `json:"result,omitempty"`
	Error   *RemoteError       `json:"error,omitempty"`
}
