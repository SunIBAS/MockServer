package store

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func countHash(t *testing.T, db *sql.DB, hash string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM cache_entries WHERE key_hash=?`, hash).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func countRule(t *testing.T, db *sql.DB, ruleID string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM cache_entries WHERE rule_id=?`, ruleID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func countVariantOrphan(t *testing.T, db *sql.DB, hash string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM entry_variants WHERE key_hash=?`, hash).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func cacheDBOf(t *testing.T, st *Store, groupID string) *sql.DB {
	t.Helper()
	db, _, err := st.cacheDBForGroup(groupID)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// TestCanonicalDBPathIdentity 路径判重按文件身份：清理、相对段、Windows 大小写都视为同一文件。
func TestCanonicalDBPathIdentity(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "Cache.DB")
	if canonicalDBPath(p) == "" {
		t.Fatal("canonical path should not be empty")
	}
	if !sameDBFile(p, filepath.Join(dir, ".", "Cache.DB")) {
		t.Fatal("dot segment alias should be the same file")
	}
	if !sameDBFile(p, filepath.Join(dir, "sub", "..", "Cache.DB")) {
		t.Fatal("parent segment alias should be the same file")
	}
	// 大小写：Windows 文件系统不区分，其它平台区分。
	caseAlias := filepath.Join(dir, "cache.db")
	got := sameDBFile(p, caseAlias)
	if runtime.GOOS == "windows" && !got {
		t.Fatal("windows case alias should be treated as the same file")
	}
	if runtime.GOOS != "windows" && got {
		t.Fatal("case-sensitive platform must not treat different names as the same file")
	}
	if sameDBFile(p, filepath.Join(dir, "other.db")) {
		t.Fatal("different files must not match")
	}
}

// TestCreateCacheDBRejectsAliases 同一物理文件不允许登记两次（含系统库路径与伴生文件）。
func TestCreateCacheDBRejectsAliases(t *testing.T) {
	st := openTemp(t)
	dir := t.TempDir()
	p := filepath.Join(dir, "sub", "extra.db")
	if _, err := st.CreateCacheDB("extra", p); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateCacheDB("again", filepath.Join(dir, "sub", ".", "extra.db")); !errors.Is(err, ErrDBPathTaken) {
		t.Fatalf("alias path should be rejected, got %v", err)
	}
	if _, err := st.CreateCacheDB("sys", st.sysPath); !errors.Is(err, ErrDBPathTaken) {
		t.Fatalf("system db path should be rejected, got %v", err)
	}
	if _, err := st.CreateCacheDB("wal", p+"-wal"); !errors.Is(err, ErrInvalidDBPath) {
		t.Fatalf("wal sidecar should be rejected, got %v", err)
	}
}

// TestMigrateRejectsSamePhysicalFile 迁移前再次确认源/目标不是同一物理文件。
func TestMigrateRejectsSamePhysicalFile(t *testing.T) {
	st := openTemp(t)
	g, r := setupGroupRule(t, st, "samefile")
	putBatchEntry(t, st, "s1", r.ID, "GET", "GET /samefile/1", "S1")

	def := st.defaultCacheIDOr()
	row, err := st.GetSQLiteDB(def)
	if err != nil {
		t.Fatal(err)
	}
	// 伪造一行「不同 ID、同一文件」的登记（绕过 CreateCacheDB 的判重），验证迁移自身的护栏。
	forgedID := newID()
	forgedPath := filepath.Dir(row.Path) + string(os.PathSeparator) + "." + string(os.PathSeparator) + filepath.Base(row.Path)
	if _, err := st.db.Exec(`INSERT INTO db_files (id,name,path,kind,is_default,created_at) VALUES (?,?,?,?,0,?)`,
		forgedID, "alias", forgedPath, DBKindCache, nowStr()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.MigrateGroupCache(g.ID, forgedID); !errors.Is(err, ErrDBSameFile) {
		t.Fatalf("migrate to same file = %v, want ErrDBSameFile", err)
	}
	// 拒绝后不能留下迁移状态，绑定与源条目也不能变。
	if _, ok := st.MigrationState(); ok {
		t.Fatal("rejected migration must not persist state")
	}
	got, _ := st.GetGroup(g.ID)
	if got.CacheDBID != def {
		t.Fatalf("binding changed after rejection: %q", got.CacheDBID)
	}
	if countHash(t, cacheDBOf(t, st, g.ID), "s1") != 1 {
		t.Fatal("source entry lost after rejected migration")
	}
}

// TestMigrationPendingResumeAndRetarget 中断后可按原目标恢复；改投另一个库必须拒绝。
func TestMigrationPendingResumeAndRetarget(t *testing.T) {
	st := openTemp(t)
	g, r := setupGroupRule(t, st, "pending")
	putBatchEntry(t, st, "p1", r.ID, "GET", "GET /pending/1", "P1")

	dir := t.TempDir()
	b, err := st.CreateCacheDB("b", filepath.Join(dir, "b.db"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.CreateCacheDB("c", filepath.Join(dir, "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	src := st.defaultCacheIDOr()
	// 模拟 A→B 在复制阶段中断：意图已持久化，数据仍在 A。
	if err := st.saveMigrationState(&MigrationState{
		GroupID: g.ID, SourceDBID: src, TargetDBID: b.ID, Phase: migratePhaseCopy,
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.MigrateGroupCache(g.ID, c.ID); !errors.Is(err, ErrMigratePending) {
		t.Fatalf("retarget while pending = %v, want ErrMigratePending", err)
	}
	// 待恢复迁移引用的分组不能被删除（即使它暂时没有规则），否则恢复时无处改绑。
	if err := st.DeleteGroup(g.ID); !errors.Is(err, ErrMigratePending) {
		t.Fatalf("delete group while pending = %v, want ErrMigratePending", err)
	}
	if _, _, err := st.MigrateGroupCache(g.ID, b.ID); err != nil {
		t.Fatalf("resume via same target failed: %v", err)
	}
	if _, ok := st.MigrationState(); ok {
		t.Fatal("migration state should be cleared after success")
	}
	got, _ := st.GetGroup(g.ID)
	if got.CacheDBID != b.ID {
		t.Fatalf("binding = %q, want %q", got.CacheDBID, b.ID)
	}
	if countHash(t, cacheDBOf(t, st, g.ID), "p1") != 1 {
		t.Fatal("entry missing in target after resume")
	}
	srcDB, _, err := st.touchCache(src)
	if err != nil {
		t.Fatal(err)
	}
	if countHash(t, srcDB, "p1") != 0 {
		t.Fatal("source should be cleaned after successful resume")
	}
	if _, _, err := st.ResumeMigration(); !errors.Is(err, ErrNoMigration) {
		t.Fatalf("resume with no state = %v, want ErrNoMigration", err)
	}
}

// TestFailedMigrationKeepsSourceAndBinding 目标打不开时失败，源数据、旧绑定与可恢复状态都保留。
func TestFailedMigrationKeepsSourceAndBinding(t *testing.T) {
	st := openTemp(t)
	g, r := setupGroupRule(t, st, "failkeep")
	putBatchEntry(t, st, "f1", r.ID, "GET", "GET /failkeep/1", "F1")
	src := st.defaultCacheIDOr()

	badPath := filepath.Join(t.TempDir(), "isdir.db")
	if err := os.Mkdir(badPath, 0o755); err != nil {
		t.Fatal(err)
	}
	badID := newID()
	if _, err := st.db.Exec(`INSERT INTO db_files (id,name,path,kind,is_default,created_at) VALUES (?,?,?,?,0,?)`,
		badID, "bad", badPath, DBKindCache, nowStr()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.MigrateGroupCache(g.ID, badID); err == nil {
		t.Fatal("migration to unreadable target should fail")
	}
	got, _ := st.GetGroup(g.ID)
	if got.CacheDBID != src {
		t.Fatalf("binding changed on failure: %q", got.CacheDBID)
	}
	srcDB, _, err := st.touchCache(src)
	if err != nil {
		t.Fatal(err)
	}
	if countHash(t, srcDB, "f1") != 1 {
		t.Fatal("source entry lost on failed migration")
	}
	stt, ok := st.MigrationState()
	if !ok {
		t.Fatal("failed migration should keep its state for resume")
	}
	if stt.TargetDBID != badID {
		t.Fatalf("pending target = %q, want %q", stt.TargetDBID, badID)
	}
}

// TestUpdateGroupAndRuleMigrateCache 改绑分组与规则换组都先搬缓存再改归属。
func TestUpdateGroupAndRuleMigrateCache(t *testing.T) {
	st := openTemp(t)
	g1, r1 := setupGroupRule(t, st, "one")

	extra, err := st.CreateCacheDB("extra", filepath.Join(t.TempDir(), "extra.db"))
	if err != nil {
		t.Fatal(err)
	}
	putBatchEntry(t, st, "m1", r1.ID, "GET", "GET /one/m1", "M1")
	if _, err := st.CreateVariant("m1", "original", "副本"); err != nil {
		t.Fatal(err)
	}

	// 通过 UpdateGroup 改绑：缓存与副本搬到 extra，旧库清空。
	got, err := st.GetGroup(g1.ID)
	if err != nil {
		t.Fatal(err)
	}
	got.CacheDBID = extra.ID
	if err := st.UpdateGroup(got); err != nil {
		t.Fatal(err)
	}
	target := cacheDBOf(t, st, g1.ID)
	if countHash(t, target, "m1") != 1 || countVariantOrphan(t, target, "m1") != 1 {
		t.Fatal("entry/variant missing in target after group bind change")
	}
	srcDB, _, err := st.touchCache(st.defaultCacheIDOr())
	if err != nil {
		t.Fatal(err)
	}
	if countHash(t, srcDB, "m1") != 0 {
		t.Fatal("source db still has entry after group bind change")
	}

	// 规则换到另一个分组：缓存跟着走，旧分组库不再保留该规则条目。
	g2, _ := setupGroupRule(t, st, "two")
	r1.GroupID = g2.ID
	if err := st.UpdateRule(r1); err != nil {
		t.Fatal(err)
	}
	if countHash(t, target, "m1") != 0 {
		t.Fatal("old group db still has rule entry after moving rule")
	}
	if countHash(t, cacheDBOf(t, st, g2.ID), "m1") != 1 {
		t.Fatal("entry did not follow rule into new group")
	}
	if _, err := st.GetEntry("m1"); err != nil {
		t.Fatalf("entry unreadable after rule move: %v", err)
	}
}

// TestDeleteRuleAndFlushCoverAllCacheDBs 删除规则与按规则清空都必须扫全部缓存库。
func TestDeleteRuleAndFlushCoverAllCacheDBs(t *testing.T) {
	st := openTemp(t)
	g, r := setupGroupRule(t, st, "allcache")
	extra, err := st.CreateCacheDB("extra", filepath.Join(t.TempDir(), "extra.db"))
	if err != nil {
		t.Fatal(err)
	}
	putBatchEntry(t, st, "c1", r.ID, "GET", "GET /allcache/c1", "C1")
	if _, err := st.CreateVariant("c1", "original", "副本"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.MigrateGroupCache(g.ID, extra.ID); err != nil {
		t.Fatal(err)
	}
	// 模拟历史分叉：把条目与副本再复制回旧库，形成两个物理副本。
	srcDB, _, err := st.touchCache(st.defaultCacheIDOr())
	if err != nil {
		t.Fatal(err)
	}
	dstDB := cacheDBOf(t, st, g.ID)
	if err := copyEntriesBetween(dstDB, srcDB, r.ID); err != nil {
		t.Fatal(err)
	}
	if countHash(t, srcDB, "c1") != 1 || countHash(t, dstDB, "c1") != 1 {
		t.Fatal("setup: duplicate entry expected in both dbs")
	}

	n, err := st.Flush(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("flush deleted %d, want 2 (both dbs)", n)
	}
	for _, db := range []*sql.DB{srcDB, dstDB} {
		if countRule(t, db, r.ID) != 0 || countVariantOrphan(t, db, "c1") != 0 {
			t.Fatal("flush left entries or variants behind")
		}
	}

	// 再写入两份，DeleteRule 必须全清并删掉规则行。
	putBatchEntry(t, st, "c1", r.ID, "GET", "GET /allcache/c1", "C1")
	if err := copyEntriesBetween(dstDB, srcDB, r.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteRule(r.ID); err != nil {
		t.Fatal(err)
	}
	for _, db := range []*sql.DB{srcDB, dstDB} {
		if countRule(t, db, r.ID) != 0 || countVariantOrphan(t, db, "c1") != 0 {
			t.Fatal("DeleteRule left cache behind in some db")
		}
	}
	if _, err := st.GetRule(r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rule still exists: %v", err)
	}
}

// TestEntryRoutingUsesActualLocation 条目实际位置与绑定不一致时，详情/命中/删除仍按同一份数据工作。
func TestEntryRoutingUsesActualLocation(t *testing.T) {
	st := openTemp(t)
	_, r := setupGroupRule(t, st, "route")
	putBatchEntry(t, st, "r1", r.ID, "GET", "GET /route/r1", "R1")

	extra, err := st.CreateCacheDB("extra", filepath.Join(t.TempDir(), "extra.db"))
	if err != nil {
		t.Fatal(err)
	}
	defDB, _, err := st.touchCache(st.defaultCacheIDOr())
	if err != nil {
		t.Fatal(err)
	}
	extraDB, _, err := st.touchCache(extra.ID)
	if err != nil {
		t.Fatal(err)
	}
	// 绑定仍指向默认库，但把唯一条目挪到 extra：模拟迁移中断后的历史分叉。
	if err := copyEntriesBetween(defDB, extraDB, r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := defDB.Exec(`DELETE FROM cache_entries WHERE key_hash='r1'`); err != nil {
		t.Fatal(err)
	}
	before := st.InconsistencyCount()
	if _, err := st.GetEntry("r1"); err != nil {
		t.Fatalf("entry in actual db should stay readable: %v", err)
	}
	if st.InconsistencyCount() <= before {
		t.Fatal("expected inconsistency diagnostic to be recorded")
	}
	// 列表也能看到（不因绑定不同而 404）。
	if list, total, err := st.ListEntries("", "", 50, 0); err != nil || total == 0 || len(list) == 0 {
		t.Fatalf("list entries = %d/%d err=%v", len(list), total, err)
	}
	// 命中计数累加在条目实际所在的库。
	st.IncrementHit("r1")
	var hits int
	if err := extraDB.QueryRow(`SELECT hits FROM cache_entries WHERE key_hash='r1'`).Scan(&hits); err != nil || hits != 1 {
		t.Fatalf("hits = %d err=%v, want 1 in actual db", hits, err)
	}
	// 删除按实际位置清理，详情随之 404。
	if err := st.DeleteEntry("r1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetEntry("r1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("entry should be gone, got %v", err)
	}
	if countHash(t, extraDB, "r1") != 0 {
		t.Fatal("delete left entry in actual db")
	}
}

// TestDefaultCacheDBMaterializedAndStable 默认库只影响以后新建的分组；空绑定按默认库物化。
func TestDefaultCacheDBMaterializedAndStable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	g1 := &Group{Name: "first", Slug: "first"}
	if err := st.CreateGroup(g1); err != nil {
		t.Fatal(err)
	}
	def1 := st.defaultCacheIDOr()
	if g1.CacheDBID != def1 || g1.CacheDBID == "" {
		t.Fatalf("new group binding = %q, want %q", g1.CacheDBID, def1)
	}
	extra, err := st.CreateCacheDB("extra", filepath.Join(dir, "extra.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetDefaultCacheDB(extra.ID, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetGroup(g1.ID); got.CacheDBID != def1 {
		t.Fatalf("existing group binding drifted to %q", got.CacheDBID)
	}
	g2 := &Group{Name: "second", Slug: "second"}
	if err := st.CreateGroup(g2); err != nil {
		t.Fatal(err)
	}
	if g2.CacheDBID != extra.ID {
		t.Fatalf("new group binding = %q, want new default %q", g2.CacheDBID, extra.ID)
	}
	if st.defaultCacheIDOr() != extra.ID {
		t.Fatal("default cache id not updated in memory")
	}

	// 历史空绑定：切换默认库必须先预览/确认，确认后也不改已有绑定。
	if _, err := st.db.Exec(`UPDATE groups SET cache_db_id='' WHERE id=?`, g2.ID); err != nil {
		t.Fatal(err)
	}
	impact, err := st.DefaultCacheImpact(def1)
	if err != nil {
		t.Fatal(err)
	}
	if impact.Groups != 1 {
		t.Fatalf("impact groups = %d, want 1", impact.Groups)
	}
	if err := st.SetDefaultCacheDB(def1, false); !errors.Is(err, ErrDefaultConfirm) {
		t.Fatalf("unconfirmed switch = %v, want ErrDefaultConfirm", err)
	}
	if st.defaultCacheIDOr() != extra.ID {
		t.Fatal("failed switch must not change default in memory")
	}
	if err := st.SetDefaultCacheDB(def1, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetGroup(g1.ID); got.CacheDBID != def1 {
		t.Fatalf("group binding changed by default switch: %q", got.CacheDBID)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	// 重开：空绑定物化为当时的默认库，切换默认库不会让缓存静默漂移。
	st2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	if got, _ := st2.GetGroup(g2.ID); got.CacheDBID != def1 {
		t.Fatalf("materialized binding = %q, want %q", got.CacheDBID, def1)
	}
}

// TestCacheWritesRejectedWhileMigrating 迁移期间缓存写入被明确拒绝，结束后恢复。
func TestCacheWritesRejectedWhileMigrating(t *testing.T) {
	st := openTemp(t)
	_, r := setupGroupRule(t, st, "busy")
	putBatchEntry(t, st, "b1", r.ID, "GET", "GET /busy/1", "B1")
	extra, err := st.CreateCacheDB("extra", filepath.Join(t.TempDir(), "extra.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.beginMigration(); err != nil {
		t.Fatal(err)
	}
	err = st.PutEntry(&PutEntry{KeyHash: "b2", RuleID: r.ID, Method: "GET", Status: 200, Body: []byte("B2")})
	if !errors.Is(err, ErrMigrateBusy) {
		st.endMigration()
		t.Fatalf("PutEntry during migration = %v, want ErrMigrateBusy", err)
	}
	if _, err := st.Flush(r.ID); !errors.Is(err, ErrMigrateBusy) {
		st.endMigration()
		t.Fatalf("Flush during migration = %v, want ErrMigrateBusy", err)
	}
	// 删库登记同样必须等在途迁移/写入结束。
	if err := st.DeleteCacheDB(extra.ID); !errors.Is(err, ErrMigrateBusy) {
		st.endMigration()
		t.Fatalf("DeleteCacheDB during migration = %v, want ErrMigrateBusy", err)
	}
	// 导入缓存也不能写进正在搬离的源库。
	if err := st.ImportEntry(&ImportedEntry{KeyHash: "b3", RuleID: r.ID, Method: "GET", Status: 200}, nil); !errors.Is(err, ErrMigrateBusy) {
		st.endMigration()
		t.Fatalf("ImportEntry during migration = %v, want ErrMigrateBusy", err)
	}
	// 过期清理同样不能与复制/校验交叉。
	if _, err := st.PurgeExpired(); !errors.Is(err, ErrMigrateBusy) {
		st.endMigration()
		t.Fatalf("PurgeExpired during migration = %v, want ErrMigrateBusy", err)
	}
	st.endMigration()

	putBatchEntry(t, st, "b2", r.ID, "GET", "GET /busy/2", "B2")
	if _, err := st.GetEntry("b2"); err != nil {
		t.Fatalf("write should succeed after migration: %v", err)
	}
}

// TestDefaultCacheIDConcurrent 默认库读写与切换在并发下保持一致（配合 -race）。
func TestDefaultCacheIDConcurrent(t *testing.T) {
	st := openTemp(t)
	dir := t.TempDir()
	a, err := st.CreateCacheDB("a", filepath.Join(dir, "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.CreateCacheDB("b", filepath.Join(dir, "b.db"))
	if err != nil {
		t.Fatal(err)
	}
	def := st.defaultCacheIDOr()

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				_ = st.defaultCacheIDOr()
				target := a
				if (i+j)%2 == 0 {
					target = b
				}
				_ = st.SetDefaultCacheDB(target.ID, true)
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 20; j++ {
			_ = st.defaultCacheIDOr()
			_, _ = st.ListSQLiteDBs()
		}
	}()
	wg.Wait()
	// 并发切换后，内存默认值必须与库内默认值一致。
	var dbDefault string
	if err := st.db.QueryRow(`SELECT id FROM db_files WHERE kind='cache' AND is_default=1`).Scan(&dbDefault); err != nil {
		t.Fatal(err)
	}
	if got := st.defaultCacheIDOr(); got != dbDefault {
		t.Fatalf("in-memory default = %q, db default = %q", got, dbDefault)
	}
	if err := st.SetDefaultCacheDB(def, true); err != nil {
		t.Fatal(err)
	}
	if got := st.defaultCacheIDOr(); got != def {
		t.Fatalf("default after restore = %q, want %q", got, def)
	}
}

// TestSQLitePragmas 实测各库 PRAGMA：WAL、busy_timeout，系统库 FULL、缓存库 NORMAL。
func TestSQLitePragmas(t *testing.T) {
	st := openTemp(t)
	g, r := setupGroupRule(t, st, "pragma")
	putBatchEntry(t, st, "g1", r.ID, "GET", "GET /pragma/1", "G1")
	cacheDB := cacheDBOf(t, st, g.ID)

	check := func(name string, db *sql.DB, wantSync int64) {
		t.Helper()
		var mode string
		if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
			t.Fatalf("%s journal_mode: %v", name, err)
		}
		if !strings.EqualFold(mode, "wal") {
			t.Errorf("%s journal_mode = %q, want wal", name, mode)
		}
		var busy int64
		if err := db.QueryRow(`PRAGMA busy_timeout`).Scan(&busy); err != nil {
			t.Fatalf("%s busy_timeout: %v", name, err)
		}
		if busy != 5000 {
			t.Errorf("%s busy_timeout = %d, want 5000", name, busy)
		}
		var sync int64
		if err := db.QueryRow(`PRAGMA synchronous`).Scan(&sync); err != nil {
			t.Fatalf("%s synchronous: %v", name, err)
		}
		if sync != wantSync {
			t.Errorf("%s synchronous = %d, want %d", name, sync, wantSync)
		}
	}
	check("system", st.db, 2)  // FULL
	check("cache", cacheDB, 1) // NORMAL
}

// TestLegacySplitCopiesAndDoesNotOverwrite 旧单库拆分：缺的复制、已有的不覆盖、完成后删旧表。
func TestLegacySplitCopiesAndDoesNotOverwrite(t *testing.T) {
	dir := t.TempDir()
	sysPath := filepath.Join(dir, "system.db")

	st, err := Open(sysPath)
	if err != nil {
		t.Fatal(err)
	}
	g, r := setupGroupRule(t, st, "legacy")
	putBatchEntry(t, st, "keep", r.ID, "GET", "GET /legacy/keep", "CURRENT")
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	// 在系统库里重建旧版缓存表：keep 与目标库内容不同，old-only 只在旧库。
	raw, err := openSQLite(sysPath, systemSchema)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(cacheSchema); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	insert := `INSERT INTO cache_entries
		(key_hash,rule_id,method,key_display,target_url,status,content_type,resp_headers,req_headers,body,req_body,req_body_total,body_size,created_at,expires_at,hits,vars,sse_delays,priority)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`
	if _, err := raw.Exec(insert, "keep", r.ID, "GET", "GET /legacy/keep", "http://up/legacy/keep", 200, "",
		"{}", "{}", []byte("LEGACY"), []byte{}, 0, len("LEGACY"), nowStr(), nil, 0, "{}", "", 0); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	if _, err := raw.Exec(insert, "old-only", r.ID, "GET", "GET /legacy/old", "http://up/legacy/old", 200, "",
		"{}", "{}", []byte("OLD"), []byte{}, 0, len("OLD"), nowStr(), nil, 0, "{}", "", 0); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	raw.Close()

	re, err := Open(sysPath)
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close()
	if tableExists(re.db, "cache_entries") || tableExists(re.db, "entry_variants") {
		t.Fatal("system db should not keep cache tables after split")
	}
	keep, err := re.GetEntry("keep")
	if err != nil {
		t.Fatalf("existing entry lost: %v", err)
	}
	if string(keep.Body) != "CURRENT" {
		t.Fatalf("legacy split overwrote target entry: %q", keep.Body)
	}
	old, err := re.GetEntry("old-only")
	if err != nil {
		t.Fatalf("legacy-only entry not copied: %v", err)
	}
	if string(old.Body) != "OLD" {
		t.Fatalf("legacy-only body = %q", old.Body)
	}
	_ = g
}
