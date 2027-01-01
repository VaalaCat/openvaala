package app

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/mygo/ui/markdown"

	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
)

// getRunningTurnID 返回仍在运行的轮次；结束事件可能先于会话快照到达。
func (tab *sessionTab) getRunningTurnID() defs.TurnID {
	id := tab.getSessionInfo().ActiveTurnID
	if turn, ok := tab.turns[id]; ok && turn.Status != defs.TurnStatusRunning {
		return ""
	}
	return id
}

// itemsView 虚拟绘制对话消息、过程组和轮次定位。
func (d *Desktop) itemsView(tab *sessionTab, composerInset func() float32) {
	// 1. 会话变化时重新派生消息与配对结果，列表按消息键保留滚动锚点。
	c := ui.Current()
	touch := d.isTouchPlatform()

	var items []viewItem
	var rows []messageRow
	var rowIndexes map[string]int
	var results map[string]*defs.ToolResult
	var hasStatus bool
	visibleRows := ui.NewMemoFunc(func() []messageRow {
		tab.itemsChanged.Get()
		d.connectionChanged.Get()
		tab.activeTurnChanged.Get()
		items = slices.Clone(tab.items)
		if tab.displayedHistory != nil {
			items = tab.displayedHistory
		}
		rows, results = buildMessageRows(items, tab.historyPageSeams, d.preferences.ProcessAggregation, tab.itemCursor != 0)
		finalTurns := d.getFinalTurns(tab, items)
		hasStatus = tab.historyError != nil && (len(items) == 0 || shouldShowLoadError(tab.workspace.server, tab.historyError)) || tab.historyRestoring || tab.historyLoading && (!touch || tab.itemCursor == 0 || len(rows) == 0)
		active := tab.getRunningTurnID()
		// 最新输入可能先于会话状态到达，也可能还没有轮次编号。
		latestTurn := active
		for _, view := range slices.Backward(tab.items) {
			item := view.Item
			if item.TurnID != "" || isUserMessage(item) {
				latestTurn = item.TurnID
				break
			}
		}
		if active != "" && latestTurn != "" && active != latestTurn && !slices.ContainsFunc(tab.items, func(view viewItem) bool { return view.Item.TurnID == active }) {
			latestTurn = active
		}
		lastReply := -1
		if latestTurn != "" {
			for index, view := range slices.Backward(items) {
				item := view.Item
				if item.TurnID == latestTurn && isAssistantMessage(item) && item.Message.AgentSender == nil && hasReplyContent(item.Message.Content) {
					lastReply = index
					break
				}
			}
		}
		answers := make(map[defs.TurnID]int)
		ends := make(map[defs.TurnID]int)
		interrupted := make(map[defs.TurnID]bool)
		lastActiveRow := -1
		for i, row := range rows {
			item := items[row.Index].Item
			if item.TurnID == "" {
				continue
			}
			ends[item.TurnID] = i
			if item.TurnID == active && (len(row.ProcessGroupIndexes) != 0 || !isAssistantMessage(item) || hasReplyContent(item.Message.Content)) {
				lastActiveRow = i
			}
			if item.Kind == defs.ItemTurnInterrupted {
				interrupted[item.TurnID] = true
			}
		}
		busy := false
		displayed := make([]messageRow, 0, len(rows)+len(ends)+1)
		// 最后一个合资格的呈现行独占重试，补绘中断也参与同一顺序。
		resendRow := -1
		canOfferResend := latestTurn != "" && !d.isReadingChildSession(tab)
		appendTurnTail := func(id defs.TurnID) {
			tail := messageRow{Key: "turn-tail:" + string(id), Index: -1, Tail: id, turn: id, role: kit.MessageRowTurnTail}
			switch {
			case tab.turns[id].Status == defs.TurnStatusInterrupted:
				if interrupted[id] || d.isReadingChildSession(tab) {
					return
				}
				tail.tailStatus = kit.TurnTailInterrupted
				tail.role = kit.MessageRowProcessTail
				if canOfferResend && id == latestTurn {
					resendRow = len(displayed)
				}
			case active == id:
				tail.role = kit.MessageRowProcessTail
				if !busy {
					tail.tailStatus = kit.TurnTailWaiting
				}
			default:
				if j, ok := answers[id]; ok && d.isItemFooterVisible(tab, items[j], finalTurns, true) {
					tail.tailStatus = kit.TurnTailDone
					tail.view = items[j]
				} else {
					return
				}
			}
			displayed = append(displayed, tail)
		}
		for i, row := range rows {
			row.view = items[row.Index]
			item := row.view.Item
			id := item.TurnID
			row.turn = id
			row.role = itemDisplayRole(item)
			running := id != "" && active == id
			switch {
			case len(row.ProcessGroupIndexes) > 0:
				row.role = kit.MessageRowActivity
				row.running = running
				row.processContinuing = i == lastActiveRow
				for _, index := range row.ProcessGroupIndexes {
					row.members = append(row.members, items[index])
					// 工具结果不单独成行，结果到达时同步刷新聚合行里的运行提示。
					if call := items[index].Item.ToolCall; call != nil {
						row.memberResults = append(row.memberResults, results[call.CallID])
					}
				}
				if row.running && d.getProcessSummary(tab, row, items, results).Shimmer {
					busy = true
				}
			case isAssistantMessage(item):
				if id != "" && item.Message.AgentSender == nil {
					answers[id] = row.Index
				}
				if running && row.view.Streaming {
					busy = true
				}
			case item.Kind == defs.ItemModelError || item.Kind == defs.ItemTurnInterrupted:
				row.running = tab.turns[id].Status == defs.TurnStatusRunning
				if canOfferResend && id == latestTurn && row.Index > lastReply {
					resendRow = len(displayed)
				}
			default:
				if item.ToolCall != nil {
					row.running = running
					row.result = results[item.ToolCall.CallID]
					if row.running && getToolActivityStatus(item.ToolCall, row.result, row.running) == kit.ActivityRunning {
						busy = true
					}
				}
				if item.Reasoning != nil {
					busy = busy || (running && row.view.Streaming)
				}
			}
			for _, index := range row.MergedErrors {
				row.members = append(row.members, items[index])
			}
			displayed = append(displayed, row)
			if id != "" && ends[id] == i {
				appendTurnTail(id)
			}
		}
		if _, ok := ends[active]; active != "" && !ok {
			appendTurnTail(active)
		}
		if resendRow >= 0 {
			displayed[resendRow].showRetry = true
		}
		if len(tab.submittedItems) > 0 && tab.displayedHistory == nil {
			for _, r := range displayed {
				if r.Index < 0 {
					continue
				}
				item := items[r.Index].Item
				queued, ok := tab.submittedItems[item.ID]
				if !ok || !isUserMessage(item) || item.TurnID == "" {
					continue
				}
				if queued && tab.messageList == nil {
					continue
				}
				nearEnd := !queued || ui.Untrack(tab.messageList.AtEnd)
				delete(tab.submittedItems, item.ID)
				if nearEnd {
					tab.pinnedTurn = r.Key
					tab.pinRequested = true
				}
			}
		}
		if tab.readingReady && tab.displayedHistory == nil && !tab.historySyncing && tab.pinnedTurn != "" {
			// 在末尾才撤销旧预留；恢复时也校验刚匹配的本机回执。
			if saved := tab.messageReading; saved != nil && (saved.atEnd || tab.pinRequested) ||
				saved == nil && tab.messageList != nil && ui.Untrack(tab.messageList.AtEnd) {
				latest := len(displayed) - 1
				for latest >= 0 && displayed[latest].role != kit.MessageRowUser {
					latest--
				}
				if latest < 0 || displayed[latest].Key != tab.pinnedTurn {
					tab.pinnedTurn, tab.pinRequested = "", false
				}
			}
		}
		var previousTurn defs.TurnID
		for i := range displayed {
			r := &displayed[i]
			r.status = i == 0 && hasStatus
			r.pinned = r.Key == tab.pinnedTurn
			id := r.Tail
			if r.Index >= 0 {
				id = r.view.Item.TurnID
			}
			if r.role == kit.MessageRowUser && id != "" && previousTurn != "" && id != previousTurn {
				r.role = kit.MessageRowTurnStart
			}
			previousTurn = id
		}
		rows = displayed
		rowIndexes = nil
		return rows
	}, func(a, b []messageRow) bool {
		// 置顶只改变列表的滚动范围，不重建消息正文。
		return slices.EqualFunc(a, b, func(x, y messageRow) bool { return x.pinned == y.pinned && equalMessageRow(x, y) })
	})
	// 2. 按等待中的轮次计时，轮次切换、结束等待或列表卸载时取消。
	slowTurn := ui.NewSignal(defs.TurnID(""))
	ui.Watch(func() defs.TurnID {
		for _, row := range slices.Backward(visibleRows.Get()) {
			if row.tailStatus == kit.TurnTailWaiting {
				return row.Tail
			}
		}
		return ""
	}, func(waitingTurn, _ defs.TurnID) {
		slowTurn.Set("")
		if waitingTurn != "" {
			ui.OnCleanup(c.After(8*time.Second, func() { slowTurn.Set(waitingTurn) }))
		}
	})
	column := ui.Column().Key(tab).Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0))
	metrics := kit.GetTheme().Metrics
	size := column.Size()
	column.Children(func() {
		openComment := d.referenceEditor(column, d.t("reference.add"), tab.workspace)
		ui.Show(func() bool {
			tab.itemsChanged.Get()
			return tab.itemLocation.Get().item != "" && tab.historyError != nil && len(items) > 0
		}, func() { d.historyStatusView(tab, true) })
		ui.Show(func() bool { return len(visibleRows.Get()) == 0 && hasStatus }, func() { d.historyStatusView(tab, false) }, func() {

			opt := kit.MessageScrollerOpt[messageRow, string]{
				ComposerInset: composerInset,
				RowRole:       func(r messageRow) kit.MessageRowRole { return r.role },
				RowTurn:       func(r messageRow) string { return string(r.turn) },
				PinnedKey: func() (string, bool) {
					visibleRows.Get()
					return tab.pinnedTurn, tab.pinnedTurn != ""
				},
				HasEarlier: func() bool {
					tab.itemsChanged.Get()
					return tab.itemCursor != 0 && tab.readingReady && !tab.historySyncing && tab.historyError == nil
				},
				LoadingEarlier: func() bool {
					tab.itemsChanged.Get()
					return tab.itemCursor != 0 && tab.historyLoading
				},
				OnReachTop: func() { d.loadHistory(tab) },
			}
			// 虚拟列表只接收结构键；正文版本由行内记忆值单独跟踪。
			structure := ui.NewMemoFunc(func() []messageRow {
				displayed := visibleRows.Get()
				out := make([]messageRow, len(displayed))
				for i, r := range displayed {
					out[i] = messageRow{Key: r.Key, Tail: r.Tail, turn: r.turn, role: r.role}
					if r.Tail != "" {
						out[i].Index = -1
					}
					if len(r.ProcessGroupIndexes) > 0 {
						out[i].ProcessGroupIndexes = []int{0}
					}
				}
				return out
			}, func(a, b []messageRow) bool { return slices.EqualFunc(a, b, equalMessageRow) })
			messageWidth := ui.NewSignal(float32(0))
			list := kit.MessageScroller(structure, func(row messageRow) string { return row.Key }, opt, func(row messageRow, r kit.MessageListRow) {
				reply := replyRow{row: r.ListRow, openComment: openComment, followedByProcess: r.IsFollowedByProcess}
				t := kit.GetTheme()
				ui.Row().Key(row.Key).Style(style.Justify(style.Center)).Children(func() {
					container := ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.MaxWidth(metrics.MessageMaxWidth), style.Gap(t.Space(3)))
					kit.TrajectoryFlash(container, func() bool { return tab.locatedRow.Get() == row.Key })
					container.Children(func() {
						// 订阅单行版本；别的消息追加不触发本行正文、菜单或动画。
						current := ui.NewMemoFunc(func() messageRow {
							displayed := visibleRows.Get()
							i := r.Index()
							if i >= 0 && i < len(displayed) && displayed[i].Key == row.Key {
								return displayed[i]
							}
							// 补页时列表还没更新行序号；按同一快照的键定位，只在序号不匹配时建索引。
							if rowIndexes == nil {
								rowIndexes = make(map[string]int, len(displayed))
								for i, entry := range displayed {
									rowIndexes[entry.Key] = i
								}
							}
							if i, found := rowIndexes[row.Key]; found {
								return displayed[i]
							}
							return messageRow{Index: -1}
						}, equalMessageRow)
						ui.Show(func() bool { return current.Get().status }, func() { d.historyStatusView(tab, true) })
						if row.Index < 0 {
							id := row.Tail
							ui.Show(func() bool { return current.Get().tailStatus == kit.TurnTailInterrupted }, func() {
								ui.DynamicOn(func() bool { return current.Get().showRetry }, func(showRetry bool) {
									kit.ActivityCard(nil, d.interruptedTurnCard(tab, id, showRetry), nil, nil)
								})
							}, func() {
								kit.TurnTail(kit.TurnTailOpt{
									Status: func() kit.TurnTailStatus {
										status := current.Get().tailStatus
										if status == kit.TurnTailWaiting && slowTurn.Get() == id {
											return kit.TurnTailSlow
										}
										return status
									},
									SlowLabel: d.t("turn.slow"),
									Actions: func() {
										ui.Dynamic(func() {
											v := current.Get().view
											if v.Item != nil {
												d.itemFooter(tab, v)
											}
										})
									},
								})
							})
							return
						}
						read := func() viewItem { return current.Get().view }
						initial := ui.Untrack(read)
						if touch && len(row.ProcessGroupIndexes) == 0 && row.role.IsProcess() && initial.Item != nil {
							d.revealProcessItem(tab, container, initial.Item.ID)
						}
						d.handleMenuClosed(tab, kit.ContextMenu(container, d.messageMenuItems(tab, read)))
						if row.role == kit.MessageRowAssistant && initial.Item != nil && isAssistantMessage(initial.Item) {
							source := func() string {
								v := read()
								if v.Item == nil || v.Item.Message == nil {
									return ""
								}
								return messageMarkdown(v.Item.Message.Content)
							}
							done := func() bool { return !read().Streaming }
							d.replyMarkdown(tab, reply, initial.Item.ID, initial.Item.TurnID, source, done)
							if initial.Item.TurnID == "" {
								ui.Dynamic(func() {
									v := read()
									if d.isItemFooterVisible(tab, v, nil, r.Index() == len(rows)-1) {
										d.itemFooter(tab, v)
									}
								})
							}
							d.messageImageStrip(tab, func() []*defs.ImageContent {
								v := read()
								if v.Item == nil || v.Item.Message == nil {
									return nil
								}
								return getContentImages(v.Item.Message.Content)
							})
							return
						}
						if len(row.ProcessGroupIndexes) > 0 {
							d.processGroupView(tab, reply, current.Get, func() []viewItem { return items }, func() map[string]*defs.ToolResult { return results }, messageWidth.Get)
							return
						}
						if initial.Item != nil && initial.Item.Reasoning != nil {
							d.reasoningLine(tab, read, string(initial.Item.ID))
							return
						}
						if initial.Item != nil && initial.Item.ToolCall != nil {
							d.toolCallRow(tab, func() toolCallRow {
								row := current.Get()
								return toolCallRow{view: row.view, result: row.result, running: row.running}
							})
							return
						}
						ui.Dynamic(func() {
							row := current.Get()
							if row.Index < 0 {
								return
							}
							index := r.Index()
							view := row.view
							columnWidth := messageWidth.Get()
							merged := make([]viewItem, 0, len(row.MergedErrors))
							for _, m := range row.MergedErrors {
								merged = append(merged, items[m])
							}
							d.itemView(tab, reply, view, results, merged, columnWidth, row.showRetry)
							if view.Item.TurnID == "" && d.isItemFooterVisible(tab, view, nil, index == len(rows)-1) {
								d.itemFooter(tab, view)
							}
						})
					})
				})
			}).OnWidth(func(width float32) { messageWidth.Set(min(width, metrics.MessageMaxWidth)) })
			list.Selectable()
			// 3. 没有待定位的新提问时，恢复阅读位置或从含预留空间的末尾开始。
			if previous := tab.messageList; previous != nil && !tab.pinRequested {
				list.RestoreScrollFrom(previous)
			} else if previous == nil && tab.messageReading == nil && !tab.pinRequested && tab.pinnedTurn != "" {
				list.ScrollToEnd()
			}
			tab.messageList = list
			var scroll *ui.ScrollState
			if tab.messageReading == nil {
				scroll = ui.NewScrollState()
				list.TrackScroll(scroll)
			}
			ui.OnCleanup(func() {
				if d.workspace == tab.workspace && !tab.trajectoryMode.Peek() || tab.messageList != list {
					return
				}
				tab.messageList = nil
				shown := ui.Untrack(structure.Get)
				if first, last := list.Visible(); scroll != nil && first < last && first >= 0 && first < len(shown) {
					tab.messageReading = &messageReadingPosition{key: shown[first].Key, atEnd: ui.Untrack(list.AtEnd), scroll: scroll}
				}
			})
			// 补齐首屏后恢复阅读位置，或者定位回执已匹配的新提问。
			motion := kit.GetTheme().Motion.Panel
			ui.Effect(func() {
				displayed := visibleRows.Get()
				if scroll == nil {
					// 首屏就绪也可能只改变历史状态，不改变可见行。
					tab.itemsChanged.Get()
					if tab.messageReading != nil && (!tab.readingReady || tab.historyLoading || tab.historySyncing) {
						return
					}
					saved := tab.messageReading
					tab.messageReading = nil
					if saved != nil && !tab.pinRequested {
						if index := slices.IndexFunc(displayed, func(row messageRow) bool { return row.Key == saved.key }); !saved.atEnd && index >= 0 {
							scroll = saved.scroll
							list.RestoreScrollAt(index, scroll)
						} else {
							list.ScrollToEnd()
						}
					}
					if scroll == nil {
						scroll = ui.NewScrollState()
						list.TrackScroll(scroll)
					}
				}
				if tab.pinRequested {
					target := slices.IndexFunc(displayed, func(row messageRow) bool { return row.Key == tab.pinnedTurn })
					if target < 0 {
						return
					}
					tab.pinRequested = false
					list.ScrollTo(target, style.Start, *motion)
				}
			})
			ui.Effect(func() { size.Get(); tab.messageViewport = column.Bounds() })
			ui.Effect(func() {
				target := tab.itemLocation.Get()
				if target == (sessionItemLocation{}) {
					return
				}
				displayed := visibleRows.Get()
				tab.itemsChanged.Get()
				row, loaded := getLocatedMessageRow(displayed, items, target)
				if row >= 0 {
					r := displayed[row]
					if len(r.ProcessGroupIndexes) > 0 {
						tab.itemExpanded["process:"+r.Key] = true
					}
					tab.itemLocation.Set(sessionItemLocation{})
					tab.locatedRow.Set(r.Key)
					list.ScrollTo(row, style.Center)
					c.After(time.Second, func() {
						if tab.locatedRow.Peek() == r.Key {
							tab.locatedRow.Set("")
						}
					})
					return
				}
				if loaded || tab.readingReady && !tab.historyLoading && tab.itemCursor == 0 {
					tab.itemLocation.Set(sessionItemLocation{})
					d.showToast(kit.ToastOpt{Title: d.t("item.is.outside.loaded.history"), Kind: kit.ToastInfo})
				} else if !tab.historyLoading && tab.historyError == nil {
					d.loadHistory(tab)
				}
			})
			// 4. 定位引用或指定轮次。
			ui.WatchFunc(func() []messageRow {
				tab.itemsChanged.Get()
				tab.replyJump.Get()
				return visibleRows.Get()
			}, func(rows, _ []messageRow) {
				if ref := tab.replyJump.Peek(); ref != nil && !tab.replyLocated {
					id := ref.Source.ItemID
					i := slices.IndexFunc(items, func(v viewItem) bool { return v.Item.ID == id })
					if row := getMessageRowIndex(rows, items, i); row >= 0 {
						if len(rows[row].ProcessGroupIndexes) > 0 {
							tab.itemExpanded["process:"+rows[row].Key] = true
						}
						list.ScrollTo(row, style.Start)
						tab.replyLocated = true
					} else if tab.readingReady && !tab.historyLoading {
						if tab.itemCursor != 0 && tab.historyError == nil {
							d.loadHistory(tab)
						} else {
							tab.replyJump.Set(nil)
							d.showToast(kit.ToastOpt{Title: d.t("turn.not.loaded"), Kind: kit.ToastInfo})
						}
					}
				}

			}, nil)
		})
	})
	// 5. 抽屉与列表同寿命，按选中 Item 读取当前正文与配对结果。
	readDetails := ui.NewMemo(func() viewItem {
		id := tab.processDetailsItem.Get()
		if id == "" {
			return viewItem{}
		}
		visibleRows.Get()
		for _, view := range slices.Backward(items) {
			if view.Item.ID == id {
				view.processDetailsSheet = true
				return view
			}
		}
		return viewItem{}
	})
	kit.ActivityDetailsSheet(&tab.processDetailsOpen, d.t("process.open.details"), func() bool {
		view := readDetails.Get()
		return view.Item != nil && (view.Streaming || view.Item.ToolCall != nil && d.isProcessTurnRunning(tab, view.Item.TurnID) && results[view.Item.ToolCall.CallID] == nil)
	}, func() {
		ui.DynamicOn(func() defs.ItemID { return tab.processDetailsItem.Get() }, func(id defs.ItemID) {
			view := ui.Untrack(readDetails.Get)
			if view.Item == nil {
				return
			}
			if view.Item.ToolCall != nil {
				d.toolCallRow(tab, func() toolCallRow {
					visibleRows.Get()
					v := readDetails.Get()
					if v.Item == nil {
						return toolCallRow{}
					}
					return toolCallRow{view: v, result: results[v.Item.ToolCall.CallID], running: d.isProcessTurnRunning(tab, v.Item.TurnID)}
				})
				return
			}
			if view.Item.Reasoning != nil {
				d.reasoningLine(tab, readDetails.Get, string(id))
				return
			}
			ui.Dynamic(func() {
				v := readDetails.Get()
				if v.Item != nil {
					var mergedErrors []viewItem
					for _, row := range rows {
						if row.view.Item != nil && row.view.Item.ID == id {
							for _, index := range row.MergedErrors {
								mergedErrors = append(mergedErrors, items[index])
							}
							break
						}
					}
					d.itemView(tab, replyRow{}, v, results, mergedErrors, c.Size().Get().Width, false)
				}
			})
		})
	})
	ui.OnCleanup(func() { tab.processDetailsOpen.Set(false) })
	ui.Watch(func() bool {
		tab.workspace.tabListChanged.Get()
		return d.getVisibleConversation() == tab.workspace && tab.workspace.selectedPane.getSelectedTab() == tab
	}, func(visible, _ bool) {
		if !visible {
			tab.processDetailsOpen.Set(false)
		}
	})

}

// historyStatusView 在消息区显示首次读取、外部恢复或向前翻页的进度和重试。
func (d *Desktop) historyStatusView(tab *sessionTab, inline bool) {
	// 1. 只在读取阶段或错误提示变化时切换进度行。
	type historyStatus struct {
		message string
		failed  bool
	}
	ui.DynamicOn(func() historyStatus {
		tab.itemsChanged.Get()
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
			return historyStatus{message: fmt.Sprintf(d.t(key), reason), failed: true}
		case tab.historyRestoring:
			return historyStatus{message: d.t("restoring.external.history")}
		case inline && tab.itemCursor != 0:
			return historyStatus{message: d.t("loading.earlier.messages")}
		default:
			return historyStatus{message: d.t("loading.history")}
		}
	}, func(status historyStatus) {
		opt := kit.LoadingStateOpt{Inline: inline}
		if status.failed {
			opt.RetryLabel = d.t("retry")
			opt.OnRetry = func() {
				if tab.readingReady {
					d.loadHistory(tab)
				} else if tab == tab.workspace.getRootSessionTab() && tab.workspace == d.workspace {
					conv := tab.workspace.record
					d.beginConversationReading(tab.workspace.server, conv.ID, conv.RootSessionID, conv)
				} else if tab.workspace.server != nil {
					d.subscribeSessionTab(tab)
				}
			}
		}
		kit.LoadingState(status.message, opt)
	})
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
func (d *Desktop) messageMenuItems(tab *sessionTab, read func() viewItem) []kit.MenuItem {
	// 1. 菜单跟随所属消息，点击复制时再读取最新正文。
	c := ui.Current()
	view := ui.Untrack(read)
	if view.Item == nil {
		return nil
	}
	items := []kit.MenuItem{}
	// 平台行为：长按任意消息可复制全文，用户消息另可从这里分支。
	longPress := d.isTouchPlatform()
	if isUserMessage(view.Item) || longPress && view.Item.Message != nil {
		items = append(items, kit.MenuItem{Icon: kit.IconCopy, Title: d.t("copy.message"), OnSelect: func() { c.WriteClipboard(contentText(read().Item.Message.Content)) }})
	}
	if longPress && isUserMessage(view.Item) {
		items = append(items, kit.MenuItem{Title: d.t("fork.from.here"), Icon: kit.IconGitFork, OnSelect: func() { d.forkConversation(d.serverConnection, tab.workspace.record, view.Item.TurnID) }})
	}
	return append(items, kit.MenuItem{Icon: kit.IconBug, Title: d.t("inspect"), OnSelect: func() { d.inspectItem(tab, view) }})
}

// isItemFooterVisible 这条消息是否有可见的轮末操作？
func (d *Desktop) isItemFooterVisible(tab *sessionTab, view viewItem, finalTurns map[defs.TurnID]bool, lastAnswer bool) bool {
	// 1. 触控只检查末条回答是否含有非空文本。
	if view.Item == nil {
		return false
	}
	if d.isTouchPlatform() {
		if !lastAnswer || view.Streaming || view.Item.Message == nil || isUserMessage(view.Item) {
			return false
		}
		return slices.ContainsFunc(view.Item.Message.Content, func(part *defs.Content) bool {
			return part != nil && part.Kind == defs.ContentText && part.Text != nil && part.Text.Text != ""
		})
	}
	// 2. 桌面只显示已确认最终回答的操作。
	return d.isFinalResultItem(tab, view, finalTurns)
}

// itemFooter 在轮末回答的正文左缘显示复制和调试按钮。
func (d *Desktop) itemFooter(tab *sessionTab, view viewItem) {
	// 1. 绘制触控回答的复制与调试操作。
	c := ui.Current()
	t := kit.GetTheme()
	if d.isTouchPlatform() {
		copied := ui.NewSignal(false)
		var cancel func()
		ui.OnCleanup(func() {
			if cancel != nil {
				cancel()
			}
		})
		kit.InlineIconButtonPair(kit.InlineIconAction{Label: d.t("copy.message"), IconFunc: func() *ui.SVG {
			if copied.Get() {
				return kit.IconCheck
			}
			return kit.IconCopy
		}, OnClick: func() {
			c.WriteClipboard(contentText(view.Item.Message.Content))
			copied.Set(true)
			if cancel != nil {
				cancel()
			}
			cancel = c.After(kit.CopiedFeedbackDuration, func() { copied.Set(false) })
		}}, kit.InlineIconAction{Icon: kit.IconBug, Label: d.t("inspect"), OnClick: func() { d.inspectItem(tab, view) }})
		return
	}
	// 2. 绘制桌面最终回答的复制与调试操作。
	ui.Row().Style(style.Height(t.Metrics.ControlHeight), style.Gap(t.Space(1)), style.Align(style.Center)).Children(func() {
		copy := kit.IconButtonWith(kit.IconCopy, d.t("copy.result"), kit.IconButtonOpt{Size: kit.IconButtonRow, Tooltip: d.t("copy.result")})
		copy.OnClick(func() {
			c.WriteClipboard(d.getFinalResultText(tab, view.Item.TurnID))
		})
		d.inspectButton(tab, view)
	})
}

// inspectButton 绘制打开调试面板的图标按钮。
func (d *Desktop) inspectButton(tab *sessionTab, view viewItem) {
	d.inspectButtonSized(tab, view, kit.IconButtonRow)
}

// inspectButtonSized 使用条目所在行的操作按钮档位。
func (d *Desktop) inspectButtonSized(tab *sessionTab, view viewItem, size kit.IconButtonSize) {
	// 1. 点击时打开调试面板并选中当前条目。
	label := d.t("inspect")
	kit.IconButtonWith(kit.IconBug, label, kit.IconButtonOpt{Size: size, Tooltip: label}).OnClick(func() {
		d.inspectItem(tab, view)
	})
}

// inspectItem 打开右侧调试面板并选中该 Item。
func (d *Desktop) inspectItem(tab *sessionTab, view viewItem) {
	pane, index := tab.workspace.getSessionPane(tab.sessionID)
	tab.workspace.selectTab(pane, index)
	tab.inspectedItem = string(view.Item.ID)
	tab.inspectedJSONTab = 0
	tab.inspectionChanged.Notify()
	d.openPanel(panelDebug)
}

// buildMessageRows 配对工具调用和结果，再按原序生成过程组、错误组和独立行。
func buildMessageRows(items []viewItem, pageSeams map[defs.ItemID]bool, aggregation processAggregation, hasEarlier bool) ([]messageRow, map[string]*defs.ToolResult) {
	// 1. 按 CallID 配对，并记录各轮最后一次思考、调用或回复的位置。
	results := map[string]*defs.ToolResult{}
	calls := map[string]bool{}
	lastProcessStep := map[defs.TurnID]int{}
	type modelCallKey struct {
		turn defs.TurnID
		call defs.ModelCallID
	}
	answeredCalls := map[modelCallKey]bool{}
	var trailingReasoning map[int]bool
	for index, view := range items {
		item := view.Item
		if item.TurnID != "" && item.ModelCallID != "" {
			key := modelCallKey{item.TurnID, item.ModelCallID}
			if isAssistantMessage(item) {
				answeredCalls[key] = true
			} else if r := item.Reasoning; item.Kind == defs.ItemReasoning && r != nil && answeredCalls[key] && !view.Streaming &&
				(r.Status == defs.ReasoningCompleted || r.Status == defs.ReasoningInterrupted) && strings.TrimSpace(r.Encrypted) != "" && reasoningText(r) == "" {
				if trailingReasoning == nil {
					trailingReasoning = make(map[int]bool)
				}
				trailingReasoning[index] = true
				continue
			}
		}
		if item.ToolResult != nil {
			results[item.ToolResult.CallID] = item.ToolResult
		}
		if item.ToolCall != nil {
			calls[item.ToolCall.CallID] = true
		}
		if aggregation.ProgressReplies && item.TurnID != "" &&
			(item.Kind == defs.ItemReasoning || item.Kind == defs.ItemToolCall || item.ModelCallID != "" && isAssistantMessage(item) && !isEmptyStreamingReply(view)) {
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
		// 结果并入调用行；还有更早历史时，调用在上一页的结果等补读后再显示。
		if trailingReasoning[index] || item.Kind == defs.ItemModelCallResult || (item.ToolResult != nil && (calls[item.ToolResult.CallID] || hasEarlier)) || isEmptyStreamingReply(view) {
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

// itemDisplayRole 按呈现内容区分对话正文与过程标题。
func itemDisplayRole(item *defs.Item) kit.MessageRowRole {
	if isUserMessage(item) {
		return kit.MessageRowUser
	}
	if item.Message != nil && !isAgentMail(item) {
		return kit.MessageRowAssistant
	}
	return kit.MessageRowProcess
}

// isAgentMail 这条消息是否显示来源标题，而非直接显示为回复正文？
func isAgentMail(item *defs.Item) bool {
	return item.Message != nil && item.Message.From != nil && item.Message.From.Kind == defs.IdentityAgent && item.ModelCallID == ""
}

// isAssistantMessage 这条消息是否在会话正文中按助手回复展示？
func isAssistantMessage(item *defs.Item) bool {
	return item.Message != nil && !isUserMessage(item) && (item.Message.From == nil || item.ModelCallID != "")
}

// isEmptyStreamingReply 这条流式回复是否尚未收到文字或附带材料？
func isEmptyStreamingReply(view viewItem) bool {
	return view.Streaming && isAssistantMessage(view.Item) && !hasReplyContent(view.Item.Message.Content)
}

// hasReplyContent 助手回复是否已经包含文字或附带材料？
func hasReplyContent(content []*defs.Content) bool {
	return slices.ContainsFunc(content, func(part *defs.Content) bool {
		return part != nil && (part.Image != nil || part.File != nil || part.Reference != nil || part.Text != nil && strings.TrimSpace(part.Text.Text) != "")
	})
}

// isProcessGroupItem 这条消息是否按当前设置并入过程组？
func isProcessGroupItem(item *defs.Item, hasLaterProcessStep bool, aggregation processAggregation) bool {
	// 1. 按条目类别和消息来源应用聚合开关。
	switch item.Kind {
	case defs.ItemEncryptedReasoningRejected:
		return true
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

// getProcessSummary 统计本组成员，并给出运行中的动作和忙碌状态。
func (d *Desktop) getProcessSummary(tab *sessionTab, row messageRow, items []viewItem, results map[string]*defs.ToolResult) kit.ActivityCardOpt {
	// 1. 统计成员，分别记录可预览的运行中动作和正在输出的正文。
	turnRunning := d.isProcessTurnRunning(tab, items[row.Index].Item.TurnID)
	var tools, reasoning, messages int
	var action *viewItem
	streamingReply := false
	failed, interrupted := false, false
	hasEncryptedReasoningRejection := false
	for _, i := range row.ProcessGroupIndexes {
		v := &items[i]
		item := v.Item
		switch item.Kind {
		case defs.ItemEncryptedReasoningRejected:
			hasEncryptedReasoningRejection = true
		case defs.ItemMessage:
			messages++
			if !streamingReply && v.Streaming && turnRunning && isAssistantMessage(item) && !isEmptyStreamingReply(*v) {
				streamingReply = true
			}
		case defs.ItemReasoning:
			reasoning++
			if item.Reasoning != nil && item.Reasoning.Status == defs.ReasoningInterrupted {
				interrupted = true
			} else if turnRunning && v.Streaming {
				action = v
			}
		case defs.ItemToolResult:
			if result := item.ToolResult; result != nil {
				switch getToolStatus("", "", result, false) {
				case kit.ActivityFailed:
					failed = true
				case kit.ActivityInterrupted:
					interrupted = true
				}
			}
		case defs.ItemToolCall:
			call := item.ToolCall
			if call == nil {
				continue
			}
			tools++
			result := results[call.CallID]
			switch getToolActivityStatus(call, result, turnRunning) {
			case kit.ActivityFailed:
				failed = true
			case kit.ActivityInterrupted:
				interrupted = true
			case kit.ActivityRunning:
				action = v
			}
		}
	}
	// 2. 生成计数和异常提示，再展示最近一个仍在运行的动作。
	var titles []string
	opt := kit.ActivityCardOpt{Icon: kit.IconListTree, Group: true, CountsOngoing: row.processContinuing, Shimmer: turnRunning && (streamingReply || action != nil)}
	for _, part := range []struct {
		key  string
		icon *ui.SVG
		n    int
	}{{"tools", kit.IconWrench, tools}, {"reasoning", kit.IconBrain, reasoning}, {"agentMessages", kit.IconBot, messages}} {
		if part.n > 0 {
			form := "_other"
			if part.n == 1 {
				form = "_one"
			}
			titles = append(titles, fmt.Sprintf(d.t("process."+part.key+form), part.n))
			opt.Counts = append(opt.Counts, kit.ActivityCount{Icon: part.icon, Count: part.n})
		}
	}
	opt.Title = strings.Join(titles, d.t("process.countsSeparator"))
	if opt.Title == "" {
		if hasEncryptedReasoningRejection {
			opt.Title = d.t("reasoning.rejected")
		} else {
			opt.Title = d.t("tool.result.earlier")
		}
	}
	if failed {
		opt.Status, opt.StatusLabel = kit.ActivityFailed, d.t("process.earlierFailure")
	} else if interrupted {
		opt.Status, opt.StatusLabel = kit.ActivityInterrupted, d.t("process.interrupted")
	}
	if action != nil {
		if call := action.Item.ToolCall; call != nil {
			if action.toolArgumentsChanged != nil {
				action.toolArgumentsChanged.Get()
			}
			generating := action.Streaming && call.Status == ""
			phase := "running"
			if generating {
				phase = "arguments"
			}
			opt.PreviewKey = string(action.Item.ID) + ":" + phase
			opt.Summary, opt.Parts = d.getToolAction(tab, call, generating)
		} else if r := action.Item.Reasoning; r != nil {
			opt.PreviewKey = string(action.Item.ID) + ":reasoning"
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
func (d *Desktop) processGroupView(tab *sessionTab, reply replyRow, read func() messageRow, getItems func() []viewItem, getResults func() map[string]*defs.ToolResult, width func() float32) {
	t := kit.GetTheme()
	key := "process:" + ui.Untrack(read).Key
	open := ui.NewSignal(tab.itemExpanded[key])
	ui.Effect(func() { tab.itemExpanded[key] = open.Get() })
	if d.isTouchPlatform() {
		ui.Watch(tab.replyJump.Get, func(ref, _ *defs.ReferenceContent) {
			if ref != nil && slices.ContainsFunc(ui.Untrack(read).members, func(view viewItem) bool { return view.Item.ID == ref.Source.ItemID }) {
				open.Set(true)
			}
		})
	}
	// 1. 组头读取统计与当前动作，每个成员独立订阅自己的内容。
	groupSummary := func() kit.ActivityCardOpt {
		row := read()
		if row.Index < 0 {
			return kit.ActivityCardOpt{}
		}
		return d.getProcessSummary(tab, row, getItems(), getResults())
	}
	groupDetails := func() {
		kit.ActivityGroupMembers(func() []viewItem { return read().members },
			func(view viewItem) defs.ItemID { return view.Item.ID },
			func(view viewItem) bool { return itemDisplayRole(view.Item).IsProcess() },
			func(member ui.Element, view func() viewItem, followedByProcess func() bool) {
				memberReply := reply
				memberReply.followedByProcess = followedByProcess
				initial := ui.Untrack(view)
				member.Key(initial.Item.ID).Children(func() {
					if d.isTouchPlatform() && itemDisplayRole(initial.Item).IsProcess() {
						d.revealProcessItem(tab, member, initial.Item.ID)
					}
					d.handleMenuClosed(tab, kit.ContextMenu(member, d.messageMenuItems(tab, view)))
					if initial.Item.Reasoning != nil {
						d.reasoningLine(tab, view, string(initial.Item.ID))
						return
					}
					if initial.Item.ToolCall != nil {
						d.toolCallRow(tab, func() toolCallRow {
							v := view()
							if v.Item == nil {
								return toolCallRow{}
							}
							return toolCallRow{view: v, result: getResults()[v.Item.ToolCall.CallID], running: read().running}
						})
						return
					}
					ui.Dynamic(func() {
						if v := view(); v.Item != nil {
							d.itemView(tab, memberReply, v, getResults(), nil, max(0, width()-t.ActivityGroupMemberInset()), false)
						}
					})
				})
			})
	}
	// 2. 折叠预览和展开详情共用 Kit 的高度过渡。
	kit.ActivityLine(kit.ActivityLineOpt{
		Summary:      groupSummary,
		Open:         open,
		Details:      groupDetails,
		InitialWidth: ui.Untrack(width),
		Collapsed: func() {
			d.messageImageStrip(tab, func() []*defs.ImageContent {
				return getProcessGroupImages(read().ProcessGroupIndexes, getItems(), getResults())
			})
		},
	})
}

// revealProcessItem 定位并高亮引用指向的过程标题。
func (d *Desktop) revealProcessItem(tab *sessionTab, row ui.Element, itemID defs.ItemID) {
	// 1. 只匹配本行，等消息列表先挂载目标后再对齐成员。
	t, c := kit.GetTheme(), ui.Current()
	highlight := ui.NewSignal(false)
	row.Style(style.Background(func() style.Color {
		if highlight.Get() {
			return t.Colors.Accent.Alpha(.16)
		}
		return style.Transparent
	}))
	ui.Watch(tab.replyJump.Get, func(ref, _ *defs.ReferenceContent) {
		if ref == nil || ref.Source.ItemID != itemID {
			return
		}
		ui.OnFrame(func(ui.Frame) bool {
			if tab.replyJump.Peek() != ref {
				return false
			}
			if !tab.replyLocated || row.Bounds().H == 0 {
				return true
			}
			row.ScrollIntoView(ui.ScrollIntoViewOptions{Align: style.Center})
			tab.replyLocated = false
			tab.replyJump.Set(nil)
			highlight.Set(true)
			c.After(1800*time.Millisecond, func() { highlight.Set(false) })
			return false
		})
	})
}

// itemView 绘制会话 Item 的正文或过程标题。
func (d *Desktop) itemView(tab *sessionTab, reply replyRow, view viewItem, results map[string]*defs.ToolResult, mergedErrors []viewItem, columnWidth float32, showRetry bool) {
	// 1. 内容缺失以局部错误显示，未知类型保留原始数据。
	item := view.Item
	key := string(item.ID)
	if item.HookRun != nil {
		key = "hook:" + string(item.HookRun.ID)
	}
	switch item.Kind {
	case defs.ItemMessage:
		d.messageView(tab, reply, view, key, columnWidth)
	case defs.ItemReasoning:
		d.reasoningLine(tab, func() viewItem { return view }, key)
	case defs.ItemToolCall:
		if item.ToolCall != nil {
			d.toolView(tab, item.ToolCall, results[item.ToolCall.CallID], view)
		}
	case defs.ItemToolResult:
		if item.ToolResult != nil {
			d.activityItem(tab, key, view, kit.ActivityCardOpt{Icon: kit.IconWrench, Title: d.t("tool.result.earlier"), Status: getToolStatus("", "", item.ToolResult, false)}, func() {
				d.messageImageStrip(tab, func() []*defs.ImageContent { return item.ToolResult.Images })
				d.jsonView("tool-result", d.t("tool.result"), item.ToolResult, kit.JSONOpt{})
			})
		}
	case defs.ItemModelError:
		d.modelErrorView(tab, view, key, mergedErrors, showRetry)
	case defs.ItemContextSummary:
		if value := item.ContextSummary; value != nil {
			title := d.t("context.compressed")
			if view.Streaming {
				title = d.t("context.compressing")
			}
			d.activityItem(tab, key, view, kit.ActivityCardOpt{Icon: kit.IconArchive, Title: title, Shimmer: view.Streaming}, func() { d.markdownView(tab, item.ID, value.Text, false) })
		}
	case defs.ItemSkillInstruction:
		if value := item.SkillInstruction; value != nil {
			d.activityItem(tab, key, view, kit.ActivityCardOpt{Icon: kit.IconBookOpen, Title: d.t("skill.loaded"), Parts: []kit.ActivityPart{{Text: value.Name, Code: true}}}, func() {
				d.instructionSource(value.Path, tab.workspace.executorSuffix(value.Executor))
				d.markdownView(tab, item.ID, value.Text, false)
			})
		}
	case defs.ItemAgentsInstruction:
		if value := item.AgentsInstruction; value != nil {
			d.activityItem(tab, key, view, kit.ActivityCardOpt{Icon: kit.IconFileText, Title: d.t("agents.loaded"), Parts: []kit.ActivityPart{{Text: value.Path, Code: true}}}, func() {
				d.instructionSource(value.Path, tab.workspace.executorSuffix(value.Executor))
				d.markdownView(tab, item.ID, value.Text, false)
			})
		}
	case defs.ItemClientInstruction:
		if value := item.ClientInstruction; value != nil {
			d.activityItem(tab, key, view, kit.ActivityCardOpt{Icon: kit.IconMessageSquare, Title: d.t("client.instruction")}, func() { d.markdownView(tab, item.ID, value.Text, false) })
		}
	case defs.ItemMemoryIndex:
		if value := item.MemoryIndex; value != nil {
			d.activityItem(tab, key, view, kit.ActivityCardOpt{Icon: kit.IconBrain, Title: d.t("memory.loaded"), Parts: []kit.ActivityPart{{Text: value.Path, Code: true}}}, func() {
				d.instructionSource(value.Path, tab.workspace.executorSuffix(defs.MemoryExecutorID))
				if value.IsTruncated {
					t := kit.GetTheme()
					t.TextRole(ui.Text(d.t("memory.truncated")), kit.TextCaption).Style(style.TextColor(t.Colors.TextSecondary))
				}
				d.markdownView(tab, item.ID, value.Text, false)
			})
		}
	case defs.ItemHookRun:
		d.hookRunView(tab, view, key)
	case defs.ItemSessionFork:
		d.sessionForkView(tab, view, key)
	case defs.ItemAgentChange:
		if v := item.AgentChange; v != nil {
			d.activityItem(tab, key, view, kit.ActivityCardOpt{Icon: kit.IconReplace, Title: fmt.Sprintf(d.t("session.agent.changed"), v.PreviousAgent, v.Agent)}, nil)
		}
	case defs.ItemModelChange:
		if value := item.ModelChange; value != nil {
			d.activityItem(tab, key, view, kit.ActivityCardOpt{Icon: kit.IconReplace, Title: fmt.Sprintf(d.t("model.changed.to"), value.PreviousModel.String(), value.Model.String())}, nil)
		}
	case defs.ItemExecutorsChange:
		d.executorsChangeView(tab, view, key)
	case defs.ItemEncryptedReasoningRejected:
		d.activityItem(tab, key, view, kit.ActivityCardOpt{Icon: kit.IconRefresh, Title: d.t("reasoning.rejected")}, nil)
	case defs.ItemTurnInterrupted:
		d.activityItem(tab, key, view, d.interruptedTurnCard(tab, item.TurnID, showRetry), nil)
	default:
		d.activityItem(tab, key, view, kit.ActivityCardOpt{Icon: kit.IconBraces, Title: fmt.Sprintf(d.t("unknown.item.kind"), item.Kind)}, func() { d.jsonView("unknown-item", d.t("unknown.item"), item, kit.JSONOpt{}) })
	}
}

// interruptedTurnCard 显示轮次中断提示和可用的重试操作。
func (d *Desktop) interruptedTurnCard(tab *sessionTab, turnID defs.TurnID, showRetry bool) kit.ActivityCardOpt {
	opt := kit.ActivityCardOpt{Icon: kit.IconBan, Title: d.t("turn.interrupted"), Tone: kit.ActivityWarning}
	if showRetry {
		opt.Retry = d.turnRetry(tab, turnID, d.t("retry"))
	}
	return opt
}

// turnRetry 让错误和中断共用重发的可用性判断与点击行为。
func (d *Desktop) turnRetry(tab *sessionTab, turnID defs.TurnID, label string) *kit.ActivityRetry {
	return &kit.ActivityRetry{
		Label: label,
		Disabled: func() bool {
			return d.isTurnResendUnavailable(tab, turnID) || tab.turns[turnID].Status == defs.TurnStatusRunning || tab.getRunningTurnID() == turnID
		},
		OnClick: func() { d.resendTurn(tab, turnID) },
	}
}

// isTurnResendUnavailable 当前连接或历史页是否还不能重发本轮输入？
func (d *Desktop) isTurnResendUnavailable(tab *sessionTab, turnID defs.TurnID) bool {
	// 1. 连接变化、轮次起点或原输入加载后更新按钮。
	d.connectionChanged.Get()
	tab.activeTurnChanged.Get()
	tab.itemsChanged.Get()
	return d.connectionState != runtimeclient.ConnectionConnected || len(getLoadedTurnInput(tab.items, turnID, tab.turns[turnID].ItemsRange.FirstOrdinal, tab.itemCursor != 0)) == 0
}

// activityItem 把 Item 画成一行 ActivityCard；展开状态按 key 保存，调试按钮只在悬停或聚焦本行时出现。
func (d *Desktop) activityItem(tab *sessionTab, key string, view viewItem, opt kit.ActivityCardOpt, detail func()) {
	// 1. 详情抽屉只绘制标题和正文；会话行保留桌面折叠与独立操作。
	if view.processDetailsSheet {
		opt.DetailsOnly = true
		kit.ActivityCard(nil, opt, nil, detail)
		return
	}
	opt.OpenDetails = func() {
		tab.processDetailsItem.Set(view.Item.ID)
		tab.processDetailsOpen.Set(true)
	}
	open := ui.NewSignal(tab.itemExpanded[key])
	ui.Watch(open.Get, func(next, previous bool) {
		if next != previous {
			tab.itemExpanded[key] = next
		}
	})
	kit.ActivityCard(open, opt, func() {
		d.inspectButtonSized(tab, view, kit.IconButtonProcessRow)
	}, detail)
}

// instructionSource 在 Skill 和目录规则详情顶部显示来源路径及不同于默认值的 Executor。
func (d *Desktop) instructionSource(label, executor string) {
	t := kit.GetTheme()
	t.TextRole(kit.TextWithMutedSuffix(label, executor).Style(style.MinWidth(0)).Selectable(), kit.TextCode).Style(style.TextColor(t.Colors.TextSecondary))
}

// messageView 绘制用户卡片、其他 Agent 来信和助手正文。
func (d *Desktop) messageView(tab *sessionTab, reply replyRow, view viewItem, key string, columnWidth float32) {
	// 1. 内容缺失以局部错误显示。
	item := view.Item
	t := kit.GetTheme()
	if item.Message == nil {
		kit.FieldMessage(kit.MessageError, d.t("invalid.message.payload"))
		return
	}
	// 2. 其他 Agent 的来信：标题加 Session 链接，正文预览最多 4 行，超过 4 行（含自动换行）才可展开。
	if isAgentMail(item) {
		fullText := contentText(item.Message.Content)
		preview, clipped := getMessagePreviewText(fullText, userMessagePreviewHardMaxLines, userMessagePreviewMaxRunes)
		long := clipped || isTextExceedingLines(preview, max(0, columnWidth-t.ActivityInlineBodyInset()), t.Typography.Font, t.Typography.BodySize, userMessagePreviewLines)
		var detail func()
		if view.processDetailsSheet || long || strings.Contains(fullText, "![") || slices.ContainsFunc(item.Message.Content, func(part *defs.Content) bool { return part != nil && part.Image != nil }) {
			detail = func() { d.contentView(tab, reply, item.ID, "", item.Message.Content, false) }
		}
		body := &kit.ActivityInlineBody{FollowedByProcess: reply.followedByProcess}
		if strings.TrimSpace(preview) != "" {
			body.Preview = func() {
				t.TextRole(ui.Text(preview).Style(style.MaxLines(userMessagePreviewLines), style.MinWidth(0)), kit.TextProse).Style(style.TextColor(t.Colors.TextSecondary))
			}
		}
		opt := kit.ActivityCardOpt{Icon: kit.IconMessageSquare, Title: d.t("agent.mail.from"), InlineBody: body, Extra: func() { d.sessionLink(tab, defs.SessionID(item.Message.From.ID)) }}
		d.activityItem(tab, key, view, opt, detail)
		return
	}
	// 3. 用户卡片和模型正文各自独立绘制。
	if item.Message.From != nil && item.Message.From.Kind == defs.IdentityUser {
		d.userMessageView(tab, view, columnWidth)
		return
	}
	d.contentView(tab, reply, item.ID, item.TurnID, item.Message.Content, view.Streaming)

}

// userMessageView 绘制用户消息及其附带材料、正文折叠入口和操作行。
func (d *Desktop) userMessageView(tab *sessionTab, view viewItem, columnWidth float32) {
	// 1. 拆分用户输入正文、附带材料和图片，避免把大段附带上下文混进正文排版。
	c := ui.Current()
	item := view.Item
	t := kit.GetTheme()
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
	hasText := strings.TrimSpace(text) != ""
	key := "user-message:" + string(item.ID)
	open := ui.NewSignal(tab.itemExpanded[key])
	ui.Effect(func() { tab.itemExpanded[key] = open.Get() })
	// 2. 整宽卡片沿用编辑区底色；气泡靠右、随内容收窄，并受消息列宽度限制。
	bubble := t.Style.MessageStyle == kit.MessageStyleBubble
	surface, border := t.Colors.Canvas, float32(1)
	messageWidth := columnWidth
	var bubbleColumn ui.Element
	if bubble {
		bubbleMaxWidth, bubbleWidthPercent := t.Metrics.BubbleMaxWidth, t.Metrics.BubbleWidthPercent
		bubbleColumn = ui.Column().Style(style.Width(style.Percent(bubbleWidthPercent)), style.MaxWidth(bubbleMaxWidth), style.AlignSelf(style.End), style.MinWidth(0))
		messageWidth = min(bubbleMaxWidth, columnWidth*bubbleWidthPercent/100)
		surface, border = t.Colors.UserBubble, 0

	}
	textWidth := max(0, messageWidth-2*t.Metrics.BubbleInset-2*border)
	large := hasText && isLargeUserMessage(text)

	buildMessage := func() {
		card := ui.Column().Style(style.MinWidth(0), style.Overflow(style.Clip), style.Padding(t.Metrics.BubbleInset, 0), style.Gap(t.Space(2)), style.Radius(t.Metrics.RadiusLarge), style.Background(surface))
		if bubble {
			card.Style(style.AlignSelf(style.End)).Style(style.MaxWidth(style.Percent(100)))
			if t.Style.FitBubbleContent && !large && hasText && len(contextParts) == 0 && len(textParts)+len(attachments) == len(item.Message.Content) && !slices.ContainsFunc(attachments, func(part *defs.Content) bool { return part.Image == nil }) {
				// 仅普通纯文本按折行后的最长行收紧，材料和虚拟正文保留完整列宽。
				layout := c.ShapeText(text, style.Of(style.Font(t.Typography.Font), style.FontSize(t.Typography.BodySize)), textWidth)
				if len(layout.Lines) <= userMessagePreviewLines {
					width := layout.Width + 1
					if n := len(attachments); n > 0 {
						width = max(width, float32(n)*kit.AttachmentThumbnailSize+float32(n-1)*t.Space(2))
					}
					card.Style(style.Width(min(messageWidth, width+2*t.Metrics.BubbleInset)))
				}
			}
			if large {
				card.Style(style.Width(style.Fill))
			}
		} else {
			card.Style(style.BorderWidth(border), style.BorderColor(t.Colors.Border))
		}
		card.Children(func() {
			d.referenceChips(tab, item.Message.Content, nil)
			if hasText {
				ui.Column().Style(style.Padding(0, t.Metrics.BubbleInset), style.MinWidth(0)).Children(func() {
					opt := kit.ClampedTextOpt{Lines: 4, Surface: surface, Open: open}
					if large {
						opt.Expanded = func() ui.Element { return d.userMessageLargeBodyView(text) }
					}
					preview := text
					if large {
						preview, _ = getMessagePreviewText(text, userMessagePreviewHardMaxLines, userMessagePreviewMaxRunes)
					}
					kit.ClampedText(preview, opt).Label(d.t("message") + string(item.ID))
				})
			}
			if len(attachments) > 0 || len(contextParts) > 0 {
				ui.Column().Style(style.MinWidth(0), style.Padding(0, t.Metrics.BubbleInset), style.Gap(t.Space(2))).Children(func() {
					d.attachmentStrip(tab, attachments)
					for index, ctxPart := range contextParts {
						ctxKey := fmt.Sprintf("user-context:%s:%d", item.ID, index)
						ctxOpen := ui.NewSignal(tab.itemExpanded[ctxKey])
						kit.Disclosure(d.t("context.material"), ctxOpen, func() {
							d.outputView(d.t("context.material"), d.t("copy.output"), ctxPart.Text, false)
						})
						ui.Effect(func() { tab.itemExpanded[ctxKey] = ctxOpen.Get() })
					}
				})
			}
		})
		// 5. 整宽卡片内靠左显示操作；气泡下单独靠右显示操作。
		buildActions := func() {
			actions := ui.Row().Style(style.Padding(0, t.Metrics.BubbleInset), style.Gap(t.Space(1)), style.Align(style.Center))
			if bubble {
				actions.Style(style.Justify(style.End)).Style(style.Padding(0))
			}
			actions.Children(func() {
				kit.IconButtonWith(kit.IconCopy, d.t("copy.message"), kit.IconButtonOpt{Size: kit.IconButtonRow, Tooltip: d.t("copy.message")}).OnClick(func() {
					c.WriteClipboard(contentText(item.Message.Content))
				})
				if !canFork {
					return
				}
				kit.IconButtonWith(kit.IconGitFork, d.t("fork.from.here"), kit.IconButtonOpt{Size: kit.IconButtonRow, Tooltip: d.t("fork.from.here")}).OnClick(func() {
					d.forkConversation(d.serverConnection, tab.workspace.record, item.TurnID)
				})
			})
		}
		// 平台行为：触控气泡的复制与分支由长按菜单提供。
		if bubble && d.isTouchPlatform() {
			return
		} else if bubble {
			buildActions()
		} else {
			card.Children(buildActions)
		}
	}
	if bubble {
		bubbleColumn.Children(buildMessage)
	} else {
		buildMessage()
	}

}

// userMessageLargeBodyView 用固定高度的全宽虚拟列表分段展示超长用户正文，左右内边距留在列表内部以避开悬浮滚动条。
func (d *Desktop) userMessageLargeBodyView(text string) ui.Element {
	// 1. 按消息原文分块，只绘制当前视口内的文本块。
	t := kit.GetTheme()
	lineHeight := cmp.Or(t.Typography.ProseLineHeight, t.Space(6))
	box := ui.Column().Key("user-message-large-body").Style(style.MinWidth(0), style.Overflow(style.Clip))
	chunks := splitUserMessageChunks(text, userMessageChunkMaxRunes)
	indexes := make([]int, len(chunks))
	for i := range indexes {
		indexes[i] = i
	}
	return box.Style(style.Height(userMessageMaxExpandedHeight)).Children(func() {
		ui.List(indexes, func(i int) int { return i }, func(index int, _ ui.ListRow) {
			chunk := chunks[index]
			if chunk == "" {
				ui.Box().Style(style.Height(lineHeight))
				return
			}
			t.TextRole(ui.Text(chunk).Style(style.MinWidth(0)), kit.TextProse)
		}).Style(style.Grow(1), style.MinHeight(0), style.MinWidth(0)).Selectable()
	})
}

// isTextExceedingLines 在首帧尚未排版时估算文本在指定宽度下是否超过 maxLines 行？
func isTextExceedingLines(text string, width float32, font string, size float32, maxLines int) bool {
	c := ui.Current()
	if text == "" || width <= 0 {
		return false
	}
	if strings.Count(text, "\n") >= maxLines {
		return true
	}
	lineHeight := c.ShapeText("M", style.Of(style.Font(font), style.FontSize(size)), 0).Height
	if lineHeight <= 0 {
		return false
	}
	totalHeight := c.ShapeText(text, style.Of(style.Font(font), style.FontSize(size)), width).Height
	return totalHeight > lineHeight*(float32(maxLines)+0.5)
}

// reasoningLine 显示思考图标和进度，展开后显示摘要或原文。
func (d *Desktop) reasoningLine(tab *sessionTab, read func() viewItem, key string) {
	// 1. 标题、图标与流光读取同一条思考的状态。
	line := func() kit.ActivityCardOpt {
		view := read()
		if view.Item == nil || view.Item.Reasoning == nil {
			return kit.ActivityCardOpt{}
		}
		opt := kit.ActivityCardOpt{Icon: kit.IconBrain, Title: d.t("reasoning.completed")}
		switch {
		case view.Item.Reasoning.Status == defs.ReasoningInterrupted:
			opt.Title, opt.Status = d.t("reasoning.interrupted"), kit.ActivityInterrupted
		case view.Streaming:
			opt.Title, opt.Shimmer = d.t("reasoning.thinking"), true
		case view.reasoningDuration > 0:
			seconds := max(1, int(view.reasoningDuration.Round(time.Second)/time.Second))
			elapsed := fmt.Sprintf("%ds", seconds)
			if seconds > 60 {
				elapsed = fmt.Sprintf("%dm %ds", seconds/60, seconds%60)
			}
			opt.Title = fmt.Sprintf(d.t("reasoning.elapsed"), elapsed)
		}
		return opt
	}
	// 2. 记住本条思考的展开状态。
	view := ui.Untrack(read)
	open := ui.NewSignal(tab.itemExpanded[key])
	ui.Watch(open.Get, func(next, previous bool) {
		if next != previous {
			tab.itemExpanded[key] = next
		}
	})
	// 3. 首段可读文字到达后显示展开入口，后续增量只更新正文。
	text := func() string {
		v := read()
		if v.Item == nil || v.Item.Reasoning == nil {
			return ""
		}
		return reasoningText(v.Item.Reasoning)
	}
	ui.DynamicOn(func() bool { return text() != "" }, func(hasText bool) {
		var details func()
		if hasText {
			details = func() {
				opt := d.messageMarkdownOptions(tab, defs.ItemID(key), true)
				kit.MarkdownStream(text, func() bool { return !read().Streaming }, opt)
			}
		}
		kit.ActivityLine(kit.ActivityLineOpt{Summary: line, Open: open, Details: details, DetailsOnly: view.processDetailsSheet, OpenDetails: func() {
			tab.processDetailsItem.Set(view.Item.ID)
			tab.processDetailsOpen.Set(true)
		}})
	})
}

// modelErrorView 绘制同一 Turn 内紧邻的模型错误组：默认折叠，标题后附最后一次错误码；Turn 仍在运行时说明是第几次重试，带重新发送。
func (d *Desktop) modelErrorView(tab *sessionTab, view viewItem, key string, merged []viewItem, showRetry bool) {
	// 1. 摘要依次是错误码、重试次数（Turn 仍在运行说明模型还在重试）和合并的条数。
	group := append([]viewItem{view}, merged...)
	t := kit.GetTheme()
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
	if showRetry {
		opt.Retry = d.turnRetry(tab, turnID, d.t("resend"))
	}
	d.activityItem(tab, key, view, opt, func() {
		for _, entry := range group {
			if failure := entry.Item.ModelError; failure != nil {
				text := failure.Message
				if failure.Code != "" {
					text = failure.Code + ": " + text
				}
				t.TextRole(ui.Text(text).Style(style.MinWidth(0)).Selectable(), kit.TextUI).Style(style.TextColor(t.Colors.Danger))
			}
		}
	})
}

// hookRunView 绘制 Hook 运行条目：只有非完成状态显示状态图标。
func (d *Desktop) hookRunView(tab *sessionTab, view viewItem, key string) {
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
	d.activityItem(tab, key, view, opt, func() {
		kit.TextWithMutedSuffix(value.SourcePath, tab.workspace.executorSuffix(value.ExecutorID)).Style(style.MinWidth(0)).Selectable()
		d.outputView(d.t("output"), d.t("copy.output"), value.Handler+"\n"+value.AdditionalContext+"\n"+value.ErrorMessage+"\n"+value.BlockReason, false)
		d.jsonView("hook-details", d.t("hook.details"), value, kit.JSONOpt{})
	})
}

// sessionForkView 绘制历史分界：用户分叉链接来源对话，子 Agent 链接来源 Session；不可展开。
func (d *Desktop) sessionForkView(tab *sessionTab, view viewItem, key string) {
	fork := view.Item.SessionFork
	if fork == nil {
		return
	}
	opt := kit.ActivityCardOpt{Icon: kit.IconGitFork, Title: d.t("spawned.from")}
	if fork.SourceConversationID != "" {
		opt.Title = d.t("fork.from.source")
		opt.Extra = func() {
			kit.Link(d.t("source.conversation") + "  " + string(fork.SourceConversationID)).OnClick(func() {
				pane, _ := tab.workspace.getSessionPane(tab.sessionID)
				d.openConversationFromPane(pane, fork.SourceConversationID, fork.SourceSessionID)
			})
		}
	} else {
		opt.Extra = func() { d.sessionLink(tab, fork.SourceSessionID) }
	}
	d.activityItem(tab, key, view, opt, nil)
}

// executorsChangeView 绘制 Executor 变化：一行前后对比，详情是前后列表。
func (d *Desktop) executorsChangeView(tab *sessionTab, view viewItem, key string) {
	change := view.Item.ExecutorsChange
	if change == nil {
		return
	}
	t := kit.GetTheme()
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
		ui.Column().Key(label).Style(style.Gap(0)).Children(func() {
			t.TextRole(ui.Text(label), kit.TextCaption).Style(style.TextColor(t.Colors.TextSecondary))
			for _, executor := range executors {
				detail := executor.WorkspaceDirectory
				if detail == "" {
					detail = executor.Description
				}
				text := executor.ID
				if detail != "" {
					text += ": " + detail
				}
				ui.Text(text).Style(style.SingleLine(true), style.MinWidth(0)).Selectable()
			}
		})
	}
	title := fmt.Sprintf(d.t("executors.changed.to"), ids(change.PreviousExecutors), ids(change.Executors))
	d.activityItem(tab, key, view, kit.ActivityCardOpt{Icon: kit.IconServerCog, Title: title}, func() {
		list(d.t("executors.previous"), change.PreviousExecutors)
		list(d.t("executors.current"), change.Executors)
	})
}

// contentView 先显示 Markdown 正文，再按顺序显示附图。
func (d *Desktop) contentView(tab *sessionTab, reply replyRow, itemID defs.ItemID, turnID defs.TurnID, content []*defs.Content, streaming bool) {
	// 1. 正文图片排在附图之前。
	if text := messageMarkdown(content); text != "" {
		var done func() bool
		if streaming {
			done = func() bool { return false }
		}
		d.replyMarkdown(tab, reply, itemID, turnID, func() string { return text }, done)
	}
	d.messageImageStrip(tab, func() []*defs.ImageContent { return getContentImages(content) })
}

// replyMarkdown 在同一阅读器内持续追加正文，保留选区和文件链接。
func (d *Desktop) replyMarkdown(tab *sessionTab, reply replyRow, itemID defs.ItemID, turnID defs.TurnID, text func() string, done func() bool) {
	c := ui.Current()
	opt := d.messageMarkdownOptions(tab, itemID, done != nil)
	if turnID != "" {
		opt.LocalLink = func(dest string) func() {
			ref := tab.getReplyFileLink(turnID, dest)
			if ref.location.Path == "" {
				return nil
			}
			return func() { d.openReplyFile(tab, ref) }
		}
	}
	draw := func() {
		if done != nil {
			kit.MarkdownStream(text, done, opt)
		} else {
			kit.Markdown(text, opt)
		}
	}
	if turnID == "" {
		draw()
	} else {
		body := ui.Column().Style(style.MinWidth(0)).Selectable()
		body.Children(func() {
			// 1. 绑定阅读器和包含表格的摘录查询。
			var view *markdown.ViewElement
			var findExcerpt func(string) (ui.Rect, bool)
			opt.OnView = func(v *markdown.ViewElement) { view = v }
			opt.OnExcerptBounds = func(find func(string) (ui.Rect, bool)) { findExcerpt = find }
			var flash ui.Signal[struct{}]
			var since time.Time
			var excerpt string
			opt.Highlight = func() (string, float32) {
				flash.Get()
				if since.IsZero() {
					return "", 0
				}
				remaining := 2*time.Second - c.Now().Sub(since)
				return excerpt, .25 * min(1, max(0, float32(remaining)/float32(time.Second)))
			}
			draw()
			fade := ui.OnFrame(func(ui.Frame) bool {
				elapsed := c.Now().Sub(since)
				if elapsed >= time.Second {
					flash.Notify()
				}
				return elapsed < 2*time.Second
			})
			fade.Stop()
			// 2. 排版后将摘录坐标换算到列表行，滚动原文并淡出高亮。
			ui.Watch(func() *defs.ReferenceContent {
				if ref := tab.replyJump.Get(); ref != nil && ref.Source.ItemID == itemID {
					return ref
				}
				return nil
			}, func(ref, _ *defs.ReferenceContent) {
				if ref == nil {
					return
				}
				revealed := false
				ui.OnFrame(func(ui.Frame) bool {
					if tab.replyJump.Peek() != ref {
						return false
					}
					if !tab.replyLocated || findExcerpt == nil || view.Bounds().W == 0 {
						return true
					}
					rect, ok := findExcerpt(ref.Excerpt)
					if !ok {
						tab.replyLocated = false
						tab.replyJump.Set(nil)
						return false
					}
					if !revealed {
						tab.messageList.Reveal(reply.row.Index(), view.Bounds().Y-reply.row.Element().Bounds().Y+rect.Y, rect.H)
						revealed = true
						return true
					}
					tab.replyLocated = false
					tab.replyJump.Set(nil)
					since = c.Now()
					excerpt = ref.Excerpt
					flash.Notify()
					fade.Start()
					return false
				})
			})
		})
		selection := func() ([]referenceRange, ui.SelectionGeometry, ui.Rect) {
			var ranges []referenceRange
			for _, sel := range body.SelectedTexts() {
				if sel.End > sel.Start {
					ranges = append(ranges, referenceRange{paragraph: sel.Element.ID(), start: sel.Start, end: sel.End})
				}
			}
			return ranges, body.SelectionGeometry(), tab.messageViewport
		}
		capture := func() []*defs.ReferenceContent {
			var excerpts []string
			for _, s := range body.SelectedTexts() {
				if s.End > s.Start {
					excerpts = append(excerpts, string([]rune(s.Text)[s.Start:s.End]))
				}
			}
			return []*defs.ReferenceContent{{Source: defs.ReferenceSource{Kind: "reply", ConversationID: tab.workspace.record.ID, SessionID: tab.sessionID, ItemID: itemID}, Excerpt: strings.Join(excerpts, "\n\n")}}
		}
		begin := kit.SelectionAction[referenceRange](body, kit.SelectionActionOpt[referenceRange]{
			Selection: selection,
			Icon:      kit.IconQuote,
			Label:     d.t("reference.add"),
			OnActivate: func(origin ui.Point, button ui.Rect) {
				if !d.isTouchPlatform() {
					button = ui.Rect{X: origin.X, Y: origin.Y}
					if selected := body.SelectedTexts(); len(selected) != 0 {
						button = selected[0].Element.Bounds()
					}
				}
				reply.openComment(button, capture())
			},
		})
		ui.DynamicOn(func() bool { return len(body.SelectedTexts()) > 0 }, func(hasSelection bool) {
			if !hasSelection {
				return
			}
			entries := []kit.MenuItem{{Title: d.t("reference.add"), OnSelect: begin}}
			for _, view := range tab.items {
				if view.Item.ID == itemID {
					entries = append(entries, d.messageMenuItems(tab, func() viewItem { return view })...)
					break
				}
			}
			d.handleMenuClosed(tab, kit.ContextMenu(body, entries))
		})
	}
}

// markdownView 将消息内容与桌面共享图片资源交给原生内容组件。
func (d *Desktop) markdownView(tab *sessionTab, itemID defs.ItemID, text string, streaming bool) {
	kit.Markdown(text, d.messageMarkdownOptions(tab, itemID, streaming))
}

func (d *Desktop) messageMarkdownOptions(tab *sessionTab, itemID defs.ItemID, streaming bool) kit.MarkdownOpt {
	// 1. 用图片在正文中的位置区分同一地址的多次引用。
	c := ui.Current()
	return kit.MarkdownOpt{OnLink: func(address string) {
		tab.processDetailsOpen.Set(false)
		if !isWebLink(address) {
			if ui.SafeToOpen(address) {
				c.OpenURL(address)
			}
			return
		}
		if c.Modifiers()&ui.Alt == 0 {
			switch d.preferences.LinkOpenBehavior {
			case "system":
				c.OpenURL(address)
				return
			case "workspace":
				d.openWorkspaceLink(tab.workspace, address)
				return
			}
		}
		d.linkPicker.Set(&conversationLink{workspace: tab.workspace, address: address, at: d.linkPosition})
	}, LinkMenu: func(m *ui.Menu, address string) {
		if !isWebLink(address) {
			return
		}
		executor, _ := tab.workspace.getBrowserLinkTarget()
		m.Item(d.t("links.openWorkspace")).Disabled(executor == "").OnClick(func() { d.openWorkspaceLink(tab.workspace, address) })
		m.Item(d.t("links.openSystem")).OnClick(func() { c.OpenURL(address) })
		m.Item(d.t("links.copy")).OnClick(func() { c.WriteClipboard(address) })
	}, Streaming: streaming, ShareSelection: true, Image: func(url string) kit.ImageResource {
		return d.getImageResource(tab, url, "")
	}, ImageMounted: func(url, alt string, offset int, image ui.Element) {
		d.registerImagePreviewAnchor(tab, conversationImage{itemID: itemID, source: url, alt: alt, offset: offset}, image, false)
	}, OnImage: func(url, alt string, offset int, image ui.Element) {
		if d.getImageResource(tab, url, alt).Source != nil {
			d.openImagePreview(tab, conversationImage{itemID: itemID, source: url, alt: alt, offset: offset}, itemID != "", image)
		}
	}}
}

// isWebLink 链接是否为允许在浏览器中打开的网页地址？
func isWebLink(address string) bool {
	// 1. 保留原生外链安全检查，排除相对路径、邮件和应用内路由。
	dest, err := url.Parse(address)
	return err == nil && ui.SafeToOpen(address) && dest.Hostname() != "" && (dest.Scheme == "http" || dest.Scheme == "https")
}

// linkPickerView 在点击位置显示一次性打开选择，勾选时保存为默认方式。
func (d *Desktop) linkPickerView() {
	// 1. 每次点击用窗口坐标打开面板，并重置「记住选择」。
	c := ui.Current()
	t := kit.GetTheme()
	open, remember := ui.NewSignal(false), ui.NewSignal(false)
	anchor := ui.NewSignal(ui.Rect{})
	ui.Watch(d.linkPicker.Get, func(link, _ *conversationLink) {
		if link != nil {
			anchor.Set(ui.Rect{X: link.at.X, Y: link.at.Y, W: t.Space(1) / 4, H: t.Space(5)})
			remember.Set(false)
			open.Set(true)
		}
	})
	ui.Watch(open.Get, func(show, wasOpen bool) {
		if !show && wasOpen {
			d.linkPicker.Set(nil)
		}
	})
	// 2. 仅选择打开方式时关闭面板，再使用该链接的来源打开网页。
	kit.AdaptivePopover(open, kit.AdaptivePopoverOpt{Title: d.t("links.behavior"), AnchorRect: anchor.Get}, func(sheet bool, panel ui.Element, highlight *ui.Signal[ui.Element]) {
		if !sheet {
			panel.Style(style.Width(t.Space(74)), style.MaxWidth(style.Percent(95)))
		}
		separator := func() { kit.MenuSeparator() }
		if sheet {
			separator = kit.SheetSeparator
		}
		// 面板离场时仍显示最后一次点击的地址。
		var panelLink *conversationLink
		ui.DynamicOn(func() *conversationLink {
			if link := d.linkPicker.Get(); link != nil {
				panelLink = link
			}
			return panelLink
		}, func(link *conversationLink) {
			kit.StyleSelectOption(ui.Row(), false, func() {
				t.TextRole(ui.Text(link.address), kit.TextToken).Style(style.TextColor(t.Colors.TextSecondary), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0), style.Shrink(1))
			})
			separator()
			choose := func(behavior string) {
				open.Set(false)
				if remember.Peek() {
					d.preferences.LinkOpenBehavior = behavior
					d.savePreferencesWithToast()
				}
				if behavior == "system" {
					c.OpenURL(link.address)
					return
				}
				d.openWorkspaceLink(link.workspace, link.address)
			}
			executor, _ := link.workspace.getBrowserLinkTarget()
			kit.ListRow(kit.ListRowOpt{PopoverHighlight: highlight, Icon: kit.IconGlobe, Title: d.t("links.openWorkspace"), Disabled: executor == ""}).OnClick(func() { choose("workspace") })
			kit.ListRow(kit.ListRowOpt{PopoverHighlight: highlight, Icon: kit.IconArrowUpRight, Title: d.t("links.openSystem")}).OnClick(func() { choose("system") })
			separator()
			if sheet {
				kit.SheetCheckbox(remember, d.t("links.remember"))
			} else {
				kit.Checkbox(remember, d.t("links.remember"), highlight)
			}
		})
	})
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
		d.loadImage(key, resource)
	}
	resource.changed.Get()
	image := kit.ImageResource{Source: resource.Source, Alt: alt, Loading: resource.Loading}
	if resource.Err != nil {
		image.Error = d.getImageErrorMessage(resource.Err)
		if !errors.Is(resource.Err, errInvalidImageDataURL) && !errors.Is(resource.Err, errImageFileTooLarge) && !errors.Is(resource.Err, errUnsupportedImageFile) && !strings.HasPrefix(key.url, "data:") {
			image.Retry = func() {
				d.loadImage(key, resource)
				resource.changed.Notify()
			}
		}
	}
	return image
}

// messageImageStrip 将助手附图和工具结果排成一行，点击缩略图打开会话预览。
func (d *Desktop) messageImageStrip(tab *sessionTab, images func() []*defs.ImageContent) {
	// 1. 图片增删时保留横向滚动位置。
	photos := ui.NewMemoFunc(images, slices.Equal[[]*defs.ImageContent])
	ui.Show(func() bool { return len(photos.Get()) > 0 }, func() {
		strip := ui.ScrollView().Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.MinWidth(0), style.Width(style.Fill))
		strip.Children(func() {
			ui.Row().Style(style.Align(style.Start), style.Gap(kit.GetTheme().Space(2))).Children(func() {
				ui.For(photos.Get, func(image *defs.ImageContent) *defs.ImageContent { return image }, func(image *defs.ImageContent) {
					if image == nil || image.DataURL == "" {
						return
					}
					// 2. 每张图独立从加载提示切换为缩略图或错误提示。
					ui.Dynamic(func() {
						resource := d.getImageResource(tab, image.DataURL, image.Alt)
						preview := kit.MessageImage(resource, strip)
						if resource.Source != nil {
							photo := conversationImage{attachment: image, source: image.DataURL, alt: image.Alt}
							d.registerImagePreviewAnchor(tab, photo, preview, false)
							preview.OnClick(func() {
								d.openImagePreview(tab, photo, true, preview)
							})
						}
					})
				})
			})
		})
	})
}

// loadImage 在可取消任务中读取图片并解码成窗口资源。
func (d *Desktop) loadImage(key imageResourceKey, resource *imageResource) {
	// 1. 文件读取使用来源服务器的客户端，不从桌面进程读取路径。
	if resource.Loading {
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
			resource.changed.Notify()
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
func (d *Desktop) outputView(title, copyLabel, text string, embedded bool) {
	// 1. 每个输出块只保存自己的原生滚动状态。
	root := ui.Column()
	root.Children(func() {
		kit.ANSIOutput(text, kit.ANSIOutputOpt{Title: title, CopyLabel: copyLabel, Plain: true, Embedded: embedded, MaxHeight: 320})
	})
}

// jsonView 将原文或原业务值交给共享阅读器，并保存全局换行偏好。
func (d *Desktop) jsonView(key any, label string, value any, opt kit.JSONOpt) {
	opt.Title, opt.CopyLabel, opt.Wrap = label, d.t("copy.json"), d.preferences.JSONWrap
	opt.OnWrapChange = func(wrap bool) {
		d.preferences.JSONWrap = wrap
		if err := d.savePreferences(); err != nil {
			d.showFailure(err)
		}
	}
	if source, ok := value.(func() string); ok {
		kit.JSONView(source, opt).Key(key)
		return
	}
	if raw, ok := value.(json.RawMessage); ok {
		source := string(raw)
		if raw == nil {
			source = "null"
		}
		kit.JSONView(source, opt).Key(key)
		return
	}
	root := ui.Column().Key(key).Style(style.MinWidth(0))
	if opt.HeightMode == kit.JSONFill {
		root.Style(style.Grow(1)).Style(style.MinHeight(0))
	}
	data, err := marshalJSONView(value)
	if err != nil {
		root.Children(func() { kit.FieldMessage(kit.MessageError, err.Error()) })
		return
	}
	root.Children(func() { kit.JSONView(string(data), opt) })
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
				tab.refreshTrajectoryTail(i)
			}
			return
		}
	}
	tab.items = append(tab.items, viewItem{Item: &defs.Item{ID: defs.ItemID("hook-" + string(event.Run.ID)), TurnID: event.TurnID, Kind: defs.ItemHookRun, HookRun: event.Run.Clone()}})
	if tr := tab.trajectory; tr != nil && tab.displayedHistory == nil {
		i := len(tab.items) - 1
		tr.appendItems(tab.items[i:], i)
	}
}

// equalMessageRow 用已保存条目的身份和流式追加版本隔离无关更新。
func equalMessageRow(a, b messageRow) bool {
	return a.Key == b.Key && a.Index == b.Index && a.role == b.role && a.turn == b.turn && a.view == b.view && a.result == b.result && a.running == b.running && a.processContinuing == b.processContinuing && a.tailStatus == b.tailStatus && a.status == b.status && a.showRetry == b.showRetry && slices.Equal(a.members, b.members) && slices.Equal(a.memberResults, b.memberResults) && slices.Equal(a.ProcessGroupIndexes, b.ProcessGroupIndexes) && slices.Equal(a.MergedErrors, b.MergedErrors)
}
