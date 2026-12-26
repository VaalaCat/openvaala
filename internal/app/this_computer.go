package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/openvaala/internal/envd/connect"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/www"
)

// ThisComputerState 是设置页使用的本机接入信息，不含令牌。
type ThisComputerState struct {
	Available   bool   `json:"available"`
	ExecutorID  string `json:"executorID,omitempty"`
	DefaultID   string `json:"defaultID,omitempty"`
	Description string `json:"description,omitempty"`
	Enabled     bool   `json:"enabled"`
	AutoStart   bool   `json:"autoStart"`
}

// thisComputerLink 是按服务器档案保存的机器连接设置。
type thisComputerLink struct {
	ExecutorID string `json:"executor_id"`
	ServerURL  string `json:"server_url"`
	Link       string `json:"link"`
	Enabled    bool   `json:"enabled"`
}

// thisComputerRun 由窗口线程启动和取消，结束回调按实例核对。
type thisComputerRun struct{ cancel context.CancelFunc }

func (d *Desktop) getThisComputer(serverID string) ThisComputerState {
	available := !d.isMobile() && serverID != "" && serverID != localServerID
	if !available {
		return ThisComputerState{}
	}
	saved := d.preferences.ThisComputer[serverID]
	hostname, _ := os.Hostname()
	id, description := thisComputerDefaults(hostname, runtime.GOOS)
	return ThisComputerState{Available: true, ExecutorID: saved.ExecutorID, DefaultID: id, Description: description, Enabled: saved.Enabled, AutoStart: mygo.App.OpenAtLogin()}
}

// thisComputerDefaults 把本机名称转换为合法的 Executor ID，并保留说明里的原名。
func thisComputerDefaults(hostname, goos string) (id, description string) {
	id = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.' || r == '_' {
			return r
		}
		return -1
	}, strings.ToLower(hostname))
	id = strings.Trim(id, ".-")
	id = strings.TrimRight(id[:min(len(id), 48)], ".-")
	if id == "" {
		id = "this-computer"
	}
	if hostname == "" {
		hostname = id
	}
	system := goos
	switch goos {
	case "darwin":
		system = "macOS"
	case "windows":
		system = "Windows"
	case "linux":
		system = "Linux"
	}
	return id, hostname + "（" + system + "）"
}

func (d *Desktop) hasSavedThisComputerConnection() bool {
	for _, profile := range d.getServerProfiles() {
		if d.preferences.ThisComputer[profile.ID].Enabled {
			return true
		}
	}
	return false
}

// clearMismatchedThisComputerLinks 清掉地址和当前档案不一致的本机授权。
func (d *Desktop) clearMismatchedThisComputerLinks() {
	changed := false
	for _, profile := range d.getServerProfiles() {
		if saved, ok := d.preferences.ThisComputer[profile.ID]; ok && saved.ServerURL != profile.URL {
			d.forgetThisComputer(profile.ID)
			changed = true
		}
	}
	if changed {
		d.startTargetError = errors.Join(d.startTargetError, d.savePreferences())
	}
}

func (d *Desktop) restoreThisComputerConnections() {
	if d.isMobile() {
		return
	}
	for _, profile := range d.getServerProfiles() {
		if saved := d.preferences.ThisComputer[profile.ID]; saved.Enabled {
			if err := d.startThisComputer(profile.ID, saved); err != nil {
				d.showFailure(err)
			}
		}
	}
	if d.thisComputerHidden && len(d.thisComputerRuns) == 0 {
		d.showThisComputerWindow()
	}
}

// connectThisComputer 从 App 自己的已认证连接读取链接，再回窗口线程启用本机连接。
func (d *Desktop) connectThisComputer(ctx context.Context, serverID, executorID string, complete func(error)) {
	server := d.serverConnection
	if server == nil || server.profileID != serverID || d.client == nil || d.window == nil || d.isMobile() || serverID == localServerID {
		complete(errors.New("inactive server"))
		return
	}
	if d.thisComputerConnecting != "" {
		complete(errors.New("this computer connection is already being configured"))
		return
	}
	d.thisComputerConnecting = serverID
	d.settingsChanged.Notify()
	client, window, foreground := d.client, d.window, d.foregroundRequest
	d.tasks.Go(func() {
		result, err := client.GetExecutorConnectCommands(ctx, executorID, server.url)
		window.Update(func() {
			d.thisComputerConnecting = ""
			defer d.settingsChanged.Notify()
			if ctx.Err() != nil {
				complete(ctx.Err())
				return
			}
			if !d.isForegroundServerRequest(server, foreground) {
				complete(errors.New("inactive server"))
				return
			}
			if err == nil {
				err = d.saveThisComputerLink(serverID, server.url, executorID, result.Link)
			}
			complete(err)
		})
	})
}

func (d *Desktop) saveThisComputerLink(serverID, serverURL, executorID, link string) error {
	if !executorIDRegexp.MatchString(executorID) || isBuiltinExecutorID(executorID) {
		return errors.New("this computer cannot be added to this server")
	}
	if old := d.thisComputerRuns[serverID]; old != nil {
		return nil
	}
	previous := d.preferences.ThisComputer[serverID]
	saved := thisComputerLink{ExecutorID: executorID, ServerURL: serverURL, Link: link, Enabled: true}
	if _, _, _, err := connect.ParseLink(link); err != nil {
		return err
	}
	if d.preferences.ThisComputer == nil {
		d.preferences.ThisComputer = make(map[string]thisComputerLink)
	}
	d.preferences.ThisComputer[serverID] = saved
	if err := d.savePreferences(); err != nil {
		if previous.ExecutorID != "" {
			d.preferences.ThisComputer[serverID] = previous
		} else {
			delete(d.preferences.ThisComputer, serverID)
		}
		return err
	}
	if err := d.startThisComputer(serverID, saved); err != nil {
		saved.Enabled = false
		d.preferences.ThisComputer[serverID] = saved
		return errors.Join(err, d.savePreferences())
	}
	return nil
}

func (d *Desktop) startThisComputer(serverID string, saved thisComputerLink) error {
	dialURL, token, target, err := connect.ParseLink(saved.Link)
	if err != nil {
		return err
	}
	if d.thisComputerRuns == nil {
		d.thisComputerRuns = make(map[string]*thisComputerRun)
	}
	ctx, cancel := context.WithCancel(d.ctx)
	run := &thisComputerRun{cancel: cancel}
	d.thisComputerRuns[serverID] = run
	d.refreshThisComputerTray()
	d.settingsChanged.Notify()
	window := d.window
	d.tasks.Go(func() {
		defer cancel()
		err := connect.Run(ctx, dialURL, token, target, io.Discard)
		if ctx.Err() == nil && window != nil {
			window.Update(func() {
				if d.thisComputerRuns[serverID] != run {
					return
				}
				if stopErr := d.disconnectThisComputer(serverID); stopErr != nil {
					d.showFailure(stopErr)
				}
				if err != nil {
					d.showFailure(err)
				}
			})
		}
	})
	return nil
}

func (d *Desktop) disconnectThisComputer(serverID string) error {
	saved := d.preferences.ThisComputer[serverID]
	if saved.ExecutorID == "" {
		return nil
	}
	disabled := saved
	disabled.Enabled = false
	d.preferences.ThisComputer[serverID] = disabled
	if err := d.savePreferences(); err != nil {
		d.preferences.ThisComputer[serverID] = saved
		return err
	}
	if run := d.thisComputerRuns[serverID]; run != nil {
		delete(d.thisComputerRuns, serverID)
		run.cancel()
	}
	d.refreshThisComputerTray()
	d.settingsChanged.Notify()
	if d.thisComputerHidden && len(d.thisComputerRuns) == 0 {
		d.quitFromThisComputerTray()
	}
	return nil
}

// forgetThisComputer 在服务器地址改变或删除时停止连接并丢弃链接。
func (d *Desktop) forgetThisComputer(serverID string) {
	delete(d.preferences.ThisComputer, serverID)
	if run := d.thisComputerRuns[serverID]; run != nil {
		delete(d.thisComputerRuns, serverID)
		run.cancel()
		d.refreshThisComputerTray()
	}
}

// quitFromThisComputerTray 复用窗口退出确认，保留用户未保存的工作。
func (d *Desktop) quitFromThisComputerTray() {
	if d.requestExitConfirmation() {
		d.showThisComputerWindow()
		return
	}
	d.allowClose = true
	mygo.App.Quit()
}

func (d *Desktop) setThisComputerAutoStart(enabled bool) error {
	if d.isMobile() {
		return errors.New("login startup is unavailable")
	}
	if err := mygo.App.SetOpenAtLogin(enabled); err != nil {
		return err
	}
	d.settingsChanged.Notify()
	return nil
}

func (d *Desktop) showThisComputerWindow() {
	d.thisComputerHidden = false
	if d.window != nil {
		d.window.Show()
		d.window.Focus()
	}
}

func (d *Desktop) refreshThisComputerTray() {
	if len(d.thisComputerRuns) == 0 {
		if d.thisComputerTray != nil {
			d.thisComputerTray.Destroy()
			d.thisComputerTray = nil
		}
		return
	}
	if d.thisComputerTray == nil {
		var icon []byte
		if assets := www.GetAssets(); assets != nil {
			icon, _ = fs.ReadFile(assets, "icons/apple-touch-icon.png")
		}
		tray, err := mygo.NewTray(mygo.TrayOptions{ID: "envd", Icon: icon, ToolTip: "OpenVaala"})
		if err != nil {
			d.showFailure(err)
			if d.thisComputerHidden {
				d.showThisComputerWindow()
			}
			return
		}
		d.thisComputerTray = tray
		tray.OnClick(d.showThisComputerWindow)
	}
	items := []*mygo.MenuItem{{Label: "OpenVaala", Click: func(*mygo.MenuItem, *mygo.Window) { d.showThisComputerWindow() }}}
	for _, profile := range d.getServerProfiles() {
		if d.thisComputerRuns[profile.ID] == nil {
			continue
		}
		name, _ := getServerDisplay(profile)
		items = append(items, &mygo.MenuItem{Label: strings.TrimSpace(d.t("executor.envd.disconnect") + " " + name), Click: func(*mygo.MenuItem, *mygo.Window) {
			if err := d.disconnectThisComputer(profile.ID); err != nil {
				d.showFailure(err)
			}
		}})
	}
	items = append(items, mygo.Separator(), &mygo.MenuItem{Role: mygo.RoleQuit, Click: func(*mygo.MenuItem, *mygo.Window) { d.quitFromThisComputerTray() }})
	d.thisComputerTray.SetMenu(mygo.NewMenu(items))
}

// addThisComputer 保存本机 Executor 并让本机连接已认证的服务器。
func (d *Desktop) addThisComputer() {
	server := d.serverConnection
	computer := d.getThisComputer(d.profileID)
	if server == nil || d.client == nil || !computer.Available || d.executorSaving || d.window == nil {
		return
	}
	exists := func(id string) bool {
		return slices.ContainsFunc(d.executorConfigs, func(cfg defs.ExecutorConfig) bool { return cfg.ID == id })
	}
	if computer.ExecutorID != "" && exists(computer.ExecutorID) {
		return
	}
	id := computer.DefaultID
	for i := 2; exists(id) || isBuiltinExecutorID(id); i++ {
		id = fmt.Sprintf("%s-%d", computer.DefaultID, i)
	}
	draft := defs.ExecutorConfig{Kind: defs.ExecutorKindEnvd, ID: id, Description: computer.Description}
	d.executorSaving = true
	client, window, foreground, ctx := d.client, d.window, d.foregroundRequest, d.ctx
	d.tasks.Go(func() {
		_, err := client.SetExecutor(ctx, draft)
		window.Update(func() {
			if !d.isForegroundServerRequest(server, foreground) {
				return
			}
			complete := func(err error) {
				if !d.isForegroundServerRequest(server, foreground) {
					return
				}
				d.executorSaving = false
				if err == nil {
					server.executorsRequested = false
					d.loadExecutors(server)
					d.loadExecutorConfigs()
				}
				if err != nil {
					d.showFailure(err)
				}
				d.settingsChanged.Notify()
			}
			if err != nil {
				complete(err)
				return
			}
			d.connectThisComputer(ctx, server.profileID, id, complete)
		})
	})
}
