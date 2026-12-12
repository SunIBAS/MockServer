package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mock_server/internal/store"
)

// TestCacheDropsSetCookie 上游的 Set-Cookie 不能进缓存，也不能在回放时冒出。
func TestCacheDropsSetCookie(t *testing.T) {
	h, st, _ := newTestHandler(t)
	h.Client = &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		return respWithBody(200, http.Header{
			"Content-Type": {"application/json"},
			"Set-Cookie":   {"sid=abc123; Path=/"},
		}, []byte(`{"ok":true}`)), nil
	})}
	if err := st.CreateRule(&store.Rule{
		Name: "cookie", Enabled: true, Methods: []string{"*"},
		LocalPath: "/cookie", TargetURL: "http://127.0.0.1:9/cookie",
		QueryMode: "merge", CacheEnabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	// 首次回源：上游的 Set-Cookie 应当原样带给客户端（登录流程不能被破坏）。
	w1 := do(h, httptest.NewRequest("GET", "http://x/cookie", nil))
	if w1.Header().Get("X-Cache") != "MISS" {
		t.Fatalf("first X-Cache = %q", w1.Header().Get("X-Cache"))
	}
	if w1.Header().Get("Set-Cookie") == "" {
		t.Error("首次回源应保留上游 Set-Cookie")
	}

	// 缓存里不能有 Set-Cookie。
	entries, _, err := st.ListEntries("", "", 10, 0)
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %d, err = %v", len(entries), err)
	}
	full, err := st.GetEntry(entries[0].KeyHash)
	if err != nil {
		t.Fatal(err)
	}
	if v := http.Header(full.RespHeaders).Get("Set-Cookie"); v != "" {
		t.Errorf("缓存里仍保存了 Set-Cookie: %q", v)
	}

	// 回放不能带 Set-Cookie。
	w2 := do(h, httptest.NewRequest("GET", "http://x/cookie", nil))
	if w2.Header().Get("X-Cache") != "HIT" {
		t.Fatalf("second X-Cache = %q", w2.Header().Get("X-Cache"))
	}
	if v := w2.Header().Get("Set-Cookie"); v != "" {
		t.Errorf("回放不应带 Set-Cookie，实际 %q", v)
	}
}

// TestReplayFiltersLegacySetCookie 老缓存条目里已经存在的 Set-Cookie 也要在回放时过滤。
func TestReplayFiltersLegacySetCookie(t *testing.T) {
	h, st, _ := newTestHandler(t)
	if err := st.CreateRule(&store.Rule{
		Name: "legacy", Enabled: true, Methods: []string{"*"},
		LocalPath: "/legacy", TargetURL: "http://127.0.0.1:9/legacy",
		QueryMode: "merge", CacheEnabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "http://x/legacy", nil)
	w1 := do(h, req)
	key := w1.Header().Get("X-Cache-Key")
	if key == "" {
		t.Fatalf("no cache key: %v", w1.Header())
	}
	// 手工把 Set-Cookie 塞回缓存，模拟旧版本写下的条目。
	if err := st.UpdateEntryContent(key, &store.EntryContent{
		Status: 200, ContentType: "application/json",
		RespHeaders: map[string][]string{
			"Content-Type": {"application/json"},
			"Set-Cookie":   {"sid=legacy; Path=/"},
		},
		Body: []byte(`{"ok":true}`),
	}); err != nil {
		t.Fatal(err)
	}
	w2 := do(h, httptest.NewRequest("GET", "http://x/legacy", nil))
	if w2.Header().Get("X-Cache") != "HIT" {
		t.Fatalf("X-Cache = %q", w2.Header().Get("X-Cache"))
	}
	if v := w2.Header().Get("Set-Cookie"); v != "" {
		t.Errorf("旧条目回放仍带 Set-Cookie: %q", v)
	}
}

// TestUpstreamBodyTimeout 上游发完响应头后挂起：必须按超时失败，而不是一直占着连接。
func TestUpstreamBodyTimeout(t *testing.T) {
	st := newTestStore(t)
	h := New(st, Options{MaxBodyBytes: 1 << 20, UpstreamTimeout: 150 * time.Millisecond})
	h.Client = &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		ctx := r.Context()
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/plain"}},
			Body: io.NopCloser(readerFunc(func([]byte) (int, error) {
				select {
				case <-ctx.Done():
					return 0, ctx.Err()
				case <-time.After(10 * time.Second):
					return 0, io.EOF
				}
			})),
		}, nil
	})}
	if err := st.CreateRule(&store.Rule{
		Name: "slow", Enabled: true, Methods: []string{"*"},
		LocalPath: "/slow", TargetURL: "http://127.0.0.1:9/slow",
		QueryMode: "merge", CacheEnabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- do(h, httptest.NewRequest("GET", "http://x/slow", nil)) }()
	select {
	case w := <-done:
		if w.Code != http.StatusBadGateway {
			t.Errorf("status = %d, want 502 (body=%s)", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "超时") {
			t.Errorf("错误信息应说明超时，实际 %s", w.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("上游响应体挂起时请求没有超时返回")
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// TestRuleCachePicksUpChanges 规则变更后必须立即生效（缓存的规则集不能滞留）。
func TestRuleCachePicksUpChanges(t *testing.T) {
	h, st, calls := newTestHandler(t)

	if w := do(h, httptest.NewRequest("GET", "http://x/later", nil)); w.Code != 404 {
		t.Fatalf("无规则时应 404，实际 %d", w.Code)
	}

	ru := &store.Rule{
		Name: "later", Enabled: true, Methods: []string{"*"},
		LocalPath: "/later", TargetURL: "http://127.0.0.1:9/later",
		QueryMode: "merge", CacheEnabled: false,
	}
	if err := st.CreateRule(ru); err != nil {
		t.Fatal(err)
	}
	if w := do(h, httptest.NewRequest("GET", "http://x/later", nil)); w.Code != 200 {
		t.Fatalf("新建规则后应命中，实际 %d", w.Code)
	}
	if atomic.LoadInt64(calls) != 1 {
		t.Fatalf("upstream calls = %d", atomic.LoadInt64(calls))
	}

	// 停用规则后立即不再命中。
	ru.Enabled = false
	if err := st.UpdateRule(ru); err != nil {
		t.Fatal(err)
	}
	if w := do(h, httptest.NewRequest("GET", "http://x/later", nil)); w.Code != 404 {
		t.Fatalf("停用后应 404，实际 %d", w.Code)
	}
}

// TestConcurrentWaitersLoggedAsHit 并发等待者不应在日志里被记成 MISS。
func TestConcurrentWaitersLoggedAsHit(t *testing.T) {
	h, st, _ := newTestHandler(t)
	h.Client = &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		time.Sleep(60 * time.Millisecond) // 让第二个请求必然进入等待队列
		return respWithBody(200, http.Header{"Content-Type": {"application/json"}}, []byte(`{"ok":true}`)), nil
	})}
	if err := st.CreateRule(&store.Rule{
		Name: "shared", Enabled: true, Methods: []string{"*"},
		LocalPath: "/shared", TargetURL: "http://127.0.0.1:9/shared",
		QueryMode: "merge", CacheEnabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			do(h, httptest.NewRequest("GET", "http://x/shared", nil))
		}()
		wg.Wait() // 逐个放行，保证后续请求落进同一飞行队列
	}

	logs, total, counts, err := st.ListLogs(20, 0, store.LogFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 {
		t.Fatalf("logs = %d, want 3", total)
	}
	if counts.Misses != 1 {
		t.Errorf("MISS 计数 = %d, want 1", counts.Misses)
	}
	if counts.Hits != 2 {
		t.Errorf("HIT 计数 = %d, want 2（等待者应记 HIT）", counts.Hits)
	}
	_ = logs
}

// TestWriteResponseSkipsBodyFor204 204/304 不能带响应体与 Content-Length。
func TestWriteResponseSkipsBodyFor204(t *testing.T) {
	h, _, _ := newTestHandler(t)
	for _, status := range []int{http.StatusNoContent, http.StatusNotModified} {
		req := httptest.NewRequest("GET", "http://x/x", nil)
		w := httptest.NewRecorder()
		h.writeResponse(w, req, status, http.Header{"Content-Type": {"text/plain"}}, []byte("oops"), "HIT", "")
		if w.Code != status {
			t.Errorf("status = %d, want %d", w.Code, status)
		}
		if w.Body.Len() != 0 {
			t.Errorf("status %d 不应写响应体，实际 %q", status, w.Body.String())
		}
		if got := w.Header().Get("Content-Length"); got != "" {
			t.Errorf("status %d 不应带 Content-Length，实际 %q", status, got)
		}
	}
}
