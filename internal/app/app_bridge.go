package app

import (
	"context"
	"encoding/base64"
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/VaalaCat/mygo"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
)

// AppServer 提供给宿主页的档案不包含访问令牌。
type AppServer struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	URL       string `json:"url"`
	ProxyBase string `json:"proxyBase"`
	PublicKey string `json:"publicKey,omitempty"`
	NodeAddr  string `json:"nodeAddr,omitempty"`
	Hidden    bool   `json:"hidden,omitempty"`
	IsLocal   bool   `json:"isLocal,omitempty"`
}

// AppServerInput 只在用户更换凭据时携带令牌。
type AppServerInput struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	URL       string `json:"url"`
	Token     string `json:"token,omitempty"`
	PublicKey string `json:"publicKey,omitempty"`
	NodeAddr  string `json:"nodeAddr,omitempty"`
	Hidden    bool   `json:"hidden,omitempty"`
	IsLocal   bool   `json:"isLocal,omitempty"`
}

// AppBootstrap 是两种界面共用的设置和当前阅读位置。
type AppBootstrap struct {
	Platform         string           `json:"platform"`
	UIMode           UIMode           `json:"uiMode"`
	Language         string           `json:"language"`
	Theme            string           `json:"theme"`
	LinkOpenBehavior string           `json:"linkOpenBehavior"`
	ActiveServerID   string           `json:"activeServerId"`
	ActiveConvID     string           `json:"activeConversationId,omitempty"`
	Servers          []AppServer      `json:"servers"`
	TitleBar         *webViewTitleBar `json:"titleBar,omitempty"`
	WebViewHidden    bool             `json:"webViewHidden,omitempty"`
}

// AppPreferencePatch 只提交改动的偏好。
type AppPreferencePatch struct {
	UIMode           *UIMode `json:"uiMode,omitempty"`
	Language         *string `json:"language,omitempty"`
	Theme            *string `json:"theme,omitempty"`
	LinkOpenBehavior *string `json:"linkOpenBehavior,omitempty"`
}

// appBridge 将网页调用串行交回窗口线程。
type appBridge struct{ d *Desktop }

func (b *appBridge) call(ctx context.Context, fn func() error) error {
	page := mygo.CallerPage(ctx)
	if page == nil {
		return errors.New("missing app page")
	}
	done := make(chan error, 1)
	b.d.window.Update(func() {
		if ctx.Err() != nil || !b.d.isAppPage(page) {
			done <- errors.New("invalid app page")
			return
		}
		done <- fn()
	})
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-b.d.ctx.Done():
		return b.d.ctx.Err()
	}
}

// GetBootstrap 返回调用页所属的应用状态。
func (b *appBridge) GetBootstrap(ctx context.Context) (AppBootstrap, error) {
	var result AppBootstrap
	err := b.call(ctx, func() error { result = b.d.appBootstrap(); return nil })
	if err != nil {
		return AppBootstrap{}, err
	}
	return result, nil
}

// GetThisComputer 返回本机在指定服务器上的连接开关，不返回连接凭据。
func (b *appBridge) GetThisComputer(ctx context.Context, serverID string) (ThisComputerState, error) {
	var state ThisComputerState
	err := b.call(ctx, func() error { state = b.d.getThisComputer(serverID); return nil })
	return state, err
}

// ConnectThisComputer 在已选服务器上启用本机连接。
func (b *appBridge) ConnectThisComputer(ctx context.Context, serverID, executorID string) error {
	done := make(chan error, 1)
	if err := b.call(ctx, func() error {
		b.d.connectThisComputer(ctx, serverID, executorID, func(err error) { done <- err })
		return nil
	}); err != nil {
		return err
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-b.d.ctx.Done():
		return b.d.ctx.Err()
	}
}

// DisconnectThisComputer 关闭指定服务器上的本机连接。
func (b *appBridge) DisconnectThisComputer(ctx context.Context, serverID string) error {
	return b.call(ctx, func() error { return b.d.disconnectThisComputer(serverID) })
}

// SetThisComputerAutoStart 修改 App 登录时启动的系统设置。
func (b *appBridge) SetThisComputerAutoStart(ctx context.Context, enabled bool) error {
	return b.call(ctx, func() error { return b.d.setThisComputerAutoStart(enabled) })
}

// SaveServers 替换完整的远端档案列表。
func (b *appBridge) SaveServers(ctx context.Context, activeServerID string, servers []AppServerInput) error {
	return b.call(ctx, func() error { return b.d.saveAppServers(activeServerID, servers) })
}

// SetPreference 同步语言、外观及当前界面。
func (b *appBridge) SetPreference(ctx context.Context, patch AppPreferencePatch) error {
	return b.call(ctx, func() error {
		d := b.d
		p := &d.preferences
		if patch.Language != nil && !slices.Contains([]string{"zh-CN", "en"}, *patch.Language) || patch.Theme != nil && !slices.Contains([]string{"system", "light", "dark"}, *patch.Theme) || patch.LinkOpenBehavior != nil && !slices.Contains([]string{"system", "workspace", "ask"}, *patch.LinkOpenBehavior) || patch.UIMode != nil && *patch.UIMode != UIModeNative && *patch.UIMode != UIModeWebView {
			return errors.New("invalid app preference")
		}
		if patch.UIMode != nil {
			if err := d.switchUIMode(*patch.UIMode); err != nil {
				return err
			}
		}
		if patch.Language != nil {
			p.Language = *patch.Language
			d.installMenu()
		}
		if patch.Theme != nil {
			p.Theme = *patch.Theme
		}
		if patch.LinkOpenBehavior != nil {
			p.LinkOpenBehavior = *patch.LinkOpenBehavior
		}
		d.appearanceChanged.Notify()
		d.settingsChanged.Notify()
		return d.savePreferences()
	})
}

// SetActiveConversation 保存当前网页位置，切回原生界面时恢复。
func (b *appBridge) SetActiveConversation(ctx context.Context, serverID, conversationID string) error {
	return b.call(ctx, func() error {
		d := b.d
		target, _ := d.getActiveServerTarget()
		if target.ID != serverID || d.preferences.UIMode != UIModeWebView {
			return errors.New("inactive server")
		}
		d.preferences.ActiveConversationID = conversationID
		d.preferences.ActiveConversationServer = serverID
		d.restoreConversation = true
		return d.savePreferences()
	})
}
func (d *Desktop) appBootstrap() AppBootstrap {
	p := &d.preferences
	target, _ := d.getActiveServerTarget()
	state := AppBootstrap{Platform: "desktop", UIMode: p.UIMode, Language: p.Language, Theme: p.Theme, LinkOpenBehavior: p.LinkOpenBehavior, ActiveServerID: target.ID, TitleBar: d.webViewTitleBar}
	if window, ok := d.window.(*mygo.Window); ok {
		state.WebViewHidden = p.UIMode != UIModeWebView || d.suspended || d.screenLocked || !window.IsVisible() || window.IsMinimized()
	}
	if d.isMobile() {
		state.Platform = "mobile"
	}
	if p.ActiveConversationServer == target.ID {
		state.ActiveConvID = p.ActiveConversationID
	}
	for _, profile := range d.getServerProfiles() {
		s := AppServer{ID: profile.ID, Name: profile.Name, ProxyBase: d.webviewProxy.proxyBase(profile.ID), Hidden: slices.Contains(p.HiddenServers, profile.ID), IsLocal: profile.ID == localServerID}
		if profile.NodeAddr != nil {
			s.NodeAddr = *profile.NodeAddr
		}
		if s.IsLocal {
			s.URL = "ws://127.0.0.1/api/v1/openvaala"
		} else if input, err := parseRemoteServerInput(profile.URL, ""); err == nil {
			s.URL = input.URL
			if input.WorldTarget != nil {
				s.PublicKey = base64.StdEncoding.EncodeToString(input.WorldTarget.PublicKey)
			} else if u, err := url.Parse(input.URL); err == nil && u.User != nil {
				u.User = nil
				s.URL = u.String()
			}
		}
		state.Servers = append(state.Servers, s)
	}
	return state
}
func (d *Desktop) refreshProxyProfiles() {
	profiles := d.getServerProfiles()
	if s := d.serverConnections[localServerID]; s != nil {
		profiles[0].URL, profiles[0].Token = s.connectedServer.URL, s.connectedServer.Token
	}
	d.webviewProxy.setProfiles(profiles)
}
func (d *Desktop) publishAppState() {
	if d.webviewProxy == nil || d.closed {
		return
	}
	d.refreshProxyProfiles()
	if d.embeddedWebView != nil && d.isAppPage(d.embeddedWebView.Page()) {
		_ = d.appState.EmitPage(d.embeddedWebView.Page(), d.appBootstrap())
	}
}
func (d *Desktop) saveAppServers(active string, servers []AppServerInput) error {
	existing := map[string]remoteServer{}
	for _, s := range d.getServerProfiles() {
		existing[s.ID] = s
	}
	seen := map[string]bool{}
	var profiles []remoteServer
	var hidden []string
	for _, s := range servers {
		if s.ID == "" || s.ID == "." || s.ID == ".." || strings.ContainsAny(s.ID, "/\\?#") || seen[s.ID] {
			return errors.New("invalid server id")
		}
		seen[s.ID] = true
		if s.Hidden && s.ID != active {
			hidden = append(hidden, s.ID)
		}
		if s.ID == localServerID {
			continue
		}
		if s.ID == "startup-remote" || s.ID == "config-remote" {
			if existing[s.ID].ID == "" {
				return errors.New("unknown startup profile")
			}
			continue
		}
		if s.IsLocal {
			return errors.New("invalid local profile")
		}
		// 网页以空地址回传无法公开的旧档案，按原 ID 保留宿主记录。
		old, found := existing[s.ID]
		if found && s.URL == "" && s.Token == "" && s.Name == old.Name {
			if _, err := parseRemoteServerInput(old.URL, ""); err != nil {
				profiles = append(profiles, old)
				continue
			}
		}
		input, err := parseAppServer(s, old)
		if err != nil {
			return err
		}
		profile := remoteServer{ID: s.ID, URL: input.URL, Token: input.Token, Name: s.Name}
		if s.NodeAddr != "" {
			profile.NodeAddr = new(s.NodeAddr)
		}
		profiles = append(profiles, profile)
	}
	if active != localServerID && !seen[active] {
		return errors.New("unknown active server")
	}
	for _, old := range d.preferences.RemoteServers {
		if !slices.ContainsFunc(profiles, func(profile remoteServer) bool { return profile.ID == old.ID && profile.URL == old.URL }) {
			d.forgetThisComputer(old.ID)
		}
	}
	d.preferences.RemoteServers = profiles
	d.preferences.HiddenServers = hidden
	d.setServerProfile(active)
	if d.window != nil {
		d.updateServerConnections()
	}
	return d.savePreferences()
}

// AppServerTestResult 区分访问令牌被拒与网络、协议错误。
type AppServerTestResult struct {
	OK        bool   `json:"ok"`
	AuthError bool   `json:"authError,omitempty"`
	Error     string `json:"error,omitempty"`
}

// TestServer 在宿主页确认目标后离开窗口线程进行临时握手，不保存表单。
func (b *appBridge) TestServer(ctx context.Context, input AppServerInput) (AppServerTestResult, error) {
	var target remoteServerInput
	var targetErr error
	err := b.call(ctx, func() error { target, targetErr = b.d.appTestTarget(input); return nil })
	if err != nil {
		return AppServerTestResult{}, err
	}
	if targetErr != nil {
		return AppServerTestResult{Error: targetErr.Error()}, nil
	}
	return probeAppServer(ctx, target), nil
}

// appTestTarget 本机只取已启动服务的实际地址，不接受网页指定的本机凭据。
func (d *Desktop) appTestTarget(input AppServerInput) (remoteServerInput, error) {
	if input.IsLocal || input.ID == localServerID {
		server := d.serverConnections[localServerID]
		if server == nil || server.connectedServer.URL == "" {
			return remoteServerInput{}, errors.New("local runtime is not connected")
		}
		return parseRemoteServerInput(server.connectedServer.URL, server.connectedServer.Token)
	}
	for _, profile := range d.getServerProfiles() {
		if profile.ID == input.ID {
			return parseAppServer(input, profile)
		}
	}
	return parseAppServer(input, remoteServer{})
}

// parseAppServer 保存和探测使用相同的档案身份规则，不能把旧凭据发送到用户刚输入的其他主机。
func parseAppServer(s AppServerInput, old remoteServer) (remoteServerInput, error) {
	input, err := parseRemoteServerInput(s.URL, s.Token)
	if err != nil {
		return remoteServerInput{}, err
	}
	u, err := url.Parse(input.URL)
	if err != nil || u.User != nil || u.Host == "" {
		return remoteServerInput{}, errors.New("invalid server address")
	}
	if input.Token == "" {

		if old.Token != "" && old.URL != input.URL {
			prior, e := worldpeer.ParseRemoteAccessURL(old.URL)
			if input.WorldTarget == nil || e != nil || !prior.PublicKey.Equal(input.WorldTarget.PublicKey) {
				return remoteServerInput{}, errors.New("new address requires credentials")
			}
		}
		input.Token = old.Token
	}

	return input, nil
}

// probeAppServer 使用独立客户端验证认证和初始化。
func probeAppServer(ctx context.Context, input remoteServerInput) AppServerTestResult {
	if err := testRemoteServerConnection(ctx, input); err != nil {
		return AppServerTestResult{AuthError: errors.Is(err, worldpeer.ErrUnauthorized), Error: err.Error()}
	}
	return AppServerTestResult{OK: true}
}
