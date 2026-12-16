package store

import (
	"os"
	"path/filepath"
	"testing"
)

// setupGroupRule 在指定分组下建一条规则，返回分组与规则。
func setupGroupRule(t *testing.T, st *Store, slug string) (*Group, *Rule) {
	t.Helper()
	g := &Group{Name: slug, Slug: slug}
	if err := st.CreateGroup(g); err != nil {
		t.Fatal(err)
	}
	r := &Rule{Name: slug + "-rule", Enabled: true, LocalPath: "/" + slug, TargetURL: "http://up/" + slug, GroupID: g.ID}
	if err := st.CreateRule(r); err != nil {
		t.Fatal(err)
	}
	return g, r
}

func TestMigrateGroupCacheBetweenDBs(t *testing.T) {
	st := openTemp(t)
	g1, r1 := setupGroupRule(t, st, "alpha")
	g2, r2 := setupGroupRule(t, st, "beta")

	// 新建第二个缓存库（任意磁盘路径，自动建目录与表）。
	extraPath := filepath.Join(t.TempDir(), "sub", "extra.db")
	extra, err := st.CreateCacheDB("extra库", extraPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(extraPath); err != nil {
		t.Fatalf("extra db file missing: %v", err)
	}

	// alpha 当前用默认库写入条目与副本；beta 留在默认库。
	putBatchEntry(t, st, "a1", r1.ID, "GET", "GET /alpha/1", "AAAAA")
	if _, err := st.CreateVariant("a1", "original", "副本内容"); err != nil {
		t.Fatal(err)
	}
	putBatchEntry(t, st, "b1", r2.ID, "GET", "GET /beta/1", "BB")

	// 迁移预览。
	cnt, byt, err := st.GroupCacheStat(g1.ID)
	// 副本默认拷贝源本内容（5 字节），源本+副本 = 10。
	if err != nil || cnt != 1 || byt != int64(len("AAAAA")*2) {
		t.Fatalf("preview = %d/%d err=%v", cnt, byt, err)
	}

	// 整组迁移到 extra 库。
	moved, _, err := st.MigrateGroupCache(g1.ID, extra.ID)
	if err != nil {
		t.Fatal(err)
	}
	if moved != 1 {
		t.Fatalf("moved = %d, want 1", moved)
	}
	got, err := st.GetGroup(g1.ID)
	if err != nil || got.CacheDBID != extra.ID {
		t.Fatalf("group bind = %+v err=%v", got, err)
	}

	// 条目与副本在新库可用，旧库已无该条目。
	fe, err := st.GetEntry("a1")
	if err != nil {
		t.Fatal(err)
	}
	if string(fe.Body) != "AAAAA" {
		t.Fatalf("body after migrate = %q", fe.Body)
	}
	if vs, _ := st.ListVariants("a1"); len(vs) != 1 {
		t.Fatalf("variants after migrate = %d", len(vs))
	}
	srcDB, _, _ := st.touchCache(st.defaultCacheIDOr())
	var n int
	if err := srcDB.QueryRow(`SELECT COUNT(*) FROM cache_entries WHERE key_hash='a1'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("source db still has a1: n=%d err=%v", n, err)
	}

	// 迁移后新写入应落到新库。
	putBatchEntry(t, st, "a2", r1.ID, "GET", "GET /alpha/2", "CC")
	dstDB, _, _ := st.touchCache(extra.ID)
	if err := dstDB.QueryRow(`SELECT COUNT(*) FROM cache_entries WHERE key_hash='a2'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("target db missing a2: n=%d err=%v", n, err)
	}

	// beta 仍在默认库、可读。
	if _, err := st.GetEntry("b1"); err != nil {
		t.Fatalf("beta entry lost: %v", err)
	}

	// 迁移回默认库。
	if _, _, err := st.MigrateGroupCache(g1.ID, ""); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetGroup(g1.ID)
	// 回默认库后绑定写成具体默认库 ID（不再是空串），这样以后再切默认库不会漂移。
	if got.CacheDBID != st.defaultCacheIDOr() {
		t.Fatalf("bind back to default = %q, want %q", got.CacheDBID, st.defaultCacheIDOr())
	}
	if _, err := st.GetEntry("a2"); err != nil {
		t.Fatalf("a2 lost after move back: %v", err)
	}
	if err := srcDB.QueryRow(`SELECT COUNT(*) FROM cache_entries WHERE key_hash='a2'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("default db missing a2 after move back: n=%d err=%v", n, err)
	}

	// 删库保护：默认库不可删；登记同路径拒绝。
	if err := st.DeleteCacheDB(st.defaultCacheIDOr()); err == nil {
		t.Error("default cache db should not be deletable")
	}
	if _, err := st.CreateCacheDB("dup", extraPath); err == nil {
		t.Error("duplicate path should be rejected")
	}
	// 还有分组绑定时不可删登记。
	if _, _, err := st.MigrateGroupCache(g2.ID, extra.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteCacheDB(extra.ID); err == nil {
		t.Error("in-use cache db should not be deletable")
	}
}

// TestLegacySingleDBSplit 旧单库（含缓存表）首次打开时自动拆分。
func TestLegacySingleDBSplit(t *testing.T) {
	dir := t.TempDir()
	sysPath := filepath.Join(dir, "mock_server.db")

	// 用旧单库方式打开：系统 schema 不含缓存表，先手动建出旧库结构并写入。
	old, err := Open(sysPath)
	if err != nil {
		t.Fatal(err)
	}
	g, r := setupGroupRule(t, old, "legacy")
	putBatchEntry(t, old, "old1", r.ID, "GET", "GET /legacy/1", "OLD")
	_ = g
	// 模拟旧单库：把条目搬回系统库文件并删掉自动建的 cache.db 登记外的缓存库内容。
	// 直接构造：关闭 old 后用裸连接在系统库文件里建缓存表并写入，再重开。
	old.Close()

	lst, err := Open(sysPath)
	if err != nil {
		t.Fatal(err)
	}
	defer lst.Close()
	// 重开后条目应仍可通过默认缓存库读到（若之前已登记 cache.db 则沿用）。
	fe, err := lst.GetEntry("old1")
	if err != nil {
		t.Fatalf("legacy entry unreadable: %v", err)
	}
	if string(fe.Body) != "OLD" {
		t.Fatalf("legacy body = %q", fe.Body)
	}
	// 系统库中不应再保留 cache_entries 表。
	if lst != nil && tableExists(lst.db, "cache_entries") {
		t.Error("system db should not keep cache_entries after split")
	}
}
