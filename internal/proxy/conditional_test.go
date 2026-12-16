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

func TestMockMode_ConditionalScenariosEndToEnd(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	g := &store.Group{Name: "CMS", Slug: "cms"}
	if err := st.CreateGroup(g); err != nil {
		t.Fatalf("create group: %v", err)
	}
	ru := &store.Rule{
		Name:      "统计数据",
		GroupID:   g.ID,
		GroupSlug: g.Slug,
		Enabled:   true,
		Mode:      store.ModeMock,
		Mock:      &store.RequestSpec{Method: "GET", Path: "/api/stats"},
		MockResp: &store.MockResponse{
			Status:   200,
			Template: json.RawMessage(`{"range":7}`),
			Scenarios: []store.MockScenario{
				{ID: "unauth", Name: "未登录", Status: 401, Template: json.RawMessage(`{"error":"unauthorized"}`)},
				{ID: "range-default", Name: "默认30天", Status: 200, Template: json.RawMessage(`{"range":30}`)},
				{ID: "bad-range", Name: "非法范围", Status: 400, Template: json.RawMessage(`{"error":"invalid range"}`)},
			},
			ConditionalScenarios: []store.ConditionalScenario{
				{Scenario: "unauth", When: store.ScenarioCondition{Source: "header", Name: "Authorization", Op: "missing"}},
				{Scenario: "bad-range", When: store.ScenarioCondition{Source: "query", Name: "range", Op: "invalid", Format: "int"}},
				{Scenario: "range-default", When: store.ScenarioCondition{Source: "query", Name: "range", Op: "missing"}},
			},
		},
	}
	if err := rule.ValidateRule(ru); err != nil {
		t.Fatalf("validate rule: %v", err)
	}
	if err := st.CreateRule(ru); err != nil {
		t.Fatalf("create rule: %v", err)
	}
	h := New(st, Options{})
	call := func(target string, auth bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/redirect/cms"+target, nil)
		if auth {
			req.Header.Set("Authorization", "Bearer demo")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	r := call("/api/stats", false)
	if r.Code != 401 || r.Header().Get("X-Mock-Scenario") != "unauth" {
		t.Fatalf("missing auth: code=%d scenario=%q body=%s", r.Code, r.Header().Get("X-Mock-Scenario"), r.Body.String())
	}
	r = call("/api/stats", true)
	if r.Code != 200 || r.Header().Get("X-Mock-Scenario") != "range-default" || r.Body.String() != `{"range":30}` {
		t.Fatalf("missing range: code=%d scenario=%q body=%s", r.Code, r.Header().Get("X-Mock-Scenario"), r.Body.String())
	}
	r = call("/api/stats?range=abc", true)
	if r.Code != 400 || r.Header().Get("X-Mock-Scenario") != "bad-range" {
		t.Fatalf("bad range: code=%d scenario=%q body=%s", r.Code, r.Header().Get("X-Mock-Scenario"), r.Body.String())
	}
	r = call("/api/stats?range=7", true)
	if r.Code != 200 || r.Header().Get("X-Mock-Scenario") != "" || r.Body.String() != `{"range":7}` {
		t.Fatalf("valid range: code=%d scenario=%q body=%s", r.Code, r.Header().Get("X-Mock-Scenario"), r.Body.String())
	}
}
