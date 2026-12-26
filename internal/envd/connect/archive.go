package connect

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// unpackDirectory 解包到目标旁的临时目录，再发布完整目录。
func unpackDirectory(ctx context.Context, input io.Reader, target string) error {
	// 1. 在目标旁建临时目录，以该目录为解包根。
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(parent, ".openvaala-archive-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	root, err := os.OpenRoot(staging)
	if err != nil {
		return err
	}
	defer root.Close()
	decoder, err := gzip.NewReader(input)
	if err != nil {
		return err
	}
	defer decoder.Close()
	archive := tar.NewReader(decoder)
	// 2. 只接受根内目录和普通文件。
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		header, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(header.Name, "/")
		local, err := filepath.Localize(name)
		if err != nil || name == "." {
			return errors.New("invalid envd archive path")
		}
		mode := fs.FileMode(header.Mode).Perm()
		switch header.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(local, mode); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := root.MkdirAll(filepath.Dir(local), 0o755); err != nil {
				return err
			}
			file, err := root.OpenFile(local, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
			if err != nil {
				return err
			}
			_, err = io.Copy(file, archive)
			if err := errors.Join(err, file.Chmod(mode), file.Close()); err != nil {
				return err
			}
		default:
			return errors.New("unsupported envd archive entry type")
		}
	}
	// 3. 读到压缩流末尾并验证校验和，再发布完整目录。
	if _, err := io.Copy(io.Discard, decoder); err != nil {
		return err
	}
	// 4. Windows 不允许重命名 os.Root 仍持有的目录。
	if err := root.Close(); err != nil {
		return err
	}
	if err := os.Rename(staging, target); err != nil {
		if info, statErr := os.Stat(target); statErr == nil && info.IsDir() {
			return nil
		}
		return err
	}
	return nil
}
