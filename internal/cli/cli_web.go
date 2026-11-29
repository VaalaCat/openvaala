package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/VaalaCat/openvaala/pkg/world"
	"github.com/skip2/go-qrcode"
	"github.com/spf13/cobra"
	"go.opentelemetry.io/otel"
)

// webUIPath 是 serve 提供页面的路径。
const webUIPath = "/web/v1/"

// newWebCommand 创建 web 命令，列出可用入口并按需打开浏览器。
func newWebCommand() *cobra.Command {
	// 1. 注册连接、浏览器和输出选项。
	var flags webCommandFlags
	command := &cobra.Command{
		Use:   "web",
		Short: "Open the Web UI of the runtime server",
		Args:  cobra.NoArgs,
		RunE: BuildCLIHandler(func(ctx context.Context, args *AppArgs) error {
			return runWebCommand(ctx, args, flags)
		}),
	}
	addURLFlag(command.Flags())
	command.Flags().BoolVar(&flags.noOpen, "no-open", false, "print URLs without opening a browser")
	command.Flags().BoolVar(&flags.qr, "qr", false, "print a QR code for a cross-device URL")
	command.Flags().BoolVar(&flags.jsonOutput, "json", false, "write machine-readable JSON without opening a browser")
	return command
}

func runWebCommand(ctx context.Context, args *AppArgs, flags webCommandFlags) error {
	// 1. 本机没有 serve 时拉起常驻进程。
	if flags.jsonOutput && flags.qr {
		return errors.New("--json and --qr cannot be used together")
	}
	connection, err := getRuntimeConnection(ctx, args, 0)
	if err != nil {
		return err
	}
	writeRuntimeServerNotice(ctx, args.Stderr, connection)

	// 2. 生成显式目标的链接，或汇总本机 serve 的访问入口。
	page, err := GetWebUIURL(connection.URL, connection.Token)
	if err != nil {
		return err
	}
	var result webUIResult
	switch {
	case connection.Source == runtimeConnectionSourceLocal:
		result, err = getLocalWebUIResult(ctx, connection, page, args.Config.Server.PublicURL)
		if err != nil {
			return err
		}
	case strings.Contains(page, "#world="):
		result.RemoteURL = page
	default:
		result.URL = page
	}

	// 3. 输出入口，再按环境和参数决定是否打开当前目标。
	open := shouldOpenBrowser(runtime.GOOS, os.Getenv, flags.noOpen, flags.jsonOutput)
	if err := writeWebUIResult(args.Stdout, result, flags, open); err != nil {
		return err
	}
	if open {
		openBrowser(cmp.Or(result.LocalURL, result.RemoteURL, result.URL))
	}
	return nil
}

func getLocalWebUIResult(ctx context.Context, connection runtimeConnection, page, publicURL string) (webUIResult, error) {
	// 1. 使用实际监听范围决定是否列出网卡地址。
	result := webUIResult{LocalURL: page}
	if publicURL != "" {
		result.PublicURL = strings.TrimRight(publicURL, "/") + webUIPath + "#token=" + url.QueryEscape(connection.Token)
	}
	host, _, err := net.SplitHostPort(connection.Listen)
	if err != nil {
		return result, fmt.Errorf("parse server.listen %q: %w", connection.Listen, err)
	}
	listenIP := net.ParseIP(host)
	result.isLoopbackListen = listenIP.IsLoopback() || strings.EqualFold(host, "localhost")
	if host == "" || listenIP.IsUnspecified() {
		pageURL, err := url.Parse(page)
		if err != nil {
			return result, err
		}
		interfaces, _ := net.Interfaces()
		result.NetworkURLs = getWebNetworkURLs(*pageURL, interfaces, (*net.Interface).Addrs)
	}

	// 2. 在两秒内读取远程访问状态，查询失败时继续输出已有入口。
	quiet, err := telemetry.NewTelemetry(telemetry.NewTelemetryOpt(otel.GetTracerProvider(), otel.GetMeterProvider(), slog.New(slog.DiscardHandler)))
	if err != nil {
		return result, nil
	}
	statusCtx, cancel := context.WithTimeout(telemetry.ContextWithTelemetry(ctx, quiet), 2*time.Second)
	defer cancel()
	var status world.NodeStatus
	err = withRuntimeClient(statusCtx, connection, func(ctx context.Context, client runtimeclient.Client, _ string) error {
		var err error
		status, err = client.GetWorldStatus(ctx)
		return err
	})
	if err != nil || status.RemoteAccessURL == "" {
		return result, nil
	}
	result.RemoteURL = status.RemoteAccessURL
	switch {
	case status.RemoteAccessLocalOnly:
		result.RemoteStatus = "local_only"
	case slices.ContainsFunc(status.RemoteAccessRelays, func(relay world.RelayStatus) bool { return relay.Connected }):
		result.RemoteStatus = "ready"
	default:
		result.RemoteStatus = "connecting"
	}
	return result, nil
}

func writeWebUIResult(out io.Writer, result webUIResult, flags webCommandFlags, open bool) error {
	// 1. JSON 只写结构化结果，二维码选择首个可跨设备访问的入口。
	if flags.jsonOutput {
		return json.NewEncoder(out).Encode(result)
	}
	var qr *qrcode.QRCode
	if flags.qr {
		var crossDeviceURL string
		for _, candidate := range slices.Concat(
			[]string{result.PublicURL, result.RemoteURL, result.URL}, result.NetworkURLs, []string{result.LocalURL},
		) {
			if candidate != "" && !isLoopbackWebURL(candidate) {
				crossDeviceURL = candidate
				break
			}
		}
		if crossDeviceURL == "" {
			return errors.New("no cross-device URL available for QR code; enable world.remote_access, set server.public_url, or listen on a LAN interface")
		}
		var err error
		qr, err = qrcode.New(crossDeviceURL, qrcode.Medium)
		if err != nil {
			return err
		}
	}

	// 2. 按地址类型写入口，无可跨设备访问的入口时给出连接提示。
	remote := result.RemoteURL
	switch result.RemoteStatus {
	case "local_only":
		remote += " [local only]"
	case "connecting":
		remote += " [relay connecting]"
	}
	var output strings.Builder
	for _, entry := range []struct{ label, url string }{
		{"Public:", result.PublicURL}, {"Remote:", remote}, {"URL:", result.URL}, {"Local:", result.LocalURL},
	} {
		if entry.url != "" {
			fmt.Fprintf(&output, "%-9s%s\n", entry.label, entry.url)
		}
	}
	for _, network := range result.NetworkURLs {
		fmt.Fprintf(&output, "Network: %s\n", network)
	}
	if !open && cmp.Or(result.PublicURL, result.RemoteURL, result.URL) == "" && len(result.NetworkURLs) == 0 && isLoopbackWebURL(result.LocalURL) {
		reason := "no reachable network address found"
		if result.isLoopbackListen {
			reason = "only listening on localhost"
		}
		fmt.Fprintf(&output, "Hint:    %s; use ssh -L <port>:127.0.0.1:<port> <host>, enable world.remote_access, or set server.public_url.\n", reason)
	}
	if qr != nil {
		output.WriteString(qr.ToSmallString(false))
	}
	return writeText(out, output.String())
}

// isLoopbackWebURL 页面是否只能通过回环地址打开？
func isLoopbackWebURL(address string) bool {
	// 1. 取页面主机，识别 localhost 和 IPv4、IPv6 回环地址。
	page, err := url.Parse(address)
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(page.Hostname()), ".")
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || net.ParseIP(host).IsLoopback()
}

// shouldOpenBrowser 当前运行环境是否适合自动打开浏览器？
func shouldOpenBrowser(goos string, getenv func(string) string, noOpen, jsonOutput bool) bool {
	// 1. 尊重显式选项，SSH 下只输出可复制的链接。
	if noOpen || jsonOutput {
		return false
	}
	if getenv("SSH_CONNECTION") != "" || getenv("SSH_CLIENT") != "" || getenv("SSH_TTY") != "" {
		return false
	}
	return goos != "linux" || getenv("DISPLAY") != "" || getenv("WAYLAND_DISPLAY") != ""
}

// GetWebUIURL 将服务连接地址转成 WebUI 地址，并把登录令牌放在 fragment 中。
func GetWebUIURL(runtimeURL, token string) (string, error) {
	// 1. 解析连接地址；未提供令牌时读取地址里的 token 参数。
	connectionURL, err := url.Parse(runtimeURL)
	if err != nil {
		return "", fmt.Errorf("parse runtime server url: %w", err)
	}
	if strings.HasPrefix(connectionURL.Fragment, "world=") {
		_, err := world.ParseRemoteAccessURL(runtimeURL)
		return runtimeURL, err
	}
	if token == "" {
		token = connectionURL.Query().Get("token")
	}
	// 2. 清除原 fragment，生成 HTTP 页面地址及转义后的登录令牌。
	connectionURL.Fragment, connectionURL.RawFragment = "", ""
	pageURL, err := getRuntimeServerHTTPURL(connectionURL.String(), webUIPath)
	if err != nil {
		return "", err
	}
	return pageURL + "#token=" + url.QueryEscape(token), nil
}

// getWebNetworkURLs 按网卡和地址过滤局域网入口，保留原来的端口和 Token。
func getWebNetworkURLs(page url.URL, interfaces []net.Interface, getAddrs func(*net.Interface) ([]net.Addr, error)) []string {
	// 1. 只从活动的非回环网卡读取候选地址。
	var addresses []string
	port := page.Port()
	seen := map[string]bool{}
	for _, networkInterface := range interfaces {
		name := strings.ToLower(networkInterface.Name)
		if networkInterface.Flags&net.FlagUp == 0 || networkInterface.Flags&net.FlagLoopback != 0 ||
			slices.ContainsFunc([]string{"docker", "br-", "veth", "cni", "flannel", "kube", "virbr"}, func(prefix string) bool {
				return strings.HasPrefix(name, prefix)
			}) {
			continue
		}
		addrs, _ := getAddrs(&networkInterface)
		// 2. 保留非回环、非链路本地的 IPv4 地址，每个地址只输出一次。
		for _, addr := range addrs {
			var ip net.IP
			switch addr := addr.(type) {
			case *net.IPNet:
				ip = addr.IP
			case *net.IPAddr:
				ip = addr.IP
			}
			if ip.To4() == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || seen[ip.String()] {
				continue
			}
			seen[ip.String()] = true
			page.Host = net.JoinHostPort(ip.String(), port)
			addresses = append(addresses, page.String())
		}
	}
	return addresses
}

// openBrowser 尽力用系统默认浏览器打开 pageURL：macOS 用 open，其他系统用 xdg-open；启动后不等待，所有错误都忽略。
func openBrowser(pageURL string) {
	// 1. 启动打开命令，标准流不设置，即 /dev/null。
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	_ = exec.Command(name, pageURL).Start()
}
