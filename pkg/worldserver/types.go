package worldserver

import (
	"context"
	"time"

	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
	"github.com/coder/websocket"
	"gorm.io/datatypes"
)

// ── 控制面持久化记录 ──

// ServerMetaRecord 保存本域的签名与密钥协商身份。
type ServerMetaRecord struct {
	ID                           uint   `gorm:"primaryKey"`
	Domain                       string `gorm:"not null"`
	worldprotocol.DomainIdentity `gorm:"embedded"`
	UpdatedAt                    int64 `gorm:"autoUpdateTime:milli"`
}

// JoinTokenRecord 保存入网码哈希和使用状态。
type JoinTokenRecord struct {
	ID        string                      `gorm:"primaryKey"`
	TokenHash string                      `gorm:"uniqueIndex;not null"`
	Owner     string                      `gorm:"index;not null"`
	Tags      datatypes.JSONSlice[string] `gorm:"not null"`
	// Reusable 入网码是否可供多个节点注册？
	Reusable  bool  `gorm:"not null"`
	UsedCount int   `gorm:"not null"`
	ExpiresAt int64 `gorm:"index;not null"`
	RevokedAt int64 `gorm:"not null"`
	CreatedAt int64 `gorm:"autoCreateTime:milli"`
}

// NodeRecord 保存已入网节点的身份、归属和吊销状态。
type NodeRecord struct {
	NodeID     string                      `gorm:"primaryKey" json:"node_id"`
	NodeName   string                      `gorm:"uniqueIndex;not null" json:"node_name"`
	Owner      string                      `gorm:"index;not null" json:"owner"`
	Tags       datatypes.JSONSlice[string] `gorm:"not null" json:"tags"`
	SignPublic []byte                      `gorm:"not null" json:"sign_public"`
	BoxPublic  []byte                      `gorm:"not null" json:"box_public"`
	RevokedAt  int64                       `gorm:"index;not null" json:"revoked_at"`
	CreatedAt  int64                       `gorm:"autoCreateTime:milli" json:"created_at"`
}

// ACLRuleRecord 保存一条有序的访问规则。
type ACLRuleRecord struct {
	ID           uint     `gorm:"primaryKey;autoIncrement"`
	Priority     int      `gorm:"not null;index"`
	From         []string `gorm:"column:from;serializer:json;not null"`
	To           []string `gorm:"column:to;serializer:json;not null"`
	Action       string   `gorm:"not null"`
	Capabilities []string `gorm:"serializer:json"`
}

// ── 控制面连接状态 ──

type worldServerNodeConnection struct {
	ctx           context.Context
	socket        *websocket.Conn
	node          NodeRecord
	epoch         uint64
	lastHeartbeat time.Time
	lastPing      time.Time
	announcement  worldprotocol.NodeAnnounce
}

// ── 控制面事件 ──

type worldServerEvent interface {
	isWorldServerEvent()
}

// worldServerChallengeAnswered 由连接处理器收到节点签名后提交给事件循环。
type worldServerChallengeAnswered struct {
	handshakeCtx context.Context
	connection   *worldServerNodeConnection
	publicKey    []byte
	result       chan error
}

// worldServerRelayAttachRequested 由域内 relay 验签后发出，控制面串行核对成员并登记挂靠。
type worldServerRelayAttachRequested struct {
	publicKey []byte
	socket    *websocket.Conn
	result    chan error
}

// worldServerNodeDisconnected 由连接处理器退出时提交给事件循环。
type worldServerNodeDisconnected struct {
	connection *worldServerNodeConnection
}

// worldServerControlReceived 由连接处理器读到已认证节点的消息后提交给事件循环。
type worldServerControlReceived struct {
	connection *worldServerNodeConnection
	envelope   worldprotocol.ControlEnvelope
}

// worldServerDirectoryChanged 由注册或域管理请求写库后触发，向在线成员推送快照。
type worldServerDirectoryChanged struct{}

// worldServerMemberRequested 由查人入口请求有效成员和在线公告时发出。
type worldServerMemberRequested struct {
	node   string
	result chan worldServerMemberResult
}
type worldServerMemberResult struct {
	member worldprotocol.DomainMember
	err    error
}

func (worldServerMemberRequested) isWorldServerEvent() {}

// worldServerNodesRequested 由管理路由请求节点及在线公告快照时发出。
type worldServerNodesRequested struct {
	ctx    context.Context
	result chan worldServerNodesResult
}

type worldServerNodesResult struct {
	nodes []worldprotocol.AdminNode
	err   error
}

// worldServerRevocationRequested 由管理路由收到节点或归属吊销请求时发出。
type worldServerRevocationRequested struct {
	nodeID string
	owner  string
	result chan error
}

// worldServerACLReplacementRequested 由管理路由收到完整规则列表时发出。
type worldServerACLReplacementRequested struct {
	rules  []worldprotocol.ACLRule
	result chan error
}

func (worldServerRelayAttachRequested) isWorldServerEvent()    {}
func (worldServerChallengeAnswered) isWorldServerEvent()       {}
func (worldServerNodeDisconnected) isWorldServerEvent()        {}
func (worldServerControlReceived) isWorldServerEvent()         {}
func (worldServerDirectoryChanged) isWorldServerEvent()        {}
func (worldServerRevocationRequested) isWorldServerEvent()     {}
func (worldServerACLReplacementRequested) isWorldServerEvent() {}

func (worldServerNodesRequested) isWorldServerEvent() {}
