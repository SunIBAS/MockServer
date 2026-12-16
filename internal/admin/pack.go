package admin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"mock_server/internal/rule"
	"mock_server/internal/store"
)

const (
	packFormat   = "mock-server/redirect-pack"
	packVersion  = 1
	maxPackBytes = 512 << 20
)

var packSlugRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$`)

// packFile redirect.pack 的顶层结构；缓存正文以 base64 编码（JSON []byte 的默认行为）。
type packFile struct {
	Format     string        `json:"format"`
	Version    int           `json:"version"`
	ExportedAt string        `json:"exported_at"`
	Groups     []store.Group `json:"groups"`
	Rules      []store.Rule  `json:"rules"`
	Entries    []packEntry   `json:"entries"`
}

type packRequest struct {
	GroupIDs []string `json:"group_ids"`
	RuleIDs  []string `json:"rule_ids"`
}

type packEntry struct {
	KeyHash     string              `json:"key_hash"`
	RuleID      string              `json:"rule_id"`
	Method      string              `json:"method"`
	KeyDisplay  string              `json:"key_display"`
	TargetURL   string              `json:"target_url"`
	Status      int                 `json:"status"`
	ContentType string              `json:"content_type"`
	RespHeaders map[string][]string `json:"resp_headers,omitempty"`
	ReqHeaders  map[string][]string `json:"req_headers,omitempty"`
	Body        []byte              `json:"body,omitempty"`
	ReqBody     []byte              `json:"req_body,omitempty"`
	SSEDelays   []int64             `json:"sse_delays,omitempty"`
	Vars        map[string]string   `json:"vars,omitempty"`
	CreatedAt   string              `json:"created_at,omitempty"`
	ExpiresAt   string              `json:"expires_at,omitempty"`
	Hits        int64               `json:"hits,omitempty"`
	Priority    int64               `json:"priority,omitempty"`
	Variants    []packVariant       `json:"variants,omitempty"`
}

type packVariant struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Status      int                 `json:"status"`
	ContentType string              `json:"content_type"`
	RespHeaders map[string][]string `json:"resp_headers,omitempty"`
	Body        []byte              `json:"body,omitempty"`
	SSEDelays   []int64             `json:"sse_delays,omitempty"`
	Priority    int64               `json:"priority"`
	CreatedAt   string              `json:"created_at,omitempty"`
	UpdatedAt   string              `json:"updated_at,omitempty"`
}

// exportPack 按分组/规则选择打包，缓存条目默认全部包含。
func (s *Server) exportPack(w http.ResponseWriter, r *http.Request) {
	var in packRequest
	if !decode(w, r, &in) {
		return
	}
	groups, err := s.st.ListGroups()
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	rules, err := s.st.ListRules()
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}

	groupSelected := map[string]bool{}
	if in.GroupIDs != nil {
		for _, id := range in.GroupIDs {
			groupSelected[id] = true
		}
	} else {
		for _, g := range groups {
			groupSelected[g.ID] = true
		}
	}
	ruleSelected := map[string]bool{}
	for _, id := range in.RuleIDs {
		ruleSelected[id] = true
	}

	outRules := make([]store.Rule, 0, len(rules))
	for _, ru := range rules {
		if in.RuleIDs != nil {
			if !ruleSelected[ru.ID] {
				continue
			}
		} else if !groupSelected[ru.GroupID] {
			continue
		}
		outRules = append(outRules, ru)
		groupSelected[ru.GroupID] = true
	}
	outGroups := make([]store.Group, 0, len(groups))
	for _, g := range groups {
		if groupSelected[g.ID] {
			outGroups = append(outGroups, g)
		}
	}

	pack := packFile{
		Format:     packFormat,
		Version:    packVersion,
		ExportedAt: time.Now().UTC().Format(time.RFC3339),
		Groups:     outGroups,
		Rules:      outRules,
		Entries:    []packEntry{},
	}
	for i := range outRules {
		entries, err := s.st.ListEntriesFullByRule(outRules[i].ID)
		if err != nil {
			httpError(w, 500, err.Error())
			return
		}
		for j := range entries {
			fe := entries[j]
			pe := packEntry{
				KeyHash:     fe.KeyHash,
				RuleID:      fe.RuleID,
				Method:      fe.Method,
				KeyDisplay:  fe.KeyDisplay,
				TargetURL:   fe.TargetURL,
				Status:      fe.Status,
				ContentType: fe.ContentType,
				RespHeaders: fe.RespHeaders,
				ReqHeaders:  fe.ReqHeaders,
				Body:        fe.Body,
				ReqBody:     fe.ReqBody,
				SSEDelays:   fe.SSEDelays,
				Vars:        fe.Vars,
				CreatedAt:   fe.CreatedAt,
				ExpiresAt:   fe.ExpiresAt,
				Hits:        fe.Hits,
				Priority:    fe.Priority,
			}
			variants, err := s.st.ListVariants(fe.KeyHash)
			if err != nil {
				httpError(w, 500, err.Error())
				return
			}
			for k := range variants {
				v := variants[k]
				pe.Variants = append(pe.Variants, packVariant{
					ID: v.ID, Name: v.Name, Status: v.Status, ContentType: v.ContentType,
					RespHeaders: v.RespHeaders, Body: v.Body, SSEDelays: v.SSEDelays,
					Priority: v.Priority, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
				})
			}
			pack.Entries = append(pack.Entries, pe)
		}
	}

	body, err := json.Marshal(pack)
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="redirect.pack"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// importPack 解析 redirect.pack 并合并导入：分组按 slug 复用，规则按 ID 覆盖或新建。
func (s *Server) importPack(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxPackBytes+1))
	if err != nil {
		httpError(w, http.StatusBadRequest, "读取导入文件失败: "+err.Error())
		return
	}
	if len(raw) == 0 {
		httpError(w, http.StatusBadRequest, "导入文件为空")
		return
	}
	if len(raw) > maxPackBytes {
		httpError(w, http.StatusRequestEntityTooLarge, "导入文件超过 512 MB")
		return
	}
	var pack packFile
	if err := json.Unmarshal(raw, &pack); err != nil {
		httpError(w, http.StatusBadRequest, "无法解析 redirect.pack："+err.Error())
		return
	}
	if pack.Format != packFormat {
		httpError(w, http.StatusBadRequest, "不是有效的 redirect.pack 文件")
		return
	}
	if pack.Version != packVersion {
		httpError(w, http.StatusBadRequest, fmt.Sprintf("不支持的包版本 %d", pack.Version))
		return
	}

	for i := range pack.Groups {
		g := &pack.Groups[i]
		g.Slug = strings.TrimSpace(strings.ToLower(g.Slug))
		g.Name = strings.TrimSpace(g.Name)
		if !packSlugRe.MatchString(g.Slug) {
			httpError(w, http.StatusBadRequest, fmt.Sprintf("分组「%s」的标识无效", g.Name))
			return
		}
		if g.Name == "" {
			g.Name = g.Slug
		}
	}
	normalized := make([]store.Rule, len(pack.Rules))
	for i := range pack.Rules {
		normalized[i] = pack.Rules[i]
		if err := rule.Prepare(&normalized[i]); err != nil {
			httpError(w, http.StatusBadRequest,
				fmt.Sprintf("规则「%s」无法导入: %v", strings.TrimSpace(normalized[i].Name), err))
			return
		}
	}

	existing, err := s.st.ListGroups()
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	bySlug := map[string]*store.Group{}
	for i := range existing {
		bySlug[existing[i].Slug] = &existing[i]
	}
	groupMap := map[string]string{}
	for i := range pack.Groups {
		g := &pack.Groups[i]
		if cur, ok := bySlug[g.Slug]; ok {
			if cur.Name != g.Name || cur.Description != g.Description {
				upd := *cur
				upd.Name = g.Name
				upd.Description = g.Description
				if err := s.st.UpdateGroup(&upd); err != nil {
					groupErr(w, err)
					return
				}
				bySlug[g.Slug] = &upd
			}
			groupMap[g.ID] = cur.ID
			continue
		}
		ng := &store.Group{Name: g.Name, Slug: g.Slug, Description: g.Description}
		if err := s.st.CreateGroup(ng); err != nil {
			groupErr(w, err)
			return
		}
		groupMap[g.ID] = ng.ID
		bySlug[g.Slug] = ng
	}

	defaultGroup, _ := s.st.EnsureDefaultGroup()
	existingRules, err := s.st.ListRules()
	if err != nil {
		httpError(w, 500, err.Error())
		return
	}
	rulesImported := 0
	ruleMap := map[string]string{}
	for i := range normalized {
		ru := &normalized[i]
		gid := groupMap[ru.GroupID]
		if gid == "" {
			if g, ok := bySlug[ru.GroupSlug]; ok {
				gid = g.ID
			}
		}
		if gid == "" && defaultGroup != nil {
			gid = defaultGroup.ID
		}
		if gid == "" {
			httpError(w, http.StatusBadRequest, fmt.Sprintf("规则「%s」缺少可用的分组", ru.Name))
			return
		}
		ru.GroupID = gid
		ru.GroupName, ru.GroupSlug = "", ""

		// 先按原始 ID 匹配；ID 不同时按“分组 + 匹配路径 + 方法”识别，保证重复导入幂等。
		var old *store.Rule
		for k := range existingRules {
			if existingRules[k].ID == ru.ID {
				old = &existingRules[k]
				break
			}
		}
		if old == nil {
			for k := range existingRules {
				if sameRuleKey(&existingRules[k], ru, gid) {
					old = &existingRules[k]
					break
				}
			}
		}
		if old != nil {
			ru.ID = old.ID
			ru.Builtin = old.Builtin
			if err := s.st.UpdateRule(ru); err != nil {
				if errMigrateBusy(w, err) {
					return
				}
				if errors.Is(err, store.ErrMigratePending) {
					httpError(w, http.StatusConflict, "该分组有未完成的迁移，请先恢复完成再导入规则")
					return
				}
				httpError(w, 500, err.Error())
				return
			}
		} else {
			ru.Builtin = false
			if err := s.st.CreateRule(ru); err != nil {
				httpError(w, 500, err.Error())
				return
			}
			existingRules = append(existingRules, *ru)
		}
		ruleMap[pack.Rules[i].ID] = ru.ID
		rulesImported++
	}

	now := time.Now().UTC()
	entriesImported, skipped := 0, 0
	for i := range pack.Entries {
		pe := &pack.Entries[i]
		rid := ruleMap[pe.RuleID]
		if rid == "" {
			skipped++
			continue
		}
		if exp, ok := store.ParseEntryExpiry(pe.ExpiresAt); ok && exp.Before(now) {
			skipped++
			continue
		}
		ie := &store.ImportedEntry{
			KeyHash: pe.KeyHash, KeyDisplay: pe.KeyDisplay, RuleID: rid,
			Method: pe.Method, TargetURL: pe.TargetURL, Status: pe.Status,
			ContentType: pe.ContentType, RespHeaders: pe.RespHeaders, ReqHeaders: pe.ReqHeaders,
			Body: pe.Body, ReqBody: pe.ReqBody, SSEDelays: pe.SSEDelays,
			CreatedAt: pe.CreatedAt, ExpiresAt: pe.ExpiresAt, Hits: pe.Hits,
			Priority: pe.Priority, Vars: pe.Vars,
		}
		variants := make([]store.EntryVariant, 0, len(pe.Variants))
		for _, v := range pe.Variants {
			variants = append(variants, store.EntryVariant{
				ID: v.ID, KeyHash: pe.KeyHash, Name: v.Name, Status: v.Status,
				ContentType: v.ContentType, RespHeaders: v.RespHeaders, Body: v.Body,
				SSEDelays: v.SSEDelays, Priority: v.Priority,
				CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
			})
		}
		if err := s.st.ImportEntry(ie, variants); err != nil {
			if errMigrateBusy(w, err) {
				return
			}
			httpError(w, 500, fmt.Sprintf("导入缓存 %s 失败: %v", pe.KeyHash, err))
			return
		}
		entriesImported++
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"groups":          len(pack.Groups),
		"rules":           rulesImported,
		"entries":         entriesImported,
		"skipped_entries": skipped,
	})
}

// sameRuleKey 判断两条规则是否是同一个入口（同分组、同匹配路径、同方法）。
func sameRuleKey(a, b *store.Rule, groupID string) bool {
	if a.GroupID != groupID || a.RulePath() != b.RulePath() {
		return false
	}
	return strings.EqualFold(ruleMethodName(a), ruleMethodName(b))
}

func ruleMethodName(r *store.Rule) string {
	if r.Mock != nil && r.Mock.Method != "" {
		return strings.TrimSpace(r.Mock.Method)
	}
	return strings.Join(r.Methods, ",")
}
