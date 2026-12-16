package proxy

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"mock_server/internal/rule"
	"mock_server/internal/store"
	"mock_server/internal/wsproto"
)

// serveWS 处理 WebSocket 升级请求。
// 普通/拦截模式：按规则里的对话组回放，不联系上游。
// 透传模式：连接上游双向转发，并把「客户端消息 → 后续服务端帧」记录回规则。
func (h *Handler) serveWS(w http.ResponseWriter, r *http.Request, start time.Time) {
	// 与 HTTP 共用规则快照：规则未变更时不重复查询数据库，
	// 并自动跳过配置错误、无法编译的规则。
	rules, err := h.loadRules()
	if err != nil {
		h.finish(w, r, nil, "BYPASS", http.StatusInternalServerError, start, err.Error(),
			map[string]any{"error": "load rules failed"}, "", nil)
		return
	}

	data := rule.NewRequestData(r, nil)
	var ru *store.Rule
	var bindings *rule.Bindings
	for i := range rules {
		cand := &rules[i]
		if !cand.Enabled {
			continue
		}
		b, matched, merr := rule.MatchRule(cand, data)
		if merr != nil {
			continue
		}
		if matched {
			ru, bindings = cand, b
			break
		}
	}
	if ru == nil {
		h.finish(w, r, nil, "PASS", http.StatusNotFound, start, "",
			map[string]any{"error": "no rule matched", "path": r.URL.Path}, "", nil)
		return
	}
	vars := bindings.Snapshot()

	if store.NormalizeMode(ru.Mode) == store.ModePassthrough {
		h.proxyWS(w, r, ru, bindings, data, vars, start)
		return
	}
	wsDeclared := ru.WS != nil && (ru.WS.Enabled || len(ru.WS.Groups) > 0 || len(ru.WS.Unsolicited) > 0)
	if !wsDeclared {
		h.finish(w, r, ru, "PASS", http.StatusBadRequest, start,
			"规则未配置 WebSocket：请在规则列表点击 WebSocket 标记，或把运行模式切换为透传",
			map[string]any{"error": "规则未配置 WebSocket", "rule_id": ru.ID}, "", vars)
		return
	}
	if len(ru.WS.Groups) == 0 && len(ru.WS.Unsolicited) == 0 {
		h.finish(w, r, ru, "PASS", http.StatusBadRequest, start,
			"规则已标记为 WebSocket，但尚未配置对话组：请把运行模式切换为透传，或添加对话组",
			map[string]any{
				"error":   "WebSocket 对话组未配置",
				"hint":    "切换为透传模式即可连接上游并自动录制对话组",
				"rule_id": ru.ID,
			}, "", vars)
		return
	}
	h.replayWS(w, r, ru, vars, start)
}

type wsPlayItem struct {
	frames []store.WSFrame
	close  bool
	code   int
}

// replayWS 建立本地 WebSocket 连接并回放对话组。
func (h *Handler) replayWS(w http.ResponseWriter, r *http.Request, ru *store.Rule, vars map[string]string, start time.Time) {
	conn, err := wsproto.Upgrade(w, r, wsproto.UpgradeOptions{
		MaxMessage: int(h.effectiveMaxBody()),
		Header: http.Header{
			"X-Cache":     {"HIT"},
			"X-WS-Groups": {fmt.Sprintf("%d", len(ru.WS.Groups))},
		},
	})
	if err != nil {
		h.logWS(r, ru, "BYPASS", http.StatusBadRequest, start, "WebSocket 握手失败: "+err.Error(), vars)
		return
	}
	defer conn.Close()

	queue := make(chan wsPlayItem, 32)
	stop := make(chan struct{})
	writerDone := make(chan struct{})
	var stopOnce sync.Once
	stopWriter := func() { stopOnce.Do(func() { close(stop) }) }

	go func() {
		defer close(writerDone)
		for it := range queue {
			for _, f := range it.frames {
				if f.DelayMs > 0 {
					timer := time.NewTimer(time.Duration(f.DelayMs) * time.Millisecond)
					select {
					case <-timer.C:
					case <-stop:
						timer.Stop()
						return
					}
				}
				op, data, derr := decodeWSFrame(f)
				if derr != nil {
					conn.Close() // 解出阻塞在读取上的协程
					return
				}
				if werr := conn.WriteMessage(op, data); werr != nil {
					conn.Close()
					return
				}
			}
			if it.close {
				code := it.code
				if code == 0 {
					code = 1000
				}
				_ = conn.WriteClose(code, "")
				conn.Close()
				return
			}
		}
	}()

	send := func(it wsPlayItem) bool {
		select {
		case queue <- it:
			return true
		case <-writerDone:
			return false
		}
	}

	if len(ru.WS.Unsolicited) > 0 && !send(wsPlayItem{frames: ru.WS.Unsolicited}) {
		stopWriter()
		<-writerDone
		return
	}

	unmatched := 0
	for {
		op, payload, rerr := conn.ReadMessage()
		if rerr != nil {
			break
		}
		grp := matchWSGroup(ru.WS.Groups, op, payload)
		if grp == nil {
			unmatched++
			continue
		}
		if !send(wsPlayItem{frames: grp.Frames, close: grp.Close, code: grp.CloseCode}) {
			break
		}
	}

	close(queue)
	stopWriter()
	conn.Close()
	<-writerDone

	errMsg := ""
	if unmatched > 0 {
		errMsg = fmt.Sprintf("%d 条消息未匹配对话组", unmatched)
	}
	h.logWS(r, ru, "HIT", http.StatusSwitchingProtocols, start, errMsg, vars)
}

func decodeWSFrame(f store.WSFrame) (byte, []byte, error) {
	if store.FrameKind(f.Kind) == "binary" {
		b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(f.Data))
		if err != nil {
			return 0, nil, fmt.Errorf("二进制帧不是合法的 base64: %w", err)
		}
		if len(b) > store.MaxWSFrameBytes {
			return 0, nil, fmt.Errorf("二进制帧超过上限 %d 字节", store.MaxWSFrameBytes)
		}
		return wsproto.OpBinary, b, nil
	}
	if len(f.Data) > store.MaxWSFrameBytes {
		return 0, nil, fmt.Errorf("文本帧超过上限 %d 字节", store.MaxWSFrameBytes)
	}
	return wsproto.OpText, []byte(f.Data), nil
}

// matchWSGroup 按组顺序找第一条命中的规则；不保存任何跨消息状态。
func matchWSGroup(groups []store.WSGroup, op byte, payload []byte) *store.WSGroup {
	kind := "text"
	text := string(payload)
	if op == wsproto.OpBinary {
		kind = "binary"
		text = base64.StdEncoding.EncodeToString(payload)
	}
	var root any
	var rootParsed bool
	for i := range groups {
		g := &groups[i]
		if store.FrameKind(g.Kind) != kind {
			continue
		}
		switch g.Match {
		case "contains":
			if strings.Contains(text, g.Value) {
				return g
			}
		case "regex":
			re, err := regexp.Compile(g.Value)
			if err == nil && re.MatchString(text) {
				return g
			}
		case "json":
			if !rootParsed {
				rootParsed = true
				_ = json.Unmarshal(payload, &root)
			}
			if root == nil {
				continue
			}
			v, ok := rule.LookupJSONAny(root, g.Path)
			if !ok {
				continue
			}
			if textVal, _ := rule.BodyCaptureValue(v); textVal == g.Value {
				return g
			}
		default:
			if text == g.Value {
				return g
			}
		}
	}
	return nil
}

// proxyWS 透传：连上游、双向转发、按入站消息分组记录。
func (h *Handler) proxyWS(w http.ResponseWriter, r *http.Request, ru *store.Rule,
	bindings *rule.Bindings, data *rule.RequestData, vars map[string]string, start time.Time) {

	upReq, err := rule.BuildUpstream(ru, bindings, data)
	if err != nil {
		h.wsFailure(w, r, ru, vars, start, err.Error())
		return
	}
	target, err := wsTargetURL(upReq.URL)
	if err != nil {
		h.wsFailure(w, r, ru, vars, start, err.Error())
		return
	}

	up, _, err := wsproto.Dial(target, wsproto.DialOptions{
		Header:       upReq.Headers,
		Subprotocols: clientSubprotocols(r),
		Timeout:      h.effectiveTimeout(),
		MaxMessage:   int(h.effectiveMaxBody()),
	})
	if err != nil {
		h.wsFailure(w, r, ru, vars, start, err.Error())
		return
	}
	defer up.Close()

	conn, err := wsproto.Upgrade(w, r, wsproto.UpgradeOptions{
		MaxMessage:  int(h.effectiveMaxBody()),
		Subprotocol: up.Subprotocol(),
		Header:      http.Header{"X-Cache": {"PASSTHROUGH"}},
	})
	if err != nil {
		h.logWS(r, ru, "PASSTHROUGH", http.StatusBadRequest, start, "WebSocket 握手失败: "+err.Error(), vars)
		return
	}
	defer conn.Close()

	rec := newWSRecorder()
	var closeOnce sync.Once
	shutdown := func() {
		closeOnce.Do(func() {
			_ = conn.WriteClose(1000, "")
			conn.Close()
			up.Close()
		})
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for {
			op, payload, rerr := conn.ReadMessage()
			if rerr != nil {
				break
			}
			rec.inbound(op, payload, time.Now())
			if werr := up.WriteMessage(op, payload); werr != nil {
				break
			}
		}
		shutdown()
	}()
	go func() {
		defer wg.Done()
		for {
			op, payload, rerr := up.ReadMessage()
			if rerr != nil {
				break
			}
			rec.outbound(op, payload, time.Now())
			if werr := conn.WriteMessage(op, payload); werr != nil {
				break
			}
		}
		shutdown()
	}()
	wg.Wait()

	if spec := rec.spec(); spec != nil {
		h.saveWSRecording(ru, spec)
	}
	h.logWS(r, ru, "PASSTHROUGH", http.StatusSwitchingProtocols, start, "", vars)
}

func (h *Handler) wsFailure(w http.ResponseWriter, r *http.Request, ru *store.Rule,
	vars map[string]string, start time.Time, cause string) {
	if h.writeFallback(w, r, ru, "", vars, start, cause) {
		return
	}
	h.finish(w, r, ru, "PASSTHROUGH", http.StatusBadGateway, start, cause,
		map[string]any{"error": "WebSocket 上游连接失败", "detail": cause}, "", vars)
}

// wsTargetURL 把规则里的 http(s) 地址转换成 ws(s)。
func wsTargetURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("上游 WebSocket 地址无效: %s", raw)
	}
	switch strings.ToLower(u.Scheme) {
	case "ws", "wss":
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	default:
		return "", fmt.Errorf("不支持的上游协议: %s", u.Scheme)
	}
	return u.String(), nil
}

// clientSubprotocols 读取客户端请求的子协议列表，握手时原样带给上游。
func clientSubprotocols(r *http.Request) []string {
	var out []string
	for _, v := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, part := range strings.Split(v, ",") {
			if p := strings.TrimSpace(part); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func (h *Handler) saveWSRecording(ru *store.Rule, spec *store.WSSpec) {
	spec.Enabled = true // 录制后仍然是 WebSocket 规则
	// 只写 ws_spec 一列：整条 UpdateRule 会把后台同时编辑的其他字段一起覆盖。
	_ = h.st.UpdateRuleWS(ru.ID, spec)
}

// ---- 录制 ----

type wsRecorder struct {
	mu          sync.Mutex
	groups      []store.WSGroup
	unsolicited []store.WSFrame
	cur         int // 当前组下标，-1 表示还没有入站消息
	last        time.Time
	seq         int
}

func newWSRecorder() *wsRecorder {
	return &wsRecorder{last: time.Now(), cur: -1}
}

func (r *wsRecorder) inbound(op byte, payload []byte, at time.Time) {
	kind := "text"
	value := string(payload)
	if op == wsproto.OpBinary {
		kind = "binary"
		value = base64.StdEncoding.EncodeToString(payload)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	r.groups = append(r.groups, store.WSGroup{
		Name:  fmt.Sprintf("消息 %d", r.seq),
		Match: "exact",
		Value: value,
		Kind:  kind,
	})
	r.cur = len(r.groups) - 1
	r.last = at
}

func (r *wsRecorder) outbound(op byte, payload []byte, at time.Time) {
	kind := "text"
	value := string(payload)
	if op == wsproto.OpBinary {
		kind = "binary"
		value = base64.StdEncoding.EncodeToString(payload)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	f := store.WSFrame{Kind: kind, Data: value, DelayMs: int(at.Sub(r.last).Milliseconds())}
	if f.DelayMs < 0 {
		f.DelayMs = 0
	}
	if r.cur < 0 {
		r.unsolicited = append(r.unsolicited, f)
	} else {
		g := &r.groups[r.cur]
		g.Frames = append(g.Frames, f)
	}
	r.last = at
}

func (r *wsRecorder) spec() *store.WSSpec {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.groups) == 0 && len(r.unsolicited) == 0 {
		return nil
	}
	groups := make([]store.WSGroup, len(r.groups))
	for i, g := range r.groups {
		groups[i] = g
		groups[i].Frames = append([]store.WSFrame(nil), g.Frames...)
	}
	return &store.WSSpec{
		Groups:      groups,
		Unsolicited: append([]store.WSFrame(nil), r.unsolicited...),
	}
}

// logWS 记录一次 WebSocket 会话（method 记为 WS，状态 101）。
func (h *Handler) logWS(r *http.Request, ru *store.Rule, cache string, status int,
	start time.Time, errMsg string, vars map[string]string) {
	l := &store.LogEntry{
		Method:     "WS",
		Path:       r.URL.Path,
		Query:      redactQuery(r.URL.RawQuery),
		Cache:      cache,
		Status:     status,
		DurationMs: time.Since(start).Milliseconds(),
		Error:      errMsg,
		Vars:       vars,
	}
	if ru != nil {
		l.RuleID, l.RuleName = ru.ID, ru.Name
	}
	h.st.AddLog(l)
}
