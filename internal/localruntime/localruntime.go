// Package localruntime 在当前进程中装配 Runtime、持久化存储与 WebSocket 服务。
package localruntime

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/VaalaCat/openvaala/internal/envdlink"

	"github.com/VaalaCat/openvaala/internal/config"
	"github.com/VaalaCat/openvaala/internal/modelcatalog"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/httpclient"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeserver"
	"github.com/VaalaCat/openvaala/pkg/sessiontoken"
	storagefile "github.com/VaalaCat/openvaala/pkg/storage/file"
	storagesqlite "github.com/VaalaCat/openvaala/pkg/storage/sqlite"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/gin-gonic/gin"
)

// LocalRuntime 保存本次启动的回环服务和访问令牌。
type LocalRuntime struct {
	mu       sync.Mutex
	listener net.Listener
	server   *http.Server
	secret   *sessiontoken.Secret
	ctx      context.Context
	cancel   context.CancelFunc
	tasks    sync.WaitGroup
	done     chan struct{}
	err      error
}

// LocalRuntimeOpt 指定应用沙箱的配置、数据目录和本机执行权限。
type LocalRuntimeOpt struct {
	ConfigDir        string
	DataDir          string
	DisableLocalExec bool
}

// StartLocalRuntime 加载应用配置，启动 Runtime 和仅监听回环的 WebSocket 服务。
func StartLocalRuntime(ctx context.Context, opt LocalRuntimeOpt) (*LocalRuntime, error) {
	// 1. 固定配置和数据目录，后续重载沿用同一组路径和权限。
	if !filepath.IsAbs(opt.ConfigDir) || !filepath.IsAbs(opt.DataDir) {
		return nil, errors.New("local runtime requires absolute config and data directories")
	}
	loadOpt := &config.LoadConfigOpt{Home: opt.ConfigDir, Path: filepath.Join(opt.ConfigDir, "config.yaml"), DisableLocalExec: opt.DisableLocalExec}
	cfg, err := config.LoadConfig(loadOpt)
	if err != nil {
		return nil, err
	}
	cfg.DataDirectory = opt.DataDir
	files := config.NewConfigFiles(loadOpt)
	files.DataDirectory = opt.DataDir
	// 2. 绑定回环端口，给本次启动签发独立令牌。
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	serverOpt := &runtimeserver.RuntimeServerOpt{TokenSecret: sessiontoken.NewSecret(rand.Text()), ServerID: rand.Text()}
	server, stopRuntime, err := StartRuntimeServer(ctx, cfg, files, "ws://"+listener.Addr().String()+"/api/v1/openvaala", opt.DataDir, serverOpt)
	if err != nil {
		_ = listener.Close()
		return nil, err
	}
	// 3. 监听与协议服务分开运行，协议服务停止后排空 HTTP，再停止 Runtime。
	engine := gin.New()
	server.RegisterRoutes(engine)
	runCtx, cancel := context.WithCancel(ctx)
	l := &LocalRuntime{
		listener: listener, secret: serverOpt.TokenSecret,
		ctx: runCtx, cancel: cancel, done: make(chan struct{}),
		server: &http.Server{
			Handler: engine, ReadHeaderTimeout: 10 * time.Second,
			BaseContext: func(net.Listener) context.Context { return runCtx },
		},
	}
	l.tasks.Go(func() { l.server.Serve(listener) })
	go func() {
		defer close(l.done)
		err := server.Run(runCtx)
		cancel()
		if errors.Is(err, context.Canceled) {
			err = nil
		}
		shutdownCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if shutdownErr := l.server.Shutdown(shutdownCtx); shutdownErr != nil && !errors.Is(shutdownErr, net.ErrClosed) {
			err = errors.Join(err, shutdownErr, l.server.Close())
		}
		// 关闭尚未交给 Serve 的监听；已由 Shutdown 关闭的监听无需再处理。
		l.mu.Lock()
		_ = l.listener.Close()
		l.mu.Unlock()
		l.tasks.Wait()
		l.err = errors.Join(err, stopRuntime())
	}()
	return l, nil
}

// GetEndpoint 返回回环 WebSocket 地址和当前令牌。
func (l *LocalRuntime) GetEndpoint() (wsURL string, token string) {
	// 1. 读取监听地址和协议服务使用的令牌。
	l.mu.Lock()
	defer l.mu.Unlock()
	return "ws://" + l.listener.Addr().String() + "/api/v1/openvaala", l.secret.GetToken()
}

// EnsureListener 检查回环端口，失效时让同一个 HTTP 服务接管新端口。
func (l *LocalRuntime) EnsureListener(ctx context.Context) (wsURL string, err error) {
	// 1. 串行检查监听状态，停止后不再创建监听。
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.ctx.Err(); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", l.listener.Addr().String())
	if err == nil {
		_ = conn.Close()
		return "ws://" + l.listener.Addr().String() + "/api/v1/openvaala", nil
	}
	// 2. 新端口绑定成功后再释放原监听；已有连接和对话仍由原服务管理。
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	_ = l.listener.Close()
	l.listener = listener
	l.tasks.Go(func() { l.server.Serve(listener) })
	return "ws://" + listener.Addr().String() + "/api/v1/openvaala", nil
}

// Close 取消回环服务并等待连接、Runtime 和存储依次关闭。
func (l *LocalRuntime) Close(ctx context.Context) error {
	// 1. 请求停止，等待清理完成或调用方取消等待。
	l.cancel()
	select {
	case <-l.done:
		return l.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// StartRuntimeServer 为 CLI 和回环服务装配模型目录、Runtime 和协议路由，返回停止 Runtime 并关闭存储的函数。
func StartRuntimeServer(ctx context.Context, cfg *config.Config, files *config.ConfigFiles, serverURL, cacheDirectory string, opt *runtimeserver.RuntimeServerOpt) (runtimeserver.RuntimeServer, func() error, error) {
	// 1. 打开模型目录和 Runtime 存储。
	client := httpclient.NewHTTPClient(httpclient.NewHTTPClientOpt().WithHeaders(cfg.GetHTTPHeaders()))
	catalog, err := modelcatalog.NewCatalog(modelcatalog.NewCatalogOpt(filepath.Join(cacheDirectory, "models-dev.json")).WithHTTPClient(client))
	if err != nil {
		return nil, nil, err
	}
	rt, closeStorage, err := OpenRuntime(ctx, cfg, opt.Telemetry, serverURL, opt.TokenSecret, files.ExtraTools)
	if err != nil {
		return nil, nil, err
	}
	// 2. Runtime 和协议服务共用配置、工具及令牌。
	files.EnvdConnections = rt.GetEnvdConnections()
	opt.Runtime, opt.Configuration, opt.ModelCatalog = rt, files, catalog
	server, err := runtimeserver.NewRuntimeServer(opt)
	if err != nil {
		return nil, nil, errors.Join(err, closeStorage())
	}
	// 3. 由宿主先停协议服务，随后取消并等待 Runtime，再关闭存储。
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan error, 1)
	go func() { done <- rt.Run(runCtx) }()
	return server, func() error {
		cancel()
		err := <-done
		if errors.Is(err, context.Canceled) {
			err = nil
		}
		return errors.Join(err, closeStorage())
	}, nil
}

// OpenRuntime 读取 Runtime 定义、打开存储并创建 Runtime，同时返回关闭存储的函数。
func OpenRuntime(ctx context.Context, cfg *config.Config, tel *telemetry.Telemetry, serverURL string, tokenSecret *sessiontoken.Secret, extraTools executor.ToolProvider) (runtime.Runtime, func() error, error) {
	// 1. 加载 Runtime 定义。
	connections := envdlink.NewEnvdConnections()
	definitions, err := cfg.GetRuntimeDefinitions(ctx, connections)
	if err != nil {
		return nil, nil, err
	}
	definitions.ExtraTools = extraTools
	// 2. 创建数据目录并打开存储。
	dataDirectory := cfg.GetDataDirectory()
	if err := os.MkdirAll(dataDirectory, 0700); err != nil {
		return nil, nil, fmt.Errorf("create data directory: %w", err)
	}
	storageOpt, closeStorage, err := OpenStorage(dataDirectory)
	if err != nil {
		return nil, nil, err
	}
	// 3. 带上遥测和图片大小上限创建 Runtime；创建失败时关闭存储并返回错误。
	opt := runtime.NewRuntimeOpt(storageOpt.Records, storageOpt.Logs, storageOpt.ProjectLogs, definitions)
	opt.EnvdConnections = connections
	opt.DataDirectory = dataDirectory
	opt.SessionTokenSecret = tokenSecret
	opt.ServerURL = serverURL
	opt.Telemetry = tel
	opt.MaxImageBytes = cfg.Tools.MaxImageKB << 10
	opt.SavedConversationIdleTimeout = cfg.Server.ConversationIdleTimeout
	rt, err := runtime.NewRuntime(opt)
	if err != nil {
		return nil, nil, errors.Join(err, closeStorage())
	}
	return rt, closeStorage, nil
}

// OpenStorage 打开元数据索引、对话日志和项目日志，返回 DAO 配置和关闭索引的函数。
func OpenStorage(dataDirectory string) (*dao.DAOOpt, func() error, error) {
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
