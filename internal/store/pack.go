package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// ListEntriesFullByRule 返回某规则下全部缓存条目（含请求/响应体），按创建时间升序。
func (s *Store) ListEntriesFullByRule(ruleID string) ([]FullEntry, error) {
	db, _, err := s.cacheDBForGroup(s.groupIDOfRule(ruleID))
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT `+entryCols+`, e.resp_headers, e.req_headers, e.body, e.req_body, e.sse_delays
		FROM cache_entries e
		WHERE e.rule_id = ? ORDER BY e.created_at ASC`, ruleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FullEntry
	for rows.Next() {
		var fe FullEntry
		var expires sql.NullString
		var respHdr, reqHdr, vars, sseDelays string
		if err := rows.Scan(&fe.KeyHash, &fe.RuleID, &fe.Method, &fe.KeyDisplay, &fe.TargetURL,
			&fe.Status, &fe.ContentType, &fe.BodySize, &fe.ReqBodySize, &fe.CreatedAt, &expires, &fe.Hits, &vars, &fe.Priority,
			&respHdr, &reqHdr, &fe.Body, &fe.ReqBody, &sseDelays); err != nil {
			return nil, err
		}
		fe.ExpiresAt = expires.String
		fe.RuleName = s.ruleNameOf(fe.RuleID)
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
		out = append(out, fe)
	}
	return out, rows.Err()
}

// ImportedEntry 导入的缓存条目：保留原始创建/过期时间与命中数。
type ImportedEntry struct {
	KeyHash     string
	KeyDisplay  string
	RuleID      string
	Method      string
	TargetURL   string
	Status      int
	ContentType string
	RespHeaders map[string][]string
	ReqHeaders  map[string][]string
	Body        []byte
	ReqBody     []byte
	SSEDelays   []int64
	CreatedAt   string
	ExpiresAt   string
	Hits        int64
	Priority    int64
	Vars        map[string]string
}

// ImportEntry 以导入内容整体覆盖缓存条目及其副本列表。
func (s *Store) ImportEntry(e *ImportedEntry, variants []EntryVariant) error {
	// 与迁移互斥：导入不能把条目写进正在搬离的源库。
	if err := s.beginCacheWrite(); err != nil {
		return err
	}
	defer s.endCacheWrite()
	if e.KeyHash == "" {
		return errors.New("缓存 Key 不能为空")
	}
	if e.Vars == nil {
		e.Vars = map[string]string{}
	}
	createdAt := e.CreatedAt
	if createdAt == "" {
		createdAt = nowStr()
	}
	var expires any
	if e.ExpiresAt != "" {
		expires = e.ExpiresAt
	}
	sseDelays := ""
	if len(e.SSEDelays) > 0 {
		sseDelays = jsonString(e.SSEDelays)
	}
	hits := e.Hits
	if hits < 0 {
		hits = 0
	}
	cdb, _, cErr := s.cacheDBForGroup(s.groupIDOfRule(e.RuleID))
	if cErr != nil {
		return cErr
	}
	tx, err := cdb.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO cache_entries
		(key_hash,rule_id,method,key_display,target_url,status,content_type,resp_headers,req_headers,body,req_body,body_size,created_at,expires_at,hits,vars,sse_delays,priority)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(key_hash) DO UPDATE SET
			rule_id=excluded.rule_id, method=excluded.method, key_display=excluded.key_display,
			target_url=excluded.target_url, status=excluded.status, content_type=excluded.content_type,
			resp_headers=excluded.resp_headers, req_headers=excluded.req_headers,
			body=excluded.body, req_body=excluded.req_body, body_size=excluded.body_size,
			created_at=excluded.created_at, expires_at=excluded.expires_at, hits=excluded.hits,
			vars=excluded.vars, sse_delays=excluded.sse_delays, priority=excluded.priority`,
		e.KeyHash, e.RuleID, e.Method, e.KeyDisplay, e.TargetURL, e.Status, e.ContentType,
		jsonString(e.RespHeaders), jsonString(e.ReqHeaders), e.Body, e.ReqBody, len(e.Body),
		createdAt, expires, hits, jsonString(e.Vars), sseDelays, e.Priority); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM entry_variants WHERE key_hash=?`, e.KeyHash); err != nil {
		return err
	}
	for i := range variants {
		v := &variants[i]
		id := v.ID
		if id == "" {
			id = newID()
		}
		var otherHash string
		switch err := tx.QueryRow(`SELECT key_hash FROM entry_variants WHERE id=?`, id).Scan(&otherHash); {
		case err == nil:
			if otherHash != e.KeyHash {
				id = newID()
			}
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		vCreated := v.CreatedAt
		if vCreated == "" {
			vCreated = createdAt
		}
		vUpdated := v.UpdatedAt
		if vUpdated == "" {
			vUpdated = vCreated
		}
		vDelays := ""
		if len(v.SSEDelays) > 0 {
			vDelays = jsonString(v.SSEDelays)
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO entry_variants
			(id,key_hash,name,status,content_type,resp_headers,body,body_size,sse_delays,priority,created_at,updated_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, e.KeyHash, v.Name, v.Status, v.ContentType, jsonString(v.RespHeaders), v.Body, len(v.Body),
			vDelays, v.Priority, vCreated, vUpdated); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ParseEntryExpiry 解析缓存条目的过期时间；空值表示永不过期。
func ParseEntryExpiry(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
