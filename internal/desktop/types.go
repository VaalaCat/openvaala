package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/cli"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"github.com/VaalaCat/openvaala/pkg/world"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// ---- Session 阅读请求 ----

type readingTarget struct {
	server         *serverConnection
	ConversationID defs.ConversationID
	SessionID      defs.SessionID
	Request        uint64
}

// ---- Desktop 对话与分屏状态 ----

// desktopConversation 持有对话共享信息和中间区布局。
type desktopConversation struct {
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
}

type desktopTab interface{ isDesktopTab() }

// ---- Session 阅读状态 ----

// sessionTab 接收一个会话的订阅、分页结果及阅读操作。
type sessionTab struct {
	files                 sessionFiles
	workspace             *desktopConversation
	readingCtx            context.Context
	cancelReading         context.CancelFunc
	openDone              <-chan struct{}
	sessionID             defs.SessionID
	readingRequest        uint64
	composer              *sessionComposer
	externalOptions       *defs.ExternalOptions
	externalCommands      []defs.ExternalCommand
	externalCapabilities  *defs.ExternalCapabilities
	items                 []viewItem
	toolProgress          map[string]string
	pendingInputs         session.SessionPendingInputs
	turns                 map[defs.TurnID]defs.Turn
	readingReady          bool
	historyPageSeams      map[defs.ItemID]bool
	itemCursor            storage.Ordinal
	historyRestoring      bool
	historyLoading        bool
	historyError          error
	replyJump             *defs.ReferenceContent
	replyLocated          bool
	messageList           *ui.ListState
	messageViewport       ui.Rect
	itemExpanded          map[string]bool
	inspectedItem         string
	inspectedTurn         defs.TurnID
	inspectedJSONTab      int
	contextJSONTab        int
	contextUsage          *runtime.SessionContextUsage
	sessionDetails        *conversation.SessionDetails
	contextLoading        bool
	sessionDetailsLoading bool
	turnsLoading          bool
	turnList              *ui.ListState
	detailsError          error
	sessionDetailsOpen    bool
	turnCursor            dao.RecordCursor[defs.TurnID]
	turnIDs               []defs.TurnID
	messageMenuItem       viewItem
	turnJumpRequested     defs.TurnID
	backgroundExpanded    bool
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
	referencePointer referencePointer
	workspace        *desktopConversation
	location         defs.FileLocation
	state            editor.State
	referenceLines   *editor.LineBackground
	referenceSince   time.Time
	disk             runtime.ReadFileResult // 最近已接受的磁盘基线。
	image            ui.ImageSource
	preview          kit.ImagePreviewState
	conflict         *runtime.ReadFileResult
	comparison       *editor.DiffState
	loaded, busy     bool
	err              error
	checkedVersion   uint64
	dirty            bool
}
type diffTab struct {
	workspace   *desktopConversation
	location    defs.FileLocation
	change      runtime.GitFileChange
	state       *editor.DiffState
	unavailable string
	cwd         string // 此次 git/status 的工作目录；恢复布局后由首次读取确定。
	err         error
	request     uint64
	loaded      bool
}

// ---- Conversation 打开请求 ----

// conversationOpening 在交接完成前持有目标根标签和待提交的首屏。
type conversationOpening struct {
	tab                *sessionTab
	requestedSessionID defs.SessionID
	conversationSynced bool
	firstPage          <-chan conversationFirstPage
	openError          error
}

// ---- Session 输入区状态 ----

// sessionComposer 保存主标签输入区的模型选项和交互状态。
type sessionComposer struct {
	draft                  *conversationDraft
	compacting             bool
	modelRequest           uint64
	models                 runtime.ModelList
	modelLoading           bool
	modelsLoaded           bool
	externalMoreOpen       bool
	recalledOffset         int
	recalledMessage        string
	composerCaret          int
	composerRequestedCaret int
	composerCaretRequested bool
	composerHandle         ui.Handle
	composerFocusRequested bool
}

// ---- Conversation 首屏结果 ----

// conversationFirstPage 是根会话的首屏历史与可发送的模型选项。
type conversationFirstPage struct {
	history    runtimeclient.ListItemsResult
	historyErr error
	turns      []defs.Turn
	models     runtime.ModelList
	modelErr   error
	detailsErr error
}

// ---- Composer 草稿 ----

type draftKey struct {
	ServerID       string
	ConversationID defs.ConversationID
}
type conversationDraft struct {
	// InputID 在同一份草稿未确认时保留，内容改变或发送成功后清空。
	InputID defs.InputID
	Content []*defs.Content
	Files   map[*defs.Content]*draftFile
	Pending bool
	Error   string
	// NeedsProvider 为真时 Error 是「还没有模型服务」，输入区在它旁边给出「添加模型服务」入口。
	NeedsProvider bool
}

// draftFile 保存仍在读取、等待上传或上传失败的草稿附件。
type draftFile struct {
	uploadID string
	data     []byte
	loading  bool
	err      error
}

// ---- Session 消息行 ----

type viewItem struct {
	Item      *defs.Item
	Ordinal   storage.Ordinal
	ItemIndex int
	Streaming bool
	ArrivedAt time.Time
}

// ---- Desktop 确认请求 ----

type confirmation struct {
	closingWorkspace *desktopConversation
	closingTab       desktopTab
	Kind             string
	Conversation     defs.Conversation
	ItemID           defs.ItemID
	TurnID           defs.TurnID
	ProviderID       string
	Provider         defs.ProviderConfig
	ExecutorID       string
	Executor         defs.ExecutorConfig
	CatalogID        string
	Page             string
	Name             string
	ServerID         string
	Server           *serverConnection
	Location         defs.WorkLocation
}

// ---- Executor 编辑原文 ----

// executorDraft 保存设置 → Executor 页中正在编辑的 SSH Executor 表单字段。
type executorDraft struct {
	EditingID          string
	ID                 string
	Description        string
	Address            string
	IdentityFile       string
	WorkspaceDirectory string
	IDError            string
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

// directoryListing 是目录输入框当前的建议来源：ExecutorID 与 Parent 标识一次 executor/listDirectories 请求。
type directoryListing struct {
	ExecutorID string
	Parent     string
	// Directory 是服务端解析出的绝对上级目录，选中建议时用它拼出完整路径。
	Directory string
	Names     []string
	Loading   bool
	Err       error
}

// directoryEditing 是目录输入框的编辑状态：ExecutorID 是开始编辑时目录所属的 Executor。
type directoryEditing struct {
	ExecutorID string
	// IsFocused 记录上一帧输入框是否有焦点，用来发现失焦。
	IsFocused bool
	// IsSuggesting 为真时才显示建议：点击输入框或打字之后、选中建议或失焦之前。
	IsSuggesting bool
	// IsTyped 为真表示用户在这次聚焦里改过目录；改过之后「最近用过」才按输入前缀过滤。
	IsTyped bool
	// IsCaretAtEndRequested 让下一帧把光标放到末尾，选中建议后使用。
	IsCaretAtEndRequested bool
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
	Password, ReadOnly bool
	Error, Placeholder string
}

// keyValueDraft 保存一行输入原文，名称和值都可以在编辑中留空。
type keyValueDraft struct{ Name, Value string }

type keyValueSectionOpt struct {
	nameWidth, valueWidth                    float32
	addLabel, addTitle, addHint, removeLabel string
	removeIcon                               *ui.SVG
}

// ---- Agent 设置 ----

type agentSettingsDraft struct {
	definition                                                     defs.AgentConfig
	editingName, kind, command, args, tools, skills, mcp, maxSteps string
	env                                                            []*keyValueDraft
}

// ---- Provider 编辑原文 ----

type providerDraft struct {
	HarnessToolProfile                  string
	ID, Protocol, BaseURL, APIKey       string
	EditingID, DefaultModelKey, IDError string
	Endpoints                           map[string]string
	Headers                             []*keyValueDraft
	Models                              []*providerModelDraft
	RemovedModels                       map[string]*providerModelDraft
}

type providerModelDraft struct {
	HarnessToolProfile                                                                                                                                       string
	Description                                                                                                                                              string
	Key, Alias, UpstreamModel, DisplayName, Protocol, ContextWindow, MaxOutputTokens, Thinking, ReasoningEfforts, DefaultReasoningEffort, Inputs, MergeRoles string
	InheritReasoning, InheritInputs, InheritMerge                                                                                                            bool
	Error                                                                                                                                                    string
}

// ---- Desktop 派生消息行 ----

// messageRow 是消息列表中的一行，Index 指向首条 Item；过程组包含首条，合并错误只含后续错误。
type messageRow struct {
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
	executorID    string
	directory     string
	state         *kit.TerminalState
	phase         terminalPhase
	attachRequest uint64
	attachPending bool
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

type rpcMaskedSourceKey struct{}

// rpcMaskedSource 保存当前日志查看器的脱敏源码。
type rpcMaskedSource struct {
	Raw    string
	Masked json.RawMessage
}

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
	profileID         string
	serverID          string
	name              string
	url, token        string
	ctx               context.Context
	cancel            context.CancelFunc
	done              <-chan struct{}
	foregroundRelease <-chan struct{}
	// foregroundEvents 标记事件投递时所属的右侧选择批次；0 表示只接收全局事件。
	foregroundEvents                                        atomic.Uint64
	client                                                  runtimeclient.Client
	connectedServer                                         cli.RuntimeServerConnection
	connectionState                                         runtimeclient.ConnectionState
	connectionError                                         error
	worldRoute                                              world.PeerRoute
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
	agents              []runtime.AgentInfo
	agentsRead          <-chan serverListResult[[]runtime.AgentInfo]
	agentsRequested     bool
	agentsError         error
	executors           []conversation.ExecutorDetails
	executorsRead       <-chan serverListResult[[]conversation.ExecutorDetails]
	executorsRequested  bool
	executorsError      error
	recentConversations []defs.Conversation
	recentRead          <-chan serverListResult[runtimeclient.ListConversationsResult]
	recentRequested     bool
	skillSaving         bool
	conversations       []dao.ConversationListEntry
	conversationCursor  dao.RecordCursor[defs.ConversationID]
	conversationError   error
	archivedRead        <-chan serverListResult[runtimeclient.ListConversationsResult]
	archivedRequested   bool
	archivedFromStart   bool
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
