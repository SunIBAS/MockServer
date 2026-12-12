package proxy

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mock_server/internal/store"
	"mock_server/internal/wsproto"
)

func newWSTestServer(t *testing.T) (*store.Store, *Handler, *httptest.Server) {
	t.Helper()
	st := newTestStore(t)
	h := New(st, Options{MaxBodyBytes: 1 << 20, UpstreamTimeout: 5 * time.Second})
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return st, h, ts
}

func wsURL(server *httptest.Server, path string) string {
	return "ws" + strings.TrimPrefix(server.URL, "http") + path
}

func dialWS(t *testing.T, server *httptest.Server, path string) *wsproto.Conn {
	t.Helper()
	c, _, err := wsproto.Dial(wsURL(server, path), wsproto.DialOptions{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func textFrames(values ...string) []store.WSFrame {
	out := make([]store.WSFrame, len(values))
	for i, v := range values {
		out[i] = store.WSFrame{Kind: "text", Data: v}
	}
	return out
}

func sendText(t *testing.T, c *wsproto.Conn, s string) {
	t.Helper()
	if err := c.WriteMessage(wsproto.OpText, []byte(s)); err != nil {
		t.Fatalf("send %q: %v", s, err)
	}
}

func readText(t *testing.T, c *wsproto.Conn) string {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	op, payload, err := c.ReadMessage()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if op != wsproto.OpText {
		t.Fatalf("opcode = %d, want text", op)
	}
	return string(payload)
}

func expectFrames(t *testing.T, c *wsproto.Conn, want ...string) {
	t.Helper()
	for _, w := range want {
		if got := readText(t, c); got != w {
			t.Fatalf("frame = %q, want %q", got, w)
		}
	}
}

func TestWSReplayGroupsAndRepeat(t *testing.T) {
	st, _, ts := newWSTestServer(t)
	err := st.CreateRule(&store.Rule{
		Name: "ws-replay", Enabled: true, Methods: []string{"GET"},
		LocalPath: "/chat", TargetURL: "http://upstream/chat", Mode: store.ModeNormal,
		WS: &store.WSSpec{Groups: []store.WSGroup{
			{Name: "a", Match: "exact", Value: "a", Frames: textFrames("a1", "a2", "a3", "a4", "a5")},
			{Name: "b", Match: "contains", Value: "b", Frames: textFrames("b1", "b2", "b3")},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	c := dialWS(t, ts, "/chat")
	sendText(t, c, "a")
	expectFrames(t, c, "a1", "a2", "a3", "a4", "a5")

	sendText(t, c, "xxbxx")
	expectFrames(t, c, "b1", "b2", "b3")

	// 再次发送 a：重新从第一帧开始，不保留上下文
	sendText(t, c, "a")
	expectFrames(t, c, "a1", "a2", "a3", "a4", "a5")
}

func TestWSReplayQueuesMessagesInOrder(t *testing.T) {
	st, _, ts := newWSTestServer(t)
	slow := []store.WSFrame{
		{Kind: "text", Data: "a1", DelayMs: 15},
		{Kind: "text", Data: "a2", DelayMs: 15},
	}
	err := st.CreateRule(&store.Rule{
		Name: "ws-queue", Enabled: true, Methods: []string{"GET"},
		LocalPath: "/q", TargetURL: "http://upstream/q",
		WS: &store.WSSpec{Groups: []store.WSGroup{
			{Name: "a", Match: "exact", Value: "a", Frames: slow},
			{Name: "b", Match: "exact", Value: "b", Frames: textFrames("b1", "b2")},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	c := dialWS(t, ts, "/q")
	// 连续发送两条消息，回放必须按发送顺序串行输出
	sendText(t, c, "a")
	sendText(t, c, "b")
	expectFrames(t, c, "a1", "a2", "b1", "b2")
}

func TestWSReplayUnsolicitedAndUnmatched(t *testing.T) {
	st, _, ts := newWSTestServer(t)
	err := st.CreateRule(&store.Rule{
		Name: "ws-unsolicited", Enabled: true, Methods: []string{"GET"},
		LocalPath: "/push", TargetURL: "http://upstream/push",
		WS: &store.WSSpec{
			Unsolicited: textFrames("hello"),
			Groups: []store.WSGroup{
				{Name: "a", Match: "exact", Value: "a", Frames: textFrames("a1")},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	c := dialWS(t, ts, "/push")
	expectFrames(t, c, "hello")

	// 未匹配的消息被忽略，不影响后续匹配
	sendText(t, c, "unknown")
	sendText(t, c, "a")
	expectFrames(t, c, "a1")
}

func TestWSReplayGroupClose(t *testing.T) {
	st, _, ts := newWSTestServer(t)
	err := st.CreateRule(&store.Rule{
		Name: "ws-close", Enabled: true, Methods: []string{"GET"},
		LocalPath: "/bye", TargetURL: "http://upstream/bye",
		WS: &store.WSSpec{Groups: []store.WSGroup{
			{Name: "bye", Match: "exact", Value: "bye", Frames: textFrames("goodbye"), Close: true, CloseCode: 4001},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	c := dialWS(t, ts, "/bye")
	sendText(t, c, "bye")
	expectFrames(t, c, "goodbye")
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := c.ReadMessage(); err != wsproto.ErrClosed {
		t.Fatalf("read after close = %v, want ErrClosed", err)
	}
}

func TestWSNoRule(t *testing.T) {
	_, _, ts := newWSTestServer(t)
	_, resp, err := wsproto.Dial(wsURL(ts, "/nothing"), wsproto.DialOptions{Timeout: 3 * time.Second})
	if err == nil {
		t.Fatal("dial should fail without a rule")
	}
	if resp == nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %v, want 404", resp)
	}
}

func TestWSReplayWithoutGroups(t *testing.T) {
	st, _, ts := newWSTestServer(t)
	if err := st.CreateRule(&store.Rule{
		Name: "ws-empty", Enabled: true, Methods: []string{"GET"},
		LocalPath: "/empty", TargetURL: "http://upstream/empty",
	}); err != nil {
		t.Fatal(err)
	}
	_, resp, err := wsproto.Dial(wsURL(ts, "/empty"), wsproto.DialOptions{Timeout: 3 * time.Second})
	if err == nil {
		t.Fatal("dial should fail without groups")
	}
	if resp == nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %v, want 400", resp)
	}
}

func TestWSDeclaredWithoutGroupsRejectsReplay(t *testing.T) {
	st, _, ts := newWSTestServer(t)
	if err := st.CreateRule(&store.Rule{
		Name: "ws-declared", Enabled: true, Methods: []string{"GET"},
		LocalPath: "/declared", TargetURL: "http://upstream/declared",
		WS: &store.WSSpec{Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	_, resp, err := wsproto.Dial(wsURL(ts, "/declared"), wsproto.DialOptions{Timeout: 3 * time.Second})
	if err == nil {
		t.Fatal("dial should fail without conversation groups in normal mode")
	}
	if resp == nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %v, want 400", resp)
	}
}

func TestWSPassthroughRecordsThenReplays(t *testing.T) {
	var gotPath atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath.Store(r.URL.Path)
		c, err := wsproto.Upgrade(w, r, wsproto.UpgradeOptions{})
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.WriteMessage(wsproto.OpText, []byte("welcome"))
		for {
			_, payload, rerr := c.ReadMessage()
			if rerr != nil {
				return
			}
			_ = c.WriteMessage(wsproto.OpText, []byte("echo:"+string(payload)))
		}
	}))
	defer upstream.Close()

	st, _, ts := newWSTestServer(t)
	if err := st.CreateRule(&store.Rule{
		Name: "ws-pass", Enabled: true, Methods: []string{"GET"},
		LocalPath: "/chat", TargetURL: upstream.URL + "/socket",
		Mode: store.ModePassthrough,
	}); err != nil {
		t.Fatal(err)
	}

	c := dialWS(t, ts, "/chat")
	expectFrames(t, c, "welcome")
	sendText(t, c, "a")
	expectFrames(t, c, "echo:a")
	sendText(t, c, "b")
	expectFrames(t, c, "echo:b")
	c.Close()

	if got, _ := gotPath.Load().(string); got != "/socket" {
		t.Fatalf("upstream path = %q", got)
	}

	// 录制异步写回规则
	var saved *store.Rule
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		ru, err := st.GetRule(mustRuleID(t, st))
		if err != nil {
			t.Fatal(err)
		}
		if ru.WS != nil && len(ru.WS.Groups) == 2 {
			saved = ru
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if saved == nil {
		t.Fatal("recording not saved")
	}
	if !saved.WS.Enabled {
		t.Fatal("recorded ws should stay declared")
	}
	if len(saved.WS.Unsolicited) != 1 || saved.WS.Unsolicited[0].Data != "welcome" {
		t.Fatalf("unsolicited = %+v", saved.WS.Unsolicited)
	}
	if saved.WS.Groups[0].Value != "a" || saved.WS.Groups[1].Value != "b" {
		t.Fatalf("groups = %+v", saved.WS.Groups)
	}
	if got := saved.WS.Groups[0].Frames; len(got) != 1 || got[0].Data != "echo:a" {
		t.Fatalf("group a frames = %+v", got)
	}

	// 切回正常模式：用录制结果回放
	saved.Mode = store.ModeNormal
	if err := st.UpdateRule(saved); err != nil {
		t.Fatal(err)
	}
	c2 := dialWS(t, ts, "/chat")
	expectFrames(t, c2, "welcome")
	sendText(t, c2, "b")
	expectFrames(t, c2, "echo:b")
	sendText(t, c2, "a")
	expectFrames(t, c2, "echo:a")
}

func TestWSPassthroughDialFailure(t *testing.T) {
	st, _, ts := newWSTestServer(t)
	// 未监听的端口，拨号失败
	if err := st.CreateRule(&store.Rule{
		Name: "ws-fail", Enabled: true, Methods: []string{"GET"},
		LocalPath: "/fail", TargetURL: "http://127.0.0.1:1/fail",
		Mode: store.ModePassthrough,
		Fallback: &store.FallbackResponse{
			Enabled: true, Status: 503, ContentType: "application/json", Body: `{"fallback":true}`,
		},
	}); err != nil {
		t.Fatal(err)
	}
	_, resp, err := wsproto.Dial(wsURL(ts, "/fail"), wsproto.DialOptions{Timeout: 5 * time.Second})
	if err == nil {
		t.Fatal("dial should fail when upstream is down")
	}
	if resp == nil || resp.StatusCode != 503 {
		t.Fatalf("status = %v, want fallback 503", resp)
	}
}

func TestWSLogEntry(t *testing.T) {
	st, _, ts := newWSTestServer(t)
	if err := st.CreateRule(&store.Rule{
		Name: "ws-log", Enabled: true, Methods: []string{"GET"},
		LocalPath: "/log", TargetURL: "http://upstream/log",
		WS: &store.WSSpec{Groups: []store.WSGroup{
			{Name: "a", Match: "exact", Value: "a", Frames: textFrames("a1")},
		}},
	}); err != nil {
		t.Fatal(err)
	}

	c := dialWS(t, ts, "/log")
	sendText(t, c, "a")
	expectFrames(t, c, "a1")
	c.WriteClose(1000, "")
	c.Close()

	var logs []store.LogEntry
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		logs, _, _, _ = st.ListLogs(10, 0, store.LogFilter{})
		if len(logs) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(logs) != 1 {
		t.Fatalf("logs = %d, want 1", len(logs))
	}
	l := logs[0]
	if l.Method != "WS" || l.Status != http.StatusSwitchingProtocols || l.Cache != "HIT" {
		t.Fatalf("log = %+v", l)
	}
}

func mustRuleID(t *testing.T, st *store.Store) string {
	t.Helper()
	rules, err := st.ListRules()
	if err != nil || len(rules) == 0 {
		t.Fatalf("list rules: %v", err)
	}
	return rules[0].ID
}

func TestMatchWSGroup(t *testing.T) {
	groups := []store.WSGroup{
		{Match: "exact", Value: "ping"},
		{Match: "contains", Value: "hello"},
		{Match: "regex", Value: `^\{"type":"x"\}$`},
		{Match: "json", Path: "data.action", Value: "stop"},
		{Match: "exact", Kind: "binary", Value: "AQID"},
	}
	cases := []struct {
		name    string
		op      byte
		payload []byte
		want    int
	}{
		{"exact", wsproto.OpText, []byte("ping"), 0},
		{"contains", wsproto.OpText, []byte("say hello!"), 1},
		{"regex", wsproto.OpText, []byte(`{"type":"x"}`), 2},
		{"json", wsproto.OpText, []byte(`{"data":{"action":"stop"}}`), 3},
		{"binary", wsproto.OpBinary, []byte{1, 2, 3}, 4},
		{"no-match", wsproto.OpText, []byte("other"), -1},
		{"binary-as-text", wsproto.OpText, []byte("AQID"), -1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var want *store.WSGroup
			if tc.want >= 0 {
				want = &groups[tc.want]
			}
			if got := matchWSGroup(groups, tc.op, tc.payload); got != want {
				if got == nil {
					t.Fatalf("got nil, want group %d", tc.want)
				}
				t.Fatalf("got %+v, want group %d", *got, tc.want)
			}
		})
	}
}
