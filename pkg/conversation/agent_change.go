package conversation

import (
	"context"
	"errors"
	"fmt"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/externalagent"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/storage"
)

var errAgentReplaced = errors.New("session agent replaced")

// SetSessionAgent 把单会话换岗交给对话循环；不等待其他会话的任务结束。
func (c *conversationImpl) SetSessionAgent(ctx context.Context, p *SetSessionAgentRequest) (defs.Session, error) {
	req := sessionAgentRequested{*p, make(chan sessionAgentReply, 1)}
	select {
	case c.agentChanges <- req:
	case <-ctx.Done():
		return defs.Session{}, ctx.Err()
	case <-c.stopped:
		return defs.Session{}, context.Cause(c.runCtx)
	}
	select {
	case result := <-req.reply:
		return result.record, result.err
	case <-ctx.Done():
		return defs.Session{}, ctx.Err()
	case <-c.stopped:
		return defs.Session{}, context.Cause(c.runCtx)
	}
}

// submitSessionInput 在对话循环中选择本次投递使用的收件箱。
func (c *conversationImpl) submitSessionInput(ctx context.Context, id defs.SessionID, input *session.SessionInput) (defs.ItemID, error) {
	return c.submitAgentInput(ctx, id, input, nil)
}

// submitAgentInput 将切换模型、中断和正文作为一次请求提交给同一个目标。
func (c *conversationImpl) submitAgentInput(ctx context.Context, id defs.SessionID, input *session.SessionInput, action *SendMessageParam) (defs.ItemID, error) {
	req := sessionInputRequested{ctx, id, input, action, make(chan sessionInputReply, 1)}
	select {
	case c.sessionInputs <- req:
	case <-ctx.Done():
		return "", ctx.Err()
	case <-c.stopped:
		return "", context.Cause(c.runCtx)
	}
	result := <-req.reply
	return result.id, result.err
}

// handleSessionInput 换岗中直接追加待办，其余消息按当前登记的实例投递。
func (c *conversationImpl) handleSessionInput(req sessionInputRequested) {
	var result sessionInputReply
	defer func() { req.reply <- result }()
	if inbox := c.changingInboxes[req.id]; inbox != nil {
		if req.action != nil {
			result.err = session.ErrSessionBusy
			return
		}
		result.id, result.err = inbox.Add(req.ctx, req.input, "")
		return
	}
	record, found := c.sessionRecords.Load(req.id)
	if !found {
		result.err = fmt.Errorf("%w: Session %s in Conversation %s", ErrSessionNotFound, req.id, c.id)
		return
	}
	instance, err := c.startSession(record, nil)
	if err != nil {
		result.err = err
		return
	}
	if p := req.action; p != nil {
		if p.Model != "" || p.ReasoningEffort != "" {
			if ext, ok := instance.(*conversationExternalSession); ok {
				select {
				case <-ext.ready:
				default:
					result.err = session.ErrSessionBusy
					return
				}
			}
			if _, result.err = c.changeDescendantModel(req.ctx, record, p); result.err != nil {
				return
			}
		}
		if p.Mode == session.SessionInputModeInterrupt {
			if _, result.err = instance.InterruptTurn(req.ctx); result.err != nil {
				return
			}
			req.input.Mode = session.SessionInputModeNormal
		}
	}
	result.id, result.err = instance.HandleInput(req.ctx, req.input)
}

// handleAgentChange 选择目标配置，在目标事件循环中检查空闲并暂停开轮。
func (c *conversationImpl) handleAgentChange(req sessionAgentRequested) {
	p := req.request
	current, ok := c.sessionRecords.Load(p.SessionID)
	if !ok {
		req.reply <- sessionAgentReply{err: ErrSessionNotFound}
		return
	}
	if c.changingInboxes[current.ID] != nil {
		req.reply <- sessionAgentReply{err: session.ErrSessionBusy}
		return
	}
	if err := c.detachedSessionError(c.runCtx, current); err != nil {
		req.reply <- sessionAgentReply{err: err}
		return
	}
	if current.AgentName == p.AgentName {
		req.reply <- sessionAgentReply{record: current}
		return
	}
	config := c.config.Load()
	def := config.agentDefinitions[p.AgentName]
	if def == nil {
		req.reply <- sessionAgentReply{err: newSpawnAgentNotConfiguredError(p.AgentName, config.agentDefinitions)}
		return
	}
	// 1. 连续零轮选择只保留最初的前任；反悔时显式选择优先。
	target := current
	if target.AgentHandoff == nil {
		target.AgentHandoff = &defs.AgentHandoff{ChangeID: defs.NewItemID(), PreviousAgent: current.AgentName, PreviousModel: current.Model, PreviousExternal: current.External}
	}
	if h := target.AgentHandoff; h.PreviousAgent == p.AgentName {
		target.AgentName, target.Model, target.External, target.AgentHandoff = h.PreviousAgent, h.PreviousModel, h.PreviousExternal, nil
		if p.Model != (defs.ModelSelection{}) && target.External == nil {
			model, err := getRequestedModelSelection(config.models, p.Model, def)
			if err != nil {
				req.reply <- sessionAgentReply{err: err}
				return
			}
			target.Model = model
		}
	} else {
		target.AgentName = p.AgentName
		target.External = nil
		model, err := getRequestedModelSelection(config.models, p.Model, def)
		if err != nil {
			req.reply <- sessionAgentReply{err: err}
			return
		}
		target.Model = model
		if def.Type.IsExternal() {
			if c.opt.Ephemeral && len(def.ACP.EphemeralParamOverwrite) == 0 {
				req.reply <- sessionAgentReply{err: fmt.Errorf("agent %s does not support temporary sessions", def.Name)}
				return
			}
			if p.Model.Ref != (defs.ModelRef{}) {
				req.reply <- sessionAgentReply{err: errors.New("model belongs to a different agent")}
				return
			}
			executor, cwd, _, err := resolveExternalSessionWorkspace(config, current.External, &SpawnAgentParam{ExecutorID: p.ExecutorID, Cwd: p.Cwd})
			if err != nil {
				req.reply <- sessionAgentReply{err: err}
				return
			}
			target.External = &defs.ExternalSession{AgentType: def.Type, ExecutorID: executor, Cwd: cwd}
		}
	}
	// 2. 只暂停目标；暂停后由对话循环写入同一份持久待办。
	old, err := c.startSession(current, nil)
	if err != nil {
		req.reply <- sessionAgentReply{err: err}
		return
	}
	execution, found := c.executions.Load(current.ID)
	if !found {
		req.reply <- sessionAgentReply{err: session.ErrSessionBusy}
		return
	}
	if err = old.SetAgentPaused(config.sessionsCtx, true); err != nil {
		req.reply <- sessionAgentReply{err: err}
		return
	}
	inbox, err := session.NewSessionInbox(&session.SessionInboxOpt{ConversationID: c.id, SessionID: current.ID, Query: c.opt.Query, Mutation: c.opt.Mutation})
	if err == nil {
		err = inbox.Load(config.sessionsCtx)
	}
	if err != nil {
		if resumeErr := old.SetAgentPaused(config.sessionsCtx, false); resumeErr != nil {
			err = errors.Join(err, fmt.Errorf("resume previous session: %w", resumeErr))
			execution.cancel(errAgentReplaced)
			c.runningSessions.DeleteIf(current.ID, func(instance session.Session) bool { return instance == old })
			if ext, ok := old.(*conversationExternalSession); ok {
				c.tasks.Go(func() {
					<-execution.done
					_, db := ext.ReleaseHistory()
					if db != nil {
						_ = db.Close()
					}
				})
			}
		}
		req.reply <- sessionAgentReply{err: err}
		return
	}
	c.changingInboxes[current.ID] = inbox
	execution.replacing.Store(true)
	// 3. 等待旧实例退出、新驱动恢复和失败回滚均在循环外完成。
	c.tasks.Go(func() {
		execution.cancel(errAgentReplaced)
		<-execution.done
		if ext, ok := old.(*conversationExternalSession); ok {
			query, db := ext.ReleaseHistory()
			if db != nil {
				if current.AgentHandoff == nil {
					c.handoffHistory.Store(current.ID, &sessionHandoffHistory{query: query, close: db.Close})
				} else {
					_ = db.Close()
				}
			}
		}
		err := c.replaceSessionAgent(config, target, p.InitialOptions)
		if err != nil && config.sessionsCtx.Err() == nil {
			if rollback := c.replaceSessionAgent(config, current, nil); rollback != nil {
				err = errors.Join(err, rollback)
				c.stopRun(err)
			}
		}
		if target.AgentHandoff == nil && err == nil || err != nil && current.AgentHandoff == nil {
			c.releaseHandoffHistory(current.ID)
		}
		saved, _ := c.sessionRecords.Load(current.ID)
		req.reply <- sessionAgentReply{saved, err}
	})
}

// replaceSessionAgent 保存目标记录并等候新驱动就绪；失败时先等该实例完全停止。
func (c *conversationImpl) replaceSessionAgent(config *conversationConfig, record defs.Session, options []defs.ExternalOptionSelection) error {
	ctx := config.sessionsCtx
	if err := c.saveAgentRecord(ctx, record); err != nil {
		return err
	}
	instance, err := c.startSessionAgent(record, &SpawnAgentParam{InitialOptions: options}, true)
	if err != nil {
		return err
	}
	if ext, ok := instance.(*conversationExternalSession); ok {
		err = ext.waitForHistory(ctx)
		// LoadSession 先恢复原选项，再按用户本次选择逐项覆盖。
		if err == nil && record.External.SessionID != "" {
			for _, option := range options {
				if err = ext.SetOption(ctx, option); err != nil {
					break
				}
			}
		}
	}
	if err == nil {
		ready := sessionAgentReady{make(chan error, 1), record.ID, instance}
		select {
		case c.agentReady <- ready:
			err = <-ready.reply
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	if err != nil {
		if execution, ok := c.executions.Load(record.ID); ok {
			execution.cancel(errAgentReplaced)
			<-execution.done
		}
		if ext, ok := instance.(*conversationExternalSession); ok {
			<-ext.stopped
			_, db := ext.ReleaseHistory()
			if db != nil {
				_ = db.Close()
			}
		}
	}
	return err
}

// saveAgentRecord 与选模和外部恢复绑定共用写入顺序，保留独立更新的任务元数据。
func (c *conversationImpl) saveAgentRecord(ctx context.Context, record defs.Session) error {
	c.sessionRecordWrites.Lock()
	defer c.sessionRecordWrites.Unlock()
	latest, _ := c.sessionRecords.Load(record.ID)
	latest.AgentName, latest.Model, latest.External, latest.AgentHandoff = record.AgentName, record.Model, record.External, record.AgentHandoff
	if err := c.opt.Mutation.SetSession(ctx, latest); err != nil {
		return err
	}
	result, _, err := c.opt.Query.GetSession(ctx, c.id, record.ID)
	if err == nil {
		c.sessionRecords.Store(record.ID, result)
	}
	return err
}

// getHandoffHistory 从前任仍可见的历史提取正文，零轮重启时只恢复一次原外部绑定。
func (c *conversationImpl) getHandoffHistory(ctx context.Context, config *conversationConfig, record defs.Session) (*sessionHandoffHistory, error) {
	h := record.AgentHandoff
	history, ok := c.handoffHistory.Load(record.ID)
	if !ok {
		history = &sessionHandoffHistory{query: c.opt.Query}
		if h.PreviousExternal != nil {
			previous := record
			previous.AgentName, previous.External, previous.AgentHandoff = h.PreviousAgent, h.PreviousExternal, nil
			def := config.agentDefinitions[h.PreviousAgent]
			if def == nil {
				return nil, newAgentNotConfiguredError(previous)
			}
			launch, err := c.newExternalSessionLaunch(ctx, config, previous, def, nil)
			if err != nil {
				return nil, err
			}
			ext, err := externalagent.NewExternalSession(&externalagent.ExternalSessionOpt{Session: previous, Launch: launch, AgentType: def.Type, AgentPaused: true})
			if err != nil {
				return nil, err
			}
			runCtx, cancel := context.WithCancel(ctx)
			events := make(chan session.SessionEvent)
			done := make(chan error, 1)
			go func() { done <- ext.Run(runCtx, events) }()
			for event := range events {
				if ready, ok := event.(*session.SessionHistoryRestored); ok {
					err = ready.Err
					cancel()
				}
			}
			cancel()
			runErr := <-done
			query, db := ext.ReleaseHistory()
			if err != nil || db == nil {
				if db != nil {
					_ = db.Close()
				}
				return nil, errors.Join(err, runErr)
			}
			history.query, history.close = query, db.Close
		}
	}
	if history.summary == "" && (record.External != nil || h.PreviousExternal != nil) {
		var items []*defs.Item
		for item, err := range history.query.ScanItems(ctx, c.id, record.ID, storage.DirectionAsc) {
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		if h.PreviousExternal == nil {
			var err error
			items, err = defs.SelectContextHistoryItems(items)
			if err != nil {
				return nil, err
			}
		}
		history.summary = renderChatHistorySummary(items)
	}
	c.handoffHistory.Store(record.ID, history)
	return history, nil
}

// releaseHandoffHistory 在反悔或首轮交付后释放前任的临时历史库。
func (c *conversationImpl) releaseHandoffHistory(id defs.SessionID) {
	if history, ok := c.handoffHistory.LoadAndDelete(id); ok && history.close != nil {
		_ = history.close()
	}
}
