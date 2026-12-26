package app

import (
	"errors"
	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"net/url"
	"strings"
)

// webViewTitleBar 是网页需为宿主窗口控件预留的尺寸，单位为窗口逻辑点。
type webViewTitleBar struct {
	Height     float64 `json:"height"`
	InsetLeft  float64 `json:"insetLeft"`
	InsetRight float64 `json:"insetRight"`
}

// watchWebViewTitleBar 将宿主窗口的标题栏尺寸同步到网页状态。
func (d *Desktop) watchWebViewTitleBar(publish func()) {
	// 1. 桌面按窗口逻辑点推送，原生阅读区的缩放不改变网页留白。
	if d.isMobile() {
		return
	}
	c := ui.Current()
	bar := c.TitleBar()
	ui.Watch(bar.Get, func(b, _ ui.TitleBar) {
		zoom := c.Zoom()
		titleBar := webViewTitleBar{float64(b.Height * zoom), float64(b.Left * zoom), float64(b.Right * zoom)}
		if d.webViewTitleBar != nil && *d.webViewTitleBar == titleBar {
			return
		}
		d.webViewTitleBar = &titleBar
		publish()
	})
}

func (d *Desktop) isMobile() bool {
	if d.mobilePlatform != nil {
		return *d.mobilePlatform
	}
	return isMobilePlatform()
}

// isTouchPlatform 当前设备是否使用触控交互？
func (d *Desktop) isTouchPlatform() bool { return d.isMobile() }

// switchUIMode 先准备新页面，失败时保留原生界面。
func (d *Desktop) switchUIMode(mode UIMode) error {
	if mode == UIModeWebView {
		d.rememberNativeConversation()
	}
	if mode == UIModeWebView && d.embeddedWebView == nil {
		if err := d.createWebview(); err != nil {
			d.preferences.UIMode = UIModeNative
			d.uiMode.Set(UIModeNative)
			d.windowHidden = d.suspended
			d.visibilityChanged.Notify()
			return err
		}
	}
	d.setUIMode(mode)
	if mode == UIModeNative {
		d.restoreAppConversation()
	}
	return nil
}

// setUIMode 切换渲染方式和菜单，保留原生界面的编辑现场。
func (d *Desktop) setUIMode(mode UIMode) {
	d.preferences.UIMode = mode
	d.uiMode.Set(mode)
	d.windowHidden = d.suspended || mode == UIModeWebView
	d.visibilityChanged.Notify()
	d.installMenu()
}
func (d *Desktop) restoreAppConversation() {
	if !d.restoreConversation || d.preferences.UIMode != UIModeNative || d.serverConnection == nil || d.serverConnection.client == nil || d.preferences.ActiveConversationServer != d.serverConnection.profileID {
		return
	}
	d.restoreConversation = false
	id := defs.ConversationID(d.preferences.ActiveConversationID)
	if d.workspace.record.ID != id {
		d.navigate("")
		d.openConversation(id, "")
	}
}
func (d *Desktop) createWebview() error {
	window, ok := d.window.(*mygo.Window)
	if !ok || !mygo.WebViewAvailable() {
		return errors.New("WebView unavailable")
	}
	if d.webviewProxy == nil {
		d.webviewProxy = newWebviewProxy()
	}
	if d.webviewProxy.assets == nil {
		return errors.New("WebUI assets unavailable")
	}
	origin, err := d.webviewProxy.EnsureRunning(d.ctx)
	if err != nil {
		return err
	}
	d.refreshProxyProfiles()
	view, err := window.NewWebView(mygo.WebViewOptions{URL: origin + "/web/v1/", Page: mygo.PageOptions{TrustedOrigins: []string{origin}}})
	if err != nil {
		return err
	}
	d.embeddedWebView = view
	d.webviewChanged.Notify()
	return nil
}
func (d *Desktop) restoreWebview() {
	old := d.webviewProxy.origin.Load()
	origin, err := d.webviewProxy.EnsureRunning(d.ctx)
	if err != nil {
		d.showFailure(err)
		return
	}
	if old != origin && d.embeddedWebView != nil {
		d.embeddedWebView.Destroy()
		d.embeddedWebView = nil
		if d.preferences.UIMode == UIModeWebView {
			d.uiMode.Set(UIModeNative)
			if err := d.switchUIMode(UIModeWebView); err != nil {
				d.showFailure(err)
			}
		}
	}
	d.publishAppState()
}

// isAppPage 只向宿主入口发送档案，代理响应及外部页面不接收。
func (d *Desktop) isAppPage(page *mygo.Page) bool {
	if page == nil || d.embeddedWebView == nil || page != d.embeddedWebView.Page() {
		return false
	}
	u, err := url.Parse(page.URL())
	return err == nil && u.Scheme+"://"+u.Host == d.webviewProxy.origin.Load() && (u.Path == "/" || strings.HasPrefix(u.Path, "/web/v1/"))
}

// rememberNativeConversation 在切换界面或保存应用时记录前台工作区，不覆盖待恢复的网页位置。
func (d *Desktop) rememberNativeConversation() {
	if d.preferences.UIMode != UIModeNative || d.restoreConversation || d.workspace == nil || d.workspace.server == nil || d.workspace.server.profileID == "" || d.opening != nil {
		return
	}
	d.preferences.ActiveConversationServer = d.workspace.server.profileID
	d.preferences.ActiveConversationID = string(d.workspace.record.ID)
}
