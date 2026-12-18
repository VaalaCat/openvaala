package app

import (
	"cmp"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/config"
	"github.com/VaalaCat/openvaala/pkg/defs"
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
		configs, err := client.ListExecutorConfigs(ctx)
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
			d.executorConfigs = configs
			if d.executorDraft != nil && d.executorDraft.EditingID != "" {
				for _, cfg := range configs {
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
		EditingID:          cfg.ID,
		ID:                 cfg.ID,
		Description:        cfg.Description,
		WorkspaceDirectory: cfg.WorkspaceDirectory,
	}
	if cfg.SSH != nil {
		draft.Address = cfg.SSH.Address
		draft.IdentityFile = cfg.SSH.IdentityFile
	}
	return draft
}

// cloneExecutorDraft 复制一份 Executor 草稿作为回滚基线。
func cloneExecutorDraft(draft *executorDraft) *executorDraft {
	if draft == nil {
		return nil
	}
	cloned := *draft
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
	if editingID == "" {
		d.executorBeforeAdd = d.executorBaseline
	} else {
		d.executorBeforeAdd = nil
	}
	draft := executorToDraft(cfg)
	draft.EditingID = editingID
	d.executorDraft = draft
	d.executorBaseline = cloneExecutorDraft(draft)
	d.executorError = nil
	d.executorTestSuccess = ""
	d.executorTestError = nil
	d.sshImportSelected = ""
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

// executorsSettingsView 绘制设置 → Executor 页：内置只读项、可编辑 SSH 项以及下方 SSH 编辑表单。
func (d *Desktop) executorsSettingsView() {
	// 1. 展示配置读取错误与加载提示。
	if d.executorsError != nil {
		d.errorMessageView(d.executorsError)
	}
	if d.executorConfigsError != nil {
		d.errorMessageView(d.executorConfigsError)
	}
	if len(d.executors) == 0 && len(d.executorConfigs) == 0 {
		if d.executorsRead != nil || d.executorConfigsLoading {
			kit.InlineHint(d.t("loading"), true)
			return
		}
		kit.FieldMessage(kit.MessageDescription, d.t("settings.executors.empty"))
	}
	configByID := make(map[string]defs.ExecutorConfig, len(d.executorConfigs))
	for _, cfg := range d.executorConfigs {
		configByID[cfg.ID] = cfg
	}
	editingID := ""
	if d.executorDraft != nil {
		editingID = d.executorDraft.EditingID
	}
	kit.SettingSection(d.t("settings.executors"), func() {
		for _, exec := range d.executors {
			exec := exec
			cfg, hasCfg := configByID[exec.ID]
			isBuiltin := isBuiltinExecutorID(exec.ID)
			if !isBuiltin && hasCfg && cfg.Kind == defs.ExecutorKindSSH {
				descParts := []string{}
				if cfg.SSH != nil && cfg.SSH.Address != "" {
					descParts = append(descParts, cfg.SSH.Address)
				}
				if cfg.WorkspaceDirectory != "" {
					descParts = append(descParts, cfg.WorkspaceDirectory)
				}
				row := kit.ListRow(kit.ListRowOpt{Setting: true,
					Title:       cfg.ID,
					Description: strings.Join(descParts, "  "),
					Selected:    cfg.ID == editingID,
					Trailing: func() {
						kit.Badge("SSH", kit.BadgeAccent)
					},
				}).Style(s.Width(s.Fill)).Label(cfg.ID)
				row.OnClick(func() {
					d.openExecutor(cfg, cfg.ID)
					d.settingsChanged.Notify()
				})
				continue
			}
			source := "config.yaml"
			if isBuiltin {
				source = d.t("source.builtin")
			}
			d.settingsItemView("executor:"+exec.ID, exec.ID, exec.Description, source, exec, false, nil, func() {
				if exec.WorkspaceDirectory != "" {
					kit.Facts(kit.Fact{Label: d.t("workspace.directory"), Value: exec.WorkspaceDirectory})
				}
			})
		}
	}, func() {
		if d.executorDraft == nil || d.executorDraft.EditingID != "" {
			kit.ToolButton(kit.IconPlus, d.t("executor.add.ssh"), false).Style(s.AlignSelf(s.Start)).Disabled(d.executorSaving).OnClick(func() {
				d.openExecutor(defs.ExecutorConfig{Kind: defs.ExecutorKindSSH}, "")
				d.settingsChanged.Notify()
			})
		}
	})
	// 2. 展示当前 SSH 表单。
	if d.executorDraft != nil {
		d.executorFormView()
	}
}

// executorFormView 绘制 SSH Executor 表单：统一收敛在单组卡片里，减少嵌套与说明文字。
func (d *Desktop) executorFormView() {
	t := kit.GetTheme()
	draft := d.executorDraft
	isCreating := draft.EditingID == ""
	if d.executorError != nil {
		d.errorMessageView(d.executorError)
	}
	title := d.t("executor.add.ssh")
	if !isCreating {
		title = d.t("executor.edit.ssh")
	}
	kit.SettingSection(title, func() {
		// 1. 新增态且 serve 本机有 ~/.ssh/config 主机时，首行提供一键导入下拉。
		if isCreating && len(d.sshConfigHosts) > 0 {
			values := make([]string, len(d.sshConfigHosts))
			labels := make([]string, len(d.sshConfigHosts))
			for i, host := range d.sshConfigHosts {
				values[i] = host.Alias
				labels[i] = fmt.Sprintf("%s (%s)", host.Alias, host.Address)
			}
			kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: d.t("executor.ssh.import"), Description: "", Control: func() {
				selected := d.sshImportSelected
				d.settingSelectView("ssh-config-host", d.t("executor.ssh.import.placeholder"), &selected, kit.SelectOpt{
					Options:    selectOptions(values, labels),
					Searchable: true,
				}).OnChange(func() { d.applySSHConfigHost(selected) })
			}})
		}
		// 2. 核心字段：ID、说明、地址、私钥、工作目录，用 placeholder 承载格式提示。
		d.settingInputRow("executor-id", "ID", "", &draft.ID, settingInputOpt{ReadOnly: !isCreating, Error: draft.IDError, Placeholder: "dev-box"}).OnChange(func() {
			draft.IDError = ""
		})
		d.settingInputRow("executor-description", d.t("executor.description"), "", &draft.Description, settingInputOpt{Placeholder: d.t("executor.description.placeholder")})
		d.settingInputRow("executor-ssh-address", d.t("executor.ssh.address"), "", &draft.Address, settingInputOpt{Placeholder: d.t("executor.ssh.address.placeholder")}).OnChange(func() {
			d.executorTestSuccess = ""
			d.executorTestError = nil
		})
		d.settingInputRow("executor-ssh-identity", d.t("executor.ssh.identity"), "", &draft.IdentityFile, settingInputOpt{Placeholder: d.t("executor.ssh.identity.placeholder")}).OnChange(func() {
			d.executorTestSuccess = ""
			d.executorTestError = nil
		})
		d.settingInputRow("executor-workspace-dir", d.t("executor.workspace.directory"), "", &draft.WorkspaceDirectory, settingInputOpt{Placeholder: d.t("executor.workspace.directory.placeholder")}).OnChange(func() {
			d.executorTestSuccess = ""
			d.executorTestError = nil
		})
	})
	// 3. 在连接参数下方测试，并在原位报告结果。
	ui.Dynamic(func() {
		d.settingsDraftChanged.Get()
		d.connectionChanged.Get()
		testLabel := d.t("executor.test")
		if d.executorTesting {
			testLabel = d.t("executor.testing")
		}
		canTest := d.client != nil && !d.clientStopped && !d.executorTesting && draft.Address != "" && draft.WorkspaceDirectory != ""
		kit.Button(testLabel).Style(s.AlignSelf(s.End)).Disabled(!canTest).OnClick(func() {
			d.testExecutor()
			d.settingsChanged.Notify()
		})

		if d.executorTestSuccess != "" {
			ui.Row().Style(s.Gap(t.Space(2)), s.Align(s.Center)).Children(func() {
				kit.StatusDot(t.Colors.Success)
				t.TextRole(ui.Textf(d.t("executor.test.success"), d.executorTestSuccess), kit.TextCaption).Style(s.TextColor(t.Colors.Success), s.Shrink(1))
			})
		} else if d.executorTestError != nil {
			d.errorMessageView(d.executorTestError)
		}
		// 4. 编辑已有项时底部放危险删除操作。
		if !isCreating {
			kit.SettingSection(d.t("executor.danger.section"), func() {
				kit.FormRow(kit.FormRowOpt{Kind: kit.FormKindValue, Title: d.t("executor.delete"), Description: "", Control: func() {
					kit.DangerButton(d.t("executor.delete")).Disabled(d.client == nil || d.clientStopped || d.executorSaving).OnClick(func() {
						d.confirm = confirmation{Kind: "delete-executor", ExecutorID: draft.EditingID}
						d.confirmOpen = true
						d.dialogsChanged.Notify()
					})
				}})
			})
		}
	})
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

// saveExecutor 校验表单并调用 executor/set 原子写入并热重载，成功后刷新列表。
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
	cfg := defs.ExecutorConfig{
		ID:                 id,
		Kind:               defs.ExecutorKindSSH,
		Description:        strings.TrimSpace(draft.Description),
		WorkspaceDirectory: strings.TrimSpace(draft.WorkspaceDirectory),
		SSH: &defs.SSHExecutorConfig{
			Address:      strings.TrimSpace(draft.Address),
			IdentityFile: strings.TrimSpace(draft.IdentityFile),
		},
	}
	d.executorSaving = true
	d.executorError = nil
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	d.tasks.Go(func() {
		result, err := client.SetExecutor(ctx, cfg)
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
			d.executorError = err
			if err != nil {
				return
			}
			savedDraft := executorToDraft(cfg)
			d.executorDraft = savedDraft
			d.executorBaseline = cloneExecutorDraft(savedDraft)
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
