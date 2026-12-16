package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

// 存储层错误。
var (
	ErrNotFound      = errors.New("not found")
	ErrGroupNotEmpty = errors.New("group still contains rules")
	ErrSlugTaken     = errors.New("group slug already exists")
	ErrInvalidSlug   = errors.New("group slug must be lowercase letters, digits or dashes")
	ErrDBNotFound    = errors.New("sqlite database not found")
	ErrDBDefault     = errors.New("default database cannot be deleted or changed")
	ErrDBInUse       = errors.New("database still has groups bound to it")
	ErrDBPathTaken   = errors.New("database path already registered")
	ErrInvalidDBPath = errors.New("invalid sqlite path")
	ErrMigrateBusy   = errors.New("another migration is already running")
	// ErrDBSameFile 表示源库与目标库解析后是同一个物理文件，迁移会自覆盖并删掉数据。
	ErrDBSameFile = errors.New("source and target database are the same file")
	// ErrMigratePending 表示该分组已有未完成的迁移，且目标与本次请求不同。
	ErrMigratePending = errors.New("a migration for this group is pending")
	// ErrNoMigration 表示没有可恢复的迁移。
	ErrNoMigration = errors.New("no pending migration")
	// ErrDefaultConfirm 表示切换默认库会影响尚未绑定库的分组，需要显式确认。
	ErrDefaultConfirm = errors.New("switching default database affects unbound groups")
)

type cacheDBHandle struct {
	info   SQLiteDB
	db     *sql.DB
	closed bool
}

// Store SQLite 存储。s.db 为系统库；缓存按分组绑定到 s.caches 中的缓存库。
type Store struct {
	db      *sql.DB // 系统库
	sysPath string
	gen     atomic.Int64 // 规则版本号：任何规则变更都会递增，供调用方缓存编译结果

	mu        sync.RWMutex
	caches    map[string]*cacheDBHandle // id → 句柄，每库固定 1 个连接（见 openSQLite）
	defCache  string                    // 默认缓存库 id（读写均经 s.mu）
	migrating bool

	// migrateGate 把「缓存写入」与「迁移/搬移」隔开：
	// 写操作 TryRLock，迁移 TryLock。写操作拿不到读锁即返回 ErrMigrateBusy，
	// 既不阻塞请求，也不会在复制完成后再往源库写字导致条目滞留旧库。
	migrateGate sync.RWMutex

	// 路由诊断：条目物理位置与分组绑定不一致的次数（最近一次详情见日志）。
	inconsistent atomic.Int64
}

// beginCacheWrite 为一次缓存写入取得迁移互斥；迁移进行中直接失败（调用方按忙处理）。
func (s *Store) beginCacheWrite() error {
	if !s.migrateGate.TryRLock() {
		return ErrMigrateBusy
	}
	return nil
}

func (s *Store) endCacheWrite() { s.migrateGate.RUnlock() }

// RuleGeneration 返回当前规则版本号；规则增删改后递增。
// 调用方（如代理解析器）以它判断本地缓存的规则与编译结果是否过期。
func (s *Store) RuleGeneration() int64 { return s.gen.Load() }

func (s *Store) bumpRules() { s.gen.Add(1) }

const systemSchema = `
CREATE TABLE IF NOT EXISTS groups (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	slug TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	cache_db_id TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS db_files (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	path TEXT NOT NULL UNIQUE,
	kind TEXT NOT NULL,
	is_default INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS rules (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	enabled INTEGER NOT NULL DEFAULT 1,
	priority INTEGER NOT NULL DEFAULT 0,
	methods TEXT NOT NULL DEFAULT '["*"]',
	local_path TEXT NOT NULL,
	target_url TEXT NOT NULL,
	query_mode TEXT NOT NULL DEFAULT 'merge',
	cache_enabled INTEGER NOT NULL DEFAULT 1,
	cache_ttl INTEGER NOT NULL DEFAULT 0,
	cache_status TEXT NOT NULL DEFAULT '[]',
	key_parts TEXT NOT NULL DEFAULT '[]',
	spec_version INTEGER NOT NULL DEFAULT 0,
	mock_spec TEXT NOT NULL DEFAULT '',
	upstream_spec TEXT NOT NULL DEFAULT '',
	examples TEXT NOT NULL DEFAULT '{}',
	allow_match_only INTEGER NOT NULL DEFAULT 0,
	builtin INTEGER NOT NULL DEFAULT 0,
	group_id TEXT NOT NULL DEFAULT '',
	mode TEXT NOT NULL DEFAULT 'normal',
	sse_replay TEXT NOT NULL DEFAULT 'burst',
	fallback TEXT NOT NULL DEFAULT '',
	ws_spec TEXT NOT NULL DEFAULT '',
	mock_response TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS request_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ts TEXT NOT NULL,
	method TEXT NOT NULL,
	path TEXT NOT NULL DEFAULT '',
	query TEXT NOT NULL DEFAULT '',
	rule_id TEXT NOT NULL DEFAULT '',
	rule_name TEXT NOT NULL DEFAULT '',
	cache TEXT NOT NULL DEFAULT '',
	status INTEGER NOT NULL DEFAULT 0,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT '',
	key_hash TEXT NOT NULL DEFAULT '',
	vars TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS idx_logs_ts ON request_logs(ts);
CREATE TABLE IF NOT EXISTS settings (
	k TEXT PRIMARY KEY,
	v TEXT NOT NULL
);
`

const cacheSchema = `
CREATE TABLE IF NOT EXISTS cache_entries (
	key_hash TEXT PRIMARY KEY,
	rule_id TEXT NOT NULL,
	method TEXT NOT NULL,
	key_display TEXT NOT NULL DEFAULT '',
	target_url TEXT NOT NULL DEFAULT '',
	status INTEGER NOT NULL,
	content_type TEXT NOT NULL DEFAULT '',
	resp_headers TEXT NOT NULL DEFAULT '{}',
	req_headers TEXT NOT NULL DEFAULT '{}',
	body BLOB,
	req_body BLOB,
	req_body_total INTEGER NOT NULL DEFAULT 0,
	body_size INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	expires_at TEXT,
	hits INTEGER NOT NULL DEFAULT 0,
	vars TEXT NOT NULL DEFAULT '{}',
	sse_delays TEXT NOT NULL DEFAULT '',
	priority INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_entries_rule ON cache_entries(rule_id);
CREATE INDEX IF NOT EXISTS idx_entries_created ON cache_entries(created_at);
CREATE TABLE IF NOT EXISTS entry_variants (
	id TEXT PRIMARY KEY,
	key_hash TEXT NOT NULL,
	name TEXT NOT NULL,
	status INTEGER NOT NULL,
	content_type TEXT NOT NULL DEFAULT '',
	resp_headers TEXT NOT NULL DEFAULT '{}',
	body BLOB,
	body_size INTEGER NOT NULL DEFAULT 0,
	sse_delays TEXT NOT NULL DEFAULT '',
	priority INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_variants_key ON entry_variants(key_hash);
`

// absSQLitePath 把路径解析为绝对路径并建好父目录；任意磁盘路径均可。
func absSQLitePath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" || len(path) > 1024 || strings.Contains(path, "\x00") {
		return "", ErrInvalidDBPath
	}
	lower := strings.ToLower(path)
	for _, suf := range []string{"-wal", "-shm", "-journal"} {
		if strings.HasSuffix(lower, suf) {
			return "", ErrInvalidDBPath
		}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if dir := filepath.Dir(abs); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
	}
	return abs, nil
}

// openSQLite 打开一个物理库；每库固定 1 个连接，连接数 = 库文件数，不随请求量增长。
// 缓存库用 synchronous=NORMAL（可接受断电丢最近写入，优先吞吐）。
func openSQLite(path, schema string) (*sql.DB, error) {
	return openSQLiteSync(path, schema, "NORMAL")
}

// openSQLiteSync 按指定 synchronous 级别打开库。
// 系统库存放规则、分组与配置，使用 FULL 以避免断电丢已提交的编辑。
func openSQLiteSync(path, schema, syncMode string) (*sql.DB, error) {
	dsn := "file:" + filepath.ToSlash(path) + "?cache=shared&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(" + syncMode + ")"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}
	if err := migrateRuntimeColumns(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate runtime data: %w", err)
	}
	return db, nil
}

// Open 打开系统库（-db 指向的旧单库文件），并完成拆分迁移：
// 旧单库里已有缓存时整体平移进默认缓存库（系统库同目录 cache.db），同时登记默认缓存库。
func Open(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		path = filepath.Join("data", "system.db")
	}
	abs, err := absSQLitePath(path)
	if err != nil {
		return nil, err
	}
	db, err := openSQLiteSync(abs, systemSchema, "FULL")
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, sysPath: abs, caches: map[string]*cacheDBHandle{}}
	if err := ensureColumns(db, "groups", []columnDef{{"cache_db_id", `cache_db_id TEXT NOT NULL DEFAULT ''`}}); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrateRuleColumns(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate rules: %w", err)
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_rules_group ON rules(group_id)`); err != nil {
		db.Close()
		return nil, err
	}
	if err := initDatasetsSchema(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("init datasets: %w", err)
	}
	if err := s.ensureSystemDBRow(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.ensureDefaultCacheDB(abs); err != nil {
		db.Close()
		return nil, err
	}
	// 旧单库残留的缓存表：首次启动平移一次（之后系统库不再建缓存表）。
	if tableExists(db, "cache_entries") {
		if err := s.adoptLegacyEntries(db, abs); err != nil {
			db.Close()
			return nil, err
		}
	}
	if err := s.loadCacheRows(); err != nil {
		db.Close()
		return nil, err
	}
	// 历史空绑定分组：升级时把它们固定到当时的默认库，避免以后切换默认库时缓存静默漂移。
	if err := s.materializeGroupBindings(); err != nil {
		db.Close()
		return nil, err
	}
	// 旧单库可能只删掉了 cache_entries 而留下空的 entry_variants，顺手清掉。
	if !tableExists(db, "cache_entries") && tableExists(db, "entry_variants") {
		_, _ = db.Exec(`DROP TABLE IF EXISTS entry_variants`)
	}
	if st, ok := s.MigrationState(); ok {
		log.Printf("检测到未完成的缓存迁移：分组=%s %s → %s（阶段 %s），可调用 POST /admin/api/migrations/resume 恢复",
			st.GroupID, st.SourceDBID, st.TargetDBID, st.Phase)
	}
	return s, nil
}

func tableExists(db *sql.DB, name string) bool {
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n)
	return n > 0
}

func (s *Store) ensureSystemDBRow() error {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM db_files WHERE kind='system' AND is_default=1`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		_, err := s.db.Exec(`UPDATE db_files SET path=? WHERE kind='system' AND is_default=1`, s.sysPath)
		return err
	}
	_, err := s.db.Exec(`INSERT INTO db_files (id,name,path,kind,is_default,created_at) VALUES (?,?,?,?,1,?)`,
		newID(), "系统库（分组/规则/日志）", s.sysPath, DBKindSystem, nowStr())
	return err
}

// findDBByPath 按规范化后的文件身份查找登记行：
// Windows 大小写、软链接/junction、subst 盘符等不同写法都视为同一文件。
func (s *Store) findDBByPath(path string, kind string) (string, bool) {
	want := canonicalDBPath(path)
	if want == "" {
		return "", false
	}
	rows, err := s.db.Query(`SELECT id, path FROM db_files WHERE kind=?`, kind)
	if err != nil {
		return "", false
	}
	defer rows.Close()
	for rows.Next() {
		var id, p string
		if err := rows.Scan(&id, &p); err == nil && canonicalDBPath(p) == want {
			return id, true
		}
	}
	return "", false
}

func (s *Store) defCacheID() (string, bool) {
	var id string
	err := s.db.QueryRow(`SELECT id FROM db_files WHERE kind='cache' AND is_default=1 LIMIT 1`).Scan(&id)
	return id, err == nil
}

func (s *Store) defaultCachePath(sysAbs string) string {
	if id, ok := s.defCacheID(); ok {
		var p string
		if err := s.db.QueryRow(`SELECT path FROM db_files WHERE id=?`, id).Scan(&p); err == nil && p != "" {
			return p
		}
	}
	return filepath.Join(filepath.Dir(sysAbs), "cache.db")
}

func (s *Store) ensureDefaultCacheDB(sysAbs string) error {
	if id, ok := s.defCacheID(); ok {
		s.mu.Lock()
		s.defCache = id
		s.mu.Unlock()
		return nil
	}
	path := s.defaultCachePath(sysAbs)
	if existID, ok := s.findDBByPath(path, DBKindCache); ok {
		_, err := s.db.Exec(`UPDATE db_files SET is_default=1, path=? WHERE id=?`, path, existID)
		s.mu.Lock()
		s.defCache = existID
		s.mu.Unlock()
		return err
	}
	id := newID()
	_, err := s.db.Exec(`INSERT INTO db_files (id,name,path,kind,is_default,created_at) VALUES (?,?,?,?,1,?)`,
		id, "默认缓存库", path, DBKindCache, nowStr())
	s.mu.Lock()
	s.defCache = id
	s.mu.Unlock()
	return err
}

// materializeGroupBindings 把仍为空绑定的历史分组固定到当前默认库。
// 这样「默认缓存库」只影响以后新建的分组，切换默认库不会让已有分组的缓存静默失联。
func (s *Store) materializeGroupBindings() error {
	def := s.defaultCacheIDOr()
	if def == "" {
		return nil
	}
	_, err := s.db.Exec(`UPDATE groups SET cache_db_id=? WHERE IFNULL(cache_db_id,'')=''`, def)
	return err
}

const entryFullCols = `key_hash,rule_id,method,key_display,target_url,status,content_type,resp_headers,req_headers,body,req_body,req_body_total,body_size,created_at,expires_at,hits,vars,sse_delays,priority`
const variantFullCols = `id,key_hash,name,status,content_type,resp_headers,body,body_size,sse_delays,priority,created_at,updated_at`

// adoptLegacyEntries 把旧单库（含系统表的同一文件）的缓存表平移到默认缓存库，
// 校验目标库已包含全部源条目后才从系统库删除这两张表。
// 复制不完整或校验失败时保留旧表，下次启动可重试；目标已有的 key_hash 不覆盖（只记录）。
func (s *Store) adoptLegacyEntries(db *sql.DB, sysAbs string) error {
	path := s.defaultCachePath(sysAbs)
	cdb, err := openSQLite(path, cacheSchema)
	if err != nil {
		return err
	}
	defer cdb.Close()
	if err := copyEntriesBetweenMode(db, cdb, "", false); err != nil {
		return err
	}
	missing, err := missingEntries(db, cdb, "")
	if err != nil {
		return err
	}
	if missing > 0 {
		return fmt.Errorf("旧库拆分不完整：仍有 %d 条缓存未进入默认缓存库 %s（旧表已保留，可重试）", missing, path)
	}
	// 先删条目表再删副本表：反过来的话，删副本成功而删条目失败会丢掉副本。
	if _, err := db.Exec(`DROP TABLE IF EXISTS cache_entries`); err != nil {
		return err
	}
	_, err = db.Exec(`DROP TABLE IF EXISTS entry_variants`)
	return err
}

// copyEntriesBetween 把 src 中条目（ruleFilter 为空时全部）复制到 dst（覆盖同 key_hash）。
func copyEntriesBetween(src, dst *sql.DB, ruleFilter string) error {
	return copyEntriesBetweenMode(src, dst, ruleFilter, true)
}

// copyEntriesBetweenMode 复制条目与副本；overwrite=false 时目标已有的 key_hash/副本 id 保留不动。
func copyEntriesBetweenMode(src, dst *sql.DB, ruleFilter string, overwrite bool) error {
	verb := "INSERT OR REPLACE"
	if !overwrite {
		verb = "INSERT OR IGNORE"
	}
	var where string
	var args []any
	if ruleFilter != "" {
		where = " WHERE rule_id=?"
		args = append(args, ruleFilter)
	}
	rows, err := src.Query(`SELECT `+entryFullCols+` FROM cache_entries`+where, args...)
	if err != nil {
		return err
	}
	type rowT struct{ a []any }
	var pending []rowT
	for rows.Next() {
		var kh, rid, meth, kd, tu, ct, rh, qh, vars, sse, created string
		var status, reqTotal, bodySize, hits int
		var body, reqBody []byte
		var expStr sql.NullString
		var prio int64
		if err := rows.Scan(&kh, &rid, &meth, &kd, &tu, &status, &ct, &rh, &qh, &body, &reqBody, &reqTotal, &bodySize, &created, &expStr, &hits, &vars, &sse, &prio); err != nil {
			rows.Close()
			return err
		}
		var exp any
		if expStr.Valid && expStr.String != "" {
			exp = expStr.String
		}
		pending = append(pending, rowT{a: []any{kh, rid, meth, kd, tu, status, ct, rh, qh, body, reqBody, reqTotal, bodySize, created, exp, hits, vars, sse, prio}})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	tx, err := dst.Begin()
	if err != nil {
		return err
	}
	for _, p := range pending {
		if _, err := tx.Exec(verb+` INTO cache_entries (`+entryFullCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, p.a...); err != nil {
			tx.Rollback()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// 副本
	if len(pending) == 0 || !tableExists(src, "entry_variants") {
		return nil
	}
	ph := make([]string, len(pending))
	hargs := make([]any, len(pending))
	for i, p := range pending {
		ph[i] = "?"
		hargs[i] = p.a[0]
	}
	vrows, err := src.Query(`SELECT `+variantFullCols+` FROM entry_variants WHERE key_hash IN (`+strings.Join(ph, ",")+`)`, hargs...)
	if err != nil {
		return err
	}
	var vpend []rowT
	for vrows.Next() {
		var vid, kh, name, ct, rh, sse, created, updated string
		var status, bsize int
		var body []byte
		var prio int64
		if err := vrows.Scan(&vid, &kh, &name, &status, &ct, &rh, &body, &bsize, &sse, &prio, &created, &updated); err != nil {
			vrows.Close()
			return err
		}
		vpend = append(vpend, rowT{a: []any{vid, kh, name, status, ct, rh, body, bsize, sse, prio, created, updated}})
	}
	if err := vrows.Err(); err != nil {
		vrows.Close()
		return err
	}
	vrows.Close()
	vtx, err := dst.Begin()
	if err != nil {
		return err
	}
	for _, p := range vpend {
		if _, err := vtx.Exec(verb+` INTO entry_variants (`+variantFullCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`, p.a...); err != nil {
			vtx.Rollback()
			return err
		}
	}
	return vtx.Commit()
}

// missingEntries 统计 src 中（可按规则过滤）未出现在 dst 的 key_hash 数量。
func missingEntries(src, dst *sql.DB, ruleFilter string) (int64, error) {
	where, args := "", []any{}
	if ruleFilter != "" {
		where, args = " WHERE rule_id=?", []any{ruleFilter}
	}
	rows, err := src.Query(`SELECT key_hash FROM cache_entries`+where, args...)
	if err != nil {
		return 0, err
	}
	var hashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			rows.Close()
			return 0, err
		}
		hashes = append(hashes, h)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	var missing int64
	for _, h := range hashes {
		var n int
		if err := dst.QueryRow(`SELECT COUNT(*) FROM cache_entries WHERE key_hash=?`, h).Scan(&n); err != nil {
			return missing, err
		}
		if n == 0 {
			missing++
		}
	}
	return missing, nil
}

func (s *Store) loadCacheRows() error {
	rows, err := s.db.Query(`SELECT id,name,path,kind,is_default,created_at FROM db_files WHERE kind='cache' ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var d SQLiteDB
		var def int
		if err := rows.Scan(&d.ID, &d.Name, &d.Path, &d.Kind, &def, &d.CreatedAt); err != nil {
			return err
		}
		d.IsDefault = def == 1
		h, err := openSQLite(d.Path, cacheSchema)
		if err != nil {
			return fmt.Errorf("打开缓存库 %s: %w", d.Path, err)
		}
		s.caches[d.ID] = &cacheDBHandle{info: d, db: h}
		if d.IsDefault {
			s.mu.Lock()
			s.defCache = d.ID
			s.mu.Unlock()
		}
	}
	return rows.Err()
}

// touchCache 按登记行打开（或复用）缓存库连接；已打开的直接返回。
// 关闭中的句柄不会被复用：closed 标记与 map 删除在同一把锁内完成。
func (s *Store) touchCache(id string) (*sql.DB, SQLiteDB, error) {
	s.mu.RLock()
	if h, ok := s.caches[id]; ok && !h.closed {
		s.mu.RUnlock()
		return h.db, h.info, nil
	}
	s.mu.RUnlock()
	var d SQLiteDB
	var def int
	err := s.db.QueryRow(`SELECT id,name,path,kind,is_default,created_at FROM db_files WHERE id=? AND kind='cache'`, id).Scan(&d.ID, &d.Name, &d.Path, &d.Kind, &def, &d.CreatedAt)
	if err != nil {
		return nil, SQLiteDB{}, ErrDBNotFound
	}
	d.IsDefault = def == 1
	db, err := openSQLite(d.Path, cacheSchema)
	if err != nil {
		return nil, d, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if h, ok := s.caches[id]; ok && !h.closed {
		db.Close()
		return h.db, h.info, nil
	}
	s.caches[id] = &cacheDBHandle{info: d, db: db}
	return db, d, nil
}

// closeCache 摘除并关闭句柄；先标 closed 再关连接，避免并发 touchCache 拿到已关闭的连接。
func (s *Store) closeCache(id string) {
	s.mu.Lock()
	h, ok := s.caches[id]
	if ok {
		h.closed = true
		delete(s.caches, id)
	}
	s.mu.Unlock()
	if ok {
		_ = h.db.Close()
	}
}

// cacheDBForGroup 返回分组实际使用的缓存库（未绑定时为默认库）。
func (s *Store) cacheDBForGroup(groupID string) (*sql.DB, SQLiteDB, error) {
	bound := ""
	if groupID != "" {
		var bid string
		_ = s.db.QueryRow(`SELECT IFNULL(cache_db_id,'') FROM groups WHERE id=?`, groupID).Scan(&bid)
		bound = strings.TrimSpace(bid)
	}
	if bound == "" {
		bound = s.defaultCacheIDOr()
	}
	return s.touchCache(bound)
}

func (s *Store) defaultCacheIDOr() string {
	s.mu.RLock()
	id := s.defCache
	s.mu.RUnlock()
	if id != "" {
		return id
	}
	got, ok := s.defCacheID()
	if !ok {
		return ""
	}
	s.mu.Lock()
	if s.defCache == "" {
		s.defCache = got
	}
	id = s.defCache
	s.mu.Unlock()
	return id
}

// entryLocation 是一条缓存条目当前实际所在的库（同一 key_hash 可能因历史分叉出现在多个库）。
type entryLocation struct {
	dbID   string
	ruleID string
	db     *sql.DB
}

// locateEntries 扫描全部已登记缓存库，返回该 key_hash 实际存在的所有位置。
// 先查默认库再查其它库，保证常见路径尽快命中。
func (s *Store) locateEntries(hash string) []entryLocation {
	var out []entryLocation
	seen := map[string]bool{}
	add := func(id string, db *sql.DB) {
		if seen[id] {
			return
		}
		var rid string
		if err := db.QueryRow(`SELECT rule_id FROM cache_entries WHERE key_hash=?`, hash).Scan(&rid); err != nil || rid == "" {
			return
		}
		seen[id] = true
		out = append(out, entryLocation{dbID: id, ruleID: rid, db: db})
	}
	if def := s.defaultCacheIDOr(); def != "" {
		if db, _, err := s.touchCache(def); err == nil {
			add(def, db)
		}
	}
	for _, d := range s.cacheHandles() {
		if def := s.defaultCacheIDOr(); d.id == def {
			continue
		}
		add(d.id, d.db)
	}
	return out
}

// cacheHandles 返回全部已登记缓存库的 id 与连接（未打开的按需打开）。
// 连接打开失败（例如磁盘被拔掉）时跳过该库，不影响其它库。
func (s *Store) cacheHandles() []struct {
	id string
	db *sql.DB
} {
	ids := s.cacheDBIDs()
	out := make([]struct {
		id string
		db *sql.DB
	}, 0, len(ids))
	for _, id := range ids {
		if db, _, err := s.touchCache(id); err == nil {
			out = append(out, struct {
				id string
				db *sql.DB
			}{id, db})
		}
	}
	return out
}

// cacheDBIDs 返回已登记缓存库 ID（按登记顺序）。
func (s *Store) cacheDBIDs() []string {
	rows, err := s.db.Query(`SELECT id FROM db_files WHERE kind='cache' ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

// cacheDBByHash 返回条目所属分组绑定的缓存库；条目实际在别处时记录诊断。
// 路由规则：以「条目实际所在库」为准返回，但会校验它是否等于分组绑定的库。
// 这样列表、详情、删除与命中判断看到的是同一份数据，历史分叉也不会出现「看得见打不开」。
func (s *Store) cacheDBByHash(hash string) (*sql.DB, SQLiteDB, error) {
	locs := s.locateEntries(hash)
	if len(locs) == 0 {
		return s.cacheDBForGroup("")
	}
	expectedID := ""
	if db, info, err := s.cacheDBForGroup(s.groupIDOfRule(locs[0].ruleID)); err == nil {
		expectedID = info.ID
		_ = db
	}
	for _, loc := range locs {
		if loc.dbID == expectedID {
			return loc.db, s.dbInfoOr(loc.dbID), nil
		}
	}
	// 实际位置与绑定不一致：记录诊断（key_hash、rule_id、预期库、实际库），按实际位置返回。
	s.inconsistent.Add(1)
	log.Printf("缓存位置不一致：key_hash=%s rule_id=%s 预期库=%s 实际库=%s（按实际位置读取，建议迁移该分组或清理孤儿）",
		hash, locs[0].ruleID, expectedID, locs[0].dbID)
	return locs[0].db, s.dbInfoOr(locs[0].dbID), nil
}

// InconsistencyCount 返回运行期检测到的「条目位置与分组绑定不一致」次数。
func (s *Store) InconsistencyCount() int64 { return s.inconsistent.Load() }

func (s *Store) dbInfoOr(id string) SQLiteDB {
	s.mu.RLock()
	if h, ok := s.caches[id]; ok {
		d := h.info
		s.mu.RUnlock()
		return d
	}
	s.mu.RUnlock()
	d, err := s.GetSQLiteDB(id)
	if err != nil || d == nil {
		return SQLiteDB{ID: id}
	}
	return *d
}

func (s *Store) groupIDOfRule(ruleID string) string {
	var gid string
	_ = s.db.QueryRow(`SELECT IFNULL(group_id,'') FROM rules WHERE id=?`, ruleID).Scan(&gid)
	return gid
}

func (s *Store) ruleNameOf(ruleID string) string {
	var n string
	_ = s.db.QueryRow(`SELECT IFNULL(name,'') FROM rules WHERE id=?`, ruleID).Scan(&n)
	return n
}

func (s *Store) ruleNamesMap() map[string]string {
	out := map[string]string{}
	rows, err := s.db.Query(`SELECT id, IFNULL(name,'') FROM rules`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, n string
		if err := rows.Scan(&id, &n); err == nil {
			out[id] = n
		}
	}
	return out
}

func (s *Store) ruleIDsByNameLike(q string) []string {
	if strings.TrimSpace(q) == "" {
		return nil
	}
	rows, err := s.db.Query(`SELECT id FROM rules WHERE name LIKE ? ESCAPE '\'`, likePattern(q))
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			out = append(out, id)
		}
	}
	return out
}

// entryDB 返回处理 hash 时应使用的库连接（条目路由到其所属分组的缓存库）。
func (s *Store) entryDB(hash string) (*sql.DB, error) {
	db, _, err := s.cacheDBByHash(hash)
	return db, err
}

// allCacheDBs 返回全部已登记缓存库的连接（未打开的按需打开）。
func (s *Store) allCacheDBs() []*sql.DB {
	hs := s.cacheHandles()
	out := make([]*sql.DB, 0, len(hs))
	for _, h := range hs {
		out = append(out, h.db)
	}
	return out
}

// migrateRuntimeColumns 为缓存与日志补齐变量/Key 相关列。
// 缓存表只存在于缓存库、日志表只存在于系统库，因此按存在性分别补列。
func migrateRuntimeColumns(db *sql.DB) error {
	if tableExists(db, "cache_entries") {
		if err := ensureColumns(db, "cache_entries", []columnDef{
			{"vars", `vars TEXT NOT NULL DEFAULT '{}'`},
			{"sse_delays", `sse_delays TEXT NOT NULL DEFAULT ''`},
			{"priority", `priority INTEGER NOT NULL DEFAULT 0`},
			// req_body 只保存前 64KB，原始长度单独记一列，供界面标注「已截断」。
			{"req_body_total", `req_body_total INTEGER NOT NULL DEFAULT 0`},
		}); err != nil {
			return err
		}
	}
	if tableExists(db, "request_logs") {
		return ensureColumns(db, "request_logs", []columnDef{
			{"key_hash", `key_hash TEXT NOT NULL DEFAULT ''`},
			{"vars", `vars TEXT NOT NULL DEFAULT '{}'`},
		})
	}
	return nil
}

type columnDef struct{ name, ddl string }

func ensureColumns(db *sql.DB, table string, cols []columnDef) error {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return err
	}
	existing := map[string]bool{}
	for rows.Next() {
		var (
			cid     int
			name    string
			ctype   string
			notnull int
			dflt    any
			pk      int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		existing[name] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, c := range cols {
		if existing[c.name] {
			continue
		}
		if _, err := db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + c.ddl); err != nil {
			return err
		}
	}
	return nil
}

// migrateRuleColumns 为旧数据库补齐新规则模型需要的列。
func migrateRuleColumns(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(rules)`)
	if err != nil {
		return err
	}
	existing := map[string]bool{}
	for rows.Next() {
		var (
			cid     int
			name    string
			ctype   string
			notnull int
			dflt    any
			pk      int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		existing[name] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	cols := []struct{ name, ddl string }{
		{"spec_version", `spec_version INTEGER NOT NULL DEFAULT 0`},
		{"mock_spec", `mock_spec TEXT NOT NULL DEFAULT ''`},
		{"upstream_spec", `upstream_spec TEXT NOT NULL DEFAULT ''`},
		{"examples", `examples TEXT NOT NULL DEFAULT '{}'`},
		{"allow_match_only", `allow_match_only INTEGER NOT NULL DEFAULT 0`},
		{"builtin", `builtin INTEGER NOT NULL DEFAULT 0`},
		{"group_id", `group_id TEXT NOT NULL DEFAULT ''`},
		{"mode", `mode TEXT NOT NULL DEFAULT 'normal'`},
		{"sse_replay", `sse_replay TEXT NOT NULL DEFAULT 'burst'`},
		{"fallback", `fallback TEXT NOT NULL DEFAULT ''`},
		{"ws_spec", `ws_spec TEXT NOT NULL DEFAULT ''`},
		{"mock_response", `mock_response TEXT NOT NULL DEFAULT ''`},
	}
	for _, c := range cols {
		if existing[c.name] {
			continue
		}
		if _, err := db.Exec(`ALTER TABLE rules ADD COLUMN ` + c.ddl); err != nil {
			return err
		}
	}
	return nil
}

// Close 关闭数据库：先把各库 WAL 合并回主文件（best-effort），再关闭连接。
// 停机备份时只需要复制 .db；如果直接拷贝运行中的库，必须同时带上 -wal 与 -shm。
func (s *Store) Close() error {
	// 等正在进行的迁移与缓存写入结束，避免关掉还在使用的连接。
	s.migrateGate.Lock()
	defer s.migrateGate.Unlock()
	s.mu.Lock()
	handles := make([]*cacheDBHandle, 0, len(s.caches))
	for id, h := range s.caches {
		h.closed = true
		handles = append(handles, h)
		delete(s.caches, id)
	}
	s.mu.Unlock()
	for _, h := range handles {
		_, _ = h.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
		_ = h.db.Close()
	}
	_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return s.db.Close()
}

// Checkpoint 把全部库的 WAL 合并回主文件，便于停机备份或排查 -wal 体积。
func (s *Store) Checkpoint() error {
	// 与迁移互斥：等迁移结束后再 checkpoint，避免合并正在搬运的库。
	s.migrateGate.RLock()
	defer s.migrateGate.RUnlock()
	var firstErr error
	for _, h := range s.cacheHandles() {
		if _, err := h.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if _, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

func newID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func nowStr() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func jsonString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// likePattern 把搜索词包成 LIKE 模式，并转义 % 与 _，
// 避免用户输入的 `%`、`_` 被当成通配符（配合 SQL 中的 ESCAPE '\' 使用）。
func likePattern(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(q) + "%"
}

func parseStrings(s string) []string {
	var v []string
	if s != "" {
		_ = json.Unmarshal([]byte(s), &v)
	}
	return v
}

func parseInts(s string) []int {
	var v []int
	if s != "" {
		_ = json.Unmarshal([]byte(s), &v)
	}
	return v
}

func parseKeyParts(s string) []KeyPart {
	var v []KeyPart
	if s != "" {
		_ = json.Unmarshal([]byte(s), &v)
	}
	return v
}

func parseSpec(s string) *RequestSpec {
	if s == "" {
		return nil
	}
	var v RequestSpec
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return nil
	}
	return &v
}

func parseExamples(s string) map[string]string {
	v := map[string]string{}
	if s != "" {
		_ = json.Unmarshal([]byte(s), &v)
	}
	return v
}

func specJSON(v *RequestSpec) string {
	if v == nil {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func parseFallback(s string) *FallbackResponse {
	if s == "" {
		return nil
	}
	var v FallbackResponse
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return nil
	}
	return &v
}

func fallbackJSON(v *FallbackResponse) string {
	if v == nil {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func parseWS(s string) *WSSpec {
	if s == "" {
		return nil
	}
	var v WSSpec
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return nil
	}
	return &v
}

func wsJSON(v *WSSpec) string {
	if v == nil {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func parseMockResp(s string) *MockResponse {
	if s == "" {
		return nil
	}
	var v MockResponse
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return nil
	}
	return &v
}

func mockRespJSON(v *MockResponse) string {
	if v == nil {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func scanRule(scan func(dest ...any) error) (*Rule, error) {
	var r Rule
	var methods, cacheStatus, keyParts, mockSpec, upstreamSpec, examples, fallback, wsSpec, mockResp string
	var enabled, cacheEnabled, allowMatchOnly, builtin int
	err := scan(&r.ID, &r.Name, &enabled, &r.Priority, &methods, &r.LocalPath, &r.TargetURL,
		&r.QueryMode, &cacheEnabled, &r.CacheTTL, &cacheStatus, &keyParts,
		&r.SpecVersion, &mockSpec, &upstreamSpec, &examples, &allowMatchOnly,
		&builtin, &r.GroupID, &r.GroupName, &r.GroupSlug, &r.Mode, &r.SSEReplay, &fallback, &wsSpec, &mockResp,
		&r.CreatedAt, &r.UpdatedAt, &r.EntryCount, &r.TotalSize)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.Enabled = enabled == 1
	r.CacheEnabled = cacheEnabled == 1
	r.Methods = parseStrings(methods)
	r.CacheStatus = parseInts(cacheStatus)
	r.KeyParts = parseKeyParts(keyParts)
	r.Mock = parseSpec(mockSpec)
	r.Upstream = parseSpec(upstreamSpec)
	r.Examples = parseExamples(examples)
	r.AllowMatchOnly = allowMatchOnly == 1
	r.Builtin = builtin == 1
	r.Mode = NormalizeMode(r.Mode)
	r.SSEReplay = NormalizeSSEReplay(r.SSEReplay)
	r.Fallback = parseFallback(fallback)
	r.WS = parseWS(wsSpec)
	r.MockResp = parseMockResp(mockResp)
	return &r, nil
}

const ruleCols = `r.id, r.name, r.enabled, r.priority, r.methods, r.local_path, r.target_url,
		r.query_mode, r.cache_enabled, r.cache_ttl, r.cache_status, r.key_parts,
		r.spec_version, r.mock_spec, r.upstream_spec, r.examples, r.allow_match_only,
		r.builtin, r.group_id, IFNULL(g.name,''), IFNULL(g.slug,''), r.mode, r.sse_replay, r.fallback, r.ws_spec, r.mock_response,
		r.created_at, r.updated_at`

// entryBytesExpr 条目占用表达式：源本 + 全部副本（别名 ce/e 需与所在查询一致时用 e）。
const entryBytesExpr = `COALESCE(SUM(e.body_size + COALESCE((SELECT SUM(v.body_size) FROM entry_variants v WHERE v.key_hash = e.key_hash),0)),0)`

// ListRules 全部规则（按 priority 升序），附带缓存条目统计（跨缓存库汇总）。
func (s *Store) ListRules() ([]Rule, error) {
	rows, err := s.db.Query(`SELECT ` + ruleCols + `, 0, 0
		FROM rules r
		LEFT JOIN groups g ON g.id = r.group_id
		ORDER BY r.priority ASC, r.created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Rule
	for rows.Next() {
		r, err := scanRule(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	counts := map[string][2]int64{}
	for _, db := range s.allCacheDBs() {
		crows, err := db.Query(`SELECT ce.rule_id, COUNT(*),
			COALESCE(SUM(ce.body_size + COALESCE((
				SELECT SUM(v.body_size) FROM entry_variants v WHERE v.key_hash = ce.key_hash),0)),0)
			FROM cache_entries ce GROUP BY ce.rule_id`)
		if err != nil {
			return nil, err
		}
		for crows.Next() {
			var rid string
			var cnt, tot int64
			if err := crows.Scan(&rid, &cnt, &tot); err != nil {
				crows.Close()
				return nil, err
			}
			cur := counts[rid]
			cur[0] += cnt
			cur[1] += tot
			counts[rid] = cur
		}
		if err := crows.Err(); err != nil {
			crows.Close()
			return nil, err
		}
		crows.Close()
	}
	for i := range out {
		if c, ok := counts[out[i].ID]; ok {
			out[i].EntryCount, out[i].TotalSize = c[0], c[1]
		}
	}
	return out, nil
}

// GetRule 按 ID 查规则。
func (s *Store) GetRule(id string) (*Rule, error) {
	row := s.db.QueryRow(`SELECT `+ruleCols+`, 0, 0 FROM rules r
		LEFT JOIN groups g ON g.id = r.group_id WHERE r.id = ?`, id)
	return scanRule(row.Scan)
}

// CreateRule 新建规则（自动生成 ID 与时间戳）。
func (s *Store) CreateRule(r *Rule) error {
	r.ID = newID()
	now := nowStr()
	r.CreatedAt, r.UpdatedAt = now, now
	if len(r.Methods) == 0 {
		r.Methods = []string{"*"}
	}
	r.Mode = NormalizeMode(r.Mode)
	r.SSEReplay = NormalizeSSEReplay(r.SSEReplay)
	_, err := s.db.Exec(`INSERT INTO rules
		(id,name,enabled,priority,methods,local_path,target_url,query_mode,cache_enabled,cache_ttl,cache_status,key_parts,
		 spec_version,mock_spec,upstream_spec,examples,allow_match_only,builtin,group_id,mode,sse_replay,fallback,ws_spec,mock_response,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.ID, r.Name, b2i(r.Enabled), r.Priority, jsonString(r.Methods),
		r.LocalPath, r.TargetURL, r.QueryMode, b2i(r.CacheEnabled), r.CacheTTL,
		jsonString(r.CacheStatus), jsonString(r.KeyParts),
		r.SpecVersion, specJSON(r.Mock), specJSON(r.Upstream), jsonString(r.Examples), b2i(r.AllowMatchOnly), b2i(r.Builtin),
		r.GroupID, r.Mode, r.SSEReplay, fallbackJSON(r.Fallback), wsJSON(r.WS), mockRespJSON(r.MockResp), r.CreatedAt, r.UpdatedAt)
	if err != nil {
		return err
	}
	s.bumpRules()
	return nil
}

// UpdateRule 更新规则（保留创建时间）。
// 规则换组时先把该规则的缓存搬到新组绑定的库再改归属，避免旧库留下孤儿条目。
func (s *Store) UpdateRule(r *Rule) error {
	if len(r.Methods) == 0 {
		r.Methods = []string{"*"}
	}
	r.UpdatedAt = nowStr()
	r.Mode = NormalizeMode(r.Mode)
	r.SSEReplay = NormalizeSSEReplay(r.SSEReplay)
	oldGroup := ""
	if old, err := s.GetRule(r.ID); err == nil {
		oldGroup = strings.TrimSpace(old.GroupID)
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	newGroup := strings.TrimSpace(r.GroupID)
	if newGroup != oldGroup {
		if err := s.MigrateRuleCache(r.ID, oldGroup, newGroup); err != nil {
			return err
		}
	}
	res, err := s.db.Exec(`UPDATE rules SET name=?, enabled=?, priority=?, methods=?, local_path=?,
		target_url=?, query_mode=?, cache_enabled=?, cache_ttl=?, cache_status=?, key_parts=?,
		spec_version=?, mock_spec=?, upstream_spec=?, examples=?, allow_match_only=?, builtin=?,
		group_id=?, mode=?, sse_replay=?, fallback=?, ws_spec=?, mock_response=?, updated_at=?
		WHERE id=?`,
		r.Name, b2i(r.Enabled), r.Priority, jsonString(r.Methods),
		r.LocalPath, r.TargetURL, r.QueryMode, b2i(r.CacheEnabled), r.CacheTTL,
		jsonString(r.CacheStatus), jsonString(r.KeyParts),
		r.SpecVersion, specJSON(r.Mock), specJSON(r.Upstream), jsonString(r.Examples), b2i(r.AllowMatchOnly), b2i(r.Builtin),
		r.GroupID, r.Mode, r.SSEReplay, fallbackJSON(r.Fallback), wsJSON(r.WS), mockRespJSON(r.MockResp), r.UpdatedAt, r.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.bumpRules()
	return nil
}

// UpdateRuleWS 只更新规则的 WebSocket 配置列：
// 供 WS 录制回写使用，避免整条 UpdateRule 覆盖后台同时编辑的其他字段。
func (s *Store) UpdateRuleWS(id string, ws *WSSpec) error {
	res, err := s.db.Exec(`UPDATE rules SET ws_spec=?, updated_at=? WHERE id=?`, wsJSON(ws), nowStr(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.bumpRules()
	return nil
}

// DeleteRule 删除规则及其全部缓存（含副本）。
// 缓存按 rule_id 扫全部缓存库删除：历史换组/中断迁移留在旧库的孤儿也会一并清掉。
// 任一库删除失败时返回错误并保留规则行，便于重试。
func (s *Store) DeleteRule(id string) error {
	if st, ok := s.MigrationState(); ok && st.GroupID == s.groupIDOfRule(id) {
		return ErrMigratePending
	}
	if err := s.beginMigration(); err != nil {
		return err
	}
	defer s.endMigration()
	for _, h := range s.cacheHandles() {
		if err := deleteRuleInDB(h.db, id); err != nil {
			return fmt.Errorf("清理缓存库 %s 失败: %w", h.id, err)
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM rules WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.bumpRules()
	return nil
}

// deleteRuleInDB 在单个缓存库内删除某规则的条目与副本。
func deleteRuleInDB(db *sql.DB, ruleID string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM entry_variants WHERE key_hash IN (SELECT key_hash FROM cache_entries WHERE rule_id=?)`, ruleID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM cache_entries WHERE rule_id=?`, ruleID); err != nil {
		return err
	}
	return tx.Commit()
}

// ValidSlug 校验分组标识：小写字母/数字，可含中间短横线，1-40 字符。
func ValidSlug(slug string) bool {
	if len(slug) == 0 || len(slug) > 40 {
		return false
	}
	for i, c := range slug {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '-' && i > 0 && i < len(slug)-1:
		default:
			return false
		}
	}
	return true
}

const groupCols = `g.id, g.name, g.slug, g.description, IFNULL(g.cache_db_id,''), IFNULL(c.cnt,0), IFNULL(d.name,''), g.created_at, g.updated_at`

func scanGroup(scan func(dest ...any) error) (*Group, error) {
	var g Group
	err := scan(&g.ID, &g.Name, &g.Slug, &g.Description, &g.CacheDBID, &g.RuleCount, &g.CacheDBName, &g.CreatedAt, &g.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &g, nil
}

const groupJoin = ` FROM groups g
	LEFT JOIN (SELECT group_id, COUNT(*) AS cnt FROM rules GROUP BY group_id) c ON c.group_id = g.id
	LEFT JOIN db_files d ON d.id = g.cache_db_id`

// ListGroups 全部分组（创建时间升序），附带规则数量。
func (s *Store) ListGroups() ([]Group, error) {
	rows, err := s.db.Query(`SELECT ` + groupCols + groupJoin + ` ORDER BY g.created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Group
	for rows.Next() {
		g, err := scanGroup(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *g)
	}
	return out, rows.Err()
}

// GetGroup 按 ID 查分组。
func (s *Store) GetGroup(id string) (*Group, error) {
	row := s.db.QueryRow(`SELECT `+groupCols+groupJoin+` WHERE g.id = ?`, id)
	return scanGroup(row.Scan)
}

// GetGroupBySlug 按标识查分组。
func (s *Store) GetGroupBySlug(slug string) (*Group, error) {
	row := s.db.QueryRow(`SELECT `+groupCols+groupJoin+` WHERE g.slug = ?`, slug)
	return scanGroup(row.Scan)
}

func isUniqueSlugErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed: groups.slug")
}

// CreateGroup 新建分组。
func (s *Store) CreateGroup(g *Group) error {
	g.Name = strings.TrimSpace(g.Name)
	g.Slug = strings.ToLower(strings.TrimSpace(g.Slug))
	g.Description = strings.TrimSpace(g.Description)
	if g.Name == "" {
		g.Name = g.Slug
	}
	if !ValidSlug(g.Slug) {
		return ErrInvalidSlug
	}
	g.ID = newID()
	// 新建组直接固定当时的默认缓存库：之后切换默认库只影响以后新建的组，
	// 不会让本组已有缓存静默失联。
	if strings.TrimSpace(g.CacheDBID) == "" {
		g.CacheDBID = s.defaultCacheIDOr()
	}
	now := nowStr()
	g.CreatedAt, g.UpdatedAt = now, now
	_, err := s.db.Exec(`INSERT INTO groups (id,name,slug,description,cache_db_id,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?)`, g.ID, g.Name, g.Slug, g.Description, strings.TrimSpace(g.CacheDBID), g.CreatedAt, g.UpdatedAt)
	if isUniqueSlugErr(err) {
		return ErrSlugTaken
	}
	return err
}

// UpdateGroup 更新分组名称/标识/描述与绑定库。
// 改绑必须走迁移：先搬缓存再写绑定，迁移失败时分组字段保持不变。
func (s *Store) UpdateGroup(g *Group) error {
	g.Name = strings.TrimSpace(g.Name)
	g.Slug = strings.ToLower(strings.TrimSpace(g.Slug))
	g.Description = strings.TrimSpace(g.Description)
	if g.Name == "" {
		g.Name = g.Slug
	}
	if !ValidSlug(g.Slug) {
		return ErrInvalidSlug
	}
	old, err := s.GetGroup(g.ID)
	if err != nil {
		return err
	}
	oldBind := strings.TrimSpace(old.CacheDBID)
	if oldBind == "" {
		oldBind = s.defaultCacheIDOr()
	}
	newBind := strings.TrimSpace(g.CacheDBID)
	if newBind == "" {
		newBind = s.defaultCacheIDOr()
	}
	if newBind != oldBind {
		if _, _, err := s.MigrateGroupCache(g.ID, newBind); err != nil {
			return err
		}
	}
	g.CacheDBID = newBind
	g.UpdatedAt = nowStr()
	res, err := s.db.Exec(`UPDATE groups SET name=?, slug=?, description=?, cache_db_id=?, updated_at=? WHERE id=?`,
		g.Name, g.Slug, g.Description, g.CacheDBID, g.UpdatedAt, g.ID)
	if isUniqueSlugErr(err) {
		return ErrSlugTaken
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteGroup 删除空分组；仍有规则时返回 ErrGroupNotEmpty。
func (s *Store) DeleteGroup(id string) error {
	// 该分组正被未完成迁移引用：删掉绑定会让恢复时无处落地，先让迁移收尾。
	if st, ok := s.MigrationState(); ok && st.GroupID == id {
		return ErrMigratePending
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int64
	if err := tx.QueryRow(`SELECT COUNT(*) FROM rules WHERE group_id=?`, id).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return ErrGroupNotEmpty
	}
	res, err := tx.Exec(`DELETE FROM groups WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// EnsureGroup 按标识查找分组，不存在则创建。
func (s *Store) EnsureGroup(name, slug, description string) (*Group, error) {
	if g, err := s.GetGroupBySlug(slug); err == nil {
		return g, nil
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	g := &Group{Name: name, Slug: slug, Description: description}
	if err := s.CreateGroup(g); err != nil {
		if g2, err2 := s.GetGroupBySlug(slug); err2 == nil {
			return g2, nil
		}
		return nil, err
	}
	return g, nil
}

// EnsureDefaultGroup 返回迁移用的默认分组，不存在则创建。
func (s *Store) EnsureDefaultGroup() (*Group, error) {
	return s.EnsureGroup("默认分组", "default", "旧规则自动归入此分组")
}

// MigrateGroups 把尚未分组的旧规则归入默认分组。
func (s *Store) MigrateGroups() error {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM rules WHERE group_id = ''`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	g, err := s.EnsureDefaultGroup()
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE rules SET group_id=? WHERE group_id = ''`, g.ID)
	return err
}

// PutEntry 待写入的缓存条目。
type PutEntry struct {
	KeyHash      string
	KeyDisplay   string
	RuleID       string
	Method       string
	TargetURL    string
	Status       int
	ContentType  string
	RespHeaders  map[string][]string
	ReqHeaders   map[string][]string
	Body         []byte
	ReqBody      []byte
	ReqBodyTotal int
	SSEDelays    []int64
	TTLSeconds   int
	Vars         map[string]string
}

// PutEntry 写入缓存；同一 Key 已存在时覆盖为最新响应（保留累计命中次数）。
func (s *Store) PutEntry(e *PutEntry) error {
	// 迁移/搬移期间拒绝写入：避免复制完成后再往源库写字，留下删不掉的旧条目。
	if err := s.beginCacheWrite(); err != nil {
		return err
	}
	defer s.endCacheWrite()
	var expires any
	if e.TTLSeconds > 0 {
		expires = time.Now().UTC().Add(time.Duration(e.TTLSeconds) * time.Second).Format(time.RFC3339Nano)
	}
	if e.Vars == nil {
		e.Vars = map[string]string{}
	}
	sseDelays := ""
	if len(e.SSEDelays) > 0 {
		sseDelays = jsonString(e.SSEDelays)
	}
	cdb, _, err := s.cacheDBForGroup(s.groupIDOfRule(e.RuleID))
	if err != nil {
		return err
	}
	_, err = cdb.Exec(`INSERT INTO cache_entries
		(key_hash,rule_id,method,key_display,target_url,status,content_type,resp_headers,req_headers,body,req_body,req_body_total,body_size,created_at,expires_at,hits,vars,sse_delays)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,0,?,?)
		ON CONFLICT(key_hash) DO UPDATE SET
			rule_id=excluded.rule_id, method=excluded.method, key_display=excluded.key_display,
			target_url=excluded.target_url, status=excluded.status, content_type=excluded.content_type,
			resp_headers=excluded.resp_headers, req_headers=excluded.req_headers,
			body=excluded.body, req_body=excluded.req_body, req_body_total=excluded.req_body_total,
			body_size=excluded.body_size, expires_at=excluded.expires_at, vars=excluded.vars,
			sse_delays=excluded.sse_delays`,
		e.KeyHash, e.RuleID, e.Method, e.KeyDisplay, e.TargetURL, e.Status, e.ContentType,
		jsonString(e.RespHeaders), jsonString(e.ReqHeaders), e.Body, e.ReqBody, e.reqBodyTotal(),
		len(e.Body), nowStr(), expires, jsonString(e.Vars), sseDelays)
	return err
}

// reqBodyTotal 返回请求体原始大小；未显式提供时退回已保存的长度。
// 覆盖写入时保留 created_at（它是条目的创建时间，不是最后写入时间）。
func (e *PutEntry) reqBodyTotal() int {
	if e.ReqBodyTotal > 0 {
		return e.ReqBodyTotal
	}
	return len(e.ReqBody)
}

// EntryContent 缓存条目的可编辑响应字段。
type EntryContent struct {
	Status      int
	ContentType string
	RespHeaders map[string][]string
	Body        []byte
	SSEDelays   []int64
}

// UpdateEntryContent 覆盖源本（原始录制）的响应内容。
func (s *Store) UpdateEntryContent(hash string, c *EntryContent) error {
	if err := s.beginCacheWrite(); err != nil {
		return err
	}
	defer s.endCacheWrite()
	if c.RespHeaders == nil {
		c.RespHeaders = map[string][]string{}
	}
	sseDelays := ""
	if len(c.SSEDelays) > 0 {
		sseDelays = jsonString(c.SSEDelays)
	}
	db, err := s.entryDB(hash)
	if err != nil {
		return err
	}
	res, err := db.Exec(`UPDATE cache_entries SET status=?, content_type=?, resp_headers=?, body=?, body_size=?, sse_delays=? WHERE key_hash=?`,
		c.Status, c.ContentType, jsonString(c.RespHeaders), c.Body, len(c.Body), sseDelays, hash)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

const variantCols = `id, key_hash, name, status, content_type, resp_headers, body, body_size, sse_delays, priority, created_at, updated_at`

func scanVariant(scan func(dest ...any) error) (*EntryVariant, error) {
	var v EntryVariant
	var headers, delays string
	err := scan(&v.ID, &v.KeyHash, &v.Name, &v.Status, &v.ContentType, &headers, &v.Body, &v.BodySize, &delays, &v.Priority, &v.CreatedAt, &v.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	v.RespHeaders = map[string][]string{}
	_ = json.Unmarshal([]byte(headers), &v.RespHeaders)
	if delays != "" {
		_ = json.Unmarshal([]byte(delays), &v.SSEDelays)
	}
	return &v, nil
}

// ListVariants 返回某缓存条目的全部副本，按优先级从高到低排列。
func (s *Store) ListVariants(hash string) ([]EntryVariant, error) {
	db, err := s.entryDB(hash)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT `+variantCols+` FROM entry_variants WHERE key_hash=? ORDER BY priority DESC, created_at ASC`, hash)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EntryVariant{}
	for rows.Next() {
		v, err := scanVariant(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *v)
	}
	return out, rows.Err()
}

// GetVariant 读取单个副本。
func (s *Store) GetVariant(hash, id string) (*EntryVariant, error) {
	db, err := s.entryDB(hash)
	if err != nil {
		return nil, err
	}
	row := db.QueryRow(`SELECT `+variantCols+` FROM entry_variants WHERE key_hash=? AND id=?`, hash, id)
	return scanVariant(row.Scan)
}

// bestVariant 返回条目所在库中优先级最高的副本；没有副本时返回 nil。
func (s *Store) bestVariant(hash string) (*EntryVariant, error) {
	db, err := s.entryDB(hash)
	if err != nil {
		return nil, err
	}
	row := db.QueryRow(`SELECT `+variantCols+` FROM entry_variants WHERE key_hash=? ORDER BY priority DESC, created_at ASC LIMIT 1`, hash)
	v, err := scanVariant(row.Scan)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return v, err
}

// GetActiveEntry 读取用于回放的缓存：源本与副本按优先级比较，高者生效。
func (s *Store) GetActiveEntry(hash string) (*FullEntry, error) {
	e, err := s.GetEntry(hash)
	if err != nil {
		return nil, err
	}
	v, err := s.bestVariant(hash)
	if err != nil {
		return nil, err
	}
	if v != nil && v.Priority > e.Priority {
		e.Status = v.Status
		e.ContentType = v.ContentType
		e.RespHeaders = v.RespHeaders
		e.Body = v.Body
		e.BodySize = v.BodySize
		e.SSEDelays = v.SSEDelays
		e.VariantID = v.ID
		e.VariantName = v.Name
	}
	return e, nil
}

// CreateVariant 从源本或已有副本复制出一个新版本，优先级排在最后（不会自动生效）。
func (s *Store) CreateVariant(hash, fromID, name string) (*EntryVariant, error) {
	if err := s.beginCacheWrite(); err != nil {
		return nil, err
	}
	defer s.endCacheWrite()
	e, err := s.GetEntry(hash)
	if err != nil {
		return nil, err
	}
	variants, err := s.ListVariants(hash)
	if err != nil {
		return nil, err
	}
	v := &EntryVariant{
		ID: newID(), KeyHash: hash, Name: name,
		Status: e.Status, ContentType: e.ContentType, RespHeaders: e.RespHeaders,
		Body: e.Body, BodySize: e.BodySize, SSEDelays: e.SSEDelays,
		Priority:  e.Priority - 1,
		CreatedAt: nowStr(), UpdatedAt: nowStr(),
	}
	if fromID != "" && fromID != "original" {
		src, err := s.GetVariant(hash, fromID)
		if err != nil {
			return nil, err
		}
		v.Status, v.ContentType = src.Status, src.ContentType
		v.RespHeaders, v.Body, v.BodySize, v.SSEDelays = src.RespHeaders, src.Body, src.BodySize, src.SSEDelays
		v.Priority = src.Priority - 1
	}
	if v.Name == "" {
		v.Name = fmt.Sprintf("副本 %d", len(variants)+1)
	}
	if v.RespHeaders == nil {
		v.RespHeaders = map[string][]string{}
	}
	db, err := s.entryDB(hash)
	if err != nil {
		return nil, err
	}
	_, err = db.Exec(`INSERT INTO entry_variants `+`(id,key_hash,name,status,content_type,resp_headers,body,body_size,sse_delays,priority,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		v.ID, v.KeyHash, v.Name, v.Status, v.ContentType, jsonString(v.RespHeaders), v.Body, len(v.Body),
		jsonStringOrEmpty(v.SSEDelays), v.Priority, v.CreatedAt, v.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return v, nil
}

// VariantUpdate 副本的部分更新字段；nil 表示不修改。
type VariantUpdate struct {
	Name        *string
	Status      *int
	ContentType *string
	Body        *[]byte
	SSEDelays   *[]int64
}

// UpdateVariant 更新副本内容。
func (s *Store) UpdateVariant(hash, id string, u *VariantUpdate) (*EntryVariant, error) {
	if err := s.beginCacheWrite(); err != nil {
		return nil, err
	}
	defer s.endCacheWrite()
	v, err := s.GetVariant(hash, id)
	if err != nil {
		return nil, err
	}
	if u.Name != nil {
		v.Name = *u.Name
	}
	if u.Status != nil {
		v.Status = *u.Status
	}
	if u.ContentType != nil {
		v.ContentType = *u.ContentType
	}
	if u.Body != nil {
		v.Body = *u.Body
		v.BodySize = len(v.Body)
	}
	if u.SSEDelays != nil {
		v.SSEDelays = *u.SSEDelays
	}
	if v.RespHeaders == nil {
		v.RespHeaders = map[string][]string{}
	}
	if u.ContentType != nil {
		if v.ContentType == "" {
			delete(v.RespHeaders, "Content-Type")
		} else {
			v.RespHeaders["Content-Type"] = []string{v.ContentType}
		}
	}
	v.UpdatedAt = nowStr()
	db, err := s.entryDB(hash)
	if err != nil {
		return nil, err
	}
	_, err = db.Exec(`UPDATE entry_variants SET name=?, status=?, content_type=?, resp_headers=?, body=?, body_size=?, sse_delays=?, updated_at=? WHERE key_hash=? AND id=?`,
		v.Name, v.Status, v.ContentType, jsonString(v.RespHeaders), v.Body, len(v.Body),
		jsonStringOrEmpty(v.SSEDelays), v.UpdatedAt, hash, id)
	if err != nil {
		return nil, err
	}
	return v, nil
}

// DeleteVariant 删除副本。
func (s *Store) DeleteVariant(hash, id string) error {
	if err := s.beginCacheWrite(); err != nil {
		return err
	}
	defer s.endCacheWrite()
	db, err := s.entryDB(hash)
	if err != nil {
		return err
	}
	res, err := db.Exec(`DELETE FROM entry_variants WHERE key_hash=? AND id=?`, hash, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ReorderVariants 按给定顺序重排版本（含 "original"），列表首位优先级最高、即生效版本。
func (s *Store) ReorderVariants(hash string, ids []string) error {
	if err := s.beginCacheWrite(); err != nil {
		return err
	}
	defer s.endCacheWrite()
	e, err := s.GetEntry(hash)
	if err != nil {
		return err
	}
	variants, err := s.ListVariants(hash)
	if err != nil {
		return err
	}
	known := map[string]bool{"original": true}
	for _, v := range variants {
		known[v.ID] = true
	}
	if len(ids) != len(known) {
		return fmt.Errorf("版本顺序必须包含源本与全部副本")
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if !known[id] || seen[id] {
			return fmt.Errorf("版本顺序包含未知或重复的条目")
		}
		seen[id] = true
	}
	db, err := s.entryDB(hash)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, id := range ids {
		p := int64(len(ids) - 1 - i)
		if id == "original" {
			if _, err := tx.Exec(`UPDATE cache_entries SET priority=? WHERE key_hash=?`, p, e.KeyHash); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.Exec(`UPDATE entry_variants SET priority=?, updated_at=? WHERE key_hash=? AND id=?`, p, nowStr(), hash, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func jsonStringOrEmpty(v []int64) string {
	if len(v) == 0 {
		return ""
	}
	return jsonString(v)
}

// UpdateEntrySSE 覆盖缓存条目的 SSE 流内容与事件间隔（供管理端手工编辑）。
// 只更新 body / body_size / sse_delays，保留 Key、状态、Headers 与过期时间。
func (s *Store) UpdateEntrySSE(hash string, body []byte, delays []int64) error {
	if err := s.beginCacheWrite(); err != nil {
		return err
	}
	defer s.endCacheWrite()
	sseDelays := ""
	if len(delays) > 0 {
		sseDelays = jsonString(delays)
	}
	db, err := s.entryDB(hash)
	if err != nil {
		return err
	}
	res, err := db.Exec(`UPDATE cache_entries SET body=?, body_size=?, sse_delays=? WHERE key_hash=?`,
		body, len(body), sseDelays, hash)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// entryCols 不含规则名（缓存库没有 rules 表，RuleName 由系统库补齐）。
const entryCols = `e.key_hash, e.rule_id, e.method, e.key_display, e.target_url,
		e.status, e.content_type, e.body_size,
		COALESCE(NULLIF(e.req_body_total,0), COALESCE(LENGTH(e.req_body),0)),
		e.created_at, e.expires_at, e.hits, e.vars, e.priority`

func scanEntry(scan func(dest ...any) error) (*CacheEntry, error) {
	var e CacheEntry
	var expires sql.NullString
	var vars string
	err := scan(&e.KeyHash, &e.RuleID, &e.Method, &e.KeyDisplay, &e.TargetURL,
		&e.Status, &e.ContentType, &e.BodySize, &e.ReqBodySize, &e.CreatedAt, &expires, &e.Hits, &vars, &e.Priority)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	e.ExpiresAt = expires.String
	if vars != "" {
		_ = json.Unmarshal([]byte(vars), &e.Vars)
	}
	return &e, nil
}

// GetEntry 读取完整缓存条目。
func (s *Store) GetEntry(hash string) (*FullEntry, error) {
	db, err := s.entryDB(hash)
	if err != nil {
		return nil, err
	}
	fe, err := getEntryIn(db, hash)
	if err != nil {
		return nil, err
	}
	fe.RuleName = s.ruleNameOf(fe.RuleID)
	return fe, nil
}

func getEntryIn(db *sql.DB, hash string) (*FullEntry, error) {
	row := db.QueryRow(`SELECT `+entryCols+`, e.resp_headers, e.req_headers, e.body, e.req_body, e.sse_delays
		FROM cache_entries e WHERE e.key_hash = ?`, hash)
	var fe FullEntry
	var expires sql.NullString
	var respHdr, reqHdr, vars, sseDelays string
	err := row.Scan(&fe.KeyHash, &fe.RuleID, &fe.Method, &fe.KeyDisplay, &fe.TargetURL,
		&fe.Status, &fe.ContentType, &fe.BodySize, &fe.ReqBodySize, &fe.CreatedAt, &expires, &fe.Hits, &vars, &fe.Priority,
		&respHdr, &reqHdr, &fe.Body, &fe.ReqBody, &sseDelays)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	fe.ExpiresAt = expires.String
	fe.RespHeaders = map[string][]string{}
	fe.ReqHeaders = map[string][]string{}
	_ = json.Unmarshal([]byte(respHdr), &fe.RespHeaders)
	_ = json.Unmarshal([]byte(reqHdr), &fe.ReqHeaders)
	if vars != "" {
		_ = json.Unmarshal([]byte(vars), &fe.Vars)
	}
	if sseDelays != "" {
		_ = json.Unmarshal([]byte(sseDelays), &fe.SSEDelays)
	}
	return &fe, nil
}

// EntryFilter 缓存条目的筛选条件；零值表示不筛选。
type EntryFilter struct {
	RuleID string
	Query  string // 关键词：Key、Key 哈希、目标 URL 或规则名
	Method string // HTTP 方法，大小写不敏感
	Key    string // 仅匹配 Key（key_display 或 key_hash）
	Match  string // Key 匹配方式：contains（默认）/ exact / prefix / suffix
}

// normalizedMatch 返回受支持的 Key 匹配方式。
func (f EntryFilter) normalizedMatch() string {
	switch m := strings.ToLower(strings.TrimSpace(f.Match)); m {
	case "exact", "prefix", "suffix":
		return m
	default:
		return "contains"
	}
}

// keyLikePattern 按匹配方式把关键词包成 LIKE 模式（配合 ESCAPE '\'）。
func (f EntryFilter) keyLikePattern() string {
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(f.Key)
	switch f.normalizedMatch() {
	case "exact":
		return esc
	case "prefix":
		return esc + "%"
	case "suffix":
		return "%" + esc
	default:
		return "%" + esc + "%"
	}
}

// where 生成列表 / 统计 / 批量删除共用的 WHERE 片段（针对单个缓存库，无 rules 联表）。
// nameRuleIDs 为系统库中名称命中的规则 ID，由 Store 传入。
func (f EntryFilter) where(nameRuleIDs []string) (string, []any) {
	where := " WHERE 1=1"
	var args []any
	if f.RuleID != "" {
		where += " AND e.rule_id = ?"
		args = append(args, f.RuleID)
	}
	if method := strings.ToUpper(strings.TrimSpace(f.Method)); method != "" {
		where += " AND UPPER(e.method) = ?"
		args = append(args, method)
	}
	if f.Query != "" {
		where += " AND (e.key_display LIKE ? ESCAPE '\\' OR e.key_hash LIKE ? ESCAPE '\\' OR e.target_url LIKE ? ESCAPE '\\'"
		like := likePattern(f.Query)
		args = append(args, like, like, like)
		if len(nameRuleIDs) > 0 {
			ph := make([]string, len(nameRuleIDs))
			for i, id := range nameRuleIDs {
				ph[i] = "?"
				args = append(args, id)
			}
			where += " OR e.rule_id IN (" + strings.Join(ph, ",") + ")"
		}
		where += ")"
	}
	if f.Key != "" {
		// 精确匹配时 key_display 与 key_hash 都按等值比，其余按 LIKE。
		if f.normalizedMatch() == "exact" {
			where += " AND (e.key_display = ? OR e.key_hash = ?)"
			args = append(args, f.Key, f.Key)
		} else {
			like := f.keyLikePattern()
			where += " AND (e.key_display LIKE ? ESCAPE '\\' OR e.key_hash LIKE ? ESCAPE '\\')"
			args = append(args, like, like)
		}
	}
	return where, args
}

// CountEntries 返回匹配条目数与响应体占用（源本 + 全部副本），跨全部缓存库汇总。
func (s *Store) CountEntries(f EntryFilter) (int64, int64, error) {
	var total, byt int64
	nameIDs := s.ruleIDsByNameLike(f.Query)
	for _, db := range s.allCacheDBs() {
		where, args := f.where(nameIDs)
		var c, b int64
		if err := db.QueryRow(`SELECT COUNT(*), `+entryBytesExpr+` FROM cache_entries e`+where, args...).Scan(&c, &b); err != nil {
			return 0, 0, err
		}
		total += c
		byt += b
	}
	return total, byt, nil
}

// ListEntriesFiltered 按筛选条件分页返回缓存条目，并统计匹配结果的总占用（跨全部缓存库）。
func (s *Store) ListEntriesFiltered(f EntryFilter, limit, offset int) ([]CacheEntry, int64, int64, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	if offset < 0 {
		offset = 0
	}
	nameIDs := s.ruleIDsByNameLike(f.Query)
	names := s.ruleNamesMap()
	var total, byt int64
	var collected []CacheEntry
	for _, db := range s.allCacheDBs() {
		where, args := f.where(nameIDs)
		var c, b int64
		if err := db.QueryRow(`SELECT COUNT(*), `+entryBytesExpr+` FROM cache_entries e`+where, args...).Scan(&c, &b); err != nil {
			return nil, 0, 0, err
		}
		total += c
		byt += b
		pageArgs := append(append([]any{}, args...), offset+limit, 0)
		rows, err := db.Query(`SELECT `+entryCols+` FROM cache_entries e`+where+` ORDER BY e.created_at DESC LIMIT ? OFFSET ?`, pageArgs...)
		if err != nil {
			return nil, 0, 0, err
		}
		for rows.Next() {
			e, err := scanEntry(rows.Scan)
			if err != nil {
				rows.Close()
				return nil, 0, 0, err
			}
			e.RuleName = names[e.RuleID]
			collected = append(collected, *e)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, 0, 0, err
		}
		rows.Close()
	}
	sort.SliceStable(collected, func(i, j int) bool { return collected[i].CreatedAt > collected[j].CreatedAt })
	if offset > len(collected) {
		offset = len(collected)
	}
	end := offset + limit
	if end > len(collected) {
		end = len(collected)
	}
	out := collected[offset:end]
	if err := s.attachVariants(out); err != nil {
		return nil, 0, 0, err
	}
	return out, total, byt, nil
}

// ListEntries 缓存条目列表（ruleID/q 过滤，created_at 倒序）。
func (s *Store) ListEntries(ruleID, q string, limit, offset int) ([]CacheEntry, int64, error) {
	out, total, _, err := s.ListEntriesFiltered(EntryFilter{RuleID: ruleID, Query: q}, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

type variantInfo struct {
	id          string
	name        string
	status      int
	contentType string
	bodySize    int
	priority    int64
}

// attachVariants 为列表条目补上副本数量与当前生效版本；生效时状态/大小/类型以副本为准。
// 条目可能分布在多个缓存库，逐库查询后按 key_hash 合并。
func (s *Store) attachVariants(entries []CacheEntry) error {
	if len(entries) == 0 {
		return nil
	}
	ph := make([]string, len(entries))
	args := make([]any, len(entries))
	for i := range entries {
		ph[i] = "?"
		args[i] = entries[i].KeyHash
	}
	byHash := map[string][]variantInfo{}
	for _, db := range s.allCacheDBs() {
		rows, err := db.Query(`SELECT key_hash, id, name, status, content_type, body_size, priority
			FROM entry_variants WHERE key_hash IN (`+strings.Join(ph, ",")+`)
			ORDER BY priority DESC, created_at ASC`, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var hash string
			var v variantInfo
			if err := rows.Scan(&hash, &v.id, &v.name, &v.status, &v.contentType, &v.bodySize, &v.priority); err != nil {
				rows.Close()
				return err
			}
			byHash[hash] = append(byHash[hash], v)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}
	for i := range entries {
		vs := byHash[entries[i].KeyHash]
		entries[i].VariantCount = int64(len(vs))
		entries[i].StorageBytes = int64(entries[i].BodySize)
		for _, v := range vs {
			entries[i].StorageBytes += int64(v.bodySize)
		}
		if len(vs) > 0 && vs[0].priority > entries[i].Priority {
			entries[i].Status = vs[0].status
			entries[i].ContentType = vs[0].contentType
			entries[i].BodySize = vs[0].bodySize
			entries[i].ActiveVariantID = vs[0].id
			entries[i].ActiveVariantName = vs[0].name
		}
	}
	return nil
}

// DeleteEntry 删除单条缓存及其全部副本。
// DeleteEntry 删除条目及其副本。
// 同一 key_hash 因历史分叉出现在多个库时全部删除，保证列表/详情/删除判断一致。
func (s *Store) DeleteEntry(hash string) error {
	if err := s.beginCacheWrite(); err != nil {
		return err
	}
	defer s.endCacheWrite()
	locs := s.locateEntries(hash)
	if len(locs) == 0 {
		return ErrNotFound
	}
	var lastErr error
	deleted := false
	for _, loc := range locs {
		tx, err := loc.db.Begin()
		if err != nil {
			lastErr = err
			continue
		}
		if _, err := tx.Exec(`DELETE FROM entry_variants WHERE key_hash=?`, hash); err != nil {
			tx.Rollback()
			lastErr = err
			continue
		}
		res, err := tx.Exec(`DELETE FROM cache_entries WHERE key_hash=?`, hash)
		if err != nil {
			tx.Rollback()
			lastErr = err
			continue
		}
		if err := tx.Commit(); err != nil {
			lastErr = err
			continue
		}
		if n, _ := res.RowsAffected(); n > 0 {
			deleted = true
		}
	}
	if lastErr != nil {
		return lastErr
	}
	if !deleted {
		return ErrNotFound
	}
	return nil
}

// DeleteEntries 删除匹配的全部缓存条目与副本，返回删除条数与释放的响应体字节数（跨全部缓存库）。
func (s *Store) DeleteEntries(f EntryFilter) (int64, int64, error) {
	if err := s.beginCacheWrite(); err != nil {
		return 0, 0, err
	}
	defer s.endCacheWrite()
	var totalN, totalBytes int64
	nameIDs := s.ruleIDsByNameLike(f.Query)
	for _, db := range s.allCacheDBs() {
		where, args := f.where(nameIDs)
		sub := `SELECT e.key_hash FROM cache_entries e` + where
		tx, err := db.Begin()
		if err != nil {
			return totalN, totalBytes, err
		}
		var byt int64
		if err := tx.QueryRow(`SELECT `+entryBytesExpr+` FROM cache_entries e`+where, args...).Scan(&byt); err != nil {
			tx.Rollback()
			return totalN, totalBytes, err
		}
		if _, err := tx.Exec(`DELETE FROM entry_variants WHERE key_hash IN (`+sub+`)`, args...); err != nil {
			tx.Rollback()
			return totalN, totalBytes, err
		}
		res, err := tx.Exec(`DELETE FROM cache_entries WHERE key_hash IN (`+sub+`)`, args...)
		if err != nil {
			tx.Rollback()
			return totalN, totalBytes, err
		}
		n, _ := res.RowsAffected()
		if err := tx.Commit(); err != nil {
			return totalN, totalBytes, err
		}
		totalN += n
		totalBytes += byt
	}
	return totalN, totalBytes, nil
}

// Flush 清空缓存；ruleID 非空时仅清空该规则。返回删除条数（跨全部缓存库）。
// 按 rule_id 扫全部库：即使规则换过组或迁移中断，也不会留下删不掉的旧缓存。
func (s *Store) Flush(ruleID string) (int64, error) {
	if err := s.beginCacheWrite(); err != nil {
		return 0, err
	}
	defer s.endCacheWrite()
	dbs := s.allCacheDBs()
	var total int64
	for _, db := range dbs {
		tx, err := db.Begin()
		if err != nil {
			return total, err
		}
		if ruleID == "" {
			if _, err := tx.Exec(`DELETE FROM entry_variants`); err != nil {
				tx.Rollback()
				return total, err
			}
		} else if _, err := tx.Exec(`DELETE FROM entry_variants WHERE key_hash IN (SELECT key_hash FROM cache_entries WHERE rule_id=?)`, ruleID); err != nil {
			tx.Rollback()
			return total, err
		}
		var res sql.Result
		var derr error
		if ruleID == "" {
			res, derr = tx.Exec(`DELETE FROM cache_entries`)
		} else {
			res, derr = tx.Exec(`DELETE FROM cache_entries WHERE rule_id=?`, ruleID)
		}
		if derr != nil {
			tx.Rollback()
			return total, derr
		}
		n, _ := res.RowsAffected()
		if err := tx.Commit(); err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

// IncrementHit 命中计数 +1。条目因历史分叉出现在多个库时一并累加。
func (s *Store) IncrementHit(hash string) {
	for _, loc := range s.locateEntries(hash) {
		_, _ = loc.db.Exec(`UPDATE cache_entries SET hits = hits + 1 WHERE key_hash=?`, hash)
	}
}

// PurgeExpired 删除已过期的缓存条目（含副本），返回删除条数（跨全部缓存库）。
func (s *Store) PurgeExpired() (int64, error) {
	if err := s.beginCacheWrite(); err != nil {
		return 0, err
	}
	defer s.endCacheWrite()
	var total int64
	now := nowStr()
	for _, db := range s.allCacheDBs() {
		tx, err := db.Begin()
		if err != nil {
			return total, err
		}
		if _, err := tx.Exec(`DELETE FROM entry_variants WHERE key_hash IN (
			SELECT key_hash FROM cache_entries WHERE expires_at IS NOT NULL AND expires_at <> '' AND expires_at < ?)`, now); err != nil {
			tx.Rollback()
			return total, err
		}
		res, err := tx.Exec(`DELETE FROM cache_entries WHERE expires_at IS NOT NULL AND expires_at <> '' AND expires_at < ?`, now)
		if err != nil {
			tx.Rollback()
			return total, err
		}
		n, _ := res.RowsAffected()
		if err := tx.Commit(); err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

var logCounter atomic.Int64

// AddLog 写入请求日志；每 50 条修剪一次，仅保留最近 1000 条。
func (s *Store) AddLog(l *LogEntry) {
	l.Ts = nowStr()
	if l.Vars == nil {
		l.Vars = map[string]string{}
	}
	if _, err := s.db.Exec(`INSERT INTO request_logs
		(ts,method,path,query,rule_id,rule_name,cache,status,duration_ms,error,key_hash,vars)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		l.Ts, l.Method, l.Path, l.Query, l.RuleID, l.RuleName, l.Cache, l.Status, l.DurationMs, l.Error,
		l.KeyHash, jsonString(l.Vars)); err != nil {
		return
	}
	if logCounter.Add(1)%50 == 0 {
		_, _ = s.db.Exec(`DELETE FROM request_logs WHERE id <= (SELECT MAX(id) - 1000 FROM request_logs)`)
	}
}

// ListLogs 分页日志（id 倒序），返回当前筛选的总数及各缓存状态计数。
// f.Cache 为 ERRORS 时表示仅看错误；空或 ALL 表示不限。
func (s *Store) ListLogs(limit, offset int, f LogFilter) ([]LogEntry, int64, LogCounts, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 1000 {
		limit = 1000
	}
	if offset < 0 {
		offset = 0
	}
	base := " WHERE 1=1"
	var args []any
	if q := strings.TrimSpace(f.Query); q != "" {
		like := likePattern(q)
		base += " AND (path LIKE ? ESCAPE '\\' OR query LIKE ? ESCAPE '\\' OR rule_name LIKE ? ESCAPE '\\' OR error LIKE ? ESCAPE '\\')"
		args = append(args, like, like, like, like)
	}
	if m := strings.ToUpper(strings.TrimSpace(f.Method)); m != "" && m != "ALL" {
		base += " AND method = ?"
		args = append(args, m)
	}

	var counts LogCounts
	err := s.db.QueryRow(`SELECT COUNT(*),
		COALESCE(SUM(CASE WHEN cache='HIT' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN cache='MISS' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN cache='BYPASS' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN cache='PASS' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN cache='PASSTHROUGH' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN cache='FALLBACK' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status >= 500 OR error <> '' THEN 1 ELSE 0 END),0)
		FROM request_logs`+base, args...).
		Scan(&counts.All, &counts.Hits, &counts.Misses, &counts.Bypass, &counts.Pass,
			&counts.Passthrough, &counts.Fallback, &counts.Errors)
	if err != nil {
		return nil, 0, counts, err
	}

	where := base
	filterArgs := append([]any{}, args...)
	switch c := strings.ToUpper(strings.TrimSpace(f.Cache)); c {
	case "", "ALL":
	case "ERRORS":
		where += " AND (status >= 500 OR error <> '')"
	default:
		where += " AND cache = ?"
		filterArgs = append(filterArgs, c)
	}
	var total int64
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM request_logs`+where, filterArgs...).Scan(&total); err != nil {
		return nil, 0, counts, err
	}
	queryArgs := append(filterArgs, limit, offset)
	rows, err := s.db.Query(`SELECT id, ts, method, path, query, rule_id, rule_name, cache, status, duration_ms, error, key_hash, vars
		FROM request_logs`+where+` ORDER BY id DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, 0, counts, err
	}
	defer rows.Close()
	out := []LogEntry{}
	for rows.Next() {
		var l LogEntry
		var vars string
		if err := rows.Scan(&l.ID, &l.Ts, &l.Method, &l.Path, &l.Query, &l.RuleID, &l.RuleName,
			&l.Cache, &l.Status, &l.DurationMs, &l.Error, &l.KeyHash, &vars); err != nil {
			return nil, 0, counts, err
		}
		if vars != "" {
			_ = json.Unmarshal([]byte(vars), &l.Vars)
		}
		out = append(out, l)
	}
	return out, total, counts, rows.Err()
}

// ClearLogs 清空日志。
func (s *Store) ClearLogs() error {
	_, err := s.db.Exec(`DELETE FROM request_logs`)
	return err
}

// Stats 总览统计。
func (s *Store) Stats() (*Stats, error) {
	st := &Stats{}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM rules`).Scan(&st.Rules); err != nil {
		return nil, err
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM groups`).Scan(&st.Groups); err != nil {
		return nil, err
	}
	// 缓存条目统计跨全部缓存库汇总。
	for _, db := range s.allCacheDBs() {
		var cnt, byt int64
		if err := db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(body_size),0) FROM cache_entries`).Scan(&cnt, &byt); err != nil {
			return nil, err
		}
		st.Entries += cnt
		st.TotalBytes += byt
	}
	rows, err := s.db.Query(`SELECT cache, COUNT(*) FROM request_logs GROUP BY cache`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var n int64
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		switch k {
		case "HIT":
			st.Hits = n
		case "MISS":
			st.Misses = n
		case "BYPASS":
			st.Bypass = n
		case "PASS":
			st.Pass = n
		case "PASSTHROUGH":
			st.Passthrough = n
		case "FALLBACK":
			st.Fallback = n
		case "MOCK":
			st.Mock = n
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if d := st.Hits + st.Misses + st.Mock; d > 0 {
		st.HitRate = float64(st.Hits) / float64(d)
	}
	return st, nil
}

// GetSetting / SetSetting 简单键值设置。
func (s *Store) GetSetting(k string) (string, bool) {
	var v string
	err := s.db.QueryRow(`SELECT v FROM settings WHERE k=?`, k).Scan(&v)
	if err != nil {
		return "", false
	}
	return v, true
}

func (s *Store) SetSetting(k, v string) error {
	_, err := s.db.Exec(`INSERT INTO settings (k,v) VALUES (?,?)
		ON CONFLICT(k) DO UPDATE SET v=excluded.v`, k, v)
	return err
}

// ---- SQLite 文件管理与分组绑库 ----

// ListSQLiteDBs 列出全部已登记的 SQLite 文件（含系统库），附带占用统计。
func (s *Store) ListSQLiteDBs() ([]SQLiteDB, error) {
	rows, err := s.db.Query(`SELECT id,name,path,kind,is_default,created_at FROM db_files ORDER BY kind DESC, created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SQLiteDB
	for rows.Next() {
		var d SQLiteDB
		var def int
		if err := rows.Scan(&d.ID, &d.Name, &d.Path, &d.Kind, &def, &d.CreatedAt); err != nil {
			return nil, err
		}
		d.IsDefault = def == 1
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range out {
		if out[i].Kind == DBKindCache {
			var n int64
			_ = s.db.QueryRow(`SELECT COUNT(*) FROM groups WHERE cache_db_id=?`, out[i].ID).Scan(&n)
			out[i].GroupCount = n
			if db, _, err := s.touchCache(out[i].ID); err == nil {
				var c, b int64
				_ = db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(body_size),0) FROM cache_entries`).Scan(&c, &b)
				out[i].EntryCount = c
				out[i].TotalBytes = b
			}
		}
	}
	return out, nil
}

// GetSQLiteDB 按 ID 查一个已登记文件。
func (s *Store) GetSQLiteDB(id string) (*SQLiteDB, error) {
	var d SQLiteDB
	var def int
	err := s.db.QueryRow(`SELECT id,name,path,kind,is_default,created_at FROM db_files WHERE id=?`, id).Scan(&d.ID, &d.Name, &d.Path, &d.Kind, &def, &d.CreatedAt)
	if err != nil {
		return nil, ErrDBNotFound
	}
	d.IsDefault = def == 1
	return &d, nil
}

// CreateCacheDB 新建一个缓存库文件（任意磁盘路径，自动建目录并建表）。
func (s *Store) CreateCacheDB(name, path string) (*SQLiteDB, error) {
	name = strings.TrimSpace(name)
	abs, err := absSQLitePath(path)
	if err != nil {
		return nil, err
	}
	if name == "" {
		name = filepath.Base(abs)
	}
	if _, ok := s.findDBByPath(abs, DBKindCache); ok {
		return nil, ErrDBPathTaken
	}
	if _, ok := s.findDBByPath(abs, DBKindSystem); ok {
		return nil, ErrDBPathTaken
	}
	// 系统库行可能因历史别名与当前 -db 路径不同；直接按物理身份再拦一次。
	if sameDBFile(abs, s.sysPath) {
		return nil, ErrDBPathTaken
	}
	db, err := openSQLite(abs, cacheSchema)
	if err != nil {
		return nil, err
	}
	db.Close()
	id := newID()
	created := nowStr()
	_, err = s.db.Exec(`INSERT INTO db_files (id,name,path,kind,is_default,created_at) VALUES (?,?,?,'cache',0,?)`,
		id, name, abs, created)
	if err != nil {
		return nil, err
	}
	return &SQLiteDB{ID: id, Name: name, Path: abs, Kind: DBKindCache, CreatedAt: created}, nil
}

// DeleteCacheDB 删除一个未被分组绑定的缓存库登记（不删除物理文件）。
// 迁移进行中或该库被未完成迁移引用时拒绝，避免迁移写到一半目标库消失。
func (s *Store) DeleteCacheDB(id string) error {
	d, err := s.GetSQLiteDB(id)
	if err != nil {
		return err
	}
	if d.IsDefault || d.Kind == DBKindSystem {
		return ErrDBDefault
	}
	// 与缓存写入、迁移/搬移互斥：关闭连接与删登记前不允许有在途操作。
	if !s.migrateGate.TryLock() {
		return ErrMigrateBusy
	}
	defer s.migrateGate.Unlock()
	if st, ok := s.MigrationState(); ok && (st.SourceDBID == id || st.TargetDBID == id) {
		return ErrMigratePending
	}
	var n int64
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM groups WHERE cache_db_id=?`, id).Scan(&n)
	if n > 0 {
		return ErrDBInUse
	}
	s.closeCache(id)
	_, err = s.db.Exec(`DELETE FROM db_files WHERE id=?`, id)
	return err
}

// DefaultCacheImpact 统计把默认库切到 id 会影响的历史空绑定分组与条目。
func (s *Store) DefaultCacheImpact(id string) (*DefaultCacheImpact, error) {
	g, e, b, err := s.defaultCacheImpact(id)
	if err != nil {
		return nil, err
	}
	return &DefaultCacheImpact{TargetDBID: id, Groups: g, Entries: e, Bytes: b}, nil
}

// defaultCacheImpact 统计把默认库切到 id 会影响的历史空绑定分组与条目。
// 当前版本新建分组会固定绑定，因此正常为 0；仅老库升级后才可能非 0。
func (s *Store) defaultCacheImpact(id string) (groups int64, entries int64, bytes int64, err error) {
	if _, err := s.GetSQLiteDB(id); err != nil {
		return 0, 0, 0, err
	}
	rows, err := s.db.Query(`SELECT id FROM groups WHERE IFNULL(cache_db_id,'')=''`)
	if err != nil {
		return 0, 0, 0, err
	}
	var gids []string
	for rows.Next() {
		var gid string
		if err := rows.Scan(&gid); err == nil {
			gids = append(gids, gid)
		}
	}
	rows.Close()
	groups = int64(len(gids))
	if groups == 0 {
		return 0, 0, 0, nil
	}
	ph := make([]string, len(gids))
	args := make([]any, len(gids))
	for i, gid := range gids {
		ph[i] = "?"
		args[i] = gid
	}
	rrows, err := s.db.Query(`SELECT id FROM rules WHERE group_id IN (`+strings.Join(ph, ",")+`)`, args...)
	if err != nil {
		return groups, 0, 0, err
	}
	var rids []string
	for rrows.Next() {
		var rid string
		if err := rrows.Scan(&rid); err == nil {
			rids = append(rids, rid)
		}
	}
	rrows.Close()
	if len(rids) == 0 {
		return groups, 0, 0, nil
	}
	rph := make([]string, len(rids))
	rargs := make([]any, len(rids))
	for i, rid := range rids {
		rph[i] = "?"
		rargs[i] = rid
	}
	seen := map[string]bool{}
	for _, h := range s.cacheHandles() {
		vr, err := h.db.Query(`SELECT key_hash, body_size FROM cache_entries WHERE rule_id IN (`+strings.Join(rph, ",")+`)`, rargs...)
		if err != nil {
			continue
		}
		for vr.Next() {
			var kh string
			var sz int64
			if err := vr.Scan(&kh, &sz); err != nil {
				continue
			}
			if seen[kh] {
				continue
			}
			seen[kh] = true
			entries++
			bytes += sz
		}
		vr.Close()
	}
	return groups, entries, bytes, nil
}

// SetDefaultCacheDB 把某缓存库设为默认：只影响以后新建的分组。
// 若仍有历史空绑定分组，需要 confirm=true（前端先展示受影响分组/条目数）。
func (s *Store) SetDefaultCacheDB(id string, confirm bool) error {
	d, err := s.GetSQLiteDB(id)
	if err != nil {
		return err
	}
	if d.Kind != DBKindCache {
		return ErrInvalidDBPath
	}
	if groups, _, _, err := s.defaultCacheImpact(id); err != nil {
		return err
	} else if groups > 0 && !confirm {
		return ErrDefaultConfirm
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE db_files SET is_default=0 WHERE kind='cache'`); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE db_files SET is_default=1 WHERE id=?`, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// 以库内实际默认值为准回填内存：并发切换时后提交者胜出，避免内存与库状态相反。
	actual := id
	_ = s.db.QueryRow(`SELECT id FROM db_files WHERE kind='cache' AND is_default=1`).Scan(&actual)
	s.mu.Lock()
	s.defCache = actual
	s.mu.Unlock()
	return nil
}

// GroupCacheStat 返回某分组当前缓存占用（条目数/字节），供迁移预览。
// 扫描全部缓存库并按 key_hash 去重：迁移中断后也能看到真实占用，不会误报 0。
func (s *Store) GroupCacheStat(groupID string) (int64, int64, error) {
	rows, err := s.db.Query(`SELECT id FROM rules WHERE group_id=?`, groupID)
	if err != nil {
		return 0, 0, err
	}
	var rids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			rids = append(rids, id)
		}
	}
	rows.Close()
	if len(rids) == 0 {
		return 0, 0, nil
	}
	ph := make([]string, len(rids))
	args := make([]any, len(rids))
	for i, id := range rids {
		ph[i] = "?"
		args[i] = id
	}
	seen := map[string]bool{}
	var totalN, totalBytes int64
	for _, h := range s.cacheHandles() {
		q := `SELECT key_hash, body_size + COALESCE((
			SELECT SUM(v.body_size) FROM entry_variants v WHERE v.key_hash = e.key_hash),0)
			FROM cache_entries e WHERE e.rule_id IN (` + strings.Join(ph, ",") + `)`
		vr, err := h.db.Query(q, args...)
		if err != nil {
			return totalN, totalBytes, err
		}
		for vr.Next() {
			var hash string
			var byt int64
			if err := vr.Scan(&hash, &byt); err != nil {
				vr.Close()
				return totalN, totalBytes, err
			}
			if seen[hash] {
				continue
			}
			seen[hash] = true
			totalN++
			totalBytes += byt
		}
		vr.Close()
	}
	return totalN, totalBytes, nil
}

// MigrateGroupCache 把一个分组的全部缓存条目与副本从旧库搬到目标库后改绑。
// 目标为空字符串表示回到默认库。迁移意图与阶段持久化在系统库，崩溃后可恢复；
// 复制后会先校验完整性，校验通过才切绑，切绑成功后才清理源库。
func (s *Store) MigrateGroupCache(groupID, targetDBID string) (int64, int64, error) {
	return s.migrateGroupCache(groupID, targetDBID)
}

// ---- 运行配置（存系统库 settings） ----

// GetRuntimeConfig 读取前端可改的运行配置（带默认值）。
func (s *Store) GetRuntimeConfig() RuntimeConfig {
	cfg := RuntimeConfig{Addr: "127.0.0.1:8080", MaxBodyMB: 32, UpstreamTimeoutSec: 30}
	if v, ok := s.GetSetting("cfg.addr"); ok && strings.TrimSpace(v) != "" {
		cfg.Addr = strings.TrimSpace(v)
	}
	if v, ok := s.GetSetting("cfg.max_body_mb"); ok {
		var n int64
		fmt.Sscan(v, &n)
		if n > 0 {
			cfg.MaxBodyMB = n
		}
	}
	if v, ok := s.GetSetting("cfg.upstream_timeout_sec"); ok {
		var n int
		fmt.Sscan(v, &n)
		if n > 0 {
			cfg.UpstreamTimeoutSec = n
		}
	}
	if v, ok := s.GetSetting("cfg.admin_token"); ok && strings.TrimSpace(v) != "" {
		cfg.AdminTokenSet = true
	}
	return cfg
}

// SetRuntimeConfig 保存运行配置；addr 只保存供下次启动参考，当前监听不变更（需重启生效）。
func (s *Store) SetRuntimeConfig(cfg RuntimeConfig) error {
	cfg.Addr = strings.TrimSpace(cfg.Addr)
	if cfg.Addr == "" {
		return fmt.Errorf("监听地址不能为空")
	}
	if cfg.MaxBodyMB <= 0 || cfg.MaxBodyMB > 1024 {
		return fmt.Errorf("单次请求体上限需在 1-1024 MB 之间")
	}
	if cfg.UpstreamTimeoutSec <= 0 || cfg.UpstreamTimeoutSec > 600 {
		return fmt.Errorf("上游超时需在 1-600 秒之间")
	}
	if err := s.SetSetting("cfg.addr", cfg.Addr); err != nil {
		return err
	}
	if err := s.SetSetting("cfg.max_body_mb", fmt.Sprint(cfg.MaxBodyMB)); err != nil {
		return err
	}
	return s.SetSetting("cfg.upstream_timeout_sec", fmt.Sprint(cfg.UpstreamTimeoutSec))
}

// SetAdminToken 设置/清除管理令牌（空字符串表示清除）。
func (s *Store) SetAdminToken(token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return s.SetSetting("cfg.admin_token", "")
	}
	if len(token) < 4 {
		return fmt.Errorf("管理令牌至少 4 个字符")
	}
	return s.SetSetting("cfg.admin_token", token)
}

// AdminToken 返回当前生效的管理令牌（启动期与运行时共用）。
func (s *Store) AdminToken() string {
	v, _ := s.GetSetting("cfg.admin_token")
	return strings.TrimSpace(v)
}

// SeedIfEmpty 首次启动时写入一条示例规则（只做一次，删光规则后不会复活）。
func (s *Store) SeedIfEmpty() error {
	if _, ok := s.GetSetting("seeded"); ok {
		return nil
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM rules`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		g, err := s.EnsureGroup("示例分组", "demo", "首次启动自动创建的示例分组")
		if err != nil {
			return err
		}
		example := &Rule{
			Name:         "示例：/api/3000/{a}/{b}/{c} → localhost:3000",
			Enabled:      true,
			Priority:     100,
			Methods:      []string{"*"},
			GroupID:      g.ID,
			Mode:         ModeNormal,
			LocalPath:    "/api/3000/{a}/{b}/{c}",
			TargetURL:    "http://localhost:3000/{a}/{b}/{c}?name=1234",
			QueryMode:    "merge",
			CacheEnabled: true,
		}
		if err := s.CreateRule(example); err != nil {
			return err
		}
	}
	return s.SetSetting("seeded", "1")
}
