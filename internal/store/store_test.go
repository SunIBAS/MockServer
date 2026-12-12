package store

import (
	"errors"
	"testing"
)

func openTemp(t *testing.T) *Store {
	t.Helper()
	st, err := Open(t.TempDir() + "/s.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestRuleCRUD(t *testing.T) {
	st := openTemp(t)
	if err := st.SeedIfEmpty(); err != nil {
		t.Fatal(err)
	}
	rules, err := st.ListRules()
	if err != nil || len(rules) != 1 {
		t.Fatalf("seeded rules = %d, err=%v", len(rules), err)
	}
	// 再次启动不重复播种
	if err := st.SeedIfEmpty(); err != nil {
		t.Fatal(err)
	}
	_ = st.DeleteRule(rules[0].ID)
	if err := st.SeedIfEmpty(); err != nil {
		t.Fatal(err)
	}
	rules, _ = st.ListRules()
	if len(rules) != 0 {
		t.Fatalf("seed should not resurrect deleted rules, got %d", len(rules))
	}

	r := &Rule{
		Name: "a", Enabled: true, Methods: []string{"GET", "POST"},
		LocalPath: "/x/{id}", TargetURL: "http://h/{id}",
		CacheEnabled: true, CacheTTL: 60,
		CacheStatus: []int{200},
		KeyParts:    []KeyPart{{Source: "header", Name: "X-T", Required: true}},
	}
	if err := st.CreateRule(r); err != nil {
		t.Fatal(err)
	}
	if r.ID == "" || r.CreatedAt == "" {
		t.Fatal("id/timestamps not assigned")
	}
	got, err := st.GetRule(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.CacheTTL != 60 || len(got.Methods) != 2 || len(got.KeyParts) != 1 || !got.KeyParts[0].Required {
		t.Errorf("roundtrip mismatch: %+v", got)
	}
	got.Name = "b"
	got.Enabled = false
	if err := st.UpdateRule(got); err != nil {
		t.Fatal(err)
	}
	again, _ := st.GetRule(r.ID)
	if again.Name != "b" || again.Enabled || again.CreatedAt != r.CreatedAt {
		t.Errorf("update mismatch: %+v", again)
	}
	if err := st.DeleteRule(r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetRule(r.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("want ErrNotFound, got %v", err)
	}
}

func TestEntriesAndLogs(t *testing.T) {
	st := openTemp(t)
	_ = st.CreateRule(&Rule{Name: "r", Enabled: true, LocalPath: "/x", TargetURL: "http://h/x"})
	rules, _ := st.ListRules()
	rid := rules[0].ID

	err := st.PutEntry(&PutEntry{
		KeyHash: "k1", RuleID: rid, Method: "GET", KeyDisplay: "method=GET",
		TargetURL: "http://h/x", Status: 200, ContentType: "application/json",
		RespHeaders: map[string][]string{"Content-Type": {"application/json"}},
		ReqHeaders:  map[string][]string{"Accept": {"*/*"}},
		Body:        []byte(`{"a":1}`), ReqBody: nil, TTLSeconds: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	e, err := st.GetEntry("k1")
	if err != nil {
		t.Fatal(err)
	}
	if string(e.Body) != `{"a":1}` || e.Status != 200 || e.RespHeaders["Content-Type"][0] != "application/json" {
		t.Errorf("entry mismatch: %+v", e)
	}
	if e.ExpiresAt != "" {
		t.Error("ttl=0 should never expire")
	}
	st.IncrementHit("k1")
	// 重复写入覆盖为最新响应，但保留累计命中次数
	_ = st.PutEntry(&PutEntry{KeyHash: "k1", RuleID: rid, Method: "GET", KeyDisplay: "method=GET",
		TargetURL: "http://h/x", Status: 201, Body: []byte("zzz")})
	e, _ = st.GetEntry("k1")
	if string(e.Body) != "zzz" || e.Status != 201 || e.Hits != 1 {
		t.Errorf("upsert mismatch: %+v", e)
	}

	items, total, err := st.ListEntries(rid, "GET", 10, 0)
	if err != nil || total != 1 || len(items) != 1 {
		t.Fatalf("list = %d/%d err=%v", len(items), total, err)
	}
	if items[0].RuleName != "r" {
		t.Errorf("rule name join = %q", items[0].RuleName)
	}
	if _, total, err := st.ListEntries("", "r", 10, 0); err != nil || total != 1 {
		t.Errorf("search by rule name = %d, err=%v", total, err)
	}
	if _, total, err := st.ListEntries("", "http://h/x", 10, 0); err != nil || total != 1 {
		t.Errorf("search by target URL = %d, err=%v", total, err)
	}

	st.AddLog(&LogEntry{Method: "GET", Path: "/x", Cache: "HIT", Status: 200})
	st.AddLog(&LogEntry{Method: "GET", Path: "/x", Cache: "MISS", Status: 200})
	logs, total, counts, err := st.ListLogs(10, 0, LogFilter{})
	if err != nil || total != 2 || len(logs) != 2 || logs[0].Cache != "MISS" {
		t.Fatalf("logs = %+v total=%d err=%v", logs, total, err)
	}
	if counts.All != 2 || counts.Hits != 1 || counts.Misses != 1 {
		t.Errorf("counts = %+v", counts)
	}
	filtered, ftotal, _, _ := st.ListLogs(10, 0, LogFilter{Cache: "HIT"})
	if ftotal != 1 || len(filtered) != 1 || filtered[0].Cache != "HIT" {
		t.Errorf("filtered logs = %+v total=%d", filtered, ftotal)
	}
	stats, err := st.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.Rules != 1 || stats.Entries != 1 || stats.Hits != 1 || stats.Misses != 1 || stats.HitRate != 0.5 {
		t.Errorf("stats = %+v", stats)
	}

	if n, _ := st.Flush(""); n != 1 {
		t.Errorf("flush = %d", n)
	}
	if _, err := st.GetEntry("k1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("want ErrNotFound, got %v", err)
	}
}

func TestDeleteRuleCascades(t *testing.T) {
	st := openTemp(t)
	_ = st.CreateRule(&Rule{Name: "r", Enabled: true, LocalPath: "/x", TargetURL: "http://h/x"})
	rules, _ := st.ListRules()
	_ = st.PutEntry(&PutEntry{KeyHash: "k", RuleID: rules[0].ID, Method: "GET", Status: 200, Body: []byte("x")})
	if err := st.DeleteRule(rules[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, total, _ := st.ListEntries("", "", 10, 0); total != 0 {
		t.Errorf("entries should be cascaded, got %d", total)
	}
}
