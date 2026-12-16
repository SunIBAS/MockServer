package dataset

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"mock_server/internal/store"
)

func openAdvancedDataset(t *testing.T) (*store.Store, *store.Group, *store.Rule, *store.Dataset) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	g := &store.Group{Name: "CMS", Slug: "cms"}
	if err := st.CreateGroup(g); err != nil {
		t.Fatalf("create group: %v", err)
	}
	minScore, maxScore := 0.0, 100.0
	codeLen := 3
	ds := &store.Dataset{
		GroupID:        g.ID,
		Name:           "orders",
		IDField:        "id",
		RequiredFields: []string{"name", "email", "status"},
		FieldRules: map[string]store.DatasetFieldRule{
			"email":  {Email: true},
			"code":   {Pattern: `^[A-Z]{3}$`},
			"status": {Enum: []any{"invited", "paid", "cancelled"}},
			"score":  {Min: &minScore, Max: &maxScore},
			"tag":    {Len: &codeLen},
			"age":    {Int: true},
			"birth":  {Date: true},
		},
		UniqueConstraints: [][]string{{"name", "status"}},
		PatchFields:       []string{"name", "status", "score", "read", "cancelledAt"},
		Conventions: &store.DatasetConventions{
			PageSizeOptions: []int{5, 10, 20, 50},
			SnapPageSize:    true,
			ClampPage:       true,
			DeleteStatus:    http.StatusNoContent,
			ErrorCodeStyle:  "lower",
			ConflictStatus:  http.StatusUnprocessableEntity,
			IDPrefix:        "ORD-",
			IDStart:         1001,
			IDType:          "string",
			CreateDefaults:  map[string]any{"status": "invited", "avatarUrl": nil},
			InsertAtFront:   true,
		},
		DerivedFields: []store.DatasetDerivedRule{
			{
				When:  &store.DerivedCondition{Field: "status", Equals: "paid"},
				Set:   map[string]any{"paidAt": "@iso_now"},
				Clear: []string{"cancelledAt"},
			},
			{
				When: &store.DerivedCondition{Field: "status", Equals: "paid"},
				Else: &store.DerivedAction{Clear: []string{"paidAt"}},
			},
		},
		SeedTemplate: json.RawMessage(`[
			{"id":1,"name":"A","email":"a@example.com","status":"paid","code":"ABC","score":10,"tag":"abc","age":20,"birth":"2020-01-02","role":"admin"},
			{"id":2,"name":"B","email":"b@example.com","status":"paid","code":"ABD","score":20,"tag":"abd","age":21,"birth":"2020-01-03","role":"admin"},
			{"id":3,"name":"C","email":"c@example.com","status":"paid","code":"ABE","score":30,"tag":"abe","age":22,"birth":"2020-01-04","role":"user"},
			{"id":4,"name":"D","email":"d@example.com","status":"paid","code":"ABF","score":40,"tag":"abf","age":23,"birth":"2020-01-05","role":"user"},
			{"id":5,"name":"E","email":"e@example.com","status":"paid","code":"ABG","score":50,"tag":"abg","age":24,"birth":"2020-01-06","role":"user"},
			{"id":6,"name":"F","email":"f@example.com","status":"paid","code":"ABH","score":60,"tag":"abh","age":25,"birth":"2020-01-07","role":"user"}
		]`),
	}
	if err := st.CreateDataset(ds); err != nil {
		t.Fatalf("create dataset: %v", err)
	}
	if _, err := Seed(st, ds, 1); err != nil {
		t.Fatalf("seed dataset: %v", err)
	}
	return st, g, &store.Rule{GroupID: g.ID}, ds
}

func TestDatasetConventionsValidationDerivedAndPatchAll(t *testing.T) {
	st, _, ru, _ := openAdvancedDataset(t)

	// pageSize=8 就近吸附到 10；page=99 越界夹到最后一页（只有 1 页）。
	q := url.Values{"page": {"99"}, "pageSize": {"8"}}
	status, _, body := Execute(st, ru, &store.MockDatasetOp{Name: "orders", Op: "list"}, nil, q, nil, 200)
	if status != http.StatusOK {
		t.Fatalf("list status=%d body=%s", status, string(body))
	}
	var listRes struct {
		Data []map[string]any `json:"data"`
		Meta struct {
			Page       int `json:"page"`
			PageSize   int `json:"pageSize"`
			TotalPages int `json:"totalPages"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(body, &listRes); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if listRes.Meta.PageSize != 10 || listRes.Meta.Page != 1 || len(listRes.Data) != 6 {
		t.Fatalf("unexpected pagination: %+v", listRes)
	}

	// create：默认值 + 字符串前缀 ID + 插到最前 + 字段校验。
	status, _, body = Execute(st, ru, &store.MockDatasetOp{Name: "orders", Op: "create"}, nil, nil,
		[]byte(`{"name":"New","email":"new@example.com","code":"XYZ","score":88,"tag":"tag","age":30,"birth":"2026-01-02"}`), 201)
	if status != http.StatusCreated {
		t.Fatalf("create want 201, got %d body=%s", status, string(body))
	}
	var created struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(body, &created)
	if created.Data["id"] != "ORD-1001" || created.Data["status"] != "invited" {
		t.Fatalf("unexpected created data: %+v", created.Data)
	}
	if v, ok := created.Data["avatarUrl"]; !ok || v != nil {
		t.Fatalf("expected create default avatarUrl=null, got %+v", created.Data)
	}
	status, _, body = Execute(st, ru, &store.MockDatasetOp{Name: "orders", Op: "list"}, nil, url.Values{"pageSize": {"10"}}, nil, 200)
	if status != http.StatusOK || !strings.Contains(string(body), `"name":"New"`) {
		t.Fatalf("list after create failed: %d %s", status, string(body))
	}
	var afterCreate struct {
		Data []map[string]any `json:"data"`
	}
	_ = json.Unmarshal(body, &afterCreate)
	if len(afterCreate.Data) == 0 || afterCreate.Data[0]["name"] != "New" {
		t.Fatalf("new record should be inserted at front: %+v", afterCreate.Data)
	}

	// 字段规则失败：小写错误码（error_code_style=lower）。
	status, _, body = Execute(st, ru, &store.MockDatasetOp{Name: "orders", Op: "create"}, nil, nil,
		[]byte(`{"name":"Bad","email":"not-email","status":"paid","code":"ab","score":120,"tag":"toolong","age":1.5,"birth":"bad-date"}`), 201)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("want 422, got %d body=%s", status, string(body))
	}
	var errRes struct {
		Error struct {
			Code   string            `json:"code"`
			Fields map[string]string `json:"fields"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &errRes)
	if errRes.Error.Code != "validation_error" {
		t.Fatalf("want lower-case error code, got %q body=%s", errRes.Error.Code, string(body))
	}
	for _, f := range []string{"email", "code", "score", "tag", "age", "birth"} {
		if _, ok := errRes.Error.Fields[f]; !ok {
			t.Errorf("missing validation error for %s: %+v", f, errRes.Error.Fields)
		}
	}

	// 组合唯一约束冲突：name+status，返回配置的 422 与小写 conflict。
	status, _, body = Execute(st, ru, &store.MockDatasetOp{Name: "orders", Op: "create"}, nil, nil,
		[]byte(`{"name":"A","email":"another@example.com","status":"paid","code":"ZZZ","score":10,"tag":"zzz","age":20,"birth":"2020-01-01"}`), 201)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("want conflict 422, got %d body=%s", status, string(body))
	}
	_ = json.Unmarshal(body, &errRes)
	if errRes.Error.Code != "conflict" {
		t.Fatalf("want lower-case conflict code, got %q", errRes.Error.Code)
	}

	// PATCH 白名单：email 不在白名单内 -> 422 validation_error。
	status, _, body = Execute(st, ru, &store.MockDatasetOp{Name: "orders", Op: "patch"}, map[string]string{"id": "ORD-1001"}, nil,
		[]byte(`{"email":"hack@example.com"}`), 200)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("patch disallowed field want 422, got %d body=%s", status, string(body))
	}

	// PATCH 预设 Body（空请求体）+ 派生字段：status=paid 写入 paidAt 并清理 cancelledAt。
	status, _, body = Execute(st, ru, &store.MockDatasetOp{Name: "orders", Op: "patch", Preset: map[string]any{"status": "paid", "cancelledAt": "x"}},
		map[string]string{"id": "ORD-1001"}, nil, nil, 200)
	if status != http.StatusOK {
		t.Fatalf("preset patch want 200, got %d body=%s", status, string(body))
	}
	var patched struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(body, &patched)
	if patched.Data["status"] != "paid" {
		t.Fatalf("preset patch did not apply status: %+v", patched.Data)
	}
	if v, _ := patched.Data["paidAt"].(string); v == "" {
		t.Fatalf("derived field paidAt should be set: %+v", patched.Data)
	}
	if _, exists := patched.Data["cancelledAt"]; exists {
		t.Fatalf("derived field cancelledAt should be cleared: %+v", patched.Data)
	}

	// 派生字段 else 分支：改回 invited 后 paidAt 被清除。
	status, _, body = Execute(st, ru, &store.MockDatasetOp{Name: "orders", Op: "patch"}, map[string]string{"id": "ORD-1001"}, nil,
		[]byte(`{"status":"invited"}`), 200)
	if status != http.StatusOK {
		t.Fatalf("patch invited failed: %d %s", status, string(body))
	}
	patched.Data = nil
	_ = json.Unmarshal(body, &patched)
	if _, exists := patched.Data["paidAt"]; exists {
		t.Fatalf("paidAt should be cleared in else branch: %+v", patched.Data)
	}

	// patch_all：按 Query 过滤批量更新，规则 status=204 时无响应体。
	status, _, body = Execute(st, ru, &store.MockDatasetOp{Name: "orders", Op: "patch_all", Preset: map[string]any{"status": "paid"}},
		nil, url.Values{"role": {"user"}}, nil, 204)
	if status != http.StatusNoContent || len(body) != 0 {
		t.Fatalf("patch_all want 204 empty body, got %d %s", status, string(body))
	}
	status, _, body = Execute(st, ru, &store.MockDatasetOp{Name: "orders", Op: "list"}, nil, url.Values{"role": {"user"}, "status": {"paid"}, "pageSize": {"20"}}, nil, 200)
	if status != http.StatusOK {
		t.Fatalf("list after patch_all failed: %d %s", status, string(body))
	}
	var afterPatchAll struct {
		Data []map[string]any `json:"data"`
	}
	_ = json.Unmarshal(body, &afterPatchAll)
	if len(afterPatchAll.Data) != 4 {
		t.Fatalf("want 4 user records patched to paid, got %d", len(afterPatchAll.Data))
	}
	for _, item := range afterPatchAll.Data {
		if item["status"] != "paid" {
			t.Fatalf("patch_all did not update record: %+v", item)
		}
	}

	// delete 使用 conventions.delete_status=204。
	status, _, body = Execute(st, ru, &store.MockDatasetOp{Name: "orders", Op: "delete"}, map[string]string{"id": "ORD-1001"}, nil, nil, 200)
	if status != http.StatusNoContent || len(body) != 0 {
		t.Fatalf("delete want 204 empty body, got %d %s", status, string(body))
	}
}
