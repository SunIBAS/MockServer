package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"mock_server/internal/store"
)

func TestAIApply_AdvancedDatasetConfigAndConditionalRule(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	srv := NewServer(st, nil)

	// schema 暴露能力边界与新日期占位符
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/api/ai/schema", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("schema status=%d", rec.Code)
	}
	var schema map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &schema)
	if _, ok := schema["capability_boundaries"]; !ok {
		t.Fatalf("schema missing capability_boundaries")
	}
	if _, ok := schema["conditional_scenarios"]; !ok {
		t.Fatalf("schema missing conditional_scenarios")
	}

	payload := `{
		"group": {"slug": "shop", "name": "商城"},
		"datasets": [{
			"name": "orders",
			"id_field": "id",
			"field_rules": {"email": {"email": true}, "status": {"enum": ["invited", "paid"]}},
			"unique_constraints": [["name", "status"]],
			"patch_fields": ["name", "status"],
			"conventions": {
				"page_size_options": [5, 10, 20],
				"snap_page_size": true,
				"clamp_page": true,
				"delete_status": 204,
				"error_code_style": "lower",
				"conflict_status": 422,
				"id_prefix": "ORD-",
				"id_start": 1001,
				"id_type": "string",
				"create_defaults": {"status": "invited"},
				"daily_seed": true
			},
			"derived_fields": [{
				"when": {"field": "status", "equals": "paid"},
				"set": {"paidAt": "@iso_now"},
				"else": {"clear": ["paidAt"]}
			}],
			"seed_template": [{"id": 1, "name": "A", "email": "a@example.com", "status": "paid"}],
			"reset": true
		}],
		"rules": [{
			"name": "条件统计",
			"method": "GET",
			"path": "/api/stats",
			"template": {"range": 7},
			"scenarios": [
				{"id": "unauth", "name": "未登录", "status": 401, "template": {"error": "unauthorized"}},
				{"id": "range-default", "name": "默认30天", "status": 200, "template": {"range": 30}}
			],
			"conditional_scenarios": [
				{"scenario": "unauth", "when": {"source": "header", "name": "Authorization", "op": "missing"}},
				{"scenario": "range-default", "when": {"source": "query", "name": "range", "op": "missing"}}
			]
		}]
	}`
	req := httptest.NewRequest(http.MethodPost, "/admin/api/ai/apply", bytes.NewBufferString(payload))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("apply status=%d body=%s", rec.Code, rec.Body.String())
	}

	group, err := st.GetGroupBySlug("shop")
	if err != nil {
		t.Fatalf("group not created: %v", err)
	}
	datasets, err := st.ListDatasets(group.ID)
	if err != nil || len(datasets) != 1 {
		t.Fatalf("datasets=%v err=%v", datasets, err)
	}
	ds := datasets[0]
	if ds.Conventions == nil || ds.Conventions.IDPrefix != "ORD-" || ds.Conventions.DeleteStatus != 204 || !ds.Conventions.SnapPageSize {
		t.Fatalf("dataset conventions not persisted: %+v", ds.Conventions)
	}
	if len(ds.UniqueConstraints) != 1 || len(ds.DerivedFields) != 1 || len(ds.PatchFields) != 2 {
		t.Fatalf("dataset advanced config not persisted: %+v", ds)
	}
	if len(ds.FieldRules) != 2 {
		t.Fatalf("field rules not persisted: %+v", ds.FieldRules)
	}

	rules, err := st.ListRules()
	if err != nil || len(rules) != 1 {
		t.Fatalf("rules=%v err=%v", rules, err)
	}
	ru := rules[0]
	if len(ru.MockResp.ConditionalScenarios) != 2 {
		t.Fatalf("conditional scenarios not persisted: %+v", ru.MockResp)
	}
}
