package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"sync/atomic"
	"time"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/mygo/ui/editor"
	"github.com/VaalaCat/openvaala/internal/config"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/agent/agent_context"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/storage"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
)

// ---- Session 阅读请求 ----

type readingTarget struct {
	server         *serverConnection
	ConversationID defs.ConversationID
	SessionID      defs.SessionID
	Request        uint64
}

// ---- Desktop 对话与分屏状态 ----

// conversationLink 保存一次对话链接点击的来源、目标和窗口坐标。
type conversationLink struct {
	workspace *desktopConversation
	address   string
	at        ui.Point
}

// desktopConversation 持有对话共享信息和中间区布局。
type desktopConversation struct {
	referenceOpen       ui.Signal[bool]          // 本工作区的悬浮评论卡是否打开？
	referenceEdit       *referenceEdit           // 从捕获选区起保留到离场结束。
	landingPart         ui.Signal[*defs.Content] // 本次确认后落入的草稿项。
	agentSearchOpen     ui.Signal[bool]
	agentSearch         ui.Signal[string]
	agentRunStarts      map[defs.SessionID]int64
	sessionInfosChanged ui.Signal[struct{}] // 只刷新会话树。
	// tabListChanged 通知标签选择、顺序和分屏布局的订阅者。
	tabListChanged ui.Signal[struct{}]
	server         *serverConnection
	record         defs.Conversation
	sessionInfos   []runtime.SessionRuntimeInfo
	layout         *desktopPane
	selectedPane   *desktopPane // 最近进入的组。
	lastSessionTab *sessionTab  // 切到终端时继续供会话面板使用。
	layoutChanged  bool
}

// desktopPane 是分屏树的节点；分支持有方向、百分比和两个节点，叶子持有标签及选中项。
type desktopPane struct {
	direction        kit.SplitDirection
	ratio            float32
	first, second    *desktopPane
	tabs             []desktopTab
	selectedTabIndex int
	noticeAnchor     func() ui.Rect
	// sessionOpenSeq 标记分屏中最近一次打开 Session 的操作。
	sessionOpenSeq uint64
}

type desktopTab interface{ isDesktopTab() }

// ---- Desktop 对话顶栏展示 ----

// conversationLocationHeader 是已有对话的项目和工作位置展示内容。
type conversationLocationHeader struct {
	project, location string
	icon              *ui.SVG
}

// ---- Session 阅读状态 ----

// messageReadingPosition 保存离开对话时的可见行和滚动位置。
type messageReadingPosition struct {
	key    string
	atEnd  bool
	scroll *ui.ScrollState
}

// sessionTab 接收一个会话的订阅、分页结果及阅读操作。
// ── Session 上下文阅读 ──
type contextPage int

const (
	contextUsagePage contextPage = iota
	contextSessionPage
	contextRawPage
)

type contextGroup struct {
	tokens int
	items  []agent_context.ItemTokens
}

type sessionTab struct {
	pinRequested   bool                 // 本次提交的提问行就绪，下一帧滚至顶部。
	pinnedTurn     string               // 要留屏的提问行键。
	submittedItems map[defs.ItemID]bool // 等待显示的本机输入，值表示是否排队或插话。

	itemsChanged         ui.Signal[struct{}] // 消息、分页及轮次记录。
	pendingInputsChanged ui.Signal[struct{}] // 排队条目与允许插话的轮次。
	activeTurnChanged    ui.Signal[struct{}] // 活动轮或运行状态变化。
	contextUsageChanged  ui.Signal[struct{}] // 用量和上下文详情。
	readErrorsChanged    ui.Signal[struct{}] // 右栏的读取错误。
	queueExpanded        *ui.Signal[bool]    // 随会话保留用户选择。
	historySource        string              // 重订阅只在切换历史来源时丢弃提问位置。
	optionsChanged       ui.Signal[struct{}] // 执行 Agent、模型和选项。
	files                sessionFiles
	workspace            *desktopConversation
	readingCtx           context.Context
	cancelReading        context.CancelFunc
	openDone             <-chan struct{}
	sessionID            defs.SessionID
	readingRequest       uint64
	composer             *sessionComposer
	agentSwitching       bool
	historySyncing       bool
	historyPageRequest   uint64
	modelRequest         uint64
	models               runtime.ModelList
	modelLoading         bool
	modelError           error // 最近一次读取模型列表失败的错误。
	modelsLoaded         bool
	externalMoreOpen     ui.Signal[bool]

	externalOptions        *defs.ExternalOptions
	externalCommands       []defs.ExternalCommand
	externalCapabilities   *defs.ExternalCapabilities
	trajectoryMode         ui.Signal[bool]
	trajectoryReading      trajectoryReading
	trajectoryTurnsChanged ui.Signal[struct{}]
	trajectory             *trajectory // 只在轨迹阅读区挂载时维护行和请求。
	items                  []viewItem
	displayedHistory       []viewItem // 重订阅的尾页就绪前保留上一页画面。
	toolProgress           map[string]*ui.Signal[string]
	pendingInputs          session.SessionPendingInputs
	turns                  map[defs.TurnID]defs.Turn
	readingReady           bool
	historyPageSeams       map[defs.ItemID]bool
	itemCursor             storage.Ordinal
	historyRestoring       bool
	historyLoading         bool
	historyError           error
	itemLocation           ui.Signal[sessionItemLocation]
	locatedRow             ui.Signal[string]
	replyJump              ui.Signal[*defs.ReferenceContent]
	replyLocated           bool
	messageList            *ui.ListElement[messageRow, string]
	messageReading         *messageReadingPosition
	messageViewport        ui.Rect
	itemExpanded           map[string]bool
	processDetailsItem     ui.Signal[defs.ItemID]
	processDetailsOpen     ui.Signal[bool]
	inspectedItem          string
	inspectedJSONTab       int
	inspectionChanged      ui.Signal[struct{}]
	contextPage            contextPage
	contextExpanded        [6]bool
	contextUsage           *runtime.SessionContextUsage
	sessionDetails         *conversation.SessionDetails
	contextLoading         bool
	sessionDetailsLoading  bool
	turnsLoading           bool

	turnRecordsError error // 已显示消息关联轮次的读取错误。
	turnListError    error // 轮次列表的读取错误。

	contextUsageError   error // 上下文用量的读取错误。
	sessionDetailsError error // 会话详情的读取错误。

	turnCursor      dao.RecordCursor[defs.TurnID]
	turnIDs         []defs.TurnID
	messageMenuItem viewItem
}

// ---- Session 文件面板 ----

type sessionFiles struct {
	treePercent    float32
	selectedPath   string
	selectedChange bool
	directories    map[string]*fileDirectory // 已展开的层；收起即移除。
	status         runtime.GitStatusResult
	statusError    error
	statusRequest  uint64
}
type fileDirectory struct {
	result  runtime.ListFilesResult
	err     error
	loading bool
}

// ---- 工作区文件标签 ----

type fileTab struct {
	focusRequested bool
	*fileDocument
	workspace      *desktopConversation
	location       defs.FileLocation
	state          editor.State
	referenceLines *editor.LineBackground
	referenceSince time.Time
	preview        kit.ImagePreviewState
	comparison     *editor.DiffState
}

// fileDocument 保存同一文件各分屏共享的草稿、磁盘基线和保存结果。
type fileDocument struct {
	buffer         *editor.Buffer
	disk           runtime.ReadFileResult
	image          ui.ImageSource
	conflict       *runtime.ReadFileResult
	loaded, busy   bool
	err            error
	checkedVersion uint64
	dirty          bool
}
type diffTab struct {
	focusRequested bool
	workspace      *desktopConversation
	location       defs.FileLocation
	change         runtime.GitFileChange
	state          *editor.DiffState
	unavailable    string
	cwd            string // 此次 git/status 的工作目录；恢复布局后由首次读取确定。
	err            error
	request        uint64
	loaded         bool
}

// ---- Conversation 打开请求 ----

// conversationOpening 在交接完成前持有目标根标签和待提交的首屏。
type conversationOpening struct {
	tab                *sessionTab
	requestedSessionID defs.SessionID
	conversationSynced bool
	firstPage          <-chan conversationFirstPage
	openError          error
	// showLoading 是否超过首屏等待缓冲？
	showLoading bool
	stopLoading context.CancelFunc
}

// ---- Session 输入区状态 ----

// sessionModelChoice 保存模型目录的一条候选及其目标执行者。
type sessionModelChoice struct {
	Agent runtime.AgentInfo
	Model *defs.ModelDefinition
}

// sessionControlKey 只记录会改变模型入口、选择内容及可用性的状态。
type sessionControlKey struct {
	agent, executor, directory                                      string
	modelFailure                                                    string
	external, draftExternalModel                                    string
	models                                                          *defs.ModelDefinition
	count, agents                                                   int
	loading, ready, switching, detached, connected, narrow, running bool
}

// sessionComposer 保存主标签输入区的模型选项和交互状态。
type sessionComposer struct {
	draft                  *conversationDraft
	compacting             bool
	recalledOffset         int
	recalledMessage        string
	composerCaret          int
	composerRequestedCaret int
	composerCaretRequested bool
	composerHandle         ui.Element
	composerSelection      func() (int, int)
	composerClock          func() time.Time
	focusOnMount           bool // 切到尚未挂载的主标签时，仅在挂载时聚焦一次。
}

// ---- Conversation 首屏结果 ----

// conversationFirstPage 是根会话的首屏历史。
type conversationFirstPage struct {
	history    runtimeclient.ListItemsResult
	historyErr error
}

// ---- Composer 引用编辑 ----

// referenceEdit 保存一次移动端引用操作的来源和评论。
type referenceEdit struct {
	origin      ui.Rect                  // 打开时按钮或浏览器元素的窗口矩形。
	refs        []*defs.ReferenceContent // 新建引用时的选区快照。
	existing    *defs.Content            // 编辑时的原草稿项。
	comment     ui.Signal[string]        // 尚未确认的评论。
	browser     *browserTab              // 新建浏览器元素引用时的截图来源。
	landingChip ui.Element               // 已布局的目标引用卡。
}

// ---- Composer 草稿 ----

type draftKey struct {
	ServerID       string
	ConversationID defs.ConversationID
}
type conversationDraft struct {
	draftChanged ui.Signal[struct{}] // 本草稿的正文、附件和引用。
	// InputID 在同一份草稿未确认时保留，内容改变或发送成功后清空。
	InputID defs.InputID
	Content []*defs.Content
	Files   map[*defs.Content]*draftFile
	Pending bool
	// resumeSelection 记录草稿换页后首次挂载时要恢复的选区。
	resumeSelection *[2]int
	// 提交时刻随草稿迁移；回执时刻只供发送按钮过渡使用。
	sendStarted, sendAcknowledged time.Time
	Error                         string
	// NeedsProvider 为真时 Error 是「还没有模型服务」，输入区在它旁边给出「添加模型服务」入口。
	NeedsProvider bool
}

// draftFile 保存仍在读取、等待上传或上传失败的草稿附件。
type draftFile struct {
	changed  ui.Signal[struct{}] // 仅通知这张附件的读取与上传结果。
	uploadID string
	data     []byte
	loading  bool
	err      error
}

// ---- Session 消息行 ----

type replyRow struct {
	followedByProcess func() bool
	row               ui.ListRow
	openComment       func(ui.Rect, []*defs.ReferenceContent)
}

type viewItem struct {
	processDetailsSheet  bool                 // 同一条记录在过程详情抽屉中绘制。
	toolArgumentsChanged *ui.Signal[struct{}] // 生成中的参数只通知当前调用的阅读器。
	revision             uint64               // 原地追加文本时递增。
	reasoningStarted     time.Time            // 仅记录本机收到的思考开始事件。
	reasoningDuration    time.Duration        // 只有同一思考的开始和完成事件齐全时才展示。
	Item                 *defs.Item
	Ordinal              storage.Ordinal
	ItemIndex            int
	Streaming            bool
}

// ---- Desktop 确认请求 ----

type confirmation struct {
	agentTab         *sessionTab
	previousAgent    string
	agentRequest     runtimeprotocol.SetSessionAgentParams
	closingWorkspace *desktopConversation
	closingTab       desktopTab
	Kind             string
	Conversation     defs.Conversation
	ItemID           defs.ItemID
	TurnID           defs.TurnID
	ProviderID       string
	ExecutorID       string
	Executor         defs.ExecutorConfig
	Page             string
	Name             string
	ServerID         string
	Server           *serverConnection
	Location         defs.WorkLocation
}

// ---- Executor 编辑原文 ----

// executorDraft 保存设置 → Executor 页中正在编辑的 local 或 SSH 表单字段。
type executorDraft struct {
	ReadOnly            *conversation.ExecutorDetails
	Kind                defs.ExecutorKind
	Capabilities        []defs.ExecutorCapability
	DefaultCapabilities bool
	Shell               string
	OfflineKeep         string
	OfflineWait         string
	EditingID           string
	ID                  string
	Description         string
	Address             string
	IdentityFile        string
	WorkspaceDirectory  string
	IDError             string
	VNCAddress          string
	VNCPassword         string
}

// ---- Desktop 远端服务器编辑草稿 ----

// serverFormDraft 保存「管理服务器」弹窗里新增或编辑远端服务器的表单原文与解析反馈。
type serverFormDraft struct {
	EditingID   string
	Name        string
	URL         string
	Token       string
	ShowToken   bool
	ParsedURL   string
	IsWorldLink bool
	URLError    string
}

// ---- Composer 技能补全 ----

// skillCatalogKey 区分技能来源和是否包含禁用项；已有对话的来源由 ConversationID 决定。
type skillCatalogKey struct {
	ConversationID  defs.ConversationID
	AgentName       string
	ExecutorID      string
	Directory       string
	IncludeDisabled bool
}

// skillCatalog 是一个来源下 skill/list 的结果，由 Desktop 在主线程持有；同一来源只请求一次。
type skillCatalog struct {
	Skills  []skill.SkillInfo
	Loading bool
	Err     error
}

// ---- WorkLocation 目录输入 ----

// directoryListing 是目录输入框当前的建议来源：Parent 标识一次 executor/listDirectories 请求。
type directoryListing struct {
	Parent, Directory string
	Names             []string
	Loading           bool
	Err               error
}

// ---- Desktop 图片资源 ----

type imageAttachment struct {
	Content *defs.Content
	Bitmap  *ui.Bitmap
	Bytes   int
}

type imageResource struct {
	Source  ui.ImageSource
	Loading bool
	Err     error
	changed ui.Signal[struct{}] // 只通知正在显示这张图片的视图。
}

// imageResourceKey 标识全局网络图片或特定服务上会话的磁盘图片。
type imageResourceKey struct {
	url      string
	server   *serverConnection
	location defs.FileLocation
}

// imageHTTPError 是图片地址返回非 200 状态时的加载错误。
type imageHTTPError struct{ Status int }

// Error 返回带状态码的原文。
func (e *imageHTTPError) Error() string { return fmt.Sprintf("image HTTP %d", e.Status) }

// errUnsupportedImageURL 表示图片地址无法用于网络下载或会话文件读取。
var errUnsupportedImageURL = errors.New("unsupported image URL")

var errImageFileTooLarge = errors.New("image file exceeds file/read limit")
var errUnsupportedImageFile = errors.New("unsupported image file")

// errInvalidImageDataURL 表示 data URL 缺少数据部分。
var errInvalidImageDataURL = errors.New("invalid image data URL")

// ---- Settings 设置行 ----

// settingInputOpt 是设置行里输入框的选项；Error 非空时显示在输入框下方并把边线改成危险色。
type settingInputOpt struct {
	AutoFocus                          bool
	OnSubmit                           func()
	Password, ReadOnly, RevealPassword bool
	Error, Placeholder                 string
}

// keyValueDraft 保存一行输入原文，名称和值都可以在编辑中留空。
type keyValueDraft struct{ Name, Value string }

type keyValueSectionOpt struct{ addLabel, addHint, removeLabel string }

// ---- Agent 设置 ----

type agentSettingsDraft struct {
	definition                                 defs.AgentConfig
	editingName, kind, command, args, maxSteps string
	env                                        []*keyValueDraft
}

// ---- Provider 编辑原文 ----

type providerDraft struct {
	HarnessToolProfile                  string
	ClearReasoningOnErrors              []string
	ID, Protocol, BaseURL, APIKey       string
	EditingID, DefaultModelKey, IDError string
	Endpoints                           map[string]string
	Headers                             []*keyValueDraft
	Models                              []*providerModelDraft
	RemovedModels                       map[string]*providerModelDraft
}

type providerModelDraft struct {
	original                                                                                                                                                 defs.ProviderModelConfig
	HarnessToolProfile                                                                                                                                       string
	ClearReasoningOnErrors                                                                                                                                   []string
	Description                                                                                                                                              string
	Key, Alias, UpstreamModel, DisplayName, Protocol, ContextWindow, MaxOutputTokens, Thinking, ReasoningEfforts, DefaultReasoningEffort, Inputs, MergeRoles string
	InheritReasoning, InheritInputs, InheritMerge                                                                                                            bool
	Error                                                                                                                                                    string
}

// ---- Desktop 派生消息行 ----

// toolCallRow 是决定工具卡片结构的调用、配对结果与轮次运行状态。
type toolCallRow struct {
	view    viewItem
	result  *defs.ToolResult
	running bool
}

// messageRow 是消息列表中的一行，Index 指向首条 Item；过程组包含首条，合并错误只含后续错误。
type messageRow struct {
	memberResults           []*defs.ToolResult // 组内工具按调用顺序配对的结果。
	role                    kit.MessageRowRole
	turn                    defs.TurnID
	view                    viewItem
	members                 []viewItem
	result                  *defs.ToolResult
	tailStatus              kit.TurnTailStatus
	running, status, pinned bool
	processContinuing       bool // 该组仍是运行轮次最后一条可见过程行。
	showRetry               bool // 错误和中断是否提供本轮重发入口。

	Tail                defs.TurnID // 非空表示本轮固定底栏。
	Key                 string
	Index               int
	ProcessGroupIndexes []int
	MergedErrors        []int
}

// ---- Sidebar 派生行 ----

// sidebarRow 是侧栏列表中的一行：Group 非空时是分组标题，否则是 Conversation 行。
type sidebarRow struct {
	Key   string
	Group string
	Entry dao.ConversationListEntry
}

// ---- Conversation 标题栏 ----

// sessionCrumb 是子 Session 标题栏面包屑的一级：点击切换阅读到这个 Session。
type sessionCrumb struct {
	SessionID defs.SessionID
	Name      string
}

// ---- Terminal 运行状态 ----

// terminalPhase 是终端标签所处的阶段。
type terminalPhase int

const (
	// terminalOpening 表示 terminal/open 已发出，还没有拿到终端 ID。
	terminalOpening terminalPhase = iota
	// terminalRunning 表示终端进程在 Executor 上运行，输入和尺寸变化会发给它。
	terminalRunning
	// terminalReconnecting 表示终端还在 serve 上运行，但这条连接尚未接入：连接断开后等重连，或刚从运行列表加成标签；输入被忽略。
	terminalReconnecting
	// terminalExited 表示进程已结束、serve 上已没有这个终端或打开失败；标签保留，输入被忽略。
	terminalExited
)

// terminalTab 是对话分屏树中的终端页，由窗口线程持有。
type terminalTab struct {
	workspace *desktopConversation
	// terminalID 是 serve 返回的终端 ID；打开完成前为空。
	terminalID string
	// executorID、directory 是终端所在的 Executor 与起始目录；打开成功后以 serve 返回的为准。
	executorID string
	directory  string
	// initialInput 只在新终端首次打开时预填，不随布局保存。
	initialInput string
	// initialInputTimer 等第一段输出后的空闲期，最迟在 initialInputDeadline 触发。
	initialInputTimer    *time.Timer
	initialInputDeadline time.Time
	initialInputDue      time.Time
	screen               ui.Element
	state                *kit.TerminalState
	// displayedTitle 是标签和工具栏正在显示的终端标题；titlePublishAt 为待发布标题的最早显示时间。
	displayedTitle string
	titlePublishAt time.Time
	phase          terminalPhase
	attachRequest  uint64
	attachPending  bool
	// receivedCursor 是已经写进 state 的输出位置；断线重连从这里续读，新屏幕是 0。
	receivedCursor uint64
	// isReplaying 是否正在回放接入时已有的输出？回放期间以及结束后的 100ms 内，终端的输入和尺寸变化不发给 serve。
	isReplaying bool
	// wasTruncated 这次回放是否遇到过 serve 已丢弃的输出？
	wasTruncated bool
	// attachedRows、attachedCols 是最近一次接入时 serve 上 PTY 的行列数；回放结束时与屏幕尺寸比较。
	attachedRows, attachedCols int
	focusRequested             bool
}

// ---- Desktop 元素本地状态键 ----

// outputScrollKey 是普通输出块在元素上保存滚动状态的键。
type outputScrollKey struct{}

// commandOutputScrollKey 是命令输出块在元素上保存滚动状态的键。
type commandOutputScrollKey struct{}

// patchScrollKey 是补丁块在元素上保存滚动状态的键。
type patchScrollKey struct{}

// jsonSourceKey 是 JSON 视图在元素上保存上次解析原文的键。
type jsonSourceKey struct{}

// jsonSourceCache 保存未变化的业务值和已编码源码。
type jsonSourceCache struct {
	Set    bool
	Value  any
	Source string
}

// settingsPageKey 是设置页在根元素上保存已显示页面的键。
type settingsPageKey struct{}

// settingsChangedKey 是设置页在根元素上保存页面切换时刻的键。
type settingsChangedKey struct{}

// userMessageListKey 是超长用户消息虚拟阅读列表在元素上保存滚动状态的键。
type userMessageListKey struct{}

// userMessageChunksKey 是超长用户消息在元素上缓存分段切片的键。
type userMessageChunksKey struct{}

// userMessageChunksCache 保存超长用户消息按行和长度切分后的结果，避免每帧重复拆分。
type userMessageChunksCache struct {
	Text   string
	Chunks []string
}

// toolSummaryCacheKey 是工具条目在元素上缓存标题摘要与失败判定的键。
type toolSummaryCacheKey struct{}

// toolSummaryCache 保存工具折叠态所需的摘要和失败标记，避免每帧重复解析 JSON。
type toolSummaryCache struct {
	Parts             []kit.ActivityPart
	FilePaths         []toolFilePath
	RequestedExecutor string
	Title, Language   string
	Status            defs.ToolCallStatus
	Streaming         bool
	Name, Arguments   string
	ResultContent     string
	ResultHasError    bool
	HasResult         bool
	Failed            bool
}

// toolFilePath 保存调用参数里的原始路径及工具结果已知的打开限制。
type toolFilePath struct {
	path     string
	openable bool
}

// toolDetailCacheKey 是工具展开详情缓存已解析参数与结果对象的键。
type toolDetailCacheKey struct{}

// toolDetailCache 保存工具展开态解析后的参数和结果表，只在原文变化时重算。
type toolDetailCache struct {
	Arguments     string
	ResultContent string
	Args          map[string]any
	Content       map[string]any
	HistoryJSON   json.RawMessage
	SessionStatus []json.RawMessage
}

// diffCacheKey 是补丁视图缓存拆行结果的键。
type diffCacheKey struct{}

// diffCache 保存补丁拆行和摘要，避免展开态每帧重复切分。
type diffCache struct {
	Patch   string
	Summary string
	Lines   []kit.PatchLine
}

// ---- Desktop 服务器连接 ----

// serverConnection 保存一个档案的客户端及其侧栏数据，由窗口主线程管理。
type serverConnection struct {
	// browserAttaches 是正在等待响应的接入数。
	browserAttaches int
	// earlyBrowserEvents 暂存先于接入回执到达主线程的通知。
	earlyBrowserEvents []runtimeclient.ClientEvent
	profileID          string
	serverID           string
	name               string
	url, token         string
	ctx                context.Context
	cancel             context.CancelFunc
	done               <-chan struct{}
	foregroundRelease  <-chan struct{}
	// foregroundEvents 标记事件投递时所属的右侧选择批次；0 表示只接收全局事件。
	foregroundEvents                                        atomic.Uint64
	client                                                  runtimeclient.Client
	connectedServer                                         runtimeEndpoint
	connectionState                                         runtimeclient.ConnectionState
	connectionError                                         error
	worldRoute                                              worldpeer.PeerRoute
	connecting, clientStopped                               bool
	connectionRequest                                       uint64
	projects                                                []runtimeprotocol.Project
	projectsRequest                                         uint64
	projectsLoading, projectsLoaded, projectListUnsupported bool
	refreshPagesOnConnect                                   bool
	projectsError                                           error
	projectPages                                            map[defs.WorkLocation]*sidebarConversationPage
	timePage, searchPage                                    *sidebarConversationPage
	runningKnown                                            bool
	runningConversations                                    []defs.ConversationID
	runningLocations                                        map[defs.ConversationID]*runningSidebarConversation
	unreadConversations                                     map[defs.ConversationID]bool

	// 终端列表和未完成的打开、关闭请求都属于这条连接。
	runningTerminals        []runtimeprotocol.TerminalItem
	terminalsKnown          bool
	openingTerminalRequests int
	closingTerminalIDs      []string

	// 当前连接的目录及分页。请求返回前保留最近一次成功的内容。
	agents                      []runtime.AgentInfo
	agentsRead                  <-chan serverListResult[[]runtime.AgentInfo]
	agentsRequested             bool
	agentsError                 error
	executors                   []conversation.ExecutorDetails
	executorsRead               <-chan serverListResult[[]conversation.ExecutorDetails]
	executorsRequested          bool
	executorsError              error
	executorSubscriptions       map[string]uint64
	executorSubscriptionRequest uint64
	recentConversations         []defs.Conversation
	recentRead                  <-chan serverListResult[runtimeclient.ListConversationsResult]
	recentRequested             bool
	skillSaving                 bool
	conversations               []dao.ConversationListEntry
	conversationCursor          dao.RecordCursor[defs.ConversationID]
	conversationError           error
	archivedRead                <-chan serverListResult[runtimeclient.ListConversationsResult]
	archivedRequested           bool
	archivedFromStart           bool
}

// serverListResult 将一次目录或分页 RPC 的结果交给窗口线程。
type serverListResult[T any] struct {
	value T
	err   error
}

// ---- Sidebar 项目和分页 ----

type sidebarProject struct {
	server  *serverConnection
	project runtimeprotocol.Project
}

type sidebarConversationPage struct {
	entries                     []dao.ConversationListEntry
	next                        dao.RecordCursor[defs.ConversationID]
	request                     uint64
	loading, loaded, retryReset bool
	err                         error
}

type sidebarConversation struct {
	server *serverConnection
	entry  dao.ConversationListEntry
}

type runningSidebarConversation struct {
	conversation defs.Conversation
}

// sidebarProjectRowID 区分不同档案为同一 Runtime 项目绘制的组头。
type sidebarProjectRowID struct {
	profileID  string
	projectKey string
}

// ---- Desktop 浏览器标签页 ----

// browserTab 持有对话中一个执行器、浏览器会话的接入和画面。
type browserTab struct {
	// logs 保存当前浏览器面板最近的页面日志。
	logs          []browserLog
	consoleOpen   ui.Signal[bool]
	commandID     string
	commandAction string

	// pendingLink 是尚未提交给浏览器的对话链接。
	pendingLink string
	// failedLink 仅用于本次失败后的系统浏览器入口。
	failedLink string
	// clipboardReads 记录本次接入中尚未收到回复的复制和剪切请求数。
	clipboardReads int
	// clipboard 是此画布挂载窗口的剪贴板。
	clipboard ui.Clipboard
	// pageURL 是地址栏草稿之外的实际页面地址。
	pageURL string
	// pageTitle 在断开接入后仍保留最后一次活动页的显示标题。
	pageTitle string
	// frame 是当前画面的像素及接收时的地址。
	frame browserFrame
	// alignFrameTop 触控画布把等比缩放后的网页顶边对齐地址栏。
	alignFrameTop bool
	// pick 保存一次点选或框选，退出后迟到的结果作废。
	pick *browserSelection
	// pickError 只在画布上显示，不中断串流。
	pickError string
	// workspace 是所属对话，提供对话 ID 与连接。
	workspace *desktopConversation
	// executorID 是浏览器所在的执行器。
	executorID string
	// sessionName 是选中的浏览器会话名。
	sessionName string
	// visible 表示窗口和分栏都在显示这个标签。
	visible bool
	// generation 在停流、重试和重新接入时递增。
	generation uint64
	// loading 表示正在发现或接入。
	loading bool
	// sessions 是本次发现的会话。
	sessions []runtime.BrowserSessionInfo
	// attachmentID 只在当前连接内有效。
	attachmentID string
	// sendQueue 依次交付本接入的输入。
	sendQueue chan json.RawMessage
	// stopSending 取消本接入的发送任务。
	stopSending context.CancelFunc
	// failure 是当前错误的本地化键。
	failure string
	// address 是地址栏草稿。
	address ui.Signal[string]
	// addressFocused 表示用户正在编辑地址。
	addressFocused bool
	// tabs 是远端 Chrome 标签页列表。
	tabs []chromeTab
	// tabsOpen 表示标签页菜单已打开。
	tabsOpen ui.Signal[bool]
	// devicesOpen 表示视口菜单已打开。
	devicesOpen ui.Signal[bool]
	// customViewportOpen 表示正在编辑自定义视口。
	customViewportOpen ui.Signal[bool]
	// streamSettingsOpen 表示画质和帧率菜单已打开。
	streamSettingsOpen ui.Signal[bool]
	// moreOpen 表示会话菜单已打开。
	moreOpen ui.Signal[bool]
	// confirmEnd 表示更多菜单正在等待结束远端会话的确认。
	confirmEnd ui.Signal[bool]
	// viewport 是用户主动选择的预设，空值沿用远端视口。
	viewport string
	// viewportSize 是最近请求的自适应或自定义视口尺寸。
	viewportSize [2]int
	// bitmap 是复用纹理的浏览器画面。
	bitmap *ui.Bitmap
	// frameVersion 在清屏或接入切换时递增。
	frameVersion uint64
	// frameVisible 表示画面未被清除。
	frameVisible bool
	// decodingFrame 表示已有一个图片解码任务。
	decodingFrame bool
	// pendingFrame 是解码期间收到的最新候选。
	pendingFrame *browserFrameCandidate
	// consumeEscape 在取消选择后继续吃掉本次按键释放。
	consumeEscape bool
	// canvas 是当前挂载的浏览器画布。
	canvas ui.Element
	// bounds 是画布本地坐标系的绘制区域。
	bounds ui.Rect
	// readOnly 阻止此浏览器标签向网页发送输入。
	readOnly ui.Signal[bool]
	// move 是尚未发送的最后一次移动。
	move *ui.PointerEvent
	// pressed 表示框选指针在画面内按下。
	pressed bool
	// pressedMouse 是远端仍按下的鼠标事件。
	pressedMouse map[string]any
	// pressedKeys 保存已按下的键对应的松开事件。
	pressedKeys map[ui.Key]map[string]any
	// touchPoints 按落下次序保存远端仍按下的触点。
	touchPoints []browserTouchPoint
	// preedit 是输入法尚未提交的文字。
	preedit string
	// selection 是组字区域内的选择。
	selection ui.TextInputRange
	// caret 是最近一次点击的输入法定位。
	caret ui.Rect
}

// browserTouchPoint 保存一个触点的标识和页面坐标。
type browserTouchPoint struct {
	ID uint64  `json:"id"`
	X  float32 `json:"x"`
	Y  float32 `json:"y"`
}

// chromeTab 是浏览器上游推送的一个标签页。
type chromeTab struct {
	// ID 是稳定的 Chrome 标签页标识。
	ID string `json:"tabId"`
	// Title 是页面标题。
	Title string `json:"title"`
	// URL 是页面地址。
	URL string `json:"url"`
	// Active 表示当前选中标签。
	Active bool `json:"active"`
}

type browserDevice struct {
	// Width 是页面的 CSS 宽度。
	Width float32 `json:"deviceWidth"`
	// Height 是页面的 CSS 高度。
	Height float32 `json:"deviceHeight"`
}

// browserLog 保存收到日志时的页面来源和错误分类。
type browserLog struct {
	reference *defs.ReferenceContent
	isError   bool
}

// browserFrameCandidate 保存等待解码的 JPEG 及接收时的页面信息。
type browserFrameCandidate struct {
	jpeg    []byte
	pageURL string
	device  browserDevice
}

// browserFrame 将解码出的像素与同一帧的视口、地址绑定。
type browserFrame struct {
	pixels *image.RGBA
	url    string
	device browserDevice
}

// browserSelectionPhase 区分实时选取、定帧操作及异步请求。
type browserSelectionPhase string

const (
	browserSelecting       browserSelectionPhase = "selecting"
	browserSelectingFrozen browserSelectionPhase = "selecting_frozen"
	browserDragging        browserSelectionPhase = "dragging"
	browserAreaPending     browserSelectionPhase = "area_pending"
	browserPickingElement  browserSelectionPhase = "picking_element"
	browserCommenting      browserSelectionPhase = "commenting"
	browserCapturing       browserSelectionPhase = "capturing"
)

// browserSelection 保存用户从开始选择到确认或取消之间的操作。
type browserSelection struct {
	start ui.Point
	// area 是按定帧页面坐标保存的选区，窗口缩放时只改变显示位置。
	area    runtime.BrowserRect
	phase   browserSelectionPhase
	latest  browserFrame
	element *runtime.BrowserElementInfo
	editor  referenceActionState
	cancel  context.CancelFunc
}

// RuntimeServerStartOpt 指定桌面发现已有服务或启动本机服务所需的参数。
type RuntimeServerStartOpt struct {
	Config      *config.Config
	Executable  string
	ConfigFlags []string
}

// DesktopStartTarget 是由启动选项或配置文件选定的远端地址。
type DesktopStartTarget struct {
	URL, Token string
	IsOverride bool
}

// runtimeEndpoint 保存已经发现的实际连接地址和凭据。
type runtimeEndpoint struct{ URL, Token, ServerID string }
