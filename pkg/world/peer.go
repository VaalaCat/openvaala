package world

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/VaalaCat/openvaala/pkg/httpclient"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/VaalaCat/openvaala/pkg/utils/syncmap"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	relayInstanceCount    = 2
	relayInstancesRefresh = 10 * time.Minute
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

var (
	peerCandidateInterval   = time.Second
	relayAttachPingInterval = 15 * time.Second
	relayAttachPingTimeout  = 10 * time.Second
)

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
			instances, err := getRelayInstances(raceCtx, entryURL)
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

// getRelayInstances 请求入口的公开列表。尚未发布该接口的入口按单实例处理。
func getRelayInstances(ctx context.Context, relayURL string) ([]string, error) {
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
	socket, err := dialChannelSocket(ctx, endpoint+"?"+query)
	if err != nil {
		return nil, err
	}
	return DialSecureChannel(ctx, &directFrameTransport{socket}, identity, peerKey, purpose)
}

// AcceptRelayChannel 拨回本次配对地址并用本机身份完成端到端握手。
func AcceptRelayChannel(ctx context.Context, acceptURL string, identity NodeIdentity) (AcceptedChannel, error) {
	socket, err := dialChannelSocket(ctx, acceptURL)
	if err != nil {
		return AcceptedChannel{}, err
	}
	return AcceptSecureChannel(ctx, &directFrameTransport{socket}, identity)
}

func dialChannelSocket(ctx context.Context, endpoint string) (*websocket.Conn, error) {
	socket, response, err := websocket.Dial(ctx, endpoint, nil)
	if err != nil {
		if response != nil && response.StatusCode == http.StatusServiceUnavailable {
			return nil, fmt.Errorf("%w: %w", ErrPeerUnavailable, err)
		}
		return nil, err
	}
	socket.SetReadLimit(worldprotocol.ChannelFrameLimit)
	return socket, nil
}

// handleAcceptedPeer 将 RPC 通道交给 Runtime，读出 World 来信后提交给节点循环。
func (n *worldNodeImpl) handleAcceptedPeer(nodeCtx, ctx context.Context, accepted AcceptedChannel) {
	if accepted.Purpose == ChannelPurposeRPC && n.rpc != nil {
		_ = n.rpc.ServeWorldRPC(nodeCtx, accepted.Channel)
		return
	}
	if accepted.Purpose != ChannelPurposeWorld {
		accepted.Channel.Close()
		return
	}
	message, err := readWorldMessage(ctx, accepted.Channel)
	if err != nil || !n.post(ctx, channelNegotiated{secure: accepted.Channel, peerKey: accepted.PeerKey, firstMessage: &message}) {
		accepted.Channel.Close()
	}
}

const inboundChannelTimeout = 5 * time.Second

// runControlConnection 维持节点到本域控制面的连接，断开后按退避间隔重连。
func runControlConnection(ctx context.Context, base string, identity NodeIdentity, announce worldprotocol.NodeAnnounce, events chan<- nodeEvent) {
	delay := 100 * time.Millisecond
	for ctx.Err() == nil {
		socket, err := dialAttachment(ctx, base, "/world/v1/connect")
		if err == nil {
			if readControlConnection(ctx, socket, base, identity, announce, events) {
				delay = 100 * time.Millisecond
			}
			socket.CloseNow()
			sendAttachmentEvent[nodeEvent](ctx, events, controlReceived{socket: socket})
			sendAttachmentEvent[nodeEvent](ctx, events, RelayAttachmentChanged{base, false})
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(getRelayReconnectDelay(delay)):
		}
		delay = min(delay*2, 5*time.Second)
	}
}

// readControlConnection 上报公告并处理本域控制帧，本次连接是否成功？
func readControlConnection(ctx context.Context, socket *websocket.Conn, base string, identity NodeIdentity, announce worldprotocol.NodeAnnounce, events chan<- nodeEvent) bool {
	handshake, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if answerAttachmentChallenge(handshake, socket, identity, worldprotocol.ChallengeConnect) != nil ||
		writeControl(handshake, socket, worldprotocol.ControlTypeNodeAnnounce, announce) != nil {
		return false
	}
	connected := false
	readCtx := handshake
	for {
		var frame worldprotocol.ControlEnvelope
		if wsjson.Read(readCtx, socket, &frame) != nil {
			return connected
		}
		switch frame.Type {
		case worldprotocol.ControlTypeRelayAttached:
			connected = true
			readCtx = ctx
			sendAttachmentEvent[nodeEvent](ctx, events, RelayAttachmentChanged{base, true})
		case worldprotocol.ControlTypeRelayIncoming:
			if e, ok := getRelayIncoming(base, frame.Payload); ok {
				sendAttachmentEvent[nodeEvent](ctx, events, e)
			}
		case worldprotocol.ControlTypePing:
			writeCtx, stop := context.WithTimeout(ctx, 2*time.Second)
			err := writeControl(writeCtx, socket, worldprotocol.ControlTypePong, nil)
			stop()
			if err != nil {
				return connected
			}
		case worldprotocol.ControlTypeDirectory:
			connected = true
			readCtx = ctx
			sendAttachmentEvent[nodeEvent](ctx, events, controlReceived{socket, frame})
		default:
			sendAttachmentEvent[nodeEvent](ctx, events, controlReceived{socket, frame})
		}
	}
}

// relayAttachment 保存一次实例挂靠的取消入口和确认状态。
type relayAttachment struct {
	cancel   context.CancelFunc
	attached bool
}

// relayInstanceUpdate 由实例连接在挂靠确认或断开时发给入口循环。
type relayInstanceUpdate struct {
	instance   string
	attachment *relayAttachment
	attached   bool
	err        error
}

// RunRelayAttachments 维护一个公开入口的实例挂靠，按入口报告可达状态。
func RunRelayAttachments(ctx context.Context, base string, identity NodeIdentity, events chan<- RelayEvent) {
	var tasks sync.WaitGroup
	defer tasks.Wait()
	attachments := make(map[string]*relayAttachment)
	updates := make(chan relayInstanceUpdate)
	var selected []string
	reportedConnected := false
	reportedFailure := false
	logger := telemetry.GetLogger(ctx)
	delay := 100 * time.Millisecond
	refresh := time.NewTimer(0)
	defer refresh.Stop()
	for {
		var failedUpdate relayInstanceUpdate
		select {
		case <-ctx.Done():
			return
		case <-refresh.C:
			// 1. 启动、重连和定期刷新时选实例；发现失败则沿用已有挂靠。
			instances, err := getRelayInstances(ctx, base)
			if err == nil || len(attachments) == 0 {
				selected = selectRelayInstances(instances, identity.SignPublic)
				if len(selected) == 0 {
					selected = []string{base}
				}
			}
			for _, instance := range selected {
				if attachments[instance] != nil {
					continue
				}
				connCtx, cancel := context.WithCancel(ctx)
				a := &relayAttachment{cancel: cancel}
				attachments[instance] = a
				tasks.Go(func() { a.Run(connCtx, instance, identity, events, updates) })
			}
			refresh.Reset(relayInstancesRefresh)
		case update := <-updates:
			// 2. 只处理登记中的这次挂靠。仍被选中的实例断开后，按退避间隔重试。
			a := attachments[update.instance]
			if a != update.attachment {
				continue
			}
			a.attached = update.attached
			if update.attached {
				delay = 100 * time.Millisecond
			} else {
				failedUpdate = update
				a.cancel()
				delete(attachments, update.instance)
				if slices.Contains(selected, update.instance) {
					refresh.Reset(getRelayReconnectDelay(delay))
					delay = min(delay*2, 5*time.Second)
				}
			}
		}

		// 3. 等新选择全部确认后撤掉旧挂靠；任一实例已挂上，入口即可达。
		selectedAttached := isRelaySelectionAttached(selected, attachments)
		connected := false
		for instance, a := range attachments {
			if selectedAttached && !slices.Contains(selected, instance) {
				a.cancel()
				delete(attachments, instance)
				continue
			}
			connected = connected || a.attached
		}
		if !connected && failedUpdate.err != nil && !reportedFailure {
			message := "relay attachment failed"
			if reportedConnected {
				message = "relay attachment disconnected"
			}
			logger.Warn(message, "relay_entry", base, "instance", failedUpdate.instance, "reason", failedUpdate.err)
			reportedFailure = true
		}
		if connected != reportedConnected {
			reportedConnected = connected
			if connected {
				if reportedFailure {
					logger.Info("relay attachment restored", "relay_entry", base)
				} else {
					logger.Info("relay attachment connected", "relay_entry", base)
				}
				reportedFailure = false
			}
			sendAttachmentEvent[RelayEvent](ctx, events, RelayAttachmentChanged{base, connected})
		}
	}
}

// Run 以签名身份挂靠一个公开实例，确认后将拨入通知交给节点或域控制面。
func (a *relayAttachment) Run(ctx context.Context, instance string, identity NodeIdentity, events chan<- RelayEvent, updates chan<- relayInstanceUpdate) {
	// 1. 建立挂靠并交付当前实例状态。
	report := func(attached bool, err error) {
		select {
		case updates <- relayInstanceUpdate{instance, a, attached, err}:
		case <-ctx.Done():
		}
	}
	var reason error
	defer func() { report(false, reason) }()
	socket, err := dialAttachment(ctx, instance, "/world/v1/relay/attach")
	if err != nil {
		reason = err
		return
	}
	defer socket.CloseNow()
	handshake, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if reason = answerAttachmentChallenge(handshake, socket, identity, worldprotocol.ChallengeRelayAttach); reason != nil {
		return
	}
	var frame worldprotocol.ControlEnvelope
	if reason = wsjson.Read(handshake, socket, &frame); reason != nil {
		return
	}
	if frame.Type != worldprotocol.ControlTypeRelayAttached {
		reason = fmt.Errorf("expected relay attachment confirmation, got %s", frame.Type)
		return
	}
	// 2. 确认后启动 WS 心跳；心跳失败时取消本次挂靠的读循环。
	attachedCtx, stopAttached := context.WithCancelCause(ctx)
	var tasks sync.WaitGroup
	defer func() {
		stopAttached(nil)
		tasks.Wait()
	}()
	tasks.Go(func() {
		ticker := time.NewTicker(relayAttachPingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-attachedCtx.Done():
				return
			case <-ticker.C:
			}
			pingCtx, stopPing := context.WithTimeout(attachedCtx, relayAttachPingTimeout)
			err := socket.Ping(pingCtx)
			stopPing()
			if err != nil {
				stopAttached(fmt.Errorf("relay attachment heartbeat: %w", err))
				return
			}
		}
	})
	report(true, nil)
	// 3. 将拨入通知交给节点，读失败后交付断开原因。
	for {
		if reason = wsjson.Read(attachedCtx, socket, &frame); reason != nil {
			if cause := context.Cause(attachedCtx); cause != nil {
				reason = cause
			}
			return
		}
		if frame.Type == worldprotocol.ControlTypeRelayIncoming {
			if e, ok := getRelayIncoming(instance, frame.Payload); ok {
				sendAttachmentEvent[RelayEvent](attachedCtx, events, e)
			}
		}
	}
}

func dialAttachment(ctx context.Context, base, path string) (*websocket.Conn, error) {
	endpoint, err := GetWorldSocketURL(base, path)
	if err != nil {
		return nil, err
	}
	dialCtx, cancel := context.WithTimeout(ctx, inboundChannelTimeout)
	defer cancel()
	socket, _, err := websocket.Dial(dialCtx, endpoint, nil)
	if err != nil {
		return nil, err
	}
	socket.SetReadLimit(1 << 20)
	return socket, nil
}

func getRelayIncoming(base string, payload json.RawMessage) (RelayIncoming, bool) {
	var incoming worldprotocol.RelayIncoming
	if json.Unmarshal(payload, &incoming) != nil || incoming.ConnectionID == "" {
		return RelayIncoming{}, false
	}
	return RelayIncoming{incoming.GetAcceptURL(base)}, true
}

// sendAttachmentEvent 将挂靠通知交给本进程的接收方。
func sendAttachmentEvent[T nodeEvent](ctx context.Context, events chan<- T, event T) {
	select {
	case events <- event:
	case <-ctx.Done():
	}
}

// getRelayStatus 按发布的拨号顺序返回最近的挂靠状态。
func (n *worldNodeImpl) getRelayStatus() []RelayStatus {
	status := make([]RelayStatus, len(n.opt.Relays))
	for i, base := range n.opt.Relays {
		status[i] = RelayStatus{URL: base, Connected: n.attachments[base], Implicit: i == 0}
	}
	return status
}

// answerAttachmentChallenge 用挂靠者身份签署本次连接收到的挑战。
func answerAttachmentChallenge(ctx context.Context, socket *websocket.Conn, identity NodeIdentity, purpose worldprotocol.ChallengePurpose) error {
	var envelope worldprotocol.ControlEnvelope
	var challenge worldprotocol.ChallengeMessage
	if err := wsjson.Read(ctx, socket, &envelope); err != nil {
		return err
	}
	if envelope.Type != worldprotocol.ControlTypeChallenge || json.Unmarshal(envelope.Payload, &challenge) != nil || len(challenge.Challenge) != 32 {
		return fmt.Errorf("invalid relay challenge")
	}
	response := worldprotocol.ChallengeResponse{NodeID: identity.NodeID, PublicKey: identity.SignPublic, Timestamp: time.Now().Unix()}
	signature, err := identity.Sign(worldprotocol.ChallengeSignBytes(purpose, challenge.Challenge, response.NodeID, response.Timestamp))
	if err != nil {
		return err
	}
	response.Signature = signature
	return writeControl(ctx, socket, worldprotocol.ControlTypeChallengeResponse, response)
}
