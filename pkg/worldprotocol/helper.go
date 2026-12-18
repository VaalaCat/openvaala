package worldprotocol

import (
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var domainLabelPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// RegisterSignBytes 构造节点注册签名的字节，绑定节点名、入网码及两把公钥。
func RegisterSignBytes(request RegisterNodeRequest) []byte {
	// 1. 按协议顺序编码带长度的字段。
	return signBytes("openvaala-world-register/v1", []byte(request.NodeName),
		[]byte(request.JoinToken), request.SignPublic, request.BoxPublic)
}

// ChallengePurpose 标识节点提交挑战应答的入口。
type ChallengePurpose string

const (
	ChallengeConnect     ChallengePurpose = "openvaala-world-connect/v1"
	ChallengeRelayAttach ChallengePurpose = "openvaala-world-relay-attach/v1"
)

// ChallengeSignBytes 将入口、挑战、节点标识和 Unix 秒时间戳绑定到证明。
func ChallengeSignBytes(purpose ChallengePurpose, challenge []byte, nodeID string, timestamp int64) []byte {
	// 1. 按协议顺序编码挑战、节点标识和时间戳。
	return signBytes(string(purpose), challenge, []byte(nodeID),
		binary.BigEndian.AppendUint64(nil, uint64(timestamp)))
}

// signBytes 按顺序用 8 字节大端长度定界各字段。
func signBytes(protocol string, fields ...[]byte) []byte {
	// 1. 写入协议标签和每个字段的长度及原值。
	data := append([]byte(protocol), 0)
	for _, field := range fields {
		data = binary.BigEndian.AppendUint64(data, uint64(len(field)))
		data = append(data, field...)
	}
	return data
}

// GetNodeIDFromSignPublic 从签名公钥摘要的前 80 位派生节点标识。
func GetNodeIDFromSignPublic(public []byte) string {
	// 1. 将摘要前 10 字节编码为小写 Base32。
	digest := sha256.Sum256(public)
	return "nd_" + strings.ToLower(base32.StdEncoding.EncodeToString(digest[:10]))
}

// ParseJoinCode 读取入网码中的控制面地址。
func ParseJoinCode(code string) (string, error) {
	base, secret, found := strings.Cut(code, "#")
	if _, err := ParseWorldBaseURL(base, false); err != nil || !found || secret == "" || strings.ContainsAny(secret, "# \t\r\n") {
		return "", errors.New("invalid World join code")
	}
	return base, nil
}

// IsValidDomain 是否为小写主机名或带可选端口的主机地址？
func IsValidDomain(domain string) bool {
	// 1. 解析方括号形式的 IPv6，或校验普通主机名后的端口。
	if strings.HasPrefix(domain, "[") {
		if strings.HasSuffix(domain, "]") {
			ip, err := netip.ParseAddr(domain[1 : len(domain)-1])
			return err == nil && ip.Is6() && ip.Zone() == ""
		}
		addr, err := netip.ParseAddrPort(domain)
		return err == nil && addr.Addr().Is6() && addr.Addr().Zone() == "" && addr.Port() != 0
	}
	host, port, hasPort := strings.Cut(domain, ":")
	if hasPort {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return false
		}
	}

	// 2. 校验完整主机名与各级标签。
	if len(host) > 253 {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if !domainLabelPattern.MatchString(label) {
			return false
		}
	}
	return true
}

// ParseWorldBaseURL 解析网页或 WebSocket 入口的基址，保留部署前缀。
func ParseWorldBaseURL(base string, allowWebSocket bool) (*url.URL, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	validScheme := u.Scheme == "http" || u.Scheme == "https" || allowWebSocket && (u.Scheme == "ws" || u.Scheme == "wss")
	if !validScheme || u.Hostname() == "" || u.User != nil || strings.ContainsAny(base, "?#") {
		return nil, fmt.Errorf("invalid world base URL %q", base)
	}
	return u, nil
}

// IsValid 名片中是否至少有一项可用的拨号入口？
func (entries PeerEntries) IsValid() bool {
	if len(entries.DirectURLs)+len(entries.Relays) == 0 {
		return false
	}
	for _, base := range slices.Concat(entries.DirectURLs, entries.Relays) {
		if _, err := ParseWorldBaseURL(base, true); err != nil {
			return false
		}
	}
	return true
}

// GetAcceptURL 拼接本次接通通知对应的完整接受地址。
func (r RelayIncoming) GetAcceptURL(base string) string {
	return strings.TrimRight(base, "/") + "/world/v1/relay/accept?connection_id=" + url.QueryEscape(r.ConnectionID)
}
