// Package vnctest 提供各层测试共用的假 VNC server。
package vnctest

import (
	"bufio"
	"bytes"
	"context"
	"crypto/des"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"io"
	"math/bits"
	"net"
	"sync"
	"testing"
)

// 假 server 自己用到、测试也要填进 Rect 的编码编号。
const (
	EncodingRaw                 int32 = 0
	EncodingDesktopSize         int32 = -223
	EncodingCursor              int32 = -239
	EncodingExtendedDesktopSize int32 = -308
)

const (
	// eventBufferSize 是保留的未读事件数，超出时丢最早的。
	eventBufferSize = 4096
	// outgoingBufferSize 是每条连接排队等待写出的消息数。
	outgoingBufferSize = 1024
)

// ServerOpt 是假 server 的配置。
type ServerOpt struct {
	Width, Height int
	// Password 非空时要求 VNC 密码登录，为空时无密码。
	Password string
	// ProtocolVersion 是 server 报的版本，例如 "003.003"；为空时是 "003.008"。
	ProtocolVersion string
	// EnableResize 在首个像素更新前单独发送单屏 ExtendedDesktopSize。
	EnableResize bool
}

// Rect 是假 server 发出的一个矩形：矩形头加原样发出的编码数据。
type Rect struct {
	X, Y, Width, Height int
	Encoding            int32
	Data                []byte
}

// EventKind 是假 server 收到的消息种类。
type EventKind string

const (
	EventKey       EventKind = "key"
	EventPointer   EventKind = "pointer"
	EventClipboard EventKind = "clipboard"
	// EventExtendedClipboard 是扩展剪贴板消息。
	EventExtendedClipboard EventKind = "extended_clipboard"
	EventResize            EventKind = "resize"
	EventUpdateRequest     EventKind = "update_request"
)

// Event 是假 server 收到客户端一条消息时记录的内容。
type Event struct {
	Kind EventKind
	// Keysym、IsDown 属于 key。
	Keysym uint32
	IsDown bool
	// X、Y 属于 pointer 和 update_request，Buttons 属于 pointer。
	X, Y    int
	Buttons uint8
	// Width、Height 属于 resize 和 update_request。
	Width, Height int
	// IsIncremental 属于 update_request。
	IsIncremental bool
	// Text 属于 clipboard；extended_clipboard 时是长度字段之后的原始字节。
	Text string
}

// Server 是监听本机端口的假 VNC server，可以同时接多条连接。
type Server struct {
	opt      ServerOpt
	listener net.Listener
	events   chan Event
	// connectionClosed 每断开一条连接收到一个信号。
	connectionClosed chan struct{}
	acceptStopped    chan struct{}
	tasks            sync.WaitGroup

	// mu 保护 framebuffer、connections 和各连接的画面请求状态。
	mu          sync.Mutex
	framebuffer *image.RGBA
	connections map[*serverConnection]struct{}
}

// serverConnection 是假 server 上的一条客户端连接。
type serverConnection struct {
	conn     net.Conn
	outgoing chan []byte
	// isInitialized 这条连接是否已经走到可以接收画面的阶段？
	isInitialized bool
	// isUpdatePending 客户端是否有还没回应的画面请求？
	isUpdatePending bool
	// isFirstFrameSent 是否已经发过首屏像素？
	isFirstFrameSent bool
	// dirtyArea 是还没发给这条连接的变化区域。
	dirtyArea image.Rectangle
}

// NewServer 启动假 server；t 非 nil 时随测试结束关闭，为 nil 时随进程结束。
func NewServer(t testing.TB, opt ServerOpt) *Server {
	// 1. 监听本机随机端口。
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		if t == nil {
			panic(err)
		}
		t.Fatalf("listen: %v", err)
	}
	if opt.ProtocolVersion == "" {
		opt.ProtocolVersion = "003.008"
	}
	s := &Server{
		opt:              opt,
		listener:         listener,
		events:           make(chan Event, eventBufferSize),
		connectionClosed: make(chan struct{}, eventBufferSize),
		acceptStopped:    make(chan struct{}),
		framebuffer:      image.NewRGBA(image.Rect(0, 0, opt.Width, opt.Height)),
		connections:      make(map[*serverConnection]struct{}),
	}

	// 2. 接受连接。
	s.tasks.Go(s.acceptConnections)
	if t != nil {
		t.Cleanup(s.close)
	}
	return s
}

// Address 返回监听地址 host:port。
func (s *Server) Address() string {
	// 1. 返回监听地址。
	return s.listener.Addr().String()
}

// SendRects 把矩形作为一次画面更新发给所有连接；改尺寸的矩形同时改假 server 的屏幕。
func (s *Server) SendRects(rects ...Rect) {
	// 1. 编码消息头和各矩形。
	message := binary.BigEndian.AppendUint16([]byte{0, 0}, uint16(len(rects)))
	for _, rect := range rects {
		message = appendRect(message, rect)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// 2. 尺寸变化且没被拒绝时换一张新屏幕。
	for _, rect := range rects {
		isRejected := rect.Encoding == EncodingExtendedDesktopSize && rect.X == 1 && rect.Y != 0
		if (rect.Encoding == EncodingDesktopSize || rect.Encoding == EncodingExtendedDesktopSize) && !isRejected {
			s.framebuffer = image.NewRGBA(image.Rect(0, 0, rect.Width, rect.Height))
			for connection := range s.connections {
				connection.dirtyArea = image.Rectangle{}
			}
		}
	}

	// 3. 排队发送。
	s.broadcast(message)
}

// SendRaw 把字节原样发给所有连接。
func (s *Server) SendRaw(data []byte) {
	// 1. 复制后排队发送。
	s.mu.Lock()
	defer s.mu.Unlock()
	s.broadcast(bytes.Clone(data))
}

// Fill 把屏幕的一块区域涂成一种颜色，并发给正在等画面的连接。
func (s *Server) Fill(area image.Rectangle, c color.RGBA) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// 1. 涂色。
	area = area.Intersect(s.framebuffer.Bounds())
	draw.Draw(s.framebuffer, area, image.NewUniform(c), image.Point{}, draw.Src)

	// 2. 记下每条连接的变化区域，有画面请求的立即回应。
	for connection := range s.connections {
		connection.dirtyArea = connection.dirtyArea.Union(area)
		s.sendDirtyArea(connection)
	}
}

// Events 返回收到的客户端消息。
func (s *Server) Events() <-chan Event {
	// 1. 返回事件通道。
	return s.events
}

// WaitClosed 等一条连接断开；每条断开的连接只让一次调用返回。
func (s *Server) WaitClosed(ctx context.Context) error {
	// 1. 等断开信号或 ctx 结束。
	select {
	case <-s.connectionClosed:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// close 停止监听，断开所有连接并等各任务结束。
func (s *Server) close() {
	// 1. 先停止接受连接，再断开已有连接。
	_ = s.listener.Close()
	<-s.acceptStopped
	s.mu.Lock()
	for connection := range s.connections {
		_ = connection.conn.Close()
	}
	s.mu.Unlock()
	s.tasks.Wait()
}

// acceptConnections 接受连接，每条连接单独服务，监听关闭时返回。
func (s *Server) acceptConnections() {
	defer close(s.acceptStopped)
	for {
		// 1. 等下一条连接。
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}

		// 2. 登记连接并启动服务任务。
		connection := &serverConnection{conn: conn, outgoing: make(chan []byte, outgoingBufferSize)}
		s.mu.Lock()
		s.connections[connection] = struct{}{}
		s.mu.Unlock()
		s.tasks.Go(func() { s.serveConnection(connection) })
	}
}

// serveConnection 握手后读客户端消息，连接断开时注销。
func (s *Server) serveConnection(connection *serverConnection) {
	reader := bufio.NewReader(connection.conn)
	writerStopped := make(chan struct{})
	isWriterStarted := false

	// 1. 退出时注销连接、等写任务结束并发出断开信号。
	defer func() {
		_ = connection.conn.Close()
		s.mu.Lock()
		delete(s.connections, connection)
		close(connection.outgoing)
		s.mu.Unlock()
		if isWriterStarted {
			<-writerStopped
		}
		select {
		case s.connectionClosed <- struct{}{}:
		default:
		}
	}()

	// 2. 完成版本协商、登录和初始化。
	if err := s.handshake(connection, reader); err != nil {
		return
	}

	// 3. 启动写任务；写失败后关闭连接，继续取走排队的消息。
	isWriterStarted = true
	s.tasks.Go(func() {
		defer close(writerStopped)
		for message := range connection.outgoing {
			if _, err := connection.conn.Write(message); err != nil {
				_ = connection.conn.Close()
			}
		}
	})

	// 4. 读客户端消息直到出错。
	for s.readClientMessage(connection, reader) == nil {
	}
}

// handshake 按配置的版本和密码完成握手。
func (s *Server) handshake(connection *serverConnection, reader *bufio.Reader) error {
	// 1. 发版本，客户端必须回对应的版本。
	if _, err := io.WriteString(connection.conn, "RFB "+s.opt.ProtocolVersion+"\n"); err != nil {
		return err
	}
	clientVersion := make([]byte, 12)
	if _, err := io.ReadFull(reader, clientVersion); err != nil {
		return err
	}
	expectedVersion := "003.008"
	if s.opt.ProtocolVersion == "003.003" || s.opt.ProtocolVersion == "003.007" {
		expectedVersion = s.opt.ProtocolVersion
	}
	if string(clientVersion) != "RFB "+expectedVersion+"\n" {
		return errors.New("unexpected client version")
	}

	// 2. 提供一种登录方式：3.3 直接指定，3.7 起发列表再读客户端的选择。
	securityType := byte(1)
	if s.opt.Password != "" {
		securityType = 2
	}
	if expectedVersion == "003.003" {
		if _, err := connection.conn.Write([]byte{0, 0, 0, securityType}); err != nil {
			return err
		}
	} else {
		if _, err := connection.conn.Write([]byte{1, securityType}); err != nil {
			return err
		}
		chosenType, err := reader.ReadByte()
		if err != nil {
			return err
		}
		if chosenType != securityType {
			return errors.New("unexpected security type")
		}
	}

	// 3. VNC 密码登录时发随机挑战并核对回应。
	isPasswordAccepted := true
	if securityType == 2 {
		challenge := make([]byte, 16)
		_, _ = rand.Read(challenge)
		if _, err := connection.conn.Write(challenge); err != nil {
			return err
		}
		response := make([]byte, 16)
		if _, err := io.ReadFull(reader, response); err != nil {
			return err
		}
		key := make([]byte, des.BlockSize)
		copy(key, s.opt.Password)
		for i := range key {
			key[i] = bits.Reverse8(key[i])
		}
		block, err := des.NewCipher(key)
		if err != nil {
			return err
		}
		block.Encrypt(challenge[:8], challenge[:8])
		block.Encrypt(challenge[8:], challenge[8:])
		isPasswordAccepted = bytes.Equal(challenge, response)
	}

	// 4. 发登录结果；3.3 和 3.7 的无密码登录没有这一步，3.8 失败时带原因。
	if securityType == 2 || expectedVersion == "003.008" {
		result := []byte{0, 0, 0, 0}
		if !isPasswordAccepted {
			result[3] = 1
			if expectedVersion == "003.008" {
				reason := "Authentication failure"
				result = binary.BigEndian.AppendUint32(result, uint32(len(reason)))
				result = append(result, reason...)
			}
		}
		if _, err := connection.conn.Write(result); err != nil {
			return err
		}
	}
	if !isPasswordAccepted {
		return errors.New("wrong password")
	}

	// 5. 读 ClientInit。
	if _, err := reader.ReadByte(); err != nil {
		return err
	}

	// 6. 标记可接收画面后发 ServerInit；此后排队的消息排在它后面。
	s.mu.Lock()
	size := s.framebuffer.Bounds().Size()
	connection.isInitialized = true
	s.mu.Unlock()
	serverInit := binary.BigEndian.AppendUint16(nil, uint16(size.X))
	serverInit = binary.BigEndian.AppendUint16(serverInit, uint16(size.Y))
	serverInit = append(serverInit, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0)
	name := "vnctest"
	serverInit = binary.BigEndian.AppendUint32(serverInit, uint32(len(name)))
	serverInit = append(serverInit, name...)
	_, err := connection.conn.Write(serverInit)
	return err
}

// readClientMessage 读一条客户端消息，记录事件，回应画面请求。
func (s *Server) readClientMessage(connection *serverConnection, reader *bufio.Reader) error {
	// 1. 读消息类型。
	messageType, err := reader.ReadByte()
	if err != nil {
		return err
	}

	// 2. 读固定长度部分。
	bodyLengths := map[byte]int{0: 19, 2: 3, 3: 9, 4: 7, 5: 5, 6: 7, 251: 7}
	bodyLength, ok := bodyLengths[messageType]
	if !ok {
		return errors.New("unknown client message")
	}
	body := make([]byte, bodyLength)
	if _, err := io.ReadFull(reader, body); err != nil {
		return err
	}

	switch messageType {
	case 2:
		// 3. 跳过编码列表。
		_, err := io.CopyN(io.Discard, reader, int64(binary.BigEndian.Uint16(body[1:]))*4)
		return err
	case 3:
		// 4. 画面请求：整屏请求把整屏记为变化区域。
		isIncremental := body[0] != 0
		s.record(Event{
			Kind:          EventUpdateRequest,
			IsIncremental: isIncremental,
			X:             int(binary.BigEndian.Uint16(body[1:])),
			Y:             int(binary.BigEndian.Uint16(body[3:])),
			Width:         int(binary.BigEndian.Uint16(body[5:])),
			Height:        int(binary.BigEndian.Uint16(body[7:])),
		})
		s.mu.Lock()
		defer s.mu.Unlock()
		connection.isUpdatePending = true
		if !isIncremental {
			connection.dirtyArea = s.framebuffer.Bounds()
		}
		s.sendDirtyArea(connection)
	case 4:
		// 5. 按键。
		s.record(Event{Kind: EventKey, IsDown: body[0] != 0, Keysym: binary.BigEndian.Uint32(body[3:])})
	case 5:
		// 6. 鼠标。
		s.record(Event{Kind: EventPointer, Buttons: body[0], X: int(binary.BigEndian.Uint16(body[1:])), Y: int(binary.BigEndian.Uint16(body[3:]))})
	case 6:
		// 7. 剪贴板：长度为负数时是扩展消息，原样记录；否则是 Latin-1 文字。
		length := int32(binary.BigEndian.Uint32(body[3:]))
		if length < 0 {
			payload := make([]byte, -length)
			if _, err := io.ReadFull(reader, payload); err != nil {
				return err
			}
			s.record(Event{Kind: EventExtendedClipboard, Text: string(payload)})
			return nil
		}
		latin1 := make([]byte, length)
		if _, err := io.ReadFull(reader, latin1); err != nil {
			return err
		}
		text := make([]rune, len(latin1))
		for i, b := range latin1 {
			text[i] = rune(b)
		}
		s.record(Event{Kind: EventClipboard, Text: string(text)})
	case 251:
		// 8. 改分辨率，跳过屏幕列表。
		if _, err := io.CopyN(io.Discard, reader, int64(body[5])*16); err != nil {
			return err
		}
		s.record(Event{Kind: EventResize, Width: int(binary.BigEndian.Uint16(body[1:])), Height: int(binary.BigEndian.Uint16(body[3:]))})
	}
	return nil
}

// record 记录一个事件，缓冲满时丢最早的。
func (s *Server) record(event Event) {
	// 1. 放进事件通道，放不下时取走最早的再放。
	for {
		select {
		case s.events <- event:
			return
		default:
		}
		select {
		case <-s.events:
		default:
		}
	}
}

// broadcast 把消息排进所有已初始化的连接；调用方持有 mu。
func (s *Server) broadcast(message []byte) {
	// 1. 逐条排队。
	for connection := range s.connections {
		if connection.isInitialized {
			connection.outgoing <- message
		}
	}
}

// sendDirtyArea 在有画面请求且有变化时，用 Raw 编码回应一次；调用方持有 mu。
func (s *Server) sendDirtyArea(connection *serverConnection) {
	// 1. 没有请求或没有变化时不发。
	if !connection.isUpdatePending || connection.dirtyArea.Empty() {
		return
	}

	// 2. 将 RGBA 转成 RFB 小端 BGRX，第 4 个字节写 0。
	area := connection.dirtyArea
	pixels := make([]byte, 0, area.Dx()*area.Dy()*4)
	for y := area.Min.Y; y < area.Max.Y; y++ {
		pixels = append(pixels, s.framebuffer.Pix[s.framebuffer.PixOffset(area.Min.X, y):s.framebuffer.PixOffset(area.Max.X, y)]...)
	}
	for i := 0; i < len(pixels); i += 4 {
		pixels[i], pixels[i+2] = pixels[i+2], pixels[i]
		pixels[i+3] = 0
	}

	// 3. 排队发送并清掉请求和变化区域。
	if !connection.isFirstFrameSent && s.opt.EnableResize {
		size := s.framebuffer.Bounds().Size()
		layout := []byte{1, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0}
		layout = binary.BigEndian.AppendUint16(layout, uint16(size.X))
		layout = binary.BigEndian.AppendUint16(layout, uint16(size.Y))
		layout = binary.BigEndian.AppendUint32(layout, 0)
		connection.outgoing <- appendRect([]byte{0, 0, 0, 1}, Rect{
			Width: size.X, Height: size.Y, Encoding: EncodingExtendedDesktopSize, Data: layout,
		})
	}
	connection.isFirstFrameSent = true
	message := appendRect([]byte{0, 0, 0, 1}, Rect{X: area.Min.X, Y: area.Min.Y, Width: area.Dx(), Height: area.Dy(), Encoding: EncodingRaw, Data: pixels})
	connection.outgoing <- message
	connection.isUpdatePending = false
	connection.dirtyArea = image.Rectangle{}
}

// appendRect 把矩形头和数据追加到消息后面。
func appendRect(message []byte, rect Rect) []byte {
	// 1. 依次写位置、尺寸、编码和数据。
	for _, value := range []int{rect.X, rect.Y, rect.Width, rect.Height} {
		message = binary.BigEndian.AppendUint16(message, uint16(value))
	}
	message = binary.BigEndian.AppendUint32(message, uint32(rect.Encoding))
	return append(message, rect.Data...)
}
