package proxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"mock_server/internal/rule"
	"mock_server/internal/store"
)

func TestMockMode_DynamicPersistAndScenarios(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	g := &store.Group{Name: "CMS", Slug: "cms"}
	if err := st.CreateGroup(g); err != nil {
		t.Fatalf("create group: %v", err)
	}

	// 1. 不落盘（cache_enabled=false）：每次实时生成
	ruDynamic := &store.Rule{
		Name:         "用户列表",
		GroupID:      g.ID,
		GroupSlug:    g.Slug,
		Enabled:      true,
		Mode:         store.ModeMock,
		CacheEnabled: false,
		Mock:         &store.RequestSpec{Method: "GET", Path: "/api/users/${dept}"},
		MockResp: &store.MockResponse{
			Status: 200,
			Template: json.RawMessage(`{
				"dept": "${dept}",
				"page": "${int:page|1}",
				"req_id": "@uuid",
				"list|3": [{"id|+1": 1, "name": "@cname"}]
			}`),
			Scenarios: []store.MockScenario{
				{
					ID:       "empty",
					Name:     "空列表",
					Status:   200,
					Template: json.RawMessage(`{"dept":"${dept}","list":[]}`),
				},
				{
					ID:       "unauth",
					Name:     "未登录",
					Status:   401,
					Template: json.RawMessage(`{"error":"unauthorized"}`),
				},
			},
		},
	}
	if err := rule.ValidateRule(ruDynamic); err != nil {
		t.Fatalf("validate mock rule: %v", err)
	}
	if err := st.CreateRule(ruDynamic); err != nil {
		t.Fatalf("create rule: %v", err)
	}

	h := New(st, Options{})

	call := func(target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	r1 := call("/redirect/cms/api/users/eng?page=2")
	if r1.Code != 200 || r1.Header().Get("X-Cache") != "MOCK" {
		t.Fatalf("unexpected r1: status=%d cache=%s body=%s", r1.Code, r1.Header().Get("X-Cache"), r1.Body.String())
	}
	var p1, p2 struct {
		Dept  string `json:"dept"`
		Page  int    `json:"page"`
		ReqID string `json:"req_id"`
		List  []any  `json:"list"`
	}
	if err := json.Unmarshal(r1.Body.Bytes(), &p1); err != nil {
		t.Fatalf("unmarshal r1: %v", err)
	}
	if p1.Dept != "eng" || p1.Page != 2 || len(p1.List) != 3 || p1.ReqID == "" {
		t.Fatalf("unexpected payload p1: %+v", p1)
	}
	r2 := call("/redirect/cms/api/users/eng?page=2")
	_ = json.Unmarshal(r2.Body.Bytes(), &p2)
	if p2.ReqID == p1.ReqID {
		t.Fatalf("expected non-persisted mock to regenerate uuid on each call")
	}

	// 2. 开启落盘（cache_enabled=true）：首次 MOCK 写入缓存，第二次 HIT 返回一致数据
	ruDynamic.CacheEnabled = true
	if err := st.UpdateRule(ruDynamic); err != nil {
		t.Fatalf("update rule enable cache: %v", err)
	}
	r3 := call("/redirect/cms/api/users/eng?page=2")
	if r3.Header().Get("X-Cache") != "MOCK" {
		t.Fatalf("first persisted call want X-Cache=MOCK, got %s", r3.Header().Get("X-Cache"))
	}
	r4 := call("/redirect/cms/api/users/eng?page=2")
	if r4.Header().Get("X-Cache") != "HIT" {
		t.Fatalf("second persisted call want X-Cache=HIT, got %s", r4.Header().Get("X-Cache"))
	}
	if r3.Body.String() != r4.Body.String() {
		t.Fatalf("expected persisted mock to return identical cached body")
	}

	// 3. 切换异常场景：返回 401 且带 X-Mock-Scenario 头，不会误命中默认场景缓存
	ruDynamic.MockResp.ActiveScenario = "unauth"
	if err := st.UpdateRule(ruDynamic); err != nil {
		t.Fatalf("update scenario: %v", err)
	}
	r5 := call("/redirect/cms/api/users/eng?page=2")
	if r5.Code != 401 || r5.Header().Get("X-Mock-Scenario") != "unauth" {
		t.Fatalf("scenario switch failed: status=%d header=%s body=%s", r5.Code, r5.Header().Get("X-Mock-Scenario"), r5.Body.String())
	}
}
