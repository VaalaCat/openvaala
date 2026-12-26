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
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type memoryPacket struct {
	body []byte
	read <-chan struct{}
}

type memoryConn struct {
	in, out chan memoryPacket
	done    chan struct{}
	once    *sync.Once
	before  func(context.Context, *memoryPacket) error
	after   func(context.Context, *memoryPacket) error
}

func memoryPair() (*memoryConn, *memoryConn) {
	a, b := make(chan memoryPacket, 1), make(chan memoryPacket, 1)
	done, once := make(chan struct{}), &sync.Once{}
	return &memoryConn{in: a, out: b, done: done, once: once},
		&memoryConn{in: b, out: a, done: done, once: once}
}

func (c *memoryConn) ReadMessage(ctx context.Context) ([]byte, error) {
	select {
	case packet := <-c.in:
		if packet.read != nil {
			select {
			case <-packet.read:
			case <-c.done:
				return nil, io.EOF
			case <-ctx.Done():
				return nil, context.Cause(ctx)
			}
		}
		return packet.body, nil
	case <-c.done:
		return nil, io.EOF
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
}

func (c *memoryConn) WriteMessage(ctx context.Context, message []byte) error {
	packet := memoryPacket{body: message}
	if c.before != nil {
		if err := c.before(ctx, &packet); err != nil {
			return err
		}
	}
	select {
	case c.out <- packet:
	case <-c.done:
		return io.EOF
	case <-ctx.Done():
		return context.Cause(ctx)
	}
	if c.after != nil {
		return c.after(ctx, &packet)
	}
	return nil
}

func (c *memoryConn) Close() error {
	c.once.Do(func() { close(c.done) })
	return nil
}

func runTestConn(ctx context.Context, link Link, conn Conn, peerReceived uint64) <-chan error {
	done := make(chan error, 1)
	go func() { done <- link.Run(ctx, conn, peerReceived) }()
	return done
}

func connectTestLinks(ctx context.Context, a, b Link, ac, bc *memoryConn) (<-chan error, <-chan error) {
	aReceived, bReceived := a.GetReceived(), b.GetReceived()
	return runTestConn(ctx, a, ac, bReceived), runTestConn(ctx, b, bc, aReceived)
}

type testCallResult struct {
	reply *Reply
	err   error
}

func startTestCall(ctx context.Context, link Link, request *Request) <-chan testCallResult {
	done := make(chan testCallResult, 1)
	go func() {
		reply, err := link.Call(ctx, request)
		done <- testCallResult{reply: reply, err: err}
	}()
	return done
}

func waitTestCall(t *testing.T, ctx context.Context, done <-chan testCallResult) testCallResult {
	t.Helper()
	select {
	case result := <-done:
		return result
	case <-ctx.Done():
		t.Fatal(context.Cause(ctx))
		return testCallResult{}
	}
}

const (
	breakBeforeWrite = "before_write"
	breakBeforeRead  = "before_read"
	breakBeforeAck   = "before_ack"
)

// cutAfterFrame 在指定编号到达检查点时停住写方；测试负责关闭连接。
func cutAfterFrame(conn, peer *memoryConn, seq uint64, phase string) <-chan struct{} {
	cut := make(chan struct{})
	matches := func(packet *memoryPacket) bool {
		frame, _, _ := decodeFrame(packet.body)
		return frame.seq == seq
	}
	pause := func(ctx context.Context) error {
		close(cut)
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-conn.done:
			return io.EOF
		}
	}
	conn.before = func(ctx context.Context, packet *memoryPacket) error {
		if matches(packet) {
			switch phase {
			case breakBeforeWrite:
				return pause(ctx)
			case breakBeforeRead:
				packet.read = make(chan struct{})
			}
		}
		return nil
	}
	if phase != breakBeforeWrite {
		conn.after = func(ctx context.Context, packet *memoryPacket) error {
			if matches(packet) {
				return pause(ctx)
			}
			return nil
		}
	}
	if phase == breakBeforeAck {
		peer.before = func(ctx context.Context, packet *memoryPacket) error {
			_, ack, _ := decodeFrame(packet.body)
			if ack >= seq {
				<-ctx.Done()
				return context.Cause(ctx)
			}
			return nil
		}
	}
	return cut
}

func TestLinkResume(t *testing.T) {
	phases := []string{breakBeforeWrite, breakBeforeRead, breakBeforeAck}
	for _, phase := range phases {
		t.Run(phase, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// 3 片 RPC、2 片流正文、1 片流 EOF；两个方向逐片切断。
				random := rand.New(rand.NewPCG(1, 2))
				body := make([]byte, 2*maxChunkSize)
				for i := range body {
					body[i] = byte(random.Uint32())
				}
				for seq := uint64(1); seq <= 6; seq++ {
					for _, cutReply := range []bool{false, true} {
						exerciseResume(t, random, body, seq, cutReply, phase)
					}
				}
			})
		})
	}
	t.Run("200_random_disconnects", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			random := rand.New(rand.NewPCG(21, 29))
			largeBody := make([]byte, (1<<20)+173)
			for i := range largeBody {
				largeBody[i] = byte(random.Uint32())
			}
			sizes := []int{0, 1, maxChunkSize - 1, maxChunkSize, maxChunkSize + 1, len(largeBody)}
			for i := range 200 {
				// 大正文只跑部分随机轮次；每个边界长度都至少跑一轮。
				size := random.IntN(4000)
				if i%20 < len(sizes) {
					size = sizes[i%20]
				}
				exerciseResume(t, random, largeBody[:size], uint64(1+random.IntN(4)), random.IntN(2) == 0, phases[random.IntN(len(phases))])
			}
		})
	})
}

func exerciseResume(t *testing.T, random *rand.Rand, body []byte, seq uint64, cutReply bool, phase string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	a := NewLink(nil)
	defer a.Close(nil)
	streamData := make([]byte, maxChunkSize+19)
	for offset := 0; offset+8 <= len(streamData); offset += 8 {
		binary.LittleEndian.PutUint64(streamData[offset:], random.Uint64())
	}
	method := fmt.Sprintf("echo-%d", random.Uint64())
	params := json.RawMessage(`{"binary":true}`)
	var executions atomic.Int32
	b := NewLink(&LinkOpt{
		IsAccepting: true,
		Handler: func(_ context.Context, request *Request) (*Reply, error) {
			executions.Add(1)
			if request.Method != method || !bytes.Equal(request.Params, params) || !bytes.Equal(request.Body, body) {
				return nil, errors.New("request did not arrive intact")
			}
			stream := request.Streams[0]
			data, err := io.ReadAll(stream)
			if err != nil {
				return nil, err
			}
			if !bytes.Equal(data, streamData) {
				return nil, errors.New("request stream did not arrive intact")
			}
			if _, err := stream.Write(data); err != nil {
				return nil, err
			}
			return &Reply{Result: params, Body: request.Body}, stream.CloseWrite()
		},
	})
	defer b.Close(nil)
	stream := a.OpenStream(StreamOpt{Priority: P2, IsResumable: true})
	if _, err := stream.Write(streamData); err != nil {
		t.Fatal(err)
	}
	if err := stream.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	done := startTestCall(ctx, a, &Request{Method: method, Params: params, Body: body, Streams: []Stream{stream}})
	ac, bc := memoryPair()
	cutConn, peerConn, peer := ac, bc, b
	if cutReply {
		cutConn, peerConn, peer = bc, ac, a
	}
	cut := cutAfterFrame(cutConn, peerConn, seq, phase)
	aDone, bDone := connectTestLinks(ctx, a, b, ac, bc)
	select {
	case <-cut:
	case <-ctx.Done():
		t.Fatalf("missed checkpoint %s seq=%d cutReply=%t", phase, seq, cutReply)
	}
	synctest.Wait()
	wantReceived := seq - 1
	if phase == breakBeforeAck {
		wantReceived = seq
	}
	if received := peer.GetReceived(); received != wantReceived {
		t.Fatalf("%s: received=%d, want %d", phase, received, wantReceived)
	}
	_ = ac.Close()
	<-aDone
	<-bDone

	ac, bc = memoryPair()
	connectTestLinks(ctx, a, b, ac, bc)
	result := waitTestCall(t, ctx, done)
	if result.err != nil || !bytes.Equal(result.reply.Result, params) || !bytes.Equal(result.reply.Body, body) {
		t.Fatalf("reply did not arrive intact: %v", result.err)
	}
	data, err := io.ReadAll(stream)
	if err != nil || !bytes.Equal(data, streamData) || executions.Load() != 1 {
		t.Fatalf("stream err=%v size=%d executions=%d", err, len(data), executions.Load())
	}
}

func TestLinkRepeatedDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		var executions atomic.Int32
		a := NewLink(nil)
		defer a.Close(nil)
		b := NewLink(&LinkOpt{Handler: func(context.Context, *Request) (*Reply, error) {
			executions.Add(1)
			return &Reply{Body: []byte("result")}, nil
		}})
		defer b.Close(nil)
		done := startTestCall(ctx, a, &Request{Method: "call"})
		for round := range 3 {
			ac, bc := memoryPair()
			cut := cutAfterFrame(bc, ac, 1, breakBeforeRead)
			aDone, bDone := connectTestLinks(ctx, a, b, ac, bc)
			select {
			case <-cut:
			case <-ctx.Done():
				t.Fatalf("missed reply on connection %d", round)
			}
			_ = bc.Close()
			<-aDone
			<-bDone
		}
		ac, bc := memoryPair()
		connectTestLinks(ctx, a, b, ac, bc)
		result := waitTestCall(t, ctx, done)
		if result.err != nil || string(result.reply.Body) != "result" || executions.Load() != 1 {
			t.Fatalf("reply=%v err=%v executions=%d", result.reply, result.err, executions.Load())
		}
	})
}

func TestLinkAbandonedCall(t *testing.T) {
	for _, tc := range []struct {
		name       string
		phase      string
		bodySize   int
		policy     AbandonPolicy
		cancelCtx  bool
		isSent     bool
		executions int32
	}{
		{name: "not_written"},
		{name: "lost", phase: breakBeforeRead, isSent: true},
		{name: "received", phase: breakBeforeAck, isSent: true, executions: 1},
		{name: "partially_received", phase: breakBeforeAck, bodySize: 2 * maxChunkSize},
		{name: "retain", policy: AbandonSend, executions: 1},
		{name: "context_canceled", phase: breakBeforeAck, policy: AbandonKeepReceived, cancelCtx: true, executions: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				callCtx, cancelCall := context.WithCancel(ctx)
				defer cancelCall()
				a := NewLink(&LinkOpt{OfflineWait: func() time.Duration { return 5 * time.Second }})
				defer a.Close(nil)
				var executions atomic.Int32
				canceled := make(chan error, 1)
				b := NewLink(&LinkOpt{Handler: func(ctx context.Context, request *Request) (*Reply, error) {
					if request.Method == "barrier" {
						return &Reply{}, nil
					}
					executions.Add(1)
					if tc.policy == AbandonSend {
						return &Reply{}, nil
					}
					<-ctx.Done()
					canceled <- context.Cause(ctx)
					return nil, ctx.Err()
				}})
				defer b.Close(nil)
				done := startTestCall(callCtx, a, &Request{Method: "abandon", Body: make([]byte, tc.bodySize), AbandonPolicy: tc.policy})
				if tc.phase != "" {
					ac, bc := memoryPair()
					cut := cutAfterFrame(ac, bc, 1, tc.phase)
					aDone, bDone := connectTestLinks(ctx, a, b, ac, bc)
					select {
					case <-cut:
					case <-ctx.Done():
						t.Fatal("missed first frame")
					}
					synctest.Wait()
					_ = ac.Close()
					<-aDone
					<-bDone
				}
				if tc.cancelCtx {
					cancelCall()
				}
				result := waitTestCall(t, ctx, done)
				var offline *OfflineError
				if tc.cancelCtx {
					if !errors.Is(result.err, context.Canceled) {
						t.Fatalf("call error = %v", result.err)
					}
				} else if !errors.As(result.err, &offline) || offline.IsSent != tc.isSent || offline.Waited != 5*time.Second {
					t.Fatalf("offline error = %#v, want IsSent=%t", result.err, tc.isSent)
				}
				ac, bc := memoryPair()
				connectTestLinks(ctx, a, b, ac, bc)
				if _, err := a.Call(ctx, &Request{Method: "barrier"}); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if got := executions.Load(); got != tc.executions {
					t.Fatalf("executions=%d, want %d", got, tc.executions)
				}
				if tc.executions == 1 && tc.policy != AbandonSend {
					select {
					case err := <-canceled:
						if !errors.Is(err, context.Canceled) {
							t.Fatal(err)
						}
					default:
						t.Fatal("remote handler was not canceled")
					}
				}
				if tc.bodySize > 0 {
					// 旧请求续片必须已失效，不能在取消后拼回并运行。
					err := ac.WriteMessage(ctx, encodeFrame(&linkFrame{kind: frameRequestChunk, seq: b.GetReceived() + 1, target: 1, isLast: true, body: []byte("end")}, 0))
					if err != nil {
						t.Fatal(err)
					}
					synctest.Wait()
					if b.GetDisconnectedAt().IsZero() || executions.Load() != 0 {
						t.Fatal("peer retained canceled request fragments")
					}
				}
			})
		})
	}
}

func TestLinkPriority(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		a := NewLink(nil)
		defer a.Close(nil)
		b := NewLink(&LinkOpt{IsAccepting: true, Handler: func(_ context.Context, request *Request) (*Reply, error) {
			return &Reply{Body: []byte(request.Method)}, nil
		}})
		defer b.Close(nil)
		ac, bc := memoryPair()
		writing := make(chan struct{})
		continueWrite := make(chan struct{})
		frames := make(chan linkFrame, 10)
		ac.before = func(ctx context.Context, packet *memoryPacket) error {
			frame, _, _ := decodeFrame(packet.body)
			if frame.seq > 0 {
				frames <- frame
			}
			if frame.seq == 2 {
				close(writing)
				select {
				case <-continueWrite:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		}
		stream := a.OpenStream(StreamOpt{Priority: P2, IsResumable: true})
		if _, err := stream.Write(make([]byte, 2*maxChunkSize)); err != nil {
			t.Fatal(err)
		}
		connectTestLinks(ctx, a, b, ac, bc)
		opened := startTestCall(ctx, a, &Request{Method: "open", Streams: []Stream{stream}})
		<-writing
		urgent := startTestCall(ctx, a, &Request{Method: "urgent"})
		synctest.Wait()
		close(continueWrite)
		if result := waitTestCall(t, ctx, urgent); result.err != nil || string(result.reply.Body) != "urgent" {
			t.Fatalf("urgent result = %#v", result)
		}
		if result := waitTestCall(t, ctx, opened); result.err != nil {
			t.Fatal(result.err)
		}
		first, data, next := <-frames, <-frames, <-frames
		if first.kind != frameRequest || data.kind != frameData || len(data.body)+frameHeaderSize > maxChunkSize || next.kind != frameRequest || next.seq != 3 {
			t.Fatalf("first frames: %d, %d, %d (#%d)", first.kind, data.kind, next.kind, next.seq)
		}
	})
}

func TestLinkSlowRPC(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
		defer cancel()
		a := NewLink(nil)
		defer a.Close(nil)
		b := NewLink(&LinkOpt{Handler: func(_ context.Context, request *Request) (*Reply, error) {
			return &Reply{Body: request.Body}, nil
		}})
		defer b.Close(nil)
		ac, bc := memoryPair()
		rateLimit := func(ctx context.Context, packet *memoryPacket) error {
			if len(packet.body) > maxChunkSize {
				return fmt.Errorf("oversize frame: %d", len(packet.body))
			}
			timer := time.NewTimer(time.Duration(len(packet.body)*8) * time.Second / 150_000)
			defer timer.Stop()
			select {
			case <-timer.C:
				return nil
			case <-ctx.Done():
				return context.Cause(ctx)
			}
		}
		ac.before, bc.before = rateLimit, rateLimit
		startedAt := time.Now()
		connectTestLinks(ctx, a, b, ac, bc)
		body := bytes.Repeat([]byte{0xff, 0x11}, 1<<19)
		reply, err := a.Call(ctx, &Request{Method: "echo", Body: body})
		if err != nil || !bytes.Equal(reply.Body, body) || time.Since(startedAt) < 110*time.Second ||
			!a.GetDisconnectedAt().IsZero() || !b.GetDisconnectedAt().IsZero() {
			t.Fatalf("slow RPC: elapsed=%s err=%v", time.Since(startedAt), err)
		}
	})
}

func TestLinkTakeover(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		a := NewLink(nil)
		defer a.Close(nil)
		b := NewLink(&LinkOpt{Handler: func(context.Context, *Request) (*Reply, error) {
			return nil, fs.ErrNotExist
		}})
		defer b.Close(nil)
		oldA, oldB := memoryPair()
		cut := cutAfterFrame(oldA, oldB, 1, breakBeforeRead)
		oldADone, oldBDone := connectTestLinks(ctx, a, b, oldA, oldB)
		synctest.Wait()
		call := startTestCall(ctx, a, &Request{Method: "lookup"})
		<-cut
		newA, newB := memoryPair()
		connectTestLinks(ctx, a, b, newA, newB)
		if err := <-oldADone; !errors.Is(err, errReplaced) && !errors.Is(err, io.EOF) {
			t.Fatalf("old A: %v", err)
		}
		<-oldBDone
		result := waitTestCall(t, ctx, call)
		var remote *RemoteError
		if !errors.As(result.err, &remote) || !errors.Is(result.err, fs.ErrNotExist) || !a.GetDisconnectedAt().IsZero() || !b.GetDisconnectedAt().IsZero() {
			t.Fatalf("replacement result = %v", result.err)
		}
	})
}

func TestLinkSequencingAndHeartbeat(t *testing.T) {
	t.Run("duplicate_and_gap", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			var executions atomic.Int32
			link := NewLink(&LinkOpt{Handler: func(context.Context, *Request) (*Reply, error) {
				executions.Add(1)
				return &Reply{}, nil
			}})
			defer link.Close(nil)
			conn, peer := memoryPair()
			done := runTestConn(ctx, link, conn, 0)
			request := &linkFrame{
				kind:     frameRequest,
				seq:      1,
				isLast:   true,
				metadata: []byte(`{"method":"once"}`),
			}
			for _, want := range []frameKind{frameReply, frameAck} {
				if err := peer.WriteMessage(ctx, encodeFrame(request, 0)); err != nil {
					t.Fatal(err)
				}
				payload, err := peer.ReadMessage(ctx)
				if err != nil {
					t.Fatal(err)
				}
				frame, ack, err := decodeFrame(payload)
				if err != nil || ack != 1 || frame.kind != want {
					t.Fatalf("frame=%d ack=%d err=%v", frame.kind, ack, err)
				}
			}
			request.seq = 3
			if err := peer.WriteMessage(ctx, encodeFrame(request, 0)); err != nil {
				t.Fatal(err)
			}
			if err := <-done; !errors.Is(err, errInvalidFrame) || link.GetReceived() != 1 || executions.Load() != 1 {
				t.Fatalf("gap: err=%v received=%d executions=%d", err, link.GetReceived(), executions.Load())
			}
		})
	})
	t.Run("silent_peer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			link := NewLink(nil)
			defer link.Close(nil)
			conn, peer := memoryPair()
			started := time.Now()
			done := runTestConn(ctx, link, conn, 0)
			payload, err := peer.ReadMessage(ctx)
			if err != nil {
				t.Fatal(err)
			}
			frame, _, err := decodeFrame(payload)
			if err != nil || frame.kind != framePing || time.Since(started) != heartbeatIdle {
				t.Fatalf("elapsed=%s frame=%d err=%v", time.Since(started), frame.kind, err)
			}
			if err := <-done; !errors.Is(err, context.DeadlineExceeded) || time.Since(started) != heartbeatIdle+heartbeatWait {
				t.Fatalf("silent peer: elapsed=%s err=%v", time.Since(started), err)
			}
		})
	})
}

func TestLinkCanceledBeforeReplay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// 1. 停住原 Call 的等待配置查询，直到新连接完成补发。
		waiting, release := make(chan struct{}), make(chan struct{})
		a := NewLink(&LinkOpt{OfflineWait: func() time.Duration {
			close(waiting)
			<-release
			return time.Minute
		}})
		defer a.Close(nil)
		defer close(release)
		var executions atomic.Int32
		b := NewLink(&LinkOpt{Handler: func(context.Context, *Request) (*Reply, error) {
			executions.Add(1)
			return &Reply{}, nil
		}})
		defer b.Close(nil)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		ac, bc := memoryPair()
		cut := cutAfterFrame(ac, bc, 1, breakBeforeRead)
		aDone, bDone := connectTestLinks(t.Context(), a, b, ac, bc)
		synctest.Wait()
		startTestCall(ctx, a, &Request{Method: "execute"})
		<-cut
		_ = ac.Close()
		<-aDone
		<-bDone
		<-waiting

		// 2. 重连只能收到同编号的补位帧；Handler 不能执行。
		cancel()
		ac, bc = memoryPair()
		connectTestLinks(t.Context(), a, b, ac, bc)
		synctest.Wait()
		if b.GetReceived() == 0 || executions.Load() != 0 {
			t.Fatalf("canceled before reconnect: received=%d executions=%d", b.GetReceived(), executions.Load())
		}
	})
}

func TestLinkKeepReceived(t *testing.T) {
	for _, tc := range []struct {
		name     string
		phase    string
		cutReply bool
		bodySize int
		isSent   bool
	}{
		{name: "queued"},
		{name: "first_frame_received", phase: breakBeforeAck, bodySize: 2 * maxChunkSize},
		{name: "last_frame_lost", phase: breakBeforeRead, isSent: true},
		{name: "reply_lost", phase: breakBeforeRead, cutReply: true, isSent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				a := NewLink(&LinkOpt{OfflineWait: func() time.Duration { return time.Second }})
				defer a.Close(nil)
				remote := make(chan Stream, 1)
				b := NewLink(&LinkOpt{
					IsAccepting: true,
					Handler: func(_ context.Context, r *Request) (*Reply, error) {
						if len(r.Streams) != 0 {
							remote <- r.Streams[0]
						}
						return &Reply{}, nil
					},
				})
				defer b.Close(nil)
				stream := a.OpenStream(StreamOpt{Priority: P2, IsResumable: true})
				call := startTestCall(ctx, a, &Request{
					Method:        "execute",
					Body:          make([]byte, tc.bodySize),
					Streams:       []Stream{stream},
					AbandonPolicy: AbandonKeepReceived,
				})
				if tc.phase != "" {
					ac, bc := memoryPair()
					writer, reader := ac, bc
					if tc.cutReply {
						writer, reader = bc, ac
					}
					cut := cutAfterFrame(writer, reader, 1, tc.phase)
					aDone, bDone := connectTestLinks(ctx, a, b, ac, bc)
					<-cut
					synctest.Wait()
					_ = ac.Close()
					<-aDone
					<-bDone
				}
				var offline *OfflineError
				if err := waitTestCall(t, ctx, call).err; !errors.As(err, &offline) || offline.IsSent != tc.isSent {
					t.Fatalf("Call error = %#v, want IsSent=%t", err, tc.isSent)
				}
				if _, err := stream.Write([]byte("pending")); tc.isSent && err != nil || !tc.isSent && !errors.Is(err, ErrNotExecuted) {
					t.Fatalf("stream before reconnect: %v", err)
				}
				if tc.cutReply {
					peer := <-remote
					if _, err := peer.Write([]byte("offline output")); err != nil {
						t.Fatal(err)
					}
					if err := peer.CloseWrite(); err != nil {
						t.Fatal(err)
					}
				}
				ac, bc := memoryPair()
				connectTestLinks(ctx, a, b, ac, bc)
				if _, err := a.Call(ctx, &Request{Method: "barrier"}); err != nil {
					t.Fatal(err)
				}
				if tc.cutReply {
					if body, err := io.ReadAll(stream); err != nil || string(body) != "offline output" {
						t.Fatalf("output=%q err=%v", body, err)
					}
				} else if _, err := stream.Read(make([]byte, 1)); !errors.Is(err, ErrNotExecuted) {
					t.Fatalf("unexecuted stream: %v", err)
				}
				synctest.Wait()
				if len(remote) != 0 {
					t.Fatal("abandoned request was executed on resume")
				}
			})
		})
	}
}

func TestLinkClosedCall(t *testing.T) {
	for _, tc := range []struct {
		name string
		body int
		sent bool
	}{
		{name: "queued"},
		{name: "partial", body: 2 * maxChunkSize},
		{name: "sent", sent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				link := NewLink(nil)
				defer link.Close(nil)
				if tc.name != "queued" {
					conn, peer := memoryPair()
					defer peer.Close()
					cut := cutAfterFrame(conn, peer, 1, breakBeforeWrite)
					runTestConn(t.Context(), link, conn, 0)
					call := startTestCall(t.Context(), link, &Request{Method: "execute", Body: make([]byte, tc.body)})
					<-cut
					checkClosedCall(t, link, call, tc.sent)
				} else {
					call := startTestCall(t.Context(), link, &Request{Method: "execute"})
					synctest.Wait()
					checkClosedCall(t, link, call, false)
				}
			})
		})
	}
	t.Run("completed_reply_wins", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			waiting, release := make(chan struct{}), make(chan struct{})
			a := NewLink(&LinkOpt{OfflineWait: func() time.Duration {
				close(waiting)
				<-release
				return time.Minute
			}})
			defer a.Close(nil)
			b := NewLink(&LinkOpt{Handler: func(context.Context, *Request) (*Reply, error) {
				return &Reply{Body: []byte("completed")}, nil
			}})
			defer b.Close(nil)
			call := startTestCall(t.Context(), a, &Request{Method: "execute"})
			<-waiting
			ac, bc := memoryPair()
			connectTestLinks(t.Context(), a, b, ac, bc)
			synctest.Wait()
			a.Close(io.ErrClosedPipe)
			close(release)
			if result := <-call; result.err != nil || string(result.reply.Body) != "completed" {
				t.Fatalf("completed call: %+v", result)
			}
		})
	})
}

func checkClosedCall(t *testing.T, link Link, call <-chan testCallResult, sent bool) {
	t.Helper()
	cause := &fs.PathError{Op: "open", Path: "missing", Err: fs.ErrNotExist}
	link.Close(cause)
	for _, tc := range []struct {
		err  error
		sent bool
	}{
		{err: (<-call).err, sent: sent},
		{err: (<-startTestCall(t.Context(), link, &Request{Method: "too late"})).err},
	} {
		var closed *ClosedError
		var path *fs.PathError
		if !errors.As(tc.err, &closed) || closed.IsSent != tc.sent || !errors.Is(tc.err, fs.ErrNotExist) || !errors.As(tc.err, &path) || path != cause {
			t.Fatalf("Call error=%#v, want ClosedError with IsSent=%t and original cause", tc.err, tc.sent)
		}
	}
}

// TestLinkRPCSizeLimit 验证普通的非流式数据受单次请求和回复的总大小限制。
func TestLinkRPCSizeLimit(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		requestBytes, replyBytes int
		reject                   bool
	}{
		{"large_file", 16 << 20, (16 << 20) + 1, false},
		{"request_limit", 18 << 20, 0, true},
		{"reply_limit", 0, 18 << 20, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			server := NewLink(&LinkOpt{IsAccepting: true, Handler: func(_ context.Context, req *Request) (*Reply, error) {
				if req.Method == "small" {
					return &Reply{Body: []byte("ok")}, nil
				}
				return &Reply{Body: make([]byte, tc.replyBytes)}, nil
			}})
			client := NewLink(nil)
			a, b := memoryPair()
			aDone, bDone := connectTestLinks(ctx, server, client, a, b)
			defer func() { _ = a.Close(); <-aDone; <-bDone; server.Close(nil); client.Close(nil) }()
			reply, err := client.Call(ctx, &Request{Method: "data", Body: make([]byte, tc.requestBytes)})
			if tc.reject {
				if err == nil || errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("expected request or reply size error, got %v", err)
				}
			} else if err != nil || len(reply.Body) != tc.replyBytes {
				t.Fatalf("large file did not fit: %v", err)
			}
			reply, err = client.Call(ctx, &Request{Method: "small"})
			if err != nil || string(reply.Body) != "ok" {
				t.Fatalf("small call after size check: %v", err)
			}
		})
	}
}

// TestLinkRejectsInboundRequestsWithoutHandler 检查仅发起调用的 Link 不接收反向请求。
func TestLinkRejectsInboundRequestsWithoutHandler(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	server := NewLink(&LinkOpt{IsAccepting: true})
	client := NewLink(nil)
	a, b := memoryPair()
	aDone, bDone := connectTestLinks(ctx, server, client, a, b)
	defer func() { _ = a.Close(); <-bDone; server.Close(nil); client.Close(nil) }()
	call := startTestCall(ctx, client, &Request{Method: "ping"})
	select {
	case err := <-aDone:
		if !errors.Is(err, errInvalidFrame) {
			t.Fatalf("unexpected transport error: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("Link did not disconnect on unexpected request")
	}
	cancel()
	<-call
}
