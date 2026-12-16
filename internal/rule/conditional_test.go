package rule

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"mock_server/internal/store"
)

func conditionalRule() *store.Rule {
	return &store.Rule{
		Name:    "conditional",
		Mode:    store.ModeMock,
		Enabled: true,
		Mock:    &store.RequestSpec{Method: "GET", Path: "/api/stats"},
		MockResp: &store.MockResponse{
			Status:   200,
			Template: json.RawMessage(`{"range":7,"data":[]}`),
			Scenarios: []store.MockScenario{
				{ID: "unauth", Name: "未登录", Status: 401, Template: json.RawMessage(`{"error":"unauthorized"}`)},
				{ID: "range-default", Name: "默认30天", Status: 200, Template: json.RawMessage(`{"range":30,"data":[]}`)},
				{ID: "bad-range", Name: "非法范围", Status: 400, Template: json.RawMessage(`{"error":"invalid range"}`)},
			},
			ConditionalScenarios: []store.ConditionalScenario{
				{Scenario: "unauth", When: store.ScenarioCondition{Source: "header", Name: "Authorization", Op: "missing"}},
				{Scenario: "bad-range", When: store.ScenarioCondition{Source: "query", Name: "range", Op: "invalid", Format: "int"}},
				{Scenario: "range-default", When: store.ScenarioCondition{Source: "query", Name: "range", Op: "missing"}},
			},
		},
	}
}

func TestConditionalScenarioValidateAndResolve(t *testing.T) {
	ru := conditionalRule()
	if err := ValidateRule(ru); err != nil {
		t.Fatalf("validate conditional rule: %v", err)
	}
	withAuth := http.Header{"Authorization": []string{"Bearer demo"}}

	// 无 Authorization -> 401，即使 range 缺失
	sc, id := ru.MockResp.ResolveScenarioFor(url.Values{}, http.Header{})
	if id != "unauth" || sc.Status != 401 {
		t.Fatalf("missing auth want unauth/401, got id=%q status=%d", id, sc.Status)
	}
	// 有 Authorization 且缺 range -> 默认 30 天
	sc, id = ru.MockResp.ResolveScenarioFor(url.Values{}, withAuth)
	if id != "range-default" || sc.Status != 200 {
		t.Fatalf("missing range want range-default/200, got id=%q status=%d", id, sc.Status)
	}
	// range 非法 -> 400
	sc, id = ru.MockResp.ResolveScenarioFor(url.Values{"range": {"abc"}}, withAuth)
	if id != "bad-range" || sc.Status != 400 {
		t.Fatalf("invalid range want bad-range/400, got id=%q status=%d", id, sc.Status)
	}
	// range 合法 -> 默认响应
	_, id = ru.MockResp.ResolveScenarioFor(url.Values{"range": {"7"}}, withAuth)
	if id != "" {
		t.Fatalf("valid range want default, got scenario %q", id)
	}
	// active_scenario 优先于条件场景
	ru.MockResp.ActiveScenario = "range-default"
	sc, id = ru.MockResp.ResolveScenarioFor(url.Values{}, http.Header{})
	if id != "range-default" || sc.Status != 200 {
		t.Fatalf("active_scenario should win, got id=%q status=%d", id, sc.Status)
	}
}

func TestConditionalScenarioValidationErrors(t *testing.T) {
	ru := conditionalRule()
	ru.MockResp.ConditionalScenarios = append(ru.MockResp.ConditionalScenarios,
		store.ConditionalScenario{Scenario: "missing-scenario", When: store.ScenarioCondition{Op: "missing"}},
		store.ConditionalScenario{Scenario: "unauth", When: store.ScenarioCondition{Source: "cookie", Name: "x", Op: "invalid", Format: "regex"}},
	)
	if err := ValidateRule(ru); err == nil {
		t.Fatal("expected validation error for bad conditional scenarios")
	}
}
