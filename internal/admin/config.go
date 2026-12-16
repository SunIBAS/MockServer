package admin

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"mock_server/internal/store"
)

// ---- 运行配置与 SQLite 文件管理 ----

func (s *Server) getConfig(w http.ResponseWriter, r *http.Request) {
	cfg := s.st.GetRuntimeConfig()
	// 当前监听地址由启动参数决定，另行返回供前端展示。
	cur := ""
	if s.currentAddr != nil {
		cur = s.currentAddr()
	}
	writeJSON(w, 200, map[string]any{
		"addr":                 cfg.Addr,
		"current_addr":         cur,
		"max_body_mb":          cfg.MaxBodyMB,
		"upstream_timeout_sec": cfg.UpstreamTimeoutSec,
		"admin_token_set":      cfg.AdminTokenSet,
	})
}

func (s *Server) updateConfig(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Addr               string  `json:"addr"`
		MaxBodyMB          int64   `json:"max_body_mb"`
		UpstreamTimeoutSec int     `json:"upstream_timeout_sec"`
		AdminToken         *string `json:"admin_token"`
	}
	if !decode(w, r, &in) {
		return
	}
	cfg := store.RuntimeConfig{
		Addr:               in.Addr,
		MaxBodyMB:          in.MaxBodyMB,
		UpstreamTimeoutSec: in.UpstreamTimeoutSec,
	}
	if err := s.st.SetRuntimeConfig(cfg); err != nil {
		httpError(w, 400, err.Error())
		return
	}
	if in.AdminToken != nil {
		tk := strings.TrimSpace(*in.AdminToken)
		// 空字符串表示保持不变；显式清除用 clear=true
		if tk != "" {
			if err := s.st.SetAdminToken(tk); err != nil {
				httpError(w, 400, err.Error())
				return
			}
			if s.applyToken != nil {
				s.applyToken(tk)
			}
		}
	}
	if s.onProxyConfig != nil {
		s.onProxyConfig(cfg.MaxBodyMB<<20, time.Duration(cfg.UpstreamTimeoutSec)*time.Second)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "restart_required_for_addr": true})
}

func (s *Server) clearAdminToken(w http.ResponseWriter, r *http.Request) {
	if err := s.st.SetAdminToken(""); err != nil {
		httpError(w, 500, err.Error())
		return
	}
	if s.applyToken != nil {
		s.applyToken("")
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) listSQLiteDBs(w http.ResponseWriter, r *http.Request) {
	dbs, err := s.st.ListSQLiteDBs()
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	if dbs == nil {
		dbs = []store.SQLiteDB{}
	}
	writeJSON(w, 200, dbs)
}

func (s *Server) createSQLiteDB(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	if !decode(w, r, &in) {
		return
	}
	d, err := s.st.CreateCacheDB(in.Name, in.Path)
	if err != nil {
		dbErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, d)
}

func (s *Server) deleteSQLiteDB(w http.ResponseWriter, r *http.Request) {
	if err := s.st.DeleteCacheDB(r.PathValue("id")); err != nil {
		dbErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) setDefaultSQLiteDB(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in struct {
		Confirm bool `json:"confirm"`
	}
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			httpError(w, http.StatusBadRequest, "请求体不是有效的 JSON: "+err.Error())
			return
		}
	}
	impact, err := s.st.DefaultCacheImpact(id)
	if err != nil {
		dbErr(w, err)
		return
	}
	if impact.Groups > 0 && !in.Confirm {
		// 老库升级后仍可能有空绑定分组：先让前端展示影响面，确认后再切。
		writeJSON(w, 409, map[string]any{
			"error":  "切换默认库会影响尚未绑定缓存库的历史分组，请确认后重试",
			"impact": impact,
		})
		return
	}
	if err := s.st.SetDefaultCacheDB(id, in.Confirm); err != nil {
		dbErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "impact": impact})
}

// defaultPreview 返回切换默认库会影响的历史分组与条目数。
func (s *Server) defaultPreview(w http.ResponseWriter, r *http.Request) {
	impact, err := s.st.DefaultCacheImpact(r.PathValue("id"))
	if err != nil {
		dbErr(w, err)
		return
	}
	writeJSON(w, 200, impact)
}

// migrationState 返回未完成的迁移（没有时 pending=false）。
func (s *Server) migrationState(w http.ResponseWriter, r *http.Request) {
	st, ok := s.st.MigrationState()
	if !ok {
		writeJSON(w, 200, map[string]any{"pending": false})
		return
	}
	writeJSON(w, 200, map[string]any{"pending": true, "migration": st})
}

// resumeMigration 按持久化意图继续未完成的迁移。
func (s *Server) resumeMigration(w http.ResponseWriter, r *http.Request) {
	n, byt, err := s.st.ResumeMigration()
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNoMigration):
			httpError(w, 404, "没有待恢复的迁移")
		case errors.Is(err, store.ErrMigrateBusy):
			httpError(w, 409, "已有迁移正在进行，请稍后再试")
		case errors.Is(err, store.ErrDBSameFile):
			httpError(w, 400, "源库与目标库是同一个物理文件，已拒绝迁移以保护数据")
		default:
			httpError(w, 500, err.Error())
		}
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "entries": n, "bytes": byt})
}

// checkpointWAL 把各库 WAL 合并回主文件，便于停机备份。
func (s *Server) checkpointWAL(w http.ResponseWriter, r *http.Request) {
	if err := s.st.Checkpoint(); err != nil {
		httpError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// groupCachePreview 预览某分组在当前库的缓存占用与目标库。
func (s *Server) groupCachePreview(w http.ResponseWriter, r *http.Request) {
	g, err := s.st.GetGroup(r.PathValue("id"))
	if err != nil {
		groupErr(w, err)
		return
	}
	target := r.URL.Query().Get("target_db_id")
	cnt, byt, err := s.st.GroupCacheStat(g.ID)
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	curID := g.CacheDBID
	curName := g.CacheDBName
	writeJSON(w, 200, map[string]any{
		"group_id":        g.ID,
		"group_name":      g.Name,
		"current_db_id":   curID,
		"current_db_name": curName,
		"target_db_id":    target,
		"entries":         cnt,
		"bytes":           byt,
	})
}

// migrateGroupDB 确认后把整组缓存搬到目标库并改绑。
func (s *Server) migrateGroupDB(w http.ResponseWriter, r *http.Request) {
	var in struct {
		TargetDBID string `json:"target_db_id"`
	}
	if !decode(w, r, &in) {
		return
	}
	if _, err := s.st.GetSQLiteDB(strings.TrimSpace(in.TargetDBID)); err != nil && strings.TrimSpace(in.TargetDBID) != "" {
		dbErr(w, err)
		return
	}
	n, byt, err := s.st.MigrateGroupCache(r.PathValue("id"), strings.TrimSpace(in.TargetDBID))
	if err != nil {
		switch {
		case errors.Is(err, store.ErrMigrateBusy):
			httpError(w, 409, "已有迁移正在进行，请稍后再试")
		case errors.Is(err, store.ErrMigratePending):
			httpError(w, 409, "该分组有未完成的迁移；请先按原目标恢复完成或调用迁移恢复接口")
		case errors.Is(err, store.ErrDBSameFile):
			httpError(w, 400, "源库与目标库是同一个物理文件，已拒绝迁移以保护数据")
		default:
			httpError(w, 500, err.Error())
		}
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "entries": n, "bytes": byt})
}

func dbErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrDBNotFound):
		httpError(w, 404, "SQLite 文件不存在")
	case errors.Is(err, store.ErrDBDefault):
		httpError(w, 400, "默认库/系统库不允许删除或改作其他用途")
	case errors.Is(err, store.ErrDBInUse):
		httpError(w, 409, "该库仍有分组绑定，请先把分组迁走")
	case errors.Is(err, store.ErrDBPathTaken):
		httpError(w, 409, "该路径已登记为其他 SQLite 文件")
	case errors.Is(err, store.ErrDBSameFile):
		httpError(w, 400, "源库与目标库是同一个物理文件（可能是路径大小写/软链接别名），已拒绝操作")
	case errors.Is(err, store.ErrMigrateBusy):
		httpError(w, 409, "迁移进行中，请稍后再试")
	case errors.Is(err, store.ErrMigratePending):
		httpError(w, 409, "该库被未完成的迁移引用，请先恢复迁移")
	case errors.Is(err, store.ErrDefaultConfirm):
		httpError(w, 409, "仍有历史分组未绑定缓存库，切换默认库需要确认")
	case errors.Is(err, store.ErrInvalidDBPath):
		httpError(w, 400, "路径无效（不能为空，也不能是 -wal/-shm/-journal 伴生文件）")
	default:
		httpError(w, 500, err.Error())
	}
}
