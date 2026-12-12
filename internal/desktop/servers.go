package desktop

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/world"
	"github.com/VaalaCat/openvaala/pkg/worldserver"
	"github.com/egoist/mygo/ui"
)

const serverTestTimeout = 10 * time.Second

// Lucide 的 waypoints 和 eye-off 分别表示中继路径与隐藏的服务器。
var (
	serverRelayIcon  = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m10.586 5.414-5.172 5.172"/><path d="m18.586 13.414-5.172 5.172"/><path d="M6 12h12"/><circle cx="12" cy="20" r="2"/><circle cx="12" cy="4" r="2"/><circle cx="20" cy="12" r="2"/><circle cx="4" cy="12" r="2"/></svg>`))
	serverHiddenIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M10.733 5.076a10.744 10.744 0 0 1 11.205 6.575 1 1 0 0 1 0 .696 10.747 10.747 0 0 1-1.444 2.49"/><path d="M14.084 14.158a3 3 0 0 1-4.242-4.242"/><path d="M17.479 17.499a10.75 10.75 0 0 1-15.417-5.151 1 1 0 0 1 0-.696 10.75 10.75 0 0 1 4.446-5.143"/><path d="m2 2 20 20"/></svg>`))
)

// applyStartTarget 把命令行 --url 或 config.yaml 的 client.url 解析成启动远端目标。
func (d *Desktop) applyStartTarget() {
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
		id := worldserver.GetNodeIDFromSignPublic(input.WorldTarget.PublicKey)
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

// serverMenuView 用单行条目切换服务器，方向键在条目间移动。
func (d *Desktop) serverMenuView(c *ui.Context, trigger ui.Element) {
	// 1. 打开菜单并绘制服务器档案和管理入口。
	wasOpen := d.serverMenuOpen
	if trigger.Clicked() || !wasOpen && (trigger.Shortcut(0, ui.KeyDown) || trigger.Shortcut(0, ui.KeyUp)) {
		d.serverMenuOpen = !d.serverMenuOpen
	}
	var selectedRow ui.Element
	serverMenuPopover(c, trigger, &d.serverMenuOpen, 160, func() {
		for _, profile := range d.getServerProfiles() {
			selected := profile.ID == d.profileID
			row := d.serverRowView(c.Key(profile.ID), &profile, selected, true, nil).Role(ui.RoleMenuItemRadio)
			if selected {
				selectedRow = row
			}
			if row.Clicked() {
				d.serverMenuOpen = false
				d.connectToServer(profile.ID, selected)
			}
		}
		kit.MenuSeparator(c)
		if kit.ListRow(c.Key("manage"), kit.ListRowOpt{Title: d.t("server.manage.ellipsis")}).Role(ui.RoleMenuItem).Clicked() {
			d.serverMenuOpen = false
			d.openServersDialog()
		}
	})
	// 2. 打开时聚焦已选档案并显示所在行。
	trigger.Expanded(d.serverMenuOpen)
	if !wasOpen && d.serverMenuOpen {
		selectedRow.Focus().ScrollIntoView()
	}
}

// serverMenuPopover 按触发器两侧的窗口空间限制菜单高度，条目在面板内滚动。
func serverMenuPopover(c *ui.Context, trigger ui.Element, open *bool, minWidth float32, content func()) {
	// 1. 计算整块面板的高度上限，保留触发器与窗口边缘的间距。
	_, windowHeight := c.Size()
	anchor := trigger.Bounds()
	gap := kit.GetTheme(c).Space(1)
	maxHeight := max(0, max(anchor.Y, windowHeight-anchor.Y-anchor.H)-2*gap)
	// 2. 列表随内容收缩，超出面板高度时独立滚动。
	kit.Popover(c, trigger, open, func() {
		ui.Scroll(c.Key("server-menu-scroll")).Gap(0).Shrink(1).MinHeight(0).Children(content)
	}).Role(ui.RoleMenu).FocusGroup(ui.Vertical).MinWidth(minWidth).MaxHeight(maxHeight)
}

// serverRowView 在切换器显示紧凑条目，在管理列表显示完整地址和状态。
func (d *Desktop) serverRowView(c *ui.Context, server *remoteServer, selected, menu bool, trailing func()) ui.Element {
	// 1. 读取本档案的地址和池内状态；已连接的 World 档案显示实际拨号路径。
	t := kit.GetTheme(c)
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
	dot := t.Colors.Muted
	var icon *ui.SVG
	var status, route string
	switch {
	case slices.Contains(d.preferences.HiddenServers, server.ID):
		status, icon = d.t("server.hidden"), serverHiddenIcon
	case connection == nil:
		status = d.t("sidebar.server.limit")
	case connection.clientStopped:
		status = d.t("server.disconnected")
	case connection.connectionState == runtimeclient.ConnectionConnected:
		dot = t.Colors.Success
		if connection.worldRoute.URL != "" {
			endpoint, _ := url.Parse(connection.worldRoute.URL)
			host = endpoint.Host
			route = d.formatWorldConnectionRoute(connection.worldRoute)
			if connection.worldRoute.RelayEntry != "" {
				icon = serverRelayIcon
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
	if menu {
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
		row := ui.ButtonBase(c).Label(name).Height(t.Space(6)).Padding(0, t.Space(2)).
			Gap(t.Space(2)).AlignItems(ui.Center).Shrink(0)
		kit.StyleSelectableRow(c, row, selected)
		row.Children(func() {
			ui.Row(c).Size(kit.IconSizeLarge, kit.IconSizeLarge).Shrink(0).Center().Children(func() {
				kit.StatusDot(c, dot)
			})
			kit.RowTitle(c, name).SingleLine().Ellipsis("…").Width(3 * t.Space(8)).Shrink(0)
			kit.RowDescription(c, host).SingleLine().Ellipsis("…").MaxWidth(5 * t.Space(8)).Grow(1).Shrink(1).MinWidth(0)
			ui.Row(c).Size(kit.IconSizeLarge, kit.IconSizeLarge).Shrink(0).Center().Children(func() {
				if icon != nil {
					ui.Icon(c, icon).Size(kit.IconSizeLarge, kit.IconSizeLarge).TextColor(t.Colors.Muted)
				}
			})
			if selected {
				ui.Icon(c, kit.IconCheck).Size(kit.IconSizeDefault, kit.IconSizeDefault).Shrink(0).TextColor(t.Colors.Muted)
			} else {
				ui.Box(c).Size(kit.IconSizeDefault, kit.IconSizeDefault).Shrink(0)
			}
		})
		kit.Tooltip(c, row, strings.Join(tip, "\n")).AttachTo(row, ui.AnchorRight, ui.AnchorLeft).Margin(0, 0, 0, t.Space(1))
		return row
	}
	// 3. 管理列表仍使用带操作按钮的两行条目。
	address = cmp.Or(route, address)
	if status != "" {
		address = strings.TrimSpace(address + "  " + status)
	}
	return kit.ListRow(c, kit.ListRowOpt{
		Title: name, Description: address, Selected: selected, Trailing: trailing,
	}).Description(address)
}

// formatWorldConnectionRoute 显示实际直连地址，或中继实例及不同的入口。
func (d *Desktop) formatWorldConnectionRoute(route world.PeerRoute) string {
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
func (d *Desktop) serversDialogView(c *ui.Context) {
	if !d.serversDialogOpen {
		if d.serverTestPending {
			d.cancelServerTest()
		}
		return
	}
	title := d.t("server.manage")
	if d.serverFormOpen {
		if d.serverForm.EditingID == "" {
			title = d.t("server.add")
		} else {
			title = d.t("server.edit")
		}
	}
	kit.Dialog(c.Key("servers-dialog"), &d.serversDialogOpen, title, func() {
		if d.serverFormOpen {
			d.serverFormView(c)
		} else {
			d.serverListView(c)
		}
	})
	if !d.serversDialogOpen {
		d.cancelServerTest()
		d.serverFormOpen = false
		d.serverDeleteConfirmID = ""
	}
}

// serverListView 绘制「管理服务器」列表视图：本机默认项、远端列表、行内删除确认和底部操作。
func (d *Desktop) serverListView(c *ui.Context) {
	t := kit.GetTheme(c)
	// 1. 点击服务器行连接，远端档案的编辑和删除留在行尾。
	kit.WithListSeparators(c, ui.Column(c).Gap(0)).Children(func() {
		serverRow := func(id string, server *remoteServer, editable bool) {
			selected := id == d.profileID
			row := d.serverRowView(c.Key("server-row-"+id), server, selected, false, func() {
				if selected {
					kit.Badge(c, d.t("server.current"), kit.BadgeAccent)
				}
				if editable {
					if kit.Button(c.Key("edit-"+id), d.t("server.edit.action")).Clicked() {
						d.openServerForm(server)
					}
					if kit.Button(c.Key("delete-"+id), d.t("delete")).Clicked() {
						if selected {
							d.serverDeleteConfirmID = id
						} else {
							d.deleteRemoteServer(id)
						}
					}
				}
			}).FillWidth()
			if row.Clicked() {
				d.serversDialogOpen = false
				d.connectToServer(id, selected)
			}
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
			kit.Callout(c.Key("delete-active-server-confirm"), kit.CalloutWarning, fmt.Sprintf(d.t("server.delete.active.confirm"), name), "", func() {
				if kit.Button(c.Key("cancel-delete-server"), d.t("cancel")).Clicked() {
					d.serverDeleteConfirmID = ""
				}
				if kit.DangerButton(c.Key("confirm-delete-server"), d.t("server.delete.confirm.action")).Clicked() {
					d.serverDeleteConfirmID = ""
					d.deleteRemoteServer(target.ID)
				}
			})
		} else {
			d.serverDeleteConfirmID = ""
		}
	}
	// 3. 底部操作：左侧新增远端，右侧关闭。
	ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Padding(t.Space(2), 0, 0, 0).Gap(t.Space(2)).Children(func() {
		if kit.Button(c.Key("add-remote-server"), "+ "+d.t("server.add")).Clicked() {
			d.openServerForm(nil)
		}
		if kit.Button(c.Key("close-servers-dialog"), d.t("close")).Clicked() {
			d.serversDialogOpen = false
		}
	})
}

// serverFormView 绘制新增/编辑远端服务器表单：粘贴自动拆出 URL 和 Token、测试连接和保存/切换按钮。
func (d *Desktop) serverFormView(c *ui.Context) {
	t := kit.GetTheme(c)
	// 1. 名称、连接地址与访问令牌。
	kit.Field(c.Key("server-url-field"), kit.FieldOpt{Label: d.t("server.address"), Error: d.serverForm.URLError}, func() ui.Element {
		input := kit.TextInputWith(c.Key("server-url-input"), &d.serverForm.URL, kit.InputOpt{
			Placeholder: d.t("server.address.placeholder"),
			Invalid:     d.serverForm.URLError != "",
		}).FillWidth()
		if input.Changed() {
			d.handleServerAddressChanged()
		}
		return input
	})
	if d.serverForm.ParsedURL != "" && d.serverForm.URLError == "" && d.serverForm.ParsedURL != strings.TrimSpace(d.serverForm.URL) {
		kit.FieldMessage(c, kit.MessageDescription, "→ "+d.serverForm.ParsedURL)
	}
	kit.Field(c.Key("server-name-field"), kit.FieldOpt{Label: d.t("server.name")}, func() ui.Element {
		return kit.TextInputWith(c.Key("server-name-input"), &d.serverForm.Name, kit.InputOpt{
			Placeholder: d.t("server.name.placeholder"),
		}).FillWidth().Label(d.t("server.name"))
	})
	if strings.TrimSpace(d.serverForm.URL) != "" && !d.serverForm.IsWorldLink {
		kit.Field(c.Key("server-token-field"), kit.FieldOpt{Label: d.t("server.token")}, func() ui.Element {
			return ui.Row(c).FillWidth().Gap(t.Space(2)).AlignItems(ui.Center).Children(func() {
				tokenInput := kit.TextInputWith(c.Key("server-token-input"), &d.serverForm.Token, kit.InputOpt{}).Grow(1).Shrink(1).MinWidth(0).Label(d.t("server.token"))
				if !d.serverForm.ShowToken {
					tokenInput.Password()
				}
				if tokenInput.Changed() {
					d.serverTestSuccess = ""
					d.serverTestError = nil
				}
				toggleLabel := d.t("server.token.show")
				if d.serverForm.ShowToken {
					toggleLabel = d.t("server.token.hide")
				}
				if kit.Button(c.Key("toggle-server-token"), toggleLabel).Shrink(0).Clicked() {
					d.serverForm.ShowToken = !d.serverForm.ShowToken
				}
			})
		})
	}
	// 2. 握手结果在底部操作区上方显示。
	if d.serverTestSuccess != "" {
		ui.Row(c).Gap(t.Space(2)).AlignItems(ui.Center).Children(func() {
			kit.StatusDot(c, t.Colors.Success)
			t.TextRole(ui.Text(c, d.serverTestSuccess), kit.TextCaption).TextColor(t.Colors.Success).Shrink(1)
		})
	}
	if d.serverTestError != nil {
		d.errorMessageView(c, d.serverTestError)
	}
	// 3. 左侧测试地址与令牌，右侧返回或保存。
	ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Padding(t.Space(2), 0, 0, 0).Gap(t.Space(2)).Children(func() {
		ui.Row(c).Gap(t.Space(2)).AlignItems(ui.Center).Children(func() {
			testLabel := d.t("server.test")
			if d.serverTestPending {
				testLabel = d.t("server.testing")
			}
			if kit.Button(c.Key("test-server-connection"), testLabel).Disabled(d.serverTestPending || strings.TrimSpace(d.serverForm.URL) == "").Clicked() {
				d.startServerConnectionTest()
			}
			if d.serverTestPending {
				kit.Spinner(c, kit.IconSizeDefault)
			}
		})
		ui.Row(c).Gap(t.Space(2)).AlignItems(ui.Center).Children(func() {
			if kit.Button(c.Key("server-form-back"), d.t("server.back")).Clicked() {
				d.cancelServerTest()
				d.serverFormOpen = false
			}
			if kit.Button(c.Key("server-save-only"), d.t("server.save.only")).Disabled(strings.TrimSpace(d.serverForm.URL) == "").Clicked() {
				d.saveServerForm(false)
			}
			if kit.PrimaryButton(c.Key("server-save-switch"), d.t("server.save.and.switch")).Disabled(strings.TrimSpace(d.serverForm.URL) == "").Clicked() {
				d.saveServerForm(true)
			}
		})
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
		if !slices.Contains(d.preferences.HiddenServers, profile.ID) {
			return d.t("sidebar.server.limit")
		}
		return ""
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

// sidebarDisplayMenu 绘制视图、来源、服务器可见性和排序复位。
func (d *Desktop) sidebarDisplayMenu(c *ui.Context, trigger ui.Element, archiveAction string) {
	// 1. 切换视图或来源，保持当前阅读。
	wasOpen := d.sidebarMenuOpen
	if trigger.Clicked() || !wasOpen && (trigger.Shortcut(0, ui.KeyDown) || trigger.Shortcut(0, ui.KeyUp)) {
		d.sidebarMenuOpen = !d.sidebarMenuOpen
	}
	var firstRow ui.Element
	serverMenuPopover(c, trigger, &d.sidebarMenuOpen, 230, func() {
		if archiveAction != "" {
			firstRow = kit.ListRow(c.Key("archive"), kit.ListRowOpt{Title: archiveAction}).Role(ui.RoleMenuItem)
			if firstRow.Clicked() {
				d.sidebarMenuOpen = false
				d.toggleSidebarArchive()
			}
			kit.MenuSeparator(c)
		}
		for _, view := range []string{"directory", "time"} {
			checked := d.preferences.SidebarView == view
			row := kit.ListRow(c.Key(view), kit.ListRowOpt{Title: d.t("sidebar.view." + view), Selected: checked}).Role(ui.RoleMenuItemRadio).Checked(checked)
			if !firstRow.Valid() {
				firstRow = row
			}
			if row.Clicked() && !checked {
				d.preferences.SidebarView = view
				d.savePreferencesWithToast()
				d.scheduleSidebarPages(false, nil, nil)
			}
		}
		kit.MenuSeparator(c)
		for _, source := range []string{"local", "world", "all"} {
			checked := d.sidebarSource == source
			if kit.ListRow(c.Key(source), kit.ListRowOpt{Title: d.t("sidebar.source." + source), Selected: checked}).Role(ui.RoleMenuItemRadio).Checked(checked).Clicked() && !checked {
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
			}
		}
		// 2. 保留至少一个勾选档案；右侧不受隐藏影响。
		kit.MenuSeparator(c)
		profiles := d.getServerProfiles()
		visible := 0
		for _, profile := range profiles {
			if !slices.Contains(d.preferences.HiddenServers, profile.ID) {
				visible++
			}
		}
		for _, profile := range profiles {
			checked := !slices.Contains(d.preferences.HiddenServers, profile.ID)
			name, _ := getServerDisplay(profile)
			if server := d.serverConnections[profile.ID]; server != nil {
				name = d.getServerProfileName(server)
			}
			status := d.getSidebarServerStatus(profile)
			row := kit.ListRow(c.Key("server:"+profile.ID), kit.ListRowOpt{Title: name, Description: status, Selected: checked, Disabled: checked && visible == 1}).Role(ui.RoleMenuItemCheckBox).Checked(checked)
			if row.Clicked() {
				if checked {
					d.preferences.HiddenServers = append(d.preferences.HiddenServers, profile.ID)
				} else {
					d.preferences.HiddenServers = slices.DeleteFunc(d.preferences.HiddenServers, func(id string) bool { return id == profile.ID })
				}
				d.updateServerConnections()
				d.scheduleSidebarPages(false, nil, nil)
				d.savePreferencesWithToast()
			}
		}
		if len(d.preferences.ProjectManualOrder) != 0 {
			kit.MenuSeparator(c)
			if kit.ListRow(c.Key("reset-order"), kit.ListRowOpt{Title: d.t("sidebar.order.reset")}).Role(ui.RoleMenuItem).Clicked() {
				d.preferences.ProjectManualOrder = nil
				d.savePreferencesWithToast()
			}
		}
	})
	// 3. 打开时聚焦第一项。
	trigger.Expanded(d.sidebarMenuOpen)
	if !wasOpen && d.sidebarMenuOpen {
		firstRow.Focus().ScrollIntoView()
	}
}
