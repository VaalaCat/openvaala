//go:build !windows

package file

import (
	"errors"
	"fmt"
	"os"
)

// syncDirectory 打开目录执行 fsync 后关闭。
func syncDirectory(path string) error {
	// 1. 打开目录。
	directory, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open log directory: %w", err)
	}
	// 2. 同步后关闭目录，将两次操作的错误合并返回。
	syncErr := directory.Sync()
	closeErr := directory.Close()
	if syncErr != nil {
		err = errors.Join(err, fmt.Errorf("sync log directory: %w", syncErr))
	}
	if closeErr != nil {
		err = errors.Join(err, fmt.Errorf("close log directory: %w", closeErr))
	}
	return err
}
