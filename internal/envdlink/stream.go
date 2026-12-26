package envdlink

import (
	"context"
	"encoding/json"
	"io"
	"slices"
)

// Stream 是随请求建立的双向字节流。
type Stream interface {
	io.ReadWriteCloser
	// ReadContext 等待有序字节，取消本次读取不关闭流。
	ReadContext(ctx context.Context, p []byte) (n int, err error)
	// CloseWrite 结束本端写方向，对方读完已写入的字节后得到 EOF。
	CloseWrite() (err error)
	// CloseWithError 结束整条流，使两边读写返回对应错误。
	CloseWithError(cause error)
	// GetResetContext 在流重置或 Link 关闭时取消，半关闭不会取消。
	GetResetContext() context.Context
}

type streamImpl struct {
	link *linkImpl
	id   uint64
	opt  StreamOpt

	// 流的所有可变字段均由 Link 的 mu 保护。
	isClaimed      bool
	isAttached     bool
	beforeAttach   []*linkFrame
	resetMetadata  []byte
	unread         [][]byte
	sendCredit     int
	receiveCredit  int
	consumedCredit int
	isReadClosed   bool
	isWriteClosed  bool
	err            error
	resetContext   context.Context
	cancelReset    context.CancelFunc
}

// OpenStream 分配本端流号及方向独立的收发窗口。
func (l *linkImpl) OpenStream(opt StreamOpt) Stream {
	// 1. 登记本地流，首条请求写出时把流交给对方。
	l.mu.Lock()
	defer l.mu.Unlock()
	stream := &streamImpl{
		link:          l,
		id:            l.nextStreamID,
		opt:           opt,
		sendCredit:    streamWindow,
		receiveCredit: streamWindow,
	}
	if l.closeErr != nil {
		return stream
	}
	if opt.Priority > P3 {
		stream.err = errInvalidFrame
		return stream
	}
	l.nextStreamID += 2
	l.streams[stream.id] = stream
	return stream
}

// receiveStreams 登记对方随请求打开的流。
func (l *linkImpl) receiveStreams(descriptors []streamDescriptor) ([]Stream, error) {
	// 1. 检查流号、归属和优先级。
	seen := make(map[uint64]bool, len(descriptors))
	for _, descriptor := range descriptors {
		if descriptor.ID == 0 || descriptor.ID%2 == l.nextStreamID%2 || descriptor.Priority > P3 ||
			l.streams[descriptor.ID] != nil || seen[descriptor.ID] {
			return nil, errInvalidFrame
		}
		seen[descriptor.ID] = true
	}

	// 2. 登记可用流，已结束的流直接交付已关闭的读写端。
	streams := make([]Stream, 0, len(descriptors))
	for _, descriptor := range descriptors {
		stream := &streamImpl{
			link: l,
			id:   descriptor.ID,
			opt: StreamOpt{
				Priority:    descriptor.Priority,
				IsResumable: descriptor.IsResumable,
			},
			isClaimed:     true,
			isAttached:    true,
			sendCredit:    streamWindow,
			receiveCredit: streamWindow,
		}
		if descriptor.IsEnded {
			stream.err = errDisconnected
		} else {
			l.streams[stream.id] = stream
		}
		streams = append(streams, stream)
	}
	return streams, nil
}

// markEndedStreams 在请求首片标记已经随旧连接结束的流。
func markEndedStreams(frame *linkFrame, isReplay bool) {
	// 1. 检查首片是否带有随旧连接结束的流。
	isEnded := func(stream *streamImpl) bool {
		return !stream.opt.IsResumable && (stream.err == errDisconnected || isReplay && stream.err != nil)
	}
	if frame.kind != frameRequest || !slices.ContainsFunc(frame.sendCall.streams, isEnded) {
		return
	}

	// 2. 更新首片 JSON 头中对应的结束标记。
	var metadata frameMetadata
	_ = json.Unmarshal(frame.metadata, &metadata)
	for index, stream := range frame.sendCall.streams {
		metadata.Streams[index].IsEnded = isEnded(stream)
	}
	frame.metadata, _ = json.Marshal(metadata)
}

// Read 交付有序字节，并按使用者读走的字节数归还窗口。
func (s *streamImpl) Read(p []byte) (int, error) {
	return s.ReadContext(context.Background(), p)
}

func (s *streamImpl) ReadContext(ctx context.Context, p []byte) (int, error) {
	// 1. 等待字节或流结束；处理本次可交付的字节。
	if len(p) == 0 {
		return 0, nil
	}
	l := s.link
	for {
		l.mu.Lock()
		if l.closeErr != nil || s.err != nil {
			err := l.closeErr
			if err == nil {
				err = s.err
			}
			l.mu.Unlock()
			return 0, err
		}
		if len(s.unread) != 0 {
			n := copy(p, s.unread[0])
			s.unread[0] = s.unread[0][n:]
			if len(s.unread[0]) == 0 {
				s.unread[0] = nil
				s.unread = s.unread[1:]
			}

			// 2. 每读走 256 KiB 归还一次写入额度。
			if !s.isReadClosed {
				s.consumedCredit += n
				if s.consumedCredit >= creditStep {
					s.consumedCredit -= creditStep
					s.receiveCredit += creditStep
					l.enqueue(P0, &linkFrame{
						kind:       frameCredit,
						target:     s.id,
						isVolatile: !s.opt.IsResumable,
					})
				}
			} else {
				s.retire()
			}
			l.mu.Unlock()
			return n, nil
		}
		if s.isReadClosed {
			l.mu.Unlock()
			return 0, io.EOF
		}
		changed := l.changed
		l.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return 0, context.Cause(ctx)
		}
	}
}

// Write 将正文分段排队，超出窗口时等待读方归还额度。
func (s *streamImpl) Write(p []byte) (int, error) {
	// 1. 等待本端可写额度或流结束。
	l := s.link
	written := 0
	for len(p) != 0 {
		l.mu.Lock()
		if l.closeErr != nil || s.err != nil || s.isWriteClosed {
			err := l.closeErr
			if err == nil {
				err = s.err
			}
			if err == nil {
				err = io.ErrClosedPipe
			}
			l.mu.Unlock()
			return written, err
		}
		if s.sendCredit == 0 {
			changed := l.changed
			l.mu.Unlock()
			<-changed
			continue
		}

		// 2. 扣减额度，把正文并进最后一个未编号的段，或排队新段。
		const maxBody = maxChunkSize - frameHeaderSize
		queue := s.beforeAttach
		if s.isAttached {
			queue = l.outgoing[s.opt.Priority]
		}
		var frame *linkFrame
		if len(queue) != 0 {
			last := queue[len(queue)-1]
			if last.kind == frameData && last.target == s.id && len(last.body) < maxBody {
				frame = last
			}
		}
		if frame == nil {
			frame = &linkFrame{
				kind:       frameData,
				target:     s.id,
				isVolatile: !s.opt.IsResumable,
			}
			s.enqueue(frame)
		}
		n := min(len(p), maxBody-len(frame.body), s.sendCredit)
		s.sendCredit -= n
		frame.body = append(frame.body, p[:n]...)
		l.mu.Unlock()
		written += n
		p = p[n:]
	}
	return written, nil
}

// GetResetContext 返回仅在整条流被异常关闭时取消的上下文。
func (s *streamImpl) GetResetContext() context.Context {
	s.link.mu.Lock()
	defer s.link.mu.Unlock()
	if s.resetContext == nil {
		s.resetContext, s.cancelReset = context.WithCancel(context.Background())
		if s.err != nil || s.link.closeErr != nil {
			s.cancelReset()
		}
	}
	return s.resetContext
}

// CloseWrite 在本端最后一段正文后排队 EOF。
func (s *streamImpl) CloseWrite() error {
	// 1. 检查结束原因，关闭写方向并排队结束帧。
	l := s.link
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closeErr != nil {
		return l.closeErr
	}
	if s.err != nil || s.isWriteClosed {
		return s.err
	}
	s.isWriteClosed = true
	if !s.isAttached {
		l.signalChanged()
	}
	s.enqueue(&linkFrame{
		kind:       frameFIN,
		target:     s.id,
		isVolatile: !s.opt.IsResumable,
	})
	s.retire()
	return nil
}

// Close 关闭读写两端。
func (s *streamImpl) Close() error {
	// 1. 使用已关闭错误结束整条流。
	s.CloseWithError(io.ErrClosedPipe)
	return nil
}

// CloseWithError 结束本端流并将结束原因发送给对方。
func (s *streamImpl) CloseWithError(cause error) {
	// 1. 编码流结束原因。
	if cause == nil {
		cause = io.ErrClosedPipe
	}
	metadata := encodeResetMetadata(cause)

	// 2. 丢弃未写出段，关闭流并通知对方。
	l := s.link
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closeErr == nil && s.end(cause) {
		if s.isAttached {
			s.enqueueReset(metadata)
		} else {
			s.resetMetadata = metadata
		}
	}
}

// receiveStreamFrame 交付数据、归还额度或结束流的读写方向。
func (l *linkImpl) receiveStreamFrame(frame *linkFrame) error {
	// 1. 定位尚未结束的流并核对编号类型。
	s := l.streams[frame.target]
	if s == nil {
		return nil
	}
	if (frame.seq != 0) != s.opt.IsResumable {
		return errInvalidFrame
	}

	// 2. 更新窗口、缓冲或读写终态。
	switch frame.kind {
	case frameData:
		if s.isReadClosed || len(frame.body) > s.receiveCredit {
			return errInvalidFrame
		}
		s.receiveCredit -= len(frame.body)
		s.unread = append(s.unread, frame.body)
	case frameCredit:
		if s.sendCredit+creditStep > streamWindow {
			return errInvalidFrame
		}
		s.sendCredit += creditStep
	case frameFIN:
		s.isReadClosed = true
		s.retire()
	case frameReset:
		var meta frameMetadata
		if err := json.Unmarshal(frame.metadata, &meta); err != nil || meta.Error == nil {
			return errInvalidFrame
		}
		s.end(meta.Error)
	}
	return nil
}

// retire 注销已关闭两个方向且正文已读完的流。
func (s *streamImpl) retire() {
	// 1. 检查 EOF 和剩余正文，移除已交付完毕的流。
	if s.isReadClosed && s.isWriteClosed && len(s.unread) == 0 {
		delete(s.link.streams, s.id)
	}
}

// enqueue 把流数据和写方向结束帧按同一优先级排队。
func (s *streamImpl) enqueue(frame *linkFrame) {
	// 1. 未送出首片时预存流帧，登记后按本流优先级排队。
	if !s.isAttached {
		s.beforeAttach = append(s.beforeAttach, frame)
		return
	}
	s.link.enqueue(s.opt.Priority, frame)
}

// end 这条流这次是否从可用变为已结束？调用方持锁。
func (s *streamImpl) end(cause error) bool {
	// 1. 记录关闭原因、清除缓冲和待发流帧。
	if s.err != nil || s.isReadClosed && s.isWriteClosed && len(s.unread) == 0 {
		return false
	}
	s.err = cause
	if s.cancelReset != nil {
		s.cancelReset()
	}
	s.unread = nil
	s.beforeAttach = nil
	l := s.link
	delete(l.streams, s.id)
	isStreamFrame := func(frame *linkFrame) bool {
		return frame.target == s.id && frame.kind >= frameData
	}
	l.outgoing[P0] = slices.DeleteFunc(l.outgoing[P0], isStreamFrame)
	if priority := s.opt.Priority; priority != P0 {
		l.outgoing[priority] = slices.DeleteFunc(l.outgoing[priority], isStreamFrame)
	}
	l.signalChanged()
	return true
}

// enqueueReset 向对方排队关闭原因。
func (s *streamImpl) enqueueReset(metadata []byte) {
	// 1. 将结束消息排入优先队列。
	s.link.enqueue(P0, &linkFrame{
		kind:       frameReset,
		target:     s.id,
		metadata:   metadata,
		isVolatile: !s.opt.IsResumable,
	})
}
