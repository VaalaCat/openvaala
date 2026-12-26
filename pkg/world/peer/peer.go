package peer

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/VaalaCat/openvaala/pkg/httpclient"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/VaalaCat/openvaala/pkg/utils/syncmap"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
	"github.com/coder/websocket"
)

const (
	relayInstanceCount    = 2
	relayInstancesCache   = time.Minute
	relayInstancesTimeout = 5 * time.Second
	peerDialTimeout       = 15 * time.Second
)

// PeerDialer 拨通目标节点或域，按入口缓存公开 relay 的实例列表。零值可以直接使用。
type PeerDialer struct {
	instances syncmap.SyncMap[string, relayInstancesEntry]
}

type relayInstancesEntry struct {
	instances []string
	fetched   time.Time
}

var peerCandidateInterval = time.Second

// ErrPeerUnavailable 表示线路地址暂时没有提供 WebSocket 服务。
var ErrPeerUnavailable = errors.New("peer route unavailable")

// DialPeer 竞速直连和 relay 实例，返回完成握手的首条通道。
func (d *PeerDialer) DialPeer(ctx context.Context, target RemoteAccessTarget, identity *NodeIdentity, purpose ChannelPurpose) (SecureChannel, PeerRoute, error) {
	// 1. 将直连地址按配置顺序入队，每条线路共用同一套单次期限。
	startedAt := time.Now()
	raceCtx, cancel := context.WithCancel(ctx)
	var tasks sync.WaitGroup
	defer func() {
		cancel()
		tasks.Wait()
	}()
	query := "target=" + base64.RawURLEncoding.EncodeToString(target.PublicKey)
	queue := make([]PeerRoute, 0, len(target.Entries.DirectURLs))
	for _, base := range target.Entries.DirectURLs {
		queue = append(queue, PeerRoute{URL: base})
	}
	type peerDialResult struct {
		channel SecureChannel
		route   PeerRoute
		attempt int
		err     error
	}
	results := make(chan peerDialResult)
	discoveries := make(chan []PeerRoute)
	var dialing, discovering, lastAttempt int
	var nextDialAt time.Time
	dialError := &PeerDialError{Target: target.GetDisplayName()}
	timer := time.NewTimer(0)
	defer timer.Stop()
	// 2. 按入口发现 relay 实例，发现期间直连可以起跑。
	for _, entryURL := range target.Entries.Relays {
		entry, cached := d.instances.Load(entryURL)
		if cached && time.Since(entry.fetched) < relayInstancesCache {
			queue = append(queue, getRelayCandidates(entryURL, entry.instances, target.PublicKey)...)
			continue
		}
		discovering++
		tasks.Go(func() {
			instances, err := GetRelayInstances(raceCtx, entryURL)
			if err != nil {
				instances = entry.instances
			}
			if raceCtx.Err() == nil {
				d.instances.Store(entryURL, relayInstancesEntry{instances, time.Now()})
			}
			select {
			case discoveries <- getRelayCandidates(entryURL, instances, target.PublicKey):
			case <-raceCtx.Done():
			}
		})
	}
	for raceCtx.Err() == nil {
		if len(queue) == 0 && dialing == 0 && discovering == 0 {
			break
		}
		// 3. 依次错峰启动候选；上一候选失败时立即放行下一条。
		var dialTimer <-chan time.Time
		if len(queue) != 0 {
			if time.Until(nextDialAt) <= 0 {
				route := queue[0]
				queue = queue[1:]
				dialing++
				lastAttempt++
				attempt := lastAttempt
				nextDialAt = time.Now().Add(peerCandidateInterval)
				tasks.Go(func() {
					dialCtx, stop := context.WithTimeout(raceCtx, peerDialTimeout)
					defer stop()
					path, dialQuery := "/world/v1/direct", query+"&purpose="+url.QueryEscape(string(purpose))
					if route.RelayEntry != "" {
						path, dialQuery = "/world/v1/relay/dial", query
					}
					channel, err := dialPeerChannel(dialCtx, route.URL, path, dialQuery, identity, target.PublicKey, purpose)
					select {
					case results <- peerDialResult{channel, route, attempt, err}:
					case <-raceCtx.Done():
						if channel != nil {
							channel.Close()
						}
					}
				})
				continue
			}
			timer.Reset(time.Until(nextDialAt))
			dialTimer = timer.C
		}
		// 4. 接收发现和握手结果；返回首条成功线路，或记下失败的线路及原因。
		select {
		case <-raceCtx.Done():
		case <-dialTimer:
		case candidates := <-discoveries:
			discovering--
			queue = append(queue, candidates...)
		case result := <-results:
			dialing--
			if result.err == nil {
				telemetry.GetLogger(ctx).Info("world peer dial connected", "target", target.GetDisplayName(), "url", result.route.URL, "relay_entry", result.route.RelayEntry, "elapsed", time.Since(startedAt))
				return result.channel, result.route, nil
			}
			failure := PeerRouteFailure{Route: result.route, Err: result.err}
			if endpoint, err := worldprotocol.ParseWorldBaseURL(result.route.URL, true); err == nil {
				failure.Host = endpoint.Host
			}
			dialError.Failures = append(dialError.Failures, failure)
			if result.attempt == lastAttempt {
				nextDialAt = time.Time{}
			}
		}
	}
	// 5. 返回逐线路错误，保留 World 调用方使用的不可达错误码。
	if err := ctx.Err(); err != nil {
		return nil, PeerRoute{}, err
	}
	return nil, PeerRoute{}, dialError
}

// GetRelayInstances 请求入口的公开列表。尚未发布该接口的入口按单实例处理。
func GetRelayInstances(ctx context.Context, relayURL string) ([]string, error) {
	endpoint, err := relayInstancesURL(relayURL)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, relayInstancesTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	client := httpclient.NewHTTPClient(httpclient.NewHTTPClientOpt())
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("get relay instances: %s", resp.Status)
	}
	var result worldprotocol.RelayInstancesResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}
	return result.Instances, nil
}

// dialPeerChannel 在同一拨号期限内完成 WebSocket 升级和端到端握手。
func dialPeerChannel(ctx context.Context, base, path, query string, identity *NodeIdentity, peerKey ed25519.PublicKey, purpose ChannelPurpose) (SecureChannel, error) {
	endpoint, err := GetWorldSocketURL(base, path)
	if err != nil {
		return nil, err
	}
	socket, err := DialChannelSocket(ctx, endpoint+"?"+query)
	if err != nil {
		return nil, err
	}
	return DialSecureChannel(ctx, &WebSocketFrames{socket}, identity, peerKey, purpose)
}

// AcceptRelayChannel 拨回本次配对地址并用本机身份完成端到端握手。
func AcceptRelayChannel(ctx context.Context, acceptURL string, identity NodeIdentity) (AcceptedChannel, error) {
	socket, err := DialChannelSocket(ctx, acceptURL)
	if err != nil {
		return AcceptedChannel{}, err
	}
	return AcceptSecureChannel(ctx, &WebSocketFrames{socket}, identity)
}

// DialChannelSocket 拨通承载 World 帧的 WebSocket。
func DialChannelSocket(ctx context.Context, endpoint string) (*websocket.Conn, error) {
	// 1. 升级到 WebSocket，返回实际连接或拨号错误。
	socket, response, err := websocket.Dial(ctx, endpoint, nil)
	if err != nil {
		if response != nil && response.StatusCode == http.StatusServiceUnavailable {
			return nil, fmt.Errorf("%w: %w", ErrPeerUnavailable, err)
		}
		return nil, err
	}
	// 2. 设置 World 加密帧的读取上限。
	socket.SetReadLimit(worldprotocol.ChannelFrameLimit)
	return socket, nil
}
