package workspace_test

import (
	"path"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/workspace"
	"github.com/stretchr/testify/require"
)

func TestWorkspacePathStyle(t *testing.T) {
	for _, tc := range []struct {
		input, clean string
		absolute     bool
	}{
		{`C:\a\..\b`, `C:\b`, true}, {`C:/a`, `C:\a`, true}, {`\\server\share\x`, `\\server\share\x`, true}, {`a\b`, `a\b`, false},
	} {
		t.Run(tc.input, func(t *testing.T) {
			require.Equal(t, tc.absolute, workspace.IsAbsolutePath(defs.PathStyleWindows, tc.input))
			require.Equal(t, tc.clean, workspace.CleanPath(defs.PathStyleWindows, tc.input))
			require.Equal(t, path.IsAbs(tc.input), workspace.IsAbsolutePath(defs.PathStylePOSIX, tc.input))
			require.Equal(t, path.Clean(tc.input), workspace.CleanPath(defs.PathStylePOSIX, tc.input))
			require.Equal(t, path.Join("/work", tc.input), workspace.JoinPath(defs.PathStylePOSIX, "/work", tc.input))
		})
	}
	for _, tc := range []struct {
		base, target, want string
		fails              bool
	}{
		{`C:\a`, `c:\A\b`, `b`, false}, {`C:\a`, `D:\a\b`, "", true}, {`\\SERVER\share\a`, `\\server\SHARE\b`, `..\b`, false},
	} {
		t.Run(tc.target, func(t *testing.T) {
			got, err := workspace.GetRelativePath(defs.PathStyleWindows, tc.base, tc.target)
			if tc.fails {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
	require.Equal(t, `\\server\share\x`, workspace.JoinPath(defs.PathStyleWindows, `\\server\share\a`, `../x`))
}

// 测试用例取自 Go 的 path/filepath/path_test.go Windows 用例。
func TestWindowsPaths(t *testing.T) {
	const style = defs.PathStyleWindows
	for _, tc := range []struct {
		parts []string
		want  string
	}{
		{[]string{`C:`, `a`}, `C:a`}, {[]string{`C:`, `a`, `b`}, `C:a\b`}, {[]string{`C:`, ``, `b`}, `C:b`},
		{[]string{`C:`, ``}, `C:.`}, {[]string{`C:`, `\a`}, `C:\a`}, {[]string{`\`, `a`}, `\a`},
		{[]string{`\`, `\\a\b`, `c`}, `\a\b\c`}, {[]string{`\\`, `a`, `b`}, `\\a\b`},
		{[]string{`//host/share`, `foo/bar`}, `\\host\share\foo\bar`}, {[]string{`C:\Windows\`, `System32`}, `C:\Windows\System32`},
	} {
		require.Equal(t, tc.want, workspace.JoinPath(style, tc.parts...), "%q", tc.parts)
	}
	for _, tc := range []struct{ input, want string }{
		{`c:`, `c:.`}, {`c:\`, `c:\`}, {`c:abc\..\..\.\.\..\def`, `c:..\..\def`}, {`c:\abc\def\..\..`, `c:\`},
		{`c:\..\abc`, `c:\abc`}, {`/`, `\`}, {`\\host\share\foo\..\bar`, `\\host\share\bar`}, {`\\host\share\`, `\\host\share\`},
		{`//host/share/foo/../baz`, `\\host\share\baz`}, {`\\a\b`, `\\a\b`}, {`.\c:`, `.\c:`}, {`a/../c:`, `.\c:`},
	} {
		require.Equal(t, tc.want, workspace.CleanPath(style, tc.input), "%q", tc.input)
	}
	for _, tc := range []struct{ base, target, want string }{
		{`C:a\b\c`, `C:a/b/d`, `..\d`}, {`C:\`, `D:\`, `err`}, {`C:`, `D:`, `err`}, {`C:\Projects`, `c:\projects\src`, `src`},
		{`C:\Projects`, `c:\projects`, `.`}, {`C:\Projects\a\..`, `c:\projects`, `.`}, {`\\host\share`, `\\host\share\file.txt`, `file.txt`},
		{`\\host\share\folder`, `\\host\share`, `err`}, {`\\host\share\folder`, `\\host\share\`, `..`},
	} {
		got, err := workspace.GetRelativePath(style, tc.base, tc.target)
		if tc.want == "err" {
			require.Error(t, err)
			continue
		}
		require.NoError(t, err, "%q -> %q", tc.base, tc.target)
		require.Equal(t, tc.want, got)
	}
	for _, tc := range []struct {
		input string
		want  bool
	}{
		{`C:\`, true}, {`c\`, false}, {`c::`, false}, {`c:`, false}, {`/`, false}, {`\Windows`, false}, {`c:a\b`, false},
		{`c:/a/b`, true}, {`\\host\share`, true}, {`\\host\share\`, true}, {`//host/share/foo/bar`, true}, {`\\i\..\c$`, false},
	} {
		require.Equal(t, tc.want, workspace.IsAbsolutePath(style, tc.input), "%q", tc.input)
	}
	for _, tc := range []struct {
		input string
		want  bool
	}{
		{`NUL`, false}, {`nul `, false}, {`nul.`, false}, {`com0`, true}, {`cOm1`, false}, {`lpt³`, false}, {`./nul`, false},
		{`\a`, false}, {`C:`, false}, {`..\a`, false}, {`a/../c:`, false}, {`conin$`, false}, {`dollar$`, true},
	} {
		require.Equal(t, tc.want, workspace.IsLocalWindowsPath(tc.input), "%q", tc.input)
	}
}

// processExit 是一次 Process.Wait 的结果。
type processExit struct {
	code int
	err  error
}

// waitInBackground 后台等待命令结束并交回退出结果。
func waitInBackground(process workspace.Process) <-chan processExit {
	// 1. 启动 Wait，将退出码和错误写入缓冲通道。
	exited := make(chan processExit, 1)
	go func() {
		code, err := process.Wait()
		exited <- processExit{
			code: code,
			err:  err,
		}
	}()
	return exited
}

// waitProcess 等待测试命令退出。
func waitProcess(t *testing.T, process workspace.Process) (int, error) {
	// 1. 最多等待后台退出结果五秒，超时后调用 Terminate 并结束测试。
	t.Helper()
	select {
	case exit := <-waitInBackground(process):
		return exit.code, exit.err
	case <-time.After(5 * time.Second):
		_ = process.Terminate()
		t.Fatal("process did not finish")
		return 0, nil
	}
}
