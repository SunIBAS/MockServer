package store

import (
	"testing"
	"time"
)

func TestPutEntryPreservesCreatedAt(t *testing.T) {
	st := openTemp(t)
	e := &PutEntry{
		KeyHash: "k1", RuleID: "r1", Method: "GET", Status: 200,
		Body: []byte("v1"), ReqBody: []byte("req"),
	}
	if err := st.PutEntry(e); err != nil {
		t.Fatal(err)
	}
	first, err := st.GetEntry("k1")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	e.Body = []byte("v2")
	if err := st.PutEntry(e); err != nil {
		t.Fatal(err)
	}
	second, err := st.GetEntry("k1")
	if err != nil {
		t.Fatal(err)
	}
	if first.CreatedAt != second.CreatedAt {
		t.Errorf("覆盖写入不应刷新 created_at: %q → %q", first.CreatedAt, second.CreatedAt)
	}
	if string(second.Body) != "v2" {
		t.Errorf("body = %q, want v2", second.Body)
	}
}

func TestPutEntryReqBodyTotal(t *testing.T) {
	st := openTemp(t)
	// 请求体入库时被截断到 64KB，原始大小单独记录。
	if err := st.PutEntry(&PutEntry{
		KeyHash: "k2", RuleID: "r1", Method: "POST", Status: 200,
		Body: []byte("resp"), ReqBody: []byte("abc"), ReqBodyTotal: 100000,
	}); err != nil {
		t.Fatal(err)
	}
	e, err := st.GetEntry("k2")
	if err != nil {
		t.Fatal(err)
	}
	if e.ReqBodySize != 100000 {
		t.Errorf("req body size = %d, want 100000（原始长度）", e.ReqBodySize)
	}
	list, _, err := st.ListEntries("", "", 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ReqBodySize != 100000 {
		t.Errorf("列表中的请求体大小 = %+v", list)
	}
}

func TestPurgeExpired(t *testing.T) {
	st := openTemp(t)
	for _, k := range []string{"live", "stale", "forever"} {
		if err := st.PutEntry(&PutEntry{KeyHash: k, RuleID: "r1", Method: "GET", Status: 200, Body: []byte("x")}); err != nil {
			t.Fatal(err)
		}
	}
	// 直接改库模拟过期：stale 已过期，live 未来过期，forever 永不过期。
	// 缓存表在默认缓存库中，不在系统库。
	cdb, _, err := st.touchCache(st.defaultCacheIDOr())
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano)
	if _, err := cdb.Exec(`UPDATE cache_entries SET expires_at=? WHERE key_hash=?`, past, "stale"); err != nil {
		t.Fatal(err)
	}
	if _, err := cdb.Exec(`UPDATE cache_entries SET expires_at=? WHERE key_hash=?`, future, "live"); err != nil {
		t.Fatal(err)
	}

	n, err := st.PurgeExpired()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("purged = %d, want 1", n)
	}
	if _, err := st.GetEntry("stale"); err == nil {
		t.Error("过期条目应被删除")
	}
	if _, err := st.GetEntry("live"); err != nil {
		t.Errorf("未过期条目不应被删: %v", err)
	}
	if _, err := st.GetEntry("forever"); err != nil {
		t.Errorf("永不过期条目不应被删: %v", err)
	}
}

func TestSearchEscapesLikeWildcards(t *testing.T) {
	st := openTemp(t)
	for _, k := range []string{"a100%b", "a100xb", "a100_b", "plain"} {
		if err := st.PutEntry(&PutEntry{KeyHash: k, RuleID: "r1", Method: "GET", Status: 200, KeyDisplay: k, Body: []byte("x")}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		q    string
		want int64
	}{
		{"100%", 1},
		{"100_", 1},
		{"100", 3},
	} {
		_, total, err := st.ListEntries("", c.q, 10, 0)
		if err != nil {
			t.Fatal(err)
		}
		if total != c.want {
			t.Errorf("搜索 %q 命中 %d 条，want %d", c.q, total, c.want)
		}
	}
}

func TestRuleGenerationAndWSUpdate(t *testing.T) {
	st := openTemp(t)
	ru := &Rule{Name: "ws", Enabled: true, Methods: []string{"*"},
		LocalPath: "/ws", TargetURL: "http://127.0.0.1:9/ws"}
	gen0 := st.RuleGeneration()
	if err := st.CreateRule(ru); err != nil {
		t.Fatal(err)
	}
	gen1 := st.RuleGeneration()
	if gen1 == gen0 {
		t.Fatal("新建规则应递增版本号")
	}
	if err := st.UpdateRuleWS(ru.ID, &WSSpec{Enabled: true, Groups: []WSGroup{{Match: "exact", Value: "hi"}}}); err != nil {
		t.Fatal(err)
	}
	if st.RuleGeneration() == gen1 {
		t.Error("更新 WS 配置应递增版本号")
	}
	got, err := st.GetRule(ru.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.WS == nil || !got.WS.Enabled || len(got.WS.Groups) != 1 {
		t.Errorf("ws_spec 未写入: %+v", got.WS)
	}
	if got.Name != "ws" || got.LocalPath != "/ws" {
		t.Errorf("UpdateRuleWS 不应改动其他字段: %+v", got)
	}
	if err := st.UpdateRuleWS("nope", &WSSpec{}); err != ErrNotFound {
		t.Errorf("不存在的规则应返回 ErrNotFound，实际 %v", err)
	}
}
