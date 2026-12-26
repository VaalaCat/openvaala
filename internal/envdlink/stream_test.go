package envdlink

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"testing"
	"testing/synctest"
	"time"
)

func TestStreamWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		a := NewLink(nil)
		defer a.Close(nil)
		opened := make(chan []Stream, 1)
		b := NewLink(&LinkOpt{IsAccepting: true, Handler: func(_ context.Context, request *Request) (*Reply, error) {
			opened <- request.Streams
			return &Reply{}, nil
		}})
		defer b.Close(nil)
		ac, bc := memoryPair()
		aDone, bDone := connectTestLinks(ctx, a, b, ac, bc)
		stdout := a.OpenStream(StreamOpt{Priority: P1, IsResumable: true})
		stdin := a.OpenStream(StreamOpt{Priority: P0, IsResumable: true})
		if _, err := a.Call(ctx, &Request{Method: "open", Streams: []Stream{stdout, stdin}}); err != nil {
			t.Fatal(err)
		}
		peerStreams := <-opened
		_ = ac.Close()
		<-aDone
		<-bDone

		// 1. 离线时一条流恰好能缓存 1 MiB，另一条不受影响。
		body := bytes.Repeat([]byte{0x34, 0x91}, streamWindow/2)
		if n, err := stdout.Write(body); n != len(body) || err != nil {
			t.Fatalf("fill window: n=%d err=%v", n, err)
		}
		extra := []byte("more output")
		written := make(chan error, 1)
		go func() {
			_, err := stdout.Write(extra)
			written <- err
		}()
		if _, err := stdin.Write([]byte("input")); err != nil {
			t.Fatal(err)
		}
		if err := stdin.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		select {
		case <-written:
			t.Fatal("Write exceeded the offline window")
		default:
		}

		// 2. 重连、收到数据并确认不归还窗口；读满 256 KiB 才归还。
		ac, bc = memoryPair()
		connectTestLinks(ctx, a, b, ac, bc)
		input, err := io.ReadAll(peerStreams[1])
		if err != nil || string(input) != "input" {
			t.Fatalf("other stream: %q %v", input, err)
		}
		time.Sleep(ackDelay)
		prefix := make([]byte, creditStep)
		if _, err := io.ReadFull(peerStreams[0], prefix[:len(prefix)-1]); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		select {
		case <-written:
			t.Fatal("ACK or reading less than 256 KiB released a window")
		default:
		}
		if _, err := io.ReadFull(peerStreams[0], prefix[len(prefix)-1:]); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-written:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("window did not reopen")
		}
		if err := stdout.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		rest, err := io.ReadAll(peerStreams[0])
		if err != nil || !bytes.Equal(prefix, body[:len(prefix)]) || !bytes.Equal(rest, append(body[len(prefix):], extra...)) {
			t.Fatalf("stream data after reconnect: bytes=%d err=%v", len(rest), err)
		}
	})
}

func TestStreamNotResumable(t *testing.T) {
	for _, tc := range []struct {
		name            string
		cut             uint64
		body            int
		isOpeningQueued bool
	}{
		{name: "already_open"},
		{name: "opening_request_queued", cut: 1, isOpeningQueued: true},
		{name: "opening_frame_lost", cut: 1},
		{name: "opening_request_incomplete", cut: 2, body: maxChunkSize * 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				a := NewLink(nil)
				defer a.Close(nil)
				opened := make(chan Stream, 1)
				b := NewLink(&LinkOpt{IsAccepting: true, Handler: func(_ context.Context, request *Request) (*Reply, error) {
					if len(request.Streams) != 0 {
						opened <- request.Streams[0]
					}
					return &Reply{}, nil
				}})
				defer b.Close(nil)
				ac, bc := memoryPair()
				var cut <-chan struct{}
				if tc.cut != 0 {
					cut = cutAfterFrame(ac, bc, tc.cut, breakBeforeRead)
				}
				aDone, bDone := connectTestLinks(ctx, a, b, ac, bc)
				if tc.isOpeningQueued {
					startTestCall(ctx, a, &Request{Method: "blocker"})
					<-cut
				}
				s := a.OpenStream(StreamOpt{Priority: P2})
				if _, err := s.Write([]byte("stale frame")); err != nil {
					t.Fatal(err)
				}
				call := startTestCall(ctx, a, &Request{Method: "open", Streams: []Stream{s}, Body: make([]byte, tc.body)})
				if cut == nil {
					if result := waitTestCall(t, ctx, call); result.err != nil {
						t.Fatal(result.err)
					}
				} else {
					select {
					case <-cut:
					case <-ctx.Done():
						t.Fatal("missed opening frame")
					}
					synctest.Wait()
				}
				_ = ac.Close()
				<-aDone
				<-bDone
				if _, err := s.Read(make([]byte, 1)); !errors.Is(err, errDisconnected) {
					t.Fatalf("local stream: %v", err)
				}

				ac, bc = memoryPair()
				var resend bool
				ac.before = func(_ context.Context, packet *memoryPacket) error {
					frame, _, _ := decodeFrame(packet.body)
					if frame.kind == frameData {
						resend = true
					}
					return nil
				}
				connectTestLinks(ctx, a, b, ac, bc)
				if cut != nil {
					if result := waitTestCall(t, ctx, call); result.err != nil {
						t.Fatal(result.err)
					}
				}
				peer := <-opened
				if _, err := peer.Read(make([]byte, 1)); !errors.Is(err, errDisconnected) {
					t.Fatalf("remote stream: %v", err)
				}
				if _, err := peer.Write([]byte("no")); !errors.Is(err, errDisconnected) {
					t.Fatalf("remote stream write: %v", err)
				}
				if _, err := a.Call(ctx, &Request{Method: "next"}); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if resend {
					t.Fatal("nonresumable stream data was retransmitted")
				}
			})
		})
	}
}

func TestLinkClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		handlerStarted, handlerStopped := make(chan struct{}), make(chan error, 1)
		a := NewLink(&LinkOpt{Handler: func(ctx context.Context, _ *Request) (*Reply, error) {
			close(handlerStarted)
			<-ctx.Done()
			handlerStopped <- context.Cause(ctx)
			return nil, ctx.Err()
		}})
		defer a.Close(nil)
		b := NewLink(&LinkOpt{IsAccepting: true, Handler: func(ctx context.Context, _ *Request) (*Reply, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}})
		defer b.Close(nil)
		ac, bc := memoryPair()
		aDone, _ := connectTestLinks(ctx, a, b, ac, bc)
		startTestCall(ctx, b, &Request{Method: "inbound"})
		<-handlerStarted
		call := startTestCall(ctx, a, &Request{Method: "outbound"})
		stream := a.OpenStream(StreamOpt{Priority: P2, IsResumable: true})
		if n, err := stream.Write(make([]byte, streamWindow)); err != nil || n != streamWindow {
			t.Fatalf("fill window: n=%d err=%v", n, err)
		}
		read, write := make(chan error, 1), make(chan error, 1)
		go func() { _, err := stream.Read(make([]byte, 1)); read <- err }()
		go func() { _, err := stream.Write([]byte{1}); write <- err }()
		synctest.Wait()
		cause := errors.New("closing test link")
		a.Close(cause)
		for _, tc := range []struct {
			name string
			err  error
		}{
			{name: "Call", err: (<-call).err},
			{name: "Read", err: <-read},
			{name: "Write", err: <-write},
			{name: "Run", err: <-aDone},
			{name: "Handler", err: <-handlerStopped},
		} {
			if !errors.Is(tc.err, cause) {
				t.Errorf("%s returned %v, want %v", tc.name, tc.err, cause)
			}
		}
	})
}

func TestStreamBlockedWriteEnds(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{name: "close_write_before_attach", want: io.ErrClosedPipe},
		{name: "remote_reset", want: fs.ErrNotExist},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := NewLink(nil)
				defer a.Close(nil)
				stream := a.OpenStream(StreamOpt{IsResumable: true})
				var peer Stream
				if tc.name == "remote_reset" {
					peer = attachTestStream(t, a, stream)
				}
				if _, err := stream.Write(make([]byte, streamWindow)); err != nil {
					t.Fatal(err)
				}
				written := make(chan error, 1)
				go func() { _, err := stream.Write([]byte{1}); written <- err }()
				synctest.Wait()
				if len(written) != 0 {
					t.Fatal("write exceeded the window")
				}
				if peer != nil {
					peer.CloseWithError(tc.want)
				} else if err := stream.CloseWrite(); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				select {
				case err := <-written:
					if !errors.Is(err, tc.want) {
						t.Fatalf("blocked write returned %v, want %v", err, tc.want)
					}
				default:
					t.Fatal("write did not exit")
				}
			})
		})
	}
}

func attachTestStream(t *testing.T, a Link, stream Stream) Stream {
	t.Helper()
	opened := make(chan Stream, 1)
	b := NewLink(&LinkOpt{
		IsAccepting: true,
		Handler: func(_ context.Context, request *Request) (*Reply, error) {
			opened <- request.Streams[0]
			return &Reply{}, nil
		},
	})
	t.Cleanup(func() { b.Close(nil) })
	ac, bc := memoryPair()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	t.Cleanup(cancel)
	connectTestLinks(ctx, a, b, ac, bc)
	if _, err := a.Call(ctx, &Request{Method: "open", Streams: []Stream{stream}}); err != nil {
		t.Fatal(err)
	}
	return <-opened
}

func TestStreamCreditReplay(t *testing.T) {
	for _, phase := range []string{breakBeforeWrite, breakBeforeRead, breakBeforeAck} {
		t.Run(phase, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := NewLink(nil)
				defer a.Close(nil)
				opened := make(chan Stream, 1)
				b := NewLink(&LinkOpt{
					IsAccepting: true,
					Handler: func(_ context.Context, request *Request) (*Reply, error) {
						opened <- request.Streams[0]
						return &Reply{}, nil
					},
				})
				defer b.Close(nil)
				stream := a.OpenStream(StreamOpt{IsResumable: true})
				ac, bc := memoryPair()
				cut := cutAfterFrame(bc, ac, 2, phase)
				aDone, bDone := connectTestLinks(t.Context(), a, b, ac, bc)
				if _, err := a.Call(t.Context(), &Request{Method: "open", Streams: []Stream{stream}}); err != nil {
					t.Fatal(err)
				}
				peer := <-opened
				if _, err := stream.Write(make([]byte, streamWindow)); err != nil {
					t.Fatal(err)
				}
				// 1. 只读走一份额度，在指定的归还阶段断线。
				if _, err := io.ReadFull(peer, make([]byte, creditStep)); err != nil {
					t.Fatal(err)
				}
				<-cut
				synctest.Wait()
				received := a.GetReceived()
				_ = ac.Close()
				<-aDone
				<-bDone

				// 2. 重连只恢复一份额度，已收到的归还帧即使再到也不能加第二次。
				ac, bc = memoryPair()
				if phase == breakBeforeAck {
					aDone = runTestConn(t.Context(), a, ac, b.GetReceived())
					bDone = runTestConn(t.Context(), b, bc, received-1)
				} else {
					aDone, bDone = connectTestLinks(t.Context(), a, b, ac, bc)
				}
				written := make(chan error, 1)
				go func() { _, err := stream.Write(make([]byte, creditStep)); written <- err }()
				synctest.Wait()
				select {
				case err := <-written:
					if err != nil {
						t.Fatal(err)
					}
				default:
					t.Fatal("window credit was not restored")
				}
				go func() { _, err := stream.Write([]byte{1}); written <- err }()
				synctest.Wait()
				select {
				case err := <-written:
					t.Fatalf("window allowed an extra byte: %v", err)
				case err := <-aDone:
					t.Fatalf("writer disconnected: %v", err)
				case err := <-bDone:
					t.Fatalf("reader disconnected: %v", err)
				default:
				}
			})
		})
	}
}

type blockingStreamError struct{ entered, release chan struct{} }

func (e *blockingStreamError) Error() string {
	close(e.entered)
	<-e.release
	return "stream stopped"
}

func TestStreamCloseErrorOutsideLock(t *testing.T) {
	for _, isAttached := range []bool{false, true} {
		t.Run(fmt.Sprint(isAttached), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				link := NewLink(nil)
				defer link.Close(nil)
				stream := link.OpenStream(StreamOpt{IsResumable: true})
				var peer Stream
				if isAttached {
					peer = attachTestStream(t, link, stream)
				}
				cause := &blockingStreamError{
					entered: make(chan struct{}),
					release: make(chan struct{}),
				}
				closed := make(chan struct{})
				go func() { stream.CloseWithError(cause); close(closed) }()
				synctest.Wait()
				select {
				case <-cause.entered:
				default:
					t.Fatal("stream close did not encode the error")
				}
				queried := make(chan struct{})
				go func() { link.GetReceived(); close(queried) }()
				synctest.Wait()
				select {
				case <-queried:
				default:
					t.Error("external Error method blocked the Link")
				}
				close(cause.release)
				<-closed
				if !isAttached {
					peer = attachTestStream(t, link, stream)
				}
				var remote *RemoteError
				if _, err := peer.Read(make([]byte, 1)); !errors.As(err, &remote) || remote.Message != "stream stopped" {
					t.Fatalf("remote error = %v", err)
				}
			})
		})
	}
}

func TestStreamSmallWrites(t *testing.T) {
	allocs := testing.AllocsPerRun(1, func() {
		link := NewLink(nil)
		defer link.Close(nil)
		stream := link.OpenStream(StreamOpt{IsResumable: true})
		byteToWrite := []byte{1}
		for range 32 << 10 {
			if _, err := stream.Write(byteToWrite); err != nil {
				t.Fatal(err)
			}
		}
	})
	if allocs > 128 {
		t.Errorf("32 KiB in one-byte writes allocated %.0f objects", allocs)
	}
	synctest.Test(t, func(t *testing.T) {
		link := NewLink(nil)
		defer link.Close(nil)
		stream := link.OpenStream(StreamOpt{IsResumable: true})
		want := make([]byte, maxChunkSize+1)
		for i := range want {
			want[i] = byte(i)
			if _, err := stream.Write(want[i : i+1]); err != nil {
				t.Fatal(err)
			}
		}
		if err := stream.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		peer := attachTestStream(t, link, stream)
		got, err := io.ReadAll(peer)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("merged %d of %d bytes, err=%v", len(got), len(want), err)
		}
	})
}

// TestStreamResetContextOnLinkEnd 验证底层断线与 Link 关闭都会通知应当结束的流。
func TestStreamResetContextOnLinkEnd(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		resumable, disconnect bool
		want                  error
	}{
		{"link closed", true, false, context.Canceled},
		{"volatile stream disconnected", false, true, context.Canceled},
		{"resumable stream disconnected", true, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := NewLink(nil)
			defer l.Close(nil)
			s := l.OpenStream(StreamOpt{IsResumable: tc.resumable})
			ctx := s.GetResetContext()
			if tc.disconnect {
				l.mu.Lock()
				_, cancel := context.WithCancelCause(t.Context())
				conn := &linkConnection{cancel: cancel}
				l.connection = conn
				l.disconnect(conn, io.EOF)
				l.mu.Unlock()
			} else {
				l.Close(nil)
			}
			if !errors.Is(ctx.Err(), tc.want) {
				t.Fatalf("reset context error = %v, want %v", ctx.Err(), tc.want)
			}
		})
	}
}
