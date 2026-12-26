package world

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/VaalaCat/openvaala/pkg/defs"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
)

const worldControlTimeout = 15 * time.Second

// InspectPeer 查询对端可用的 Agent、模型和本地对话。
func (n *worldNodeImpl) InspectPeer(ctx context.Context, req InspectNodeRequest) (InspectNodeResult, error) {
	// 1. 在已认证的 World 通道查询对端。
	var result InspectNodeResult
	err := n.requestPeerControl(ctx, "inspect_peer", req.To, "", "", req, &result)
	return result, err
}

// ReadConversation 读取对端会话的一页历史。
func (n *worldNodeImpl) ReadConversation(ctx context.Context, req ReadConversationRequest) (ReadConversationResult, error) {
	// 1. 本地来源只用于核对线程归属。
	sourceID := req.SourceConversationID
	req.SourceConversationID = ""
	var result ReadConversationResult
	err := n.requestPeerControl(ctx, "read_conversation", req.To, req.ThreadID, sourceID, req, &result)
	return result, err
}

// InterruptSession 请求中断对端 Session 的活动 Turn。
func (n *worldNodeImpl) InterruptSession(ctx context.Context, req InterruptSessionRequest) (InterruptSessionResult, error) {
	// 1. 本地来源只用于核对线程归属。
	sourceID := req.SourceConversationID
	req.SourceConversationID = ""
	var result InterruptSessionResult
	err := n.requestPeerControl(ctx, "interrupt_session", req.To, req.ThreadID, sourceID, req, &result)
	return result, err
}

func (n *worldNodeImpl) requestPeerControl(ctx context.Context, action, to, threadID string, sourceID defs.ConversationID, request, result any) error {
	// 1. 请求的拨号、发送和响应共用一个时限。
	ctx, cancel := context.WithTimeoutCause(ctx, worldControlTimeout, errWorldControlTimeout)
	defer cancel()
	payload, err := json.Marshal(request)
	if err != nil {
		return err
	}
	msg := wireMessage{Kind: "control_request", MessageID: string(defs.NewItemID()), From: n.address, ThreadID: threadID, Action: action, Payload: payload}
	response := make(chan wireMessage, 1)
	if !n.post(ctx, peerControlRequested{ctx: ctx, message: msg, to: to, sourceConversationID: sourceID, response: response}) {
		return cmp.Or[error](context.Cause(ctx), errWorldPeerOffline)
	}

	// 2. 等对端回复，取消时交回节点注销等待。
	select {
	case data := <-response:
		if data.ErrorCode != "" {
			return &worldError{data.ErrorCode, data.Body}
		}
		return json.Unmarshal(data.Payload, result)
	case <-ctx.Done():
		n.post(context.WithoutCancel(ctx), peerControlWaitEnded{messageID: msg.MessageID})
		return context.Cause(ctx)
	case <-n.stopped:
		return errWorldPeerOffline
	}
}

func (n *worldNodeImpl) handlePeerControlRequested(ctx context.Context, e peerControlRequested) {
	// 1. 按首封出站信确定节点和来源对话；操作者可直接指定线程。
	if e.ctx.Err() != nil {
		return
	}
	msg, to := e.message, e.to
	fail := func(err error) {
		e.response <- wireMessage{ErrorCode: ErrorCode(err), Body: err.Error()}
	}
	if msg.ThreadID != "" {
		first, found, err := n.getFirstOutboundThreadMessage(e.ctx, msg.ThreadID)
		if err != nil {
			fail(err)
			return
		}
		if !found || e.sourceConversationID != "" && string(e.sourceConversationID) != first.ConversationID {
			fail(errWorldTargetNotFound)
			return
		}
		to = first.PeerAddr
	}
	address, err := ParseAddress(to, n.address.Domain)
	if err != nil {
		fail(err)
		return
	}

	// 2. 控制帧只走实时通道，由循环在发出前登记等待。
	peer, found := n.directory[address.NodeAddress()]
	if address.Domain != n.address.Domain || found && !peer.CanControl {
		fail(errWorldControlNotAllowed)
		return
	}
	if !n.isReachable(address.NodeAddress()) {
		fail(errWorldPeerOffline)
		return
	}
	msg.To = Address{Node: address.Node, Domain: address.Domain}
	link := n.getChannel(address.NodeAddress())
	if link == nil {
		link = n.dialPeer(ctx, msg.To)
	}
	n.controlWaiters[msg.MessageID] = controlWaiter{link: link, response: e.response}
	n.queueMessage(ctx, msg, link)
}

func (n *worldNodeImpl) handleInboundControl(ctx context.Context, link *peerChannel, msg wireMessage) {
	// 1. 核对当前控制授权和线程的认证对端。
	response := wireMessage{Kind: "control_response", MessageID: string(defs.NewItemID()), From: n.address, To: link.peer, InReplyTo: msg.MessageID}
	if link.peer.Domain != n.address.Domain || !n.directory[link.peer.NodeAddress()].AllowPeerControl {
		n.queueControlResponse(ctx, link, response, errWorldControlNotAllowed)
		return
	}
	var binding ThreadBinding
	if msg.ThreadID != "" {
		thread, found, err := getRecord[ThreadBinding](ctx, n.opt.Records, worldThreads, msg.ThreadID)
		if err != nil {
			n.queueControlResponse(ctx, link, response, err)
			return
		}
		boundPeer, _, _ := strings.Cut(thread.PeerAddr, "/")
		if !found || thread.ConversationID == "" || boundPeer != link.peer.NodeAddress() {
			n.queueControlResponse(ctx, link, response, errWorldTargetNotFound)
			return
		}
		binding = thread
	}

	// 2. 宿主查询可与本节点收发并行，完成后由循环回复原通道。
	n.tasks.Go(func() {
		ctx, cancel := context.WithTimeout(link.ctx, worldControlTimeout)
		defer cancel()
		var result any
		var err error
		switch msg.Action {
		case "inspect_peer":
			var req InspectNodeRequest
			if err = json.Unmarshal(msg.Payload, &req); err == nil {
				result, err = n.host.InspectNode(ctx, req)
			}
		case "read_conversation":
			var req ReadConversationRequest
			if err = json.Unmarshal(msg.Payload, &req); err == nil {
				if binding.ConversationID != "" {
					req.ConversationID = defs.ConversationID(binding.ConversationID)
					req.SessionID = defs.SessionID(binding.TargetSessionID)
				}
				result, err = n.host.ReadConversation(ctx, req)
			}
		case "interrupt_session":
			var req InterruptSessionRequest
			if err = json.Unmarshal(msg.Payload, &req); err == nil {
				if binding.ConversationID != "" {
					req.ConversationID = defs.ConversationID(binding.ConversationID)
					req.SessionID = defs.SessionID(binding.TargetSessionID)
				}
				result, err = n.host.InterruptSession(ctx, req)
			}
		default:
			err = errWorldControlUnsupported
		}
		var syntax *json.SyntaxError
		var invalidType *json.UnmarshalTypeError
		if errors.As(err, &syntax) || errors.As(err, &invalidType) {
			err = &worldError{"invalid_arguments", err.Error()}
		}
		if err == nil {
			response.Payload, err = json.Marshal(result)
		}
		if err == nil {
			data, encodeErr := json.Marshal(response)
			err = encodeErr
			if len(data) > worldpeer.MaxChannelMessage {
				err = &worldError{"invalid_arguments", "world control response exceeds the frame limit, reduce limit"}
			}
		}
		if err != nil {
			response.Payload = nil
			response.ErrorCode, response.Body = ErrorCode(err), err.Error()
		}
		n.post(link.ctx, inboundControlFinished{link: link, response: response})
	})
}

func (n *worldNodeImpl) queueControlResponse(ctx context.Context, link *peerChannel, response wireMessage, err error) {
	// 1. 通过请求所在的通道返回结果或授权错误。
	if err != nil {
		response.Payload = nil
		response.ErrorCode, response.Body = ErrorCode(err), err.Error()
	}
	n.queueMessage(ctx, response, link)
}
