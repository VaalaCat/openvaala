package runtimeprotocol_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/stretchr/testify/require"
)

func TestBrowserMuxFrame(t *testing.T) {
	header := []byte{1, 5, 0, 1, 0, 0, 0, 1}
	jpeg := []byte{0xff, 0xd8, 0xff, 0xd9}
	wire := bytes.Join([][]byte{header, {0, 0x17}, []byte(`{"seq":7,"metadata":{}}`), jpeg}, nil)
	encoded, err := runtimeprotocol.EncodeBrowserFrame(1, runtimeprotocol.BrowserFrameMetadata{Seq: 7, Metadata: json.RawMessage(`{}`)}, jpeg)
	require.NoError(t, err)
	require.Equal(t, wire, encoded)

	for _, tt := range []struct {
		name                   string
		data                   []byte
		badHeader, badMetadata bool
		seq                    uint64
	}{
		{name: "shared vector", data: wire, seq: 7},
		{name: "zero sequence", data: bytes.Replace(wire, []byte(`"seq":7`), []byte(`"seq":0`), 1)},
		{name: "short header", data: wire[:7], badHeader: true},
		{name: "unknown version", data: append([]byte{2}, wire[1:]...), badHeader: true},
		{name: "unknown kind", data: bytes.Join([][]byte{wire[:3], {2}, wire[4:]}, nil), badHeader: true},
		{name: "metadata outside payload", data: bytes.Join([][]byte{header, {0xff, 0xff}, wire[10:]}, nil), badMetadata: true},
		{name: "missing sequence", data: bytes.Replace(wire, []byte(`"seq"`), []byte(`"foo"`), 1), badMetadata: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			frame, err := runtimeprotocol.DecodeMuxFrame(tt.data)
			if tt.badHeader {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, byte(2), (frame.Flags>>1)&3)
			require.Equal(t, uint32(1), frame.StreamID)
			meta, image, err := runtimeprotocol.DecodeBrowserFrame(frame.Payload)
			if tt.badMetadata {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.seq, meta.Seq)
			require.JSONEq(t, `{}`, string(meta.Metadata))
			require.Equal(t, jpeg, image)
		})
	}
}

func TestEncodeBrowserFrameSize(t *testing.T) {
	for _, tt := range []struct {
		name     string
		metadata json.RawMessage
		jpeg     []byte
	}{
		{name: "metadata exceeds two-byte length", metadata: json.RawMessage(`"` + strings.Repeat("a", 1<<16) + `"`)},
		{name: "whole frame exceeds size limit", metadata: json.RawMessage(`{}`), jpeg: make([]byte, 32<<20)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := runtimeprotocol.EncodeBrowserFrame(1, runtimeprotocol.BrowserFrameMetadata{Metadata: tt.metadata}, tt.jpeg)
			require.ErrorIs(t, err, runtime.ErrBrowserFrameTooLarge)
		})
	}
}
