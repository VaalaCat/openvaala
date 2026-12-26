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
		{name: "unknown kind", data: bytes.Join([][]byte{wire[:3], {4}, wire[4:]}, nil), badHeader: true},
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

func TestDesktopStreamMux(t *testing.T) {
	const streamID = uint32(0x01020304)
	header := []byte{1, 5, 0, 2, 1, 2, 3, 4}
	require.Equal(t, 256<<10, runtimeprotocol.MaxDesktopStreamPayload)
	for _, tt := range []struct {
		name    string
		payload []byte
	}{
		{name: "原始载荷", payload: []byte{0, 255, 1}},
		{name: "空载荷"},
		{name: "完整一段", payload: bytes.Repeat([]byte{0, 255, 1, 42}, runtimeprotocol.MaxDesktopStreamPayload/4)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			payload := bytes.Clone(tt.payload)
			wire := runtimeprotocol.EncodeDesktopStream(streamID, payload)
			if len(payload) != 0 {
				payload[0] = 42
			}
			require.Equal(t, bytes.Join([][]byte{header, tt.payload}, nil), wire)
			frame, err := runtimeprotocol.DecodeMuxFrame(wire)
			require.NoError(t, err)
			require.Equal(t, runtimeprotocol.StreamKindDesktop, frame.Kind)
			require.Equal(t, streamID, frame.StreamID)
			require.True(t, bytes.Equal(tt.payload, frame.Payload), "解码的载荷与原始字节不同")
		})
	}

	for _, tt := range []struct {
		name string
		wire []byte
	}{
		{name: "空消息"},
		{name: "截断头", wire: header[:7]},
		{name: "未知种类", wire: []byte{1, 5, 0, 4, 1, 2, 3, 4}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := runtimeprotocol.DecodeMuxFrame(tt.wire)
			require.Error(t, err)
		})
	}
}

func TestDesktopPreviewMux(t *testing.T) {
	for _, tt := range []struct {
		name    string
		payload []byte
	}{
		{name: "小图", payload: []byte{7, 8}},
		{name: "收图回执"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			frame, err := runtimeprotocol.DecodeMuxFrame(append([]byte{1, 5, 0, 3, 0, 0, 0, 1}, tt.payload...))
			require.NoError(t, err)
			require.Equal(t, uint16(3), frame.Kind)
			require.Equal(t, uint32(1), frame.StreamID)
			require.True(t, bytes.Equal(tt.payload, frame.Payload))
		})
	}
}
