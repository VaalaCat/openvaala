package app

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"path"

	"github.com/VaalaCat/go-desktop/frame"
	kit "github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtime"
)

// remoteServer 是 App 本地保存的一台远端 Runtime Server 档案。
type remoteServer struct {
	ID       string  `json:"id"`
	Name     string  `json:"name,omitempty"`
	NodeAddr *string `json:"node_addr,omitempty"`
	URL      string  `json:"url"`
	Token    string  `json:"token,omitempty"`
}

// UIMode 选择同一窗口内显示的界面。
type UIMode string

const (
	UIModeNative             UIMode = "native"
	UIModeWebView            UIMode = "webview"
	desktopMinSize                  = 240
	defaultDesktopColorDepth        = frame.ColorDepthRGB565
)

type preferences struct {
	UIMode                   UIMode                   `json:"ui_mode"`
	ActiveConversationID     string                   `json:"active_conversation_id,omitempty"`
	ActiveConversationServer string                   `json:"active_conversation_server,omitempty"`
	BrowserStream            browserStreamPreferences `json:"browser_stream"`
	DesktopDirectTouch       bool                     `json:"desktop_direct_touch,omitempty"`
	DesktopRemoteIME         bool                     `json:"desktop_remote_ime,omitempty"`
	DesktopReverseScroll     bool                     `json:"desktop_reverse_scroll,omitempty"`
	DesktopTransferSize      string                   `json:"desktop_transfer_size,omitempty"`
	DesktopQuality           string                   `json:"desktop_quality,omitempty"`
	DesktopColorDepth        frame.ColorDepth         `json:"desktop_color_depth,omitempty"`
	LinkOpenBehavior         string                   `json:"link_open_behavior"`
	Language                 string                   `json:"language"`
	Theme                    string                   `json:"theme"`
	Style                    string                   `json:"style"`
	Palette                  string                   `json:"palette"`
	LineSpacing              float32                  `json:"line_spacing"`
	RowDensity               int                      `json:"row_density"`
	BodyFontSize             int                      `json:"body_font_size"`
	CodeFontSize             int                      `json:"code_font_size"`
	TerminalFontSize         int                      `json:"terminal_font_size"`
	BodyFont                 string                   `json:"body_font"`
	TitleFont                string                   `json:"title_font"`
	TrajectoryDetailWidth    float32                  `json:"trajectory_detail_width,omitempty"`
	JSONWrap                 bool                     `json:"json_wrap,omitempty"`
	ProcessAggregation       processAggregation       `json:"process_aggregation"`
	// NotifyOnFinish 为真时，窗口不在前台的对话完成后发系统通知。
	NotifyOnFinish bool               `json:"notify_on_finish"`
	Width          int                `json:"width,omitempty"`
	Height         int                `json:"height,omitempty"`
	WindowPinned   bool               `json:"window_pinned,omitempty"`
	Workspace      kit.WorkspaceState `json:"workspace"`
	// ActiveServer 为空或 "local" 表示连接本机 serve，否则为 RemoteServers 中的服务器 ID。
	ActiveServer         string                                                     `json:"active_server,omitempty"`
	RemoteServers        []remoteServer                                             `json:"remote_servers,omitempty"`
	ThisComputer         map[string]thisComputerLink                                `json:"this_computer,omitempty"`
	AgentCreatedOrder    bool                                                       `json:"agent_created_order,omitempty"`
	ShowBackgroundAgents bool                                                       `json:"show_background_agents,omitempty"`
	SidebarView          string                                                     `json:"sidebar_view,omitempty"`
	HiddenServers        []string                                                   `json:"hidden_servers,omitempty"`
	ProjectExpanded      map[string]bool                                            `json:"project_expanded,omitempty"`
	ProjectManualOrder   []string                                                   `json:"project_manual_order,omitempty"`
	ConversationLayouts  map[string]map[defs.ConversationID]savedConversationLayout `json:"conversation_layouts,omitempty"`
}

// browserStreamPreferences 保存新开浏览器的画质和接入帧率。
type browserStreamPreferences struct {
	Quality int `json:"quality"`
	MaxFPS  int `json:"max_fps"`
}

// savedConversationLayout 只保存分屏树和右栏跟随的会话。
type savedConversationLayout struct {
	Root          *savedDesktopPane `json:"root"`
	DockSessionID defs.SessionID    `json:"dock_session_id"`
}

// savedDesktopPane 保存分支尺寸或叶子上的标签和选中项。
type savedDesktopPane struct {
	Direction        kit.SplitDirection `json:"direction,omitempty"`
	Ratio            float32            `json:"ratio,omitempty"`
	First            *savedDesktopPane  `json:"first,omitempty"`
	Second           *savedDesktopPane  `json:"second,omitempty"`
	Tabs             []savedDesktopTab  `json:"tabs,omitempty"`
	SelectedTabIndex int                `json:"selected_tab_index,omitempty"`
}

// savedDesktopTab 保存主标签身份、子会话身份或原终端的接入信息。
type savedDesktopTab struct {
	// BrowserSession 是浏览器标签页选择的会话名。
	BrowserSession string                 `json:"browser_session,omitempty"`
	Location       *defs.FileLocation     `json:"location,omitempty"`
	Change         *runtime.GitFileChange `json:"change,omitempty"`
	Kind           string                 `json:"kind"`
	SessionID      defs.SessionID         `json:"session_id,omitempty"`
	TerminalID     string                 `json:"terminal_id,omitempty"`
	ExecutorID     string                 `json:"executor_id,omitempty"`
	Directory      string                 `json:"directory,omitempty"`
}

// processAggregation 保存按类别选择的对话过程聚合开关。
type processAggregation struct {
	Reasoning        bool `json:"reasoning"`
	Tools            bool `json:"tools"`
	ProgressReplies  bool `json:"progress_replies"`
	SubagentMessages bool `json:"subagent_messages"`
}

// 右 Dock 的面板 ID。
const (
	panelFiles   = "files"
	panelAgent   = "agent"
	panelContext = "context"
	panelRPC     = "rpc"
	panelDebug   = "debug"
)

// 右 Dock 的面板 ID 按状态栏按钮顺序排列。
var rightPanelIDs = []string{panelAgent, panelContext, panelRPC, panelDebug, panelFiles}

func defaultPreferences() preferences {
	return preferences{
		UIMode:           UIModeNative,
		BrowserStream:    browserStreamPreferences{Quality: 85, MaxFPS: 30},
		LinkOpenBehavior: "ask", SidebarView: "directory", Language: "zh-CN", Theme: "system", Style: defaultStyle, Palette: defaultPalette, NotifyOnFinish: true, Width: 1280, Height: 820,
		ProcessAggregation: processAggregation{Reasoning: true, Tools: true, SubagentMessages: true},
		Workspace:          kit.WorkspaceState{SidebarOpen: true, Right: kit.DockState{Open: true, ActivePanel: panelAgent}},
	}
}

// isValidWorkspace 已保存的工作台布局是否只引用现有面板且尺寸不为负？
func isValidWorkspace(state kit.WorkspaceState) bool {
	return state.SidebarWidth >= 0 && state.Right.Size >= 0 && state.Bottom.Size >= 0 &&
		slices.Contains(rightPanelIDs, state.Right.ActivePanel)
}

// loadPreferences 读取本机偏好；无文件时使用默认值。
func (d *Desktop) loadPreferences() error {
	if d.isMobile() {
		d.preferences.Workspace.Right.Open = false
	}
	// 1. 读取完整文件，损坏时保留默认值。
	if d.preferencesPath == "" {
		return nil
	}
	data, err := os.ReadFile(d.preferencesPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		d.preferencesBroken = true
		return err
	}
	defaults := defaultPreferences()
	if d.isMobile() {
		defaults.Workspace.Right.Open = false
	}
	p := defaults
	if err = json.Unmarshal(data, &p); err != nil {
		d.preferencesBroken = true
		return err
	}
	for _, size := range []*int{&p.BodyFontSize, &p.CodeFontSize} {
		if *size != 0 {
			*size = max(10, min(24, *size))
		}
	}
	if p.TerminalFontSize != 0 {
		p.TerminalFontSize = max(kit.TerminalFontSizeMin, min(kit.TerminalFontSizeMax, p.TerminalFontSize))
	}
	if p.LineSpacing != .9 && p.LineSpacing != 1.15 {
		p.LineSpacing = 0
	}
	if p.RowDensity < -1 || p.RowDensity > 1 {
		p.RowDensity = 0
	}
	if p.UIMode != UIModeWebView {
		p.UIMode = UIModeNative
	}
	if d.isMobile() {
		p.Width, p.Height = defaults.Width, defaults.Height
	}
	if !slices.Contains(rightPanelIDs, p.Workspace.Right.ActivePanel) {
		p.Workspace.Right.ActivePanel = panelAgent
	}
	if p.Width < desktopMinSize || p.Height < desktopMinSize || p.Width > 16384 || p.Height > 16384 || !isValidWorkspace(p.Workspace) || (p.Theme != "system" && p.Theme != "light" && p.Theme != "dark") || (p.Language != "zh-CN" && p.Language != "en") {
		d.preferencesBroken = true
		return fmt.Errorf("invalid desktop preferences; original file preserved")
	}
	if p.LinkOpenBehavior != "system" && p.LinkOpenBehavior != "workspace" {
		p.LinkOpenBehavior = "ask"
	}
	if !slices.Contains(browserQualities[:], p.BrowserStream.Quality) {
		p.BrowserStream.Quality = defaults.BrowserStream.Quality
	}
	if !slices.Contains(browserFrameRates[:], p.BrowserStream.MaxFPS) {
		p.BrowserStream.MaxFPS = defaults.BrowserStream.MaxFPS
	}
	p.Workspace.Bottom = kit.DockState{}
	for _, layouts := range p.ConversationLayouts {
		for _, layout := range layouts {
			if !layout.isValid() {
				d.preferencesBroken = true
				return fmt.Errorf("invalid conversation layout; original file preserved")
			}
		}
	}
	// 2. 分别在内存中归一未知的样式和配色。
	if !slices.ContainsFunc(kit.StylePresets(), func(preset kit.StylePreset) bool { return preset.ID == p.Style }) {
		p.Style = defaultStyle
	}
	if !slices.ContainsFunc(kit.PalettePresets(), func(preset kit.PalettePreset) bool { return preset.ID == p.Palette }) {
		p.Palette = defaultPalette
	}
	// 3. 跳过无效或重复的档案 ID，保留无法解析的地址供用户修正。
	if len(p.RemoteServers) > 0 {
		validServers := make([]remoteServer, 0, len(p.RemoteServers))
		seenIDs := make(map[string]bool, len(p.RemoteServers))
		for _, server := range p.RemoteServers {
			server.ID = strings.TrimSpace(server.ID)
			server.Name = strings.TrimSpace(server.Name)
			if server.ID == "" || server.ID == localServerID || seenIDs[server.ID] {
				continue
			}
			if input, err := parseRemoteServerInput(server.URL, server.Token); err == nil {
				server.URL, server.Token = input.URL, input.Token
			}
			seenIDs[server.ID] = true
			validServers = append(validServers, server)
		}
		p.RemoteServers = validServers
	}
	p.ActiveServer = strings.TrimSpace(p.ActiveServer)
	if p.ActiveServer != "" && p.ActiveServer != localServerID && !slices.ContainsFunc(p.RemoteServers, func(s remoteServer) bool { return s.ID == p.ActiveServer }) {
		p.ActiveServer = ""
	}
	if p.SidebarView != "time" {
		p.SidebarView = "directory"
	}
	d.preferences = p
	return nil
}

// savePreferences 原子替换本机偏好文件。
func (d *Desktop) savePreferences() error {
	// 1. 编码本次内存偏好并写临时文件。
	if d.preferencesPath == "" {
		return nil
	}
	if d.preferencesBroken {
		return fmt.Errorf("app preferences file could not be loaded; original file preserved")
	}
	// 每次保存从实际工作区读取，未进入过的布局沿用磁盘值。
	for key, workspace := range d.openedConversations {
		if key.ServerID == "" || key.ConversationID == "" {
			continue
		}
		if d.preferences.ConversationLayouts == nil {
			d.preferences.ConversationLayouts = make(map[string]map[defs.ConversationID]savedConversationLayout)
		}
		if d.preferences.ConversationLayouts[key.ServerID] == nil {
			d.preferences.ConversationLayouts[key.ServerID] = make(map[defs.ConversationID]savedConversationLayout)
		}
		d.preferences.ConversationLayouts[key.ServerID][key.ConversationID] = workspace.getSavedLayout()
	}
	// 2. 设置页临时收起的右 Dock、临时显示的侧栏不算用户的选择，按原来的值保存。
	d.rememberNativeConversation()
	saved := d.preferences
	if d.isMobile() {
		saved.Width, saved.Height = 0, 0
	}
	if d.rightDockHiddenBySettings {
		saved.Workspace.Right.Open = true
	}
	if d.sidebarShownBySettings {
		saved.Workspace.SidebarOpen = false
	}
	data, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(d.preferencesPath)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".preferences-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	// 2. 将已写完的文件替换为偏好文件。
	if err := os.Rename(f.Name(), d.preferencesPath); err != nil {
		return err
	}
	d.publishAppState()
	return nil
}

// queueLayoutSave 合并连续的拖动和选择；到期保存窗口线程上的最新布局。
func (d *Desktop) queueLayoutSave() {
	if d.layoutSaveQueued || d.preferencesPath == "" || d.window == nil || d.preferencesBroken {
		return
	}
	d.layoutSaveQueued = true
	ctx, win := d.ctx, d.window
	d.tasks.Go(func() {
		timer := time.NewTimer(180 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-timer.C:
			win.Update(func() {
				d.layoutSaveQueued = false
				if !d.closed {
					d.savePreferencesWithToast()
				}
			})
		}
	})
}

// getSavedLayout 只导出可恢复的标签，暂未收到 ID 的终端不占磁盘布局。
func (c *desktopConversation) getSavedLayout() savedConversationLayout {
	var save func(*desktopPane) *savedDesktopPane
	save = func(pane *desktopPane) *savedDesktopPane {
		if pane.direction != "" {
			first, second := save(pane.first), save(pane.second)
			if first == nil || second == nil {
				return cmp.Or(first, second)
			}
			return &savedDesktopPane{Direction: pane.direction, Ratio: pane.ratio, First: first, Second: second}
		}
		saved := &savedDesktopPane{}
		for i, item := range pane.tabs {
			var desc savedDesktopTab
			switch tab := item.(type) {
			case *sessionTab:
				if tab.sessionID == c.record.RootSessionID {
					desc.Kind = "conversation"
				} else {
					desc.Kind, desc.SessionID = "session", tab.sessionID
				}
			case *fileTab:
				desc.Kind, desc.Location = "file", &tab.location
			case *diffTab:
				desc.Kind, desc.Location, desc.Change = "diff", &tab.location, &tab.change
			case *browserTab:
				desc = savedDesktopTab{Kind: "browser", ExecutorID: tab.executorID, BrowserSession: tab.sessionName}
			case *remoteDesktopTab:
				desc = savedDesktopTab{Kind: "desktop", ExecutorID: tab.executorID}
			case *terminalTab:
				if tab.terminalID == "" {
					continue
				}
				desc = savedDesktopTab{Kind: "terminal", TerminalID: tab.terminalID, ExecutorID: tab.executorID, Directory: tab.directory}
			}
			if i <= pane.selectedTabIndex {
				saved.SelectedTabIndex = len(saved.Tabs)
			}
			saved.Tabs = append(saved.Tabs, desc)
		}
		if len(saved.Tabs) == 0 {
			return nil
		}
		return saved
	}
	return savedConversationLayout{Root: save(c.layout), DockSessionID: c.lastSessionTab.sessionID}
}

// restoreLayout 用原主标签和保存的描述重建首次进入时的分屏。
func (d *Desktop) restoreLayout(conversation *desktopConversation, saved savedConversationLayout) {
	root := conversation.getRootSessionTab()
	documents := map[defs.FileLocation]*fileDocument{}
	var restore func(*savedDesktopPane) *desktopPane
	restore = func(saved *savedDesktopPane) *desktopPane {
		pane := &desktopPane{direction: saved.Direction, ratio: saved.Ratio, selectedTabIndex: saved.SelectedTabIndex}
		if saved.Direction != "" {
			pane.first, pane.second = restore(saved.First), restore(saved.Second)
			return pane
		}
		for _, desc := range saved.Tabs {
			switch desc.Kind {
			case "conversation":
				pane.tabs = append(pane.tabs, root)
			case "session":
				pane.tabs = append(pane.tabs, newSessionTab(conversation, desc.SessionID, root.readingRequest))
			case "file":
				doc := documents[*desc.Location]
				if doc == nil {
					doc = &fileDocument{}
					documents[*desc.Location] = doc
				}
				pane.tabs = append(pane.tabs, &fileTab{workspace: conversation, location: *desc.Location, fileDocument: doc})
			case "diff":
				pane.tabs = append(pane.tabs, &diffTab{workspace: conversation, location: *desc.Location, change: *desc.Change})
			case "browser":
				pane.tabs = append(pane.tabs, &browserTab{workspace: conversation, executorID: desc.ExecutorID, sessionName: desc.BrowserSession})
			case "desktop":
				pane.tabs = append(pane.tabs, newRemoteDesktopTab(conversation, desc.ExecutorID))
			case "terminal":
				tab := newTerminalTab(conversation, desc.ExecutorID, desc.Directory)
				tab.terminalID, tab.phase = desc.TerminalID, terminalReconnecting
				pane.tabs = append(pane.tabs, tab)
			}
		}
		return pane
	}
	conversation.layout = restore(saved.Root)
	conversation.lastSessionTab = cmp.Or(conversation.getSessionTab(conversation.record.ID, saved.DockSessionID), root)
	conversation.selectedPane, _ = conversation.getSessionPane(conversation.lastSessionTab.sessionID)
	conversation.tabListChanged.Notify()
}

// isValid 布局是否包含唯一的根标签和可读取的分割与标签位置？
func (layout savedConversationLayout) isValid() bool {
	roots := 0
	sessions, terminals := map[defs.SessionID]bool{}, map[string]bool{}
	var valid func(*savedDesktopPane) bool
	valid = func(pane *savedDesktopPane) bool {
		if pane == nil {
			return false
		}
		switch pane.Direction {
		case kit.SplitRow, kit.SplitColumn:
			return pane.Ratio >= 0 && pane.Ratio <= 100 && len(pane.Tabs) == 0 && valid(pane.First) && valid(pane.Second)
		case "":
			if pane.First != nil || pane.Second != nil || pane.SelectedTabIndex < 0 || pane.SelectedTabIndex >= len(pane.Tabs) {
				return false
			}
			for _, tab := range pane.Tabs {
				switch tab.Kind {
				case "conversation":
					roots++
				case "session":
					if tab.SessionID == "" || sessions[tab.SessionID] {
						return false
					}
					sessions[tab.SessionID] = true
				case "file", "diff":
					loc := tab.Location
					if loc == nil || loc.ConversationID == "" || loc.SessionID == "" || !validFilePath(loc.Path) {
						return false
					}
					if tab.Kind == "diff" {
						if tab.Change == nil || tab.Change.Path != loc.Path {
							return false
						}
						switch tab.Change.Kind {
						case "added", "modified", "deleted", "untracked":
						case "renamed":
							if !validFilePath(tab.Change.OldPath) {
								return false
							}
						default:
							return false
						}
					}
				case "browser":
					if tab.BrowserSession == "" || tab.ExecutorID == "" {
						return false
					}
				case "desktop":
					if tab.ExecutorID == "" {
						return false
					}
				case "terminal":
					if tab.TerminalID == "" || terminals[tab.TerminalID] {
						return false
					}
					terminals[tab.TerminalID] = true
				default:
					return false
				}
			}
			return true
		}
		return false
	}
	return valid(layout.Root) && roots == 1
}

func validFilePath(p string) bool {
	return p != "" && p != "." && p != ".." && !strings.HasPrefix(p, "../") && !path.IsAbs(p) && path.Clean(p) == p
}
