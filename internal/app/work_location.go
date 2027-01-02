package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/config"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/mcpclient"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"maps"
	"path"
	"slices"
	"strings"
)

const (
	// recentConversationLimit 是读取多少条最近更新的对话，用来预填新对话和列出最近用过的目录。
	recentConversationLimit = 50
	// recentDirectoryLimit 是目录候选里「最近用过」最多列出的目录数。
	recentDirectoryLimit = 5
)

// loadAgents 为当前需要此列表的连接发起一次读取。
func (d *Desktop) loadAgents(server *serverConnection) {
	if server.client == nil || server.agentsRequested || server.agentsRead != nil {
		return
	}
	client, ctx, win := server.client, cmp.Or(server.ctx, d.ctx), d.window
	result := make(chan serverListResult[[]runtime.AgentInfo], 1)
	server.agentsRequested, server.agentsRead = true, result
	d.tasks.Go(func() {
		v, err := client.ListAgents(ctx)
		result <- serverListResult[[]runtime.AgentInfo]{v, err}
		win.Update(func() {
			d.receiveServerLists(server)
			d.sidebarChanged.Notify()
			d.dialogsChanged.Notify()
		})
	})
}

// loadExecutors 为当前需要此列表的连接发起一次读取。
func (d *Desktop) loadExecutors(server *serverConnection) {
	if server.client == nil || server.executorsRequested || server.executorsRead != nil {
		return
	}
	client, ctx, win := server.client, cmp.Or(server.ctx, d.ctx), d.window
	result := make(chan serverListResult[[]conversation.ExecutorDetails], 1)
	server.executorsRequested, server.executorsRead = true, result
	d.tasks.Go(func() {
		v, err := client.ListExecutors(ctx)
		result <- serverListResult[[]conversation.ExecutorDetails]{v, err}
		win.Update(func() {
			d.receiveServerLists(server)
			d.sidebarChanged.Notify()
			d.dialogsChanged.Notify()
		})
	})
}

// loadRecentConversations 为当前需要此列表的连接发起一次读取。
func (d *Desktop) loadRecentConversations(server *serverConnection) {
	if server.client == nil || server.recentRequested || server.recentRead != nil {
		return
	}
	client, ctx, win := server.client, cmp.Or(server.ctx, d.ctx), d.window
	result := make(chan serverListResult[runtimeclient.ListConversationsResult], 1)
	server.recentRequested, server.recentRead = true, result
	d.tasks.Go(func() {
		v, err := client.ListConversations(ctx, &runtimeclient.ListConversationsRequest{Limit: recentConversationLimit, Order: storage.Order{By: storage.OrderByUpdatedAt, Direction: storage.DirectionDesc}})
		result <- serverListResult[runtimeclient.ListConversationsResult]{v, err}
		win.Update(func() {
			d.receiveServerLists(server)
			d.sidebarChanged.Notify()
			d.dialogsChanged.Notify()
		})
	})
}

// startProjectConversation 切到项目服务器，预填新对话工作位置。
func (d *Desktop) startProjectConversation(server *serverConnection, location defs.WorkLocation) {
	// 1. 放弃设置草稿前保留项目目标。
	if !d.isPooledServer(server) {
		d.showFailure(runtimeclient.ErrConnectionLost)
		return
	}
	if d.isProviderDirty() || d.isExecutorDirty() || d.isAgentDirty() || d.isWorldDirty() {
		d.confirm = confirmation{Kind: "navigate-project", Server: server, Location: location}
		d.confirmOpen = true
		d.dialogsChanged.Notify()
		return
	}
	if server != d.serverConnection {
		d.forceSwitchServer(server.profileID)
	}
	// 2. 只预填，本次最近对话响应不覆盖项目目录。
	d.newLocationPinned = true
	d.setNewLocation(location.ExecutorID, location.Directory)
	d.navigate("")
	d.openConversation("", "")
	d.closeSidebarDrawer()
}

// handleRecentConversationsLoaded 保存最近对话；用户还没动过新对话表单、也没打开对话时，用最近一个对话的工作位置预填表单。
func (d *Desktop) handleRecentConversationsLoaded(conversations []defs.Conversation) {
	// 1. 保存最近对话，目录候选用它。
	d.recentConversations = conversations
	// 2. 表单还是初始的 local 加空目录、没有打开对话时预填。
	if d.newLocationPinned || len(conversations) == 0 || d.workspace.record.ID != "" || d.newExecutor != defs.LocalExecutorID || d.newDirectory != "" {
		return
	}
	d.setNewLocation(getWorkLocation(conversations[0]))
}

// setNewLocation 设置新对话表单的 Executor 和目录，清掉属于上一个位置的目录错误和候选。
func (d *Desktop) setNewLocation(executorID, directory string) {
	d.newExecutor, d.newDirectory = executorID, directory
}

// getSelectableExecutors 返回可作为工作位置的 Executor：不含内置的 openvaala 虚拟环境，含 memory（它要出现在可用开关里）；列表还没读到时只有 local。
func (d *Desktop) getSelectableExecutors() []conversation.ExecutorDetails {
	// 1. openvaala 只存放内置 Skill，不是工作位置。
	executors := slices.DeleteFunc(slices.Clone(d.executors), func(executor conversation.ExecutorDetails) bool {
		return executor.ID == config.BuiltinExecutorID || executor.Status == defs.EnvdNeverConnected
	})
	if len(executors) == 0 {
		return []conversation.ExecutorDetails{{ID: "local"}}
	}
	return executors
}

func (d *Desktop) workLocationExecutorStatus(executor conversation.ExecutorDetails) string {
	if executor.Status == defs.EnvdOffline {
		return d.t("executor.envd.offline")
	}
	return ""
}

// getDefaultExecutorChoices 返回可选作默认 Executor 的选项：可作为工作位置的 Executor 里去掉 memory，它只能当可用的 Executor。
func (d *Desktop) getDefaultExecutorChoices() []conversation.ExecutorDetails {
	// 1. memory 没有工作目录，服务端也拒绝把它设为默认。
	return slices.DeleteFunc(d.getSelectableExecutors(), func(executor conversation.ExecutorDetails) bool { return executor.Kind == defs.ExecutorKindMemory })
}

// workLocationChoices 显示所选执行器和离线状态。
func (d *Desktop) workLocationChoices() []kit.SelectOption {
	d.dialogsChanged.Get()
	d.sidebarChanged.Get()
	var choices []kit.SelectOption
	for _, executor := range d.getDefaultExecutorChoices() {
		status := d.workLocationExecutorStatus(executor)
		label := executor.ID
		if status != "" {
			label += " " + status
		}
		choices = append(choices, kit.SelectOption{Value: executor.ID, Label: label, Description: getSingleLine(executor.Description)})
	}
	return choices
}

var errConversationTitleRequired = errors.New("conversation title required")

// openWorkLocation 复制对话设置到弹层草稿，并读取 MCP 连接。
func (d *Desktop) openWorkLocation() {
	d.locationRequest++
	d.locationPage.Set("")
	d.locationError = nil
	d.locationSaving = false
	d.locationInitialTitle = conversationTitle(d.workspace.record)
	d.locationTitle.Set(d.locationInitialTitle)
	d.locationDefault, _ = getWorkLocation(d.workspace.record)
	d.locationDirectories = maps.Clone(d.workspace.record.ExecutorSettings.WorkspaceDirectories)
	if d.locationDirectories == nil {
		d.locationDirectories = map[string]string{}
	}
	d.locationAvailable = map[string]bool{}
	d.mcpServers, d.mcpError, d.mcpLoading = nil, nil, false
	d.locationOpen.Set(true)
	d.loadMCP()
	d.dialogsChanged.Notify()
}

// clearWorkLocation 关闭工作位置弹层，丢弃离开的对话草稿及请求。
func (d *Desktop) clearWorkLocation() {
	d.locationOpen.Set(false)
	d.newWorkLocationOpen.Set(false)
	d.locationRequest++
	d.locationDefault, d.locationDirectories, d.locationAvailable = "", nil, nil
	d.locationError, d.locationSaving = nil, false
	d.mcpServers, d.mcpError, d.mcpLoading = nil, nil, false
	d.dialogsChanged.Notify()
}

// workLocationDialog 挂载已有对话的设置弹层。
func (d *Desktop) workLocationDialog() {
	d.workLocationLayer(&d.locationOpen, ui.Element{}, false)
}

// workLocationLayer 共用页头、滚动区、工作位置和目录子页。
func (d *Desktop) workLocationLayer(open *ui.Signal[bool], anchor ui.Element, creating bool) {
	page := &d.locationPage
	if creating {
		page = &d.newLocationPage
	}
	executor := func() string {
		if creating {
			return d.newExecutor
		}
		return d.locationDefault
	}
	directory := func() string {
		if creating {
			return d.newDirectory
		}
		return d.locationDirectories[executor()]
	}
	returnToMain := func() { page.Set("") }
	back := func() {
		if page.Peek() != "" {
			returnToMain()
			return
		}
		open.Set(false)
	}
	title := d.t("conversation.settings")
	if creating {
		title = d.t("workspace")
	}
	var finishDirectory func()
	var resolving ui.Signal[bool]
	scroll := ui.NewScrollState()
	opt := kit.SettingPageOpt{Title: title, LiveTitle: func() string {
		switch page.Get() {
		case "directory":
			return d.t("directory")
		case "mcp":
			return "MCP"
		case "skill":
			return "Skill"
		default:
			return title
		}
	}, Scroll: scroll, Back: back, BackVisible: func() bool { return page.Get() != "" }, Actions: func() {
		ui.DynamicOn(page.Get, func(shown string) {
			switch shown {
			case "directory":
				ui.Show(resolving.Get, func() { kit.Spinner(kit.IconSizeDefault) })
				kit.SettingLayerAction(kit.NavAction{Label: d.t("workspace.done"), Disabled: resolving.Get, OnClick: func() { finishDirectory() }})
			case "mcp":
				kit.IconButtonTip(kit.IconRefresh, d.t("refresh.mcp")).Disabled(func() bool { d.dialogsChanged.Get(); return d.mcpLoading || d.client == nil }).OnClick(d.loadMCP)
			case "":
				if creating {
					return
				}
				ui.Show(func() bool { d.dialogsChanged.Get(); return d.locationSaving }, func() { kit.InlineHint("", true) })
				kit.SettingLayerAction(kit.NavAction{Label: d.t("save"), Disabled: func() bool {
					d.dialogsChanged.Get()
					d.connectionChanged.Get()
					return d.locationSaving || d.client == nil || d.clientStopped
				}, OnClick: d.saveConversationSettings})
			}
		})
	}}
	var compact func() bool
	if creating {
		compact = func() bool { return page.Get() == "" }
	}
	kit.SettingLayer(open, anchor, opt, compact, func() {
		ui.Shortcut(0, ui.KeyBack, back)
		ui.DynamicOn(page.Get, func(shown string) {
			scroll.ScrollTo(0, 0)
			switch shown {
			case "directory":
				resolving.Set(false)
				finishDirectory = d.workDirectoryPage(executor(), directory(), &resolving, func(resolved string) {
					if !open.Peek() {
						return
					}
					if creating {
						d.setNewLocation(executor(), resolved)
						d.workspace.getRootSessionTab().optionsChanged.Notify()
					} else {
						if resolved == "" {
							delete(d.locationDirectories, executor())
						} else {
							d.locationDirectories[executor()] = resolved
						}
						d.locationError = nil
					}
					returnToMain()
					d.dialogsChanged.Notify()
				})
			case "mcp":
				ui.Dynamic(func() { d.dialogsChanged.Get(); d.mcpTab() })
			case "skill":
				d.conversationSkillsTab()
			default:
				d.workLocationTab(creating, executor, directory, page.Set)
			}
		})
	})
}

// workLocationTab 绘制已有和新对话共用的工作位置首屏。
func (d *Desktop) workLocationTab(creating bool, executor, directory func() string, showPage func(string)) {
	tab := d.getSelectedSessionTab()
	saving := func() bool { d.dialogsChanged.Get(); return !creating && d.locationSaving }
	kit.SettingSection(kit.SettingSectionOpt{}, func() {
		if creating {
			d.newAgentField(tab)
		} else {
			kit.FormRow(kit.FormRowOpt{Title: d.t("title"), Text: &d.locationTitle, Disabled: saving, LiveError: func() string {
				d.dialogsChanged.Get()
				if d.locationError == errConversationTitleRequired {
					return d.t("title.required")
				}
				return ""
			}, Input: kit.InputOpt{OnSubmit: d.saveConversationSettings}}).OnChange(func() {
				if d.locationError == errConversationTitleRequired && strings.TrimSpace(d.locationTitle.Peek()) != "" {
					d.locationError = nil
					d.dialogsChanged.Notify()
				}
			})
			agent := tab.getSessionInfo().Session.AgentName
			kit.FormRow(kit.FormRowOpt{Title: d.t("agent"), Trailing: func() { kit.SettingValue(agent) }})
		}
		executorChoices := ui.NewMemoFunc(d.workLocationChoices, slices.Equal)
		ui.Dynamic(func() {
			value := ui.NewSignal(executor())
			kit.FormRow(kit.FormRowOpt{Title: d.t("executor"), Select: value, Disabled: saving, Choices: kit.SelectOpt{Options: executorChoices.Get(), Searchable: true}}).OnChange(func() {
				if creating {
					d.setNewLocation(value.Peek(), "")
					tab.optionsChanged.Notify()
				} else {
					d.locationDefault = value.Peek()
					d.locationAvailable[d.locationDefault] = true
					d.locationError = nil
				}
				d.dialogsChanged.Notify()
			})
		})
		ui.DynamicOn(func() string {
			d.dialogsChanged.Get()
			d.sidebarChanged.Get()
			if value := directory(); value != "" {
				return value
			}
			if value := getDefaultDirectory(d.executors, executor()); value != "" {
				return d.t("workspace.default.directory") + "  " + value
			}
			return d.t("workspace.default.directory")
		}, func(path string) {
			kit.FormRow(kit.FormRowOpt{Title: d.t("directory"), Description: path, Open: func() { showPage("directory") }, Disabled: saving})
		})
	})
	if creating {
		return
	}
	executors := ui.NewMemoFunc(func() []conversation.ExecutorDetails {
		d.dialogsChanged.Get()
		d.sidebarChanged.Get()
		return d.getSelectableExecutors()
	}, func(a, b []conversation.ExecutorDetails) bool {
		return slices.EqualFunc(a, b, func(a, b conversation.ExecutorDetails) bool {
			return a.ID == b.ID && a.Status == b.Status && a.Description == b.Description
		})
	})
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("available.executors")}, func() {
		ui.Dynamic(func() {
			for _, executor := range executors.Get() {
				id := executor.ID
				readChecked := func() bool { d.dialogsChanged.Get(); return d.isWorkExecutorAvailable(id) }
				checked := ui.NewSignal(ui.Untrack(readChecked))
				ui.Watch(readChecked, func(next, _ bool) { checked.Set(next) })
				kit.FormRow(kit.FormRowOpt{Title: id, Description: executor.Description, Check: checked, Disabled: saving, Trailing: func() {
					ui.Show(func() bool { d.dialogsChanged.Get(); return id == d.locationDefault }, func() { kit.SettingValue(d.t("default.badge")) })
					if status := d.workLocationExecutorStatus(executor); status != "" {
						kit.SettingValue(status)
					}
				}}).OnChange(func() {
					if id == d.locationDefault {
						checked.Set(true)
						return
					}
					d.locationAvailable[id] = checked.Peek()
					d.locationError = nil
					d.dialogsChanged.Notify()
				})
			}
		})
	})
	kit.SettingSection(kit.SettingSectionOpt{}, func() {
		kit.FormRow(kit.FormRowOpt{Title: "MCP", Open: func() { showPage("mcp") }, Trailing: func() {
			ui.DynamicOn(func() int { d.dialogsChanged.Get(); return len(d.mcpServers) }, func(count int) { kit.SettingValue(fmt.Sprintf(d.t("settings.item.count"), count)) })
		}})
		kit.FormRow(kit.FormRowOpt{Title: "Skill", Open: func() { showPage("skill") }, Trailing: func() {
			ui.DynamicOn(func() int {
				d.dialogsChanged.Get()
				d.settingsChanged.Get()
				d.workspace.getRootSessionTab().optionsChanged.Get()
				return len(d.loadSkillCatalog(skillCatalogKey{ConversationID: d.workspace.record.ID, IncludeDisabled: true}).Skills)
			}, func(count int) { kit.SettingValue(fmt.Sprintf(d.t("settings.item.count"), count)) })
		}})
	})
	ui.DynamicOn(func() string {
		d.dialogsChanged.Get()
		if d.locationError != nil && d.locationError != errConversationTitleRequired {
			return d.getErrorText(d.locationError)
		}
		return ""
	}, func(message string) {
		if message != "" {
			kit.FieldMessage(kit.MessageError, message)
		}
	})
}

func (d *Desktop) newAgentField(tab *sessionTab) {
	selectedAgent := func() string {
		tab.optionsChanged.Get()
		if external := d.getExternalAgent(tab); external != nil {
			return external.Name
		}
		return d.newAgent
	}
	value := ui.NewSignal(ui.Untrack(selectedAgent))
	ui.Watch(selectedAgent, func(next, _ string) { value.Set(next) })
	choices := ui.NewMemoFunc(func() []kit.SelectOption {
		d.dialogsChanged.Get()
		var options []kit.SelectOption
		for _, agent := range d.agents {
			description := getSingleLine(agent.Description)
			if agent.DefaultModel != (defs.ModelRef{}) {
				description = strings.TrimSpace(description + "  " + agent.DefaultModel.String())
			}
			options = append(options, kit.SelectOption{Value: agent.Name, Label: agent.Name, Description: description})
		}
		return options
	}, slices.Equal)
	ui.Dynamic(func() {
		options := choices.Get()
		opt := kit.FormRowOpt{Title: d.t("agent"), Select: value, Choices: kit.SelectOpt{Options: options, Searchable: true, SearchPlaceholder: d.t("filter.agents")}}
		if len(options) == 0 {
			opt.Select, opt.Text, opt.Input.Placeholder = nil, value, "default"
		}
		kit.FormRow(opt).OnChange(func() {
			d.newAgent = value.Peek()
			d.newModel, d.newEffort, d.draftOptions = "", "", nil
			d.loadModels(tab, tab.getReadingTarget())
			tab.optionsChanged.Notify()
		})
	})
}

// workDirectoryPage 在同一个输入框里浏览、键入和解析地址。返回时取消本页请求。
func (d *Desktop) workDirectoryPage(executor, directory string, resolving *ui.Signal[bool], accept func(string)) func() {
	server, foreground := d.serverConnection, d.foregroundRequest
	ctx, cancel := context.WithCancel(cmp.Or(d.foregroundCtx, d.ctx))
	ui.OnCleanup(cancel)
	window := d.window
	address := ui.NewSignal(directory)
	var listing ui.Signal[directoryListing]
	var fieldError ui.Signal[string]
	var listRequest, resolveRequest uint64
	var listCancel context.CancelFunc
	parent, prefix := joinTargetPath(cmp.Or(directory, "."), ""), ""
	var filter ui.Signal[string]
	read := func(nextParent, nextPrefix string, retry bool) {
		parent, prefix = nextParent, nextPrefix
		filter.Set(prefix)
		if !retry && listing.Peek().Parent == parent {
			return
		}
		listRequest++
		request, parent := listRequest, parent
		if listCancel != nil {
			listCancel()
		}
		client := d.client
		if client == nil {
			listing.Set(directoryListing{Parent: parent, Err: runtimeclient.ErrConnectionLost})
			return
		}
		requestCtx, stop := context.WithCancel(ctx)
		listCancel = stop
		listing.Set(directoryListing{Parent: parent, Loading: true})
		d.tasks.Go(func() {
			defer stop()
			result, err := client.GetWorkspaceDirectories(requestCtx, &runtimeclient.GetWorkspaceDirectoriesRequest{ExecutorID: executor, Directory: parent})
			window.Update(func() {
				if ctx.Err() != nil || request != listRequest || !d.isForegroundServerRequest(server, foreground) {
					return
				}
				next := directoryListing{Parent: parent, Err: err}
				if err == nil {
					next.Directory, next.Names = result.Directory, result.Directories
				}
				listing.Set(next)
			})
		})
	}
	setError := func(err error) {
		fieldError.Set(fmt.Sprintf(d.t("label.detail"), d.t("directory.invalid"), getDirectoryErrorDetail(err)))
	}
	finish := func() {
		if resolving.Peek() {
			return
		}
		value := strings.TrimSpace(address.Peek())
		if value == "" {
			accept("")
			return
		}
		client := d.client
		if client == nil {
			setError(runtimeclient.ErrConnectionLost)
			return
		}
		resolveRequest++
		request := resolveRequest
		resolving.Set(true)
		fieldError.Set("")
		d.tasks.Go(func() {
			resolved, err := client.ResolveWorkspaceDirectory(ctx, &runtimeclient.ResolveWorkspaceDirectoryRequest{ExecutorID: executor, Directory: value})
			window.Update(func() {
				if ctx.Err() != nil || request != resolveRequest || !d.isForegroundServerRequest(server, foreground) {
					return
				}
				resolving.Set(false)
				if err != nil {
					setError(err)
					return
				}
				accept(resolved)
			})
		})
	}
	resetValidation := func() { resolveRequest++; resolving.Set(false); fieldError.Set("") }
	kit.SettingSection(kit.SettingSectionOpt{}, func() {
		kit.FormRow(kit.FormRowOpt{InputLabel: d.t("directory"), Text: address, LiveError: fieldError.Get, Input: kit.InputOpt{
			Placeholder: cmp.Or(getDefaultDirectory(d.executors, executor), d.t("workspace.default.directory")), AutoFocus: !d.isTouchPlatform(), OnSubmit: finish,
		}}).OnChange(func() {
			resetValidation()
			nextParent, nextPrefix := splitTargetDirectory(address.Peek())
			read(nextParent, nextPrefix, false)
		})
	})
	ui.Dynamic(func() {
		d.dialogsChanged.Get()
		recents := getRecentDirectories(d.recentConversations, executor, recentDirectoryLimit)
		if len(recents) == 0 {
			return
		}
		kit.SettingSection(kit.SettingSectionOpt{Title: d.t("workspace.recent.directories")}, func() {
			for _, recent := range recents {
				kit.FormRow(kit.FormRowOpt{Title: path.Base(strings.ReplaceAll(recent, `\`, "/")), Description: recent, Action: func() { accept(recent) }, PlainAction: true, Trailing: func() {
					ui.Show(func() bool { return address.Get() == recent }, func() { kit.SettingCheckmark() })
				}}).KeepFocus()
			}
		})
	})
	kit.SettingSection(kit.SettingSectionOpt{Title: d.t("workspace.subdirectories")}, func() {
		ui.Dynamic(func() {
			result, query := listing.Get(), filter.Get()
			switch {
			case result.Loading:
				kit.FormRow(kit.FormRowOpt{Title: d.t("workspace.loading.directories"), Trailing: func() { kit.InlineHint("", true) }})
			case result.Err != nil:
				kit.FormRow(kit.FormRowOpt{Title: d.t("retry"), Error: d.getErrorText(result.Err), Action: func() { read(parent, prefix, true) }}).KeepFocus()
			default:
				empty := true
				for _, name := range result.Names {
					if !strings.HasPrefix(name, query) {
						continue
					}
					empty = false
					kit.FormRow(kit.FormRowOpt{Title: name, Open: func() {
						resetValidation()
						next := joinTargetPath(joinTargetPath(result.Directory, name), "")
						address.Set(next)
						read(next, "", false)
					}}).KeepFocus()
				}
				if empty {
					kit.FormRow(kit.FormRowOpt{Title: d.t("no.subdirectories")})
				}
			}
		})
	})
	if strings.TrimSpace(directory) == "" {
		parent = "."
	}
	read(parent, prefix, true)
	return finish
}

// mcpTab 显示 MCP 连接状态和失败原因。
func (d *Desktop) mcpTab() {
	t := kit.GetTheme()
	kit.SettingSection(kit.SettingSectionOpt{}, func() {
		if d.mcpError != nil {
			kit.FormRow(kit.FormRowOpt{Title: d.t("retry"), Error: d.getErrorText(d.mcpError), Action: d.loadMCP})
		}
		if len(d.mcpServers) == 0 && d.mcpError == nil {
			if d.mcpLoading {
				kit.FormRow(kit.FormRowOpt{Body: func() { kit.InlineHint("", true) }})
			} else {
				kit.FormRow(kit.FormRowOpt{Title: d.t("no.mcp.servers")})
			}
		}
		for _, server := range d.mcpServers {
			label, color := d.t("mcp.connecting"), t.Colors.Warning
			switch server.State {
			case mcpclient.ConnectionStateConnected:
				label, color = d.t("mcp.connected"), t.Colors.Success
			case mcpclient.ConnectionStateFailed:
				label, color = d.t("mcp.failed"), t.Colors.Danger
			}
			kit.FormRow(kit.FormRowOpt{Title: server.ServerID + d.workspace.executorSuffix(server.ExecutorID), Description: cmp.Or(server.Error, fmt.Sprintf(d.t("mcp.tools.count"), len(server.Tools))), Trailing: func() {
				kit.StatusDot(color).Label(label)
				kit.SettingValue(label)
			}})
		}
	})
}

// conversationSkillsTab 绘制对话的 Skill 列表和即时生效的全局开关。
func (d *Desktop) conversationSkillsTab() {
	workspace, request := d.workspace, d.locationRequest
	key := skillCatalogKey{ConversationID: workspace.record.ID, IncludeDisabled: true}
	getCatalog := func() *skillCatalog {
		d.dialogsChanged.Get()
		d.settingsChanged.Get()
		workspace.getRootSessionTab().optionsChanged.Get()
		return d.loadSkillCatalog(key)
	}
	kit.SettingSection(kit.SettingSectionOpt{Footer: d.t("skill.toggle.global")}, func() {
		// 1. 单独显示查询反馈；刷新时保留已经加载的行。
		type skillListStatus struct {
			loading, empty bool
			error          string
		}
		ui.DynamicOn(func() skillListStatus {
			catalog := getCatalog()
			var message string
			if catalog.Err != nil {
				message = d.getErrorText(catalog.Err)
			}
			empty := len(catalog.Skills) == 0
			return skillListStatus{loading: empty && catalog.Loading, empty: empty && !catalog.Loading, error: message}
		}, func(status skillListStatus) {
			switch {
			case status.error != "":
				kit.FormRow(kit.FormRowOpt{Title: d.t("retry"), Error: status.error, Action: func() { d.refreshSkillCatalog(key, getCatalog().Skills); d.dialogsChanged.Notify() }})
			case status.loading:
				kit.FormRow(kit.FormRowOpt{Body: func() { kit.InlineHint("", true) }})
			case status.empty:
				kit.FormRow(kit.FormRowOpt{Title: d.t("no.skills.available")})
			}
		})
		// 2. 目录来源不变时，仅在行内容变化后重建列表，开关单独更新。
		ui.DynamicOnFunc(func() []skill.SkillInfo { return getCatalog().Skills }, func(skills []skill.SkillInfo) {
			rowsMounted := true
			ui.OnCleanup(func() { rowsMounted = false })
			for i, info := range skills {
				enabled, saveError := ui.NewSignal(!info.Disabled), ui.NewSignal("")
				readEnabled := func() bool {
					current := getCatalog().Skills
					if i < len(current) && current[i].Name == info.Name {
						return !current[i].Disabled
					}
					return !info.Disabled
				}
				ui.Watch(readEnabled, func(value, _ bool) { enabled.Set(value) })
				kit.FormRow(kit.FormRowOpt{Title: info.Name, Description: info.Description, Switch: enabled, SwitchLabel: fmt.Sprintf(d.t("skill.enable"), info.Name), Disabled: func() bool {
					d.settingsChanged.Get()
					return d.client == nil || d.serverConnection.skillSaving
				}}).OnChange(func() {
					saveError.Set("")
					d.setSkillDisabled(info, !enabled.Peek(), func(err error) {
						if !rowsMounted || d.workspace != workspace || d.locationRequest != request || !d.locationOpen.Peek() || d.locationPage.Peek() != "skill" {
							d.showFailure(err)
							return
						}
						enabled.Set(readEnabled())
						saveError.Set(d.getErrorText(err))
					})
				})
				ui.DynamicOn(saveError.Get, func(message string) {
					if message != "" {
						kit.FormRow(kit.FormRowOpt{Error: message})
					}
				})
			}
		}, func(a, b []skill.SkillInfo) bool {
			return slices.EqualFunc(a, b, func(a, b skill.SkillInfo) bool {
				a.Disabled, b.Disabled = false, false
				return a == b
			})
		})
	})
}

// isWorkExecutorAvailable 检查草稿或已保存的可用范围。
func (d *Desktop) isWorkExecutorAvailable(id string) bool {
	if id == d.locationDefault {
		return true
	}
	if available, edited := d.locationAvailable[id]; edited {
		return available
	}
	return d.workspace.record.ExecutorSettings.IsExecutorAvailable(id)
}

// isWorkLocationDirty 工作位置或可用机器有未保存的改动吗？
func (d *Desktop) isWorkLocationDirty() bool {
	executor, _ := getWorkLocation(d.workspace.record)
	if d.locationDefault != executor || !maps.Equal(d.locationDirectories, d.workspace.record.ExecutorSettings.WorkspaceDirectories) {
		return true
	}
	for _, option := range d.getSelectableExecutors() {
		if d.isWorkExecutorAvailable(option.ID) != d.workspace.record.ExecutorSettings.IsExecutorAvailable(option.ID) {
			return true
		}
	}
	return false
}

// saveConversationSettings 保存对话标题和工作位置，失败时保留未保存的改动。
func (d *Desktop) saveConversationSettings() {
	// 1. 校验标题，关闭没有改动的设置面板。
	if !d.locationOpen.Peek() || d.locationSaving {
		return
	}
	title := strings.TrimSpace(d.locationTitle.Peek())
	if title == "" {
		d.locationError = errConversationTitleRequired
		d.dialogsChanged.Notify()
		return
	}
	titleChanged := title != strings.TrimSpace(d.locationInitialTitle)
	locationChanged := d.isWorkLocationDirty()
	if !titleChanged && !locationChanged {
		d.locationOpen.Set(false)
		return
	}
	if d.client == nil || d.clientStopped {
		return
	}
	// 2. 收集本次保存的工作目录和可用执行器。
	workspace := d.workspace
	saved := workspace.record.ExecutorSettings
	settings := defs.ExecutorSettings{DefaultExecutorID: d.locationDefault, WorkspaceDirectories: maps.Clone(d.locationDirectories)}
	if locationChanged {
		visible := map[string]bool{}
		for _, executor := range d.getSelectableExecutors() {
			visible[executor.ID] = true
		}
		all := true
		known := map[string]bool{}
		for _, executor := range d.executors {
			id := executor.ID
			known[id] = true
			available := saved.IsExecutorAvailable(id)
			if visible[id] {
				available = d.isWorkExecutorAvailable(id)
			}
			if available {
				settings.ExecutorIDs = append(settings.ExecutorIDs, id)
			} else {
				all = false
			}
		}
		for _, id := range saved.ExecutorIDs {
			if !known[id] {
				settings.ExecutorIDs = append(settings.ExecutorIDs, id)
			}
		}
		if all {
			settings.ExecutorIDs = nil
		}
	}
	oldLocation := getSidebarWorkLocation(workspace.record)
	server, client, id := d.serverConnection, d.client, workspace.record.ID
	foreground, ctx := d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	request := d.locationRequest
	d.locationSaving, d.locationError = true, nil
	d.dialogsChanged.Notify()
	d.tasks.Go(func() {
		// 3. 先写标题，再保存工作位置。
		var result defs.Conversation
		var err error
		if titleChanged {
			err = client.SetConversationTitle(ctx, id, title)
		}
		titleSaved := titleChanged && err == nil
		if err == nil && locationChanged {
			result, err = client.SetConversationExecutorSettings(ctx, id, settings)
		}
		// 4. 将保存结果应用到仍在显示的对话和草稿。
		d.window.Update(func() {
			sameWorkspace := d.isForegroundServerRequest(server, foreground) && workspace == d.workspace
			sameDraft := sameWorkspace && request == d.locationRequest
			if titleSaved {
				if sameDraft {
					d.locationInitialTitle = title
				}
				if err != nil || !locationChanged {
					d.refreshSidebarServer(server, oldLocation)
				}
			}
			if err != nil {
				if d.closed {
					return
				}
				if sameDraft {
					d.locationSaving = false
					defer d.dialogsChanged.Notify()
				}
				if sameDraft && d.locationOpen.Peek() {
					d.locationError = err
				} else {
					d.showFailure(err)
				}
				return
			}
			if locationChanged {
				d.refreshSidebarServer(server, oldLocation, getSidebarWorkLocation(result))
				if sameWorkspace {
					workspace.record = result
					maps.DeleteFunc(d.skillCatalogs, func(key skillCatalogKey, _ *skillCatalog) bool { return key.ConversationID == id })
				}
			}
			if !sameWorkspace {
				return
			}
			defer d.dialogsChanged.Notify()
			if !sameDraft {
				return
			}
			d.locationSaving = false
			if d.locationOpen.Peek() {
				d.locationOpen.Set(false)
			}
			if locationChanged {
				d.showSuccess(d.t("workspace.saved"), "")
			} else {
				d.showSuccess(d.t("conversation.renamed"), title)
			}
		})
	})
}

// loadMCP 读取本对话的 MCP 连接事实；弹窗里的刷新也走这里。
func (d *Desktop) loadMCP() {
	tab := d.getSelectedSessionTab()
	target, client := tab.getReadingTarget(), d.client
	if client == nil || target.ConversationID == "" || d.mcpLoading {
		return
	}
	d.mcpLoading = true
	request := d.locationRequest
	d.dialogsChanged.Notify()
	d.tasks.Go(func() {
		servers, err := client.ListMCPServers(d.ctx, target.ConversationID)
		d.window.Update(func() {
			defer d.dialogsChanged.Notify()
			if d.closed || tab.workspace != d.workspace || request != d.locationRequest {
				return
			}
			d.mcpLoading = false
			d.mcpError = err
			if err == nil {
				d.mcpServers = servers
			}
		})
	})
}
