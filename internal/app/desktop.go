// Package app 绘制原生工作台并连接本机 Runtime Server。
package app

import (
	"context"
	"errors"
	"fmt"
	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/mygo-kit"
	_ "github.com/VaalaCat/mygo/locales/zh-Hans"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/config"
	"github.com/VaalaCat/openvaala/internal/localruntime"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/hook"
	"github.com/VaalaCat/openvaala/pkg/httpclient"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/world"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// desktopWindow 是工作台绘制、接收异步回执和控制窗口所用的 MyGo 窗口接口。
type desktopWindow interface {
	Update(func())
	IsFocused() bool
	Restore()
	Show()
	Focus()
	Close()
}

// Desktop 在窗口主线程持有阅读内容、编辑草稿和界面选择。
type Desktop struct {
	mobilePlatform      *bool
	localRuntime        atomic.Pointer[localruntime.LocalRuntime]
	uiMode              ui.Signal[UIMode]
	embeddedWebView     *mygo.WebView
	webviewChanged      ui.Signal[struct{}]
	webviewProxy        *webviewProxy
	appState            *mygo.Event[AppBootstrap]
	suspended           bool
	restoreConversation bool
	// linkPicker 保存对话网页链接选择器的目标和指针位置。
	linkPicker   ui.Signal[*conversationLink]
	linkPosition ui.Point
	// 业务数据由窗口线程原地修改。绑定用 Get 订阅所需区域，事件或 window.Update 回调在修改后 Notify。
	navigationChanged    ui.Signal[struct{}] // 页面、工作区或前台服务器切换。
	connectionChanged    ui.Signal[struct{}] // 连接状态、错误与线路变化。
	sidebarChanged       ui.Signal[struct{}] // 项目、会话列表和未读标记变化。
	filesChanged         ui.Signal[struct{}] // 文件树、文档和差异变化。
	terminalChanged      ui.Signal[struct{}] // 终端状态与标题变化。
	browserChanged       ui.Signal[struct{}] // 浏览器内容与控制状态变化。
	settingsChanged      ui.Signal[struct{}] // 设置列表和表单结构变化。
	settingsDraftChanged ui.Signal[struct{}] // 草稿输入只更新校验、按钮和页头。
	dialogsChanged       ui.Signal[struct{}] // 弹窗开关与目标变化。
	appearanceChanged    ui.Signal[struct{}] // 主题、字体与语言变化。
	rpcChanged           ui.Signal[struct{}] // 日志和记录状态变化。
	visibilityChanged    ui.Signal[struct{}] // 窗口显示、隐藏或最小化。
	toastsChanged        ui.Signal[struct{}] // 新通知入队。
	// windowHidden 表示窗口隐藏或最小化。
	windowHidden bool
	// browserWorkspace 是上次检查可见性时显示的对话。
	browserWorkspace    *desktopConversation
	settingsExpanded    map[string]bool
	opt                 DesktopOpt
	window              desktopWindow
	ctx                 context.Context
	cancel              context.CancelFunc
	tasks               sync.WaitGroup
	serverConnections   map[string]*serverConnection
	retiringConnections []<-chan struct{}
	// 右侧引用选中档案在连接池里的同一个连接。
	*serverConnection
	foregroundCtx                 context.Context
	cancelForeground              context.CancelFunc
	foregroundRequest             uint64
	sidebarSource                 string
	sidebarSearchOpen             bool
	sidebarSearchCancel           context.CancelFunc
	sidebarSearchCtx              context.Context
	sidebarSearchHighlight        draftKey
	sidebarSearchFocus            bool
	newLocationPinned             bool
	localServer                   remoteServer
	serverMenuOpen                bool
	serverOverride                *remoteServer
	defaultRemote                 *remoteServer
	startTargetError              error
	serversDialogOpen             bool
	serverFormOpen                bool
	serverForm                    serverFormDraft
	serverDeleteConfirmID         string
	serverTestPending             bool
	serverTestSuccess             string
	serverTestError               error
	serverTestCancel              context.CancelFunc
	serverTestRequest             uint64
	preferences                   preferences
	translations                  map[string]map[string]string
	preferencesPath               string
	closed                        bool
	allowClose                    bool
	confirmExit                   ui.Signal[bool]
	commandPaletteOpen            ui.Signal[bool]
	shownRightPanel               string
	shownPanelSession             *sessionTab
	page                          string
	preferencesBroken             bool
	conversationSearch            string
	archived                      bool
	pendingToasts                 []kit.ToastOpt
	workspace                     *desktopConversation
	openedConversations           map[draftKey]*desktopConversation
	opening                       *conversationOpening
	readingSequence               uint64
	layoutSaveQueued              bool
	draftProbe                    *runtime.AgentOptionsRequest
	draftOptions                  []defs.ExternalOptionSelection
	importDialog                  *sessionImportDialog
	draftCatalogLocation          runtime.ExternalAgentLocation
	conversationList              *ui.ListElement[sidebarRow, string]
	parkedDrafts                  map[draftKey]*conversationDraft
	newModel                      string
	newEffort                     string
	newAgent                      string
	executorConfigs               []defs.ExecutorConfig
	executorConfigsLoading        bool
	executorConfigsError          error
	sshConfigHosts                []defs.SSHConfigHost
	sshConfigHostsLoaded          bool
	sshImportSelected             string
	executorDraft                 *executorDraft
	executorBaseline              *executorDraft
	executorBeforeAdd             *executorDraft
	executorSaving                bool
	executorError                 error
	executorTesting               bool
	executorTestSuccess           string
	executorTestError             error
	executorTestRequest           uint64
	newExecutor                   string
	newDirectory                  string
	directoryError                error
	directoryRequest              uint64
	directoryListing              directoryListing
	directoryEditing              directoryEditing
	newWorkLocationOpen           ui.Signal[bool]
	skillCatalogs                 map[skillCatalogKey]*skillCatalog
	configuredSkills              []skill.SkillInfo
	rpcError                      error
	rpcFrames                     []runtimeclient.RPCFrame
	rpcRows                       []rpcRow // rpcFrames 配对后的行，随 rpcFrames 同时更新
	rpcLoading                    bool
	rpcPaused                     bool
	rpcMethod                     ui.Signal[string]
	rpcDirection                  ui.Signal[string]
	rpcConversation               ui.Signal[string]
	rpcSelected                   uint64
	providers                     []defs.ProviderConfig
	defaultModel                  defs.ModelRef
	modelDefaults                 defs.ModelDefaults
	agentCommands                 map[string]string
	agentPresets                  []agent.AgentPreset
	agentPresetQuery              string
	agentModels                   []*defs.ModelDefinition
	agentDraft                    *agentSettingsDraft
	agentBaseline                 agentSettingsDraft
	agentBeforeAdd                agentSettingsDraft
	agentSaving                   bool
	agentError                    error
	providerDraft                 *providerDraft
	providerBaseline              *providerDraft
	providerBeforeAdd             *providerDraft
	providerLoading               bool
	providerSaving                bool
	providerError                 error
	catalogRequested              bool
	catalogError                  error
	modelsFetching                bool
	skillsAgent                   string
	previousConversation          defs.Conversation
	catalogProviders              []defs.CatalogProvider
	catalogModels                 map[string]*defs.ProviderModelConfig
	providerModelSearch           string
	manualModel                   string
	selectedCatalog               string
	hooks                         []*hook.HookInfo
	mcpServers                    []conversation.MCPServerInfo
	mcpLoading                    bool
	mcpError                      error
	settingsError                 error
	settingsLoading               bool
	settingsRequest               uint64
	confirm                       confirmation
	confirmOpen                   bool
	confirmError                  error
	confirmPending                bool
	confirmRequest                uint64
	renameText                    string
	titleEditingID                defs.ConversationID
	titleDraft                    string
	titleWasFocused               bool
	titleFocusRequested           bool
	rightDockHiddenBySettings     bool
	sidebarShownBySettings        bool
	sidebarDrawerOpenedBySettings bool
	locationOpen                  bool
	locationTab                   int
	locationDirectories           map[string]string
	locationAvailable             map[string]bool
	locationDefault               string
	locationError                 error
	locationSaving                bool
	images                        map[imageResourceKey]*imageResource
	imageHTTPClient               *http.Client // 下载 Markdown 里的网络图片：带 http.headers，允许跨域重定向，超时 20 秒
	imagePreviewImages            []conversationImage
	imagePreviewTab               *sessionTab
	imagePreviewIndex             int
	imagePreviewOpen              bool
	imagePreviewState             kit.ImagePreviewState
	worldStatus                   world.NodeStatus
	cancelWorldSettings           context.CancelFunc
	worldSaved                    *runtimeprotocol.GetWorldResult
	worldDraft                    config.WorldSettings
	worldInviteCode               string
	worldNewTarget                worldprotocol.AdvertisedTarget
	worldNewDirectURL             string
	worldEditPage                 bool
	worldNewRelay                 string
	worldQR                       ui.ImageSource
	worldSaving                   bool
	worldRestarting               bool
	worldChangeOpen               bool
	worldError                    error
}

// DesktopOpt 指定本机服务启动参数、可选远端启动目标、可选偏好文件路径和图片下载带的 header。
type DesktopOpt struct {
	StartMode          UIMode
	RuntimeServerStart RuntimeServerStartOpt
	StartTarget        DesktopStartTarget
	PreferencesPath    string
	// HTTPHeaders 是配置里的 http.headers（已合并内置默认）；原生界面自己下载 Markdown 里的网络图片时带上。
	HTTPHeaders map[string]string
}

// NewDesktop 校验并保存桌面启动参数。
func NewDesktop(opt *DesktopOpt) (*Desktop, error) {
	// 1. 保存启动配置；指定远端目标时不强制要求本机可执行文件。
	if opt == nil || (!isMobilePlatform() && opt.RuntimeServerStart.Executable == "" && strings.TrimSpace(opt.StartTarget.URL) == "") {
		return nil, errors.New("desktop requires a runtime executable")
	}
	// 2. 建立图片下载客户端，整个桌面进程共用。
	imageHTTPClient := httpclient.NewHTTPClient(httpclient.NewHTTPClientOpt().WithHeaders(opt.HTTPHeaders).WithCrossOriginRedirect())
	imageHTTPClient.Timeout = 20 * time.Second
	return &Desktop{workspace: newDesktopConversation(readingTarget{}, defs.Conversation{}), opt: *opt, imageHTTPClient: imageHTTPClient, serverConnection: &serverConnection{}}, nil
}

// Run 在主 goroutine 运行窗口，退出后取消并等待桌面任务。
func (d *Desktop) Run(ctx context.Context) error {
	// 1. 取得单实例身份，读取桌面偏好及字体。
	mygo.App.SetName("OpenVaala")
	if !acquirePlatformInstanceLock() {
		return nil
	}
	d.ctx, d.cancel = context.WithCancel(context.WithoutCancel(ctx))
	d.localServer.ID = localServerID
	if cfg := d.opt.RuntimeServerStart.Config; cfg != nil {
		d.localServer.URL = "ws://" + cfg.Server.Listen
		if cfg.World.RemoteAccess.Name != "" {
			d.localServer.Name = cfg.World.RemoteAccess.Name
		}
		if n := cfg.World.Node; n.ServerURL != "" {
			d.localServer.NodeAddr = new(n.Name + "@" + n.Domain)
		}
	}
	d.preferences = defaultPreferences()
	d.translations = loadTranslations()
	d.newAgent = "default"
	d.newExecutor = "local"
	d.parkedDrafts = make(map[draftKey]*conversationDraft)
	d.sidebarSource = "local"
	d.images = make(map[imageResourceKey]*imageResource)
	d.skillCatalogs = make(map[skillCatalogKey]*skillCatalog)
	d.preferencesPath = d.opt.PreferencesPath
	if d.preferencesPath == "" {
		if dir, err := mygo.App.Path(mygo.PathUserData); err == nil {
			d.preferencesPath = filepath.Join(dir, "preferences.json")
		} else {
			d.showFailure(err)
		}
	}
	if err := d.loadPreferences(); err != nil {
		d.showFailure(err)
		d.preferencesBroken = true
	}
	d.applyStartTarget()
	if d.opt.StartMode == UIModeWebView {
		d.preferences.UIMode = UIModeWebView
	}
	d.restoreConversation = d.preferences.ActiveConversationID != ""
	mygo.BindAs("openvaalaApp", &appBridge{d: d})
	d.appState = mygo.NewEvent[AppBootstrap]("openvaala:app-state")
	if err := registerFonts(); err != nil {
		d.showFailure(err)
	}
	// 2. 就绪后建立窗口、菜单与连接任务。
	mygo.App.WhenReady(func() {
		windowOpt := mygo.WindowOptions{Title: "OpenVaala", Content: ui.View(d.view)}
		d.configurePlatformWindow(&windowOpt)
		window := mygo.NewWindow(windowOpt)
		d.window = window
		updateVisibility := func() {
			d.windowHidden = d.suspended || d.preferences.UIMode == UIModeWebView || !window.IsVisible() || window.IsMinimized()
			d.visibilityChanged.Notify()
		}
		window.OnHide(updateVisibility)
		window.OnShow(updateVisibility)
		window.OnMinimize(updateVisibility)
		window.OnRestore(updateVisibility)
		window.OnClose(d.handleWindowClose)
		window.OnClosed(func() { d.closed = true; d.cancel() })
		d.registerPlatformLifecycle(window)
		window.OnFocus(func() {
			if server := d.serverConnection; server != nil && server.client != nil && !server.clientStopped {
				switch server.connectionState {
				case runtimeclient.ConnectionReconnecting:
					d.connect(server)
				case runtimeclient.ConnectionConnected:
					client, serverCtx := server.client, server.ctx
					d.tasks.Go(func() { client.WakeHeartbeat(serverCtx) })
				}
			}
			delete(d.unreadConversations, d.workspace.record.ID)
			d.sidebarChanged.Notify()
		})
		d.installMenu()
		d.updateServerConnections()
		window.Update(func() {
			if err := d.switchUIMode(d.preferences.UIMode); err != nil {
				d.showFailure(err)
			}
		})
		d.tasks.Go(func() {
			select {
			case <-ctx.Done():
				mygo.App.Quit()
			case <-d.ctx.Done():
			}
		})
	})
	// 3. 等待框架结束，再收尾本进程任务。
	err := mygo.App.Run()
	d.closed = true
	d.cancel()
	d.tasks.Wait()
	if d.webviewProxy != nil {
		d.webviewProxy.Close()
	}
	if l := d.localRuntime.Load(); l != nil {
		if closeErr := l.Close(context.Background()); err == nil {
			err = closeErr
		}
	}
	d.closeTerminalStates()
	if saveErr := d.savePreferences(); saveErr != nil && err == nil {
		err = saveErr
	}
	return err
}

// installMenu 注册系统应用菜单、文本编辑命令及工作台快捷键。
func (d *Desktop) installMenu() {
	// 1. 系统角色接入当前原生文本控件。
	if d.window == nil {
		return
	}
	mygo.App.SetLanguages("zh-Hans", "en")
	language := d.preferences.Language
	if language == "zh-CN" {
		language = "zh-Hans"
	}
	mygo.App.SetLocale(language)
	if d.isMobile() {
		return
	}
	if d.preferences.UIMode == UIModeWebView {
		mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{{Role: mygo.RoleAppMenu}, {Role: mygo.RoleEditMenu}}))
		return
	}
	// 2. 快捷键用菜单加速键注册，文本输入获得焦点时同样生效。
	item := func(label, accelerator, commandID string) *mygo.MenuItem {
		return &mygo.MenuItem{Label: label, Accelerator: accelerator, Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
			d.runCommand(commandID)
		}}
	}
	mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu},
		{Role: mygo.RoleEditMenu},
		{Label: d.t("go"), Submenu: []*mygo.MenuItem{
			item(d.t("command.palette"), "CmdOrCtrl+Shift+P", commandPalette),
			item(d.t("new.conversation"), "CmdOrCtrl+N", commandNewConversation),
			item(d.t("settings"), "CmdOrCtrl+,", commandSettings),
			item(d.t("command.previous.conversation"), "", commandPreviousConversation),
		}},
		{Label: d.t("view"), Submenu: []*mygo.MenuItem{
			item(d.t("toggle.sidebar"), "CmdOrCtrl+B", commandToggleSidebar),
			item(d.t("toggle.right.dock"), "CmdOrCtrl+Alt+B", commandToggleRightDock),
			item(d.t("terminal.focus"), "Ctrl+`", commandTerminal),
			item(d.t("terminal.new"), "Ctrl+Shift+`", commandNewTerminal),
		}},
	}))
}

// view 挂载工作台和跟随窗口、路由、连接及标签的后台操作。
func (d *Desktop) view() {
	// 1. 先接收挂载前已经到达的列表和首屏结果。
	for _, server := range d.serverConnections {
		d.receiveServerLists(server)
	}
	if d.opening != nil {
		d.showOpeningPage(d.opening)
	}
	// 2. 窗口、工作区、连接或可见标签变化时同步浏览器接入和布局保存。
	safe := ui.Current().SafeArea()
	ui.Effect(func() {
		safe.Get()
		d.visibilityChanged.Get()
		d.navigationChanged.Get()
		d.connectionChanged.Get()
		if d.workspace != nil {
			d.workspace.tabListChanged.Get()
		}
		d.syncBrowserVisibility()
	})
	ui.Effect(func() {
		d.navigationChanged.Get()
		d.workspace.tabListChanged.Get()
		if d.workspace.layoutChanged {
			d.workspace.layoutChanged = false
			d.queueLayoutSave()
		}
	})
	// 3. 主题和语言按窗口切换，内容只订阅各自的业务数据。
	// MyGo 根节点已扣除 SafeArea，键盘与系统栏变化时同步校正弹层和画布。

	ui.Show(func() bool { return d.uiMode.Get() == UIModeWebView }, func() {
		ui.Dynamic(func() { d.webviewChanged.Get(); ui.WebView(d.embeddedWebView).Style(s.Width(s.Fill), s.Height(s.Fill)) })
	}, func() {
		d.themed(func() {
			ui.DynamicOn(func() string { d.appearanceChanged.Get(); return d.preferences.Language }, func(string) { d.workspaceView() })
		})
	})
}

// workspaceView 挂载各区、快捷键、命令面板和弹窗。
func (d *Desktop) workspaceView() {
	// 1. 右侧面板跟随最近选中的会话，中心区仅在切换页面或对话时换页。
	c := ui.Current()
	panels := d.getRightPanels()

	open := ui.NewSignal(false)
	for i := range panels {
		panels[i].OnTitleClick = func() { open.Set(true) }
	}
	kit.BottomSheet(open, d.t("mobile.panels"), func() {
		ws := &d.preferences.Workspace
		for _, panel := range panels {
			kit.SheetItem(kit.ListRowOpt{Icon: panel.Icon, Title: panel.Title, Selected: ws.IsPanelShown(&ws.Right, panel.ID)}).OnClick(func() { open.Set(false); ws.ShowPanel(&ws.Right, panel.ID) })
		}
	})
	// 执行器列表与对话分别到达，仅在机器名变化时更新顶栏。
	host := ui.NewMemo(func() string {
		d.navigationChanged.Get()
		d.connectionChanged.Get()
		d.workspace.getRootSessionTab().optionsChanged.Get()
		_, name, _ := d.getWorkLocationDisplay()
		return name
	})
	opt := kit.WorkspaceOpt{Grouped: func() bool { d.navigationChanged.Get(); return d.page != "" },
		TabbedCenter: func() bool {
			d.navigationChanged.Get()
			return d.page == "" && d.workspace.record.ID != ""
		},
		Navigation: func() {
			tabsOpen, settingsOpen := ui.NewSignal(false), ui.NewSignal(false)
			d.touchNavigationSheets(tabsOpen, settingsOpen)
			ui.Dynamic(func() {
				d.navigationChanged.Get()
				d.workspace.getRootSessionTab().optionsChanged.Get()
				d.workspace.tabListChanged.Get()
				d.touchWorkspaceHeader(host.Get(), tabsOpen, settingsOpen)
			})
		},
		TitleBar: func() {
			ui.Dynamic(func() {
				d.navigationChanged.Get()
				d.workspace.getRootSessionTab().optionsChanged.Get()
				d.workspace.tabListChanged.Get()
				d.titleBarView(panels, host.Get())
			})
		},
		Sidebar: d.sidebarView,
		Center: func() {
			ui.Show(func() bool { d.navigationChanged.Get(); return d.page != "" }, d.settingsView, func() {
				ui.DynamicOn(func() *desktopConversation { d.navigationChanged.Get(); return d.workspace }, func(*desktopConversation) {
					d.conversationView()
				})
			})
		},
		RightPanels: panels,
		StatusLeft: func() {
			ui.DynamicOn(func() bool { d.navigationChanged.Get(); return d.page != "" }, func(bool) { d.settingsButton() })
			ui.Dynamic(func() { d.connectionChanged.Get(); d.navigationChanged.Get(); d.serverStatusMenu() })
		},
	}

	kit.Workspace(&d.preferences.Workspace, opt)
	ui.Effect(func() { d.navigationChanged.Get(); d.workspace.tabListChanged.Get(); d.loadShownPanels() })
	d.handleWorkspaceShortcuts()
	c.Root().ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind == ui.InputPointerDown {
			d.linkPosition = ui.Point{X: ev.X, Y: ev.Y}
		}
	})
	d.linkPickerView()
	// 2. 挂载命令面板、弹窗和通知。
	focusedByCommand := false
	kit.CommandPaletteDynamic(&d.commandPaletteOpen, d.getCommands, func(id string) { focusedByCommand = isCommandFocusing(id); d.runCommand(id) })
	d.sidebarSearchDialogView()
	d.confirmationView()
	d.imagePreviewView()
	d.workLocationDialog()
	d.importSessionView()
	d.serversDialogView()
	kit.ToastHost()
	ui.Effect(func() {
		d.toastsChanged.Get()
		for _, toast := range d.pendingToasts {
			kit.ShowToast(toast)
		}
		d.pendingToasts = nil
	})
	kit.DialogWith(&d.confirmExit, kit.DialogOpt{Title: d.t("discard.unsaved.changes.and.drafts"), ConfirmLabel: d.t("discard.and.quit"), Danger: true, OnConfirm: func() { d.allowClose = true; d.window.Close() }}, nil)
	worldOpen := ui.NewSignal(d.worldChangeOpen)
	ui.Watch(func() bool { d.dialogsChanged.Get(); return d.worldChangeOpen }, func(v, _ bool) { worldOpen.Set(v) })
	ui.Watch(worldOpen.Get, func(v, _ bool) {
		if !v {
			d.worldChangeOpen = false
			d.dialogsChanged.Notify()
		}
	})
	kit.DialogDynamic(worldOpen, func() kit.DialogOpt {
		title := d.t("world.change")
		if d.worldStatus.Revoked {
			title = d.t("world.rejoin")
		}
		return kit.DialogOpt{Title: title, FocusInput: true, ConfirmLabel: d.t("world.join"), ConfirmDisabled: func() bool { d.settingsDraftChanged.Get(); d.settingsChanged.Get(); return !d.canJoinWorld() }, OnConfirm: func() { d.confirmWorldSave(true) }}
	}, d.worldJoinFields)
	// 3. 仅桌面端在最后一个弹窗关闭后继续编辑。
	if d.isTouchPlatform() {
		return
	}
	ui.Watch(func() bool {
		d.dialogsChanged.Get()
		d.commandPaletteOpen.Get()
		d.confirmExit.Get()
		return d.isDialogOpen()
	}, func(open, wasOpen bool) {
		if open || !wasOpen {
			return
		}
		if focusedByCommand {
			focusedByCommand = false
			return
		}
		switch tab := d.workspace.selectedPane.getSelectedTab().(type) {
		case *sessionTab:
			if tab.composer != nil {
				tab.composer.composerHandle.AutoFocus()
			}
		case *terminalTab:
			tab.screen.AutoFocus()
		}
	})
}

// showToast 暂存窗口建立前的通知，挂载后通知宿主立即显示。
func (d *Desktop) showToast(opt kit.ToastOpt) {
	// 1. 同一轮回调中的通知按入队顺序显示。
	d.pendingToasts = append(d.pendingToasts, opt)
	d.toastsChanged.Notify()
}

// showSuccess 排队一条成功通知；detail 可为空。
func (d *Desktop) showSuccess(title, detail string) {
	d.showToast(kit.ToastOpt{Title: title, Description: detail, Kind: kit.ToastSuccess})
}

// showFailure 排队一条失败通知：标题是本地化说明，错误原文放在详情里。
func (d *Desktop) showFailure(err error) {
	d.showToast(kit.ToastOpt{Title: d.getErrorMessage(err), Description: err.Error(), Kind: kit.ToastError})
}

// titleBarView 绘制工作位置和精简外壳的工作台开关。
func (d *Desktop) titleBarView(rightPanels []kit.Panel, host string) {
	// 1. 精简外壳把侧栏开关放在最左侧，系统按钮占位由 Workspace 留出。
	t := kit.GetTheme()
	minimal := t.Style.ChromeStyle == kit.ChromeStyleMinimal
	workspace := &d.preferences.Workspace
	if minimal {
		label := d.t("toggle.sidebar")
		button := kit.StatusButton(kit.IconPanelLeft, label, !workspace.IsNarrow() && workspace.SidebarOpen).Key("title-sidebar-toggle")
		kit.Tooltip(button, label)
		button.OnClick(func() { d.runCommand(commandToggleSidebar) })
	}
	// 2. 选定对话后，在侧栏按钮之后显示工作位置。
	if d.workspace.record.ID != "" && d.page == "" {
		d.titleWorkLocation(host)
	}
	// 3. 用同一组面板和 Dock 开关行为，在标题栏右侧显示面板按钮。
	if minimal && d.page == "" {
		ui.Spacer().Style(s.MinWidth(t.Space(3)))
		ui.Row().Style(s.Align(s.Center), s.Gap(t.Space(1)), s.NoShrink(true)).Children(func() {
			for _, panel := range rightPanels {
				button := kit.StatusButton(panel.Icon, panel.Title, workspace.IsPanelShown(&workspace.Right, panel.ID)).Key("title-dock-" + panel.ID)
				kit.Tooltip(button, panel.Title)
				button.OnClick(func() { workspace.TogglePanel(&workspace.Right, panel.ID) })
			}
		})
	}
}

// titleWorkLocation 保留桌面设置入口，只在非本机环境标出机器名。
func (d *Desktop) titleWorkLocation(host string) {
	label, icon := d.t("workspace"), kit.IconFolder
	if host != "" {
		label, icon = host, kit.IconServer
	}
	button := kit.ToolButton(icon, label, true).Key("title-work-location").Label(d.t("workspace")).Description(label)
	kit.Tooltip(button, d.t("workspace"))
	button.OnClick(d.openWorkLocation)
}

// settingsButton 绘制设置入口并切换设置页。
func (d *Desktop) settingsButton() {
	// 1. 设置入口：在设置页内再点一次回到对话。
	settings := kit.StatusButton(kit.IconSettings, d.t("settings"), d.page != "")
	kit.Tooltip(settings, d.t("settings"))
	settings.OnClick(func() { d.runCommand(commandSettings) })
}

// serverStatusMenu 绘制服务器连接状态和快捷切换菜单。
func (d *Desktop) serverStatusMenu() {
	// 1. 圆点颜色和一句简短的状态文字表示连接状态。
	t := kit.GetTheme()
	label, color := d.t("connected"), t.Colors.Success
	if d.connectionState != runtimeclient.ConnectionConnected {
		label, color = d.t("connecting"), t.Colors.Warning
		if d.connectionState == runtimeclient.ConnectionReconnecting {
			label = d.t("reconnecting")
		}
	}
	if d.connectionError != nil {
		color = t.Colors.Danger
		if d.connectionState != runtimeclient.ConnectionReconnecting {
			label = d.t("connection.failed")
		}
	}
	// 2. 显示服务器名和状态点，点击打开快捷切换菜单。
	serverLabel := d.getServerProfileName(d.serverConnection)
	trigger := ui.ButtonBase().Key("server-status-menu").Style(s.Shrink(1), s.Height(t.Metrics.CompactHeight), s.Padding(0, t.Space(2)), s.Gap(t.Space(1)+2), s.Align(s.Center), s.Radius(t.Metrics.Radius)).Label(d.t("server.switch.menu") + "  " + serverLabel + "  " + label)
	kit.StyleSelectTrigger(trigger, func() bool { d.dialogsChanged.Get(); return d.serverMenuOpen }, false)
	kit.StylePillButton(trigger)
	trigger.Children(func() {
		kit.StatusDot(color)
		ui.Text(serverLabel).Style(s.SingleLine(true), s.Shrink(1))
		ui.Icon(kit.IconChevronDown).Style(s.Width(kit.IconSizeSmall), s.Height(kit.IconSizeSmall))
	})
	// 3. 悬停时显示本次路径，连接出错时显示错误原文。
	tip := label
	if d.connectionError != nil {
		tip = d.connectionError.Error()
	} else if route := d.formatWorldConnectionRoute(d.worldRoute); route != "" {
		tip += "\n" + route
	}
	d.serverMenuView(trigger)
	ui.Show(func() bool { d.dialogsChanged.Get(); return !d.serverMenuOpen }, func() {
		kit.Tooltip(trigger, tip)
	})
}

// handleWindowClose 在关闭窗口前确认未保存的工作。
func (d *Desktop) handleWindowClose(e *mygo.CloseEvent) {
	// 1. 首次关闭时等待确认，确认后的关闭请求直接放行。
	if !d.allowClose && d.isUnsavedWorkPresent() {
		e.PreventDefault()
		d.confirmExit.Set(true)
	}
}

// isUnsavedWorkPresent 是否有尚未应用的设置或未发送内容？
func (d *Desktop) isUnsavedWorkPresent() bool {
	// 1. 检查完整设置草稿与全部对话草稿。
	if d.isProviderDirty() || d.isExecutorDirty() || d.isAgentDirty() || d.isWorldDirty() {
		return true
	}
	if draft := d.workspace.getRootSessionTab().composer.draft; draft != nil && isContentPresent(draft.Content) {
		return true
	}
	for _, workspace := range d.openedConversations {
		for pane := range workspace.layout.leaves {
			for _, item := range pane.tabs {
				if f, ok := item.(*fileTab); ok && f.isDirty() {
					return true
				}
			}
		}
		if draft := workspace.getRootSessionTab().composer.draft; draft != nil && isContentPresent(draft.Content) {
			return true
		}
	}
	for _, draft := range d.parkedDrafts {
		if isContentPresent(draft.Content) {
			return true
		}
	}
	return false
}

// getErrorText 返回本地化的错误说明；没有对应说明的错误在「操作失败」后附上原文，表单校验、终端屏幕这类没有详情位置的地方才看得到原因。
func (d *Desktop) getErrorText(err error) string {
	text := d.getErrorMessage(err)
	if text == d.t("error.operation.failed") || errors.Is(err, runtimeclient.ErrExternalSessionRestore) {
		text = fmt.Sprintf(d.t("label.detail"), text, err.Error())
	}
	return text
}

// errorMessageView 绘制一行本地化的错误说明，悬停时提示错误原文。
func (d *Desktop) errorMessageView(err error) ui.Element {
	text := d.getErrorText(err)
	message := kit.FieldMessage(kit.MessageError, text)
	kit.Tooltip(message, err.Error())
	return message
}

// isDialogOpen 工作区上是否有正在交互的弹窗？
func (d *Desktop) isDialogOpen() bool {
	// 1. 包括搜索、命令面板和退出确认。
	return d.worldChangeOpen || d.importDialog != nil || d.confirmOpen || d.locationOpen || d.serversDialogOpen || d.confirmExit.Peek() || d.imagePreviewOpen || d.commandPaletteOpen.Peek() || d.sidebarSearchOpen
}
