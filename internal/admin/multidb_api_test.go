package admin

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"mock_server/internal/store"
)

// TestMultiDBEndpoints 覆盖默认库预览/切换、迁移、恢复状态与 WAL 合并接口。
func TestMultiDBEndpoints(t *testing.T) {
	h, st, g := newTestServer(t)
	dir := t.TempDir()
	origDefault := ""
	if dbs, err := st.ListSQLiteDBs(); err == nil {
		for _, x := range dbs {
			if x.IsDefault {
				origDefault = x.ID
			}
		}
	}
	if origDefault == "" {
		t.Fatal("default cache db not found")
	}

	w := call(h, "POST", "/admin/api/sqlite-dbs", map[string]any{
		"name": "extra", "path": filepath.Join(dir, "extra.db"),
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create db = %d %s", w.Code, w.Body.String())
	}
	var d store.SQLiteDB
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}

	// 影响预览：没有历史空绑定分组时为 0。
	w = call(h, "GET", "/admin/api/sqlite-dbs/"+d.ID+"/default-preview", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("preview = %d %s", w.Code, w.Body.String())
	}
	var impact store.DefaultCacheImpact
	if err := json.Unmarshal(w.Body.Bytes(), &impact); err != nil {
		t.Fatal(err)
	}
	if impact.Groups != 0 {
		t.Fatalf("preview groups = %d, want 0", impact.Groups)
	}

	// 切换默认库（无需确认）。
	w = call(h, "POST", "/admin/api/sqlite-dbs/"+d.ID+"/set-default", map[string]any{"confirm": false})
	if w.Code != http.StatusOK {
		t.Fatalf("set default = %d %s", w.Code, w.Body.String())
	}

	// 迁移状态：初始没有待恢复项。
	w = call(h, "GET", "/admin/api/migrations", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("migration state = %d %s", w.Code, w.Body.String())
	}
	var ms struct {
		Pending bool `json:"pending"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &ms); err != nil {
		t.Fatal(err)
	}
	if ms.Pending {
		t.Fatal("no migration should be pending on a fresh store")
	}

	// 建一条规则与缓存，然后把分组迁到新库。
	r := &store.Rule{Name: "api-rule", Enabled: true, LocalPath: "/api-rule", TargetURL: "http://up/api-rule", GroupID: g.ID}
	if err := st.CreateRule(r); err != nil {
		t.Fatal(err)
	}
	if err := st.PutEntry(&store.PutEntry{
		KeyHash: "api1", RuleID: r.ID, Method: "GET", KeyDisplay: "GET /api-rule", Status: 200, Body: []byte("API"),
	}); err != nil {
		t.Fatal(err)
	}
	w = call(h, "POST", "/admin/api/groups/"+g.ID+"/migrate-db", map[string]any{"target_db_id": d.ID})
	if w.Code != http.StatusOK {
		t.Fatalf("migrate group = %d %s", w.Code, w.Body.String())
	}
	got, err := st.GetGroup(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.CacheDBID != d.ID {
		t.Fatalf("group binding = %q, want %q", got.CacheDBID, d.ID)
	}
	if _, err := st.GetEntry("api1"); err != nil {
		t.Fatalf("entry lost after migration: %v", err)
	}

	// 把默认库切回原库，再确认「仍有分组绑定」时不能删登记。
	w = call(h, "POST", "/admin/api/sqlite-dbs/"+origDefault+"/set-default", map[string]any{"confirm": false})
	if w.Code != http.StatusOK {
		t.Fatalf("restore default = %d %s", w.Code, w.Body.String())
	}
	w = call(h, "DELETE", "/admin/api/sqlite-dbs/"+d.ID, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("delete in-use db = %d %s", w.Code, w.Body.String())
	}

	// 没有待恢复迁移时恢复接口返回 404。
	w = call(h, "POST", "/admin/api/migrations/resume", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("resume without state = %d %s", w.Code, w.Body.String())
	}

	// WAL 合并接口可用。
	w = call(h, "POST", "/admin/api/maintenance/checkpoint", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("checkpoint = %d %s", w.Code, w.Body.String())
	}

	// 未知库 ID 的预览返回 404。
	w = call(h, "GET", "/admin/api/sqlite-dbs/not-exist/default-preview", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("preview unknown db = %d %s", w.Code, w.Body.String())
	}
}
