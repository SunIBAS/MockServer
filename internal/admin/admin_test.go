package admin

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"net/url"
	"testing/fstest"

	"mock_server/internal/rule"
	"mock_server/internal/store"
)

func newTestServer(t *testing.T) (http.Handler, *store.Store, *store.Group) {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/a.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	g := &store.Group{Name: "test", Slug: "test"}
	if err := st.CreateGroup(g); err != nil {
		t.Fatal(err)
	}
	return New(st, nil), st, g
}

func call(h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestRulesAPI(t *testing.T) {
	h, _, g := newTestServer(t)

	// 新建
	w := call(h, "POST", "/admin/api/rules", map[string]any{
		"name": "demo", "methods": []string{"get"}, "group_id": g.ID,
		"local_path": "/api/3000/{a}/{b}/{c}",
		"target_url": "http://localhost:3000/{a}/{b}/{c}?name=1234",
	})
	if w.Code != 201 {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	var created store.Rule
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	if created.Methods[0] != "GET" || created.ID == "" {
		t.Errorf("created = %+v", created)
	}

	// 非法规则被拒
	w = call(h, "POST", "/admin/api/rules", map[string]any{
		"name": "bad", "group_id": g.ID, "local_path": "/x/{a}", "target_url": "http://h/{b}",
	})
	if w.Code != 400 {
		t.Errorf("bad rule should 400, got %d", w.Code)
	}

	// 列表 / 更新 / 删除
	w = call(h, "GET", "/admin/api/rules", nil)
	if !strings.Contains(w.Body.String(), `"name":"demo"`) {
		t.Errorf("list = %s", w.Body.String())
	}
	w = call(h, "PUT", "/admin/api/rules/"+created.ID, map[string]any{
		"name": "demo2", "local_path": created.LocalPath, "target_url": created.TargetURL,
		"methods": []string{"POST"}, "cache_ttl": 30,
	})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"demo2"`) {
		t.Errorf("update = %d %s", w.Code, w.Body.String())
	}
	w = call(h, "DELETE", "/admin/api/rules/"+created.ID, nil)
	if w.Code != 200 {
		t.Errorf("delete = %d", w.Code)
	}
	w = call(h, "DELETE", "/admin/api/rules/none", nil)
	if w.Code != 404 {
		t.Errorf("delete missing = %d", w.Code)
	}
}

func TestCreateRuleCacheDefaults(t *testing.T) {
	h, _, g := newTestServer(t)
	base := func(extra map[string]any) map[string]any {
		p := map[string]any{
			"name": "cache-default", "methods": []string{"GET"}, "group_id": g.ID,
			"local_path": "/api/cache", "target_url": "http://up/cache",
		}
		for k, v := range extra {
			p[k] = v
		}
		return p
	}

	w := call(h, "POST", "/admin/api/rules", base(nil))
	if w.Code != 201 {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	var created store.Rule
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	if !created.CacheEnabled || created.CacheTTL != 0 {
		t.Errorf("默认应开启缓存且 TTL=0, got enabled=%v ttl=%d", created.CacheEnabled, created.CacheTTL)
	}

	w = call(h, "POST", "/admin/api/rules", base(map[string]any{"cache_enabled": false, "cache_ttl": 30}))
	if w.Code != 201 {
		t.Fatalf("create off = %d %s", w.Code, w.Body.String())
	}
	var off store.Rule
	_ = json.Unmarshal(w.Body.Bytes(), &off)
	if off.CacheEnabled || off.CacheTTL != 30 {
		t.Errorf("显式关闭缓存应保留, got enabled=%v ttl=%d", off.CacheEnabled, off.CacheTTL)
	}
}

func TestValidateAPI(t *testing.T) {
	h, _, g := newTestServer(t)
	w := call(h, "POST", "/admin/api/rules/validate", map[string]any{
		"name": "v", "group_id": g.ID, "local_path": "/api/3000/{a}/{b}/{c}",
		"target_url": "http://localhost:3000/{a}/{b}/{c}?name=1234",
	})
	var resp map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["valid"] != true {
		t.Errorf("validate = %s", w.Body.String())
	}
	if resp["example"] != "http://localhost:3000/a/b/c?name=1234" {
		t.Errorf("example = %v", resp["example"])
	}
}

func TestV2RulesAPI(t *testing.T) {
	h, _, g := newTestServer(t)
	payload := map[string]any{
		"name": "v2", "enabled": true, "group_id": g.ID,
		"mock": map[string]any{
			"method": "GET", "path": "/api/${id}",
			"query": []map[string]any{{"name": "q", "value": "${q}"}},
			"body":  map[string]any{"mode": "none"},
		},
		"upstream": map[string]any{
			"method": "POST", "base_url": "http://up", "path": "/v1",
			"query": []map[string]any{{"name": "id", "value": "${id}"}},
			"body":  map[string]any{"mode": "json", "template": `{"q":"${q}"}`},
		},
		"examples": map[string]string{"id": "42", "q": "hello"},
	}
	w := call(h, "POST", "/admin/api/rules", payload)
	if w.Code != 201 {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	var created store.Rule
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.SpecVersion != 2 || created.Mock == nil || created.Upstream == nil {
		t.Fatalf("created = %+v", created)
	}
	if created.Methods[0] != "GET" || created.LocalPath != "/api/{id}" {
		t.Errorf("compat fields = %+v", created)
	}

	w = call(h, "GET", "/admin/api/rules", nil)
	if !strings.Contains(w.Body.String(), `"mock"`) || !strings.Contains(w.Body.String(), `"upstream"`) {
		t.Errorf("list = %s", w.Body.String())
	}

	w = call(h, "POST", "/admin/api/rules/validate", payload)
	var report map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &report)
	if report["valid"] != true {
		t.Errorf("validate = %s", w.Body.String())
	}
	vars, _ := report["variables"].([]any)
	if len(vars) != 2 {
		t.Errorf("variables = %v", report["variables"])
	}
	if report["sample"] == nil || report["upstream"] == nil {
		t.Errorf("preview missing: %s", w.Body.String())
	}
}

func TestGroupsAPI(t *testing.T) {
	h, st, existing := newTestServer(t)

	w := call(h, "POST", "/admin/api/groups", map[string]any{"name": "dup", "slug": existing.Slug})
	if w.Code != 400 {
		t.Errorf("duplicate slug = %d %s", w.Code, w.Body.String())
	}
	w = call(h, "POST", "/admin/api/groups", map[string]any{"name": "bad", "slug": "Bad Slug"})
	if w.Code != 400 {
		t.Errorf("invalid slug = %d %s", w.Code, w.Body.String())
	}

	w = call(h, "POST", "/admin/api/groups", map[string]any{"name": "重庆", "slug": "chongqing", "description": "验证"})
	if w.Code != 201 {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	var created store.Group
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || created.Slug != "chongqing" {
		t.Fatalf("created = %+v", created)
	}

	w = call(h, "GET", "/admin/api/groups", nil)
	if !strings.Contains(w.Body.String(), `"slug":"chongqing"`) {
		t.Errorf("list = %s", w.Body.String())
	}

	w = call(h, "PUT", "/admin/api/groups/"+created.ID, map[string]any{"name": "重庆2", "slug": "chongqing", "description": "d2"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "重庆2") {
		t.Errorf("update = %d %s", w.Code, w.Body.String())
	}

	rule := &store.Rule{Name: "r", GroupID: created.ID, LocalPath: "/x", TargetURL: "http://h/x"}
	if err := st.CreateRule(rule); err != nil {
		t.Fatal(err)
	}
	w = call(h, "DELETE", "/admin/api/groups/"+created.ID, nil)
	if w.Code != 409 {
		t.Errorf("delete non-empty = %d %s", w.Code, w.Body.String())
	}
	if err := st.DeleteRule(rule.ID); err != nil {
		t.Fatal(err)
	}
	w = call(h, "DELETE", "/admin/api/groups/"+created.ID, nil)
	if w.Code != 200 {
		t.Errorf("delete = %d %s", w.Code, w.Body.String())
	}
	w = call(h, "DELETE", "/admin/api/groups/none", nil)
	if w.Code != 404 {
		t.Errorf("delete missing = %d", w.Code)
	}
}

func TestLogsAPI(t *testing.T) {
	h, st, _ := newTestServer(t)
	for i := 0; i < 25; i++ {
		cache := "HIT"
		if i%5 == 0 {
			cache = "FALLBACK"
		}
		st.AddLog(&store.LogEntry{Method: "GET", Path: "/x", Cache: cache, Status: 200})
	}

	w := call(h, "GET", "/admin/api/logs?limit=20&offset=0", nil)
	var page struct {
		Total  int64            `json:"total"`
		Items  []store.LogEntry `json:"items"`
		Counts store.LogCounts  `json:"counts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatalf("logs not json: %v %s", err, w.Body.String())
	}
	if page.Total != 25 || len(page.Items) != 20 || page.Counts.Fallback != 5 {
		t.Errorf("page = total %d items %d fallback %d", page.Total, len(page.Items), page.Counts.Fallback)
	}

	w = call(h, "GET", "/admin/api/logs?limit=20&offset=20", nil)
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 5 {
		t.Errorf("second page items = %d", len(page.Items))
	}

	w = call(h, "GET", "/admin/api/logs?limit=20&cache=FALLBACK", nil)
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 5 || len(page.Items) != 5 {
		t.Errorf("filtered = total %d items %d", page.Total, len(page.Items))
	}
}

func TestEntrySSEEditAPI(t *testing.T) {
	h, st, _ := newTestServer(t)
	_ = st.PutEntry(&store.PutEntry{
		KeyHash: "sse1", Method: "GET", Status: 200,
		ContentType: "text/event-stream; charset=utf-8",
		RespHeaders: map[string][]string{"Content-Type": {"text/event-stream; charset=utf-8"}},
		Body:        []byte("event: tick\ndata: 1\n\nevent: tick\ndata: 2\n\n"),
		SSEDelays:   []int64{0, 100},
	})
	_ = st.PutEntry(&store.PutEntry{
		KeyHash: "json1", Method: "GET", Status: 200,
		ContentType: "application/json", Body: []byte(`{"ok":1}`),
	})

	// 非 SSE 条目拒绝按事件编辑
	w := call(h, "PUT", "/admin/api/entries/json1/sse", map[string]any{
		"blocks": []string{"data: x"},
	})
	if w.Code != 400 {
		t.Fatalf("non-sse edit = %d %s", w.Code, w.Body.String())
	}

	// 修改 + 插入 + 调整间隔；delays 不足时补 0
	w = call(h, "PUT", "/admin/api/entries/sse1/sse", map[string]any{
		"blocks": []string{"event: tick\ndata: 1", "data: inserted", "event: tick\ndata: 3"},
		"delays": []int64{0, 250},
	})
	if w.Code != 200 {
		t.Fatalf("edit sse = %d %s", w.Code, w.Body.String())
	}
	var detail map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	wantBody := "event: tick\ndata: 1\n\ndata: inserted\n\nevent: tick\ndata: 3\n\n"
	if detail["body"] != wantBody {
		t.Errorf("detail body = %q", detail["body"])
	}
	if detail["body_size"] != float64(len(wantBody)) {
		t.Errorf("body_size = %v", detail["body_size"])
	}
	e, err := st.GetEntry("sse1")
	if err != nil {
		t.Fatal(err)
	}
	if string(e.Body) != wantBody {
		t.Errorf("stored body = %q", e.Body)
	}
	wantDelays := []int64{0, 250, 0}
	if len(e.SSEDelays) != 3 || e.SSEDelays[0] != 0 || e.SSEDelays[1] != 250 || e.SSEDelays[2] != 0 {
		t.Errorf("delays = %v, want %v", e.SSEDelays, wantDelays)
	}

	// 空事件块拒绝
	w = call(h, "PUT", "/admin/api/entries/sse1/sse", map[string]any{
		"blocks": []string{"data: a", "   "},
	})
	if w.Code != 400 {
		t.Errorf("empty block = %d %s", w.Code, w.Body.String())
	}

	// 不存在
	w = call(h, "PUT", "/admin/api/entries/nope/sse", map[string]any{
		"blocks": []string{"data: a"},
	})
	if w.Code != 404 {
		t.Errorf("missing = %d", w.Code)
	}
}

func TestEntryVariantsAPI(t *testing.T) {
	h, st, _ := newTestServer(t)
	_ = st.PutEntry(&store.PutEntry{
		KeyHash: "v1", Method: "GET", Status: 200,
		ContentType: "application/json",
		RespHeaders: map[string][]string{"Content-Type": {"application/json"}, "X-Origin": {"up"}},
		Body:        []byte(`{"v":1}`),
	})

	// 直接修改源本：状态码、文本体、Content-Type 同步进响应头
	w := call(h, "PUT", "/admin/api/entries/v1", map[string]any{
		"status": 201, "content_type": "text/plain", "body": `{"v":2}`,
	})
	if w.Code != 200 {
		t.Fatalf("edit original = %d %s", w.Code, w.Body.String())
	}
	var detail map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &detail)
	if detail["status"] != float64(201) || detail["body"] != `{"v":2}` {
		t.Errorf("original detail = %v", detail)
	}
	e, err := st.GetEntry("v1")
	if err != nil {
		t.Fatal(err)
	}
	if string(e.Body) != `{"v":2}` || e.ContentType != "text/plain" ||
		e.RespHeaders["Content-Type"][0] != "text/plain" || e.RespHeaders["X-Origin"][0] != "up" {
		t.Errorf("stored original = %+v", e)
	}

	// 创建副本：默认不生效，优先级低于源本
	w = call(h, "POST", "/admin/api/entries/v1/variants", map[string]any{"name": "错误重现"})
	if w.Code != 201 {
		t.Fatalf("create variant = %d %s", w.Code, w.Body.String())
	}
	var created map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	vid, _ := created["id"].(string)
	if vid == "" || created["name"] != "错误重现" {
		t.Fatalf("created = %v", created)
	}

	w = call(h, "GET", "/admin/api/entries/v1/variants", nil)
	var list struct {
		ActiveID string           `json:"active_id"`
		Original map[string]any   `json:"original"`
		Items    []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.ActiveID != "original" || len(list.Items) != 1 || list.Items[0]["active"] != false {
		t.Errorf("initial versions = %s", w.Body.String())
	}

	// 编辑副本
	w = call(h, "PUT", "/admin/api/entries/v1/variants/"+vid, map[string]any{
		"status": 500, "body": `{"err":true}`,
	})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":500`) {
		t.Fatalf("edit variant = %d %s", w.Code, w.Body.String())
	}

	// 排序：副本置顶后立即成为回放版本
	w = call(h, "POST", "/admin/api/entries/v1/variants/reorder", map[string]any{
		"ids": []string{vid, "original"},
	})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"active_id":"`+vid+`"`) {
		t.Fatalf("reorder = %d %s", w.Code, w.Body.String())
	}
	active, err := st.GetActiveEntry("v1")
	if err != nil {
		t.Fatal(err)
	}
	if active.VariantID != vid || active.Status != 500 || string(active.Body) != `{"err":true}` {
		t.Errorf("active = %+v", active)
	}

	// 二进制整体替换
	raw := []byte{0x00, 0x01, 0xff, 0xfe}
	w = call(h, "PUT", "/admin/api/entries/v1/variants/"+vid, map[string]any{
		"content_type": "application/octet-stream",
		"body_base64":  base64.StdEncoding.EncodeToString(raw),
	})
	if w.Code != 200 {
		t.Fatalf("binary replace = %d %s", w.Code, w.Body.String())
	}
	var bin map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &bin)
	if bin["body_binary"] != true || bin["body"] != base64.StdEncoding.EncodeToString(raw) ||
		bin["body_size"] != float64(len(raw)) || bin["content_type"] != "application/octet-stream" {
		t.Errorf("binary detail = %v", bin)
	}

	// 从副本复制：继承内容，但不继承名称
	w = call(h, "POST", "/admin/api/entries/v1/variants", map[string]any{"from": vid})
	if w.Code != 201 {
		t.Fatalf("copy from variant = %d %s", w.Code, w.Body.String())
	}
	var second map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &second)
	if second["name"] != "副本 2" || second["content_type"] != "application/octet-stream" {
		t.Errorf("second = %v", second)
	}

	// 排序必须覆盖全部版本
	w = call(h, "POST", "/admin/api/entries/v1/variants/reorder", map[string]any{"ids": []string{vid}})
	if w.Code != 400 {
		t.Errorf("incomplete reorder = %d %s", w.Code, w.Body.String())
	}

	// 删除副本后回到源本
	w = call(h, "DELETE", "/admin/api/entries/v1/variants/"+vid, nil)
	if w.Code != 200 {
		t.Fatalf("delete variant = %d %s", w.Code, w.Body.String())
	}
	active, err = st.GetActiveEntry("v1")
	if err != nil {
		t.Fatal(err)
	}
	if active.VariantID != "" || string(active.Body) != `{"v":2}` {
		t.Errorf("after delete active = %+v", active)
	}
}

func TestEntriesAndStatsAPI(t *testing.T) {
	h, st, _ := newTestServer(t)
	_ = st.CreateRule(&store.Rule{Name: "r", Enabled: true, LocalPath: "/x", TargetURL: "http://h/x"})
	rules, _ := st.ListRules()
	_ = st.PutEntry(&store.PutEntry{
		KeyHash: "abc", RuleID: rules[0].ID, Method: "GET",
		TargetURL: "http://h/x", Status: 200, Body: []byte(`{"ok":1}`),
		RespHeaders: map[string][]string{"Content-Type": {"application/json"}},
	})

	w := call(h, "GET", "/admin/api/entries?limit=10", nil)
	if !strings.Contains(w.Body.String(), `"total":1`) {
		t.Errorf("entries = %s", w.Body.String())
	}
	w = call(h, "GET", "/admin/api/entries/abc", nil)
	var detail map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatalf("detail not json: %v", err)
	}
	if detail["body"] != `{"ok":1}` || detail["status"] != float64(200) {
		t.Errorf("detail = %s", w.Body.String())
	}
	w = call(h, "GET", "/admin/api/entries/abc/body", nil)
	if w.Body.String() != `{"ok":1}` {
		t.Errorf("raw body = %s", w.Body.String())
	}
	w = call(h, "POST", "/admin/api/flush", map[string]any{"rule_id": rules[0].ID})
	if !strings.Contains(w.Body.String(), `"deleted":1`) {
		t.Errorf("flush = %s", w.Body.String())
	}
	w = call(h, "GET", "/admin/api/stats", nil)
	if !strings.Contains(w.Body.String(), `"entries":0`) {
		t.Errorf("stats = %s", w.Body.String())
	}
	w = call(h, "GET", "/admin/api/logs?limit=5", nil)
	if w.Code != 200 {
		t.Errorf("logs = %d", w.Code)
	}
	w = call(h, "DELETE", "/admin/api/logs", nil)
	if w.Code != 200 {
		t.Errorf("clear logs = %d", w.Code)
	}
}

func TestDuplicateRuleAPI(t *testing.T) {
	h, _, g := newTestServer(t)
	w := call(h, "POST", "/admin/api/rules", map[string]any{
		"name": "源规则", "methods": []string{"GET"}, "group_id": g.ID,
		"local_path": "/api/x/{id}", "target_url": "http://up/x/{id}",
		"cache_enabled": true, "cache_ttl": 0,
	})
	if w.Code != 201 {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	var src store.Rule
	_ = json.Unmarshal(w.Body.Bytes(), &src)

	w = call(h, "POST", "/admin/api/rules/"+src.ID+"/duplicate", nil)
	if w.Code != 201 {
		t.Fatalf("duplicate = %d %s", w.Code, w.Body.String())
	}
	var cp store.Rule
	_ = json.Unmarshal(w.Body.Bytes(), &cp)
	if cp.ID == "" || cp.ID == src.ID {
		t.Errorf("副本 ID 应重新生成, src=%s cp=%s", src.ID, cp.ID)
	}
	if cp.Name != "源规则 副本" {
		t.Errorf("默认名称 = %q", cp.Name)
	}
	if cp.GroupID != src.GroupID || cp.LocalPath != src.LocalPath || cp.TargetURL != src.TargetURL {
		t.Errorf("副本应保留原配置: %+v", cp)
	}
	if !cp.CacheEnabled || cp.CacheTTL != 0 || cp.Builtin {
		t.Errorf("副本缓存配置/内置标记不符: %+v", cp)
	}

	w = call(h, "POST", "/admin/api/rules/"+src.ID+"/duplicate", map[string]any{"name": "  自定义副本  "})
	if w.Code != 201 {
		t.Fatalf("duplicate named = %d %s", w.Code, w.Body.String())
	}
	var named store.Rule
	_ = json.Unmarshal(w.Body.Bytes(), &named)
	if named.Name != "自定义副本" {
		t.Errorf("自定义名称 = %q", named.Name)
	}

	w = call(h, "POST", "/admin/api/rules/"+src.ID+"/duplicate", map[string]any{
		"name": "改地址副本", "upstream_url": "https://up2.example.com/v2/x/{id}?token=abc&page=2",
	})
	if w.Code != 201 {
		t.Fatalf("duplicate retargeted = %d %s", w.Code, w.Body.String())
	}
	var retargeted store.Rule
	_ = json.Unmarshal(w.Body.Bytes(), &retargeted)
	if retargeted.LocalPath != src.LocalPath {
		t.Errorf("副本匹配路径应保持不变: %q", retargeted.LocalPath)
	}
	if retargeted.TargetURL != "https://up2.example.com/v2/x/{id}?page=2&token=abc" {
		t.Errorf("副本目标地址 = %q", retargeted.TargetURL)
	}
	if retargeted.Upstream == nil || retargeted.Upstream.BaseURL != "https://up2.example.com" ||
		retargeted.Upstream.Path != "/v2/x/${id}" || len(retargeted.Upstream.Query) != 2 {
		t.Errorf("副本上游配置 = %+v", retargeted.Upstream)
	}

	w = call(h, "POST", "/admin/api/rules/"+src.ID+"/duplicate", map[string]any{
		"name": "同址副本", "upstream_url": "http://up/x/${id}",
	})
	if w.Code != 400 || !strings.Contains(w.Body.String(), "不能与源规则相同") {
		t.Errorf("duplicate same url = %d %s", w.Code, w.Body.String())
	}

	w = call(h, "POST", "/admin/api/rules/"+src.ID+"/duplicate", map[string]any{
		"name": "非法地址副本", "upstream_url": "ftp://up/x",
	})
	if w.Code != 400 || !strings.Contains(w.Body.String(), "只支持 http 或 https") {
		t.Errorf("duplicate invalid url = %d %s", w.Code, w.Body.String())
	}

	w = call(h, "POST", "/admin/api/rules/none/duplicate", nil)
	if w.Code != 404 {
		t.Errorf("duplicate missing = %d", w.Code)
	}

	w = call(h, "GET", "/admin/api/rules", nil)
	list := w.Body.String()
	if !strings.Contains(list, `"name":"源规则 副本"`) || !strings.Contains(list, `"name":"自定义副本"`) {
		t.Errorf("列表应包含源规则与两条副本: %s", list)
	}
}

func TestCopyEntryAPI(t *testing.T) {
	h, st, g := newTestServer(t)
	w := call(h, "POST", "/admin/api/rules", map[string]any{
		"name": "copy-demo", "group_id": g.ID, "enabled": true, "mode": "normal",
		"cache_enabled": true, "cache_ttl": 0,
		"mock": map[string]any{
			"method": "GET", "path": "/api/user/${id}",
			"query": []map[string]any{{"name": "v", "value": "${v}"}},
		},
		"upstream": map[string]any{
			"method": "GET", "base_url": "http://up", "path": "/user/${id}",
			"query": []map[string]any{{"name": "v", "value": "${v}"}},
		},
	})
	if w.Code != 201 {
		t.Fatalf("create rule = %d %s", w.Code, w.Body.String())
	}
	var ru store.Rule
	_ = json.Unmarshal(w.Body.Bytes(), &ru)

	b := rule.NewBindings()
	_ = b.Set("id", "1", "string", "path")
	_ = b.Set("v", "a", "string", "query:v")
	data := &rule.RequestData{
		Method: "GET", Path: "/redirect/" + g.Slug + "/api/user/1",
		Query: url.Values{"v": {"a"}}, Headers: http.Header{},
	}
	up, err := rule.BuildUpstream(&ru, b, data)
	if err != nil {
		t.Fatal(err)
	}
	hash, display, bypass, err := rule.BuildSpecKey(&ru, b, data, up)
	if err != nil || bypass {
		t.Fatalf("key err=%v bypass=%v", err, bypass)
	}
	if err := st.PutEntry(&store.PutEntry{
		KeyHash: hash, RuleID: ru.ID, Method: "GET", KeyDisplay: display, TargetURL: up.URL,
		Status: 200, ContentType: "application/json",
		RespHeaders: map[string][]string{"Content-Type": {"application/json"}},
		Body:        []byte(`{"ok":true}`), Vars: b.Snapshot(),
	}); err != nil {
		t.Fatal(err)
	}

	// 未修改变量 -> 拒绝
	w = call(h, "POST", "/admin/api/entries/"+hash+"/copy", map[string]any{"vars": map[string]string{}})
	if w.Code != 400 {
		t.Fatalf("unchanged copy = %d %s", w.Code, w.Body.String())
	}

	// 未知变量 -> 拒绝
	w = call(h, "POST", "/admin/api/entries/"+hash+"/copy", map[string]any{"vars": map[string]string{"nope": "1"}})
	if w.Code != 400 {
		t.Fatalf("unknown var = %d %s", w.Code, w.Body.String())
	}

	// 修改 id -> 生成新条目
	w = call(h, "POST", "/admin/api/entries/"+hash+"/copy", map[string]any{"vars": map[string]string{"id": "2"}})
	if w.Code != 201 {
		t.Fatalf("copy = %d %s", w.Code, w.Body.String())
	}
	var detail map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &detail)
	newHash, _ := detail["key_hash"].(string)
	if newHash == "" || newHash == hash {
		t.Fatalf("新 key 异常: %s", w.Body.String())
	}
	if detail["body"] != `{"ok":true}` || detail["target_url"] != "http://up/user/2?v=a" {
		t.Errorf("副本内容/目标地址不符: %s", w.Body.String())
	}
	vars, _ := detail["vars"].(map[string]any)
	if vars["id"] != "2" || vars["v"] != "a" {
		t.Errorf("副本变量 = %v", detail["vars"])
	}
	if _, err := st.GetEntry(newHash); err != nil {
		t.Errorf("副本未落库: %v", err)
	}

	// 同一组变量再次复制 -> 冲突
	w = call(h, "POST", "/admin/api/entries/"+hash+"/copy", map[string]any{"vars": map[string]string{"id": "2"}})
	if w.Code != http.StatusConflict {
		t.Errorf("duplicate key = %d %s", w.Code, w.Body.String())
	}

	// 原缓存保持不变
	src, err := st.GetEntry(hash)
	if err != nil || string(src.Body) != `{"ok":true}` || src.Vars["id"] != "1" {
		t.Errorf("原缓存被修改: %+v err=%v", src, err)
	}
}

func TestStaticServesFilesWithoutDirectoryListing(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/s.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := New(st, fstest.MapFS{
		"index.html": {Data: []byte("<html>admin</html>")},
		"js/main.js": {Data: []byte("console.log(1)")},
	})

	w := call(h, "GET", "/admin/", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "admin") {
		t.Errorf("index = %d %q", w.Code, w.Body.String())
	}
	w = call(h, "GET", "/admin/js/main.js", nil)
	if w.Code != 200 || w.Body.String() != "console.log(1)" {
		t.Errorf("asset = %d %q", w.Code, w.Body.String())
	}
	if w = call(h, "GET", "/admin/js/", nil); w.Code != http.StatusNotFound {
		t.Errorf("directory listing should 404, got %d", w.Code)
	}
	if w = call(h, "GET", "/admin/missing.txt", nil); w.Code != http.StatusNotFound {
		t.Errorf("missing file should 404, got %d", w.Code)
	}
}
