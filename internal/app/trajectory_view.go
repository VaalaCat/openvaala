package app

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"

	kit "github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/storage"
)

type trajectoryReading struct {
	axis          trajectoryAxisReading
	clocks        trajectoryClocks
	query         ui.Signal[string]
	folds         ui.Signal[[3]bool]
	measure       ui.Signal[trajectoryAxisMeasure]
	selected      ui.Signal[trajectorySelection]
	detail        ui.Signal[trajectoryDetailSelection]
	recentDetails []string
	detailsOpen   ui.Signal[bool]
	expanded      map[string]bool
	anchor        string
	atEnd         bool
	scroll        *ui.ScrollState
}
type trajectorySelection struct {
	item    defs.ItemID
	request bool
}

type trajectoryListRow struct {
	key    string
	row    *trajectoryRow
	turn   *trajectoryTurn
	stats  [4]int
	folded []*trajectoryRow
}

// showTrajectory 将当前会话切到轨迹；手机关闭已经打开的右抽屉。
func (d *Desktop) showTrajectory(tab *sessionTab) {
	tab.trajectoryMode.Set(true)
	d.closeTrajectoryRightDrawer()
}

func (d *Desktop) trajectoryView(tab *sessionTab, composerInset func() float32) {
	reading := &tab.trajectoryReading
	tr := &trajectory{now: ui.Current().Now, runningTurn: tab.getRunningTurnID()}
	tab.trajectory = tr
	tab.rebuildTrajectory()
	ui.OnCleanup(func() {
		if tab.trajectory == tr {
			tab.trajectory = nil
		}
	})
	ui.Effect(func() {
		if !reading.detailsOpen.Get() {
			return
		}
		tr.changed.Get()
		picked := reading.selected.Get()
		if row := tr.byItem[picked.item]; row != nil {
			reading.detail.Set(trajectoryDetailSelection{row, picked.request})
		} else {
			reading.detailsOpen.Set(false)
			reading.selected.Set(trajectorySelection{})
		}
	})
	if reading.expanded == nil {
		reading.expanded = make(map[string]bool)
	}
	query := ui.NewMemo(func() string { return strings.ToLower(strings.TrimSpace(reading.query.Get())) })
	var matches map[*trajectoryRow]bool
	matchesRow := func(r *trajectoryRow, q string) bool {
		n, x, y := d.getTrajectoryListText(tab, r)
		return strings.Contains(strings.ToLower(string(r.kind)+" "+n+" "+x+" "+y), q)
	}
	tr.rowUpdated = func(r *trajectoryRow) {
		if q := query.Peek(); q != "" && matches != nil {
			if hit := matchesRow(r, q); matches[r] != hit {
				matches[r] = hit
				tr.changed.Notify()
			}
		}
	}
	var lastQuery string
	var index map[string]int
	touch := d.isTouchPlatform()
	showHistoryRow := ui.NewMemo(func() bool {
		tab.itemsChanged.Get()
		return tab.itemCursor != 0 && (!touch || tab.historyError != nil)
	})
	numbered := ui.NewMemoFunc(func() map[defs.TurnID]int {
		tab.trajectoryTurnsChanged.Get()
		if tab.turnIDs == nil || tab.turnCursor.ID != "" {
			return nil
		}
		m := make(map[defs.TurnID]int, len(tab.turnIDs))
		for i, id := range tab.turnIDs {
			m[id] = len(tab.turnIDs) - i
		}
		return m
	}, nil)
	// 加载编号不阻塞列表；失败后只从重试入口继续。
	ui.Effect(func() {
		tab.trajectoryTurnsChanged.Get()
		tab.readErrorsChanged.Get()
		ready := tab.readingReady && (tab.turnIDs == nil || tab.turnCursor.ID != "") && !tab.turnsLoading && tab.turnListError == nil
		if ready {
			ui.Untrack(func() struct{} { d.loadTurns(tab); return struct{}{} })
		}
	})
	var previousRows []trajectoryListRow
	var previousHistoryRow bool
	var previousAxisGeneration uint64
	rows := ui.NewMemoFunc(func() []trajectoryListRow {
		tr.changed.Get()
		q := query.Get()
		if q != lastQuery {
			matches = nil
			lastQuery = q
		}
		history := showHistoryRow.Get()
		folds := reading.folds.Get()
		if q == "" && folds == ([3]bool{}) {
			offset := boolInt(history)
			start := 0
			if previousRows != nil && history == previousHistoryRow && previousAxisGeneration == tr.axisGeneration {
				start = min(len(previousRows)-offset, len(tr.rows))
				for start > 0 && previousRows[start-1+offset].row != tr.rows[start-1] {
					start--
				}
			} else {
				previousRows = make([]trajectoryListRow, offset, len(tr.rows)+offset)
				if history {
					previousRows[0] = trajectoryListRow{key: "history"}
				}
				index = make(map[string]int, len(tr.rows)+offset)
			}
			for _, entry := range previousRows[start+offset:] {
				delete(index, entry.key)
			}
			previousRows = previousRows[:start+offset]
			for _, row := range tr.rows[start:] {
				key := string(row.item.ID)
				index[key] = len(previousRows)
				previousRows = append(previousRows, trajectoryListRow{key: key, row: row, turn: row.turn})
			}
			if history {
				index["history"] = 0
			}
			previousHistoryRow, previousAxisGeneration = history, tr.axisGeneration
			return previousRows
		}
		previousRows = nil
		out := make([]trajectoryListRow, 0, len(tr.rows)+1)
		if history {
			out = append(out, trajectoryListRow{key: "history"})
		}
		if q != "" {
			oldMatches := matches
			matches = make(map[*trajectoryRow]bool, len(tr.rows))
			for _, r := range tr.rows {
				ok, seen := oldMatches[r]
				if !seen {
					ok = matchesRow(r, q)

				}
				matches[r] = ok
				if ok {
					out = append(out, trajectoryListRow{key: string(r.item.ID), row: r, turn: tr.turns[r.item.TurnID]})
				}
			}
		} else {
			out = append(out, tr.getListRows(reading)...)
		}
		index = make(map[string]int, len(out))
		for i, r := range out {
			index[r.key] = i
		}
		return out
	}, nil)
	kit.TrajectoryToolbar(kit.TrajectoryToolbarOpt{
		Back: d.t("trajectory.back"), Search: d.t("trajectory.search"), SearchQuery: &reading.query,
		SearchCount: func() string {
			if query.Get() == "" {
				return ""
			}
			return fmt.Sprintf(d.t("trajectory.matches"), max(0, len(rows.Get())-boolInt(showHistoryRow.Get())))
		},
		MeasureLabel: d.t("trajectory.measure"), Measure: func() string { return cmp.Or(string(reading.measure.Get()), "Duration") },
		SetMeasure: func(value string) {
			if value == "Duration" {
				value = ""
			}
			reading.measure.Set(trajectoryAxisMeasure(value))
		},
		Toggles: [3]string{"Turn", "Reasoning", "Tool"},
		Checked: func(i int) bool { return reading.folds.Get()[i] },
		OnToggle: func(i int) {
			v := reading.folds.Peek()
			v[i] = !v[i]
			clear(reading.expanded)
			reading.folds.Set(v)
		},
		OnBack: func() { reading.detailsOpen.Set(false); tab.trajectoryMode.Set(false) },
	})
	d.trajectoryTimeline(tab, tr, query.Get, func(row *trajectoryRow, q string) bool {
		if ok, seen := matches[row]; seen {
			return ok
		}
		return matchesRow(row, q)
	}, numbered.Get, rows.Get, func(id defs.ItemID, details bool) { d.selectTrajectoryRow(tab, id, details) })
	var list *ui.ListElement[trajectoryListRow, string]
	detailWidth := ui.NewSignal(d.preferences.TrajectoryDetailWidth)
	kit.TrajectoryDetailsLayout(reading.detailsOpen.Get, detailWidth, composerInset, func() {
		region := ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Gap(0), s.MinWidth(0), s.Background(kit.GetTheme().Colors.Canvas))
		d.preferences.Workspace.TrackSideSheetSwipe(region)
		width := region.Size()
		t := kit.GetTheme()
		selectRow := func(id defs.ItemID, details bool) { d.selectTrajectoryRow(tab, id, details) }
		tr.focus = func(id defs.ItemID) {
			if list == nil {
				return
			}
			rows.Peek()
			if i, ok := index[string(id)]; ok {
				if tr.stopListFollow != nil {
					tr.stopListFollow()
				}
				list.ScrollTo(i, s.Center, *t.Motion.Scroll)
				tr.axisFollow(id, false)
			}
		}
		region.Children(func() {
			ui.Show(func() bool {
				tab.itemsChanged.Get()
				return tab.itemLocation.Get().item != "" && tab.historyError != nil
			}, func() { d.historyStatusView(tab, true) })
			ui.DynamicOn(func() string {
				tab.readErrorsChanged.Get()
				if tab.turnListError != nil {
					return tab.turnListError.Error()
				}
				return ""
			}, func(err string) {
				if err != "" {
					kit.LoadingState(err, kit.LoadingStateOpt{Inline: true, RetryLabel: d.t("retry"), OnRetry: func() { d.loadTurns(tab) }})
				}
			})
			kit.TrajectoryColumns(func() float32 { return width.Get().Width }, [4]string{d.t("input"), d.t("trajectory.cache.short"), d.t("output"), d.t("trajectory.duration")})
			// 圆点与列表共用视口原点，不包含表头。
			viewport := ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Gap(0))
			viewport.Children(func() {
				ui.Show(func() bool { return query.Get() != "" && len(rows.Get()) == boolInt(showHistoryRow.Get()) }, func() { kit.EmptyState(d.t("trajectory.no.matches"), d.t("trajectory.loaded.only")) })
				scroll := ui.NewScrollState()
				if reading.scroll != nil {
					scroll = reading.scroll
				}
				loadingEarlier := func() bool { tab.itemsChanged.Get(); return tab.historyLoading }
				list = ui.List(rows, func(r trajectoryListRow) string { return r.key }, func(item trajectoryListRow, row ui.ListRow) {
					if item.key == "history" {
						kit.TrajectoryStep(func() float32 { return width.Get().Width }, kit.TrajectoryStepOpt{Text: func() string {
							tab.itemsChanged.Get()
							if tab.historyLoading {
								return d.t("loading")
							}
							if tab.historyError != nil {
								return fmt.Sprintf("%s: %s", d.t("retry"), tab.historyError.Error())
							}
							return d.t("trajectory.earlier")
						}, Loading: loadingEarlier, OnClick: func() { d.loadHistory(tab) }})
						return
					}
					d.trajectoryListStep(tab, item, reading, query.Get, numbered.Get, func() float32 { return width.Get().Width }, func() bool {
						y := float32(row.Index())*t.TrajectoryRowHeight() - scroll.Y()
						return y < list.Size().Get().Height && y+t.TrajectoryRowHeight() > 0
					}, func() {
						if item.row == nil {
							list.HoldPlace()
							reading.expanded[item.key] = true
							tr.changed.Notify()
							return
						}

						selectRow(item.row.item.ID, true)
					})
				}).RowHeight(t.TrajectoryRowHeight()).Overscan(4).FollowEnd()
				list.RowStyle(s.Of(s.Padding(0), s.Gap(0))).Style(s.Grow(1), s.MinHeight(0), s.Radius(0), s.Gap(0), s.PaddingBottom(func() float32 {
					if composerInset == nil {
						return 0
					}
					return composerInset()
				}))
				list.TrackScroll(scroll)
				var userScroll bool
				tr.stopListFollow = func() { userScroll = false }
				list.Element.OnScroll(func(e ui.ScrollEvent) bool {
					moved := list.ScrollBy(e.DY)
					userScroll = userScroll || moved
					return moved
				}).OnTouch(func(touch ui.Touch) {
					if touch.Phase == ui.TouchMoved && math.Abs(float64(touch.Y-touch.StartY)) > math.Abs(float64(touch.X-touch.StartX)) {
						userScroll = true
					}
				})
				// 桌面首行是补页入口，单独保留第一条记录的位置；触控列表按记录键保留位置。
				if !touch {
					var firstRecord string
					var firstRecordIndex int
					ui.AfterFrame(func() {
						values := rows.Peek()
						first, last := list.Visible()
						firstRecord = ""
						if first < last && first < len(values) && values[first].key == "history" {
							first++
						}
						if first >= 0 && first < last && first < len(values) {
							firstRecord, firstRecordIndex = values[first].key, first
						}
					})
					ui.Watch(func() storage.Ordinal {
						tab.itemsChanged.Get()
						return tab.itemCursor
					}, func(_ storage.Ordinal, previous storage.Ordinal) {
						if previous == 0 || firstRecord == "" {
							return
						}
						rows.Peek()
						if i, ok := index[firstRecord]; ok && i > firstRecordIndex {
							userScroll = false
							list.HoldPlace()
							scroll.ScrollTo(0, scroll.Y()+float32(i-firstRecordIndex)*t.TrajectoryRowHeight())
						}
					})
				} else {
					// 下拉失败时，露出插到原首条记录上方的重试行。
					ui.Watch(showHistoryRow.Get, func(show, _ bool) {
						if show && scroll.Y() <= 0 {
							list.ScrollTo(0, s.Start)
						}
					})
				}
				// TrackScroll 在 AfterFrame 之后写入实际呈现的滚动位置。
				ui.Watch(func() [2]float32 { return [2]float32{scroll.Y(), scroll.MaxY()} }, func(position, previous [2]float32) {
					if userScroll && position[0] != previous[0] && (position[1] == previous[1] || position[0] == 0) {
						tr.axisFollowList(float64(position[0]), float64(position[1]), float64(list.Size().Get().Height))
					}
				})
				list.Focusable()
				rows.Peek()
				if i, ok := index[reading.anchor]; ok && !reading.atEnd {
					list.RestoreScrollAt(i, scroll)
				} else {
					list.ScrollToEnd()
				}
				list.OnKey(func(e ui.KeyEvent) bool {
					if e.Mods != 0 {
						return false
					}
					switch e.Key {
					case ui.KeyEscape:
						if reading.query.Peek() != "" {
							reading.query.Set("")
						} else if reading.detailsOpen.Peek() {
							reading.detailsOpen.Set(false)
						} else if !tr.axisClear() {
							reading.selected.Set(trajectorySelection{})
						}
						return true
					case ui.KeyEnter:
						if selected := reading.selected.Peek(); selected.item != "" {
							d.showTrajectoryDetails(tab, reading.selected.Peek())
							return true
						}
					case ui.KeyUp, ui.KeyDown:
						entries := rows.Peek()
						i, ok := index[string(reading.selected.Peek().item)]
						dir := 1
						if e.Key == ui.KeyUp {
							dir = -1
						}
						if !ok {
							i, _ = list.Visible()
							i -= dir
						}
						for i += dir; i >= 0 && i < len(entries); i += dir {
							if row := entries[i].row; row != nil {
								selectRow(row.item.ID, false)
								break
							}
						}
						return true
					}
					return false
				})
				kit.TrajectoryListEarlier(viewport, list, scroll, func() bool {
					tab.itemsChanged.Get()
					return tab.itemCursor != 0 && tab.readingReady && !tab.historySyncing && tab.historyError == nil
				}, loadingEarlier, func() { d.loadHistory(tab) })
				ui.OnCleanup(func() {
					values := rows.Peek()
					first, last := list.Visible()
					if first >= 0 && first < last && first < len(values) {
						reading.anchor = values[first].key
					}
					reading.atEnd, reading.scroll = ui.Untrack(list.AtEnd), scroll
				})
				ui.Effect(func() {
					loc := tab.itemLocation.Get()
					if loc == (sessionItemLocation{}) {
						return
					}
					tr.changed.Get()
					tab.itemsChanged.Get()
					items := tab.items
					if tab.displayedHistory != nil {
						items = tab.displayedHistory
					}
					row, loaded := tr.getLocation(items, loc)
					if row != nil {
						tab.itemLocation.Set(sessionItemLocation{})
						d.selectTrajectoryRow(tab, row.item.ID, false)
					} else if loaded || tab.readingReady && !tab.historyLoading && tab.itemCursor == 0 {
						tab.itemLocation.Set(sessionItemLocation{})
					} else if !tab.historyLoading && tab.historyError == nil && tab.itemCursor != 0 {
						d.loadHistory(tab)
					}
				})
				kit.JumpToLatest(func() bool { return scroll.MaxY() <= 0 || list.AtEnd() }, composerInset, func() { tr.stopListFollow(); list.ScrollToEnd(*t.Motion.Scroll); tr.axisFollow("", true) })
			})
		})
	}, func() { d.trajectoryDetails(tab) }, func(w float32) {
		if w > 0 && w != d.preferences.TrajectoryDetailWidth {
			d.preferences.TrajectoryDetailWidth = w
			d.queueLayoutSave()
		}
	})
}

// getLocation 优先读原记录，再找同请求或本轮首行；只有未加载记录才翻页。
func (tr *trajectory) getLocation(items []viewItem, target sessionItemLocation) (*trajectoryRow, bool) {
	if row := tr.byItem[target.item]; row != nil {
		return row, true
	}
	i := slices.IndexFunc(items, func(view viewItem) bool { return view.Item.ID == target.item })
	if i < 0 {
		return nil, false
	}
	item := items[i].Item
	call := item.ModelCallID
	if item.ModelCallUsage != nil {
		call = item.ModelCallUsage.ModelCallID
	}
	if request := tr.requests[call]; request != nil {
		return request.first, true
	}
	if turn := tr.turns[item.TurnID]; turn != nil {
		return tr.rows[turn.firstRow], true
	}
	return nil, true
}

func (tr *trajectory) getListRows(reading *trajectoryReading) []trajectoryListRow {
	folds := reading.folds.Get()
	out := make([]trajectoryListRow, 0, len(tr.rows))
	for j, turn := range tr.order {
		end := len(tr.rows)
		if j+1 < len(tr.order) {
			end = tr.order[j+1].firstRow
		}
		entries := tr.rows[turn.firstRow:end]
		add := func(r *trajectoryRow) {
			out = append(out, trajectoryListRow{key: string(r.item.ID), row: r, turn: turn})
		}
		key := "turn:" + string(turn.id)
		if folds[0] && len(entries) > 1 && !reading.expanded[key] {
			add(entries[0])
			reasoning := 0
			for _, r := range entries {
				if r.kind == trajectoryReasoning {
					reasoning++
				}
			}
			out = append(out, trajectoryListRow{key: key, turn: turn, stats: [4]int{turn.requests, reasoning, turn.tools, turn.failed}, folded: entries[1:]})
			continue
		}
		fold := func(row *trajectoryRow) bool {
			return row.kind == trajectoryReasoning && folds[1] || row.kind == trajectoryTool && folds[2]
		}
		for i := 0; i < len(entries); {
			row := entries[i]
			if !fold(row) {
				add(row)
				i++
				continue
			}
			start := i
			key = "fold:" + string(row.item.ID)
			var stats [4]int
			for i < len(entries) && fold(entries[i]) {
				r := entries[i]
				if r.kind == trajectoryTool {
					stats[2]++
				} else {
					stats[1]++
				}
				if r.failed {
					stats[3]++
				}
				i++
			}
			if reading.expanded[key] {
				for _, r := range entries[start:i] {
					add(r)
				}
			} else {
				out = append(out, trajectoryListRow{key: key, turn: turn, stats: stats, folded: entries[start:i]})
			}
		}
	}
	return out
}

func (d *Desktop) trajectoryListStep(tab *sessionTab, item trajectoryListRow, reading *trajectoryReading, query func() string, numbered func() map[defs.TurnID]int, width func() float32, visible func() bool, onClick func()) {
	opt := kit.TrajectoryStepOpt{OnClick: onClick}
	if r := item.row; r != nil {
		opt.Kind = kit.TrajectoryKind(r.kind)
		opt.Failed = r.failed && r.item.Kind != defs.ItemTurnInterrupted
		opt.TurnStart = tab.trajectory.rows[item.turn.firstRow] == r
		opt.RequestStart = r.request != nil && r.request.first == r
		if opt.RequestStart {
			q := r.request
			opt.Request = &kit.TrajectoryRequestMark{Label: fmt.Sprintf(d.t("trajectory.request"), q.number), Failed: q.failed, Selected: func() bool {
				return reading.selected.Get() == (trajectorySelection{r.item.ID, true})
			}, Select: func() {
				reading.selected.Set(trajectorySelection{r.item.ID, true})
				tab.trajectory.axisFollow(r.item.ID, false)
				d.showTrajectoryDetails(tab, reading.selected.Peek())
			}}
		}
		if opt.TurnStart {
			opt.Leading = func() string {
				n := numbered()[item.turn.id]
				if n == 0 {
					return "Turn"
				}
				if kit.IsTrajectoryCompact(width()) {
					return fmt.Sprintf("#%d", n)
				}
				return fmt.Sprintf("Turn %d", n)
			}
		}
		opt.Text = func() string {
			r.changed.Get()
			n, x, y := d.getTrajectoryListText(tab, r)
			if r.item.ToolCall != nil {
				return trajectoryExcerpt(x, 320)
			}
			text := strings.TrimSpace(n + " " + x)
			if y != "" && !kit.IsTrajectoryCompact(width()) && !(r.kind == trajectoryTool && isTrajectoryTerminalReference(y)) {
				text += " → " + y
			}
			return trajectoryExcerpt(text, 320)
		}
		if r.item.ToolCall != nil {
			opt.ToolName = func() string { r.changed.Get(); return r.item.ToolCall.Name }
			opt.ToolResult = func() string {
				r.changed.Get()
				_, _, result := d.getTrajectoryListText(tab, r)
				if isTrajectoryTerminalReference(result) {
					return ""
				}
				return trajectoryExcerpt(result, 320)
			}
		}
		opt.Query = query
		opt.Dimmed = func() bool { return tab.trajectory.axisDimmed(r) }
		opt.OnHover = func(hover bool) {
			id := defs.ItemID("")
			if hover {
				id = r.item.ID
			}
			tab.trajectory.axisHovered.Set(id)
		}
		opt.Selected = func() bool { s := reading.selected.Get(); return s.item == r.item.ID && !s.request }
		opt.TurnSelected = func() bool {
			s := reading.selected.Get()
			chosen := tab.trajectory.byItem[s.item]
			return chosen != nil && chosen.item.TurnID == item.turn.id
		}
		opt.Running = func() bool { tab.activeTurnChanged.Get(); return isTrajectoryRowRunning(tab, r) && visible() }
		opt.Duration = func() string {
			v := ""
			start, end := r.start, r.getEnd()
			if item.turn.firstUser == r {
				tab.activeTurnChanged.Get()
				start, end = item.turn.start, item.turn.end
				if d.isProcessTurnRunning(tab, item.turn.id) {
					end = 0
				}
			}
			if start != 0 && end != 0 && (end > start || r.kind == trajectoryTool) {
				v = formatTrajectoryDuration(end - start)
			}
			if opt.Failed {
				return formatTrajectoryStatusDuration(d.t("trajectory.failed"), v)
			}
			if r.kind == trajectoryTool && (isToolResultInterrupted(r.item.ToolResult) || r.result != nil && isToolResultInterrupted(r.result.ToolResult)) {
				return formatTrajectoryStatusDuration(d.t("process.interrupted"), v)
			}
			return v
		}
		if req := r.request; req != nil && req.first == r {
			opt.Tokens = func() [3]string {
				if !req.reported {
					return [3]string{}
				}
				return [3]string{tokenNumber(req.usage.Input), formatTrajectoryCache(req.usage), tokenNumber(req.usage.Output)}
			}
		}
	} else {
		opt.Running = func() bool {
			tab.activeTurnChanged.Get()
			return visible() && slices.ContainsFunc(item.folded, func(row *trajectoryRow) bool { return isTrajectoryRowRunning(tab, row) })
		}
		opt.FoldedText = func() (counts, interrupted, failure string) {
			var labels []string
			for i, name := range []string{d.t("trajectory.requests"), "Reasoning", "Tool"} {
				if n := item.stats[i]; n > 0 {
					labels = append(labels, fmt.Sprintf("%s × %d", name, n))
				}
			}
			if item.key == "turn:"+string(item.turn.id) {
				tr := tab.trajectory
				tr.changed.Get()
				if turn := tr.turns[item.turn.id]; turn != nil {
					last := len(tr.rows)
					if next := turn.index + 1; next < len(tr.order) {
						last = tr.order[next].firstRow
					}
					if tr.rows[last-1].item.Kind == defs.ItemTurnInterrupted {
						interrupted = d.t("process.interrupted")
					}
				}
			}
			if n := item.stats[3]; n > 0 {
				failure = fmt.Sprintf("%s × %d", d.t("trajectory.failed"), n)
			}
			return strings.Join(labels, "   "), interrupted, failure
		}
	}
	kit.TrajectoryStep(width, opt)
}

func (d *Desktop) selectTrajectoryRow(tab *sessionTab, id defs.ItemID, openDetails bool) {
	tr := tab.trajectory
	if tr == nil {
		return
	}
	row := tr.byItem[id]
	if row == nil {
		return
	}
	reading := &tab.trajectoryReading
	if q := strings.ToLower(strings.TrimSpace(reading.query.Peek())); q != "" {
		name, summary, result := d.getTrajectoryListText(tab, row)
		if !strings.Contains(strings.ToLower(string(row.kind)+" "+name+" "+summary+" "+result), q) {
			reading.query.Set("")
		}
	}
	folds := reading.folds.Peek()
	turn := tr.turns[row.item.TurnID]
	changed := false
	if folds[0] && !reading.expanded["turn:"+string(turn.id)] {
		reading.expanded["turn:"+string(turn.id)] = true
		changed = true
	}
	fold := func(r *trajectoryRow) bool {
		return folds[1] && r.kind == trajectoryReasoning || folds[2] && r.kind == trajectoryTool
	}
	if fold(row) {
		for i := turn.firstRow; i < len(tr.rows) && tr.rows[i].item.TurnID == turn.id; i++ {
			if tr.rows[i] != row {
				continue
			}
			for i > turn.firstRow && fold(tr.rows[i-1]) {
				i--
			}
			key := "fold:" + string(tr.rows[i].item.ID)
			if !reading.expanded[key] {
				reading.expanded[key] = true
				changed = true
			}
			break
		}
	}
	if changed {
		tr.changed.Notify()
	}
	reading.selected.Set(trajectorySelection{item: row.item.ID})
	if tr.axisDimmed != nil && tr.axisDimmed(row) {
		tr.axisClear()
	}
	if openDetails || reading.detailsOpen.Peek() {
		d.showTrajectoryDetails(tab, reading.selected.Peek())
	}
	w := &d.preferences.Workspace
	if w.IsPanelShown(&w.Right, panelDebug) {
		tab.inspectedItem = string(row.item.ID)
		tab.inspectedJSONTab = 0
		tab.inspectionChanged.Notify()
	}
	if tr.focus != nil {
		tr.focus(row.item.ID)
	}
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func formatTrajectoryCache(usage defs.TokenUsage) string {
	if usage.Input <= 0 {
		return "—"
	}
	return fmt.Sprintf("%.0f%%", float64(usage.CacheRead)*100/float64(usage.Input))
}
