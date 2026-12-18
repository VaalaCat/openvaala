package world

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/storage"
)

// WorldHost 打开来信会话、执行来信并接收异步回信。
type WorldHost interface {
	OpenSession(ctx context.Context, req OpenSessionRequest) (OpenedSession, error)
	RunInboundTurn(ctx context.Context, req InboundTurnRequest, onSubmitted func()) (string, error)
	NotifyOutbound(ctx context.Context, msg WorldMessage) error
	InspectNode(ctx context.Context, req InspectNodeRequest) (InspectNodeResult, error)
	ReadConversation(ctx context.Context, req ReadConversationRequest) (ReadConversationResult, error)
	InterruptSession(ctx context.Context, req InterruptSessionRequest) (InterruptSessionResult, error)
}

type runtimeHost struct {
	rt runtime.Runtime
}

// NewRuntimeHost 让 World 使用本机 Runtime 处理消息。
func NewRuntimeHost(rt runtime.Runtime) WorldHost {
	return &runtimeHost{rt: rt}
}

func (h *runtimeHost) OpenSession(ctx context.Context, req OpenSessionRequest) (OpenedSession, error) {
	// 1. 续聊先打开绑定的对话，接管和受控线程缺失时直接失败。
	var options MessageRunOptions
	if req.RunOptions != nil {
		options = *req.RunOptions
	}
	existingID := cmp.Or(req.ExistingSessionID, options.ConversationID)
	targetSessionID := cmp.Or(req.TargetSessionID, defs.SessionID(options.SessionID))
	if existingID != "" {
		conv, err := h.rt.OpenConversation(ctx, &runtime.OpenConversationRequest{ConversationID: defs.ConversationID(existingID)})
		if err == nil {
			if targetSessionID != "" {
				if _, err := h.rt.GetSession(ctx, conv.ID, targetSessionID); err != nil {
					return OpenedSession{}, worldTargetError(err)
				}
			}
			return OpenedSession{SessionID: string(conv.ID), RootSessionID: conv.RootSessionID}, nil
		}
		if !errors.Is(err, runtime.ErrConversationNotFound) {
			return OpenedSession{}, err
		}
	}
	if req.RequireExisting || options.ConversationID != "" || targetSessionID != "" {
		return OpenedSession{}, errWorldTargetNotFound
	}

	// 2. 新建 World 对话，保存来信标题和首次执行设置。
	create := &runtime.CreateConversationRequest{
		AgentName: req.Target, Source: defs.ConversationSourceWorld, InitialOptions: options.InitialOptions,
		Model: defs.ModelSelection{ReasoningEffort: options.ReasoningEffort},
	}
	if options.Model != "" {
		ref, err := defs.ParseModelRef(options.Model)
		if err != nil {
			return OpenedSession{}, &worldError{"invalid_arguments", err.Error()}
		}
		create.Model.Ref = ref
	}
	if options.Cwd != "" {
		create.ExecutorSettings.WorkspaceDirectories = map[string]string{defs.LocalExecutorID: options.Cwd}
	}
	conv, err := h.rt.CreateConversation(ctx, create)
	if err != nil {
		return OpenedSession{}, err
	}
	if err = h.rt.SetConversationTitle(ctx, &runtime.SetConversationTitleRequest{ConversationID: conv.ID, Title: req.Title}); err != nil {
		return OpenedSession{}, err
	}
	return OpenedSession{SessionID: string(conv.ID), RootSessionID: conv.RootSessionID, NewConversation: true}, nil
}

func (h *runtimeHost) RunInboundTurn(ctx context.Context, req InboundTurnRequest, onSubmitted func()) (string, error) {
	id := defs.ConversationID(req.OpenedSession.SessionID)
	// 1. 先订阅再投递，让快速完成的 Turn 同样可以观察到。
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sessionID := cmp.Or(req.TargetSessionID, req.OpenedSession.RootSessionID)
	request := &runtime.SubscribeSessionRequest{ConversationID: id, SessionID: sessionID}
	sub, err := h.rt.SubscribeSession(ctx, request)
	for err == nil && sub.Restoring {
		// 恢复订阅只用于等待。Runtime 写入完整历史后关闭它，再登记接收本轮事件的订阅。
		for range sub.Events {
		}
		if reason := sub.GetCloseReason(); !errors.Is(reason, runtime.ErrSessionHistoryRestored) {
			return "", reason
		}
		sub, err = h.rt.SubscribeSession(ctx, request)
	}
	if err != nil {
		return "", worldTargetError(err)
	}
	// 2. 向订阅的 Session 提交输入，接管已有对话时以对端 Agent 身份投递。
	input := worldInput(id, req.Message.MessageID, req.Message.Body)
	input.SessionID = sessionID
	if options := req.RunOptions; options != nil {
		input.Mode = session.SessionInputMode(cmp.Or(options.Mode, string(session.SessionInputModeNormal)))
		if !req.OpenedSession.NewConversation {
			input.Model, input.ReasoningEffort = options.Model, options.ReasoningEffort
		}
	}
	if req.PreserveTitle || input.Mode == session.SessionInputModeSteer {
		input.From = &defs.Address{Kind: defs.IdentityAgent, ID: req.Message.PeerAddr}
	}
	itemID, err := h.rt.SubmitInput(ctx, input)
	if err != nil {
		return "", worldTargetError(err)
	}
	// 3. 提交输入后对话已写入共享库，通知客户端刷新。
	onSubmitted()
	// 4. 按输入 Item 关联对应轮次，只提取最终模型调用的文本输出。
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case event, ok := <-sub.Events:
			if !ok {
				return "", errors.New("world conversation subscription closed")
			}
			sessionEvent, ok := event.(*conversation.ConversationSessionEvent)
			if !ok {
				continue
			}
			finished, ok := sessionEvent.Event.(*session.SessionTurnFinished)
			if !ok || !slices.ContainsFunc(finished.InputItems, func(input *defs.Item) bool { return input.ID == itemID }) {
				continue
			}
			if finished.Err != nil {
				return "", finished.Err
			}
			if finished.Status != defs.TurnStatusCompleted {
				return "", fmt.Errorf("world turn finished with status %q", finished.Status)
			}
			if finished.FinalModelCallID == "" {
				return "", nil
			}
			var reply strings.Builder
			for _, item := range finished.Outputs {
				if item.Kind == defs.ItemMessage && item.ModelCallID == finished.FinalModelCallID {
					reply.WriteString(messageText(item))
				}
			}
			return reply.String(), nil
		}
	}
}

func (h *runtimeHost) NotifyOutbound(ctx context.Context, msg WorldMessage) error {
	// 1. 打开来源对话，用消息 ID 去重并以对端 Agent 身份提交回信。
	id := defs.ConversationID(msg.ConversationID)
	if _, err := h.rt.OpenConversation(ctx, &runtime.OpenConversationRequest{ConversationID: id}); err != nil {
		return err
	}
	input := worldInput(id, msg.MessageID, "[回信] "+msg.PeerAddr+"\n"+cmp.Or(msg.ErrorText, msg.ReplyBody))
	input.From = &defs.Address{Kind: defs.IdentityAgent, ID: msg.PeerAddr}
	input.Mode = session.SessionInputModeSteer
	input.SessionID = defs.SessionID(msg.SourceSessionID)
	_, err := h.rt.SubmitInput(ctx, input)

	// 2. 原 Session 已不存在时，沿用同一输入 ID 交给根 Session。
	if input.SessionID != "" && errors.Is(err, runtime.ErrSessionNotFound) {
		input.SessionID = ""
		_, err = h.rt.SubmitInput(ctx, input)
	}
	return err
}

func (h *runtimeHost) InspectNode(ctx context.Context, req InspectNodeRequest) (InspectNodeResult, error) {
	// 1. 读取公开的 Agent、模型目录和本地 Executor 默认目录。
	var result InspectNodeResult
	var err error
	result.Agents, err = h.rt.ListAgents(ctx)
	if err != nil {
		return result, err
	}
	models, err := h.rt.ListModels(ctx, &runtime.ListModelsRequest{AgentName: req.AgentName, Cwd: req.Cwd})
	if err != nil {
		return result, err
	}
	result.Models, result.AgentDefaultModel = models.Models, models.AgentDefaultModel
	executors, err := h.rt.ListExecutors(ctx)
	if err != nil {
		return result, err
	}
	for _, details := range executors {
		if details.ID == defs.LocalExecutorID {
			result.DefaultCwd = details.WorkspaceDirectory
			break
		}
	}

	// 2. 按目录和标题查本地对话，标记其中正在执行 Turn 的对话。
	list := &dao.ListConversationsRequest{
		Source: "local", SearchTerm: req.Search, Limit: min(cmp.Or(req.Limit, 20), 100),
		Order: storage.Order{By: storage.OrderByUpdatedAt, Direction: storage.DirectionDesc},
	}
	if req.Limit < 0 {
		return result, &worldError{"invalid_arguments", "limit must be positive"}
	}
	if req.Cwd != "" {
		list.Directories = []string{req.Cwd}
	}
	page, err := h.rt.ListConversations(ctx, list)
	if err != nil {
		return result, err
	}
	result.Conversations = make([]RemoteConversationSummary, 0, len(page.Items))
	if len(page.Items) == 0 {
		return result, nil
	}
	runningCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	running, err := h.rt.SubscribeRunningConversations(runningCtx)
	if err != nil {
		return result, err
	}
	for _, entry := range page.Items {
		conv := entry.Conversation
		result.Conversations = append(result.Conversations, RemoteConversationSummary{
			ConversationID: conv.ID, RootSessionID: conv.RootSessionID, Title: conv.Title,
			Cwd: conv.ExecutorSettings.GetConversationDirectory(), UpdatedAt: conv.UpdatedAt,
			Running: slices.Contains(running.Initial.ConversationIDs, conv.ID),
		})
	}
	return result, nil
}

func (h *runtimeHost) ReadConversation(ctx context.Context, req ReadConversationRequest) (ReadConversationResult, error) {
	// 1. 读取目标 Session 的最新一页日志，并将页内顺序改回时间正序。
	if req.ConversationID == "" {
		return ReadConversationResult{}, errWorldTargetNotFound
	}
	if req.Limit < 0 {
		return ReadConversationResult{}, &worldError{"invalid_arguments", "limit must be positive"}
	}
	record, err := h.rt.GetConversation(ctx, &runtime.GetConversationRequest{ConversationID: req.ConversationID})
	if err != nil {
		return ReadConversationResult{}, worldTargetError(err)
	}
	sessionID := cmp.Or(req.SessionID, record.RootSessionID)
	page, err := h.rt.ListItems(ctx, &runtime.ListItemsRequest{
		ConversationID: record.ID, SessionID: sessionID, Order: storage.DirectionDesc,
		Cursor: storage.Ordinal(req.Cursor), Limit: min(cmp.Or(req.Limit, 20), 100),
	})
	if err != nil {
		return ReadConversationResult{}, worldTargetError(err)
	}
	slices.Reverse(page.Items)
	result := ReadConversationResult{
		ConversationID: record.ID, SessionID: sessionID, Title: record.Title,
		Cwd: record.ExecutorSettings.GetConversationDirectory(), NextCursor: uint64(page.Next),
		Items: append([]dao.LoggedItem{}, page.Items...), Sessions: []RemoteSessionSummary{},
	}

	// 2. 对已打开的对话读取活动状态；未打开的对话直接读保存的 Session。
	isOpen, err := h.rt.IsConversationOpen(ctx, &runtime.GetConversationRequest{ConversationID: record.ID})
	if err != nil {
		return ReadConversationResult{}, err
	}
	if isOpen {
		conv, err := h.rt.GetCollaborationConversation(ctx, record.ID)
		if err != nil {
			return ReadConversationResult{}, worldTargetError(err)
		}
		sessions, err := conv.ListSessionInfos(ctx)
		if err != nil {
			return ReadConversationResult{}, err
		}
		for _, info := range sessions {
			result.Sessions = append(result.Sessions, remoteSessionSummary(info.Session, info.Status.ActiveTurnID != ""))
		}
		return result, nil
	}
	list := &dao.ListSessionsRequest{ConversationID: record.ID, Limit: 100}
	for {
		sessions, err := h.rt.ListSessions(ctx, list)
		if err != nil {
			return ReadConversationResult{}, err
		}
		for _, record := range sessions.Items {
			result.Sessions = append(result.Sessions, remoteSessionSummary(record, false))
		}
		if sessions.Next == (dao.RecordCursor[defs.SessionID]{}) {
			return result, nil
		}
		list.Cursor = sessions.Next
	}
}

func (h *runtimeHost) InterruptSession(ctx context.Context, req InterruptSessionRequest) (InterruptSessionResult, error) {
	// 1. 校验目标 Session 属于指定对话。
	if req.ConversationID == "" {
		return InterruptSessionResult{}, errWorldTargetNotFound
	}
	record, err := h.rt.GetConversation(ctx, &runtime.GetConversationRequest{ConversationID: req.ConversationID})
	if err != nil {
		return InterruptSessionResult{}, worldTargetError(err)
	}
	sessionID := cmp.Or(req.SessionID, record.RootSessionID)
	if _, err := h.rt.GetSession(ctx, record.ID, sessionID); err != nil {
		return InterruptSessionResult{}, worldTargetError(err)
	}
	result := InterruptSessionResult{ConversationID: record.ID, SessionID: sessionID, Status: "no_active_turn"}
	isOpen, err := h.rt.IsConversationOpen(ctx, &runtime.GetConversationRequest{ConversationID: record.ID})
	if err != nil || !isOpen {
		return result, err
	}

	// 2. 只中断指定 Session，空闲时返回无活动 Turn。
	conv, err := h.rt.GetCollaborationConversation(ctx, record.ID)
	if err != nil {
		return InterruptSessionResult{}, worldTargetError(err)
	}
	turnID, err := conv.StopAgent(ctx, "", sessionID)
	if err != nil {
		return InterruptSessionResult{}, worldTargetError(err)
	}
	if turnID != "" {
		result.TurnID, result.Status = turnID, "cancel_requested"
	}
	return result, nil
}
