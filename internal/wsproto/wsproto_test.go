package wsproto

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAcceptKey(t *testing.T) {
	got := AcceptKey("dGhlIHNhbXBsZSBub25jZQ==")
	want := "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="
	if got != want {
		t.Fatalf("AcceptKey = %q, want %q", got, want)
	}
}

func startEchoServer(t *testing.T) (*httptest.Server, chan *Conn) {
	t.Helper()
	conns := make(chan *Conn, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !IsUpgrade(r) {
			http.Error(w, "not upgrade", http.StatusBadRequest)
			return
		}
		c, err := Upgrade(w, r, UpgradeOptions{Header: http.Header{"X-Cache": {"HIT"}}})
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		conns <- c
		go func() {
			defer c.Close()
			for {
				op, data, err := c.ReadMessage()
				if err != nil {
					return
				}
				if err := c.WriteMessage(op, data); err != nil {
					return
				}
			}
		}()
	}))
	t.Cleanup(srv.Close)
	return srv, conns
}

func wsURL(srv *httptest.Server) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func TestDialEcho(t *testing.T) {
	srv, _ := startEchoServer(t)
	c, resp, err := Dial(wsURL(srv), DialOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if resp.Header.Get("X-Cache") != "HIT" {
		t.Fatalf("X-Cache = %q", resp.Header.Get("X-Cache"))
	}

	if err := c.WriteMessage(OpText, []byte("hello")); err != nil {
		t.Fatalf("write: %v", err)
	}
	op, data, err := c.ReadMessage()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if op != OpText || string(data) != "hello" {
		t.Fatalf("echo = %d %q", op, data)
	}

	if err := c.WriteMessage(OpBinary, []byte{0, 1, 2, 255}); err != nil {
		t.Fatalf("write binary: %v", err)
	}
	op, data, err = c.ReadMessage()
	if err != nil {
		t.Fatalf("read binary: %v", err)
	}
	if op != OpBinary || len(data) != 4 || data[3] != 255 {
		t.Fatalf("binary echo = %d %v", op, data)
	}
}

func TestFragmentedMessage(t *testing.T) {
	srv, conns := startEchoServer(t)
	c, _, err := Dial(wsURL(srv), DialOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()
	server := <-conns
	defer server.Close()

	// 服务端发出的帧不带掩码：文本帧 FIN=0 + 续帧 FIN=1。
	raw := []byte{0x01, 0x03, 'a', 'b', 'c', 0x80, 0x02, 'd', 'e'}
	if _, err := server.Conn.Write(raw); err != nil {
		t.Fatalf("raw write: %v", err)
	}
	op, data, err := c.ReadMessage()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if op != OpText || string(data) != "abcde" {
		t.Fatalf("fragmented message = %d %q", op, data)
	}
}

func TestPingPong(t *testing.T) {
	type pongResult struct {
		op      byte
		payload string
		err     error
	}
	got := make(chan pongResult, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := Upgrade(w, r, UpgradeOptions{})
		if err != nil {
			got <- pongResult{err: err}
			return
		}
		defer c.Close()
		if err := c.writeFrame(OpPing, []byte("hb")); err != nil {
			got <- pongResult{err: err}
			return
		}
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, op, payload, err := c.readFrame()
		got <- pongResult{op: op, payload: string(payload), err: err}
	}))
	defer srv.Close()

	c, _, err := Dial(wsURL(srv), DialOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()
	go func() {
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, _, _ = c.ReadMessage() // 内部会把 ping 转成 pong
	}()
	res := <-got
	if res.err != nil {
		t.Fatalf("read pong: %v", res.err)
	}
	if res.op != OpPong || res.payload != "hb" {
		t.Fatalf("pong = op:%d %q", res.op, res.payload)
	}
}

func TestCloseHandshake(t *testing.T) {
	srv, conns := startEchoServer(t)
	c, _, err := Dial(wsURL(srv), DialOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	server := <-conns
	defer server.Close()

	if err := c.WriteClose(1000, "bye"); err != nil {
		t.Fatalf("write close: %v", err)
	}
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := c.ReadMessage(); !errors.Is(err, ErrClosed) {
		t.Fatalf("close err = %v", err)
	}
}

func TestRejectNonUpgrade(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	rr := httptest.NewRecorder()
	if _, err := Upgrade(rr, req, UpgradeOptions{}); !errors.Is(err, ErrNotUpgrade) {
		t.Fatalf("err = %v", err)
	}
	if IsUpgrade(req) {
		t.Fatal("IsUpgrade 应为 false")
	}
}

func TestSubprotocolEcho(t *testing.T) {
	srv, _ := startEchoServer(t)
	c, resp, err := Dial(wsURL(srv), DialOptions{Subprotocols: []string{"chat.v1", "chat.v2"}})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()
	if got := resp.Header.Get("Sec-WebSocket-Protocol"); got != "chat.v1" {
		t.Fatalf("subprotocol = %q", got)
	}
	if c.Subprotocol() != "chat.v1" {
		t.Fatalf("conn subprotocol = %q", c.Subprotocol())
	}
}
