// Package worldprotocol 定义 World 节点、控制面和管理客户端共用的协议。
package worldprotocol

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/coder/websocket"
)

// ChannelFrameLimit 包含 32 MiB 明文、编码标记、序号和 GCM 认证标签。
const ChannelFrameLimit = (32 << 20) + 1 + 8 + 16

// ── 控制面协议消息 ──

const (
	ControlTypeChallenge          = "challenge"
	ControlTypeChallengeResponse  = "challenge.response"
	ControlTypeNodeAnnounce       = "node.announce"
	ControlTypeDirectory          = "directory"
	ControlTypeDomainLookup       = "domain.lookup"
	ControlTypeDomainLookupResult = "domain.lookupResult"
	ControlTypeRelayAttached      = "relay.attached"
	ControlTypeRelayIncoming      = "relay.incoming"
	ControlTypePing               = "ping"
	ControlTypePong               = "pong"
	ControlTypeNodeRevoked        = "node.revoked"
)

// ControlEnvelope 是节点与控制面之间的 WebSocket 消息。
type ControlEnvelope struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// ChallengeMessage 由控制面在 WebSocket 握手成功后发送，带本次连接的随机挑战。
type ChallengeMessage struct {
	Challenge []byte `json:"challenge"`
}

// ChallengeResponse 由节点收到挑战后发送，Timestamp 是 Unix 秒。
type ChallengeResponse struct {
	PublicKey []byte `json:"public_key"`
	NodeID    string `json:"node_id"`
	Timestamp int64  `json:"timestamp"`
	Signature []byte `json:"signature"`
}

// RelayInstancesResult 是公开 relay 返回的全部实例地址。
type RelayInstancesResult struct {
	Instances []string `json:"instances"`
}

// PeerEntries 保存按拨号顺序公布的直连与中转地址。
type PeerEntries struct {
	DirectURLs []string `json:"direct_urls"`
	Relays     []string `json:"relays"`
}

// NodeAnnounce 由已认证节点在上报可用目标和直连地址时发送。
type NodeAnnounce struct {
	Entries PeerEntries        `json:"entries"`
	Targets []AdvertisedTarget `json:"targets"`
}

// AdvertisedTarget 描述节点通告的一个目标。
type AdvertisedTarget struct {
	Name        string `json:"name" yaml:"name"`
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
	Visibility  string `json:"visibility" yaml:"visibility"`
}

// DirectoryNode 是通讯录中一个节点的公开身份和可达信息。
type DirectoryNode struct {
	NodeID     string   `json:"node_id"`
	NodeName   string   `json:"node_name"`
	Domain     string   `json:"domain"`
	Owner      string   `json:"owner"`
	Tags       []string `json:"tags"`
	SignPublic []byte   `json:"sign_public"`
	// Online 节点是否有已认证连接？
	Online bool `json:"online"`
	// CanSend 接收本通讯录的节点是否有权主动向该节点发起消息？
	CanSend bool `json:"can_send"`
	// CanReceive 该节点是否有权向本通讯录的接收方发信？
	CanReceive bool `json:"can_receive"`
	// CanControl 接收本通讯录的节点是否有权控制该节点？
	CanControl bool `json:"can_control"`
	// AllowPeerControl 该节点是否有权控制本通讯录的接收方？
	AllowPeerControl bool               `json:"allow_peer_control"`
	Entries          PeerEntries        `json:"entries"`
	Targets          []AdvertisedTarget `json:"targets"`
}

// Directory 由控制面在通讯录变更时推送给在线节点。
type Directory struct {
	Nodes   []DirectoryNode `json:"nodes"`
	Domains []PeerDomain    `json:"domains"`
}

// RelayIncoming 由 relay 收到拨号请求时发给目标节点。
type RelayIncoming struct {
	ConnectionID string `json:"connection_id"`
}

// NodeRevoked 由控制面在管理员吊销节点后向该节点发送。
type NodeRevoked struct {
	Code   string `json:"code,omitempty"`
	NodeID string `json:"node_id"`
}

// ── 域查询请求与响应 ──

// DomainLookup 由已认证成员通过本域控制连接发起。
type DomainLookup struct {
	RequestID string `json:"request_id"`
	Domain    string `json:"domain"`
	Node      string `json:"node"`
}

// DomainLookupResult 由控制面完成代查后回给原请求连接。
type DomainLookupResult struct {
	RequestID string        `json:"request_id"`
	DomainKey []byte        `json:"domain_key,omitempty"`
	Member    *DomainMember `json:"member,omitempty"`
	Code      string        `json:"code,omitempty"`
	Error     string        `json:"error,omitempty"`
}

// DomainMember 是所属域确认的成员身份及进入方式。
type DomainMember struct {
	PublicKey []byte      `json:"public_key"`
	Owner     string      `json:"owner"`
	Entries   PeerEntries `json:"entries"`
}

// ── 控制面 HTTP 请求与响应 ──

type ListDomainsResult struct {
	Domain   string       `json:"domain"`
	Domains  []PeerDomain `json:"domains"`
	SelfCard string       `json:"self_card"`
}
type AddDomainRequest struct {
	Card string `json:"card"`
}

// RegisterNodeRequest 提交待注册节点的名称、公钥和入网证明。
type RegisterNodeRequest struct {
	NodeName   string `json:"node_name"`
	JoinToken  string `json:"join_token"`
	SignPublic []byte `json:"sign_public"`
	BoxPublic  []byte `json:"box_public"`
	Signature  []byte `json:"signature"`
}

// RegisterNodeResponse 返回注册后的节点身份及归属。
type RegisterNodeResponse struct {
	NodeID   string   `json:"node_id"`
	NodeName string   `json:"node_name"`
	Domain   string   `json:"domain"`
	Owner    string   `json:"owner"`
	Tags     []string `json:"tags"`
}

// CreateJoinTokenRequest 指定入网码归属和过期时间，ExpiresAt 使用 Unix 毫秒。
type CreateJoinTokenRequest struct {
	Owner string   `json:"owner"`
	Tags  []string `json:"tags"`
	// Reusable 入网码是否可供多个节点注册？
	Reusable  bool  `json:"reusable"`
	ExpiresAt int64 `json:"expires_at"`
}

// CreateJoinTokenResponse 在创建时一次性返回入网码明文。
type CreateJoinTokenResponse struct {
	JoinTokenInfo
	Token string `json:"token"`
}

// JoinTokenInfo 返回入网码状态，时间字段使用 Unix 毫秒。
type JoinTokenInfo struct {
	ID    string   `json:"id"`
	Owner string   `json:"owner"`
	Tags  []string `json:"tags"`
	// Reusable 入网码是否可供多个节点注册？
	Reusable  bool  `json:"reusable"`
	UsedCount int   `json:"used_count"`
	ExpiresAt int64 `json:"expires_at"`
	RevokedAt int64 `json:"revoked_at"`
	CreatedAt int64 `json:"created_at"`
}

type ListUsersResult struct {
	Users []WorldUser `json:"users"`
}

// WorldUser 汇总归属于同一个人的节点、有效入网码和规则。
type WorldUser struct {
	Owner       string `json:"owner"`
	NodeCount   int    `json:"node_count"`
	OnlineCount int    `json:"online_count"`
	TokenCount  int    `json:"token_count"`
	RuleCount   int    `json:"rule_count"`
}

type GetACLMatrixRequest struct {
	Rules []ACLRule `json:"rules,omitzero"`
}

// ACLMatrix 以相同的节点顺序排列发送行和接收列。
type ACLMatrix struct {
	Nodes []ACLMatrixNode   `json:"nodes"`
	Cells [][]ACLMatrixCell `json:"cells"`
}

type ACLMatrixNode struct {
	Name  string   `json:"name"`
	Owner string   `json:"owner"`
	Tags  []string `json:"tags"`
}

type ACLMatrixCell struct {
	Allowed bool `json:"allowed"`
	// RuleIndex 指向草稿或已保存列表中的规则，默认规则为 -1。
	RuleIndex int `json:"rule_index"`
}

// ── 控制面权限规则 ──

const (
	ACLCapabilityMessage = "message"
	ACLCapabilityControl = "control"
)

// ACLRule 按 Priority 从小到大匹配，同优先级按提交顺序匹配。
type ACLRule struct {
	Priority     int      `json:"priority" yaml:"priority"`
	From         []string `json:"from" yaml:"from"`
	To           []string `json:"to" yaml:"to"`
	Action       string   `json:"action" yaml:"action"`
	Capabilities []string `json:"capabilities,omitempty" yaml:"capabilities,omitempty"`
}

// ── 域握手身份 ──

// DomainIdentity 是控制面持有的握手身份。
type DomainIdentity struct {
	SignPublic, SignPrivate, BoxPublic, BoxPrivate []byte
}

// ── 域传输与查人接口 ──

// DomainChannels 以本域身份挂靠、接受和发起域查询。
type DomainChannels interface {
	// SendTrust 向目标域发送邀请或决定。
	SendTrust(context.Context, DomainIdentity, PeerDomain, DomainTrustMessage, DomainDirectory) error
	// GetRelayAttachments 列出域中继的挂靠状态。
	GetRelayAttachments() map[string]bool
	// RunAttachments 以本域身份挂靠中继并处理接通通知。
	RunAttachments(ctx context.Context, local DomainIdentity, relays []string, localAcceptURLs <-chan string, directory DomainDirectory)
	// ServeDirect 在直连通道上处理域查询。
	ServeDirect(ctx context.Context, socket *websocket.Conn, local DomainIdentity, directory DomainDirectory) error
	// Lookup 向目标域查询成员。
	Lookup(ctx context.Context, local DomainIdentity, peer PeerDomain, node string, directory DomainDirectory) (DomainMember, error)
}

// DomainDirectory 按握手公钥授权域查询。
type DomainDirectory interface {
	// GetPendingTrustCard 按公钥读取待确认的域名片。
	GetPendingTrustCard(context.Context, ed25519.PublicKey) (string, error)
	// ReceiveTrust 处理已验签的域邀请或决定。
	ReceiveTrust(context.Context, ed25519.PublicKey, DomainTrustMessage) (DomainTrustMessage, error)
	// GetMember 按域公钥授权并查询本域成员。
	GetMember(ctx context.Context, caller ed25519.PublicKey, node string) (DomainMember, error)
}

// ── 控制面域通道消息 ──

// DomainTrustMessage 在已验签的域通道上传递邀请或对邀请的决定。
type DomainTrustMessage struct {
	Op       string `json:"op,omitempty"`
	Card     string `json:"card,omitempty"`
	Domain   string `json:"domain,omitempty"`
	Decision string `json:"decision,omitempty"`
}

// ── 控制面域名片 ──

const (
	DomainPendingOutbound = "pending_outbound"
	DomainPendingInbound  = "pending_inbound"
	DomainMutual          = "mutual"
	DomainRejected        = "rejected"
)

// PeerDomain 保存管理员导入的域名片和添加时间。
type PeerDomain struct {
	Status    string      `json:"status,omitempty" gorm:"not null;default:mutual"`
	Domain    string      `json:"domain" gorm:"primaryKey"`
	PublicKey []byte      `json:"public_key" gorm:"not null;index"`
	Entries   PeerEntries `json:"entries" gorm:"serializer:json;not null"`
	AddedAt   int64       `json:"added_at,omitempty" gorm:"autoCreateTime:milli"`
}

// AdminNode 将注册记录与当前在线公告合并。
type AdminNode struct {
	NodeID     string             `json:"node_id"`
	NodeName   string             `json:"node_name"`
	Owner      string             `json:"owner"`
	Tags       []string           `json:"tags"`
	SignPublic []byte             `json:"sign_public"`
	BoxPublic  []byte             `json:"box_public"`
	RevokedAt  int64              `json:"revoked_at"`
	CreatedAt  int64              `json:"created_at"`
	Domain     string             `json:"domain"`
	Online     bool               `json:"online"`
	Targets    []AdvertisedTarget `json:"targets"`
}

// ── 控制面管理接口 ──

// Admin 提供域、成员、入网码和访问规则的管理操作。
type Admin interface {
	// GetRelayAttachments 列出域中继的挂靠状态。
	GetRelayAttachments() map[string]bool
	// GetDomains 返回本域名片与已导入的域。
	GetDomains(ctx context.Context) (ListDomainsResult, error)
	// AddDomain 导入域名片并返回邀请状态。
	AddDomain(ctx context.Context, card string) (PeerDomain, bool, error)
	// DecideDomain 接受或拒绝域邀请。
	DecideDomain(ctx context.Context, domain string, accept bool) error
	// DeleteDomain 删除域名片。
	DeleteDomain(ctx context.Context, domain string) error
	// ListUsers 汇总节点、有效入网码和规则提及的用户。
	ListUsers(ctx context.Context) ([]WorldUser, error)
	// GetACLMatrix 按已保存的规则或草稿计算节点之间的访问权限。
	GetACLMatrix(ctx context.Context, rules []ACLRule) (ACLMatrix, error)
	// GetNodes 列出节点注册信息和在线公告。
	GetNodes(ctx context.Context) ([]AdminNode, error)
	// RevokeNode 吊销指定节点。
	RevokeNode(ctx context.Context, nodeID string) error
	// RevokeOwner 吊销用户的全部节点。
	RevokeOwner(ctx context.Context, owner string) error
	// GetJoinTokens 列出入网码及其使用状态。
	GetJoinTokens(ctx context.Context) ([]JoinTokenInfo, error)
	// CreateJoinToken 为指定用户签发入网码。
	CreateJoinToken(ctx context.Context, req CreateJoinTokenRequest) (CreateJoinTokenResponse, error)
	// RevokeJoinToken 吊销指定入网码。
	RevokeJoinToken(ctx context.Context, id string) error
	// GetACL 读取已保存的访问规则。
	GetACL(ctx context.Context) ([]ACLRule, error)
	// ReplaceACL 替换完整的访问规则列表。
	ReplaceACL(ctx context.Context, rules []ACLRule) error
}

// ── 控制面错误 ──

var ErrDomainKeyConflict = errors.New("domain is already bound to a different public key")

// PeerNotFoundError 携带所属域查不到的完整成员地址。
type PeerNotFoundError string

func (e PeerNotFoundError) Error() string {
	return fmt.Sprintf("world peer %q is not in directory", string(e))
}

// InvalidAdminRequestError 表示管理请求的字段校验失败。
type InvalidAdminRequestError struct{ Err error }

func (e *InvalidAdminRequestError) Error() string { return e.Err.Error() }
