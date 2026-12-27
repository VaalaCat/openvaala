// Package connect 运行 envd 的主动连接和本机工作区请求。
package connect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/VaalaCat/openvaala/internal/envdlink"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/workspace"
	"github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

// NewConnectCommand 装配 envd connect 的命令行及本机连接配置。
func NewConnectCommand() *cobra.Command {
	var configPath string
	var install, uninstall bool
	command := &cobra.Command{Use: "connect [link]", Short: "Connect this machine to OpenVaala serve", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		defaultPath := filepath.Join(home, ".config", "openvaala", "envd.yaml")
		path := configPath
		if path == "" {
			path = defaultPath
		}
		path, err = filepath.Abs(path)
		if err != nil {
			return err
		}
		if uninstall {
			if install || len(args) != 0 {
				return errors.New("--uninstall cannot be combined with --install or a link")
			}
			return uninstallEnvdService(cmd.Context(), path, defaultPath)
		}
		if install && runtime.GOOS != "linux" {
			return errors.New("envd systemd services are only supported on Linux")
		}
		var config struct {
			Link string `yaml:"link"`
		}
		if len(args) == 0 {
			contents, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if err = yaml.Unmarshal(contents, &config); err != nil {
				return errors.New("invalid envd connection configuration")
			}
		} else {
			config.Link = args[0]
		}
		dialURL, token, target, err := ParseLink(config.Link)
		if err != nil {
			return err
		}
		if len(args) != 0 {
			contents, err := yaml.Marshal(config)
			if err != nil {
				return err
			}
			if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				return err
			}
			file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			if err = file.Chmod(0600); err == nil {
				err = file.Truncate(0)
			}
			if err == nil {
				_, err = file.Write(contents)
			}
			if err = errors.Join(err, file.Close()); err != nil {
				return err
			}
		}
		if runtime.GOOS != "windows" && os.Geteuid() == 0 {
			fmt.Fprintln(cmd.ErrOrStderr(), "Do not run openvaala-envd as root.")
		}
		if install {
			return installEnvdService(cmd.Context(), path, defaultPath, cmd.ErrOrStderr())
		}
		if err = Run(cmd.Context(), dialURL, token, target, cmd.ErrOrStderr()); errors.Is(err, context.Canceled) {
			return nil
		}
		if errors.Is(err, envdlink.ErrMachineRemoved) {
			fmt.Fprintln(cmd.ErrOrStderr(), envdlink.RemovedMessage)
			return nil
		}
		return err
	}}
	command.Flags().StringVar(&configPath, "envd-config", "", "envd connection configuration file")
	command.Flags().BoolVar(&install, "install", false, "install and start a Linux systemd user service")
	command.Flags().BoolVar(&uninstall, "uninstall", false, "stop and remove the Linux systemd user service")
	return command
}

// ParseLink 解析 World 或 WebSocket 链接并取出机器令牌。
func ParseLink(raw string) (string, string, *peer.RemoteAccessTarget, error) {
	if strings.Contains(raw, "#world=") {
		target, err := peer.ParseRemoteAccessURL(raw)
		if err != nil {
			return "", "", nil, err
		}
		if target.Token == "" {
			return "", "", nil, errors.New("envd link is missing a token")
		}
		return "", target.Token, &target, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return "", "", nil, errors.New("invalid envd connection link")
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", "", nil, errors.New("invalid envd connection scheme")
	}
	params := u.Query()
	token := params.Get("token")
	if token == "" {
		fragment, _ := url.ParseQuery(u.Fragment)
		token = fragment.Get("token")
	}
	if token == "" {
		return "", "", nil, errors.New("envd link is missing a token")
	}
	params.Del("token")
	u.RawQuery, u.Fragment = params.Encode(), ""
	if !strings.HasSuffix(u.Path, "/api/v1/openvaala") {
		u.Path = strings.TrimRight(u.Path, "/") + "/api/v1/openvaala"
	}
	return u.String(), token, nil, nil
}

type envdSession struct {
	ctx         context.Context
	cancel      context.CancelFunc
	link        envdlink.Link
	id          string
	mu          sync.Mutex
	offlineKeep time.Duration
	tasks       sync.WaitGroup
	processes   map[string]*envdCommand
	dialer      *peer.PeerDialer
	dialURL     string
	token       string
	target      *peer.RemoteAccessTarget
}

// Run 拨号、发送 Hello，并在有效保留期内续接原来的命令和流。
func Run(ctx context.Context, dialURL, token string, target *peer.RemoteAccessTarget, diagnostic io.Writer) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	style := defs.PathStylePOSIX
	if runtime.GOOS == "windows" {
		style = defs.PathStyleWindows
	}
	machine := defs.EnvdMachineInfo{PathStyle: style, HomeDirectory: home, Shells: workspace.GetLocalShells()}
	var dialer peer.PeerDialer
	var session *envdSession
	defer func() {
		if session != nil {
			session.close(context.Canceled)
		}
	}()
	backoff := time.Second
	for ctx.Err() == nil {
		if session != nil && session.isExpired() {
			session.close(errors.New("envd offline keep expired"))
			session = nil
		}
		hello := envdlink.Hello{ProtocolVersion: envdlink.ProtocolVersion, Machine: machine, BuildVersion: defs.GetBuildVersion()}
		if session != nil {
			hello.LinkID, hello.Received = session.id, session.link.GetReceived()
		}
		conn, reply, err := dialEnvd(ctx, &dialer, dialURL, token, target, hello)
		if errors.Is(err, peer.ErrUnauthorized) {
			return envdlink.ErrMachineRemoved
		}
		wait := backoff
		message := "could not connect to serve"
		if err == nil && reply.Error != nil {
			// 1. 按握手错误码生成本机诊断，不显示对端提供的文本。
			switch reply.Error.Code {
			case "removed":
				conn.Close()
				return envdlink.ErrMachineRemoved
			case "protocol_version":
				wait = 10 * time.Second
				message = fmt.Sprintf("openvaala-envd protocol %d does not match serve protocol %d; install the same version", envdlink.ProtocolVersion, reply.Error.ServeProtocolVersion)
			case "already_connected":
				id := reply.Error.ExecutorID
				if id == "" || strings.Contains(id, token) || strings.ContainsFunc(id, func(ch rune) bool {
					return !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || strings.ContainsRune("-_.", ch))
				}) {
					id = "this machine"
				}
				message = id + " is already connected"
			case "machine_config":
				message = "serve could not save envd machine information"
			default:
				message = "serve rejected the envd handshake"
			}
			err = errors.New(message)
		}
		if err == nil && reply.LinkID == "" {
			message = "invalid envd hello reply"
			err = errors.New(message)
		}
		if err == nil {
			if session == nil || session.id != reply.LinkID {
				if session != nil {
					session.close(errors.New("envd link replaced"))
				}
				sessionCtx, stop := context.WithCancel(ctx)
				session = &envdSession{ctx: sessionCtx, cancel: stop, id: reply.LinkID, processes: make(map[string]*envdCommand), dialer: &dialer, dialURL: dialURL, token: token, target: target}
				session.link = envdlink.NewLink(&envdlink.LinkOpt{Handler: session.handleRequest})
			}
			session.offlineKeep = reply.OfflineKeep
			_ = session.link.Run(ctx, conn, reply.Received)
			backoff, wait = time.Second, 0
		} else {
			if conn != nil {
				conn.Close()
			}
			if ctx.Err() == nil {
				fmt.Fprintln(diagnostic, message)
			}
			backoff = min(backoff*2, 10*time.Second)
		}
		if session != nil {
			wait = min(wait, time.Until(session.link.GetDisconnectedAt().Round(0).Add(session.offlineKeep)))
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
	}
	return context.Cause(ctx)
}

func (s *envdSession) isExpired() bool {
	return time.Since(s.link.GetDisconnectedAt().Round(0)) >= s.offlineKeep
}

func (s *envdSession) close(cause error) {
	s.cancel()
	s.link.Close(cause)
	s.tasks.Wait()
}

// dialEnvd 拨号、登录并交换 Hello，主连接和小图连接使用同一次握手。
func dialEnvd(ctx context.Context, dialer *peer.PeerDialer, dialURL, token string, target *peer.RemoteAccessTarget, hello envdlink.Hello) (peer.SecureChannel, envdlink.HelloReply, error) {
	timeout := 10 * time.Second
	if target != nil {
		timeout = target.ConnectionTimeout()
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, _, err := dialer.DialRPC(ctx, dialURL, token, target)
	var reply envdlink.HelloReply
	if err != nil {
		return nil, reply, err
	}
	if target != nil {
		err = peer.WriteRPCToken(ctx, conn, token)
	}
	if err == nil {
		payload, _ := json.Marshal(hello)
		err = conn.WriteMessage(ctx, payload)
	}
	if err == nil && target != nil {
		err = peer.ReadRPCAuthentication(ctx, conn)
	}
	if err == nil {
		var packet []byte
		packet, err = conn.ReadMessage(ctx)
		if err == nil {
			err = json.Unmarshal(packet, &reply)
		}
	}
	if err != nil {
		_ = conn.Close()
		return nil, reply, err
	}
	return conn, reply, nil
}
