package acp

import (
	"github.com/VaalaCat/openvaala/pkg/defs"
	sdk "github.com/coder/acp-go-sdk"
)

// ── ACP Provider 查询位置 ──

type optionsCacheKey struct{ executorID, cwd, selections string }

type listPosition struct {
	Cursor string
	Skip   int
}

// ── ACP Session 扩展通知 ──

// asyncTaskUpdate 由 ACP 后端在异步任务启动或状态变化时随 session/update 发送。
type asyncTaskUpdate struct {
	SessionUpdate string `json:"sessionUpdate"`
	AsyncTaskID   string `json:"asyncTaskId"`
	TaskType      string `json:"taskType"`
	State         string `json:"state"`
}

// ── ACP Session 通知分片 ──

type protocolChunk struct {
	role, id   string
	index      int
	item       *defs.Item
	userBlocks []sdk.ContentBlock
}

type protocolToolCall struct {
	index         int
	item          *defs.Item
	name          string
	title         string
	kind          sdk.ToolKind
	input         any
	rawOutput     any
	content       []sdk.ToolCallContent
	isClaude      bool
	convertResult bool
	// terminalOutput 保存终端通知中的输出分片。
	terminalOutput string
}
