package workspace

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/telemetry"
)

// newFileMetadata 提取文件类型、大小、权限和修改时间。
func newFileMetadata(info fs.FileInfo) *FileMetadata {
	// 1. 读取 FileInfo 并填写元数据。
	return &FileMetadata{
		IsDirectory: info.IsDir(),
		IsFile:      info.Mode().IsRegular(),
		IsSymlink:   info.Mode()&fs.ModeSymlink != 0,
		Size:        info.Size(),
		Mode:        info.Mode().Perm(),
		ModifiedAt:  info.ModTime(),
	}
}

// newDirectoryEntries 把文件系统目录项转成按名称排序的条目。
func newDirectoryEntries(entries []fs.DirEntry) []*DirectoryEntry {
	// 1. 提取名称和类型，再按名称排序。
	directoryEntries := make([]*DirectoryEntry, 0, len(entries))
	for _, entry := range entries {
		directoryEntries = append(directoryEntries, &DirectoryEntry{
			Name:        entry.Name(),
			IsDirectory: entry.IsDir(),
			IsFile:      entry.Type().IsRegular(),
		})
	}
	slices.SortFunc(directoryEntries, func(a, b *DirectoryEntry) int { return strings.Compare(a.Name, b.Name) })
	return directoryEntries
}

// getRelativePath 计算目标相对工作区根目录的路径。
func getRelativePath(root, path string) (string, error) {
	// 1. 清理路径并计算相对路径，越界的 .. 及其下级路径返回错误。
	relative, err := filepath.Rel(root, filepath.Clean(path))
	if err != nil || !filepath.IsLocal(relative) {
		return "", ErrOutsideWorkspace
	}
	return relative, nil
}

// getAbsolutePath 解析目标的规范化绝对路径。
func getAbsolutePath(root, target string) string {
	// 1. 绝对路径直接清理，其他路径与根目录拼接。
	if filepath.IsAbs(target) {
		return filepath.Clean(target)
	}
	return filepath.Join(root, target)
}

// splitWindowsVolume 分开盘符或 UNC 共享名与剩余路径；传入的分隔符已统一为 /。
func splitWindowsVolume(p string) (volume, rest string) {
	if len(p) >= 2 && p[1] == ':' && (p[0]|32) >= 'a' && (p[0]|32) <= 'z' {
		return p[:2], p[2:]
	}
	if unc, ok := strings.CutPrefix(p, "//"); ok {
		host, behindHost, found := strings.Cut(unc, "/")
		share, rest, slashed := strings.Cut(behindHost, "/")
		if found && host != "" && host != "." && host != ".." && share != "" && share != "." && share != ".." {
			if slashed {
				rest = "/" + rest
			}
			return "//" + host + "/" + share, rest
		}
	}
	return "", p
}

// IsAbsolutePath 路径在指定写法下是绝对路径吗？
func IsAbsolutePath(style defs.PathStyle, p string) bool {
	if style != defs.PathStyleWindows {
		return path.IsAbs(p)
	}
	volume, rest := splitWindowsVolume(strings.ReplaceAll(p, `\`, "/"))
	return strings.HasPrefix(volume, "//") || volume != "" && path.IsAbs(rest)
}

// CleanPath 清理路径中的重复分隔符、. 和 ..。
func CleanPath(style defs.PathStyle, p string) string {
	if style != defs.PathStyleWindows {
		return path.Clean(p)
	}
	p = strings.ReplaceAll(p, `\`, "/")
	volume, rest := splitWindowsVolume(p)
	if strings.HasPrefix(volume, "//") && rest == "" {
		return strings.ReplaceAll(volume, "/", `\`)
	}
	if volume == "" && strings.HasPrefix(p, "//") && !strings.Contains(p[2:], "/") {
		return strings.ReplaceAll(p, "/", `\`)
	}
	rest = path.Clean(rest)
	if volume == "" {
		first, _, _ := strings.Cut(rest, "/")
		original, _, _ := strings.Cut(p, "/")
		if first != original && strings.Contains(first, ":") {
			rest = "./" + rest
		}
		if strings.HasPrefix(rest, "/??/") && !strings.HasPrefix(p, "/??/") {
			rest = "/." + rest
		}
	}
	return strings.ReplaceAll(volume+rest, "/", `\`)
}

// JoinPath 按指定写法拼接并清理非空路径段。
func JoinPath(style defs.PathStyle, elements ...string) string {
	if style != defs.PathStyleWindows {
		return path.Join(elements...)
	}
	var joined strings.Builder
	var last byte
	for _, element := range elements {
		if element == "" {
			continue
		}
		switch {
		case joined.Len() == 0, last == ':':
		case last == '\\' || last == '/':
			element = strings.TrimLeft(element, `/\`)
			if joined.Len() == 1 && (element == "??" || strings.HasPrefix(element, `??\`) || strings.HasPrefix(element, "??/")) {
				joined.WriteString(`.\`)
			}
		default:
			joined.WriteByte('\\')
		}
		if element != "" {
			joined.WriteString(element)
			last = element[len(element)-1]
		}
	}
	if joined.Len() == 0 {
		return ""
	}
	return CleanPath(style, joined.String())
}

// GetRelativePath 计算从 base 到 target 的相对路径，不跨盘符或 UNC 共享。
func GetRelativePath(style defs.PathStyle, base, target string) (string, error) {
	base, target = CleanPath(style, base), CleanPath(style, target)
	equal, separator := strings.EqualFold, "/"
	var baseVolume, targetVolume string
	if style == defs.PathStyleWindows {
		baseVolume, base = splitWindowsVolume(strings.ReplaceAll(base, `\`, "/"))
		targetVolume, target = splitWindowsVolume(strings.ReplaceAll(target, `\`, "/"))
		separator = `\`
	} else {
		equal = func(a, b string) bool { return a == b }
	}
	if equal(baseVolume, targetVolume) && equal(base, target) {
		return ".", nil
	}
	if base == "" && strings.HasPrefix(baseVolume, "//") {
		base = "/"
	}
	if !equal(baseVolume, targetVolume) || path.IsAbs(base) != path.IsAbs(target) {
		return "", ErrOutsideWorkspace
	}
	base, target = strings.TrimPrefix(base, "/"), strings.TrimPrefix(target, "/")
	if base == "." {
		base = ""
	}
	if target == "." {
		target = ""
	}
	for base != "" && target != "" {
		a, nextBase, _ := strings.Cut(base, "/")
		b, nextTarget, _ := strings.Cut(target, "/")
		if !equal(a, b) {
			break
		}
		base, target = nextBase, nextTarget
	}
	if base == ".." || strings.HasPrefix(base, "../") {
		return "", ErrOutsideWorkspace
	}
	var relative []string
	if base != "" {
		for range strings.SplitSeq(base, "/") {
			relative = append(relative, "..")
		}
	}
	if target != "" {
		relative = append(relative, strings.Split(target, "/")...)
	}
	if len(relative) == 0 {
		return ".", nil
	}
	return strings.Join(relative, separator), nil
}

// GetWorkspaceAbsolutePath 按工作区的路径格式，以 base 为基准解析路径。
func GetWorkspaceAbsolutePath(ws Workspace, base, target string) string {
	// 1. 绝对路径直接清理，其余路径与基准目录拼接。
	style := ws.GetPathStyle()
	if IsAbsolutePath(style, target) {
		return CleanPath(style, target)
	}
	return JoinPath(style, base, target)
}

// GetWorkspaceParentPath 返回目标按工作区路径规则解析的父目录。
func GetWorkspaceParentPath(ws Workspace, target string) string {
	// 1. 按工作区使用的分隔符寻找父目录。
	if ws.GetPathStyle() != defs.PathStyleWindows {
		return path.Dir(target)
	}
	volume, rest := splitWindowsVolume(strings.ReplaceAll(target, `\`, "/"))
	if strings.HasPrefix(volume, "//") && (rest == "" || rest == "/") {
		return strings.ReplaceAll(volume+rest, "/", `\`)
	}
	return CleanPath(defs.PathStyleWindows, volume+path.Dir(rest))
}

// GetWorkspaceRelativePath 返回根目录内的相对路径，使用 / 分隔。
func GetWorkspaceRelativePath(ws Workspace, root, target string) (string, error) {
	style := ws.GetPathStyle()
	relative, err := GetRelativePath(style, root, target)
	if style == defs.PathStyleWindows {
		if !IsLocalWindowsPath(relative) {
			return "", ErrOutsideWorkspace
		}
		relative = strings.ReplaceAll(relative, `\`, "/")
	}
	if err != nil || relative == ".." || strings.HasPrefix(relative, "../") {
		return "", ErrOutsideWorkspace
	}
	return relative, nil
}

// IsLocalWindowsPath 路径是能安全放在工作区根目录下的 Windows 相对路径吗？
func IsLocalWindowsPath(p string) bool {
	p = strings.ReplaceAll(p, `\`, "/")
	if p == "" || path.IsAbs(p) || strings.ContainsAny(p, ":\x00") {
		return false
	}
	for part := range strings.SplitSeq(p, "/") {
		name, _, _ := strings.Cut(strings.TrimRight(part, " "), ".")
		name = strings.ToUpper(strings.TrimRight(name, " "))
		switch name {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
			return false
		}
		if (strings.HasPrefix(name, "COM") || strings.HasPrefix(name, "LPT")) && strings.Contains("123456789¹²³", name[3:]) && len([]rune(name[3:])) == 1 {
			return false
		}
	}
	cleaned := path.Clean(p)
	return cleaned != ".." && !strings.HasPrefix(cleaned, "../")
}

// IsWorkspacePathWithin 已清理的绝对目标路径是否等于或位于根目录内？
func IsWorkspacePathWithin(ws Workspace, root, target string) bool {
	// 1. 检查是否存在不越界的相对路径。
	_, err := GetWorkspaceRelativePath(ws, root, target)
	return err == nil
}

// getPOSIXAbsolutePath 解析 POSIX 路径。
func getPOSIXAbsolutePath(base, target string) string {
	// 1. 绝对路径直接清理，其余路径与基准目录拼接。
	if path.IsAbs(target) {
		return path.Clean(target)
	}
	return path.Join(base, target)
}

// appendFileAt 核对文件大小后写入，偏移不符时只返回已有大小。
func appendFileAt(file interface {
	Stat() (fs.FileInfo, error)
	io.WriterAt
}, offset int64, data []byte) (int64, bool, error) {
	// 1. 在打开的文件上核对大小，再从该位置写入。
	info, err := file.Stat()
	if err != nil {
		return 0, false, err
	}
	if !info.Mode().IsRegular() {
		return 0, false, ErrNotRegularFile
	}
	if info.Size() != offset {
		return info.Size(), false, nil
	}
	if len(data) == 0 {
		return info.Size(), true, nil
	}
	n, err := file.WriteAt(data, offset)
	return offset + int64(n), true, err
}

// readFileContent 从指定偏移读取一页内容并报告文件大小和 EOF。
func readFileContent(file io.ReadSeeker, size, offset int64, limit int) (*FileContent, error) {
	// 1. 按 limit 和已知剩余大小分配缓冲，定位到 offset。
	bufferSize := limit
	if size > 0 && size-offset < int64(limit) {
		bufferSize = int(max(size-offset, 0))
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	// 2. 读取缓冲长度的内容，把 EOF 和不足一页作为读到末尾处理。
	content := make([]byte, bufferSize)
	count, err := io.ReadFull(file, content)
	reachedEOF := errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
	if err != nil && !reachedEOF {
		return nil, err
	}
	return &FileContent{
		Content: content[:count],
		Size:    size,
		EOF:     reachedEOF || (size > 0 && offset+int64(count) >= size),
	}, nil
}

// getOutputWriter 选择命令输出的写入端。
func getOutputWriter(writer io.Writer) io.Writer {
	// 1. nil 时返回 io.Discard，否则返回原 writer。
	if writer == nil {
		return io.Discard
	}
	return writer
}

// closeFiles 关闭传入的文件。
func closeFiles(files ...*os.File) {
	// 1. 逐个关闭文件，忽略关闭错误。
	for _, file := range files {
		if file != nil {
			_ = file.Close()
		}
	}
}

// parseSSHAddress 从 [user@]host[:port] 解析出 SSH 用户名和 host:port。
func parseSSHAddress(address string) (string, string, error) {
	// 1. 拆分可选用户名和主机端口，省略端口时使用 22，再检查主机名。
	userName, host := "", address
	if index := strings.LastIndex(address, "@"); index >= 0 {
		userName, host = address[:index], address[index+1:]
	}
	hostName, port, err := net.SplitHostPort(host)
	if err != nil {
		hostName, port = strings.Trim(host, "[]"), "22"
	}
	if strings.TrimSpace(hostName) == "" {
		return "", "", fmt.Errorf("ssh address %q requires a host", address)
	}
	// 2. 用户名缺失时读取本机用户，返回规范化的 host:port。
	if userName == "" {
		current, err := user.Current()
		if err != nil {
			return "", "", fmt.Errorf("ssh address %q has no user: %w", address, err)
		}
		userName = current.Username
	}
	return userName, net.JoinHostPort(hostName, port), nil
}

// newSSHLogger 返回带远端主机和端口的日志对象。
func newSSHLogger(pipeline *telemetry.Telemetry, hostPort string) *slog.Logger {
	// 1. 拆分规范化地址，给遥测日志补充地址和数字端口。
	host, port, _ := net.SplitHostPort(hostPort)
	portNumber, _ := strconv.Atoi(port)
	return telemetry.GetLogger(telemetry.ContextWithTelemetry(context.Background(), pipeline)).With("server.address", host, "server.port", portNumber)
}

// getSSHDialError 整理 SSH 拨号的失败原因。
func getSSHDialError(ctx context.Context, err error) error {
	// 1. ctx 已结束时同时包装 ctx 错误和拨号错误，否则返回原错误。
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("%w: %w", ctxErr, err)
	}
	return err
}

// QuoteShellWord 把文本编码为 bash 的单个参数。
func QuoteShellWord(word string) string {
	// 1. 用单引号包裹文本，转义文本中的单引号。
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// terminalShellCommand 是终端里运行的命令（经 bash -c，本机和 SSH 相同）：先保证 HOME 有值（没有时取当前用户的主目录，再退到 /tmp），
// 再按 $SHELL、fish、zsh、bash、sh、mksh 的顺序选第一个能找到的 shell，以登录 shell 的方式替换当前进程；都找不到时退出码为 127。
const terminalShellCommand = `if [ -z "$HOME" ]; then HOME=$(cd ~ 2>/dev/null && pwd); fi; [ -n "$HOME" ] || HOME=/tmp; export HOME
for shell in "$SHELL" fish zsh bash sh mksh; do
  shell_path=$(command -v "$shell" 2>/dev/null) && [ -x "$shell_path" ] && exec "$shell_path" -l
done
echo "no usable shell found" >&2
exit 127`

// getTerminalSize 返回 TTY 命令的终端尺寸；行或列为零时按 24×80。
func getTerminalSize(rows, cols uint16) (uint16, uint16) {
	// 1. 行列数为零时各自取默认值。
	if rows == 0 {
		rows = 24
	}
	if cols == 0 {
		cols = 80
	}
	return rows, cols
}

// getSSHProcessCommand 生成远端 bash 命令，记录命令进程组号。
func getSSHProcessCommand(request *ProcessRequest, pgidPath, browserSessionName string) string {
	// 1. 选择默认交互 Shell、Shell 命令或逐项引用的程序和参数。
	directory := QuoteShellWord(request.Directory)
	commandLine := request.Command
	if commandLine == "" && request.TTY {
		commandLine = terminalShellCommand
	}
	command := "bash -c " + QuoteShellWord(commandLine)
	if request.Program != "" {
		command = QuoteShellWord(request.Program)
		for _, arg := range request.Args {
			command += " " + QuoteShellWord(arg)
		}
	}
	if request.Program != "" || len(request.Env) != 0 {
		prefix := "env --"
		for _, variable := range request.Env {
			prefix += " " + QuoteShellWord(variable)
		}
		command = prefix + " " + command
	}
	pgidFile := QuoteShellWord(pgidPath)
	// 2. 非 TTY 命令用 Bash 作业控制启动独立进程组，记录 $!，退出后清理进程组。
	script := "cd -- " + directory + " || exit 1\n" +
		"set -m\n" +
		command + " <&0 &\n" +
		"pid=$!\n" +
		"echo \"$pid\" > " + pgidFile + "\n" +
		"wait \"$pid\" 2>/dev/null\n" + // 丢弃 wait 输出的作业状态
		"code=$?\n" +
		"kill -KILL -- -\"$pid\" 2>/dev/null\n" +
		"exit \"$code\"\n"
	if request.TTY {
		// 3. TTY 命令用 ps 读取并记录当前进程组号，再 exec 命令，沿用这个进程组和 PTY。
		script = "export COLORTERM=truecolor\n" +
			"read -r pgid < <(ps -o pgid= -p \"$$\") || exit 1\n" +
			"echo \"$pgid\" > " + pgidFile + "\n" +
			"cd -- " + directory + " || exit 1\n" +
			"exec " + command + "\n"
	}
	// 4. 给普通命令和终端脚本设置默认浏览器会话。
	if browserSessionName != "" {
		script = "export AGENT_BROWSER_SESSION=" + QuoteShellWord(browserSessionName) + "\n" + script
	}
	return getSSHBashCommand(script)
}

// getSSHTerminateCommand 生成结束远端进程组并报告是否成功的命令。
func getSSHTerminateCommand(pgidPath string) string {
	// 1. 生成等待进程组号文件最多约两秒的脚本；号码无效退出 1，SIGKILL 成功退出 0。
	// kill 失败后用 kill -0 检查，进程组仍存在退出 1，否则退出 0。
	pgidFile := QuoteShellWord(pgidPath)
	script := "for _ in $(seq 20); do [ -s " + pgidFile + " ] && break; sleep 0.1; done\n" +
		"pgid=$(cat " + pgidFile + " 2>/dev/null)\n" +
		"case \"$pgid\" in ''|*[!0-9]*) exit 1 ;; esac\n" +
		"kill -KILL -- -\"$pgid\" 2>/dev/null && exit 0\n" +
		"kill -0 -- -\"$pgid\" 2>/dev/null && exit 1\n" +
		"exit 0\n"
	return getSSHBashCommand(script)
}

// getSSHBashCommand 把脚本编码为 base64，生成在远端 bash 里解码执行的命令。
func getSSHBashCommand(script string) string {
	// 1. 编码脚本，拼入 bash 解码并 eval 的命令；远端须有 base64。
	encoded := base64.StdEncoding.EncodeToString([]byte(script))
	return "bash -c 'eval \"$(echo " + encoded + " | base64 -d)\"'"
}

// GetFileText 分块读取文件全文并返回文本。
func GetFileText(ctx context.Context, source Workspace, path string) (string, error) {
	// 1. 每次读取最多 1 MB，追加内容直到 EOF；未到 EOF 却读不到内容时返回 io.ErrNoProgress。
	var text strings.Builder
	for offset := int64(0); ; {
		part, err := source.ReadFile(ctx, path, offset, 1<<20)
		if err != nil {
			return "", err
		}
		text.Write(part.Content)
		if part.EOF {
			return text.String(), nil
		}
		if len(part.Content) == 0 {
			return "", io.ErrNoProgress
		}
		offset += int64(len(part.Content))
	}
}

// splitMemoryPath 把清理后的记忆工作区路径拆成第一段名字和后面的相对路径；根目录的名字为空。
func splitMemoryPath(cleaned string) (name, relative string) {
	// 1. 去掉开头的 /，按第一个 / 拆开。
	name, relative, _ = strings.Cut(strings.TrimPrefix(cleaned, "/"), "/")
	return name, relative
}

// isMemoryTopDirectory 清理后的路径是不是记忆工作区的根目录、user 目录或 project 目录？
func isMemoryTopDirectory(cleaned string) bool {
	// 1. 这三个目录由记忆工作区自己提供，不对应可以删除或覆盖的真实文件。
	return cleaned == "/" || cleaned == "/user" || cleaned == "/project"
}
