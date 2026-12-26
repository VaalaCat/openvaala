package app

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/VaalaCat/mygo"
	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/config"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/world"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
	"github.com/skip2/go-qrcode"
)

// clearWorldSettings 丢弃离开的页面或服务器的配置、临时输入和读取。
func (d *Desktop) clearWorldSettings() {
	if d.cancelWorldSettings != nil {
		d.cancelWorldSettings()
		d.cancelWorldSettings = nil
	}
	d.worldSaved, d.worldDraft = nil, config.WorldSettings{}
	d.worldStatus, d.worldQR = world.NodeStatus{}, nil
	d.worldInviteCode, d.worldNewRelay, d.worldNewDirectURL = "", "", ""
	d.worldTargetName, d.worldAddingTarget = "", false
	d.worldChangeOpen, d.worldRestarting, d.worldSaving, d.worldError = false, false, false, nil
	if d.confirmOpen && (d.confirm.Kind == "world-save" || d.confirm.Kind == "world-join") {
		d.confirmOpen = false
		d.dialogsChanged.Notify()
	}
}

func (d *Desktop) loadWorldSettings() {
	if d.client == nil {
		return
	}
	if d.cancelWorldSettings != nil {
		d.cancelWorldSettings()
	}
	ctx, cancel := context.WithCancel(cmp.Or(d.foregroundCtx, d.ctx))
	d.cancelWorldSettings = cancel
	d.worldStatus = world.NodeStatus{}
	d.worldQR = nil
	client := d.client
	d.settingsLoading = true
	d.tasks.Go(func() {
		result, err := client.GetWorldSettings(ctx)
		d.window.Update(func() {
			defer d.settingsChanged.Notify()
			if ctx.Err() != nil {
				return
			}
			d.settingsLoading = false
			d.settingsError = err
			if err != nil {
				return
			}
			dirty := d.worldSaved != nil && (d.isWorldDirty() || d.worldNewDirectURL != "" || d.worldNewRelay != "" || d.worldInviteCode != "")
			d.worldSaved = &result
			if !dirty {
				d.resetWorldDraft()
			}
			if d.worldRestarting {
				d.worldRestarting = false
				d.showSuccess(d.t("world.restarted"), "")
			}
		})
		if err != nil || (!result.Running.NodeEnabled && !result.Running.ServerEnabled && !result.Running.RemoteAccessEnabled) {
			return
		}
		// 设置页打开期间刷新运行状态，保留用户正在编辑的设置草稿。
		for ctx.Err() == nil {
			status, err := client.GetWorldStatus(ctx)
			d.window.Update(func() {
				if ctx.Err() == nil {
					if err == nil && reflect.DeepEqual(d.worldStatus, status) {
						return
					}
					defer d.settingsChanged.Notify()
					if err != nil {
						d.worldStatus = world.NodeStatus{}
						d.worldQR = nil
					} else {
						if status.RemoteAccessURL != d.worldStatus.RemoteAccessURL {
							d.worldQR = worldQRCode(status.RemoteAccessURL)
						}
						d.worldStatus = status
					}
				}
			})
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
		}
	})
}

func (d *Desktop) resetWorldDraft() {
	d.worldAddingTarget = false
	if !slices.ContainsFunc(d.worldSaved.Settings.Node.AdvertiseTargets, func(target worldprotocol.AdvertisedTarget) bool { return target.Name == d.worldTargetName }) {
		d.worldTargetName = ""
	}
	d.worldNewDirectURL = ""
	d.worldNewRelay = ""
	d.worldDraft = d.worldSaved.Settings
	d.worldDraft.Relays = slices.Clone(d.worldDraft.Relays)
	n := &d.worldDraft.Node
	n.DirectURLs = slices.Clone(n.DirectURLs)
	n.AdvertiseTargets = slices.Clone(n.AdvertiseTargets)
	d.worldError = nil
}

func (d *Desktop) isWorldDirty() bool {
	return d.page == "world" && d.worldSaved != nil && !reflect.DeepEqual(d.worldSaved.Settings, d.worldDraft)
}

func (d *Desktop) worldSettingsView() {
	c := ui.Current()
	if d.worldSaved == nil {
		return
	}
	if d.worldRestarting {
		kit.InlineHint(d.t("world.restarting"), true)
		return
	}
	n, s := &d.worldDraft.Node, &d.worldDraft.Server
	registered := n.ServerURL != ""
	saved := d.worldSaved
	if d.worldError != nil {
		d.errorMessageView(d.worldError)
	}
	t := kit.GetTheme()
	checkRow := func(title string, value *bool, enabled, running, registered bool) {
		state, color := d.t("world.stopped"), t.Colors.TextSecondary
		switch {
		case enabled != running:
			state, color = d.t("world.pending"), t.Colors.Warning
		case value == &n.Enabled && d.worldStatus.Revoked:
			state, color = fmt.Sprintf(d.t("world.revoked"), n.Domain), t.Colors.Warning
		case !registered:
			state = d.t("world.unjoined")
		case running:
			state, color = d.t("world.running"), t.Colors.Success
		}
		hint := ""
		if !registered {
			hint = d.t("world.joinFirst")
		}
		on := ui.NewSignal(*value)
		kit.FormRow(kit.FormRowOpt{Title: title, Description: hint, Check: on, Disabled: func() bool { return !registered || d.worldSaving }, Trailing: func() { kit.StatusDot(color); kit.SettingValue(state) }}).OnChange(func() {
			*value = on.Peek()
			if value == &d.worldDraft.RemoteAccess.Enabled && *value && len(d.worldDraft.Relays) == 0 {
				d.worldDraft.Relays = []string{"https://open.vaa.la"}
			}
			if value == &s.Enabled && !*value && d.worldDraft.RelayMode == "domain" {
				d.worldDraft.RelayMode = "off"
			}
			d.settingsChanged.Notify()
		})
	}
	names := make([]string, 0, len(d.agents))
	for _, info := range d.agents {
		names = append(names, info.Name)
	}
	if index := slices.IndexFunc(n.AdvertiseTargets, func(target worldprotocol.AdvertisedTarget) bool { return target.Name == d.worldTargetName }); index >= 0 {
		d.worldTargetEditor(index, names)
		return
	}
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("world.node")}, func() {
		if !registered {
			d.worldJoinFields(nil)
			kit.FormRow(kit.FormRowOpt{Title: d.t("world.join"), Action: func() { d.confirmWorldSave(true); d.settingsChanged.Notify() }, Disabled: func() bool { d.settingsDraftChanged.Get(); return !d.canJoinWorld() || d.worldSaving }})
			return
		}
		checkRow(d.t("world.node.enable"), &n.Enabled, saved.Settings.Node.Enabled, saved.Running.NodeEnabled, true)
		d.settingChoiceRow(d.t("world.defaultAgent"), &n.DefaultTarget, kit.SelectOpt{Options: selectOptions(append([]string{""}, names...), append([]string{d.t("world.auto")}, names...))})
		addr, detail := n.Name+"@"+n.Domain, n.ServerURL
		if live := d.worldStatus; live.Enabled {
			addr = live.NodeAddr
			label := d.t("world.disconnected")
			if live.Connected {
				label = d.t("connected")
			}
			detail = live.ServerURL + "  " + label
			if live.PendingOutboxCount > 0 {
				detail += "  " + fmt.Sprintf(d.t("world.pendingMessages"), live.PendingOutboxCount)
			}
		}
		action := d.t("world.change")
		if d.worldStatus.Revoked {
			action = d.t("world.rejoin")
			detail = d.t("world.revokedHelp")
		}
		kit.FormRow(kit.FormRowOpt{Title: addr, Description: detail, Trailing: func() {
			kit.SettingButton(action).OnClick(func() {
				d.worldChangeOpen = true
				d.dialogsChanged.Notify()
			})
		}})
	})
	link := d.worldStatus.RemoteAccessURL
	remoteFooter := ""
	if d.worldDraft.RemoteAccess.Enabled && link != "" {
		remoteFooter = d.t("world.trustHint")
	}
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("world.remoteAccess"), Footer: remoteFooter}, func() {
		remote := &d.worldDraft.RemoteAccess
		checkRow(d.t("world.remoteAccess.enable"), &remote.Enabled, saved.Settings.RemoteAccess.Enabled, saved.Running.RemoteAccessEnabled, true)
		if !remote.Enabled {
			return
		}
		d.settingInputRow("world-machine-name", d.t("world.machineName"), "", &remote.Name, settingInputOpt{})
		page := d.worldDraft.WebURL
		if page == "" && link != "" {
			if u, err := url.Parse(link); err == nil {
				page = u.Scheme + "://" + u.Host
			}
		}
		if page == "" {
			page = worldpeer.SelectRemoteAccessPage("", d.worldDraft.Relays, n.DirectURLs)
		}
		hint := ""
		if page != "" && worldpeer.IsLocalPageURL(page) {
			hint = d.t("world.localOnly")
		}
		d.settingInputRow("world-web-url", d.t("world.webURL"), hint, &d.worldDraft.WebURL, settingInputOpt{Placeholder: page})
		if link != "" {
			kit.FormRow(kit.FormRowOpt{Title: d.t("world.remoteAccess.link"), Description: link, Trailing: func() {
				kit.SettingIconButton(kit.IconCopy, d.t("world.copyLink")).OnClick(func() { c.WriteClipboard(link) })
			}})
			if d.worldQR != nil {
				kit.FormRow(kit.FormRowOpt{Body: func() {
					ui.Image(func() ui.ImageSource { return d.worldQR }).Fit(ui.Contain).Style(style.Width(t.Space(40)), style.Height(t.Space(40)), style.AlignSelf(style.Start))
				}})
			}
		}
	})
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("world.relays")}, func() {
		home := ""
		if saved.Running.NodeEnabled {
			home = n.ServerURL
		}
		relayURLs := append([]string{home}, d.worldDraft.Relays...)
		relayKey := func(address string) string { key, _ := worldpeer.GetWorldSocketURL(address, ""); return key }
		attachments := d.worldStatus.RemoteAccessRelays
		if saved.Running.NodeEnabled || !saved.Running.RemoteAccessEnabled {
			attachments = d.worldStatus.RelayAttachments
		}
		connected := map[string]bool{}
		for _, r := range attachments {
			if r.Connected {
				connected[relayKey(r.URL)] = true
			}
		}
		for i, base := range relayURLs {
			if base == "" {
				continue
			}
			kit.FormRow(kit.FormRowOpt{Title: base, Trailing: func() {
				color, label := t.Colors.TextSecondary, d.t("world.disconnected")
				if connected[relayKey(base)] {
					color, label = t.Colors.Success, d.t("connected")
				}
				kit.StatusDot(color)
				kit.SettingValue(label)
				if i == 0 {
					kit.SettingValue(d.t("world.homeRelay"))
				} else {
					kit.SettingIconButton(kit.IconX, d.t("world.remove")).OnClick(func() { d.worldDraft.Relays = slices.Delete(d.worldDraft.Relays, i-1, i); d.settingsChanged.Notify() })
				}
			}})
		}
		d.settingAddRow(d.t("world.relayURL"), "", &d.worldNewRelay, func() bool {
			raw := strings.TrimSpace(d.worldNewRelay)
			normalized := relayKey(raw)
			return raw == "" || slices.ContainsFunc(relayURLs, func(existing string) bool { return existing != "" && relayKey(existing) == normalized })
		}, func() {
			d.worldDraft.Relays = append(d.worldDraft.Relays, strings.TrimSpace(d.worldNewRelay))
			d.worldNewRelay = ""
			d.settingsChanged.Notify()
		})
	})
	kit.SettingSection(kit.SettingSectionOpt{}, func() {
		mode := d.worldDraft.RelayMode
		if mode == "" {
			mode = "off"
			if s.Enabled {
				mode = "domain"
			}
		}
		selected := ui.NewSignal(mode)
		options := []kit.SelectOption{{Value: "off", Label: d.t("world.mode_off")}, {Value: "domain", Label: d.t("world.mode_domain"), Disabled: !s.Enabled}, {Value: "public", Label: d.t("world.mode_public")}}
		kit.FormRow(kit.FormRowOpt{Title: d.t("world.relayMode"), Select: selected, Choices: kit.SelectOpt{Options: options}}).OnChange(func() { d.worldDraft.RelayMode = selected.Peek(); d.settingsDraftChanged.Notify() })
	})
	domainFooter := d.t("world.domainHelp")
	if saved.Settings.Server.IsDatabaseCreated {
		domainFooter += "\n" + d.t("world.domainHint")
	}
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("world.server"), Footer: domainFooter}, func() {
		checkRow(d.t("world.server.enable"), &s.Enabled, saved.Settings.Server.Enabled, saved.Running.ServerEnabled, true)
		d.settingInputRow("world-domain", d.t("world.domain"), "", &s.Domain, settingInputOpt{Placeholder: "home"})
	})
	if registered {
		kit.SettingSection(kit.SettingSectionOpt{Title: d.t("world.targets")}, func() {
			for _, target := range n.AdvertiseTargets {
				kit.FormRow(kit.FormRowOpt{Title: target.Name, Description: target.Description, Open: func() { d.worldTargetName, d.worldAddingTarget = target.Name, false; d.settingsChanged.Notify() }, Trailing: func() { kit.SettingValue(d.t("world.visibility." + target.Visibility)) }})
			}
			available := slices.DeleteFunc(slices.Clone(names), func(name string) bool {
				return slices.ContainsFunc(n.AdvertiseTargets, func(target worldprotocol.AdvertisedTarget) bool { return target.Name == name })
			})
			kit.FormRow(kit.FormRowOpt{Title: d.t("world.target.add"), Disabled: func() bool { return len(available) == 0 }, Open: func() {
				name := available[0]
				if slices.Contains(available, "default") {
					name = "default"
				}
				n.AdvertiseTargets = append(n.AdvertiseTargets, worldprotocol.AdvertisedTarget{Name: name, Visibility: "domain"})
				d.worldTargetName, d.worldAddingTarget = name, true
				d.settingsChanged.Notify()
			}})
		})
		kit.SettingSection(kit.SettingSectionOpt{Title: d.t("world.direct"), Footer: d.t("world.directHint")}, func() {
			for i, address := range n.DirectURLs {
				kit.FormRow(kit.FormRowOpt{Title: address, Trailing: func() {
					kit.SettingIconButton(kit.IconX, d.t("world.remove")).OnClick(func() { n.DirectURLs = slices.Delete(n.DirectURLs, i, i+1); d.settingsChanged.Notify() })
				}})
			}
			d.settingAddRow(d.t("world.direct"), "", &d.worldNewDirectURL, func() bool { return strings.TrimSpace(d.worldNewDirectURL) == "" }, func() {
				n.DirectURLs = append(n.DirectURLs, strings.TrimSpace(d.worldNewDirectURL))
				d.worldNewDirectURL = ""
				d.settingsChanged.Notify()
			})
		})
	}
	kit.SettingSection(kit.SettingSectionOpt{}, func() {
		kit.FormRow(kit.FormRowOpt{Title: d.t("world.adminDetails"), Open: func() {
			u, err := url.Parse(d.connectedServer.URL)
			if err == nil {
				if !strings.HasPrefix(u.Fragment, "world=") {
					u.Scheme = strings.Replace(u.Scheme, "ws", "http", 1)
					u.Path, u.RawPath = "/web/v1/", ""
					u.Fragment = "token=" + url.QueryEscape(d.connectedServer.Token)
				}
				u.Path = strings.TrimRight(u.Path, "/") + "/s/" + d.serverID + "/settings/world-admin"
				u.RawQuery = "tab=admin"
				err = mygo.Shell.OpenExternal(u.String())
			}
			if err != nil {
				d.showFailure(err)
			}
		}})
	})
}

// worldTargetEditor 使用 World 草稿编辑一项通告目标。
func (d *Desktop) worldTargetEditor(index int, names []string) {
	targets := &d.worldDraft.Node.AdvertiseTargets
	target := &(*targets)[index]
	kit.SettingSection(kit.SettingSectionOpt{}, func() {
		names := slices.DeleteFunc(slices.Clone(names), func(name string) bool {
			return name != target.Name && slices.ContainsFunc(*targets, func(other worldprotocol.AdvertisedTarget) bool { return other.Name == name })
		})
		if !slices.Contains(names, target.Name) {
			names = append(names, target.Name)
		}
		selected := ui.NewSignal(target.Name)
		dName := func() {
			target.Name = selected.Peek()
			d.worldTargetName = target.Name
			d.settingsChanged.Notify()
		}
		kit.FormRow(kit.FormRowOpt{Title: d.t("agent"), Select: selected, Choices: kit.SelectOpt{Options: selectOptions(names, names), Searchable: true}}).OnChange(dName)
		d.settingChoiceRow(d.t("world.visibility"), &target.Visibility, kit.SelectOpt{Options: selectOptions([]string{"domain", "public"}, []string{d.t("world.visibility.domain"), d.t("world.visibility.public")})})
		d.settingInputRow("world-target-description", d.t("world.description"), "", &target.Description, settingInputOpt{})
	})
	kit.SettingSection(kit.SettingSectionOpt{}, func() {
		kit.FormRow(kit.FormRowOpt{Title: d.t("world.remove"), Danger: true, Action: func() { *targets = slices.Delete(*targets, index, index+1); d.backFromSettings() }})
	})
}

func (d *Desktop) worldJoinFields(confirm func()) {
	d.settingInputRow("world-invite", d.t("world.invite"), "", &d.worldInviteCode, settingInputOpt{Password: true, OnSubmit: confirm, AutoFocus: confirm != nil && !d.isTouchPlatform()})
}

func (d *Desktop) canJoinWorld() bool {
	return strings.TrimSpace(d.worldInviteCode) != ""
}

func (d *Desktop) confirmWorldSave(join bool) {
	d.worldChangeOpen = false
	kind := "world-save"
	if join {
		kind = "world-join"
	}
	d.confirm = confirmation{Kind: kind}
	d.confirmError = nil
	d.confirmOpen = true
	d.dialogsChanged.Notify()
}

func (d *Desktop) worldRestartWarning() string {
	warning := d.t("world.warning")
	if d.worldSaved.Settings.Server.IsDatabaseCreated && d.worldDraft.Server.Domain != d.worldSaved.Settings.Server.Domain {
		warning += "\n" + fmt.Sprintf(d.t("world.archive"), d.worldDraft.Server.Domain)
	}
	return warning
}

func (d *Desktop) saveWorldSettings(join bool) {
	client, request := d.client, d.settingsRequest
	params := runtimeprotocol.SetWorldParams{Settings: d.worldDraft}
	params.Settings.Relays = slices.Clone(params.Settings.Relays)
	params.Settings.Node.AdvertiseTargets = slices.Clone(params.Settings.Node.AdvertiseTargets)
	params.Settings.Node.DirectURLs = slices.Clone(params.Settings.Node.DirectURLs)
	if join {
		params.Join = &runtimeprotocol.WorldJoinParams{InviteCode: d.worldInviteCode}
	}
	d.worldSaving = true
	d.worldError = nil
	d.confirmOpen = false
	d.tasks.Go(func() {
		_, err := client.SetWorldSettings(d.ctx, params)
		d.window.Update(func() {
			if d.closed {
				return
			}
			if client != d.client || request != d.settingsRequest {
				if err != nil {
					d.showFailure(err)
				}
				return
			}
			defer d.settingsChanged.Notify()
			d.worldSaving = false
			d.worldError = err
			d.worldRestarting = err == nil
			if err == nil && d.worldSaved != nil {
				d.worldSaved.Settings = params.Settings
				if params.Join != nil && d.worldInviteCode == params.Join.InviteCode {
					d.worldInviteCode = ""
				}
			}
		})
	})
}

// worldQRCode 将远程访问链接编码为桌面可以显示的图片。
func worldQRCode(link string) ui.ImageSource {
	if link == "" {
		return nil
	}
	data, err := qrcode.Encode(link, qrcode.Low, 320)
	if err != nil {
		return nil
	}
	image, _ := ui.DecodeImage(data)
	return image
}
