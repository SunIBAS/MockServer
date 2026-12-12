// Package wsproto 是最小化的 RFC 6455 实现，同时覆盖服务端握手与客户端拨号。
//
// 只依赖标准库：文本/二进制帧、分片重组、ping/pong、close，以及双向掩码处理。
// 不协商扩展（permessage-deflate 等），收到带 RSV 位的帧会直接报错。
package wsproto

import (
	"bufio"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 帧操作码。
const (
	OpContinuation = 0x0
	OpText         = 0x1
	OpBinary       = 0x2
	OpClose        = 0x8
	OpPing         = 0x9
	OpPong         = 0xA
)

// DefaultMaxMessage 单条消息（重组后）的默认上限。
const DefaultMaxMessage = 32 << 20

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

var (
	ErrNotUpgrade = errors.New("不是 WebSocket 升级请求")
	ErrClosed     = errors.New("WebSocket 已关闭")
	ErrHandshake  = errors.New("WebSocket 握手失败")
)

// AcceptKey 计算 Sec-WebSocket-Accept。
func AcceptKey(key string) string {
	sum := sha1.Sum([]byte(strings.TrimSpace(key) + wsGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// IsUpgrade 判断请求是否是 WebSocket 升级请求。
func IsUpgrade(r *http.Request) bool {
	if r == nil || r.Method != http.MethodGet {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
		return false
	}
	return headerHasToken(r.Header, "Connection", "upgrade")
}

func headerHasToken(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

func firstProtocol(values []string) string {
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			if p := strings.TrimSpace(part); p != "" {
				return p
			}
		}
	}
	return ""
}

// Conn 是一条已建立的 WebSocket 连接。
type Conn struct {
	net.Conn
	br         *bufio.Reader
	maskOut    bool // 客户端拨号时发出的帧需要掩码
	maxMessage int

	wmu        sync.Mutex
	wroteClose bool

	subprotocol string
}

// Subprotocol 返回握手协商出的子协议（可能为空）。
func (c *Conn) Subprotocol() string { return c.subprotocol }

// UpgradeOptions 服务端握手选项。
type UpgradeOptions struct {
	MaxMessage  int
	Subprotocol string      // 空 = 回显客户端请求的第一个子协议
	Header      http.Header // 附加到 101 响应的头（例如 X-Cache）
}

// Upgrade 完成服务端握手并接管连接。
// 调用前应先用 IsUpgrade 判断；校验失败时返回错误且不会 hijack。
func Upgrade(w http.ResponseWriter, r *http.Request, opts UpgradeOptions) (*Conn, error) {
	if !IsUpgrade(r) {
		return nil, ErrNotUpgrade
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if key == "" {
		return nil, fmt.Errorf("%w: 缺少 Sec-WebSocket-Key", ErrHandshake)
	}
	if v := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Version")); v != "13" {
		return nil, fmt.Errorf("%w: 仅支持 Sec-WebSocket-Version 13，收到 %q", ErrHandshake, v)
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, fmt.Errorf("%w: 当前 ResponseWriter 不支持 hijack", ErrHandshake)
	}

	proto := strings.TrimSpace(opts.Subprotocol)
	if proto == "" {
		proto = firstProtocol(r.Header.Values("Sec-WebSocket-Protocol"))
	}

	conn, rw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}

	var b strings.Builder
	b.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	b.WriteString("Upgrade: websocket\r\n")
	b.WriteString("Connection: Upgrade\r\n")
	b.WriteString("Sec-WebSocket-Accept: " + AcceptKey(key) + "\r\n")
	if proto != "" {
		b.WriteString("Sec-WebSocket-Protocol: " + proto + "\r\n")
	}
	for name, vv := range opts.Header {
		if isHopHeader(name) || strings.HasPrefix(strings.ToLower(name), "sec-websocket-") {
			continue
		}
		for _, v := range vv {
			if strings.ContainsAny(v, "\r\n") {
				continue
			}
			b.WriteString(name + ": " + v + "\r\n")
		}
	}
	b.WriteString("\r\n")
	if _, err := rw.WriteString(b.String()); err != nil {
		conn.Close()
		return nil, err
	}
	if err := rw.Flush(); err != nil {
		conn.Close()
		return nil, err
	}

	max := opts.MaxMessage
	if max <= 0 {
		max = DefaultMaxMessage
	}
	return &Conn{Conn: conn, br: rw.Reader, maskOut: false, maxMessage: max, subprotocol: proto}, nil
}

func isHopHeader(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "connection", "upgrade", "keep-alive", "proxy-connection", "transfer-encoding", "te", "trailer":
		return true
	}
	return false
}

// DialOptions 客户端拨号选项。
type DialOptions struct {
	Header       http.Header // 附加请求头（Origin、Cookie 等）
	Subprotocols []string
	Timeout      time.Duration
	MaxMessage   int
}

// Dial 作为客户端连接 ws:// 或 wss:// 地址。
// 返回的 *http.Response 是握手响应，调用方可以读取上游选择的头。
func Dial(rawURL string, opts DialOptions) (*Conn, *http.Response, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, nil, fmt.Errorf("上游地址无效: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "ws" && scheme != "wss" {
		return nil, nil, fmt.Errorf("上游地址必须是 ws:// 或 wss://: %s", rawURL)
	}
	host := u.Host
	if host == "" {
		return nil, nil, fmt.Errorf("上游地址缺少主机: %s", rawURL)
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	dialer := &net.Dialer{Timeout: timeout}
	addr := host
	if _, _, err := net.SplitHostPort(addr); err != nil {
		if scheme == "wss" {
			addr += ":443"
		} else {
			addr += ":80"
		}
	}
	var conn net.Conn
	if scheme == "wss" {
		hostName := host
		if h, _, err := net.SplitHostPort(host); err == nil {
			hostName = h
		}
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{ServerName: hostName})
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return nil, nil, err
	}

	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		conn.Close()
		return nil, nil, err
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)

	path := u.RequestURI()
	if path == "" {
		path = "/"
	}
	var b strings.Builder
	b.WriteString("GET " + path + " HTTP/1.1\r\n")
	b.WriteString("Host: " + host + "\r\n")
	b.WriteString("Upgrade: websocket\r\n")
	b.WriteString("Connection: Upgrade\r\n")
	b.WriteString("Sec-WebSocket-Key: " + key + "\r\n")
	b.WriteString("Sec-WebSocket-Version: 13\r\n")
	if len(opts.Subprotocols) > 0 {
		b.WriteString("Sec-WebSocket-Protocol: " + strings.Join(opts.Subprotocols, ", ") + "\r\n")
	}
	for name, vv := range opts.Header {
		if isHopHeader(name) || strings.HasPrefix(strings.ToLower(name), "sec-websocket-") ||
			strings.EqualFold(name, "Host") {
			continue
		}
		for _, v := range vv {
			if strings.ContainsAny(v, "\r\n") {
				continue
			}
			b.WriteString(name + ": " + v + "\r\n")
		}
	}
	b.WriteString("\r\n")

	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := io.WriteString(conn, b.String()); err != nil {
		conn.Close()
		return nil, nil, err
	}
	br := bufio.NewReader(conn)
	req := &http.Request{Method: http.MethodGet, URL: u, ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{}}
	req.Header.Set("Upgrade", "websocket")
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		conn.Close()
		return nil, resp, fmt.Errorf("%w: 上游返回 %d", ErrHandshake, resp.StatusCode)
	}
	if got := strings.TrimSpace(resp.Header.Get("Sec-WebSocket-Accept")); got != AcceptKey(key) {
		conn.Close()
		return nil, resp, fmt.Errorf("%w: Sec-WebSocket-Accept 不匹配", ErrHandshake)
	}
	_ = conn.SetDeadline(time.Time{})

	max := opts.MaxMessage
	if max <= 0 {
		max = DefaultMaxMessage
	}
	c := &Conn{
		Conn:        conn,
		br:          br,
		maskOut:     true,
		maxMessage:  max,
		subprotocol: strings.TrimSpace(resp.Header.Get("Sec-WebSocket-Protocol")),
	}
	return c, resp, nil
}

// ReadMessage 读取下一条完整消息（文本或二进制）。
// 内部处理 ping/pong 与分片；收到 close 时回写 close 并返回 ErrClosed。
func (c *Conn) ReadMessage() (opcode byte, payload []byte, err error) {
	var msgOp byte
	var buf []byte
	for {
		fin, op, data, err := c.readFrame()
		if err != nil {
			return 0, nil, err
		}
		switch op {
		case OpPing:
			if err := c.writeFrame(OpPong, data); err != nil {
				return 0, nil, err
			}
			continue
		case OpPong:
			continue
		case OpClose:
			code, reason := parseClose(data)
			_ = c.WriteClose(code, reason)
			return 0, nil, ErrClosed
		case OpText, OpBinary:
			if msgOp != 0 {
				return 0, nil, errors.New("收到未完成消息内的新数据帧")
			}
			msgOp = op
			buf = append(buf, data...)
		case OpContinuation:
			if msgOp == 0 {
				return 0, nil, errors.New("收到没有起始帧的续帧")
			}
			buf = append(buf, data...)
		default:
			return 0, nil, fmt.Errorf("不支持的帧类型 0x%x", op)
		}
		if len(buf) > c.maxMessage {
			return 0, nil, fmt.Errorf("WebSocket 消息超过上限 %d 字节", c.maxMessage)
		}
		if fin {
			return msgOp, buf, nil
		}
	}
}

// WriteMessage 发送一条消息（文本或二进制）。
func (c *Conn) WriteMessage(opcode byte, data []byte) error {
	if opcode != OpText && opcode != OpBinary {
		return fmt.Errorf("WriteMessage 不支持的操作码 0x%x", opcode)
	}
	return c.writeFrame(opcode, data)
}

// WriteClose 发送 close 帧；重复调用只发送一次。
func (c *Conn) WriteClose(code int, reason string) error {
	if code == 0 {
		code = 1000
	}
	if len(reason) > 123 {
		reason = reason[:123]
	}
	payload := make([]byte, 2+len(reason))
	binary.BigEndian.PutUint16(payload, uint16(code))
	copy(payload[2:], reason)
	return c.writeFrame(OpClose, payload)
}

func parseClose(data []byte) (int, string) {
	if len(data) < 2 {
		return 1000, ""
	}
	return int(binary.BigEndian.Uint16(data)), string(data[2:])
}

func (c *Conn) readFrame() (fin bool, opcode byte, payload []byte, err error) {
	hdr := make([]byte, 2)
	if _, err = io.ReadFull(c.br, hdr); err != nil {
		return false, 0, nil, err
	}
	fin = hdr[0]&0x80 != 0
	if hdr[0]&0x70 != 0 {
		return false, 0, nil, errors.New("不支持 RSV 扩展位")
	}
	opcode = hdr[0] & 0x0f
	masked := hdr[1]&0x80 != 0
	length := int64(hdr[1] & 0x7f)
	switch length {
	case 126:
		ext := make([]byte, 2)
		if _, err = io.ReadFull(c.br, ext); err != nil {
			return false, 0, nil, err
		}
		length = int64(binary.BigEndian.Uint16(ext))
	case 127:
		ext := make([]byte, 8)
		if _, err = io.ReadFull(c.br, ext); err != nil {
			return false, 0, nil, err
		}
		v := binary.BigEndian.Uint64(ext)
		if v > uint64(c.maxMessage) {
			return false, 0, nil, fmt.Errorf("WebSocket 帧超过上限 %d 字节", c.maxMessage)
		}
		length = int64(v)
	}
	if length > int64(c.maxMessage) {
		return false, 0, nil, fmt.Errorf("WebSocket 帧超过上限 %d 字节", c.maxMessage)
	}
	if opcode >= 0x8 && (length > 125 || !fin) {
		return false, 0, nil, errors.New("控制帧不能分片或超过 125 字节")
	}
	var mask [4]byte
	if masked {
		if _, err = io.ReadFull(c.br, mask[:]); err != nil {
			return false, 0, nil, err
		}
	}
	payload = make([]byte, length)
	if _, err = io.ReadFull(c.br, payload); err != nil {
		return false, 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i&3]
		}
	}
	return fin, opcode, payload, nil
}

func (c *Conn) writeFrame(opcode byte, data []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if opcode == OpClose {
		if c.wroteClose {
			return nil
		}
		c.wroteClose = true
	}

	header := make([]byte, 0, 14)
	header = append(header, 0x80|opcode)
	maskBit := byte(0)
	if c.maskOut {
		maskBit = 0x80
	}
	n := len(data)
	switch {
	case n <= 125:
		header = append(header, maskBit|byte(n))
	case n <= 0xffff:
		header = append(header, maskBit|126, byte(n>>8), byte(n))
	default:
		header = append(header, maskBit|127)
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		header = append(header, ext[:]...)
	}

	out := data
	if c.maskOut {
		var mask [4]byte
		if _, err := rand.Read(mask[:]); err != nil {
			return err
		}
		header = append(header, mask[:]...)
		out = make([]byte, n)
		for i := range data {
			out[i] = data[i] ^ mask[i&3]
		}
	}
	if _, err := c.Conn.Write(header); err != nil {
		return err
	}
	if n > 0 {
		if _, err := c.Conn.Write(out); err != nil {
			return err
		}
	}
	return nil
}

// CloseCode 从 close 帧 payload 解析关闭码。
func CloseCode(payload []byte) int {
	code, _ := parseClose(payload)
	return code
}

// FormatClose 生成日志用的关闭描述。
func FormatClose(payload []byte) string {
	code, reason := parseClose(payload)
	if reason == "" {
		return "关闭码 " + strconv.Itoa(code)
	}
	return "关闭码 " + strconv.Itoa(code) + ": " + reason
}
