package app

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/charmbracelet/x/ansi"
)

type trajectoryKind string

const (
	trajectoryUser      trajectoryKind = "User"
	trajectoryAgent     trajectoryKind = "Agent"
	trajectoryContext   trajectoryKind = "Context"
	trajectoryReasoning trajectoryKind = "Reasoning"
	trajectoryAssistant trajectoryKind = "Assistant"
	trajectoryTool      trajectoryKind = "Tool"
	trajectoryHook      trajectoryKind = "Hook"
	trajectoryCompact   trajectoryKind = "Compact"
	trajectoryChange    trajectoryKind = "Change"
	trajectoryError     trajectoryKind = "Error"
)

type trajectory struct {
	rows           []*trajectoryRow
	byItem         map[defs.ItemID]*trajectoryRow
	requests       map[defs.ModelCallID]*trajectoryRequest
	turns          map[defs.TurnID]*trajectoryTurn
	order          []*trajectoryTurn
	axisDirty      int
	tokensDirty    bool
	tokensRevision uint64
	tokensChanged  ui.Signal[struct{}]
	axisGeneration uint64
	axisChanged    ui.Signal[struct{}]
	axisHovered    *ui.Signal[defs.ItemID]
	axisDimmed     func(*trajectoryRow) bool
	axisClear      func() bool
	axisFollow     func(defs.ItemID, bool)
	axisFollowList func(float64, float64, float64)
	stopListFollow func()
	rowUpdated     func(*trajectoryRow)
	focus          func(defs.ItemID)
	previousTime   int64
	now            func() time.Time
	clocks         *trajectoryClocks
	runningTurn    defs.TurnID
	changed        ui.Signal[struct{}]
}

type trajectoryRow struct {
	turn              *trajectoryTurn
	item, result      *defs.Item
	kind              trajectoryKind
	streaming, failed bool
	start, end        int64
	request           *trajectoryRequest
	clock             *trajectoryClock
	tokenEstimate     [2]int
	tokens            trajectoryTokens
	toolListText      *[3]string
	changed           ui.Signal[struct{}]
}

type trajectoryRequest struct {
	id                          defs.ModelCallID
	first, thinking, answer     *trajectoryRow
	failure                     *trajectoryRow
	number                      int
	start, thinkingEnd, end     int64
	usage                       defs.TokenUsage
	inputThrough                defs.ItemID
	tokens                      trajectoryTokens
	reported, failed, streaming bool
	toolStarted                 bool
	clock                       *trajectoryClock
}

// trajectoryClock 从收到服务端时间起累计本机经过的时长。
type trajectoryClock struct {
	start, confirmed, elapsed int64
	received                  time.Time
	finished                  bool
}

// trajectoryClocks 保留当前等待和本标签页已观察到的请求、工具时长。
type trajectoryClocks struct {
	tools     map[defs.ItemID]*trajectoryClock
	requests  map[defs.ModelCallID]*trajectoryClock
	waiting   *trajectoryClock
	waitTurn  defs.TurnID
	waitAfter defs.ItemID
}

func (c *trajectoryClock) elapsedAt(now time.Time) int64 {
	return max(c.elapsed, now.Sub(c.received).Milliseconds())
}

func (c *trajectoryClock) getEnd(saved int64) int64 {
	if c != nil {
		return max(saved, c.confirmed+c.elapsed)
	}
	return saved
}

func (r *trajectoryRow) getEnd() int64     { return r.clock.getEnd(r.end) }
func (r *trajectoryRequest) getEnd() int64 { return r.clock.getEnd(r.end) }

func (r *trajectoryRequest) finish(at int64) {
	r.streaming = false
	r.end = max(r.end, at, r.getEnd())
	if r.clock != nil {
		r.clock.confirmed = r.end
		r.clock.elapsed = 0
		r.clock.finished = true
	}
}

type trajectoryTurn struct {
	id                      defs.TurnID
	start, end              int64
	firstUser               *trajectoryRow
	firstRow, firstItem     int
	index                   int
	previousTime            int64
	tools, requests, failed int
	lastRequest             *trajectoryRequest
	lastActivity            defs.ItemID
	waiting                 *trajectoryClock
	lastToolClock           *trajectoryClock
	timed                   bool
}

// rebuildTrajectory 只在轨迹阅读区已挂载时读取当前历史。
func (tab *sessionTab) rebuildTrajectory() {
	tr := tab.trajectory
	if tr == nil {
		return
	}
	tr.axisDirty = 0
	tr.axisGeneration++
	tr.rows = nil
	tr.byItem = make(map[defs.ItemID]*trajectoryRow)
	tr.requests = make(map[defs.ModelCallID]*trajectoryRequest)
	tr.turns = make(map[defs.TurnID]*trajectoryTurn)
	tr.order = nil
	tr.previousTime = 0
	items := tab.items
	tr.clocks = &tab.trajectoryReading.clocks
	if tab.displayedHistory != nil {
		items = tab.displayedHistory
	}
	tr.appendItems(items, 0)
}

// refreshTrajectoryTail 保存或中断只重建受影响轮及其后续记录。
func (tab *sessionTab) refreshTrajectoryTail(index int) {
	tr := tab.trajectory
	if tr == nil || tab.displayedHistory != nil {
		return
	}
	if index == 0 {
		tab.rebuildTrajectory()
		return
	}
	turn := tab.items[index-1].Item.TurnID
	if index < len(tab.items) {
		turn = tab.items[index].Item.TurnID
	}
	group := tr.turns[turn]
	if group == nil {
		tr.appendItems(tab.items[index:], index)
		return
	}
	tab.refreshTrajectoryTurn(group)
}

func (tab *sessionTab) refreshTrajectoryTurn(group *trajectoryTurn) {
	tr := tab.trajectory
	tr.axisDirty = min(tr.axisDirty, group.index)
	for len(tr.order) > 0 {
		last := tr.order[len(tr.order)-1]
		tr.order = tr.order[:len(tr.order)-1]
		delete(tr.turns, last.id)
		if last == group {
			break
		}
	}
	for _, row := range tr.rows[group.firstRow:] {
		delete(tr.byItem, row.item.ID)
		if row.result != nil {
			delete(tr.byItem, row.result.ID)
		}
		if row.request != nil {
			delete(tr.requests, row.request.id)
		}
	}
	clear(tr.rows[group.firstRow:])
	tr.rows = tr.rows[:group.firstRow]
	tr.previousTime = group.previousTime
	tr.appendItems(tab.items[group.firstItem:], group.firstItem)
}

// appendItems 按保存位置读取步骤；结构变化才通知视图。
func (tr *trajectory) appendItems(items []viewItem, offset int) {
	tr.tokensDirty = true
	now := time.Now()
	if tr.now != nil {
		now = tr.now()
	}

	if len(items) == 0 {
		tr.changed.Notify()
		tr.axisChanged.Notify()
		return
	}
	turn := items[len(items)-1].Item.TurnID
	if tr.clocks == nil {
		tr.clocks = &trajectoryClocks{}
	}
	if tr.clocks.tools == nil {
		tr.clocks.tools = make(map[defs.ItemID]*trajectoryClock)
		tr.clocks.requests = make(map[defs.ModelCallID]*trajectoryClock)
	}
	getClock := func(clock *trajectoryClock, start, confirmed int64) *trajectoryClock {
		if clock == nil {
			return &trajectoryClock{start: start, confirmed: confirmed, received: now}
		}
		if clock.finished {
			return clock
		}
		if confirmed > clock.confirmed {
			elapsed := max(0, clock.confirmed+clock.elapsedAt(now)-confirmed)
			clock.confirmed, clock.elapsed = confirmed, elapsed
			clock.received = now.Add(-time.Duration(elapsed) * time.Millisecond)
		} else if offset == 0 {
			clock.elapsed = clock.elapsedAt(now)
		}
		return clock
	}
	results := make(map[string]*defs.Item)
	calls := make(map[string]bool)
	for _, view := range items {
		if r := view.Item.ToolResult; r != nil {
			results[r.CallID] = view.Item
		}
		if c := view.Item.ToolCall; c != nil {
			calls[c.CallID] = true
		}
	}
	for i, view := range items {
		item := view.Item
		oldTime := tr.previousTime
		before := cmp.Or(oldTime, item.UpdatedAt)
		if item.UpdatedAt != 0 {
			tr.previousTime = item.UpdatedAt
		}
		kind := getTrajectoryKind(item)
		if item.ModelCallResult != "" {
			if req := tr.requests[item.ModelCallID]; req != nil {
				req.finish(0)
				tr.axisDirty = min(tr.axisDirty, req.first.turn.index)
			}
		}
		if u := item.ModelCallUsage; u != nil {
			if req := tr.requests[cmp.Or(u.ModelCallID, item.ModelCallID)]; req != nil {
				req.usage, req.reported, req.inputThrough = u.Usage, true, u.InputThroughItemID
				req.finish(0)
				tr.axisDirty = min(tr.axisDirty, req.first.turn.index)
			}
		}
		if kind == "" || item.ToolResult != nil && calls[item.ToolResult.CallID] {
			continue
		}
		group := tr.turns[item.TurnID]
		if group == nil {
			group = &trajectoryTurn{id: item.TurnID, index: len(tr.order), firstRow: len(tr.rows), firstItem: offset + i, previousTime: oldTime}
			tr.turns[item.TurnID] = group
			tr.order = append(tr.order, group)
		}
		tr.axisDirty = min(tr.axisDirty, group.index)
		var waiting *trajectoryClock
		if tr.clocks.waitTurn == group.id && tr.clocks.waitAfter == group.lastActivity &&
			(kind == trajectoryAssistant || kind == trajectoryReasoning || item.ToolCall != nil) {
			waiting = tr.clocks.waiting
			tr.clocks.waiting = nil
		}
		if group.lastActivity != "" && group.id == turn {
			before = max(before, group.end)
		}
		if waiting != nil {
			before = waiting.start
		} else if item.UpdatedAt == 0 && !group.timed && !view.Streaming {
			before = 0
		}
		row := &trajectoryRow{turn: group, item: item, kind: kind, streaming: view.Streaming, start: cmp.Or(item.UpdatedAt, before)}
		if !view.Streaming {
			row.end = item.UpdatedAt
		}
		switch kind {
		case trajectoryAssistant, trajectoryReasoning, trajectoryError:
			row.start = before
			row.failed = kind == trajectoryError
		case trajectoryHook:
			if h := item.HookRun; h != nil {
				row.start, row.end, row.failed = h.StartedAt, h.CompletedAt, h.Status == defs.HookRunFailed
			}
		case trajectoryTool:
			group.tools++
			if c := item.ToolCall; c != nil {
				row.result = results[c.CallID]
				row.end = 0
				row.clock = tr.clocks.tools[item.ID]
				if row.clock == nil && row.result == nil && group.id == turn && (item.UpdatedAt != 0 || view.Streaming) && c.Status != defs.ToolCallInterrupted {
					if item.UpdatedAt == 0 {
						row.start = before
						if prior := group.lastToolClock; prior != nil && !prior.finished {
							row.start = max(row.start, prior.confirmed+prior.elapsedAt(now))
						}
					}
					if waiting != nil {
						row.start = max(row.start, waiting.getEnd(0))
					}
					if q := group.lastRequest; q != nil && !q.toolStarted {
						row.start = max(row.start, q.getEnd())
					}
					row.clock = getClock(nil, row.start, row.start)
					tr.clocks.tools[item.ID] = row.clock
				}
				if row.clock != nil {
					row.start = row.clock.start
					group.lastToolClock = row.clock
				}
				if row.result != nil {
					row.end = row.result.UpdatedAt
					if row.clock != nil && row.end != 0 && item.UpdatedAt != 0 {
						row.end = row.start + max(0, row.end-item.UpdatedAt)
					}
					row.failed = isToolFailed(normalizeToolName(c.Name), row.result.ToolResult)
					tr.byItem[row.result.ID] = row
				}
				if (row.result != nil || c.Status == defs.ToolCallInterrupted) && row.clock != nil {
					row.clock.finished = true
				}
				if q := group.lastRequest; q != nil && !q.toolStarted {
					q.finish(row.start)
					q.toolStarted = true
				}

			} else if item.ToolResult != nil {
				row.end = 0
				row.failed = isToolFailed("", item.ToolResult)
			}
		}
		if group.start == 0 && row.start != 0 {
			group.start = row.start
		}
		group.timed = group.timed || item.UpdatedAt != 0 || row.clock != nil && row.clock.start != 0 || kind == trajectoryHook && row.start != 0
		if row.clock == nil || row.clock.finished {
			group.end = max(group.end, row.getEnd())
		}
		if kind == trajectoryUser && group.firstUser == nil {
			group.firstUser = row
		}
		if row.failed && item.Kind != defs.ItemTurnInterrupted {
			group.failed++
		}
		if id := item.ModelCallID; id != "" {
			req := tr.requests[id]
			if req == nil {
				if group.lastRequest != nil {
					group.lastRequest.finish(0)
				}
				group.requests++
				req = &trajectoryRequest{id: id, first: row, number: group.requests, start: before, clock: tr.clocks.requests[id]}
				if req.clock == nil && waiting != nil {
					req.clock = waiting
					tr.clocks.requests[id] = req.clock
				}
				if req.clock != nil {
					req.start = req.clock.start
				}
				tr.requests[id] = req
				group.lastRequest = req
			}
			row.request = req
			// 3. 请求在工具接手时停止；工具保存时间不计入请求耗时。
			switch {
			case kind == trajectoryReasoning && req.answer == nil:
				if req.thinking == nil {
					req.thinking = row
				}
				req.thinkingEnd = max(req.thinkingEnd, row.end)
			case kind == trajectoryAssistant || item.ToolCall != nil:
				if req.answer == nil {
					req.answer = row
				}
			case item.Kind == defs.ItemModelError:
				req.failed, req.failure = true, row
			}
			switch {
			case item.ToolCall != nil && !req.toolStarted:
				req.finish(row.start)
				req.end = max(req.end, row.start)
				req.toolStarted = true
			case kind == trajectoryReasoning || kind == trajectoryAssistant || item.Kind == defs.ItemModelError:
				req.end = max(req.end, item.UpdatedAt)
				req.streaming = group.id == turn && !req.failed && (req.clock == nil || !req.clock.finished) &&
					(view.Streaming || kind == trajectoryReasoning && (tr.runningTurn == item.TurnID || req.clock != nil))
				if req.streaming {
					req.clock = getClock(req.clock, req.start, max(req.start, req.end))
					tr.clocks.requests[id] = req.clock
				} else if req.failed || kind == trajectoryAssistant {
					req.finish(0)
				}
			}
			if u := item.ModelCallUsage; u != nil && cmp.Or(u.ModelCallID, id) == id {
				req.usage, req.reported, req.inputThrough = u.Usage, true, u.InputThroughItemID
				req.finish(0)
			}
			if item.ModelCallResult != "" {
				req.finish(0)
			}
			if !req.streaming {
				group.end = max(group.end, req.getEnd())
			}
			group.timed = group.timed || req.clock != nil && req.clock.start != 0
		}
		group.lastActivity = item.ID

		tr.rows = append(tr.rows, row)
		tr.byItem[item.ID] = row
	}
	tr.changed.Notify()
	tr.axisChanged.Notify()
}

// syncTrajectoryWaiting 派生当前轮的等待块；已结束的块只保留最后显示的时长。
func (tr *trajectory) syncTrajectoryWaiting(tab *sessionTab, turn *trajectoryTurn) {
	turn.waiting = nil
	status := tab.turns[turn.id].Status
	tr.runningTurn = tab.getRunningTurnID()
	if status == defs.TurnStatusRunning && tab.displayedHistory == nil {
		tr.runningTurn = turn.id
	}
	var busy bool
	for _, row := range tr.rows[turn.firstRow:] {
		if status != "" && status != defs.TurnStatusRunning {
			if row.clock != nil {
				row.clock.finished = true
			}
			if row.request != nil && row.request.first == row {
				row.request.finish(0)
			}
		} else {
			busy = busy || row.request != nil && row.request.streaming || row.clock != nil && !row.clock.finished && isTrajectoryRowRunning(tab, row)
		}
	}
	tr.axisDirty = min(tr.axisDirty, turn.index)
	if tab.displayedHistory != nil || tr.runningTurn != turn.id || busy {
		if tab.displayedHistory == nil {
			tr.clocks.waiting = nil
		}
		return
	}
	start := turn.end
	if start == 0 {
		start = tr.now().UnixMilli()
	}
	if tr.clocks.waiting == nil || tr.clocks.waitTurn != turn.id || tr.clocks.waitAfter != turn.lastActivity {
		tr.clocks.waiting = &trajectoryClock{start: start, confirmed: start, received: tr.now()}
		tr.clocks.waitTurn, tr.clocks.waitAfter = turn.id, turn.lastActivity
	}
	tr.clocks.waiting.elapsed = tr.clocks.waiting.elapsedAt(tr.now())
	turn.waiting = tr.clocks.waiting
}

// updateTrajectoryItem 不遍历历史；原地的流式增量只通知其所属行。
func (tab *sessionTab) updateTrajectoryItem(view viewItem) {
	if tr := tab.trajectory; tr != nil && tab.displayedHistory == nil {
		if row := tr.byItem[view.Item.ID]; row != nil {
			row.tokenEstimate = [2]int{}
			row.toolListText = nil
			tr.tokensDirty = true
			if tab.trajectoryReading.measure.Peek() == trajectoryAxisToken || tab.trajectoryReading.detailsOpen.Peek() {
				tr.tokensChanged.Notify()
			}

			row.changed.Notify()
			if tr.rowUpdated != nil {
				tr.rowUpdated(row)
			}
		}
	}
}

func getTrajectoryKind(item *defs.Item) trajectoryKind {
	switch item.Kind {
	case defs.ItemMessage:
		if isUserMessage(item) {
			return trajectoryUser
		}
		if isAgentMail(item) {
			return trajectoryAgent
		}
		return trajectoryAssistant
	case defs.ItemAgentsInstruction, defs.ItemMemoryIndex, defs.ItemSkillInstruction, defs.ItemClientInstruction:
		return trajectoryContext
	case defs.ItemReasoning:
		return trajectoryReasoning
	case defs.ItemToolCall, defs.ItemToolResult:
		return trajectoryTool
	case defs.ItemHookRun:
		return trajectoryHook
	case defs.ItemContextSummary:
		return trajectoryCompact
	case defs.ItemAgentChange, defs.ItemModelChange, defs.ItemExecutorsChange, defs.ItemSessionFork:
		return trajectoryChange
	case defs.ItemModelError, defs.ItemTurnInterrupted, defs.ItemEncryptedReasoningRejected:
		return trajectoryError
	}
	return ""
}

func (d *Desktop) getTrajectoryText(tab *sessionTab, row *trajectoryRow) (name, summary, result string) {
	return d.getTrajectoryTextFor(tab, row, false)
}

// getTrajectoryListText 缓存列表和搜索共用的工具摘要，不改变详情和悬停。
func (d *Desktop) getTrajectoryListText(tab *sessionTab, row *trajectoryRow) (name, summary, result string) {
	if row.kind != trajectoryTool {
		return d.getTrajectoryText(tab, row)
	}
	if row.toolListText == nil {
		n, s, r := d.getTrajectoryTextFor(tab, row, true)
		row.toolListText = &[3]string{n, s, r}
	}
	return row.toolListText[0], row.toolListText[1], row.toolListText[2]
}

func (d *Desktop) getTrajectoryTextFor(tab *sessionTab, row *trajectoryRow, plainOutput bool) (name, summary, result string) {
	switch row.item.Kind {
	case defs.ItemTurnInterrupted:
		return "", d.t("process.interrupted"), ""
	case defs.ItemEncryptedReasoningRejected:
		return "", d.t("reasoning.rejected"), ""
	}
	name, raw := row.getText()
	if row.kind == trajectoryUser && row.item.Message != nil && strings.TrimSpace(raw) == "" {
		var refs, attachments []string
		for _, c := range row.item.Message.Content {
			if c == nil {
				continue
			}
			switch {
			case c.Reference != nil:
				r := c.Reference
				label := strings.TrimSpace(r.Comment)
				if label == "" {
					switch {
					case r.Source.Location != nil:
						label = path.Base(r.Source.Location.Path) + ":" + r.Source.LineRange()
					case r.Source.BrowserElement != nil:
						b := r.Source.BrowserElement
						label = getBrowserElementTitle(b.Component, b.Selector, r.Excerpt)
					default:
						label = trajectoryExcerpt(r.Excerpt, 500)
					}
				}
				if label != "" {
					refs = append(refs, label)
				}
			case c.File != nil:
				attachments = append(attachments, c.File.Name)
			case c.Image != nil:
				attachments = append(attachments, cmp.Or(c.Image.Alt, d.t("model.input.image")))
			}
		}
		raw = cmp.Or(strings.Join(refs, " "), strings.Join(attachments, " "))
	}
	if c := row.item.ToolCall; c != nil {
		name = c.Name
		_, parts := d.getToolAction(tab, c, row.streaming)
		var b strings.Builder
		for _, part := range parts {
			if b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(part.Text)
		}
		raw = b.String()
	}
	var toolResult *defs.ToolResult
	if row.result != nil {
		toolResult = row.result.ToolResult
	} else {
		toolResult = row.item.ToolResult
	}
	if toolResult != nil {
		if toolResult.Error != nil {
			result = toolResult.Error.Message
		} else {
			data := unpackToolResultContent(normalizeToolName(name), toolResult.Content)
			if json.Unmarshal(data, &result) != nil {
				var output struct {
					Output string `json:"output"`
				}
				if json.Unmarshal(data, &output) == nil {
					result = output.Output
				}
			}
		}
	}
	if plainOutput && strings.ContainsRune(result, '\x1b') {
		result = ansi.Strip(result)
	}
	return name, formatTrajectorySummary(raw), formatTrajectorySummary(result)
}

func (r *trajectoryRow) getText() (name, raw string) {
	v := r.item
	switch {
	case v.Message != nil:
		if r.kind != trajectoryUser {
			return "", contentText(v.Message.Content)
		}
		var b strings.Builder
		for _, c := range v.Message.Content {
			if isDraftText(c) {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(c.Text.Text)
			}
		}
		return "", b.String()
	case v.Reasoning != nil:
		return "", cmp.Or(strings.Join(v.Reasoning.Summary, ""), strings.Join(v.Reasoning.Content, ""))
	case v.ToolCall != nil:
		return v.ToolCall.Name, v.ToolCall.Arguments
	case v.HookRun != nil:
		return string(v.HookRun.Event), v.HookRun.Handler
	case v.ModelError != nil:
		return "", v.ModelError.Message
	case v.ContextSummary != nil:
		return "", v.ContextSummary.Text
	case v.AgentsInstruction != nil:
		return v.AgentsInstruction.Path, v.AgentsInstruction.Text
	case v.MemoryIndex != nil:
		return v.MemoryIndex.Path, v.MemoryIndex.Text
	case v.SkillInstruction != nil:
		return v.SkillInstruction.Name, v.SkillInstruction.Text
	case v.ClientInstruction != nil:
		return "", v.ClientInstruction.Text
	default:
		return "", ""
	}
}

var trajectoryLinks = regexp.MustCompile(`!?\[([^\]]+)\]\([^)]*\)`)
var trajectoryMarkers = regexp.MustCompile("(?m)^\\s*(?:#{1,6}\\s+|>\\s*|[-*+]\\s+|[0-9]+[.)]\\s+)|`+|\\*\\*|__|~~")

func formatTrajectorySummary(raw string) string {
	if strings.ContainsAny(raw, "[]#>*+.`_~-\n") {
		raw = trajectoryLinks.ReplaceAllString(raw, "$1")
		raw = trajectoryMarkers.ReplaceAllString(raw, "")
	}
	return strings.Join(strings.Fields(raw), " ")
}
func trajectoryExcerpt(text string, n int) string {
	if len(text) <= n {
		return text
	}
	for i := range text {
		if n == 0 {
			return text[:i]
		}
		n--
	}
	return text
}

// isTrajectoryTerminalReference 列表摘要是否只有终端引用、没有可读结果？
func isTrajectoryTerminalReference(text string) bool {
	var refs []struct {
		TerminalID string `json:"terminalId"`
		Text       string `json:"text"`
	}
	if !strings.HasPrefix(text, "[") || json.Unmarshal([]byte(text), &refs) != nil || len(refs) == 0 {
		return false
	}
	for _, ref := range refs {
		if ref.TerminalID == "" || ref.Text != "" {
			return false
		}
	}
	return true
}

func formatTrajectoryStatusDuration(status, duration string) string {
	if duration == "" {
		return status
	}
	return status + " " + duration
}

func formatTrajectoryDuration(ms int64) string {
	switch {
	case ms < 1000:
		return fmt.Sprintf("%dms", max(0, ms))
	case ms <= 10000:
		return fmt.Sprintf("%.1fs", float64(ms)/1000)
	case ms < 60000:
		return fmt.Sprintf("%ds", min(59, (ms+500)/1000))
	default:
		return fmt.Sprintf("%dm%ds", ms/60000, ms/1000%60)
	}
}

// getTrajectoryToolStatus 共用对话已有的命令失败和中断判定。
func getTrajectoryToolStatus(tab *sessionTab, row *trajectoryRow) kit.ActivityStatus {
	if c := row.item.ToolCall; c != nil {
		var r *defs.ToolResult
		if row.result != nil {
			r = row.result.ToolResult
		}
		return getToolStatus(normalizeToolName(c.Name), c.Status, r, tab.turns[row.item.TurnID].Status == defs.TurnStatusRunning || tab.getRunningTurnID() == row.item.TurnID)
	}
	if result := row.item.ToolResult; result != nil {
		return getToolStatus("", "", result, false)
	}
	return ""
}

// isTrajectoryRowRunning 这一行是否在生成内容或执行操作？
func isTrajectoryRowRunning(tab *sessionTab, row *trajectoryRow) bool {
	if row.failed {
		return false
	}
	status := tab.turns[row.item.TurnID].Status
	if status != "" && status != defs.TurnStatusRunning {
		return false
	}
	switch row.kind {
	case trajectoryTool:
		return row.item.ToolCall != nil && row.result == nil && row.item.ToolCall.Status != defs.ToolCallInterrupted && (row.streaming || getTrajectoryToolStatus(tab, row) == kit.ActivityRunning)
	case trajectoryHook:
		return row.item.HookRun != nil && row.item.HookRun.Status == defs.HookRunRunning
	case trajectoryAssistant, trajectoryReasoning, trajectoryCompact:
		return row.streaming
	}
	return false
}

// trajectoryTokens 是一步新增的 token 数及其是否为估算。
type trajectoryTokens struct {
	count     int
	estimated bool
}

func (t trajectoryTokens) label() string {
	if t.count == 0 {
		return ""
	}
	if t.estimated {
		return "≈" + tokenNumber(t.count)
	}
	return tokenNumber(t.count)
}

// getTrajectoryTokenWeight 估算模型看到的字符权重，不计图片。
func getTrajectoryTokenWeight(row *trajectoryRow, result bool) int {
	i := boolInt(result)
	if row.tokenEstimate[i] != 0 {
		return row.tokenEstimate[i] - 1
	}
	item := row.item
	if result {
		item = row.result
	}
	var text string
	switch {
	case item.Message != nil:
		text = contentText(item.Message.Content)
	case item.ToolCall != nil:
		text = item.ToolCall.Name + " " + item.ToolCall.Arguments
	case item.ToolResult != nil:
		content := item.ToolResult.Content
		if len(content) == 0 || bytes.Equal(content, []byte("null")) {
			if item.ToolResult.Error != nil {
				encoded, _ := json.Marshal(item.ToolResult.Error)
				text = string(encoded)
			}
		} else if json.Unmarshal(content, &text) != nil {
			var compact bytes.Buffer
			if json.Compact(&compact, content) == nil {
				text = compact.String()
			}
		}
	case item.Reasoning != nil:
		text = cmp.Or(strings.Join(item.Reasoning.Content, ""), strings.Join(item.Reasoning.Summary, ""))
	default:
		_, text = row.getText()
	}
	weight := 0
	for _, r := range text {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
			weight += 4
		} else {
			weight++
		}
	}
	row.tokenEstimate[i] = weight + 1
	return weight
}

// refreshTrajectoryTokens 依请求边界把 input 差值分给新进入上下文的步骤。
func (tab *sessionTab) refreshTrajectoryTokens() {
	tr := tab.trajectory
	if !tr.tokensDirty {
		return
	}
	tr.tokensDirty = false
	tr.tokensRevision++
	items := tab.items
	if tab.displayedHistory != nil {
		items = tab.displayedHistory
	}
	index := make(map[defs.ItemID]int, len(items))
	for i, v := range items {
		index[v.Item.ID] = i
	}
	inputs := make([]*trajectoryRow, len(items))
	outputs := make(map[*trajectoryRequest]int, len(tr.requests))
	for _, row := range tr.rows {
		q := row.request
		model := q != nil && (row.item.ToolCall != nil || row.kind == trajectoryAssistant || row.kind == trajectoryReasoning)
		weight := 0
		if model {
			if !q.reported {
				outputs[q] += (getTrajectoryTokenWeight(row, false) + 3) / 4
			}
		} else {
			weight = getTrajectoryTokenWeight(row, false)
		}
		source := row.item
		if row.result != nil {
			source = row.result
			weight += getTrajectoryTokenWeight(row, true)
		}
		row.tokens = trajectoryTokens{(weight + 3) / 4, true}
		if row.kind == trajectoryUser || row.kind == trajectoryAgent || row.kind == trajectoryContext || source.ToolResult != nil {
			inputs[index[source.ID]] = row
		}
	}
	var prior *trajectoryRequest
	var batch []*trajectoryRow
	through := -1
	for _, row := range tr.rows {
		q := row.request
		if q == nil || q.first != row {
			continue
		}
		if q.reported {
			q.tokens = trajectoryTokens{q.usage.Output, false}
		} else {
			q.tokens = trajectoryTokens{max(q.tokens.count, outputs[q]), true}
		}
		end, ok := index[q.inputThrough]
		if q.inputThrough == "" || !ok {
			end = index[row.item.ID] - 1
		}
		reset, total := false, 0
		batch = batch[:0]
		for through < end {
			through++
			switch items[through].Item.Kind {
			case defs.ItemContextSummary, defs.ItemModelChange, defs.ItemAgentChange:
				reset = true
			}
			if input := inputs[through]; input != nil {
				batch = append(batch, input)
				total += input.tokens.count
			}
		}
		if prior != nil && prior.reported && q.reported && !reset {
			delta := q.usage.Input - prior.usage.Input - prior.usage.Output
			if delta > 0 && len(batch) == 1 {
				batch[0].tokens = trajectoryTokens{delta, false}
			} else if delta > 0 && total > 0 {
				prefix, assigned := 0, 0
				for _, input := range batch {
					if input.tokens.count == 0 {
						continue
					}
					prefix += input.tokens.count
					next := (prefix*delta + total/2) / total
					input.tokens = trajectoryTokens{next - assigned, true}
					assigned = next
				}
			}
		}
		prior = q
	}
}
