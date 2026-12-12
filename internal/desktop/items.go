package desktop

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/egoist/mygo/ui"
)

// itemsView 虚拟绘制对话消息、过程组和轮次定位。
func (d *Desktop) itemsView(tab *sessionTab, c *ui.Context) {
	// 1. 派生行、配对结果和已完成最终轮次，每帧只扫描一次，不复制后端业务状态。
	items := slices.Clone(tab.items)
	target := tab.getReadingTarget()
	rows, results := buildMessageRows(items, tab.historyPageSeams, d.preferences.ProcessAggregation)
	hasStatus := tab.historyError != nil || tab.historyLoading || tab.historyRestoring
	// 内容订阅的终态先到时覆盖 Session 快照里的活动 Turn；空终态表示本轮结束但没有保存记录。
	turnID := tab.getSessionInfo().ActiveTurnID
	turn, known := tab.turns[turnID]
	showProgress := turnID != "" && (!known || turn.Status == defs.TurnStatusRunning)
	if len(rows) == 0 && hasStatus && !showProgress {
		d.historyStatusView(tab, c, false)
		return
	}
	finalTurns := d.getFinalTurns(tab, items)
	if tab.messageList == nil {
		tab.messageList = &ui.ListState{}
	}
	listState := tab.messageList
	rowCount := len(rows)
	if showProgress {
		rowCount++
	}
	listState.Key = func(i int) any {
		if i == len(rows) {
			return struct{ Progress defs.TurnID }{turnID}
		}
		return rows[i].Key
	}
	if tab.replyJump != nil && !tab.replyLocated {
		id := tab.replyJump.Source.ItemID
		i := slices.IndexFunc(items, func(v viewItem) bool { return v.Item.ID == id })
		if row := getMessageRowIndex(rows, items, i); row >= 0 {
			if len(rows[row].ProcessGroupIndexes) > 0 {
				tab.itemExpanded["process:"+rows[row].Key] = true
			}
			listState.ScrollTo(row, ui.Start)
			tab.replyLocated = true
		} else if tab.readingReady && !tab.historyLoading {
			if tab.itemCursor != 0 && tab.historyError == nil {
				d.loadHistory(tab)
			} else {
				tab.replyJump = nil
				d.showToast(kit.ToastOpt{Title: d.t("turn.not.loaded"), Kind: kit.ToastInfo})
			}
		}
	}
	if tab.turnJumpRequested != "" {
		d.jumpToTurn(tab, listState, rows, items)
	}
	// 2. 只在用户滚到顶部后加载一页，列表保持原行锚点。
	listColumn := ui.Column(c.Key(target)).Grow(1).MinWidth(0)
	tab.messageViewport = listColumn.Bounds()
	listWidth := tab.messageViewport.W
	if listWidth <= 0 {
		listWidth, _ = c.Size()
	}
	columnWidth := min(max(0, listWidth-2*kit.GetTheme(c).Space(4)), conversationColumnWidth)
	listColumn.Children(func() {
		var opt kit.MessageScrollerOpt
		if tab.itemCursor != 0 {
			opt.OnReachTop = func() {
				if tab.readingRequest == target.Request && tab.itemCursor != 0 {
					d.loadHistory(tab)
				}
			}
		}
		scroller := kit.MessageScroller(c, listState, rowCount, opt, func(index int) {
			if tab.readingRequest != target.Request {
				return
			}
			t := kit.GetTheme(c)
			// 每行是整宽外壳，内容列最宽 800 并水平居中；窄于 800 时由列表的 16 内边距提供左右留白。
			ui.Row(c.Key(listState.Key(index))).Justify(ui.Center).Children(func() {
				container := ui.Column(c).Grow(1).Shrink(1).MinWidth(0).MaxWidth(conversationColumnWidth).Gap(t.Space(2))
				if index == len(rows) {
					container.Children(func() {
						if index == 0 && hasStatus {
							d.historyStatusView(tab, c, true)
						}
						kit.ActivityRunningRow(c, d.t("running"))
					})
					return
				}
				row := rows[index]
				view := items[row.Index]
				// 首次实时到达才渐显；历史与重连快照不设置到达时间。
				if arrived := view.ArrivedAt; !arrived.IsZero() {
					elapsed := c.Now().Sub(arrived)
					if elapsed < itemFadeDuration {
						container.Opacity(max(0, float32(elapsed)/float32(itemFadeDuration)))
						c.AnimationFrame()
					}
				}
				container.Children(func() {
					if index == 0 && hasStatus {
						d.historyStatusView(tab, c, true)
					}
					// 悬停的消息就是右键菜单作用的消息；菜单面板盖在消息上时消息不再被悬停，所以选条目时作用对象不变。
					if container.Hovered() {
						tab.messageMenuItem = view
					}
					if len(row.ProcessGroupIndexes) > 0 {
						tail := index+1 == len(rows) || items[rows[index+1].Index].Item.TurnID != view.Item.TurnID
						d.processGroupView(tab, c, row, items, results, columnWidth, tail)
						return
					}
					merged := make([]viewItem, 0, len(row.MergedErrors))
					for _, mergedIndex := range row.MergedErrors {
						merged = append(merged, items[mergedIndex])
					}
					d.itemView(tab, c, view, results, merged, columnWidth)
					d.itemFooter(tab, c, view, finalTurns)
				})
			})
		}).Selectable()
		// 手测：在消息文字上右键，应弹出主题菜单（选中文字时第一项「复制」，用户消息有「复制消息」，所有消息有「调试信息」）；
		// 在选中文字上右键后按 Esc，焦点回到输入框。消息列必须自己是 Selectable 容器 kit.ContextMenu 才接管右键，所以菜单挂在滚动区上。
		d.handleMenuClosed(tab, kit.ContextMenu(c, scroller, d.messageMenuItems(tab, c)))
	})
}

// historyStatusView 在消息区显示首次读取、外部恢复或向前翻页的进度和重试。
func (d *Desktop) historyStatusView(tab *sessionTab, c *ui.Context, inline bool) {
	message := d.t("loading.history")
	opt := kit.LoadingStateOpt{Inline: inline}
	switch {
	case tab.historyError != nil:
		reason := d.getErrorMessage(tab.historyError)
		if reason == d.t("error.operation.failed") || errors.Is(tab.historyError, runtimeclient.ErrExternalSessionRestore) {
			reason = tab.historyError.Error()
		}
		key := "history.load.failed"
		if inline && tab.readingReady && tab.itemCursor != 0 {
			key = "history.earlier.failed"
		}
		message = fmt.Sprintf(d.t(key), reason)
		opt.RetryLabel = d.t("retry")
		opt.OnRetry = func() {
			if tab.readingReady {
				d.loadHistory(tab)
			} else {
				if tab.workspace.server != nil {
					d.subscribeSessionTab(tab)
				}
			}
		}
	case tab.historyRestoring:
		message = d.t("restoring.external.history")
	case inline && tab.itemCursor != 0:
		message = d.t("loading.earlier.messages")
	}
	kit.LoadingState(c, message, opt)
}

// jumpToTurn 定位 Turn 的用户输入或第一条已加载消息。
func (d *Desktop) jumpToTurn(tab *sessionTab, list *ui.ListState, rows []messageRow, items []viewItem) {
	// 1. 取出请求，再按输入、轮次消息的顺序定位。
	turnID := tab.turnJumpRequested
	tab.turnJumpRequested = ""
	rowIndex := getMessageRowIndex(rows, items, getTurnInputIndex(tab.turns[turnID], items))
	if rowIndex < 0 {
		rowIndex = slices.IndexFunc(rows, func(row messageRow) bool { return items[row.Index].Item.TurnID == turnID })
	}
	if rowIndex < 0 {
		d.showToast(kit.ToastOpt{Title: d.t("turn.not.loaded"), Kind: kit.ToastInfo})
		return
	}
	// 2. 将命中行滚到消息区顶部。
	list.ScrollTo(rowIndex, ui.Start)
}

// getMessageRowIndex 定位条目所在的可见行，包括组成员、合并错误和配对结果。
func getMessageRowIndex(rows []messageRow, items []viewItem, itemIndex int) int {
	// 1. 配对结果沿用调用的下标。
	if itemIndex < 0 {
		return -1
	}
	if result := items[itemIndex].Item.ToolResult; result != nil {
		callIndex := slices.IndexFunc(items, func(view viewItem) bool {
			return view.Item.ToolCall != nil && view.Item.ToolCall.CallID == result.CallID
		})
		if callIndex >= 0 {
			itemIndex = callIndex
		}
	}
	// 2. 按首条或组内下标匹配可见行。
	return slices.IndexFunc(rows, func(row messageRow) bool {
		return row.Index == itemIndex || slices.Contains(row.ProcessGroupIndexes, itemIndex) || slices.Contains(row.MergedErrors, itemIndex)
	})
}

// messageMenuItems 返回消息右键菜单：用户消息可复制全文，所有消息可打开调试信息；选中文字的「复制」由 kit 在菜单顶部加上。
func (d *Desktop) messageMenuItems(tab *sessionTab, c *ui.Context) []kit.MenuItem {
	// 1. 菜单作用于最近悬停的消息；还没悬停过任何消息时没有条目。
	view := tab.messageMenuItem
	if view.Item == nil {
		return nil
	}
	items := []kit.MenuItem{}
	if isUserMessage(view.Item) {
		text := contentText(view.Item.Message.Content)
		items = append(items, kit.MenuItem{Icon: kit.IconCopy, Title: d.t("copy.message"), OnSelect: func() { c.WriteClipboard(text) }})
	}
	return append(items, kit.MenuItem{Icon: kit.IconBug, Title: d.t("inspect"), OnSelect: func() { d.inspectItem(tab, view) }})
}

// itemFooter 在最终结果的正文左缘显示复制和调试图标。
func (d *Desktop) itemFooter(tab *sessionTab, c *ui.Context, view viewItem, finalTurns map[defs.TurnID]bool) {
	// 1. 只有最终结果占用一行，其它消息不增加高度。
	t := kit.GetTheme(c)
	if !d.isFinalResultItem(tab, view, finalTurns) {
		return
	}
	ui.Row(c).Height(t.Metrics.ControlHeight).Gap(t.Space(1)).AlignItems(ui.Center).Children(kit.IconButtonGroup(c, kit.IconButtonCompact, func() {
		copy := kit.IconButtonTip(c, kit.IconCopy, d.t("copy.result"))
		if copy.Clicked() {
			c.WriteClipboard(d.getFinalResultText(tab, view.Item.TurnID))
		}
		d.inspectButton(tab, c, view)
	}))
}

// inspectButton 绘制打开调试面板的图标按钮。
func (d *Desktop) inspectButton(tab *sessionTab, c *ui.Context, view viewItem) {
	// 1. 点击时打开调试面板并选中当前条目。
	label := d.t("inspect")
	if kit.IconButtonTip(c, kit.IconBug, label).Clicked() {
		d.inspectItem(tab, view)
	}
}

// inspectItem 打开右侧调试面板并选中该 Item。
func (d *Desktop) inspectItem(tab *sessionTab, view viewItem) {
	pane, index := tab.workspace.getSessionPane(tab.sessionID)
	tab.workspace.selectTab(pane, index)
	tab.inspectedItem = string(view.Item.ID)
	tab.inspectedJSONTab = 0
	d.openPanel(panelDebug)
}

// buildMessageRows 配对工具调用和结果，再按原序生成过程组、错误组和独立行。
func buildMessageRows(items []viewItem, pageSeams map[defs.ItemID]bool, aggregation processAggregation) ([]messageRow, map[string]*defs.ToolResult) {
	// 1. 按 CallID 配对，并记录各轮最后一次思考、调用或回复的位置。
	results := map[string]*defs.ToolResult{}
	calls := map[string]bool{}
	lastProcessStep := map[defs.TurnID]int{}
	for index, view := range items {
		item := view.Item
		if item.ToolResult != nil {
			results[item.ToolResult.CallID] = item.ToolResult
		}
		if item.ToolCall != nil {
			calls[item.ToolCall.CallID] = true
		}
		if aggregation.ProgressReplies && item.TurnID != "" &&
			(item.Kind == defs.ItemReasoning || item.Kind == defs.ItemToolCall || item.Kind == defs.ItemMessage && item.ModelCallID != "" && !isUserMessage(item)) {
			lastProcessStep[item.TurnID] = index
		}
	}
	// 2. 用首条成员作行键；同一轮内遇到独立行或历史页接缝时结束分组。
	rows := []messageRow{}
	startsNewGroup := false
	for index, view := range items {
		item := view.Item
		if pageSeams[item.ID] || index > 0 && items[index-1].Item.TurnID != item.TurnID {
			startsNewGroup = true
		}
		if item.Kind == defs.ItemModelCallResult || (item.ToolResult != nil && calls[item.ToolResult.CallID]) {
			continue
		}
		groupProcess := item.TurnID != "" && isProcessGroupItem(item, lastProcessStep[item.TurnID] > index, aggregation)
		if !startsNewGroup && item.TurnID != "" && len(rows) > 0 {
			previous := &rows[len(rows)-1]
			if groupProcess && len(previous.ProcessGroupIndexes) > 0 {
				previous.ProcessGroupIndexes = append(previous.ProcessGroupIndexes, index)
				continue
			}
			if item.Kind == defs.ItemModelError {
				prior := items[index-1]
				if prior.Item.Kind == defs.ItemModelError && (prior.Ordinal == 0 || view.Ordinal == 0 || prior.Ordinal+1 == view.Ordinal) {
					previous.MergedErrors = append(previous.MergedErrors, index)
					continue
				}
			}
		}
		key := string(item.ID)
		if item.HookRun != nil {
			key = "hook:" + string(item.HookRun.ID)
		}
		if item.ToolCall != nil {
			key = "tool:" + item.ToolCall.CallID
		} else if item.ToolResult != nil {
			key = "tool:" + item.ToolResult.CallID
		}
		row := messageRow{Key: key, Index: index}
		if groupProcess {
			row.ProcessGroupIndexes = []int{index}
		}
		rows = append(rows, row)
		startsNewGroup = false
	}
	return rows, results
}

// isProcessGroupItem 这条消息是否按当前设置并入过程组？
func isProcessGroupItem(item *defs.Item, hasLaterProcessStep bool, aggregation processAggregation) bool {
	// 1. 按条目类别和消息来源应用聚合开关。
	switch item.Kind {
	case defs.ItemReasoning:
		return aggregation.Reasoning
	case defs.ItemToolCall, defs.ItemToolResult:
		return aggregation.Tools
	case defs.ItemMessage:
		if isUserMessage(item) {
			return false
		}
		if item.ModelCallID != "" {
			return aggregation.ProgressReplies && hasLaterProcessStep
		}
		return aggregation.SubagentMessages && item.Message != nil &&
			(item.Message.AgentSender == nil || item.Message.AgentSender.Relation != defs.AgentRelationAncestor)
	default:
		return false
	}
}

// getProcessSummary 按工具、思考、Agent 消息统计本组，并保留最后一个运行中的动作。
func (d *Desktop) getProcessSummary(tab *sessionTab, row messageRow, items []viewItem, results map[string]*defs.ToolResult, tail bool) kit.ActivityCardOpt {
	turnRunning := d.isProcessTurnRunning(tab, items[row.Index].Item.TurnID)
	var tools, reasoning, messages int
	var action *viewItem
	failed, interrupted := false, false
	for _, i := range row.ProcessGroupIndexes {
		v := &items[i]
		item := v.Item
		switch item.Kind {
		case defs.ItemMessage:
			messages++
		case defs.ItemReasoning:
			reasoning++
			if item.Reasoning != nil && item.Reasoning.Status == defs.ReasoningInterrupted {
				interrupted = true
			} else if turnRunning && v.Streaming {
				action = v
			}
		case defs.ItemToolResult:
			failed = failed || item.ToolResult != nil && item.ToolResult.Error != nil
		case defs.ItemToolCall:
			call := item.ToolCall
			if call == nil {
				continue
			}
			tools++
			result := results[call.CallID]
			switch getToolActivityStatus(call, result, isToolFailed(call.Name, result), turnRunning) {
			case kit.ActivityFailed:
				failed = true
			case kit.ActivityInterrupted:
				interrupted = true
			case kit.ActivityRunning:
				action = v
			}
		}
	}
	var parts []string
	for _, part := range []struct {
		key string
		n   int
	}{{"tools", tools}, {"reasoning", reasoning}, {"agentMessages", messages}} {
		if part.n > 0 {
			form := "_other"
			if part.n == 1 {
				form = "_one"
			}
			parts = append(parts, fmt.Sprintf(d.t("process."+part.key+form), part.n))
		}
	}
	opt := kit.ActivityCardOpt{Group: true, Icon: kit.IconListTree, Title: strings.Join(parts, d.t("process.countsSeparator")), Shimmer: turnRunning && (tail || action != nil)}
	if opt.Title == "" {
		opt.Title = d.t("tool.result.earlier")
	}
	if failed {
		opt.Status, opt.StatusLabel = kit.ActivityFailed, d.t("process.earlierFailure")
	} else if interrupted {
		opt.Status, opt.StatusLabel = kit.ActivityInterrupted, d.t("process.interrupted")
	}
	if action != nil {
		if call := action.Item.ToolCall; call != nil {
			opt.Summary, opt.Parts = d.getToolAction(tab, call, action.Streaming && call.Status == "")
		} else if r := action.Item.Reasoning; r != nil {
			opt.Summary = d.t("reasoning.thinking")
			text := strings.TrimSpace(strings.Join(r.Summary, ""))
			if text == "" {
				text = strings.Join(r.Content, "")
			}
			for _, line := range strings.Split(text, "\n") {
				line = processMarkdownPrefix.ReplaceAllString(line, "")
				line = processMarkdownLink.ReplaceAllString(line, "$1")
				line = processMarkdownStyle.ReplaceAllString(line, "$1")
				if line = strings.TrimSpace(line); line != "" {
					opt.Summary = fmt.Sprintf(d.t("process.preview"), d.t("reasoning.thinking"), line)
				}
			}
		}
	}
	return opt
}

var processMarkdownPrefix = regexp.MustCompile(`^\s*(?:#{1,6}\s+|>\s*|[-*+]\s+|[0-9]+[.)]\s+)`)
var processMarkdownLink = regexp.MustCompile(`!?\[([^]]+)\]\([^)]*\)`)
var processMarkdownStyle = regexp.MustCompile("`+|\\*\\*|__|~~|\\*([^*]+)\\*")

// processGroupView 绘制过程摘要、可展开的成员和收起时的图片预览。
func (d *Desktop) processGroupView(tab *sessionTab, c *ui.Context, row messageRow, items []viewItem, results map[string]*defs.ToolResult, columnWidth float32, tail bool) {
	// 1. 展开后按原序绘制普通条目。
	t := kit.GetTheme(c)
	key := "process:" + row.Key
	open := tab.itemExpanded[key]
	kit.ActivityCard(c.Key(key), &open, d.getProcessSummary(tab, row, items, results, tail), nil, func() {
		for _, index := range row.ProcessGroupIndexes {
			view := items[index]
			member := ui.Column(c.Key(view.Item.ID)).MinWidth(0).Gap(t.Space(2))
			member.Children(func() {
				if member.Hovered() {
					tab.messageMenuItem = view
				}
				d.itemView(tab, c, view, results, nil, max(0, columnWidth-t.Space(4)))
			})
		}
	})
	tab.itemExpanded[key] = open
	// 2. 收起时横向预览组内工具图片。
	if !open {
		images := getProcessGroupImages(row.ProcessGroupIndexes, items, results)
		if len(images) > 0 {
			ui.ScrollHorizontal(c.Key("process-images")).MinWidth(0).Children(func() {
				ui.Row(c).Gap(t.Space(2)).Children(func() {
					for index, image := range images {
						d.imageView(tab, c.Key(index), image, 160)
					}
				})
			})
		}
	}
}

// itemView 按十三种业务 Item 绘制原生正文；除正文外都是 ActivityCard 标题行，展开状态各自独立。
func (d *Desktop) itemView(tab *sessionTab, c *ui.Context, view viewItem, results map[string]*defs.ToolResult, mergedErrors []viewItem, columnWidth float32) {
	// 1. 内容缺失以局部错误显示，未知类型保留原始数据。
	item := view.Item
	key := string(item.ID)
	if item.HookRun != nil {
		key = "hook:" + string(item.HookRun.ID)
	}
	switch item.Kind {
	case defs.ItemMessage:
		d.messageView(tab, c, view, key, columnWidth)
	case defs.ItemReasoning:
		d.reasoningView(tab, c, view, key)
	case defs.ItemToolCall:
		if item.ToolCall != nil {
			d.toolView(tab, c, item.ToolCall, results[item.ToolCall.CallID], view)
		}
	case defs.ItemToolResult:
		if item.ToolResult != nil {
			d.activityItem(tab, c, key, view, kit.ActivityCardOpt{Icon: kit.IconWrench, Title: d.t("tool.result.earlier")}, nil, func() {
				d.toolResultImagesView(tab, c, item.ToolResult.Images)
				d.jsonView(c, "tool-result", d.t("tool.result"), item.ToolResult, kit.JSONOpt{})
			})
		}
	case defs.ItemModelError:
		d.modelErrorView(tab, c, view, key, mergedErrors)
	case defs.ItemContextSummary:
		if value := item.ContextSummary; value != nil {
			title := d.t("context.compressed")
			if view.Streaming {
				title = d.t("context.compressing")
			}
			d.activityItem(tab, c, key, view, kit.ActivityCardOpt{Icon: kit.IconArchive, Title: title, Shimmer: view.Streaming}, nil, func() { d.markdownView(tab, c, item.ID, value.Text, false) })
		}
	case defs.ItemSkillInstruction:
		if value := item.SkillInstruction; value != nil {
			d.activityItem(tab, c, key, view, kit.ActivityCardOpt{Icon: kit.IconBookOpen, Title: d.t("skill.loaded"), Parts: []kit.ActivityPart{{Text: value.Name, Code: true}}}, nil, func() {
				d.instructionSource(c, value.Path, tab.workspace.executorSuffix(value.Executor))
				d.markdownView(tab, c, item.ID, value.Text, false)
			})
		}
	case defs.ItemAgentsInstruction:
		if value := item.AgentsInstruction; value != nil {
			d.activityItem(tab, c, key, view, kit.ActivityCardOpt{Icon: kit.IconFileText, Title: d.t("agents.loaded"), Parts: []kit.ActivityPart{{Text: value.Path, Code: true}}}, nil, func() {
				d.instructionSource(c, value.Path, tab.workspace.executorSuffix(value.Executor))
				d.markdownView(tab, c, item.ID, value.Text, false)
			})
		}
	case defs.ItemClientInstruction:
		if value := item.ClientInstruction; value != nil {
			d.activityItem(tab, c, key, view, kit.ActivityCardOpt{Icon: kit.IconMessageSquare, Title: d.t("client.instruction")}, nil, func() { d.markdownView(tab, c, item.ID, value.Text, false) })
		}
	case defs.ItemMemoryIndex:
		if value := item.MemoryIndex; value != nil {
			d.activityItem(tab, c, key, view, kit.ActivityCardOpt{Icon: kit.IconBrain, Title: d.t("memory.loaded"), Parts: []kit.ActivityPart{{Text: value.Path, Code: true}}}, nil, func() {
				d.instructionSource(c, value.Path, tab.workspace.executorSuffix(defs.MemoryExecutorID))
				if value.IsTruncated {
					t := kit.GetTheme(c)
					t.TextRole(ui.Text(c, d.t("memory.truncated")), kit.TextCaption).TextColor(t.Colors.Muted)
				}
				d.markdownView(tab, c, item.ID, value.Text, false)
			})
		}
	case defs.ItemHookRun:
		d.hookRunView(tab, c, view, key)
	case defs.ItemSessionFork:
		d.sessionForkView(tab, c, view, key)
	case defs.ItemModelChange:
		if value := item.ModelChange; value != nil {
			d.activityItem(tab, c, key, view, kit.ActivityCardOpt{Icon: kit.IconReplace, Title: fmt.Sprintf(d.t("model.changed.to"), value.PreviousModel.String(), value.Model.String())}, nil, nil)
		}
	case defs.ItemExecutorsChange:
		d.executorsChangeView(tab, c, view, key)
	case defs.ItemTurnInterrupted:
		d.activityItem(tab, c, key, view, kit.ActivityCardOpt{Icon: kit.IconBan, Title: d.t("turn.interrupted"), Tone: kit.ActivityWarning}, nil, nil)
	default:
		d.activityItem(tab, c, key, view, kit.ActivityCardOpt{Icon: kit.IconBraces, Title: fmt.Sprintf(d.t("unknown.item.kind"), item.Kind)}, nil, func() { d.jsonView(c, "unknown-item", d.t("unknown.item"), item, kit.JSONOpt{}) })
	}
}

// activityItem 把 Item 画成一行 ActivityCard；展开状态按 key 保存，extraActions 和调试按钮只在悬停或聚焦本行时出现。
func (d *Desktop) activityItem(tab *sessionTab, c *ui.Context, key string, view viewItem, opt kit.ActivityCardOpt, extraActions, detail func()) {
	// 1. 没有详情的条目不可展开，也不记录展开状态。
	open := tab.itemExpanded[key]
	kit.ActivityCard(c, &open, opt, func() {
		if extraActions != nil {
			extraActions()
		}
		d.inspectButton(tab, c, view)
	}, detail)
	tab.itemExpanded[key] = open
}

// instructionSource 在 Skill 和目录规则详情顶部显示来源路径及不同于默认值的 Executor。
func (d *Desktop) instructionSource(c *ui.Context, label, executor string) {
	t := kit.GetTheme(c)
	t.TextRole(kit.TextWithMutedSuffix(c, label, executor).MinWidth(0).Selectable(), kit.TextCode).TextColor(t.Colors.Muted)
}

// messageView 绘制用户卡片、其他 Agent 来信和助手正文。
func (d *Desktop) messageView(tab *sessionTab, c *ui.Context, view viewItem, key string, columnWidth float32) {
	// 1. 内容缺失以局部错误显示。
	item := view.Item
	t := kit.GetTheme(c)
	if item.Message == nil {
		kit.FieldMessage(c, kit.MessageError, d.t("invalid.message.payload"))
		return
	}
	// 2. 其他 Agent 的来信：标题加 Session 链接，正文预览最多 4 行，超过 4 行（含自动换行）才可展开。
	if item.Message.From != nil && item.Message.From.Kind == defs.IdentityAgent && item.ModelCallID == "" {
		fullText := contentText(item.Message.Content)
		preview, clipped := getMessagePreviewText(fullText, userMessagePreviewHardMaxLines, userMessagePreviewMaxRunes)
		long := clipped || isTextExceedingLines(c, preview, max(0, columnWidth-t.Space(4)), t.Typography.Font, t.Typography.BodySize, userMessagePreviewLines)
		var detail func()
		if long || strings.Contains(fullText, "![") || slices.ContainsFunc(item.Message.Content, func(part *defs.Content) bool { return part != nil && part.Image != nil }) {
			detail = func() { d.contentView(tab, c, item.ID, "", item.Message.Content, false) }
		}
		open := tab.itemExpanded[key]
		opt := kit.ActivityCardOpt{Icon: kit.IconMessageSquare, Title: d.t("agent.mail.from"), Extra: func() { d.sessionLink(c, tab, defs.SessionID(item.Message.From.ID)) }}
		kit.ActivityCard(c, &open, opt, func() { d.inspectButton(tab, c, view) }, detail)
		tab.itemExpanded[key] = open
		if !open {
			t.TextRole(ui.Text(c, preview).MaxLines(userMessagePreviewLines).MinWidth(0), kit.TextProse).TextColor(t.Colors.Muted).Margin(0, 0, 0, t.Space(6))
		}
		return
	}
	// 3. 用户卡片和模型正文各自独立绘制。
	if item.Message.From != nil && item.Message.From.Kind == defs.IdentityUser {
		d.userMessageView(tab, c, view, columnWidth)
		return
	}
	d.contentView(tab, c, item.ID, item.TurnID, item.Message.Content, view.Streaming)
}

// userMessageView 绘制用户消息及其附带材料、正文折叠入口和操作行。
func (d *Desktop) userMessageView(tab *sessionTab, c *ui.Context, view viewItem, columnWidth float32) {
	// 1. 拆分用户输入正文、附带材料和图片，避免把大段附带上下文混进正文排版。
	item := view.Item
	t := kit.GetTheme(c)
	canFork := item.TurnID != "" && view.Ordinal != 0 && tab.sessionID == tab.workspace.record.RootSessionID
	textParts := make([]string, 0, len(item.Message.Content))
	contextParts := make([]*defs.TextContent, 0)
	attachments := make([]*defs.Content, 0)
	for _, part := range item.Message.Content {
		if part == nil {
			continue
		}
		if part.Text != nil {
			if part.Text.IsContext {
				contextParts = append(contextParts, part.Text)
			} else {
				textParts = append(textParts, part.Text.Text)
			}
		}
		if (part.Text == nil || !part.Text.IsContext) && (part.Image != nil || part.File != nil) {
			attachments = append(attachments, part)
		}
	}
	text := strings.Join(textParts, "\n")
	key := "user-message:" + string(item.ID)
	open := tab.itemExpanded[key]
	// 2. 整宽卡片沿用编辑区底色；气泡靠右、随内容收窄，并受消息列宽度限制。
	bubble := t.Style.MessageStyle == kit.MessageStyleBubble
	surface, border := t.Colors.Editor, float32(1)
	messageWidth := columnWidth
	var bubbleColumn ui.Element
	if bubble {
		const bubbleMaxWidth, bubbleWidthPercent = 620, 78
		bubbleColumn = ui.Column(c).WidthPercent(bubbleWidthPercent).MaxWidth(bubbleMaxWidth).AlignSelf(ui.End).MinWidth(0)
		messageWidth = min(bubbleMaxWidth, columnWidth*bubbleWidthPercent/100)
		surface, border = t.Colors.InsetControl, 0
	}
	textWidth := max(0, messageWidth-2*t.Space(2)-2*border)
	large := isLargeUserMessage(text)
	var card ui.Element
	buildCard := func() {
		card = ui.Column(c).MinWidth(0).Clip().Padding(t.Space(2), 0).Gap(t.Space(2)).Radius(t.Metrics.RadiusLarge).Background(surface)
		if bubble {
			card.AlignSelf(ui.End).MaxWidthPercent(100)
			if large && open {
				card.FillWidth()
			}
		} else {
			card.Border(border, t.Colors.Border)
		}
	}
	if bubble {
		bubbleColumn.Children(buildCard)
	} else {
		buildCard()
	}
	card.Children(func() {
		d.referenceChips(c, tab, item.Message.Content, nil)
		long := false
		if text != "" {
			preview, clipped := getMessagePreviewText(text, userMessagePreviewHardMaxLines, userMessagePreviewMaxRunes)
			if large && open {
				// 3. 超长正文展开时走铺满卡片全宽的虚拟列表，左右 8 内边距放在列表内部。
				d.userMessageLargeBodyView(c, text)
				long = true
			} else {
				// 4. 折叠态只排版有限预览，普通长消息展开与收起做高度过渡，最后一行渐隐到卡片底色。
				lineHeight := t.Space(6)
				previewHeight := userMessagePreviewLines * lineHeight
				clip := ui.Column(c.Key("user-message-body")).MinWidth(0).Clip().Shrink(0).Padding(0, t.Space(2))
				progress := float32(0)
				if !large {
					target := float32(0)
					duration := t.Motion.DisclosureClose
					if open {
						target, duration = 1, t.Motion.DisclosureOpen
					}
					progress = clip.Animate("user-message-open", target, duration)
				}
				displayText := preview
				if open || progress > 0 {
					displayText = text
				}
				var body ui.Element
				clip.Children(func() {
					body = t.TextRole(ui.Text(c, displayText).MinWidth(0).Shrink(0), kit.TextProse)
				})
				fullHeight := body.Bounds().H
				long = clipped || fullHeight > previewHeight+1
				if !long && fullHeight == 0 {
					long = isTextExceedingLines(c, preview, textWidth, t.Typography.Font, t.Typography.BodySize, userMessagePreviewLines)
				}
				if fullHeight == 0 && !clipped {
					c.AnimationFrame()
				}
				if fullHeight > 0 {
					if (long || progress > 0) && progress < 1 {
						clip.Height(min(fullHeight, previewHeight) + max(0, fullHeight-previewHeight)*progress)
					}
				} else if long && !open {
					clip.Height(previewHeight)
				}
				if long && progress < 1 {
					clip.DrawOver(func(p *ui.Painter, r ui.Rect) {
						r.Y += r.H - lineHeight
						r.H = lineHeight
						p.FillGradient(r, ui.LinearGradient{From: surface.Alpha(0), To: surface.Alpha(1 - progress), Angle: 180}, 0)
					})
				}
			}
		}
		if long || len(attachments) > 0 || len(contextParts) > 0 {
			ui.Column(c).MinWidth(0).Padding(0, t.Space(2)).Gap(t.Space(2)).Children(func() {
				if long {
					label := d.t("expand")
					if open {
						label = d.t("collapse")
					}
					if kit.FlushButton(c, label).AlignSelf(ui.Start).Clicked() {
						open = !open
					}
				}
				d.attachmentStrip(tab, c, attachments, nil)
				for index, ctxPart := range contextParts {
					ctxKey := fmt.Sprintf("user-context:%s:%d", item.ID, index)
					ctxOpen := tab.itemExpanded[ctxKey]
					kit.Disclosure(c.Key(ctxKey), d.t("context.material"), &ctxOpen, func() {
						d.outputView(c, d.t("context.material"), d.t("copy.output"), ctxPart.Text)
					})
					tab.itemExpanded[ctxKey] = ctxOpen
				}
			})
		}
	})
	// 5. 整宽卡片内靠左显示操作；气泡下单独靠右显示操作。
	buildActions := func() {
		actions := ui.Row(c).Padding(0, t.Space(2)).Gap(t.Space(1)).AlignItems(ui.Center)
		if bubble {
			actions.Justify(ui.End).Padding(0)
		}
		actions.Children(kit.IconButtonGroup(c, kit.IconButtonCompact, func() {
			if kit.IconButtonTip(c, kit.IconCopy, d.t("copy.message")).Clicked() {
				c.WriteClipboard(contentText(item.Message.Content))
			}
			if !canFork {
				return
			}
			if kit.IconButtonTip(c, kit.IconGitFork, d.t("fork.from.here")).Clicked() {
				d.forkConversation(d.serverConnection, tab.workspace.record, item.TurnID)
			}
		}))
	}
	if bubble {
		buildActions()
	} else {
		card.Children(buildActions)
	}
	tab.itemExpanded[key] = open
}

// userMessageLargeBodyView 用固定高度的全宽虚拟列表分段展示超长用户正文，左右 8 内边距留在列表内部以避开悬浮滚动条。
func (d *Desktop) userMessageLargeBodyView(c *ui.Context, text string) {
	// 1. 按消息原文缓存切分结果，每帧只绘制当前视口内的文本块。
	t := kit.GetTheme(c)
	lineHeight := t.Space(6)
	box := ui.Column(c.Key("user-message-large-body")).MinWidth(0).Clip()
	cache := ui.Local(box, userMessageChunksKey{}, func() userMessageChunksCache { return userMessageChunksCache{} })
	if cache.Chunks == nil || cache.Text != text {
		cache.Text = text
		cache.Chunks = splitUserMessageChunks(text, userMessageChunkMaxRunes)
	}
	listState := ui.Local(box, userMessageListKey{}, func() ui.ListState { return ui.ListState{} })
	box.Height(userMessageMaxExpandedHeight).Children(func() {
		ui.List(c, listState, len(cache.Chunks), func(index int) {
			chunk := cache.Chunks[index]
			if chunk == "" {
				ui.Box(c).Height(lineHeight)
				return
			}
			t.TextRole(ui.Text(c, chunk).MinWidth(0), kit.TextProse)
		}).Grow(1).MinHeight(0).MinWidth(0).Padding(0, t.Space(2)).Selectable()
	})
}

// isTextExceedingLines 在首帧尚未排版时估算文本在指定宽度下是否超过 maxLines 行？
func isTextExceedingLines(c *ui.Context, text string, width float32, font string, size float32, maxLines int) bool {
	if text == "" || width <= 0 {
		return false
	}
	if strings.Count(text, "\n") >= maxLines {
		return true
	}
	_, lineHeight := c.MeasureText(0, ui.Span{Text: "M", Font: font, Size: size})
	if lineHeight <= 0 {
		return false
	}
	_, totalHeight := c.MeasureText(width, ui.Span{Text: text, Font: font, Size: size})
	return totalHeight > lineHeight*(float32(maxLines)+0.5)
}

// reasoningView 绘制思考条目：思考中闪烁，完成或中断后显示对应标题，展开看摘要或原文。
func (d *Desktop) reasoningView(tab *sessionTab, c *ui.Context, view viewItem, key string) {
	// 1. 摘要优先，没有摘要时展示原文。
	reasoning := view.Item.Reasoning
	if reasoning == nil {
		return
	}
	text := reasoningText(reasoning)
	opt := kit.ActivityCardOpt{Icon: kit.IconBrain, Title: d.t("reasoning.completed")}
	switch {
	case reasoning.Status == defs.ReasoningInterrupted:
		opt.Title, opt.Status = d.t("reasoning.interrupted"), kit.ActivityInterrupted
	case view.Streaming:
		opt.Title, opt.Shimmer = d.t("reasoning.thinking"), true
	}
	var detail func()
	if text != "" {
		detail = func() { d.markdownView(tab, c, view.Item.ID, text, view.Streaming) }
	}
	d.activityItem(tab, c, key, view, opt, nil, detail)
}

// modelErrorView 绘制同一 Turn 内紧邻的模型错误组：默认折叠，标题后附最后一次错误码；Turn 仍在运行时说明是第几次重试，带重新发送。
func (d *Desktop) modelErrorView(tab *sessionTab, c *ui.Context, view viewItem, key string, merged []viewItem) {
	// 1. 摘要依次是错误码、重试次数（Turn 仍在运行说明模型还在重试）和合并的条数。
	group := append([]viewItem{view}, merged...)
	t := kit.GetTheme(c)
	turnID := view.Item.TurnID
	running := tab.turns[turnID].Status == defs.TurnStatusRunning
	summary := []string{}
	if failure := group[len(group)-1].Item.ModelError; failure != nil && failure.Code != "" {
		summary = append(summary, failure.Code)
	}
	if running {
		summary = append(summary, fmt.Sprintf(d.t("model.error.retrying"), len(group)))
	} else if len(group) > 1 {
		summary = append(summary, fmt.Sprintf("×%d", len(group)))
	}
	opt := kit.ActivityCardOpt{Icon: kit.IconTriangleAlert, Title: d.t("model.error.title"), Summary: strings.Join(summary, "  "), Tone: kit.ActivityDanger}
	resend := func() {
		if d.isReadingChildSession(tab) {
			return
		}
		button := kit.IconButtonTip(c, kit.IconRefresh, d.t("resend")).Disabled(d.connectionState != runtimeclient.ConnectionConnected || running)
		if button.Clicked() {
			d.resendTurn(tab, turnID)
		}
	}
	d.activityItem(tab, c, key, view, opt, resend, func() {
		for _, entry := range group {
			if failure := entry.Item.ModelError; failure != nil {
				text := failure.Message
				if failure.Code != "" {
					text = failure.Code + ": " + text
				}
				t.TextRole(ui.Text(c, text).MinWidth(0).Selectable(), kit.TextUI).TextColor(t.Colors.Danger)
			}
		}
	})
}

// hookRunView 绘制 Hook 运行条目：只有非完成状态显示状态图标。
func (d *Desktop) hookRunView(tab *sessionTab, c *ui.Context, view viewItem, key string) {
	// 1. 状态决定图标和语义色。
	value := view.Item.HookRun
	if value == nil {
		return
	}
	opt := kit.ActivityCardOpt{Icon: kit.IconWebhook, Title: d.t("hook.run"), Summary: string(value.Event) + "  " + value.Handler}
	switch value.Status {
	case defs.HookRunRunning:
		opt.Status = kit.ActivityRunning
	case defs.HookRunBlocked:
		opt.Status, opt.Tone = kit.ActivityBlocked, kit.ActivityWarning
	case defs.HookRunStopped:
		opt.Status, opt.Tone = kit.ActivityStopped, kit.ActivityWarning
	case defs.HookRunFailed:
		opt.Status, opt.Tone = kit.ActivityFailed, kit.ActivityDanger
	}
	d.activityItem(tab, c, key, view, opt, nil, func() {
		kit.TextWithMutedSuffix(c, value.SourcePath, tab.workspace.executorSuffix(value.ExecutorID)).MinWidth(0).Selectable()
		d.outputView(c, d.t("output"), d.t("copy.output"), value.Handler+"\n"+value.AdditionalContext+"\n"+value.ErrorMessage+"\n"+value.BlockReason)
		d.jsonView(c, "hook-details", d.t("hook.details"), value, kit.JSONOpt{})
	})
}

// sessionForkView 绘制历史分界：用户分叉链接来源对话，子 Agent 链接来源 Session；不可展开。
func (d *Desktop) sessionForkView(tab *sessionTab, c *ui.Context, view viewItem, key string) {
	fork := view.Item.SessionFork
	if fork == nil {
		return
	}
	opt := kit.ActivityCardOpt{Icon: kit.IconGitFork, Title: d.t("spawned.from")}
	if fork.SourceConversationID != "" {
		opt.Title = d.t("fork.from.source")
		opt.Extra = func() {
			if kit.Link(c, d.t("source.conversation")+"  "+string(fork.SourceConversationID)).Clicked() {
				pane, _ := tab.workspace.getSessionPane(tab.sessionID)
				d.openConversationFromPane(pane, fork.SourceConversationID, fork.SourceSessionID)
			}
		}
	} else {
		opt.Extra = func() { d.sessionLink(c, tab, fork.SourceSessionID) }
	}
	d.activityItem(tab, c, key, view, opt, nil, nil)
}

// executorsChangeView 绘制 Executor 变化：一行前后对比，详情是前后列表。
func (d *Desktop) executorsChangeView(tab *sessionTab, c *ui.Context, view viewItem, key string) {
	change := view.Item.ExecutorsChange
	if change == nil {
		return
	}
	t := kit.GetTheme(c)
	ids := func(executors []defs.TurnExecutor) string {
		names := make([]string, len(executors))
		for index, executor := range executors {
			names[index] = executor.ID
		}
		if len(names) == 0 {
			return "—"
		}
		return strings.Join(names, ", ")
	}
	list := func(label string, executors []defs.TurnExecutor) {
		ui.Column(c.Key(label)).Gap(0).Children(func() {
			t.TextRole(ui.Text(c, label), kit.TextCaption).TextColor(t.Colors.Muted)
			for _, executor := range executors {
				detail := executor.WorkspaceDirectory
				if detail == "" {
					detail = executor.Description
				}
				text := executor.ID
				if detail != "" {
					text += ": " + detail
				}
				ui.Text(c, text).SingleLine().MinWidth(0).Selectable()
			}
		})
	}
	title := fmt.Sprintf(d.t("executors.changed.to"), ids(change.PreviousExecutors), ids(change.Executors))
	d.activityItem(tab, c, key, view, kit.ActivityCardOpt{Icon: kit.IconServerCog, Title: title}, nil, func() {
		list(d.t("executors.previous"), change.PreviousExecutors)
		list(d.t("executors.current"), change.Executors)
	})
}

// contentView 先显示 Markdown 正文，再按顺序显示附图。
func (d *Desktop) contentView(tab *sessionTab, c *ui.Context, itemID defs.ItemID, turnID defs.TurnID, content []*defs.Content, streaming bool) {
	// 1. 正文图片排在附图之前。
	if text := messageMarkdown(content); text != "" {
		opt := d.messageMarkdownOptions(tab, itemID, streaming)
		if turnID != "" {
			opt.LocalLink = func(dest string) func() {
				ref := tab.getReplyFileLink(turnID, dest)
				if ref.location.Path == "" {
					return nil
				}
				return func() { d.openReplyFile(tab, ref) }
			}
		}
		if turnID == "" {
			kit.Markdown(c, text, opt)
		} else {
			body := ui.Column(c).MinWidth(0).Selectable()
			type excerptFlash struct {
				excerpt string
				since   time.Time
			}
			flash := ui.Local(body, "source-highlight", func() excerptFlash { return excerptFlash{} })
			if ref := tab.replyJump; tab.replyLocated && ref != nil && ref.Source.ItemID == itemID {
				*flash = excerptFlash{ref.Excerpt, c.Now()}
				tab.replyJump, tab.replyLocated = nil, false
			}
			if !flash.since.IsZero() {
				opt.HighlightColor = referenceFlash(c, flash.since)
				if opt.HighlightColor.A == 0 {
					*flash = excerptFlash{}
				} else {
					opt.HighlightExcerpt = flash.excerpt
				}
			}
			parts := body.SelectedTexts()
			var ranges []referenceRange
			for _, sel := range parts {
				if sel.End > sel.Start {
					ranges = append(ranges, referenceRange{paragraph: sel.ID, start: sel.Start, end: sel.End})
				}
			}
			bounds := body.Bounds()
			end := ui.Point{X: bounds.W, Y: bounds.H}
			pointer := ui.Local(body, "reference-pointer", func() referencePointer { return referencePointer{} })
			previous := ui.Local(body, referenceActionKey{}, func() referenceActionState { return referenceActionState{} })
			if !slices.Equal(previous.selection, ranges) {
				pointer.released = false
			}
			var selected ui.Rect
			opt.Paragraph = func(el ui.Element, spans []ui.Span, code bool) {
				r := el.Bounds()
				offset := ui.Point{X: r.X - bounds.X, Y: r.Y - bounds.Y}
				if _, _, down := el.Dragged(); down {
					pointer.released, pointer.selecting = false, true
				}
				if _, _, up := el.DragEnded(); up {
					x, y, _ := el.PointerPosition()
					pointer.point = ui.Point{X: offset.X + x, Y: offset.Y + y}
					pointer.released, pointer.selecting = true, false
				}
				for i, sel := range parts {
					if el.ID() != sel.ID || sel.Start == sel.End || r.W <= 0 {
						continue
					}
					t := kit.GetTheme(c)
					width := r.W
					font := ui.Font{Family: t.Typography.Font, Size: t.Typography.BodySize, LineHeight: t.Space(6) / t.Typography.BodySize}
					if code {
						width = 0
						font = ui.Font{Family: t.Typography.MonoFont, Size: t.Typography.CodeSize, LineHeight: t.Space(5) / t.Typography.CodeSize}
					}
					runes := []rune(sel.Text)
					start := len(utf16.Encode(runes[:sel.Start]))
					stop := start + len(utf16.Encode(runes[sel.Start:sel.End]))
					layout := ui.ShapeRichText(spans, font, width)
					for _, box := range layout.SelectionRects(ui.TextInputRange{Start: start, End: stop}) {
						box.X += offset.X
						box.Y += offset.Y
						if selected.H == 0 {
							selected = box
						} else {
							right, bottom := max(selected.X+selected.W, box.X+box.W), max(selected.Y+selected.H, box.Y+box.H)
							selected.X, selected.Y = min(selected.X, box.X), min(selected.Y, box.Y)
							selected.W, selected.H = right-selected.X, bottom-selected.Y
						}
					}
					if i == len(parts)-1 {
						caret := layout.Caret(stop)
						end = ui.Point{X: offset.X + caret.X, Y: offset.Y + caret.Y + caret.H}
					}
				}
			}
			body.Children(func() { kit.Markdown(c, text, opt) })
			capture := func() []*defs.ReferenceContent {
				var excerpts []string
				for _, s := range parts {
					if s.End > s.Start {
						excerpts = append(excerpts, string([]rune(s.Text)[s.Start:s.End]))
					}
				}
				return []*defs.ReferenceContent{{Source: defs.ReferenceSource{Kind: "reply", ConversationID: tab.workspace.record.ID, SessionID: tab.sessionID, ItemID: itemID}, Excerpt: strings.Join(excerpts, "\n\n")}}
			}
			// 释放点仍在选区内时不动；拖出正文后贴到最近的选区边缘。
			anchor := *pointer
			if selected.H > 0 && anchor.released {
				anchor.point.X = max(selected.X, min(anchor.point.X, selected.X+selected.W))
				anchor.point.Y = max(selected.Y, min(anchor.point.Y, selected.Y+selected.H))
			}
			begin := d.referenceAction(c, body, ranges, &anchor, end, tab.messageViewport, d.t("reference.add"), kit.IconQuote, tab.workspace, capture)
			if len(ranges) > 0 {
				d.handleMenuClosed(tab, kit.ContextMenu(c, body, append([]kit.MenuItem{{Title: d.t("reference.add"), OnSelect: begin}}, d.messageMenuItems(tab, c)...)))
			}
		}
	}
	for _, part := range content {
		if part != nil && part.Image != nil {
			d.imageView(tab, c, part.Image, 240)
		}
	}
}

// markdownView 将消息内容与桌面共享图片资源交给原生内容组件。
func (d *Desktop) markdownView(tab *sessionTab, c *ui.Context, itemID defs.ItemID, text string, streaming bool) {
	kit.Markdown(c, text, d.messageMarkdownOptions(tab, itemID, streaming))
}

func (d *Desktop) messageMarkdownOptions(tab *sessionTab, itemID defs.ItemID, streaming bool) kit.MarkdownOpt {
	// 缩略图按同一正文中各图片地址的出现次数定位。
	var occurrences map[string]int
	return kit.MarkdownOpt{Streaming: streaming, ShareSelection: true, Image: func(url string) kit.ImageResource {
		if occurrences == nil {
			occurrences = make(map[string]int)
		}
		occurrences[url]++
		return d.getImageResource(tab, url, "")
	}, OnImage: func(url, alt string) {
		if d.getImageResource(tab, url, alt).Source != nil {
			d.openImagePreview(tab, conversationImage{itemID: itemID, source: url, alt: alt, occurrence: occurrences[url]}, itemID != "")
		}
	}}
}

// getImageResourceKey 解析图片地址；磁盘图片由来源服务和会话定位。
func getImageResourceKey(tab *sessionTab, source string) (imageResourceKey, error) {
	// 1. 网络和内嵌图片沿用原地址。
	if strings.HasPrefix(source, "data:") || strings.HasPrefix(source, "https://") || strings.HasPrefix(source, "http://") {
		return imageResourceKey{url: source}, nil
	}
	// 2. 提取并解码本地路径；远端 authority 不表示对话的 Executor。
	u, err := url.Parse(source)
	if err != nil || tab == nil || tab.workspace.record.ID == "" || tab.sessionID == "" || tab.workspace.server == nil ||
		u.Path == "" || strings.ContainsRune(u.Path, 0) || u.User != nil {
		return imageResourceKey{}, errUnsupportedImageURL
	}
	switch u.Scheme {
	case "":
		if strings.HasPrefix(source, "//") {
			return imageResourceKey{}, errUnsupportedImageURL
		}
	case "file":
		if !strings.HasPrefix(strings.ToLower(source), "file://") || !path.IsAbs(u.Path) || (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) {
			return imageResourceKey{}, errUnsupportedImageURL
		}
	default:
		return imageResourceKey{}, errUnsupportedImageURL
	}
	filePath := path.Clean(u.Path)
	if filePath == "." || filePath == ".." || strings.HasPrefix(filePath, "../") {
		return imageResourceKey{}, errUnsupportedImageURL
	}
	return imageResourceKey{server: tab.workspace.server, location: defs.FileLocation{
		ConversationID: tab.workspace.record.ID, SessionID: tab.sessionID, Path: filePath,
	}}, nil
}

// getImageResource 复用本桌面已加载的图片，并按需启动所属任务。
func (d *Desktop) getImageResource(tab *sessionTab, source, alt string) kit.ImageResource {
	// 1. 缩略图与预览共享解码后的资源。
	key, err := getImageResourceKey(tab, source)
	if err != nil {
		return kit.ImageResource{Alt: alt, Error: d.getImageErrorMessage(err)}
	}
	resource := d.images[key]
	if resource == nil {
		resource = &imageResource{}
		d.images[key] = resource
		d.loadImage(key)
	}
	image := kit.ImageResource{Source: resource.Source, Alt: alt, Loading: resource.Loading}
	if resource.Err != nil {
		image.Error = d.getImageErrorMessage(resource.Err)
		if !errors.Is(resource.Err, errInvalidImageDataURL) && !errors.Is(resource.Err, errImageFileTooLarge) && !errors.Is(resource.Err, errUnsupportedImageFile) && !strings.HasPrefix(key.url, "data:") {
			image.Retry = func() { d.loadImage(key) }
		}
	}
	return image
}

// imageView 显示内容附件并连接共享预览选择。
func (d *Desktop) imageView(tab *sessionTab, c *ui.Context, image *defs.ImageContent, size float32) {
	// 1. 资源加载与选择的业务归属不随组件构建改变。
	if image.DataURL == "" {
		return
	}
	resource := d.getImageResource(nil, image.DataURL, image.Alt)
	if resource.Source == nil {
		kit.Image(c, resource)
		return
	}
	if kit.Image(c, resource).Size(size, size).Fit(ui.Contain).Clicked() {
		d.openImagePreview(tab, conversationImage{attachment: image, source: image.DataURL, alt: image.Alt}, true)
	}
}

// loadImage 在可取消任务中读取图片并解码成窗口资源。
func (d *Desktop) loadImage(key imageResourceKey) {
	// 1. 文件读取使用来源服务器的客户端，不从桌面进程读取路径。
	resource := d.images[key]
	if resource == nil || resource.Loading {
		return
	}
	resource.Loading = true
	resource.Err = nil
	var client runtimeclient.Client
	if key.server != nil {
		client = key.server.client
	}
	d.tasks.Go(func() {
		var data []byte
		var err error
		switch {
		case key.server != nil:
			if client == nil {
				err = runtimeclient.ErrConnectionLost
				break
			}
			var file runtime.ReadFileResult
			file, err = client.ReadFile(d.ctx, &runtime.ReadFileParams{Location: key.location})
			if err == nil {
				switch {
				case file.TooLarge:
					err = errImageFileTooLarge
				case file.Image == nil:
					err = errUnsupportedImageFile
				default:
					data = file.Image.Data
				}
			}
		case strings.HasPrefix(key.url, "data:"):
			_, encoded, found := strings.Cut(key.url, ",")
			if !found {
				err = errInvalidImageDataURL
			} else {
				data, err = base64.StdEncoding.DecodeString(encoded)
			}
		default:
			request, e := http.NewRequestWithContext(d.ctx, http.MethodGet, key.url, nil)
			err = e
			if err == nil {
				response, e := d.imageHTTPClient.Do(request)
				err = e
				if err == nil {
					if response.StatusCode != http.StatusOK {
						err = &imageHTTPError{Status: response.StatusCode}
					} else {
						data, err = io.ReadAll(io.LimitReader(response.Body, 20<<20))
					}
					response.Body.Close()
				}
			}
		}
		// 2. 解码后在窗口线程更新缓存和视图。
		var source ui.ImageSource
		if err == nil {
			source, err = ui.DecodeImage(data)
		}
		d.window.Update(func() {
			if d.closed {
				return
			}
			resource.Loading = false
			resource.Source = source
			resource.Err = err
		})
	})
}

// getImageErrorMessage 把图片加载错误转成本地化的一句说明。
func (d *Desktop) getImageErrorMessage(err error) string {
	// 1. 已知的协议错误给具体说明，其余网络和解码错误给通用说明。
	var httpErr *imageHTTPError
	switch {
	case errors.As(err, &httpErr):
		return fmt.Sprintf(d.t("image.http.error"), httpErr.Status)
	case errors.Is(err, errUnsupportedImageURL):
		return d.t("image.unsupported.url")
	case errors.Is(err, errInvalidImageDataURL):
		return d.t("image.invalid.data")
	case errors.Is(err, errImageFileTooLarge):
		return d.t("image.file.too.large")
	case errors.Is(err, errUnsupportedImageFile):
		return d.t("image.file.unsupported")
	case fileErrorCode(err) == "file_not_found":
		return d.t("image.file.not.found")
	}
	return d.t("image.load.failed")
}

// outputView 把原文交给通用虚拟阅读器，title 是内容框标题，保留全文复制。
func (d *Desktop) outputView(c *ui.Context, title, copyLabel, text string) {
	// 1. 每个输出块只保存自己的原生滚动状态。
	t := kit.GetTheme(c)
	root := ui.Column(c)
	state := ui.Local(root, outputScrollKey{}, func() ui.ListState { return ui.ListState{FollowEnd: true} })
	root.Children(func() {
		kit.ANSIOutput(c, text, state, kit.ANSIOutputOpt{Title: title, CopyLabel: copyLabel, Plain: true}).Height(getOutputHeight(text, 320, &t)).MinHeight(60)
	})
}

// jsonView 将原文或原业务值交给共享阅读器，并保存全局换行偏好。
func (d *Desktop) jsonView(c *ui.Context, key any, label string, value any, opt kit.JSONOpt) {
	opt.Title, opt.CopyLabel, opt.NoWrap = label, d.t("copy.json"), d.preferences.JSONNoWrap
	opt.OnWrapChange = func(wrap bool) {
		d.preferences.JSONNoWrap = !wrap
		if err := d.savePreferences(); err != nil {
			d.showFailure(err)
		}
	}
	if raw, ok := value.(json.RawMessage); ok {
		source := string(raw)
		if raw == nil {
			source = "null"
		}
		kit.JSONView(c.Key(key), source, opt)
		return
	}
	root := ui.Column(c.Key(key)).MinWidth(0)
	if opt.HeightMode == kit.JSONFill {
		root.Grow(1).MinHeight(0)
	}
	cached := ui.Local(root, jsonSourceKey{}, func() jsonSourceCache { return jsonSourceCache{} })
	if !cached.Set || !reflect.DeepEqual(cached.Value, value) {
		data, err := marshalJSONView(value)
		if err != nil {
			root.Children(func() { kit.FieldMessage(c, kit.MessageError, err.Error()) })
			return
		}
		*cached = jsonSourceCache{Set: true, Value: value, Source: string(data)}
	}
	root.Children(func() { kit.JSONView(c, cached.Source, opt) })
}

// getFinalTurns 返回已完成、历史连续完整且最终调用不含工具的 Turn 集合；每帧只扫描一次。
func (d *Desktop) getFinalTurns(tab *sessionTab, items []viewItem) map[defs.TurnID]bool {
	// 1. 按 Turn 收集已落盘序号，并排除流式、未落盘或最终调用含工具的 Turn。
	ordinalsByTurn := map[defs.TurnID]map[uint64]struct{}{}
	invalid := map[defs.TurnID]bool{}
	hasFinalMessage := map[defs.TurnID]bool{}
	for _, view := range items {
		turnID := view.Item.TurnID
		turn, ok := tab.turns[turnID]
		if !ok || turn.Status != defs.TurnStatusCompleted || turn.FinalModelCallID == "" || turn.ItemsRange.FirstOrdinal == 0 {
			continue
		}
		if view.Ordinal == 0 || view.Streaming || (view.Item.ModelCallID == turn.FinalModelCallID && view.Item.ToolCall != nil) {
			invalid[turnID] = true
			continue
		}
		set := ordinalsByTurn[turnID]
		if set == nil {
			set = map[uint64]struct{}{}
			ordinalsByTurn[turnID] = set
		}
		set[uint64(view.Ordinal)] = struct{}{}
		if view.Item.Kind == defs.ItemMessage && view.Item.ModelCallID == turn.FinalModelCallID {
			hasFinalMessage[turnID] = true
		}
	}
	// 2. 只有区间内序号全部到齐且包含最终消息的 Turn 才标记为已知最终结果。
	finalTurns := map[defs.TurnID]bool{}
	for turnID := range hasFinalMessage {
		if invalid[turnID] {
			continue
		}
		turn := tab.turns[turnID]
		set := ordinalsByTurn[turnID]
		complete := true
		for ordinal := turn.ItemsRange.FirstOrdinal; ordinal <= turn.ItemsRange.LastOrdinal; ordinal++ {
			if _, ok := set[ordinal]; !ok {
				complete = false
				break
			}
		}
		if complete {
			finalTurns[turnID] = true
		}
	}
	return finalTurns
}

// isFinalResultItem 此消息是否属于已知完整 Turn 的最终模型回复？
func (d *Desktop) isFinalResultItem(tab *sessionTab, view viewItem, finalTurns map[defs.TurnID]bool) bool {
	if view.Item.Kind != defs.ItemMessage || !finalTurns[view.Item.TurnID] {
		return false
	}
	turn := tab.turns[view.Item.TurnID]
	return turn.FinalModelCallID != "" && view.Item.ModelCallID == turn.FinalModelCallID
}

// getFinalResultText 返回 Turn 里所有最终回复的文本，以空行分隔。
func (d *Desktop) getFinalResultText(tab *sessionTab, turnID defs.TurnID) string {
	finalTurns := d.getFinalTurns(tab, tab.items)
	parts := []string{}
	for _, view := range tab.items {
		if view.Item.TurnID == turnID && d.isFinalResultItem(tab, view, finalTurns) && view.Item.Message != nil {
			parts = append(parts, contentText(view.Item.Message.Content))
		}
	}
	return strings.Join(parts, "\n\n")
}

// applyHookRun 合并同一次 Hook 的运行与结束事实。
func (tab *sessionTab) applyHookRun(event *runtimeclient.HookRunChanged) {
	for i := range tab.items {
		if tab.items[i].Item.HookRun != nil && tab.items[i].Item.HookRun.ID == event.Run.ID {
			if tab.items[i].Ordinal == 0 {
				tab.items[i].Item = tab.items[i].Item.Clone()
				tab.items[i].Item.HookRun = event.Run.Clone()
			}
			return
		}
	}
	tab.items = append(tab.items, viewItem{Item: &defs.Item{ID: defs.ItemID("hook-" + string(event.Run.ID)), TurnID: event.TurnID, Kind: defs.ItemHookRun, HookRun: event.Run.Clone()}})
}
