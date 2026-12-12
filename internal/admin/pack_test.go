package admin

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"mock_server/internal/store"
)

func TestExportImportPack(t *testing.T) {
	h1, st1, g1 := newTestServer(t)
	w := call(h1, "POST", "/admin/api/rules", map[string]any{
		"name": "导出规则", "group_id": g1.ID, "enabled": true, "mode": "normal",
		"cache_enabled": true, "cache_ttl": 0, "methods": []string{"GET"},
		"local_path": "/pack/{id}", "target_url": "http://up/pack/{id}",
	})
	if w.Code != 201 {
		t.Fatalf("create rule = %d %s", w.Code, w.Body.String())
	}
	var ru store.Rule
	_ = json.Unmarshal(w.Body.Bytes(), &ru)
	if err := st1.PutEntry(&store.PutEntry{
		KeyHash: "hash-pack-1", RuleID: ru.ID, Method: "GET", KeyDisplay: "GET /pack/1",
		TargetURL: "http://up/pack/1", Status: 200, ContentType: "application/json",
		RespHeaders: map[string][]string{"X-Test": {"1"}},
		Body:        []byte(`{"ok":true}`), Vars: map[string]string{"id": "1"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st1.CreateVariant("hash-pack-1", "original", "副本A"); err != nil {
		t.Fatal(err)
	}

	w = call(h1, "POST", "/admin/api/export", map[string]any{"group_ids": []string{g1.ID}})
	if w.Code != 200 {
		t.Fatalf("export = %d %s", w.Code, w.Body.String())
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.Contains(cd, "redirect.pack") {
		t.Errorf("Content-Disposition = %q", cd)
	}
	var pack packFile
	if err := json.Unmarshal(w.Body.Bytes(), &pack); err != nil {
		t.Fatalf("pack json: %v", err)
	}
	if pack.Format != packFormat || pack.Version != packVersion {
		t.Errorf("pack header = %+v", pack)
	}
	if len(pack.Groups) != 1 || len(pack.Rules) != 1 || len(pack.Entries) != 1 {
		t.Fatalf("pack counts groups=%d rules=%d entries=%d", len(pack.Groups), len(pack.Rules), len(pack.Entries))
	}
	if len(pack.Entries[0].Variants) != 1 {
		t.Errorf("variants = %d", len(pack.Entries[0].Variants))
	}

	// 导入到另一台空实例
	h2, st2, _ := newTestServer(t)
	req := httptest.NewRequest("POST", "/admin/api/import", bytes.NewReader(w.Body.Bytes()))
	req.Header.Set("Content-Type", "application/octet-stream")
	rec := httptest.NewRecorder()
	h2.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("import = %d %s", rec.Code, rec.Body.String())
	}
	rules, err := st2.ListRules()
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 1 || rules[0].Name != "导出规则" {
		t.Fatalf("imported rules = %+v", rules)
	}
	if rules[0].GroupSlug != "test" || rules[0].LocalPath != "/pack/{id}" {
		t.Errorf("imported rule = %+v", rules[0])
	}
	fe, err := st2.GetEntry("hash-pack-1")
	if err != nil {
		t.Fatalf("entry not imported: %v", err)
	}
	if string(fe.Body) != `{"ok":true}` || fe.RuleID != rules[0].ID || fe.Vars["id"] != "1" {
		t.Errorf("imported entry = %+v", fe)
	}
	variants, err := st2.ListVariants("hash-pack-1")
	if err != nil || len(variants) != 1 || variants[0].Name != "副本A" {
		t.Errorf("imported variants = %+v err=%v", variants, err)
	}

	// 重复导入应保持幂等
	req = httptest.NewRequest("POST", "/admin/api/import", bytes.NewReader(w.Body.Bytes()))
	rec = httptest.NewRecorder()
	h2.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("reimport = %d %s", rec.Code, rec.Body.String())
	}
	rules, _ = st2.ListRules()
	if len(rules) != 1 {
		t.Errorf("reimport created duplicates: %d", len(rules))
	}
	if variants, _ := st2.ListVariants("hash-pack-1"); len(variants) != 1 {
		t.Errorf("reimport variants = %d", len(variants))
	}
}

func TestImportPackRejectsInvalidFile(t *testing.T) {
	h, _, _ := newTestServer(t)
	req := httptest.NewRequest("POST", "/admin/api/import", strings.NewReader("not json"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Errorf("invalid import = %d %s", rec.Code, rec.Body.String())
	}

	body := `{"format":"other","version":1}`
	req = httptest.NewRequest("POST", "/admin/api/import", strings.NewReader(body))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Errorf("wrong format import = %d %s", rec.Code, rec.Body.String())
	}
}

func TestExportSkipsUnselectedRules(t *testing.T) {
	h, _, g := newTestServer(t)
	ids := make([]string, 0, 2)
	for _, name := range []string{"保留", "排除"} {
		w := call(h, "POST", "/admin/api/rules", map[string]any{
			"name": name, "group_id": g.ID, "methods": []string{"GET"},
			"local_path": "/" + name, "target_url": "http://up/" + name,
		})
		if w.Code != 201 {
			t.Fatalf("create %s = %d %s", name, w.Code, w.Body.String())
		}
		var ru store.Rule
		_ = json.Unmarshal(w.Body.Bytes(), &ru)
		ids = append(ids, ru.ID)
	}
	w := call(h, "POST", "/admin/api/export", map[string]any{
		"group_ids": []string{g.ID}, "rule_ids": []string{ids[0]},
	})
	if w.Code != 200 {
		t.Fatalf("export = %d %s", w.Code, w.Body.String())
	}
	var pack packFile
	_ = json.Unmarshal(w.Body.Bytes(), &pack)
	if len(pack.Rules) != 1 || pack.Rules[0].Name != "保留" {
		t.Errorf("selected rules = %+v", pack.Rules)
	}
}
