package builtin

import (
	"testing"

	"mock_server/internal/store"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/s.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func builtinCount(t *testing.T, st *store.Store) int {
	t.Helper()
	rules, err := st.ListRules()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range rules {
		if r.Builtin {
			n++
		}
	}
	return n
}

func TestEnsureSamplesIdempotent(t *testing.T) {
	st := openStore(t)
	if err := EnsureSamples(st); err != nil {
		t.Fatal(err)
	}
	if n := builtinCount(t, st); n != 10 {
		t.Fatalf("builtin rules = %d, want 10", n)
	}

	g, err := st.GetGroupBySlug("mock")
	if err != nil {
		t.Fatal(err)
	}
	if g.Name != "内置测试样例" {
		t.Fatalf("group name = %q", g.Name)
	}

	if err := EnsureSamples(st); err != nil {
		t.Fatal(err)
	}
	if n := builtinCount(t, st); n != 10 {
		t.Fatalf("second run duplicated samples: %d", n)
	}
}

func TestDeletedSampleIsNotResurrected(t *testing.T) {
	st := openStore(t)
	if err := EnsureSamples(st); err != nil {
		t.Fatal(err)
	}
	rules, err := st.ListRules()
	if err != nil {
		t.Fatal(err)
	}
	var victim *store.Rule
	for i := range rules {
		if rules[i].Builtin {
			victim = &rules[i]
			break
		}
	}
	if victim == nil {
		t.Fatal("no builtin sample found")
	}
	if err := st.DeleteRule(victim.ID); err != nil {
		t.Fatal(err)
	}
	if err := EnsureSamples(st); err != nil {
		t.Fatal(err)
	}
	if n := builtinCount(t, st); n != 9 {
		t.Fatalf("deleted sample resurrected, count = %d", n)
	}
}

func TestSamplesAppearInRuleList(t *testing.T) {
	st := openStore(t)
	if err := EnsureSamples(st); err != nil {
		t.Fatal(err)
	}
	rules, err := st.ListRules()
	if err != nil {
		t.Fatal(err)
	}
	foundWS, foundStatus := false, false
	for _, r := range rules {
		if r.Name == "内置 · WebSocket 对话（GET /ws）" {
			foundWS = r.WS != nil && len(r.WS.Groups) == 2 && len(r.WS.Unsolicited) == 1
		}
		if r.Name == "内置 · 状态码（GET /status/{code}）" {
			foundStatus = r.Mock != nil && r.Mock.Path == "/status/${code}" && r.Examples["code"] == "404"
		}
	}
	if !foundWS || !foundStatus {
		t.Fatalf("sample details missing: ws=%v status=%v", foundWS, foundStatus)
	}
}
