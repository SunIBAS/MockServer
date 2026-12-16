package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"mock_server/internal/proxy"
	"mock_server/internal/store"
)

func TestAIEndpoints_SchemaPreviewAndApply(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	srv := NewServer(st, nil)
	prx := proxy.New(st, proxy.Options{})

	// 1. GET /admin/api/ai/schema
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/api/ai/schema", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("schema status=%d body=%s", rec.Code, rec.Body.String())
	}
	var schema map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &schema); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}
	if schema["placeholders"] == nil || schema["apply_example"] == nil {
		t.Fatalf("schema missing fields: %+v", schema)
	}

	// 2. POST /admin/api/ai/preview（直接传模板）
	prevBody := `{"template":{"code":0,"id":"${id}","items|2":[{"n|+1":10,"name":"@cname"}]},"vars":{"id":"u-9"},"seed":7}`
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/admin/api/ai/preview", bytes.NewBufferString(prevBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status=%d body=%s", rec.Code, rec.Body.String())
	}
	var prevResp struct {
		Rendered struct {
			ID    string `json:"id"`
			Items []struct {
				N    int    `json:"n"`
				Name string `json:"name"`
			} `json:"items"`
		} `json:"rendered"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &prevResp); err != nil {
		t.Fatalf("unmarshal preview: %v", err)
	}
	if prevResp.Rendered.ID != "u-9" || len(prevResp.Rendered.Items) != 2 || prevResp.Rendered.Items[1].N != 11 {
		t.Fatalf("unexpected preview output: %+v", prevResp)
	}

	// 3. POST /admin/api/ai/apply（创建分组 + 2 条模拟接口）
	applyPayload := `{
		"group": {"slug": "erp", "name": "ERP 后台"},
		"rules": [
			{
				"name": "订单列表",
				"method": "GET",
				"path": "/api/orders",
				"persist": false,
				"template": {
					"code": 0,
					"page": "${int:page|1}",
					"list|3": [{"id|+1": 100, "customer": "@cname", "amount|10-500.2": 1}]
				},
				"scenarios": [
					{"id": "empty", "name": "空列表", "status": 200, "template": {"code": 0, "list": []}},
					{"id": "err500", "name": "服务异常", "status": 500, "template": {"code": 500, "msg": "internal"}}
				]
			},
			{
				"name": "订单详情",
				"method": "GET",
				"path": "/api/orders/${id}",
				"persist": true,
				"cache_ttl": 60,
				"examples": {"id": "101"},
				"template": {"code": 0, "id": "${id}", "nonce": "@uuid"}
			}
		]
	}`
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/admin/api/ai/apply", bytes.NewBufferString(applyPayload)))
	if rec.Code != http.StatusOK {
		t.Fatalf("apply status=%d body=%s", rec.Code, rec.Body.String())
	}
	var applyRes struct {
		GroupCreated bool           `json:"group_created"`
		Summary      map[string]int `json:"summary"`
		Rules        []struct {
			ID        string `json:"id"`
			Action    string `json:"action"`
			EntryURL  string `json:"entry_url"`
			SampleURL string `json:"sample_url"`
			Persist   bool   `json:"persist"`
		} `json:"rules"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &applyRes); err != nil {
		t.Fatalf("unmarshal apply: %v", err)
	}
	if !applyRes.GroupCreated || applyRes.Summary["created"] != 2 || len(applyRes.Rules) != 2 {
		t.Fatalf("unexpected applyRes: %+v", applyRes)
	}
	if applyRes.Rules[1].SampleURL != "/redirect/erp/api/orders/101" || !applyRes.Rules[1].Persist {
		t.Fatalf("unexpected detail rule result: %+v", applyRes.Rules[1])
	}

	// 4. 重复 apply：幂等更新，不重复建规则
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/admin/api/ai/apply", bytes.NewBufferString(applyPayload)))
	if rec.Code != http.StatusOK {
		t.Fatalf("re-apply status=%d body=%s", rec.Code, rec.Body.String())
	}
	var reapplyRes struct {
		GroupCreated bool           `json:"group_created"`
		Summary      map[string]int `json:"summary"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &reapplyRes)
	if reapplyRes.GroupCreated || reapplyRes.Summary["created"] != 0 || reapplyRes.Summary["updated"] != 2 {
		t.Fatalf("expected idempotent update, got %+v", reapplyRes)
	}

	// 5. 端到端通过 proxy 请求刚建好的接口，验证落盘缓存
	pRec1 := httptest.NewRecorder()
	prx.ServeHTTP(pRec1, httptest.NewRequest(http.MethodGet, "/redirect/erp/api/orders/101", nil))
	if pRec1.Code != 200 || pRec1.Header().Get("X-Cache") != "MOCK" {
		t.Fatalf("proxy first call failed: status=%d cache=%s body=%s", pRec1.Code, pRec1.Header().Get("X-Cache"), pRec1.Body.String())
	}
	pRec2 := httptest.NewRecorder()
	prx.ServeHTTP(pRec2, httptest.NewRequest(http.MethodGet, "/redirect/erp/api/orders/101", nil))
	if pRec2.Code != 200 || pRec2.Header().Get("X-Cache") != "HIT" || pRec2.Body.String() != pRec1.Body.String() {
		t.Fatalf("proxy second call should HIT with same body: status=%d cache=%s", pRec2.Code, pRec2.Header().Get("X-Cache"))
	}

	// 6. prune=true 删除多余规则
	prunePayload := `{
		"group_slug": "erp",
		"prune": true,
		"rules": [
			{"name": "订单列表", "method": "GET", "path": "/api/orders", "template": {"code": 0, "list": []}}
		]
	}`
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/admin/api/ai/apply", bytes.NewBufferString(prunePayload)))
	if rec.Code != http.StatusOK {
		t.Fatalf("prune apply status=%d body=%s", rec.Code, rec.Body.String())
	}
	var pruneRes struct {
		Summary map[string]int `json:"summary"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &pruneRes)
	if pruneRes.Summary["updated"] != 1 || pruneRes.Summary["deleted"] != 1 {
		t.Fatalf("expected updated=1 deleted=1, got %+v", pruneRes.Summary)
	}
}

func TestAIEndpoints_StatefulDatasetAutoCRUD(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	srv := NewServer(st, nil)
	prx := proxy.New(st, proxy.Options{})

	payload := `{
		"group": {"slug": "crm", "name": "CRM"},
		"datasets": [
			{
				"name": "customers",
				"id_field": "id",
				"unique_fields": ["email"],
				"required_fields": ["name", "email"],
				"search_fields": ["name", "email"],
				"seed": 42,
				"seed_template": {
					"items|12": [
						{"id|+1": 1, "name": "@cname", "email": "@email", "tier|1": ["gold", "silver"]}
					]
				},
				"auto_crud": {
					"base_path": "/api/customers",
					"envelope": "data",
					"default_size": 5
				}
			}
		]
	}`
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/admin/api/ai/apply", bytes.NewBufferString(payload)))
	if rec.Code != http.StatusOK {
		t.Fatalf("apply dataset status=%d body=%s", rec.Code, rec.Body.String())
	}
	var applyOut struct {
		Datasets []struct {
			ID          string `json:"id"`
			RecordCount int    `json:"record_count"`
		} `json:"datasets"`
		Summary map[string]int `json:"summary"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &applyOut)
	if len(applyOut.Datasets) != 1 || applyOut.Datasets[0].RecordCount != 12 || applyOut.Summary["created"] != 5 {
		t.Fatalf("unexpected applyOut: %+v", applyOut)
	}
	dsID := applyOut.Datasets[0].ID

	// 1. GET list page=2&pageSize=5 -> 5 items, total=12
	pRec := httptest.NewRecorder()
	prx.ServeHTTP(pRec, httptest.NewRequest(http.MethodGet, "/redirect/crm/api/customers?page=2&pageSize=5", nil))
	if pRec.Code != 200 || pRec.Header().Get("X-Mock-Dataset") != "customers" {
		t.Fatalf("list failed: status=%d hdr=%s body=%s", pRec.Code, pRec.Header().Get("X-Mock-Dataset"), pRec.Body.String())
	}
	var listOut struct {
		Data []map[string]any `json:"data"`
		Meta struct {
			Total      int `json:"total"`
			Page       int `json:"page"`
			TotalPages int `json:"totalPages"`
		} `json:"meta"`
	}
	_ = json.Unmarshal(pRec.Body.Bytes(), &listOut)
	if len(listOut.Data) != 5 || listOut.Meta.Total != 12 || listOut.Meta.TotalPages != 3 {
		t.Fatalf("unexpected listOut: %+v", listOut)
	}

	// 2. POST create -> 201, id=13
	pRec = httptest.NewRecorder()
	prx.ServeHTTP(pRec, httptest.NewRequest(http.MethodPost, "/redirect/crm/api/customers", bytes.NewBufferString(`{"name":"新客户","email":"new@crm.test","tier":"gold"}`)))
	if pRec.Code != http.StatusCreated {
		t.Fatalf("create want 201, got %d body=%s", pRec.Code, pRec.Body.String())
	}

	// 3. POST duplicate email -> 409
	pRec = httptest.NewRecorder()
	prx.ServeHTTP(pRec, httptest.NewRequest(http.MethodPost, "/redirect/crm/api/customers", bytes.NewBufferString(`{"name":"重复","email":"new@crm.test"}`)))
	if pRec.Code != http.StatusConflict {
		t.Fatalf("dup create want 409, got %d body=%s", pRec.Code, pRec.Body.String())
	}

	// 4. PATCH id=13 -> persists on GET id=13
	pRec = httptest.NewRecorder()
	prx.ServeHTTP(pRec, httptest.NewRequest(http.MethodPatch, "/redirect/crm/api/customers/13", bytes.NewBufferString(`{"tier":"vip"}`)))
	if pRec.Code != 200 {
		t.Fatalf("patch want 200, got %d body=%s", pRec.Code, pRec.Body.String())
	}
	pRec = httptest.NewRecorder()
	prx.ServeHTTP(pRec, httptest.NewRequest(http.MethodGet, "/redirect/crm/api/customers/13", nil))
	if pRec.Code != 200 || !bytes.Contains(pRec.Body.Bytes(), []byte(`"vip"`)) {
		t.Fatalf("get after patch failed: %d %s", pRec.Code, pRec.Body.String())
	}

	// 5. DELETE id=13 -> subsequent GET returns 404
	pRec = httptest.NewRecorder()
	prx.ServeHTTP(pRec, httptest.NewRequest(http.MethodDelete, "/redirect/crm/api/customers/13", nil))
	if pRec.Code != 200 {
		t.Fatalf("delete want 200, got %d", pRec.Code)
	}
	pRec = httptest.NewRecorder()
	prx.ServeHTTP(pRec, httptest.NewRequest(http.MethodGet, "/redirect/crm/api/customers/13", nil))
	if pRec.Code != http.StatusNotFound {
		t.Fatalf("get after delete want 404, got %d", pRec.Code)
	}

	// 6. Reset dataset -> restores 12 records
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/admin/api/datasets/"+dsID+"/reset", bytes.NewBufferString(`{"seed":42}`)))
	if rec.Code != 200 || !bytes.Contains(rec.Body.Bytes(), []byte(`"record_count":12`)) {
		t.Fatalf("reset failed: %d %s", rec.Code, rec.Body.String())
	}
}
