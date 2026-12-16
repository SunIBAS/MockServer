package admin

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"mock_server/internal/rule"
	"mock_server/internal/store"
)

// Server 管理端：REST API + 内嵌静态页面。
type Server struct {
	st     *store.Store
	mux    *http.ServeMux
	static fs.FS

	// 规则校验结果按规则版本号缓存：规则没变时列表不必重复跑完整校验。
	valMu    sync.Mutex
	valGen   int64
	valCache map[string]*rule.ValidationReport

	// 以下回调由 main 装配：当前监听地址展示、令牌热更新、代理上限热更新。
	currentAddr   func() string
	applyToken    func(string)
	onProxyConfig func(maxBody int64, timeout time.Duration)
}

// WithSettings 注入运行配置回调（监听地址展示、令牌与代理参数热更新）。
func WithSettings(s *Server, addr func() string, applyToken func(string), onProxy func(int64, time.Duration)) {
	s.currentAddr, s.applyToken, s.onProxyConfig = addr, applyToken, onProxy
}

// New 创建管理端处理器；static 为前端静态资源（web 目录），可为 nil。
func New(st *store.Store, static fs.FS) http.Handler {
	return NewServer(st, static)
}

// NewServer 创建管理端 Server（需要注入回调时用它拿到 *Server 再调 WithSettings）。
func NewServer(st *store.Store, static fs.FS) *Server {
	s := &Server{st: st, static: static}
	m := http.NewServeMux()
	m.HandleFunc("GET /admin/api/groups", s.listGroups)
	m.HandleFunc("POST /admin/api/groups", s.createGroup)
	m.HandleFunc("PUT /admin/api/groups/{id}", s.updateGroup)
	m.HandleFunc("DELETE /admin/api/groups/{id}", s.deleteGroup)
	m.HandleFunc("GET /admin/api/rules", s.listRules)
	m.HandleFunc("POST /admin/api/rules", s.createRule)
	m.HandleFunc("PUT /admin/api/rules/{id}", s.updateRule)
	m.HandleFunc("DELETE /admin/api/rules/{id}", s.deleteRule)
	m.HandleFunc("POST /admin/api/rules/{id}/duplicate", s.duplicateRule)
	m.HandleFunc("POST /admin/api/rules/validate", s.validateRule)
	m.HandleFunc("GET /admin/api/entries", s.listEntries)
	m.HandleFunc("POST /admin/api/entries/batch-delete", s.batchDeleteEntries)
	m.HandleFunc("GET /admin/api/entries/{hash}/body", s.entryBody)
	m.HandleFunc("POST /admin/api/entries/{hash}/copy", s.copyEntry)
	m.HandleFunc("GET /admin/api/entries/{hash}/variants", s.listVariants)
	m.HandleFunc("POST /admin/api/entries/{hash}/variants", s.createVariant)
	m.HandleFunc("POST /admin/api/entries/{hash}/variants/reorder", s.reorderVariants)
	m.HandleFunc("GET /admin/api/entries/{hash}/variants/{vid}", s.getVariant)
	m.HandleFunc("PUT /admin/api/entries/{hash}/variants/{vid}", s.updateVariant)
	m.HandleFunc("DELETE /admin/api/entries/{hash}/variants/{vid}", s.deleteVariant)
	m.HandleFunc("PUT /admin/api/entries/{hash}/sse", s.updateEntrySSE)
	m.HandleFunc("PUT /admin/api/entries/{hash}", s.updateEntryContent)
	m.HandleFunc("GET /admin/api/entries/{hash}", s.getEntry)
	m.HandleFunc("DELETE /admin/api/entries/{hash}", s.deleteEntry)
	m.HandleFunc("POST /admin/api/flush", s.flush)
	m.HandleFunc("POST /admin/api/export", s.exportPack)
	m.HandleFunc("POST /admin/api/import", s.importPack)
	m.HandleFunc("GET /admin/api/logs", s.listLogs)
	m.HandleFunc("DELETE /admin/api/logs", s.clearLogs)
	m.HandleFunc("GET /admin/api/stats", s.stats)
	m.HandleFunc("GET /admin/api/config", s.getConfig)
	m.HandleFunc("PUT /admin/api/config", s.updateConfig)
	m.HandleFunc("POST /admin/api/config/clear-token", s.clearAdminToken)
	m.HandleFunc("GET /admin/api/sqlite-dbs", s.listSQLiteDBs)
	m.HandleFunc("POST /admin/api/sqlite-dbs", s.createSQLiteDB)
	m.HandleFunc("DELETE /admin/api/sqlite-dbs/{id}", s.deleteSQLiteDB)
	m.HandleFunc("POST /admin/api/sqlite-dbs/{id}/set-default", s.setDefaultSQLiteDB)
	m.HandleFunc("GET /admin/api/sqlite-dbs/{id}/default-preview", s.defaultPreview)
	m.HandleFunc("GET /admin/api/migrations", s.migrationState)
	m.HandleFunc("POST /admin/api/migrations/resume", s.resumeMigration)
	m.HandleFunc("POST /admin/api/maintenance/checkpoint", s.checkpointWAL)
	m.HandleFunc("GET /admin/api/groups/{id}/cache-preview", s.groupCachePreview)
	m.HandleFunc("POST /admin/api/groups/{id}/migrate-db", s.migrateGroupDB)
	m.HandleFunc("GET /admin/api/ai/schema", s.aiSchema)
	m.HandleFunc("POST /admin/api/ai/preview", s.aiPreview)
	m.HandleFunc("POST /admin/api/ai/apply", s.aiApply)
	m.HandleFunc("GET /admin/api/datasets", s.listDatasets)
	m.HandleFunc("POST /admin/api/datasets", s.createDataset)
	m.HandleFunc("GET /admin/api/datasets/{id}", s.getDataset)
	m.HandleFunc("DELETE /admin/api/datasets/{id}", s.deleteDataset)
	m.HandleFunc("POST /admin/api/datasets/{id}/reset", s.resetDataset)
	if static != nil {
		m.Handle("GET /admin/", serveStatic(static))
	}
	s.mux = m
	return s
}

// serveStatic 只返回 web/ 下真实存在的文件：不列目录，也不会把目录当文件返回。
func serveStatic(fsys fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/admin/")
		name = strings.TrimPrefix(path.Clean("/"+name), "/")
		if name == "" || strings.HasSuffix(r.URL.Path, "/") {
			name = path.Join(name, "index.html")
		}
		if !fs.ValidPath(name) {
			http.NotFound(w, r)
			return
		}
		info, err := fs.Stat(fsys, name)
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		// 页面随二进制内嵌，重新编译后内容会变；no-cache 让浏览器每次校验，
		// 避免升级后仍显示旧界面。
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, fsys, name)
	})
}

// MountMCP 挂载 MCP Streamable HTTP 处理器到 /admin/mcp。
func (s *Server) MountMCP(h http.Handler) {
	if h == nil {
		return
	}
	s.mux.Handle("GET /admin/mcp", h)
	s.mux.Handle("POST /admin/mcp", h)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/admin/api/") {
		// 管理接口没有 CSRF 令牌：浏览器里的其他网站可以发起「简单请求」
		// （如无 body 的 POST /admin/api/flush），Cookie 里的管理令牌也会被自动带上。
		// 因此写操作只接受同源请求；curl/脚本不带 Origin，照常放行。
		if !adminSameOrigin(r) {
			httpError(w, http.StatusForbidden, "拒绝跨站请求：请在管理界面内操作")
			return
		}
		limit := int64(8 << 20)
		if r.URL.Path == "/admin/api/import" {
			limit = maxPackBytes
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
	}
	s.mux.ServeHTTP(w, r)
}

// adminSameOrigin 判断一次管理接口请求是否来自同源页面。
// 只读方法不受限制（跨站读取本来就被浏览器 CORS 拦住）；
// 写方法在带 Origin 时必须与 Host（或反向代理给出的 X-Forwarded-Host）一致。
func adminSameOrigin(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false // 包含 Origin: null（沙箱 iframe、file:// 页面）
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	// 反向代理可能改写 Host，此时用转发头兜底。
	if fwd := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0]); fwd != "" {
		return strings.EqualFold(u.Host, fwd)
	}
	return false
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func httpError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		httpError(w, http.StatusBadRequest, "请求体不是有效的 JSON: "+err.Error())
		return false
	}
	return true
}

// ---- 分组 ----

func (s *Server) listGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := s.st.ListGroups()
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	if groups == nil {
		groups = []store.Group{}
	}
	writeJSON(w, 200, groups)
}

func groupErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrInvalidSlug):
		httpError(w, 400, "分组标识只能使用小写字母、数字和中划线，长度 1-40")
	case errors.Is(err, store.ErrSlugTaken):
		httpError(w, 400, "分组标识已被占用")
	case errors.Is(err, store.ErrNotFound):
		httpError(w, 404, "分组不存在")
	case errors.Is(err, store.ErrGroupNotEmpty):
		httpError(w, 409, "分组下还有规则，请先移动或删除规则")
	case errors.Is(err, store.ErrMigrateBusy):
		httpError(w, 409, "迁移进行中，分组改绑已暂缓，请稍后再试")
	case errors.Is(err, store.ErrMigratePending):
		httpError(w, 409, "该分组有未完成的迁移，请先恢复完成再改绑")
	case errors.Is(err, store.ErrDBSameFile):
		httpError(w, 400, "源库与目标库是同一个物理文件（可能是路径别名），已拒绝改绑以保护数据")
	default:
		httpError(w, 500, err.Error())
	}
}

func (s *Server) createGroup(w http.ResponseWriter, r *http.Request) {
	var g store.Group
	if !decode(w, r, &g) {
		return
	}
	if err := s.st.CreateGroup(&g); err != nil {
		groupErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, g)
}

func (s *Server) updateGroup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	old, err := s.st.GetGroup(id)
	if err != nil {
		groupErr(w, err)
		return
	}
	// 以现有分组为底再覆盖请求里出现的字段，避免只传部分字段时把名称/绑定清空。
	g := *old
	if err := json.NewDecoder(r.Body).Decode(&g); err != nil {
		httpError(w, http.StatusBadRequest, "请求体不是有效的 JSON: "+err.Error())
		return
	}
	g.ID = id
	g.CreatedAt = old.CreatedAt
	if err := s.st.UpdateGroup(&g); err != nil {
		groupErr(w, err)
		return
	}
	g.RuleCount = old.RuleCount
	writeJSON(w, 200, g)
}

func (s *Server) deleteGroup(w http.ResponseWriter, r *http.Request) {
	if err := s.st.DeleteGroup(r.PathValue("id")); err != nil {
		groupErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// resolveGroup 用 group_id 或 group_slug 绑定规则所属分组。
func (s *Server) resolveGroup(ru *store.Rule) error {
	var g *store.Group
	var err error
	switch {
	case strings.TrimSpace(ru.GroupID) != "":
		g, err = s.st.GetGroup(strings.TrimSpace(ru.GroupID))
	case strings.TrimSpace(ru.GroupSlug) != "":
		g, err = s.st.GetGroupBySlug(strings.ToLower(strings.TrimSpace(ru.GroupSlug)))
	default:
		return errors.New("请先选择规则分组，规则入口统一为 /redirect/{分组}/...")
	}
	if errors.Is(err, store.ErrNotFound) {
		return errors.New("所选分组不存在，请重新选择")
	}
	if err != nil {
		return err
	}
	ru.GroupID, ru.GroupSlug, ru.GroupName = g.ID, g.Slug, g.Name
	return nil
}

// ---- 规则 ----

func (s *Server) listRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.st.ListRules()
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	if rules == nil {
		rules = []store.Rule{}
	}
	gen := s.st.RuleGeneration()
	s.valMu.Lock()
	if s.valGen != gen || s.valCache == nil {
		s.valGen, s.valCache = gen, map[string]*rule.ValidationReport{}
	}
	cache := s.valCache
	s.valMu.Unlock()

	for i := range rules {
		// 旧规则在响应中转换成新模型；转换失败时保留旧字段并给出警告。
		_ = rule.EnsureSpec(&rules[i])
		s.valMu.Lock()
		report, ok := cache[rules[i].ID]
		s.valMu.Unlock()
		if !ok {
			report = rule.ValidateSpec(&rules[i])
			s.valMu.Lock()
			cache[rules[i].ID] = report
			s.valMu.Unlock()
		}
		rules[i].Valid = report.Valid
		rules[i].ValidationSummary = report.Summary
		rules[i].ValidationErrors = len(report.Errors)
		rules[i].ValidationWarnings = len(report.Warnings)
		rules[i].VarCount = len(report.Variables)
	}
	writeJSON(w, 200, rules)
}

func normalizeRule(r *store.Rule) error {
	if err := rule.Prepare(r); err != nil {
		return err
	}
	if r.QueryMode == "" {
		// 新规则由 SyncLegacyFields 写入；这里兜底。
		r.QueryMode = "merge"
	}
	return nil
}

func (s *Server) createRule(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		httpError(w, http.StatusBadRequest, "读取请求体失败: "+err.Error())
		return
	}
	var ru store.Rule
	if err := json.Unmarshal(raw, &ru); err != nil {
		httpError(w, http.StatusBadRequest, "请求体不是有效的 JSON: "+err.Error())
		return
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err == nil {
		// 默认启用规则、开启缓存、永不过期；显式传 false 仍可关闭。
		// 两个布尔字段必须一起兜底：只给 cache_enabled 兜底会让「没传 enabled」
		// 的调用方建出一条看似成功、实际永不生效的规则。
		if _, ok := probe["enabled"]; !ok {
			ru.Enabled = true
		}
		if _, ok := probe["cache_enabled"]; !ok {
			ru.CacheEnabled = store.NormalizeMode(ru.Mode) != store.ModeMock
		}
	}
	if err := s.resolveGroup(&ru); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := normalizeRule(&ru); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := rule.ValidateRule(&ru); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	ru.Builtin = false // 仅服务启动时可写入内置样例
	if err := s.st.CreateRule(&ru); err != nil {
		httpError(w, 500, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, ru)
}

func (s *Server) updateRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	old, err := s.st.GetRule(id)
	if errors.Is(err, store.ErrNotFound) {
		httpError(w, 404, "规则不存在")
		return
	}
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		httpError(w, http.StatusBadRequest, "读取请求体失败: "+err.Error())
		return
	}
	// 以现有规则为底再覆盖请求里出现的字段：
	// 请求没提到的字段（cache_ttl、ws、fallback、examples 等）保持原值，
	// 而不是被 JSON 反序列化的零值静默清空。
	ru := *old
	if err := json.Unmarshal(raw, &ru); err != nil {
		httpError(w, http.StatusBadRequest, "请求体不是有效的 JSON: "+err.Error())
		return
	}
	ru.ID = id
	ru.CreatedAt = old.CreatedAt
	ru.Builtin = old.Builtin
	if strings.TrimSpace(ru.GroupID) == "" && strings.TrimSpace(ru.GroupSlug) == "" {
		ru.GroupID, ru.GroupSlug, ru.GroupName = old.GroupID, old.GroupSlug, old.GroupName
	}
	if err := s.resolveGroup(&ru); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := normalizeRule(&ru); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := rule.ValidateRule(&ru); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.st.UpdateRule(&ru); err != nil {
		switch {
		case errors.Is(err, store.ErrMigrateBusy):
			httpError(w, http.StatusConflict, "缓存迁移进行中，规则换组已暂缓，请稍后再试")
		case errors.Is(err, store.ErrMigratePending):
			httpError(w, http.StatusConflict, "该分组有未完成的迁移，请先在设置页恢复完成再移动规则")
		case errors.Is(err, store.ErrDBSameFile):
			httpError(w, http.StatusBadRequest, "源库与目标库是同一个物理文件，已拒绝操作")
		default:
			httpError(w, 500, err.Error())
		}
		return
	}
	writeJSON(w, 200, ru)
}

func (s *Server) deleteRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	old, err := s.st.GetRule(id)
	if errors.Is(err, store.ErrNotFound) {
		httpError(w, 404, "规则不存在")
		return
	}
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	if old.Builtin {
		httpError(w, http.StatusBadRequest, "内置测试样例不允许删除，可在规则编辑器中停用")
		return
	}
	if err := s.st.DeleteRule(id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			httpError(w, 404, "规则不存在")
			return
		}
		if errors.Is(err, store.ErrMigrateBusy) {
			httpError(w, 409, "迁移进行中，请稍后再删除规则")
			return
		}
		if errors.Is(err, store.ErrMigratePending) {
			httpError(w, 409, "该分组有未完成的迁移，请先恢复完成再删除规则")
			return
		}
		httpError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// maxRuleName 规则名称长度上限（按字符计），与前端输入框一致。
const maxRuleName = 80

func clipRuleName(name string) string {
	runes := []rune(name)
	if len(runes) > maxRuleName {
		return string(runes[:maxRuleName])
	}
	return name
}

// duplicateRule 复制一条规则：保留全部配置，生成新的 ID 与时间戳。
// 请求体可选 {"name": "...", "upstream_url": "..."}；name 缺省为「原名 + 副本」，
// 传入 upstream_url 时会覆盖副本的上游地址，且不允许与源规则相同。
func (s *Server) duplicateRule(w http.ResponseWriter, r *http.Request) {
	src, err := s.st.GetRule(r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		httpError(w, 404, "规则不存在")
		return
	}
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	var in struct {
		Name        string `json:"name"`
		UpstreamURL string `json:"upstream_url"`
	}
	if raw, rerr := io.ReadAll(r.Body); rerr == nil && strings.TrimSpace(string(raw)) != "" {
		if err := json.Unmarshal(raw, &in); err != nil {
			httpError(w, http.StatusBadRequest, "请求体不是有效的 JSON: "+err.Error())
			return
		}
	}
	cp := *src
	if src.Mock != nil {
		m := *src.Mock
		cp.Mock = &m
	}
	if src.Upstream != nil {
		u := *src.Upstream
		cp.Upstream = &u
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = src.Name + " 副本"
	}
	cp.Name = clipRuleName(name)
	cp.Builtin = false // 副本可删除
	cp.EntryCount, cp.TotalSize = 0, 0
	if err := rule.Prepare(&cp); err != nil {
		httpError(w, http.StatusBadRequest, "源规则无法转换为新模型: "+err.Error())
		return
	}
	if raw := strings.TrimSpace(in.UpstreamURL); raw != "" {
		srcURL := rule.UpstreamURL(&cp)
		if err := rule.ApplyUpstreamURL(&cp, raw); err != nil {
			httpError(w, http.StatusBadRequest, "副本上游 URL 无效: "+err.Error())
			return
		}
		if strings.EqualFold(srcURL, rule.UpstreamURL(&cp)) {
			httpError(w, http.StatusBadRequest, "副本上游 URL 不能与源规则相同，请修改后再创建")
			return
		}
	}
	if err := s.st.CreateRule(&cp); err != nil {
		httpError(w, 500, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, cp)
}

func (s *Server) validateRule(w http.ResponseWriter, r *http.Request) {
	var ru store.Rule
	if !decode(w, r, &ru) {
		return
	}
	if err := s.resolveGroup(&ru); err != nil {
		writeJSON(w, 200, map[string]any{
			"valid": false, "error": err.Error(), "errors": []string{err.Error()},
			"variables": []any{}, "summary": "请先选择规则分组",
		})
		return
	}
	if err := normalizeRule(&ru); err != nil {
		writeJSON(w, 200, map[string]any{
			"valid": false, "error": err.Error(), "errors": []string{err.Error()},
			"variables": []any{}, "summary": "规则无法转换为新模型",
		})
		return
	}
	report := rule.ValidateSpec(&ru)
	writeJSON(w, 200, report)
}

// ---- 缓存 ----

func (s *Server) listEntries(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	items, total, bytes, err := s.st.ListEntriesFiltered(store.EntryFilter{
		RuleID: q.Get("rule_id"),
		Query:  q.Get("q"),
		Method: q.Get("method"),
	}, limit, offset)
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	if items == nil {
		items = []store.CacheEntry{}
	}
	writeJSON(w, 200, map[string]any{"total": total, "bytes": bytes, "items": items})
}

// batchDeleteEntries 按规则 / 方法 / 关键词 / Key 批量删除缓存；dry_run 只统计不删除。
func (s *Server) batchDeleteEntries(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RuleID string `json:"rule_id"`
		Query  string `json:"q"`
		Method string `json:"method"`
		Key    string `json:"key"`
		Match  string `json:"match"`
		DryRun bool   `json:"dry_run"`
	}
	if !decode(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.RuleID) == "" && strings.TrimSpace(in.Method) == "" &&
		strings.TrimSpace(in.Query) == "" && strings.TrimSpace(in.Key) == "" {
		httpError(w, 400, "至少提供一项过滤条件（规则、方法、关键词或 Key）；清空全部请使用 flush")
		return
	}
	filter := store.EntryFilter{
		RuleID: in.RuleID,
		Query:  in.Query,
		Method: in.Method,
		Key:    in.Key,
		Match:  in.Match,
	}
	if in.DryRun {
		count, bytes, err := s.st.CountEntries(filter)
		if err != nil {
			httpError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"count": count, "bytes": bytes})
		return
	}
	count, bytes, err := s.st.DeleteEntries(filter)
	if err != nil {
		if errMigrateBusy(w, err) {
			return
		}
		httpError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"count": count, "bytes": bytes, "deleted": count})
}

const bodyDisplayLimit = 256 << 10

func bodyText(b []byte) (text string, truncated bool, binary bool) {
	src := b
	if len(src) > bodyDisplayLimit {
		src = src[:bodyDisplayLimit]
		truncated = true
	}
	if !utf8.Valid(src) && truncated {
		// 截断可能正好切在多字节字符中间：去掉结尾不完整的字符，
		// 否则正常文本会被误判成二进制并只能整体替换。
		if trimmed := trimIncompleteRune(src); utf8.Valid(trimmed) {
			src = trimmed
		}
	}
	if utf8.Valid(src) {
		return string(src), truncated, false
	}
	return base64.StdEncoding.EncodeToString(src), truncated, true
}

// trimIncompleteRune 移除尾部最多 3 个字节（UTF-8 单字符最长 4 字节）。
func trimIncompleteRune(b []byte) []byte {
	for i := 0; i < utf8.UTFMax-1 && len(b) > 0; i++ {
		b = b[:len(b)-1]
	}
	return b
}

func toDetail(e *store.FullEntry) map[string]any {
	body, bTrunc, bBin := bodyText(e.Body)
	reqBody, rTrunc, rBin := bodyText(e.ReqBody)
	// 请求体入库时只保留前 64KB，原始长度记在 req_body_size 里，
	// 这里据此标注「已截断」，而不是拿入库后的长度和展示上限比较。
	if e.ReqBodySize > len(e.ReqBody) {
		rTrunc = true
	}
	return map[string]any{
		"key_hash": e.KeyHash, "rule_id": e.RuleID, "rule_name": e.RuleName,
		"method": e.Method, "key_display": e.KeyDisplay, "target_url": e.TargetURL,
		"status": e.Status, "content_type": e.ContentType, "body_size": e.BodySize,
		"req_body_size": e.ReqBodySize, "created_at": e.CreatedAt, "expires_at": e.ExpiresAt,
		"hits":         e.Hits,
		"vars":         e.Vars,
		"resp_headers": e.RespHeaders,
		"req_headers":  e.ReqHeaders,
		"sse_delays":   e.SSEDelays,
		"body":         body, "body_truncated": bTrunc, "body_binary": bBin,
		"req_body": reqBody, "req_body_truncated": rTrunc, "req_body_binary": rBin,
		"priority":   e.Priority,
		"variant_id": e.VariantID, "variant_name": e.VariantName,
	}
}

// copyEntry 按新的命中变量复制缓存：用变量值重建请求并计算新 Key，响应内容取自当前生效版本。
// 请求体：{"vars": {"name": "新值"}}；未提供的变量沿用原缓存中的值。
func (s *Server) copyEntry(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	src, err := s.st.GetActiveEntry(hash)
	if err != nil {
		entryStoreErr(w, err)
		return
	}
	var in struct {
		Vars map[string]string `json:"vars"`
	}
	if !decode(w, r, &in) {
		return
	}
	ru, err := s.st.GetRule(src.RuleID)
	if errors.Is(err, store.ErrNotFound) {
		httpError(w, 409, "原缓存所属规则已不存在，无法计算新 Key")
		return
	}
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	if err := rule.EnsureSpec(ru); err != nil {
		httpError(w, 400, "规则无法转换为新模型: "+err.Error())
		return
	}
	report := rule.ValidateSpec(ru)
	if !report.Valid {
		msg := "规则校验未通过，无法计算新 Key"
		if len(report.Errors) > 0 {
			msg += "：" + report.Errors[0]
		}
		httpError(w, 400, msg)
		return
	}
	info := map[string]rule.VariableInfo{}
	for _, v := range report.Variables {
		info[v.Name] = v
	}

	oldVals := map[string]string{}
	hadRedacted := false
	for name, v := range src.Vars {
		vi, ok := info[name]
		if !ok {
			httpError(w, 400, fmt.Sprintf("缓存中的变量 %s 已不在当前规则中，请先核对规则", name))
			return
		}
		oldVals[name] = v
		if v == "***" && rule.SensitiveBindingSource(singleSource(vi)) {
			hadRedacted = true
		}
	}
	newVals := map[string]string{}
	for name, v := range oldVals {
		newVals[name] = v
	}
	for name, v := range in.Vars {
		if _, ok := info[name]; !ok {
			httpError(w, 400, fmt.Sprintf("未知变量 %s", name))
			return
		}
		newVals[name] = v
	}
	for name, v := range newVals {
		if v == "***" && rule.SensitiveBindingSource(singleSource(info[name])) {
			httpError(w, 400, fmt.Sprintf("变量 ${%s} 来自鉴权 Header，缓存中未保存原文，请填写新的值", name))
			return
		}
	}

	bind := func(values map[string]string) (*rule.Bindings, error) {
		b := rule.NewBindings()
		for name, v := range values {
			if err := b.Set(name, v, "string", singleSource(info[name])); err != nil {
				return nil, err
			}
		}
		return b, nil
	}
	compute := func(values map[string]string) (string, string, *rule.UpstreamRequest, *rule.RequestData, error) {
		b, err := bind(values)
		if err != nil {
			return "", "", nil, nil, err
		}
		data, err := rule.BuildMockRequest(ru, b, src.Method, http.Header(src.ReqHeaders))
		if err != nil {
			return "", "", nil, nil, err
		}
		up, err := rule.BuildUpstream(ru, b, data)
		if err != nil {
			return "", "", nil, nil, err
		}
		key, display, bypass, err := rule.BuildSpecKey(ru, b, data, up)
		if err != nil {
			return "", "", nil, nil, err
		}
		if bypass {
			return "", "", nil, nil, errors.New("缺少必填变量，无法计算缓存 Key")
		}
		return key, display, up, data, nil
	}

	// 同一套算法必须能还原原 Key，否则新 Key 无法对应真实请求。
	if !hadRedacted {
		oldKey, _, _, _, err := compute(oldVals)
		if err != nil {
			httpError(w, 400, "无法根据缓存变量重建原请求: "+err.Error())
			return
		}
		if oldKey != hash {
			httpError(w, 400, "无法还原原缓存 Key（规则可能已修改，或请求体包含模板外字段），请先让规则与缓存一致")
			return
		}
	}

	newKey, newDisplay, newUp, newData, err := compute(newVals)
	if err != nil {
		httpError(w, 400, "无法根据新变量生成请求: "+err.Error())
		return
	}
	if newKey == hash {
		httpError(w, 400, "变量值没有变化，新 Key 与原缓存相同")
		return
	}
	if _, err := s.st.GetEntry(newKey); err == nil {
		httpError(w, http.StatusConflict, "该变量组合已存在缓存，请调整变量值或先删除旧缓存")
		return
	} else if !errors.Is(err, store.ErrNotFound) {
		httpError(w, 500, err.Error())
		return
	}

	reqBody := newData.Body
	if len(reqBody) == 0 {
		reqBody = src.ReqBody
	}
	vars := map[string]string{}
	if b, err := bind(newVals); err == nil {
		if snap := b.Snapshot(); snap != nil {
			vars = snap
		}
	}
	if err := s.st.PutEntry(&store.PutEntry{
		KeyHash: newKey, RuleID: ru.ID, Method: src.Method,
		KeyDisplay: newDisplay, TargetURL: newUp.URL,
		Status: src.Status, ContentType: src.ContentType,
		RespHeaders: src.RespHeaders, ReqHeaders: src.ReqHeaders,
		Body: src.Body, ReqBody: reqBody, ReqBodyTotal: len(reqBody), SSEDelays: src.SSEDelays,
		TTLSeconds: ru.CacheTTL, Vars: vars,
	}); err != nil {
		if errMigrateBusy(w, err) {
			return
		}
		httpError(w, 500, err.Error())
		return
	}
	created, err := s.st.GetEntry(newKey)
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, toDetail(created))
}

func singleSource(v rule.VariableInfo) string {
	if len(v.Sources) == 1 {
		return v.Sources[0]
	}
	return ""
}

func (s *Server) getEntry(w http.ResponseWriter, r *http.Request) {
	e, err := s.st.GetEntry(r.PathValue("hash"))
	if errors.Is(err, store.ErrNotFound) {
		httpError(w, 404, "缓存不存在")
		return
	}
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, toDetail(e))
}

func (s *Server) entryBody(w http.ResponseWriter, r *http.Request) {
	e, err := s.st.GetEntry(r.PathValue("hash"))
	if errors.Is(err, store.ErrNotFound) {
		httpError(w, 404, "缓存不存在")
		return
	}
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	if ct := e.ContentType; ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(e.Body)))
	_, _ = w.Write(e.Body)
}

// maxSSEEditBytes 手工编辑 SSE 时的事件总大小上限。
const maxSSEEditBytes = 2 << 20

// maxSSEDelayMs 单个事件间隔上限（1 小时），避免误填天文数字。
const maxSSEDelayMs int64 = 3600 * 1000

// updateEntrySSE 覆盖一条 SSE 缓存的事件块与回放间隔。
// 请求体：{"blocks":["event: a\ndata: 1", ...], "delays":[0, 1000, ...]}，
// delays 与 blocks 等长，第 i 项表示发送第 i 个事件前的等待时间（毫秒）。
func (s *Server) updateEntrySSE(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	e, err := s.st.GetEntry(hash)
	if errors.Is(err, store.ErrNotFound) {
		httpError(w, 404, "缓存不存在")
		return
	}
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	ct := e.ContentType
	if ct == "" {
		ct = http.Header(e.RespHeaders).Get("Content-Type")
	}
	if !strings.Contains(strings.ToLower(ct), "text/event-stream") {
		httpError(w, 400, "该缓存不是 SSE（Content-Type 不是 text/event-stream），不能按事件编辑")
		return
	}

	var payload struct {
		Blocks []string `json:"blocks"`
		Delays []int64  `json:"delays"`
	}
	if !decode(w, r, &payload) {
		return
	}
	if len(payload.Blocks) == 0 {
		httpError(w, 400, "至少需要一个事件块")
		return
	}

	body, delays, err := buildSSEEvents(payload.Blocks, payload.Delays)
	if err != nil {
		httpError(w, 400, err.Error())
		return
	}

	if err := s.st.UpdateEntrySSE(hash, body, delays); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			httpError(w, 404, "缓存不存在")
			return
		}
		httpError(w, 500, err.Error())
		return
	}
	updated, err := s.st.GetEntry(hash)
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, toDetail(updated))
}

// ---- 缓存版本（副本） ----

func clampDelay(d int64) int64 {
	if d < 0 {
		return 0
	}
	if d > maxSSEDelayMs {
		return maxSSEDelayMs
	}
	return d
}

// maxBodyEditBytes 手工替换响应体的上限。
const maxBodyEditBytes = 4 << 20

// maxVariantName 副本名称长度上限（按字符计）。
const maxVariantName = 100

// maxVariants 单个缓存条目允许的副本数量上限。
const maxVariants = 50

// responseEdit 通用响应内容修改请求。
// 三种响应体输入互斥：blocks（SSE 事件）、body_base64（二进制整体替换）、body（文本）。
type responseEdit struct {
	Name        *string  `json:"name"`
	Status      *int     `json:"status"`
	ContentType *string  `json:"content_type"`
	Body        *string  `json:"body"`
	BodyBase64  *string  `json:"body_base64"`
	Blocks      []string `json:"blocks"`
	Delays      []int64  `json:"delays"`
}

// buildSSEEvents 把事件块拼回 SSE 报文，并返回等长的回放间隔。
func buildSSEEvents(blocks []string, inDelays []int64) ([]byte, []int64, error) {
	if len(blocks) == 0 {
		return nil, nil, errors.New("至少需要一个事件块")
	}
	var body strings.Builder
	delays := make([]int64, len(blocks))
	for i, raw := range blocks {
		block := strings.TrimRight(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
		if strings.TrimSpace(block) == "" {
			return nil, nil, fmt.Errorf("第 %d 个事件为空", i+1)
		}
		body.WriteString(block)
		body.WriteString("\n\n")
		if body.Len() > maxSSEEditBytes {
			return nil, nil, errors.New("SSE 内容超过 2 MB 上限")
		}
		if i < len(inDelays) {
			delays[i] = clampDelay(inDelays[i])
		}
	}
	return []byte(body.String()), delays, nil
}

// applyResponseEdit 在现有内容上应用修改，校验状态码、SSE 与体积限制。
func applyResponseEdit(status int, ct string, headers map[string][]string, body []byte, delays []int64, in *responseEdit) (*store.EntryContent, error) {
	if in.Body != nil && in.BodyBase64 != nil {
		return nil, errors.New("body 与 body_base64 不能同时提供")
	}
	if in.Blocks != nil && (in.Body != nil || in.BodyBase64 != nil) {
		return nil, errors.New("blocks 与 body/body_base64 不能同时提供")
	}
	if in.Status != nil {
		if *in.Status < 100 || *in.Status > 599 {
			return nil, errors.New("状态码必须在 100-599 之间")
		}
		status = *in.Status
	}
	if in.ContentType != nil {
		ct = strings.TrimSpace(*in.ContentType)
	}
	sse := strings.Contains(strings.ToLower(ct), "text/event-stream")

	switch {
	case in.Blocks != nil:
		if !sse {
			return nil, errors.New("只有 SSE 缓存才能按事件编辑")
		}
		var err error
		body, delays, err = buildSSEEvents(in.Blocks, in.Delays)
		if err != nil {
			return nil, err
		}
	case in.BodyBase64 != nil:
		dec, err := base64.StdEncoding.DecodeString(strings.TrimSpace(*in.BodyBase64))
		if err != nil {
			return nil, errors.New("body_base64 不是有效的 Base64")
		}
		if len(dec) > maxBodyEditBytes {
			return nil, errors.New("响应体超过 4 MB 上限")
		}
		body, delays = dec, nil
	case in.Body != nil:
		b := []byte(*in.Body)
		if len(b) > maxBodyEditBytes {
			return nil, errors.New("响应体超过 4 MB 上限")
		}
		body, delays = b, nil
	}
	if !sse {
		delays = nil
	}

	hdr := http.Header{}
	for k, vv := range headers {
		hdr[k] = append([]string(nil), vv...)
	}
	if ct == "" {
		hdr.Del("Content-Type")
	} else {
		hdr.Set("Content-Type", ct)
	}
	return &store.EntryContent{
		Status: status, ContentType: ct, RespHeaders: hdr, Body: body, SSEDelays: delays,
	}, nil
}

// updateEntryContent 直接修改源本（原缓存）的响应内容。
func (s *Server) updateEntryContent(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	e, err := s.st.GetEntry(hash)
	if err != nil {
		entryStoreErr(w, err)
		return
	}
	var in responseEdit
	if !decode(w, r, &in) {
		return
	}
	c, err := applyResponseEdit(e.Status, e.ContentType, e.RespHeaders, e.Body, e.SSEDelays, &in)
	if err != nil {
		httpError(w, 400, err.Error())
		return
	}
	if err := s.st.UpdateEntryContent(hash, c); err != nil {
		entryStoreErr(w, err)
		return
	}
	updated, err := s.st.GetEntry(hash)
	if err != nil {
		entryStoreErr(w, err)
		return
	}
	writeJSON(w, 200, toDetail(updated))
}

func entryStoreErr(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		httpError(w, 404, "缓存不存在")
		return
	}
	if errMigrateBusy(w, err) {
		return
	}
	httpError(w, 500, err.Error())
}

func variantStoreErr(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		httpError(w, 404, "副本不存在")
		return
	}
	if errMigrateBusy(w, err) {
		return
	}
	httpError(w, 500, err.Error())
}

// errMigrateBusy 迁移/搬移进行中：统一返回 409（缓存写入在此期间被有意拒绝）。
func errMigrateBusy(w http.ResponseWriter, err error) bool {
	if errors.Is(err, store.ErrMigrateBusy) {
		httpError(w, http.StatusConflict, "缓存迁移/搬移进行中，请稍后再试")
		return true
	}
	return false
}

func variantSummary(id, name string, status int, ct string, size, sseEvents int, priority int64, active bool, created, updated string) map[string]any {
	return map[string]any{
		"id": id, "name": name, "status": status, "content_type": ct,
		"body_size": size, "sse_events": sseEvents, "priority": priority,
		"active": active, "created_at": created, "updated_at": updated,
	}
}

func variantDetail(v *store.EntryVariant) map[string]any {
	body, trunc, bin := bodyText(v.Body)
	return map[string]any{
		"id": v.ID, "key_hash": v.KeyHash, "name": v.Name,
		"status": v.Status, "content_type": v.ContentType,
		"body_size": v.BodySize, "sse_delays": v.SSEDelays, "resp_headers": v.RespHeaders,
		"body": body, "body_truncated": trunc, "body_binary": bin,
		"priority": v.Priority, "created_at": v.CreatedAt, "updated_at": v.UpdatedAt,
	}
}

// variantListPayload 汇总源本与全部副本，active_id 为当前回放使用的版本。
func (s *Server) variantListPayload(hash string) (map[string]any, error) {
	e, err := s.st.GetEntry(hash)
	if err != nil {
		return nil, err
	}
	variants, err := s.st.ListVariants(hash)
	if err != nil {
		return nil, err
	}
	activeID := "original"
	if len(variants) > 0 && variants[0].Priority > e.Priority {
		activeID = variants[0].ID
	}
	original := variantSummary("original", "源本", e.Status, e.ContentType, e.BodySize,
		len(e.SSEDelays), e.Priority, activeID == "original", e.CreatedAt, e.CreatedAt)
	items := make([]map[string]any, 0, len(variants))
	for _, v := range variants {
		items = append(items, variantSummary(v.ID, v.Name, v.Status, v.ContentType, v.BodySize,
			len(v.SSEDelays), v.Priority, v.ID == activeID, v.CreatedAt, v.UpdatedAt))
	}
	return map[string]any{
		"key_hash": hash, "active_id": activeID, "original": original, "items": items,
	}, nil
}

func (s *Server) listVariants(w http.ResponseWriter, r *http.Request) {
	payload, err := s.variantListPayload(r.PathValue("hash"))
	if err != nil {
		entryStoreErr(w, err)
		return
	}
	writeJSON(w, 200, payload)
}

func (s *Server) getVariant(w http.ResponseWriter, r *http.Request) {
	hash, vid := r.PathValue("hash"), r.PathValue("vid")
	v, err := s.st.GetVariant(hash, vid)
	if err != nil {
		variantStoreErr(w, err)
		return
	}
	payload := variantDetail(v)
	active, err := s.st.GetActiveEntry(hash)
	if err != nil {
		entryStoreErr(w, err)
		return
	}
	payload["active"] = active.VariantID == vid
	writeJSON(w, 200, payload)
}

func (s *Server) createVariant(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	if _, err := s.st.GetEntry(hash); err != nil {
		entryStoreErr(w, err)
		return
	}
	var in struct {
		From string `json:"from"`
		Name string `json:"name"`
	}
	if !decode(w, r, &in) {
		return
	}
	variants, err := s.st.ListVariants(hash)
	if err != nil {
		entryStoreErr(w, err)
		return
	}
	if len(variants) >= maxVariants {
		httpError(w, 400, fmt.Sprintf("单个缓存最多允许 %d 个副本", maxVariants))
		return
	}
	from := strings.TrimSpace(in.From)
	if from == "" {
		from = "original"
	}
	if from != "original" {
		if _, err := s.st.GetVariant(hash, from); err != nil {
			variantStoreErr(w, err)
			return
		}
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = fmt.Sprintf("副本 %d", len(variants)+1)
	}
	if utf8.RuneCountInString(name) > maxVariantName {
		httpError(w, 400, fmt.Sprintf("版本名称不能超过 %d 个字符", maxVariantName))
		return
	}
	v, err := s.st.CreateVariant(hash, from, name)
	if err != nil {
		variantStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, variantDetail(v))
}

func (s *Server) updateVariant(w http.ResponseWriter, r *http.Request) {
	hash, vid := r.PathValue("hash"), r.PathValue("vid")
	v, err := s.st.GetVariant(hash, vid)
	if err != nil {
		variantStoreErr(w, err)
		return
	}
	var in responseEdit
	if !decode(w, r, &in) {
		return
	}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			httpError(w, 400, "版本名称不能为空")
			return
		}
		if utf8.RuneCountInString(name) > maxVariantName {
			httpError(w, 400, fmt.Sprintf("版本名称不能超过 %d 个字符", maxVariantName))
			return
		}
		in.Name = &name
	}
	c, err := applyResponseEdit(v.Status, v.ContentType, v.RespHeaders, v.Body, v.SSEDelays, &in)
	if err != nil {
		httpError(w, 400, err.Error())
		return
	}
	updated, err := s.st.UpdateVariant(hash, vid, &store.VariantUpdate{
		Name: in.Name, Status: &c.Status, ContentType: &c.ContentType,
		Body: &c.Body, SSEDelays: &c.SSEDelays,
	})
	if err != nil {
		variantStoreErr(w, err)
		return
	}
	writeJSON(w, 200, variantDetail(updated))
}

func (s *Server) deleteVariant(w http.ResponseWriter, r *http.Request) {
	if err := s.st.DeleteVariant(r.PathValue("hash"), r.PathValue("vid")); err != nil {
		variantStoreErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// reorderVariants 重排版本优先级；ids 首位即生效版本，必须包含 "original"。
func (s *Server) reorderVariants(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	var in struct {
		IDs []string `json:"ids"`
	}
	if !decode(w, r, &in) {
		return
	}
	if err := s.st.ReorderVariants(hash, in.IDs); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			entryStoreErr(w, err)
			return
		}
		httpError(w, 400, err.Error())
		return
	}
	payload, err := s.variantListPayload(hash)
	if err != nil {
		entryStoreErr(w, err)
		return
	}
	writeJSON(w, 200, payload)
}

func (s *Server) deleteEntry(w http.ResponseWriter, r *http.Request) {
	if err := s.st.DeleteEntry(r.PathValue("hash")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			httpError(w, 404, "缓存不存在")
			return
		}
		if errMigrateBusy(w, err) {
			return
		}
		httpError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) flush(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RuleID string `json:"rule_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body) // 允许空 body
	n, err := s.st.Flush(body.RuleID)
	if err != nil {
		if errMigrateBusy(w, err) {
			return
		}
		httpError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": n})
}

// ---- 日志 / 统计 ----

func (s *Server) listLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	search := q.Get("q")
	if search == "" {
		search = q.Get("query")
	}
	filter := store.LogFilter{Cache: q.Get("cache"), Method: q.Get("method"), Query: search}
	logs, total, counts, err := s.st.ListLogs(limit, offset, filter)
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	if logs == nil {
		logs = []store.LogEntry{}
	}
	writeJSON(w, 200, map[string]any{"total": total, "items": logs, "counts": counts})
}

func (s *Server) clearLogs(w http.ResponseWriter, r *http.Request) {
	if err := s.st.ClearLogs(); err != nil {
		httpError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	st, err := s.st.Stats()
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, st)
}
