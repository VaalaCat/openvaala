package desktopwire

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
)

// TestPreviewLaneReconnectCredit 检查 envd 的回执丢失不会让它透支 App 的额度。
func TestPreviewLaneReconnectCredit(t *testing.T) {
	for _, tc := range []struct {
		name     string
		received int
	}{{"ack lost", 2}, {"image lost", 1}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, closeDesktop := context.WithCancel(t.Context())
				defer closeDesktop()
				app := NewPreviewSender(ctx)
				appFrames := make(chan []byte, PreviewInFlight)
				appLane := app.NewConnection(ctx, func(data []byte) bool { appFrames <- data; return true })
				go appLane.Run()
				envd := NewForwardingPreviewSender(ctx)
				transferCredits := func() {
					delta, connected, err := app.TakeSendCredits(ctx)
					require.NoError(t, err)
					envd.AddRemoteCredits(delta, connected)
				}
				transferCredits()
				laneCtx, disconnect := context.WithCancel(ctx)
				old := envd.NewConnection(laneCtx, func([]byte) bool { return true })
				done := make(chan error, 1)
				go func() { done <- old.Run() }()
				synctest.Wait()
				credits, _, err := envd.TakeSendCredits(ctx)
				require.NoError(t, err)
				require.Equal(t, 2, credits)
				for i := range 2 {
					envd.ForwardPreview([]byte{byte(i + 1)})
					if i < tc.received {
						app.ForwardPreview([]byte{byte(i + 1)})
					}
				}
				disconnect()
				require.ErrorIs(t, <-done, context.Canceled)
				fresh := envd.NewConnection(ctx, func(data []byte) bool { app.ForwardPreview(data); return true })
				go fresh.Run()
				synctest.Wait()
				delta, _, err := envd.TakeSendCredits(ctx)
				require.NoError(t, err)
				require.Zero(t, delta, "reconnecting cannot unilaterally refund an unacknowledged preview")

				// 2. 用 serve 的累计数结算；真丢的图可以重用额度，已收到的不能。
				require.True(t, envd.ReconcileRemoteCredits(2, uint64(tc.received)))
				delta, _, err = envd.TakeSendCredits(ctx)
				require.NoError(t, err)
				require.Equal(t, 2-tc.received, delta)
				if delta != 0 {
					envd.ForwardPreview([]byte{3})
				}
				require.Len(t, appFrames, 2)
				<-appFrames
				appLane.Acknowledge()
				transferCredits()
				delta, _, err = envd.TakeSendCredits(ctx)
				require.NoError(t, err)
				require.Equal(t, 1, delta)
				envd.ForwardPreview([]byte{4})
				<-appFrames
				require.Equal(t, []byte{4}, <-appFrames)
			})
		})
	}
}
