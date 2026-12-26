//go:build windows

package workspace_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/VaalaCat/openvaala/pkg/workspace"
	"golang.org/x/sys/windows"
)

func TestWindowsLocalProcessRequest(t *testing.T) {
	for _, tc := range []struct {
		name       string
		request    workspace.ProcessRequest
		want       string
		wantStderr string
		wantExit   int
	}{
		{
			name:    "powershell",
			request: workspace.ProcessRequest{Command: `Write-Output ($env:OPENVAALA_TEST + ' from PowerShell')`, Env: []string{"OPENVAALA_TEST=hello"}},
			want:    "hello from PowerShell",
		},
		{
			name:    "powershell utf8 quotes and newline",
			request: workspace.ProcessRequest{Command: "Write-Output '你好 \"A\"'\nWrite-Output '第二行 isn''t ASCII'"},
			want:    "你好 \"A\"\n第二行 isn't ASCII",
		},
		{
			name:       "powershell text stderr and exit code",
			request:    workspace.ProcessRequest{Command: `Write-Error '中文错误'; exit 23`},
			wantStderr: "中文错误",
			wantExit:   23,
		},
		{
			name: "git executable and environment",
			request: workspace.ProcessRequest{Program: "git", Args: []string{"config", "--get", "openvaala.test"}, Env: []string{
				"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=openvaala.test", "GIT_CONFIG_VALUE_0=space ' & output",
			}},
			want: "space ' & output",
		},
		{
			name:    "args and standard input",
			request: workspace.ProcessRequest{Program: "findstr.exe", Args: []string{"/l", "/c:has space"}, Stdin: strings.NewReader("no\r\nhas space\r\n")},
			want:    "has space",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			ws, err := workspace.NewLocalWorkspace(workspace.NewLocalWorkspaceOpt(root))
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			var stdout, stderr bytes.Buffer
			tc.request.Directory, tc.request.Stdout, tc.request.Stderr = root, &stdout, &stderr
			process, err := ws.StartProcess(ctx, &tc.request)
			if err != nil {
				t.Fatal(err)
			}
			if code, err := process.Wait(); code != tc.wantExit || err != nil || strings.TrimSpace(strings.ReplaceAll(stdout.String(), "\r\n", "\n")) != tc.want || !strings.Contains(stderr.String(), tc.wantStderr) || strings.Contains(stderr.String(), "#< CLIXML") {
				t.Fatalf("exit=%d err=%v stdout=%q stderr=%q", code, err, stdout.String(), stderr.String())
			}
		})
	}
}

func TestWindowsLocalConPTY(t *testing.T) {
	for _, tc := range []struct {
		name    string
		program string
		input   string
		want    string
	}{
		{name: "default shell", input: "Write-Output (20+22)\r", want: "42"},
		{name: "cmd with resize", program: "cmd.exe", input: "mode con\r", want: "101"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			ws, err := workspace.NewLocalWorkspace(workspace.NewLocalWorkspaceOpt(root))
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			reader, writer := io.Pipe()
			defer reader.Close()
			defer writer.Close()
			outputFound := make(chan struct{})
			go func() {
				matched := false
				scanner := bufio.NewScanner(reader)
				for scanner.Scan() {
					if !matched && strings.Contains(scanner.Text(), tc.want) {
						close(outputFound)
						matched = true
					}
				}
			}()
			process, err := ws.StartProcess(ctx, &workspace.ProcessRequest{Program: tc.program, Directory: root, TTY: true, Stdout: writer})
			if err != nil {
				t.Fatal(err)
			}
			defer process.Close()
			if err := process.ResizeTerminal(32, 101); err != nil {
				t.Fatal(err)
			}
			if _, err := process.WriteTerminalInput([]byte(tc.input)); err != nil {
				t.Fatal(err)
			}
			select {
			case <-outputFound:
			case <-ctx.Done():
				t.Fatalf("terminal did not output %q", tc.want)
			}
			if _, err := process.WriteTerminalInput([]byte("exit\r")); err != nil {
				t.Fatal(err)
			}
			if code, err := process.Wait(); err != nil || code != 0 {
				t.Fatalf("exit=%d err=%v", code, err)
			}
		})
	}
}

func TestWindowsLocalJobObject(t *testing.T) {
	for _, reason := range []string{"cancel context", "terminate process"} {
		t.Run(reason, func(t *testing.T) {
			root := t.TempDir()
			ws, err := workspace.NewLocalWorkspace(workspace.NewLocalWorkspaceOpt(root))
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			reader, writer := io.Pipe()
			defer reader.Close()
			defer writer.Close()
			process, err := ws.StartProcess(ctx, &workspace.ProcessRequest{
				Program:   executable,
				Args:      []string{"-test.run=^TestWindowsJobProcess$"},
				Env:       []string{"OPENVAALA_WINDOWS_JOB_TEST=parent"},
				Directory: root,
				Stdout:    writer,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer process.Close()
			line := make(chan string, 1)
			go func() {
				text, _ := bufio.NewReader(reader).ReadString('\n')
				line <- text
			}()
			var pid uint64
			select {
			case text := <-line:
				pid, err = strconv.ParseUint(strings.TrimSpace(text), 10, 32)
				if err != nil {
					t.Fatalf("child PID %q: %v", text, err)
				}
			case <-ctx.Done():
				t.Fatal("process did not start a child")
			}
			child, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(child)
			if reason == "cancel context" {
				cancel()
			} else if err := process.Terminate(); err != nil {
				t.Fatal(err)
			}
			if code, err := process.Wait(); code != -1 || err != nil {
				t.Fatalf("exit=%d err=%v", code, err)
			}
			if result, err := windows.WaitForSingleObject(child, 3000); err != nil || result != windows.WAIT_OBJECT_0 {
				t.Fatalf("child process survived: wait result=%d err=%v", result, err)
			}
		})
	}
}

// TestWindowsJobProcess 在独立进程里启动仍在运行的测试子进程，输出子进程号。
func TestWindowsJobProcess(t *testing.T) {
	switch os.Getenv("OPENVAALA_WINDOWS_JOB_TEST") {
	case "parent":
		child := exec.Command(os.Args[0], "-test.run=^TestWindowsJobProcess$")
		child.Env = append(os.Environ(), "OPENVAALA_WINDOWS_JOB_TEST=child")
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		fmt.Println(child.Process.Pid)
		_ = child.Wait()
	case "child":
		time.Sleep(time.Minute)
	}
}

func TestWindowsLocalWriteFile(t *testing.T) {
	for _, tc := range []struct {
		name          string
		createOnly    bool
		wantSuccesses int
	}{
		{name: "exclusive create", createOnly: true, wantSuccesses: 1},
		{name: "overwrite", wantSuccesses: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			ws, err := workspace.NewLocalWorkspace(workspace.NewLocalWorkspaceOpt(root))
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "file with spaces.txt")
			if !tc.createOnly {
				if err := os.WriteFile(path, []byte("long old contents"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			results := make(chan error, 2)
			var writes sync.WaitGroup
			for _, text := range []string{"first", "second"} {
				write := func() { results <- ws.WriteFile(t.Context(), path, []byte(text), 0600, tc.createOnly) }
				if tc.createOnly {
					writes.Go(write)
				} else {
					write()
				}
			}
			writes.Wait()
			close(results)
			successes := 0
			for err := range results {
				if err == nil {
					successes++
				} else if !tc.createOnly || !errors.Is(err, fs.ErrExist) {
					t.Fatal(err)
				}
			}
			if successes != tc.wantSuccesses {
				t.Fatalf("successful writes=%d, want %d", successes, tc.wantSuccesses)
			}
			data, err := os.ReadFile(path)
			if err != nil || (string(data) != "second" && (!tc.createOnly || string(data) != "first")) {
				t.Fatalf("file content %q: %v", data, err)
			}
		})
	}
}

// observedPipeInput 报告被阻塞的读取开始和结束。
type observedPipeInput struct {
	*io.PipeReader
	reading  chan struct{}
	returned chan struct{}
}

// Read 记录测试进程的输入读取。
func (p *observedPipeInput) Read(data []byte) (int, error) {
	// 1. 在等待管道输入前后发送通知。
	close(p.reading)
	defer close(p.returned)
	return p.PipeReader.Read(data)
}

// TestWindowsLocalEarlyExit 验证退出或取消会结束标准输入转发。
func TestWindowsLocalEarlyExit(t *testing.T) {
	for _, tt := range []struct {
		name   string
		file   bool
		cancel bool
	}{
		{name: "file pipe", file: true},
		{name: "reader pipe at exit"},
		{name: "reader pipe at cancellation", cancel: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			ws, err := workspace.NewLocalWorkspace(workspace.NewLocalWorkspaceOpt(root))
			if err != nil {
				t.Fatal(err)
			}
			var input io.ReadCloser
			var writer io.WriteCloser
			var observed *observedPipeInput
			if tt.file {
				r, w, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				input, writer = r, w
			} else {
				r, w := io.Pipe()
				observed = &observedPipeInput{
					PipeReader: r,
					reading:    make(chan struct{}),
					returned:   make(chan struct{}),
				}
				input, writer = observed, w
			}
			defer input.Close()
			defer writer.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			args, wantCode := []string{"/c", "exit", "0"}, 0
			if tt.cancel {
				args, wantCode = []string{"/c", "ping -n 31 127.0.0.1 > nul"}, -1
			}
			process, err := ws.StartProcess(ctx, &workspace.ProcessRequest{
				Program:   "cmd.exe",
				Args:      args,
				Directory: root,
				Stdin:     input,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer process.Close()
			if observed != nil {
				select {
				case <-observed.reading:
				case <-ctx.Done():
					t.Fatal("stdin copy did not start")
				}
			}
			if tt.cancel {
				cancel()
			}
			finished := make(chan error, 1)
			go func() {
				code, err := process.Wait()
				if err == nil && code != wantCode {
					err = fmt.Errorf("unexpected exit code %d", code)
				}
				finished <- err
			}()
			select {
			case err := <-finished:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("process waited on input after exit")
			}
			if observed != nil {
				select {
				case <-observed.returned:
				default:
					t.Fatal("stdin copy still reading after Wait")
				}
			} else if _, err := input.(*os.File).Stat(); err != nil {
				t.Fatalf("caller's input file was closed: %v", err)
			}
		})
	}
}
