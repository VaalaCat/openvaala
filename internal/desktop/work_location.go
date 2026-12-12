package desktop

import (
	"cmp"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/config"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/mcpclient"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"github.com/egoist/mygo/ui"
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
		win.Invalidate()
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
		win.Invalidate()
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
		win.Invalidate()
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
func (d *Desktop) newConversationFields(c *ui.Context) {
	t := kit.GetTheme(c)
	executors := d.getDefaultExecutorChoices()
	ui.Column(c).Width(320).Gap(t.Space(3)).Children(func() {
		// 1. Agent：有 agent/list 时是可搜索的下拉，否则是带标签的文本框。
		d.newAgentField(c)
		// 2. Executor：说明显示在字段下方；换 Executor 后目录属于另一台机器，清空重填。
		options := make([]kit.SelectOption, len(executors))
		description := ""
		for index, executor := range executors {
			options[index] = kit.SelectOption{Value: executor.ID, Label: executor.ID, Description: getSingleLine(executor.Description)}
			if executor.ID == d.newExecutor {
				description = executor.Description
			}
		}
		kit.Field(c, kit.FieldOpt{Label: d.t("executor"), Description: description}, func() ui.Element {
			executor := kit.Select(c.Key("new-executor"), &d.newExecutor, kit.SelectOpt{Options: options, Label: d.t("executor"), Placeholder: d.t("executor"), Bordered: true})
			if executor.Changed() {
				d.newDirectory, d.directoryError = "", nil
				d.directoryListing, d.directoryEditing = directoryListing{}, directoryEditing{}
			}
			return executor
		})
		// 3. 目录：输入时给子目录建议，失焦时解析成绝对路径。
		d.directoryField(c, "new-directory", false, d.newExecutor, &d.newDirectory)
	})
}

// newAgentField 绘制新对话的 Agent 字段：Agent 下拉的说明是所选 Agent 的描述和默认模型。
func (d *Desktop) newAgentField(c *ui.Context) {
	tab := d.getSelectedSessionTab()
	// 1. agent/list 不可用（旧服务）或为空时退回文本框，仍带标签。
	if len(d.agents) == 0 {
		kit.Field(c, kit.FieldOpt{Label: d.t("agent")}, func() ui.Element {
			input := kit.TextInputWith(c.Key("new-agent"), &d.newAgent, kit.InputOpt{Placeholder: "default"})
			if input.Changed() {
				d.loadModels(tab, tab.getReadingTarget())
			}
			return input
		})
		return
	}
	// 2. 下拉选项是 Agent 名，说明取所选 Agent。
	names := make([]string, len(d.agents))
	selected := d.newAgent
	if external := d.getExternalAgent(tab); external != nil {
		selected = external.Name
	}
	description := ""
	for index, agent := range d.agents {
		names[index] = agent.Name
		if agent.Name == selected {
			description = agent.Description
			if agent.DefaultModel != (defs.ModelRef{}) {
				description += "  " + agent.DefaultModel.String()
			}
		}
	}
	kit.Field(c, kit.FieldOpt{Label: d.t("agent"), Description: description}, func() ui.Element {
		agent := kit.Select(c.Key("new-agent"), &selected, kit.SelectOpt{Options: selectOptions(names, names), Label: d.t("agent"), Placeholder: d.t("agent"), Searchable: true, SearchPlaceholder: d.t("filter.agents"), Bordered: true})
		if agent.Changed() {
			d.newAgent = selected
			d.newModel, d.newEffort = "", ""
			d.draftOptions = nil
			d.loadModels(tab, tab.getReadingTarget())
		}
		return agent
	})
}

// directoryField 绘制带标签的目录输入框：点击或打字时给建议（最近用过的目录在前，其后是子目录），失焦时解析成绝对路径；
// isDialog 为真时编辑的是对话工作位置弹窗里 executorID 的目录，否则是新对话的目录。
func (d *Desktop) directoryField(c *ui.Context, key string, isDialog bool, executorID string, directory *string) {
	// 1. 解析失败显示在字段下方，输入框用危险色边线。
	field := kit.FieldOpt{Label: d.t("directory")}
	if d.directoryError != nil {
		field.Error = fmt.Sprintf(d.t("label.detail"), d.t("directory.invalid"), getDirectoryErrorDetail(d.directoryError))
	}
	kit.Field(c, field, func() ui.Element {
		input := kit.TextInputWith(c.Key(key), directory, kit.InputOpt{Placeholder: getDefaultDirectory(d.executors, executorID), Invalid: d.directoryError != nil, Leading: kit.IconFolder})
		editing := &d.directoryEditing
		if editing.IsCaretAtEndRequested {
			end := utf8.RuneCountInString(*directory)
			input.SetTextSelection(end, end)
			editing.IsCaretAtEndRequested = false
		}
		// 2. 点击输入框或打字时开始给建议，弹窗自动聚焦和 Tab 切入不打开；失焦时清掉建议，并把目录解析成绝对路径。
		clicked := input.Clicked()
		switch focused := input.Focused(); {
		case focused:
			if !editing.IsFocused || editing.ExecutorID != executorID {
				editing.ExecutorID, editing.IsSuggesting, editing.IsTyped = executorID, false, false
			}
			if clicked {
				editing.IsSuggesting = true
			}
			if input.Changed() {
				editing.IsSuggesting, editing.IsTyped, d.directoryError = true, true, nil
			}
		case editing.IsFocused:
			resolving := editing.ExecutorID == executorID && *directory != ""
			*editing = directoryEditing{}
			d.directoryListing = directoryListing{}
			if resolving {
				d.resolveDirectory(isDialog, executorID, *directory)
			}
		}
		editing.IsFocused = input.Focused()
		// 3. 建议先是最近用过的目录（显示目录名和完整路径，打过字后只留以输入开头的），再是上级目录的子目录里名称以输入末段开头的那些。
		open := editing.IsFocused && editing.IsSuggesting
		parent, prefix := splitDirectoryInput(*directory)
		if open {
			d.loadDirectoryListing(executorID, parent)
		}
		listing := d.directoryListing
		recents := getRecentDirectories(d.recentConversations, executorID, recentDirectoryLimit)
		if editing.IsTyped {
			recents = slices.DeleteFunc(recents, func(recent string) bool { return !strings.HasPrefix(recent, strings.TrimSpace(*directory)) })
		}
		opt := kit.CompletionOpt{Open: open, Loading: listing.Loading, Empty: d.t("no.subdirectories")}
		for _, recent := range recents {
			opt.Items = append(opt.Items, kit.CompletionItem{Icon: kit.IconFolder, Title: path.Base(recent), Description: recent})
		}
		names := []string{}
		for _, name := range listing.Names {
			if len(name) >= len(prefix) && name[:len(prefix)] == prefix {
				names = append(names, name)
				opt.Items = append(opt.Items, kit.CompletionItem{Icon: kit.IconFolder, Title: name + "/"})
			}
		}
		if listing.Err != nil {
			opt.Error = d.getErrorMessage(listing.Err)
		}
		// 4. 选中最近用过的目录直接填入，选中子目录进入下一层。
		switch selected := kit.CompletionMenu(c, input, input, opt); {
		case selected >= 0 && selected < len(recents):
			*directory = recents[selected]
			editing.IsSuggesting, editing.IsCaretAtEndRequested = false, true
			c.AnimationFrame()
		case selected >= len(recents) && selected < len(recents)+len(names):
			*directory = path.Join(listing.Directory, names[selected-len(recents)]) + "/"
			editing.IsSuggesting, editing.IsCaretAtEndRequested = false, true
			c.AnimationFrame()
		}
		return input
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
		d.window.Update(func() { d.handleDirectoryResolved(server, foreground, isDialog, executorID, directory, resolved, err) })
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
	}
}

// openWorkLocation 复制对话设置到弹窗草稿，并读取这个对话的 MCP 连接。
func (d *Desktop) openWorkLocation() {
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
func (d *Desktop) workLocationDialog(c *ui.Context) {
	// 1. 分段切换固定在弹窗正文上方，正文滚动由 DialogWith 统一铺满弹窗全宽，不再嵌套手写 ui.Scroll。
	sections := []kit.SegmentedItem{{Icon: kit.IconFolder, Label: d.t("workspace")}, {Icon: kit.IconServerCog, Label: "MCP"}, {Icon: kit.IconBookOpen, Label: "Skill"}}
	opt := kit.DialogOpt{
		Title: d.t("workspace"),
		HeaderExtra: func() {
			kit.SegmentedWith(c, &d.locationTab, sections, kit.SegmentedOpt{}).Label(d.t("workspace")).AlignSelf(ui.Start)
		},
		ConfirmLabel:    d.t("save"),
		ConfirmDisabled: d.locationSaving,
	}
	if kit.DialogWith(c, &d.locationOpen, opt, func() {
		switch d.locationTab {
		case 0:
			d.workLocationTab(c)
		case 1:
			d.mcpTab(c)
		default:
			d.conversationSkillsTab(c)
		}
		if d.locationError != nil {
			d.errorMessageView(c, d.locationError)
		}
	}) {
		d.saveWorkLocation()
	}
}

// workLocationTab 绘制工作位置页：只读的 Agent、默认 Executor、默认 Executor 的目录，以及各 Executor 是否可用。
func (d *Desktop) workLocationTab(c *ui.Context) {
	// 1. Agent 创建后不能改，只读显示。
	kit.Field(c, kit.FieldOpt{Label: d.t("agent")}, func() ui.Element {
		agent := d.getSelectedSessionTab().getSessionInfo().Session.AgentName
		return kit.TextInputWith(c.Key("location-agent"), &agent, kit.InputOpt{ReadOnly: true})
	})
	// 2. 默认 Executor 只能从可用的、不是 memory 的 Executor 里选。
	executors := d.getSelectableExecutors()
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
	kit.Field(c, kit.FieldOpt{Label: d.t("default.executor"), Description: description}, func() ui.Element {
		before := selected
		segmented := kit.Segmented(c, &selected, ids).AlignSelf(ui.Start)
		if selected != before {
			d.locationDefault = ids[selected]
			d.directoryError = nil
			d.directoryListing, d.directoryEditing = directoryListing{}, directoryEditing{}
		}
		return segmented
	})
	// 3. 目录属于默认 Executor，各 Executor 的目录原文在弹窗里各自保留。
	directory := d.locationDirectories[d.locationDefault]
	d.directoryField(c, "location-directory", true, d.locationDefault, &directory)
	d.locationDirectories[d.locationDefault] = directory
	// 4. 每个 Executor 一行开关；在 Elevated 弹窗内直接用无外框的细分隔行，与上方表单字段落同一条左右对齐线。
	t := kit.GetTheme(c)
	ui.Column(c).Gap(t.Space(1)).Children(func() {
		kit.RowTitle(c, d.t("available.executors"))
		kit.WithListSeparators(c, ui.Column(c).Gap(0)).Children(func() {
			for _, executor := range executors {
				ui.Row(c.Key(executor.ID)).MinHeight(t.Metrics.HeaderHeight).Padding(t.Space(2), 0).Gap(t.Space(3)).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
						kit.RowTitle(c, executor.ID)
						if executor.Description != "" {
							kit.RowDescription(c, executor.Description)
						}
					})
					available := d.locationAvailable[executor.ID] || executor.ID == d.locationDefault
					if kit.Switch(c, &available, "").Label(executor.ID + "  " + d.t("available")).Disabled(executor.ID == d.locationDefault).Changed() {
						d.locationAvailable[executor.ID] = available
					}
				})
			}
		})
	})
}

// mcpTab 绘制 MCP 页：每个服务一行，状态点加状态文字，失败时显示原因；标题行有刷新。
func (d *Desktop) mcpTab(c *ui.Context) {
	t := kit.GetTheme(c)
	ui.Row(c).Height(t.Metrics.HeaderHeight).AlignItems(ui.Center).Children(func() {
		t.TextRole(ui.Text(c, "MCP"), kit.TextTitle).Grow(1)
		if kit.IconButtonTip(c, kit.IconRefresh, d.t("refresh.mcp")).Disabled(d.mcpLoading).Clicked() {
			d.loadMCP()
		}
	})
	if d.mcpError != nil {
		d.errorMessageView(c, d.mcpError)
	}
	switch {
	case d.mcpLoading && len(d.mcpServers) == 0:
		kit.InlineHint(c, "", true)
	case len(d.mcpServers) == 0 && d.mcpError == nil:
		kit.InlineHint(c, d.t("no.mcp.servers"), false)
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
		row := kit.ListRow(c.Key(server.ExecutorID+"/"+server.ServerID), kit.ListRowOpt{Icon: kit.IconServerCog, Title: server.ServerID, TitleSuffix: d.workspace.executorSuffix(server.ExecutorID), Description: detail, Trailing: func() {
			kit.StatusDot(c, color).Label(stateLabel)
			kit.RowDescription(c, stateLabel).SingleLine()
		}})
		if server.Error != "" {
			kit.Tooltip(c, row, server.Error)
		}
	}
}

// conversationSkillsTab 绘制对话的完整 Skill 列表和全局开关。
func (d *Desktop) conversationSkillsTab(c *ui.Context) {
	// 1. 说明开关作用范围，读取包含禁用项的目录。
	kit.InlineHint(c, d.t("skill.toggle.global"), false)
	key := skillCatalogKey{ConversationID: d.workspace.record.ID, IncludeDisabled: true}
	catalog := d.loadSkillCatalog(key)
	switch {
	case catalog.Err != nil:
		d.errorMessageView(c, catalog.Err)
		if kit.Button(c, d.t("retry")).AlignSelf(ui.Start).Clicked() {
			delete(d.skillCatalogs, key)
		}
	case catalog.Loading:
		kit.InlineHint(c, "", true)
	case len(catalog.Skills) == 0:
		kit.InlineHint(c, d.t("no.skills.available"), false)
	}
	// 2. 技能共用一张列表卡；禁用项弱化文字，开关与文字分开排布。
	if len(catalog.Skills) == 0 {
		return
	}
	t := kit.GetTheme(c)
	card := ui.Column(c).FillWidth().Gap(0).Radius(t.Metrics.RadiusLarge).Clip().Border(1, t.Colors.Border)
	kit.WithListSeparators(c, card).Children(func() {
		for _, info := range catalog.Skills {
			ui.Row(c.Key(info.Name)).FillWidth().Padding(0, t.Space(3), 0, 0).Gap(t.Space(2)).AlignItems(ui.Center).Children(func() {
				row := kit.ListRow(c, kit.ListRowOpt{Icon: kit.IconBookOpen, Title: info.Name, Description: getSingleLine(info.Description)}).Grow(1).Shrink(1).MinWidth(0).Clip()
				if info.Disabled {
					row.Opacity(.6)
				}
				d.skillSwitch(c, info, false)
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
