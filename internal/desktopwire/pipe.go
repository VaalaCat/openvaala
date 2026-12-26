// Package desktopwire 编解码 serve 与 envd 间管道上的桌面数据段。
package desktopwire

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"sync"
)

const (
	Control           byte = 1
	Preview           byte = 2
	Credits           byte = 3
	MaxControlPayload      = 32 << 10
	MaxPreviewPayload      = 8 << 10
)

// Read 读取完整的带种类和大端长度的数据段。
func Read(r io.Reader) (byte, []byte, error) {
	var header [5]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	kind, size := header[0], binary.BigEndian.Uint32(header[1:])
	if size == 0 || !((kind == Control && size <= MaxControlPayload) || (kind == Preview && size <= MaxPreviewPayload) || (kind == Credits && size == 5)) {
		return 0, nil, errors.New("invalid desktop pipe segment")
	}
	data := make([]byte, int(size))
	_, err := io.ReadFull(r, data)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return kind, data, err
}

// Writer 串行写段；一条较长的控制写入在段之间让其他写入通过。
type Writer struct {
	Out io.Writer
	mu  sync.Mutex
}

// ControlReader 只交付有序控制字节的管道读取端。
type ControlReader struct {
	In      io.Reader
	Preview *PreviewSender
	unread  []byte
}

func (r *ControlReader) Read(p []byte) (int, error) {
	for len(r.unread) == 0 {
		kind, data, err := Read(r.In)
		if err != nil {
			return 0, err
		}
		if kind == Control {
			r.unread = data
		} else if kind == Credits && r.Preview != nil {
			r.Preview.AddRemoteCredits(int(int32(binary.BigEndian.Uint32(data))), data[4] == 1)
		}
	}
	n := copy(p, r.unread)
	r.unread = r.unread[n:]
	return n, nil
}

// WritePreviewCredits 转发小图发送额度直到连接关闭。
func (w *Writer) WritePreviewCredits(ctx context.Context, preview DesktopPreview) error {
	var encoded [5]byte
	for {
		delta, connected, err := preview.TakeSendCredits(ctx)
		if err != nil {
			return err
		}
		binary.BigEndian.PutUint32(encoded[:], uint32(int32(delta)))
		encoded[4] = 0
		if connected {
			encoded[4] = 1
		}
		if err := w.WriteSegment(Credits, encoded[:]); err != nil {
			return err
		}
	}
}

func (w *Writer) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		n := min(len(p), MaxControlPayload)
		if err := w.WriteSegment(Control, p[:n]); err != nil {
			return written, err
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

func (w *Writer) WriteSegment(kind byte, data []byte) error {
	var header [5]byte
	header[0] = kind
	binary.BigEndian.PutUint32(header[1:], uint32(len(data)))
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, err := w.Out.Write(header[:]); err != nil {
		return err
	}
	_, err := w.Out.Write(data)
	return err
}
