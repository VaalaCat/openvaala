//go:build !ios && !android

package app

import (
	"context"
	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/cli"
)

func isMobilePlatform() bool            { return false }
func acquirePlatformInstanceLock() bool { return mygo.App.RequestSingleInstanceLock() }
func (d *Desktop) configurePlatformWindow(o *mygo.WindowOptions) {
	o.Width, o.Height = d.preferences.Width, d.preferences.Height
	o.MinWidth, o.MinHeight = 640, 480
	kit.ConfigureWorkspaceTitleBar(o)
}
func (d *Desktop) startLocalRuntime(ctx context.Context) (runtimeEndpoint, error) {
	opt := d.opt.RuntimeServerStart
	conn, err := cli.EnsureRuntimeServer(ctx, &cli.RuntimeServerStartOpt{Config: opt.Config, Executable: opt.Executable, ConfigFlags: opt.ConfigFlags})
	return runtimeEndpoint{URL: conn.URL, Token: conn.Token, ServerID: conn.ServerID}, err
}
func (d *Desktop) registerPlatformLifecycle(w *mygo.Window) {
	w.OnResize(func() { d.preferences.Width, d.preferences.Height = w.Size() })
	mygo.App.OnSecondInstance(func(_ []string, _ string) { w.Restore(); w.Show(); w.Focus() })
}
