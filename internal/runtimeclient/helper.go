package runtimeclient

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/session"
)

// IsConnectionRefused 连接是否被对端拒绝？
func IsConnectionRefused(err error) bool {
	// 1. 匹配 Go 的通用错误码和 Winsock 原生错误码。
	const wsaConnectionRefused syscall.Errno = 10061
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, wsaConnectionRefused)
}

// forkBoundarySentinels 是服务端以 -32602 返回、消息里带着原文的分叉截取点错误。
var forkBoundarySentinels = []error{conversation.ErrForkBoundaryConflict, conversation.ErrForkTurnNotFound}

// getResponseError 将服务端错误转为可识别的 Runtime 错误，或附带方法名的协议错误。
func getResponseError(method string, responseErr *ResponseError) error {
	// 1. 按错误码和分叉截取点错误原文恢复哨兵错误，保留服务端文本。
	switch responseErr.Code {
	case runtimeprotocol.ErrorCodeInvalidParams:
		for _, sentinel := range forkBoundarySentinels {
			if strings.Contains(responseErr.Message, sentinel.Error()) {
				return &serverRuntimeError{
					message:  responseErr.Message,
					sentinel: sentinel,
				}
			}
		}
	case runtimeprotocol.ErrorCodeSessionBusy:
		return &serverRuntimeError{
			message:  responseErr.Message,
			sentinel: session.ErrSessionBusy,
		}
	case runtimeprotocol.ErrorCodeConversationNotFound:
		return &serverRuntimeError{
			message:  responseErr.Message,
			sentinel: runtime.ErrConversationNotFound,
		}
	case runtimeprotocol.ErrorCodeSessionNotFound:
		return &serverRuntimeError{
			message:  responseErr.Message,
			sentinel: runtime.ErrSessionNotFound,
		}
	}
	// 2. 其余协议错误附上请求方法名。
	return fmt.Errorf("%s: %w", method, responseErr)
}

// getReconnectDelay 返回重连前的退避等待时长。
func getReconnectDelay(attempt int) time.Duration {
	// 1. 基础退避为 1、2、4、8、10 秒，实际等待取基础值的 50% 到 100%。
	delay := 10 * time.Second
	if attempt < 5 {
		delay = time.Duration(1<<(attempt-1)) * time.Second
	}
	return delay/2 + rand.N(delay/2)
}

// itemEventTypes 是内容订阅的 item 通知名对应的 Agent 事件类型；工具进度由 deliverContentNotification 单独交付为 ToolProgress。
var itemEventTypes = map[string]agent.AgentEventType{
	"item/started":     agent.AgentEventItemStarted,
	"item/delta":       agent.AgentEventItemDelta,
	"item/completed":   agent.AgentEventItemCompleted,
	"item/interrupted": agent.AgentEventItemInterrupted,
}

// newRunningConversationsChanged 把运行中对话集合的订阅结果变成事件；result 为 nil 表示集合未知。
func newRunningConversationsChanged(result *runtime.RunningConversations, err error) ClientEvent {
	if result == nil {
		return &RunningConversationsChanged{Err: err}
	}
	return &RunningConversationsChanged{IsKnown: true, ConversationIDs: result.ConversationIDs}
}

// newTerminalsChanged 把运行中终端列表的订阅结果变成事件；result 为 nil 表示列表未知。
func newTerminalsChanged(result *runtimeprotocol.TerminalListResult, err error) ClientEvent {
	if result == nil {
		return &TerminalsChanged{Err: err}
	}
	return &TerminalsChanged{IsKnown: true, Terminals: result.Terminals}
}

// GetExternalModelRef 返回后端实际上报的模型，未上报时保留空值。
func GetExternalModelRef(agentName string, options *defs.ExternalOptions) defs.ModelRef {
	if options == nil || options.Model == nil || options.Model.CurrentValue == "" {
		return defs.ModelRef{}
	}
	return defs.ModelRef{ProviderID: agentName, ModelID: options.Model.CurrentValue}
}

// IsExternalModelProvider 判断模型引用的 Provider 是否为已配置的外部 Agent？探测还没完成时也能判断。
func IsExternalModelProvider(ctx context.Context, client Client, providerID string) (bool, error) {
	agents, err := client.ListAgents(ctx)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(agents, func(agent runtime.AgentInfo) bool { return agent.Type.IsExternal() && agent.Name == providerID }), nil
}
