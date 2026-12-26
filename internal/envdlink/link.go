// Package envdlink 在已登录的消息连接上收发可续接的请求和流。
package envdlink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"
)

// Link 是机器与 serve 之间可替换底层连接的请求和流通道。
type Link interface {
	// Run 使用已登录的连接收发消息，断开时返回；peerReceived 是对方已经收到的最大编号。
	Run(ctx context.Context, conn Conn, peerReceived uint64) (err error)
	// GetReceived 返回已经收到的最大编号，供下一次连接交换。
	GetReceived() (received uint64)
	// Call 向对方发出请求并等待回复。
	Call(ctx context.Context, request *Request) (reply *Reply, err error)
	// OpenStream 分配一条随请求交给对方的双向流。
	OpenStream(opt StreamOpt) (stream Stream)
	// GetDisconnectedAt 返回断线时间，连着时返回零值。
	GetDisconnectedAt() (disconnectedAt time.Time)
	// Close 用 cause 结束连接、请求和流，等待收发和 Handler 返回。
	Close(cause error)
}

// Conn 是一条已登录的消息连接，允许一个读方和一个写方并发。
type Conn interface {
	// ReadMessage 读取下一条完整消息，字节归读方，ctx 取消时返回。
	ReadMessage(ctx context.Context) (message []byte, err error)
	// WriteMessage 发送一条完整消息，ctx 取消时返回。
	WriteMessage(ctx context.Context, message []byte) (err error)
	// Close 关闭连接并唤醒阻塞的读写。
	Close() (err error)
}

type linkImpl struct {
	opt LinkOpt

	// mu 同时保护连接、编号、队列、请求和流；链路读写和 Handler 在锁外执行。
	mu             sync.Mutex
	changed        chan struct{}
	connection     *linkConnection
	disconnectedAt time.Time
	closeErr       error
	tasks          sync.WaitGroup

	received uint64
	peerAck  uint64
	unacked  []*linkFrame
	outgoing [4][]*linkFrame
	calls    map[uint64]*linkCall
	// abandonedCalls 等待重连确认是否收齐的 AbandonKeepReceived 调用。
	abandonedCalls []*linkCall
	requestParts   map[uint64]*linkRequest
	handlers       map[uint64]context.CancelCauseFunc
	streams        map[uint64]*streamImpl
	nextStreamID   uint64
}

// LinkOpt 设置对方请求的处理方式和断线等待时间。
type LinkOpt struct {
	ExecutorID string
	// Handler 的 ctx 在对方取消或 Link 关闭时结束。Handler 必须响应该 ctx，不能调用本 Link 的 Close。
	Handler func(ctx context.Context, request *Request) (*Reply, error)
	// OfflineWait 返回单次 Call 在一次断线期间最多等多久；默认 30 秒。
	OfflineWait func() time.Duration
	// IsAccepting 是否为接受连接的一方？接受方分配偶数流号，拨号方分配奇数流号。
	IsAccepting bool
}

// NewLink 创建尚未连接的 Link。
func NewLink(opt *LinkOpt) *linkImpl {
	// 1. 保存配置并初始化断线时间、流号和消息记录。
	if opt == nil {
		opt = &LinkOpt{}
	}
	nextStreamID := uint64(1)
	if opt.IsAccepting {
		nextStreamID = 2
	}
	return &linkImpl{
		opt:            *opt,
		changed:        make(chan struct{}),
		disconnectedAt: time.Now(),
		calls:          make(map[uint64]*linkCall),
		requestParts:   make(map[uint64]*linkRequest),
		handlers:       make(map[uint64]context.CancelCauseFunc),
		streams:        make(map[uint64]*streamImpl),
		nextStreamID:   nextStreamID,
	}
}

// Run 接管底层连接，启动读任务并串行写出消息。
func (l *linkImpl) Run(ctx context.Context, conn Conn, peerReceived uint64) error {
	return l.run(ctx, conn, peerReceived, nil)
}

func (l *linkImpl) run(ctx context.Context, conn Conn, peerReceived uint64, registered func()) (err error) {
	// 1. 核对续接位置，在锁内替换旧连接。
	l.mu.Lock()
	err = l.closeErr
	if err == nil {
		err = context.Cause(ctx)
	}
	if err == nil && peerReceived > l.peerAck+uint64(len(l.unacked)) {
		err = fmt.Errorf("%w: resume acknowledgement %d", errInvalidFrame, peerReceived)
	}
	if err != nil {
		l.mu.Unlock()
		_ = conn.Close()
		return err
	}
	if l.connection != nil {
		l.disconnect(l.connection, errReplaced)
	}
	connectionCtx, cancel := context.WithCancelCause(ctx)
	connection := &linkConnection{
		ctx:            connectionCtx,
		cancel:         cancel,
		lastReceivedAt: time.Now(),
	}
	l.acknowledge(peerReceived)
	for _, call := range l.abandonedCalls {
		if call.lastSeq > l.peerAck {
			l.endCallStreams(call, ErrNotExecuted)
		}
	}
	l.abandonedCalls = nil
	l.connection = connection
	l.disconnectedAt = time.Time{}
	l.tasks.Add(1)
	l.signalChanged()
	l.mu.Unlock()

	if registered != nil {
		registered()
	}

	// 2. 读任务逐帧交给 Link，Run 负责顺序写出。
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		l.readConnection(connection, conn)
	}()
	err = l.writeConnection(connection, conn)

	// 3. 结束本次连接，等待读任务退出后返回断线原因。
	l.mu.Lock()
	l.disconnect(connection, err)
	l.mu.Unlock()
	_ = conn.Close()
	<-readerDone
	l.tasks.Done()
	return context.Cause(connectionCtx)
}

// readConnection 读取并处理底层消息，收不到消息时结束连接。
func (l *linkImpl) readConnection(connection *linkConnection, conn Conn) {
	// 1. 逐帧读取；处理前核对连接仍在使用。
	deadline := connection.lastReceivedAt.Add(heartbeatIdle + heartbeatWait)
	for {
		readCtx, cancel := context.WithDeadline(connection.ctx, deadline)
		payload, err := conn.ReadMessage(readCtx)
		cancel()
		l.mu.Lock()
		if connection.ctx.Err() != nil {
			l.mu.Unlock()
			return
		}
		if err == nil && time.Since(connection.lastReceivedAt.Round(0)) > heartbeatIdle+heartbeatWait {
			err = context.DeadlineExceeded
		}
		if err == nil {
			err = l.handleFrame(connection, payload)
		}
		if err != nil {
			l.disconnect(connection, err)
			l.mu.Unlock()
			return
		}
		deadline = connection.lastReceivedAt.Add(heartbeatIdle + heartbeatWait)
		l.mu.Unlock()
	}
}

// writeConnection 在单一写方中处理心跳、补发和各级待发消息。
func (l *linkImpl) writeConnection(connection *linkConnection, conn Conn) error {
	for {
		// 1. 取出本次写出的帧，带上最新确认位置。
		l.mu.Lock()
		if cause := context.Cause(connection.ctx); cause != nil {
			l.mu.Unlock()
			return cause
		}
		now := time.Now()
		frame := l.nextFrame(connection, now)
		if frame != nil {
			message := encodeFrame(frame, l.received)
			connection.ackDueAt, connection.ackBytes = time.Time{}, 0
			l.mu.Unlock()
			if err := conn.WriteMessage(connection.ctx, message); err != nil {
				return err
			}
			continue
		}

		// 2. 没有待写帧时，等队列、确认或心跳到期。
		wakeAt := connection.ackDueAt
		if !connection.isPingSent {
			pingAt := connection.lastReceivedAt.Add(heartbeatIdle)
			if wakeAt.IsZero() || pingAt.Before(wakeAt) {
				wakeAt = pingAt
			}
		}
		changed := l.changed
		l.mu.Unlock()
		var timer *time.Timer
		var wake <-chan time.Time
		if !wakeAt.IsZero() {
			timer = time.NewTimer(time.Until(wakeAt))
			wake = timer.C
		}
		select {
		case <-changed:
		case <-connection.ctx.Done():
		case <-wake:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

// nextFrame 先选连接控制帧，再选补发或待发帧；新帧在这里分配编号。
func (l *linkImpl) nextFrame(connection *linkConnection, now time.Time) *linkFrame {
	// 1. 处理心跳；有待发业务消息时直接随帧确认。
	if connection.isPongPending {
		connection.isPongPending = false
		return &linkFrame{kind: framePong}
	}
	if !connection.isPingSent && !now.Before(connection.lastReceivedAt.Add(heartbeatIdle)) {
		connection.isPingSent = true
		return &linkFrame{kind: framePing}
	}

	// 2. 按编号补发，然后按优先级选新帧并分配编号。
	if next := max(connection.lastWritten, l.peerAck) + 1; next <= l.peerAck+uint64(len(l.unacked)) {
		connection.lastWritten = next
		frame := l.unacked[next-l.peerAck-1]
		if call := frame.sendCall; call != nil && call.abandonPolicy != AbandonSend && call.ctx.Err() != nil {
			l.abandonCall(call, AbandonCancel)
		}
		markEndedStreams(frame, true)
		return frame
	}
	for priority := range l.outgoing {
		for len(l.outgoing[priority]) > 0 {
			queue := l.outgoing[priority]
			frame := queue[0]
			queue[0] = nil
			l.outgoing[priority] = queue[1:]
			call := frame.sendCall
			if call != nil && call.abandonPolicy != AbandonSend && call.ctx.Err() != nil {
				continue
			}
			if !frame.isVolatile {
				frame.seq = l.peerAck + uint64(len(l.unacked)) + 1
				l.unacked = append(l.unacked, frame)
				connection.lastWritten = frame.seq
			}
			if call != nil {
				if frame.kind == frameRequest {
					call.firstSeq = frame.seq
					if !call.isAbandoned {
						l.calls[frame.seq] = call
					}
					markEndedStreams(frame, false)
					for _, stream := range call.streams {
						stream.isAttached = true
						if stream.resetMetadata != nil {
							stream.enqueueReset(stream.resetMetadata)
							stream.resetMetadata = nil
						}
						l.outgoing[stream.opt.Priority] = append(l.outgoing[stream.opt.Priority], stream.beforeAttach...)
						stream.beforeAttach = nil
					}
				} else {
					frame.target = call.firstSeq
				}
				if frame.isLast {
					call.lastSeq = frame.seq
				}
			}
			if frame.next != nil {
				frame.next.sendCall = call
				l.outgoing[P1] = append(l.outgoing[P1], frame.next)
				frame.next = nil
			}
			return frame
		}
	}

	// 3. 没有业务帧时按时间或收到的字节数单独确认。
	if !connection.ackDueAt.IsZero() && (!now.Before(connection.ackDueAt) || connection.ackBytes >= creditStep) {
		return &linkFrame{kind: frameAck}
	}
	return nil
}

// handleFrame 确认已送达的帧并按编号交付新帧。
func (l *linkImpl) handleFrame(connection *linkConnection, payload []byte) error {
	// 1. 核对确认位置和编号，重复帧只做确认。
	frame, peerAck, err := decodeFrame(payload)
	if err != nil {
		return err
	}
	if peerAck > l.peerAck+uint64(len(l.unacked)) || frame.seq > l.received+1 {
		return fmt.Errorf("%w: acknowledgement %d, sequence %d", errInvalidFrame, peerAck, frame.seq)
	}
	l.acknowledge(peerAck)
	now := time.Now()
	connection.lastReceivedAt, connection.isPingSent = now, false
	if frame.seq != 0 {
		connection.ackBytes += len(payload)
		if connection.ackDueAt.IsZero() {
			connection.ackDueAt = now.Add(ackDelay)
		}
	}
	l.signalChanged()
	if frame.seq != 0 && frame.seq <= l.received {
		return nil
	}

	// 2. 交付新帧，并在完整请求启动 Handler 前记下接收位置。
	var completeRequest *Request
	requestID := frame.target
	switch frame.kind {
	case framePing:
		connection.isPongPending = true
	case frameRequest, frameRequestChunk:
		if l.opt.Handler == nil {
			return fmt.Errorf("%w: unexpected envd request", errInvalidFrame)
		}
		if frame.kind == frameRequest {
			requestID = frame.seq
		}
		completeRequest, err = l.receiveRequest(requestID, &frame)
	case frameReply, frameReplyChunk:
		err = l.receiveReply(&frame)
	case frameCancel:
		if request := l.requestParts[requestID]; request != nil {
			for _, stream := range request.Streams {
				stream.(*streamImpl).end(context.Canceled)
			}
		}
		delete(l.requestParts, requestID)
		if cancel := l.handlers[requestID]; cancel != nil {
			cancel(context.Canceled)
		}
	case frameData, frameCredit, frameFIN, frameReset:
		err = l.receiveStreamFrame(&frame)
	}
	if err != nil {
		return err
	}
	if frame.seq != 0 {
		l.received = frame.seq
	}
	if completeRequest != nil {
		l.startHandler(requestID, completeRequest)
	}
	return nil
}

// receiveRequest 登记首片描述的流，拼出完整请求。
func (l *linkImpl) receiveRequest(requestID uint64, frame *linkFrame) (*Request, error) {
	// 1. 首片创建请求并登记流；续片定位未收完的请求。
	request, exists := l.requestParts[requestID]
	if frame.kind == frameRequest {
		var meta frameMetadata
		if err := json.Unmarshal(frame.metadata, &meta); err != nil || meta.Method == "" {
			return nil, errInvalidFrame
		}
		streams, err := l.receiveStreams(meta.Streams)
		if err != nil {
			return nil, err
		}
		request = &linkRequest{Request: Request{Method: meta.Method, Params: meta.Params, Streams: streams}, metadataBytes: len(frame.metadata)}
	}
	if request == nil {
		if exists {
			if frame.isLast {
				delete(l.requestParts, requestID)
			}
			return nil, nil
		}
		return nil, errInvalidFrame
	}

	// 2. 超限时回复错误并丢弃后续分片；只把完整且限长的请求交给处理函数。
	if len(request.Body)+len(frame.body)+request.metadataBytes > maxRPCBytes {
		for _, stream := range request.Streams {
			stream.(*streamImpl).end(errRPCTooLarge)
		}
		if frame.isLast {
			delete(l.requestParts, requestID)
		} else {
			l.requestParts[requestID] = nil
		}
		reply, _ := splitRPC(frameReply, requestID, frameMetadata{Error: GetRemoteError(errRPCTooLarge)}, nil)
		l.enqueue(P0, reply)
		return nil, nil
	}
	request.Body = append(request.Body, frame.body...)
	if !frame.isLast {
		l.requestParts[requestID] = request
		return nil, nil
	}
	delete(l.requestParts, requestID)
	return &request.Request, nil
}

// receiveReply 拼出完整回复并交给等待结果的 Call。
func (l *linkImpl) receiveReply(frame *linkFrame) error {
	// 1. 只保留仍在等待的回复，首片登记结果或错误。
	call := l.calls[frame.target]
	if call == nil {
		return nil
	}
	if call.isReplyComplete {
		return errInvalidFrame
	}
	if frame.kind == frameReply {
		var meta frameMetadata
		if err := json.Unmarshal(frame.metadata, &meta); err != nil || call.reply != nil ||
			(meta.Error != nil && (!frame.isLast || len(frame.body) != 0)) {
			return errInvalidFrame
		}
		if meta.Error != nil {
			call.err = meta.Error
		} else {
			call.reply = &Reply{Result: meta.Result}
		}
	} else if call.reply == nil {
		return errInvalidFrame
	}

	// 2. 超限时结束调用，后续分片不再保留。
	call.replyBytes += len(frame.metadata) + len(frame.body)
	if call.replyBytes > maxRPCBytes {
		delete(l.calls, frame.target)
		call.reply, call.err, call.isReplyComplete = nil, errRPCTooLarge, true
		l.endCallStreams(call, errRPCTooLarge)
		return nil
	}
	if call.reply != nil {
		call.reply.Body = append(call.reply.Body, frame.body...)
	}
	call.isReplyComplete = frame.isLast
	return nil
}

// startHandler 登记请求任务，执行 Handler 后将回复入队。
func (l *linkImpl) startHandler(requestID uint64, request *Request) {
	// 1. 登记取消入口并启动任务。
	ctx, cancel := context.WithCancelCause(context.Background())
	l.handlers[requestID] = cancel
	l.tasks.Go(func() {
		defer cancel(nil)
		// 2. 调用 Handler，把它的结果或错误切成回复片。
		reply, err := l.opt.Handler(ctx, request)
		var metadata frameMetadata
		var body []byte
		if err != nil {
			metadata.Error = GetRemoteError(err)
		} else if reply != nil {
			metadata.Result, body = reply.Result, reply.Body
		}
		frame, err := splitRPC(frameReply, requestID, metadata, body)
		if err != nil {
			frame, _ = splitRPC(frameReply, requestID, frameMetadata{Error: GetRemoteError(err)}, nil)
		}

		// 3. 请求没有被取消时排队回复。
		l.mu.Lock()
		defer l.mu.Unlock()
		delete(l.handlers, requestID)
		if ctx.Err() == nil {
			l.enqueue(P0, frame)
		}
	})
}

// Call 排队请求，等待完整回复、调用取消或断线到时。
func (l *linkImpl) Call(ctx context.Context, request *Request) (*Reply, error) {
	// 1. 准备流描述、JSON 头和正文分片。
	startedAt := time.Now()
	if request == nil || request.Method == "" {
		return nil, errors.New("envd request has no method")
	}
	call := &linkCall{
		ctx:           ctx,
		abandonPolicy: request.AbandonPolicy,
	}
	metadata := frameMetadata{
		Method: request.Method,
		Params: request.Params,
	}
	for _, attached := range request.Streams {
		stream, ok := attached.(*streamImpl)
		if !ok || stream.link != l || stream.opt.Priority > P3 || slices.Contains(call.streams, stream) {
			return nil, errors.New("invalid envd request stream")
		}
		call.streams = append(call.streams, stream)
		metadata.Streams = append(metadata.Streams, streamDescriptor{
			ID:          stream.id,
			Priority:    stream.opt.Priority,
			IsResumable: stream.opt.IsResumable,
		})
	}
	first, err := splitRPC(frameRequest, 0, metadata, request.Body)
	if err != nil {
		return nil, err
	}

	// 2. 登记随请求发送的本地流，并将首片入队。
	l.mu.Lock()
	if l.closeErr != nil {
		l.mu.Unlock()
		return nil, &ClosedError{Cause: l.closeErr}
	}
	for _, stream := range call.streams {
		if stream.isClaimed {
			l.mu.Unlock()
			return nil, errors.New("invalid envd request stream")
		}
	}
	for _, stream := range call.streams {
		stream.isClaimed = true
	}
	first.sendCall = call
	l.enqueue(P0, first)
	l.mu.Unlock()

	// 3. 等完整回复，断线期间定期重读等待配置。
	for {
		l.mu.Lock()
		if call.isReplyComplete {
			delete(l.calls, call.firstSeq)
			l.mu.Unlock()
			return call.reply, call.err
		}
		if l.closeErr != nil {
			l.mu.Unlock()
			return nil, &ClosedError{IsSent: call.lastSeq != 0, Cause: l.closeErr}
		}
		if cause := context.Cause(ctx); cause != nil {
			policy := call.abandonPolicy
			if policy == AbandonKeepReceived {
				policy = AbandonCancel
			}
			l.abandonCall(call, policy)
			l.mu.Unlock()
			return nil, cause
		}
		disconnectedAt, changed := l.disconnectedAt, l.changed
		l.mu.Unlock()
		if disconnectedAt.IsZero() {
			select {
			case <-ctx.Done():
			case <-changed:
			}
			continue
		}
		offlineWait := 30 * time.Second
		if l.opt.OfflineWait != nil {
			offlineWait = l.opt.OfflineWait()
		}
		offlineSince := disconnectedAt
		if startedAt.After(offlineSince) {
			offlineSince = startedAt
		}
		waited := time.Since(offlineSince)
		if waited >= offlineWait {
			l.mu.Lock()
			if l.closeErr == nil && l.disconnectedAt == disconnectedAt && !call.isReplyComplete && ctx.Err() == nil {
				isSent := call.lastSeq != 0
				l.abandonCall(call, call.abandonPolicy)
				l.mu.Unlock()
				return nil, &OfflineError{
					IsSent:     isSent,
					Waited:     offlineWait,
					ExecutorID: l.opt.ExecutorID,
					IsStop:     request.Method == "stop",
				}
			}
			l.mu.Unlock()
			continue
		}
		timer := time.NewTimer(min(time.Second, offlineWait-waited))
		select {
		case <-ctx.Done():
		case <-changed:
		case <-timer.C:
		}
		timer.Stop()
	}
}

// abandonCall 结束本地等待，按策略处理待发片、补发记录和附带的流。
func (l *linkImpl) abandonCall(call *linkCall, policy AbandonPolicy) {
	// 1. 移除等待者；保留型请求继续发送。
	if call.isAbandoned {
		return
	}
	delete(l.calls, call.firstSeq)
	call.isAbandoned = true
	if policy == AbandonSend {
		return
	}

	// 2. 移除尚未编号的请求片，已编号的未确认片用空消息补位。
	for _, priority := range []Priority{P0, P1} {
		l.outgoing[priority] = slices.DeleteFunc(l.outgoing[priority], func(frame *linkFrame) bool {
			return frame.sendCall == call
		})
	}
	for _, frame := range l.unacked {
		if frame.sendCall == call {
			*frame = linkFrame{kind: frameSkip, seq: frame.seq}
		}
	}

	// 3. 结束不再执行的请求；保留策略下等对端报告已收到的位置。
	if policy == AbandonKeepReceived {
		if call.lastSeq != 0 && call.lastSeq <= l.peerAck {
			return
		}
		if call.lastSeq != 0 {
			l.abandonedCalls = append(l.abandonedCalls, call)
			return
		}
		l.endCallStreams(call, ErrNotExecuted)
		return
	}
	l.endCallStreams(call, context.Canceled)
}

// endCallStreams 结束本地流，并通知对方丢弃请求分片、取消 Handler 和关闭附带的流。
func (l *linkImpl) endCallStreams(call *linkCall, cause error) {
	// 1. 结束本地流；已经送出打开请求时也把流结束发给对方。
	var metadata []byte
	for _, stream := range call.streams {
		if stream.end(cause) && stream.isAttached {
			if metadata == nil {
				metadata = encodeResetMetadata(cause)
			}
			stream.enqueueReset(metadata)
		}
	}
	// 2. 通知对方取消收到的请求或分片。
	if call.firstSeq != 0 {
		l.enqueue(P0, &linkFrame{
			kind:   frameCancel,
			target: call.firstSeq,
		})
	}
}

// disconnect 结束本次连接并清除不续接的流与待发帧；调用方持锁。
func (l *linkImpl) disconnect(connection *linkConnection, cause error) {
	// 1. 结束本次读写，只有正在使用的连接更新 Link 的断线状态。
	connection.cancel(cause)
	if l.connection != connection {
		return
	}
	l.connection = nil
	l.disconnectedAt = time.Now()
	if deadline := connection.lastReceivedAt.Round(0).Add(heartbeatIdle + heartbeatWait); !connection.lastReceivedAt.IsZero() && deadline.Before(l.disconnectedAt) {
		l.disconnectedAt = deadline
	}

	// 2. 丢弃非续接帧，唤醒等待中的调用和流。
	for _, stream := range l.streams {
		if !stream.opt.IsResumable {
			if stream.cancelReset != nil {
				stream.cancelReset()
			}
			stream.err = errDisconnected
			stream.unread = nil
			stream.beforeAttach = nil
			delete(l.streams, stream.id)
		}
	}
	for priority := range l.outgoing {
		l.outgoing[priority] = slices.DeleteFunc(l.outgoing[priority], func(frame *linkFrame) bool {
			return frame.isVolatile
		})
	}
	l.signalChanged()
}

// Close 结束全部读写和 Handler，清理队列并等待任务退出。
func (l *linkImpl) Close(cause error) {
	// 1. 记录第一次结束原因，唤醒读写并取消 Handler。
	l.mu.Lock()
	if l.closeErr == nil {
		if cause == nil {
			cause = io.ErrClosedPipe
		}
		l.closeErr = cause
		if l.connection != nil {
			l.connection.cancel(cause)
			l.connection = nil
			l.disconnectedAt = time.Now()
		}
		for _, cancel := range l.handlers {
			cancel(cause)
		}
		for _, stream := range l.streams {
			if stream.cancelReset != nil {
				stream.cancelReset()
			}
			stream.unread = nil
			stream.beforeAttach = nil
		}
		clear(l.streams)
		clear(l.calls)
		l.abandonedCalls = nil
		clear(l.requestParts)
		clear(l.outgoing[:])
		l.unacked = nil
		l.signalChanged()
	}
	l.mu.Unlock()

	// 2. 等待 Run 及 Handler 返回。
	l.tasks.Wait()
}

func (l *linkImpl) GetReceived() uint64 {
	// 1. 读取已接收位置。
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.received
}

func (l *linkImpl) GetDisconnectedAt() time.Time {
	// 1. 读取最近一次断线的时间。
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.disconnectedAt
}

// acknowledge 从补发记录移除对方已经确认的帧。
func (l *linkImpl) acknowledge(position uint64) {
	// 1. 前移确认位置，释放对应帧。
	if position > l.peerAck {
		count := int(position - l.peerAck)
		clear(l.unacked[:count])
		l.unacked = l.unacked[count:]
		l.peerAck = position
	}
}

// enqueue 将待发帧加入其优先级的队尾并通知写方。
func (l *linkImpl) enqueue(priority Priority, frame *linkFrame) {
	// 1. 入队并通知写方。
	l.outgoing[priority] = append(l.outgoing[priority], frame)
	l.signalChanged()
}

// signalChanged 通知等待中的 Call、流和写方检查状态。
func (l *linkImpl) signalChanged() {
	// 1. 关闭旧通知并创建下次通知。
	close(l.changed)
	l.changed = make(chan struct{})
}
