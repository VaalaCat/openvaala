package session

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/VaalaCat/llmkit"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/executor/tools"
	"github.com/VaalaCat/openvaala/pkg/hook"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/VaalaCat/openvaala/pkg/terminal"
	"github.com/VaalaCat/openvaala/pkg/turn"
)

// Session 接收输入、串行执行 Turn，管理本 Session 的补充输入和后台命令。
type Session interface {
	// SetAgentPaused 暂停空闲实例的开轮，或接管交接期间持久化的输入。
	SetAgentPaused(ctx context.Context, pause bool) error
	// GetID 返回 Session ID。
	GetID() defs.SessionID
	// Run 恢复本 Session 未完成的轮次后处理收件箱；停止服务时保留排队输入，等 Turn 和后台命令结束后返回。
	// events 不能为 nil，调用方要一直读到它关闭；events 关闭时，其他方法已经按 Session 已停止处理。
	Run(ctx context.Context, events chan<- SessionEvent) error
	// HandleInput 接收输入并返回 ItemID，同一 InputID 在本次运行内只接收一次；哪个 Turn 处理了它，看 SessionTurnFinished.InputItems。
	// 输入无效、Session 已开始停止、所选模型不在目录里、选中的 Skill 读不出来或 idle_only 遇到活动 Turn 时返回错误，这条输入不排队；
	// 重新选择模型后可以再提交。
	HandleInput(ctx context.Context, input *SessionInput) (defs.ItemID, error)
	// GetStatus 返回执行状态和最近 Turn，停止后返回最终状态；查询可能短暂落后于已发出的 Turn 结束事件。
	GetStatus(ctx context.Context) (SessionStatus, error)
	// IsTerminalBusy 本 Session 是否还有未结束或正在启动的后台命令？只查命令记录，与是否在执行 Turn 无关。
	IsTerminalBusy() bool
	// InterruptTurn 请求取消活动 Turn 并返回它的 ID，不等取消完成；没有活动 Turn 时返回空。
	// 根 Session 被中断后，Agent 消息继续排队但不启动 Turn，收到下一条用户输入后恢复。
	InterruptTurn(ctx context.Context) (defs.TurnID, error)
	// SteerInput 将普通排队用户输入完整移入指定轮的未读补充。
	SteerInput(ctx context.Context, itemID defs.ItemID, turnID defs.TurnID) (err error)
	// InterruptTurnWithInput 将选中用户输入与旧轮未读补充同批置顶，并取消指定轮。
	InterruptTurnWithInput(ctx context.Context, turnID defs.TurnID, itemID defs.ItemID) (err error)
	// WithdrawInput 原子取走待处理的完整用户输入组。
	WithdrawInput(ctx context.Context, itemID defs.ItemID) (items []*defs.Item, err error)
	// GetUnreadSteer 读取未借出的补充输入副本，没有时立即返回空。
	GetUnreadSteer(ctx context.Context) ([]*defs.Item, error)
	// WaitSteer 等活动 Turn 的未读补充输入，返回副本，不取走；已有输入时立即返回，没有活动 Turn、Turn 结束或 Session 已停止时返回空、不报错。
	// 调用方先取消时返回 ctx.Err()。
	WaitSteer(ctx context.Context) ([]*defs.Item, error)
	// CompactContext 空闲时启动只压缩的 Turn，首条 running 写成后返回它的 ID，不等压缩完成；有活动 Turn 或排队的用户输入时返回 ErrSessionBusy，
	// 排队的 Agent 消息不算忙；已开始停止或所选模型不在目录里时返回错误。
	CompactContext(ctx context.Context) (defs.TurnID, error)
	// SelectModel 接收 Conversation 已校验并保存的模型选择，从下个 Turn 起使用，不影响正在执行的 Turn；Session 已停止时返回 nil。
	SelectModel(ctx context.Context, model defs.ModelSelection) error
	// AppendContextItems 校验并存下 Item，下一个不是只压缩的 Turn 开始时交给它，写在该轮输入之前；Session 停止时还没交出的 Item 丢弃。
	// 任一 Item 无效或 Session 已开始停止时返回错误，整批都不收。
	AppendContextItems(ctx context.Context, items []*defs.Item) (err error)
}

// sessionImpl 下面的运行状态只由 Run 的事件循环读写，每个 Turn 在自己的执行任务里运行。
type sessionImpl struct {
	opt SessionOpt
	// sessionTools 是本 Session 的各稳定环境的命令工具，由每个 Turn 共用。
	sessionTools map[string][]executor.Tool
	// terminalManager 管理本 Session 的后台命令，命令工具在其中启动、查找；Run 在事件循环返回后停止并等待全部命令。
	terminalManager terminal.TerminalManager
	// turnOpt 是 Run 开始时组装一次的通用 Turn 配置，Inbox 是本 Session。
	turnOpt turn.TurnOpt

	// requests 收 HandleInput、TakeSteer、WaitSteer、GetStatus、InterruptTurn、CompactContext、SelectModel、AppendContextItems 交来的请求。
	requests chan sessionRequest
	// turnEvents 收 Turn 执行任务结束后交回的结果。
	turnEvents chan turnFinished
	// runStarted 是 Run 只能调用一次的令牌（容量 1）。
	runStarted chan struct{}
	// stopped 在 Run 返回前关闭，之后的请求都返回 errSessionStopped。
	stopped chan struct{}
	// stopReason 是 Session 开始停止的原因（ctx 结束或终态没保存），nil 表示还没开始停止；非 nil 后事件循环拒收输入、
	// 不再开新 Turn，等活动 Turn 结束后把它作为 Run 的返回值。只由事件循环读写。
	stopReason error
	// tasks 是后台命令管理任务和各 Turn 执行任务，Run 返回前等待。
	tasks sync.WaitGroup

	// inbox 持有输入归属和待办，由 Session 的事件循环调用。
	inbox       *SessionInbox
	agentPaused bool
	agentChange *defs.AgentChange
	// activeTurnID 是正在执行的 Turn，没有时为空。
	activeTurnID defs.TurnID
	// cancelActiveTurn 取消活动 Turn 的 ctx。
	cancelActiveTurn context.CancelCauseFunc
	// acceptingSteer 活动 Turn 是否还接收补充输入？不接收后 steer 输入改为排队。
	acceptingSteer bool
	// steerWaiters 是 WaitSteer 登记的回复通道（容量 1），在下次挂上补充输入或活动 Turn 结束时统一回复并清空。
	// 调用方 ctx 已结束的等待者也保留到那时；回复只写入容量 1 的通道，不会阻塞事件循环。
	steerWaiters []chan []*defs.Item

	// lastTurnID 是最近一个 Turn，openLatestTurn 从 Turn 记录读出，每个 Turn 结束时更新。
	lastTurnID defs.TurnID
	// lastTurnStatus 是最近一个 Turn 保存的终态，终态没保存时为空。
	lastTurnStatus defs.TurnStatus
	// lastTurnContextUsage 是最近一次完整普通调用的报告；最近一个 Turn 没有完整普通调用时沿用更早的报告，模型切换后为空；只由事件循环更新。
	lastTurnContextUsage *defs.TurnContextUsage
	// selectedModel 是下一个 Turn 使用的选择：Run 开始时取 opt.Session.Model，SelectModel 时替换；只由事件循环读写。
	selectedModel defs.ModelSelection
	// lastTurnModel 是上一个普通 Turn 使用的模型：openLatestTurn 从最近的 Turn 记录读出，每次启动普通 Turn 时更新；只压缩的 Turn 不更新。
	lastTurnModel defs.ModelRef
	// lastTurnExecutors 是上一个普通 Turn 开始时的 Executor 列表：openLatestTurn 从最近的 Turn 记录读出，每次启动普通 Turn 时更新；只压缩的 Turn 不更新。
	lastTurnExecutors []defs.TurnExecutor
	// pendingHookStartSource 是还没交给 Turn 的 SessionStart 来源：Run 开始时取 opt.HookStartSource，交给第一个非压缩 Turn 后清空；只由事件循环读写。
	pendingHookStartSource string
	// pendingContextItems 是 AppendContextItems 收下、还没交给 Turn 的 Item，按收到的顺序排；
	// 交给下一个不是只压缩的 Turn 后清空；只由事件循环读写。
	pendingContextItems []*defs.Item
}

// SessionOpt 是创建 Session 用的配置：Session 记录、DAO、模型客户端、Agent 定义，以及 Conversation 交来的执行环境、工具、Skill 和 hook。
type SessionOpt struct {
	// ForkParent 是尚未写入原生日志的子会话来源。
	ForkParent defs.SessionID
	// AgentPaused 让新实例等对话完成交接后才开轮。
	AgentPaused bool
	// AgentChange 是首轮应写入的 Agent 变更。
	AgentChange *defs.AgentChange
	// Session 是持久化的 Session 记录。
	Session  defs.Session
	Query    dao.Query
	Mutation dao.Mutation
	Client   llmkit.Client
	// Agent 是本 Session 每个 Turn 使用的 Agent 定义。
	Agent *agent.AgentDefinition
	// Models 是只读的模型目录，由 Conversation 建立索引后共享给全部 Session。
	Models map[defs.ModelRef]*defs.ModelDefinition
	// Environments 是本对话的稳定执行环境，供 Session 创建命令工具。
	Environments []executor.ExecutionEnvironment
	// EnvironmentsManager 提供每轮开场的在线环境和默认环境，由 Conversation 持有。
	EnvironmentsManager executor.ExecutionEnvironmentsManager
	// AgentTools 是不绑执行环境的 Agent 侧工具（含对话协作工具与外部附加工具），不带 executor 参数，不受 ToolNames 过滤。
	AgentTools []executor.Tool
	// Skills 是本 Agent 可用的 Skill，接收用户输入时按消息里的斜杠指令读取正文。
	Skills []*skill.Skill
	// Hooks 交给每个 Turn 触发 SessionStart、SubagentStart、UserPromptSubmit 与 Stop 等事件；nil 表示没有 hook。
	Hooks hook.Hooks
	// HookStartSource 是本次启动后第一个非压缩 Turn 触发 SessionStart 的来源：startup 或 resume；为空时不触发
	// （重开的子 Session）。子 Session 的 Turn 按它触发 SubagentStart。
	HookStartSource string
}

// NewSessionOpt 用 Session 记录、DAO、模型客户端和 Agent 定义创建 SessionOpt，其余字段由调用方填写。
func NewSessionOpt(
	session defs.Session,
	query dao.Query,
	mutation dao.Mutation,
	client llmkit.Client,
	agentDefinition *agent.AgentDefinition,
) *SessionOpt {
	// 1. 把 Session 记录和依赖填进配置。
	return &SessionOpt{
		Session:  session,
		Query:    query,
		Mutation: mutation,
		Client:   client,
		Agent:    agentDefinition,
	}
}

// NewSession 校验配置并创建 Session 的后台命令管理、命令工具和收件箱。
func NewSession(opt *SessionOpt) (Session, error) {
	// 1. 校验配置，复制 Agent 定义，创建本 Session 的后台命令管理。
	if opt == nil || opt.Session.ID == "" || opt.Query == nil || opt.Mutation == nil || opt.Client == nil ||
		opt.Agent == nil {
		return nil, errors.New("session requires an ID, DAO query, DAO mutation, model client and agent definition")
	}
	if opt.EnvironmentsManager == nil {
		return nil, errors.New("session requires an execution environments manager")
	}
	sessionOpt := *opt
	sessionOpt.Agent = opt.Agent.Clone()
	terminalManager, err := terminal.NewTerminalManager(terminal.NewTerminalManagerOpt())
	if err != nil {
		return nil, err
	}
	// 2. 按执行环境的能力创建命令和文件复制工具。
	sessionTools, err := tools.NewSessionTools(sessionOpt.Environments, terminalManager)
	if err != nil {
		return nil, err
	}
	// 3. 创建收件箱并初始化请求通道。
	inbox, err := NewSessionInbox(&SessionInboxOpt{
		ConversationID: opt.Session.ConversationID,
		SessionID:      opt.Session.ID,
		Query:          opt.Query,
		Mutation:       opt.Mutation,
	})
	if err != nil {
		return nil, err
	}
	return &sessionImpl{
		inbox: inbox, agentPaused: opt.AgentPaused, agentChange: opt.AgentChange,
		opt:             sessionOpt,
		sessionTools:    sessionTools,
		terminalManager: terminalManager,
		requests:        make(chan sessionRequest),
		turnEvents:      make(chan turnFinished),
		runStarted:      make(chan struct{}, 1),
		stopped:         make(chan struct{}),
	}, nil
}

// GetID 返回 Session ID。
func (s *sessionImpl) GetID() defs.SessionID {
	// 1. 读取配置中的 Session ID。
	return s.opt.Session.ID
}

// Run 恢复最近的 Turn，启动后台命令管理，运行事件循环直到停止，再等全部任务结束。
func (s *sessionImpl) Run(ctx context.Context, events chan<- SessionEvent) error {
	// 1. 检查 events 和单次启动，登记返回时先关闭 stopped、再关闭 events；调用时 ctx 已取消则直接返回。
	if events == nil {
		return errors.New("session events channel is required")
	}
	defer close(events)
	select {
	case s.runStarted <- struct{}{}:
	default:
		return errors.New("session can only run once")
	}
	defer close(s.stopped)
	if err := ctx.Err(); err != nil {
		return err
	}
	// 2. 补上 Session 身份，组装 Turn 配置，修复最近的 Turn；修复失败时返回错误。
	ctx = defs.ContextWithSessionCtxMeta(ctx, defs.SessionCtxMeta{
		ConversationID:  s.opt.Session.ConversationID,
		SessionID:       s.opt.Session.ID,
		ParentSessionID: s.opt.Session.ParentSessionID,
		AgentName:       s.opt.Session.AgentName,
	})
	logger := telemetry.GetLogger(ctx)
	logger.Info("session started")

	turnOpt := turn.NewTurnOpt(s.opt.Session.ConversationID, s.opt.Session.ID, s.opt.Agent, s.opt.Query, s.opt.Mutation, s.opt.Client)
	turnOpt.Inbox = s
	turnOpt.Hooks = s.opt.Hooks
	turnOpt.Session = s.opt.Session
	turnOpt.MaxSteps = s.opt.Agent.MaxSteps
	s.turnOpt = *turnOpt
	s.selectedModel = s.opt.Session.Model
	s.pendingHookStartSource = s.opt.HookStartSource
	if err := s.inbox.Load(ctx); err != nil {
		logSessionStopped(logger, err)
		return err
	}
	if err := s.openLatestTurn(ctx, events); err != nil {
		logSessionStopped(logger, err)
		return err
	}
	// 3. 用不随 ctx 取消的 ctx 启动后台命令管理，运行事件循环直到停止且活动 Turn 结束。
	terminalCtx, stopTerminals := context.WithCancel(context.WithoutCancel(ctx))
	s.tasks.Go(func() { _ = s.terminalManager.Run(terminalCtx) })
	runErr := s.runEventLoop(ctx, events)
	// 4. 停止并等待后台命令和 Turn 任务，记录停止结果。
	stopTerminals()
	s.tasks.Wait()
	logSessionStopped(logger, runErr)
	return runErr
}

// runEventLoop 串行处理收件箱请求和 Turn 结果。
func (s *sessionImpl) runEventLoop(ctx context.Context, events chan<- SessionEvent) error {
	// 1. 串行处理请求、Turn 结束和 ctx 取消；开始停止后等活动 Turn 结束，再返回停止原因。
	done := ctx.Done()
	for s.stopReason == nil || s.activeTurnID != "" {
		select {
		case request := <-s.requests:
			switch request := request.(type) {
			case agentPauseRequested:
				if request.pause && (s.stopReason != nil || s.activeTurnID != "" || s.inbox.HasTurnInputs() || len(s.pendingContextItems) > 0) {
					request.reply <- ErrSessionBusy
					continue
				}
				if !request.pause {
					if err := s.inbox.Load(ctx); err != nil {
						request.reply <- err
						continue
					}
				}
				s.agentPaused = request.pause
				request.reply <- nil
				if !s.agentPaused {
					s.startNextTurn(ctx, events)
				}
			case inputRequested:
				s.handleInputRequested(ctx, events, request)
			case steerTakeRequested:
				s.handleSteerTakeRequested(events, request)
			case confirmInputHandoffRequested:
				s.handleConfirmInputHandoffRequested(ctx, request)
			case steerInputRequested:
				s.handleSteerInputRequested(ctx, events, request)
			case interruptTurnWithInputRequested:
				s.handleInterruptTurnWithInputRequested(ctx, events, request)
			case withdrawInputRequested:
				s.handleWithdrawInputRequested(ctx, events, request)
			case unreadSteerRequested:
				request.reply <- cloneInputGroups(s.getUnreadSteerInputs())
			case steerWaitRequested:
				s.handleSteerWaitRequested(request)
			case statusRequested:
				request.reply <- s.getStatus()
			case interruptRequested:
				turnID := s.activeTurnID
				if turnID == "" {
					request.reply <- interruptAccepted{}
					break
				}
				if err := s.inbox.SaveStopRequest(ctx, turnID, s.opt.Session.ParentSessionID == ""); err != nil {
					s.stop(fmt.Errorf("save stop request: %w", err))
					request.reply <- interruptAccepted{turnID: turnID, err: fmt.Errorf("save stop request: %w", err)}
					break
				}
				s.interruptActiveTurn()
				request.reply <- interruptAccepted{turnID: turnID}
			case compactRequested:
				s.handleCompactRequested(ctx, events, request)
			case modelSelectionRequested:
				s.selectedModel = request.model
			case appendContextItemsRequested:
				s.handleAppendContextItemsRequested(request)
			default:
				panic(fmt.Sprintf("unsupported Session request %T", request))
			}
		case finished := <-s.turnEvents:
			s.handleTurnFinished(ctx, events, finished)
		case <-done:
			done = nil
			s.stop(ctx.Err())
			s.publishPendingInputs(events)
		}
	}
	return s.stopReason
}

// HandleInput 校验并提交输入，返回实际接收的 ItemID。
func (s *sessionImpl) HandleInput(ctx context.Context, input *SessionInput) (defs.ItemID, error) {
	// 1. 校验消息、还没分配 TurnID 和 ModelCallID、输入模式。
	if err := validateSessionInput(input); err != nil {
		return "", err
	}
	// 2. 复制输入并提交请求，等待事件循环回复接收结果。
	reply := make(chan inputAccepted, 1)
	request := inputRequested{
		item:       input.Item.Clone(),
		mode:       input.Mode,
		inputID:    input.InputID,
		parentSpan: telemetry.GetSpanRef(ctx),
		reply:      reply,
	}
	if err := s.sendRequest(ctx, request); err != nil {
		return "", err
	}
	accepted := <-reply
	return accepted.itemID, accepted.err
}

// SetAgentPaused 在事件循环中检查空闲状态并切换收件箱的使用权。
func (s *sessionImpl) SetAgentPaused(ctx context.Context, pause bool) error {
	reply := make(chan error, 1)
	if err := s.sendRequest(ctx, agentPauseRequested{pause, reply}); err != nil {
		return err
	}
	return <-reply
}

// GetStatus 查询执行状态和最近 Turn。
func (s *sessionImpl) GetStatus(ctx context.Context) (SessionStatus, error) {
	// 1. 向事件循环查询状态；Run 已返回时返回 stopped 和最后记下的 Turn。
	reply := make(chan SessionStatus, 1)
	err := s.sendRequest(ctx, statusRequested{reply: reply})
	if errors.Is(err, errSessionStopped) {
		return SessionStatus{
			State:          SessionStateStopped,
			LastTurnID:     s.lastTurnID,
			LastTurnStatus: s.lastTurnStatus,
		}, nil
	}
	if err != nil {
		return SessionStatus{}, err
	}
	return <-reply, nil
}

// IsTerminalBusy 本 Session 是否还有未结束或正在启动的后台命令？
func (s *sessionImpl) IsTerminalBusy() bool {
	// 1. 询问本 Session 的后台命令管理。
	return s.terminalManager.IsBusy()
}

// GetTerminalManager 返回本 Session 的后台命令集合。
func (s *sessionImpl) GetTerminalManager() terminal.TerminalManager {
	return s.terminalManager
}

// InterruptTurn 请求取消活动 Turn，返回它的 TurnID，不等取消完成。
func (s *sessionImpl) InterruptTurn(ctx context.Context) (defs.TurnID, error) {
	// 1. 向事件循环提交取消请求；Session 已停止时返回空 TurnID。
	reply := make(chan interruptAccepted, 1)
	err := s.sendRequest(ctx, interruptRequested{reply: reply})
	if errors.Is(err, errSessionStopped) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	accepted := <-reply
	return accepted.turnID, accepted.err
}

// SteerInput 提交排队输入转补充请求并等待结果。
func (s *sessionImpl) SteerInput(ctx context.Context, itemID defs.ItemID, turnID defs.TurnID) error {
	// 1. 将目标输入和轮交给事件循环。
	reply := make(chan error, 1)
	if err := s.sendRequest(ctx, steerInputRequested{
		itemID: itemID,
		turnID: turnID,
		reply:  reply,
	}); err != nil {
		return err
	}
	return <-reply
}

// InterruptTurnWithInput 提交优先输入和指定轮并等待结果。
func (s *sessionImpl) InterruptTurnWithInput(ctx context.Context, turnID defs.TurnID, itemID defs.ItemID) error {
	// 1. 将目标输入和轮交给事件循环。
	reply := make(chan error, 1)
	if err := s.sendRequest(ctx, interruptTurnWithInputRequested{
		itemID: itemID,
		turnID: turnID,
		reply:  reply,
	}); err != nil {
		return err
	}
	return <-reply
}

// WithdrawInput 请求原子取出完整输入组。
func (s *sessionImpl) WithdrawInput(ctx context.Context, itemID defs.ItemID) ([]*defs.Item, error) {
	// 1. 将目标输入交给事件循环并返回取组结果。
	reply := make(chan inputWithdrawn, 1)
	if err := s.sendRequest(ctx, withdrawInputRequested{
		itemID: itemID,
		reply:  reply,
	}); err != nil {
		return nil, err
	}
	result := <-reply
	return result.items, result.err
}

// CompactContext 请求压缩一次上下文，返回只压缩的 Turn 的 ID，不等压缩完成。
func (s *sessionImpl) CompactContext(ctx context.Context) (defs.TurnID, error) {
	// 1. 提交压缩请求，等事件循环回复是否接收。
	reply := make(chan compactAccepted, 1)
	if err := s.sendRequest(ctx, compactRequested{ctx: ctx, reply: reply}); err != nil {
		return "", err
	}
	select {
	case accepted := <-reply:
		return accepted.turnID, accepted.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// SelectModel 提交下一个 Turn 使用的模型选择。
func (s *sessionImpl) SelectModel(ctx context.Context, model defs.ModelSelection) error {
	// 1. 把 Conversation 已校验并保存的选择交给事件循环；Session 已停止时返回 nil。
	err := s.sendRequest(ctx, modelSelectionRequested{model: model})
	if errors.Is(err, errSessionStopped) {
		return nil
	}
	return err
}

// AppendContextItems 校验 Item 并提交给事件循环，暂存到下一个非压缩 Turn。
func (s *sessionImpl) AppendContextItems(ctx context.Context, items []*defs.Item) (err error) {
	if err := ValidateContextItems(items); err != nil {
		return err
	}
	reply := make(chan error, 1)
	request := appendContextItemsRequested{items: defs.CloneItems(items), reply: reply}
	if err := s.sendRequest(ctx, request); err != nil {
		return err
	}
	return <-reply
}

// GetUnreadSteer 查询活动轮已收到的未读补充，不登记等待者。
func (s *sessionImpl) GetUnreadSteer(ctx context.Context) ([]*defs.Item, error) {
	// 1. 在 Session 循环里读取未借出的组。
	reply := make(chan []*defs.Item, 1)
	if err := s.sendRequest(ctx, unreadSteerRequested{reply: reply}); err != nil {
		if errors.Is(err, errSessionStopped) {
			return nil, nil
		}
		return nil, err
	}
	return <-reply, nil
}

// WaitSteer 等活动 Turn 的未读补充输入，返回副本。
func (s *sessionImpl) WaitSteer(ctx context.Context) ([]*defs.Item, error) {
	// 1. 提交等待请求；Session 已停止时返回空、不报错。
	reply := make(chan []*defs.Item, 1)
	err := s.sendRequest(ctx, steerWaitRequested{reply: reply})
	if errors.Is(err, errSessionStopped) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// 2. 等事件循环回复未读补充输入的副本；没有活动 Turn 或 Turn 已结束时回复空，调用方先取消时返回错误。
	select {
	case items := <-reply:
		return items, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// TakeSteer 由活动 Turn 调用，取走挂着的全部补充输入；finish 为 true 且没有输入时，之后的 steer 输入改为排队。
func (s *sessionImpl) TakeSteer(ctx context.Context, turnID defs.TurnID, finish bool) ([][]*defs.Item, error) {
	// 1. 把取输入请求交给事件循环，提交前调用方取消时返回错误。
	reply := make(chan steerTaken, 1)
	if err := s.sendRequest(ctx, steerTakeRequested{turnID: turnID, finish: finish, reply: reply}); err != nil {
		return nil, err
	}
	// 2. 请求已提交时等待事件循环回复借出结果。
	result := <-reply
	return result.groups, result.err
}

// ConfirmInputHandoff 在输入组及其 hook 记录写成后清除对应待办。
func (s *sessionImpl) ConfirmInputHandoff(ctx context.Context, turnID defs.TurnID, inputItemIDs []defs.ItemID) error {
	// 1. 将已写成的输入组交给事件循环，提交后等待持久化确认。
	reply := make(chan error, 1)
	if err := s.sendRequest(ctx, confirmInputHandoffRequested{turnID: turnID, inputItemIDs: slices.Clone(inputItemIDs), reply: reply}); err != nil {
		return err
	}
	return <-reply
}

// sendRequest 向事件循环提交请求。
func (s *sessionImpl) sendRequest(ctx context.Context, request sessionRequest) error {
	// 1. 把请求交给事件循环；Run 已返回时返回 errSessionStopped，调用方取消时返回 ctx 的错误。
	select {
	case s.requests <- request:
		return nil
	case <-s.stopped:
		return errSessionStopped
	case <-ctx.Done():
		return ctx.Err()
	}
}

// handleAppendContextItemsRequested 把校验过的 Item 追加到待交给 Turn 的队列；已开始停止时拒收。
func (s *sessionImpl) handleAppendContextItemsRequested(request appendContextItemsRequested) {
	if s.agentPaused {
		request.reply <- ErrSessionBusy
		return
	}
	// 1. 已开始停止时拒收，否则按收到的顺序追加。
	if s.stopReason != nil {
		request.reply <- fmt.Errorf("session is stopping: %w", s.stopReason)
		return
	}
	s.pendingContextItems = append(s.pendingContextItems, request.items...)
	request.reply <- nil
}

// handleConfirmInputHandoffRequested 清除活动 Turn 已交接的输入。
func (s *sessionImpl) handleConfirmInputHandoffRequested(ctx context.Context, request confirmInputHandoffRequested) {
	// 1. 检查活动轮，再确认其已经写入日志的输入。
	if request.turnID != s.activeTurnID {
		request.reply <- errors.New("turn input handoff is no longer pending")
		return
	}
	request.reply <- s.inbox.ConfirmSteer(ctx, request.turnID, request.inputItemIDs)
}

// handleInputRequested 接收一条输入，按模式挂到活动 Turn 上或排队，空闲时开始下一个 Turn。
func (s *sessionImpl) handleInputRequested(ctx context.Context, events chan<- SessionEvent, request inputRequested) {
	// 1. 已开始停止时拒收，重复 InputID 直接返回首次接收的 ItemID。
	if s.stopReason != nil {
		request.reply <- inputAccepted{err: fmt.Errorf("session is stopping: %w", s.stopReason)}
		return
	}
	if itemID, found := s.inbox.GetAcceptedInputID(request.inputID); found {
		request.reply <- inputAccepted{itemID: itemID}
		return
	}
	if err := s.validateSelectedModel(); err != nil {
		request.reply <- inputAccepted{err: err}
		return
	}
	if request.mode == SessionInputModeIdleOnly && s.activeTurnID != "" {
		request.reply <- inputAccepted{err: ErrSessionBusy}
		return
	}
	// 2. 读取点名的 Skill，组成可持久化的输入组；读取失败时不写待办。
	selected, err := getInputSkills(request.item, s.opt.Skills, s.opt.Agent.Name)
	if err != nil {
		request.reply <- inputAccepted{err: err}
		return
	}
	items := []*defs.Item{request.item}
	for _, selectedSkill := range selected {
		text, err := selectedSkill.GetContent(ctx)
		if err != nil {
			request.reply <- inputAccepted{err: err}
			return
		}
		items = append(items, &defs.Item{
			ID:   defs.NewItemID(),
			Kind: defs.ItemSkillInstruction,
			SkillInstruction: &defs.SkillInstruction{
				InputItemID: request.item.ID,
				Name:        selectedSkill.Name,
				Path:        selectedSkill.Path,
				Executor:    selectedSkill.Executor,
				Text:        text,
			},
		})
	}
	group := defs.SessionInputGroup{InputID: request.inputID, Items: items}
	// 3. 保存待办，回复调用方并唤醒等待者。
	isSteer := request.mode == SessionInputModeSteer && s.acceptingSteer
	inputTurnID := s.activeTurnID
	if request.mode == SessionInputModeSteer && !isSteer {
		inputTurnID = ""
	}
	if err := s.inbox.addInput(ctx, group, request.mode, inputTurnID, request.parentSpan); err != nil {
		request.reply <- inputAccepted{err: err}
		return
	}
	request.reply <- inputAccepted{itemID: request.item.ID}
	telemetry.GetLogger(ctx).Info("input accepted",
		"openvaala.input.item_id", request.item.ID, "openvaala.input.id", request.inputID, "mode", request.mode)
	// 4. 空闲时直接分配本轮输入，由开轮发布剩余待办；运行中才发布新排队或补充的输入。
	if s.activeTurnID == "" {
		s.startNextTurn(ctx, events)
		return
	}
	if isSteer {
		s.wakeSteerWaiters(s.getUnreadSteerInputs())
	} else if !isAgentInputGroup(group) && request.mode == SessionInputModeInterrupt {
		s.interruptActiveTurn()
	}
	s.publishPendingInputs(events)
}

// handleCompactRequested 检查 Session 状态，空闲时启动只压缩的 Turn。
func (s *sessionImpl) handleCompactRequested(ctx context.Context, events chan<- SessionEvent, request compactRequested) {
	// 1. 已开始停止或所选模型不在目录里时回复错误；有活动 Turn 或排队的用户输入时回复 ErrSessionBusy。
	if s.stopReason != nil {
		request.reply <- compactAccepted{err: fmt.Errorf("session is stopping: %w", s.stopReason)}
		return
	}
	if err := s.validateSelectedModel(); err != nil {
		request.reply <- compactAccepted{err: err}
		return
	}
	if s.agentPaused || s.agentChange != nil || s.activeTurnID != "" || len(s.inbox.checkpoint.PendingUserInputs) > 0 {
		request.reply <- compactAccepted{err: ErrSessionBusy}
		return
	}
	// 2. 启动只压缩的 Turn，等首条 running 写完再回复调用方。
	if err := request.ctx.Err(); err != nil {
		request.reply <- compactAccepted{err: err}
		return
	}
	turnOpt := s.turnOpt
	turnOpt.TurnID, turnOpt.IsCompactOnly = defs.NewTurnID(), true
	if err := s.startTurn(ctx, events, turnOpt, nil, telemetry.SpanRef{}); err != nil {
		request.reply <- compactAccepted{err: err}
		return
	}
	request.reply <- compactAccepted{turnID: turnOpt.TurnID}
}

// getInputSkills 解析用户消息里用斜杠指令选中的 Skill。
func getInputSkills(item *defs.Item, skills []*skill.Skill, agentName string) ([]*skill.Skill, error) {
	// 1. 只处理用户提交的消息，其他来源返回空。
	if item.Message == nil || item.Message.From == nil || item.Message.From.Kind != defs.IdentityUser {
		return nil, nil
	}
	// 2. 扫描不是附件（IsContext）的文本里完整的斜杠指令，按出现顺序去重；显式 /skill: 指向不可用的 Skill 时返回错误。
	var selected []*skill.Skill
	seen := make(map[string]bool)
	for _, content := range item.Message.Content {
		if content == nil || content.Kind != defs.ContentText || content.Text == nil || content.Text.IsContext {
			continue
		}
		for _, token := range strings.Fields(content.Text.Text) {
			if !strings.HasPrefix(token, "/") {
				continue
			}
			name := strings.TrimPrefix(token, "/")
			explicit := strings.HasPrefix(name, "skill:")
			name = strings.TrimPrefix(name, "skill:")
			if !skill.IsNameValid(name) {
				continue
			}
			var found *skill.Skill
			for _, candidate := range skills {
				if candidate.Name == name {
					found = candidate
					break
				}
			}
			if found == nil {
				if explicit {
					return nil, fmt.Errorf("skill %q is not available for agent %q", name, agentName)
				}
				continue
			}
			if !seen[name] {
				selected = append(selected, found)
				seen[name] = true
			}
		}
	}
	return selected, nil
}

// handleSteerTakeRequested 交出活动 Turn 挂着的补充输入，按请求停止接收。
func (s *sessionImpl) handleSteerTakeRequested(events chan<- SessionEvent, request steerTakeRequested) {
	// 1. 借出未读补充组的副本，待办归属保持不变。
	if request.turnID == "" || request.turnID != s.activeTurnID {
		request.reply <- steerTaken{err: errors.New("turn is no longer running")}
		return
	}
	var items [][]*defs.Item
	if s.stopReason == nil {
		items = s.inbox.TakeSteer(request.turnID)
	}
	// 2. 无补充且 Turn 请求收尾时停止接收。
	if request.finish && len(items) == 0 {
		s.acceptingSteer = false
	}
	s.publishPendingInputs(events)
	request.reply <- steerTaken{groups: items}
}

// handleSteerWaitRequested 有未读补充时回复副本，否则登记等待者。
func (s *sessionImpl) handleSteerWaitRequested(request steerWaitRequested) {
	// 1. 已停止、无活动轮或有未读补充时立即回复。
	groups := s.getUnreadSteerInputs()
	if s.stopReason != nil || s.activeTurnID == "" || len(groups) > 0 {
		request.reply <- cloneInputGroups(groups)
		return
	}
	s.steerWaiters = append(s.steerWaiters, request.reply)
}

// getUnreadSteerInputs 取尚未借出的活动轮补充组。
func (s *sessionImpl) getUnreadSteerInputs() defs.SessionInputBatch {
	// 1. 从已分配待办中过滤借出的组。
	inputs := s.inbox.checkpoint.TurnInputs
	if s.stopReason != nil || inputs == nil || inputs.TurnID != s.activeTurnID {
		return nil
	}
	return s.inbox.getUnreadSteerInputs()
}

// handleTurnFinished 保存未交接补充的回队结果，再安排下一轮。
func (s *sessionImpl) handleTurnFinished(ctx context.Context, events chan<- SessionEvent, finished turnFinished) {
	// 1. 登记已结束的轮，释放运行状态和等待者。
	if finished.turnID != s.activeTurnID {
		panic(fmt.Sprintf("Turn %q finished while %q is active", finished.turnID, s.activeTurnID))
	}
	s.lastTurnID = finished.turnID
	s.lastTurnStatus = finished.status
	s.lastTurnContextUsage = finished.contextUsage
	s.cancelActiveTurn(nil)
	s.activeTurnID = ""
	s.cancelActiveTurn = nil
	s.acceptingSteer = false
	s.wakeSteerWaiters(nil)

	// 2. 终态没保存或 Session 正在停止时不改变持久待办。
	if errors.Is(finished.err, turn.ErrTurnUnsettled) || finished.status == "" && ctx.Err() == nil && s.stopReason == nil {
		s.stop(finished.err)
	}
	if s.stopReason != nil || ctx.Err() != nil {
		s.publishPendingInputs(events)
		return
	}
	// 3. 终态写成后，把未交接的补充放回队首，再安排下一轮。
	if err := s.inbox.ReturnUnconfirmed(ctx, finished.turnID); err != nil {
		s.stop(err)
		return
	}
	s.publishPendingInputs(events)
	if err := s.inbox.PruneCheckpoints(ctx); err != nil {
		s.stop(err)
		return
	}
	s.startNextTurn(ctx, events)
}

// startNextTurn 从收件箱分配输入并启动普通 Turn。
func (s *sessionImpl) startNextTurn(ctx context.Context, events chan<- SessionEvent) {
	// 1. 空闲时分配新轮的输入；没有可投递批次时等待后续请求。
	if s.agentPaused || s.stopReason != nil || ctx.Err() != nil || s.activeTurnID != "" {
		return
	}
	turnID := defs.NewTurnID()
	opening, parentSpan, err := s.inbox.TakeTurnInput(ctx, turnID)
	if err != nil {
		s.stop(err)
		return
	}
	if len(opening) == 0 {
		return
	}
	// 2. 启动已经分配开场的 Turn。
	turnOpt := s.turnOpt
	turnOpt.TurnID = turnID
	if err := s.startTurn(ctx, events, turnOpt, opening[0].Items, parentSpan); err != nil {
		s.stop(err)
	}
}

// startTurn 装配并启动 Turn，登记活动轮并转发该轮事件。
func (s *sessionImpl) startTurn(ctx context.Context, events chan<- SessionEvent, turnOpt turn.TurnOpt, turnInput []*defs.Item, parentSpan telemetry.SpanRef) error {
	// 1. 恢复已有记录时只查原模型；尚未写 running 时才按 Session 的选择开轮。
	turnID := turnOpt.TurnID
	var turnResume turn.TurnResume
	if turnOpt.Resume != nil {
		turnResume = *turnOpt.Resume
	}
	var turnSelection defs.ModelSelection
	if turnResume.Record != nil {
		turnSelection = turnResume.Record.Model
		turnOpt.Model = s.opt.Models[turnSelection.Ref]
	} else {
		var found bool
		turnOpt.Model, turnSelection.ReasoningEffort, found = defs.GetSelectedModel(s.opt.Models, s.selectedModel, s.opt.Agent.Model)
		if !found {
			if !turnResume.StopRequested {
				return s.validateSelectedModel()
			}
			turnSelection = s.selectedModel
			if turnSelection.Ref == (defs.ModelRef{}) {
				turnSelection.Ref = s.opt.Agent.Model
			}
			turnOpt.Model = &defs.ModelDefinition{Ref: turnSelection.Ref}
		}
		turnSelection.Ref = turnOpt.Model.Ref
	}
	turnOpt.ReasoningEffort = turnSelection.ReasoningEffort
	if turnOpt.Model != nil {
		turnOpt.CompactModel = defs.GetCompactModel(s.opt.Models, s.opt.Agent.CompactModel, turnOpt.Model)
	} else {
		turnOpt.CompactModel = s.opt.Models[s.opt.Agent.CompactModel]
	}
	turnOpt.PreviousModel, turnOpt.PreviousContextUsage, turnOpt.PreviousExecutors = s.lastTurnModel, s.lastTurnContextUsage, s.lastTurnExecutors
	turnOpt.Environments, turnOpt.DefaultExecutorID = s.opt.EnvironmentsManager.GetEnvironments()
	// 2. 按本轮模型的套件和 Agent 的工具配置创建工具执行器。
	toolExecutorOpt := executor.NewToolExecutorOpt(s.opt.EnvironmentsManager, s.opt.AgentTools...)
	toolExecutorOpt.SessionTools = s.sessionTools
	toolExecutorOpt.ToolNames = s.opt.Agent.ToolNames
	toolExecutorOpt.HarnessToolProfile = turnOpt.Model.GetHarnessToolProfile()
	toolExecutorOpt.MCPServerIDs = s.opt.Agent.MCPServerIDs
	toolExecutorOpt.CodeModeEnabled = s.opt.Agent.CodeModeEnabled
	toolExecutorOpt.Hooks = s.opt.Hooks
	toolExecutorOpt.Session = s.opt.Session
	toolExecutor, err := executor.NewToolExecutor(toolExecutorOpt)
	if err != nil {
		return err
	}
	turnOpt.ToolExecutor = toolExecutor
	// 3. 普通轮只接收自己的开场；恢复已写 running 的旧轮不再注入启动 hook。
	if !turnOpt.IsCompactOnly {
		s.lastTurnModel = turnSelection.Ref
		if turnResume.Record == nil {
			s.lastTurnExecutors = executor.GetTurnExecutors(turnOpt.Environments)
			turnOpt.HookStartSource = s.pendingHookStartSource
			turnOpt.ContextItems, s.pendingContextItems = s.pendingContextItems, nil
			turnOpt.AgentChange, s.agentChange = s.agentChange, nil
			turnOpt.ForkParent = s.opt.ForkParent
			if turnOpt.AgentChange != nil {
				turnOpt.PreviousContextUsage = nil
			}
		}
		s.pendingHookStartSource = ""
	}
	// 4. 启动 Turn；新手动轮首写失败时等 Turn 返回并停止 Session。
	var runningReply chan error
	if turnOpt.IsCompactOnly && turnResume.Record == nil {
		runningReply = make(chan error, 1)
		turnOpt.RunningReply = runningReply
	}
	turnInstance, err := turn.NewTurn(&turnOpt)
	if err != nil {
		return err
	}
	turnCtx, cancel := context.WithCancelCause(telemetry.ContextWithParentSpan(ctx, parentSpan))
	turnEvents := make(chan turn.TurnEvent)
	var result turn.TurnResult
	var runErr error
	var turnRun sync.WaitGroup
	turnRun.Go(func() {
		result, runErr = turnInstance.Run(turnCtx, turnInput, turnEvents)
		close(turnEvents)
	})
	if runningReply != nil {
		if err := <-runningReply; err != nil {
			turnRun.Wait()
			cancel(nil)
			s.stop(runErr)
			return err
		}
	}

	// 5. 登记活动轮，更新已分配或恢复轮的待办列表。
	s.activeTurnID = turnID
	s.cancelActiveTurn = cancel
	s.acceptingSteer = !turnOpt.IsCompactOnly && !turnResume.StopRequested
	if runningReply == nil {
		s.publishPendingInputs(events)
	}

	// 6. 先发布启动，再转发 Turn 事件和结束结果。
	s.tasks.Go(func() {
		events <- &SessionTurnStarted{TurnID: turnID, Model: turnSelection}
		for event := range turnEvents {
			events <- newSessionEvent(turnID, event)
		}
		turnRun.Wait()
		if result.Status != "" {
			events <- &SessionTurnFinished{
				TurnID:           turnID,
				InputItems:       result.InputItems,
				Status:           result.Status,
				Outputs:          result.Outputs,
				FinalModelCallID: result.FinalModelCallID,
				Err:              runErr,
			}
		}
		s.turnEvents <- turnFinished{
			turnID:       turnID,
			status:       result.Status,
			contextUsage: result.ContextUsage,
			err:          runErr,
		}
	})
	return nil
}

// validateSelectedModel 检查 Session 所选模型在目录里，不在时返回让用户重新选择的错误。
func (s *sessionImpl) validateSelectedModel() error {
	// 1. 查询所选模型，没选过时用 Agent 默认模型；找不到时按有没有选过返回不同的错误。
	if _, _, found := defs.GetSelectedModel(s.opt.Models, s.selectedModel, s.opt.Agent.Model); found {
		return nil
	}
	if s.selectedModel.Ref == (defs.ModelRef{}) {
		return errors.New("no model is configured; choose a model")
	}
	return fmt.Errorf("model %s is not configured; choose another model", s.selectedModel.Ref)
}

// stop 记下服务或持久化错误，停止调度并取消活动 Turn。
func (s *sessionImpl) stop(err error) {
	// 1. 合并停止原因，保留已持久化的输入归属并取消还在执行的 Turn。
	s.stopReason = errors.Join(s.stopReason, err)
	s.acceptingSteer = false
	if s.cancelActiveTurn != nil {
		s.cancelActiveTurn(err)
	}
}

// wakeSteerWaiters 回复全部 WaitSteer 等待者并清空登记。
func (s *sessionImpl) wakeSteerWaiters(items defs.SessionInputBatch) {
	// 1. 给每个等待者回复一份未读输入的副本，再清空登记；items 为 nil 表示 Turn 已结束。
	for _, waiter := range s.steerWaiters {
		waiter <- cloneInputGroups(items)
	}
	s.steerWaiters = nil
}

// getStatus 在事件循环里汇总当前状态、排队输入数和最近 Turn。
func (s *sessionImpl) getStatus() SessionStatus {
	// 1. 填写活动 Turn、排队输入和上下文数量、最近 Turn；已开始停止时为 stopping，否则有活动 Turn 时为 running，都没有时为 idle。
	status := SessionStatus{
		State:                   SessionStateIdle,
		ActiveTurnID:            s.activeTurnID,
		PendingInputCount:       s.inbox.GetPendingInputCount(),
		PendingContextItemCount: len(s.pendingContextItems),
		LastTurnID:              s.lastTurnID,
		LastTurnStatus:          s.lastTurnStatus,
	}
	if s.activeTurnID != "" {
		status.State = SessionStateRunning
	}
	if s.stopReason != nil {
		status.State = SessionStateStopping
	}
	return status
}

// interruptActiveTurn 以用户停止原因取消活动轮并停止接收补充。
func (s *sessionImpl) interruptActiveTurn() {
	// 1. 只取消已登记的目标轮。
	if s.cancelActiveTurn != nil {
		s.acceptingSteer = false
		s.cancelActiveTurn(turn.ErrTurnInterrupted)
	}
}

// openLatestTurn 核对本 Session 的 metadata、输入归属和进度，优先启动原轮。
func (s *sessionImpl) openLatestTurn(ctx context.Context, events chan<- SessionEvent) error {
	// 1. 以 metadata 日志中的最近 Turn 为准，修复索引，恢复上轮状态。
	conversationID, sessionID := s.opt.Session.ConversationID, s.opt.Session.ID
	latest, err := s.opt.Query.GetLatestLoggedTurn(ctx, conversationID, sessionID)
	if err != nil {
		return fmt.Errorf("read latest Session Turn: %w", err)
	}
	turnOpt := s.turnOpt
	if latest != nil {
		if err := s.opt.Mutation.ReindexLoggedTurn(ctx, *latest); err != nil {
			return err
		}
		s.lastTurnID = latest.ID
		s.lastTurnContextUsage = latest.ContextUsage
		s.lastTurnModel = latest.Model.Ref
		s.lastTurnExecutors = latest.Executors
		if latest.Status != defs.TurnStatusRunning {
			s.lastTurnStatus = latest.Status
		}
		// 2. 只读未完成轮，或已终结但仍留有该轮待办的日志尾部。
		inputs := s.inbox.checkpoint.TurnInputs
		var rows []dao.LoggedItem
		if latest.Status == defs.TurnStatusRunning || inputs != nil && inputs.TurnID == latest.ID {
			rows, err = turn.GetLoggedTurnItems(ctx, s.opt.Query, *latest)
			if err != nil {
				return err
			}
		}
		if err := s.inbox.reconcileTurnInputs(ctx, *latest, rows); err != nil {
			return err
		}
		if latest.Status == defs.TurnStatusRunning {
			if inputs != nil && inputs.TurnID != latest.ID {
				return fmt.Errorf("running Turn %q conflicts with allocated Turn %q", latest.ID, inputs.TurnID)
			}
			turnOpt.TurnID, turnOpt.IsCompactOnly = latest.ID, latest.IsCompactOnly
			checkpoint, err := s.opt.Query.GetTurnCheckpoint(ctx, conversationID, sessionID, latest.ID)
			if err != nil {
				return err
			}
			turnOpt.Resume = &turn.TurnResume{
				Record:     latest,
				Checkpoint: checkpoint,
				Items:      rows,
			}
			if checkpoint != nil && checkpoint.Request != nil && checkpoint.Request.Compaction != nil {
				turnOpt.Resume.CompactModel = s.opt.Models[checkpoint.Request.Compaction.CompactModelRef]
			}
		}
	}
	next := &s.inbox.checkpoint
	// 3. 已分配但未写 running 时沿用原 ID；没有原轮时按原队列规则开轮。
	if turnOpt.TurnID == "" && next.TurnInputs != nil {
		turnOpt.TurnID = next.TurnInputs.TurnID
		checkpoint, err := s.opt.Query.GetTurnCheckpoint(ctx, conversationID, sessionID, turnOpt.TurnID)
		if err != nil {
			return err
		}
		if checkpoint != nil {
			return fmt.Errorf("allocated Turn %q has progress without a running record", turnOpt.TurnID)
		}
		if next.TurnInputs.OpeningInput == nil && next.StopRequestedTurnID != turnOpt.TurnID {
			return fmt.Errorf("allocated Turn %q has no opening input", turnOpt.TurnID)
		}
	}
	if next.StopRequestedTurnID != "" && next.StopRequestedTurnID != turnOpt.TurnID {
		return fmt.Errorf("stop request for Turn %q has no matching allocation or running record", next.StopRequestedTurnID)
	}
	if turnOpt.TurnID == "" {
		s.startNextTurn(ctx, events)
		return s.stopReason
	}
	if next.StopRequestedTurnID == turnOpt.TurnID {
		if turnOpt.Resume == nil {
			turnOpt.Resume = &turn.TurnResume{}
		}
		turnOpt.Resume.StopRequested = true
	}
	var opening []*defs.Item
	if inputs := next.TurnInputs; !turnOpt.IsCompactOnly && inputs != nil && inputs.TurnID == turnOpt.TurnID && inputs.OpeningInput != nil {
		opening = inputs.OpeningInput.Items
	}
	return s.startTurn(ctx, events, turnOpt, opening, telemetry.SpanRef{})
}

// handleSteerInputRequested 将排队用户输入移到指定轮的补充尾部。
func (s *sessionImpl) handleSteerInputRequested(ctx context.Context, events chan<- SessionEvent, request steerInputRequested) {
	// 1. 校验活动轮并移动输入，写成功后唤醒等待者。
	if request.turnID == "" || request.turnID != s.activeTurnID || !s.acceptingSteer {
		request.reply <- errors.New("turn is no longer accepting input")
		return
	}
	if err := s.inbox.SteerInput(ctx, request.itemID, request.turnID); err != nil {
		request.reply <- err
		return
	}
	s.wakeSteerWaiters(s.getUnreadSteerInputs())
	s.publishPendingInputs(events)
	request.reply <- nil
}

// handleInterruptTurnWithInputRequested 将选中输入与旧未读补充同批置顶并取消旧轮。
func (s *sessionImpl) handleInterruptTurnWithInputRequested(ctx context.Context, events chan<- SessionEvent, request interruptTurnWithInputRequested) {
	// 1. 校验活动轮，保存待办和停止请求后取消旧轮。
	if request.turnID == "" || request.turnID != s.activeTurnID || s.stopReason != nil {
		request.reply <- errors.New("turn is no longer running")
		return
	}
	if err := s.inbox.InterruptTurnWithInput(ctx, request.turnID, request.itemID); err != nil {
		request.reply <- err
		return
	}
	s.interruptActiveTurn()
	s.publishPendingInputs(events)
	request.reply <- nil
}

// handleWithdrawInputRequested 原子取走普通排队或未读补充中的用户输入组。
func (s *sessionImpl) handleWithdrawInputRequested(ctx context.Context, events chan<- SessionEvent, request withdrawInputRequested) {
	// 1. 移除完整输入组，保存后发布待办。
	if s.stopReason != nil {
		request.reply <- inputWithdrawn{err: fmt.Errorf("session is stopping: %w", s.stopReason)}
		return
	}
	items, err := s.inbox.Withdraw(ctx, request.itemID)
	if err == nil {
		s.publishPendingInputs(events)
	}
	request.reply <- inputWithdrawn{items: items, err: err}
}

// publishPendingInputs 发布未读补充及普通队列中的轻量用户列表。
func (s *sessionImpl) publishPendingInputs(events chan<- SessionEvent) {
	// 1. 汇总可操作的用户输入，附上接收补充的活动轮。
	pendingInputs := SessionPendingInputs{Inputs: make([]PendingInput, 0)}
	if s.acceptingSteer {
		pendingInputs.SteerTurnID = s.activeTurnID
	}
	if s.stopReason == nil {
		pendingInputs.Inputs = s.inbox.GetPendingUsers()
	}
	events <- &SessionPendingInputsUpdated{PendingInputs: pendingInputs}
}
