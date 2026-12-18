package app

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/world"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
	"github.com/skip2/go-qrcode"
)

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
	d.worldEditPage = false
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
			d.worldSaved = &result
			d.worldInviteCode = ""
			d.resetWorldDraft()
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
	d.worldNewTarget = worldprotocol.AdvertisedTarget{Name: "default", Visibility: "domain"}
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
	switchRow := func(title string, value *bool, enabled, running, registered bool) {
		state, color := d.t("world.stopped"), t.Colors.TextSecondary
		switch {
		case enabled != running:
			state, color = d.t("world.pending"), t.Colors.Warning
		case title == d.t("world.node") && d.worldStatus.Revoked:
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
		kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: state, Description: hint, Control: func() {
			kit.StatusDot(color).Label(state)
			on := ui.NewSignal(*value)
			kit.Switch(on, "").Label(title).Disabled(!registered || d.worldSaving).OnChange(func() {
				*value = on.Peek()
				if value == &d.worldDraft.RemoteAccess.Enabled && *value && len(d.worldDraft.Relays) == 0 {
					d.worldDraft.Relays = []string{"https://open.vaa.la"}
				}
				if value == &s.Enabled && !*value && d.worldDraft.RelayMode == "domain" {
					d.worldDraft.RelayMode = "off"
				}
				d.settingsChanged.Notify()
			})
		}})
	}
	names := make([]string, 0, len(d.agents))
	for _, info := range d.agents {
		names = append(names, info.Name)
	}
	// 输入和附属按钮共用一列，和模型服务表单的控件起点对齐。
	controls := func(content func()) {
		ui.Row().Style(style.Width(settingInputWidth), style.Gap(t.Space(2)), style.Align(style.Center)).Children(content)
	}
	choice := func(label string, value *string, options []kit.SelectOption) {
		selected := ui.NewSignal(*value)
		kit.Select(selected, kit.SelectOpt{Label: label, Bordered: true, Options: options}).OnChange(func() { *value = selected.Peek(); d.settingsDraftChanged.Notify() }).Style(style.Grow(1), style.Shrink(1), style.MinWidth(0))
	}
	kit.SettingSection(d.t("world.node"), func() {
		switchRow(d.t("world.node"), &n.Enabled, saved.Settings.Node.Enabled, saved.Running.NodeEnabled, registered)
		if !registered {
			d.worldJoinFields(nil)
			kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: d.t("world.joinInfo"), Description: "", Control: func() {
				kit.PrimaryButton(d.t("world.join")).Disabled(func() bool { d.settingsDraftChanged.Get(); return !d.canJoinWorld() || d.worldSaving }).OnClick(func() {
					d.confirmWorldSave(true)
					d.settingsChanged.Notify()
				})
			}})
			return
		}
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
		kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: addr, Description: detail, Control: func() {
			kit.Button(action).OnClick(func() {
				d.worldChangeOpen = true
				d.dialogsChanged.Notify()
			})
		}})
		kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: d.t("world.defaultAgent"), Description: "", Control: func() {
			controls(func() {
				choice(d.t("world.defaultAgent"), &n.DefaultTarget, selectOptions(append([]string{""}, names...), append([]string{d.t("world.auto")}, names...)))
			})
		}})
	})
	kit.SettingSection(d.t("world.remoteAccess"), func() {
		remote := &d.worldDraft.RemoteAccess

		switchRow(d.t("world.remoteAccess"), &remote.Enabled, saved.Settings.RemoteAccess.Enabled, saved.Running.RemoteAccessEnabled, true)
		if remote.Enabled {
			d.settingInputRow("world-machine-name", d.t("world.machineName"), "", &remote.Name, settingInputOpt{})
			for _, relay := range d.worldStatus.RemoteAccessRelays {
				if relay.Connected {
					kit.InlineHintWith(strings.Replace(relay.URL, "ws", "http", 1)+"  "+d.t("connected"), false, kit.InlineHintOpt{Flush: true})
					break
				}
			}
			link := d.worldStatus.RemoteAccessURL
			if link != "" {
				ui.Row().Style(style.Gap(t.Space(2)), style.Padding(t.Space(2), 0), style.Align(style.Center)).Children(func() {
					t.TextRole(ui.Text(link), kit.TextCode).Style(style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.Shrink(1), style.MinWidth(0))
					kit.IconButtonTip(kit.IconCopy, d.t("world.copyLink")).OnClick(func() {
						c.WriteClipboard(link)
					})
				})
				if d.worldQR != nil {
					ui.Image(func() ui.ImageSource { return d.worldQR }).Fit(ui.Contain).Style(style.Width(kit.GetTheme().Space(40)), style.Height(kit.GetTheme().Space(40)), style.AlignSelf(style.Start))
				}
				kit.InlineHintWith(d.t("world.trustHint"), false, kit.InlineHintOpt{Flush: true})
			}
			page := d.worldDraft.WebURL
			if page == "" && link != "" {
				if u, err := url.Parse(link); err == nil {
					page = u.Scheme + "://" + u.Host
				}
			}
			if page == "" {
				page = world.SelectRemoteAccessPage("", d.worldDraft.Relays, n.DirectURLs)
			}
			label := page
			if world.IsLocalPageURL(page) && page != "" {
				label += "  " + d.t("world.localOnly")
			}
			kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindText, Title: d.t("world.webURL"), Description: label, Control: func() {
				kit.Button(d.t("world.editPage")).OnClick(func() {
					d.worldEditPage = !d.worldEditPage
					d.settingsChanged.Notify()
				})
			}})
			if d.worldEditPage {
				d.settingInputRow("world-web-url", d.t("world.webURL"), "", &d.worldDraft.WebURL, settingInputOpt{})
			}
		}
	})
	kit.SettingSection(d.t("world.relays"), func() {
		home := ""
		if saved.Running.NodeEnabled {
			home = n.ServerURL
		}
		relayURLs := append([]string{home}, d.worldDraft.Relays...)
		relayKey := func(address string) string { key, _ := world.GetWorldSocketURL(address, ""); return key }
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
		total, online := 0, 0
		for _, base := range relayURLs {
			if base != "" {
				total++
				if connected[relayKey(base)] {
					online++
				}
			}
		}
		kit.InlineHintWith(fmt.Sprintf(d.t("world.relaySummary"), total, online), false, kit.InlineHintOpt{Flush: true})
		kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindText, Title: d.t("world.relayURL"), Description: "", Control: func() {
			controls(func() {
				d.settingsTextInput(&d.worldNewRelay, kit.InputOpt{}).Placeholder("https://open.vaa.la").Label(d.t("world.relayURL")).Style(style.Grow(1), style.Shrink(1), style.MinWidth(0))
				kit.Button(d.t("world.add")).Disabled(func() bool {
					d.settingsDraftChanged.Get()
					raw := strings.TrimSpace(d.worldNewRelay)
					normalized := relayKey(raw)
					return raw == "" || slices.ContainsFunc(relayURLs, func(existing string) bool { return relayKey(existing) == normalized })
				}).OnClick(func() {
					d.worldDraft.Relays = append(d.worldDraft.Relays, strings.TrimSpace(d.worldNewRelay))
					d.worldNewRelay = ""
					d.settingsChanged.Notify()
				})
			})
		}})
		for i, base := range relayURLs {
			if base == "" {
				continue
			}
			row := "relay-" + strconv.Itoa(i)
			ui.Row().Key(row).Style(style.Gap(t.Space(2)), style.Padding(t.Space(2), 0), style.Align(style.Center)).Children(func() {
				color, label := t.Colors.TextSecondary, d.t("world.disconnected")
				if connected[relayKey(base)] {
					color, label = t.Colors.Success, d.t("connected")
				}
				kit.StatusDot(color).Label(label)
				t.TextRole(ui.Text(base), kit.TextCode).Style(style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.Shrink(1), style.MinWidth(0))
				if i == 0 {
					t.TextRole(ui.Text(d.t("world.homeRelay")), kit.TextCaption)
				} else {
					kit.IconButtonTip(kit.IconX, d.t("world.remove")).OnClick(func() { d.worldDraft.Relays = slices.Delete(d.worldDraft.Relays, i-1, i); d.settingsChanged.Notify() })
				}
			})
		}
	})
	kit.SettingSection(d.t("world.relayMode"), func() {
		mode := d.worldDraft.RelayMode
		if mode == "" {
			mode = "off"
			if s.Enabled {
				mode = "domain"
			}
		}
		ui.Row().Style(style.Gap(t.Space(2)), style.Padding(t.Space(2), 0)).Children(func() {
			for _, value := range []string{"off", "domain", "public"} {
				button := kit.Button
				if mode == value {
					button = kit.PrimaryButton
				}
				button(d.t("world.mode_" + value)).Disabled(value == "domain" && !s.Enabled).OnClick(func() {
					d.worldDraft.RelayMode = value
					d.settingsChanged.Notify()
				})
			}
		})
	})
	kit.SettingSection(d.t("world.server"), func() {
		switchRow(d.t("world.server"), &s.Enabled, saved.Settings.Server.Enabled, saved.Running.ServerEnabled, true)
		hint := d.t("world.domainHelp")
		if saved.Settings.Server.IsDatabaseCreated {
			hint += " " + d.t("world.domainHint")
		}
		d.settingInputRow("world-domain", d.t("world.domain"), hint, &s.Domain, settingInputOpt{Placeholder: "home"})
	})
	if registered {
		agents := selectOptions(names, names)
		visibility := selectOptions([]string{"domain", "public"}, []string{"domain", "public"})
		kit.SettingSection(d.t("world.targets"), func() {
			kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: d.t("agent"), Description: "", Control: func() {
				controls(func() {
					choice(d.t("agent"), &d.worldNewTarget.Name, agents)
				})
			}})
			kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: d.t("world.visibility"), Description: "", Control: func() {
				controls(func() {
					choice(d.t("world.visibility"), &d.worldNewTarget.Visibility, visibility)
					kit.Button(d.t("world.add")).Label(d.t("world.add") + "  " + d.t("world.targets")).OnClick(func() {
						n.AdvertiseTargets = append(n.AdvertiseTargets, d.worldNewTarget)
						d.settingsChanged.Notify()
					})
				})
			}})
			if len(n.AdvertiseTargets) == 0 {
				kit.InlineHintWith(d.t("world.targetsEmpty"), false, kit.InlineHintOpt{Flush: true})
			}
			for i := range n.AdvertiseTargets {
				target := &n.AdvertiseTargets[i]
				row := "target" + strconv.Itoa(i)
				ui.Row().Key(row).Style(style.Padding(t.Space(2), 0), style.Gap(t.Space(2)), style.Align(style.Center)).Children(func() {
					choice(d.t("agent"), &target.Name, agents)
					choice(d.t("world.visibility"), &target.Visibility, visibility)
					d.settingsTextInput(&target.Description, kit.InputOpt{}).Placeholder(d.t("world.description")).Label(d.t("world.description")).Style(style.Grow(2), style.Shrink(1), style.MinWidth(0))
					kit.IconButtonTip(kit.IconX, d.t("world.remove")).OnClick(func() {
						n.AdvertiseTargets = slices.Delete(n.AdvertiseTargets, i, i+1)
						d.settingsChanged.Notify()
					})
				})
			}
		})
		kit.SettingSection(d.t("world.direct"), func() {
			kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindText, Title: d.t("world.direct"), Description: "", Control: func() {
				controls(func() {
					d.settingsTextInput(&d.worldNewDirectURL, kit.InputOpt{}).Label(d.t("world.direct")).Style(style.Grow(1), style.Shrink(1), style.MinWidth(0))

					kit.Button(d.t("world.add")).Label(d.t("world.add") + "  " + d.t("world.direct")).Disabled(func() bool { d.settingsDraftChanged.Get(); return strings.TrimSpace(d.worldNewDirectURL) == "" }).OnClick(func() {
						n.DirectURLs = append(n.DirectURLs, strings.TrimSpace(d.worldNewDirectURL))
						d.worldNewDirectURL = ""
						d.settingsChanged.Notify()
					})
				})
			}})
			kit.InlineHintWith(d.t("world.directHint"), false, kit.InlineHintOpt{Flush: true})
			for i := range n.DirectURLs {
				row := "url" + strconv.Itoa(i)
				ui.Row().Key(row).Style(style.Padding(t.Space(2), 0), style.Gap(t.Space(2)), style.Align(style.Center)).Children(func() {
					d.settingsTextInput(&n.DirectURLs[i], kit.InputOpt{}).Label(d.t("world.direct")).Style(style.Grow(1), style.Shrink(1), style.MinWidth(0))
					kit.IconButtonTip(kit.IconX, d.t("world.remove")).OnClick(func() {
						n.DirectURLs = slices.Delete(n.DirectURLs, i, i+1)
						d.settingsChanged.Notify()
					})
				})
			}
		})
	}
	kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: d.t("world.adminDetails"), Description: "", Control: func() {
		kit.Button(d.t("world.openWeb")).OnClick(func() {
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
		})
	}})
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
			defer d.settingsChanged.Notify()
			if d.closed || client != d.client || request != d.settingsRequest {
				return
			}
			d.worldSaving = false
			d.worldError = err
			d.worldRestarting = err == nil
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
