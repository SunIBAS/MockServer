package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
)

// 迁移阶段。只用于持久化诊断与重启提示，恢复时总是从复制阶段重跑（各步幂等）。
const (
	migratePhaseCopy    = "copy"
	migratePhaseVerify  = "verify"
	migratePhaseSwitch  = "switch"
	migratePhaseCleanup = "cleanup"

	migrationStateKey = "migration.state"
)

// canonicalDBPath 计算一个 SQLite 文件的身份：绝对路径 + 清理 + 解析软链接/junction，
// Windows 下再统一小写。用于判重与「源/目标是否同一物理文件」护栏。
func canonicalDBPath(path string) string {
	p := strings.TrimSpace(path)
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	abs = filepath.Clean(abs)
	if resolved, err := filepath.EvalSymlinks(abs); err == nil && resolved != "" {
		abs = filepath.Clean(resolved)
	}
	if runtime.GOOS == "windows" {
		abs = strings.ToLower(abs)
	}
	return abs
}

// sameDBFile 判断两个路径是否指向同一物理文件。
func sameDBFile(a, b string) bool {
	ca, cb := canonicalDBPath(a), canonicalDBPath(b)
	return ca != "" && ca == cb
}

// beginMigration 取得全局迁移锁：与缓存写入互斥（写入侧 TryRLock），同一时刻只允许一个迁移/搬移。
func (s *Store) beginMigration() error {
	if !s.migrateGate.TryLock() {
		return ErrMigrateBusy
	}
	s.mu.Lock()
	if s.migrating {
		s.mu.Unlock()
		s.migrateGate.Unlock()
		return ErrMigrateBusy
	}
	s.migrating = true
	s.mu.Unlock()
	return nil
}

func (s *Store) endMigration() {
	s.mu.Lock()
	s.migrating = false
	s.mu.Unlock()
	s.migrateGate.Unlock()
}

// MigrationState 读取未完成的迁移（没有时返回 false）。
func (s *Store) MigrationState() (*MigrationState, bool) {
	raw, ok := s.GetSetting(migrationStateKey)
	if !ok || strings.TrimSpace(raw) == "" {
		return nil, false
	}
	var st MigrationState
	if err := json.Unmarshal([]byte(raw), &st); err != nil || st.GroupID == "" || st.TargetDBID == "" {
		return nil, false
	}
	return &st, true
}

func (s *Store) saveMigrationState(st *MigrationState) error {
	st.UpdatedAt = nowStr()
	if st.StartedAt == "" {
		st.StartedAt = st.UpdatedAt
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return s.SetSetting(migrationStateKey, string(raw))
}

func (s *Store) clearMigrationState() error {
	return s.SetSetting(migrationStateKey, "")
}

// cacheDBIDForGroup 返回分组绑定的缓存库 ID；空绑定按当前默认库解释。
func (s *Store) cacheDBIDForGroup(groupID string) string {
	if strings.TrimSpace(groupID) != "" {
		var bid string
		_ = s.db.QueryRow(`SELECT IFNULL(cache_db_id,'') FROM groups WHERE id=?`, groupID).Scan(&bid)
		if bid = strings.TrimSpace(bid); bid != "" {
			return bid
		}
	}
	return s.defaultCacheIDOr()
}

// migrateGroupCache 整组迁移：复制 → 校验 → 切绑 → 清理源库。
// 迁移意图与阶段写入系统库；任一步失败都保留源数据与旧绑定，重跑可收敛。
func (s *Store) migrateGroupCache(groupID, targetDBID string) (int64, int64, error) {
	groupID = strings.TrimSpace(groupID)
	g, err := s.GetGroup(groupID)
	if err != nil {
		return 0, 0, err
	}
	srcID := strings.TrimSpace(g.CacheDBID)
	if srcID == "" {
		srcID = s.defaultCacheIDOr()
	}
	dstID := strings.TrimSpace(targetDBID)
	if dstID == "" {
		dstID = s.defaultCacheIDOr()
	}
	if srcID == "" || dstID == "" {
		return 0, 0, ErrDBNotFound
	}

	pending, hasPending := s.MigrationState()
	if hasPending {
		if pending.GroupID != groupID {
			return 0, 0, ErrMigrateBusy
		}
		if pending.TargetDBID != dstID {
			// 禁止 A→B 中断后改 A→C：必须先按原目标恢复完成。
			return 0, 0, ErrMigratePending
		}
	} else if srcID == dstID {
		return 0, 0, nil
	}

	srcRow, err := s.GetSQLiteDB(srcID)
	if err != nil {
		return 0, 0, err
	}
	dstRow, err := s.GetSQLiteDB(dstID)
	if err != nil {
		return 0, 0, err
	}
	if sameDBFile(srcRow.Path, dstRow.Path) {
		return 0, 0, ErrDBSameFile
	}

	if err := s.beginMigration(); err != nil {
		return 0, 0, err
	}
	defer s.endMigration()

	if hasPending {
		return s.runGroupMigration(pending)
	}
	st := &MigrationState{
		GroupID:    groupID,
		SourceDBID: srcID,
		TargetDBID: dstID,
		Phase:      migratePhaseCopy,
	}
	if err := s.saveMigrationState(st); err != nil {
		return 0, 0, err
	}
	return s.runGroupMigration(st)
}

// runGroupMigration 从复制阶段完整重跑一次迁移；所有步骤幂等，可在重启后恢复。
func (s *Store) runGroupMigration(st *MigrationState) (int64, int64, error) {
	if _, err := s.GetGroup(st.GroupID); err != nil {
		return 0, 0, err
	}
	srcRow, err := s.GetSQLiteDB(st.SourceDBID)
	if err != nil {
		return 0, 0, err
	}
	dstRow, err := s.GetSQLiteDB(st.TargetDBID)
	if err != nil {
		return 0, 0, err
	}
	if sameDBFile(srcRow.Path, dstRow.Path) {
		return 0, 0, ErrDBSameFile
	}
	srcDB, _, err := s.touchCache(st.SourceDBID)
	if err != nil {
		return 0, 0, err
	}
	dstDB, _, err := s.touchCache(st.TargetDBID)
	if err != nil {
		return 0, 0, err
	}
	rids := s.ruleIDsOfGroup(st.GroupID)
	st.RuleIDs = rids
	st.Phase = migratePhaseCopy
	if err := s.saveMigrationState(st); err != nil {
		return 0, 0, err
	}

	var moved, bytes int64
	for _, rid := range rids {
		var cnt, byt int64
		_ = srcDB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(e.body_size + COALESCE((
			SELECT SUM(v.body_size) FROM entry_variants v WHERE v.key_hash = e.key_hash),0)),0)
			FROM cache_entries e WHERE e.rule_id=?`, rid).Scan(&cnt, &byt)
		if err := copyEntriesBetween(srcDB, dstDB, rid); err != nil {
			return moved, bytes, err
		}
		moved += cnt
		bytes += byt
	}
	st.Entries, st.Bytes = moved, bytes

	// 校验：源库每一条都必须在目标库存在，且正文长度一致；副本数量不少于源库。
	st.Phase = migratePhaseVerify
	if err := s.saveMigrationState(st); err != nil {
		return moved, bytes, err
	}
	for _, rid := range rids {
		if err := verifyRuleCopied(srcDB, dstDB, rid); err != nil {
			return moved, bytes, err
		}
	}

	// 校验通过后才改绑；改绑成功即视为数据已可用，源库清理失败只会留下重复副本。
	st.Phase = migratePhaseSwitch
	if err := s.saveMigrationState(st); err != nil {
		return moved, bytes, err
	}
	if _, err := s.db.Exec(`UPDATE groups SET cache_db_id=?, updated_at=? WHERE id=?`, st.TargetDBID, nowStr(), st.GroupID); err != nil {
		return moved, bytes, err
	}
	s.bumpRules()

	st.Phase = migratePhaseCleanup
	_ = s.saveMigrationState(st)
	for _, rid := range rids {
		if err := deleteRuleInDB(srcDB, rid); err != nil {
			return moved, bytes, fmt.Errorf("已改绑但清理源库失败（数据仍完整，可重试恢复）: %w", err)
		}
	}
	_, _ = srcDB.Exec(`DELETE FROM entry_variants WHERE key_hash NOT IN (SELECT key_hash FROM cache_entries)`)
	if err := s.clearMigrationState(); err != nil {
		return moved, bytes, err
	}
	return moved, bytes, nil
}

// ResumeMigration 按持久化的意图继续未完成的迁移。
func (s *Store) ResumeMigration() (int64, int64, error) {
	st, ok := s.MigrationState()
	if !ok {
		return 0, 0, ErrNoMigration
	}
	if err := s.beginMigration(); err != nil {
		return 0, 0, err
	}
	defer s.endMigration()
	return s.runGroupMigration(st)
}

// verifyRuleCopied 校验某规则的条目与副本已完整复制到目标库。
func verifyRuleCopied(src, dst *sql.DB, ruleID string) error {
	rows, err := src.Query(`SELECT key_hash, body_size, LENGTH(body) FROM cache_entries WHERE rule_id=?`, ruleID)
	if err != nil {
		return err
	}
	type row struct {
		hash string
		size int64
		blen int64
	}
	var pending []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.hash, &r.size, &r.blen); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, r := range pending {
		var n int
		if err := dst.QueryRow(`SELECT COUNT(*) FROM cache_entries
			WHERE key_hash=? AND body_size=? AND LENGTH(body)=?`, r.hash, r.size, r.blen).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("迁移校验失败：key_hash=%s（规则 %s）未完整复制到目标库，已保留源数据与旧绑定", r.hash, ruleID)
		}
		var sv, dv int
		if err := src.QueryRow(`SELECT COUNT(*) FROM entry_variants WHERE key_hash=?`, r.hash).Scan(&sv); err != nil {
			return err
		}
		if err := dst.QueryRow(`SELECT COUNT(*) FROM entry_variants WHERE key_hash=?`, r.hash).Scan(&dv); err != nil {
			return err
		}
		if dv < sv {
			return fmt.Errorf("迁移校验失败：key_hash=%s 的副本未完整复制（源 %d / 目标 %d）", r.hash, sv, dv)
		}
	}
	return nil
}

// MigrateRuleCache 把单条规则的缓存从旧组绑定的库搬到新组绑定的库；
// 用于规则换组（先搬缓存再改 group_id），避免旧库留下孤儿条目。
func (s *Store) MigrateRuleCache(ruleID, oldGroupID, newGroupID string) error {
	ruleID = strings.TrimSpace(ruleID)
	if ruleID == "" {
		return nil
	}
	if strings.TrimSpace(oldGroupID) == strings.TrimSpace(newGroupID) {
		return nil
	}
	// 待恢复的迁移正在处理这两个分组之一：换组会把条目搬离迁移目标，必须等迁移收尾。
	if st, ok := s.MigrationState(); ok && (st.GroupID == strings.TrimSpace(oldGroupID) || st.GroupID == strings.TrimSpace(newGroupID)) {
		return ErrMigratePending
	}
	srcID := s.cacheDBIDForGroup(oldGroupID)
	dstID := s.cacheDBIDForGroup(newGroupID)
	if srcID == "" || dstID == "" || srcID == dstID {
		return nil
	}
	srcRow, err := s.GetSQLiteDB(srcID)
	if err != nil {
		return err
	}
	dstRow, err := s.GetSQLiteDB(dstID)
	if err != nil {
		return err
	}
	if sameDBFile(srcRow.Path, dstRow.Path) {
		// 同一物理文件：条目本来就在目标位置，换组不需要搬。
		return nil
	}
	if err := s.beginMigration(); err != nil {
		return err
	}
	defer s.endMigration()
	srcDB, _, err := s.touchCache(srcID)
	if err != nil {
		return err
	}
	dstDB, _, err := s.touchCache(dstID)
	if err != nil {
		return err
	}
	if err := copyEntriesBetween(srcDB, dstDB, ruleID); err != nil {
		return err
	}
	if err := verifyRuleCopied(srcDB, dstDB, ruleID); err != nil {
		return err
	}
	return deleteRuleInDB(srcDB, ruleID)
}

// ruleIDsOfGroup 返回分组下的规则 ID。
func (s *Store) ruleIDsOfGroup(groupID string) []string {
	rows, err := s.db.Query(`SELECT id FROM rules WHERE group_id=? ORDER BY priority ASC, id ASC`, groupID)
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
