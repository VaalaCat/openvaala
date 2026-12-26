package runtimeprotocol

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"

	"github.com/VaalaCat/openvaala/pkg/runtime"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
)

const (
	MuxVersion               byte   = worldpeer.MuxVersion
	MuxHeaderSize                   = 8
	MuxFlagNoCompress        byte   = 1 << 0
	MuxPriorityP0            byte   = 0 << 1
	MuxPriorityP1            byte   = 1 << 1
	MuxPriorityP2            byte   = 2 << 1
	MuxPriorityP3            byte   = 3 << 1
	StreamKindBrowserFrame   uint16 = 1
	StreamKindDesktop        uint16 = 2
	StreamKindDesktopPreview uint16 = 3
	maxMuxFrameBytes                = 32 << 20
	metadataLengthSize              = 2
)

// MaxDesktopStreamPayload 是一段桌面流载荷的字节上限，不含多路头。
const MaxDesktopStreamPayload = 256 << 10

// EncodeBrowserFrame 编码多路头、浏览器元信息和原始 JPEG。
func EncodeBrowserFrame(streamID uint32, meta BrowserFrameMetadata, jpeg []byte) ([]byte, error) {
	// 1. 编码元信息并检查长度。
	metadataJSON, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	metadataEnd := MuxHeaderSize + metadataLengthSize + len(metadataJSON)
	if len(metadataJSON) > math.MaxUint16 || len(jpeg) > maxMuxFrameBytes-metadataEnd {
		return nil, runtime.ErrBrowserFrameTooLarge
	}

	// 2. 写入多路头、元信息长度和图片。
	data := make([]byte, metadataEnd+len(jpeg))
	data[0], data[1] = MuxVersion, MuxPriorityP2|MuxFlagNoCompress
	binary.BigEndian.PutUint16(data[2:4], StreamKindBrowserFrame)
	binary.BigEndian.PutUint32(data[4:8], streamID)
	binary.BigEndian.PutUint16(data[MuxHeaderSize:], uint16(len(metadataJSON)))
	copy(data[MuxHeaderSize+metadataLengthSize:], metadataJSON)
	copy(data[metadataEnd:], jpeg)
	return data, nil
}

// EncodeDesktopStream 给一段 GDS1 字节加上多路头，调用方把每段限制在 MaxDesktopStreamPayload 内。
func EncodeDesktopStream(streamID uint32, payload []byte) []byte {
	return encodeDesktopMux(StreamKindDesktop, streamID, payload)
}

// EncodeDesktopPreview 编码专用连接上的小图或空载荷回执。
func EncodeDesktopPreview(payload []byte) []byte {
	return encodeDesktopMux(StreamKindDesktopPreview, 1, payload)
}

func encodeDesktopMux(kind uint16, streamID uint32, payload []byte) []byte {
	// 1. 写入多路头和独立的载荷副本。
	data := make([]byte, MuxHeaderSize+len(payload))
	data[0], data[1] = MuxVersion, MuxPriorityP2|MuxFlagNoCompress
	binary.BigEndian.PutUint16(data[2:4], kind)
	binary.BigEndian.PutUint32(data[4:8], streamID)
	copy(data[MuxHeaderSize:], payload)
	return data
}

// DecodeMuxFrame 读取完整消息的多路头，返回未解析的载荷。
func DecodeMuxFrame(data []byte) (MuxFrame, error) {
	// 1. 检查头长度、版本和种类。
	if len(data) < MuxHeaderSize || data[0] != MuxVersion {
		return MuxFrame{}, errors.New("invalid mux header")
	}
	kind := binary.BigEndian.Uint16(data[2:4])
	if kind != StreamKindBrowserFrame && kind != StreamKindDesktop && kind != StreamKindDesktopPreview {
		return MuxFrame{}, errors.New("unknown mux stream kind")
	}

	// 2. 读取流号和原载荷切片。
	return MuxFrame{Flags: data[1], Kind: kind, StreamID: binary.BigEndian.Uint32(data[4:8]), Payload: data[MuxHeaderSize:]}, nil
}

// DecodeBrowserFrame 解析浏览器元信息并切出剩余的 JPEG 字节。
func DecodeBrowserFrame(payload []byte) (BrowserFrameMetadata, []byte, error) {
	// 1. 切出元信息和图片。
	metadataJSON, jpeg, err := splitMuxPayload(payload)
	if err != nil {
		return BrowserFrameMetadata{}, nil, err
	}

	// 2. 解出确认序号和元信息，图片沿用原切片。
	var meta struct {
		Seq      *uint64         `json:"seq"`
		Metadata json.RawMessage `json:"metadata"`
	}
	if err := json.Unmarshal(metadataJSON, &meta); err != nil {
		return BrowserFrameMetadata{}, nil, err
	}
	if meta.Seq == nil {
		return BrowserFrameMetadata{}, nil, errors.New("missing browser frame sequence")
	}
	return BrowserFrameMetadata{Seq: *meta.Seq, Metadata: meta.Metadata}, jpeg, nil
}

// splitMuxPayload 按元信息长度把载荷切成元信息和图片。
func splitMuxPayload(payload []byte) (metadataJSON, images []byte, err error) {
	// 1. 检查元信息长度。
	if len(payload) < metadataLengthSize {
		return nil, nil, errors.New("missing mux metadata length")
	}
	metadataEnd := metadataLengthSize + int(binary.BigEndian.Uint16(payload))
	if metadataEnd > len(payload) {
		return nil, nil, errors.New("invalid mux metadata length")
	}
	return payload[metadataLengthSize:metadataEnd], payload[metadataEnd:], nil
}
