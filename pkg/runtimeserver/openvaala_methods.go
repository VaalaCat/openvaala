package runtimeserver

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/VaalaCat/openvaala/pkg/workspace"
	"io/fs"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/VaalaCat/openvaala/internal/config"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/externalagent"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/VaalaCat/openvaala/pkg/world"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
)

// maxItemsPageBytes 是一页日志累计 JSON 字节数的截取值，超过后保留当前 Item 再截断。
// 一页可超出该值一条 Item；单条 Item 超过客户端帧上限时，客户端读取失败并重连。
const maxItemsPageBytes = 4 << 20

var errSessionPermissionDenied = errors.New("permission denied")

// collaborationPermissionError 只读取调用方自己的记录，为已分离的会话说明原对话的权限。
func collaborationPermissionError(ctx context.Context, rt runtime.Runtime, cid defs.ConversationID, sid defs.SessionID) error {
	source, err := rt.GetSession(ctx, cid, sid)
	if err != nil {
		return errSessionPermissionDenied
	}
	return source.WithDetachOriginHint(errSessionPermissionDenied)
}

// scopedOpenVaalaMethods 列出会话连接可调用的方法及其目标范围。
var scopedOpenVaalaMethods = map[string]sessionMethodScope{
	runtimeprotocol.InitializeMethod: sessionMethodGlobal,
	"agent/list":                     sessionMethodGlobal,
	"agent/getOptions":               sessionMethodGlobal,
	"executor/list":                  sessionMethodBoundConversation,
	"executor/tool":                  sessionMethodBoundConversation,
	"skill/list":                     sessionMethodGlobal,
	"skill/get":                      sessionMethodGlobal,
	"terminal/open":                  sessionMethodBoundConversation,
	"terminal/attach":                sessionMethodGlobal,
	"terminal/input":                 sessionMethodGlobal,
	"terminal/close":                 sessionMethodGlobal,
	"terminal/capture":               sessionMethodGlobal,
	"terminal/subscribe":             sessionMethodGlobal,
	"terminal/unsubscribe":           sessionMethodGlobal,
	"executor/exec":                  sessionMethodBoundConversation,
	"executor/copyFile":              sessionMethodBoundConversation,
	"session/spawn":                  sessionMethodConversation,
	"session/send":                   sessionMethodConversation,
	"session/wait":                   sessionMethodConversation,
	"session/setOption":              sessionMethodDescendant,
	"session/reload":                 sessionMethodDescendant,
	"session/stop":                   sessionMethodDescendant,
	"session/update":                 sessionMethodDescendant,
	"session/list":                   sessionMethodConversation,
	"attachment/uploadChunk":         sessionMethodConversation,
	"session/turns/list":             sessionMethodDescendant,
	"session/turns/get":              sessionMethodDescendant,
	"session/items/list":             sessionMethodDescendant,
	"session/history":                sessionMethodConversation,
	"session/details":                sessionMethodDescendant,
	"session/subscribe":              sessionMethodDescendant,
	"session/unsubscribe":            sessionMethodDescendant,
	"world/listPeers":                sessionMethodGlobal,
	"world/sendMessage":              sessionMethodGlobal,
	"world/inspectPeer":              sessionMethodGlobal,
	"world/readConversation":         sessionMethodGlobal,
	"world/interruptSession":         sessionMethodGlobal,
}

// openvaalaMethods 是 OpenVaala 协议的方法表：方法名 → 解析参数 → 调用对应的 Runtime 公开方法。
var openvaalaMethods = map[string]methodHandler{
	"server/resetToken":        newMethodHandler(handleResetToken),
	"world/getStatus":          newMethodHandler(handleWorldGetStatus),
	"world/listPeers":          newMethodHandler(handleWorldListPeers),
	"world/sendMessage":        newMethodHandlerWithResult[world.SendMessageRequest, *world.WorldMessage](handleWorldSendMessage),
	"world/inspectPeer":        newMethodHandlerWithResult[world.InspectNodeRequest, *world.InspectNodeResult](handleWorldInspectPeer),
	"world/readConversation":   newMethodHandlerWithResult[world.ReadConversationRequest, *world.ReadConversationResult](handleWorldReadConversation),
	"world/interruptSession":   newMethodHandlerWithResult[world.InterruptSessionRequest, *world.InterruptSessionResult](handleWorldInterruptSession),
	"world/forward":            newMethodHandler(handleWorldForward),
	"world/listMessages":       newMethodHandler(handleWorldListMessages),
	"world/cancelMessage":      newMethodHandler(handleWorldCancelMessage),
	"world/listThreads":        newMethodHandler(handleWorldListThreads),
	"world/subscribe":          newMethodHandler(handleWorldSubscribe),
	"world/unsubscribe":        newMethodHandler(handleWorldUnsubscribe),
	"world/admin/listUsers":    newMethodHandler(handleWorldAdminListUsers),
	"world/admin/getACLMatrix": newMethodHandler(handleWorldAdminGetACLMatrix),
	"world/admin/listNodes":    newMethodHandler(handleWorldAdminListNodes),
	"world/admin/revokeNode":   newMethodHandler(handleWorldAdminRevokeNode),
	"world/admin/revokeOwner":  newMethodHandler(handleWorldAdminRevokeOwner),
	"world/admin/listTokens":   newMethodHandler(handleWorldAdminListTokens),
	"world/admin/createToken":  newMethodHandler(handleWorldAdminCreateToken),
	"world/admin/revokeToken":  newMethodHandler(handleWorldAdminRevokeToken),
	"world/admin/listDomains":  newMethodHandler(handleWorldAdminListDomains),
	"world/admin/addDomain":    newMethodHandler(handleWorldAdminAddDomain),
	"world/admin/acceptDomain": newMethodHandler(handleWorldAdminDomainDecision(true)),
	"world/admin/rejectDomain": newMethodHandler(handleWorldAdminDomainDecision(false)),
	"world/admin/deleteDomain": newMethodHandler(handleWorldAdminDeleteDomain),
	"world/admin/getACL":       newMethodHandler(handleWorldAdminGetACL),
	"world/admin/replaceACL":   newMethodHandler(handleWorldAdminReplaceACL),

	"agent/getOptions":                 newDeferredMethodHandler(handleAgentGetOptions),
	"agent/listSessions":               newDeferredMethodHandler(handleAgentListSessions),
	"agent/previewSession":             newDeferredMethodHandler(handleAgentPreviewSession),
	"session/setOption":                newConversationMethodHandler(handleSessionSetOption, func(p *runtimeprotocol.SetSessionOptionParams) defs.ConversationID { return p.ConversationID }),
	"session/reload":                   newConversationMethodHandler(handleSessionReload, func(p *runtimeprotocol.SessionParams) defs.ConversationID { return p.ConversationID }),
	"session/import":                   newDeferredMethodHandler(handleSessionImport),
	"session/detach":                   newConversationMethodHandler(handleSessionDetach, func(p *runtimeprotocol.SessionParams) defs.ConversationID { return p.ConversationID }),
	"session/spawn":                    newConversationMethodHandler(handleSessionSpawn, func(p *runtimeprotocol.SpawnSessionParams) defs.ConversationID { return p.ConversationID }),
	"session/send":                     newConversationMethodHandler(handleSessionSend, func(p *runtimeprotocol.SendSessionParams) defs.ConversationID { return p.ConversationID }),
	"session/wait":                     newDeferredMethodHandler(handleSessionWait),
	"session/stop":                     newConversationMethodHandler(handleSessionStop, func(p *runtimeprotocol.StopSessionParams) defs.ConversationID { return p.ConversationID }),
	"session/update":                   newConversationMethodHandler(handleSessionUpdate, func(p *runtimeprotocol.UpdateSessionParams) defs.ConversationID { return p.ConversationID }),
	"executor/exec":                    newDeferredMethodHandler(handleExecutorExec),
	"executor/copyFile":                newDeferredMethodHandler(handleExecutorCopyFile),
	"executor/tool":                    newDeferredMethodHandler(handleExecutorTool),
	runtimeprotocol.InitializeMethod:   newMethodHandler(handleInitialize),
	"conversation/create":              newDeferredMethodHandler(handleConversationCreate),
	"conversation/open":                newConversationMethodHandler(handleConversationOpen, func(p *runtimeprotocol.OpenConversationParams) defs.ConversationID { return p.ConversationID }),
	"conversation/read":                newMethodHandler(handleConversationRead),
	"conversation/list":                newMethodHandler(handleConversationList),
	"project/list":                     newMethodHandler(handleProjectList),
	"project/create":                   newMethodHandler(handleProjectCreate),
	"project/setName":                  newMethodHandler(handleProjectSetName),
	"project/delete":                   newMethodHandler(handleProjectDelete),
	"conversation/setTitle":            newConversationMethodHandler(handleConversationSetTitle, func(p *runtimeprotocol.SetConversationTitleParams) defs.ConversationID { return p.ConversationID }),
	"conversation/fork":                newDeferredMethodHandler(handleConversationFork),
	"conversation/setArchived":         newConversationMethodHandler(handleConversationSetArchived, func(p *runtimeprotocol.SetConversationArchivedParams) defs.ConversationID { return p.ConversationID }),
	"conversation/delete":              newConversationMethodHandler(handleConversationDelete, func(p *runtimeprotocol.ConversationParams) defs.ConversationID { return p.ConversationID }),
	"conversation/setExecutorSettings": newConversationMethodHandler(handleConversationSetExecutorSettings, func(p *runtimeprotocol.SetExecutorSettingsParams) defs.ConversationID { return p.ConversationID }),
	"conversation/submitInput":         newConversationMethodHandler(handleConversationSubmitInput, func(p *runtimeprotocol.SubmitInputParams) defs.ConversationID { return p.ConversationID }),
	"attachment/uploadChunk": newOrderedMethodHandler(handleAttachmentUploadChunk, func(p *runtimeprotocol.UploadAttachmentChunkParams) requestOrderKey {
		return requestOrderKey{conversationID: p.ConversationID, uploadID: p.UploadID}
	}),
	"conversation/steerInput":             newConversationMethodHandler(handleConversationSteerInput, func(p *runtimeprotocol.SteerInputParams) defs.ConversationID { return p.ConversationID }),
	"conversation/interruptTurnWithInput": newConversationMethodHandler(handleConversationInterruptTurnWithInput, func(p *runtimeprotocol.InterruptTurnWithInputParams) defs.ConversationID { return p.ConversationID }),
	"conversation/withdrawInput":          newConversationMethodHandler(handleConversationWithdrawInput, func(p *runtimeprotocol.WithdrawInputParams) defs.ConversationID { return p.ConversationID }),
	"conversation/appendContextItems":     newConversationMethodHandler(handleConversationAppendContextItems, func(p *runtimeprotocol.AppendContextItemsParams) defs.ConversationID { return p.ConversationID }),
	"conversation/interruptTurn":          newConversationMethodHandler(handleConversationInterruptTurn, func(p *runtimeprotocol.ConversationParams) defs.ConversationID { return p.ConversationID }),
	"conversation/compact":                newConversationMethodHandler(handleConversationCompact, func(p *runtimeprotocol.ConversationParams) defs.ConversationID { return p.ConversationID }),
	"session/get":                         newMethodHandler(handleSessionGet),
	"session/list":                        newMethodHandler(handleSessionList),
	"session/turns/list":                  newDeferredMethodHandler(handleSessionTurnsList),
	"session/turns/get":                   newDeferredMethodHandler(handleSessionTurnsGet),
	"session/items/list":                  newDeferredMethodHandler(handleSessionItemsList),
	"session/history":                     newDeferredMethodHandler(handleSessionHistory),
	"session/contextUsage":                newMethodHandler(handleSessionContextUsage),
	"session/details":                     newDeferredMethodHandler(handleSessionDetails),
	"session/setAgent":                    newConversationMethodHandler(handleSessionSetAgent, func(p *runtimeprotocol.SetSessionAgentParams) defs.ConversationID { return p.ConversationID }),
	"session/setModel":                    newConversationMethodHandler(handleSessionSetModel, func(p *runtimeprotocol.SetSessionModelParams) defs.ConversationID { return p.ConversationID }),
	"model/list":                          newMethodHandler(handleModelList),
	"agent/list":                          newMethodHandler(handleAgentList),
	"agent/get":                           newMethodHandler(handleAgentGet),
	"agent/set":                           newMethodHandlerWithResult[runtimeprotocol.SetAgentParams, *runtime.SetDefinitionsResult](handleAgentSet),
	"agent/delete":                        newMethodHandlerWithResult[runtimeprotocol.AgentNameParams, *runtime.SetDefinitionsResult](handleAgentDelete),
	"executor/list":                       newMethodHandler(handleExecutorList),
	"executor/subscribe":                  newMethodHandler(handleExecutorSubscribe),
	"executor/unsubscribe":                newMethodHandler(handleExecutorUnsubscribe),
	"executor/resolveDirectory":           newDeferredMethodHandler(handleExecutorResolveDirectory),
	"file/list":                           newDeferredMethodHandler(handleListFiles),
	"file/read": newOrderedMethodHandler(handleReadFile, func(p *runtime.ReadFileParams) requestOrderKey {
		return getFileRequestOrderKey(p.Location)
	}),
	"file/write": newOrderedMethodHandler(handleWriteFile, func(p *runtime.WriteFileParams) requestOrderKey {
		return getFileRequestOrderKey(p.Location)
	}),
	"git/status":                       newDeferredMethodHandler(handleGetGitStatus),
	"executor/listDirectories":         newDeferredMethodHandler(handleExecutorListDirectories),
	"executor/config/list":             newMethodHandler(handleExecutorConfigList),
	"executor/getConnectCommands":      newMethodHandler(handleExecutorGetConnectCommands),
	"executor/set":                     newMethodHandlerWithResult[runtimeprotocol.SetExecutorParams, *runtime.SetDefinitionsResult](handleExecutorSet),
	"executor/setLocalDesktop":         newMethodHandlerWithResult[runtimeprotocol.SetLocalDesktopParams, *runtime.SetDefinitionsResult](handleExecutorSetLocalDesktop),
	"executor/delete":                  newMethodHandlerWithResult[runtimeprotocol.DeleteExecutorParams, *runtime.SetDefinitionsResult](handleExecutorDelete),
	"executor/test":                    newDeferredMethodHandler(handleExecutorTest),
	"executor/sshConfigHosts":          newMethodHandler(handleExecutorSSHConfigHosts),
	"provider/list":                    newMethodHandler(handleProviderList),
	"provider/set":                     newMethodHandlerWithResult[runtimeprotocol.SetProviderParams, *runtime.SetDefinitionsResult](handleProviderSet),
	"provider/delete":                  newMethodHandlerWithResult[runtimeprotocol.ProviderIDParams, *runtime.SetDefinitionsResult](handleProviderDelete),
	"provider/fetchModels":             newMethodHandler(handleProviderFetchModels),
	"config/setDefaultModel":           newMethodHandlerWithResult[runtimeprotocol.SetDefaultModelParams, *runtime.SetDefinitionsResult](handleConfigSetDefaultModel),
	"config/getWorld":                  newMethodHandler(handleGetWorld),
	"config/setWorld":                  newMethodHandler(handleSetWorld),
	"config/reload":                    newMethodHandlerWithResult[runtimeprotocol.EmptyParams, *runtime.SetDefinitionsResult](handleConfigReload),
	"catalog/providers/list":           newMethodHandler(handleCatalogProvidersList),
	"catalog/agents/list":              newMethodHandler(handleAgentPresetsList),
	"catalog/models/list":              newMethodHandler(handleCatalogModelsList),
	"skill/list":                       newDeferredMethodHandler(handleSkillList),
	"skill/get":                        newDeferredMethodHandler(handleSkillGet),
	"skill/setDisabled":                newMethodHandlerWithResult[runtimeprotocol.SetSkillDisabledParams, *runtime.SetDefinitionsResult](handleSkillSetDisabled),
	"hook/list":                        newMethodHandler(handleHookList),
	"mcpServer/list":                   newMethodHandler(handleMCPServerList),
	"conversation/setClientExecutor":   newConversationMethodHandler(handleConversationSetClientExecutor, func(p *runtimeprotocol.SetClientExecutorParams) defs.ConversationID { return p.ConversationID }),
	"conversation/subscribe":           newMethodHandler(handleConversationSubscribe),
	"conversation/unsubscribe":         newMethodHandler(handleConversationUnsubscribe),
	"conversation/running/subscribe":   newMethodHandler(handleRunningConversationsSubscribe),
	"conversation/running/unsubscribe": newMethodHandler(handleRunningConversationsUnsubscribe),
	"session/subscribe":                newMethodHandlerWithResult[runtimeprotocol.SessionParams, *runtimeprotocol.SubscribeSessionResult](handleSessionSubscribe),
	"session/unsubscribe":              newMethodHandler(handleSessionUnsubscribe),
	"browser/list":                     newDeferredMethodHandler(handleBrowserList),
	"browser/attach":                   newMethodHandlerWithResult[runtime.AttachBrowserParams, *runtimeprotocol.BrowserAttachResult](handleBrowserAttach),
	"browser/control":                  newDeferredMethodHandler(handleBrowserControl),
	"browser/pick":                     newMethodHandlerWithResult[runtimeprotocol.BrowserPickParams, *runtime.BrowserElementInfo](handleBrowserPick),
	"browser/detach":                   newMethodHandler(handleBrowserDetach),
	"desktop/attach":                   newMethodHandler(handleDesktopAttach),
	"desktop/join":                     newMethodHandler(handleDesktopJoin),
	"desktop/detach":                   newMethodHandler(handleDesktopDetach),
	"terminal/open":                    newMethodHandlerWithResult[runtimeprotocol.TerminalOpenParams, *runtimeprotocol.TerminalOpenResult](handleTerminalOpen),
	"terminal/attach":                  newMethodHandler(handleTerminalAttach),
	"terminal/input": newOrderedMethodHandler(handleTerminalInput, func(p *runtimeprotocol.TerminalInputParams) requestOrderKey {
		return requestOrderKey{terminalID: p.TerminalID}
	}),
	"terminal/close": newOrderedMethodHandler(handleTerminalClose, func(p *runtimeprotocol.TerminalParams) requestOrderKey {
		return requestOrderKey{terminalID: p.TerminalID}
	}),
	"terminal/capture": newMethodHandler(handleTerminalCapture),
	"terminal/reset": newOrderedMethodHandler(handleTerminalReset, func(p *runtimeprotocol.TerminalParams) requestOrderKey {
		return requestOrderKey{terminalID: p.TerminalID}
	}),
	"terminal/subscribe":   newMethodHandler(handleTerminalsSubscribe),
	"terminal/unsubscribe": newMethodHandler(handleTerminalsUnsubscribe),
}

// handleInitialize 检查协议版本并返回服务端身份。
func handleInitialize(_ context.Context, connection *serverConnection, params *runtimeprotocol.InitializeParams) (*runtimeprotocol.InitializeResult, error) {
	// 1. 检查协议版本，不匹配时返回无效请求。
	if params.ProtocolVersion != runtimeprotocol.ProtocolVersion {
		return nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidRequest, "unsupported protocol version")
	}
	// 2. 返回服务名、协议版本和 ServerID。
	return &runtimeprotocol.InitializeResult{
		ServerInfo:      runtimeprotocol.ServerInfo{Name: connection.server.remoteTarget.Name},
		ProtocolVersion: runtimeprotocol.ProtocolVersion,
		ServerID:        connection.serverID,
	}, nil
}

// handleConversationCreate 按请求创建并启动对话。
func handleConversationCreate(ctx context.Context, connection *serverConnection, params *runtimeprotocol.CreateConversationParams) (*runtimeprotocol.ConversationResult, error) {
	// 1. 提交 Agent、模型、Executor 设置和环境；设置无效时返回 -32602；WithoutExecutors 的对话不装配 Executor 和 Skill。
	record, err := connection.runtime.CreateConversation(ctx, &runtime.CreateConversationRequest{
		ConversationID:   params.ConversationID,
		AgentName:        params.AgentName,
		InitialOptions:   params.InitialOptions,
		Model:            params.Model,
		ExecutorSettings: params.ExecutorSettings,
		Environment:      params.Environment,
		Ephemeral:        params.Ephemeral,
		WithoutExecutors: params.WithoutExecutors,
	})
	if err != nil {
		return nil, err
	}
	// 2. 返回已启动的新对话记录。
	return &runtimeprotocol.ConversationResult{Conversation: record}, nil
}

// handleConversationOpen 打开已有对话并返回最新记录。
func handleConversationOpen(ctx context.Context, connection *serverConnection, params *runtimeprotocol.OpenConversationParams) (*runtimeprotocol.ConversationResult, error) {
	// 1. 交给 Runtime 打开对话；已运行时直接取记录，否则按存储设置和请求环境装配，已删除的 Executor 只记 Warn。
	record, err := connection.runtime.OpenConversation(ctx, &runtime.OpenConversationRequest{
		ConversationID: params.ConversationID,
		Environment:    params.Environment,
	})
	if err != nil {
		return nil, err
	}
	// 2. 返回本次打开或原已运行对话的最新记录。
	return &runtimeprotocol.ConversationResult{Conversation: record}, nil
}

// handleConversationRead 读取对话记录。
func handleConversationRead(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ConversationParams) (*runtimeprotocol.ConversationResult, error) {
	// 1. 按对话 ID 读取记录，对话没打开也能读。
	record, err := connection.runtime.GetConversation(ctx, &runtime.GetConversationRequest{ConversationID: params.ConversationID})
	if err != nil {
		return nil, err
	}
	// 2. 返回读取到的对话记录。
	return &runtimeprotocol.ConversationResult{Conversation: record}, nil
}

// handleConversationList 分页列出指定归档状态的对话。
func handleConversationList(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ListConversationsParams) (*runtimeprotocol.ListConversationsResult, error) {
	// 1. 补齐并校验排序。
	order, err := getRecordOrder(params.Order)
	if err != nil {
		return nil, err
	}
	switch params.Source {
	case "", "local", "world", "all":
	default:
		return nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidParams, "invalid source filter")
	}
	// 2. 按请求筛选和游标读取一页记录，不要求对话已打开；未指定条数时使用默认值。
	page, err := connection.runtime.ListConversations(ctx, &dao.ListConversationsRequest{
		Directories: params.Directories,
		Project:     (*defs.WorkLocation)(params.Project),
		Source:      params.Source,
		SearchTerm:  params.SearchTerm,
		Order:       order,
		Cursor:      params.Cursor,
		Limit:       getPageLimit(params.Limit),
		Archived:    params.Archived,
	})
	if err != nil {
		return nil, err
	}
	// 3. 返回列表和下一页游标，空列表编码为空数组。
	return &runtimeprotocol.ListConversationsResult{
		Conversations: getNonNilSlice(page.Items),
		NextCursor:    page.Next,
	}, nil
}

// handleProjectList 返回全部项目和筛选后的活跃时间。
func handleProjectList(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ListProjectsParams) (*runtimeprotocol.ListProjectsResult, error) {
	// 1. 校验来源，查询项目。
	switch params.Source {
	case "", "local", "world", "all":
	default:
		return nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidParams, "invalid source filter")
	}
	projects, err := connection.runtime.ListProjects(ctx, params.Source)
	if err != nil {
		return nil, err
	}
	// 2. 转换为协议结果，空列表仍编码为空数组。
	result := &runtimeprotocol.ListProjectsResult{Projects: make([]runtimeprotocol.Project, len(projects))}
	for i, project := range projects {
		result.Projects[i] = runtimeprotocol.Project(project)
	}
	return result, nil
}

// handleProjectCreate 返回指定工作位置已有或新建的项目。
func handleProjectCreate(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ProjectParams) (*runtimeprotocol.Project, error) {
	// 1. 交给 Runtime 解析工作位置并创建项目。
	project, err := connection.runtime.CreateProject(ctx, defs.WorkLocation(*params))
	if err != nil {
		return nil, err
	}
	// 2. 返回项目记录。
	result := runtimeprotocol.Project(project)
	return &result, nil
}

// handleProjectSetName 修改项目名称。
func handleProjectSetName(ctx context.Context, connection *serverConnection, params *runtimeprotocol.SetProjectNameParams) (*runtimeprotocol.EmptyResult, error) {
	// 1. 将空名字映射为无效参数；其他错误按原样返回。
	err := connection.runtime.SetProjectName(ctx, defs.WorkLocation(params.ProjectParams), params.Name)
	if errors.Is(err, dao.ErrProjectNameRequired) {
		return nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidParams, err.Error())
	}
	if err != nil {
		return nil, err
	}
	return &runtimeprotocol.EmptyResult{}, nil
}

// handleProjectDelete 删除没有对话的项目。
func handleProjectDelete(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ProjectParams) (*runtimeprotocol.EmptyResult, error) {
	// 1. 请求删除空项目，失败时返回原因。
	if err := connection.runtime.DeleteProject(ctx, defs.WorkLocation(*params)); err != nil {
		return nil, err
	}
	return &runtimeprotocol.EmptyResult{}, nil
}

// handleConversationSetTitle 保存对话标题。
func handleConversationSetTitle(ctx context.Context, connection *serverConnection, params *runtimeprotocol.SetConversationTitleParams) (*runtimeprotocol.EmptyResult, error) {
	// 1. 提交对话 ID 和新标题，保存失败时返回错误。
	err := connection.runtime.SetConversationTitle(ctx, &runtime.SetConversationTitleRequest{
		ConversationID: params.ConversationID,
		Title:          params.Title,
	})
	if err != nil {
		return nil, err
	}
	// 2. 标题保存成功后返回空对象。
	return &runtimeprotocol.EmptyResult{}, nil
}

// handleConversationFork 复制对话到指定轮次，打开并返回分叉记录。
func handleConversationFork(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ForkConversationParams) (*runtimeprotocol.ConversationResult, error) {
	// 1. 提交截取点、目标 Agent、模型、初始选项和对话设置。
	record, err := connection.runtime.ForkConversation(ctx, &runtime.ForkConversationRequest{
		SourceSessionID:  params.SourceSessionID,
		ConversationID:   params.ConversationID,
		BeforeTurnID:     params.BeforeTurnID,
		LastTurnID:       params.LastTurnID,
		AgentName:        params.AgentName,
		InitialOptions:   params.InitialOptions,
		Model:            params.Model,
		ExecutorSettings: params.ExecutorSettings,
		Environment:      params.Environment,
		Ephemeral:        params.Ephemeral,
	})
	if err != nil {
		return nil, err
	}
	// 2. 返回已打开的分叉对话记录。
	return &runtimeprotocol.ConversationResult{Conversation: record}, nil
}

// handleConversationSetArchived 更新对话归档状态。
func handleConversationSetArchived(ctx context.Context, connection *serverConnection, params *runtimeprotocol.SetConversationArchivedParams) (*runtimeprotocol.ConversationResult, error) {
	// 1. 提交归档状态，不打开或停止对话。
	record, err := connection.runtime.SetConversationArchived(ctx, &runtime.SetConversationArchivedRequest{
		ConversationID: params.ConversationID,
		Archived:       params.Archived,
	})
	if err != nil {
		return nil, err
	}
	// 2. 返回归档时间更新后的对话记录。
	return &runtimeprotocol.ConversationResult{Conversation: record}, nil
}

// handleConversationDelete 删除对话和全部 Session 历史。
func handleConversationDelete(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ConversationParams) (*runtimeprotocol.EmptyResult, error) {
	// 1. 提交删除请求，Turn 正在执行时返回 -32001 且不删除；运行对话的订阅随实例关闭。
	if err := connection.runtime.DeleteConversation(ctx, &runtime.DeleteConversationRequest{ConversationID: params.ConversationID}); err != nil {
		return nil, err
	}
	// 2. 删除成功后返回空对象。
	return &runtimeprotocol.EmptyResult{}, nil
}

// handleConversationSetExecutorSettings 更新对话的完整 Executor 设置并返回记录。
func handleConversationSetExecutorSettings(ctx context.Context, connection *serverConnection, params *runtimeprotocol.SetExecutorSettingsParams) (*runtimeprotocol.ConversationResult, error) {
	// 1. 提交完整设置；运行对话重新装配并关闭订阅，未打开则按新设置打开，新增未知 ID 返回 -32602，正在执行 Turn 返回 -32001。
	record, err := connection.runtime.SetConversationExecutorSettings(ctx, &runtime.SetConversationExecutorSettingsRequest{
		ConversationID:   params.ConversationID,
		ExecutorSettings: params.ExecutorSettings,
	})
	if err != nil {
		return nil, err
	}
	// 2. 返回使用新 Executor 设置的对话记录。
	return &runtimeprotocol.ConversationResult{Conversation: record}, nil
}

// handleConversationSubmitInput 以用户身份向对话提交输入。
func handleConversationSubmitInput(ctx context.Context, connection *serverConnection, params *runtimeprotocol.SubmitInputParams) (*runtimeprotocol.SubmitInputResult, error) {
	// 1. 未指定输入模式时使用普通模式。
	mode := params.Mode
	if mode == "" {
		mode = session.SessionInputModeNormal
	}
	// 2. 发送方固定为用户，正文原样交给 Runtime，返回接收后的 ItemID。
	itemID, err := connection.runtime.SubmitInput(ctx, &runtime.SubmitInputRequest{
		ConversationID: params.ConversationID,
		InputID:        params.InputID,
		Mode:           mode,
		From:           &defs.Address{Kind: defs.IdentityUser},
		Content:        params.Content,
	})
	if err != nil {
		return nil, err
	}
	// 3. 封装输入 ItemID。
	return &runtimeprotocol.SubmitInputResult{ItemID: itemID}, nil
}

// handleAttachmentUploadChunk 写入一片附件并返回可续传的位置。
func handleAttachmentUploadChunk(ctx context.Context, connection *serverConnection, params *runtimeprotocol.UploadAttachmentChunkParams) (*runtimeprotocol.UploadAttachmentChunkResult, error) {
	// 1. 由 Runtime 在目标 Executor 校验偏移、写入或提交附件。
	result, err := connection.runtime.UploadAttachmentChunk(ctx, &runtime.UploadAttachmentChunkRequest{
		ConversationID: params.ConversationID,
		ExecutorID:     params.ExecutorID,
		UploadID:       params.UploadID,
		FileName:       params.FileName,
		MimeType:       params.MimeType,
		Offset:         params.Offset,
		Data:           params.Data,
		Final:          params.Final,
	})
	if err != nil {
		return nil, err
	}
	return &runtimeprotocol.UploadAttachmentChunkResult{ReceivedSize: result.ReceivedSize, Attachment: result.Attachment}, nil
}

// handleConversationInterruptTurn 请求中断根 Session 的活动 Turn。
func handleConversationInterruptTurn(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ConversationParams) (*runtimeprotocol.InterruptTurnResult, error) {
	// 1. 请求中断并取回 TurnID，不等待 Turn 结束。
	turnID, err := connection.runtime.InterruptTurn(ctx, &runtime.InterruptTurnRequest{ConversationID: params.ConversationID})
	if err != nil {
		return nil, err
	}
	// 2. 返回被中断的 TurnID，没有活动 Turn 时为空。
	return &runtimeprotocol.InterruptTurnResult{TurnID: turnID}, nil
}

// handleConversationCompact 请求根 Session 启动上下文压缩 Turn。
func handleConversationCompact(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ConversationParams) (*runtimeprotocol.CompactContextResult, error) {
	// 1. 请求启动压缩；有活动 Turn 或排队输入时返回 -32001，进展经 Session 订阅推送。
	turnID, err := connection.runtime.CompactContext(ctx, &runtime.CompactContextRequest{ConversationID: params.ConversationID})
	if err != nil {
		return nil, err
	}
	// 2. 返回压缩 TurnID，不等待摘要生成。
	return &runtimeprotocol.CompactContextResult{TurnID: turnID}, nil
}

// handleSessionGet 按 SessionID 查询 Session 记录。
func handleSessionGet(ctx context.Context, connection *serverConnection, params *runtimeprotocol.GetSessionParams) (*runtimeprotocol.SessionResult, error) {
	// 1. 读取 Session 及所属对话，不加载对话；不存在时返回 -32003。
	record, err := connection.runtime.GetSessionByID(ctx, &runtime.GetSessionByIDRequest{SessionID: params.SessionID})
	if err != nil {
		return nil, err
	}
	// 2. 返回按 SessionID 找到的 Session 记录及其所属对话 ID。
	return &runtimeprotocol.SessionResult{Session: record}, nil
}

// handleSessionList 分页读取对话内的 Session。
func handleSessionList(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ListSessionsParams) (*runtimeprotocol.ListSessionsResult, error) {
	if params.Filter != nil {
		instance, source, err := connection.getCollaborationSource(ctx, runtimeprotocol.CollaborationSource{
			ConversationID: params.ConversationID, SourceSessionID: params.SourceSessionID,
		})
		if err != nil {
			return nil, err
		}
		filtered, err := instance.ListAgents(ctx, source, params.Filter)
		if err != nil {
			return nil, err
		}
		result := &runtimeprotocol.ListSessionsResult{Sessions: make([]defs.Session, 0, len(filtered.Agents)), AppliedFilter: &filtered.AppliedFilter, TotalMatched: &filtered.TotalMatched, Truncated: filtered.Truncated, Hint: filtered.Hint}
		for _, info := range filtered.Agents {
			result.Sessions = append(result.Sessions, info.Session)
		}
		return result, nil
	}
	// 1. 补齐并校验排序。
	order, err := getRecordOrder(params.Order)
	if err != nil {
		return nil, err
	}
	// 2. 按请求筛选和游标读取一页记录，未指定条数时使用默认值。
	request := dao.ListSessionsRequest{
		ConversationID: params.ConversationID,
		Order:          order,
		Cursor:         params.Cursor,
		Limit:          getPageLimit(params.Limit),
	}
	var page storage.Page[defs.Session, dao.RecordCursor[defs.SessionID]]
	if connection.sessionCaller != nil {
		page, err = connection.listSessionDescendants(ctx, request)
	} else {
		page, err = connection.runtime.ListSessions(ctx, &request)
	}
	if err != nil {
		return nil, err
	}
	// 3. 返回列表和下一页游标，空列表编码为空数组。
	return &runtimeprotocol.ListSessionsResult{
		Sessions:   getNonNilSlice(page.Items),
		NextCursor: page.Next,
	}, nil
}

// listSessionDescendants 分页读取调用会话的后代，游标只返回可见的 Session。
func (c *serverConnection) listSessionDescendants(ctx context.Context, request dao.ListSessionsRequest) (storage.Page[defs.Session, dao.RecordCursor[defs.SessionID]], error) {
	var result storage.Page[defs.Session, dao.RecordCursor[defs.SessionID]]
	// 1. 扫描原排序的记录，直到读到下一页的首个可见 Session 或末尾。
	scan := request
	for {
		page, err := c.runtime.ListSessions(ctx, &scan)
		if err != nil {
			return result, err
		}
		for _, record := range page.Items {
			allowed, err := c.runtime.IsSessionRecordDescendant(ctx, c.sessionCaller.sessionID, record)
			if err != nil {
				return result, err
			}
			if !allowed {
				continue
			}
			if len(result.Items) == request.Limit {
				last := result.Items[len(result.Items)-1]
				result.Next = dao.RecordCursor[defs.SessionID]{ID: last.ID, UpdatedAt: last.UpdatedAt}
				return result, nil
			}
			result.Items = append(result.Items, record)
		}
		if page.Next == (dao.RecordCursor[defs.SessionID]{}) {
			return result, nil
		}
		scan.Cursor = page.Next
	}
}

// handleSessionTurnsList 分页读取 Session 的 Turn。
func handleSessionTurnsList(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ListTurnsParams) (*runtimeprotocol.ListTurnsResult, error) {
	// 1. 补齐并校验排序。
	order, err := getRecordOrder(params.Order)
	if err != nil {
		return nil, err
	}
	// 2. 按请求筛选和游标读取一页记录，未指定条数时使用默认值。
	page, err := connection.runtime.ListTurns(ctx, &runtime.ListTurnsRequest{
		ConversationID: params.ConversationID,
		SessionID:      params.SessionID,
		Order:          order,
		Cursor:         params.Cursor,
		Limit:          getPageLimit(params.Limit),
	})
	if err != nil {
		return nil, err
	}
	// 3. 返回列表和下一页游标，空列表编码为空数组。
	return &runtimeprotocol.ListTurnsResult{
		Turns:      getNonNilSlice(page.Items),
		NextCursor: page.Next,
	}, nil
}

// handleSessionTurnsGet 按请求顺序返回存在的 Turn 记录。
func handleSessionTurnsGet(ctx context.Context, connection *serverConnection, params *runtimeprotocol.GetTurnsParams) (*runtimeprotocol.GetTurnsResult, error) {
	// 1. 批量读取指定 Session 的 Turn，跳过不存在的 ID，不要求对话已打开。
	turns, err := connection.runtime.GetTurns(ctx, &runtime.GetTurnsRequest{
		ConversationID: params.ConversationID,
		SessionID:      params.SessionID,
		TurnIDs:        params.TurnIDs,
	})
	if err != nil {
		return nil, err
	}
	// 2. 按请求 ID 顺序返回已找到的 Turn，空结果编码为数组。
	return &runtimeprotocol.GetTurnsResult{Turns: getNonNilSlice(turns)}, nil
}

// handleSessionItemsList 分页读取 Session 日志并按编码字节数截取。
func handleSessionItemsList(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ListItemsParams) (*runtimeprotocol.ListItemsResult, error) {
	// 1. 补齐并校验日志方向。
	order, err := getLogOrder(params.Order)
	if err != nil {
		return nil, err
	}
	// 2. 按游标和条数读取日志。
	page, err := connection.runtime.ListItems(ctx, &runtime.ListItemsRequest{
		ConversationID: params.ConversationID,
		SessionID:      params.SessionID,
		Order:          order,
		Cursor:         params.Cursor,
		Limit:          getPageLimit(params.Limit),
	})
	if err != nil {
		return nil, err
	}
	// 3. 累计各 Item 的 JSON 字节数，超过上限且后面还有 Item 时在当前 Item 之后截断，游标指向它；单条再大也至少返回 1 条，空日志返回空数组。
	items, next := toLoggedItems(page.Items), page.Next
	pageBytes := 0
	for index, item := range items {
		encoded, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		pageBytes += len(encoded)
		if pageBytes > maxItemsPageBytes && index < len(items)-1 {
			items, next = items[:index+1], item.Ordinal
			break
		}
	}
	// 4. 返回本页日志和下一页游标。
	return &runtimeprotocol.ListItemsResult{
		Items:      items,
		NextCursor: next,
	}, nil
}

// handleSessionHistory 分页读取协作后代在 fork 之后的本地记录。
func handleSessionHistory(ctx context.Context, c *serverConnection, p *runtimeprotocol.ReadSessionHistoryParams) (*runtimeprotocol.ListItemsResult, error) {
	instance, source, err := c.getCollaborationSource(ctx, p.CollaborationSource)
	if err != nil {
		return nil, err
	}
	page, err := instance.ReadSessionHistory(ctx, cmp.Or(source, instance.GetRootSessionID()), &p.SessionHistoryParam)
	if err != nil {
		return nil, err
	}
	return &runtimeprotocol.ListItemsResult{Items: toLoggedItems(page.Items), NextCursor: page.Next}, nil
}

// handleMCPServerList 返回对话中各 Executor 的 MCP 连接情况。
func handleMCPServerList(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ConversationParams) (*runtimeprotocol.ListMCPServersResult, error) {
	// 1. 查询当前连接，不等待连接完成，未打开对话时返回错误。
	servers, err := connection.runtime.GetMCPServers(ctx, &runtime.GetConversationRequest{ConversationID: params.ConversationID})
	if err != nil {
		return nil, err
	}
	// 2. 将空工具列表和空 server 列表编码为空数组。
	for index := range servers {
		servers[index].Tools = getNonNilSlice(servers[index].Tools)
	}
	return &runtimeprotocol.ListMCPServersResult{Servers: getNonNilSlice(servers)}, nil
}

// handleConversationSetClientExecutor 登记或注销本连接为对话提供的执行环境。
func handleConversationSetClientExecutor(ctx context.Context, connection *serverConnection, params *runtimeprotocol.SetClientExecutorParams) (*runtimeprotocol.EmptyResult, error) {
	if params.ConversationID == "" {
		return nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidParams, "conversation_id is required")
	}
	registeredID, hasRegistered := connection.clientExecutors.Load(params.ConversationID)
	executorID := params.ExecutorID
	isRemoval := len(params.MCPServerIDs) == 0
	if isRemoval {
		if executorID == "" {
			if !hasRegistered {
				return &runtimeprotocol.EmptyResult{}, nil
			}
			executorID = registeredID
		}
		if hasRegistered && executorID != registeredID {
			return nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidParams,
				fmt.Sprintf("cannot unregister executor %q: registered executor is %q", executorID, registeredID))
		}
	} else {
		if executorID == "" {
			executorID = connection.connectionID
		}
		if hasRegistered && registeredID != executorID {
			return nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidParams,
				fmt.Sprintf("unregister executor %q before registering %q", registeredID, executorID))
		}
	}

	servers := make([]conversation.ClientMCPServer, len(params.MCPServerIDs))
	for index, serverID := range params.MCPServerIDs {
		servers[index] = conversation.ClientMCPServer{
			ID:        serverID,
			Transport: connection.newClientMCPTransport(serverID),
		}
	}
	err := connection.runtime.SetClientExecutor(ctx, &runtime.SetClientExecutorRequest{
		ConversationID: params.ConversationID,
		ConnectionID:   connection.connectionID,
		ExecutorID:     executorID,
		Description:    params.Description,
		Servers:        servers,
	})
	if err != nil {
		return nil, err
	}
	if isRemoval {
		connection.clientExecutors.Delete(params.ConversationID)
	} else {
		connection.clientExecutors.Store(params.ConversationID, executorID)
	}
	return &runtimeprotocol.EmptyResult{}, nil
}

// handleSessionContextUsage 返回 Session 上下文占用详情。
func handleSessionContextUsage(ctx context.Context, connection *serverConnection, params *runtimeprotocol.SessionParams) (*runtime.SessionContextUsage, error) {
	// 1. 按对话和 Session 查询上下文占用。
	usage, err := connection.runtime.GetSessionContextUsage(ctx, &runtime.GetSessionContextUsageRequest{
		ConversationID: params.ConversationID,
		SessionID:      params.SessionID,
	})
	if err != nil {
		return nil, err
	}
	// 2. 将空 Item 列表编码为空数组并返回。
	usage.Items = getNonNilSlice(usage.Items)
	return &usage, nil
}

// handleSessionDetails 返回 Session 已加载的配置。
func handleSessionDetails(ctx context.Context, connection *serverConnection, params *runtimeprotocol.SessionParams) (*conversation.SessionDetails, error) {
	// 1. 按对话和 Session 查询详情。
	details, err := connection.runtime.GetSessionDetails(ctx, &runtime.GetSessionDetailsRequest{
		ConversationID: params.ConversationID,
		SessionID:      params.SessionID,
	})
	if err != nil {
		return nil, err
	}
	// 2. 将 Executor、Skill、工具和模型推理强度中的空列表编码为空数组；模型已不在目录时保留空模型。
	details.Executors = getNonNilSlice(details.Executors)
	details.Skills = getNonNilSlice(details.Skills)
	details.Tools = getNonNilSlice(details.Tools)
	// 所选模型不在目录里时 Model 和 CompactModel 都为 nil。
	if details.Model != nil {
		details.Model.ReasoningEfforts = getNonNilSlice(details.Model.ReasoningEfforts)
		details.CompactModel.ReasoningEfforts = getNonNilSlice(details.CompactModel.ReasoningEfforts)
	}
	return &details, nil
}

// handleSessionSetModel 保存 Session 所选模型并返回记录。
func handleSessionSetModel(ctx context.Context, connection *serverConnection, params *runtimeprotocol.SetSessionModelParams) (*runtimeprotocol.SessionResult, error) {
	// 1. 提交 Session 模型选择，运行信息经对话订阅另行推送。
	record, err := connection.runtime.SetSessionModel(ctx, &runtime.SetSessionModelRequest{
		ConversationID: params.ConversationID,
		SessionID:      params.SessionID,
		Model:          params.Model,
	})
	if err != nil {
		return nil, err
	}
	// 2. 返回模型选择保存后的 Session 记录。
	return &runtimeprotocol.SessionResult{Session: record}, nil
}

// handleModelList 返回公开模型目录和 Agent 默认模型。
func handleModelList(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ListModelsParams) (*runtime.ModelList, error) {
	// 1. 查询指定 Agent 对应的模型目录。
	list, err := connection.runtime.ListModels(ctx, (*runtime.ListModelsRequest)(params))
	if err != nil {
		return nil, err
	}
	// 2. 将空推理强度列表编码为空数组后返回。
	for _, model := range list.Models {
		model.ReasoningEfforts = getNonNilSlice(model.ReasoningEfforts)
	}
	return &list, nil
}

// handleAgentList 返回全部 Agent 的名称、说明和默认模型。
func handleAgentList(ctx context.Context, connection *serverConnection, _ *runtimeprotocol.EmptyParams) (*runtimeprotocol.ListAgentsResult, error) {
	// 1. 读取当前定义中的 Agent，不含系统指令。
	agents, err := connection.runtime.ListAgents(ctx)
	if err != nil {
		return nil, err
	}
	// 2. 返回 Agent 列表，未配置时编码为空数组。
	return &runtimeprotocol.ListAgentsResult{Agents: getNonNilSlice(agents)}, nil
}

// handleExecutorList 返回对话已装配的环境，未指定对话时列出全局 Executor。
func handleExecutorList(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ListExecutorsParams) (*runtimeprotocol.ListExecutorsResult, error) {
	if params.ConversationID != "" {
		instance, err := connection.runtime.GetCollaborationConversation(ctx, params.ConversationID)
		if err != nil {
			return nil, err
		}
		executors, defaultID := instance.GetExecutorDetails()
		return &runtimeprotocol.ListExecutorsResult{Executors: getNonNilSlice(executors), DefaultExecutorID: defaultID}, nil
	}
	// 1. 读取当前定义中的 Executor，不访问 Executor。
	executors, err := connection.runtime.ListExecutors(ctx)
	if err != nil {
		return nil, err
	}
	// 2. 返回 Executor 列表，未配置时编码为空数组。
	return &runtimeprotocol.ListExecutorsResult{Executors: getNonNilSlice(executors)}, nil
}

// handleExecutorSubscribe 订阅一台机器的在线状态，返回订阅时的状态。
func handleExecutorSubscribe(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ExecutorStatusParams) (*runtimeprotocol.ExecutorStatusUpdatedParams, error) {
	// 1. 找到反向连接并登记订阅。
	machine, ok := connection.runtime.GetEnvdConnections().GetConnection(params.ExecutorID)
	if !ok {
		return nil, fmt.Errorf("envd executor %q is not configured", params.ExecutorID)
	}
	key := subscriptionKey{kind: subscriptionKindExecutor, executorID: params.ExecutorID}
	subscriptionCtx, registration, err := connection.registerSubscription(ctx, key)
	if err != nil {
		return nil, err
	}
	initial, initialChanged := machine.GetStatus()
	// 2. 响应入队后转发在线状态变化。
	connection.startAfterResponse(func() {
		defer close(registration.forwarderDone)
		defer connection.removeSubscription(key, registration)
		last, changed := initial, initialChanged
		for {
			select {
			case <-subscriptionCtx.Done():
				return
			case <-changed:
			}
			status, next := machine.GetStatus()
			changed = next
			if status != last {
				event := &runtimeprotocol.ExecutorStatusUpdatedParams{ExecutorID: params.ExecutorID, Status: status}
				if err := connection.sendNotification("executor/statusUpdated", event); err != nil {
					return
				}
				last = status
			}
		}
	})
	return &runtimeprotocol.ExecutorStatusUpdatedParams{ExecutorID: params.ExecutorID, Status: initial}, nil
}

// handleExecutorUnsubscribe 停止一台机器的在线状态订阅。
func handleExecutorUnsubscribe(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ExecutorStatusParams) (*runtimeprotocol.EmptyResult, error) {
	// 1. 取消订阅并等待转发停止。
	connection.cancelSubscription(ctx, subscriptionKey{kind: subscriptionKindExecutor, executorID: params.ExecutorID})
	return &runtimeprotocol.EmptyResult{}, nil
}

// handleExecutorResolveDirectory 解析 Executor 上的目录并检查它是目录。
func handleExecutorResolveDirectory(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ResolveDirectoryParams) (*runtimeprotocol.ResolveDirectoryResult, error) {
	// 1. 提交 Executor、用户输入目录和基准目录。
	directory, err := connection.runtime.ResolveWorkspaceDirectory(ctx, &runtime.ResolveWorkspaceDirectoryRequest{
		ExecutorID:    params.ExecutorID,
		Directory:     params.Directory,
		BaseDirectory: params.BaseDirectory,
	})
	if err != nil {
		return nil, err
	}
	// 2. 返回解析出的 Executor 工作目录。
	return &runtimeprotocol.ResolveDirectoryResult{WorkspaceDirectory: directory}, nil
}

// handleExecutorListDirectories 返回解析后的目录及其普通直接子目录。
func handleExecutorListDirectories(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ListDirectoriesParams) (*conversation.WorkspaceDirectories, error) {
	// 1. 提交所选 Executor、目录和相对路径基准，读取目录候选。
	return connection.runtime.GetWorkspaceDirectories(ctx, &runtime.GetWorkspaceDirectoriesRequest{
		ExecutorID:    params.ExecutorID,
		Directory:     params.Directory,
		BaseDirectory: params.BaseDirectory,
	})
}

const executorTestTimeout = 10 * time.Second

// handleExecutorConfigList 按 ID 顺序返回执行器配置，不发送机器令牌。
func handleExecutorConfigList(ctx context.Context, connection *serverConnection, _ *runtimeprotocol.EmptyParams) (*runtimeprotocol.ListExecutorConfigsResult, error) {
	executors, err := connection.configuration.ListExecutorConfigs(ctx)
	if err != nil {
		return nil, err
	}
	desktop, err := connection.configuration.GetLocalDesktop(ctx)
	if err != nil {
		return nil, err
	}
	return &runtimeprotocol.ListExecutorConfigsResult{Executors: getNonNilSlice(executors), LocalDesktop: desktop}, nil
}

// handleExecutorGetConnectCommands 按当前远程访问设置生成机器连接命令。
func handleExecutorGetConnectCommands(ctx context.Context, c *serverConnection, params *runtimeprotocol.GetExecutorConnectCommandsParams) (*runtimeprotocol.GetExecutorConnectCommandsResult, error) {
	// 1. 只允许操作员读取机器连接命令。
	if c.sessionCaller != nil {
		return nil, errSessionPermissionDenied
	}
	executors, err := c.configuration.ListExecutorConfigs(ctx)
	if err != nil {
		return nil, err
	}
	var token string
	for _, cfg := range executors {
		if cfg.ID == params.ExecutorID && cfg.Kind == defs.ExecutorKindEnvd && cfg.Envd != nil {
			token = cfg.Envd.Token
			break
		}
	}
	if token == "" {
		return nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidParams, "unknown envd executor")
	}
	if err := config.ValidateEnvdToken(c.server.opt.TokenSecret.GetToken(), token); err != nil {
		return nil, err
	}
	// 2. 优先使用当前远程访问入口；没有配置时用客户端连接地址。
	status, err := c.getWorldStatus(ctx, token)
	if err != nil {
		return nil, err
	}
	link, loopback := status.RemoteAccessURL, false
	if link == "" {
		link, loopback, err = getExecutorConnectLink(params.ServerURL, token)
		if err != nil {
			return nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidParams, err.Error())
		}
	}
	options := defs.GetEnvdConnectOptions(defs.GetBuildVersion(), link)
	return &runtimeprotocol.GetExecutorConnectCommandsResult{Link: link, IsLoopback: loopback, Options: options}, nil
}

// getExecutorConnectLink 换入机器令牌；World 地址沿用分享链接的写法。
func getExecutorConnectLink(raw, token string) (link string, loopback bool, err error) {
	// 1. 保留 World 分享链接里的公开节点和拨号入口。
	if page, _, ok := strings.Cut(raw, "#world="); ok {
		target, err := worldpeer.ParseRemoteAccessURL(raw)
		if err != nil {
			return "", false, err
		}
		target.Token = token
		origin, err := url.Parse(page)
		if err != nil {
			return "", false, errors.New("invalid server URL")
		}
		origin.Path, origin.RawPath, origin.RawQuery = "", "", ""
		link, err := worldpeer.FormatRemoteAccessURL(origin.String(), target)
		return link, false, err
	}
	// 2. 直连使用 RPC 路径和 fragment，不传播原来的登录令牌。
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil {
		return "", false, errors.New("invalid server URL")
	}
	switch u.Scheme {
	case "ws", "wss", "http", "https":
	default:
		return "", false, errors.New("invalid server URL")
	}
	if prefix, ok := strings.CutSuffix(strings.TrimSuffix(u.Path, "/"), "/web/v1"); ok {
		if escapedPrefix, ok := strings.CutSuffix(strings.TrimSuffix(u.EscapedPath(), "/"), "/web/v1"); ok && u.RawPath != "" {
			u.RawPath = escapedPrefix + "/api/v1/openvaala"
		} else {
			u.RawPath = ""
		}
		u.Path = prefix + "/api/v1/openvaala"
	} else if u.Path == "" || u.Path == "/" {
		u.Path, u.RawPath = "/api/v1/openvaala", ""
	}
	values := u.Query()
	values.Del("token")
	u.RawQuery, u.Fragment, u.RawFragment = values.Encode(), "", ""
	return u.String() + "#" + url.Values{"token": {token}}.Encode(), net.ParseIP(u.Hostname()).IsLoopback() || strings.EqualFold(u.Hostname(), "localhost"), nil
}

// handleExecutorSetLocalDesktop 保存内置 local 的桌面配置并应用新定义。
func handleExecutorSetLocalDesktop(ctx context.Context, connection *serverConnection, params *runtimeprotocol.SetLocalDesktopParams) (any, error) {
	// 1. 写配置并重载 Runtime 定义。
	connection.server.definitionsWriteMu.Lock()
	defer connection.server.definitionsWriteMu.Unlock()
	definitions, err := connection.configuration.SetLocalDesktop(ctx, params.Desktop)
	if err != nil {
		return nil, err
	}
	return connection.server.publishForDeferredApply(ctx, definitions)
}

// handleExecutorSet 原子写入 Executor 配置并替换 Runtime 定义。
func handleExecutorSet(ctx context.Context, connection *serverConnection, params *runtimeprotocol.SetExecutorParams) (any, error) {
	connection.server.definitionsWriteMu.Lock()
	defer connection.server.definitionsWriteMu.Unlock()
	definitions, err := connection.configuration.SetExecutor(ctx, params.Executor)
	if err != nil {
		return nil, err
	}
	return connection.server.publishForDeferredApply(ctx, definitions)
}

// handleExecutorDelete 删除 Executor 配置并替换 Runtime 定义。
func handleExecutorDelete(ctx context.Context, connection *serverConnection, params *runtimeprotocol.DeleteExecutorParams) (any, error) {
	connection.server.definitionsWriteMu.Lock()
	defer connection.server.definitionsWriteMu.Unlock()
	definitions, err := connection.configuration.DeleteExecutor(ctx, params.ExecutorID)
	if err != nil {
		return nil, err
	}
	return connection.server.publishForDeferredApply(ctx, definitions)
}

// handleExecutorTest 用带 10 秒超时的上下文测试 SSH 连接与远端工作目录，不写入任何文件。
func handleExecutorTest(ctx context.Context, connection *serverConnection, params *runtimeprotocol.TestSSHExecutorParams) (*runtimeprotocol.TestSSHExecutorResult, error) {
	testCtx, cancel := context.WithTimeout(ctx, executorTestTimeout)
	defer cancel()
	resolved, err := connection.configuration.TestSSHExecutor(testCtx, params.SSH, params.WorkspaceDirectory)
	if err != nil {
		return nil, err
	}
	return &runtimeprotocol.TestSSHExecutorResult{ResolvedDirectory: resolved}, nil
}

// handleExecutorSSHConfigHosts 读取 serve 本机 ~/.ssh/config 里的非通配符 Host 列表。
func handleExecutorSSHConfigHosts(ctx context.Context, connection *serverConnection, _ *runtimeprotocol.EmptyParams) (*runtimeprotocol.ListSSHConfigHostsResult, error) {
	hosts, err := connection.configuration.ListSSHConfigHosts(ctx)
	if err != nil {
		return nil, err
	}
	return &runtimeprotocol.ListSSHConfigHostsResult{Hosts: getNonNilSlice(hosts)}, nil
}

// handleAgentGet 读取指定 Agent 的完整配置。
func handleAgentGet(ctx context.Context, connection *serverConnection, params *runtimeprotocol.AgentNameParams) (*defs.AgentConfig, error) {
	return connection.configuration.GetAgent(ctx, params.Name)
}

// handleAgentSet 保存 Agent 并应用新配置。
func handleAgentSet(ctx context.Context, connection *serverConnection, params *runtimeprotocol.SetAgentParams) (any, error) {
	connection.server.definitionsWriteMu.Lock()
	defer connection.server.definitionsWriteMu.Unlock()
	definitions, err := connection.configuration.SetAgent(ctx, params.Definition)
	if err != nil {
		return nil, err
	}
	return connection.server.publishForDeferredApply(ctx, definitions)
}

// handleAgentDelete 删除 Agent 并应用新配置。
func handleAgentDelete(ctx context.Context, connection *serverConnection, params *runtimeprotocol.AgentNameParams) (any, error) {
	connection.server.definitionsWriteMu.Lock()
	defer connection.server.definitionsWriteMu.Unlock()
	definitions, err := connection.configuration.DeleteAgent(ctx, params.Name)
	if err != nil {
		return nil, err
	}
	return connection.server.publishForDeferredApply(ctx, definitions)
}

// handleProviderList 返回 Provider 配置、默认模型和模型默认配置。
func handleProviderList(ctx context.Context, connection *serverConnection, _ *runtimeprotocol.EmptyParams) (*runtimeprotocol.ListProvidersResult, error) {
	// 1. 读取完整 Provider 配置、默认模型和模型默认配置，配置包含 API key 原文。
	providers, defaultModel, defaults, err := connection.configuration.ListProviders(ctx)
	if err != nil {
		return nil, err
	}
	// 2. 将空 Provider 列表编码为空数组，非零默认模型转成 provider/model，未设置时保留空字符串。
	result := &runtimeprotocol.ListProvidersResult{
		Providers: getNonNilSlice(providers),
		Defaults:  defaults,
	}
	if defaultModel != (defs.ModelRef{}) {
		result.DefaultModel = defaultModel.String()
	}
	return result, nil
}

// handleProviderSet 写入 Provider 配置并替换 Runtime 定义。
func handleProviderSet(ctx context.Context, connection *serverConnection, params *runtimeprotocol.SetProviderParams) (any, error) {
	// 1. 解析可选默认模型，格式不是 provider/model 时返回无效参数且不写文件。
	var defaultModel defs.ModelRef
	if params.DefaultModel != "" {
		ref, err := defs.ParseModelRef(params.DefaultModel)
		if err != nil {
			return nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidParams, err.Error())
		}
		defaultModel = ref
	}
	// 2. 写入 Provider 和可选默认模型，再加载配置；加载失败时配置服务恢复文件，Runtime 不变。
	connection.server.definitionsWriteMu.Lock()
	defer connection.server.definitionsWriteMu.Unlock()
	definitions, err := connection.configuration.SetProvider(ctx, params.Provider, defaultModel)
	if err != nil {
		return nil, err
	}
	return connection.server.publishForDeferredApply(ctx, definitions)
}

// handleProviderDelete 删除 Provider 配置并替换 Runtime 定义。
func handleProviderDelete(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ProviderIDParams) (any, error) {
	// 1. 删除 Provider 文件并加载配置；加载失败时恢复文件并返回错误。
	connection.server.definitionsWriteMu.Lock()
	defer connection.server.definitionsWriteMu.Unlock()
	definitions, err := connection.configuration.DeleteProvider(ctx, params.ProviderID)
	if err != nil {
		return nil, err
	}
	return connection.server.publishForDeferredApply(ctx, definitions)
}

// handleProviderFetchModels 查询 Provider 上游模型并补齐目录字段。
func handleProviderFetchModels(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ProviderParams) (*runtimeprotocol.ProviderModelsResult, error) {
	// 1. 请求上游 /models；失败时返回错误，客户端可手动填写。
	models, err := connection.modelCatalog.FetchProviderModels(ctx, params.Provider)
	if err != nil {
		return nil, err
	}
	// 2. 返回按模型 ID 索引的上游模型配置。
	return &runtimeprotocol.ProviderModelsResult{Models: models}, nil
}

// handleConfigSetDefaultModel 写入默认模型并替换 Runtime 定义。
func handleConfigSetDefaultModel(ctx context.Context, connection *serverConnection, params *runtimeprotocol.SetDefaultModelParams) (any, error) {
	// 1. 解析 provider/model，格式无效时返回参数错误且不写文件。
	ref, err := defs.ParseModelRef(params.Model)
	if err != nil {
		return nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidParams, err.Error())
	}
	// 2. 修改默认模型并加载配置。
	connection.server.definitionsWriteMu.Lock()
	defer connection.server.definitionsWriteMu.Unlock()
	definitions, err := connection.configuration.SetDefaultModel(ctx, ref)
	if err != nil {
		return nil, err
	}
	return connection.server.publishForDeferredApply(ctx, definitions)
}

// handleConfigReload 重新加载配置并替换 Runtime 定义。
func handleConfigReload(ctx context.Context, connection *serverConnection, _ *runtimeprotocol.EmptyParams) (any, error) {
	// 1. 读取整份配置，不修改文件，加载失败时 Runtime 不变。
	connection.server.definitionsWriteMu.Lock()
	defer connection.server.definitionsWriteMu.Unlock()
	definitions, err := connection.configuration.Reload(ctx)
	if err != nil {
		return nil, err
	}
	return connection.server.publishForDeferredApply(ctx, definitions)
}

// handleCatalogProvidersList 返回模型目录中的可选服务。
func handleCatalogProvidersList(ctx context.Context, connection *serverConnection, _ *runtimeprotocol.EmptyParams) (*runtimeprotocol.ListCatalogProvidersResult, error) {
	// 1. 查询模型目录，失败时返回错误，客户端只提供自定义服务。
	providers, err := connection.modelCatalog.ListCatalogProviders(ctx)
	if err != nil {
		return nil, err
	}
	// 2. 返回目录 Provider 列表，没有服务时编码为空数组。
	return &runtimeprotocol.ListCatalogProvidersResult{Providers: getNonNilSlice(providers)}, nil
}

// handleAgentPresetsList 返回 Agent 设置可用的 ACP 预设。
func handleAgentPresetsList(context.Context, *serverConnection, *runtimeprotocol.EmptyParams) (*runtimeprotocol.ListAgentPresetsResult, error) {
	return &runtimeprotocol.ListAgentPresetsResult{Presets: agent.GetAgentPresets()}, nil
}

// handleCatalogModelsList 返回指定服务的模型目录。
func handleCatalogModelsList(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ProviderIDParams) (*runtimeprotocol.ProviderModelsResult, error) {
	// 1. 按服务 ID 查询模型 ID 到配置的映射。
	models, err := connection.modelCatalog.ListCatalogModels(ctx, params.ProviderID)
	if err != nil {
		return nil, err
	}
	// 2. 返回该服务按模型 ID 索引的目录配置。
	return &runtimeprotocol.ProviderModelsResult{Models: models}, nil
}

// handleRunningConversationsSubscribe 登记全局运行订阅并在响应后启动转发。
func handleRunningConversationsSubscribe(ctx context.Context, connection *serverConnection, _ *runtimeprotocol.EmptyParams) (*runtime.RunningConversations, error) {
	// 1. 使用全局种类登记订阅，重复订阅返回 already subscribed。
	key := subscriptionKey{kind: subscriptionKindRunningConversations}
	subscriptionCtx, registration, err := connection.registerSubscription(ctx, key)
	if err != nil {
		return nil, err
	}
	// 2. 订阅 Runtime，失败时撤销连接登记。
	subscription, err := connection.runtime.SubscribeRunningConversations(subscriptionCtx)
	if err != nil {
		connection.removeSubscription(key, registration)
		return nil, err
	}
	// 3. 初始响应先入队，再转发完整集合。
	connection.startAfterResponse(func() {
		forwardGlobalSubscription(ctx, connection, key, registration, subscriptionCtx, subscription.Events,
			func(running runtime.RunningConversations) *runtimeprotocol.JSONRPCMessage {
				return &runtimeprotocol.JSONRPCMessage{Method: "conversation/runningChanged", Params: running}
			},
			func() *runtimeprotocol.JSONRPCMessage {
				return &runtimeprotocol.JSONRPCMessage{
					Method: "conversation/runningClosed",
					Params: &runtimeprotocol.RunningConversationsClosedParams{Reason: getErrorText(subscription.GetCloseReason())},
				}
			})
	})
	return &subscription.Initial, nil
}

// handleRunningConversationsUnsubscribe 取消全局运行订阅并等待旧转发结束。
func handleRunningConversationsUnsubscribe(ctx context.Context, connection *serverConnection, _ *runtimeprotocol.EmptyParams) (*runtimeprotocol.EmptyResult, error) {
	// 1. 取消并等待转发结束，未订阅时直接成功。
	connection.cancelSubscription(ctx, subscriptionKey{kind: subscriptionKindRunningConversations})
	return &runtimeprotocol.EmptyResult{}, nil
}

// handleConversationSubscribe 订阅对话标题与全部 Session 运行信息。
func handleConversationSubscribe(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ConversationParams) (*runtimeprotocol.SubscribeConversationResult, error) {
	// 1. 为订阅目标创建连接内登记和订阅上下文。
	key := subscriptionKey{kind: subscriptionKindTarget, conversationID: params.ConversationID}
	subscriptionCtx, registration, err := connection.registerSubscription(ctx, key)
	if err != nil {
		return nil, err
	}
	// 2. 登记 Runtime 订阅，失败时移除连接内登记。
	subscription, err := connection.runtime.SubscribeConversation(subscriptionCtx, &runtime.SubscribeConversationRequest{
		ConversationID: params.ConversationID,
	})
	if err != nil {
		connection.removeSubscription(key, registration)
		return nil, err
	}
	// 3. 登记响应入队后启动的转发任务，返回订阅时的标题和 Session 运行信息；转发任务随后发送标题或状态通知。
	connection.startAfterResponse(func() {
		forwardOpenVaalaSubscription(ctx, connection, key, registration, subscription.Events, newConversationNotification, subscription.GetCloseReason)
	})
	return &runtimeprotocol.SubscribeConversationResult{
		Title:    subscription.Title,
		Sessions: getNonNilSlice(subscription.Sessions),
	}, nil
}

// handleConversationUnsubscribe 取消对话订阅，等待旧转发任务结束。
func handleConversationUnsubscribe(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ConversationParams) (*runtimeprotocol.EmptyResult, error) {
	// 1. 取消指定订阅，等待 subscription/closed 入队；未订阅时直接成功。
	connection.cancelSubscription(ctx, subscriptionKey{kind: subscriptionKindTarget, conversationID: params.ConversationID})
	return &runtimeprotocol.EmptyResult{}, nil
}

// handleSessionSubscribe 订阅一个 Session 的内容。
func handleSessionSubscribe(ctx context.Context, connection *serverConnection, params *runtimeprotocol.SessionParams) (any, error) {
	// 1. 为订阅目标创建连接内登记和订阅上下文。
	key := subscriptionKey{
		kind:           subscriptionKindTarget,
		conversationID: params.ConversationID,
		sessionID:      params.SessionID,
	}
	subscriptionCtx, registration, err := connection.registerSubscription(ctx, key)
	if err != nil {
		return nil, err
	}
	return deferredResponse(func() (any, error) {
		// 2. 登记 Runtime 订阅，失败时移除连接内登记。
		subscription, err := connection.runtime.SubscribeSession(subscriptionCtx, &runtime.SubscribeSessionRequest{
			ConversationID: params.ConversationID,
			SessionID:      params.SessionID,
		})
		if err != nil {
			connection.removeSubscription(key, registration)
			close(registration.forwarderDone)
			return nil, err
		}
		// 3. 登记响应入队后启动的转发任务，返回已保存日志位置和生成中 Item；转发任务随后发送内容通知。
		forward := func() {
			forwardOpenVaalaSubscription(ctx, connection, key, registration, subscription.Events, newOpenVaalaNotification, subscription.GetCloseReason)
		}
		result := &runtimeprotocol.SubscribeSessionResult{
			Restoring:     subscription.Restoring,
			HistorySource: subscription.HistorySource, LastSavedOrdinal: subscription.LastSavedOrdinal,
			StreamingItems: toStreamingItems(subscription.StreamingItems),
			PendingInputs:  subscription.PendingInputs,
		}
		if state := subscription.ExternalState; state != nil {
			result.Options = &state.Options
			result.Capabilities = &state.Capabilities
			result.Commands = state.Commands
		}
		return responseWithForwarder{result: result, forward: forward}, nil
	}), nil
}

// handleSessionUnsubscribe 取消 Session 内容订阅，等待旧转发任务结束。
func handleSessionUnsubscribe(ctx context.Context, connection *serverConnection, params *runtimeprotocol.SessionParams) (*runtimeprotocol.EmptyResult, error) {
	// 1. 取消指定订阅，等待 subscription/closed 入队；未订阅时直接成功。
	connection.cancelSubscription(ctx, subscriptionKey{
		kind:           subscriptionKindTarget,
		conversationID: params.ConversationID,
		sessionID:      params.SessionID,
	})
	return &runtimeprotocol.EmptyResult{}, nil
}

// forwardGlobalSubscription 转发全局订阅的完整集合，事件流被 serve 关闭时通知客户端；主动退订和断线不发送关闭通知。
func forwardGlobalSubscription[T any](
	ctx context.Context,
	connection *serverConnection,
	key subscriptionKey,
	registration *connectionSubscription,
	subscriptionCtx context.Context,
	events <-chan T,
	newChangedNotification func(T) *runtimeprotocol.JSONRPCMessage,
	newClosedNotification func() *runtimeprotocol.JSONRPCMessage,
) {
	// 1. 登记转发完成通知，逐条转发集合变化，连接结束时停止发送。
	defer close(registration.forwarderDone)
	for event := range events {
		if !connection.send(ctx, newChangedNotification(event)) {
			connection.removeSubscription(key, registration)
			return
		}
	}
	// 2. 事件流关闭后移除登记；订阅方没有主动退订、连接也还在时，发送带原因的关闭通知。
	shouldNotifyClosed := subscriptionCtx.Err() == nil && ctx.Err() == nil
	connection.removeSubscription(key, registration)
	if !shouldNotifyClosed {
		return
	}
	connection.send(ctx, newClosedNotification())
}

// forwardOpenVaalaSubscription 转发订阅通知，事件流关闭后通知客户端订阅结束。
func forwardOpenVaalaSubscription[T any](
	ctx context.Context,
	connection *serverConnection,
	key subscriptionKey,
	registration *connectionSubscription,
	events <-chan T,
	newNotification func(subscriptionKey, T) *runtimeprotocol.JSONRPCMessage,
	getCloseReason func() error,
) {
	// 1. 登记转发完成通知，逐条转换事件，跳过不生成通知的事件，连接结束时停止发送。
	defer close(registration.forwarderDone)
	for event := range events {
		message := newNotification(key, event)
		if message == nil {
			continue
		}
		if !connection.send(ctx, message) {
			return
		}
	}
	// 2. 事件流关闭后移除登记，并发送带关闭原因的 subscription/closed。
	connection.removeSubscription(key, registration)
	connection.send(ctx, &runtimeprotocol.JSONRPCMessage{
		Method: "subscription/closed",
		Params: &runtimeprotocol.SubscriptionClosedParams{
			NotificationTarget: newNotificationTarget(key, key.sessionID),
			Reason:             getErrorText(getCloseReason()),
		},
	})
}

// newConversationNotification 将 Session 运行信息或已保存标题变化转换为通知。
func newConversationNotification(key subscriptionKey, event runtime.ConversationEvent) *runtimeprotocol.JSONRPCMessage {
	// 1. 按事件种类填入 session/statusUpdated 或 conversation/titleUpdated。
	switch event := event.(type) {
	case runtime.SessionRuntimeInfo:
		return &runtimeprotocol.JSONRPCMessage{
			Method: "session/statusUpdated",
			Params: &runtimeprotocol.SessionStatusUpdatedParams{
				NotificationTarget: newNotificationTarget(key, event.Session.ID),
				Info:               event,
			},
		}
	case runtime.ConversationTitleChanged:
		return &runtimeprotocol.JSONRPCMessage{
			Method: "conversation/titleUpdated",
			Params: &runtimeprotocol.ConversationTitleUpdatedParams{
				NotificationTarget: newNotificationTarget(key, ""),
				Title:              event.Title,
			},
		}
	}
	panic(fmt.Sprintf("unsupported Runtime conversation event %T", event))
}

// openvaalaItemMethods 是 Agent 事件类型对应的 OpenVaala 通知名。
var openvaalaItemMethods = map[agent.AgentEventType]string{
	agent.AgentEventItemStarted:     "item/started",
	agent.AgentEventItemDelta:       "item/delta",
	agent.AgentEventItemCompleted:   "item/completed",
	agent.AgentEventItemInterrupted: "item/interrupted",
	agent.AgentEventToolProgress:    "item/toolProgress",
}

// newOpenVaalaNotification 将对话内容事件转换为 Session 通知。
func newOpenVaalaNotification(key subscriptionKey, event conversation.ConversationEvent) *runtimeprotocol.JSONRPCMessage {
	// 1. Session 启动和停止事件生成对应通知，其余 Session 事件交给 Session 通知转换。
	switch event := event.(type) {
	case *conversation.ConversationSessionStarted:
		return &runtimeprotocol.JSONRPCMessage{
			Method: "session/started",
			Params: &runtimeprotocol.SessionStartedParams{
				NotificationTarget: newNotificationTarget(key, event.Session.ID),
				Session:            event.Session,
				LastSavedOrdinal:   event.LastSavedOrdinal,
			},
		}
	case *conversation.ConversationSessionStopped:
		return &runtimeprotocol.JSONRPCMessage{
			Method: "session/stopped",
			Params: &runtimeprotocol.SessionStoppedParams{
				NotificationTarget: newNotificationTarget(key, event.SessionID),
				Error:              getErrorText(event.Err),
			},
		}
	case *conversation.ConversationSessionEvent:
		return newOpenVaalaSessionNotification(newNotificationTarget(key, event.SessionID), event.Event)
	}
	panic(fmt.Sprintf("unsupported Conversation event %T", event))
}

// newOpenVaalaSessionNotification 将 Session 事件转换为 Turn、Item、保存或 Hook 通知。
func newOpenVaalaSessionNotification(target runtimeprotocol.NotificationTarget, event session.SessionEvent) *runtimeprotocol.JSONRPCMessage {
	// 1. 按 Session 事件填入通知参数；Agent 测量和模型调用结束事件不生成内容通知。
	switch event := event.(type) {
	case *session.SessionAgentDelivered, *session.SessionExternalBindingUpdated, *session.SessionHistoryRestored:
		return nil
	case *session.SessionExternalStateUpdated:
		return &runtimeprotocol.JSONRPCMessage{Method: "session/externalStateUpdated", Params: &runtimeprotocol.SessionExternalStateUpdatedParams{NotificationTarget: target, Options: event.Options, Capabilities: event.Capabilities, Commands: event.Commands}}
	case *session.SessionPendingInputsUpdated:
		return &runtimeprotocol.JSONRPCMessage{
			Method: "session/pendingInputsUpdated",
			Params: &runtimeprotocol.SessionPendingInputsUpdatedParams{
				NotificationTarget: target,
				PendingInputs:      event.PendingInputs,
			},
		}
	case *session.SessionTurnStarted:
		return &runtimeprotocol.JSONRPCMessage{
			Method: "turn/started",
			Params: &runtimeprotocol.TurnStartedParams{
				NotificationTarget: target,
				TurnID:             event.TurnID,
			},
		}
	case *session.SessionTurnFinished:
		return &runtimeprotocol.JSONRPCMessage{
			Method: "turn/finished",
			Params: &runtimeprotocol.TurnFinishedParams{
				NotificationTarget: target,
				TurnID:             event.TurnID,
				Status:             event.Status,
				InputItemIDs:       defs.GetItemIDs(event.InputItems),
				FinalModelCallID:   event.FinalModelCallID,
				Error:              getErrorText(event.Err),
			},
		}
	case *session.SessionItemsSaved:
		return &runtimeprotocol.JSONRPCMessage{
			Method: "items/saved",
			Params: &runtimeprotocol.ItemsSavedParams{
				NotificationTarget: target,
				TurnID:             event.TurnID,
				Items:              toLoggedItems(event.Items),
			},
		}
	case *session.SessionHookRunEvent:
		return newHookRunNotification(target, event.TurnID, event.Run)
	case *session.SessionAgentEvent:
		if event.Event.Type == agent.AgentEventHookRun {
			return newHookRunNotification(target, event.TurnID, event.Event.HookRun)
		}
		method, found := openvaalaItemMethods[event.Event.Type]
		if !found {
			return nil
		}
		return &runtimeprotocol.JSONRPCMessage{
			Method: method,
			Params: &runtimeprotocol.ItemEventParams{
				NotificationTarget: target,
				TurnID:             event.TurnID,
				ItemIndex:          event.Event.ItemIndex,
				Item:               event.Event.Item,
				Delta:              event.Event.Delta,
				ToolProgress:       event.Event.ToolProgress,
			},
		}
	}
	panic(fmt.Sprintf("unsupported Session event %T", event))
}

// newHookRunNotification 将 Hook 运行记录转换为开始或完成通知。
func newHookRunNotification(target runtimeprotocol.NotificationTarget, turnID defs.TurnID, run *defs.HookRun) *runtimeprotocol.JSONRPCMessage {
	// 1. running 状态使用 hook/started，其余状态使用 hook/completed。
	method := "hook/completed"
	if run.Status == defs.HookRunRunning {
		method = "hook/started"
	}
	// 2. 填入通知目标、TurnID 和完整 HookRun。
	return &runtimeprotocol.JSONRPCMessage{
		Method: method,
		Params: &runtimeprotocol.HookRunParams{
			NotificationTarget: target,
			TurnID:             turnID,
			HookRun:            run,
		},
	}
}

// handleSkillList 返回当前身份可用的 Skill，支持按名称和说明搜索。
func handleSkillList(ctx context.Context, connection *serverConnection, params *runtimeprotocol.ListSkillsParams) ([]skill.SkillInfo, error) {
	return connection.runtime.GetSkills(ctx, getSkillRequest(connection.sessionCaller, *params))
}

// handleSkillGet 返回当前身份可读取的 Skill 正文。
func handleSkillGet(ctx context.Context, connection *serverConnection, params *runtimeprotocol.GetSkillParams) (*runtimeprotocol.GetSkillResult, error) {
	return getSkill(ctx, connection.runtime, connection.sessionCaller, params)
}

// handleSkillSetDisabled 更新 Skill 的禁用状态并应用新定义。
func handleSkillSetDisabled(ctx context.Context, connection *serverConnection, params *runtimeprotocol.SetSkillDisabledParams) (any, error) {
	// 1. 校验名称不为空。
	if strings.TrimSpace(params.Name) == "" {
		return nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidParams, "name is required")
	}
	// 2. 串行保存并重载配置。
	connection.server.definitionsWriteMu.Lock()
	defer connection.server.definitionsWriteMu.Unlock()
	definitions, err := connection.configuration.SetSkillDisabled(ctx, params.Name, params.Disabled)
	if err != nil {
		return nil, err
	}
	return connection.server.publishForDeferredApply(ctx, definitions)
}

// handleHookList 按配置顺序返回 Hook 目录。
func handleHookList(ctx context.Context, connection *serverConnection, _ *runtimeprotocol.EmptyParams) (*runtimeprotocol.ListHooksResult, error) {
	// 1. 读取当前定义的 Hook 信息。
	hooks, err := connection.runtime.GetHooks(ctx)
	if err != nil {
		return nil, err
	}
	// 2. 按配置顺序返回 Hook 列表，未配置时编码为空数组。
	return &runtimeprotocol.ListHooksResult{Hooks: getNonNilSlice(hooks)}, nil
}

// handleConversationSteerInput 将用户排队操作交给根 Session。
func handleConversationSteerInput(ctx context.Context, connection *serverConnection, params *runtimeprotocol.SteerInputParams) (*runtimeprotocol.EmptyResult, error) {
	// 1. 检查必填身份参数。
	if params.ConversationID == "" || params.ItemID == "" || params.TurnID == "" {
		return nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidParams, "conversation_id, item_id and turn_id are required")
	}
	// 2. 提交原子队列操作并返回结果。
	if err := connection.runtime.SteerInput(ctx, &runtime.SteerInputRequest{
		ConversationID: params.ConversationID,
		ItemID:         params.ItemID,
		TurnID:         params.TurnID,
	}); err != nil {
		return nil, err
	}
	return &runtimeprotocol.EmptyResult{}, nil
}

// handleConversationInterruptTurnWithInput 将用户排队操作交给根 Session。
func handleConversationInterruptTurnWithInput(ctx context.Context, connection *serverConnection, params *runtimeprotocol.InterruptTurnWithInputParams) (*runtimeprotocol.EmptyResult, error) {
	// 1. 检查必填身份参数。
	if params.ConversationID == "" || params.ItemID == "" || params.TurnID == "" {
		return nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidParams, "conversation_id, item_id and turn_id are required")
	}
	// 2. 提交原子队列操作并返回结果。
	if err := connection.runtime.InterruptTurnWithInput(ctx, &runtime.InterruptTurnWithInputRequest{
		ConversationID: params.ConversationID,
		ItemID:         params.ItemID,
		TurnID:         params.TurnID,
	}); err != nil {
		return nil, err
	}
	return &runtimeprotocol.EmptyResult{}, nil
}

// handleConversationWithdrawInput 取走用户输入组，按请求返回用户消息内容。
func handleConversationWithdrawInput(ctx context.Context, connection *serverConnection, params *runtimeprotocol.WithdrawInputParams) (*runtimeprotocol.WithdrawInputResult, error) {
	// 1. 检查必填身份参数并原子取组。
	if params.ConversationID == "" || params.ItemID == "" {
		return nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidParams, "conversation_id and item_id are required")
	}
	items, err := connection.runtime.WithdrawInput(ctx, &runtime.WithdrawInputRequest{
		ConversationID: params.ConversationID,
		ItemID:         params.ItemID,
	})
	if err != nil {
		return nil, err
	}
	// 2. 取回只返回用户消息的完整内容，撤回返回空对象。
	result := &runtimeprotocol.WithdrawInputResult{}
	if params.ReturnContent {
		result.Content = items[0].Message.Content
	}
	return result, nil
}

// handleConversationAppendContextItems 把客户端注入的 Item 交给根 Session，写在下一轮输入之前。
func handleConversationAppendContextItems(ctx context.Context, connection *serverConnection, params *runtimeprotocol.AppendContextItemsParams) (*runtimeprotocol.EmptyResult, error) {
	// 1. 检查必填身份参数。
	if params.ConversationID == "" {
		return nil, newJSONRPCError(runtimeprotocol.ErrorCodeInvalidParams, "conversation_id is required")
	}
	// 2. 交给已打开对话暂存，Item 无效时整批返回错误。
	if err := connection.runtime.AppendContextItems(ctx, &runtime.AppendContextItemsRequest{
		ConversationID: params.ConversationID,
		Items:          params.Items,
	}); err != nil {
		return nil, err
	}
	return &runtimeprotocol.EmptyResult{}, nil
}

// handleTerminalOpen 新开一个终端并让本连接接入：在所选 Executor 上新建独立工作区并启动 TTY shell。
func handleTerminalOpen(ctx context.Context, connection *serverConnection, params *runtimeprotocol.TerminalOpenParams) (any, error) {
	return deferredResponse(func() (any, error) {
		// 1. 在所属对话打开交互终端。
		opened, err := openConversationTerminal(ctx, connection.runtime, connection.sessionCaller, params)
		if err != nil {
			return nil, err
		}
		// 2. 读第一页并登记接入，响应入队之后才启动转发，客户端先拿到 terminal_id 再收到输出。
		firstOutput, err := opened.Terminal.ReadOutput(ctx, 0, 0)
		if err != nil {
			return nil, err
		}
		return responseWithForwarder{result: &runtimeprotocol.TerminalOpenResult{
			TerminalID: firstOutput.Info.ID,
			ExecutorID: opened.ExecutorID,
			Directory:  opened.Directory,
		}, forward: connection.registerTerminalAttachment(opened.Terminal, firstOutput)}, nil
	}), nil
}

// handleTerminalAttach 把本连接接入已有终端，从 cursor 起补发输出。
func handleTerminalAttach(ctx context.Context, connection *serverConnection, params *runtimeprotocol.TerminalAttachParams) (*runtimeprotocol.TerminalAttachResult, error) {
	// 1. 查找终端，找不到时返回错误，不新开 shell。
	runtimeTerminal, err := getConversationTerminal(ctx, connection.runtime, connection.sessionCaller, params.TerminalID)
	if err != nil {
		return nil, err
	}
	// 2. 取消并等待本连接已有的同一终端接入，新的从 cursor 重发。
	connection.cancelTerminalAttachment(ctx, params.TerminalID)
	// 3. 读第一页，游标越界时返回错误。
	firstOutput, err := runtimeTerminal.ReadOutput(ctx, params.Cursor, 0)
	if err != nil {
		return nil, err
	}
	// 4. 登记接入，响应入队后启动转发；响应里带 PTY 当前行列。
	connection.startAfterResponse(connection.registerTerminalAttachment(runtimeTerminal, firstOutput))
	return &runtimeprotocol.TerminalAttachResult{
		ExecutorID: firstOutput.Info.EnvironmentID,
		Directory:  firstOutput.Info.Directory,
		Rows:       firstOutput.Info.Rows,
		Cols:       firstOutput.Info.Cols,
	}, nil
}

// handleTerminalInput 校验终端归属并等待输入写入。
func handleTerminalInput(ctx context.Context, connection *serverConnection, params *runtimeprotocol.TerminalInputParams) (*runtimeprotocol.EmptyResult, error) {
	return writeConversationTerminalInput(ctx, connection.runtime, connection.sessionCaller, params.TerminalID, string(params.Data))
}

// handleTerminalClose 结束一个终端，终端可由任何连接打开；终端已经结束或不存在时成功，terminal/exited 由各接入自己发出。
func handleTerminalClose(ctx context.Context, connection *serverConnection, params *runtimeprotocol.TerminalParams) (*runtimeprotocol.EmptyResult, error) {
	return closeConversationTerminal(ctx, connection.runtime, connection.sessionCaller, params.TerminalID)
}

// handleTerminalCapture 读取终端保留的最近纯文本输出。
func handleTerminalCapture(ctx context.Context, connection *serverConnection, params *runtimeprotocol.TerminalCaptureParams) (*runtimeprotocol.TerminalCaptureResult, error) {
	text, err := captureTerminal(ctx, connection.runtime, connection.sessionCaller, params)
	return &runtimeprotocol.TerminalCaptureResult{Text: text}, err
}

// handleTerminalReset 丢掉终端保留的输出并让全部接入的客户端清屏。
func handleTerminalReset(ctx context.Context, connection *serverConnection, params *runtimeprotocol.TerminalParams) (*runtimeprotocol.EmptyResult, error) {
	// 1. 查找终端，找不到时返回错误。
	runtimeTerminal, err := connection.runtime.GetTerminal(ctx, params.TerminalID)
	if err != nil {
		return nil, err
	}
	// 2. 清除保留的输出，已结束的终端返回错误。
	if err := runtimeTerminal.ClearOutput(ctx); err != nil {
		return nil, err
	}
	return &runtimeprotocol.EmptyResult{}, nil
}

// handleTerminalsSubscribe 登记运行中终端列表的订阅并在响应后启动转发。
func handleTerminalsSubscribe(ctx context.Context, connection *serverConnection, _ *runtimeprotocol.EmptyParams) (*runtimeprotocol.TerminalListResult, error) {
	// 1. 使用终端列表种类登记订阅，重复订阅返回 already subscribed。
	key := subscriptionKey{kind: subscriptionKindTerminals}
	subscriptionCtx, registration, err := connection.registerSubscription(ctx, key)
	if err != nil {
		return nil, err
	}
	// 2. 订阅 Runtime，失败时撤销连接登记。
	subscription, err := connection.runtime.SubscribeTerminals(subscriptionCtx)
	if err != nil {
		connection.removeSubscription(key, registration)
		return nil, err
	}
	// 3. 初始响应先入队，再转发完整列表。
	connection.startAfterResponse(func() {
		forwardGlobalSubscription(ctx, connection, key, registration, subscriptionCtx, subscription.Events,
			func(running []runtime.RunningTerminal) *runtimeprotocol.JSONRPCMessage {
				return &runtimeprotocol.JSONRPCMessage{
					Method: "terminal/listChanged",
					Params: &runtimeprotocol.TerminalListResult{Terminals: getScopedTerminalItems(running, connection.sessionCaller)},
				}
			},
			func() *runtimeprotocol.JSONRPCMessage {
				return &runtimeprotocol.JSONRPCMessage{
					Method: "terminal/listClosed",
					Params: &runtimeprotocol.TerminalsClosedParams{Reason: getErrorText(subscription.GetCloseReason())},
				}
			})
	})
	return &runtimeprotocol.TerminalListResult{Terminals: getScopedTerminalItems(subscription.Initial, connection.sessionCaller)}, nil
}

// handleTerminalsUnsubscribe 取消运行中终端列表的订阅并等待旧转发结束。
func handleTerminalsUnsubscribe(ctx context.Context, connection *serverConnection, _ *runtimeprotocol.EmptyParams) (*runtimeprotocol.EmptyResult, error) {
	// 1. 取消并等待转发结束，未订阅时直接成功。
	connection.cancelSubscription(ctx, subscriptionKey{kind: subscriptionKindTerminals})
	return &runtimeprotocol.EmptyResult{}, nil
}

// getCollaborationSource 将会话令牌绑定到授权的来源，操作者可以省略来源。
func (c *serverConnection) getCollaborationSource(ctx context.Context, p runtimeprotocol.CollaborationSource) (conversation.Conversation, defs.SessionID, error) {
	id := p.SourceSessionID
	if c.sessionCaller != nil {
		if id != "" && id != c.sessionCaller.sessionID {
			return nil, "", errSessionPermissionDenied
		}
		id = c.sessionCaller.sessionID
	}
	instance, err := c.runtime.GetCollaborationConversation(ctx, p.ConversationID)
	if err != nil {
		return nil, "", err
	}
	return instance, id, nil
}

// handleExecutorTool 使用来源会话的本地工具表执行调用。
func handleExecutorTool(ctx context.Context, c *serverConnection, p *runtimeprotocol.CallExecutorToolParams) (*defs.ToolResult, error) {
	source := p.CollaborationSource
	if c.sessionCaller != nil {
		source.ConversationID = c.sessionCaller.conversationID
	}
	instance, id, err := c.getCollaborationSource(ctx, source)
	if err != nil {
		return nil, err
	}
	tools, err := instance.GetCollaborationTools(ctx, cmp.Or(id, instance.GetRootSessionID()))
	if err != nil {
		return nil, err
	}
	return runCollaborationTool(ctx, tools, p.Name, p.Arguments), nil
}

// handleSessionSpawn 用来源的活动轮创建直接子会话。
func handleSessionSpawn(ctx context.Context, c *serverConnection, p *runtimeprotocol.SpawnSessionParams) (*conversation.SpawnAgentResult, error) {
	instance, source, err := c.getCollaborationSource(ctx, p.CollaborationSource)
	if err != nil {
		return nil, err
	}
	result, err := instance.SpawnAgent(ctx, cmp.Or(source, instance.GetRootSessionID()), &p.SpawnAgentParam)
	return &result, err
}

// handleSessionSend 向目标会话提交消息并返回入队 ID。
func handleSessionSend(ctx context.Context, c *serverConnection, p *runtimeprotocol.SendSessionParams) (*runtimeprotocol.SendSessionResult, error) {
	instance, source, err := c.getCollaborationSource(ctx, p.CollaborationSource)
	if err != nil {
		return nil, err
	}
	if p.Interrupt {
		p.Mode = session.SessionInputModeInterrupt
	} else if p.Mode == "" {
		p.Mode = session.SessionInputModeNormal
	}
	id, err := instance.SendMessage(ctx, source, &p.SendMessageParam)
	if errors.Is(err, conversation.ErrSendPermissionDenied) {
		return nil, collaborationPermissionError(ctx, c.runtime, p.ConversationID, source)
	}
	return &runtimeprotocol.SendSessionResult{InputItemID: id}, err
}

// handleSessionWait 等来源会话的收件箱收到通知。
func handleSessionWait(ctx context.Context, c *serverConnection, p *runtimeprotocol.WaitSessionParams) (*conversation.WaitAgentResult, error) {
	instance, source, err := c.getCollaborationSource(ctx, p.CollaborationSource)
	if err != nil {
		return nil, err
	}
	result, err := instance.WaitAgent(ctx, cmp.Or(source, instance.GetRootSessionID()), &p.WaitAgentParam)
	return &result, err
}

// handleSessionStop 中断目标会话正在执行的轮。
func handleSessionStop(ctx context.Context, c *serverConnection, p *runtimeprotocol.StopSessionParams) (*runtimeprotocol.StopSessionResult, error) {
	instance, source, err := c.getCollaborationSource(ctx, p.CollaborationSource)
	if err != nil {
		return nil, err
	}
	id, err := instance.StopAgent(ctx, source, p.SessionID)
	return &runtimeprotocol.StopSessionResult{TurnID: id}, err
}

// handleSessionUpdate 保存元数据并刷新会话订阅。
func handleSessionUpdate(ctx context.Context, c *serverConnection, p *runtimeprotocol.UpdateSessionParams) (*runtimeprotocol.SessionResult, error) {
	record, err := c.runtime.UpdateSession(ctx, p.ConversationID, p.SessionID, p.SessionUpdate)
	return &runtimeprotocol.SessionResult{Session: record}, err
}

// handleExecutorExec 在选定的工作区执行命令并返回退出结果。
func handleExecutorExec(ctx context.Context, c *serverConnection, p *runtime.ExecutorExecRequest) (*runtime.ExecutorExecResult, error) {
	// 1. 会话连接省略对话时使用令牌绑定的对话。
	if c.sessionCaller != nil && p.ConversationID == "" {
		p.ConversationID = c.sessionCaller.conversationID
	}
	// 2. 按对话的 Executor 设置运行命令。
	result, err := c.runtime.Exec(ctx, p)
	return &result, err
}

// handleExecutorCopyFile 复制选定工作区之间的文件，并按需通知进度。
func handleExecutorCopyFile(ctx context.Context, c *serverConnection, p *runtime.ExecutorCopyFileRequest) (*workspace.FileCopyResult, error) {
	// 1. 会话连接省略对话时使用令牌绑定的对话。
	if c.sessionCaller != nil && p.ConversationID == "" {
		p.ConversationID = c.sessionCaller.conversationID
	}
	// 2. 在同一条客户端连接上发送进度和最终结果。
	var progress func(int64, int64)
	if p.ReportProgress {
		progress = func(copied, total int64) {
			_ = c.sendNotification("executor/copyFileProgress", &runtimeprotocol.ExecutorCopyFileProgressParams{Bytes: copied, Total: total})
		}
	}
	result, err := c.runtime.CopyExecutorFile(ctx, p, progress)
	return &result, err
}

// handleAgentGetOptions 从目标机探测外部 Agent 的可选项。
func handleAgentGetOptions(ctx context.Context, c *serverConnection, p *runtime.AgentOptionsRequest) (*defs.ExternalOptions, error) {
	result, err := c.runtime.GetAgentOptions(ctx, *p)
	return &result, err
}

// handleAgentListSessions 读取外部列表的一页。
func handleAgentListSessions(ctx context.Context, c *serverConnection, p *runtime.ExternalSessionsRequest) (*runtime.ExternalSessionsResult, error) {
	result, err := c.runtime.ListExternalSessions(ctx, *p)
	return &result, err
}

// handleAgentPreviewSession 只回放指定会话。
func handleAgentPreviewSession(ctx context.Context, c *serverConnection, p *runtime.ExternalSessionRequest) (*externalagent.ExternalSessionPreview, error) {
	result, err := c.runtime.PreviewExternalSession(ctx, *p)
	return &result, err
}

// handleSessionSetOption 把选项交给运行实例。
func handleSessionSetOption(ctx context.Context, c *serverConnection, p *runtimeprotocol.SetSessionOptionParams) (*runtimeprotocol.EmptyResult, error) {
	instance, err := c.runtime.GetCollaborationConversation(ctx, p.ConversationID)
	if err != nil {
		return nil, err
	}
	return &runtimeprotocol.EmptyResult{}, instance.SetExternalOption(ctx, p.SessionID, p.ExternalOptionSelection)
}

// handleSessionReload 重新装配指定外部会话并等到驱动就绪。
func handleSessionReload(ctx context.Context, c *serverConnection, p *runtimeprotocol.SessionParams) (*runtimeprotocol.EmptyResult, error) {
	instance, err := c.runtime.GetCollaborationConversation(ctx, p.ConversationID)
	if err != nil {
		return nil, err
	}
	return &runtimeprotocol.EmptyResult{}, instance.ReloadExternalSession(ctx, p.SessionID)
}

// handleSessionImport 恢复选中的外部会话并返回新的持久对话。
func handleSessionImport(ctx context.Context, c *serverConnection, p *runtime.ImportSessionRequest) (*runtimeprotocol.ConversationResult, error) {
	result, err := c.runtime.ImportSession(ctx, *p)
	return &runtimeprotocol.ConversationResult{Conversation: result}, err
}

// handleSessionDetach 返回转出后的新对话与根会话。
func handleSessionDetach(ctx context.Context, c *serverConnection, p *runtimeprotocol.SessionParams) (*runtimeprotocol.ConversationResult, error) {
	result, err := c.runtime.DetachSession(ctx, p.ConversationID, p.SessionID)
	return &runtimeprotocol.ConversationResult{Conversation: result}, err
}

func handleGetWorld(_ context.Context, c *serverConnection, _ *runtimeprotocol.EmptyParams) (*runtimeprotocol.GetWorldResult, error) {
	settings, err := c.configuration.GetWorldSettings()
	if err != nil {
		return nil, err
	}
	return &runtimeprotocol.GetWorldResult{Settings: settings, Running: c.worldRunning}, nil
}

func handleSetWorld(ctx context.Context, c *serverConnection, p *runtimeprotocol.SetWorldParams) (response *runtimeprotocol.SetWorldResult, err error) {
	// 1. 串行保存配置，失败时释放写入资格。
	select {
	case c.worldConfigWrite <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() {
		if err != nil {
			<-c.worldConfigWrite
		}
	}()
	// 2. 校验设置，并在入域时用控制面确认的身份保存节点。
	saved, err := c.configuration.GetWorldSettings()
	if err != nil {
		return nil, err
	}
	archive := saved.Server.IsDatabaseCreated && saved.Server.Domain != p.Settings.Server.Domain
	if p.Join != nil {
		p.Settings.Node.Enabled = true
	} else if archive && saved.Node.Domain == saved.Server.Domain {
		p.Settings.Node.Enabled = false
	}
	update, err := c.configuration.PrepareWorldSettings(p.Settings, p.Join != nil)
	if err != nil {
		return nil, err
	}
	var registration *worldprotocol.RegisterNodeResponse
	var serverURL string
	if join := p.Join; join != nil {
		identity, err := worldpeer.LoadOrCreateIdentity(c.worldIdentityPath)
		if err != nil {
			return nil, err
		}
		serverURL, err = worldprotocol.ParseJoinCode(join.InviteCode)
		if err != nil {
			return nil, err
		}
		result, err := world.RegisterNode(ctx, identity, serverURL, saved.Node.Name, join.InviteCode)
		if err != nil {
			return nil, err
		}
		registration = &result
		if archive && result.Domain == saved.Server.Domain {
			update.NodeEnabled = false
		}
	}
	if err := c.configuration.SaveWorldSettings(update, registration, serverURL); err != nil {
		return nil, err
	}
	c.restartAfterResponse = &ServeRestartRequest{ArchiveWorldServer: archive}
	// 3. 按重启时读取的配置生成链接，生成失败时仍完成重启。
	response = &runtimeprotocol.SetWorldResult{Restarting: true}
	response.RemoteAccessURL, err = getNextRemoteAccessURL(c)
	if err != nil {
		telemetry.GetLogger(ctx).Warn("cannot generate the remote access URL after saving World settings", "error", err)
	}
	return response, nil
}

// getNextRemoteAccessURL 从已保存的配置读取重启后生效的入口和节点身份。
func getNextRemoteAccessURL(c *serverConnection) (string, error) {
	// 1. 重新读取设置，包含入域后的注册结果及本次启动参数的覆盖值。
	next, err := c.configuration.GetWorldConfig()
	if err != nil {
		return "", err
	}
	if !next.RemoteAccess.Enabled || len(next.GetRemoteAccessRelays()) == 0 {
		return "", nil
	}
	// 2. 首次开启时提前保存身份，重启后继续使用同一公钥。
	identity, err := worldpeer.LoadOrCreateIdentity(c.worldIdentityPath)
	if err != nil {
		return "", err
	}
	return next.GetRemoteAccessURL(identity.SignPublic, c.token)
}

func handleResetToken(_ context.Context, c *serverConnection, _ *runtimeprotocol.EmptyParams) (*runtimeprotocol.ResetTokenResult, error) {
	return c.server.resetToken(c)
}

// ListFiles 列出会话目录中的文件和子目录。
func handleListFiles(ctx context.Context, c *serverConnection, p *runtime.ListFilesParams) (*runtime.ListFilesResult, error) {
	return c.runtime.ListFiles(ctx, p)
}

// ReadFile 读取会话文件及其保存基线。
func handleReadFile(ctx context.Context, c *serverConnection, p *runtime.ReadFileParams) (*runtime.ReadFileResult, error) {
	file, err := c.runtime.ReadFile(ctx, p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, &runtimeprotocol.JSONRPCError{Code: runtimeprotocol.ErrorCodeRuntime, Message: err.Error(), Data: &runtimeprotocol.JSONRPCErrorData{Code: "file_not_found"}}
	}
	return file, err
}

// WriteFile 比较磁盘基线并保存文本。
func handleWriteFile(ctx context.Context, c *serverConnection, p *runtime.WriteFileParams) (*runtime.WriteFileResult, error) {
	return c.runtime.WriteFile(ctx, p)
}

// GetGitStatus 列出会话工作目录的 Git 改动。
func handleGetGitStatus(ctx context.Context, c *serverConnection, p *runtime.GitStatusParams) (*runtime.GitStatusResult, error) {
	return c.runtime.GetGitStatus(ctx, p)
}

// handleSessionSetAgent 等待目标驱动就绪后返回会话的新配置。
func handleSessionSetAgent(ctx context.Context, c *serverConnection, p *runtimeprotocol.SetSessionAgentParams) (*runtimeprotocol.SessionResult, error) {
	record, err := c.runtime.SetSessionAgent(ctx, (*runtime.SetSessionAgentRequest)(p))
	if err != nil {
		return nil, err
	}
	return &runtimeprotocol.SessionResult{Session: record}, nil
}
