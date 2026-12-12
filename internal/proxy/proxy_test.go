package proxy

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mock_server/internal/store"
)

// roundTripperFunc 假上游：不经过任何网络套接字。
type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// newTestHandler 返回处理器、存储和上游调用计数；响应体回显上游收到的路径与查询串。
func newTestHandler(t *testing.T) (*Handler, *store.Store, *int64) {
	t.Helper()
	st := newTestStore(t)
	h := New(st, Options{MaxBodyBytes: 1 << 20, UpstreamTimeout: 5 * time.Second})
	var upstreamCalls int64
	h.Client = &http.Client{
		Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			atomic.AddInt64(&upstreamCalls, 1)
			body := []byte(`{"ok":true,"path":"` + r.URL.Path + `","query":"` + r.URL.RawQuery + `","call":` +
				strconv.FormatInt(atomic.LoadInt64(&upstreamCalls), 10) + `}`)
			return respWithBody(200, http.Header{
				"Content-Type": []string{"application/json"},
				"X-Upstream":   []string{"yes"},
			}, body), nil
		}),
		CheckRedirect: h.Client.CheckRedirect,
	}
	return h, st, &upstreamCalls
}

func respWithBody(status int, header http.Header, body []byte) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     header,
		Body:       io.NopCloser(bytes.NewReader(body)),
	}
}

func do(h *Handler, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestProxyCacheHitMiss(t *testing.T) {
	h, st, calls := newTestHandler(t)
	err := st.CreateRule(&store.Rule{
		Name: "demo", Enabled: true, Methods: []string{"*"},
		LocalPath: "/api/3000/{a}/{b}/{c}",
		TargetURL: "http://localhost:3000/{a}/{b}/{c}?name=1234",
		QueryMode: "merge", CacheEnabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 第一次：MISS
	w1 := do(h, httptest.NewRequest("GET", "http://x/api/3000/0/0/1", nil))
	if w1.Code != 200 {
		t.Fatalf("first status = %d, body=%s", w1.Code, w1.Body.String())
	}
	if got := w1.Header().Get("X-Cache"); got != "MISS" {
		t.Errorf("first X-Cache = %q", got)
	}
	if !strings.Contains(w1.Body.String(), `"call":1`) {
		t.Errorf("first body = %s", w1.Body.String())
	}
	if w1.Header().Get("X-Upstream") != "yes" {
		t.Error("upstream header not forwarded")
	}

	// 第二次：HIT，内容一致，上游调用次数不变
	w2 := do(h, httptest.NewRequest("GET", "http://x/api/3000/0/0/1", nil))
	if got := w2.Header().Get("X-Cache"); got != "HIT" {
		t.Errorf("second X-Cache = %q (body=%s)", got, w2.Body.String())
	}
	if w2.Body.String() != w1.Body.String() {
		t.Errorf("cached body differs: %s vs %s", w2.Body.String(), w1.Body.String())
	}
	if atomic.LoadInt64(calls) != 1 {
		t.Errorf("upstream calls = %d, want 1", atomic.LoadInt64(calls))
	}

	// 不同路径参数：不同 Key，再次回源
	w3 := do(h, httptest.NewRequest("GET", "http://x/api/3000/0/0/2", nil))
	if w3.Header().Get("X-Cache") != "MISS" || atomic.LoadInt64(calls) != 2 {
		t.Errorf("different var should miss: X-Cache=%q calls=%d", w3.Header().Get("X-Cache"), atomic.LoadInt64(calls))
	}

	_, total, _ := st.ListEntries("", "", 100, 0)
	if total != 2 {
		t.Errorf("entries = %d, want 2", total)
	}
}

func TestProxyReturnsActiveVariant(t *testing.T) {
	h, st, calls := newTestHandler(t)
	if err := st.CreateRule(&store.Rule{
		Name: "variant", Enabled: true, Methods: []string{"GET"},
		LocalPath: "/api/v", TargetURL: "http://up/v", CacheEnabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	w1 := do(h, httptest.NewRequest("GET", "http://x/api/v", nil))
	if w1.Header().Get("X-Cache") != "MISS" {
		t.Fatalf("first = %q %s", w1.Header().Get("X-Cache"), w1.Body.String())
	}
	key := w1.Header().Get("X-Cache-Key")
	if key == "" {
		t.Fatal("missing cache key")
	}

	v, err := st.CreateVariant(key, "original", "错误重现")
	if err != nil {
		t.Fatal(err)
	}
	status := 503
	body := []byte(`{"copy":true}`)
	if _, err := st.UpdateVariant(key, v.ID, &store.VariantUpdate{Status: &status, Body: &body}); err != nil {
		t.Fatal(err)
	}

	// 副本尚未置顶：仍返回源本
	w2 := do(h, httptest.NewRequest("GET", "http://x/api/v", nil))
	if w2.Header().Get("X-Cache") != "HIT" || w2.Body.String() != w1.Body.String() {
		t.Fatalf("before reorder = %q %s", w2.Header().Get("X-Cache"), w2.Body.String())
	}
	if got := w2.Header().Get("X-Cache-Variant"); got != "" {
		t.Errorf("before reorder variant header = %q", got)
	}

	// 副本置顶：正常模式直接用副本回放，不再回源
	if err := st.ReorderVariants(key, []string{v.ID, "original"}); err != nil {
		t.Fatal(err)
	}
	w3 := do(h, httptest.NewRequest("GET", "http://x/api/v", nil))
	if w3.Code != 503 || w3.Body.String() != string(body) {
		t.Fatalf("active variant = %d %s", w3.Code, w3.Body.String())
	}
	if got := w3.Header().Get("X-Cache-Variant"); got != v.ID {
		t.Errorf("variant header = %q, want %q", got, v.ID)
	}

	// 副本是显式选择的返回内容：即使规则配置了 5xx 默认响应，也按副本原样返回
	rules, _ := st.ListRules()
	rules[0].Fallback = &store.FallbackResponse{Enabled: true, Status: 200, ContentType: "application/json", Body: `{"fallback":true}`}
	if err := st.UpdateRule(&rules[0]); err != nil {
		t.Fatal(err)
	}
	w3b := do(h, httptest.NewRequest("GET", "http://x/api/v", nil))
	if w3b.Code != 503 || w3b.Body.String() != string(body) {
		t.Fatalf("variant should bypass 5xx fallback, got %d %s", w3b.Code, w3b.Body.String())
	}

	// 列表视图反映生效副本的状态、大小与名称
	listed, _, err := st.ListEntries("", "", 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].VariantCount != 1 || listed[0].ActiveVariantID != v.ID ||
		listed[0].Status != 503 || listed[0].BodySize != len(body) {
		t.Errorf("listed entry = %+v", listed)
	}

	// 拦截模式同样使用副本
	rules, _ = st.ListRules()
	rules[0].Mode = store.ModeIntercept
	if err := st.UpdateRule(&rules[0]); err != nil {
		t.Fatal(err)
	}
	w4 := do(h, httptest.NewRequest("GET", "http://x/api/v", nil))
	if w4.Code != 503 || w4.Body.String() != string(body) || w4.Header().Get("X-Cache-Variant") != v.ID {
		t.Errorf("intercept variant = %d %s %q", w4.Code, w4.Body.String(), w4.Header().Get("X-Cache-Variant"))
	}
	if atomic.LoadInt64(calls) != 1 {
		t.Errorf("upstream calls = %d, want 1", atomic.LoadInt64(calls))
	}

	// 二进制副本整体替换
	bin := []byte{0x00, 0x01, 0xfe, 0xff}
	ct := "application/octet-stream"
	if _, err := st.UpdateVariant(key, v.ID, &store.VariantUpdate{Body: &bin, ContentType: &ct}); err != nil {
		t.Fatal(err)
	}
	w5 := do(h, httptest.NewRequest("GET", "http://x/api/v", nil))
	if !bytes.Equal(w5.Body.Bytes(), bin) || w5.Header().Get("Content-Type") != ct {
		t.Errorf("binary variant = %q %q", w5.Body.Bytes(), w5.Header().Get("Content-Type"))
	}

	// 源本置顶恢复：使用直接编辑后的源本内容
	if err := st.ReorderVariants(key, []string{"original", v.ID}); err != nil {
		t.Fatal(err)
	}
	edited := []byte(`{"edited":true}`)
	if err := st.UpdateEntryContent(key, &store.EntryContent{
		Status: 200, ContentType: "application/json",
		RespHeaders: map[string][]string{"Content-Type": {"application/json"}},
		Body:        edited,
	}); err != nil {
		t.Fatal(err)
	}
	w6 := do(h, httptest.NewRequest("GET", "http://x/api/v", nil))
	if w6.Body.String() != string(edited) || w6.Header().Get("X-Cache-Variant") != "" {
		t.Errorf("edited original = %s %q", w6.Body.String(), w6.Header().Get("X-Cache-Variant"))
	}
	if atomic.LoadInt64(calls) != 1 {
		t.Errorf("upstream calls after edits = %d, want 1", atomic.LoadInt64(calls))
	}
}

func TestProxyNoRuleMatch(t *testing.T) {
	h, _, _ := newTestHandler(t)
	w := do(h, httptest.NewRequest("GET", "http://x/other/path", nil))
	if w.Code != 404 {
		t.Errorf("status = %d, want 404", w.Code)
	}
}

func TestProxyQueryMergeOverride(t *testing.T) {
	h, st, _ := newTestHandler(t)
	_ = st.CreateRule(&store.Rule{
		Name: "demo", Enabled: true, Methods: []string{"GET"},
		LocalPath: "/api/{id}", TargetURL: "http://up/{id}?name=1234",
		QueryMode: "merge", CacheEnabled: false,
	})
	w := do(h, httptest.NewRequest("GET", "http://x/api/7?name=999&extra=1", nil))
	// 模板参数被请求覆盖，额外参数透传（url.Values.Encode 输出按键名排序）
	if !strings.Contains(w.Body.String(), `query":"extra=1&name=999"`) {
		t.Errorf("merge query not applied: %s", w.Body.String())
	}
}

func TestProxyBodyInKey(t *testing.T) {
	h, st, calls := newTestHandler(t)
	_ = st.CreateRule(&store.Rule{
		Name: "post", Enabled: true, Methods: []string{"POST"},
		LocalPath: "/api/save", TargetURL: "http://up/save",
		CacheEnabled: true,
	})
	w1 := do(h, httptest.NewRequest("POST", "http://x/api/save", strings.NewReader(`{"id":1}`)))
	if w1.Header().Get("X-Cache") != "MISS" {
		t.Errorf("w1 X-Cache = %q", w1.Header().Get("X-Cache"))
	}
	w2 := do(h, httptest.NewRequest("POST", "http://x/api/save", strings.NewReader(`{"id":1}`)))
	if w2.Header().Get("X-Cache") != "HIT" {
		t.Errorf("same body should HIT: %q", w2.Header().Get("X-Cache"))
	}
	w3 := do(h, httptest.NewRequest("POST", "http://x/api/save", strings.NewReader(`{"id":2}`)))
	if w3.Header().Get("X-Cache") != "MISS" {
		t.Errorf("different body should MISS: %q", w3.Header().Get("X-Cache"))
	}
	if atomic.LoadInt64(calls) != 2 {
		t.Errorf("upstream calls = %d, want 2", atomic.LoadInt64(calls))
	}
}

func TestProxyRequiredKeyBypass(t *testing.T) {
	h, st, calls := newTestHandler(t)
	_ = st.CreateRule(&store.Rule{
		Name: "tok", Enabled: true, Methods: []string{"*"},
		LocalPath: "/api/t", TargetURL: "http://up/t",
		CacheEnabled: true,
		KeyParts: []store.KeyPart{
			{Source: "header", Name: "X-Token", Required: true},
		},
	})
	// 缺少必需头：绕过缓存，每次都回源
	w1 := do(h, httptest.NewRequest("GET", "http://x/api/t", nil))
	if w1.Header().Get("X-Cache") != "BYPASS" {
		t.Errorf("missing required key should BYPASS: %q", w1.Header().Get("X-Cache"))
	}
	do(h, httptest.NewRequest("GET", "http://x/api/t", nil))
	if atomic.LoadInt64(calls) != 2 {
		t.Errorf("bypass should hit upstream every time, calls=%d", atomic.LoadInt64(calls))
	}
	// 带上必需头：正常缓存
	withToken := func() *http.Request {
		req := httptest.NewRequest("GET", "http://x/api/t", nil)
		req.Header.Set("X-Token", "abc")
		return req
	}
	w3 := do(h, withToken())
	if w3.Header().Get("X-Cache") != "MISS" {
		t.Errorf("with token should MISS: %q", w3.Header().Get("X-Cache"))
	}
	w4 := do(h, withToken())
	if w4.Header().Get("X-Cache") != "HIT" {
		t.Errorf("with token again should HIT: %q", w4.Header().Get("X-Cache"))
	}
	_, total, _ := st.ListEntries("", "", 10, 0)
	if total != 1 {
		t.Errorf("entries = %d, want 1 (bypass never caches)", total)
	}
}

func TestProxyTTLExpiry(t *testing.T) {
	h, _, _ := newTestHandler(t)
	_ = h.st.CreateRule(&store.Rule{
		Name: "ttl", Enabled: true, Methods: []string{"*"},
		LocalPath: "/api/t", TargetURL: "http://up/t",
		CacheEnabled: true, CacheTTL: 1,
	})
	w1 := do(h, httptest.NewRequest("GET", "http://x/api/t", nil))
	if w1.Header().Get("X-Cache") != "MISS" {
		t.Fatal("first should MISS")
	}
	w2 := do(h, httptest.NewRequest("GET", "http://x/api/t", nil))
	if w2.Header().Get("X-Cache") != "HIT" {
		t.Fatal("second should HIT")
	}
	time.Sleep(1100 * time.Millisecond)
	w3 := do(h, httptest.NewRequest("GET", "http://x/api/t", nil))
	if w3.Header().Get("X-Cache") != "MISS" {
		t.Errorf("expired entry should MISS: %q", w3.Header().Get("X-Cache"))
	}
}

func TestProxyCacheDisabled(t *testing.T) {
	h, st, calls := newTestHandler(t)
	_ = st.CreateRule(&store.Rule{
		Name: "nocache", Enabled: true, Methods: []string{"*"},
		LocalPath: "/api/n", TargetURL: "http://up/n", CacheEnabled: false,
	})
	do(h, httptest.NewRequest("GET", "http://x/api/n", nil))
	do(h, httptest.NewRequest("GET", "http://x/api/n", nil))
	if atomic.LoadInt64(calls) != 2 {
		t.Errorf("calls = %d, want 2", atomic.LoadInt64(calls))
	}
	if _, total, _ := st.ListEntries("", "", 10, 0); total != 0 {
		t.Errorf("entries = %d, want 0", total)
	}
}

func TestProxyStatusFilter(t *testing.T) {
	h, st, _ := newTestHandler(t)
	h.Client = &http.Client{
		Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			return respWithBody(404, http.Header{"Content-Type": []string{"text/plain"}}, []byte("nope")), nil
		}),
		CheckRedirect: h.Client.CheckRedirect,
	}
	_ = st.CreateRule(&store.Rule{
		Name: "s", Enabled: true, Methods: []string{"*"},
		LocalPath: "/api/s", TargetURL: "http://up/s",
		CacheEnabled: true, CacheStatus: []int{404},
	})
	w1 := do(h, httptest.NewRequest("GET", "http://x/api/s", nil))
	if w1.Code != 404 || w1.Header().Get("X-Cache") != "MISS" {
		t.Fatalf("w1 = %d %q", w1.Code, w1.Header().Get("X-Cache"))
	}
	w2 := do(h, httptest.NewRequest("GET", "http://x/api/s", nil))
	if w2.Header().Get("X-Cache") != "HIT" {
		t.Errorf("configured 404 should be cached: %q", w2.Header().Get("X-Cache"))
	}
}

func TestProxyUpstreamError(t *testing.T) {
	h, st, _ := newTestHandler(t)
	h.Client = &http.Client{
		Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			return nil, errors.New("connection refused")
		}),
		CheckRedirect: h.Client.CheckRedirect,
	}
	_ = st.CreateRule(&store.Rule{
		Name: "e", Enabled: true, Methods: []string{"*"},
		LocalPath: "/api/e", TargetURL: "http://up/e", CacheEnabled: true,
	})
	w := do(h, httptest.NewRequest("GET", "http://x/api/e", nil))
	if w.Code != 502 {
		t.Errorf("status = %d, want 502", w.Code)
	}
}

func TestProxyWildcardRule(t *testing.T) {
	h, _, _ := newTestHandler(t)
	_ = h.st.CreateRule(&store.Rule{
		Name: "w", Enabled: true, Methods: []string{"*"},
		LocalPath: "/api/files/{*rest}", TargetURL: "http://up/files/{*rest}",
		CacheEnabled: true,
	})
	w1 := do(h, httptest.NewRequest("GET", "http://x/api/files/a/b/c.txt", nil))
	if w1.Code != 200 || w1.Header().Get("X-Cache") != "MISS" {
		t.Fatalf("w1 = %d %q %s", w1.Code, w1.Header().Get("X-Cache"), w1.Body.String())
	}
	if !strings.Contains(w1.Body.String(), "/files/a/b/c.txt") {
		t.Errorf("wildcard not forwarded: %s", w1.Body.String())
	}
	w2 := do(h, httptest.NewRequest("GET", "http://x/api/files/a/b/c.txt", nil))
	if w2.Header().Get("X-Cache") != "HIT" {
		t.Errorf("wildcard should HIT: %q", w2.Header().Get("X-Cache"))
	}
}

func TestProxyV2MethodAndBody(t *testing.T) {
	h, st, _ := newTestHandler(t)
	var gotMethod, gotPath, gotQuery, gotAuth, gotBody string
	h.Client = &http.Client{
		Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			gotMethod, gotPath, gotQuery = r.Method, r.URL.Path, r.URL.RawQuery
			gotAuth = r.Header.Get("Authorization")
			b, _ := io.ReadAll(r.Body)
			gotBody = string(b)
			return respWithBody(200, http.Header{"Content-Type": []string{"application/json"}}, []byte(`{"ok":true}`)), nil
		}),
	}
	err := st.CreateRule(&store.Rule{
		Name: "v2", Enabled: true, SpecVersion: 2, CacheEnabled: true,
		Mock: &store.RequestSpec{
			Method: "GET", Path: "/api/${hash}/${id}",
			Query:   []store.Field{{Name: "page", Value: "${page}"}},
			Headers: []store.Field{{Name: "X-Token", Value: "${token}"}},
			Body:    &store.BodySpec{Mode: "none"},
		},
		Upstream: &store.RequestSpec{
			Method:  "POST",
			BaseURL: "http://up",
			Path:    "/v1/${hash}",
			Query:   []store.Field{{Name: "id", Value: "${id}"}},
			Headers: []store.Field{{Name: "Authorization", Value: "Bearer ${token}"}},
			Body: &store.BodySpec{
				Mode:     "json",
				Template: `{"page":${page},"hash":"${hash}"}`,
			},
		},
		Examples: map[string]string{"hash": "h1", "id": "42", "page": "2", "token": "tok"},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "http://x/api/h1/42?page=2", nil)
	req.Header.Set("X-Token", "tok")
	w := do(h, req)
	if w.Code != 200 {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}
	if gotMethod != "POST" || gotPath != "/v1/h1" || gotQuery != "id=42" {
		t.Errorf("upstream = %s %s?%s", gotMethod, gotPath, gotQuery)
	}
	if gotAuth != "Bearer tok" {
		t.Errorf("auth = %q", gotAuth)
	}
	if gotBody != `{"page":2,"hash":"h1"}` {
		t.Errorf("body = %s", gotBody)
	}

	keyHash := w.Header().Get("X-Cache-Key")
	if keyHash == "" {
		t.Fatal("missing X-Cache-Key")
	}
	entry, err := st.GetEntry(keyHash)
	if err != nil {
		t.Fatal(err)
	}
	if entry.Vars["hash"] != "h1" || entry.Vars["id"] != "42" || entry.Vars["page"] != "2" {
		t.Errorf("entry vars = %#v", entry.Vars)
	}
	if entry.Vars["token"] != "***" {
		t.Errorf("sensitive var should be masked: %#v", entry.Vars)
	}
	if got := entry.ReqHeaders["X-Token"]; len(got) != 1 || got[0] != "***" {
		t.Errorf("sensitive request header should be masked: %#v", entry.ReqHeaders)
	}
	if strings.Contains(entry.KeyDisplay, "token=tok") || strings.Contains(entry.KeyDisplay, "X-Token=tok") {
		t.Errorf("key display leaked sensitive value: %q", entry.KeyDisplay)
	}
	logs, _, _, err := st.ListLogs(10, 0, store.LogFilter{})
	if err != nil || len(logs) == 0 {
		t.Fatalf("logs = %v, %v", logs, err)
	}
	if logs[0].KeyHash != keyHash || logs[0].Vars["hash"] != "h1" {
		t.Errorf("log key/vars = %q %#v", logs[0].KeyHash, logs[0].Vars)
	}
	if logs[0].Vars["token"] != "***" {
		t.Errorf("log sensitive var should be masked: %#v", logs[0].Vars)
	}
}

func TestFlightGroupDedup(t *testing.T) {
	var g flightGroup
	var calls int64
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _ = g.Do("same-key", func(leader bool) (any, error) {
				if !leader {
					t.Error("only the first caller should be leader")
				}
				atomic.AddInt64(&calls, 1)
				time.Sleep(50 * time.Millisecond)
				return "v", nil
			})
		}()
	}
	wg.Wait()
	if atomic.LoadInt64(&calls) != 1 {
		t.Errorf("concurrent same-key calls = %d, want 1", atomic.LoadInt64(&calls))
	}
}

func TestProxyGroupPrefix(t *testing.T) {
	h, st, _ := newTestHandler(t)
	g := &store.Group{Name: "chongqing", Slug: "chongqing"}
	if err := st.CreateGroup(g); err != nil {
		t.Fatal(err)
	}
	err := st.CreateRule(&store.Rule{
		Name: "g", Enabled: true, Methods: []string{"GET"}, GroupID: g.ID,
		LocalPath: "/api/{id}", TargetURL: "http://up/{id}", CacheEnabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	w := do(h, httptest.NewRequest("GET", "http://x/redirect/chongqing/api/7", nil))
	if w.Code != 200 || w.Header().Get("X-Cache") != "MISS" {
		t.Fatalf("group path = %d %q %s", w.Code, w.Header().Get("X-Cache"), w.Body.String())
	}
	w = do(h, httptest.NewRequest("GET", "http://x/api/7", nil))
	if w.Code != 404 {
		t.Errorf("unprefixed path should 404, got %d", w.Code)
	}
}

func TestProxyPassthroughAlwaysForwards(t *testing.T) {
	h, st, calls := newTestHandler(t)
	err := st.CreateRule(&store.Rule{
		Name: "pt", Enabled: true, Methods: []string{"GET"}, Mode: store.ModePassthrough,
		LocalPath: "/api/pt", TargetURL: "http://up/pt", CacheEnabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	w1 := do(h, httptest.NewRequest("GET", "http://x/api/pt", nil))
	w2 := do(h, httptest.NewRequest("GET", "http://x/api/pt", nil))
	if w1.Header().Get("X-Cache") != "PASSTHROUGH" || w2.Header().Get("X-Cache") != "PASSTHROUGH" {
		t.Fatalf("labels = %q %q", w1.Header().Get("X-Cache"), w2.Header().Get("X-Cache"))
	}
	if atomic.LoadInt64(calls) != 2 {
		t.Fatalf("upstream calls = %d, want 2", atomic.LoadInt64(calls))
	}
	if !strings.Contains(w2.Body.String(), `"call":2`) {
		t.Errorf("second body = %s", w2.Body.String())
	}
	key := w2.Header().Get("X-Cache-Key")
	e, err := st.GetEntry(key)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(e.Body), `"call":2`) {
		t.Errorf("latest response should be recorded, got %s", e.Body)
	}
}

func TestProxyInterceptUsesCacheOrFallback(t *testing.T) {
	h, st, calls := newTestHandler(t)
	err := st.CreateRule(&store.Rule{
		Name: "ic", Enabled: true, Methods: []string{"GET"}, Mode: store.ModeNormal,
		LocalPath: "/api/ic/{id}", TargetURL: "http://up/ic/{id}", CacheEnabled: true,
		Fallback: &store.FallbackResponse{Enabled: true, Status: 503, ContentType: "text/plain", Body: "fallback"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if w := do(h, httptest.NewRequest("GET", "http://x/api/ic/1", nil)); w.Header().Get("X-Cache") != "MISS" {
		t.Fatalf("warmup = %q", w.Header().Get("X-Cache"))
	}
	rules, _ := st.ListRules()
	rules[0].Mode = store.ModeIntercept
	if err := st.UpdateRule(&rules[0]); err != nil {
		t.Fatal(err)
	}

	w := do(h, httptest.NewRequest("GET", "http://x/api/ic/1", nil))
	if w.Code != 200 || w.Header().Get("X-Cache") != "HIT" {
		t.Fatalf("intercept hit = %d %q", w.Code, w.Header().Get("X-Cache"))
	}
	if atomic.LoadInt64(calls) != 1 {
		t.Errorf("intercept must not call upstream, calls=%d", atomic.LoadInt64(calls))
	}

	w = do(h, httptest.NewRequest("GET", "http://x/api/ic/2", nil))
	if w.Code != 503 || w.Header().Get("X-Cache") != "FALLBACK" || w.Body.String() != "fallback" {
		t.Errorf("intercept miss = %d %q %s", w.Code, w.Header().Get("X-Cache"), w.Body.String())
	}
	if atomic.LoadInt64(calls) != 1 {
		t.Errorf("intercept miss must not call upstream, calls=%d", atomic.LoadInt64(calls))
	}
}

func TestProxyFallbackOnUpstream5xx(t *testing.T) {
	h, st, _ := newTestHandler(t)
	h.Client = &http.Client{
		Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			return respWithBody(500, http.Header{"Content-Type": []string{"application/json"}},
				[]byte(`{"error":"upstream boom"}`)), nil
		}),
		CheckRedirect: h.Client.CheckRedirect,
	}
	err := st.CreateRule(&store.Rule{
		Name: "fb5", Enabled: true, Methods: []string{"GET"},
		LocalPath: "/api/fb5", TargetURL: "http://up/fb5", CacheEnabled: true,
		Fallback: &store.FallbackResponse{
			Enabled: true, Status: 200, ContentType: "application/json", Body: `{"ok":false}`,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	w := do(h, httptest.NewRequest("GET", "http://x/api/fb5", nil))
	if w.Code != 200 || w.Header().Get("X-Cache") != "FALLBACK" || w.Body.String() != `{"ok":false}` {
		t.Fatalf("normal 5xx fallback = %d %q %s", w.Code, w.Header().Get("X-Cache"), w.Body.String())
	}

	rules, _ := st.ListRules()
	rules[0].Mode = store.ModePassthrough
	if err := st.UpdateRule(&rules[0]); err != nil {
		t.Fatal(err)
	}
	w = do(h, httptest.NewRequest("GET", "http://x/api/fb5", nil))
	if w.Code != 200 || w.Header().Get("X-Cache") != "FALLBACK" || w.Body.String() != `{"ok":false}` {
		t.Fatalf("passthrough 5xx fallback = %d %q %s", w.Code, w.Header().Get("X-Cache"), w.Body.String())
	}
	if _, total, _ := st.ListEntries("", "", 10, 0); total != 0 {
		t.Errorf("failed upstream response should not be cached, entries=%d", total)
	}
}

func TestProxyPassthroughDoesNotCache5xx(t *testing.T) {
	h, st, _ := newTestHandler(t)
	h.Client = &http.Client{
		Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			return respWithBody(500, http.Header{"Content-Type": []string{"application/json"}},
				[]byte(`{"error":"upstream boom"}`)), nil
		}),
		CheckRedirect: h.Client.CheckRedirect,
	}
	if err := st.CreateRule(&store.Rule{
		Name: "pt5", Enabled: true, Methods: []string{"GET"}, Mode: store.ModePassthrough,
		LocalPath: "/api/pt5", TargetURL: "http://up/pt5", CacheEnabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	w := do(h, httptest.NewRequest("GET", "http://x/api/pt5", nil))
	if w.Code != 500 || w.Header().Get("X-Cache") != "PASSTHROUGH" {
		t.Fatalf("passthrough 5xx = %d %q", w.Code, w.Header().Get("X-Cache"))
	}

	rules, _ := st.ListRules()
	rules[0].Mode = store.ModeIntercept
	if err := st.UpdateRule(&rules[0]); err != nil {
		t.Fatal(err)
	}
	w = do(h, httptest.NewRequest("GET", "http://x/api/pt5", nil))
	if w.Code != http.StatusBadGateway || w.Header().Get("X-Cache") == "HIT" {
		t.Errorf("5xx must not be replayed from cache: %d %q %s", w.Code, w.Header().Get("X-Cache"), w.Body.String())
	}
}

const sseEvent1 = "event: tick\ndata: 1\n\n"
const sseEvent2 = "event: tick\ndata: 2\n\n"

// sseClient 假上游：按固定间隔逐块推送 SSE。
func sseClient(calls *int64, gap time.Duration) *http.Client {
	return &http.Client{
		Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			atomic.AddInt64(calls, 1)
			pr, pw := io.Pipe()
			go func() {
				for _, ev := range []string{sseEvent1, sseEvent2} {
					time.Sleep(gap)
					if _, err := io.WriteString(pw, ev); err != nil {
						return
					}
				}
				pw.Close()
			}()
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       pr,
			}, nil
		}),
	}
}

func TestProxySSERecordAndReplay(t *testing.T) {
	h, st, _ := newTestHandler(t)
	var calls int64
	h.Client = sseClient(&calls, 60*time.Millisecond)
	if err := st.CreateRule(&store.Rule{
		Name: "sse", Enabled: true, Methods: []string{"GET"},
		LocalPath: "/api/sse", TargetURL: "http://up/sse", CacheEnabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	w1 := do(h, httptest.NewRequest("GET", "http://x/api/sse", nil))
	if w1.Code != 200 || w1.Header().Get("X-Cache") != "MISS" || w1.Header().Get("X-SSE-Cache") != "RECORD" {
		t.Fatalf("record = %d %q %q %s", w1.Code, w1.Header().Get("X-Cache"),
			w1.Header().Get("X-SSE-Cache"), w1.Body.String())
	}
	if w1.Body.String() != sseEvent1+sseEvent2 {
		t.Errorf("recorded body = %q", w1.Body.String())
	}
	key := w1.Header().Get("X-Cache-Key")
	e, err := st.GetEntry(key)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.SSEDelays) != 2 {
		t.Errorf("delays = %v, want 2 blocks", e.SSEDelays)
	}
	if !strings.Contains(e.ContentType, "text/event-stream") {
		t.Errorf("entry content type = %q", e.ContentType)
	}

	start := time.Now()
	w2 := do(h, httptest.NewRequest("GET", "http://x/api/sse", nil))
	if w2.Header().Get("X-Cache") != "HIT" || w2.Header().Get("X-SSE-Cache") != "REPLAY" {
		t.Fatalf("burst replay = %q %q", w2.Header().Get("X-Cache"), w2.Header().Get("X-SSE-Cache"))
	}
	if w2.Body.String() != w1.Body.String() {
		t.Errorf("replayed body = %q", w2.Body.String())
	}
	if d := time.Since(start); d > 50*time.Millisecond {
		t.Errorf("burst replay took %v, want immediate", d)
	}
	if atomic.LoadInt64(&calls) != 1 {
		t.Errorf("upstream calls = %d, want 1", atomic.LoadInt64(&calls))
	}

	rules, _ := st.ListRules()
	rules[0].SSEReplay = "interval"
	if err := st.UpdateRule(&rules[0]); err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	w3 := do(h, httptest.NewRequest("GET", "http://x/api/sse", nil))
	elapsed := time.Since(start)
	if w3.Header().Get("X-Cache") != "HIT" || w3.Body.String() != w1.Body.String() {
		t.Fatalf("interval replay = %q %q", w3.Header().Get("X-Cache"), w3.Body.String())
	}
	if elapsed < 80*time.Millisecond {
		t.Errorf("interval replay took %v, expected to honor recorded gaps", elapsed)
	}
	if atomic.LoadInt64(&calls) != 1 {
		t.Errorf("upstream calls after replay = %d, want 1", atomic.LoadInt64(&calls))
	}
}

// TestProxySSEEditedReplay 手工编辑缓存后，命中回放应使用编辑后的内容且不再回源。
func TestProxySSEEditedReplay(t *testing.T) {
	h, st, _ := newTestHandler(t)
	var calls int64
	h.Client = sseClient(&calls, 5*time.Millisecond)
	if err := st.CreateRule(&store.Rule{
		Name: "sseedit", Enabled: true, Methods: []string{"GET"},
		LocalPath: "/api/sse-edit", TargetURL: "http://up/sse", CacheEnabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	w1 := do(h, httptest.NewRequest("GET", "http://x/api/sse-edit", nil))
	key := w1.Header().Get("X-Cache-Key")
	if key == "" {
		t.Fatalf("missing cache key: %d %s", w1.Code, w1.Body.String())
	}
	edited := "event: edited\ndata: X\n\ndata: Y\n\n"
	if err := st.UpdateEntrySSE(key, []byte(edited), []int64{0, 0}); err != nil {
		t.Fatal(err)
	}
	w2 := do(h, httptest.NewRequest("GET", "http://x/api/sse-edit", nil))
	if w2.Header().Get("X-Cache") != "HIT" || w2.Header().Get("X-SSE-Cache") != "REPLAY" {
		t.Fatalf("edited replay = %q %q", w2.Header().Get("X-Cache"), w2.Header().Get("X-SSE-Cache"))
	}
	if w2.Body.String() != edited {
		t.Errorf("replay body = %q, want %q", w2.Body.String(), edited)
	}
	if atomic.LoadInt64(&calls) != 1 {
		t.Errorf("upstream calls = %d, want 1", atomic.LoadInt64(&calls))
	}
}

// failWriter 模拟提前断开的客户端。
type failWriter struct {
	header    http.Header
	code      int
	writes    int
	failAfter int
}

func (f *failWriter) Header() http.Header  { return f.header }
func (f *failWriter) WriteHeader(code int) { f.code = code }
func (f *failWriter) Write(b []byte) (int, error) {
	f.writes++
	if f.writes > f.failAfter {
		return 0, errors.New("client gone")
	}
	return len(b), nil
}

func TestProxySSEContinuesRecordingAfterClientGone(t *testing.T) {
	h, st, _ := newTestHandler(t)
	var calls int64
	h.Client = sseClient(&calls, 10*time.Millisecond)
	if err := st.CreateRule(&store.Rule{
		Name: "sseh", Enabled: true, Methods: []string{"GET"},
		LocalPath: "/api/sseh", TargetURL: "http://up/sseh", CacheEnabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	w := &failWriter{header: http.Header{}, failAfter: 1}
	h.ServeHTTP(w, httptest.NewRequest("GET", "http://x/api/sseh", nil))
	if w.writes < 2 {
		t.Fatalf("expected client to receive then reject a block, writes=%d", w.writes)
	}
	_, total, _ := st.ListEntries("", "", 10, 0)
	if total != 1 {
		t.Fatalf("complete recording should be cached after client left, entries=%d", total)
	}
	e, err := st.GetEntry(w.Header().Get("X-Cache-Key"))
	if err != nil {
		t.Fatal(err)
	}
	if string(e.Body) != sseEvent1+sseEvent2 {
		t.Errorf("cached body = %q", e.Body)
	}
}

func TestProxySSEUpstreamErrorNotCached(t *testing.T) {
	h, st, _ := newTestHandler(t)
	h.Client = &http.Client{
		Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			pr, pw := io.Pipe()
			go func() {
				_, _ = io.WriteString(pw, sseEvent1)
				time.Sleep(10 * time.Millisecond)
				_ = pw.CloseWithError(errors.New("upstream broke"))
			}()
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       pr,
			}, nil
		}),
	}
	if err := st.CreateRule(&store.Rule{
		Name: "ssebroken", Enabled: true, Methods: []string{"GET"},
		LocalPath: "/api/ssebroken", TargetURL: "http://up/ssebroken", CacheEnabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	do(h, httptest.NewRequest("GET", "http://x/api/ssebroken", nil))
	if _, total, _ := st.ListEntries("", "", 10, 0); total != 0 {
		t.Errorf("incomplete SSE must not be cached, entries=%d", total)
	}
}

func TestProxyFallbackOnUpstreamError(t *testing.T) {
	h, st, _ := newTestHandler(t)
	h.Client = &http.Client{
		Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			return nil, errors.New("connection refused")
		}),
		CheckRedirect: h.Client.CheckRedirect,
	}
	err := st.CreateRule(&store.Rule{
		Name: "fb", Enabled: true, Methods: []string{"GET"},
		LocalPath: "/api/fb", TargetURL: "http://up/fb", CacheEnabled: true,
		Fallback: &store.FallbackResponse{
			Enabled: true, Status: 418, ContentType: "application/json",
			Headers: map[string]string{"X-Fallback": "yes"}, Body: `{"error":"down"}`,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	w := do(h, httptest.NewRequest("GET", "http://x/api/fb", nil))
	if w.Code != 418 || w.Header().Get("X-Cache") != "FALLBACK" {
		t.Fatalf("fallback = %d %q %s", w.Code, w.Header().Get("X-Cache"), w.Body.String())
	}
	if w.Header().Get("X-Fallback") != "yes" || w.Body.String() != `{"error":"down"}` {
		t.Errorf("fallback body/header = %q %s", w.Header().Get("X-Fallback"), w.Body.String())
	}
	logs, _, _, _ := st.ListLogs(5, 0, store.LogFilter{})
	if len(logs) != 1 || logs[0].Cache != "FALLBACK" {
		t.Errorf("logs = %+v", logs)
	}
}
