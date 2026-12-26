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
	o.MinWidth, o.MinHeight = desktopMinSize, desktopMinSize
	d.windowPinSupported = platformSupportsWindowPin()
	o.AlwaysOnTop = d.windowPinSupported && d.preferences.WindowPinned
	kit.ConfigureWorkspaceTitleBar(o)
}
func (d *Desktop) startLocalRuntime(ctx context.Context) (runtimeEndpoint, error) {
	opt := d.opt.RuntimeServerStart
	conn, err := cli.EnsureRuntimeServer(ctx, &cli.RuntimeServerStartOpt{Config: opt.Config, Executable: opt.Executable, ConfigFlags: opt.ConfigFlags})
	return runtimeEndpoint{URL: conn.URL, Token: conn.Token, ServerID: conn.ServerID}, err
}
func (d *Desktop) registerPlatformLifecycle(w *mygo.Window) {
	w.OnResize(func() {
		width, height := w.Size()
		if width > 0 && height > 0 {
			d.preferences.Width, d.preferences.Height = max(desktopMinSize, width), max(desktopMinSize, height)
		}
	})
	mygo.App.OnSecondInstance(func(_ []string, _ string) { w.Restore(); w.Show(); w.Focus() })
}
