package acp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/agent/agent_context"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/externalagent"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/VaalaCat/openvaala/pkg/workspace"

	sdk "github.com/coder/acp-go-sdk"
)

type acpAgentSession struct {
	command    defs.ACPCommand
	openReq    externalagent.ExternalSessionOpenRequest
	ctx        context.Context
	events     chan<- externalagent.ExternalSessionEvent
	connection *acpConnection
	tasks      sync.WaitGroup
	// protocolMu 串行转换 SDK 通知和 RPC 结果；阻塞的 SDK 调用都在锁外执行。
	protocolMu       sync.Mutex
	sessionID        sdk.SessionId
	modes            *sdk.SessionModeState
	config           []sdk.SessionConfigOption
	commands         []defs.ExternalCommand
	replaying        bool
	closing          bool
	turnID           defs.TurnID
	turnAsyncTaskID  string
	itemIndex        int
	chunk            *protocolChunk
	toolCalls        map[sdk.ToolCallId]*protocolToolCall
	replayToolID     sdk.ToolCallId
	replayToolStatus sdk.ToolCallStatus
	measurement      *agent_context.ContextMeasurement
	preview          externalagent.ExternalSessionPreview
	previewHasUser   bool
}

// Run 与原生 Run 一样等到取消或进程退出，SDK 的轮次任务和 stdio 在本次调用内收尾。
func (s *acpAgentSession) Run(ctx context.Context, events chan<- externalagent.ExternalSessionEvent) error {
	if events == nil {
		return errors.New("ACP session requires events")
	}
	req := s.openReq
	ctx, cancel := context.WithCancel(ctx)
	s.ctx, s.events = ctx, events
	defer func() {
		cancel()
		s.protocolMu.Lock()
		s.closing = true
		s.protocolMu.Unlock()
		if s.connection != nil {
			s.connection.close()
		}
		s.tasks.Wait()
	}()
	if b := req.Binding; b != nil {
		s.replaying = true
		s.sessionID = sdk.SessionId(b.SessionID)
		req.Cwd, req.ExecutorID = b.Cwd, b.ExecutorID
	}
	conn, err := s.startACPConnection(ctx, req.Workspace, req.Cwd, req.LaunchEnv)
	if err != nil {
		return err
	}
	s.connection = conn
	servers, names, err := mcpServers(req, conn.capabilities.McpCapabilities.Http)
	if err != nil {
		return err
	}
	var selections []defs.ExternalOptionSelection
	if s.replaying {
		if !conn.capabilities.LoadSession {
			return errors.New("external agent does not support session loading")
		}
		load, err := mergeParamOverwrite(sdk.LoadSessionRequest{Cwd: req.Cwd, SessionId: s.sessionID, McpServers: servers}, sdk.AgentMethodSessionLoad, s.getParamOverwrites()...)
		if err != nil {
			return err
		}
		res, err := conn.client.LoadSession(ctx, load)
		if err != nil {
			return rpcError(err)
		}
		s.setSessionResponse(sdk.SessionId(req.Binding.SessionID), res.Modes, res.ConfigOptions)
		selections = req.Binding.OptionSelections
		s.restoreOptionSelections(ctx, selections)
	} else {
		create, err := mergeParamOverwrite(sdk.NewSessionRequest{Cwd: req.Cwd, McpServers: servers}, sdk.AgentMethodSessionNew, s.getParamOverwrites()...)
		if err != nil {
			return err
		}
		res, err := conn.client.NewSession(ctx, create)
		if err != nil {
			return rpcError(err)
		}
		if res.SessionId == "" {
			return errors.New("external agent returned an empty sessionId")
		}
		s.setSessionResponse(res.SessionId, res.Modes, res.ConfigOptions)
		for _, sel := range req.InitialOptions {
			accepted, err := s.SetOption(ctx, sel)
			if err != nil {
				return err
			}
			selections = externalagent.UpsertOptionSelection(selections, accepted)
		}
	}
	s.protocolMu.Lock()
	s.flushChunk(defs.ReasoningCompleted)
	s.flushReplayTool()
	s.replaying = false
	binding := defs.ExternalSession{
		AgentType:        defs.AgentTypeACP,
		ExecutorID:       req.ExecutorID,
		Cwd:              req.Cwd,
		SessionID:        string(s.sessionID),
		OptionSelections: selections,
	}
	if req.Binding != nil {
		binding.Metadata = req.Binding.Metadata
	}
	s.emit(&externalagent.ExternalSessionReadyEvent{
		Binding: binding, Options: externalOptions(s.modes, s.config), Commands: s.commands, MCPServers: names,
		Capabilities: defs.ExternalCapabilities{SupportsEphemeralSession: len(s.command.EphemeralParamOverwrite) > 0},
	})
	s.protocolMu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-conn.exited:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return conn.exitErr
	case <-conn.client.Done():
		if ctx.Err() != nil {
			return ctx.Err()
		}
		select {
		case <-conn.exited:
			return conn.exitErr
		default:
			return errors.New("ACP connection closed")
		}
	}
}

func (s *acpAgentSession) setSessionResponse(id sdk.SessionId, modes *sdk.SessionModeState, options []sdk.SessionConfigOption) {
	s.protocolMu.Lock()
	defer s.protocolMu.Unlock()
	s.sessionID = id
	if modes != nil {
		s.modes = modes
	}
	if options != nil {
		s.config = options
	}
}

// StartTurn 与原生 HandleInput 分工不同，这里收到整批输入后启动一次 Prompt，异步报告终态。
func (s *acpAgentSession) StartTurn(ctx context.Context, id defs.TurnID, items []*defs.Item) error {
	blocks, err := s.promptBlocks(ctx, items)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.protocolMu.Lock()
	if s.closing || s.ctx.Err() != nil {
		s.protocolMu.Unlock()
		return errors.New("ACP session stopped")
	}
	if id == "" || s.turnID != "" && s.turnAsyncTaskID == "" {
		s.protocolMu.Unlock()
		return errors.New("invalid or active ACP turn")
	}
	req, err := mergeParamOverwrite(sdk.PromptRequest{SessionId: s.sessionID, Prompt: blocks}, sdk.AgentMethodSessionPrompt, s.getParamOverwrites()...)
	if err != nil {
		s.protocolMu.Unlock()
		return err
	}
	s.resetTurnOutput(id)
	s.turnAsyncTaskID = ""
	promptRPC := &acpPromptRPC{
		written: make(chan struct{}),
		handled: make(chan struct{}),
	}
	s.connection.prompt.Store(promptRPC)
	deliveryError := make(chan error, 1)
	s.tasks.Go(func() {
		defer close(promptRPC.handled)
		res, err := s.connection.client.Prompt(s.ctx, req)
		s.protocolMu.Lock()
		defer s.protocolMu.Unlock()
		defer func() { s.turnID = "" }()
		select {
		case <-promptRPC.written:
		default:
			deliveryError <- rpcError(err)
			return
		}
		if s.ctx.Err() != nil || s.closing {
			return
		}
		select {
		case <-s.connection.client.Done():
			return
		case <-s.connection.exited:
			return
		default:
		}
		end := &externalagent.ExternalTurnFinishedEvent{TurnID: id, Status: defs.TurnStatusCompleted}
		switch {
		case err != nil:
			end.Status, end.Err = defs.TurnStatusFailed, rpcError(err)
		case res.StopReason == sdk.StopReasonCancelled:
			end.Status = defs.TurnStatusInterrupted
		case res.StopReason != sdk.StopReasonEndTurn:
			telemetry.GetLogger(s.ctx).Info("ACP prompt stopped", "reason", res.StopReason)
		}
		status := defs.ReasoningCompleted
		if end.Status != defs.TurnStatusCompleted {
			status = defs.ReasoningInterrupted
		}
		s.flushChunk(status)
		if u := res.Usage; u != nil {
			end.Usage = &defs.TokenUsage{Input: u.InputTokens, Output: u.OutputTokens, CacheRead: ptrValue(u.CachedReadTokens), CacheWrite: ptrValue(u.CachedWriteTokens), Reasoning: ptrValue(u.ThoughtTokens)}
		}
		if s.measurement != nil {
			s.emit(&externalagent.ExternalAgentStreamEvent{TurnID: id, Event: &agent.AgentEvent{Type: agent.AgentEventContextMeasured, Measurement: s.measurement}})
		}
		s.emit(end)
	})
	s.protocolMu.Unlock()
	select {
	case <-promptRPC.written:
		return nil
	case err := <-deliveryError:
		return err
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

// SteerInput 对应原生轮中补充。ACP 没有该协议方法，由包装层选择中断或排队。
func (s *acpAgentSession) SteerInput(context.Context, defs.TurnID, []*defs.Item) error {
	return errors.New("ACP does not support steering")
}

// InterruptTurn 对应原生中断请求，只发送 Cancel，轮次结束由 Prompt 返回确认。
func (s *acpAgentSession) InterruptTurn(ctx context.Context) error {
	cancel, err := mergeParamOverwrite(sdk.CancelNotification{SessionId: s.sessionID}, sdk.AgentMethodSessionCancel, s.getParamOverwrites()...)
	if err != nil {
		return err
	}
	return s.connection.client.Cancel(ctx, cancel)
}

// restoreOptionSelections 先恢复模型，再按每次设置后更新的目录恢复其余选项。
func (s *acpAgentSession) restoreOptionSelections(ctx context.Context, selections []defs.ExternalOptionSelection) {
	if len(selections) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	s.protocolMu.Lock()
	model := externalOptions(s.modes, s.config).Model
	s.protocolMu.Unlock()
	for _, modelFirst := range []bool{true, false} {
		for _, selection := range selections {
			isModel := model != nil && model.Kind == selection.Kind && model.ID == selection.ID
			if isModel != modelFirst {
				continue
			}
			s.protocolMu.Lock()
			options := externalOptions(s.modes, s.config)
			s.protocolMu.Unlock()
			if !hasOptionSelection(options, selection) {
				continue
			}
			if _, err := s.SetOption(ctx, selection); err != nil {
				telemetry.GetLogger(ctx).Warn("restore ACP session option failed", "kind", selection.Kind, "id", selection.ID, "error", err)
				if ctx.Err() != nil {
					return
				}
			}
		}
	}
}

// SetOption 修改模型、模式或配置项；通知可能早于 RPC 应答。
func (s *acpAgentSession) SetOption(ctx context.Context, sel defs.ExternalOptionSelection) (defs.ExternalOptionSelection, error) {
	var rejected defs.ExternalOptionSelection
	s.protocolMu.Lock()
	id := s.sessionID
	options := externalOptions(s.modes, s.config)
	switch sel.Kind {
	case "mode":
		if options.Mode != nil {
			sel.Kind, sel.ID = options.Mode.Kind, options.Mode.ID
		}
	case "model":
		if options.Model == nil {
			s.protocolMu.Unlock()
			return rejected, errors.New("ACP model option unavailable")
		}
		sel.Kind, sel.ID = options.Model.Kind, options.Model.ID
	}
	boolean := slices.ContainsFunc(s.config, func(o sdk.SessionConfigOption) bool { return o.Boolean != nil && string(o.Boolean.Id) == sel.ID })
	s.protocolMu.Unlock()
	if sel.Kind == "mode" {
		req, err := mergeParamOverwrite(sdk.SetSessionModeRequest{SessionId: id, ModeId: sdk.SessionModeId(sel.Value)}, sdk.AgentMethodSessionSetMode, s.getParamOverwrites()...)
		if err != nil {
			return rejected, err
		}
		_, err = s.connection.client.SetSessionMode(ctx, req)
		if err != nil {
			return rejected, rpcError(err)
		}
		s.protocolMu.Lock()
		defer s.protocolMu.Unlock()
		s.updateMode(req.ModeId)
		return sel, nil
	}
	if sel.ID == "" || sel.Kind != "config" {
		return rejected, errors.New("invalid ACP option")
	}
	var req sdk.SetSessionConfigOptionRequest
	if boolean {
		v, err := strconv.ParseBool(sel.Value)
		if err != nil {
			return rejected, err
		}
		req.Boolean = &sdk.SetSessionConfigOptionBoolean{Type: "boolean", SessionId: id, ConfigId: sdk.SessionConfigId(sel.ID), Value: v}
	} else {
		req.ValueId = &sdk.SetSessionConfigOptionValueId{SessionId: id, ConfigId: sdk.SessionConfigId(sel.ID), Value: sdk.SessionConfigValueId(sel.Value)}
	}
	req, err := mergeParamOverwrite(req, sdk.AgentMethodSessionSetConfigOption, s.getParamOverwrites()...)
	if err != nil {
		return rejected, err
	}
	res, err := s.connection.client.SetSessionConfigOption(ctx, req)
	if err != nil {
		return rejected, rpcError(err)
	}
	s.protocolMu.Lock()
	defer s.protocolMu.Unlock()
	s.config = res.ConfigOptions
	s.emit(&externalagent.ExternalOptionsUpdatedEvent{Options: externalOptions(s.modes, s.config)})
	return sel, nil
}

func (s *acpAgentSession) updateMode(id sdk.SessionModeId) {
	if s.modes == nil {
		s.modes = &sdk.SessionModeState{}
	}
	if s.modes.CurrentModeId == id {
		return
	}
	s.modes.CurrentModeId = id
	s.emit(&externalagent.ExternalOptionsUpdatedEvent{Options: externalOptions(s.modes, s.config)})
}

func (s *acpAgentSession) emit(event externalagent.ExternalSessionEvent) {
	if s.events == nil {
		return
	}
	select {
	case s.events <- event:
	case <-s.ctx.Done():
	}
}

// SessionUpdate 将 SDK 的有序通知转成宿主事件。回放用户消息先合并协议分片。
func (s *acpAgentSession) SessionUpdate(ctx context.Context, n sdk.SessionNotification) error {
	s.protocolMu.Lock()
	defer s.protocolMu.Unlock()
	if s.closing || s.sessionID != "" && s.sessionID != n.SessionId {
		return nil
	}
	u := n.Update
	if s.replayToolID != "" && (u.ToolCallUpdate == nil || u.ToolCallUpdate.ToolCallId != s.replayToolID) {
		s.flushReplayTool()
	}
	switch {
	case u.AvailableCommandsUpdate != nil && u.AvailableCommandsUpdate.SessionUpdate == "available_commands_update":
		var commands []defs.ExternalCommand
		for _, c := range u.AvailableCommandsUpdate.AvailableCommands {
			command := defs.ExternalCommand{Name: c.Name, Description: c.Description}
			if c.Input != nil && c.Input.Unstructured != nil {
				command.InputHint = c.Input.Unstructured.Hint
			}
			commands = append(commands, command)
		}
		s.commands = commands
		s.emit(&externalagent.ExternalCommandsUpdatedEvent{Commands: commands})
	case u.CurrentModeUpdate != nil && u.CurrentModeUpdate.SessionUpdate == "current_mode_update":
		s.updateMode(u.CurrentModeUpdate.CurrentModeId)
	case u.ConfigOptionUpdate != nil && u.ConfigOptionUpdate.SessionUpdate == "config_option_update":
		s.config = u.ConfigOptionUpdate.ConfigOptions
		s.emit(&externalagent.ExternalOptionsUpdatedEvent{Options: externalOptions(s.modes, s.config)})
	case u.UsageUpdate != nil && u.UsageUpdate.SessionUpdate == "usage_update":
		s.measurement = &agent_context.ContextMeasurement{IsUsageBased: true, RequestTokens: u.UsageUpdate.Used, Window: u.UsageUpdate.Size}
	case u.UserMessageChunk != nil && u.UserMessageChunk.SessionUpdate == "user_message_chunk" && s.replaying:
		s.handleChunk("user", ptrValue(u.UserMessageChunk.MessageId), u.UserMessageChunk.Content)
	case u.AgentMessageChunk != nil && u.AgentMessageChunk.SessionUpdate == "agent_message_chunk":
		s.handleChunk("assistant", ptrValue(u.AgentMessageChunk.MessageId), u.AgentMessageChunk.Content)
	case u.AgentThoughtChunk != nil && u.AgentThoughtChunk.SessionUpdate == "agent_thought_chunk":
		s.handleChunk("thought", ptrValue(u.AgentThoughtChunk.MessageId), u.AgentThoughtChunk.Content)
	case u.ToolCall != nil && u.ToolCall.SessionUpdate == "tool_call":
		c := u.ToolCall
		status := c.Status
		if s.replaying && c.ToolCallId != "" && (status == sdk.ToolCallStatusCompleted || status == sdk.ToolCallStatusFailed) {
			s.replayToolID, s.replayToolStatus = c.ToolCallId, status
			status = sdk.ToolCallStatusInProgress
		}
		s.handleTool(c.ToolCallId, c.Title, c.Kind, c.Meta, c.RawInput, c.RawOutput, c.Content, status)
	case u.ToolCallUpdate != nil && u.ToolCallUpdate.SessionUpdate == "tool_call_update":
		c := u.ToolCallUpdate
		status := ptrValue(c.Status)
		if s.replayToolID != "" && s.replayToolID == c.ToolCallId {
			status = s.replayToolStatus
			s.replayToolID = ""
		}
		s.handleTool(c.ToolCallId, ptrValue(c.Title), ptrValue(c.Kind), c.Meta, c.RawInput, c.RawOutput, c.Content, status)
	default:
		telemetry.GetLogger(s.ctx).Debug("ignoring ACP session update", "session_id", n.SessionId)
	}
	return nil
}

// handleAsyncTaskUpdate 开始或结束由 ACP 后端发起的 Turn。
func (s *acpAgentSession) handleAsyncTaskUpdate(sessionID sdk.SessionId, update asyncTaskUpdate) {
	s.protocolMu.Lock()
	defer s.protocolMu.Unlock()
	if s.closing || s.replaying || s.sessionID != sessionID || update.AsyncTaskID == "" {
		return
	}

	// 1. 空闲时给后端自主开的轮分配宿主 Turn ID。
	if update.SessionUpdate == "async_task_spawned" {
		if update.TaskType == "turn" && s.turnID == "" {
			s.resetTurnOutput(defs.NewTurnID())
			s.turnAsyncTaskID = update.AsyncTaskID
			s.emit(&externalagent.ExternalTurnStartedEvent{TurnID: s.turnID})
		}
		return
	}

	// 2. 交付该轮剩余输出和终态。
	if update.AsyncTaskID != s.turnAsyncTaskID {
		return
	}
	end := &externalagent.ExternalTurnFinishedEvent{TurnID: s.turnID}
	switch update.State {
	case "completed":
		end.Status = defs.TurnStatusCompleted
	case "failed":
		end.Status = defs.TurnStatusFailed
	case "cancelled", "stopped":
		end.Status = defs.TurnStatusInterrupted
	default:
		return
	}
	reasoningStatus := defs.ReasoningCompleted
	if end.Status != defs.TurnStatusCompleted {
		reasoningStatus = defs.ReasoningInterrupted
	}
	s.flushChunk(reasoningStatus)
	s.turnID, s.turnAsyncTaskID = "", ""
	s.emit(end)
}

// resetTurnOutput 初始化新轮的输出位置和工具调用。
func (s *acpAgentSession) resetTurnOutput(id defs.TurnID) {
	// 1. 清空上一轮的输出草稿和用量。
	s.turnID, s.itemIndex, s.chunk = id, 0, nil
	s.toolCalls, s.measurement = nil, nil
}

// handleChunk 按角色和消息 ID 划分协议消息，实时文字沿用原生增量。
func (s *acpAgentSession) handleChunk(role, id string, content sdk.ContentBlock) {
	if !s.replaying && s.turnID == "" {
		return
	}
	if s.chunk != nil && (s.chunk.role != role || s.chunk.id != id) {
		s.flushChunk(defs.ReasoningCompleted)
	}
	if s.chunk == nil {
		item := &defs.Item{ID: defs.NewItemID()}
		switch role {
		case "thought":
			item.Kind = defs.ItemReasoning
			item.Reasoning = &defs.Reasoning{}
		default:
			from := defs.IdentityAgent
			if role == "user" {
				from = defs.IdentityUser
			}
			item.Kind = defs.ItemMessage
			item.Message = &defs.Message{From: &defs.Address{Kind: from}}
			if role != "user" {
				item.Message.Content = []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{}}}
			}
		}
		s.chunk = &protocolChunk{role: role, id: id, index: s.itemIndex, item: item}
		s.itemIndex++
		if role != "user" {
			s.stream(agent.AgentEventItemStarted, s.chunk.index, item.Clone(), nil)
		}
	}
	chunk := s.chunk
	if role == "user" {
		chunk.userBlocks = append(chunk.userBlocks, content)
		return
	}
	if b := content.Text; b != nil {
		delta := &agent.AgentItemDelta{Text: b.Text}
		if role == "thought" {
			delta = &agent.AgentItemDelta{ReasoningContent: []string{b.Text}}
		}

		agent.ApplyItemDelta(chunk.item, delta)
		s.stream(agent.AgentEventItemDelta, chunk.index, nil, delta)
	} else if b := content.Image; b != nil && role != "thought" {

		chunk.item.Message.Content = append(chunk.item.Message.Content, &defs.Content{Kind: defs.ContentImage, Image: &defs.ImageContent{DataURL: "data:" + b.MimeType + ";base64," + b.Data}})
	}
}

func (s *acpAgentSession) flushChunk(status defs.ReasoningStatus) {
	c := s.chunk
	if c == nil {
		return
	}
	s.chunk = nil
	// 1. 还原用户输入里的正文、协作来信和系统提示。
	if c.role == "user" {
		parts, resourceTexts := collectReplayUserBlocks(c.userBlocks)
		if len(parts) == 0 {
			return
		}
		change, parts := parseAgentHandoff(parts)
		parts = restoreUserContent(parts)
		if len(parts) == 0 {
			return
		}
		items := restoreReplayInputs(parts, resourceTexts)
		if change != nil && s.events != nil {
			items = append([]*defs.Item{{Kind: defs.ItemAgentChange, AgentChange: change}}, items...)
		}
		for i, item := range items {
			if s.events == nil {
				if item.Message == nil || item.Message.From.Kind != defs.IdentityUser {
					continue
				}
				var words []string
				for _, part := range item.Message.Content {
					if part.Text != nil {
						words = append(words, part.Text.Text)
					}
				}
				text := strings.Join(words, "\n")
				if !s.previewHasUser {
					s.preview.FirstUserMessage, s.previewHasUser = text, true
				}
				s.preview.LastUserMessage = text
				continue
			}
			index := c.index
			item.ID = c.item.ID
			if i > 0 {
				index, item.ID = s.itemIndex, defs.NewItemID()
				s.itemIndex++
			}
			s.stream(agent.AgentEventItemCompleted, index, item, nil)
		}
		return
	}
	// 2. 完成回复或推理草稿。
	kind := agent.AgentEventItemCompleted
	if c.item.Reasoning != nil {
		c.item.Reasoning.Status = status
		if status == defs.ReasoningInterrupted {
			kind = agent.AgentEventItemInterrupted
		}
	}
	s.stream(kind, c.index, c.item, nil)
}

// flushReplayTool 发布没有后续更新的回放工具结果。
func (s *acpAgentSession) flushReplayTool() {
	if id := s.replayToolID; id != "" {
		s.replayToolID = ""
		s.handleTool(id, "", "", nil, nil, nil, nil, s.replayToolStatus)
	}
}

func (s *acpAgentSession) stream(kind agent.AgentEventType, index int, item *defs.Item, delta *agent.AgentItemDelta) {
	s.emit(&externalagent.ExternalAgentStreamEvent{TurnID: s.turnID, Replaying: s.replaying, Event: &agent.AgentEvent{Type: kind, ItemIndex: index, Item: item, Delta: delta}})
}

// handleTool 合并一次工具调用的 ACP 通知，发布调用卡片和最终结果。
func (s *acpAgentSession) handleTool(id sdk.ToolCallId, title string, kind sdk.ToolKind, meta map[string]any, input, output any, content []sdk.ToolCallContent, status sdk.ToolCallStatus) {
	// 1. 按调用 ID 累积工具身份、参数和结果。
	if id == "" || !s.replaying && s.turnID == "" {
		return
	}
	s.flushChunk(defs.ReasoningCompleted)
	if s.toolCalls == nil {
		s.toolCalls = make(map[sdk.ToolCallId]*protocolToolCall)
	}
	call := s.toolCalls[id]
	isNewCall := call == nil
	if isNewCall {
		call = &protocolToolCall{index: s.itemIndex, item: &defs.Item{ID: defs.NewItemID(), Kind: defs.ItemToolCall, ToolCall: &defs.ToolCall{CallID: string(id)}}}
		s.itemIndex++
		s.toolCalls[id] = call
	}
	claudeCode, isClaude := meta["claudeCode"].(map[string]any)
	callWasPublished := call.item.ToolCall.Status == defs.ToolCallReady
	if !callWasPublished {
		call.isClaude = call.isClaude || isClaude
		if title != "" {
			call.title = title
		}
		if kind != "" {
			call.kind = kind
		}
		if name, _ := claudeCode["toolName"].(string); name != "" {
			call.name = name
		}
		if input != nil {
			call.input = input
		}
	}
	if output != nil {
		call.rawOutput = output
	}
	if content != nil {
		call.content = content
	}
	for _, key := range []string{"terminal_output", "terminal_output_delta"} {
		chunk, _ := meta[key].(map[string]any)
		if data, _ := chunk["data"].(string); data != "" {
			call.terminalOutput += data
			break
		}
	}
	// 2. 发布草稿；参数到齐或已结束时，发布一次完整调用。
	isFinished := status == sdk.ToolCallStatusCompleted || status == sdk.ToolCallStatusFailed
	publishCall := !callWasPublished &&
		(isFinished || !s.replaying && (call.isClaude && input != nil || !call.isClaude && status == sdk.ToolCallStatusInProgress))
	if isNewCall || publishCall {
		var arguments any
		call.item.ToolCall.Name, arguments, call.convertResult = normalizeACPToolCall(call)
		if arguments != nil {
			raw, _ := json.Marshal(arguments)
			call.item.ToolCall.Arguments = string(raw)
		}
	}
	if isNewCall {
		s.stream(agent.AgentEventItemStarted, call.index, call.item.Clone(), nil)
	}
	if publishCall {
		call.item.ToolCall.Status = defs.ToolCallReady
		s.stream(agent.AgentEventItemCompleted, call.index, call.item, nil)
	}
	if !isFinished {
		return
	}

	// 3. 按已发布调用的格式转换结果。
	delete(s.toolCalls, id)
	if call.rawOutput == nil && call.terminalOutput != "" {
		call.rawOutput = call.terminalOutput
	}
	images := takeACPToolResultImages(call)
	raw, _ := json.Marshal(normalizeACPToolResult(call, status, images))
	if tool := call.item.ToolCall; tool.Name == "read_file" && len(images) > 0 {
		var arguments struct{ Path string }
		_ = json.Unmarshal([]byte(tool.Arguments), &arguments)
		for _, image := range images {
			image.Alt = arguments.Path
		}
	}
	result := &defs.ToolResult{CallID: string(id), Content: raw, Images: images}
	if status == sdk.ToolCallStatusFailed {
		result.Error = &defs.ToolError{Message: "ACP tool call failed"}
	}
	s.stream(agent.AgentEventItemCompleted, s.itemIndex, &defs.Item{ID: defs.NewItemID(), Kind: defs.ItemToolResult, ToolResult: result}, nil)
	s.itemIndex++
}

func (s *acpAgentSession) promptBlocks(ctx context.Context, items []*defs.Item) ([]sdk.ContentBlock, error) {
	var contents []*defs.Content
	for _, item := range items {
		if item == nil || item.Message == nil {
			return nil, errors.New("external prompt requires a message")
		}
		contents = append(contents, item.Message.Content...)
	}
	var blocks []sdk.ContentBlock
	imageNames := map[int]string{}
	for i, c := range contents {
		if err := c.Validate(); err != nil {
			return nil, err
		}
		if c.Kind == defs.ContentText {
			text := c.Text.Text
			if i != 0 {
				text = "\n\n" + text
			}
			blocks = append(blocks, sdk.TextBlock(text))
			continue
		}
		if c.Kind == defs.ContentReference {
			if s.connection.capabilities.PromptCapabilities.EmbeddedContext {
				blocks = append(blocks, c.Reference.ToACP()...)
			} else {
				blocks = append(blocks, sdk.TextBlock(c.Reference.ToText()))
			}
			continue
		}
		if c.Kind == defs.ContentFile {
			blocks = append(blocks, attachmentBlock(*c.File))
			continue
		}
		mime, data, ok := c.Image.GetDataURLParts()
		if !ok {
			return nil, errors.New("expected inline image data URL")
		}
		raw, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			return nil, fmt.Errorf("decode image: %w", err)
		}
		if s.connection.capabilities.PromptCapabilities.Image && len(raw) <= 5<<20 {
			imageNames[len(blocks)] = c.Image.Alt
			blocks = append(blocks, sdk.ImageBlock(data, mime))
		} else {
			file, err := s.saveImage(ctx, c.Image.Alt, mime, raw)
			if err != nil {
				return nil, err
			}
			blocks = append(blocks, attachmentBlock(file))
		}
	}
	if len(blocks) == 0 {
		return nil, errors.New("empty ACP prompt")
	}
	// SDK 使用 uint64 请求 ID。按最长 ID 预留完整信封和换行，正文、转义、附件和提示都计入预算。
	empty, err := json.Marshal(sdk.PromptRequest{SessionId: s.sessionID, Prompt: []sdk.ContentBlock{}})
	if err != nil {
		return nil, err
	}
	const envelope = `{"jsonrpc":"2.0","id":18446744073709551615,"method":"session/prompt","params":}` + "\n"
	size := len(envelope) + len(empty) + len(blocks) - 1 // 数组中相邻块的逗号
	blockBytes := make([]int, len(blocks))
	for i, block := range blocks {
		data, err := json.Marshal(block)
		if err != nil {
			return nil, err
		}
		blockBytes[i] = len(data)
		size += len(data)
	}
	// 只替换末尾仍内联的图片。块数和信封不变，替换前后的编码长度差即为整帧变化量。
	for i := len(blocks) - 1; size > maxACPFrameBytes && i >= 0; i-- {
		b := &blocks[i]
		if b.Image == nil {
			continue
		}
		raw, _ := base64.StdEncoding.DecodeString(b.Image.Data)
		file, err := s.saveImage(ctx, imageNames[i], b.Image.MimeType, raw)
		if err != nil {
			return nil, err
		}
		*b = attachmentBlock(file)
		replaced, _ := json.Marshal(b)
		size += len(replaced) - blockBytes[i]
	}
	if size > maxACPFrameBytes {
		return nil, errors.New("ACP prompt exceeds 10 MiB frame limit")
	}
	return blocks, nil
}

// saveImage 在目标机的数据目录保存后端无法内联的图片；上传接口交来的 FileRef 直接透传。
func (s *acpAgentSession) saveImage(ctx context.Context, alt, mime string, raw []byte) (defs.FileRef, error) {
	ws := s.openReq.Workspace
	directory := s.openReq.AttachmentDirectory
	style := ws.GetPathStyle()
	if !workspace.IsAbsolutePath(style, directory) {
		return defs.FileRef{}, errors.New("ACP image fallback requires an absolute conversation attachment directory")
	}
	if style == defs.PathStyleWindows {
		alt = strings.ReplaceAll(alt, `\`, "/")
	}
	name := path.Base(alt)
	if name == "." || name == ".." || name == "/" || strings.ContainsAny(name, "\\\x00") || (style == defs.PathStyleWindows && !workspace.IsLocalWindowsPath(name)) {
		name = "image"
	}
	path := workspace.JoinPath(style, directory, string(defs.NewItemID()), name)
	writer, err := ws.CreateFileWriter(ctx, path, 0600)
	if err != nil {
		return defs.FileRef{}, err
	}
	n, err := writer.Write(raw)
	if n != len(raw) && err == nil {
		err = io.ErrShortWrite
	}
	if err = errors.Join(err, writer.Close()); err != nil {
		return defs.FileRef{}, err
	}
	return defs.FileRef{Name: name, MIME: mime, Size: int64(n), Path: path}, nil
}
