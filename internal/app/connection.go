package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
)

// getActiveServerTarget 返回当前应当连接的远端服务器档案；isLocal 为 true 时连接本机 serve。
func (d *Desktop) getActiveServerTarget() (target *remoteServer, isLocal bool) {
	// 1. 命令行 --url 一次性覆盖优先级最高。
	if d.serverOverride != nil {
		return d.serverOverride, false
	}
	// 2. 偏好里显式选中的远端服务器。
	if d.preferences.ActiveServer != "" && d.preferences.ActiveServer != localServerID {
		if index := slices.IndexFunc(d.preferences.RemoteServers, func(s remoteServer) bool { return s.ID == d.preferences.ActiveServer }); index >= 0 {
			return &d.preferences.RemoteServers[index], false
		}
	}
	// 3. 偏好还没显式选过服务器时，回落到 config.yaml 的 client.url；否则连接本机。
	if d.preferences.ActiveServer == "" && d.defaultRemote != nil {
		return d.defaultRemote, false
	}
	d.localServer.ID = localServerID
	return &d.localServer, true
}

const maxSidebarConnections = 3

// updateServerConnections 按右侧档案和侧栏可见顺序更新连接池。
func (d *Desktop) updateServerConnections() {
	// 1. 选中档案优先，余下按可见档案顺序补位。
	target, _ := d.getActiveServerTarget()
	desired := d.getDesiredServerProfiles()
	if d.serverConnections == nil {
		d.serverConnections = make(map[string]*serverConnection)
	}
	keep := make(map[string]bool, len(desired))
	for _, profile := range desired {
		if server := d.serverConnections[profile.ID]; server != nil && (profile.ID == localServerID || server.url == profile.URL && server.token == profile.Token) {
			keep[profile.ID] = true
		}
	}
	// 2. 释放旧前台并取消退出池的客户端。
	previous := d.serverConnection
	replaceForeground := previous != d.serverConnections[target.ID] || !keep[target.ID]
	var seq uint64
	if replaceForeground {
		d.readingSequence = max(d.readingSequence, d.getSelectedReadingTarget().Request) + 1
		seq = d.readingSequence
		d.cancelOpeningConversation(true)
	}
	for id, server := range d.serverConnections {
		if !keep[id] {
			if server.cancel != nil {
				server.cancel()
			}
			if server.done != nil {
				d.retiringConnections = append(d.retiringConnections, server.done)
			}
			delete(d.serverConnections, id)
		}
	}
	d.retiringConnections = slices.DeleteFunc(d.retiringConnections, func(done <-chan struct{}) bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
	// 3. 补位，拨号任务等待已取消的客户端退出。
	for _, profile := range desired {
		if keep[profile.ID] {
			continue
		}
		server := &serverConnection{profileID: profile.ID, url: profile.URL, token: profile.Token,
			connectionState: runtimeclient.ConnectionConnecting, unreadConversations: make(map[defs.ConversationID]bool)}
		d.serverConnections[profile.ID] = server
		if profile.ID == target.ID && d.startTargetError != nil && d.serverOverride == nil && d.preferences.ActiveServer == "" {
			server.connectionError = d.startTargetError
			continue
		}
		if d.window != nil {
			d.startServerConnection(server, d.retiringConnections)
		}
	}
	if replaceForeground {
		d.releaseDisplayedConversation()
		d.displayConversation(newDesktopConversation(readingTarget{server: d.serverConnections[target.ID], Request: seq}, defs.Conversation{}), d.serverConnections[target.ID])
		d.installForegroundServer(d.serverConnections[target.ID])
		if d.serverConnection.connectionState == runtimeclient.ConnectionConnected {
			d.activateForegroundServer(d.serverConnection)
		}
	}
	if d.sidebarSearchOpen {
		d.refreshSidebarSearch()
	}
}

// isPooledServer 本次连接是否仍属于窗口连接池？
func (d *Desktop) isPooledServer(server *serverConnection) bool {
	return !d.closed && server != nil && d.serverConnections[server.profileID] == server
}

// startServerConnection 解析档案，运行客户端并把事件投递到窗口。
func (d *Desktop) startServerConnection(server *serverConnection, retiring []<-chan struct{}) {
	// 1. 建立独立生命周期，等待退池客户端退出。
	ctx, cancel := context.WithCancel(d.ctx)
	done := make(chan struct{})
	server.ctx, server.cancel, server.done = ctx, cancel, done
	server.connecting = true
	retiring = slices.Clone(retiring)
	profileID, runtimeURL, token := server.profileID, server.url, server.token
	d.tasks.Go(func() {
		defer close(done)
		for _, retired := range retiring {
			select {
			case <-ctx.Done():
				return
			case <-retired:
			}
		}
		if ctx.Err() != nil {
			return
		}
		// 2. 本机先发现 serve，再为本档案构造唯一客户端。
		var err error
		var serverID string
		if profileID == localServerID {
			var connection runtimeEndpoint
			connection, err = d.startLocalRuntime(ctx)
			runtimeURL, token, serverID = connection.URL, connection.Token, connection.ServerID
		}
		var client runtimeclient.Client
		if err == nil {
			opt := runtimeclient.NewClientOpt(runtimeURL, token)
			opt.FailRequestsWhenDisconnected, opt.DisableSubmitInputRetry, opt.RPCFrameCapacity = true, true, 2000
			client, err = runtimeclient.NewClient(opt)
		}
		d.window.Update(func() {
			defer d.connectionChanged.Notify()
			if !d.isPooledServer(server) {
				return
			}
			server.connecting, server.connectionError, server.client = false, err, client
			if err != nil {
				server.clientStopped = true
				if opening := d.opening; opening != nil && opening.tab.workspace.server == server {
					d.handleReadingFailed(opening.tab.getReadingTarget(), err)
				}
				return
			}
			server.connectedServer = runtimeEndpoint{URL: runtimeURL, Token: token}
			d.publishAppState()
			if profileID == localServerID {
				d.localServer.URL = runtimeURL
			}
			d.setServerIdentity(server, serverID)
		})
		if err != nil {
			return
		}
		// 3. 等待 Run 和事件读取一起结束。
		stopped := make(chan error, 1)
		go func() { stopped <- client.Run(ctx) }()
		for event := range client.Events() {
			foreground := server.foregroundEvents.Load()
			d.window.Update(func() {
				d.handleServerEvent(server, foreground, event)
			})
		}
		runErr := <-stopped
		d.window.Update(func() {
			defer d.connectionChanged.Notify()
			if d.isPooledServer(server) {
				server.clientStopped = true
				if runErr != nil && ctx.Err() == nil {
					server.connectionError = runErr
					if opening := d.opening; opening != nil && opening.tab.workspace.server == server {
						d.handleReadingFailed(opening.tab.getReadingTarget(), runErr)
					}
				}
			}
		})
	})
}

// connect 重试指定档案；已停止的客户端在原档案上重新启动。
func (d *Desktop) connect(server *serverConnection) {
	defer d.connectionChanged.Notify()
	if server.connecting {
		return
	}
	if server.client == nil || server.clientStopped {
		if server == d.serverConnection && d.startTargetError != nil && d.preferences.ActiveServer == "" {
			return
		}
		if server.cancel != nil {
			server.cancel()
		}
		var retiring []<-chan struct{}
		if server.done != nil {
			retiring = append(retiring, server.done)
		}
		server.client, server.clientStopped, server.connectionState = nil, false, runtimeclient.ConnectionConnecting
		d.startServerConnection(server, retiring)
		if d.opening == nil && d.workspace.server == server && d.workspace.record.ID != "" {
			conv := d.workspace.record
			d.beginConversationReading(server, conv.ID, conv.RootSessionID, conv)
		}
		return
	}
	// 1. 重连请求只更新发出请求的那一条连接。
	server.connecting = true
	server.connectionRequest++
	ctx, client, request := server.ctx, server.client, server.connectionRequest
	d.tasks.Go(func() {
		err := client.Reconnect(ctx)
		d.window.Update(func() {
			defer d.connectionChanged.Notify()
			if !d.isPooledServer(server) || server.connectionRequest != request {
				return
			}
			server.connecting = false
			if err != nil && ctx.Err() == nil {
				server.connectionError = err
			}
		})
	})
}

// isForegroundServerRequest 本次响应是否仍属于所选服务器及原来的选择批次？
func (d *Desktop) isForegroundServerRequest(server *serverConnection, foreground uint64) bool {
	// 1. 同一档案重新选中也会使用新批次。
	return !d.closed && d.serverConnection == server && d.foregroundRequest == foreground
}

// loadServerIdentity 更新右侧档案的名称和节点地址。
func (d *Desktop) loadServerIdentity(server *serverConnection) {
	// 1. 使用前台请求编号接收节点地址。
	client, ctx, request := server.client, d.foregroundCtx, d.foregroundRequest
	d.tasks.Go(func() {
		status, err := client.GetWorldStatus(ctx)
		d.window.Update(func() {
			if !d.isForegroundServerRequest(server, request) {
				return
			}
			defer d.connectionChanged.Notify()
			defer d.sidebarChanged.Notify()
			profile, local := d.getActiveServerTarget()
			previous := *profile
			input, _ := parseRemoteServerInput(profile.URL, "")
			if local || (profile.Name == "" && (input.WorldTarget == nil || input.WorldTarget.Name == "")) {
				profile.Name = server.name
			}
			if err == nil && (profile.NodeAddr == nil || *profile.NodeAddr != status.NodeAddr) {
				profile.NodeAddr = &status.NodeAddr
			}
			if !local && *profile != previous {
				d.savePreferencesWithToast()
			}
		})
	})
}

// receiveServerLists 在窗口回调中接收本连接的列表；请求期间失效的结果不写入。
func (d *Desktop) receiveServerLists(server *serverConnection) {
	select {
	case result := <-server.agentsRead:
		defer d.connectionChanged.Notify()
		defer d.settingsChanged.Notify()
		server.agentsRead = nil
		if !server.agentsRequested {
			d.loadAgents(server)
		} else {
			server.agentsError = result.err
			if result.err == nil {
				server.agents = result.value
			}
			if server == d.serverConnection && d.page == "agents" {
				d.loadAgentSettings()
			}
		}
	default:
	}
	select {
	case result := <-server.executorsRead:
		defer d.connectionChanged.Notify()
		defer d.settingsChanged.Notify()
		server.executorsRead = nil
		if !server.executorsRequested {
			d.loadExecutors(server)
		} else {
			server.executorsError = result.err
			if result.err == nil {
				server.executors = result.value
				d.syncExecutorStatusSubscriptions(server)
			}
		}
	default:
	}
	select {
	case result := <-server.recentRead:
		defer d.sidebarChanged.Notify()
		defer d.sidebarChanged.Notify()
		server.recentRead = nil
		if !server.recentRequested {
			d.loadRecentConversations(server)
		} else if result.err != nil {
			telemetry.GetLogger(d.ctx).Warn("load recent conversations failed", "error", result.err)
		} else {
			recent := make([]defs.Conversation, 0, len(result.value.Conversations))
			for _, entry := range result.value.Conversations {
				recent = append(recent, entry.Conversation)
			}
			server.recentConversations = recent
			if server == d.serverConnection {
				d.handleRecentConversationsLoaded(recent)
			}
		}
	default:
	}
	select {
	case result := <-server.archivedRead:
		defer d.sidebarChanged.Notify()
		server.archivedRead = nil
		if !server.archivedRequested {
			if server == d.serverConnection && d.archived {
				d.loadArchivedConversations(true)
			}
		} else {
			server.conversationError = result.err
			if result.err == nil {
				if server.archivedFromStart {
					server.conversations = nil
				}
				for _, entry := range result.value.Conversations {
					if i := slices.IndexFunc(server.conversations, func(prev dao.ConversationListEntry) bool { return prev.Conversation.ID == entry.Conversation.ID }); i >= 0 {
						server.conversations[i] = entry
					} else {
						server.conversations = append(server.conversations, entry)
					}
				}
				server.conversationCursor = result.value.NextCursor
			}
		}
	default:
	}
}

// activateForegroundServer 加载右侧工作台并登记右侧订阅。
func (d *Desktop) activateForegroundServer(server *serverConnection) {
	// 1. 旧订阅释放后再加载工作台。
	if server.client == nil {
		return
	}
	if release := server.foregroundRelease; release != nil {
		ctx, request := d.foregroundCtx, d.foregroundRequest
		d.tasks.Go(func() {
			select {
			case <-ctx.Done():
				return
			case <-release:
			}
			d.window.Update(func() { d.handleForegroundReleased(server, request, release) })
		})
		return
	}
	if server.foregroundEvents.Load() == 0 {
		server.foregroundEvents.Store(d.foregroundRequest)
	}
	d.loadServerIdentity(server)
	d.restoreAppConversation()
	if d.archived {
		d.loadArchivedConversations(true)
	}
	d.loadRecentConversations(server)
	d.handleRecentConversationsLoaded(server.recentConversations)
	if tab := d.workspace.getRootSessionTab(); d.opening == nil && !tab.modelLoading {
		d.loadModels(tab, tab.getReadingTarget())
	}
	d.loadExecutors(server)
	d.loadAgents(server)
	if d.page == "world" && (!d.isWorldDirty() || d.worldRestarting) {
		d.loadWorldSettings()
	}
	if d.page != "world" {
		d.loadSettingsPage(d.page)
	}
	client, ctx := server.client, d.foregroundCtx
	d.tasks.Go(func() { _ = client.SubscribeTerminals(ctx) })
	for tab := range d.serverTerminalTabs(server) {
		d.attachTerminal(tab)
	}
	if d.workspace.server == server {
		d.syncRunningTerminals(d.workspace)
	}
}

// handleForegroundReleased 接收前台退订回执，继续等待新退订或激活服务器。
func (d *Desktop) handleForegroundReleased(server *serverConnection, request uint64, release <-chan struct{}) {
	// 1. 前台已更换或本次清理已处理时丢弃回执。
	if !d.isForegroundServerRequest(server, request) || server.foregroundRelease == nil {
		return
	}
	// 2. 只清除已结束的退订；换对话新排入的退订继续由激活流程等待。
	if server.foregroundRelease == release {
		server.foregroundRelease = nil
	}
	if server.connectionState == runtimeclient.ConnectionConnected {
		d.activateForegroundServer(server)
	}
}

// installForegroundServer 交接右侧工作台，提交服务器身份后退订原服务器的阅读和终端。
func (d *Desktop) installForegroundServer(server *serverConnection) {
	defer d.navigationChanged.Notify()
	defer d.connectionChanged.Notify()
	// 1. 清除旧工作台的附属任务，终端保留屏幕并等待下次接入。
	previous := d.serverConnection
	if d.cancelForeground != nil {
		d.cancelForeground()
	}
	d.resetServerTools()
	// 2. 新工作台使用独立的前台请求批次；连接池继续持有侧栏订阅。
	d.foregroundRequest++
	d.foregroundCtx, d.cancelForeground = context.WithCancel(d.ctx)
	d.serverConnection = server
	if previous != nil {
		d.handleTerminalsDisconnected(previous)
	}
}

// releaseDisplayedConversation 停止旧前台阅读和终端订阅，保留工作区。
func (d *Desktop) releaseDisplayedConversation() {
	if server := d.serverConnection; server != nil {
		d.releaseServerSubscriptions(server, true, cancelConversationReading(d.workspace)...)
	}
}

// releaseServerSubscriptions 等待该次打开请求退出后归还后台阅读；离开前台时同时退订终端。
func (d *Desktop) releaseServerSubscriptions(server *serverConnection, terminals bool, opened ...<-chan struct{}) {
	// 1. 作废队列中的旧事件，串行归还该连接的订阅。
	if terminals || server != d.serverConnection {
		server.foregroundEvents.Store(0)
	}
	if server.client == nil || server.ctx == nil || server.clientStopped {
		return
	}
	prior := server.foregroundRelease
	done := make(chan struct{})
	server.foregroundRelease = done
	client, parentCtx := server.client, server.ctx
	d.tasks.Go(func() {
		defer close(done)
		for _, wait := range append([]<-chan struct{}{prior}, opened...) {
			if wait != nil {
				select {
				case <-wait:
				case <-parentCtx.Done():
					return
				}
			}
		}
		// 2. 使用独立期限退订，不阻塞窗口或下一台服务器的读取。
		ctx, cancel := context.WithTimeout(parentCtx, 2*time.Second)
		defer cancel()
		var tasks sync.WaitGroup
		if terminals {
			tasks.Go(func() { _ = client.UnsubscribeTerminals(ctx) })
		}
		_ = client.CloseConversation(ctx)
		tasks.Wait()
	})
}

// switchServer 切换到指定服务器（localServerID 表示本机）；若有未保存设置编辑先弹确认框。
func (d *Desktop) switchServer(serverID string) {
	// 1. 保护未保存的设置草稿。
	if d.isProviderDirty() || d.isExecutorDirty() || d.isAgentDirty() || d.isWorldDirty() {
		d.confirm = confirmation{Kind: "switch-server", ServerID: serverID}
		d.confirmOpen = true
		d.dialogsChanged.Notify()
		return
	}
	d.forceSwitchServer(serverID)
}

// forceSwitchServer 选中档案，更新连接池并持久化选择。
func (d *Desktop) forceSwitchServer(profileID string) {
	// 1. 档案菜单显式切换服务器，未指定阅读目标。
	if d.opening != nil && d.opening.tab.workspace.server.profileID != profileID {
		d.cancelOpeningConversation(true)
	}
	d.setServerProfile(profileID)
	d.updateServerConnections()
	d.savePreferencesWithToast()
}

// setServerProfile 记录已选档案并在侧栏显示它。
func (d *Desktop) setServerProfile(profileID string) {
	// 1. 切换档案并清除启动时的覆盖设置。
	if d.serverOverride != nil && d.serverOverride.ID != profileID {
		d.serverOverride = nil
	}
	d.startTargetError = nil
	switch profileID {
	case "startup-remote":
	case "config-remote":
		d.preferences.ActiveServer = ""
	default:
		d.preferences.ActiveServer = profileID
	}
	if profileID == "" {
		profile, _ := d.getActiveServerTarget()
		profileID = profile.ID
	}
	d.preferences.HiddenServers = slices.DeleteFunc(d.preferences.HiddenServers, func(hidden string) bool { return hidden == profileID })
}

// resetServerTools 离开服务器时清理工作台附属的设置和列表。
func (d *Desktop) resetServerTools() {
	// 1. 收起编辑表单。
	d.clearWorldSettings()
	d.newLocationPinned = false
	// 2. 服务端工具与配置只属于旧服务器。
	d.clearWorkLocation()
	d.titleEditingID = ""
	d.setNewLocation(defs.LocalExecutorID, "")
	d.newAgent, d.newModel, d.newEffort = "default", "", ""
	d.previousConversation = defs.Conversation{}
	d.draftProbe, d.draftOptions, d.importDialog = nil, nil, nil
	d.draftCatalogLocation = runtime.ExternalAgentLocation{}
	d.executorConfigs = nil
	d.executorConfigsLoading = false
	d.executorConfigsError = nil
	d.sshConfigHosts = nil
	d.sshConfigHostsLoaded = false
	d.sshImportSelected = ""
	d.closeExecutorEditor()
	d.executorSaving = false
	d.executorError = nil
	d.executorTestSuccess = ""
	d.executorTestError = nil
	d.skillCatalogs = make(map[skillCatalogKey]*skillCatalog)
	d.configuredSkills = nil
	d.rpcError = nil
	d.rpcFrames = nil
	d.rpcRows = nil
	d.rpcLoading = false
	d.rpcPaused = false
	d.rpcSelected = 0
	d.providers = nil
	d.defaultModel, d.defaultModelSelection = defs.ModelRef{}, defs.ModelRef{}
	d.defaultModelSaving = false
	d.modelDefaults = defs.ModelDefaults{}
	d.closeSettingsEditor("agents")
	d.agentModels = nil
	d.agentSettingsSkills, d.agentSkillsLoading, d.agentSkillsError = nil, false, nil
	d.agentPresets, d.agentPresetQuery = nil, ""
	d.agentBaseline = agentSettingsDraft{}
	d.agentSaving, d.agentError = false, nil
	d.closeSettingsEditor("providers")
	d.settingsItemOpen = false
	d.providerLoading = false
	d.providerSaving = false
	d.providerError = nil
	d.catalogProviders, d.catalogModels = nil, nil
	d.catalogRequested, d.catalogError, d.modelsFetching = false, nil, false
	d.selectedCatalog, d.manualModel = "", ""
	d.hooks = nil
	d.settingsError = nil
	d.settingsLoading = false
	d.settingsRequest++
}

// handleServerEvent 按连接的前台身份交付排队事件，侧栏始终接收连接和运行状态。
func (d *Desktop) handleServerEvent(server *serverConnection, foreground uint64, event runtimeclient.ClientEvent) {
	switch event.(type) {
	case *runtimeclient.ConnectionChanged, *runtimeclient.RunningConversationsChanged, *runtimeclient.ExecutorStatusChanged:
	case *runtimeclient.BrowserFrameReceived, *runtimeclient.BrowserEventReceived, *runtimeclient.BrowserClosedEvent, *runtimeclient.TerminalsChanged, *runtimeclient.TerminalOutput, *runtimeclient.TerminalExited:
		// 同服换对话时，前台的浏览器和终端事件不按阅读批次过滤。
		if foreground == 0 || server != d.serverConnection {
			return
		}
	default:
		if foreground == 0 || server.foregroundEvents.Load() != foreground {
			return
		}
	}
	d.handleClientEvent(server, event)
}

// handleClientEvent 按真实事件归属更新连接、列表和当前阅读内容。
func (d *Desktop) handleClientEvent(server *serverConnection, event runtimeclient.ClientEvent) {
	// 1. 连接和运行列表由发出事件的服务器接收。
	if !d.isPooledServer(server) {
		return
	}
	switch event := event.(type) {
	case *runtimeclient.ConnectionChanged:
		defer d.connectionChanged.Notify()
		defer d.sidebarChanged.Notify()
		server.connectionState, server.connectionError, server.worldRoute = event.State, event.Err, event.WorldRoute
		if event.State == runtimeclient.ConnectionConnected {
			server.agentsRequested, server.executorsRequested, server.archivedRequested, server.recentRequested = false, false, false, false
			d.setServerIdentity(server, event.ServerID)
			server.name = event.ServerInfo.Name
			server.refreshPagesOnConnect = true
			d.loadSidebarProjects(server)
			if server.client != nil {
				client, ctx := server.client, server.ctx
				if ctx == nil {
					ctx = d.ctx
				}
				d.tasks.Go(func() { _ = client.SubscribeRunningConversations(ctx) })
			}
			if opening := d.opening; opening != nil && opening.tab.workspace.server == server {
				d.startOpeningSubscription(opening)
			}
			if server == d.serverConnection {
				d.activateForegroundServer(server)
			}
		} else {
			server.executorSubscriptions = nil
			if opening := d.opening; opening != nil && opening.tab.workspace.server == server {
				// 客户端重连后恢复同一阅读订阅，等待它重新交付首屏位置。
				opening.firstPage = nil
				opening.conversationSynced = false
			}
			// 离线的旧响应不再写入列表；已有页等重连更新。
			server.projectsRequest++
			server.projectsLoading = false
			for _, page := range server.projectPages {
				page.request++
				page.loading = false
			}
			if page := server.timePage; page != nil {
				page.request++
				page.loading = false
			}
			server.searchPage = nil
			server.runningKnown = false
			for id, lookup := range server.runningLocations {
				if lookup.conversation.ID == "" {
					delete(server.runningLocations, id)
				}
			}
			d.handleTerminalsDisconnected(server)
		}
		return
	case *runtimeclient.RunningConversationsChanged:
		defer d.sidebarChanged.Notify()
		d.handleSidebarRunning(server, event)
		return
	case *runtimeclient.ExecutorStatusChanged:
		d.handleExecutorStatus(server, event.ExecutorID, event.Status)
		return
	}
	// 2. 后台只接收正在打开的对话事件，不接管前台终端。
	if server != d.serverConnection {
		if opening := d.opening; opening != nil && opening.tab.workspace.server == server {
			d.handleConversationEvent(server, event)
		}
		return
	}
	switch event := event.(type) {
	case *runtimeclient.BrowserFrameReceived:
		d.routeBrowserEvent(server, event.AttachmentID, event)
	case *runtimeclient.BrowserEventReceived:
		d.routeBrowserEvent(server, event.AttachmentID, event)
	case *runtimeclient.BrowserClosedEvent:
		d.routeBrowserEvent(server, event.AttachmentID, event)
		d.browserChanged.Notify()
	case *runtimeclient.TerminalsChanged:
		d.handleTerminalsChanged(server, event)
		d.terminalChanged.Notify()
	case *runtimeclient.TerminalOutput:
		d.handleTerminalOutput(server, event)
	case *runtimeclient.TerminalExited:
		d.handleTerminalExited(server, event)
		d.terminalChanged.Notify()
	case *runtimeclient.RPCLogChanged:
		if d.shownRightPanel == panelRPC {
			d.loadRPCFrames()
		}
	default:
		// 3. 订阅事件始终交给正在打开的阅读内容；工作台仍使用已显示的身份。
		d.handleConversationEvent(server, event)
	}
}

// handleConversationEvent 按当前订阅合并快照、实时条目和运行变化。
func (d *Desktop) handleConversationEvent(server *serverConnection, event runtimeclient.ClientEvent) {
	tab := d.workspace.lastSessionTab
	// 1. 匹配打开编号之后才接收该订阅后续的增量。
	reading := d.workspace.getRootSessionTab()
	opening := d.opening
	if opening != nil && opening.tab.workspace.server != server {
		opening = nil
	}
	if opening != nil {
		reading = opening.tab
		if !opening.conversationSynced || opening.openError != nil {
			switch event.(type) {
			case *runtimeclient.ConversationSynced, *runtimeclient.ConversationSyncFailed:
			default:
				return
			}
		}
	}
	// 2. 就绪快照启动首屏查询；其余事件就地合并。
	switch event := event.(type) {
	case *runtimeclient.ConversationSynced:
		if event.ConversationID != reading.workspace.record.ID {
			return
		}
		if opening != nil {
			if event.OpenRequest != opening.tab.readingRequest || opening.openError != nil {
				return
			}
			opening.conversationSynced = true
		}
		for page := range reading.workspace.sessionTabs {
			defer page.signalSessionInfo(page.getSessionInfo())
			defer page.optionsChanged.Notify()
		}
		previousLocation := reading.workspace.record.ExecutorSettings.GetConversationWorkLocation()
		reading.workspace.record = event.Conversation
		reading.workspace.sessionInfos = event.SessionInfos
		defer reading.workspace.sessionInfosChanged.Notify()
		if opening != nil && opening.showLoading {
			defer d.navigationChanged.Notify()
		}
		// 对话配置生效后，订阅会关闭并重新同步对话；此时重读两种技能目录。
		if server == d.serverConnection {
			completionKey := skillCatalogKey{ConversationID: event.ConversationID}
			reloadCompletion := reading.workspace == d.workspace && d.skillCatalogs[completionKey] != nil
			managementKey := skillCatalogKey{ConversationID: event.ConversationID, IncludeDisabled: true}
			management := d.skillCatalogs[managementKey]
			delete(d.skillCatalogs, completionKey)
			delete(d.skillCatalogs, managementKey)
			if management != nil && reading.workspace == d.workspace && previousLocation == event.Conversation.ExecutorSettings.GetConversationWorkLocation() {
				d.refreshSkillCatalog(managementKey, management.Skills)
			}
			if reloadCompletion {
				d.loadSkillCatalog(completionKey)
			}
		}
		if reading.sessionID == "" {
			reading.sessionID = event.Conversation.RootSessionID
		}
	case *runtimeclient.SessionSyncing:
		reading = reading.workspace.getSessionTab(event.ConversationID, event.SessionID)
		if reading == nil {
			return
		}
		// 重订阅期间保留可见内容，废弃已发出的旧分页。
		defer reading.itemsChanged.Notify()
		reading.historySyncing = true
		reading.historyPageRequest++
		reading.historyLoading = false
		if opening != nil && opening.tab == reading {
			opening.firstPage = nil
		}
	case *runtimeclient.SessionSynced:
		reading = reading.workspace.getSessionTab(event.ConversationID, event.SessionID)
		if reading == nil {
			return
		}
		defer reading.itemsChanged.Notify()
		defer reading.optionsChanged.Notify()
		if event.HistorySource != "" {
			if reading.historySource != "" && reading.historySource != event.HistorySource {
				reading.pinnedTurn, reading.submittedItems, reading.pinRequested = "", nil, false
				reading.messageReading = nil
			}
			reading.historySource = event.HistorySource
		}
		reading.historySyncing = event.Restoring
		reading.externalOptions, reading.externalCommands, reading.externalCapabilities = event.Options, event.Commands, event.Capabilities
		reading.setPendingInputs(event.PendingInputs)
		readPage := !reading.readingReady || reading.displayedHistory != nil || event.HistoryAction == runtimeclient.HistoryReplace
		if opening != nil && reading == opening.tab {
			opening.firstPage = nil
		} else {
			reading.historyRestoring = event.HistoryAction == runtimeclient.HistoryWait
		}
		switch event.HistoryAction {
		case runtimeclient.HistoryWait:
			if opening == nil {
				reading.readingReady, reading.historyLoading, reading.historyError = false, false, nil
			}
			return
		case runtimeclient.HistoryReplace:
			if opening == nil {
				previous := reading.displayedHistory
				if previous == nil {
					previous = reading.items
				}
				list := reading.messageList
				reading.readingRequest++
				reading.resetHistoryPage()
				reading.displayedHistory = previous
				reading.messageList = list
			} else if reading == opening.tab && reading.workspace == d.workspace && reading.displayedHistory == nil {
				reading.displayedHistory = reading.items
			}
			reading.items = nil
			clear(reading.toolProgress)
			clear(reading.turns)
		}
		// 首次同步以新快照为基线，上一页只保留在可见缓存中。
		if opening != nil && reading == opening.tab && reading.workspace == d.workspace || !reading.readingReady && reading.displayedHistory != nil {
			if reading.displayedHistory == nil {
				reading.displayedHistory = reading.items
			}
			reading.items = nil
		}
		reading.mergeSavedItems(event.Items, false)
		reading.items = slices.DeleteFunc(reading.items, func(view viewItem) bool { return view.Ordinal == 0 })
		for _, stream := range event.StreamingItems {
			reading.mergeStreamingItem(stream.Item, stream.ItemIndex)
		}
		reading.rebuildTrajectory()
		if opening != nil && reading == opening.tab {
			d.loadOpeningPage(opening)
			return
		}
		reading.readingReady = true
		if readPage {
			reading.historyLoading = false
			d.loadHistory(reading)
			d.loadModels(reading, reading.getReadingTarget())
			if tab == reading {
				d.loadPanel(d.getShownRightPanelID(), reading)
			}
		}
	case *runtimeclient.ItemsSaved:
		reading = reading.workspace.getSessionTab(event.ConversationID, event.SessionID)
		if reading == nil {
			return
		}
		reading.mergeSavedItems(event.Items, opening == nil)
		reading.itemsChanged.Notify()
		if event.SessionID == reading.workspace.record.RootSessionID && d.getSidebarConversation(server, event.ConversationID).ID == "" {
			d.refreshSidebarServer(server, getSidebarWorkLocation(reading.workspace.record))
		}
	case *runtimeclient.ItemChanged:
		reading = reading.workspace.getSessionTab(event.ConversationID, event.SessionID)
		if reading == nil {
			return
		}
		reading.applyItemChange(event)
		reading.itemsChanged.Notify()
	case *runtimeclient.TurnStarted:
		reading = reading.workspace.getSessionTab(event.ConversationID, event.SessionID)
		if reading == nil {
			return
		}
		if reading.turns[event.TurnID].Status != defs.TurnStatusRunning {
			defer reading.activeTurnChanged.Notify()
		}
		if reading.turnIDs != nil && !slices.Contains(reading.turnIDs, event.TurnID) {
			reading.turnIDs = slices.Insert(reading.turnIDs, 0, event.TurnID)
			reading.trajectoryTurnsChanged.Notify()
		}
		reading.turns[event.TurnID] = defs.Turn{ID: event.TurnID, Status: defs.TurnStatusRunning}
	case *runtimeclient.TurnFinished:
		reading = reading.workspace.getSessionTab(event.ConversationID, event.SessionID)
		if reading == nil {
			return
		}
		if reading.turns[event.TurnID].Status != event.Status {
			defer reading.activeTurnChanged.Notify()
		}
		d.handleConversationFinished(server, event.ConversationID, event.Error)
		if opening == nil && reading == tab && d.getShownRightPanelID() == panelFiles {
			d.refreshFiles(reading)
		}
		turn := reading.turns[event.TurnID]
		turn.ID = event.TurnID
		turn.Status = event.Status
		turn.Error = event.Error
		reading.turns[event.TurnID] = turn
		if opening == nil {
			d.loadTurnRecords(reading, []defs.TurnID{event.TurnID})
		}
		d.refreshSidebarServer(server, getSidebarWorkLocation(reading.workspace.record))
	case *runtimeclient.SessionPendingInputsChanged:
		reading = reading.workspace.getSessionTab(event.ConversationID, event.SessionID)
		if reading == nil {
			return
		}
		reading.setPendingInputs(event.PendingInputs)
	case *runtimeclient.SessionExternalStateChanged:
		reading = reading.workspace.getSessionTab(event.ConversationID, event.SessionID)
		if reading == nil {
			return
		}
		defer reading.optionsChanged.Notify()
		reading.externalOptions, reading.externalCommands, reading.externalCapabilities = &event.Options, event.Commands, &event.Capabilities
		if opening == nil {
			d.loadModels(reading, reading.getReadingTarget())
		}
	case *runtimeclient.SessionStatusChanged:
		if event.ConversationID != reading.workspace.record.ID {
			return
		}
		page := reading.workspace.getSessionTab(event.ConversationID, event.Info.Session.ID)
		if page != nil {
			defer page.signalSessionInfo(page.getSessionInfo())
			old := page.getSessionInfo().Session
			if old.Model != event.Info.Session.Model || old.AgentName != event.Info.Session.AgentName || (old.External == nil) != (event.Info.Session.External == nil) || old.DetachedConversationID != event.Info.Session.DetachedConversationID {
				defer page.optionsChanged.Notify()
			}
		}
		defer reading.workspace.sessionInfosChanged.Notify()
		found := false
		for i := range reading.workspace.sessionInfos {
			if reading.workspace.sessionInfos[i].Session.ID == event.Info.Session.ID {
				previous := reading.workspace.sessionInfos[i].Session.AgentName
				reading.workspace.sessionInfos[i] = event.Info
				if previous != event.Info.Session.AgentName && opening == nil {
					if page := reading.workspace.getSessionTab(event.ConversationID, event.Info.Session.ID); page != nil {
						d.refreshSessionAgent(page)
					}
				}
				found = true
				break
			}
		}
		if !found {
			reading.workspace.sessionInfos = append(reading.workspace.sessionInfos, event.Info)
		}
	case *runtimeclient.ConversationTitleChanged:
		defer d.sidebarChanged.Notify()
		defer reading.workspace.tabListChanged.Notify()
		if event.ConversationID == reading.workspace.record.ID {
			reading.workspace.record.Title = event.Title
		}
		for i := range server.recentConversations {
			if server.recentConversations[i].ID == event.ConversationID {
				server.recentConversations[i].Title = event.Title
			}
		}
		for i := range server.conversations {
			if server.conversations[i].Conversation.ID == event.ConversationID {
				server.conversations[i].Conversation.Title = event.Title
			}
		}
	case *runtimeclient.ConversationSyncFailed:
		if event.SessionID != "" {
			reading = reading.workspace.getSessionTab(event.ConversationID, event.SessionID)
			if opening != nil && reading == opening.tab {
				if event.OpenRequest == 0 || event.OpenRequest == reading.readingRequest {
					d.handleReadingFailed(reading.getReadingTarget(), event.Err)
				}
				return
			}
			if reading != nil {
				defer reading.itemsChanged.Notify()
				defer reading.optionsChanged.Notify()
				reading.historyError = event.Err
				reading.readingReady = false
				reading.historyLoading = false
				reading.historyRestoring = false
			}
			return
		}
		if event.ConversationID == reading.workspace.record.ID && (opening == nil || event.OpenRequest == opening.tab.readingRequest) {
			if opening != nil {
				d.handleReadingFailed(opening.tab.getReadingTarget(), event.Err)
			} else {
				for page := range reading.workspace.sessionTabs {
					defer page.itemsChanged.Notify()
					defer page.optionsChanged.Notify()
					page.historyError = event.Err
					page.readingReady = false
					page.historyRestoring = false
					page.historyLoading = false
				}
			}
		}
	case *runtimeclient.ToolProgress:
		reading = reading.workspace.getSessionTab(event.ConversationID, event.SessionID)
		if reading == nil {
			return
		}
		reading.applyToolProgress(event)
	case *runtimeclient.HookRunChanged:
		reading = reading.workspace.getSessionTab(event.ConversationID, event.SessionID)
		if reading == nil {
			return
		}
		reading.applyHookRun(event)
		reading.itemsChanged.Notify()
	}
}

// handleConversationFinished 窗口在后台时把对话标为未读，并发系统通知；点击通知聚焦窗口并打开该对话。
func (d *Desktop) handleConversationFinished(server *serverConnection, conversationID defs.ConversationID, failure string) {
	defer d.sidebarChanged.Notify()
	// 1. 窗口在前台时用户已经看到结果，不标记也不通知。
	if d.window == nil || d.window.IsFocused() {
		return
	}
	// 手测（macOS 真机）：设置 → 通用里关闭「完成时发送系统通知」，发一条要跑十几秒的消息后切到别的应用，完成时不应弹出系统通知，
	// 但侧栏该对话仍有未读蓝点；再打开开关重复一遍，应弹出通知，点击通知回到该对话。
	server.unreadConversations[conversationID] = true
	if !d.preferences.NotifyOnFinish {
		return
	}
	// 2. 标题和根 Session 优先取侧栏已有记录。
	conv := d.getSidebarConversation(server, conversationID)
	if conv.ID == "" {
		conv.ID = conversationID
	}
	body := failure
	if body == "" {
		body = d.t("completed")
	}
	notification := mygo.NewNotification(mygo.NotificationOptions{ID: "conversation-" + server.profileID + "-" + string(conversationID), Title: conversationTitle(conv), Body: body})
	notification.OnClick(func() { d.handleConversationNotificationClick(server, conv) })
	// 3. 系统通知是辅助提示，不可用或被拒绝时不打扰用户。
	d.tasks.Go(func() {
		if mygo.NotificationsSupported() {
			_ = notification.Show()
		}
	})
}

// handleConversationNotificationClick 恢复窗口并打开通知对应的会话。
func (d *Desktop) handleConversationNotificationClick(server *serverConnection, conv defs.Conversation) {
	d.window.Update(func() {
		if !d.isPooledServer(server) {
			return
		}
		d.window.Restore()
		d.window.Show()
		d.window.Focus()
		d.openSidebarConversation(server, conv)
	})
}

// setServerIdentity 更新握手身份并迁移连接前的前台草稿。
func (d *Desktop) setServerIdentity(server *serverConnection, serverID string) {
	// 1. 首次收到身份时迁移本档案的临时草稿。
	if serverID == "" {
		return
	}
	if server == d.serverConnection && server.serverID != "" && server.serverID != serverID && d.workspace.record.ID == "" {
		root := d.workspace.getRootSessionTab()
		if root.composer.draft != nil {
			d.parkedDrafts[draftKey{ServerID: server.serverID}] = root.composer.draft
		}
		key := draftKey{ServerID: serverID}
		root.composer.draft = cmp.Or(d.parkedDrafts[key], &conversationDraft{})
		defer root.composer.draft.draftChanged.Notify()
		delete(d.parkedDrafts, key)
	} else if server.serverID == "" {
		provisional := draftKey{ServerID: server.profileID}
		if draft := d.parkedDrafts[provisional]; draft != nil {
			d.parkedDrafts[draftKey{ServerID: serverID}] = draft
			delete(d.parkedDrafts, provisional)
		}
	}
	server.serverID = serverID
}

// isReading 事件是否属于此刻阅读的 Session？
func (tab *sessionTab) isReading(conversationID defs.ConversationID, sessionID defs.SessionID) bool {
	return tab.workspace.record.ID == conversationID && tab.sessionID == sessionID
}

// getSessionInfo 返回当前阅读 Session 的服务端信息。
func (tab *sessionTab) getSessionInfo() runtime.SessionRuntimeInfo {
	// 1. 从对话订阅记录查找阅读目标。
	for _, info := range tab.workspace.sessionInfos {
		if info.Session.ID == tab.sessionID {
			return info
		}
	}
	return runtime.SessionRuntimeInfo{}
}

// getModelAgentName 返回模型选择器此刻对应的执行者。
func (d *Desktop) getModelAgentName(tab *sessionTab) string {
	// 1. 草稿取工作位置选择，已有会话取服务端记录。
	if tab.workspace.record.ID == "" {
		return cmp.Or(d.newAgent, "default")
	}
	return cmp.Or(tab.getSessionInfo().Session.AgentName, "default")
}

// isDisconnected 此服务器是否已经断开或连接失败？
func (server *serverConnection) isDisconnected() bool {
	return server.connectionError != nil || server.clientStopped || server.connectionState == runtimeclient.ConnectionReconnecting
}

// getConnectionTooltip 返回连接问题的悬停摘要。
func (d *Desktop) getConnectionTooltip() string {
	if d.connectionError == nil {
		return d.getConnectionMessage(d.serverConnection)
	}
	return d.getConnectionMessage(d.serverConnection) + "\n" + d.getConnectionErrorSummary(d.connectionError)
}

// getConnectionMessage 返回连接问题的本地化原因；没有错误只是在重连时说明正在重连。
func (d *Desktop) getConnectionMessage(server *serverConnection) string {
	err := server.connectionError
	if server.profileID != localServerID {
		name := d.getServerProfileName(server)
		switch {
		case err == nil:
			return fmt.Sprintf(d.t("connection.banner.remote.reconnecting"), name)
		case errors.Is(err, worldpeer.ErrUnauthorized):
			return fmt.Sprintf(d.t("connection.banner.remote.unauthorized"), name)
		case errors.Is(err, runtimeclient.ErrConnectionLost), errors.Is(err, runtimeclient.ErrClientStopped):
			return fmt.Sprintf(d.t("connection.banner.remote.lost"), name)
		}
		return fmt.Sprintf(d.t("connection.banner.remote.failed"), name)
	}
	switch {
	case err == nil:
		return d.t("connection.banner.reconnecting")
	case errors.Is(err, worldpeer.ErrUnauthorized):
		return d.t("error.unauthorized")
	case strings.Contains(err.Error(), "runtime server exited"):
		return d.t("connection.banner.exited")
	case errors.Is(err, runtimeclient.ErrConnectionLost), errors.Is(err, runtimeclient.ErrClientStopped):
		return d.t("error.connection.lost")
	}
	return d.t("connection.banner.failed")
}

// signalSessionInfo 仅向本会话实际发生变化的控件交付运行或用量更新。
func (tab *sessionTab) signalSessionInfo(before runtime.SessionRuntimeInfo) {
	after := tab.getSessionInfo()
	if before.ActiveTurnID != after.ActiveTurnID || before.State != after.State {
		tab.activeTurnChanged.Notify()
	}
	if before.Context != after.Context || before.Usage != after.Usage {
		tab.contextUsageChanged.Notify()
	}
}
