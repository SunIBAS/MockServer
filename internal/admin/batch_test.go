package admin

import (
	"encoding/json"
	"strings"
	"testing"

	"mock_server/internal/store"
)

func TestBatchDeleteEntriesAPI(t *testing.T) {
	h, st, _ := newTestServer(t)
	ru := &store.Rule{Name: "users", Enabled: true, LocalPath: "/u", TargetURL: "http://up/u"}
	if err := st.CreateRule(ru); err != nil {
		t.Fatal(err)
	}
	for _, e := range []*store.PutEntry{
		{KeyHash: "k1", RuleID: ru.ID, Method: "GET", KeyDisplay: "GET /api/users/1", TargetURL: "http://up/1", Status: 200, Body: []byte("11111")},
		{KeyHash: "k2", RuleID: ru.ID, Method: "GET", KeyDisplay: "GET /api/users/2", TargetURL: "http://up/2", Status: 200, Body: []byte("2222222")},
		{KeyHash: "k3", RuleID: ru.ID, Method: "POST", KeyDisplay: "POST /api/users", TargetURL: "http://up/3", Status: 200, Body: []byte("333")},
	} {
		if err := st.PutEntry(e); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.CreateVariant("k1", "original", "旧版"); err != nil {
		t.Fatal(err)
	}

	var list struct {
		Total int64 `json:"total"`
		Bytes int64 `json:"bytes"`
	}
	w := call(h, "GET", "/admin/api/entries?method=POST", nil)
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Total != 1 || list.Bytes != 3 {
		t.Errorf("method filter = %+v, body=%s", list, w.Body.String())
	}

	w = call(h, "GET", "/admin/api/entries?rule_id="+ru.ID, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Total != 3 || list.Bytes != 20 {
		t.Errorf("rule filter = %+v", list)
	}

	var preview struct {
		Count int64 `json:"count"`
		Bytes int64 `json:"bytes"`
	}
	w = call(h, "POST", "/admin/api/entries/batch-delete", map[string]any{
		"key": "users", "match": "contains", "dry_run": true,
	})
	if w.Code != 200 {
		t.Fatalf("preview = %d %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.Count != 3 || preview.Bytes != 20 {
		t.Errorf("preview = %+v", preview)
	}
	if n, _, _ := st.CountEntries(store.EntryFilter{}); n != 3 {
		t.Errorf("dry run should not delete, remaining %d", n)
	}

	w = call(h, "POST", "/admin/api/entries/batch-delete", map[string]any{})
	if w.Code != 400 {
		t.Errorf("empty filter should 400, got %d", w.Code)
	}

	w = call(h, "POST", "/admin/api/entries/batch-delete", map[string]any{
		"method": "POST", "key": "POST /api/users", "match": "prefix",
	})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"deleted":1`) {
		t.Errorf("delete = %d %s", w.Code, w.Body.String())
	}
	if n, _, _ := st.CountEntries(store.EntryFilter{}); n != 2 {
		t.Errorf("remaining = %d, want 2", n)
	}
}
