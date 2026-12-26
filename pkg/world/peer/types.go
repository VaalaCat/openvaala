// Package peer 拨通 World 已知节点并建立消息通道。
package peer

// ── 节点拨号 ──

// PeerRoute 记录一次拨号实际连上的地址；URL 为空表示尚未连上。
type PeerRoute struct {
	// URL 是直连地址或命中的中继实例地址。
	URL string
	// RelayEntry 是该实例所属的中继入口；直连时为空。
	RelayEntry string
}

// PeerRouteFailure 保存一次拨号的路线、实际主机和原始错误。
type PeerRouteFailure struct {
	Route PeerRoute
	Host  string
	Err   error
}

// PeerDialError 汇总目标所有未能连通的线路。
type PeerDialError struct {
	Target   string
	Failures []PeerRouteFailure
}

// ── 节点身份密钥 ──

// NodeIdentity 保存本机持久身份，私钥仅用于本地签名和密钥协商。
type NodeIdentity struct {
	NodeID      string `json:"node_id"`
	SignPublic  []byte `json:"sign_public"`
	SignPrivate []byte `json:"sign_private"`
	BoxPublic   []byte `json:"box_public"`
	BoxPrivate  []byte `json:"box_private"`
}
