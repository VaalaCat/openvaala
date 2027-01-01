package runtimeserver

import (
	"bytes"
	"context"
	"io"
	"testing"
	"testing/synctest"

	"github.com/VaalaCat/openvaala/internal/desktopwire"

	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/stretchr/testify/require"
)

func TestDesktopHostOutdated(t *testing.T) {
	for _, tc := range []struct {
		name, serve, envd string
		outdated          bool
	}{
		{"same", "v0.11.6", "v0.11.6", false},
		{"app at minimum", "v0.11.6", "0.11.6", false},
		{"older app", "v0.11.6", "0.11.5", true},
		{"newer app", "v0.11.6", "0.12.0", false},
		{"minimum with newer serve", "v0.12.0", "v0.11.6", false},
		{"newer than serve", "v0.11.6", "v0.11.10", false},
		{"older than minimum", "v0.12.0", "v0.11.5", true},
		{"minimum prerelease", "v0.11.6", "v0.11.6-rc.1", true},
		{"missing version on release serve", "v0.11.6", "", true},
		{"missing version on development serve", "dev", "", false},
		{"unknown", "v0.11.6", "unknown", false},
		{"development envd", "v0.11.6", "v0.0.0", false},
		{"pseudo-version", "v0.11.6", "v0.0.0-20261224000000-abcdef123456", false},
		{"dirty", "v0.11.6", "v0.11.5+dirty", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.outdated, isDesktopHostOutdated(tc.serve, tc.envd))
		})
	}
}

// TestDesktopStreamIO 检查桌面流保序、分段和取消时的读写行为。
func TestDesktopStreamIO(t *testing.T) {
	const chunkSize = runtimeprotocol.MaxDesktopStreamPayload
	const streamID = 17
	for _, size := range []int{1, 7, chunkSize} {
		t.Run(map[int]string{1: "一字节", 7: "七字节", chunkSize: "满段"}[size], func(t *testing.T) {
			stream := newDesktopStream(t.Context(), streamID, nil)
			defer stream.Close()
			require.Equal(t, 64, cap(stream.inbound))
			// 1. 投递两段，再用小缓冲交替跨越两段的边界。
			payload := bytes.Repeat([]byte{0x31}, size)
			tail := []byte{0x32, 0x33}
			stream.deliver(payload)
			stream.deliver(tail)
			read := make([]byte, 0, len(payload)+len(tail))
			var buf [3]byte
			for len(read) < cap(read) {
				n, err := io.ReadFull(stream, buf[:min(len(buf), cap(read)-len(read))])
				require.NoError(t, err)
				read = append(read, buf[:n]...)
			}
			require.True(t, bytes.Equal(append(payload, tail...), read))
		})
	}

	t.Run("写入分为三段", func(t *testing.T) {
		// 1. 发送两整段和一字节，验证每段的长度、顺序和独立载荷。
		outgoing := make(chan outgoingFrame, 4)
		stream := newDesktopStream(t.Context(), streamID, outgoing)
		defer stream.Close()
		payload := bytes.Repeat([]byte{1, 2}, chunkSize)
		payload[chunkSize] = 3
		payload = append(payload, 4)
		want := bytes.Clone(payload)
		n, err := stream.Write(payload)
		require.NoError(t, err)
		require.Equal(t, len(payload), n)
		clear(payload)
		require.Len(t, outgoing, 3)
		for _, length := range []int{chunkSize, chunkSize, 1} {
			frame, err := runtimeprotocol.DecodeMuxFrame((<-outgoing).payload)
			require.NoError(t, err)
			require.Equal(t, uint32(streamID), frame.StreamID)
			require.Len(t, frame.Payload, length)
			require.True(t, bytes.Equal(want[:length], frame.Payload))
			want = want[length:]
		}
	})

	for _, end := range []string{"关闭流", "关闭连接", "上行队列满取消流"} {
		t.Run(end, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				connectionCtx, cancelConnection := context.WithCancel(t.Context())
				defer cancelConnection()
				outgoing := make(chan outgoingFrame, 4)
				stream := newDesktopStream(connectionCtx, streamID, outgoing)
				defer stream.Close()
				reader := io.Reader(stream)
				writer := io.Writer(stream)
				closer := io.Closer(stream)
				// 1. 阻塞等待读入，并写到 P2 已满后的下一段。
				readDone := make(chan error, 1)
				writeDone := make(chan error, 1)
				var written int
				go func() { _, err := reader.Read(make([]byte, 1)); readDone <- err }()
				go func() {
					var err error
					written, err = writer.Write(make([]byte, 4*chunkSize+1))
					writeDone <- err
				}()
				synctest.Wait()
				require.Empty(t, readDone)
				require.Empty(t, writeDone)
				require.Len(t, outgoing, 4)

				// 2. 取消时不等读写方或 writer 收尾，并返回已经入队的字节数。
				cause := error(context.Canceled)
				switch end {
				case "关闭流":
					require.NoError(t, closer.Close())
					require.NoError(t, connectionCtx.Err())
				case "关闭连接":
					cancelConnection()
				case "上行队列满取消流":
					// 先完成正在等待读取的任务，再填满队列。
					stream.deliver([]byte{1})
					require.NoError(t, <-readDone)
					for range desktopStreamInboundCapacity + 1 {
						stream.deliver([]byte{1})
					}
					cause = context.Cause(stream.ctx)
					var failure *desktopwire.DesktopError
					require.ErrorAs(t, cause, &failure)
					require.Equal(t, desktopwire.DesktopErrorConnectionLost, failure.Code)
					require.NoError(t, connectionCtx.Err())
					_, err := reader.Read(make([]byte, 1))
					readDone <- err
				}
				require.ErrorIs(t, <-readDone, cause)
				require.ErrorIs(t, <-writeDone, cause)
				require.Equal(t, 4*chunkSize, written)
			})
		})
	}

	t.Run("小图连接下线后的回执不归还额度", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx := t.Context()
			connectionCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			p := desktopwire.NewPreviewSender(ctx)
			lane := p.NewConnection(connectionCtx, func([]byte) bool { return true })
			done := make(chan error, 1)
			go func() { done <- lane.Run() }()
			delta, connected, err := p.TakeSendCredits(ctx)
			require.NoError(t, err)
			require.Equal(t, 2, delta)
			require.True(t, connected)
			require.True(t, p.TrySend([]byte{1}))
			cancel()
			require.ErrorIs(t, <-done, context.Canceled)
			lane.Acknowledge()
			delta, connected, err = p.TakeSendCredits(ctx)
			require.NoError(t, err)
			require.Equal(t, -1, delta)
			require.False(t, connected)
		})
	})
}
