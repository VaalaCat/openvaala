package app

import (
	"cmp"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/config"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
)

var executorIDRegexp = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// isBuiltinExecutorID ID 是否为保留的内置 Executor？
func isBuiltinExecutorID(id string) bool {
	return id == defs.LocalExecutorID || id == config.BuiltinExecutorID || id == defs.MemoryExecutorID
}

// loadExecutorConfigs 读取 executors/*.yaml 里的原样 Executor 配置，保留正在编辑的未保存草稿。
func (d *Desktop) loadExecutorConfigs() {
	if d.client == nil || d.executorConfigsLoading {
		return
	}
	d.executorConfigsLoading = true
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	d.tasks.Go(func() {
		result, err := client.ListExecutorConfigs(ctx)
		if d.window == nil {
			return
		}
		d.window.Update(func() {
			defer d.settingsChanged.Notify()
			if !d.isForegroundServerRequest(server, foreground) {
				return
			}
			d.executorConfigsLoading = false
			d.executorConfigsError = err
			if err != nil {
				return
			}
			d.executorConfigs = append(result.Executors, defs.ExecutorConfig{
				ID: defs.LocalExecutorID, Kind: defs.ExecutorKindLocal, Desktop: result.LocalDesktop,
			})
			if d.executorDraft != nil && d.executorDraft.ReadOnly == nil && d.executorDraft.EditingID != "" {
				for _, cfg := range d.executorConfigs {
					if cfg.ID == d.executorDraft.EditingID {
						fresh := executorToDraft(cfg)
						if d.isExecutorDirty() {
							if !reflect.DeepEqual(fresh, d.executorBaseline) {
								d.showToast(kit.ToastOpt{Title: d.t("configuration.changed.externally.your.draft.is.preserved"), Kind: kit.ToastInfo})
							}
						} else {
							d.executorDraft = fresh
							d.executorBaseline = cloneExecutorDraft(fresh)
						}
						break
					}
				}
			}
		})
	})
}

// loadSSHConfigHosts 读取 serve 本机 ~/.ssh/config 里的主机列表（弱依赖：失败静默当空列表处理）。
func (d *Desktop) loadSSHConfigHosts() {
	if d.client == nil {
		return
	}
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	d.tasks.Go(func() {
		hosts, err := client.ListSSHConfigHosts(ctx)
		if d.window == nil {
			return
		}
		d.window.Update(func() {
			defer d.settingsChanged.Notify()
			if !d.isForegroundServerRequest(server, foreground) {
				return
			}
			d.sshConfigHostsLoaded = true
			if err != nil {
				d.sshConfigHosts = nil
				return
			}
			d.sshConfigHosts = hosts
		})
	})
}

// isExecutorDirty 当前 Executor 编辑表单相比基线是否有未保存改动？
func (d *Desktop) isExecutorDirty() bool {
	if d.executorDraft == nil {
		return false
	}
	return !reflect.DeepEqual(d.executorDraft, d.executorBaseline)
}

// executorToDraft 把 ExecutorConfig 转成编辑表单草稿。
func executorToDraft(cfg defs.ExecutorConfig) *executorDraft {
	draft := &executorDraft{
		Kind:               cfg.Kind,
		EditingID:          cfg.ID,
		ID:                 cfg.ID,
		Description:        cfg.Description,
		WorkspaceDirectory: cfg.WorkspaceDirectory,
	}
	if cfg.Kind == defs.ExecutorKindEnvd {
		draft.Capabilities = slices.Clone(cfg.Capabilities)
		if draft.Capabilities == nil {
			draft.DefaultCapabilities = true
			draft.Capabilities = slices.Clone(envdCapabilities)
		}
		if cfg.Envd != nil {
			draft.Shell, draft.OfflineKeep, draft.OfflineWait = cfg.Envd.Shell, cfg.Envd.OfflineKeep, cfg.Envd.OfflineWait
		}
	}
	if cfg.SSH != nil {
		draft.Address = cfg.SSH.Address
		draft.IdentityFile = cfg.SSH.IdentityFile
	}
	if cfg.Desktop != nil {
		draft.VNCAddress = cfg.Desktop.VNCAddress
		draft.VNCPassword = cfg.Desktop.VNCPassword
	}
	return draft
}

// cloneExecutorDraft 复制一份 Executor 草稿作为回滚基线。
func cloneExecutorDraft(draft *executorDraft) *executorDraft {
	if draft == nil {
		return nil
	}
	cloned := *draft
	cloned.Capabilities = slices.Clone(draft.Capabilities)
	return &cloned
}

// openExecutor 打开新建或已有 SSH Executor 的编辑表单；当前草稿有未保存修改时先确认。
func (d *Desktop) openExecutor(cfg defs.ExecutorConfig, editingID string) {
	if d.isExecutorDirty() {
		d.confirm = confirmation{Kind: "select-executor", Executor: cfg, ExecutorID: editingID}
		d.confirmOpen = true
		d.dialogsChanged.Notify()
		return
	}
	draft := executorToDraft(cfg)
	draft.EditingID = editingID
	d.executorDraft = draft
	d.executorBaseline = cloneExecutorDraft(draft)
	d.executorError = nil
	d.executorTestSuccess = ""
	d.executorTestError = nil
	d.sshImportSelected = ""
	d.envdCommandsOpen.Set(false)
	d.executorEditorScroll = ui.NewScrollState()
	d.settingsChanged.Notify()
}

// applySSHConfigHost把选中的 ~/.ssh/config 主机项填入新增表单的 ID、SSH 地址和私钥路径。
func (d *Desktop) applySSHConfigHost(alias string) {
	if d.executorDraft == nil || alias == "" {
		return
	}
	index := slices.IndexFunc(d.sshConfigHosts, func(h defs.SSHConfigHost) bool { return h.Alias == alias })
	if index < 0 {
		return
	}
	host := d.sshConfigHosts[index]
	d.executorDraft = cloneExecutorDraft(d.executorDraft)
	if d.executorDraft.EditingID == "" && (strings.TrimSpace(d.executorDraft.ID) == "" || d.executorDraft.ID == d.sshImportSelected) {
		d.executorDraft.ID = host.Alias
		d.executorDraft.IDError = ""
	}
	d.sshImportSelected = alias
	d.executorDraft.Address = host.Address
	d.executorDraft.IdentityFile = host.IdentityFile
	d.executorTestSuccess = ""
	d.executorTestError = nil
}

// executorsSettingsView 绘制列表；选中的机器由编辑页单独显示。
func (d *Desktop) executorsSettingsView() {
	// 1. 本机开关单独展示，即时保存，不进入编辑草稿。
	ui.Dynamic(func() {
		d.settingsChanged.Get()
		d.connectionChanged.Get()
		if d.executorsError != nil && (d.executors == nil || shouldShowLoadError(d.serverConnection, d.executorsError)) {
			d.errorMessageView(d.executorsError)
			kit.FormRow(kit.FormRowOpt{Title: d.t("retry"), Action: func() { d.executorsRequested = false; d.loadExecutors(d.serverConnection) }})
		}
		if d.executorConfigsError != nil && (d.executorConfigs == nil || shouldShowLoadError(d.serverConnection, d.executorConfigsError)) {
			d.errorMessageView(d.executorConfigsError)
			kit.FormRow(kit.FormRowOpt{Title: d.t("retry"), Action: d.loadExecutorConfigs})
		}
		if computer := d.getThisComputer(d.profileID); computer.Available && d.executorConfigs != nil {
			d.thisComputerSettingsView(computer)
		}
	})
	// 2. 机器行与新增菜单共用同一张卡片，状态通知不重建菜单。
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("executor.section.machines")}, func() {
		ui.Dynamic(func() {
			d.settingsChanged.Get()
			for _, cfg := range d.executorConfigs {
				if cfg.ID == d.getThisComputer(d.profileID).ExecutorID {
					continue
				}
				if cfg.Kind == defs.ExecutorKindEnvd || cfg.Kind == defs.ExecutorKindSSH {
					d.executorListRow(cfg)
				}
			}
		})
		kit.FormRow(kit.FormRowOpt{Title: d.t("executor.add"), Disabled: func() bool { d.settingsChanged.Get(); return d.executorSaving }, Menu: []kit.MenuItem{
			{Title: d.t("executor.connect.ssh"), OnSelect: func() { d.openExecutor(defs.ExecutorConfig{Kind: defs.ExecutorKindSSH}, "") }},
			{Title: d.t("executor.envd.other"), OnSelect: func() { d.openExecutor(defs.ExecutorConfig{Kind: defs.ExecutorKindEnvd}, "") }},
		}})
	})
	// 3. 内置项和只读配置使用同样的下一页入口。
	ui.Dynamic(func() {
		d.settingsChanged.Get()
		if len(d.executors) == 0 {
			return
		}
		kit.SettingSection(kit.SettingSectionOpt{Title: d.t("source.builtin")}, func() {
			for _, info := range d.executors {
				if info.Kind == defs.ExecutorKindEnvd {
					continue
				}
				index := slices.IndexFunc(d.executorConfigs, func(cfg defs.ExecutorConfig) bool { return cfg.ID == info.ID })
				if index >= 0 && info.ID != defs.LocalExecutorID {
					continue
				}
				kit.FormRow(kit.FormRowOpt{Title: info.ID, Description: getSingleLine(cmp.Or(info.Description, info.WorkspaceDirectory)), Open: func() {
					if info.ID == defs.LocalExecutorID {
						cfg := defs.ExecutorConfig{ID: info.ID, Kind: defs.ExecutorKindLocal}
						if index >= 0 {
							cfg = d.executorConfigs[index]
						}
						d.openExecutor(cfg, info.ID)
						return
					}
					d.executorDraft = &executorDraft{ID: info.ID, EditingID: info.ID, ReadOnly: &info}
					d.executorBaseline = cloneExecutorDraft(d.executorDraft)
					d.settingsChanged.Notify()
				}})
			}
		})
	})
}

// executorListRow 显示机器 ID、说明和状态。
func (d *Desktop) executorListRow(cfg defs.ExecutorConfig) {
	description := cmp.Or(cfg.Description, cfg.WorkspaceDirectory)
	if cfg.Description == "" && cfg.SSH != nil {
		description = cmp.Or(cfg.SSH.Address, description)
	}
	kit.FormRow(kit.FormRowOpt{Title: cfg.ID, Description: getSingleLine(description), Open: func() { d.openExecutor(cfg, cfg.ID) }, Trailing: func() {
		if cfg.Kind == defs.ExecutorKindEnvd {
			d.envdStatusView(d.getEnvdStatus(cfg.ID), kit.TextUI)
		} else {
			theme := kit.GetTheme()
			theme.TextRole(ui.Text("SSH"), kit.TextUI).Style(s.TextColor(theme.Colors.TextSecondary))
		}
	}})
}

// thisComputerSettingsView 展示本机接入状态和即时开关。
func (d *Desktop) thisComputerSettingsView(computer ThisComputerState) {
	index := slices.IndexFunc(d.executorConfigs, func(cfg defs.ExecutorConfig) bool { return cfg.ID == computer.ExecutorID })
	connected := ui.NewSignal(computer.Enabled)
	autoStart := ui.NewSignal(computer.AutoStart)
	serverName := d.profileID
	if d.serverConnection != nil {
		serverName = d.getServerProfileName(d.serverConnection)
	}
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("executor.envd.this.computer")}, func() {
		if index >= 0 {
			d.executorListRow(d.executorConfigs[index])
		}
		disabled := func() bool {
			d.settingsChanged.Get()
			d.connectionChanged.Get()
			return d.executorSaving || d.thisComputerConnecting != "" || d.client == nil || d.clientStopped
		}
		kit.FormRow(kit.FormRowOpt{
			Title: d.t("executor.envd.connect.this"), Description: fmt.Sprintf(d.t("executor.envd.connect.this.hint"), serverName),
			Switch: connected, Disabled: disabled,
		}).OnChange(func() {
			complete := func(err error) {
				if err != nil {
					connected.Set(computer.Enabled)
					d.showFailure(err)
				}
				d.settingsChanged.Notify()
			}
			switch {
			case index < 0:
				d.addThisComputer()
				d.settingsChanged.Notify()
			case connected.Peek():
				d.connectThisComputer(cmp.Or(d.foregroundCtx, d.ctx), d.profileID, computer.ExecutorID, complete)
			default:
				complete(d.disconnectThisComputer(d.profileID))
			}
		})
		if index >= 0 {
			kit.FormRow(kit.FormRowOpt{
				Title: d.t("executor.envd.login"), Description: d.t("executor.envd.login.hint"), Switch: autoStart,
			}).OnChange(func() {
				if err := d.setThisComputerAutoStart(autoStart.Peek()); err != nil {
					autoStart.Set(computer.AutoStart)
					d.showFailure(err)
				}
			})
		}
	})
}

// executorFormView 根据草稿显示反向连接、SSH、本机桌面或只读配置。
func (d *Desktop) executorFormView(draft *executorDraft, vncError string) {
	if info := draft.ReadOnly; info != nil {
		kit.SettingSection(kit.SettingSectionOpt{Title: d.t("executor.section.basic")}, func() {
			kit.FormRow(kit.FormRowOpt{Title: d.t("executor.description"), Body: func() { kit.RowDescription(info.Description) }})
			kit.FormRow(kit.FormRowOpt{Title: d.t("workspace.directory"), Body: func() { kit.RowDescription(info.WorkspaceDirectory) }})
		})
		kit.SettingSection(kit.SettingSectionOpt{Title: d.t("raw.data")}, func() {
			kit.FormRow(kit.FormRowOpt{Body: func() { d.jsonView("executor:"+info.ID, info.ID, info, kit.JSONOpt{}) }})
		})
		return
	}
	ui.DynamicOn(func() string {
		d.settingsChanged.Get()
		if d.executorError == nil || d.getExecutorVNCError() != "" {
			return ""
		}
		return d.executorError.Error()
	}, func(message string) {
		if message != "" {
			d.errorMessageView(d.executorError)
		}
	})
	if draft.Kind == defs.ExecutorKindEnvd {
		d.envdEditorView(draft)
		return
	}
	if draft.Kind == defs.ExecutorKindLocal {
		kit.SettingSection(kit.SettingSectionOpt{Title: d.t("executor.desktop")}, func() { d.executorDesktopFields(draft, vncError) })
		return
	}
	// 1. SSH 导入只在新增时出现。
	if draft.EditingID == "" && len(d.sshConfigHosts) > 0 {
		options := make([]kit.SelectOption, 0, len(d.sshConfigHosts))
		for _, host := range d.sshConfigHosts {
			options = append(options, kit.SelectOption{Value: host.Alias, Label: host.Alias, Description: host.Address})
		}
		selected := ui.NewSignal(d.sshImportSelected)
		kit.SettingSection(kit.SettingSectionOpt{}, func() {
			kit.FormRow(kit.FormRowOpt{Title: d.t("executor.ssh.import"), Select: selected, Choices: kit.SelectOpt{Options: options, Searchable: true, Placeholder: d.t("executor.ssh.import.placeholder")}}).Key("ssh-config-host").OnChange(func() { d.applySSHConfigHost(selected.Peek()); d.settingsChanged.Notify() })
		})
	}
	resetTest := func() { d.executorTestSuccess = ""; d.executorTestError = nil }
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("executor.section.basic")}, func() {
		if draft.EditingID == "" {
			d.settingInputRow("executor-id", "ID", "", &draft.ID, settingInputOpt{Error: draft.IDError, Placeholder: "dev-box"}).OnChange(func() { draft.IDError = "" })
		}
		d.settingInputRow("executor-description", d.t("executor.description"), "", &draft.Description, settingInputOpt{Placeholder: d.t("executor.description.placeholder")})
		d.settingInputRow("executor-workspace-dir", d.t("executor.workspace.directory"), "", &draft.WorkspaceDirectory, settingInputOpt{Placeholder: d.t("executor.workspace.directory.placeholder")}).OnChange(resetTest)
	})
	// 2. 连接测试结果留在连接组下面。
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("executor.section.connection"), LiveFooter: func() string {
		d.settingsChanged.Get()
		d.settingsDraftChanged.Get()
		if d.executorTestError == nil && d.executorTestSuccess != "" {
			return fmt.Sprintf(d.t("executor.test.success"), d.executorTestSuccess)
		}
		return ""
	}, FooterVisible: func() bool {
		d.settingsChanged.Get()
		d.settingsDraftChanged.Get()
		return d.executorTestError != nil
	}, FooterContent: func() {
		ui.Dynamic(func() {
			d.settingsChanged.Get()
			if err := d.executorTestError; err != nil {
				d.errorMessageView(err)
			}
		})
	}}, func() {
		d.settingInputRow("executor-ssh-address", d.t("executor.ssh.address"), "", &draft.Address, settingInputOpt{Placeholder: d.t("executor.ssh.address.placeholder")}).OnChange(resetTest)
		d.settingInputRow("executor-ssh-identity", d.t("executor.ssh.identity"), "", &draft.IdentityFile, settingInputOpt{Placeholder: d.t("executor.ssh.identity.placeholder")}).OnChange(resetTest)
		ui.DynamicOn(func() bool { d.settingsChanged.Get(); return d.executorTesting }, func(testing bool) {
			label := d.t("executor.test")
			if testing {
				label = d.t("executor.testing")
			}
			kit.FormRow(kit.FormRowOpt{Title: label, Action: func() { d.testExecutor(); d.settingsChanged.Notify() }, Disabled: func() bool {
				d.settingsDraftChanged.Get()
				d.connectionChanged.Get()
				return d.client == nil || d.clientStopped || testing || draft.Address == "" || draft.WorkspaceDirectory == ""
			}})
		})
	})
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("executor.desktop")}, func() { d.executorDesktopFields(draft, vncError) })
	d.executorDeleteSection(draft)
}

// getExecutorVNCError 返回 VNC 地址字段的校验提示。
func (d *Desktop) getExecutorVNCError() string {
	var responseError *runtimeclient.ResponseError
	if errors.As(d.executorError, &responseError) && strings.HasSuffix(responseError.Message, "desktop vnc_address must be host:port") {
		return d.t("executor.vnc.address.error")
	}
	return ""
}

// executorDeleteSection 将删除放在编辑页最后，有改动时不允许删除。
func (d *Desktop) executorDeleteSection(draft *executorDraft) {
	if draft.EditingID == "" {
		return
	}
	kit.SettingSection(kit.SettingSectionOpt{}, func() {
		kit.FormRow(kit.FormRowOpt{Title: d.t("executor.delete"), Danger: true, Disabled: func() bool {
			d.settingsDraftChanged.Get()
			d.connectionChanged.Get()
			return d.isExecutorDirty() || d.client == nil || d.clientStopped || d.executorSaving
		}, Action: func() {
			d.confirm = confirmation{Kind: "delete-executor", ExecutorID: draft.EditingID}
			d.confirmError = nil
			d.confirmOpen = true
			d.dialogsChanged.Notify()
		}})
	})
}

// executorDesktopFields 绘制 VNC 地址和密码字段。
func (d *Desktop) executorDesktopFields(draft *executorDraft, addressError string) {
	d.settingInputRow("executor-vnc-address", d.t("executor.vnc.address"), d.t("executor.vnc.address.hint"), &draft.VNCAddress, settingInputOpt{
		Placeholder: "127.0.0.1:5900", Error: addressError,
	}).OnChange(func() {
		if addressError != "" {
			d.executorError = nil
			d.settingsChanged.Notify()
		}
	})
	d.settingInputRow("executor-vnc-password", d.t("executor.vnc.password"), "", &draft.VNCPassword, settingInputOpt{Password: true})
}

// testExecutor 调用 executor/test 测试当前表单的 SSH 连通性与远端目录，不写入任何文件。
func (d *Desktop) testExecutor() {
	if d.client == nil || d.executorDraft == nil || d.executorTesting {
		return
	}
	d.executorTestRequest++
	request := d.executorTestRequest
	d.executorTesting = true
	d.executorTestSuccess = ""
	d.executorTestError = nil
	sshCfg := defs.SSHExecutorConfig{
		Address:      strings.TrimSpace(d.executorDraft.Address),
		IdentityFile: strings.TrimSpace(d.executorDraft.IdentityFile),
	}
	dir := strings.TrimSpace(d.executorDraft.WorkspaceDirectory)
	client := d.client
	d.tasks.Go(func() {
		resolved, err := client.TestSSHExecutor(d.ctx, sshCfg, dir)
		if d.window == nil {
			return
		}
		d.window.Update(func() {
			defer d.settingsChanged.Notify()
			if d.closed || d.client != client || d.executorTestRequest != request {
				return
			}
			d.executorTesting = false
			if err != nil {
				d.executorTestError = err
				return
			}
			d.executorTestSuccess = resolved
		})
	})
}

// saveExecutor 保存 local 或 SSH 表单并刷新列表。
func (d *Desktop) saveExecutor() {
	if d.client == nil || d.executorDraft == nil || d.executorSaving {
		return
	}
	draft := d.executorDraft
	id := strings.TrimSpace(draft.ID)
	if draft.EditingID == "" {
		switch {
		case id == "":
			draft.IDError = d.t("executor.error.id.required")
			return
		case isBuiltinExecutorID(id):
			draft.IDError = d.t("executor.error.id.builtin")
			return
		case !executorIDRegexp.MatchString(id):
			draft.IDError = d.t("executor.error.id.invalid")
			return
		case slices.ContainsFunc(d.executorConfigs, func(e defs.ExecutorConfig) bool { return e.ID == id }):
			draft.IDError = d.t("executor.error.id.exists")
			return
		}
	}
	draft.IDError = ""
	cfg := defs.ExecutorConfig{ID: id}
	if i := slices.IndexFunc(d.executorConfigs, func(e defs.ExecutorConfig) bool { return e.ID == draft.EditingID }); i >= 0 {
		cfg = d.executorConfigs[i]
	}
	cfg.Desktop = nil
	if address := strings.TrimSpace(draft.VNCAddress); address != "" {
		cfg.Desktop = &defs.DesktopConfig{VNCAddress: address, VNCPassword: draft.VNCPassword}
	}
	if cfg.ID == defs.LocalExecutorID {
		cfg.Kind = defs.ExecutorKindLocal
	} else if draft.Kind == defs.ExecutorKindEnvd {
		cfg.Kind = defs.ExecutorKindEnvd
		cfg.Description, cfg.WorkspaceDirectory = strings.TrimSpace(draft.Description), strings.TrimSpace(draft.WorkspaceDirectory)
		cfg.Capabilities = slices.Clone(draft.Capabilities)
		if draft.DefaultCapabilities && len(draft.Capabilities) == len(envdCapabilities) {
			cfg.Capabilities = nil
		}
		cfg.Envd = &defs.EnvdExecutorConfig{Shell: draft.Shell, OfflineKeep: strings.TrimSpace(draft.OfflineKeep), OfflineWait: draft.OfflineWait}
	} else {
		cfg.Kind = defs.ExecutorKindSSH
		cfg.Description = strings.TrimSpace(draft.Description)
		cfg.WorkspaceDirectory = strings.TrimSpace(draft.WorkspaceDirectory)
		cfg.SSH = &defs.SSHExecutorConfig{
			Address:      strings.TrimSpace(draft.Address),
			IdentityFile: strings.TrimSpace(draft.IdentityFile),
		}
	}
	submitted := cloneExecutorDraft(draft)
	d.executorSaving = true
	d.executorError = nil
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	d.tasks.Go(func() {
		var result runtime.SetDefinitionsResult
		var err error
		if cfg.ID == defs.LocalExecutorID {
			result, err = client.SetLocalDesktop(ctx, cfg.Desktop)
		} else {
			result, err = client.SetExecutor(ctx, cfg)
		}
		if d.window == nil {
			return
		}
		d.window.Update(func() {
			defer d.settingsChanged.Notify()
			if err == nil && d.isPooledServer(server) {
				server.executorsRequested = false
				d.loadExecutors(server)
			}
			if !d.isForegroundServerRequest(server, foreground) {
				return
			}
			d.executorSaving = false
			if d.executorDraft != draft {
				return
			}
			d.executorError = err
			if err != nil {
				return
			}
			newExecutor := draft.EditingID == ""
			submitted.ID, submitted.EditingID = cfg.ID, cfg.ID
			draft.ID, draft.EditingID = cfg.ID, cfg.ID
			d.executorBaseline = submitted
			if cfg.Kind == defs.ExecutorKindEnvd && newExecutor && !d.isExecutorDirty() {
				d.openEnvdCommands(cfg.ID)
			}
			index := slices.IndexFunc(d.executorConfigs, func(existing defs.ExecutorConfig) bool { return existing.ID == cfg.ID })
			if index < 0 {
				d.executorConfigs = append(d.executorConfigs, cfg)
			} else {
				d.executorConfigs[index] = cfg
			}
			clear(d.skillCatalogs)
			d.loadExecutorConfigs()
			detail := ""
			if len(result.PendingConversationIDs) > 0 {
				detail = fmt.Sprintf("%s: %s", fmt.Sprintf(d.t("pending.conversations.apply.when.idle"), len(result.PendingConversationIDs)), joinConversationIDs(result.PendingConversationIDs))
			}
			d.showSuccess(d.t("executor.saved"), detail)
		})
	})
}

var envdCapabilities = []defs.ExecutorCapability{defs.ExecutorCapabilityFile, defs.ExecutorCapabilityCommand, defs.ExecutorCapabilityTerminal, defs.ExecutorCapabilityBrowser, defs.ExecutorCapabilityDesktop}

// getEnvdStatus 返回运行时通知或列表中最新的在线状态。
func (d *Desktop) getEnvdStatus(id string) defs.EnvdStatus {
	for _, executor := range d.executors {
		if executor.ID == id && executor.Status != "" {
			return executor.Status
		}
	}
	return defs.EnvdNeverConnected
}

// syncExecutorStatusSubscriptions 按连接上的机器名单增删在线状态订阅。
func (d *Desktop) syncExecutorStatusSubscriptions(server *serverConnection) {
	if server.client == nil || d.window == nil || server.connectionState != runtimeclient.ConnectionConnected {
		return
	}
	client, ctx, window := server.client, cmp.Or(server.ctx, d.ctx), d.window
	if server.executorSubscriptions == nil {
		server.executorSubscriptions = make(map[string]uint64)
	}
	for id := range server.executorSubscriptions {
		if !slices.ContainsFunc(server.executors, func(e conversation.ExecutorDetails) bool { return e.ID == id && e.Kind == defs.ExecutorKindEnvd }) {
			delete(server.executorSubscriptions, id)
			d.tasks.Go(func() { _ = client.UnsubscribeExecutorStatus(ctx, id) })
		}
	}
	for _, executor := range server.executors {
		id := executor.ID
		if executor.Kind != defs.ExecutorKindEnvd || server.executorSubscriptions[id] != 0 {
			continue
		}
		server.executorSubscriptionRequest++
		request := server.executorSubscriptionRequest
		server.executorSubscriptions[id] = request
		d.tasks.Go(func() {
			status, err := client.SubscribeExecutorStatus(ctx, id)
			window.Update(func() {
				if !d.isPooledServer(server) || server.executorSubscriptions[id] != request {
					return
				}
				if err != nil {
					delete(server.executorSubscriptions, id)
					return
				}
				d.handleExecutorStatus(server, id, status)
			})
		})
	}
}

func (d *Desktop) handleExecutorStatus(server *serverConnection, id string, status defs.EnvdStatus) {
	index := slices.IndexFunc(server.executors, func(e conversation.ExecutorDetails) bool { return e.ID == id })
	if index < 0 || server.executors[index].Status == status {
		return
	}
	previous := server.executors[index].Status
	server.executors[index].Status = status
	if server != d.serverConnection {
		return
	}
	if previous == defs.EnvdNeverConnected && status != defs.EnvdNeverConnected {
		// 首次接入才会补齐机器上报的路径和 shell。
		server.executorsRequested = false
		d.loadExecutors(server)
		if d.page == "executors" {
			d.loadExecutorConfigs()
		}
	}
	d.dialogsChanged.Notify()
	d.settingsChanged.Notify()
}

func (d *Desktop) envdStatusLabel(status defs.EnvdStatus) string {
	switch status {
	case defs.EnvdOnline:
		return d.t("executor.envd.online")
	case defs.EnvdOffline:
		return d.t("executor.envd.offline")
	default:
		return d.t("executor.envd.never")
	}
}

func (d *Desktop) envdStatusView(status defs.EnvdStatus, role kit.TextRole) {
	theme := kit.GetTheme()
	color := theme.Colors.TextSecondary
	if status == defs.EnvdOnline {
		color = theme.Colors.Success
	}
	ui.Row().Style(s.Gap(theme.Space(2)), s.Align(s.Center)).Children(func() {
		kit.StatusDot(color)
		theme.TextRole(ui.Text(d.envdStatusLabel(status)), role).Style(s.TextColor(theme.Colors.TextSecondary))
	})
}

func (d *Desktop) openEnvdCommands(id string) {
	d.envdCommandsOpen.Set(true)
	d.envdEnvironment.Set(0)
	d.envdAutoStart.Set(false)
	d.envdCommands.Options = nil
	d.envdCommandsError = nil
	d.loadEnvdCommands(id)
	d.settingsChanged.Notify()
}

func (d *Desktop) loadEnvdCommands(id string) {
	if id == "" || d.client == nil || d.window == nil {
		return
	}
	client, window := d.client, d.window
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	address := cmp.Or(server.url, "ws://127.0.0.1/api/v1/openvaala")
	d.tasks.Go(func() {
		result, err := client.GetExecutorConnectCommands(ctx, id, address)
		window.Update(func() {
			if !d.isForegroundServerRequest(server, foreground) || d.executorDraft == nil || d.executorDraft.EditingID != id {
				return
			}
			d.envdCommands, d.envdCommandsError = result, err
			d.settingsChanged.Notify()
		})
	})
}

// envdEditorView 按基本、权限、连接、高级和删除分组。
func (d *Desktop) envdEditorView(draft *executorDraft) {
	var machine *defs.EnvdMachineInfo
	for _, cfg := range d.executorConfigs {
		if cfg.ID == draft.ID && cfg.Envd != nil {
			machine = cfg.Envd.Machine
			break
		}
	}
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("executor.section.basic")}, func() {
		if draft.EditingID == "" {
			d.settingInputRow("executor-id", "ID", "", &draft.ID, settingInputOpt{Error: draft.IDError, Placeholder: "home-pc"}).OnChange(func() { draft.IDError = "" })
		}
		d.settingInputRow("executor-description", d.t("executor.description"), "", &draft.Description, settingInputOpt{Placeholder: d.t("executor.description.placeholder")})
		if draft.EditingID != "" {
			home := d.t("executor.envd.home.placeholder")
			if machine != nil {
				home = cmp.Or(machine.HomeDirectory, home)
			}
			d.settingInputRow("executor-workspace-dir", d.t("executor.workspace.directory"), "", &draft.WorkspaceDirectory, settingInputOpt{Placeholder: home})
		}
	})
	if draft.EditingID == "" {
		return
	}
	// 1. 权限标签和当前权限对应的说明。
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("executor.section.permissions"), LiveFooter: func() string {
		d.settingsDraftChanged.Get()
		var warnings []string
		if slices.Contains(draft.Capabilities, defs.ExecutorCapabilityCommand) {
			warnings = append(warnings, d.t("executor.envd.command.warning"))
		}
		if slices.Contains(draft.Capabilities, defs.ExecutorCapabilityDesktop) {
			warnings = append(warnings, d.t("executor.envd.desktop.warning"))
		}
		return strings.Join(warnings, "\n")
	}}, func() {
		kit.FormRow(kit.FormRowOpt{Body: func() {
			kit.SettingTags([]string{d.t("executor.envd.file"), d.t("executor.envd.command"), d.t("terminal"), d.t("executor.envd.browser"), d.t("executor.desktop")}, func(i int) bool {
				d.settingsDraftChanged.Get()
				return slices.Contains(draft.Capabilities, envdCapabilities[i])
			}, func(i int) {
				capability := envdCapabilities[i]
				if slices.Contains(draft.Capabilities, capability) {
					draft.Capabilities = slices.DeleteFunc(draft.Capabilities, func(c defs.ExecutorCapability) bool {
						return c == capability || capability == defs.ExecutorCapabilityCommand && (c == defs.ExecutorCapabilityTerminal || c == defs.ExecutorCapabilityBrowser)
					})
				} else {
					draft.Capabilities = append(draft.Capabilities, capability)
					if (capability == defs.ExecutorCapabilityTerminal || capability == defs.ExecutorCapabilityBrowser) && !slices.Contains(draft.Capabilities, defs.ExecutorCapabilityCommand) {
						draft.Capabilities = append(draft.Capabilities, defs.ExecutorCapabilityCommand)
					}
				}
				d.settingsDraftChanged.Notify()
			}, true)
		}})
	})
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("executor.section.connection")}, func() {
		kit.FormRow(kit.FormRowOpt{Title: d.t("executor.envd.commands"), Open: func() { d.openEnvdCommands(draft.EditingID) }})
	})
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("executor.envd.advanced"), Footer: d.t("executor.envd.keep.hint")}, func() {
		values, labels := []string{""}, []string{d.t("executor.envd.automatic")}
		if machine != nil && len(machine.Shells) > 0 {
			labels[0] = fmt.Sprintf(d.t("executor.envd.automatic.shell"), machine.Shells[0])
			values = append(values, machine.Shells...)
			labels = append(labels, machine.Shells...)
		}
		selected := ui.NewSignal(draft.Shell)
		kit.FormRow(kit.FormRowOpt{Title: "Shell", Select: selected, Choices: kit.SelectOpt{Options: selectOptions(values, labels)}}).Key("executor-shell").OnChange(func() { draft.Shell = selected.Peek(); d.settingsDraftChanged.Notify() })
		d.settingInputRow("executor-offline-keep", d.t("executor.envd.keep"), "", &draft.OfflineKeep, settingInputOpt{Placeholder: "30m"})
	})
	d.executorDeleteSection(draft)
}

// envdConnectCommandsView 显示远端的安装与连接命令，不随机器上下线离开子页。
func (d *Desktop) envdConnectCommandsView(id string) {
	context := ui.Current()
	language := ""
	if d.preferences.Language == "zh-CN" {
		language = "zh/"
	}
	// 1. 安装方式独立于下方命令，选项变化不重建标签。
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("executor.envd.environment"), LiveFooter: func() string {
		switch d.envdEnvironment.Get() {
		case 3:
			return d.t("executor.envd.docker.note")
		case 5:
			return d.t("executor.envd.openvaala.note")
		}
		return ""
	}}, func() {
		kit.FormRow(kit.FormRowOpt{Body: func() {
			kit.SettingTags([]string{"Linux", "Mac", "Windows", "Docker", "Go", d.t("executor.envd.existing")}, func(i int) bool { return i == d.envdEnvironment.Get() }, d.envdEnvironment.Set, false)
		}})
	})
	// 2. 地址和命令变化时更新两组，连接状态只更新页头。
	type commands struct {
		option   defs.ExecutorConnectOption
		loopback bool
		err      error
	}
	ui.DynamicOn(func() commands {
		d.settingsChanged.Get()
		index := d.envdEnvironment.Get()
		if len(d.envdCommands.Options) == 0 {
			return commands{err: d.envdCommandsError}
		}
		return commands{option: d.envdCommands.Options[index], loopback: d.envdCommands.IsLoopback}
	}, func(c commands) {
		if c.option.ConnectCommand == "" {
			if c.err != nil {
				d.errorMessageView(c.err)
				kit.FormRow(kit.FormRowOpt{Title: d.t("retry"), Action: func() { d.loadEnvdCommands(id) }})
			} else {
				kit.SkeletonBlock()
			}
			return
		}
		commandBox := func(command string) {
			kit.FormRow(kit.FormRowOpt{Body: func() {
				kit.CommandBlock(command, d.t("executor.envd.copy"), func() { context.WriteClipboard(command); d.showSuccess(d.t("executor.envd.copied"), "") })
			}})
		}
		label := d.t("executor.envd.connect.only")
		if c.option.InstallCommand != "" {
			kit.SettingSection(kit.SettingSectionOpt{Title: d.t("executor.envd.install")}, func() { commandBox(c.option.InstallCommand) })
			label = d.t("executor.envd.connect.step")
		}
		section := kit.SettingSectionOpt{Title: label}
		if c.loopback {
			section.FooterContent = func() {
				kit.SettingNoticeLink(d.t("executor.envd.loopback"), d.t("executor.envd.remote.access"), func() { d.navigate("world") })
			}
		}
		kit.SettingSection(section, func() {
			if c.option.AutoStartConnectCommand != "" {
				kit.FormRow(kit.FormRowOpt{Title: d.t("executor.envd.startup"), Check: &d.envdAutoStart})
			}
			ui.DynamicOn(func() bool { return c.option.AutoStartConnectCommand != "" && d.envdAutoStart.Get() }, func(auto bool) {
				command := c.option.ConnectCommand
				if auto {
					command = c.option.AutoStartConnectCommand
				}
				commandBox(command)
			})
		})
	})
	kit.SettingSection(kit.SettingSectionOpt{}, func() {
		kit.FormRow(kit.FormRowOpt{Title: d.t("executor.envd.install.docs"), Link: "https://github.com/VaalaCat/openvaala/blob/main/docs/" + language + "getting-started/install.md#desktop-host"})
	})
}
