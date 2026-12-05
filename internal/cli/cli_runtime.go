package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/VaalaCat/openvaala/internal/config"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/sessiontoken"
	storagefile "github.com/VaalaCat/openvaala/pkg/storage/file"
	storagesqlite "github.com/VaalaCat/openvaala/pkg/storage/sqlite"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const (
	// runtimeServerIdleTimeout 是 TUI、acp、app-server 和 codex 自动拉起的 serve 的空闲退出时间：没有连接且没有 Turn 在执行这么久后 serve 自己退出；
	// web 拉起的 serve 常驻。
	runtimeServerIdleTimeout = 10 * time.Second
	// runtimeServerStartPollInterval 是等待 serve 就绪期间检查连接文件和 healthz 的间隔。
	runtimeServerStartPollInterval = time.Second
	// runtimeServerExecutableChangedNotice 是连上的本机 serve 不是由当前可执行文件启动时给用户的提示，acp、app-server、codex 和 web 写到 stderr，
	// TUI 显示在状态行。
	runtimeServerExecutableChangedNotice = "runtime server was started from a different openvaala executable; run openvaala serve stop to restart it with this one"
)

// runtimeServerStartTimeout 是客户端拉起 serve 后等待它就绪的最长时间。
var runtimeServerStartTimeout = 10 * time.Second

// AddURLFlag 注册客户端连接 serve 的 --url 参数。
func AddURLFlag(flags *pflag.FlagSet) {
	// 1. 注册连接地址参数；缺省时依次使用 client.url 和本机 serve。
	flags.String("url", "", "connect to a running runtime server (ws://host:port/api/v1/openvaala); default: client.url, then the local runtime server")
}

// addURLFlag 保留包内调用，转发到 AddURLFlag。
func addURLFlag(flags *pflag.FlagSet) {
	AddURLFlag(flags)
}

// DesktopStartTarget 是桌面端启动时解析出的远端目标；URL 为空时按桌面默认逻辑处理。
type DesktopStartTarget struct {
	URL   string
	Token string
	// IsOverride 为真表示来自命令行 --url 的一次性覆盖，不写入桌面偏好。
	IsOverride bool
}

// ResolveDesktopStartTarget 按 --url > client.url 的优先级解析桌面端启动目标，不拉起本机 serve。
// 配置加载失败时记录警告：显式传入 --url 仍按该地址连接，未传 --url 时返回空目标。
func ResolveDesktopStartTarget(command *cobra.Command) (DesktopStartTarget, *config.Config) {
	// 1. 先检查命令行 --url。
	var flagURL string
	var isOverride bool
	if flag := command.Flags().Lookup("url"); flag != nil && flag.Changed {
		flagURL = strings.TrimSpace(flag.Value.String())
		isOverride = flagURL != ""
	}
	// 2. 读取本机服务配置；失败时记警告，仍可打开显式指定的远端地址。
	opt, err := getConfigOpt(command)
	var cfg *config.Config
	if err == nil {
		cfg, _, err = config.LoadConfigSettings(opt)
	}
	if err != nil {
		slog.Warn("cannot load config for desktop start target", "error", err)
	}
	runtimeURL := flagURL
	if runtimeURL == "" && cfg != nil {
		runtimeURL = strings.TrimSpace(cfg.Client.URL)
	}
	if runtimeURL == "" {
		return DesktopStartTarget{}, cfg
	}
	// 3. 令牌解析与 getRuntimeConnection 一致：URL 自带 token 时留空交给 URL，否则用 client.token 或同服连接文件 token。
	token := ""
	if !isTokenInURL(runtimeURL) {
		if cfg != nil {
			token = cfg.Client.Token
		}
		if token == "" && cfg != nil {
			if file, found, fileErr := getRuntimeServerFile(getRuntimeServerFilePath(cfg)); fileErr == nil && found && isSameRuntimeServer(runtimeURL, file.URL) {
				token = file.Token
			}
		}
	}
	return DesktopStartTarget{
		URL:        runtimeURL,
		Token:      token,
		IsOverride: isOverride,
	}, cfg
}

// getRuntimeConnection 选择客户端命令要连的 serve 地址和令牌；本机需要拉起 serve 时，idleTimeout 是它的空闲退出时间，0 表示常驻。
func getRuntimeConnection(ctx context.Context, args *AppArgs, idleTimeout time.Duration) (runtimeConnection, error) {
	// 1. 依次使用命令行、环境变量和客户端配置；未指定地址时复用或启动本机 serve。
	source, runtimeURL := runtimeConnectionSourceFlag, args.RuntimeURL
	conversationID := cmp.Or(args.ConversationID, defs.ConversationID(os.Getenv("OPENVAALA_CONVERSATION_ID")))
	sessionID := defs.SessionID(os.Getenv("OPENVAALA_SESSION_ID"))
	if runtimeURL == "" {
		source, runtimeURL = runtimeConnectionSourceEnvironment, os.Getenv("OPENVAALA_URL")
	}
	if runtimeURL == "" {
		source, runtimeURL = runtimeConnectionSourceConfig, args.Config.Client.URL
	}
	token := args.RuntimeToken
	if token == "" && !(strings.Contains(runtimeURL, "#world=") && isTokenInURL(runtimeURL)) {
		token = os.Getenv("OPENVAALA_TOKEN")
	}
	if runtimeURL == "" {
		file, err := EnsureRuntimeServer(ctx, &RuntimeServerStartOpt{Config: args.Config, Executable: args.Executable, ConfigFlags: args.ConfigFlags, IdleTimeout: idleTimeout, LogFile: args.Config.Telemetry.LogFile})
		if err != nil {
			return runtimeConnection{}, err
		}
		return runtimeConnection{
			URL:                   file.URL,
			Listen:                cmp.Or(file.Listen, args.Config.Server.Listen),
			Token:                 cmp.Or(token, file.Token),
			ConversationID:        conversationID,
			SessionID:             sessionID,
			Source:                runtimeConnectionSourceLocal,
			LocalServerID:         file.ServerID,
			IsFromOtherExecutable: !isRuntimeServerFromCurrentExecutable(ctx, file),
		}, nil
	}
	// 2. 有显式地址时直接使用它；读取本机连接文件拿 server_id，读取失败时记录警告，连接按远端处理。
	file, found, err := getRuntimeServerFile(getRuntimeServerFilePath(args.Config))
	if err != nil {
		telemetry.GetLogger(ctx).Warn("cannot read the runtime server file; treating the runtime server as a remote one", "error", err)
	}
	connection := runtimeConnection{
		URL:            runtimeURL,
		ConversationID: conversationID,
		SessionID:      sessionID,
		Source:         source,
		LocalServerID:  file.ServerID,
	}
	// 3. 解析显式令牌，只为地址相同的本机 serve 补连接文件里的令牌。
	if args.RuntimeToken != "" {
		connection.Token = args.RuntimeToken
	} else if !isTokenInURL(runtimeURL) || source != runtimeConnectionSourceFlag && token != "" {
		connection.Token = cmp.Or(token, args.Config.Client.Token)
		if connection.Token == "" && found && isSameRuntimeServer(runtimeURL, file.URL) {
			connection.Token = file.Token
		}
	}
	return connection, nil
}

// RuntimeServerStartOpt 保存自动启动本机 serve 使用的程序、参数、空闲时长和日志位置。
type RuntimeServerStartOpt struct {
	Config      *config.Config
	Executable  string
	ConfigFlags []string
	IdleTimeout time.Duration
	LogFile     string
}

// EnsureRuntimeServer 复用能访问的本机 serve，没有时在后台拉起并等待就绪；空闲时长为 0 时新进程常驻。
func EnsureRuntimeServer(ctx context.Context, opt *RuntimeServerStartOpt) (connection RuntimeServerConnection, err error) {
	// 1. 校验启动参数并读取本机连接文件，serve 能访问时直接返回。
	if opt == nil {
		return RuntimeServerConnection{}, errors.New("runtime server startup options are required")
	}
	if opt.Config == nil {
		return RuntimeServerConnection{}, errors.New("cannot start a runtime server without loaded configuration")
	}
	path := getRuntimeServerFilePath(opt.Config)
	file, isReachable, err := getReachableRuntimeServerFile(ctx, path)
	if err != nil {
		return RuntimeServerConnection{}, err
	}
	if isReachable {
		return file, nil
	}
	// 2. 在后台启动 serve，设定等待期限。
	exited, err := startRuntimeServer(opt)
	if err != nil {
		return RuntimeServerConnection{}, err
	}
	deadline := time.Now().Add(runtimeServerStartTimeout)
	// 3. 每秒或启动进程退出时检查一次连接文件，serve 能访问就返回（可能是别的进程拉起的）；
	// 启动进程已退出且没有进程持有数据目录锁时返回退出错误，过了期限返回超时错误。
	for {
		var exitErr error
		hasExited := false
		select {
		case <-ctx.Done():
			return RuntimeServerConnection{}, ctx.Err()
		case exitErr = <-exited:
			hasExited = true
		case <-time.After(runtimeServerStartPollInterval):
		}
		file, isReachable, err := getReachableRuntimeServerFile(ctx, path)
		if err != nil {
			return RuntimeServerConnection{}, err
		}
		if isReachable {
			return file, nil
		}
		if hasExited && !isDataDirectoryLocked(opt.Config.GetDataDirectory()) {
			status := "exit status 0"
			if exitErr != nil {
				status = exitErr.Error()
			}
			return RuntimeServerConnection{}, fmt.Errorf("runtime server exited (%s); run `openvaala serve` to see the error", status)
		}
		if !time.Now().Before(deadline) {
			if opt.LogFile == "" {
				return RuntimeServerConnection{}, fmt.Errorf("runtime server did not become ready within %s; run `openvaala serve` to see the error", runtimeServerStartTimeout)
			}
			return RuntimeServerConnection{}, fmt.Errorf("runtime server did not become ready within %s; see %s", runtimeServerStartTimeout, opt.LogFile)
		}
	}
}

// getReachableRuntimeServerFile 读取本机连接文件，返回文件内容和它指向的 serve 能否访问。
func getReachableRuntimeServerFile(ctx context.Context, path string) (file RuntimeServerConnection, isReachable bool, err error) {
	// 1. 读取连接文件；读取或解析失败时返回错误，文件不存在或 serve 无法访问时返回 false。
	file, found, err := getRuntimeServerFile(path)
	if err != nil || !found {
		return RuntimeServerConnection{}, false, err
	}
	return file, isRuntimeServerReachable(ctx, file), nil
}

// startRuntimeServer 在后台启动 serve 进程，返回接收进程退出结果的通道；IdleTimeout 为 0 时常驻。
func startRuntimeServer(opt *RuntimeServerStartOpt) (exited <-chan error, err error) {
	// 1. 检查可执行文件路径，创建并启动 serve 命令。
	if opt.Executable == "" {
		return nil, errors.New("cannot start a runtime server: the openvaala executable is unknown")
	}
	command, err := newRuntimeServerCommand(opt)
	if err != nil {
		return nil, err
	}
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("start runtime server: %w", err)
	}
	// 2. 起一个 goroutine 等 serve 退出，把结果写进容量为 1 的通道，通道不关闭；这个 goroutine 随 serve 或客户端进程结束，调用方不等它。
	exitedChannel := make(chan error, 1)
	go func() { exitedChannel <- command.Wait() }()
	return exitedChannel, nil
}

// newRuntimeServerCommand 创建客户端在后台拉起 serve 的命令；IdleTimeout 大于 0 时带上 --idle-timeout，0 时不带，serve 常驻到 serve stop。
func newRuntimeServerCommand(opt *RuntimeServerStartOpt) (*exec.Cmd, error) {
	// 1. 读取用户主目录并整理配置环境变量。
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("locate user directory: %w", err)
	}
	environment, err := getRuntimeServerEnvironment(os.Environ())
	if err != nil {
		return nil, err
	}
	// 2. 带上配置参数和 --idle-timeout（为 0 时不带），工作目录设为主目录，放进独立的会话组；标准流不设置，即 /dev/null。
	serveArgs := append(slices.Clone(opt.ConfigFlags), "serve")
	if opt.IdleTimeout > 0 {
		serveArgs = append(serveArgs, "--idle-timeout", opt.IdleTimeout.String())
	}
	command := exec.Command(opt.Executable, serveArgs...)
	command.Dir = home
	command.Env = environment
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return command, nil
}

// startDetachedRun 在不随 ctx 取消的 context 里启动 run，返回停止函数。
func startDetachedRun(ctx context.Context, run func(context.Context) error) (stop func() error) {
	// 1. 创建保留 ctx 的值、但不随它取消的 context，启动 run。
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	var runErr error
	go func() {
		defer close(done)
		runErr = run(runCtx)
	}()
	// 2. 返回停止函数：取消 run 并等它结束，返回它的错误，context.Canceled 不算错误。
	return func() error {
		cancel()
		<-done
		if errors.Is(runErr, context.Canceled) {
			return nil
		}
		return runErr
	}
}

// newRuntime 读取 Runtime 定义、打开存储并创建 Runtime，同时返回关闭存储的函数。
func newRuntime(ctx context.Context, cfg *config.Config, tel *telemetry.Telemetry, connection RuntimeServerConnection, tokenSecret *sessiontoken.Secret, extraTools ...executor.ToolProvider) (runtime.Runtime, func() error, error) {
	// 1. 加载 Runtime 定义。
	definitions, err := cfg.GetRuntimeDefinitions(ctx)
	if err != nil {
		return nil, nil, err
	}
	if len(extraTools) > 0 {
		definitions.ExtraTools = extraTools[0]
	}
	// 2. 创建数据目录并打开存储。
	dataDirectory := cfg.GetDataDirectory()
	if err := ensureDataDirectory(dataDirectory); err != nil {
		return nil, nil, err
	}
	storageOpt, closeStorage, err := openStorage(dataDirectory)
	if err != nil {
		return nil, nil, err
	}
	// 3. 带上遥测和图片大小上限创建 Runtime；创建失败时关闭存储并返回错误。
	opt := runtime.NewRuntimeOpt(storageOpt.Records, storageOpt.Logs, storageOpt.ProjectLogs, definitions)
	opt.DataDirectory = dataDirectory
	opt.SessionTokenSecret = tokenSecret
	opt.ServerURL = connection.URL
	opt.Telemetry = tel
	opt.MaxImageBytes = cfg.Tools.MaxImageKB << 10
	opt.SavedConversationIdleTimeout = cfg.Server.ConversationIdleTimeout
	rt, err := runtime.NewRuntime(opt)
	if err != nil {
		return nil, nil, errors.Join(err, closeStorage())
	}
	return rt, closeStorage, nil
}

// ensureDataDirectory 创建本机数据目录。
func ensureDataDirectory(dataDirectory string) error {
	// 1. 以 0700 创建数据目录。
	if err := os.MkdirAll(dataDirectory, 0700); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	return nil
}

// lockDataDirectory 独占锁定数据目录，返回释放锁的函数。
func lockDataDirectory(dataDirectory string) (unlock func() error, err error) {
	// 1. 以 0600 打开 runtime.lock。
	lockFile, err := os.OpenFile(filepath.Join(dataDirectory, "runtime.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("open data directory lock: %w", err)
	}
	// 2. 不等待地尝试独占锁；失败时关闭文件，锁被别的进程占着时提示先 serve stop。
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		closeErr := lockFile.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("another openvaala process is using %s; run openvaala serve stop first", dataDirectory)
		}
		return nil, errors.Join(fmt.Errorf("lock data directory: %w", err), closeErr)
	}
	// 3. 返回关闭锁文件的函数，关闭即释放锁。
	return lockFile.Close, nil
}

// isDataDirectoryLocked 是否有其他进程持有数据目录锁？
func isDataDirectoryLocked(dataDirectory string) bool {
	// 1. 定位并创建数据目录；失败时返回 false。
	if err := ensureDataDirectory(dataDirectory); err != nil {
		return false
	}
	// 2. 尝试取得锁；失败时返回 true，成功时释放锁并返回 false。
	unlock, err := lockDataDirectory(dataDirectory)
	if err != nil {
		return true
	}
	_ = unlock()
	return false
}

// openStorage 打开元数据索引、对话日志和项目日志，返回 DAO 配置和关闭索引的函数。
func openStorage(dataDirectory string) (*dao.DAOOpt, func() error, error) {
	// 1. 打开 metadata.db。
	database, err := storagesqlite.OpenDatabase(
		storagesqlite.NewDatabaseOpt(filepath.Join(dataDirectory, "metadata.db"), dao.RecordNamespaces()...),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("open metadata index: %w", err)
	}
	// 2. 打开 conversations 日志目录；失败时关闭索引。
	logs, err := storagefile.NewLogStorage(
		storagefile.NewLogStorageOpt(filepath.Join(dataDirectory, "conversations")),
	)
	if err != nil {
		return nil, nil, errors.Join(fmt.Errorf("open conversation log: %w", err), database.Close())
	}
	// 3. 项目日志与对话目录平行，独立打开。
	projectLogs, err := storagefile.NewLogStorage(storagefile.NewLogStorageOpt(filepath.Join(dataDirectory, "projects")))
	if err != nil {
		return nil, nil, errors.Join(fmt.Errorf("open project log: %w", err), database.Close())
	}
	return dao.NewDAOOpt(database.Record(), logs, projectLogs), database.Close, nil
}

// addRuntimeCommandFlags 注册一次性客户端命令共用的连接参数。
func addRuntimeCommandFlags(flags *pflag.FlagSet) {
	addURLFlag(flags)
	flags.String("token", "", "runtime server token")
}

// runRuntimeCommand 连接并在退出前等待客户端停止。
func runRuntimeCommand(ctx context.Context, args *AppArgs, run func(context.Context, runtimeclient.Client, runtimeConnection, string) error) error {
	// 1. 解析一次目标，连上后将服务端返回的身份传给命令。
	connection, err := getRuntimeConnection(ctx, args, runtimeServerIdleTimeout)
	if err != nil {
		return err
	}
	return withRuntimeClient(ctx, connection, func(ctx context.Context, client runtimeclient.Client, serverID string) error {
		return run(ctx, client, connection, serverID)
	})
}

// withRuntimeClient 连上选定的 Runtime，执行一次命令并等待客户端退出。
func withRuntimeClient(ctx context.Context, connection runtimeConnection, run func(context.Context, runtimeclient.Client, string) error) (err error) {
	// 1. 启动临时连接，退出时取消并等待连接结束。
	opt := runtimeclient.NewClientOpt(connection.URL, connection.Token)
	opt.FailRequestsWhenDisconnected = true
	opt.DisableSubmitInputRetry = true
	client, err := runtimeclient.NewClient(opt)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx) }()
	connected := false
	defer func() {
		cancel()
		if runErr := <-done; errors.Is(err, runtimeclient.ErrConnectionLost) && runErr != nil && !errors.Is(runErr, context.Canceled) {
			err = runErr
		}
		if !connected && err != nil {
			err = withRuntimeConnectionHint(err, connection.SessionID)
		}
	}()
	// 2. 收到运行实例标识后执行命令，首次连接失败时直接返回。
	for {
		event, err := nextRuntimeEvent(ctx, client)
		if err != nil {
			return err
		}
		if changed, ok := event.(*runtimeclient.ConnectionChanged); ok && changed.State == runtimeclient.ConnectionConnected {
			connected = true
			return run(ctx, client, changed.ServerID)
		}
	}
}

// nextRuntimeEvent 等待客户端事件或命令取消。
func nextRuntimeEvent(ctx context.Context, client runtimeclient.Client) (runtimeclient.ClientEvent, error) {
	select {
	case event, open := <-client.Events():
		if !open {
			return nil, runtimeclient.ErrConnectionLost
		}
		if change, ok := event.(*runtimeclient.ConnectionChanged); ok && change.State == runtimeclient.ConnectionReconnecting {
			return nil, cmp.Or(change.Err, runtimeclient.ErrConnectionLost)
		}
		return event, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
