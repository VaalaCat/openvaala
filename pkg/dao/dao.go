// Package dao 按项目、对话、Session、Turn、Item 读写存储，读和写分成 Query、Mutation 两组接口。
package dao

import (
	"context"
	"errors"
	"iter"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/storage"
)

// ErrSessionDeleted 表示 metadata 已记录该 Session 删除，checkpoint 不可恢复。
var ErrSessionDeleted = errors.New("session deleted")

// ErrConversationDeleted 表示 metadata 已记录该对话删除，checkpoint 不可恢复。
var ErrConversationDeleted = errors.New("conversation deleted")

// Query 读取项目、对话、Session、Turn 和 Item。
type Query interface {
	// ListProjects 列出项目；source 只决定最近活跃时间。
	ListProjects(ctx context.Context, source string) ([]Project, error)
	ConversationQuery
	SessionQuery
	TurnQuery
	ItemQuery
}

// Mutation 保存或删除项目、对话、Session、Turn 和 Item。
type Mutation interface {
	// GetOrCreateProject 返回指定位置的项目，不存在时创建；目录为空时返回零值。
	GetOrCreateProject(ctx context.Context, location defs.WorkLocation) (Project, error)
	// SetProjectName 修改已有项目的名字。
	SetProjectName(ctx context.Context, location defs.WorkLocation, name string) error
	// DeleteProject 删除没有未归档对话的项目，不改动归档对话。
	DeleteProject(ctx context.Context, location defs.WorkLocation) error
	ConversationMutation
	SessionMutation
	TurnMutation
	ItemMutation
	// DeleteConversation 先在 metadata 日志里记下删除，再删除对话的各级索引和全部日志；对话不存在时直接返回。
	DeleteConversation(ctx context.Context, conversationID defs.ConversationID) error
}

// SessionQuery 读取 Session 记录。
type SessionQuery interface {
	// GetSessionCheckpoint 读取最新待办；没有记录时返回 nil，已清空的待办返回空结构体。已记下删除时返回 ErrSessionDeleted 或 ErrConversationDeleted。
	GetSessionCheckpoint(ctx context.Context, conversationID defs.ConversationID, sessionID defs.SessionID) (checkpoint *defs.SessionCheckpoint, err error)
	// GetSession 读取对话内指定 Session，返回记录及是否找到。
	GetSession(context.Context, defs.ConversationID, defs.SessionID) (defs.Session, bool, error)
	// GetSessionByID 只凭 Session ID 读取记录；尚无 Item 时也按元数据查询。
	GetSessionByID(ctx context.Context, sessionID defs.SessionID) (defs.Session, bool, error)
	// ListSessions 分页读取对话内的 Session。
	ListSessions(context.Context, ListSessionsRequest) (storage.Page[defs.Session, RecordCursor[defs.SessionID]], error)
	// ScanSessions 按排序逐条读取对话内全部 Session，调用方 break 后停止。
	ScanSessions(context.Context, defs.ConversationID, storage.Order) iter.Seq2[defs.Session, error]
}

// SessionMutation 保存和删除 Session。
type SessionMutation interface {
	// AppendSessionCheckpoint 追加一份完整待办，空结构体表示清空待办。
	AppendSessionCheckpoint(ctx context.Context, conversationID defs.ConversationID, sessionID defs.SessionID, checkpoint *defs.SessionCheckpoint) error
	// DeleteSessionCheckpoints 删除 Session 的待办和所有 Turn 进度记录。
	DeleteSessionCheckpoints(ctx context.Context, conversationID defs.ConversationID, sessionID defs.SessionID) error
	// SetSession 保存 Session 的日志和索引。
	SetSession(context.Context, defs.Session) error
	// DeleteSession 先在 metadata 日志里记下删除，再删除 Session 的 Turn 索引、Item 日志、checkpoint 日志和 Session 索引；Session 不存在时直接返回。
	DeleteSession(context.Context, defs.ConversationID, defs.SessionID) error
}

// TurnQuery 读取 Turn 记录。
type TurnQuery interface {
	// GetModelRequestHistory 按这次普通请求之前生效的摘要及逻辑末项重建模型历史。
	GetModelRequestHistory(ctx context.Context, conversationID defs.ConversationID, sessionID defs.SessionID, checkpoint *defs.TurnCheckpoint) (items []*defs.Item, err error)
	// GetTurnCheckpoint 读取指定 Turn 最新的进度，没有记录时返回 nil。已记下删除时返回 ErrSessionDeleted 或 ErrConversationDeleted。
	GetTurnCheckpoint(ctx context.Context, conversationID defs.ConversationID, sessionID defs.SessionID, turnID defs.TurnID) (checkpoint *defs.TurnCheckpoint, err error)
	// GetLatestLoggedTurn 从对话 metadata 日志读取这个 Session 最近的 Turn，没有记录时返回 nil。已记下删除时返回 ErrSessionDeleted 或 ErrConversationDeleted。
	GetLatestLoggedTurn(ctx context.Context, conversationID defs.ConversationID, sessionID defs.SessionID) (turn *defs.Turn, err error)
	// GetTurn 读取 Session 内指定 Turn，返回记录及是否找到。
	GetTurn(context.Context, defs.SessionID, defs.TurnID) (defs.Turn, bool, error)
	// GetTurns 按输入 ID 顺序返回 Session 中找到的 Turn，跳过不存在的记录。
	GetTurns(ctx context.Context, sessionID defs.SessionID, ids []defs.TurnID) ([]defs.Turn, error)
	// ListTurns 分页读取 Session 内的 Turn。
	ListTurns(context.Context, ListTurnsRequest) (storage.Page[defs.Turn, RecordCursor[defs.TurnID]], error)
}

// TurnMutation 保存 Turn 记录。
type TurnMutation interface {
	// AppendTurnCheckpoint 追加指定 Turn 的一次模型请求或已放行工具批进度。
	AppendTurnCheckpoint(ctx context.Context, conversationID defs.ConversationID, sessionID defs.SessionID, checkpoint *defs.TurnCheckpoint) error
	// ReindexLoggedTurn 以 GetLatestLoggedTurn 返回的原记录更新索引，不追加日志。
	ReindexLoggedTurn(ctx context.Context, turn defs.Turn) error
	// SetTurn 保存 Turn 的日志和索引。
	SetTurn(context.Context, defs.Turn) error
}

// ItemQuery 读取 Session 的 Item 日志。
type ItemQuery interface {
	// ListItems 按对外序号分页读取 Session 日志。对外序号是调用方看到的 Item 序号：用户分叉的根 Session 前面接上
	// 来源对话的历史，序号从来源的第 1 条连续排下来，接续标记本身不返回；来源读不到时那一段当作空。
	ListItems(context.Context, ListItemsRequest) (storage.Page[LoggedItem, storage.Ordinal], error)
	// ScanItems 按方向逐条读取 Session 日志，调用方 break 后不再读后续页。
	ScanItems(context.Context, defs.ConversationID, defs.SessionID, storage.Direction) iter.Seq2[*defs.Item, error]
}

// ItemMutation 追加 Session 的 Item 日志。
type ItemMutation interface {
	// AppendItems 追加一批 Item，返回带对外序号和保存时间的副本；不修改传入的 Item。
	AppendItems(context.Context, defs.ConversationID, defs.SessionID, ...*defs.Item) ([]LoggedItem, error)
}

// daoImpl 把各实体的 DAO 组合成一个实例，同时实现 Query 和 Mutation。
type daoImpl struct {
	*projectDAOImpl
	*conversationDAOImpl
	*sessionDAOImpl
	*turnDAOImpl
	*itemDAOImpl
}

var _ Query = (*daoImpl)(nil)
var _ Mutation = (*daoImpl)(nil)

// scanPageSize 是 Scan 系列方法内部每次翻页读取的条数。
const scanPageSize = 256

// RecordCursor 是对话、Session、Turn 列表的翻页位置；零值从头开始。
type RecordCursor[ID ~string] struct {
	// ID 是上一页最后一条记录的 ID；为空时从头开始。
	ID ID `json:"id"`
	// UpdatedAt 是上一页最后一条记录的更新时间；按 Key 排序时不用。
	UpdatedAt int64 `json:"updated_at,omitempty"`
}

// DAOOpt 是 DAO 用的记录存储和日志存储。
type DAOOpt struct {
	Records storage.RecordStorage
	Logs    storage.LogStorage
	// ProjectLogs 保存独立于对话日志的项目目录。
	ProjectLogs storage.LogStorage
}

// NewDAOOpt 保存 DAO 使用的记录和日志存储。
func NewDAOOpt(records storage.RecordStorage, logs, projectLogs storage.LogStorage) *DAOOpt {
	// 1. 保存记录、对话日志和项目日志存储。
	return &DAOOpt{
		Records:     records,
		Logs:        logs,
		ProjectLogs: projectLogs,
	}
}

// NewDAO 检查存储并创建 DAO，返回同一个实例的 Query 和 Mutation。
func NewDAO(opt *DAOOpt) (Query, Mutation, error) {
	// 1. 检查记录和日志存储是否齐全。
	if opt == nil || opt.Records == nil || opt.Logs == nil || opt.ProjectLogs == nil {
		return nil, nil, errors.New("DAO requires record, conversation log and project log storage")
	}
	// 2. 创建各实体的 DAO，组合成一个实例返回；底层存储由调用方关闭。
	impl := &daoImpl{
		projectDAOImpl: &projectDAOImpl{
			records: opt.Records,
			logs:    opt.ProjectLogs,
		},
		conversationDAOImpl: &conversationDAOImpl{
			records: opt.Records,
			logs:    opt.Logs,
		},
		sessionDAOImpl: &sessionDAOImpl{
			records: opt.Records,
			logs:    opt.Logs,
		},
		turnDAOImpl: &turnDAOImpl{
			records: opt.Records,
			logs:    opt.Logs,
		},
		itemDAOImpl: &itemDAOImpl{logs: opt.Logs},
	}
	return impl, impl, nil
}

// RecordNamespaces 返回 DAO 使用的记录分组、筛选字段和索引。
func RecordNamespaces() []storage.RecordNamespace {
	// 1. 声明对话索引，加入项目索引。
	return append(conversationRecordNamespaces(), storage.RecordNamespace{Name: projectNamespace})
}

// conversationRecordNamespaces 返回从对话日志重放的索引分组。
func conversationRecordNamespaces() []storage.RecordNamespace {
	// 1. 普通和归档分组都按本机目录与项目位置建索引。
	namespaces := make([]storage.RecordNamespace, 0, 5)
	for _, name := range []string{ConversationNamespace, ArchivedConversationNamespace} {
		namespaces = append(namespaces, storage.RecordNamespace{
			Name: name,
			Fields: []storage.RecordField{
				{
					Name:            "directory",
					PayloadJSONPath: []string{"executor_settings", "workspace_directories", "local"},
				},
				{
					Name:            "title",
					PayloadJSONPath: []string{"title"},
				},
				{Name: "source", PayloadJSONPath: []string{"source"}},
				{Name: projectKeyField, PayloadJSONPath: []string{projectKeyField}},
			},
			IndexedFields: []string{"directory", projectKeyField},
		})
	}
	// 2. 加入 Session 和 Turn 记录分组。
	return append(namespaces, storage.RecordNamespace{
		Name:          SessionNamespace,
		Fields:        []storage.RecordField{{Name: "id", PayloadJSONPath: []string{"id"}}},
		IndexedFields: []string{"id"},
	}, storage.RecordNamespace{Name: turnNamespace})
}
