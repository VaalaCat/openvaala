package app

import (
	"cmp"
	"fmt"
	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/config"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/mcpclient"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"maps"
	"math"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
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
			if opening := d.opening; opening != nil && opening.tab.workspace.server == server {
				d.showOpeningPage(opening)
			}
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
			if opening := d.opening; opening != nil && opening.tab.workspace.server == server {
				d.showOpeningPage(opening)
			}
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
			if opening := d.opening; opening != nil && opening.tab.workspace.server == server {
				d.showOpeningPage(opening)
			}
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
	d.directoryError = nil
	d.directoryListing, d.directoryEditing = directoryListing{}, directoryEditing{}
}

// getSelectableExecutors 返回可作为工作位置的 Executor：不含内置的 openvaala 虚拟环境，含 memory（它要出现在可用开关里）；列表还没读到时只有 local。
func (d *Desktop) getSelectableExecutors() []conversation.ExecutorDetails {
	// 1. openvaala 只存放内置 Skill，不是工作位置。
	executors := slices.DeleteFunc(slices.Clone(d.executors), func(executor conversation.ExecutorDetails) bool { return executor.ID == config.BuiltinExecutorID })
	if len(executors) == 0 {
		return []conversation.ExecutorDetails{{ID: "local"}}
	}
	return executors
}

// getDefaultExecutorChoices 返回可选作默认 Executor 的选项：可作为工作位置的 Executor 里去掉 memory，它只能当可用的 Executor。
func (d *Desktop) getDefaultExecutorChoices() []conversation.ExecutorDetails {
	// 1. memory 没有工作目录，服务端也拒绝把它设为默认。
	return slices.DeleteFunc(d.getSelectableExecutors(), func(executor conversation.ExecutorDetails) bool { return executor.Kind == defs.ExecutorKindMemory })
}

// newConversationFields 绘制新对话的工作位置表单：Agent、Executor 和目录，每个控件都有标签。
func (d *Desktop) newConversationFields() {
	t := kit.GetTheme()
	ui.Column().Style(s.Width(kit.GetTheme().Space(80)), s.Gap(t.Space(3))).Children(func() {
		// 1. 桌面弹层保留纵向字段和贴靠输入框的目录建议。
		d.newAgentField(false)
		d.newExecutorField(false)
		ui.DynamicOn(func() string { d.dialogsChanged.Get(); return d.newExecutor }, func(id string) { d.directoryField("new-directory", false, id, &d.newDirectory) })
	})
}

// newConversationWorkLocationSheet 绘制新对话工作位置的底部面板。
func (d *Desktop) newConversationWorkLocationSheet() {
	// 1. Agent 和 Executor 使用可进一步展开的值行。
	d.newAgentField(true)
	d.newExecutorField(true)
	// 2. 目录地址、候选和校验出现在同一组。
	kit.SheetSection(d.t("directory"))
	d.newDirectorySheetField()
}

// newAgentField 绘制新对话的 Agent 字段：Agent 下拉的说明是所选 Agent 的描述和默认模型。
func (d *Desktop) newAgentField(inSheet bool) {
	tab := d.getSelectedSessionTab()
	label := d.t("agent")
	selectedAgent := func() string {
		tab.optionsChanged.Get()
		if external := d.getExternalAgent(tab); external != nil {
			return external.Name
		}
		return d.newAgent
	}
	selectAgent := func(name string) {
		d.newAgent = name
		d.newModel, d.newEffort, d.draftOptions = "", "", nil
		d.loadModels(tab, tab.getReadingTarget())
		tab.optionsChanged.Notify()
	}
	// 1. 读取 Agent 选项；只在列表变化时替换选择控件。
	options := ui.NewMemoFunc(func() []kit.SelectOption {
		d.dialogsChanged.Get()
		options := make([]kit.SelectOption, 0, len(d.agents))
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
		choices := options.Get()
		value := ui.NewSignal(ui.Untrack(selectedAgent))
		ui.Watch(selectedAgent, func(next, _ string) { value.Set(next) })
		// 2. 服务端没有 Agent 列表时仍可直接输入 Agent 名称。
		if len(choices) == 0 {
			input := func() ui.Element {
				return kit.TextInputWith(value, kit.InputOpt{Placeholder: "default"}).Label(label).OnChange(func() { selectAgent(value.Peek()) })
			}
			if inSheet {
				kit.FormRow(kit.FormRowOpt{Title: label, Kind: kit.FormKindText, Control: func() { input() }})
			} else {
				kit.Field(kit.FieldOpt{Label: label}, input)
			}
			return
		}
		// 3. 选择后更新草稿 Agent 及它的模型列表。
		opt := kit.SelectOpt{Options: choices, Label: label, Placeholder: label, Searchable: true, SearchPlaceholder: d.t("filter.agents"), Bordered: !inSheet}
		onChange := func() { selectAgent(value.Peek()) }
		if inSheet {
			kit.FormRow(kit.FormRowOpt{Title: label, Value: value, Select: opt}).OnChange(onChange)
			return
		}
		kit.Field(kit.FieldOpt{Label: label}, func() ui.Element { return kit.Select(value, opt).OnChange(onChange) })
		ui.DynamicOn(value.Get, func(agent string) {
			if i := slices.IndexFunc(choices, func(choice kit.SelectOption) bool { return choice.Value == agent }); i >= 0 && choices[i].Description != "" {
				kit.RowDescription(choices[i].Description)
			}
		})
	})
}

// newExecutorField 绘制默认 Executor 选择；切换机器时清空上一个 Executor 的目录。
func (d *Desktop) newExecutorField(inSheet bool) {
	label := d.t("executor")
	// 1. 只在可选 Executor 变化时重建选择控件。
	options := ui.NewMemoFunc(func() []kit.SelectOption {
		d.dialogsChanged.Get()
		executors := d.getDefaultExecutorChoices()
		options := make([]kit.SelectOption, 0, len(executors))
		for _, executor := range executors {
			options = append(options, kit.SelectOption{Value: executor.ID, Label: executor.ID, Description: getSingleLine(executor.Description)})
		}
		return options
	}, slices.Equal)
	ui.Dynamic(func() {
		choices := options.Get()
		value := ui.NewSignal(d.newExecutor)
		ui.Watch(func() string { d.dialogsChanged.Get(); return d.newExecutor }, func(next, _ string) { value.Set(next) })
		// 2. 更新草稿和输入框的工作位置摘要。
		onChange := func() {
			d.setNewLocation(value.Peek(), "")
			d.dialogsChanged.Notify()
			d.workspace.getRootSessionTab().optionsChanged.Notify()
		}
		opt := kit.SelectOpt{Options: choices, Label: label, Placeholder: label, Bordered: !inSheet}
		if inSheet {
			kit.FormRow(kit.FormRowOpt{Title: label, Value: value, Select: opt}).OnChange(onChange)
			return
		}
		kit.Field(kit.FieldOpt{Label: label}, func() ui.Element { return kit.Select(value, opt).OnChange(onChange) })
		ui.DynamicOn(value.Get, func(executor string) {
			if i := slices.IndexFunc(choices, func(choice kit.SelectOption) bool { return choice.Value == executor }); i >= 0 && choices[i].Description != "" {
				kit.RowDescription(choices[i].Description)
			}
		})
	})
}

// newDirectorySheetField 支持直接输入目录、选择常用目录和浏览子目录。
func (d *Desktop) newDirectorySheetField() {
	// 1. 地址框保留正在编辑的路径，切换 Executor 或解析完成后同步已选目录。
	query := ui.NewSignal(d.newDirectory)
	suggesting, typed := ui.NewSignal(false), ui.NewSignal(false)
	ui.Watch(func() string { d.dialogsChanged.Get(); return d.newDirectory }, func(next, _ string) { query.Set(next) })
	ui.Watch(func() string { d.dialogsChanged.Get(); return d.newExecutor }, func(_, _ string) {
		suggesting.Set(false)
		typed.Set(false)
		query.Set(d.newDirectory)
	})
	input := kit.SheetSearch(query, kit.SearchFieldOpt{Placeholder: d.t("directory")})
	input.Placeholder(func() string {
		d.dialogsChanged.Get()
		return cmp.Or(getDefaultDirectory(d.executors, d.newExecutor), d.t("directory"))
	})
	commitDirectory := func(resolve bool) {
		next := strings.TrimSpace(query.Peek())
		if next == d.newDirectory && d.directoryError == nil {
			query.Set(next)
			return
		}
		d.newDirectory, d.directoryError = next, nil
		query.Set(next)
		d.dialogsChanged.Notify()
		if resolve && next != "" && d.client != nil {
			d.resolveDirectory(false, d.newExecutor, next)
			return
		}
		d.workspace.getRootSessionTab().optionsChanged.Notify()
	}
	// 2. 点击后显示建议，编辑后的地址在 Enter、失焦或关闭面板时解析。
	finishEditing := func() {
		suggesting.Set(false)
		if typed.Peek() {
			typed.Set(false)
			commitDirectory(true)
		}
	}
	input.OnPressInside(func() { suggesting.Set(true) })
	input.OnChange(func() { typed.Set(true); suggesting.Set(true) }).OnSubmit(finishEditing)
	input.OnFocus(func(focused bool) {
		if !focused {
			finishEditing()
		}
	})
	ui.Watch(d.newWorkLocationOpen.Get, func(open, previous bool) {
		if previous && !open {
			finishEditing()
		}
	})
	// 3. 最近用过的目录可直接选中，子目录用其绝对路径继续浏览。
	ui.Dynamic(func() {
		if !suggesting.Get() {
			return
		}
		d.dialogsChanged.Get()
		address, executorID := query.Get(), d.newExecutor
		parent, prefix := splitDirectoryInput(address)
		d.loadDirectoryListing(executorID, parent)
		recents, children, listing := d.getDirectoryChoices(executorID, parent, prefix, address, typed.Get())
		for _, recent := range recents {
			kit.SheetItem(kit.ListRowOpt{Icon: kit.IconFolder, Title: path.Base(recent), Description: recent, Selected: address == recent}).KeepFocus().OnClick(func() {
				typed.Set(false)
				suggesting.Set(false)
				query.Set(recent)
				commitDirectory(false)
			})
		}
		if len(recents) > 0 && len(children) > 0 {
			kit.SheetSeparator()
		}
		for _, name := range children {
			kit.SheetItem(kit.ListRowOpt{Icon: kit.IconFolder, Title: name + "/"}).KeepFocus().OnClick(func() {
				next := path.Join(listing.Directory, name) + "/"
				input.ReplaceText(0, math.MaxInt, next)
			})
		}
		switch {
		case listing.Err != nil:
			kit.FieldMessage(kit.MessageError, d.getErrorMessage(listing.Err))
		case listing.Loading:
			kit.InlineHint("", true)
		case len(recents) == 0 && len(children) == 0:
			kit.InlineHint(d.t("no.subdirectories"), false)
		}
	})
	ui.Dynamic(func() {
		d.dialogsChanged.Get()
		if !typed.Get() && d.directoryError != nil {
			kit.FieldMessage(kit.MessageError, fmt.Sprintf(d.t("label.detail"), d.t("directory.invalid"), getDirectoryErrorDetail(d.directoryError)))
		}
	})
}

// getDirectoryChoices 返回此 Executor 和上级目录的候选，分别过滤最近目录和同级名称。
func (d *Desktop) getDirectoryChoices(executorID, parent, prefix, directory string, typed bool) (recents, subdirectories []string, listing directoryListing) {
	// 1. 最近目录仅在用户编辑后按完整地址前缀过滤。
	recents = getRecentDirectories(d.recentConversations, executorID, recentDirectoryLimit)
	if typed {
		address := strings.TrimSpace(directory)
		recents = slices.DeleteFunc(recents, func(recent string) bool { return !strings.HasPrefix(recent, address) })
	}
	// 2. 子目录只取所浏览的上一级，按地址末段过滤。
	listing = d.directoryListing
	if listing.ExecutorID != executorID || listing.Parent != parent {
		return recents, nil, directoryListing{}
	}
	for _, name := range listing.Names {
		if strings.HasPrefix(name, prefix) {
			subdirectories = append(subdirectories, name)
		}
	}
	return recents, subdirectories, listing
}

// directoryField 绘制带标签的目录输入框：点击或打字时给建议（最近用过的目录在前，其后是子目录），失焦时解析成绝对路径；
// isDialog 为真时编辑的是对话工作位置弹窗里 executorID 的目录，否则是新对话的目录。
func (d *Desktop) directoryField(key string, isDialog bool, executorID string, directory *string) {
	// 1. 解析失败显示在字段下方，输入框用危险色边线。
	kit.Field(kit.FieldOpt{Label: d.t("directory")}, func() ui.Element {
		value := ui.NewSignal(*directory)
		input := kit.TextAreaWith(value, kit.InputOpt{Placeholder: getDefaultDirectory(d.executors, executorID), Leading: kit.IconFolder}).Lines(1, 1)
		if isDialog && !d.isTouchPlatform() {
			input.AutoFocus()
		}
		t := kit.GetTheme()
		input.Key(key).Style(s.MinHeight(t.Metrics.ControlHeight), s.Height(t.Metrics.ControlHeight), s.When(func() bool { d.dialogsChanged.Get(); return d.directoryError != nil }, s.BorderColor(t.Colors.Danger)))
		editing := &d.directoryEditing
		setDirectory := func(next string) {
			*directory = next
			if isDialog {
				d.locationDirectories[executorID] = next
			}
			d.dialogsChanged.Notify()
		}
		ui.Watch(func() string {
			d.dialogsChanged.Get()
			if isDialog {
				return d.locationDirectories[executorID]
			}
			return *directory
		}, func(next, _ string) { *directory = next; value.Set(next) })
		// 2. 点击或键入时展开建议，失焦后解析目录。
		input.OnFocus(func(focused bool) {
			if focused {
				editing.IsFocused = true
				editing.ExecutorID = executorID
				return
			}
			resolving := editing.IsFocused && editing.ExecutorID == executorID && *directory != ""
			*editing = directoryEditing{}
			d.directoryListing = directoryListing{}
			if resolving {
				d.resolveDirectory(isDialog, executorID, *directory)
			}
			d.dialogsChanged.Notify()
		})
		input.OnPressInside(func() { editing.IsSuggesting = true; d.dialogsChanged.Notify() })
		input.OnChange(func() {
			editing.IsSuggesting, editing.IsTyped, d.directoryError = true, true, nil
			setDirectory(value.Peek())
		})
		input.OnTextKey(func(k ui.TextKey) bool { return k.Key == ui.KeyEnter })
		// 3. 最近目录在前，子目录按输入的最后一段过滤。
		var choices []string
		kit.CompletionMenu(input.Element, input, func() kit.CompletionOpt {
			d.dialogsChanged.Get()
			d.workspace.getRootSessionTab().optionsChanged.Get()
			open := input.Focused() && editing.IsSuggesting
			parent, prefix := splitDirectoryInput(*directory)
			if open {
				d.loadDirectoryListing(executorID, parent)
			}
			recents, subdirectories, listing := d.getDirectoryChoices(executorID, parent, prefix, *directory, editing.IsTyped)
			opt := kit.CompletionOpt{Open: open, Loading: listing.Loading, Empty: d.t("no.subdirectories")}
			for _, recent := range recents {
				opt.Items = append(opt.Items, kit.CompletionItem{Icon: kit.IconFolder, Title: path.Base(recent), Description: recent})
			}
			choices = recents
			for _, name := range subdirectories {
				choices = append(choices, path.Join(listing.Directory, name)+"/")
				opt.Items = append(opt.Items, kit.CompletionItem{Icon: kit.IconFolder, Title: name + "/"})
			}
			if listing.Err != nil {
				opt.Error = d.getErrorMessage(listing.Err)
			}
			return opt
		}, func(selected int) {
			if selected < 0 || selected >= len(choices) {
				return
			}
			next := choices[selected]
			editing.IsSuggesting = false
			setDirectory(next)
			value.Set(next)
			end := utf8.RuneCountInString(next)
			input.SetTextSelection(end, end)
		})
		return input.Element
	})
	ui.Dynamic(func() {
		d.dialogsChanged.Get()
		if d.directoryError != nil {
			kit.FieldMessage(kit.MessageError, fmt.Sprintf(d.t("label.detail"), d.t("directory.invalid"), getDirectoryErrorDetail(d.directoryError)))
		}
	})
}

// loadDirectoryListing 读取 executorID 上 parent 目录的子目录；同一个 Executor 和上级目录只请求一次。
func (d *Desktop) loadDirectoryListing(executorID, parent string) {
	// 1. 已经请求过（含请求中）的目录直接沿用。
	listing := d.directoryListing
	if d.client == nil || listing.ExecutorID == executorID && listing.Parent == parent && (listing.Loading || listing.Names != nil || listing.Err != nil) {
		return
	}
	d.directoryRequest++
	requestID := d.directoryRequest
	d.directoryListing = directoryListing{ExecutorID: executorID, Parent: parent, Loading: true}
	client := d.client
	d.tasks.Go(func() {
		result, err := client.GetWorkspaceDirectories(d.ctx, &runtimeclient.GetWorkspaceDirectoriesRequest{ExecutorID: executorID, Directory: parent})
		d.window.Update(func() {
			defer d.dialogsChanged.Notify()
			// 2. 只接受仍是当前请求的结果，目录已变化或已失焦时丢弃。
			if d.closed || requestID != d.directoryRequest {
				return
			}
			next := directoryListing{ExecutorID: executorID, Parent: parent, Err: err}
			if err == nil {
				next.Directory, next.Names = result.Directory, result.Directories
				if next.Names == nil {
					next.Names = []string{}
				}
			}
			d.directoryListing = next
		})
	})
}

// resolveDirectory 在 Executor 上把目录解析成绝对路径；仅当用户没有继续编辑时替换输入框内容，失败显示在字段下方。
func (d *Desktop) resolveDirectory(isDialog bool, executorID, directory string) {
	if d.client == nil {
		return
	}
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	d.tasks.Go(func() {
		resolved, err := client.ResolveWorkspaceDirectory(ctx, &runtimeclient.ResolveWorkspaceDirectoryRequest{ExecutorID: executorID, Directory: directory})
		d.window.Update(func() {
			defer d.dialogsChanged.Notify()
			d.handleDirectoryResolved(server, foreground, isDialog, executorID, directory, resolved, err)
		})
	})
}

// handleDirectoryResolved 回填仍在编辑的同一个目录输入框。
func (d *Desktop) handleDirectoryResolved(server *serverConnection, foreground uint64, isDialog bool, executorID, directory, resolved string, err error) {
	// 1. 旧输入的成功或错误都不写回。
	if !d.isForegroundServerRequest(server, foreground) {
		return
	}
	if isDialog {
		if !d.locationOpen || d.locationDefault != executorID || d.locationDirectories[executorID] != directory {
			return
		}
	} else if d.newExecutor != executorID || d.newDirectory != directory {
		return
	}
	d.directoryError = err
	if err != nil {
		return
	}
	if isDialog {
		d.locationDirectories[executorID] = resolved
	} else {
		d.newDirectory = resolved
		d.workspace.getRootSessionTab().optionsChanged.Notify()
	}
}

// openWorkLocation 复制对话设置到弹窗草稿，并读取这个对话的 MCP 连接。
func (d *Desktop) openWorkLocation() {
	defer d.dialogsChanged.Notify()
	d.locationOpen = true
	d.locationTab = 0
	d.locationError, d.directoryError = nil, nil
	d.directoryListing, d.directoryEditing = directoryListing{}, directoryEditing{}
	d.locationDefault, _ = getWorkLocation(d.workspace.record)
	d.locationDirectories = maps.Clone(d.workspace.record.ExecutorSettings.WorkspaceDirectories)
	if d.locationDirectories == nil {
		d.locationDirectories = map[string]string{}
	}
	d.locationAvailable = map[string]bool{}
	for _, executor := range d.executors {
		d.locationAvailable[executor.ID] = d.workspace.record.ExecutorSettings.IsExecutorAvailable(executor.ID)
	}
	d.mcpServers, d.mcpError = nil, nil
	d.loadMCP()
}

// workLocationDialog 绘制对话的工作位置弹窗：工作位置、MCP 和 Skill 三页；保存时写入 Executor 设置。
func (d *Desktop) workLocationDialog() {
	// 1. 分段切换固定在弹窗正文上方，正文滚动由 DialogWith 统一铺满弹窗全宽，不再嵌套手写 ui.Scroll。
	open := ui.NewSignal(d.locationOpen)
	ui.Watch(func() bool { d.dialogsChanged.Get(); return d.locationOpen }, func(v, _ bool) { open.Set(v) })

	selected := ui.NewSignal(d.locationTab)
	ui.Watch(open.Get, func(v, _ bool) {
		if v {
			selected.Set(d.locationTab)
		}
	})
	ui.Watch(selected.Get, func(next, _ int) { d.locationTab = next })
	ui.Watch(open.Get, func(v, _ bool) {
		if !v {
			d.locationOpen = false
			d.dialogsChanged.Notify()
		}
	})
	sections := []kit.SegmentedItem{{Icon: kit.IconFolder, Label: d.t("workspace")}, {Icon: kit.IconServerCog, Label: "MCP"}, {Icon: kit.IconBookOpen, Label: "Skill"}}
	opt := kit.DialogOpt{
		Title:      d.t("workspace"),
		FocusInput: true,
		HeaderExtra: func() {
			kit.SegmentedWith(selected, sections, kit.SegmentedOpt{}).Label(d.t("workspace")).Style(s.AlignSelf(s.Start))
		},
		ConfirmLabel:    d.t("save"),
		ConfirmDisabled: func() bool { d.dialogsChanged.Get(); return d.locationSaving }, OnConfirm: func() { open.Set(true); d.saveWorkLocation(); d.dialogsChanged.Notify() },
	}
	kit.DialogWith(open, opt, func(_ func()) {
		ui.DynamicOn(selected.Get, func(tab int) {
			switch tab {
			case 0:
				d.workLocationTab()
			case 1:
				ui.Dynamic(func() { d.dialogsChanged.Get(); d.mcpTab() })
			default:
				ui.Dynamic(func() {
					d.settingsChanged.Get()
					d.workspace.getRootSessionTab().optionsChanged.Get()
					d.dialogsChanged.Get()
					d.conversationSkillsTab()
				})
			}
		})
		ui.Dynamic(func() {
			d.dialogsChanged.Get()
			if d.locationError != nil {
				d.errorMessageView(d.locationError)
			}
		})
	})
}

// workLocationTab 绘制工作位置页：只读的 Agent、默认 Executor、默认 Executor 的目录，以及各 Executor 是否可用。
func (d *Desktop) workLocationTab() {
	// 1. Agent 创建后不能改，只读显示。
	kit.Field(kit.FieldOpt{Label: d.t("agent")}, func() ui.Element {
		agent := d.getSelectedSessionTab().getSessionInfo().Session.AgentName
		return kit.TextInputWith(ui.NewSignal(agent), kit.InputOpt{ReadOnly: true}).Element
	})
	// 2. 默认 Executor 只能从可用的、不是 memory 的 Executor 里选。
	executors := d.getSelectableExecutors()
	ui.DynamicOn(func() string {
		d.dialogsChanged.Get()
		key := d.locationDefault
		for _, executor := range executors {
			if d.locationAvailable[executor.ID] {
				key += "\x00" + executor.ID
			}
		}
		return key
	}, func(string) {
		ids, description, selected := []string{}, "", 0
		for _, executor := range d.getDefaultExecutorChoices() {
			if !d.locationAvailable[executor.ID] && executor.ID != d.locationDefault {
				continue
			}
			if executor.ID == d.locationDefault {
				selected, description = len(ids), executor.Description
			}
			ids = append(ids, executor.ID)
		}
		kit.Field(kit.FieldOpt{Label: d.t("default.executor"), Description: description}, func() ui.Element {
			choice := ui.NewSignal(selected)
			segmented := kit.Segmented(choice, ids).Style(s.AlignSelf(s.Start))
			ui.Watch(choice.Get, func(next, _ int) {
				d.locationDefault = ids[next]
				d.directoryError = nil
				d.directoryListing, d.directoryEditing = directoryListing{}, directoryEditing{}
				d.dialogsChanged.Notify()
			})
			return segmented
		})
	})
	// 3. 目录属于默认 Executor，各 Executor 的目录原文在弹窗里各自保留。
	ui.DynamicOn(func() string { d.dialogsChanged.Get(); return d.locationDefault }, func(id string) {
		directory := d.locationDirectories[id]
		d.directoryField("location-directory", true, id, &directory)
	})
	// 4. 每个 Executor 一行开关；在 Elevated 弹窗内直接用无外框的细分隔行，与上方表单字段落同一条左右对齐线。
	t := kit.GetTheme()
	ui.Column().Style(s.Gap(t.Space(1))).Children(func() {
		kit.RowTitle(d.t("available.executors"))
		kit.WithListSeparators(ui.Column().Style(s.Gap(0))).Children(func() {
			for _, executor := range executors {
				ui.Row().Key(executor.ID).Style(s.MinHeight(t.Metrics.HeaderHeight), s.Padding(t.Space(2), 0), s.Gap(t.Space(2)), s.Align(s.Center)).Children(func() {
					ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() {
						kit.RowTitle(executor.ID)
						if executor.Description != "" {
							kit.RowDescription(executor.Description)
						}
					})
					available := ui.NewSignal(d.locationAvailable[executor.ID] || executor.ID == d.locationDefault)
					kit.Switch(available, "").Label(executor.ID + "  " + d.t("available")).Disabled(func() bool { d.dialogsChanged.Get(); return executor.ID == d.locationDefault }).OnChange(func() { d.locationAvailable[executor.ID] = available.Peek(); d.dialogsChanged.Notify() })
				})
			}
		})
	})
}

// mcpTab 绘制 MCP 页：每个服务一行，状态点加状态文字，失败时显示原因；标题行有刷新。
func (d *Desktop) mcpTab() {
	t := kit.GetTheme()
	ui.Row().Style(s.Height(t.Metrics.HeaderHeight), s.Align(s.Center)).Children(func() {
		t.TextRole(ui.Text("MCP"), kit.TextTitle).Style(s.Grow(1))
		kit.IconButtonTip(kit.IconRefresh, d.t("refresh.mcp")).Disabled(d.mcpLoading).OnClick(func() {
			d.loadMCP()
		})
	})
	if d.mcpError != nil {
		d.errorMessageView(d.mcpError)
	}
	switch {
	case d.mcpLoading && len(d.mcpServers) == 0:
		kit.InlineHint("", true)
	case len(d.mcpServers) == 0 && d.mcpError == nil:
		kit.InlineHint(d.t("no.mcp.servers"), false)
	}
	for _, server := range d.mcpServers {
		stateLabel, color := d.t("mcp.connecting"), t.Colors.Warning
		switch server.State {
		case mcpclient.ConnectionStateConnected:
			stateLabel, color = d.t("mcp.connected"), t.Colors.Success
		case mcpclient.ConnectionStateFailed:
			stateLabel, color = d.t("mcp.failed"), t.Colors.Danger
		}
		detail := cmp.Or(server.Error, fmt.Sprintf(d.t("mcp.tools.count"), len(server.Tools)))
		row := kit.ListRow(kit.ListRowOpt{Icon: kit.IconServerCog, Title: server.ServerID, TitleSuffix: d.workspace.executorSuffix(server.ExecutorID), Description: detail, Trailing: func() {
			kit.StatusDot(color).Label(stateLabel)
			kit.RowDescription(stateLabel).Style(s.SingleLine(true))
		}})
		if server.Error != "" {
			kit.Tooltip(row, server.Error)
		}
	}
}

// conversationSkillsTab 绘制对话的完整 Skill 列表和全局开关。
func (d *Desktop) conversationSkillsTab() {
	// 1. 说明开关作用范围，读取包含禁用项的目录。
	kit.InlineHint(d.t("skill.toggle.global"), false)
	key := skillCatalogKey{ConversationID: d.workspace.record.ID, IncludeDisabled: true}
	catalog := d.loadSkillCatalog(key)
	switch {
	case catalog.Err != nil:
		d.errorMessageView(catalog.Err)
		kit.Button(d.t("retry")).Style(s.AlignSelf(s.Start)).OnClick(func() {
			delete(d.skillCatalogs, key)
			d.dialogsChanged.Notify()
		})
	case catalog.Loading:
		kit.InlineHint("", true)
	case len(catalog.Skills) == 0:
		kit.InlineHint(d.t("no.skills.available"), false)
	}
	// 2. 技能共用一张列表卡；禁用项弱化文字，开关与文字分开排布。
	if len(catalog.Skills) == 0 {
		return
	}
	t := kit.GetTheme()
	card := ui.Column().Style(s.Width(s.Fill), s.Gap(0), s.Radius(t.Metrics.RadiusLarge), s.Overflow(s.Clip), s.BorderWidth(1), s.BorderColor(t.Colors.Border))
	kit.WithListSeparators(card).Children(func() {
		for _, info := range catalog.Skills {
			ui.Row().Key(info.Name).Style(s.Width(s.Fill), s.Padding(0, t.Space(3), 0, 0), s.Gap(t.Space(2)), s.Align(s.Center)).Children(func() {
				row := kit.ListRow(kit.ListRowOpt{Icon: kit.IconBookOpen, Title: info.Name, Description: getSingleLine(info.Description)}).Style(s.Grow(1)).Style(s.Shrink(1)).Style(s.MinWidth(0)).Style(s.Overflow(s.Clip))
				if info.Disabled {
					row.Style(ui.LiveOpacity(.6))
				}
				d.skillSwitch(info, false)
			})
		}
	})
}

// saveWorkLocation 先把默认 Executor 的目录解析成绝对路径，再保存默认 Executor、它的目录和各 Executor 的可用设置。
func (d *Desktop) saveWorkLocation() {
	tab := d.getSelectedSessionTab()
	// 1. 非默认 Executor 的目录仍在弹窗内保留，不写入本次请求；openvaala 不在弹窗里，沿用原有可用状态。
	settings := d.workspace.record.ExecutorSettings
	settings.WorkspaceDirectories = maps.Clone(d.workspace.record.ExecutorSettings.WorkspaceDirectories)
	if settings.WorkspaceDirectories == nil {
		settings.WorkspaceDirectories = map[string]string{}
	}
	settings.DefaultExecutorID = d.locationDefault
	settings.ExecutorIDs = nil
	for _, executor := range d.executors {
		if d.locationAvailable[executor.ID] || executor.ID == d.locationDefault {
			settings.ExecutorIDs = append(settings.ExecutorIDs, executor.ID)
		}
	}
	directory := d.locationDirectories[d.locationDefault]
	oldLocation := getSidebarWorkLocation(d.workspace.record)
	server, target, client := d.serverConnection, tab.getReadingTarget(), d.client
	d.locationSaving = true
	d.tasks.Go(func() {
		// 2. 目录无效时不保存；其余错误来自 serve 的校验。
		var err error
		if directory != "" {
			directory, err = client.ResolveWorkspaceDirectory(d.ctx, &runtimeclient.ResolveWorkspaceDirectoryRequest{ExecutorID: settings.DefaultExecutorID, Directory: directory})
		}
		var saved defs.Conversation
		if err == nil {
			settings.WorkspaceDirectories[settings.DefaultExecutorID] = directory
			saved, err = client.SetConversationExecutorSettings(d.ctx, target.ConversationID, settings)
		}
		d.window.Update(func() {
			defer d.dialogsChanged.Notify()
			if err == nil {
				d.refreshSidebarServer(server, oldLocation, getSidebarWorkLocation(saved))
			}
			if d.closed || d.serverConnection != server || tab.workspace != d.workspace {
				return
			}
			d.locationSaving = false
			// 3. 失败时重新打开弹窗，保留草稿和错误；成功后更新标题栏、侧栏和这个对话的技能目录。
			if err != nil {
				d.locationError, d.locationOpen = err, true
				return
			}
			d.locationError = nil
			tab.workspace.record = saved
			maps.DeleteFunc(d.skillCatalogs, func(key skillCatalogKey, _ *skillCatalog) bool { return key.ConversationID == target.ConversationID })
			d.showSuccess(d.t("workspace.saved"), "")
		})
	})
}

// loadMCP 读取本对话的 MCP 连接事实；弹窗里的刷新也走这里。
func (d *Desktop) loadMCP() {
	tab := d.getSelectedSessionTab()
	target, client := tab.getReadingTarget(), d.client
	if client == nil || target.ConversationID == "" {
		return
	}
	d.mcpLoading = true
	d.tasks.Go(func() {
		servers, err := client.ListMCPServers(d.ctx, target.ConversationID)
		d.window.Update(func() {
			defer d.dialogsChanged.Notify()
			if d.closed || tab.workspace != d.workspace {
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
