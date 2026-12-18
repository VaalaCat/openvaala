package runtimeprotocol

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"

	"github.com/VaalaCat/openvaala/pkg/runtime"
)

const (
	MuxVersion             byte   = 1
	MuxHeaderSize                 = 8
	MuxFlagNoCompress      byte   = 1 << 0
	MuxPriorityP0          byte   = 0 << 1
	MuxPriorityP1          byte   = 1 << 1
	MuxPriorityP2          byte   = 2 << 1
	MuxPriorityP3          byte   = 3 << 1
	StreamKindBrowserFrame uint16 = 1
	maxMuxFrameBytes              = 32 << 20
	metadataLengthSize            = 2
)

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

// DecodeMuxFrame 读取完整消息的多路头，返回未解析的载荷。
func DecodeMuxFrame(data []byte) (MuxFrame, error) {
	// 1. 检查头长度、版本和种类。
	if len(data) < MuxHeaderSize || data[0] != MuxVersion {
		return MuxFrame{}, errors.New("invalid mux header")
	}
	kind := binary.BigEndian.Uint16(data[2:4])
	if kind != StreamKindBrowserFrame {
		return MuxFrame{}, errors.New("unknown mux stream kind")
	}

	// 2. 读取流号和原载荷切片。
	return MuxFrame{Flags: data[1], Kind: kind, StreamID: binary.BigEndian.Uint32(data[4:8]), Payload: data[MuxHeaderSize:]}, nil
}

// DecodeBrowserFrame 解析浏览器元信息并切出剩余的 JPEG 字节。
func DecodeBrowserFrame(payload []byte) (BrowserFrameMetadata, []byte, error) {
	// 1. 检查元信息长度。
	if len(payload) < metadataLengthSize {
		return BrowserFrameMetadata{}, nil, errors.New("missing browser metadata length")
	}
	metadataEnd := metadataLengthSize + int(binary.BigEndian.Uint16(payload))
	if metadataEnd > len(payload) {
		return BrowserFrameMetadata{}, nil, errors.New("invalid browser metadata length")
	}

	// 2. 解出确认序号和元信息，图片沿用原切片。
	var meta struct {
		Seq      *uint64         `json:"seq"`
		Metadata json.RawMessage `json:"metadata"`
	}
	if err := json.Unmarshal(payload[metadataLengthSize:metadataEnd], &meta); err != nil {
		return BrowserFrameMetadata{}, nil, err
	}
	if meta.Seq == nil {
		return BrowserFrameMetadata{}, nil, errors.New("missing browser frame sequence")
	}
	return BrowserFrameMetadata{Seq: *meta.Seq, Metadata: meta.Metadata}, payload[metadataEnd:], nil
}
