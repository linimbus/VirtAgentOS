package api

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Minimal RFC 6455 server-side WebSocket support used by the VNC proxy.
// Binary messages carry the raw RFB byte stream; no extensions are negotiated.

const (
	wsGUID       = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	wsMaxFrame   = 2 << 20
	wsMaxMessage = 4 << 20
)

var errWSHijacked = errors.New("websocket connection already hijacked")

type wsConn struct {
	conn    net.Conn
	br      *bufio.Reader
	writeMu sync.Mutex
	closed  bool
}

func headerHasToken(h http.Header, key, token string) bool {
	for _, v := range h.Values(key) {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

func computeWSAccept(key string) string {
	h := sha1.Sum([]byte(key + wsGUID))
	return base64.StdEncoding.EncodeToString(h[:])
}

func upgradeWebSocket(w http.ResponseWriter, r *http.Request) (*wsConn, error) {
	if !headerHasToken(r.Header, "Connection", "upgrade") || !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
		return nil, errors.New("需要 WebSocket Upgrade 请求")
	}
	if strings.TrimSpace(r.Header.Get("Sec-WebSocket-Version")) != "13" {
		return nil, errors.New("仅支持 WebSocket 版本 13")
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if key == "" {
		return nil, errors.New("缺少 Sec-WebSocket-Key")
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, errors.New("当前服务器不支持 WebSocket 连接升级")
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return nil, fmt.Errorf("WebSocket 升级失败: %w", err)
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(30 * time.Second)
	}
	_ = conn.SetDeadline(time.Time{})
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + computeWSAccept(key) + "\r\n\r\n"
	if _, err := rw.WriteString(resp); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %v", errWSHijacked, err)
	}
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %v", errWSHijacked, err)
	}
	return &wsConn{conn: conn, br: rw.Reader}, nil
}

func (c *wsConn) readFrame() (fin bool, opcode byte, payload []byte, err error) {
	var hdr [2]byte
	if _, err = io.ReadFull(c.br, hdr[:]); err != nil {
		return false, 0, nil, err
	}
	fin = hdr[0]&0x80 != 0
	if hdr[0]&0x70 != 0 {
		return false, 0, nil, errors.New("WebSocket RSV 位不支持")
	}
	opcode = hdr[0] & 0x0f
	masked := hdr[1]&0x80 != 0
	if !masked {
		return false, 0, nil, errors.New("WebSocket 客户端帧必须掩码")
	}
	n := uint64(hdr[1] & 0x7f)
	switch n {
	case 126:
		var ext [2]byte
		if _, err = io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		n = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err = io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		n = binary.BigEndian.Uint64(ext[:])
		if n > uint64(wsMaxFrame) {
			return false, 0, nil, errors.New("WebSocket 帧过大")
		}
	}
	if n > uint64(wsMaxFrame) {
		return false, 0, nil, errors.New("WebSocket 帧过大")
	}
	var mask [4]byte
	if _, err = io.ReadFull(c.br, mask[:]); err != nil {
		return false, 0, nil, err
	}
	payload = make([]byte, int(n))
	if n > 0 {
		if _, err = io.ReadFull(c.br, payload); err != nil {
			return false, 0, nil, err
		}
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return fin, opcode, payload, nil
}

func (c *wsConn) writeFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed {
		return net.ErrClosed
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	var hdr [10]byte
	hdr[0] = 0x80 | (opcode & 0x0f)
	n := len(payload)
	hl := 2
	switch {
	case n <= 125:
		hdr[1] = byte(n)
	case n <= 65535:
		hdr[1] = 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		hl = 4
	default:
		hdr[1] = 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		hl = 10
	}
	bufs := net.Buffers{hdr[:hl], payload}
	if _, err := bufs.WriteTo(c.conn); err != nil {
		return err
	}
	_ = c.conn.SetWriteDeadline(time.Time{})
	return nil
}

// ReadMessage returns the next binary message payload, handling ping/pong/close
// and fragmented frames transparently.
func (c *wsConn) ReadMessage() ([]byte, error) {
	var msg []byte
	var msgOpcode byte
	for {
		fin, op, payload, err := c.readFrame()
		if err != nil {
			return nil, err
		}
		if op >= 0x8 {
			if !fin || len(payload) > 125 {
				return nil, errors.New("WebSocket 控制帧格式错误")
			}
			switch op {
			case 0x8:
				_ = c.writeFrame(0x8, payload)
				return nil, io.EOF
			case 0x9:
				if err := c.writeFrame(0xA, payload); err != nil {
					return nil, err
				}
			case 0xA:
			default:
				return nil, errors.New("WebSocket 未知控制帧")
			}
			continue
		}
		switch op {
		case 0x1, 0x2:
			if msgOpcode != 0 {
				return nil, errors.New("WebSocket 分片消息顺序错误")
			}
			msgOpcode = op
			msg = append(msg, payload...)
		case 0x0:
			if msgOpcode == 0 {
				return nil, errors.New("WebSocket 意外的延续帧")
			}
			msg = append(msg, payload...)
		default:
			return nil, errors.New("WebSocket 未知数据帧")
		}
		if len(msg) > wsMaxMessage {
			return nil, errors.New("WebSocket 消息过大")
		}
		if fin {
			if msgOpcode == 0x1 {
				return nil, errors.New("WebSocket 文本帧不支持")
			}
			return msg, nil
		}
	}
}

func (c *wsConn) WriteBinary(payload []byte) error {
	return c.writeFrame(0x2, payload)
}

func (c *wsConn) CloseWithCode(code uint16, reason string) {
	payload := make([]byte, 2+len(reason))
	binary.BigEndian.PutUint16(payload[:2], code)
	copy(payload[2:], reason)
	_ = c.writeFrame(0x8, payload)
}

func (c *wsConn) Close() error {
	c.writeMu.Lock()
	c.closed = true
	c.writeMu.Unlock()
	return c.conn.Close()
}
