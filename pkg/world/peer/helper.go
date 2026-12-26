package peer

import (
	"bytes"
	"cmp"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
)

// getRelayCandidates 按目标公钥选择实例；没有发现实例时直接使用入口。
func getRelayCandidates(entryURL string, instances []string, peerKey []byte) []PeerRoute {
	// 1. 实例按得分入队，没有公开列表的入口视为单实例。
	selected := SelectRelayInstances(instances, peerKey)
	if len(selected) == 0 {
		selected = []string{entryURL}
	}
	candidates := make([]PeerRoute, 0, len(selected))
	for _, instance := range selected {
		candidates = append(candidates, PeerRoute{
			URL:        instance,
			RelayEntry: entryURL,
		})
	}
	return candidates
}

func exchangeChannelKey(private *ecdh.PrivateKey, peer []byte) ([]byte, error) {
	// 1. 解析对端 X25519 公钥并计算共享密钥。
	public, err := ecdh.X25519().NewPublicKey(peer)
	if err != nil {
		return nil, err
	}
	return private.ECDH(public)
}

func channelNonce(sequence uint64) [12]byte {
	// 1. 在 4 字节零前缀后写入 8 字节小端序号。
	var nonce [12]byte
	binary.LittleEndian.PutUint64(nonce[4:], sequence)
	return nonce
}

// GetWorldSocketURL 补齐控制面或直连 WebSocket 路径。
func GetWorldSocketURL(base, path string) (string, error) {
	u, err := worldprotocol.ParseWorldBaseURL(base, true)
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	}
	if !strings.Contains(u.Host, "%") {
		u.Host = strings.ToLower(u.Host)
	}
	if u.Scheme == "ws" && u.Port() == "80" || u.Scheme == "wss" && u.Port() == "443" {
		u.Host = strings.TrimSuffix(u.Host, ":"+u.Port())
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(u.Path, path) {
		u.Path += path
	}
	return u.String(), nil
}

// relayInstancesURL 保留入口的部署前缀，使用对应的 HTTP 协议取实例列表。
func relayInstancesURL(base string) (string, error) {
	u, err := worldprotocol.ParseWorldBaseURL(base, true)
	if err != nil {
		return "", err
	}
	u.Scheme = strings.Replace(u.Scheme, "ws", "http", 1)
	return strings.TrimRight(u.String(), "/") + "/world/v1/relay/instances", nil
}

// SelectRelayInstances 用实例地址原文和挂靠者签名公钥计算 HRW，按得分降序取前两项。
func SelectRelayInstances(instances []string, key []byte) []string {
	type rankedInstance struct {
		base  string
		score [sha256.Size]byte
	}
	ranked := make([]rankedInstance, 0, len(instances))
	for _, base := range instances {
		input := append([]byte("openvaala-relay-hrw/v1\x00"+base+"\x00"), key...)
		ranked = append(ranked, rankedInstance{base, sha256.Sum256(input)})
	}
	slices.SortFunc(ranked, func(a, b rankedInstance) int {
		if order := bytes.Compare(b.score[:], a.score[:]); order != 0 {
			return order
		}
		return cmp.Compare(a.base, b.base)
	})
	selected := make([]string, min(len(ranked), relayInstanceCount))
	for i := range selected {
		selected[i] = ranked[i].base
	}
	return selected
}

// Error 返回包含完整地址和底层错误链的诊断文本。
func (e *PeerDialError) Error() string {
	// 1. 拼出目标和每条线路的原始诊断。
	var text strings.Builder
	fmt.Fprintf(&text, "cannot reach %s: direct addresses and all relays are unreachable", e.Target)
	for _, failure := range e.Failures {
		if failure.Route.RelayEntry == "" {
			fmt.Fprintf(&text, "\ndirect %s: %v", failure.Route.URL, failure.Err)
		} else {
			fmt.Fprintf(&text, "\nrelay %s via %s: %v", failure.Route.URL, failure.Route.RelayEntry, failure.Err)
		}
	}
	return text.String()
}

// Unwrap 返回各次拨号的底层错误。
func (e *PeerDialError) Unwrap() []error {
	// 1. 保留各条线路供 errors.Is 和 errors.As 查询。
	errs := make([]error, 0, len(e.Failures))
	for _, failure := range e.Failures {
		errs = append(errs, failure.Err)
	}
	return errs
}

// redactDialError 隐藏拨号错误中的 URL 认证信息。
func redactDialError(err error) error {
	// 1. 非 URL 错误原样返回。
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	// 2. 复制 URL 错误并替换其中的地址，保留错误链。
	redacted := *urlErr
	redacted.URL = RedactURL(urlErr.URL)
	return &redacted
}

// RedactURL 返回隐去认证信息（用户信息、?token= 等查询参数）后的地址。
func RedactURL(rawURL string) string {
	// 1. 解析地址，解析失败时返回隐藏占位文本。
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "<unparsable url>"
	}
	// 2. 清除认证信息、查询参数和片段，返回地址。
	parsed.User, parsed.RawQuery, parsed.Fragment, parsed.ForceQuery = nil, "", "", false
	return parsed.String()
}
