package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/VaalaCat/mygo"
	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/plugins/camera"
	"github.com/VaalaCat/mygo/plugins/permissionflow"
	"github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
)

const serverTestTimeout = 10 * time.Second

// applyStartTarget 把命令行 --url 或 config.yaml 的 client.url 解析成启动远端目标。
func (d *Desktop) applyStartTarget() {
	// 1. 先解析启动档案，再核对每条本机授权保存时的地址。
	defer d.clearMismatchedThisComputerLinks()
	// 1. 启动参数没有指定远端地址时直接走偏好或本机默认。
	if strings.TrimSpace(d.opt.StartTarget.URL) == "" {
		return
	}
	input, err := parseRemoteServerInput(d.opt.StartTarget.URL, d.opt.StartTarget.Token)
	if err != nil {
		d.startTargetError = err
		return
	}
	target := &remoteServer{
		ID:    "startup-remote",
		URL:   input.URL,
		Token: input.Token,
	}
	if input.ExtractedToken && input.WorldTarget != nil && d.opt.StartTarget.IsOverride {
		id := worldprotocol.GetNodeIDFromSignPublic(input.WorldTarget.PublicKey)
		target.ID = id
		idx := slices.IndexFunc(d.preferences.RemoteServers, func(s remoteServer) bool { return s.ID == id })
		if idx < 0 {
			d.preferences.RemoteServers = append(d.preferences.RemoteServers, *target)
		} else {
			saved := d.preferences.RemoteServers[idx]
			if prior, err := parseRemoteServerInput(saved.URL, ""); err == nil && saved.Name != prior.DefaultName {
				target.Name = saved.Name
			}
			d.preferences.RemoteServers[idx] = *target
		}
		d.preferences.ActiveServer = id
		d.startTargetError = d.savePreferences()
		return
	}
	if d.opt.StartTarget.IsOverride {
		d.serverOverride = target
		return
	}
	target.ID = "config-remote"
	d.defaultRemote = target
}

// serverMenuPopover 按触发器两侧的窗口空间限制菜单高度，条目在面板内滚动。
func (d *Desktop) serverMenuPopover(trigger ui.Element, open *ui.Signal[bool]) {
	// 1. 绑定菜单触发器和滚动容器。
	show := func() { open.Set(true) }
	trigger.Expanded(open.Get).OnClick(func() { open.Set(!open.Peek()) }).OnShortcut(0, ui.KeyDown, show).OnShortcut(0, ui.KeyUp, show)
	kit.Popover(trigger, open, func(panel ui.Element, highlight *ui.Signal[ui.Element]) {
		height := ui.Current().Size().Get().Height
		anchor := trigger.Bounds()
		t := kit.GetTheme()
		gap := t.Space(1)
		maxHeight := max(0, max(anchor.Y, height-anchor.Y-anchor.H)-2*gap)
		panel.Role(ui.RoleMenu).FocusGroup(ui.Vertical).Style(style.MinWidth(t.Space(40)), style.MaxHeight(maxHeight))
		ui.ScrollView().Key("server-menu-scroll").Style(style.Gap(0), style.Shrink(1), style.MinHeight(0)).Children(func() { d.serverMenuContent(open, highlight) })
	})
}

// serverMenuContent 显示前台连接状态、可用档案和管理入口。
func (d *Desktop) serverMenuContent(open *ui.Signal[bool], highlight *ui.Signal[ui.Element]) {
	// 1. 当前连接异常时，在列表顶部显示原文及操作。
	ui.Dynamic(func() {
		d.connectionChanged.Get()
		server := d.serverConnection
		if !server.isDisconnected() {
			return
		}
		err := server.connectionError
		c := ui.Current()
		kit.SheetSection(d.getConnectionMessage(server))
		if err != nil {
			kit.FieldMessage(kit.MessageError, err.Error())
			kit.SheetItem(kit.ListRowOpt{Title: d.t("connection.copyError"), Icon: kit.IconCopy, PopoverHighlight: highlight}).Role(ui.RoleMenuItem).Key("copy-connection-error").OnClick(func() { c.WriteClipboard(err.Error()) })
		}
		kit.SheetItem(kit.ListRowOpt{Title: d.t("retry"), Icon: kit.IconRefresh, PopoverHighlight: highlight}).Role(ui.RoleMenuItem).Disabled(server.connecting).OnClick(func() { d.connect(server) })
		if server.profileID != localServerID {
			kit.SheetItem(kit.ListRowOpt{Title: d.t("server.switch.local"), PopoverHighlight: highlight}).Role(ui.RoleMenuItem).Key("switch-local").OnClick(func() { open.Set(false); d.switchServer(localServerID) })
		}
		kit.SheetSeparator()
	})
	// 2. 选中连接档案或打开管理页。
	for _, profile := range d.getServerProfiles() {
		selected := profile.ID == d.profileID
		row := d.serverRowView(&profile, selected, highlight).Role(ui.RoleMenuItemRadio)
		if selected && !d.serverConnection.isDisconnected() {
			row.AutoFocus().ScrollIntoView(ui.ScrollIntoViewOptions{})
		}
		row.OnClick(func() {
			open.Set(false)
			d.connectToServer(profile.ID, selected)
		})
	}
	if highlight == nil {
		kit.SheetSeparator()
	} else {
		kit.MenuSeparator()
	}
	kit.SheetItem(kit.ListRowOpt{PopoverHighlight: highlight, Title: d.t("server.manage.ellipsis")}).Role(ui.RoleMenuItem).OnClick(func() {
		open.Set(false)
		d.openServersDialog()
	})
}

// serverRowView 在切换器显示紧凑条目，在管理列表显示完整地址和状态。
func (d *Desktop) serverRowView(server *remoteServer, selected bool, highlight *ui.Signal[ui.Element], buttons ...kit.IconAction) ui.Element {
	// 1. 读取本档案的地址和池内状态；已连接的 World 档案显示实际拨号路径。
	t := kit.GetTheme()
	name, address := getServerDisplay(*server)
	baseURL := server.URL
	input, _ := parseRemoteServerInput(baseURL, "")
	if target := input.WorldTarget; target != nil {
		baseURL = slices.Concat(target.Entries.DirectURLs, target.Entries.Relays)[0]
	}
	var host string
	if endpoint, err := url.Parse(baseURL); err == nil {
		host = endpoint.Host
	}
	if input.WorldTarget == nil {
		address = cmp.Or(host, address)
	}
	connection := d.serverConnections[server.ID]
	dot := t.Colors.TextSecondary
	var icon *ui.SVG
	var status, route string
	switch {
	case slices.Contains(d.preferences.HiddenServers, server.ID):
		status, icon = d.t("server.hidden"), kit.IconEyeOff
	case connection == nil:
		status = d.getSidebarServerStatus(*server)
	case connection.clientStopped:
		status = d.t("server.disconnected")
	case connection.connectionState == runtimeclient.ConnectionConnected:
		dot = t.Colors.Success
		if connection.worldRoute.URL != "" {
			endpoint, _ := url.Parse(connection.worldRoute.URL)
			host = endpoint.Host
			route = d.formatWorldConnectionRoute(connection.worldRoute)
			if connection.worldRoute.RelayEntry != "" {
				icon = kit.IconRelay
			}
		}
		if connection.projectListUnsupported {
			status = d.t("sidebar.server.unsupported")
		}
	case connection.connectionState == runtimeclient.ConnectionConnecting:
		status, dot = d.t("server.connecting"), t.Colors.Warning
	case connection.connectionState == runtimeclient.ConnectionReconnecting:
		status, dot = d.t("server.reconnecting"), t.Colors.Warning
	default:
		status = d.t("server.disconnected")
	}
	// 2. 切换菜单单行对齐名称、地址和图标；完整信息放在悬停提示里。
	if highlight != nil {
		var tip []string
		if dot == t.Colors.Success {
			tip = append(tip, d.t("connected"))
			if route == "" && host != "" {
				route = fmt.Sprintf(d.t("connection.route.direct"), host)
			}
		}
		if status != "" {
			tip = append(tip, status)
		}
		if endpoint := cmp.Or(route, host); endpoint != "" {
			tip = append(tip, endpoint)
		}
		row := ui.ButtonBase().Label(name).Style(style.Height(t.Space(6)), style.Padding(0, t.Space(2)), style.Gap(t.Space(2)), style.Align(style.Center), style.NoShrink(true))
		kit.StylePopoverRow(row, selected, highlight)
		row.Children(func() {
			ui.Row().Style(style.Width(kit.IconSizeLarge), style.Height(kit.IconSizeLarge), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				kit.StatusDot(dot)
			})
			kit.RowTitle(name).Style(style.SingleLine(true), style.Ellipsis("…"), style.Width(t.Space(24)), style.Shrink(0))
			kit.RowDescription(host).Style(style.SingleLine(true), style.Ellipsis("…"), style.MaxWidth(5*t.Space(8)), style.Grow(1), style.Shrink(1), style.MinWidth(0))
			ui.Row().Style(style.Width(kit.IconSizeLarge), style.Height(kit.IconSizeLarge), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				if icon != nil {
					ui.Icon(icon).Style(style.Width(kit.IconSizeLarge), style.Height(kit.IconSizeLarge), style.TextColor(t.Colors.TextSecondary))
				}
			})
			checkSize := t.RowIcons().Leading
			if selected {
				ui.Icon(kit.IconCheck).Style(style.Width(checkSize), style.Height(checkSize), style.NoShrink(true), style.TextColor(t.Colors.TextSecondary))
			} else {
				ui.Box().Style(style.Width(checkSize), style.Height(checkSize), style.NoShrink(true))
			}
		})
		kit.Tooltip(row, strings.Join(tip, "\n"))
		return row
	}
	// 3. 管理列表仍使用带操作按钮的两行条目。
	suffix := ""
	if selected {
		suffix = "  " + d.t("server.current")
	}
	if status != "" && dot != t.Colors.Warning {
		address = status
	}
	return kit.ListRow(kit.ListRowOpt{Dialog: true, Leading: func() { kit.StatusDot(dot) }, Title: name, TitleSuffix: suffix, Description: address, Buttons: buttons}).Description(address)
}

// formatWorldConnectionRoute 显示实际直连地址，或中继实例及不同的入口。
func (d *Desktop) formatWorldConnectionRoute(route worldpeer.PeerRoute) string {
	// 1. 只显示主机和端口；实例与入口相同时只展示一次。
	if route.URL == "" {
		return ""
	}
	endpoint, _ := url.Parse(route.URL)
	if route.RelayEntry == "" {
		return fmt.Sprintf(d.t("connection.route.direct"), endpoint.Host)
	}
	entry, _ := url.Parse(route.RelayEntry)
	if endpoint.Host == entry.Host {
		return fmt.Sprintf(d.t("connection.route.relay"), endpoint.Host)
	}
	return fmt.Sprintf(d.t("connection.route.relayInstance"), endpoint.Host, entry.Host)
}

// connectToServer 点已断开的当前行时重新连接，点另一行时切换服务器。
func (d *Desktop) connectToServer(id string, selected bool) {
	if !selected || slices.Contains(d.preferences.HiddenServers, id) {
		d.switchServer(id)
	} else if d.serverConnection.isDisconnected() {
		d.connect(d.serverConnection)
	}
}

// openServersDialog 打开「管理服务器」弹窗并回到列表态。
func (d *Desktop) openServersDialog() {
	defer d.dialogsChanged.Notify()
	d.cancelServerTest()
	d.serversDialogOpen = true
	d.serverFormOpen = false
	d.serverDeleteConfirmID = ""
}

// openServerForm 进入弹窗内的新增或编辑表单视图；editing 为 nil 时是新增。
func (d *Desktop) openServerForm(editing *remoteServer) {
	d.cancelServerTest()
	d.serverDeleteConfirmID = ""
	d.serverFormOpen = true
	if editing == nil {
		d.serverForm = serverFormDraft{}
		return
	}
	d.serverForm = serverFormDraft{
		EditingID: editing.ID,
		Name:      editing.Name,
		URL:       editing.URL,
		ParsedURL: editing.URL,
		Token:     editing.Token,
	}
	d.handleServerAddressChanged()
	d.dialogsChanged.Notify()
}

// cancelServerTest 取消进行中的连接测试并清理结果提示。
func (d *Desktop) cancelServerTest() {
	if d.serverTestCancel != nil {
		d.serverTestCancel()
		d.serverTestCancel = nil
	}
	d.serverTestRequest++
	d.serverTestPending = false
	d.serverTestSuccess = ""
	d.serverTestError = nil
}

// serversDialogView 绘制「管理服务器」单弹窗：列表视图与新增/编辑表单视图原地切换，不叠双层弹窗。
func (d *Desktop) serversDialogView() {
	open := ui.NewSignal(d.serversDialogOpen)
	ui.Watch(func() bool { d.dialogsChanged.Get(); return d.serversDialogOpen }, func(v, _ bool) { open.Set(v) })
	ui.DynamicOn(func() string {
		d.dialogsChanged.Get()
		title := d.t("server.manage")
		if d.serverFormOpen {
			if d.serverForm.EditingID == "" {
				title = d.t("server.add")
			} else {
				title = d.t("server.edit")
			}
		}
		return title
	}, func(title string) {
		var edited ui.Signal[struct{}]
		opt := kit.DialogOpt{Body: kit.DialogBodyList, FooterStart: func() {
			kit.DialogListFooterButton(kit.IconPlus, d.t("server.add")).OnClick(func() { d.openServerForm(nil); d.dialogsChanged.Notify() })
		}}
		if d.serverFormOpen {
			opt.Body = kit.DialogBodyForm
			opt.FooterStart = func() { d.serverFormActions(&edited) }
		}
		kit.Dialog(open, title, func() {
			if d.serverFormOpen {
				d.serverFormView(&edited)
				return
			}
			ui.Dynamic(func() { d.dialogsChanged.Get(); d.serverListView() })
		}, opt)
	})
	ui.Watch(open.Get, func(visible, _ bool) {
		if !visible {
			d.serversDialogOpen = false
			d.dialogsChanged.Notify()
			d.cancelServerTest()
			d.serverFormOpen = false
			d.serverDeleteConfirmID = ""
		}
	})
}

// serverListView 绘制「管理服务器」列表视图：本机默认项、远端列表、行内删除确认和底部操作。
func (d *Desktop) serverListView() {
	// 1. 点击服务器行连接，远端档案的编辑和删除留在行尾。
	kit.WithListSeparators(ui.Column().Style(style.Gap(0))).Children(func() {
		serverRow := func(id string, server *remoteServer, editable bool) {
			selected := id == d.profileID
			var buttons []kit.IconAction
			if editable {
				buttons = []kit.IconAction{{Icon: kit.IconEllipsis, Label: d.t("server.actions"), Menu: []kit.MenuItem{
					{Title: d.t("server.edit.action"), Icon: kit.IconPencil, OnSelect: func() { d.openServerForm(server); d.dialogsChanged.Notify() }},
					{Title: d.t("delete"), Icon: kit.IconTrash, Danger: true, OnSelect: func() {
						if selected {
							d.serverDeleteConfirmID = id
						} else {
							d.deleteRemoteServer(id)
						}
						d.dialogsChanged.Notify()
					}},
				}}}
			}
			row := d.serverRowView(server, selected, nil, buttons...).Style(style.Width(style.Fill))
			row.OnClick(func() {
				d.serversDialogOpen = false
				d.dialogsChanged.Notify()
				d.connectToServer(id, selected)
			})
		}
		local := d.getLocalServerProfile()
		serverRow(localServerID, &local, false)
		saved := d.preferences.RemoteServers
		for i := range saved {
			serverRow(saved[i].ID, &saved[i], true)
		}
	})
	// 2. 删除当前活跃服务器时的行内二次确认，避免叠双层弹窗。
	if d.serverDeleteConfirmID != "" {
		if index := slices.IndexFunc(d.preferences.RemoteServers, func(s remoteServer) bool { return s.ID == d.serverDeleteConfirmID }); index >= 0 {
			target := d.preferences.RemoteServers[index]
			name, _ := getServerDisplay(target)
			kit.Callout(kit.CalloutWarning, fmt.Sprintf(d.t("server.delete.active.confirm"), name), "", func() {
				kit.Button(d.t("cancel")).OnClick(func() {
					d.serverDeleteConfirmID = ""
					d.dialogsChanged.Notify()
				})
				kit.DangerButton(d.t("server.delete.confirm.action")).OnClick(func() {
					d.serverDeleteConfirmID = ""
					d.deleteRemoteServer(target.ID)
					d.dialogsChanged.Notify()
				})
			})
		} else {
			d.serverDeleteConfirmID = ""
		}
	}

}

// serverFormView 绘制新增/编辑远端服务器表单：粘贴自动拆出 URL 和 Token、测试连接和保存/切换按钮。
func (d *Desktop) serverFormView(edited *ui.Signal[struct{}]) {
	t := kit.GetTheme()
	// 1. 名称、连接地址与访问令牌。
	address, name, token := ui.NewSignal(d.serverForm.URL), ui.NewSignal(d.serverForm.Name), ui.NewSignal(d.serverForm.Token)
	refresh := func() {
		address.Set(d.serverForm.URL)
		name.Set(d.serverForm.Name)
		token.Set(d.serverForm.Token)
		edited.Notify()
	}
	if d.isTouchPlatform() && d.serverForm.EditingID == "" {
		d.serverQRScanner(refresh, permissionflow.Request)
	}
	kit.Field(kit.FieldOpt{Label: d.t("server.address")}, func() ui.Element {
		return kit.TextInputWith(address, kit.InputOpt{Role: kit.InputRoleField, Placeholder: d.t("server.address.placeholder"), DynamicInvalid: func() bool { edited.Get(); return d.serverForm.URLError != "" }}).OnChange(func() {
			d.serverForm.URL = address.Peek()
			d.handleServerAddressChanged()
			refresh()
		}).Style(style.Width(style.Fill))
	})
	ui.Dynamic(func() {
		edited.Get()
		if d.serverForm.URLError != "" {
			kit.FieldMessage(kit.MessageError, d.serverForm.URLError)
		} else if d.serverForm.ParsedURL != "" && d.serverForm.ParsedURL != strings.TrimSpace(d.serverForm.URL) {
			kit.FieldMessage(kit.MessageDescription, "→ "+d.serverForm.ParsedURL)
		}
	})
	kit.Field(kit.FieldOpt{Label: d.t("server.name")}, func() ui.Element {
		return kit.TextInputWith(name, kit.InputOpt{Placeholder: d.t("server.name.placeholder")}).OnChange(func() { d.serverForm.Name = name.Peek() }).Style(style.Width(style.Fill)).Label(d.t("server.name"))
	})
	ui.Show(func() bool {
		edited.Get()
		return strings.TrimSpace(d.serverForm.URL) != "" && !d.serverForm.IsWorldLink
	}, func() {
		kit.Field(kit.FieldOpt{Label: d.t("server.token")}, func() ui.Element {
			return ui.Row().Style(style.Width(style.Fill), style.Gap(t.Space(2)), style.Align(style.Center)).Children(func() {
				show := ui.NewSignal(d.serverForm.ShowToken)
				kit.TextInput(token).Password(func() bool { return !show.Get() }).OnChange(func() {
					d.serverForm.Token = token.Peek()
					d.serverTestSuccess = ""
					d.serverTestError = nil
					edited.Notify()
				}).Style(style.Grow(1), style.Shrink(1), style.MinWidth(0)).Label(d.t("server.token"))
				ui.Dynamic(func() {
					label := d.t("server.token.show")
					if show.Get() {
						label = d.t("server.token.hide")
					}
					kit.Button(label).Style(style.Shrink(0)).OnClick(func() { d.serverForm.ShowToken = !show.Peek(); show.Set(d.serverForm.ShowToken) })
				})
			})
		})
	})
	ui.Dynamic(func() {
		edited.Get()
		d.dialogsChanged.Get()
		// 2. 握手结果在底部操作区上方显示。
		if d.serverTestSuccess != "" {
			ui.Row().Style(style.Gap(t.Space(2)), style.Align(style.Center)).Children(func() {
				kit.StatusDot(t.Colors.Success)
				t.TextRole(ui.Text(d.serverTestSuccess), kit.TextCaption).Style(style.TextColor(t.Colors.Success), style.Shrink(1))
			})
		}
		if d.serverTestError != nil {
			d.errorMessageView(d.serverTestError)
		}
	})
}

// serverQRScanner 打开相机扫描服务器链接，回填后仍由用户保存。
func (d *Desktop) serverQRScanner(refresh func(), requestPermission func(context.Context, permissionflow.Permission) (permissionflow.Status, error)) {
	// 1. 申请权限，再挂载当前扫码会话的相机。
	open := ui.NewSignal(false)
	status := ui.NewSignal("")
	permitted := ui.NewSignal(false)
	var cancel context.CancelFunc
	var preview *camera.Camera
	stop := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
		if preview != nil {
			preview.Destroy()
			preview = nil
		}
	}
	ui.OnCleanup(stop)
	ui.Watch(open.Get, func(visible, _ bool) {
		if !visible {
			stop()
		}
	})
	kit.Button(d.t("server.scan")).OnClick(func() {
		stop()
		status.Set("")
		permitted.Set(false)
		open.Set(true)
		ctx, cancelRequest := context.WithCancel(d.ctx)
		cancel = cancelRequest
		d.tasks.Go(func() {
			permission, err := requestPermission(ctx, permissionflow.Camera)
			d.window.Update(func() {
				if ctx.Err() != nil || !open.Peek() {
					return
				}
				if err != nil || permission != permissionflow.Granted {
					status.Set(d.t("server.scan.permission"))
					return
				}
				permitted.Set(true)
			})
		})
	})
	// 2. 扫码或权限错误只影响弹窗，地址栏仍可手动填写或粘贴。
	kit.Dialog(open, d.t("server.scan"), func() {
		ui.Show(func() bool { return open.Get() && permitted.Get() }, func() {
			window, ok := d.window.(*mygo.Window)
			if !ok {
				status.Set(d.t("server.scan.unavailable"))
				return
			}
			cam, err := camera.New(window, camera.Options{OnCode: func(code camera.Code) {
				if !open.Peek() || preview == nil {
					return
				}
				if !d.applyServerQRCode(code.Text) {
					status.Set(d.t("server.scan.invalid"))
					return
				}
				stop()
				open.Set(false)
				refresh()
			}})
			if err != nil {
				status.Set(d.t("server.scan.unavailable"))
				return
			}
			preview = cam
			t := kit.GetTheme()
			ui.WebView(cam).Style(style.Width(style.Fill), style.Height(t.Space(52)))
		})
		ui.DynamicOn(status.Get, func(message string) {
			if message != "" {
				kit.FieldMessage(kit.MessageError, message)
			} else {
				kit.FieldMessage(kit.MessageDescription, d.t("server.scan.hint"))
			}
		})
	}, kit.DialogOpt{FooterStart: func() {
		kit.Button(d.t("server.scan.manual")).OnClick(func() { stop(); open.Set(false) })
	}})
}

// applyServerQRCode 将有效二维码写入表单，非法内容不覆盖现有输入。
func (d *Desktop) applyServerQRCode(text string) bool {
	// 1. 扫码只接受 WebSocket 地址，或有 OpenVaala 路径、令牌或 World 目标的网页链接。
	text = strings.TrimSpace(text)
	address, err := url.Parse(text)
	if err != nil || address.Hostname() == "" {
		return false
	}
	switch address.Scheme {
	case "ws", "wss":
	case "http", "https":
		path, fragment := address.EscapedPath(), address.EscapedFragment()
		fragmentQuery, _ := url.ParseQuery(fragment)
		if path != "/web/v1" && !strings.HasPrefix(path, "/web/v1/") && !strings.HasPrefix(fragment, "world=") && !fragmentQuery.Has("token") && !address.Query().Has("token") {
			return false
		}
	default:
		return false
	}
	// 2. 沿用地址栏的地址、令牌和名称解析。
	if _, err := parseRemoteServerInput(text, ""); err != nil {
		return false
	}
	d.serverForm.URL = text
	d.handleServerAddressChanged()
	return true
}

// serverFormActions 测试与保存操作固定在表单下方。
func (d *Desktop) serverFormActions(edited *ui.Signal[struct{}]) {
	// 1. 按页脚可用宽度排列测试、返回和保存操作。
	ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Shrink(1), style.Wrap(true), style.Align(style.Center), style.Gap(kit.GetTheme().Space(2))).Children(func() {
		disabled := func() bool {
			edited.Get()
			d.dialogsChanged.Get()
			return strings.TrimSpace(d.serverForm.URL) == ""
		}
		ui.DynamicOn(func() bool { d.dialogsChanged.Get(); return d.serverTestPending }, func(pending bool) {
			if pending {
				kit.Spinner(kit.IconSizeDefault)
				return
			}
			kit.Button(d.t("server.test")).Disabled(disabled).OnClick(func() { d.startServerConnectionTest(); d.dialogsChanged.Notify() })
		})
		kit.Button(d.t("server.back")).OnClick(func() { d.cancelServerTest(); d.serverFormOpen = false; d.dialogsChanged.Notify() })
		kit.Button(d.t("server.save.only")).Disabled(disabled).OnClick(func() { d.saveServerForm(false); d.dialogsChanged.Notify() })
		kit.PrimaryButton(d.t("server.save.and.switch")).Disabled(disabled).OnClick(func() { d.saveServerForm(true); d.dialogsChanged.Notify() })
	})
}

// handleServerAddressChanged 即时解析地址栏输入：规范 URL 并把链接中附带的 token 自动填入令牌框。
func (d *Desktop) handleServerAddressChanged() {
	d.serverTestSuccess = ""
	d.serverTestError = nil
	previousURL := d.serverForm.ParsedURL
	input, err := parseRemoteServerInput(d.serverForm.URL, d.serverForm.Token)
	d.serverForm.ParsedURL = input.URL
	d.serverForm.IsWorldLink = input.WorldTarget != nil
	d.serverForm.URLError = ""
	if err != nil && strings.TrimSpace(d.serverForm.URL) != "" {
		d.serverForm.URLError = err.Error()
	}
	if input.ExtractedToken {
		d.serverForm.URL = input.URL
		d.serverForm.Token = input.Token
	} else if previousURL != input.URL {
		d.serverForm.Token = ""
	}
	if target := input.WorldTarget; target != nil && strings.TrimSpace(d.serverForm.Name) == "" {
		d.serverForm.Name = target.Name
	}
}

// saveServerForm 校验并保存表单中的远端服务器档案；switchNow 为真时保存后立刻切换过去。
func (d *Desktop) saveServerForm(switchNow bool) {
	input, err := parseRemoteServerInput(d.serverForm.URL, d.serverForm.Token)
	if err != nil {
		d.serverForm.URLError = err.Error()
		return
	}
	d.serverForm.URLError = ""
	name := strings.TrimSpace(d.serverForm.Name)
	id := d.serverForm.EditingID
	if id == "" {
		id = newRemoteServerID(d.preferences.RemoteServers)
	}
	server := remoteServer{ID: id, Name: name, URL: input.URL, Token: input.Token}
	index := slices.IndexFunc(d.preferences.RemoteServers, func(saved remoteServer) bool { return saved.ID == id })
	if index >= 0 {
		if saved := d.preferences.RemoteServers[index]; saved.URL == server.URL {
			server.NodeAddr = saved.NodeAddr
		} else {
			d.forgetThisComputer(id)
		}
		d.preferences.RemoteServers[index] = server
	} else {
		d.preferences.RemoteServers = append(d.preferences.RemoteServers, server)
	}
	d.cancelServerTest()
	d.savePreferencesWithToast()
	d.showSuccess(d.t("server.saved"), cmp.Or(name, input.DefaultName))
	if switchNow {
		d.serversDialogOpen = false
		d.serverFormOpen = false
		d.switchServer(id)
		return
	}
	// 档案改名复用连接，只有连接参数改变才替换。
	d.updateServerConnections()
	d.serverFormOpen = false
}

// deleteRemoteServer 删除指定远端服务器档案；如果它正是当前连接，自动切回本机。
func (d *Desktop) deleteRemoteServer(id string) {
	index := slices.IndexFunc(d.preferences.RemoteServers, func(s remoteServer) bool { return s.ID == id })
	if index < 0 {
		return
	}
	removed := d.preferences.RemoteServers[index]
	d.forgetThisComputer(id)
	d.preferences.RemoteServers = slices.Delete(d.preferences.RemoteServers, index, index+1)
	d.preferences.HiddenServers = slices.DeleteFunc(d.preferences.HiddenServers, func(hidden string) bool { return hidden == id })
	if profiles := d.getServerProfiles(); !slices.ContainsFunc(profiles, func(profile remoteServer) bool { return !slices.Contains(d.preferences.HiddenServers, profile.ID) }) {
		d.preferences.HiddenServers = nil
	}
	wasActive := d.serverOverride == nil && d.preferences.ActiveServer == id
	d.savePreferencesWithToast()
	name, _ := getServerDisplay(removed)
	d.showSuccess(d.t("server.deleted"), name)
	if wasActive {
		d.serversDialogOpen = false
		d.forceSwitchServer(localServerID)
	} else {
		d.updateServerConnections()
	}
}

// startServerConnectionTest 用独立临时 Client 在拨号和初始化预算内测试表单中的服务器。
func (d *Desktop) startServerConnectionTest() {
	input, err := parseRemoteServerInput(d.serverForm.URL, d.serverForm.Token)
	if err != nil {
		d.serverForm.URLError = err.Error()
		return
	}
	d.serverForm.URLError = ""
	d.cancelServerTest()
	timeout := serverTestTimeout
	if input.WorldTarget != nil {
		timeout = input.WorldTarget.ConnectionTimeout()
	}
	testCtx, testCancel := context.WithTimeout(d.ctx, timeout)
	d.serverTestCancel = testCancel
	d.serverTestRequest++
	request := d.serverTestRequest
	d.serverTestPending = true
	d.tasks.Go(func() {
		err := testRemoteServerConnection(testCtx, input)
		testCancel()
		if d.window == nil {
			return
		}
		d.window.Update(func() {
			defer d.dialogsChanged.Notify()
			if d.closed || d.serverTestRequest != request {
				return
			}
			d.serverTestPending = false
			d.serverTestCancel = nil
			if err != nil {
				d.serverTestSuccess = ""
				d.serverTestError = err
				return
			}
			d.serverTestError = nil
			d.serverTestSuccess = d.t("server.test.success")
		})
	})
}

// testRemoteServerConnection 建立临时 Client 执行一次 initialize 握手，成功或首轮失败后立即关闭连接。
func testRemoteServerConnection(ctx context.Context, input remoteServerInput) error {
	// 1. 创建独立临时 Client，不干扰主工作区连接。
	opt := runtimeclient.NewClientOpt(input.URL, input.Token)
	opt.WorldTarget = input.WorldTarget
	opt.FailRequestsWhenDisconnected = true
	opt.DisableSubmitInputRetry = true
	client, err := runtimeclient.NewClient(opt)
	if err != nil {
		return err
	}
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	runDone := make(chan error, 1)
	go func() {
		runDone <- client.Run(runCtx)
	}()
	// 2. 等待首次连上、首次拨号失败或 Run 因鉴权/协议不兼容退出，结束后等待 goroutine 回收。
	var resultErr error
	decided := false
	for event := range client.Events() {
		changed, ok := event.(*runtimeclient.ConnectionChanged)
		if !ok || decided {
			continue
		}
		switch changed.State {
		case runtimeclient.ConnectionConnected:
			decided = true
			resultErr = nil
			cancelRun()
		case runtimeclient.ConnectionReconnecting:
			if changed.Err != nil {
				decided = true
				resultErr = changed.Err
				cancelRun()
			}
		}
	}
	runErr := <-runDone
	if decided {
		return resultErr
	}
	if runErr != nil && !errors.Is(runErr, context.Canceled) {
		return runErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return runtimeclient.ErrConnectionLost
}

// getLocalServerProfile 返回当前界面语言下的本机档案。
func (d *Desktop) getLocalServerProfile() remoteServer {
	// 1. 没有显式名称时使用本机译名。
	local := d.localServer
	local.ID = localServerID
	local.Name = cmp.Or(local.Name, d.t("server.local"))
	return local
}

// getServerProfiles 返回管理列表的稳定档案顺序。
func (d *Desktop) getServerProfiles() []remoteServer {
	// 1. 本机、启动档案、已保存档案。
	profiles := []remoteServer{d.getLocalServerProfile()}
	if d.serverOverride != nil {
		profiles = append(profiles, *d.serverOverride)
	}
	if d.defaultRemote != nil {
		profiles = append(profiles, *d.defaultRemote)
	}
	return append(profiles, d.preferences.RemoteServers...)
}

// getDesiredServerProfiles 选出右侧档案以及未隐藏的补位档案。
func (d *Desktop) getDesiredServerProfiles() []remoteServer {
	// 1. 右侧常驻，然后按档案顺序取至上限。
	target, _ := d.getActiveServerTarget()
	desired := []remoteServer{*target}
	for _, profile := range d.getServerProfiles() {
		if len(desired) == maxSidebarConnections {
			break
		}
		// 移动端只有选中本机时才创建沙箱内的 Runtime。
		if d.isMobile() && profile.ID == localServerID {
			continue
		}
		if profile.ID != target.ID && !slices.Contains(d.preferences.HiddenServers, profile.ID) {
			desired = append(desired, profile)
		}
	}
	return desired
}

// getServerProfileName 返回用户起的名字、握手名字或档案地址。
func (d *Desktop) getServerProfileName(server *serverConnection) string {
	// 1. 从档案取最新的名称，后台无需读 World 设置。
	for _, profile := range d.getServerProfiles() {
		if profile.ID == server.profileID {
			name, _ := getServerDisplay(profile)
			return cmp.Or(profile.Name, server.name, name)
		}
	}
	return cmp.Or(server.name, server.profileID)
}

// getSidebarServerStatus 返回侧栏档案管理菜单的提示。
func (d *Desktop) getSidebarServerStatus(profile remoteServer) string {
	// 1. 上限、旧版本、断线分别显示。
	server := d.serverConnections[profile.ID]
	if server == nil {
		if slices.Contains(d.preferences.HiddenServers, profile.ID) {
			return ""
		}
		// 平台行为：移动端切换到本机时才启动本地服务。
		if d.isMobile() && profile.ID == localServerID && d.profileID != localServerID {
			return d.t("server.onDemand")
		}
		if len(d.serverConnections) >= maxSidebarConnections {
			return d.t("sidebar.server.limit")
		}
		return d.t("server.disconnected")
	}
	if server.projectListUnsupported {
		return d.t("sidebar.server.unsupported")
	}
	if server.connectionState != runtimeclient.ConnectionConnected {
		name := d.getServerProfileName(server)
		if server.connectionError == nil && !server.clientStopped && server.connectionState == runtimeclient.ConnectionConnecting {
			return fmt.Sprintf(d.t("sidebar.server.connecting"), name)
		}
		return fmt.Sprintf(d.t("sidebar.server.offline"), name)
	}
	return ""
}

// sidebarDisplayMenu 桌面菜单与触屏面板使用同一份选项。
func (d *Desktop) sidebarDisplayMenu(trigger ui.Element, archiveAction string) {
	kit.MenuButton(trigger, d.sidebarDisplayItems(archiveAction))
}

// sidebarDisplayItems 依次列出视图、来源、服务器和归档操作。
func (d *Desktop) sidebarDisplayItems(archiveAction string) []kit.MenuItem {
	views := kit.MenuItem{Title: d.t("sidebar.views"), State: func() kit.MenuItemState {
		d.sidebarChanged.Get()
		return kit.MenuItemState{Value: d.t("sidebar.view." + d.preferences.SidebarView)}
	}}
	for _, view := range []string{"directory", "time"} {
		views.Children = append(views.Children, kit.MenuItem{Title: d.t("sidebar.view." + view), KeepOpen: true, State: func() kit.MenuItemState {
			d.sidebarChanged.Get()
			return kit.MenuItemState{Checked: d.preferences.SidebarView == view}
		}, OnSelect: func() {
			if d.preferences.SidebarView == view {
				return
			}
			d.preferences.SidebarView = view
			d.savePreferencesWithToast()
			d.scheduleSidebarPages(false, nil, nil)
			d.sidebarChanged.Notify()
		}})
	}
	sources := kit.MenuItem{Title: d.t("sidebar.sources"), State: func() kit.MenuItemState {
		d.sidebarChanged.Get()
		return kit.MenuItemState{Value: d.t("sidebar.source." + d.sidebarSource)}
	}}
	for _, source := range []string{"all", "local", "world"} {
		sources.Children = append(sources.Children, kit.MenuItem{Title: d.t("sidebar.source." + source), KeepOpen: true, State: func() kit.MenuItemState {
			d.sidebarChanged.Get()
			return kit.MenuItemState{Checked: d.sidebarSource == source}
		}, OnSelect: func() {
			if d.sidebarSource == source {
				return
			}
			d.sidebarSource = source
			for _, server := range d.serverConnections {
				server.projectsRequest++
				server.projects, server.projectsLoading, server.projectsLoaded, server.projectsError = nil, false, false, nil
				server.projectPages, server.timePage = nil, nil
				d.loadSidebarProjects(server)
			}
			if d.sidebarSearchOpen {
				d.refreshSidebarSearch()
			}
			d.sidebarChanged.Notify()
		}})
	}
	// 2. 保留至少一个勾选档案；右侧不受隐藏影响。
	visible := func(profiles []remoteServer) int {
		count := 0
		for _, profile := range profiles {
			if !slices.Contains(d.preferences.HiddenServers, profile.ID) {
				count++
			}
		}
		return count
	}
	servers := kit.MenuItem{Title: d.t("sidebar.servers"), State: func() kit.MenuItemState {
		d.sidebarChanged.Get()
		profiles := d.getServerProfiles()
		return kit.MenuItemState{Value: fmt.Sprintf("%d / %d", visible(profiles), len(profiles))}
	}}
	servers.Children = []kit.MenuItem{{Rows: func() []kit.MenuItem {
		d.sidebarChanged.Get()
		profiles := d.getServerProfiles()
		lastVisible := visible(profiles) == 1
		rows := make([]kit.MenuItem, 0, len(profiles))
		for _, profile := range profiles {
			name, _ := getServerDisplay(profile)
			if server := d.serverConnections[profile.ID]; server != nil {
				name = d.getServerProfileName(server)
			}
			checked := !slices.Contains(d.preferences.HiddenServers, profile.ID)
			disabled := checked && lastVisible
			var tooltip, description string
			if disabled {
				if d.isTouchPlatform() {
					description = d.t("server.keepOne")
				} else {
					tooltip = d.t("server.keepOne")
				}
			}
			rows = append(rows, kit.MenuItem{Title: name, Tooltip: tooltip, KeepOpen: true, State: func() kit.MenuItemState {
				d.connectionChanged.Get()
				return kit.MenuItemState{Checked: checked, Disabled: disabled, Value: d.getSidebarServerStatus(profile), Description: description}
			}, OnSelect: func() {
				if checked {
					d.preferences.HiddenServers = append(d.preferences.HiddenServers, profile.ID)
				} else {
					d.preferences.HiddenServers = slices.DeleteFunc(d.preferences.HiddenServers, func(id string) bool { return id == profile.ID })
				}
				d.updateServerConnections()
				d.scheduleSidebarPages(false, nil, nil)
				d.savePreferencesWithToast()
				d.sidebarChanged.Notify()
			}})
		}
		return rows
	}}}
	return []kit.MenuItem{views, sources, servers, {Title: d.t("sidebar.order.reset"), KeepOpen: true, State: func() kit.MenuItemState {
		d.sidebarChanged.Get()
		return kit.MenuItemState{Disabled: len(d.preferences.ProjectManualOrder) == 0}
	}, OnSelect: func() {
		d.preferences.ProjectManualOrder = nil
		d.savePreferencesWithToast()
		d.sidebarChanged.Notify()
	}}, {Title: archiveAction, KeepOpen: true, State: func() kit.MenuItemState { d.sidebarChanged.Get(); return kit.MenuItemState{Checked: d.archived} }, OnSelect: d.toggleSidebarArchive}}
}
