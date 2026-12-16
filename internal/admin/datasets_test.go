package admin

import (
	"encoding/json"
	"net/http"
	"testing"

	"mock_server/internal/store"
)

// 数据集独立存在：删除规则不删数据集；删除仍被引用的数据集需 force=1。
func TestDeleteDatasetReferencedByRule(t *testing.T) {
	h, _, g := newTestServer(t)

	w := call(h, "POST", "/admin/api/datasets", map[string]any{
		"group_id": g.ID, "name": "users", "seed_template": []any{},
	})
	if w.Code != http.StatusCreated && w.Code != http.StatusOK {
		t.Fatalf("create dataset = %d %s", w.Code, w.Body.String())
	}
	var ds store.Dataset
	if err := json.Unmarshal(w.Body.Bytes(), &ds); err != nil {
		t.Fatal(err)
	}

	w = call(h, "POST", "/admin/api/rules", map[string]any{
		"name": "用户列表", "enabled": true, "group_id": g.ID, "mode": "mock",
		"mock_response": map[string]any{
			"status": 200, "content_type": "application/json",
			"dataset": map[string]any{"name": "users", "op": "list"},
		},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create rule = %d %s", w.Code, w.Body.String())
	}
	var rule store.Rule
	if err := json.Unmarshal(w.Body.Bytes(), &rule); err != nil {
		t.Fatal(err)
	}

	// 仍被引用时删除数据集返回 409 与 bound_rules。
	w = call(h, "DELETE", "/admin/api/datasets/"+ds.ID, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("delete referenced = %d %s", w.Code, w.Body.String())
	}
	var conflict struct {
		Error      string           `json:"error"`
		BoundRules []map[string]any `json:"bound_rules"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &conflict); err != nil {
		t.Fatal(err)
	}
	if len(conflict.BoundRules) != 1 || conflict.BoundRules[0]["id"] != rule.ID {
		t.Fatalf("bound_rules = %+v", conflict.BoundRules)
	}

	// 删除规则不影响数据集。
	w = call(h, "DELETE", "/admin/api/rules/"+rule.ID, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("delete rule = %d %s", w.Code, w.Body.String())
	}
	w = call(h, "GET", "/admin/api/datasets", nil)
	var list []store.Dataset
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != ds.ID {
		t.Fatalf("dataset should remain after rule delete: %+v", list)
	}

	// force=1 允许删除未被引用的数据集。
	w = call(h, "DELETE", "/admin/api/datasets/"+ds.ID+"?force=1", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("force delete = %d %s", w.Code, w.Body.String())
	}
}

// 全局（未分组）数据集可被任意分组规则回退引用，也应视为被引用。
func TestDeleteGlobalDatasetReferencedByGroupRule(t *testing.T) {
	h, _, g := newTestServer(t)

	w := call(h, "POST", "/admin/api/datasets", map[string]any{
		"name": "global-items", "seed_template": []any{},
	})
	if w.Code != http.StatusCreated && w.Code != http.StatusOK {
		t.Fatalf("create dataset = %d %s", w.Code, w.Body.String())
	}
	var ds store.Dataset
	if err := json.Unmarshal(w.Body.Bytes(), &ds); err != nil {
		t.Fatal(err)
	}
	w = call(h, "POST", "/admin/api/rules", map[string]any{
		"name": "全局数据集规则", "enabled": true, "group_id": g.ID, "mode": "mock",
		"mock_response": map[string]any{
			"status": 200, "content_type": "application/json",
			"dataset": map[string]any{"name": "global-items", "op": "list"},
		},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create rule = %d %s", w.Code, w.Body.String())
	}

	w = call(h, "DELETE", "/admin/api/datasets/"+ds.ID, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("delete global dataset = %d %s", w.Code, w.Body.String())
	}
	w = call(h, "DELETE", "/admin/api/datasets/"+ds.ID+"?force=1", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("force delete global dataset = %d %s", w.Code, w.Body.String())
	}
}

// 同分组同名数据集会遮蔽全局数据集：规则只算引用分组数据集，不阻塞全局数据集删除。
func TestGroupDatasetShadowsGlobalDataset(t *testing.T) {
	h, _, g := newTestServer(t)

	createDS := func(payload map[string]any) store.Dataset {
		w := call(h, "POST", "/admin/api/datasets", payload)
		if w.Code != http.StatusCreated && w.Code != http.StatusOK {
			t.Fatalf("create dataset = %d %s", w.Code, w.Body.String())
		}
		var ds store.Dataset
		if err := json.Unmarshal(w.Body.Bytes(), &ds); err != nil {
			t.Fatal(err)
		}
		return ds
	}
	global := createDS(map[string]any{"name": "shadow-items", "seed_template": []any{}})
	local := createDS(map[string]any{"group_id": g.ID, "name": "shadow-items", "seed_template": []any{}})

	w := call(h, "POST", "/admin/api/rules", map[string]any{
		"name": "分组数据集规则", "enabled": true, "group_id": g.ID, "mode": "mock",
		"mock_response": map[string]any{
			"status": 200, "content_type": "application/json",
			"dataset": map[string]any{"name": "shadow-items", "op": "list"},
		},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create rule = %d %s", w.Code, w.Body.String())
	}

	w = call(h, "DELETE", "/admin/api/datasets/"+global.ID, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("shadowed global dataset delete = %d %s", w.Code, w.Body.String())
	}
	w = call(h, "DELETE", "/admin/api/datasets/"+local.ID, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("group dataset delete = %d %s", w.Code, w.Body.String())
	}
}
