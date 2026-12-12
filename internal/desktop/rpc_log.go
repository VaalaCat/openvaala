package desktop

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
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
	client := d.client
	server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
	d.tasks.Go(func() {
		frames, err := client.GetRPCFrames(ctx)
		d.window.Update(func() {
			if !d.isForegroundServerRequest(server, foreground) {
				return
			}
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
func (d *Desktop) rpcLogView(c *ui.Context) {
	// 1. 工具栏两行各 36 高：第一行是两个筛选框，第二行是方向下拉加图标按钮，360 宽的 Dock 里输入框也不会被挤窄。
	t := kit.GetTheme(c)
	ui.Column(c).Shrink(0).Gap(0).Children(func() {
		ui.Row(c).Height(t.Metrics.HeaderHeight).Shrink(0).Padding(0, t.Space(3)).Gap(t.Space(2)).AlignItems(ui.Center).Children(func() {
			kit.TextInput(c.Key("rpc-method"), &d.rpcMethod).Label(d.t("rpc.method.filter")).Placeholder(d.t("method")).Grow(1).MinWidth(0)
			kit.TextInput(c.Key("rpc-conversation"), &d.rpcConversation).Label(d.t("rpc.conversation.filter")).Placeholder(d.t("conversation.id")).Grow(1).MinWidth(0)
		})
		ui.Row(c).Height(t.Metrics.HeaderHeight).Shrink(0).Padding(0, t.Space(1), 0, t.Space(3)).Gap(t.Space(1)).AlignItems(ui.Center).Children(func() {
			kit.Select(c.Key("rpc-direction"), &d.rpcDirection, kit.SelectOpt{Options: selectOptions([]string{"", "sent", "received"}, []string{d.t("all.directions"), d.t("rpc.sent"), d.t("rpc.received")}), Label: d.t("direction"), Placeholder: d.t("direction"), Bordered: true}).Changed()
			ui.Spacer(c)
			d.rpcActionsView(c)
		})
	})
	kit.Divider(c, kit.DividerHorizontal)
	filtered := []rpcRow{}
	for _, row := range d.rpcRows {
		if d.rpcMethod != "" && !strings.Contains(strings.ToLower(row.Method), strings.ToLower(d.rpcMethod)) {
			continue
		}
		if d.rpcDirection != "" && string(row.Frame.Direction) != d.rpcDirection {
			continue
		}
		if d.rpcConversation != "" && row.ConversationID != d.rpcConversation {
			continue
		}
		filtered = append(filtered, row)
	}
	if len(filtered) == 0 {
		key := "rpc.none"
		if d.rpcMethod != "" || d.rpcDirection != "" || d.rpcConversation != "" {
			key = "rpc.noMatches"
		}
		kit.EmptyState(c, d.t(key), "")
		return
	}
	var selected *rpcRow
	for i := range filtered {
		if filtered[i].Frame.Sequence == d.rpcSelected {
			selected = &filtered[i]
			break
		}
	}
	d.rpcList.Key = func(i int) any { return filtered[i].Frame.Sequence }
	// 2. 选中的帧借用剩余高度；帧列表与详情各自滚动，不相互嵌套。
	isWide := d.rpcListWidth >= rpcWideWidth
	list := ui.List(c.Key(fmt.Sprintf("rpc-frames-%t", isWide)), &d.rpcList, len(filtered), func(i int) {
		d.rpcRowView(c, filtered[i], isWide)
	})
	if selected == nil {
		panelListViewport(list, 0)
	} else {
		_, h := c.Size()
		list.Height(min(float32(min(len(filtered), 5))*t.Metrics.ControlHeight, h/4)).Shrink(0).Padding(0)
		root := ui.Column(c.Key(selected.Frame.Sequence)).Grow(1).MinHeight(0)
		raw := string(selected.Frame.Payload)
		source := ui.Local(root, rpcMaskedSourceKey{}, func() rpcMaskedSource { return rpcMaskedSource{} })
		if source.Raw != raw || source.Masked == nil {
			*source = rpcMaskedSource{Raw: raw, Masked: maskRPCPayload(selected.Frame.Payload)}
		}
		root.Children(func() { d.jsonView(c, "payload", "RPC", source.Masked, kit.JSONOpt{HeightMode: kit.JSONFill}) })
	}
	d.rpcListWidth = list.Bounds().W
}

// rpcActionsView 绘制 RPC 工具栏第二行的图标按钮：暂停或继续记录、清空、导出；暂停和清空直接更新 Client。
func (d *Desktop) rpcActionsView(c *ui.Context) {
	disabled := d.client == nil || d.clientStopped
	label, icon := d.t("pause"), kit.IconCirclePause
	if d.rpcPaused {
		label, icon = d.t("resume"), kit.IconPlay
	}
	pause := kit.IconButtonWith(c.Key("rpc-pause"), icon, label, kit.IconButtonOpt{Active: d.rpcPaused, Tooltip: label}).Disabled(disabled)
	if pause.Clicked() {
		paused, client := !d.rpcPaused, d.client
		server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
		d.tasks.Go(func() {
			err := client.SetRPCLogPaused(ctx, paused)
			d.window.Update(func() { d.handleRPCLogPaused(server, foreground, paused, err) })
		})
	}
	if kit.IconButtonTip(c.Key("rpc-clear"), kit.IconTrash, d.t("clear")).Disabled(disabled).Clicked() {
		client := d.client
		server, foreground, ctx := d.serverConnection, d.foregroundRequest, cmp.Or(d.foregroundCtx, d.ctx)
		d.tasks.Go(func() {
			err := client.ClearRPCFrames(ctx)
			d.window.Update(func() { d.handleRPCLogCleared(server, foreground, err) })
		})
	}
	if kit.IconButtonTip(c.Key("rpc-export"), kit.IconDownload, d.t("export.jsonl")).Clicked() {
		d.exportRPC()
	}
}

// handleRPCLogPaused 更新当前前台的暂停状态。
func (d *Desktop) handleRPCLogPaused(server *serverConnection, foreground uint64, paused bool, err error) {
	if !d.isForegroundServerRequest(server, foreground) {
		return
	}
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
	if err != nil {
		d.rpcError = err
		return
	}
	d.rpcFrames, d.rpcRows = nil, nil
}

// rpcWideWidth 是 RPC 行显示 ID、大小和耗时所需的最小面板宽度。
const rpcWideWidth = 560

// rpcRowView 绘制 28 高的 RPC 行：方向、方法、右侧时间；宽面板再加 #id、大小和耗时。
func (d *Desktop) rpcRowView(c *ui.Context, row rpcRow, wide bool) {
	// 1. 发送用强调色，接收用语法紫；出错帧的方法名用危险色。
	t := kit.GetTheme(c)
	label := fmt.Sprintf("%d %s %s  %d B", row.Frame.Sequence, row.Frame.Direction, row.Method, len(row.Frame.Payload))
	if row.Latency > 0 {
		label += fmt.Sprintf("  %d ms", row.Latency.Milliseconds())
	}
	button := ui.ButtonBase(c.Key(row.Frame.Sequence)).Height(t.Metrics.ControlHeight).Padding(0, t.Space(3)).Gap(t.Space(2)).AlignItems(ui.Center).Radius(t.Metrics.PanelListRadius).Label(label)
	t.TextRole(button, kit.TextCode)
	kit.StylePanelListRow(c, button, d.rpcSelected == row.Frame.Sequence)
	button.Children(func() {
		glyph, glyphColor := "↑", t.Colors.Accent
		if row.Frame.Direction != runtimeclient.RPCSent {
			glyph, glyphColor = "↓", t.Syntax.Keyword
		}
		ui.Text(c, glyph).Width(t.Space(4)).TextAlign(ui.Center).Shrink(0).TextColor(glyphColor)
		method := t.Colors.Text
		if row.IsError {
			method = t.Colors.Danger
		}
		ui.Text(c, row.Method).SingleLine().Grow(1).Shrink(1).MinWidth(0).TextColor(method)
		muted := func(value string, width float32) {
			ui.Text(c, value).SingleLine().Shrink(0).Width(width).TextAlign(ui.End).TextColor(t.Colors.Placeholder)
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
	if button.Clicked() {
		d.rpcSelected = row.Frame.Sequence
	}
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

// exportRPC 由用户明确选择文件位置，取消不报保存失败。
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
		if err == nil && path != "" {
			err = os.WriteFile(path, []byte(content), 0600)
		}
		win.Update(func() {
			if !d.closed && err != nil {
				d.showFailure(err)
			}
		})
	})
}
