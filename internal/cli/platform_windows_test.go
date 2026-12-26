//go:build windows

package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsDataDirectoryLock(t *testing.T) {
	for _, tc := range []struct {
		name    string
		release func(*os.File) error
	}{
		{name: "explicit unlock", release: unlockDataDir},
		{name: "close releases lock", release: (*os.File).Close},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := filepath.Join(t.TempDir(), "runtime.lock")
			first, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0600)
			if err != nil {
				t.Fatal(err)
			}
			defer first.Close()
			second, err := os.OpenFile(name, os.O_RDWR, 0600)
			if err != nil {
				t.Fatal(err)
			}
			defer second.Close()
			if err := lockDataDir(first); err != nil {
				t.Fatal(err)
			}
			conflict := make(chan error, 1)
			go func() { conflict <- lockDataDir(second) }()
			select {
			case err := <-conflict:
				if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
					t.Fatalf("contending lock = %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("contending lock blocked")
			}
			if err := tc.release(first); err != nil {
				t.Fatal(err)
			}
			if err := lockDataDir(second); err != nil {
				t.Fatalf("lock after release: %v", err)
			}
			if err := unlockDataDir(second); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWindowsDetachedCommand(t *testing.T) {
	command := exec.CommandContext(t.Context(), "cmd.exe", "/c", "echo detached")
	configureDetachedCmd(command)
	if got := command.SysProcAttr.CreationFlags; got != windows.CREATE_NEW_PROCESS_GROUP|windows.DETACHED_PROCESS|windows.CREATE_NO_WINDOW {
		t.Fatalf("creation flags = %#x", got)
	}
	if output, err := command.Output(); err != nil || string(output) != "detached\r\n" {
		t.Fatalf("output=%q err=%v", output, err)
	}
}

// TestWindowsRestartServeProcess 核对启动成功与失败时的结果。
func TestWindowsRestartServeProcess(t *testing.T) {
	for _, name := range []string{"starts replacement", "missing executable"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(dir, "restarted.txt")
			if name == "missing executable" {
				executable = filepath.Join(dir, "missing.exe")
			}
			err = restartServeProcess(executable, []string{executable, "-test.run=^TestWindowsReplacementProcess$"}, append(os.Environ(), "OPENVAALA_TEST_RESTART_FILE="+target))
			if name == "missing executable" {
				if err == nil {
					t.Fatal("restart reported success for missing executable")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				if data, err := os.ReadFile(target); err == nil && string(data) == "restarted" {
					return
				}
			}
			t.Fatal("replacement did not write its startup marker")
		})
	}
}

// TestWindowsReplacementProcess 是重启测试的子进程入口。
func TestWindowsReplacementProcess(t *testing.T) {
	if name := os.Getenv("OPENVAALA_TEST_RESTART_FILE"); name != "" {
		if err := os.WriteFile(name, []byte("restarted"), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestWindowsCloseBlockedInput 验证关闭输入会唤醒仍在读的协程。
func TestWindowsCloseBlockedInput(t *testing.T) {
	for _, tc := range []struct {
		name string
		open func(*os.File) (*os.File, error)
	}{
		{name: "bridge", open: openBridgePipe},
		{name: "ACP", open: getInterruptibleInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			defer writer.Close()
			input, err := tc.open(reader)
			if err != nil {
				t.Fatal(err)
			}
			reading, result := make(chan struct{}), make(chan error, 1)
			go func() {
				close(reading)
				var buffer [1]byte
				_, err := input.Read(buffer[:])
				result <- err
			}()
			<-reading
			// 裸 os.Pipe 也能复现：Go 的 Close 若先于 ReadFile 调用 CancelIoEx，取消会落空。
			time.Sleep(100 * time.Millisecond)
			if err := input.Close(); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-result:
				if err == nil {
					t.Fatal("closed input reported successful read")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("input remained blocked after Close")
			}
		})
	}
}
