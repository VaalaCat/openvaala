package app

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/pkg/defs"
)

const (
	trajectoryOverview  = "trajectory.overview"
	trajectoryPreview   = "trajectory.preview"
	trajectorySource    = "trajectory.source"
	trajectoryArguments = "trajectory.arguments"
	trajectoryResult    = "result"
	trajectorySchema    = "trajectory.schema"
	trajectoryJSON      = "JSON"
)

type trajectoryDetailSelection struct {
	row     *trajectoryRow
	request bool
}

func (d *Desktop) showTrajectoryDetails(tab *sessionTab, picked trajectorySelection) {
	tr := tab.trajectory
	if tr == nil {
		return
	}
	row := tr.byItem[picked.item]
	if row == nil {
		return
	}
	read := &tab.trajectoryReading
	read.detail.Set(trajectoryDetailSelection{row, picked.request})
	read.detailsOpen.Set(true)
}

func (d *Desktop) trajectoryDetails(tab *sessionTab) {
	rd := &tab.trajectoryReading
	ui.DynamicOn(rd.detail.Get, func(sel trajectoryDetailSelection) {
		row := sel.row
		if row == nil {
			return
		}
		req := row.request
		title, _ := row.getText()
		kind := kit.TrajectoryKind(row.kind)
		ui.DynamicOn(func() int {
			tab.trajectoryTurnsChanged.Get()
			if i := slices.Index(tab.turnIDs, row.item.TurnID); i >= 0 && tab.turnCursor.ID == "" {
				return len(tab.turnIDs) - i
			}
			return 0
		}, func(number int) {
			meta := "Turn"
			if number > 0 {
				meta = fmt.Sprintf("Turn %d", number)
			}
			if req != nil {
				if sel.request {
					title = fmt.Sprintf(d.t("trajectory.request"), req.number)
					kind = ""
				} else {
					meta += "   " + fmt.Sprintf(d.t("trajectory.request"), req.number)
				}
			}
			kit.TrajectoryDetailHeading(kind, title, meta, d.t("trajectory.in.conversation"), d.t("close"), func() {
				rd.detailsOpen.Set(false)
				tab.trajectoryMode.Set(false)
				d.locateSessionItem(tab, row.item.ID)
			}, func() { rd.detailsOpen.Set(false) })
		})
		if row.item.ToolCall != nil && tab.sessionDetails == nil && tab.sessionDetailsError == nil && !tab.sessionDetailsLoading {
			ui.Untrack(func() bool { d.loadContext(tab, true); return true })
		}
		schema := ui.NewMemo(func() *defs.ToolDefinition {
			tab.contextUsageChanged.Get()
			if row.item.ToolCall != nil && tab.sessionDetails != nil {
				for _, tool := range tab.sessionDetails.Tools {
					if tool.Name == row.item.ToolCall.Name {
						return &tool
					}
				}
			}
			return nil
		})
		ui.DynamicOn(func() [2]bool {
			tab.readErrorsChanged.Get()
			return [2]bool{schema.Get() != nil, tab.sessionDetailsError != nil}
		}, func(state [2]bool) {
			pages := []string{trajectoryOverview}
			switch {
			case sel.request:
			case row.item.ToolCall != nil:
				pages = append(pages, trajectoryArguments, trajectoryResult)
				if state[0] || state[1] {
					pages = append(pages, trajectorySchema)
				}
			case row.kind == trajectoryTool:
				pages = append(pages, trajectoryResult)
			case row.kind == trajectoryUser || row.kind == trajectoryAgent || row.kind == trajectoryContext || row.kind == trajectoryReasoning || row.kind == trajectoryAssistant || row.kind == trajectoryCompact:
				pages = append(pages, trajectoryPreview, trajectorySource)
			}
			pages = append(pages, trajectoryJSON)
			initial := 0
			for _, key := range rd.recentDetails {
				if j := slices.Index(pages, key); j >= 0 {
					initial = j
					break
				}
			}
			choice := ui.NewSignal(initial)
			choose := func(key string) {
				if i := slices.Index(pages, key); i >= 0 {
					rd.recentDetails = slices.DeleteFunc(rd.recentDetails, func(v string) bool { return v == key })
					rd.recentDetails = slices.Insert(rd.recentDetails, 0, key)
					choice.Set(i)
				}
			}
			t := kit.GetTheme()
			labels := make([]string, len(pages))
			for i, key := range pages {
				if key == trajectoryJSON {
					labels[i] = key
				} else {
					labels[i] = d.t(key)
				}
			}
			kit.TrajectoryDetailTabs(choice, labels).OnChange(func() { choose(pages[choice.Peek()]) })
			ui.DynamicOn(choice.Get, func(i int) {
				raw := func() string { row.changed.Get(); _, v := row.getText(); return v }
				jsonRaw := func(v any) func() string {
					return func() string { row.changed.Get(); b, _ := marshalJSONView(v); return string(b) }
				}
				drawJSON := func(key, label string, value any, streaming bool) {
					d.jsonView(key, label, value, kit.JSONOpt{HeightMode: kit.JSONFill, Embedded: true, Streaming: streaming})
				}
				switch pages[i] {
				case trajectoryPreview:
					kit.TrajectoryDetailScroll(func() {
						opt := d.messageMarkdownOptions(tab, row.item.ID, row.streaming)
						kit.MarkdownStream(raw, !row.streaming, opt)
					})
				case trajectorySource:
					kit.ANSIOutput(raw, kit.ANSIOutputOpt{Plain: true, Embedded: true, Fill: true, TabSize: 4})
				case trajectoryArguments:
					if c := row.item.ToolCall; c != nil {
						ui.DynamicOn(func() bool { row.changed.Get(); return json.Valid([]byte(c.Arguments)) }, func(valid bool) {
							source := func() string { row.changed.Get(); return c.Arguments }
							drawJSON("trajectory-arguments", "", source, !valid)
						})
					}
				case trajectoryResult:
					kit.TrajectoryDetailScroll(func() {
						if c := row.item.ToolCall; c != nil {
							d.toolResultBody(tab, normalizeToolName(c.Name), func() toolCallRow {
								row.changed.Get()
								var result *defs.ToolResult
								if row.result != nil {
									result = row.result.ToolResult
								}
								return toolCallRow{view: viewItem{Item: row.item, Streaming: row.streaming}, result: result, running: d.isProcessTurnRunning(tab, row.item.TurnID)}
							}, t.Space(80), true, true)
						} else if r := row.item.ToolResult; r != nil {
							d.jsonView("trajectory-result", "", r.Content, kit.JSONOpt{})
						}
					})
				case trajectorySchema:
					if tool := schema.Get(); tool != nil {
						drawJSON("trajectory-schema", tool.Name, tool, false)
					} else if err := tab.sessionDetailsError; err != nil {
						kit.LoadingState(err.Error(), kit.LoadingStateOpt{RetryLabel: d.t("retry"), OnRetry: func() { d.loadContext(tab, true) }})
					}
				case trajectoryJSON:
					if sel.request && req != nil {
						var rows []*defs.Item
						if tr := tab.trajectory; tr != nil {
							for _, r := range tr.rows {
								if r.request == req {
									rows = append(rows, r.item)
								}
							}
						}
						drawJSON("trajectory-request", "", rows, false)
					} else {
						drawJSON("trajectory-json", "", jsonRaw(row.item), false)
					}
				default:
					kit.TrajectoryDetailScroll(func() { d.trajectoryOverview(tab, sel, choose) })
				}
			})
		})
	})
}

func (d *Desktop) trajectoryOverview(tab *sessionTab, sel trajectoryDetailSelection, choose func(string)) {
	row, req := sel.row, sel.row.request
	statusAndTimes := func() (string, int64, int64) {
		tab.activeTurnChanged.Get()
		tab.trajectoryTurnsChanged.Get()
		start, end := row.start, row.getEnd()
		status := "unknown"
		turn := tab.turns[row.item.TurnID]
		if sel.request {
			start, end = req.start, req.getEnd()
			if req.failed {
				status = "trajectory.failed"
			} else if req.streaming {
				status, end = "trajectory.running", 0
			} else if end != 0 {
				status = "trajectory.complete"
			}
		} else if row.kind == trajectoryUser && row.turn.firstUser == row {
			start, end = row.turn.start, row.turn.end
			switch turn.Status {
			case defs.TurnStatusRunning:
				status, end = "trajectory.running", 0
			case defs.TurnStatusCompleted:
				status = "trajectory.complete"
			case defs.TurnStatusFailed:
				status = "trajectory.failed"
			case defs.TurnStatusInterrupted:
				status = "process.interrupted"
			}
		} else {
			switch {
			case row.item.Kind == defs.ItemTurnInterrupted:
				status = "process.interrupted"
			case row.failed:
				status = "trajectory.failed"
			case row.kind == trajectoryTool:
				switch getTrajectoryToolStatus(tab, row) {
				case kit.ActivityRunning:
					status = "trajectory.running"
				case kit.ActivityInterrupted, kit.ActivityStopped, kit.ActivityBlocked:
					status = "process.interrupted"
				default:
					if end != 0 || row.result != nil {
						status = "trajectory.complete"
					}
				}
			case isTrajectoryRowRunning(tab, row):
				status = "trajectory.running"
			case end == 0 && turn.Status == defs.TurnStatusInterrupted:
				status = "process.interrupted"
			case end == 0 && turn.Status == defs.TurnStatusFailed:
				status = "trajectory.failed"
			case row.item.HookRun != nil && row.item.HookRun.Status == defs.HookRunStopped:
				status = "process.interrupted"
			case end != 0:
				status = "trajectory.complete"
			}
		}
		return status, start, end
	}
	ui.Column().Children(func() {
		status := ui.NewMemo(func() string { status, _, _ := statusAndTimes(); return status })
		kit.Facts(kit.Fact{Label: d.t("trajectory.status"), LiveValue: func() string { return d.t(status.Get()) }, Running: func() bool { return status.Get() == "trajectory.running" }})
		ui.Dynamic(func() {
			_, start, end := statusAndTimes()
			turn := tab.turns[row.item.TurnID]
			var facts []kit.Fact
			if start != 0 {
				facts = append(facts, kit.Fact{Label: d.t("trajectory.started"), Value: time.UnixMilli(start).Format("15:04:05")})
			}
			if end > start && start != 0 {
				facts = append(facts, kit.Fact{Label: d.t("trajectory.duration"), Value: formatTrajectoryDuration(end - start)})
			}
			if result := row.result; result != nil && result.ToolResult.Executor != "" {
				facts = append(facts, kit.Fact{Label: d.t("executor"), Value: result.ToolResult.Executor})
			}
			if tr := tab.trajectory; tr != nil && (!sel.request || !req.reported) {
				tr.axisChanged.Get()
				tr.tokensChanged.Get()
				tab.refreshTrajectoryTokens()
				tokens := row.tokens
				if req != nil && (sel.request || row.kind == trajectoryAssistant || row.kind == trajectoryReasoning) {
					tokens = req.tokens
				}
				if label := tokens.label(); label != "" {
					facts = append(facts, kit.Fact{Label: d.t("trajectory.added.tokens"), Value: label})
				}
			}
			var activateSource func()
			if req != nil && !sel.request {
				facts = slices.Insert(facts, 0, kit.Fact{Label: d.t("source"), Value: fmt.Sprintf(d.t("trajectory.request"), req.number)})
				activateSource = func() {
					r := &tab.trajectoryReading
					r.selected.Set(trajectorySelection{req.first.item.ID, true})
					d.showTrajectoryDetails(tab, r.selected.Peek())
				}
			}
			if sel.request {
				if model := turn.Model.Ref; model != (defs.ModelRef{}) {
					facts = append(facts, kit.Fact{Label: d.t("model"), Value: model.String()})
				}
				if row := req.failure; row != nil && row.item.ModelError != nil {
					facts = append(facts, kit.Fact{Label: d.t("trajectory.error"), Value: row.item.ModelError.Message})
				}
				if req.reported {
					for i, key := range []string{"trajectory.input", "trajectory.cache.read", "trajectory.fresh.input", "trajectory.output"} {
						values := [4]int{req.usage.Input, req.usage.CacheRead, max(0, req.usage.Input-req.usage.CacheRead), req.usage.Output}
						facts = append(facts, kit.Fact{Label: d.t(key), Value: tokenNumber(values[i])})
					}
				}
			}
			if activateSource != nil {
				facts[0].Activate = activateSource
			}
			kit.Facts(facts...)
		})
	})
	if sel.request {
		if tr := tab.trajectory; tr != nil {
			kit.TrajectoryDetailSection(d.t("trajectory.steps"))
			turn := tr.turns[row.item.TurnID]
			if turn == nil || tr.byItem[row.item.ID] != row {
				return
			}
			for i := turn.firstRow; i < len(tr.rows) && tr.rows[i].item.TurnID == turn.id; i++ {
				r := tr.rows[i]
				if r.request != req {
					continue
				}
				kit.PanelListRow(kit.ListRowOpt{LiveTitle: func() string {
					r.changed.Get()
					name, summary, _ := d.getTrajectoryText(tab, r)
					return strings.TrimSpace(string(r.kind) + " " + name + " " + trajectoryExcerpt(summary, 80))
				}}).OnClick(func() { d.selectTrajectoryRow(tab, r.item.ID, true) })
			}
		}
		return
	}
	if row.kind == trajectoryUser && row.turn.firstUser == row {
		ui.Dynamic(func() {
			tab.activeTurnChanged.Get()
			tab.trajectoryTurnsChanged.Get()
			grp, turn := row.turn, tab.turns[row.item.TurnID]
			kit.TrajectoryDetailSection(d.t("trajectory.turn.summary"))
			kit.Facts(kit.Fact{Label: d.t("trajectory.requests"), Value: fmt.Sprint(grp.requests)}, kit.Fact{Label: "Tool", Value: fmt.Sprint(grp.tools)}, kit.Fact{Label: d.t("trajectory.failed"), Value: fmt.Sprint(grp.failed)}, kit.Fact{Label: d.t("input"), Value: tokenNumber(turn.Usage.Input)}, kit.Fact{Label: d.t("output"), Value: tokenNumber(turn.Usage.Output)})
			d.jsonView("trajectory-turn", "Turn", turn, kit.JSONOpt{Embedded: true})
		})
	}
	name, raw := row.getText()
	switch {
	case row.item.ToolCall != nil:
		kit.TrajectoryDetailExcerpt(d.t(trajectoryArguments), func() string { row.changed.Get(); return formatTrajectoryJSON(row.item.ToolCall.Arguments) }, true, func() { choose(trajectoryArguments) })
		if row.result != nil {
			result := row.result.ToolResult
			var body struct{ Content, Output string }
			_ = json.Unmarshal(unpackToolResultContent(normalizeToolName(name), result.Content), &body)
			raw := cmp.Or(body.Content, body.Output, formatTrajectoryJSON(string(result.Content)))
			if result.Error != nil {
				raw = result.Error.Message
			}
			kit.TrajectoryDetailExcerpt(d.t(trajectoryResult), func() string { return raw }, true, func() { choose(trajectoryResult) })
		}
	case raw != "" || row.streaming:
		target := trajectorySource
		if row.kind == trajectoryError || row.kind == trajectoryHook {
			target = trajectoryJSON
		}
		kit.TrajectoryDetailExcerpt(cmp.Or(name, d.t(trajectorySource)), func() string { row.changed.Get(); _, raw := row.getText(); return raw }, false, func() { choose(target) })
	}
}

// locateSessionItem keeps the location request across a retry but never changes the draft.
func (d *Desktop) locateSessionItem(tab *sessionTab, id defs.ItemID) {
	tab.itemLocation.Set(sessionItemLocation{item: id})
	d.closeTrajectoryRightDrawer()
}

func (d *Desktop) closeTrajectoryRightDrawer() {
	w := &d.preferences.Workspace
	if w.IsNarrow() && d.getShownRightPanelID() != "" {
		w.ToggleDock(&w.Right)
	}
}

type sessionItemLocation struct {
	item defs.ItemID
}

func getLocatedMessageRow(rows []messageRow, items []viewItem, loc sessionItemLocation) (int, bool) {
	i := slices.IndexFunc(items, func(v viewItem) bool { return v.Item.ID == loc.item })
	if i < 0 {
		return -1, false
	}
	if row := getMessageRowIndex(rows, items, i); row >= 0 {
		return row, true
	}
	v := items[i].Item
	first := -1
	for j, r := range rows {
		if r.turn != v.TurnID || r.view.Item == nil {
			continue
		}
		if first < 0 {
			first = j
		}
		if v.ModelCallID != "" && r.view.Item.ModelCallID == v.ModelCallID {
			return j, true
		}
		for _, k := range r.ProcessGroupIndexes {
			if v.ModelCallID != "" && items[k].Item.ModelCallID == v.ModelCallID {
				return j, true
			}
		}
	}
	return first, true
}

func formatTrajectoryJSON(raw string) string {
	var out bytes.Buffer
	if json.Indent(&out, []byte(raw), "", "  ") == nil {
		return out.String()
	}
	return raw
}
