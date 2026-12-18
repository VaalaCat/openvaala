package worldserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/VaalaCat/openvaala/pkg/utils/syncmap"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/gin-gonic/gin"
)

// Relay 按公钥登记挂靠，为一次拨号配对两条二进制 WebSocket。
type Relay struct {
	instances   []string
	domain      *worldServerImpl
	attachments syncmap.SyncMap[string, relayAttachment]
	waiting     syncmap.SyncMap[string, relayPair]
	connections chan relayConnection
	stopped     chan struct{}
}

var relayPairTimeout = 10 * time.Second

type relayAttachment struct {
	local     chan<- string
	localBase string
	socket    *websocket.Conn
	// 这是由 relay 负责关闭的独立 attach 连接吗？
	independent bool
}

type relayPair struct {
	ctx    context.Context
	accept chan *websocket.Conn
}

type relayConnection struct {
	socket       *websocket.Conn
	path         string
	target       string
	connectionID string
}

// NewRelay 创建接受持钥者挂靠的 relay。
func NewRelay(instances []string) *Relay {
	return &Relay{instances: append([]string{}, instances...), connections: make(chan relayConnection), stopped: make(chan struct{})}
}

// RegisterRoutes 将三种已升级的连接交给运行中的 relay。
func (r *Relay) RegisterRoutes(router gin.IRouter) {
	if r.domain == nil {
		router.GET("/world/v1/relay/instances", func(c *gin.Context) {
			c.Header("Access-Control-Allow-Origin", "*")
			c.JSON(http.StatusOK, worldprotocol.RelayInstancesResult{Instances: r.instances})
		})
	}
	for _, path := range []string{"attach", "dial", "accept"} {
		router.GET("/world/v1/relay/"+path, func(c *gin.Context) {
			socket, err := websocket.Accept(c.Writer, c.Request, &websocket.AcceptOptions{InsecureSkipVerify: path == "dial"})
			if err != nil {
				return
			}
			select {
			case r.connections <- relayConnection{socket, path, c.Query("target"), c.Query("connection_id")}:
			case <-r.stopped:
				socket.CloseNow()
			case <-c.Request.Context().Done():
				socket.CloseNow()
			}
		})
	}
}

// Run 接收挂靠与配对连接，退出前等待它们的读写任务。
func (r *Relay) Run(ctx context.Context) error {
	var tasks sync.WaitGroup
	defer tasks.Wait()
	defer close(r.stopped)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case conn := <-r.connections:
			tasks.Go(func() {
				switch conn.path {
				case "attach":
					r.handleAttach(ctx, conn.socket)
				case "dial":
					r.handleDial(ctx, conn.socket, conn.target)
				case "accept":
					r.handleAccept(conn.socket, conn.connectionID)
				}
			})
		}
	}
}

func relayKey(key []byte) string { return base64.RawURLEncoding.EncodeToString(key) }

// attach 登记一条挂靠，主动关闭被替换的独立连接。
func (r *Relay) attach(ctx context.Context, key []byte, attachment relayAttachment) {
	// 1. 记录新接入或替换，独立 socket 由 relay 关闭。
	target := relayKey(key)
	logger := telemetry.GetLogger(ctx)
	if previous, replaced := r.attachments.Swap(target, attachment); replaced {
		logger.Info("relay attachment replaced", "target", target)
		if previous.independent {
			previous.socket.CloseNow()
		}
	} else {
		logger.Info("relay attachment accepted", "target", target)
	}
}

// detach 移除已经结束且未被替换的挂靠。
func (r *Relay) detach(ctx context.Context, key []byte, socket *websocket.Conn) {
	// 1. 仅在实际移除时记录断开。
	target := relayKey(key)
	if r.attachments.DeleteIf(target, func(attached relayAttachment) bool { return attached.socket == socket }) {
		telemetry.GetLogger(ctx).Info("relay attachment closed", "target", target)
	}
}

// revokeMember 结束被吊销成员在域内模式下的挂靠。
func (r *Relay) revokeMember(ctx context.Context, key []byte) {
	if r.domain == nil {
		return
	}
	target := relayKey(key)
	if attachment, ok := r.attachments.LoadAndDelete(target); ok {
		telemetry.GetLogger(ctx).Info("relay attachment closed", "target", target, "reason", "member revoked")
		if attachment.independent {
			attachment.socket.CloseNow()
		}
	}
}

// handleAttach 校验挑战签名，域内模式同时向控制面核对成员资格。
func (r *Relay) handleAttach(ctx context.Context, socket *websocket.Conn) {
	defer socket.CloseNow()
	socket.SetReadLimit(controlSizeLimit)
	proofCtx, cancel := context.WithTimeout(ctx, challengeTimeout)
	key, err := readChallengeProof(proofCtx, socket, worldprotocol.ChallengeRelayAttach)
	cancel()
	if err != nil {
		socket.Close(websocket.StatusPolicyViolation, "authentication rejected")
		return
	}
	if r.domain != nil {
		result := make(chan error, 1)
		if err = r.domain.submitWorldServerEvent(ctx, worldServerRelayAttachRequested{key, socket, result}); err != nil {
			return
		}
		if err = <-result; err != nil {
			socket.Close(websocket.StatusPolicyViolation, "authentication rejected")
			return
		}
	} else {
		r.attach(ctx, key, relayAttachment{socket: socket, independent: true})
	}
	defer r.detach(ctx, key, socket)
	if err := writeControl(ctx, socket, worldprotocol.ControlTypeRelayAttached, nil); err != nil {
		return
	}
	<-socket.CloseRead(ctx).Done()
}

// readChallengeProof 核对公钥派生的节点标识及此次连接的挑战签名。
func readChallengeProof(ctx context.Context, socket *websocket.Conn, purpose worldprotocol.ChallengePurpose) (ed25519.PublicKey, error) {
	challenge := make([]byte, 32)
	rand.Read(challenge)
	if err := writeControl(ctx, socket, worldprotocol.ControlTypeChallenge, worldprotocol.ChallengeMessage{Challenge: challenge}); err != nil {
		return nil, err
	}
	var envelope worldprotocol.ControlEnvelope
	if err := wsjson.Read(ctx, socket, &envelope); err != nil {
		return nil, err
	}
	var proof worldprotocol.ChallengeResponse
	if envelope.Type != worldprotocol.ControlTypeChallengeResponse || json.Unmarshal(envelope.Payload, &proof) != nil {
		return nil, errors.New("invalid challenge response")
	}
	now := time.Now().Unix()
	skew := int64(challengeSkew / time.Second)
	if proof.Timestamp < now-skew || proof.Timestamp > now+skew {
		return nil, errors.New("invalid challenge timestamp")
	}
	if len(proof.PublicKey) != ed25519.PublicKeySize || proof.NodeID != worldprotocol.GetNodeIDFromSignPublic(proof.PublicKey) ||
		!ed25519.Verify(proof.PublicKey, worldprotocol.ChallengeSignBytes(purpose, challenge, proof.NodeID, proof.Timestamp), proof.Signature) {
		return nil, errors.New("invalid node identity proof")
	}
	return proof.PublicKey, nil
}

// handleAccept 消费一次连接号，成功交接后由拨号任务关闭两端。
func (r *Relay) handleAccept(socket *websocket.Conn, id string) {
	socket.SetReadLimit(worldprotocol.ChannelFrameLimit)
	if pair, ok := r.waiting.LoadAndDelete(id); ok && pair.ctx.Err() == nil {
		select {
		case pair.accept <- socket:
			return
		case <-pair.ctx.Done():
		}
	}
	socket.Close(4004, "world_target_unreachable")
}

// handleDial 在配对期间读取发起方首帧，配对成功后按消息边界双向转发。
func (r *Relay) handleDial(parent context.Context, dial *websocket.Conn, target string) {
	defer dial.CloseNow()
	attachment, ok := r.attachments.Load(target)
	if !ok {
		telemetry.GetLogger(parent).Warn("relay dial target not attached", "target", target, "close_code", 4004)
		dial.Close(4004, "world_target_unreachable")
		return
	}
	dial.SetReadLimit(worldprotocol.ChannelFrameLimit)
	ctx, cancel := context.WithCancel(parent)
	var tasks sync.WaitGroup
	defer tasks.Wait()
	defer cancel()
	frames := make(chan []byte, 1)
	tasks.Go(func() {
		defer cancel()
		for {
			kind, frame, err := dial.Read(ctx)
			if err != nil || kind != websocket.MessageBinary {
				return
			}
			select {
			case frames <- frame:
			case <-ctx.Done():
				return
			}
		}
	})
	pairCtx, stop := context.WithTimeout(ctx, relayPairTimeout)
	defer stop()
	pair := relayPair{pairCtx, make(chan *websocket.Conn)}
	var nonce [16]byte
	rand.Read(nonce[:])
	id := base64.RawURLEncoding.EncodeToString(nonce[:])
	r.waiting.Store(id, pair)
	defer r.waiting.Delete(id)
	// 挂靠连接由 relay 持有，通知写入沿用控制帧期限。
	if attachment.local != nil {
		select {
		case attachment.local <- (worldprotocol.RelayIncoming{ConnectionID: id}).GetAcceptURL(attachment.localBase):
		case <-pairCtx.Done():
			if ctx.Err() == nil {
				telemetry.GetLogger(ctx).Warn("relay pairing timed out", "target", target)
				dial.Close(4004, "world_target_unreachable")
			}
			return
		}
	} else if err := writeControl(parent, attachment.socket, worldprotocol.ControlTypeRelayIncoming, worldprotocol.RelayIncoming{ConnectionID: id}); err != nil {
		dial.Close(4004, "world_target_unreachable")
		return
	}
	var accept *websocket.Conn
	select {
	case accept = <-pair.accept:
	case <-pairCtx.Done():
		if ctx.Err() == nil {
			telemetry.GetLogger(ctx).Warn("relay pairing timed out", "target", target)
			dial.Close(4004, "world_target_unreachable")
		}
		return
	}
	stop()
	defer accept.CloseNow()
	tasks.Go(func() {
		defer cancel()
		for {
			kind, frame, err := accept.Read(ctx)
			if err != nil || kind != websocket.MessageBinary || dial.Write(ctx, kind, frame) != nil {
				return
			}
		}
	})
	for {
		select {
		case <-ctx.Done():
			return
		case frame := <-frames:
			if accept.Write(ctx, websocket.MessageBinary, frame) != nil {
				return
			}
		}
	}
}
