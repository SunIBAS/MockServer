package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mock_server/internal/builtin"
	"mock_server/internal/dataset"
	"mock_server/internal/mockgen"
	"mock_server/internal/rule"
	"mock_server/internal/store"
	"mock_server/internal/wsproto"
)

var hopHeaders = map[string]bool{
	"Connection":          true,
	"Proxy-Connection":    true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Te":                  true,
	"Trailer":             true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
}

// Options 代理选项。
type Options struct {
	MaxBodyBytes    int64         // 请求/响应体上限
	UpstreamTimeout time.Duration // 上游请求超时
}

// Handler 缓存代理处理器（挂在 "/" 下，/admin 之外的所有请求走这里）。
type Handler struct {
	st            *store.Store
	Client        *http.Client
	maxBody       atomic.Int64
	clientTimeout atomic.Int64 // 上游连接/握手超时（含 WebSocket 拨号），单位纳秒
	flights       flightGroup

	snapMu sync.RWMutex
	snap   ruleSnapshot
}

// ruleSnapshot 按规则版本号缓存的已就绪规则（已 EnsureSpec，可并发只读共享）。
type ruleSnapshot struct {
	gen   int64
	rules []store.Rule
}

// loadRules 返回本次请求可用的规则。
// 规则由 store 的版本号兜底：规则未变更时直接复用上次加载的结果，
// 不重复查询数据库，也不重复编译路径模板；规则增删改后立即重新加载。
func (h *Handler) loadRules() ([]store.Rule, error) {
	gen := h.st.RuleGeneration()
	h.snapMu.RLock()
	if h.snap.rules != nil && h.snap.gen == gen {
		rules := h.snap.rules
		h.snapMu.RUnlock()
		return rules, nil
	}
	h.snapMu.RUnlock()

	loaded, err := h.st.ListRules()
	if err != nil {
		return nil, err
	}
	ready := make([]store.Rule, 0, len(loaded))
	for i := range loaded {
		ru := &loaded[i]
		if !ru.Enabled {
			continue
		}
		// 配置错误的规则不参与匹配，避免拖垮其他规则；校验页面会给出详细原因。
		if err := rule.EnsureSpec(ru); err != nil {
			continue
		}
		ready = append(ready, *ru)
	}
	h.snapMu.Lock()
	h.snap = ruleSnapshot{gen: gen, rules: ready}
	h.snapMu.Unlock()
	return ready, nil
}

// New 创建代理处理器。
func New(st *store.Store, opts Options) *Handler {
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = 32 << 20
	}
	if opts.UpstreamTimeout <= 0 {
		opts.UpstreamTimeout = 30 * time.Second
	}
	h := &Handler{
		st:     st,
		Client: newDefaultClient(opts.UpstreamTimeout),
	}
	h.maxBody.Store(opts.MaxBodyBytes)
	h.clientTimeout.Store(int64(opts.UpstreamTimeout))
	return h
}

// SetLimits 热更新请求体上限与上游超时（前端配置页调用后即时生效）。
// 已在途请求继续用旧值；ResponseHeaderTimeout 同步更新（best effort）。
func (h *Handler) SetLimits(maxBodyBytes int64, timeout time.Duration) {
	if maxBodyBytes > 0 {
		h.maxBody.Store(maxBodyBytes)
	}
	if timeout > 0 {
		h.clientTimeout.Store(int64(timeout))
		if tr, ok := h.Client.Transport.(*http.Transport); ok && tr != nil {
			tr.ResponseHeaderTimeout = timeout
		}
	}
}

func (h *Handler) effectiveMaxBody() int64 { return h.maxBody.Load() }
func (h *Handler) effectiveTimeout() time.Duration {
	return time.Duration(h.clientTimeout.Load())
}

func newDefaultClient(timeout time.Duration) *http.Client {
	// 不设置整体 Timeout：SSE 流可能长时间不结束，超时只约束响应头。
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = timeout
	return &http.Client{
		Transport: builtin.Transport(tr),
		// 不跟随重定向：代理应忠实返回上游的第一跳响应
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// flightGroup 相同 Key 的并发请求合并为一次上游请求（简易 singleflight）。
type flightGroup struct {
	mu      sync.Mutex
	flights map[string]*flight
}

type flight struct {
	done chan struct{}
	val  any
	err  error
}

// Do 合并相同 Key 的并发请求；leader 为 true 时由调用方负责写出流式响应。
func (g *flightGroup) Do(key string, fn func(leader bool) (any, error)) (any, error, bool) {
	g.mu.Lock()
	if g.flights == nil {
		g.flights = map[string]*flight{}
	}
	if f, ok := g.flights[key]; ok {
		g.mu.Unlock()
		<-f.done
		return f.val, f.err, false
	}
	f := &flight{done: make(chan struct{})}
	g.flights[key] = f
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.flights, key)
		g.mu.Unlock()
		close(f.done)
	}()
	f.val, f.err = fn(true)
	return f.val, f.err, true
}

type fetchResult struct {
	status    int
	header    http.Header
	body      []byte
	fromCache bool
	streamed  bool    // leader 已把 SSE 实时写给客户端，调用方不要再写
	sseDelays []int64 // 各事件相对上一个事件的时间间隔（毫秒）
}

// ServeHTTP 实现 http.Handler。
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	if wsproto.IsUpgrade(r) {
		h.serveWS(w, r, start)
		return
	}
	body, tooBig, err := readBody(r.Body, h.effectiveMaxBody())
	if err != nil {
		h.finish(w, r, nil, "BYPASS", http.StatusInternalServerError, start, "读取请求体失败: "+err.Error(),
			map[string]any{"error": "read request body failed", "detail": err.Error()}, "", nil)
		return
	}
	if tooBig {
		h.finish(w, r, nil, "BYPASS", 413, start,
			fmt.Sprintf("请求体超过上限 %d 字节", h.effectiveMaxBody()), map[string]any{"error": "request body too large"}, "", nil)
		return
	}

	rules, err := h.loadRules()
	if err != nil {
		h.finish(w, r, nil, "BYPASS", 500, start, err.Error(), map[string]any{"error": "load rules failed"}, "", nil)
		return
	}

	data := rule.NewRequestData(r, body)
	for i := range rules {
		ru := &rules[i]
		bindings, matched, err := rule.MatchRule(ru, data)
		if err != nil {
			// 规则配置错误不应阻断其他规则；校验页面会给出详细原因。
			continue
		}
		if matched {
			h.process(w, r, ru, bindings, data, start)
			return
		}
	}
	h.finish(w, r, nil, "PASS", 404, start, "",
		map[string]any{"error": "no rule matched", "path": r.URL.Path}, "", nil)
}

func (h *Handler) process(w http.ResponseWriter, r *http.Request, ru *store.Rule, bindings *rule.Bindings, data *rule.RequestData, start time.Time) {
	vars := bindings.Snapshot()
	mode := store.NormalizeMode(ru.Mode)

	if mode == store.ModeMock {
		h.processMock(w, r, ru, bindings, data, vars, start)
		return
	}

	upReq, err := rule.BuildUpstream(ru, bindings, data)
	if err != nil {
		if h.writeFallback(w, r, ru, "", vars, start, err.Error()) {
			return
		}
		h.finish(w, r, ru, "BYPASS", http.StatusBadGateway, start, err.Error(),
			map[string]any{"error": err.Error()}, "", vars)
		return
	}

	keyHash, keyDisplay := "", ""
	if ru.CacheEnabled {
		hash, display, bypass, err := rule.BuildSpecKey(ru, bindings, data, upReq)
		if err != nil {
			if h.writeFallback(w, r, ru, "", vars, start, err.Error()) {
				return
			}
			h.finish(w, r, ru, "BYPASS", http.StatusInternalServerError, start, err.Error(),
				map[string]any{"error": "build cache key failed", "detail": err.Error()}, "", vars)
			return
		}
		if !bypass {
			keyHash, keyDisplay = hash, display
		}
	}

	switch mode {
	case store.ModeIntercept:
		// 拦截：只读缓存，绝不回源。
		if keyHash != "" {
			if e, err := h.st.GetActiveEntry(keyHash); err == nil {
				if !expired(e) {
					if e.Status >= 500 && e.VariantID == "" && fallbackEnabled(ru) {
						h.writeFallback(w, r, ru, keyHash, vars, start, fmt.Sprintf("缓存响应状态码 %d", e.Status))
						return
					}
					h.st.IncrementHit(keyHash)
					h.writeEntry(w, r, e, ru, "HIT", keyHash)
					h.log(r, ru, "HIT", e.Status, start, "", keyHash, vars)
					return
				}
				_ = h.st.DeleteEntry(keyHash)
			}
		}
		if h.writeFallback(w, r, ru, keyHash, vars, start, "") {
			return
		}
		h.finish(w, r, ru, "FALLBACK", http.StatusBadGateway, start,
			"拦截模式未命中缓存且未配置默认响应",
			map[string]any{"error": "no cached response and no fallback configured"}, keyHash, vars)
		return

	case store.ModePassthrough:
		// 透传：每次回源，并把最后一次响应写入缓存备用；SSE 则边转发边录制。
		call, err := h.openUpstream(r, upReq)
		if err != nil {
			if h.writeFallback(w, r, ru, keyHash, vars, start, err.Error()) {
				return
			}
			h.finish(w, r, ru, "PASSTHROUGH", http.StatusBadGateway, start, err.Error(),
				map[string]any{"error": "upstream request failed", "detail": err.Error()}, keyHash, vars)
			return
		}
		defer call.close()
		resp := call.resp
		if resp.StatusCode >= 500 && fallbackEnabled(ru) {
			resp.Body.Close()
			h.writeFallback(w, r, ru, keyHash, vars, start, fmt.Sprintf("上游返回 %d", resp.StatusCode))
			return
		}
		if isSSEHeader(resp.Header) {
			call.stopDeadline()
			var detach func()
			if keyHash != "" {
				detach = call.detach
			}
			h.streamSSE(w, r, ru, resp, upReq, data, keyHash, keyDisplay, vars, "PASSTHROUGH", start, detach)
			return
		}
		res, rerr := h.readResponse(call)
		if rerr != nil {
			if h.writeFallback(w, r, ru, keyHash, vars, start, rerr.Error()) {
				return
			}
			h.finish(w, r, ru, "PASSTHROUGH", http.StatusBadGateway, start, rerr.Error(),
				map[string]any{"error": "unreadable upstream response", "detail": rerr.Error()}, keyHash, vars)
			return
		}
		if keyHash != "" && cacheable(ru, res.status) {
			h.storeEntry(ru, r, data, upReq, res, keyHash, keyDisplay, vars)
		}
		h.writeResponse(w, r, res.status, res.header, res.body, "PASSTHROUGH", keyHash)
		h.log(r, ru, "PASSTHROUGH", res.status, start, "", keyHash, vars)
		return
	}

	// 正常：缓存优先，未命中回源。
	if keyHash != "" {
		if e, err := h.st.GetActiveEntry(keyHash); err == nil {
			if !expired(e) {
				if e.Status >= 500 && e.VariantID == "" && fallbackEnabled(ru) {
					h.writeFallback(w, r, ru, keyHash, vars, start, fmt.Sprintf("缓存响应状态码 %d", e.Status))
					return
				}
				h.st.IncrementHit(keyHash)
				h.writeEntry(w, r, e, ru, "HIT", keyHash)
				h.log(r, ru, "HIT", e.Status, start, "", keyHash, vars)
				return
			}
			_ = h.st.DeleteEntry(keyHash) // 过期清理
		}
	}

	label := "MISS"
	if keyHash == "" {
		// 缓存关闭，或必需的 Key 组成缺失
		label = "BYPASS"
	}

	fetch := func(_ bool) (any, error) {
		// 进入飞行队列后再查一次：并发等待者可能已有结果写入缓存
		if keyHash != "" {
			if e, err := h.st.GetActiveEntry(keyHash); err == nil && !expired(e) {
				h.st.IncrementHit(keyHash)
				return &fetchResult{status: e.Status, header: e.RespHeaders, body: e.Body, fromCache: true}, nil
			}
		}
		call, err := h.openUpstream(r, upReq)
		if err != nil {
			return nil, err
		}
		defer call.close()
		if call.resp.StatusCode >= 500 && fallbackEnabled(ru) {
			call.resp.Body.Close()
			return nil, fmt.Errorf("上游返回 %d", call.resp.StatusCode)
		}
		if isSSEHeader(call.resp.Header) {
			call.stopDeadline()
			var detach func()
			if keyHash != "" {
				detach = call.detach
			}
			h.streamSSE(w, r, ru, call.resp, upReq, data, keyHash, keyDisplay, vars, label, start, detach)
			return &fetchResult{streamed: true, status: call.resp.StatusCode}, nil
		}
		res, rerr := h.readResponse(call)
		if rerr != nil {
			return nil, rerr
		}
		if keyHash != "" && cacheable(ru, res.status) {
			h.storeEntry(ru, r, data, upReq, res, keyHash, keyDisplay, vars)
		}
		return res, nil
	}

	var resv any
	var ferr error
	leader := true
	if keyHash != "" {
		resv, ferr, leader = h.flights.Do(keyHash, fetch)
	} else {
		resv, ferr = fetch(true)
	}
	if ferr != nil {
		if h.writeFallback(w, r, ru, keyHash, vars, start, ferr.Error()) {
			return
		}
		h.finish(w, r, ru, label, http.StatusBadGateway, start, ferr.Error(),
			map[string]any{"error": "upstream request failed", "detail": ferr.Error()}, keyHash, vars)
		return
	}
	res := resv.(*fetchResult)
	if !leader && !res.streamed {
		// 并发等待者拿到的是 leader 的回源结果，自己没有回源：
		// 记 HIT，避免一次回源在日志里显示成多次 MISS。
		label = "HIT"
	}
	if res.streamed {
		if leader {
			return
		}
		// 并发等待者：leader 已把完整流录制进缓存，这里整体回放。
		if keyHash != "" {
			if e, err := h.st.GetActiveEntry(keyHash); err == nil && !expired(e) {
				h.st.IncrementHit(keyHash)
				h.writeEntry(w, r, e, ru, "HIT", keyHash)
				h.log(r, ru, "HIT", e.Status, start, "", keyHash, vars)
				return
			}
		}
		if h.writeFallback(w, r, ru, keyHash, vars, start, "SSE 录制未完成") {
			return
		}
		h.finish(w, r, ru, label, http.StatusBadGateway, start, "SSE 录制未完成",
			map[string]any{"error": "sse recording incomplete"}, keyHash, vars)
		return
	}
	if res.fromCache {
		label = "HIT"
	}
	h.writeResponse(w, r, res.status, res.header, res.body, label, keyHash)
	h.log(r, ru, label, res.status, start, "", keyHash, vars)
}

// storeEntry 把上游响应写入缓存（透传模式下为覆盖最新响应）。
func (h *Handler) storeEntry(ru *store.Rule, r *http.Request, data *rule.RequestData,
	upReq *rule.UpstreamRequest, res *fetchResult, keyHash, keyDisplay string, vars map[string]string) {
	targetURL := ""
	if upReq != nil {
		targetURL = upReq.URL
	} else {
		targetURL = "mock://" + data.Path
	}
	_ = h.st.PutEntry(&store.PutEntry{
		KeyHash:      keyHash,
		KeyDisplay:   keyDisplay,
		RuleID:       ru.ID,
		Method:       r.Method,
		TargetURL:    targetURL,
		Status:       res.status,
		ContentType:  res.header.Get("Content-Type"),
		RespHeaders:  cacheableHeaders(res.header),
		ReqHeaders:   redactHeaders(r.Header),
		Body:         res.body,
		ReqBody:      snippet(data.Body, 64<<10),
		ReqBodyTotal: len(data.Body),
		SSEDelays:    res.sseDelays,
		TTLSeconds:   ru.CacheTTL,
		Vars:         vars,
	})
}

// cacheableHeaders 生成缓存用的响应头副本：丢弃 hop-by-hop 头与 Set-Cookie。
// 缓存会把某个时刻的会话固化下来，之后每次回放都发给所有调用方；
// 写入前拦截一次，回放时再兜底一次（老的缓存条目里可能已经有 Set-Cookie）。
func cacheableHeaders(src map[string][]string) http.Header {
	out := make(http.Header, len(src))
	for k, vv := range src {
		if hopHeaders[k] || strings.EqualFold(k, "Set-Cookie") || strings.EqualFold(k, "Set-Cookie2") {
			continue
		}
		out[k] = append([]string(nil), vv...)
	}
	return out
}

// processMock 处理纯模拟模式（mode=mock）：无需上游，按模板/场景本地生成响应。
// 当规则开启缓存（cache_enabled=true）时自动落盘并复用缓存；关闭时每次实时重新生成。
func (h *Handler) processMock(w http.ResponseWriter, r *http.Request, ru *store.Rule,
	bindings *rule.Bindings, data *rule.RequestData, vars map[string]string, start time.Time) {
	sc, scID := ru.MockResp.ResolveScenarioFor(data.Query, data.Headers)
	isDatasetOp := scID == "" && ru.MockResp != nil && ru.MockResp.Dataset != nil

	keyHash, keyDisplay := "", ""
	if ru.CacheEnabled && !isDatasetOp {
		hash, display, bypass, err := rule.BuildSpecKey(ru, bindings, data, nil)
		if err != nil {
			h.finish(w, r, ru, "BYPASS", http.StatusInternalServerError, start, err.Error(),
				map[string]any{"error": "build cache key failed", "detail": err.Error()}, "", vars)
			return
		}
		if !bypass {
			keyHash, keyDisplay = hash, display
		}
	}

	if keyHash != "" {
		if e, err := h.st.GetActiveEntry(keyHash); err == nil {
			if !expired(e) {
				if scID != "" {
					w.Header().Set("X-Mock-Scenario", scID)
				}
				h.st.IncrementHit(keyHash)
				h.writeEntry(w, r, e, ru, "HIT", keyHash)
				h.log(r, ru, "HIT", e.Status, start, "", keyHash, vars)
				return
			}
			_ = h.st.DeleteEntry(keyHash)
		}
	}

	if sc.DelayMs > 0 {
		timer := time.NewTimer(time.Duration(sc.DelayMs) * time.Millisecond)
		select {
		case <-r.Context().Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}

	// 合并模板变量：优先使用 bindings 中的原始值（避免敏感 Header 被打码为 ***），未声明的 Query 参数也可直接引用
	tplVars := make(map[string]string, len(vars)+len(data.Query))
	for k, vv := range data.Query {
		if len(vv) > 0 {
			tplVars[k] = vv[0]
		}
	}
	for k, v := range vars {
		tplVars[k] = v
	}
	if bindings != nil {
		for k, v := range bindings.Values {
			tplVars[k] = v.Text
		}
	}

	// 有状态数据集模式：当未切换到命名异常场景且规则绑定了 dataset 时，直接走 SQLite CRUD 引擎
	if scID == "" && ru.MockResp != nil && ru.MockResp.Dataset != nil {
		status, hdr, body := dataset.Execute(h.st, ru, ru.MockResp.Dataset, tplVars, data.Query, data.Body, sc.Status)
		for k, v := range sc.Headers {
			if k != "" {
				hdr.Set(k, mockgen.RenderText(v, tplVars, mockgen.Options{}))
			}
		}
		h.writeResponse(w, r, status, hdr, body, "MOCK", "")
		h.log(r, ru, "MOCK", status, start, "", "", vars)
		return
	}

	status := sc.Status
	if status < 100 || status > 599 {
		status = http.StatusOK
	}
	ct := strings.TrimSpace(sc.ContentType)
	if ct == "" {
		ct = "application/json; charset=utf-8"
	}

	var body []byte
	var renderErr error
	if len(bytes.TrimSpace(sc.Template)) > 0 {
		body, renderErr = mockgen.RenderJSON(sc.Template, tplVars, mockgen.Options{})
	} else if strings.Contains(strings.ToLower(ct), "json") && strings.TrimSpace(sc.Body) != "" {
		if b, err := mockgen.RenderJSON([]byte(sc.Body), tplVars, mockgen.Options{}); err == nil {
			body = b
		} else {
			body = []byte(mockgen.RenderText(sc.Body, tplVars, mockgen.Options{}))
		}
	} else {
		body = []byte(mockgen.RenderText(sc.Body, tplVars, mockgen.Options{}))
	}
	if renderErr != nil {
		h.finish(w, r, ru, "MOCK", http.StatusInternalServerError, start, "模板渲染失败: "+renderErr.Error(),
			map[string]any{"error": "mock template render failed", "detail": renderErr.Error()}, keyHash, vars)
		return
	}

	hdr := http.Header{}
	for k, v := range sc.Headers {
		if k != "" {
			hdr.Set(k, mockgen.RenderText(v, tplVars, mockgen.Options{}))
		}
	}
	if hdr.Get("Content-Type") == "" {
		hdr.Set("Content-Type", ct)
	}
	if scID != "" {
		w.Header().Set("X-Mock-Scenario", scID)
	}

	if keyHash != "" && cacheable(ru, status) {
		h.storeEntry(ru, r, data, nil, &fetchResult{
			status: status,
			header: hdr,
			body:   body,
		}, keyHash, keyDisplay, vars)
	}

	h.writeResponse(w, r, status, hdr, body, "MOCK", keyHash)
	h.log(r, ru, "MOCK", status, start, "", keyHash, vars)
}

// fallbackEnabled 判断规则是否配置了可用的失败默认响应。
func fallbackEnabled(ru *store.Rule) bool {
	return ru.Fallback != nil && ru.Fallback.Enabled
}

// writeFallback 写出规则配置的默认响应；未启用时返回 false。
func (h *Handler) writeFallback(w http.ResponseWriter, r *http.Request, ru *store.Rule,
	keyHash string, vars map[string]string, start time.Time, cause string) bool {
	fb := ru.Fallback
	if fb == nil || !fb.Enabled {
		return false
	}
	status := fb.Status
	if status < 100 || status > 599 {
		status = http.StatusBadGateway
	}
	header := http.Header{}
	for k, v := range fb.Headers {
		header.Set(k, v)
	}
	ct := strings.TrimSpace(fb.ContentType)
	if ct == "" {
		ct = "text/plain; charset=utf-8"
		if b := strings.TrimSpace(fb.Body); strings.HasPrefix(b, "{") || strings.HasPrefix(b, "[") {
			ct = "application/json; charset=utf-8"
		}
	}
	header.Set("Content-Type", ct)
	h.writeResponse(w, r, status, header, []byte(fb.Body), "FALLBACK", keyHash)
	h.log(r, ru, "FALLBACK", status, start, cause, keyHash, vars)
	return true
}

// upstreamCall 上游请求句柄。默认跟随客户端断开取消；detach 后不再跟随，
// 用于 SSE 在客户端提前关闭时继续把上游读完并写入缓存。
type upstreamCall struct {
	resp     *http.Response
	cancel   context.CancelFunc
	stop     func() bool
	deadline *time.Timer // 响应体读取的整体截止时间（SSE 会停掉）
	timedOut atomic.Bool
}

// stopDeadline 取消响应体读取的截止时间：SSE 流可能长时间不结束，不能设总超时。
func (c *upstreamCall) stopDeadline() {
	if c.deadline != nil {
		c.deadline.Stop()
		c.deadline = nil
	}
}

func (c *upstreamCall) detach() {
	if c.stop != nil {
		c.stop()
		c.stop = nil
	}
}

func (c *upstreamCall) close() {
	c.stopDeadline()
	c.detach()
	c.cancel()
}

// openUpstream 按规则构造出的上游请求转发，返回响应头（Body 由调用方消费）。
func (h *Handler) openUpstream(r *http.Request, up *rule.UpstreamRequest) (*upstreamCall, error) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	stop := context.AfterFunc(r.Context(), cancel)
	req, err := http.NewRequestWithContext(ctx, up.Method, up.URL, bytes.NewReader(up.Body))
	if err != nil {
		stop()
		cancel()
		return nil, err
	}
	req.Header = up.Headers.Clone()
	req.Header.Del("Accept-Encoding") // 交由 Go 传输层处理压缩，缓存解压后的内容
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		req.Header.Set("X-Forwarded-For", xff+", "+remoteIP(r))
	} else {
		req.Header.Set("X-Forwarded-For", remoteIP(r))
	}
	if u, err := url.Parse(up.URL); err == nil {
		req.Host = u.Host
	}
	resp, err := h.Client.Do(req)
	if err != nil {
		stop()
		cancel()
		return nil, err
	}
	call := &upstreamCall{resp: resp, cancel: cancel, stop: stop}
	// Transport 只设了 ResponseHeaderTimeout（约束到响应头为止）。
	// 上游发完响应头后挂起会一直占着连接，这里再给响应体读取一个整体预算，
	// 超时就取消请求，把 502 及时返回给客户端。SSE 流会在识别后停掉它。
	call.deadline = time.AfterFunc(h.effectiveTimeout(), func() {
		call.timedOut.Store(true)
		cancel()
	})
	return call, nil
}

// readResponse 读取完整上游响应体；超过上游超时预算时返回明确错误。
func (h *Handler) readResponse(call *upstreamCall) (*fetchResult, error) {
	resp := call.resp
	defer resp.Body.Close()
	b, err := readAllLimited(resp.Body, h.effectiveMaxBody())
	if err != nil {
		if call.timedOut.Load() {
			return nil, fmt.Errorf("读取上游响应体超时（超过 %s）", h.effectiveTimeout())
		}
		return nil, err
	}
	return &fetchResult{status: resp.StatusCode, header: resp.Header, body: b}, nil
}

func readAllLimited(rc io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(rc, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("上游响应超过上限 %d 字节", max)
	}
	return b, nil
}

// writeEntry 回放缓存的响应；SSE 条目按规则选择立即推送或按原间隔推送。
func (h *Handler) writeEntry(w http.ResponseWriter, r *http.Request, e *store.FullEntry, ru *store.Rule, label, keyHash string) {
	if e.VariantID != "" {
		w.Header().Set("X-Cache-Variant", e.VariantID)
	}
	header := cacheableHeaders(e.RespHeaders)
	if isSSEContent(e.ContentType) && len(e.SSEDelays) > 0 {
		replay := store.NormalizeSSEReplay(ru.SSEReplay)
		h.replaySSE(w, r, e.Status, header, e.Body, e.SSEDelays, replay, label, keyHash)
		return
	}
	h.writeResponse(w, r, e.Status, header, e.Body, label, keyHash)
}

// writeResponse 写出响应并附加 X-Cache 标记。
func (h *Handler) writeResponse(w http.ResponseWriter, r *http.Request, status int, header http.Header, body []byte, label, keyHash string) {
	for k, vv := range header {
		if hopHeaders[k] || k == "Content-Length" || k == "X-Cache" || isCORSHeader(k) {
			continue
		}
		for _, v := range vv {
			w.Header().Add(k, v)
		}
	}
	w.Header().Set("X-Cache", label)
	if keyHash != "" {
		w.Header().Set("X-Cache-Key", keyHash)
	}
	// 204/304 不能带响应体，也不能带 Content-Length（304 的长度须沿用缓存的表示）。
	bodyAllowed := status != http.StatusNoContent && status != http.StatusNotModified
	if bodyAllowed {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	}
	w.WriteHeader(status)
	if bodyAllowed && r.Method != "HEAD" {
		_, _ = w.Write(body)
	}
}

// finish 统一收尾：写出响应（如有 JSON）并记录日志。
func (h *Handler) finish(w http.ResponseWriter, r *http.Request, ru *store.Rule, cache string, status int, start time.Time, errMsg string, payload map[string]any, keyHash string, vars map[string]string) {
	if payload != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("X-Cache", cache)
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(payload)
	}
	h.log(r, ru, cache, status, start, errMsg, keyHash, vars)
}

func (h *Handler) log(r *http.Request, ru *store.Rule, cache string, status int, start time.Time, errMsg, keyHash string, vars map[string]string) {
	l := &store.LogEntry{
		Method:     r.Method,
		Path:       r.URL.Path,
		Query:      redactQuery(r.URL.RawQuery),
		Cache:      cache,
		Status:     status,
		DurationMs: time.Since(start).Milliseconds(),
		Error:      errMsg,
		KeyHash:    keyHash,
		Vars:       vars,
	}
	if ru != nil {
		l.RuleID, l.RuleName = ru.ID, ru.Name
	}
	h.st.AddLog(l)
}

func readBody(rc io.ReadCloser, max int64) (b []byte, tooBig bool, err error) {
	b, err = io.ReadAll(io.LimitReader(rc, max+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(b)) > max {
		return nil, true, nil
	}
	return b, false, nil
}

func cacheable(ru *store.Rule, status int) bool {
	if len(ru.CacheStatus) == 0 {
		return status >= 200 && status < 300
	}
	for _, c := range ru.CacheStatus {
		if c == status {
			return true
		}
	}
	return false
}

func expired(e *store.FullEntry) bool {
	if e.ExpiresAt == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339Nano, e.ExpiresAt)
	if err != nil {
		return false
	}
	return t.Before(time.Now())
}

// redactHeaders 存档请求头时隐去敏感字段。
func redactHeaders(src http.Header) map[string][]string {
	out := map[string][]string{}
	for k, vv := range src {
		if hopHeaders[k] || k == "Content-Length" {
			continue
		}
		if rule.IsSensitiveHeader(k) || strings.EqualFold(k, "Set-Cookie") {
			out[k] = []string{"***"}
			continue
		}
		out[k] = append([]string(nil), vv...)
	}
	return out
}

func snippet(b []byte, n int) []byte {
	if len(b) <= n {
		return b
	}
	return b[:n]
}

// remoteIP 取客户端 IP（去掉端口），IPv4/IPv6 都适用。
func remoteIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return strings.Trim(r.RemoteAddr, "[]")
}
