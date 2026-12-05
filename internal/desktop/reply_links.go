package desktop

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/egoist/mygo/ui/editor"
)

type replyFileLink struct {
	location               defs.FileLocation
	cwd                    string
	line, column, lastLine int
	highlight              bool
}

var replyLineSuffix = regexp.MustCompile(`(?::([0-9]+)(?::([0-9]+))?|#L([0-9]+)(?:-L([0-9]+))?)$`)
var replyScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

// getReplyFileLink 只接受来源轮次能够确定的工作位置。
func (tab *sessionTab) getReplyFileLink(turnID defs.TurnID, raw string) replyFileLink {
	var ref replyFileLink
	name := raw
	if idx := replyLineSuffix.FindStringSubmatchIndex(name); idx != nil {
		nums := [4]int{}
		for i := range nums {
			if idx[2+2*i] < 0 {
				continue
			}
			v, err := strconv.Atoi(name[idx[2+2*i]:idx[3+2*i]])
			if err != nil || v < 1 {
				return replyFileLink{}
			}
			nums[i] = v
		}
		ref.line, ref.column, ref.lastLine = max(nums[0], nums[2]), nums[1], nums[3]
		if ref.lastLine != 0 && ref.lastLine < ref.line {
			return replyFileLink{}
		}
		name = name[:idx[0]]
	}
	uri := strings.HasPrefix(name, "file:///")
	if uri {
		name = strings.TrimPrefix(name, "file://")
	} else if replyScheme.MatchString(name) {
		return replyFileLink{}
	}
	if strings.ContainsAny(name, "?#") {
		return replyFileLink{}
	}
	name, err := url.PathUnescape(name)
	if err != nil {
		return replyFileLink{}
	}
	if name == "" || strings.IndexFunc(name, unicode.IsControl) >= 0 || strings.HasPrefix(name, "~") || strings.Contains(name, ":") {
		return replyFileLink{}
	}
	session := tab.getSessionInfo().Session
	turn := tab.turns[turnID]
	id := ""
	if ext := session.External; ext != nil {
		id = ext.ExecutorID
	} else if len(turn.Executors) > 0 {
		id = turn.Executors[0].ID
	}
	ref.location, ref.cwd = tab.getWorkspaceFileLocation(session, turn, id, name)
	return ref
}

// openReplyFile 从来源 Executor 直接读取并打开文件，不覆盖已打开的草稿。
func (d *Desktop) openReplyFile(tab *sessionTab, ref replyFileLink) {
	w := tab.workspace
	client := w.server.client
	if client == nil {
		return
	}
	ctx := d.ctx
	d.tasks.Go(func() {
		disk, err := client.ReadFile(ctx, &runtime.ReadFileParams{Location: ref.location})
		if err == nil && (disk.Cwd != ref.cwd || disk.ExecutorID != ref.location.ExecutorID) {
			return
		}
		d.window.Update(func() {
			if d.closed || d.workspace != w {
				return
			}
			pane, i := w.getSessionPane(tab.sessionID)
			if pane == nil || pane.tabs[i] != tab {
				return
			}
			if err != nil {
				d.showFailure(err)
				return
			}
			file := d.openWorkspaceFile(w, pane, ref.location, nil).(*fileTab)
			if !file.loaded {
				file.acceptDisk(disk)
				file.loaded = true
			}
			ref.reveal(&file.state)
			if b := file.state.Buffer; ref.highlight && b != nil {
				file.referenceLines = &editor.LineBackground{First: min(ref.line, b.LineCount()) - 1, Last: min(ref.lastLine, b.LineCount()) - 1}
				file.referenceSince = time.Time{}
			}
		})
	})
}

// reveal 将一基行列转换为编辑器的字节位置；范围选择到末行行尾。
func (ref replyFileLink) reveal(state *editor.State) {
	b := state.Buffer
	if ref.line == 0 || b == nil {
		return
	}
	line := min(ref.line, b.LineCount()) - 1
	text := b.Line(line)
	col := 0
	for range max(0, min(ref.column-1, len(text))) {
		if col == len(text) {
			break
		}
		_, size := utf8.DecodeRuneInString(text[col:])
		col += size
	}
	start := b.Offset(editor.Pos{Line: line, Col: col})
	end := start
	if ref.lastLine != 0 {
		last := min(ref.lastLine, b.LineCount()) - 1
		end = b.Offset(editor.Pos{Line: last, Col: len(b.Line(last))})
	}
	state.Select(start, end)
	state.ScrollTo(line)
}
