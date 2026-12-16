package admin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"mock_server/internal/dataset"
	"mock_server/internal/store"
)

func (s *Server) listDatasets(w http.ResponseWriter, r *http.Request) {
	groupID := strings.TrimSpace(r.URL.Query().Get("group_id"))
	if groupID == "" {
		if slug := strings.TrimSpace(r.URL.Query().Get("group_slug")); slug != "" {
			if g, err := s.st.GetGroupBySlug(slug); err == nil {
				groupID = g.ID
			}
		}
	}
	list, err := s.st.ListDatasets(groupID)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) createDataset(w http.ResponseWriter, r *http.Request) {
	var body struct {
		GroupID           string                            `json:"group_id"`
		GroupSlug         string                            `json:"group_slug"`
		Name              string                            `json:"name"`
		IDField           string                            `json:"id_field"`
		SeedTemplate      json.RawMessage                   `json:"seed_template"`
		UniqueFields      []string                          `json:"unique_fields"`
		RequiredFields    []string                          `json:"required_fields"`
		SearchFields      []string                          `json:"search_fields"`
		FieldRules        map[string]store.DatasetFieldRule `json:"field_rules"`
		UniqueConstraints [][]string                        `json:"unique_constraints"`
		PatchFields       []string                          `json:"patch_fields"`
		Conventions       *store.DatasetConventions         `json:"conventions"`
		DerivedFields     []store.DatasetDerivedRule        `json:"derived_fields"`
		Seed              int64                             `json:"seed"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&body); err != nil {
		httpError(w, http.StatusBadRequest, "请求体不是有效的 JSON: "+err.Error())
		return
	}
	groupID := strings.TrimSpace(body.GroupID)
	if groupID == "" && strings.TrimSpace(body.GroupSlug) != "" {
		g, err := s.st.GetGroupBySlug(strings.TrimSpace(body.GroupSlug))
		if err != nil {
			httpError(w, http.StatusBadRequest, "找不到分组: "+body.GroupSlug)
			return
		}
		groupID = g.ID
	}
	name := strings.TrimSpace(body.Name)
	if !store.ValidSlug(name) {
		httpError(w, http.StatusBadRequest, "数据集名称 name 仅允许小写字母、数字和中划线，长度 1–40")
		return
	}
	ds := &store.Dataset{
		GroupID:           groupID,
		Name:              name,
		IDField:           strings.TrimSpace(body.IDField),
		SeedTemplate:      body.SeedTemplate,
		UniqueFields:      body.UniqueFields,
		RequiredFields:    body.RequiredFields,
		SearchFields:      body.SearchFields,
		FieldRules:        body.FieldRules,
		UniqueConstraints: body.UniqueConstraints,
		PatchFields:       body.PatchFields,
		Conventions:       body.Conventions,
		DerivedFields:     body.DerivedFields,
	}
	if err := s.st.CreateDataset(ds); err != nil {
		httpError(w, http.StatusBadRequest, "创建数据集失败: "+err.Error())
		return
	}
	n, err := dataset.Seed(s.st, ds, body.Seed)
	if err != nil {
		_ = s.st.DeleteDataset(ds.ID)
		httpError(w, http.StatusBadRequest, "生成初始数据失败: "+err.Error())
		return
	}
	ds.RecordCount = n
	writeJSON(w, http.StatusCreated, ds)
}

func (s *Server) getDataset(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	ds, err := s.st.GetDataset(id)
	if errors.Is(err, store.ErrNotFound) {
		httpError(w, http.StatusNotFound, "数据集不存在")
		return
	}
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	recs, err := s.st.ListDatasetRecords(ds.ID)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	limit := 100
	if ls := strings.TrimSpace(r.URL.Query().Get("limit")); ls != "" {
		if n, err := strconv.Atoi(ls); err == nil && n > 0 && n <= 1000 {
			limit = n
		}
	}
	items := make([]json.RawMessage, 0, min(len(recs), limit))
	for i := 0; i < len(recs) && i < limit; i++ {
		items = append(items, recs[i].Data)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dataset": ds,
		"total":   len(recs),
		"records": items,
	})
}

func (s *Server) deleteDataset(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	ds, err := s.st.GetDataset(id)
	if errors.Is(err, store.ErrNotFound) {
		httpError(w, http.StatusNotFound, "数据集不存在")
		return
	}
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 数据集独立存在、可被多条规则按名称引用；删除规则不会删除数据集，
	// 但删除仍被规则引用的数据集需要显式 force，避免接口在运行时突然 404。
	rules, err := s.st.ListRules()
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	allDatasets, err := s.st.ListDatasets("")
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	bound := boundRulesForDataset(ds, rules, allDatasets)
	force := strings.TrimSpace(r.URL.Query().Get("force"))
	if len(bound) > 0 && force != "1" && !strings.EqualFold(force, "true") {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":       fmt.Sprintf("数据集 %q 仍被 %d 条规则引用，确认删除请加 ?force=1", ds.Name, len(bound)),
			"bound_rules": bound,
		})
		return
	}
	err = s.st.DeleteDataset(id)
	if errors.Is(err, store.ErrNotFound) {
		httpError(w, http.StatusNotFound, "数据集不存在")
		return
	}
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id, "bound_rules": bound})
}

// boundRulesForDataset 找出最终解析到该数据集的规则。
// 匹配方式与运行时一致：先找同分组同名；找不到且有分组时回退到未分组的全局数据集。
// 因此同分组同名数据集会遮蔽全局数据集，被遮蔽的全局数据集不会被这些规则计入引用。
func boundRulesForDataset(ds *store.Dataset, rules []store.Rule, datasets []store.Dataset) []map[string]any {
	byKey := make(map[string]string, len(datasets))
	for _, d := range datasets {
		byKey[d.GroupID+"\x00"+d.Name] = d.ID
	}
	out := []map[string]any{}
	for _, r := range rules {
		if r.MockResp == nil || r.MockResp.Dataset == nil {
			continue
		}
		name := strings.TrimSpace(r.MockResp.Dataset.Name)
		if name == "" {
			continue
		}
		resolved := byKey[r.GroupID+"\x00"+name]
		if resolved == "" && r.GroupID != "" {
			resolved = byKey["\x00"+name]
		}
		if resolved == "" || resolved != ds.ID {
			continue
		}
		out = append(out, map[string]any{
			"id":         r.ID,
			"name":       r.Name,
			"group_id":   r.GroupID,
			"group_slug": r.GroupSlug,
			"op":         r.MockResp.Dataset.Op,
		})
	}
	return out
}

func (s *Server) resetDataset(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	ds, err := s.st.GetDataset(id)
	if errors.Is(err, store.ErrNotFound) {
		httpError(w, http.StatusNotFound, "数据集不存在")
		return
	}
	if err != nil {
		httpError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var body struct {
		Seed int64 `json:"seed"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body)
	n, err := dataset.Seed(s.st, ds, body.Seed)
	if err != nil {
		httpError(w, http.StatusBadRequest, "重置数据集失败: "+err.Error())
		return
	}
	ds.RecordCount = n
	writeJSON(w, http.StatusOK, map[string]any{
		"reset":        true,
		"dataset":      ds,
		"record_count": n,
	})
}
