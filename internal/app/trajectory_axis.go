package app

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/pkg/defs"
)

const trajectoryTimeScale = .014
const trajectoryDurationMinWidth = 3
const trajectoryTokenScale = .05

type trajectoryAxisMeasure string

const (
	trajectoryAxisDuration trajectoryAxisMeasure = ""
	trajectoryAxisToken    trajectoryAxisMeasure = "Token"
	trajectoryAxisEqual    trajectoryAxisMeasure = "Equal"
)

type trajectoryAxisSpan struct {
	row             *trajectoryRow
	req             *trajectoryRequest
	waiting         *trajectoryClock
	lane            int
	track, tracks   int
	reach           float64
	start, end      int64
	spanEnd         int64
	x, right, split float64
}
type trajectoryAxis struct {
	requests        map[defs.ModelCallID]*trajectoryAxisSpan
	lanes           [3][]*trajectoryAxisSpan
	byItem          map[defs.ItemID]*trajectoryAxisSpan
	turns           []trajectoryAxisTurn
	bands           []trajectoryAxisBand
	tokenStorage    []trajectoryAxisSpan
	waiting         *trajectoryAxisSpan
	width, shortest float64
	layoutZoom      float64
}
type trajectoryAxisTurn struct {
	turn                  *trajectoryTurn
	left, right, shortest float64
	lanes                 [3]int
	local                 *trajectoryAxis
	tokenSpans            []trajectoryAxisSpan
	overviewLabel         string
}
type trajectoryAxisBand struct {
	start, end int64
	left       float64
}
type trajectoryAxisPoint struct {
	key      defs.ItemID
	request  defs.ModelCallID
	fraction float64
}
type trajectoryAxisReading struct {
	zoom, offset        float64
	manual, initialized bool
	measure             trajectoryAxisMeasure
	atEnd               bool
	anchor              trajectoryAxisPoint
	span                [2]trajectoryAxisPoint
}

// getTrajectoryAxis 从变更轮次起重算；更早的色块和读数保留在原位。
func getTrajectoryAxis(tr *trajectory, measure trajectoryAxisMeasure, zoom float64, a *trajectoryAxis) *trajectoryAxis {
	zoom = max(1, zoom)
	if measure == trajectoryAxisEqual {
		zoom = 1
	}
	if measure == trajectoryAxisToken {
		return getTrajectoryTokenAxis(tr, zoom, a)
	}
	first := tr.axisDirty
	if a != nil && a.layoutZoom != zoom {
		first = 0
	}
	if a == nil || first == 0 {
		a = &trajectoryAxis{byItem: make(map[defs.ItemID]*trajectoryAxisSpan, len(tr.rows)), shortest: math.Inf(1), requests: make(map[defs.ModelCallID]*trajectoryAxisSpan)}
		first = 0
	}
	a.layoutZoom = zoom
	first = min(first, len(a.turns), len(tr.order))
	oldTail := a.turns[first:]
	for _, entry := range oldTail {
		for id := range entry.local.requests {
			delete(a.requests, id)
		}
		for id := range entry.local.byItem {
			delete(a.byItem, id)
		}
	}
	var lengths [3]int
	a.width, a.shortest = 0, math.Inf(1)
	a.waiting = nil
	if first > 0 {
		entry := a.turns[first-1]
		a.width, a.shortest = entry.right, entry.shortest
		lengths = entry.lanes
	}
	for lane := range a.lanes {
		clear(a.lanes[lane][lengths[lane]:])
		a.lanes[lane] = a.lanes[lane][:lengths[lane]]
	}
	a.turns = a.turns[:first]
	for i := first; i < len(tr.order); i++ {
		turn := tr.order[i]
		end := len(tr.rows)
		if i+1 < len(tr.order) {
			end = tr.order[i+1].firstRow
		}
		local := getTrajectoryTurnAxis(tr.rows[turn.firstRow:end], measure == trajectoryAxisEqual, !turn.timed && turn.waiting == nil, trajectoryDurationMinWidth/zoom, turn.waiting)
		left := a.width
		if i > 0 {
			left += 10
		}
		for l, lane := range local.lanes {
			for _, span := range lane {
				span.x += left
				span.right += left
				span.split += left
				span.reach += left
			}
			a.lanes[l] = append(a.lanes[l], lane...)
			lengths[l] = len(a.lanes[l])
		}
		for id, span := range local.requests {
			a.requests[id] = span
		}
		for id, span := range local.byItem {
			a.byItem[id] = span
		}
		if local.waiting != nil {
			a.waiting = local.waiting
			if a.waiting.x == a.waiting.right {
				a.waiting.x += left
				a.waiting.right = a.waiting.x
			}
		}
		a.width = left + local.width
		a.shortest = min(a.shortest, local.shortest)
		a.turns = append(a.turns, trajectoryAxisTurn{turn: turn, left: left, right: a.width, shortest: a.shortest, lanes: lengths, local: local})
	}
	return a
}

// assignTrajectoryToolTracks 按开始时间处理连续重叠的工具组。
func assignTrajectoryToolTracks(events []*trajectoryAxisSpan) {
	var tools []*trajectoryAxisSpan
	for _, e := range events {
		if e.lane == 2 {
			tools = append(tools, e)
		}
	}
	for _, e := range tools {
		if e.row.clock != nil && !e.row.clock.finished {
			// 后来的调用出现时，仍在执行的调用已经覆盖到该时刻。
			e.spanEnd = max(e.end, tools[len(tools)-1].start+1)
		}
	}
	for first := 0; first < len(tools); {
		var ends [3]int64
		count, overflow, next := 0, 0, first
		groupEnd := tools[first].start
		for ; next < len(tools); next++ {
			e := tools[next]
			if next != first && e.start >= groupEnd {
				break
			}
			end := max(e.end, e.spanEnd)
			track := 0
			for track < len(ends) && ends[track] > e.start {
				track++
			}
			if track == len(ends) {
				track = overflow % len(ends)
				overflow++
			}
			ends[track] = max(ends[track], end)
			groupEnd = max(groupEnd, end)
			e.track = track
			count = max(count, track+1)
		}
		for _, e := range tools[first:next] {
			e.tracks = count
		}
		first = next
	}
}

func getTrajectoryTurnAxis(rows []*trajectoryRow, uniform, untimed bool, minimum float64, waiting *trajectoryClock) *trajectoryAxis {
	a := &trajectoryAxis{byItem: make(map[defs.ItemID]*trajectoryAxisSpan, len(rows)), shortest: math.Inf(1), requests: make(map[defs.ModelCallID]*trajectoryAxisSpan)}
	events := make([]*trajectoryAxisSpan, 0, len(rows))
	add := func(row *trajectoryRow, req *trajectoryRequest, lane int, start, end int64) {
		end = max(start, end)
		confirmed := row.end
		if req != nil {
			confirmed = req.end
		}
		if lane != 0 && confirmed > start {
			a.shortest = min(a.shortest, float64(confirmed-start)*trajectoryTimeScale)
		}
		events = append(events, &trajectoryAxisSpan{row: row, req: req, lane: lane, start: start, end: end})
	}
	for _, r := range rows {
		if q := r.request; q != nil && q.first == r {
			add(r, q, 1, q.start, q.getEnd())
		}
		switch r.kind {
		case trajectoryUser, trajectoryAgent, trajectoryContext:
			add(r, nil, 0, r.start, r.end)
		case trajectoryReasoning, trajectoryAssistant:
		case trajectoryError:
			if r.request == nil {
				add(r, nil, 2, r.start, r.end)
			}
		default:
			add(r, nil, 2, r.start, r.getEnd())
		}
	}
	if waiting != nil && !uniform {
		a.waiting = &trajectoryAxisSpan{lane: 1, start: waiting.start, end: waiting.getEnd(0), waiting: waiting}
		if float64(a.waiting.end-a.waiting.start)*trajectoryTimeScale >= trajectoryDurationMinWidth {
			events = append(events, a.waiting)
		}
	}
	if !untimed {
		sort.SliceStable(events, func(i, j int) bool {
			a, b := events[i], events[j]
			return a.start < b.start || a.start == b.start && a.lane < b.lane
		})
	}
	if !uniform && !untimed {
		assignTrajectoryToolTracks(events)
	}
	const scale = trajectoryTimeScale
	var before, bandWidth float64
	var from, to int64
	ends := [3]float64{}
	var toolRight float64
	requests := a.requests
	for i, e := range events {
		if i == 0 || e.start > to {
			if i > 0 {
				a.bands = append(a.bands, trajectoryAxisBand{from, to, before})
			}
			before += bandWidth
			from, to = e.start, max(e.end, e.spanEnd)
			bandWidth = 0
		}
		to = max(to, e.end, e.spanEnd)
		bandWidth = max(minimum, float64(to-from)*scale)
		natural := before + float64(e.start-from)*scale
		width := max(minimum, float64(e.end-e.start)*scale)
		if uniform || untimed {
			width = 16
			natural = float64(i) * (width + 1)
		}
		e.x = natural
		switch {
		case e.lane != 2 || uniform || untimed:
			e.x = max(ends[e.lane], natural)
		case e.tracks < 2 && natural < toolRight:
			e.x = toolRight + 1
		}
		e.right = e.x + width
		e.split = e.x
		if e.lane == 2 {
			toolRight = max(toolRight, e.right)
		}
		ends[e.lane] = max(ends[e.lane], e.right+1)
		a.width = max(a.width, ends[e.lane])
		a.lanes[e.lane] = append(a.lanes[e.lane], e)
		if e.req != nil {
			requests[e.req.id] = e
		} else if e.row != nil {
			a.byItem[e.row.item.ID] = e
		}
	}
	tools := a.lanes[2]
	if !sort.SliceIsSorted(tools, func(i, j int) bool { return tools[i].x < tools[j].x }) {
		sort.SliceStable(tools, func(i, j int) bool { return tools[i].x < tools[j].x })
	}
	var reach float64
	for _, e := range tools {
		reach = max(reach, e.right)
		e.reach = reach
	}
	if len(events) > 0 {
		a.bands = append(a.bands, trajectoryAxisBand{from, to, before})
	}
	if wait := a.waiting; wait != nil && wait.x == wait.right {
		x := before + bandWidth
		if wait.start <= to {
			x = before + float64(wait.start-from)*scale
		}
		wait.x, wait.right = max(ends[1], x), max(ends[1], x)
	}
	for _, lane := range a.lanes {
		for _, e := range lane {
			if e.req != nil && e.req.thinking != nil {
				e.split = e.x + (e.right-e.x)*e.req.getThinkingFraction(e.end, untimed)
			}
		}
	}
	for _, r := range rows {
		if _, ok := a.byItem[r.item.ID]; !ok && r.request != nil {
			a.byItem[r.item.ID] = requests[r.request.id]
		}
	}
	return a
}

// getTrajectoryTokenAxis 顺序累加 token 宽度；绘制、命中和位移继续共用原轴。
func getTrajectoryTokenAxis(tr *trajectory, zoom float64, a *trajectoryAxis) *trajectoryAxis {
	if a == nil {
		a = &trajectoryAxis{byItem: make(map[defs.ItemID]*trajectoryAxisSpan, len(tr.rows)), requests: make(map[defs.ModelCallID]*trajectoryAxisSpan, len(tr.requests)), turns: make([]trajectoryAxisTurn, 0, len(tr.order))}
	}
	clear(a.byItem)
	clear(a.requests)
	clear(a.turns)
	a.turns, a.width, a.shortest, a.layoutZoom = a.turns[:0], 0, math.Inf(1), zoom
	for l := range a.lanes {
		clear(a.lanes[l])
		a.lanes[l] = a.lanes[l][:0]
	}
	clear(a.tokenStorage)
	spans := slices.Grow(a.tokenStorage[:0], len(tr.rows)+len(tr.requests))
	var start int64
	add := func(row *trajectoryRow, q *trajectoryRequest, lane, count int) *trajectoryAxisSpan {
		width := float64(count) * trajectoryTokenScale
		if lane != 0 && width > 0 {
			a.shortest = min(a.shortest, width)
		}
		end := a.width + max(3/zoom, width)
		spans = append(spans, trajectoryAxisSpan{row: row, req: q, lane: lane, start: start, end: start + int64(count), x: a.width, split: a.width, right: end, reach: end})
		e := &spans[len(spans)-1]
		start, a.width = e.end, e.right+1/zoom
		a.lanes[lane] = append(a.lanes[lane], e)
		return e
	}
	var from int
	for i, row := range tr.rows {
		if i == row.turn.firstRow {
			if n := len(a.turns); n > 0 {
				a.turns[n-1].tokenSpans = spans[from:]
				a.width += 10 / zoom
			}
			from, start = len(spans), 0
			a.turns = append(a.turns, trajectoryAxisTurn{turn: row.turn, left: a.width})
		}
		q := row.request
		if q != nil && q.first == row {
			e := add(row, q, 1, q.tokens.count)
			a.requests[q.id] = e
			if q.usage.Reasoning > 0 && q.tokens.count > 0 {
				e.split += (e.right - e.x) * min(1, float64(q.usage.Reasoning)/float64(q.tokens.count))
			} else if q.thinking != nil {
				e.split += (e.right - e.x) * q.getThinkingFraction(q.getEnd(), !row.turn.timed || q.start == 0)
			}
		}
		switch {
		case row.kind == trajectoryAssistant || row.kind == trajectoryReasoning || row.kind == trajectoryError && q != nil:
			if q != nil {
				a.byItem[row.item.ID] = a.requests[q.id]
			}
		case row.kind == trajectoryUser || row.kind == trajectoryAgent || row.kind == trajectoryContext:
			a.byItem[row.item.ID] = add(row, nil, 0, row.tokens.count)
		default:
			a.byItem[row.item.ID] = add(row, nil, 2, row.tokens.count)
		}
		a.turns[len(a.turns)-1].right = a.width
	}
	if n := len(a.turns); n > 0 {
		a.turns[n-1].tokenSpans = spans[from:]
	}
	a.tokenStorage = spans
	return a
}

// getThinkingFraction 按请求时间划分思考段；无时间时沿用等宽分色。
func (q *trajectoryRequest) getThinkingFraction(end int64, untimed bool) float64 {
	if untimed && q.answer != nil {
		return .5
	}
	if end > q.start && q.thinkingEnd != 0 {
		return max(0, min(1, float64(q.thinkingEnd-q.start)/float64(end-q.start)))
	}
	return 1
}

func (e trajectoryAxisTurn) eachTokenTick(left, right, zoom float64, draw func(float64, int64)) {
	step := int64(max(1, math.Ceil(140/(zoom*trajectoryTokenScale*1000)))) * 1000
	spans := e.tokenSpans
	for i := sort.Search(len(spans), func(i int) bool { return spans[i].right >= left }); i < len(spans) && spans[i].x < right; i++ {
		s := spans[i]
		if s.end <= s.start {
			continue
		}
		from := float64(s.start) + float64(s.end-s.start)*max(0, (left-s.x)/(s.right-s.x))
		for tick := max(step, int64(math.Ceil(from/float64(step)))*step); tick <= s.end; tick += step {
			if tick == s.start && i > 0 {
				continue
			}
			x := s.x + (s.right-s.x)*float64(tick-s.start)/float64(s.end-s.start)
			if x >= right {
				break
			}
			draw(x, tick)
		}
	}
}

// eachTick 通过活动时段反算可见刻度，跳过空档和视口左侧的长输出。
func (e trajectoryAxisTurn) eachTick(left, right, scale, zoom float64, draw func(x, end float64, sec int64)) {
	if e.turn.start == 0 || e.turn.end <= e.turn.start {
		return
	}
	step := int64(max(1, math.Ceil(140/(zoom*scale*5000)))) * 5000
	bands := e.local.bands
	for i := sort.Search(len(bands), func(i int) bool { return e.left+bands[i].left+float64(bands[i].end-bands[i].start)*scale >= left }); i < len(bands); i++ {
		b := bands[i]
		x := e.left + b.left
		if x >= right {
			break
		}
		first := max(e.turn.start+step, b.start+int64(math.Ceil(max(0, left-x)/scale)))
		first = e.turn.start + ((first-e.turn.start+step-1)/step)*step
		last := min(b.end, e.turn.end-1)
		for at := first; at <= last; at += step {
			tick := x + float64(at-b.start)*scale
			if tick > right {
				break
			}
			draw(tick, min(e.right, x+float64(b.end-b.start)*scale), (at-e.turn.start)/1000)
		}
	}
}

func trajectoryAxisVisibleIndex(lane []*trajectoryAxisSpan, x float64) int {
	return sort.Search(len(lane), func(i int) bool {
		e := lane[i]
		if e.lane == 2 {
			return e.reach >= x
		}
		return e.right >= x
	})
}

func (a *trajectoryAxis) spanAt(x float64, lane int) *trajectoryAxisSpan {
	if a == nil || lane < 0 || lane >= len(a.lanes) {
		return nil
	}
	spans := a.lanes[lane]
	i := trajectoryAxisVisibleIndex(spans, x)
	for ; i < len(spans) && spans[i].x <= x; i++ {
		if spans[i].right >= x {
			return spans[i]
		}
	}
	return nil
}
func (a *trajectoryAxis) hit(x float64, lane int) defs.ItemID {
	if k := a.spanAt(x, lane); k != nil && k.row != nil {
		if q := k.req; q != nil {
			if x <= k.split && q.thinking != nil {
				return q.thinking.item.ID
			}
			if x > k.split && q.answer != nil {
				return q.answer.item.ID
			}
		}
		return k.row.item.ID
	}
	return ""
}
func (a *trajectoryAxis) getPoint(p trajectoryAxisPoint) float64 {
	e := a.byItem[p.key]
	if p.request != "" {
		e = a.requests[p.request]
	}
	if e != nil {
		return e.x + (e.right-e.x)*p.fraction
	}
	return 0
}
func (a *trajectoryAxis) getAnchor(x float64) trajectoryAxisPoint {
	var pick *trajectoryAxisSpan
	if len(a.tokenStorage) > 0 {
		i := sort.Search(len(a.tokenStorage), func(i int) bool { return a.tokenStorage[i].right >= x })
		pick = &a.tokenStorage[min(i, len(a.tokenStorage)-1)]
	} else {
		for _, lane := range a.lanes {
			if len(lane) == 0 {
				continue
			}
			i := trajectoryAxisVisibleIndex(lane, x)
			if i == len(lane) {
				i--
			}
			span := lane[i]
			if span.row == nil {
				if i == 0 {
					continue
				}
				span = lane[i-1]
			}
			if pick == nil || math.Abs(span.x-x) < math.Abs(pick.x-x) {
				pick = span
			}
		}
	}
	if pick == nil {
		return trajectoryAxisPoint{}
	}
	p := trajectoryAxisPoint{fraction: (x - pick.x) / (pick.right - pick.x)}
	if pick.req != nil {
		p.request = pick.req.id
	} else {
		p.key = pick.row.item.ID
	}
	return p
}

func (a *trajectoryAxis) intersects(row *trajectoryRow, left, right float64) bool {
	fits := func(e *trajectoryAxisSpan) bool { return e != nil && e.right >= left && e.x <= right }
	return fits(a.byItem[row.item.ID]) || row.request != nil && fits(a.requests[row.request.id])
}

// getTrajectoryZoom 由标准比例的几何决定初始比例，不在每个输入事件上重新布局。
func getTrajectoryZoom(base *trajectoryAxis, uniform bool, width float64) float64 {
	shortest := base.shortest
	if uniform {
		shortest = 16
	}
	if base.width == 0 || base.width >= width || shortest >= 8 || shortest <= 0 {
		return 1
	}
	if len(base.tokenStorage) == 0 {
		return min(width/base.width, 8/shortest)
	}
	low, high := 1.0, 8/shortest
	widthAt := func(zoom float64) float64 {
		w := float64(10 * (len(base.turns) - 1))
		for _, e := range base.tokenStorage {
			w += max(3, float64(e.end-e.start)*trajectoryTokenScale*zoom) + 1
		}
		return w
	}
	if widthAt(high) <= width {
		return high
	}
	for range 18 {
		mid := (low + high) / 2
		if widthAt(mid) <= width {
			low = mid
		} else {
			high = mid
		}
	}
	return low
}

// getTrajectoryListAxisOffset 对最后一屏的混合位置取单调上包络。
func getTrajectoryListAxisOffset(starts []float64, rowHeight, y, bottom, height, axisWidth, axisEnd, zoom, prefix float64) float64 {
	if len(starts) == 0 || height <= 0 || rowHeight <= 0 {
		return 0
	}
	endY := bottom + height
	xAt := func(y float64) float64 {
		if y >= endY {
			return axisEnd
		}
		row := min(max(0, int(y/rowHeight)), len(starts)-1)
		from := float64(row) * rowHeight
		start := starts[row]*zoom + prefix
		if row == 0 && prefix != 0 {
			start = 0
		}
		to, end := endY, axisEnd
		if row+1 < len(starts) && from+rowHeight < endY {
			to, end = from+rowHeight, starts[row+1]*zoom+prefix
		}
		if to <= from {
			return axisEnd
		}
		return start + (end-start)*max(0, y-from)/(to-from)
	}
	first := bottom - height
	if y <= first {
		return xAt(y)
	}
	blended := func(y float64) float64 {
		f := max(0, min(1, (y-first)/height))
		return xAt(y+f*height) - f*axisWidth
	}
	best := max(blended(max(0, first)), blended(y))
	for row := max(0, int(math.Ceil(first/rowHeight))); row < len(starts); row++ {
		knot := (float64(row)*rowHeight + first) / 2
		if knot > y {
			break
		}
		if knot >= max(0, first) {
			best = max(best, blended(knot))
		}
	}
	return best
}

func (d *Desktop) trajectoryTimeline(tab *sessionTab, tr *trajectory, query func() string, matches func(*trajectoryRow, string) bool, number func() map[defs.TurnID]int, listRows func() []trajectoryListRow, selectRow func(defs.ItemID, bool)) {
	rd := &tab.trajectoryReading
	ar := &rd.axis
	var a *trajectoryAxis
	var width, prefix, standardWidth float64
	var generation, tokensRevision uint64
	hasEarlier := ui.NewMemo(func() bool { tab.itemsChanged.Get(); return tab.itemCursor != 0 })
	toLogical := func(x float64) float64 { return (ar.offset + x - prefix) / ar.zoom }
	left := func() float64 { return toLogical(0) }
	right := func() float64 { return toLogical(width) }
	contentX := func(x float64) float64 { return prefix + x*ar.zoom }
	contentEnd := func() float64 { return contentX(a.width) }
	change := ui.NewSignal(0)
	rangeChanged := ui.NewSignal(0)
	var axisElement ui.Element
	hover := ui.NewSignal(defs.ItemID(""))
	tr.axisHovered = hover
	clamp := func(x float64) float64 {
		if a == nil {
			return 0
		}
		return max(0, min(max(0, contentEnd()-width), x))
	}
	notifyRange := func() { rangeChanged.Set(rangeChanged.Peek() + 1) }
	notify := func() {
		if ar.span[0] != (trajectoryAxisPoint{}) {
			notifyRange()
		}
		change.Set(change.Peek() + 1)
	}
	setOffset := func(x float64) {
		ar.offset = clamp(x)
		ar.anchor = a.getAnchor(left())
		ar.atEnd = contentEnd()-ar.offset-width <= 2
		notify()
	}
	rangePixels := func() (float64, float64, bool) {
		if a == nil || ar.span[0] == (trajectoryAxisPoint{}) || ar.span[1] == (trajectoryAxisPoint{}) {
			return 0, 0, false
		}
		x, y := a.getPoint(ar.span[0]), a.getPoint(ar.span[1])
		return min(x, y), max(x, y), true
	}
	tr.axisDimmed = func(r *trajectoryRow) bool {
		rangeChanged.Get()
		if a == nil {
			return false
		}
		x, y, active := rangePixels()
		return active && !a.intersects(r, x, y)
	}
	tr.axisClear = func() bool {
		if ar.span[0] == (trajectoryAxisPoint{}) {
			return false
		}
		ar.span = [2]trajectoryAxisPoint{}
		notifyRange()
		notify()
		return true
	}
	follow, stopFollow := kit.TrajectoryFollowMotion(func() float64 { return ar.offset }, setOffset)
	tr.axisFollow = func(id defs.ItemID, atEnd bool) {
		if a == nil {
			return
		}
		if atEnd {
			follow(clamp(contentEnd()))
			return
		}
		if p := a.byItem[id]; p != nil && (p.x < left() || p.right > right()) {
			follow(clamp(contentX(p.x)))
		}
	}
	var starts []float64
	startsDirty := 0
	ui.Effect(func() { listRows(); startsDirty = 0 })
	rowHeight := float64(kit.GetTheme().TrajectoryRowHeight())
	tr.axisFollowList = func(y, bottom, height float64) {
		if a == nil {
			return
		}
		if y <= 0 {
			follow(0)
			return
		}
		if bottom <= 0 {
			return
		}
		rows := ui.Untrack(listRows)
		startsDirty = min(startsDirty, len(rows))
		starts = starts[:startsDirty]
		last := 0.0
		if len(starts) > 0 {
			last = starts[len(starts)-1]
		}
		for _, entry := range rows[startsDirty:] {
			r := entry.row
			if r == nil && len(entry.folded) != 0 {
				r = entry.folded[0]
			}
			if r != nil {
				if span := a.byItem[r.item.ID]; span != nil {
					x := span.x
					if r.kind == trajectoryAssistant && span.req != nil {
						x = span.split
					}
					last = max(last, x)
				}
			}
			starts = append(starts, last)
		}
		startsDirty = len(starts)
		follow(clamp(getTrajectoryListAxisOffset(starts, rowHeight, y, bottom, height, width, contentEnd(), ar.zoom, prefix)))
	}

	turnLabel := func(n int) string {
		if n > 0 {
			return fmt.Sprintf("#%d", n)
		}
		return "Turn"
	}
	layoutOverview := func(numbers map[defs.TurnID]int) {
		if a == nil || ar.zoom >= 1 {
			return
		}
		label := kit.TrajectoryOverviewLabels(a.width * ar.zoom)
		for i := range a.turns {
			e := &a.turns[i]
			e.overviewLabel = label(e.left*ar.zoom, func() string { return turnLabel(numbers[e.turn.id]) })
		}
	}
	ui.Effect(func() {
		numbers := number()
		ui.Untrack(func() struct{} { layoutOverview(numbers); return struct{}{} })
	})

	clampZoom := func(zoom, viewport float64, measure trajectoryAxisMeasure) float64 {
		shortest := a.shortest
		if measure == trajectoryAxisEqual {
			shortest = 16
		}
		minimum := min(1, max(1, viewport-prefix)/max(1, standardWidth))
		return max(minimum, min(max(1, 24/shortest), zoom))
	}
	update := func(w float64, measure trajectoryAxisMeasure) {
		if w <= 0 {
			return
		}
		anchor, end := ar.anchor, !ar.initialized || ar.atEnd
		resized := w != width
		modeChanged := !ar.initialized || ar.measure != measure
		autoZoom := modeChanged || resized && !ar.manual
		manualResize := resized && ar.manual && !modeChanged
		previousPrefix := prefix
		pageChanged := a != nil && generation != tr.axisGeneration
		var screenAnchor float64
		tokenUpdate := a != nil && !modeChanged && measure == trajectoryAxisToken && (tr.tokensDirty || tokensRevision != tr.tokensRevision)
		if tokenUpdate || pageChanged && previousPrefix != 0 {
			// 首轮被补全时，优先保留下一完整轮的起点。
			if pageChanged && previousPrefix != 0 && len(a.turns) > 1 && left() < a.turns[1].left {
				first := tr.turns[a.turns[0].turn.id]
				if first != nil && a.byItem[tr.rows[first.firstRow].item.ID] == nil {
					if next := tr.turns[a.turns[1].turn.id]; next != nil {
						id := tr.rows[next.firstRow].item.ID
						if a.byItem[id] != nil {
							anchor = trajectoryAxisPoint{key: id}
						}
					}
				}
			}
			anchor.fraction = 0
			screenAnchor = previousPrefix + a.getPoint(anchor)*ar.zoom - ar.offset
		}
		if manualResize && a != nil {
			anchor = a.getAnchor(left())
			if anchor != (trajectoryAxisPoint{}) {
				screenAnchor = contentX(a.getPoint(anchor)) - ar.offset
			}
		}
		prefix = 0
		if hasEarlier.Peek() {
			prefix = kit.TrajectoryEarlierWidth
		}
		// 翻页重建前记住已显示方块，含留白消失时的屏幕位置。
		keepAnchor := a != nil && !resized && !modeChanged && (previousPrefix != prefix || previousPrefix != 0 && pageChanged || tokenUpdate && !end)
		keepOffset := a != nil && !resized && !modeChanged && generation == tr.axisGeneration
		if modeChanged {
			ar.manual = false
			a = nil
		}
		if a == nil || tr.axisDirty == 0 || tokenUpdate {
			startsDirty = 0
		} else if tr.axisDirty < len(tr.order) {
			rows := ui.Untrack(listRows)
			startsDirty = min(startsDirty, sort.Search(len(rows), func(i int) bool { return rows[i].turn != nil && rows[i].turn.index >= tr.axisDirty }))
		}
		if measure == trajectoryAxisToken {
			tab.refreshTrajectoryTokens()
			tokensRevision = tr.tokensRevision
		}
		if a == nil || measure != trajectoryAxisToken || tokenUpdate || pageChanged || autoZoom {
			if autoZoom {
				ar.zoom = 1
			}
			a = getTrajectoryAxis(tr, measure, ar.zoom, a)
			if a.layoutZoom == 1 {
				standardWidth = a.width
			}
		}
		tr.axisDirty = len(tr.order)
		generation = tr.axisGeneration
		if autoZoom {
			ar.zoom = getTrajectoryZoom(a, measure == trajectoryAxisEqual, max(0, w-prefix))
		} else if manualResize {
			ar.zoom = clampZoom(ar.zoom, w, measure)
		}
		if (autoZoom || manualResize) && measure != trajectoryAxisEqual && a.layoutZoom != max(1, ar.zoom) {
			a = getTrajectoryAxis(tr, measure, ar.zoom, a)
			startsDirty = 0
		}
		width = w
		ar.initialized, ar.measure = true, measure
		layoutOverview(ui.Untrack(number))
		if keepAnchor {
			stopFollow()
			if tokenUpdate || pageChanged && previousPrefix != 0 {
				setOffset(contentX(a.getPoint(anchor)) - screenAnchor)
			} else {
				setOffset(ar.offset + prefix - previousPrefix)
			}
			ar.atEnd = end && ar.atEnd
		} else if end {
			setOffset(contentEnd())
		} else if keepOffset {
			setOffset(ar.offset)
			ar.atEnd = false
		} else if manualResize {
			setOffset(contentX(a.getPoint(anchor)) - screenAnchor)
			ar.atEnd = false
		} else {
			setOffset(contentX(a.getPoint(anchor)))
		}
	}
	window := ui.Current()
	scale := window.Scale()
	var live []*trajectoryAxisSpan
	var lastPaint time.Time
	clockOf := func(e *trajectoryAxisSpan) *trajectoryClock {
		if e.req != nil {
			return e.req.clock
		}
		if e.waiting != nil {
			return e.waiting
		}
		return e.row.clock
	}
	canGrow := func() bool {
		if ar.measure != trajectoryAxisDuration {
			return false
		}
		for _, e := range live {
			if ar.atEnd || e.x <= right() && e.right >= left() {
				return true
			}
		}
		return false
	}
	growth := ui.OnFrame(func(f ui.Frame) bool {
		if !canGrow() {
			return false
		}
		if window.Preferences().ReduceMotion && f.Now.Sub(lastPaint) < time.Second {
			return true
		}
		zoomPixels := ar.zoom * float64(scale.Get()*window.Zoom())
		dirty := false
		for _, e := range live {
			clock := clockOf(e)
			elapsed := clock.elapsedAt(f.Now)
			oldWidth := (e.right - e.x) * zoomPixels
			natural := float64(clock.confirmed+elapsed-e.start) * trajectoryTimeScale
			if e.waiting != nil && natural < trajectoryDurationMinWidth {
				continue
			}
			newWidth := max(trajectoryDurationMinWidth/a.layoutZoom, natural) * zoomPixels
			if (ar.atEnd || e.x <= right() && e.right >= left()) && (e.waiting != nil && oldWidth == 0 || math.Round(newWidth) != math.Round(oldWidth)) {
				dirty = true
			}
		}
		if dirty {
			for _, e := range live {
				clock := clockOf(e)
				clock.elapsed = clock.elapsedAt(f.Now)
			}
			lastPaint = f.Now
			tr.axisDirty = len(tr.order) - 1
			update(width, ar.measure)
			// 重排只替换最后一轮的块，时间基准留在请求／工具记录上。
			for i, e := range live {
				if e.req != nil {
					live[i] = a.requests[e.req.id]
				} else if e.waiting != nil {
					live[i] = a.waiting
				} else {
					live[i] = a.byItem[e.row.item.ID]
				}
			}
		}
		return canGrow()
	})
	growth.Stop()
	timeline := kit.TrajectoryTimeline(kit.TrajectoryTimelineOpt{
		Labels: [3]string{"Input", "Model", "Tool"}, Earlier: d.t("trajectory.earlier"),
		Resize:     func(w float64) { update(w, rd.measure.Peek()); tr.axisChanged.Notify() },
		HasEarlier: hasEarlier.Get, LoadEarlier: func() {
			if tab.itemCursor != 0 {
				d.loadHistory(tab)
			}
		},
		OnInteraction: func() {
			stopFollow()
			if tr.stopListFollow != nil {
				tr.stopListFollow()
			}
		},
		Pan: func(dx float64) {
			stopFollow()
			if tr.stopListFollow != nil {
				tr.stopListFollow()
			}
			if a == nil {
				return
			}
			setOffset(ar.offset + dx)
			if ar.offset == 0 && dx < 0 && tab.itemCursor != 0 && tab.historyError == nil {
				d.loadHistory(tab)
			}
		},
		Zoom: func(at, factor float64) {
			if a == nil {
				return
			}
			at = max(0, min(width, at))
			point := toLogical(at)
			if point < 0 {
				at -= float64(point * ar.zoom)
				point = 0
			}
			if a.layoutZoom > 1 && ar.zoom*factor < 1 {
				standardWidth = getTrajectoryAxis(tr, ar.measure, 1, nil).width
			}
			zoom := clampZoom(ar.zoom*factor, width, ar.measure)
			if zoom == ar.zoom {
				return
			}
			stopFollow()
			if tr.stopListFollow != nil {
				tr.stopListFollow()
			}
			ar.manual, ar.zoom = true, zoom
			if ar.measure != trajectoryAxisEqual && a.layoutZoom != max(1, zoom) {
				anchor := a.getAnchor(point)
				a = getTrajectoryAxis(tr, ar.measure, zoom, a)
				if anchor != (trajectoryAxisPoint{}) {
					point = a.getPoint(anchor)
				}
				startsDirty = 0
				tr.axisChanged.Notify()
			}
			layoutOverview(ui.Untrack(number))
			setOffset(contentX(point) - at)
			ar.atEnd = false
		},
		Pick: func(x float64, lane int, tool string) bool {
			if a == nil || x < 0 {
				return false
			}
			id := defs.ItemID(tool)
			if lane != 2 {
				id = a.hit(toLogical(x), lane)
			}
			if id == "" {
				return false
			}
			if r := tr.byItem[id]; r != nil && tr.axisDimmed(r) {
				tr.axisClear()
			}
			selectRow(id, true)
			return true
		},
		Range: func(x, y float64, begin, done bool) {
			if a == nil {
				return
			}
			if begin {
				ar.span[0] = a.getAnchor(toLogical(x))
			}
			ar.span[1] = a.getAnchor(toLogical(y))
			notify()
			if done {
				from, to, _ := rangePixels()
				for _, r := range tr.rows {
					if a.intersects(r, from, to) {
						if tr.focus != nil {
							tr.focus(r.item.ID)
						}
						break
					}
				}
			}
		},
		ClearRange: tr.axisClear,
		Tip: func(x float64, lane int, tool string) string {
			if a == nil {
				return ""
			}
			id := defs.ItemID(tool)
			if lane != 2 {
				id = a.hit(toLogical(x), lane)
			}
			r := tr.byItem[id]
			if r == nil {
				return ""
			}
			n, text, _ := d.getTrajectoryText(tab, r)
			elapsed := ""
			if r.end > 0 {
				elapsed = formatTrajectoryDuration(r.getEnd() - r.start)
			}
			started := ""
			if r.start != 0 {
				started = time.UnixMilli(r.start).Format("15:04:05")
			}
			summary := strings.Join(strings.Fields(n+" "+trajectoryExcerpt(text, 90)), " ")
			tip := strings.TrimSpace(fmt.Sprintf("%s %s\n%s  %s", r.kind, summary, started, elapsed))
			if ar.measure == trajectoryAxisToken {
				tokens := r.tokens
				if lane == 1 && r.request != nil {
					tokens = r.request.tokens
				}
				if label := tokens.label(); label != "" {
					tip += "\n" + d.t("trajectory.added.tokens") + ": " + label
				}
			}
			return tip
		},
		Offset: func() float64 { change.Get(); return ar.offset },
		Read: func(draw func(kit.TrajectoryAxisBlock), mark func(kit.TrajectoryAxisMark)) (float64, float64, bool) {
			change.Get()
			q := query()
			selected := rd.selected.Get()
			markNumbers := number()
			hot := hover.Get()
			if a == nil {
				return 0, 0, false
			}
			light, dark, inRange := rangePixels()
			readMarks := func() {
				markLeft := left()
				if ar.zoom < 1 {
					markLeft -= 80 / ar.zoom
				}
				for i := sort.Search(len(a.turns), func(i int) bool { return a.turns[i].right >= markLeft }); i < len(a.turns) && a.turns[i].left < right(); i++ {
					e := a.turns[i]
					turn := kit.TrajectoryAxisMark{X: contentX(e.left), Right: contentX(e.right), Turn: true}
					if ar.zoom < 1 {
						turn.Label, turn.OverviewScale = e.overviewLabel, ar.zoom
					} else {
						turn.Label = turnLabel(markNumbers[e.turn.id])
					}
					mark(turn)
					if ar.measure == trajectoryAxisToken {
						e.eachTokenTick(left()-80/ar.zoom, right(), ar.zoom, func(x float64, n int64) {
							mark(kit.TrajectoryAxisMark{X: contentX(x), Right: contentX(e.right), Label: fmt.Sprintf("%dK", n/1000)})
						})
					} else if ar.measure == trajectoryAxisDuration && e.turn.timed {
						e.eachTick(left()-80/ar.zoom, right(), trajectoryTimeScale, ar.zoom, func(x, end float64, sec int64) {
							mark(kit.TrajectoryAxisMark{X: contentX(x), Right: contentX(end), Label: fmt.Sprintf("%d:%02d", sec/60, sec%60)})
						})
					}
				}
			}
			if ar.zoom < 1 {
				readMarks()
			}
			for l, lane := range a.lanes {
				i := trajectoryAxisVisibleIndex(lane, left())
				for ; i < len(lane) && lane[i].x <= right(); i++ {
					e := lane[i]
					if e.right < left() {
						continue
					}
					r := e.row
					if r == nil {
						draw(kit.TrajectoryAxisBlock{X: contentX(e.x), Right: contentX(e.right), Split: contentX(e.right), Lane: l, Kind: "Assistant"})
						continue
					}
					k := kit.TrajectoryKind(r.kind)
					failed := r.failed
					chosen := a.byItem[selected.item] == e
					if selected.request {
						picked := tr.byItem[selected.item]
						chosen = picked != nil && picked.request != nil && a.requests[picked.request.id] == e
					}
					dim := q != "" && !matches(r, q) || inRange && !a.intersects(r, light, dark)
					if e.req != nil {
						k = "Assistant"
						failed = e.req.failed
					}
					draw(kit.TrajectoryAxisBlock{X: contentX(e.x), Right: contentX(e.right), Split: contentX(e.split), Lane: l, Track: e.track, Tracks: e.tracks, Duration: e.end - e.start, StartedAt: e.start, Key: string(r.item.ID), Kind: k, Failed: failed, Selected: chosen, Hovered: a.byItem[hot] == e && hot != "", Dimmed: dim})
				}
			}

			if ar.zoom >= 1 {
				readMarks()
			}
			return contentX(light), contentX(dark), inRange
		},
	})
	axisElement = timeline
	ui.Effect(func() {
		tr.axisChanged.Get()
		hasEarlier.Get()
		tab.activeTurnChanged.Get()
		measure := rd.measure.Get()
		if measure == trajectoryAxisToken {
			tr.tokensChanged.Get()
		}
		ui.Untrack(func() struct{} {
			live = live[:0]
			if len(tr.order) > 0 {
				tr.syncTrajectoryWaiting(tab, tr.order[len(tr.order)-1])
			}
			if width > 0 {
				update(width, measure)
			}
			if a != nil && len(a.turns) > 0 && measure == trajectoryAxisDuration {
				tail := a.turns[len(a.turns)-1]
				if a.waiting != nil {
					live = append(live, a.waiting)
				}
				for _, lane := range tail.local.lanes {
					for _, span := range lane {
						if span.req != nil && span.req.streaming || span.waiting == nil && span.req == nil && span.row.clock != nil && !span.row.clock.finished && isTrajectoryRowRunning(tab, span.row) {
							live = append(live, span)
						}
					}
				}
			}
			if canGrow() {
				growth.Start()
			} else {
				growth.Stop()
			}
			return struct{}{}
		})
	})
	ui.Effect(func() {
		change.Get()
		if canGrow() {
			growth.Start()
		}
		rd.selected.Get()
		hover.Get()
		query()
		number()
		axisElement.Repaint()
	})
}
