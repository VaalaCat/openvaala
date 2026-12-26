package app

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"os"
	"strings"
	"time"
)

type rpcRow struct {
	Frame                  runtimeclient.RPCFrame
	Method, ConversationID string
	ID                     string // JSON-RPC 请求 ID，通知帧为空
	Latency                time.Duration
	IsError                bool
}

// loadRPCFrames 获取 Client 唯一持有的有界日志副本。
func (d *Desktop) loadRPCFrames() {
	if d.client == nil || d.rpcLoading {
		return
	}
	d.rpcLoading = true
	d.rpcChanged.Notify()
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	d.tasks.Go(func() {
		frames, err := client.GetRPCFrames(ctx)
		d.window.Update(func() {
			if !d.isForegroundServerRequest(server, foreground) {
				return
			}
			defer d.rpcChanged.Notify()
			d.rpcLoading = false
			if err != nil {
				d.rpcError = err
				return
			}
			d.rpcFrames, d.rpcRows = frames, pairRPCFrames(frames)
		})
	})
}

// rpcLogView 虚拟绘制筛选帧，详情和导出均使用脱敏数据。
func (d *Desktop) rpcLogView() {
	// 1. 筛选框平分第一行，方向选择占据操作按钮以外的第二行。
	c := ui.Current()
	t := kit.GetTheme()
	gap, height := t.Space(2), t.Metrics.TabActionSize
	ui.Column().Style(s.NoShrink(true), s.Padding(gap, t.Space(3)), s.Gap(gap)).Children(func() {
		ui.Row().Style(s.Gap(gap)).Children(func() {
			kit.TextInputWith(&d.rpcMethod, kit.InputOpt{Role: kit.InputRoleUtility, Placeholder: d.t("method")}).Key("rpc-method").Label(d.t("rpc.method.filter")).Style(s.Basis(0), s.Grow(1), s.MinWidth(0))
			kit.TextInputWith(&d.rpcConversation, kit.InputOpt{Role: kit.InputRoleUtility, Placeholder: d.t("conversation.id")}).Key("rpc-conversation").Label(d.t("rpc.conversation.filter")).Style(s.Basis(0), s.Grow(1), s.MinWidth(0))
		})
		ui.Row().Style(s.Gap(gap), s.Align(s.Center)).Children(func() {
			kit.Select(&d.rpcDirection, kit.SelectOpt{Options: selectOptions([]string{"", "sent", "received"}, []string{d.t("all.directions"), d.t("rpc.sent"), d.t("rpc.received")}), Label: d.t("direction"), Placeholder: d.t("direction"), Bordered: true}).Key("rpc-direction").Style(s.Height(height), s.Grow(1), s.Shrink(1), s.MinWidth(0))
			ui.DynamicOn(func() [2]bool {
				d.rpcChanged.Get()
				d.connectionChanged.Get()
				return [2]bool{d.rpcPaused, d.client == nil || d.clientStopped}
			}, func([2]bool) { d.rpcActionsView() })
		})
	})
	kit.Divider(kit.DividerHorizontal)
	// 2. 列表按序号复用行，筛选和接收新日志不替换输入框或详情区。
	filtered := ui.NewMemoFunc(func() []rpcRow {
		d.rpcChanged.Get()
		method, direction, conversation := strings.ToLower(d.rpcMethod.Get()), d.rpcDirection.Get(), d.rpcConversation.Get()
		var rows []rpcRow
		for _, row := range d.rpcRows {
			if method != "" && !strings.Contains(strings.ToLower(row.Method), method) || direction != "" && string(row.Frame.Direction) != direction || conversation != "" && row.ConversationID != conversation {
				continue
			}
			rows = append(rows, row)
		}
		return rows
	}, nil)
	ui.Show(func() bool { return len(filtered.Get()) > 0 }, func() {
		selected := ui.NewMemo(func() uint64 {
			for _, row := range filtered.Get() {
				if row.Frame.Sequence == d.rpcSelected {
					return d.rpcSelected
				}
			}
			return 0
		})
		viewport := ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Gap(0))
		viewport.Children(func() {
			wide := ui.NewMemo(func() bool { return viewport.Size().Get().Width >= rpcWideWidth })
			list := ui.List(filtered.Get, func(row rpcRow) uint64 { return row.Frame.Sequence }, func(row rpcRow, _ ui.ListRow) {
				ui.DynamicOn(func() [2]bool { return [2]bool{wide.Get(), selected.Get() == row.Frame.Sequence} }, func(state [2]bool) { d.rpcRowView(row, state[0]) })
			})
			list.Style(s.Padding(t.PanelListInset()), s.MinHeight(0), s.Dynamic(func() s.Attr {
				if selected.Get() == 0 {
					return s.Grow(1)
				}
				return s.Of(s.Height(min(float32(min(len(filtered.Get()), 5))*t.Metrics.ControlHeight+2*t.PanelListInset(), c.Size().Get().Height/4)), s.NoShrink(true))
			}))
			ui.DynamicOn(selected.Get, func(sequence uint64) {
				if sequence == 0 {
					return
				}
				for _, row := range filtered.Peek() {
					if row.Frame.Sequence == sequence {
						masked := maskRPCPayload(row.Frame.Payload)
						ui.Column().Key(sequence).Style(s.Grow(1), s.MinHeight(0)).Children(func() { d.jsonView("payload", "RPC", masked, kit.JSONOpt{HeightMode: kit.JSONFill}) })
						return
					}
				}
			})
		})
	}, func() {
		ui.DynamicOn(func() bool {
			return d.rpcMethod.Get() != "" || d.rpcDirection.Get() != "" || d.rpcConversation.Get() != ""
		}, func(hasFilter bool) {
			key := "rpc.none"
			if hasFilter {
				key = "rpc.noMatches"
			}
			kit.EmptyState(d.t(key), "")
		})
	})
}

// rpcActionsView 绘制 RPC 工具栏第二行的图标按钮：暂停或继续记录、清空、导出；暂停和清空直接更新 Client。
func (d *Desktop) rpcActionsView() {
	disabled := d.client == nil || d.clientStopped
	// 1. 暂停按钮保持同一个图标，按下态表示已暂停。
	label := d.t("pause")
	if d.rpcPaused {
		label = d.t("resume")
	}
	pause := kit.IconButtonWith(kit.IconPause, label, kit.IconButtonOpt{Size: kit.IconButtonToolbar, Active: d.rpcPaused, Tooltip: label}).Key("rpc-pause").Disabled(disabled)
	pause.OnClick(func() {
		paused, client := !d.rpcPaused, d.client
		server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
		d.tasks.Go(func() {
			err := client.SetRPCLogPaused(ctx, paused)
			d.window.Update(func() { d.handleRPCLogPaused(server, foreground, paused, err) })
		})
	})
	kit.IconButtonWith(kit.IconTrash, d.t("clear"), kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: d.t("clear")}).Key("rpc-clear").Disabled(disabled).OnClick(func() {
		client := d.client
		server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
		d.tasks.Go(func() {
			err := client.ClearRPCFrames(ctx)
			d.window.Update(func() { d.handleRPCLogCleared(server, foreground, err) })
		})
	})
	kit.IconButtonWith(kit.IconDownload, d.t("export.jsonl"), kit.IconButtonOpt{Size: kit.IconButtonToolbar, Tooltip: d.t("export.jsonl")}).Key("rpc-export").OnClick(d.exportRPC)
}

// handleRPCLogPaused 更新当前前台的暂停状态。
func (d *Desktop) handleRPCLogPaused(server *serverConnection, foreground uint64, paused bool, err error) {
	if !d.isForegroundServerRequest(server, foreground) {
		return
	}
	defer d.rpcChanged.Notify()
	if err != nil {
		d.rpcError = err
		return
	}
	d.rpcPaused = paused
}

// handleRPCLogCleared 清掉当前前台的日志行。
func (d *Desktop) handleRPCLogCleared(server *serverConnection, foreground uint64, err error) {
	if !d.isForegroundServerRequest(server, foreground) {
		return
	}
	defer d.rpcChanged.Notify()
	if err != nil {
		d.rpcError = err
		return
	}
	d.rpcFrames, d.rpcRows = nil, nil
}

// rpcWideWidth 是 RPC 行显示 ID、大小和耗时所需的最小面板宽度。
const rpcWideWidth = 560

// rpcRowView 绘制 28 高的 RPC 行：方向、方法、右侧时间；宽面板再加 #id、大小和耗时。
func (d *Desktop) rpcRowView(row rpcRow, wide bool) {
	// 1. 发送用强调色，接收用语法紫；出错帧的方法名用危险色。
	t := kit.GetTheme()
	label := fmt.Sprintf("%d %s %s  %d B", row.Frame.Sequence, row.Frame.Direction, row.Method, len(row.Frame.Payload))
	if row.Latency > 0 {
		label += fmt.Sprintf("  %d ms", row.Latency.Milliseconds())
	}
	button := ui.ButtonBase().Key(row.Frame.Sequence).Style(s.Height(t.Metrics.ControlHeight), s.Padding(0, t.Space(3)), s.Gap(t.Space(2)), s.Align(s.Center), s.Radius(t.Metrics.PanelListRadius)).Label(label)
	t.TextRole(button, kit.TextCode)
	kit.StylePanelListRow(button, d.rpcSelected == row.Frame.Sequence)
	button.Children(func() {
		glyph, glyphColor := "↑", t.Colors.Accent
		if row.Frame.Direction != runtimeclient.RPCSent {
			glyph, glyphColor = "↓", t.Syntax.Keyword
		}
		ui.Text(glyph).Style(s.Width(t.Space(4)), s.TextAlign(s.Center), s.NoShrink(true), s.TextColor(glyphColor))
		method := t.Colors.Text
		if row.IsError {
			method = t.Colors.Danger
		}
		ui.Text(row.Method).Style(s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(0), s.TextColor(method))
		muted := func(value string, width float32) {
			ui.Text(value).Style(s.SingleLine(true), s.NoShrink(true), s.Width(width), s.TextAlign(s.End), s.TextColor(t.Colors.TextTertiary))
		}
		muted(row.Frame.Time.Format("15:04:05.000"), t.Space(24))
		if !wide {
			return
		}
		id := ""
		if row.ID != "" {
			id = "#" + row.ID
		}
		muted(id, t.Space(12))
		muted(fmt.Sprintf("%d B", len(row.Frame.Payload)), t.Space(16))
		latency := ""
		if row.Latency > 0 {
			latency = fmt.Sprintf("%d ms", row.Latency.Milliseconds())
		}
		muted(latency, t.Space(16))
	})
	button.OnClick(func() {
		d.rpcSelected = row.Frame.Sequence
		d.rpcChanged.Notify()
	})
}

// pairRPCFrames 使用连接编号和请求 ID 配对，重连 ID 重用不串记录。
func pairRPCFrames(frames []runtimeclient.RPCFrame) []rpcRow {
	requests := map[string]rpcRow{}
	rows := make([]rpcRow, 0, len(frames))
	for _, frame := range frames {
		var payload struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				ConversationID string `json:"conversation_id"`
			} `json:"params"`
			Error json.RawMessage `json:"error"`
		}
		_ = json.Unmarshal(frame.Payload, &payload)
		row := rpcRow{Frame: frame, Method: payload.Method, ConversationID: payload.Params.ConversationID, ID: strings.Trim(string(payload.ID), `"`), IsError: len(payload.Error) > 0}
		key := fmt.Sprintf("%d:%s", frame.ConnectionID, payload.ID)
		if len(payload.ID) > 0 {
			if frame.Direction == runtimeclient.RPCSent {
				requests[key] = row
			} else if request, found := requests[key]; found {
				row.Method = request.Method
				row.ConversationID = request.ConversationID
				row.Latency = frame.Time.Sub(request.Frame.Time)
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// maskRPCPayload 只替换凭据字符串的源码范围，保留其他字段的顺序和字面量。
func maskRPCPayload(data []byte) json.RawMessage {
	if !json.Valid(data) {
		return json.RawMessage(`"Invalid RPC payload"`)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var out bytes.Buffer
	var copied int64
	var scan func(bool)
	scan = func(secret bool) {
		start := decoder.InputOffset()
		token, _ := decoder.Token()
		switch value := token.(type) {
		case json.Delim:
			for decoder.More() {
				key := ""
				if value == '{' {
					name, _ := decoder.Token()
					key = strings.ToLower(name.(string))
				}
				scan(key == "api_key" || key == "token" || key == "authorization")
			}
			_, _ = decoder.Token()
		case string:
			if secret && value != "" {
				for data[start] != '"' {
					start++
				}
				out.Write(data[copied:start])
				out.WriteString(`"••••••"`)
				copied = decoder.InputOffset()
			}
		}
	}
	scan(false)
	if copied == 0 {
		return data
	}
	out.Write(data[copied:])
	return out.Bytes()
}

// exportRPC 打开系统保存对话框，保存 JSONL 后显示分享提醒。
func (d *Desktop) exportRPC() {
	// 1. 固定用户点击时的脱敏副本，再打开系统保存对话框。
	var data strings.Builder
	for _, frame := range d.rpcFrames {
		line, _ := json.Marshal(struct {
			ConnectionID, Sequence uint64
			Time                   time.Time
			Direction              runtimeclient.RPCDirection
			Payload                json.RawMessage
		}{frame.ConnectionID, frame.Sequence, frame.Time, frame.Direction, maskRPCPayload(frame.Payload)})
		data.Write(line)
		data.WriteByte('\n')
	}
	content := data.String()
	win := d.window
	parent, _ := win.(*mygo.Window)
	d.tasks.Go(func() {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: parent, DefaultPath: "openvaala-rpc.jsonl"})
		// 2. 用户选定位置后保存，成功时提醒检查导出的内容。
		if err == nil {
			if path == "" {
				return
			}
			err = os.WriteFile(path, []byte(content), 0600)
		}
		win.Update(func() {
			if d.closed {
				return
			}
			if err != nil {
				d.showFailure(err)
				return
			}
			d.showSuccess(d.t("rpc.export.done"), "")
		})
	})
}
