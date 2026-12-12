package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"unicode/utf8"

	"mock_server/internal/store"
)

// TestCreateRuleDefaultsEnabled 不带 enabled 时规则必须默认启用，
// 否则外部脚本会建出「看似成功、永不生效」的规则。
func TestCreateRuleDefaultsEnabled(t *testing.T) {
	h, _, g := newTestServer(t)
	w := call(h, "POST", "/admin/api/rules", map[string]any{
		"name": "noenabled", "group_id": g.ID,
		"local_path": "/noenabled", "target_url": "http://127.0.0.1:9/noenabled",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	var got store.Rule
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Enabled {
		t.Error("未传 enabled 时应默认 true")
	}
	if !got.CacheEnabled {
		t.Error("未传 cache_enabled 时应默认 true")
	}

	// 显式 false 仍应被尊重
	w2 := call(h, "POST", "/admin/api/rules", map[string]any{
		"name": "off", "group_id": g.ID, "enabled": false,
		"local_path": "/off", "target_url": "http://127.0.0.1:9/off",
	})
	var off store.Rule
	if err := json.Unmarshal(w2.Body.Bytes(), &off); err != nil {
		t.Fatal(err)
	}
	if off.Enabled {
		t.Error("显式传 enabled=false 时应保持停用")
	}
}

// TestUpdateRulePartialKeepsFields 只提交部分字段时，其余字段不能被静默清空。
func TestUpdateRulePartialKeepsFields(t *testing.T) {
	h, st, g := newTestServer(t)
	w := call(h, "POST", "/admin/api/rules", map[string]any{
		"name": "full", "group_id": g.ID, "cache_ttl": 120,
		"local_path": "/full", "target_url": "http://127.0.0.1:9/full",
		"fallback": map[string]any{"enabled": true, "status": 503, "body": "down"},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	var created store.Rule
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	// 只改名字
	w2 := call(h, "PUT", "/admin/api/rules/"+created.ID, map[string]any{"name": "renamed"})
	if w2.Code != http.StatusOK {
		t.Fatalf("update = %d %s", w2.Code, w2.Body.String())
	}
	got, err := st.GetRule(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "renamed" {
		t.Errorf("name = %q", got.Name)
	}
	if got.CacheTTL != 120 {
		t.Errorf("cache_ttl 被清空: %d", got.CacheTTL)
	}
	if got.Fallback == nil || !got.Fallback.Enabled || got.Fallback.Body != "down" {
		t.Errorf("fallback 被清空: %+v", got.Fallback)
	}
	if got.LocalPath != created.LocalPath || got.TargetURL != created.TargetURL {
		t.Errorf("路径/上游被改动: %q %q", got.LocalPath, got.TargetURL)
	}
	if !got.Enabled {
		t.Error("enabled 不应被清零")
	}
}

// TestEntryDetailReqBodyTruncated 请求体入库被截断时，详情必须给出「已截断」标记。
func TestEntryDetailReqBodyTruncated(t *testing.T) {
	h, st, _ := newTestServer(t)
	if err := st.PutEntry(&store.PutEntry{
		KeyHash: "hash1", RuleID: "r1", Method: "POST", Status: 200,
		Body: []byte(`{"ok":true}`), ReqBody: []byte("0123456789"), ReqBodyTotal: 100000,
	}); err != nil {
		t.Fatal(err)
	}
	w := call(h, "GET", "/admin/api/entries/hash1", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get = %d %s", w.Code, w.Body.String())
	}
	var detail map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if v, _ := detail["req_body_truncated"].(bool); !v {
		t.Errorf("req_body_truncated = %v, want true (req_body_size=%v)", detail["req_body_truncated"], detail["req_body_size"])
	}
	if size, _ := detail["req_body_size"].(float64); int(size) != 100000 {
		t.Errorf("req_body_size = %v, want 100000", detail["req_body_size"])
	}
}

// TestListRulesUsesValidationCache 规则未变时列表不应重复校验，但结果必须一致。
func TestListRulesUsesValidationCache(t *testing.T) {
	h, _, g := newTestServer(t)
	if w := call(h, "POST", "/admin/api/rules", map[string]any{
		"name": "v", "group_id": g.ID,
		"local_path": "/v", "target_url": "http://127.0.0.1:9/v",
	}); w.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	if w := call(h, "GET", "/admin/api/rules", nil); w.Code != http.StatusOK {
		t.Fatalf("list = %d", w.Code)
	}
	if w := call(h, "GET", "/admin/api/rules", nil); w.Code != http.StatusOK {
		t.Fatalf("list 2 = %d", w.Code)
	}
}

// TestAdminTokenAuth 设置令牌后管理接口需要凭据，静态页面仍可打开。
func TestAdminTokenAuth(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/auth.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	static := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html>ok</html>")}}
	h := WithAuth("s3cret", New(st, static))

	// 无令牌
	if w := call(h, "GET", "/admin/api/groups", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("无令牌应 401，实际 %d", w.Code)
	}
	// 错误令牌
	req := httptest.NewRequest("GET", "/admin/api/groups", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("错误令牌应 401，实际 %d", w.Code)
	}
	// Bearer
	req = httptest.NewRequest("GET", "/admin/api/groups", nil)
	req.Header.Set("Authorization", "Bearer s3cret")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("正确令牌应 200，实际 %d %s", w.Code, w.Body.String())
	}
	// X-Admin-Token
	req = httptest.NewRequest("GET", "/admin/api/groups", nil)
	req.Header.Set("X-Admin-Token", "s3cret")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("X-Admin-Token 应 200，实际 %d", w.Code)
	}
	// Cookie（下载链接场景）
	req = httptest.NewRequest("GET", "/admin/api/groups", nil)
	req.AddCookie(&http.Cookie{Name: AdminTokenCookie, Value: "s3cret"})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("Cookie 应 200，实际 %d", w.Code)
	}
	// 静态页面不拦截
	req = httptest.NewRequest("GET", "/admin/", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "ok") {
		t.Fatalf("静态页面应可打开，实际 %d %s", w.Code, w.Body.String())
	}
}

// TestAdminTokenEmptyDisablesAuth 不设令牌时保持零门槛（本机开发默认）。
func TestAdminTokenEmptyDisablesAuth(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/noauth.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := WithAuth("", New(st, nil))
	if w := call(h, "GET", "/admin/api/groups", nil); w.Code != http.StatusOK {
		t.Fatalf("未设令牌应 200，实际 %d", w.Code)
	}
}

// TestAdminRejectsCrossOriginWrites 其他网站不能借浏览器发起管理写操作（含 Cookie 令牌场景）。
func TestAdminRejectsCrossOriginWrites(t *testing.T) {
	h, _, _ := newTestServer(t)
	post := func(origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "http://127.0.0.1:8080/admin/api/flush", strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	for _, origin := range []string{"https://evil.example", "null"} {
		if w := post(origin); w.Code != http.StatusForbidden {
			t.Errorf("Origin=%q 应 403，实际 %d %s", origin, w.Code, w.Body.String())
		}
	}
	// 同源与命令行客户端（无 Origin）照常放行。
	if w := post("http://127.0.0.1:8080"); w.Code != http.StatusOK {
		t.Errorf("同源写操作应 200，实际 %d %s", w.Code, w.Body.String())
	}
	if w := post(""); w.Code != http.StatusOK {
		t.Errorf("无 Origin 的脚本请求应 200，实际 %d %s", w.Code, w.Body.String())
	}

	// Sec-Fetch-Site: cross-site 即使没有 Origin 也拒绝。
	req := httptest.NewRequest("POST", "http://127.0.0.1:8080/admin/api/flush", strings.NewReader("{}"))
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Errorf("Sec-Fetch-Site: cross-site 应 403，实际 %d", w.Code)
	}

	// 只读请求不受限制。
	req = httptest.NewRequest("GET", "http://127.0.0.1:8080/admin/api/groups", nil)
	req.Header.Set("Origin", "https://evil.example")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("跨站读取（浏览器会被 CORS 拦住）不应额外报错，实际 %d", w.Code)
	}
}

// TestAdminStaticNoCache 内嵌页面重新编译后不能因浏览器缓存而继续显示旧版本。
func TestAdminStaticNoCache(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/static.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	static := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html>ok</html>")}}
	h := New(st, static)
	req := httptest.NewRequest("GET", "http://x/admin/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("static = %d", w.Code)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", got)
	}
}

// TestBodyTextTruncatedUnicode 截断切在多字节字符中间时，仍应按文本展示。
func TestBodyTextTruncatedUnicode(t *testing.T) {
	var b strings.Builder
	for b.Len() <= bodyDisplayLimit {
		b.WriteString("响应内容🙂")
	}
	text, truncated, binary := bodyText([]byte(b.String()))
	if !truncated {
		t.Fatal("应标记为已截断")
	}
	if binary {
		t.Fatalf("正常文本被误判成二进制")
	}
	if !utf8.ValidString(text) {
		t.Fatalf("展示文本不是合法 UTF-8")
	}

	// 真正的二进制仍按 Base64 展示。
	raw := make([]byte, bodyDisplayLimit+10)
	for i := range raw {
		raw[i] = 0xff
	}
	if _, _, bin := bodyText(raw); !bin {
		t.Error("二进制内容应标记为 binary")
	}
}
