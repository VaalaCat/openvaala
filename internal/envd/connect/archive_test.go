package connect

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestUnpackDirectoryPublishesArchive 检查解包后把完整目录发布到目标位置。
func TestUnpackDirectoryPublishesArchive(t *testing.T) {
	var archive bytes.Buffer
	compressed := gzip.NewWriter(&archive)
	files := tar.NewWriter(compressed)
	const contents = "transferred file\n"
	require.NoError(t, files.WriteHeader(&tar.Header{Name: "nested/contents.txt", Mode: 0o644, Size: int64(len(contents))}))
	_, err := files.Write([]byte(contents))
	require.NoError(t, err)
	require.NoError(t, files.Close())
	require.NoError(t, compressed.Close())
	target := filepath.Join(t.TempDir(), "destination")
	require.NoError(t, unpackDirectory(t.Context(), &archive, target))
	data, err := os.ReadFile(filepath.Join(target, "nested", "contents.txt"))
	require.NoError(t, err)
	require.Equal(t, contents, string(data))
}
