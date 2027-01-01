//go:build ios || android

package app

import (
	"context"
	"encoding/json"
	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/openvaala/internal/localruntime"
	"path/filepath"
)

func isMobilePlatform() bool                                   { return true }
func acquirePlatformInstanceLock() bool                        { return true }
func (d *Desktop) configurePlatformWindow(*mygo.WindowOptions) {}

// startLocalRuntime 在应用沙箱内启动本机服务，生命周期不跟随单次连接。
func (d *Desktop) startLocalRuntime(ctx context.Context) (runtimeEndpoint, error) {
	var endpoint runtimeEndpoint
	if err := ctx.Err(); err != nil {
		return endpoint, err
	}
	l := d.localRuntime.Load()
	if l == nil {
		dir, err := mygo.App.Path(mygo.PathUserData)
		if err != nil {
			return endpoint, err
		}
		l, err = localruntime.StartLocalRuntime(d.ctx, localruntime.LocalRuntimeOpt{ConfigDir: filepath.Join(dir, "config"), DataDir: filepath.Join(dir, "data"), DisableLocalExec: true})
		if err != nil {
			return endpoint, err
		}
		d.localRuntime.Store(l)
	}
	endpoint.URL, endpoint.Token = l.GetEndpoint()
	return endpoint, nil
}

// registerPlatformLifecycle 在系统收回页面或网络后恢复同一份工作区。
func (d *Desktop) registerPlatformLifecycle(w *mygo.Window) {
	mygo.Power.OnSuspend(func() {
		d.suspended = true
		d.windowHidden = true
		d.syncBrowserVisibility()
		d.syncRemoteDesktopVisibility()
		d.publishAppState()
		d.savePreferencesWithToast()
	})
	mygo.Power.OnResume(func() {
		w.Update(func() {
			d.suspended = false
			d.windowHidden = d.preferences.UIMode == UIModeWebView
			d.visibilityChanged.Notify()
			if l := d.localRuntime.Load(); l != nil {
				old, _ := l.GetEndpoint()
				endpoint, err := l.EnsureListener(d.ctx)
				if err != nil {
					d.showFailure(err)
				} else if endpoint != old {
					if s := d.serverConnections[localServerID]; s != nil {
						s.cancel()
						d.retiringConnections = append(d.retiringConnections, s.done)
						delete(d.serverConnections, localServerID)
						d.updateServerConnections()
					}
				}
			}
			if d.webviewProxy != nil {
				d.restoreWebview()
			}
			for _, server := range d.serverConnections {
				if server.client != nil && !server.clientStopped {
					d.connect(server)
				}
			}
		})
	})
	mygo.App.OnSaveState(func() []byte {
		d.savePreferencesWithToast()
		data, _ := json.Marshal([]string{d.preferences.ActiveServer, d.preferences.ActiveConversationID})
		return data
	})
	mygo.App.OnMemoryWarning(func() {
		w.Update(func() {
			clear(d.images)
			if d.preferences.UIMode == UIModeNative && d.embeddedWebView != nil {
				d.embeddedWebView.Destroy()
				d.embeddedWebView = nil
			}
			if d.browserWorkspace != nil || d.remoteDesktopWorkspace != nil {
				d.windowHidden = true
				d.syncBrowserVisibility()
				d.syncRemoteDesktopVisibility()
				d.windowHidden = d.suspended || d.preferences.UIMode == UIModeWebView
				d.visibilityChanged.Notify()
			}
		})
	})
}
