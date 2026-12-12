package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
)

// Store SQLite 存储。
type Store struct {
	db  *sql.DB
	gen atomic.Int64 // 规则版本号：任何规则变更都会递增，供调用方缓存编译结果
}

// RuleGeneration 返回当前规则版本号；规则增删改后递增。
// 调用方（如代理解析器）以它判断本地缓存的规则与编译结果是否过期。
func (s *Store) RuleGeneration() int64 { return s.gen.Load() }

func (s *Store) bumpRules() { s.gen.Add(1) }

const schema = `
CREATE TABLE IF NOT EXISTS groups (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	slug TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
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
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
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

// Open 打开（必要时创建）数据库并执行迁移。
func Open(path string) (*Store, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	dsn := "file:" + filepath.ToSlash(path) +
		"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// 单连接串行访问，规避 SQLite 写锁竞争
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}
	if err := migrateRuleColumns(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate rules: %w", err)
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_rules_group ON rules(group_id)`); err != nil {
		db.Close()
		return nil, fmt.Errorf("index rules.group_id: %w", err)
	}
	if err := migrateRuntimeColumns(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate runtime data: %w", err)
	}
	return &Store{db: db}, nil
}

// migrateRuntimeColumns 为缓存与日志补齐变量/Key 相关列。
func migrateRuntimeColumns(db *sql.DB) error {
	if err := ensureColumns(db, "cache_entries", []columnDef{
		{"vars", `vars TEXT NOT NULL DEFAULT '{}'`},
		{"sse_delays", `sse_delays TEXT NOT NULL DEFAULT ''`},
		{"priority", `priority INTEGER NOT NULL DEFAULT 0`},
		// req_body 只保存前 64KB，原始长度单独记一列，供界面标注「已截断」。
		{"req_body_total", `req_body_total INTEGER NOT NULL DEFAULT 0`},
	}); err != nil {
		return err
	}
	return ensureColumns(db, "request_logs", []columnDef{
		{"key_hash", `key_hash TEXT NOT NULL DEFAULT ''`},
		{"vars", `vars TEXT NOT NULL DEFAULT '{}'`},
	})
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

// Close 关闭数据库。
func (s *Store) Close() error { return s.db.Close() }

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

func scanRule(scan func(dest ...any) error) (*Rule, error) {
	var r Rule
	var methods, cacheStatus, keyParts, mockSpec, upstreamSpec, examples, fallback, wsSpec string
	var enabled, cacheEnabled, allowMatchOnly, builtin int
	err := scan(&r.ID, &r.Name, &enabled, &r.Priority, &methods, &r.LocalPath, &r.TargetURL,
		&r.QueryMode, &cacheEnabled, &r.CacheTTL, &cacheStatus, &keyParts,
		&r.SpecVersion, &mockSpec, &upstreamSpec, &examples, &allowMatchOnly,
		&builtin, &r.GroupID, &r.GroupName, &r.GroupSlug, &r.Mode, &r.SSEReplay, &fallback, &wsSpec,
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
	return &r, nil
}

const ruleCols = `r.id, r.name, r.enabled, r.priority, r.methods, r.local_path, r.target_url,
		r.query_mode, r.cache_enabled, r.cache_ttl, r.cache_status, r.key_parts,
		r.spec_version, r.mock_spec, r.upstream_spec, r.examples, r.allow_match_only,
		r.builtin, r.group_id, IFNULL(g.name,''), IFNULL(g.slug,''), r.mode, r.sse_replay, r.fallback, r.ws_spec,
		r.created_at, r.updated_at`

// ListRules 全部规则（按 priority 升序），附带缓存条目统计。
func (s *Store) ListRules() ([]Rule, error) {
	rows, err := s.db.Query(`SELECT ` + ruleCols + `,
		IFNULL(c.cnt,0), IFNULL(c.total,0)
		FROM rules r
		LEFT JOIN groups g ON g.id = r.group_id
		LEFT JOIN (SELECT rule_id, COUNT(*) AS cnt, COALESCE(SUM(body_size),0) AS total
			FROM cache_entries GROUP BY rule_id) c ON c.rule_id = r.id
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
	return out, rows.Err()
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
		 spec_version,mock_spec,upstream_spec,examples,allow_match_only,builtin,group_id,mode,sse_replay,fallback,ws_spec,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.ID, r.Name, b2i(r.Enabled), r.Priority, jsonString(r.Methods),
		r.LocalPath, r.TargetURL, r.QueryMode, b2i(r.CacheEnabled), r.CacheTTL,
		jsonString(r.CacheStatus), jsonString(r.KeyParts),
		r.SpecVersion, specJSON(r.Mock), specJSON(r.Upstream), jsonString(r.Examples), b2i(r.AllowMatchOnly), b2i(r.Builtin),
		r.GroupID, r.Mode, r.SSEReplay, fallbackJSON(r.Fallback), wsJSON(r.WS), r.CreatedAt, r.UpdatedAt)
	if err != nil {
		return err
	}
	s.bumpRules()
	return nil
}

// UpdateRule 更新规则（保留创建时间）。
func (s *Store) UpdateRule(r *Rule) error {
	if len(r.Methods) == 0 {
		r.Methods = []string{"*"}
	}
	r.UpdatedAt = nowStr()
	r.Mode = NormalizeMode(r.Mode)
	r.SSEReplay = NormalizeSSEReplay(r.SSEReplay)
	res, err := s.db.Exec(`UPDATE rules SET name=?, enabled=?, priority=?, methods=?, local_path=?,
		target_url=?, query_mode=?, cache_enabled=?, cache_ttl=?, cache_status=?, key_parts=?,
		spec_version=?, mock_spec=?, upstream_spec=?, examples=?, allow_match_only=?, builtin=?,
		group_id=?, mode=?, sse_replay=?, fallback=?, ws_spec=?, updated_at=?
		WHERE id=?`,
		r.Name, b2i(r.Enabled), r.Priority, jsonString(r.Methods),
		r.LocalPath, r.TargetURL, r.QueryMode, b2i(r.CacheEnabled), r.CacheTTL,
		jsonString(r.CacheStatus), jsonString(r.KeyParts),
		r.SpecVersion, specJSON(r.Mock), specJSON(r.Upstream), jsonString(r.Examples), b2i(r.AllowMatchOnly), b2i(r.Builtin),
		r.GroupID, r.Mode, r.SSEReplay, fallbackJSON(r.Fallback), wsJSON(r.WS), r.UpdatedAt, r.ID)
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
func (s *Store) DeleteRule(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM entry_variants WHERE key_hash IN (SELECT key_hash FROM cache_entries WHERE rule_id=?)`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM cache_entries WHERE rule_id=?`, id); err != nil {
		return err
	}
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

const groupCols = `g.id, g.name, g.slug, g.description, IFNULL(c.cnt,0), g.created_at, g.updated_at`

func scanGroup(scan func(dest ...any) error) (*Group, error) {
	var g Group
	err := scan(&g.ID, &g.Name, &g.Slug, &g.Description, &g.RuleCount, &g.CreatedAt, &g.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &g, nil
}

const groupJoin = ` FROM groups g
	LEFT JOIN (SELECT group_id, COUNT(*) AS cnt FROM rules GROUP BY group_id) c ON c.group_id = g.id`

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
	now := nowStr()
	g.CreatedAt, g.UpdatedAt = now, now
	_, err := s.db.Exec(`INSERT INTO groups (id,name,slug,description,created_at,updated_at)
		VALUES (?,?,?,?,?,?)`, g.ID, g.Name, g.Slug, g.Description, g.CreatedAt, g.UpdatedAt)
	if isUniqueSlugErr(err) {
		return ErrSlugTaken
	}
	return err
}

// UpdateGroup 更新分组名称/标识/描述。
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
	g.UpdatedAt = nowStr()
	res, err := s.db.Exec(`UPDATE groups SET name=?, slug=?, description=?, updated_at=? WHERE id=?`,
		g.Name, g.Slug, g.Description, g.UpdatedAt, g.ID)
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
	_, err := s.db.Exec(`INSERT INTO cache_entries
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
	if c.RespHeaders == nil {
		c.RespHeaders = map[string][]string{}
	}
	sseDelays := ""
	if len(c.SSEDelays) > 0 {
		sseDelays = jsonString(c.SSEDelays)
	}
	res, err := s.db.Exec(`UPDATE cache_entries SET status=?, content_type=?, resp_headers=?, body=?, body_size=?, sse_delays=? WHERE key_hash=?`,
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
	rows, err := s.db.Query(`SELECT `+variantCols+` FROM entry_variants WHERE key_hash=? ORDER BY priority DESC, created_at ASC`, hash)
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
	row := s.db.QueryRow(`SELECT `+variantCols+` FROM entry_variants WHERE key_hash=? AND id=?`, hash, id)
	return scanVariant(row.Scan)
}

// bestVariant 返回优先级最高的副本；没有副本时返回 nil。
func (s *Store) bestVariant(hash string) (*EntryVariant, error) {
	row := s.db.QueryRow(`SELECT `+variantCols+` FROM entry_variants WHERE key_hash=? ORDER BY priority DESC, created_at ASC LIMIT 1`, hash)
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
	_, err = s.db.Exec(`INSERT INTO entry_variants `+`(id,key_hash,name,status,content_type,resp_headers,body,body_size,sse_delays,priority,created_at,updated_at)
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
	_, err = s.db.Exec(`UPDATE entry_variants SET name=?, status=?, content_type=?, resp_headers=?, body=?, body_size=?, sse_delays=?, updated_at=? WHERE key_hash=? AND id=?`,
		v.Name, v.Status, v.ContentType, jsonString(v.RespHeaders), v.Body, len(v.Body),
		jsonStringOrEmpty(v.SSEDelays), v.UpdatedAt, hash, id)
	if err != nil {
		return nil, err
	}
	return v, nil
}

// DeleteVariant 删除副本。
func (s *Store) DeleteVariant(hash, id string) error {
	res, err := s.db.Exec(`DELETE FROM entry_variants WHERE key_hash=? AND id=?`, hash, id)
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
	tx, err := s.db.Begin()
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
	sseDelays := ""
	if len(delays) > 0 {
		sseDelays = jsonString(delays)
	}
	res, err := s.db.Exec(`UPDATE cache_entries SET body=?, body_size=?, sse_delays=? WHERE key_hash=?`,
		body, len(body), sseDelays, hash)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

const entryCols = `e.key_hash, e.rule_id, IFNULL(r.name,''), e.method, e.key_display, e.target_url,
		e.status, e.content_type, e.body_size,
		COALESCE(NULLIF(e.req_body_total,0), COALESCE(LENGTH(e.req_body),0)),
		e.created_at, e.expires_at, e.hits, e.vars, e.priority`

func scanEntry(scan func(dest ...any) error) (*CacheEntry, error) {
	var e CacheEntry
	var expires sql.NullString
	var vars string
	err := scan(&e.KeyHash, &e.RuleID, &e.RuleName, &e.Method, &e.KeyDisplay, &e.TargetURL,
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
	row := s.db.QueryRow(`SELECT `+entryCols+`, e.resp_headers, e.req_headers, e.body, e.req_body, e.sse_delays
		FROM cache_entries e LEFT JOIN rules r ON r.id = e.rule_id WHERE e.key_hash = ?`, hash)
	var fe FullEntry
	var expires sql.NullString
	var respHdr, reqHdr, vars, sseDelays string
	err := row.Scan(&fe.KeyHash, &fe.RuleID, &fe.RuleName, &fe.Method, &fe.KeyDisplay, &fe.TargetURL,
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

// ListEntries 缓存条目列表（ruleID/q 过滤，created_at 倒序）。
func (s *Store) ListEntries(ruleID, q string, limit, offset int) ([]CacheEntry, int64, error) {
	where := " WHERE 1=1"
	var args []any
	if ruleID != "" {
		where += " AND e.rule_id = ?"
		args = append(args, ruleID)
	}
	if q != "" {
		where += " AND (e.key_display LIKE ? ESCAPE '\\' OR e.key_hash LIKE ? ESCAPE '\\' OR e.target_url LIKE ? ESCAPE '\\' OR IFNULL(r.name,'') LIKE ? ESCAPE '\\')"
		like := likePattern(q)
		args = append(args, like, like, like, like)
	}
	var total int64
	if err := s.db.QueryRow("SELECT COUNT(*) FROM cache_entries e LEFT JOIN rules r ON r.id = e.rule_id"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	if offset < 0 {
		offset = 0
	}
	args = append(args, limit, offset)
	rows, err := s.db.Query(`SELECT `+entryCols+` FROM cache_entries e
		LEFT JOIN rules r ON r.id = e.rule_id`+where+` ORDER BY e.created_at DESC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []CacheEntry
	for rows.Next() {
		e, err := scanEntry(rows.Scan)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *e)
	}
	if err := rows.Err(); err != nil {
		return nil, total, err
	}
	rows.Close()
	if err := s.attachVariants(out); err != nil {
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
	rows, err := s.db.Query(`SELECT key_hash, id, name, status, content_type, body_size, priority
		FROM entry_variants WHERE key_hash IN (`+strings.Join(ph, ",")+`)
		ORDER BY priority DESC, created_at ASC`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	byHash := map[string][]variantInfo{}
	for rows.Next() {
		var hash string
		var v variantInfo
		if err := rows.Scan(&hash, &v.id, &v.name, &v.status, &v.contentType, &v.bodySize, &v.priority); err != nil {
			return err
		}
		byHash[hash] = append(byHash[hash], v)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range entries {
		vs := byHash[entries[i].KeyHash]
		entries[i].VariantCount = int64(len(vs))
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
func (s *Store) DeleteEntry(hash string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM entry_variants WHERE key_hash=?`, hash); err != nil {
		return err
	}
	res, err := tx.Exec(`DELETE FROM cache_entries WHERE key_hash=?`, hash)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// Flush 清空缓存；ruleID 非空时仅清空该规则。返回删除条数。
func (s *Store) Flush(ruleID string) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if ruleID == "" {
		if _, err := tx.Exec(`DELETE FROM entry_variants`); err != nil {
			return 0, err
		}
	} else if _, err := tx.Exec(`DELETE FROM entry_variants WHERE key_hash IN (SELECT key_hash FROM cache_entries WHERE rule_id=?)`, ruleID); err != nil {
		return 0, err
	}
	var res sql.Result
	if ruleID == "" {
		res, err = tx.Exec(`DELETE FROM cache_entries`)
	} else {
		res, err = tx.Exec(`DELETE FROM cache_entries WHERE rule_id=?`, ruleID)
	}
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}

// IncrementHit 命中计数 +1。
func (s *Store) IncrementHit(hash string) {
	_, _ = s.db.Exec(`UPDATE cache_entries SET hits = hits + 1 WHERE key_hash=?`, hash)
}

// PurgeExpired 删除已过期的缓存条目（含副本），返回删除条数。
// 由后台定时任务调用：过期条目不必等到再次被访问才清理。
func (s *Store) PurgeExpired() (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM entry_variants WHERE key_hash IN (
		SELECT key_hash FROM cache_entries WHERE expires_at IS NOT NULL AND expires_at <> '' AND expires_at < ?)`, nowStr()); err != nil {
		return 0, err
	}
	res, err := tx.Exec(`DELETE FROM cache_entries WHERE expires_at IS NOT NULL AND expires_at <> '' AND expires_at < ?`, nowStr())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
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
	if err := s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(body_size),0) FROM cache_entries`).
		Scan(&st.Entries, &st.TotalBytes); err != nil {
		return nil, err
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
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if d := st.Hits + st.Misses; d > 0 {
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
