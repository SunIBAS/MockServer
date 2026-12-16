package store

import "testing"

func putBatchEntry(t *testing.T, st *Store, hash, ruleID, method, display string, body string) {
	t.Helper()
	if err := st.PutEntry(&PutEntry{
		KeyHash: hash, RuleID: ruleID, Method: method, KeyDisplay: display,
		TargetURL: "http://up" + display, Status: 200, Body: []byte(body),
	}); err != nil {
		t.Fatal(err)
	}
}

func TestEntryFilterAndBatchDelete(t *testing.T) {
	st := openTemp(t)
	r1 := &Rule{Name: "users", Enabled: true, LocalPath: "/u", TargetURL: "http://up/u"}
	r2 := &Rule{Name: "orders", Enabled: true, LocalPath: "/o", TargetURL: "http://up/o"}
	if err := st.CreateRule(r1); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateRule(r2); err != nil {
		t.Fatal(err)
	}
	putBatchEntry(t, st, "k1", r1.ID, "GET", "GET /api/users/1?token=a", "11111")
	putBatchEntry(t, st, "k2", r1.ID, "GET", "GET /api/users/2", "2222222")
	putBatchEntry(t, st, "k3", r1.ID, "POST", "POST /api/users", "333")
	putBatchEntry(t, st, "k4", r2.ID, "GET", "GET /api/orders", "4444")

	// 副本也计入条目占用。
	v, err := st.CreateVariant("k1", "original", "旧版")
	if err != nil {
		t.Fatal(err)
	}
	if v.BodySize != len("11111") {
		t.Fatalf("variant size = %d", v.BodySize)
	}

	items, total, bytes, err := st.ListEntriesFiltered(EntryFilter{RuleID: r1.ID}, 10, 0)
	if err != nil || total != 3 || len(items) != 3 {
		t.Fatalf("list = %d/%d err=%v", len(items), total, err)
	}
	if bytes != int64(len("11111")*2+len("2222222")+len("333")) {
		t.Errorf("filtered bytes = %d", bytes)
	}
	for _, e := range items {
		if e.KeyHash == "k1" && e.StorageBytes != int64(len("11111")*2) {
			t.Errorf("k1 storage = %d", e.StorageBytes)
		}
	}

	cases := []struct {
		name  string
		f     EntryFilter
		count int64
	}{
		{"contains", EntryFilter{Key: "users"}, 3},
		{"exact display", EntryFilter{Key: "GET /api/users/2", Match: "exact"}, 1},
		{"exact hash", EntryFilter{Key: "k3", Match: "exact"}, 1},
		{"prefix", EntryFilter{Key: "GET /api/users", Match: "prefix"}, 2},
		{"suffix", EntryFilter{Key: "users/2", Match: "suffix"}, 1},
		{"method", EntryFilter{Method: "post"}, 1},
		{"method+key", EntryFilter{Method: "GET", Key: "users"}, 2},
		{"query by rule name", EntryFilter{Query: "orders"}, 1},
	}
	for _, c := range cases {
		n, _, err := st.CountEntries(c.f)
		if err != nil || n != c.count {
			t.Errorf("%s: count = %d, err=%v, want %d", c.name, n, err, c.count)
		}
	}

	// 只删除 users 前缀的两条 GET 缓存。
	n, freed, err := st.DeleteEntries(EntryFilter{Key: "GET /api/users", Match: "prefix"})
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 || freed != int64(len("11111")*2+len("2222222")) {
		t.Errorf("delete = %d/%d", n, freed)
	}
	if _, err := st.GetEntry("k1"); err == nil {
		t.Error("k1 should be deleted")
	}
	if variants, _ := st.ListVariants("k1"); len(variants) != 0 {
		t.Errorf("variants should cascade, got %d", len(variants))
	}
	if _, err := st.GetEntry("k3"); err != nil {
		t.Errorf("k3 should remain: %v", err)
	}
	if n, _, _ := st.CountEntries(EntryFilter{}); n != 2 {
		t.Errorf("remaining = %d, want 2", n)
	}
}
