// Package dataset 实现面向前端联调与 AI 的有状态 CRUD 数据集引擎。
// 数据持久化在 SQLite（datasets / dataset_records 表），支持分页、过滤、搜索、排序、
// 必填与唯一性校验、结构化错误信封以及一键重置回初始种子模板。
package dataset

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"mock_server/internal/mockgen"
	"mock_server/internal/store"
)

// ValidOps 允许绑定的数据集操作类型。
var ValidOps = map[string]bool{
	"list":         true,
	"get":          true,
	"create":       true,
	"update":       true,
	"patch":        true,
	"patch_all":    true,
	"delete":       true,
	"batch_delete": true,
}

// Seed 根据数据集的 SeedTemplate 生成初始记录并写入 SQLite（会覆盖旧记录）。
func Seed(st *store.Store, ds *store.Dataset, seed int64) (int, error) {
	if ds == nil {
		return 0, fmt.Errorf("dataset is nil")
	}
	idField := ds.IDField
	if idField == "" {
		idField = "id"
	}
	rawTpl := bytes.TrimSpace(ds.SeedTemplate)
	if len(rawTpl) == 0 {
		return 0, st.ReplaceDatasetRecords(ds.ID, nil)
	}
	seedOpt := seed
	if ds.Conventions != nil && ds.Conventions.DailySeed {
		now := time.Now()
		dayKey := int64(now.Year()*10000 + int(now.Month())*100 + now.Day())
		seedOpt = seed*1000003 + dayKey
	}
	rendered, err := mockgen.RenderJSON(rawTpl, nil, mockgen.Options{Seed: seedOpt})
	if err != nil {
		return 0, fmt.Errorf("render seed_template: %w", err)
	}
	items, err := extractItems(rendered)
	if err != nil {
		return 0, err
	}
	records := make([]store.DatasetRecord, 0, len(items))
	seen := map[string]bool{}
	for i, obj := range items {
		if obj == nil {
			obj = map[string]any{}
		}
		rid := stringifyID(obj[idField])
		if rid == "" {
			rid = strconv.Itoa(i + 1)
			obj[idField] = i + 1
		}
		if seen[rid] {
			rid = fmt.Sprintf("%s-%d", rid, i+1)
			obj[idField] = rid
		}
		seen[rid] = true
		b, err := json.Marshal(obj)
		if err != nil {
			return 0, err
		}
		records = append(records, store.DatasetRecord{
			DatasetID: ds.ID,
			RecordID:  rid,
			Seq:       int64(i + 1),
			Data:      b,
		})
	}
	if err := st.ReplaceDatasetRecords(ds.ID, records); err != nil {
		return 0, err
	}
	return len(records), nil
}

func extractItems(rendered []byte) ([]map[string]any, error) {
	var top any
	dec := json.NewDecoder(bytes.NewReader(rendered))
	dec.UseNumber()
	if err := dec.Decode(&top); err != nil {
		return nil, fmt.Errorf("decode seed output: %w", err)
	}
	switch v := top.(type) {
	case []any:
		return toObjSlice(v), nil
	case map[string]any:
		// 兼容 {"items|20": [...]} / {"list|10": [...]} 这种顶层单数组字段写法
		var found []any
		for _, fv := range v {
			if arr, ok := fv.([]any); ok {
				if found != nil {
					return nil, fmt.Errorf("seed_template 顶层对象包含多个数组字段，请只保留一个数组或直接以数组作为顶层")
				}
				found = arr
			}
		}
		if found != nil {
			return toObjSlice(found), nil
		}
		return []map[string]any{v}, nil
	default:
		return nil, fmt.Errorf("seed_template 必须渲染为 JSON 数组或包含数组字段的对象")
	}
}

func toObjSlice(arr []any) []map[string]any {
	out := make([]map[string]any, 0, len(arr))
	for _, it := range arr {
		if m, ok := it.(map[string]any); ok {
			out = append(out, m)
		} else {
			out = append(out, map[string]any{"value": it})
		}
	}
	return out
}

// Execute 执行一次数据集 CRUD 操作，返回 HTTP 状态码、响应头与 JSON 响应体。
func Execute(st *store.Store, ru *store.Rule, op *store.MockDatasetOp,
	vars map[string]string, query url.Values, reqBody []byte, defaultStatus int) (int, http.Header, []byte) {

	hdr := http.Header{"Content-Type": []string{"application/json; charset=utf-8"}}
	if op == nil || strings.TrimSpace(op.Name) == "" {
		return writeDatasetErr(nil, http.StatusInternalServerError, "DATASET_MISCONFIGURED", "规则未指定 dataset.name", nil, hdr)
	}
	ds, err := st.GetDatasetByName(ru.GroupID, op.Name)
	if errors.Is(err, store.ErrNotFound) && ru.GroupID != "" {
		ds, err = st.GetDatasetByName("", op.Name)
	}
	if errors.Is(err, store.ErrNotFound) {
		return writeDatasetErr(nil, http.StatusNotFound, "DATASET_NOT_FOUND", fmt.Sprintf("数据集 %q 不存在", op.Name), nil, hdr)
	}
	if err != nil {
		return writeDatasetErr(nil, http.StatusInternalServerError, "DATASET_ERROR", err.Error(), nil, hdr)
	}
	hdr.Set("X-Mock-Dataset", ds.Name)

	env := strings.ToLower(strings.TrimSpace(op.Envelope))
	if env == "" {
		env = "data"
	}
	idField := ds.IDField
	if idField == "" {
		idField = "id"
	}
	idParam := strings.TrimSpace(op.IDParam)
	if idParam == "" {
		idParam = "id"
	}

	switch strings.ToLower(strings.TrimSpace(op.Op)) {
	case "list":
		return execList(st, ds, op, query, env, defaultStatus, hdr)
	case "get":
		rid := resolveID(idParam, vars, query)
		if rid == "" {
			return writeDatasetErr(ds, http.StatusBadRequest, "BAD_REQUEST", "缺少主键参数 "+idParam, nil, hdr)
		}
		rec, err := st.GetDatasetRecord(ds.ID, rid)
		if errors.Is(err, store.ErrNotFound) {
			return writeDatasetErr(ds, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("记录 %s 不存在", rid), nil, hdr)
		}
		if err != nil {
			return writeDatasetErr(ds, http.StatusInternalServerError, "DATASET_ERROR", err.Error(), nil, hdr)
		}
		obj := decodeObj(rec.Data)
		status := pickStatus(defaultStatus, http.StatusOK)
		return status, hdr, wrapItem(env, obj)

	case "create":
		payload, err := parsePayload(reqBody, op.Preset)
		if err != nil {
			return writeDatasetErr(ds, http.StatusBadRequest, "BAD_REQUEST", "请求体不是有效的 JSON 对象: "+err.Error(), nil, hdr)
		}
		applyCreateDefaults(ds, payload)
		existing, err := st.ListDatasetRecords(ds.ID)
		if err != nil {
			return writeDatasetErr(ds, http.StatusInternalServerError, "DATASET_ERROR", err.Error(), nil, hdr)
		}
		rid := stringifyID(payload[idField])
		if rid == "" {
			nextVal, nextStr := nextID(existing, idField, ds.Conventions)
			payload[idField] = nextVal
			rid = nextStr
		} else {
			for _, ex := range existing {
				if ex.RecordID == rid {
					return writeDatasetErr(ds, http.StatusConflict, "CONFLICT", fmt.Sprintf("主键 %s 已存在", rid), map[string]string{idField: "已存在"}, hdr)
				}
			}
		}
		nowISO := time.Now().UTC().Format(time.RFC3339)
		if _, ok := payload["createdAt"]; !ok {
			payload["createdAt"] = nowISO
		}
		if _, ok := payload["updatedAt"]; !ok {
			payload["updatedAt"] = nowISO
		}
		applyDerivedFields(ds, payload)
		if fields := validateDatasetPayload(ds, payload); len(fields) > 0 {
			return writeDatasetErr(ds, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "请求参数校验失败", fields, hdr)
		}
		if fields := checkAllUnique(ds, payload, existing, ""); len(fields) > 0 {
			return writeDatasetErr(ds, http.StatusConflict, "CONFLICT", "字段值已存在，违反唯一约束", fields, hdr)
		}
		b, _ := json.Marshal(payload)
		put := st.PutDatasetRecord
		if ds.Conventions != nil && ds.Conventions.InsertAtFront {
			put = st.PutDatasetRecordFront
		}
		if err := put(ds.ID, rid, b); err != nil {
			return writeDatasetErr(ds, http.StatusInternalServerError, "DATASET_ERROR", err.Error(), nil, hdr)
		}
		status := http.StatusCreated
		if defaultStatus >= 200 && defaultStatus < 300 && defaultStatus != http.StatusOK {
			status = defaultStatus
		}
		return status, hdr, wrapItem(env, payload)

	case "update", "patch":
		rid := resolveID(idParam, vars, query)
		if rid == "" {
			return writeDatasetErr(ds, http.StatusBadRequest, "BAD_REQUEST", "缺少主键参数 "+idParam, nil, hdr)
		}
		rec, err := st.GetDatasetRecord(ds.ID, rid)
		if errors.Is(err, store.ErrNotFound) {
			return writeDatasetErr(ds, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("记录 %s 不存在", rid), nil, hdr)
		}
		if err != nil {
			return writeDatasetErr(ds, http.StatusInternalServerError, "DATASET_ERROR", err.Error(), nil, hdr)
		}
		payload, err := parsePayload(reqBody, op.Preset)
		if err != nil {
			return writeDatasetErr(ds, http.StatusBadRequest, "BAD_REQUEST", "请求体不是有效的 JSON 对象: "+err.Error(), nil, hdr)
		}
		isPatch := strings.EqualFold(op.Op, "patch")
		if isPatch {
			if fields := checkPatchAllowlist(ds.PatchFields, payload, idField); len(fields) > 0 {
				return writeDatasetErr(ds, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "存在不允许通过 PATCH 修改的字段", fields, hdr)
			}
		}
		cur := decodeObj(rec.Data)
		var merged map[string]any
		if isPatch {
			merged = make(map[string]any, len(cur)+len(payload))
			for k, v := range cur {
				merged[k] = v
			}
			for k, v := range payload {
				if k == idField {
					continue
				}
				merged[k] = v
			}
		} else {
			merged = make(map[string]any, len(payload)+2)
			for k, v := range payload {
				merged[k] = v
			}
			merged[idField] = cur[idField]
			if ca, ok := cur["createdAt"]; ok {
				if _, has := merged["createdAt"]; !has {
					merged["createdAt"] = ca
				}
			}
		}
		merged["updatedAt"] = time.Now().UTC().Format(time.RFC3339)
		applyDerivedFields(ds, merged)
		if fields := validateDatasetPayload(ds, merged); len(fields) > 0 {
			return writeDatasetErr(ds, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "请求参数校验失败", fields, hdr)
		}
		existing, err := st.ListDatasetRecords(ds.ID)
		if err != nil {
			return writeDatasetErr(ds, http.StatusInternalServerError, "DATASET_ERROR", err.Error(), nil, hdr)
		}
		if fields := checkAllUnique(ds, merged, existing, rid); len(fields) > 0 {
			return writeDatasetErr(ds, http.StatusConflict, "CONFLICT", "字段值已存在，违反唯一约束", fields, hdr)
		}
		b, _ := json.Marshal(merged)
		if err := st.PutDatasetRecord(ds.ID, rid, b); err != nil {
			return writeDatasetErr(ds, http.StatusInternalServerError, "DATASET_ERROR", err.Error(), nil, hdr)
		}
		status := pickStatus(defaultStatus, http.StatusOK)
		return status, hdr, wrapItem(env, merged)

	case "patch_all":
		payload, err := parsePayload(reqBody, op.Preset)
		if err != nil {
			return writeDatasetErr(ds, http.StatusBadRequest, "BAD_REQUEST", "请求体不是有效的 JSON 对象: "+err.Error(), nil, hdr)
		}
		if fields := checkPatchAllowlist(ds.PatchFields, payload, idField); len(fields) > 0 {
			return writeDatasetErr(ds, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "存在不允许通过 PATCH 修改的字段", fields, hdr)
		}
		existing, err := st.ListDatasetRecords(ds.ID)
		if err != nil {
			return writeDatasetErr(ds, http.StatusInternalServerError, "DATASET_ERROR", err.Error(), nil, hdr)
		}
		targets := filterRecordsForPatchAll(existing, op, query)
		cand := make([]store.DatasetRecord, len(existing))
		copy(cand, existing)
		candIdx := make(map[string]int, len(existing))
		for i, r := range existing {
			candIdx[r.RecordID] = i
		}
		updates := make([]map[string]any, 0, len(targets))
		updateIDs := make([]string, 0, len(targets))
		nowISO := time.Now().UTC().Format(time.RFC3339)
		for _, rec := range targets {
			cur := decodeObj(rec.Data)
			merged := make(map[string]any, len(cur)+len(payload))
			for k, v := range cur {
				merged[k] = v
			}
			for k, v := range payload {
				if k == idField {
					continue
				}
				merged[k] = v
			}
			merged["updatedAt"] = nowISO
			applyDerivedFields(ds, merged)
			if fields := validateDatasetPayload(ds, merged); len(fields) > 0 {
				return writeDatasetErr(ds, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "请求参数校验失败", fields, hdr)
			}
			if fields := checkAllUnique(ds, merged, cand, rec.RecordID); len(fields) > 0 {
				return writeDatasetErr(ds, http.StatusConflict, "CONFLICT", "字段值已存在，违反唯一约束", fields, hdr)
			}
			b, _ := json.Marshal(merged)
			if idx, ok := candIdx[rec.RecordID]; ok {
				cand[idx].Data = b
			}
			updates = append(updates, merged)
			updateIDs = append(updateIDs, rec.RecordID)
		}
		for i, merged := range updates {
			b, _ := json.Marshal(merged)
			if err := st.PutDatasetRecord(ds.ID, updateIDs[i], b); err != nil {
				return writeDatasetErr(ds, http.StatusInternalServerError, "DATASET_ERROR", err.Error(), nil, hdr)
			}
		}
		status := pickStatus(defaultStatus, http.StatusOK)
		if status == http.StatusNoContent {
			return status, hdr, nil
		}
		return status, hdr, wrapItem(env, map[string]any{"updated": len(updates)})

	case "delete":
		rid := resolveID(idParam, vars, query)
		if rid == "" {
			return writeDatasetErr(ds, http.StatusBadRequest, "BAD_REQUEST", "缺少主键参数 "+idParam, nil, hdr)
		}
		err := st.DeleteDatasetRecord(ds.ID, rid)
		if errors.Is(err, store.ErrNotFound) {
			return writeDatasetErr(ds, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("记录 %s 不存在", rid), nil, hdr)
		}
		if err != nil {
			return writeDatasetErr(ds, http.StatusInternalServerError, "DATASET_ERROR", err.Error(), nil, hdr)
		}
		status := pickStatus(defaultStatus, http.StatusOK)
		if ds.Conventions != nil && ds.Conventions.DeleteStatus >= 100 && ds.Conventions.DeleteStatus <= 599 {
			status = ds.Conventions.DeleteStatus
		}
		if status == http.StatusNoContent {
			return http.StatusNoContent, hdr, nil
		}
		return status, hdr, wrapItem(env, map[string]any{"deleted": true, "id": rid})

	case "batch_delete":
		var bodyObj struct {
			IDs []any `json:"ids"`
		}
		if err := json.Unmarshal(reqBody, &bodyObj); err != nil || len(bodyObj.IDs) == 0 {
			return writeDatasetErr(ds, http.StatusBadRequest, "BAD_REQUEST", "请求体需包含非空的 ids 数组", nil, hdr)
		}
		deleted := 0
		for _, rawID := range bodyObj.IDs {
			rid := stringifyID(rawID)
			if rid != "" && st.DeleteDatasetRecord(ds.ID, rid) == nil {
				deleted++
			}
		}
		status := pickStatus(defaultStatus, http.StatusOK)
		return status, hdr, wrapItem(env, map[string]any{"deleted": deleted})

	default:
		return writeDatasetErr(ds, http.StatusInternalServerError, "DATASET_MISCONFIGURED", "不支持的数据集操作: "+op.Op, nil, hdr)
	}
}

func execList(st *store.Store, ds *store.Dataset, op *store.MockDatasetOp, query url.Values, env string, defaultStatus int, hdr http.Header) (int, http.Header, []byte) {
	recs, err := st.ListDatasetRecords(ds.ID)
	if err != nil {
		return writeDatasetErr(ds, http.StatusInternalServerError, "DATASET_ERROR", err.Error(), nil, hdr)
	}
	objs := make([]map[string]any, 0, len(recs))
	for _, r := range recs {
		objs = append(objs, decodeObj(r.Data))
	}

	pageParam := firstNonEmpty(op.PageParam, "page")
	sizeParam := firstNonEmpty(op.SizeParam, "pageSize")
	searchParam := firstNonEmpty(op.SearchParam, "search")
	sortParam := firstNonEmpty(op.SortParam, "sort")

	reserved := map[string]bool{
		pageParam: true, sizeParam: true, searchParam: true, sortParam: true,
		"page": true, "pageSize": true, "page_size": true, "limit": true, "per_page": true,
		"search": true, "q": true, "keyword": true,
		"sort": true, "sortBy": true, "orderBy": true, "order": true, "dir": true, "direction": true,
	}
	allowedFilter := map[string]bool{}
	for _, f := range op.FilterFields {
		if strings.TrimSpace(f) != "" {
			allowedFilter[strings.TrimSpace(f)] = true
		}
	}

	// 1. 精确过滤（支持逗号分隔多值，例如 ?status=active,pending）
	for k, vv := range query {
		if reserved[k] || len(vv) == 0 {
			continue
		}
		val := strings.TrimSpace(vv[0])
		if val == "" || strings.EqualFold(val, "all") {
			continue
		}
		if len(allowedFilter) > 0 && !allowedFilter[k] {
			continue
		}
		parts := strings.Split(val, ",")
		want := make(map[string]bool, len(parts))
		for _, p := range parts {
			want[strings.ToLower(strings.TrimSpace(p))] = true
		}
		filtered := objs[:0]
		for _, o := range objs {
			if fv, exists := o[k]; exists && want[strings.ToLower(stringifyID(fv))] {
				filtered = append(filtered, o)
			}
		}
		objs = filtered
	}

	// 2. 关键字搜索（忽略大小写子串匹配）
	searchVal := firstQuery(query, searchParam, "search", "q", "keyword")
	if searchVal != "" {
		needle := strings.ToLower(searchVal)
		filtered := objs[:0]
		for _, o := range objs {
			if matchSearch(o, ds.SearchFields, needle) {
				filtered = append(filtered, o)
			}
		}
		objs = filtered
	}

	// 3. 排序（支持 -createdAt / price:desc / sort=name&order=desc）
	sortExpr := firstQuery(query, sortParam, "sort", "sortBy", "orderBy")
	if sortExpr != "" {
		field, desc := parseSort(sortExpr, firstQuery(query, "order", "dir", "direction"))
		if field != "" {
			sort.SliceStable(objs, func(i, j int) bool {
				cmp := compareValues(objs[i][field], objs[j][field])
				if desc {
					return cmp > 0
				}
				return cmp < 0
			})
		}
	}

	// 4. 分页
	total := len(objs)
	defaultSize := op.DefaultSize
	if defaultSize <= 0 {
		defaultSize = 10
	}
	page := parsePositiveInt(firstQuery(query, pageParam, "page"), 1)
	pageSize := parsePositiveInt(firstQuery(query, sizeParam, "pageSize", "page_size", "limit", "per_page"), defaultSize)
	if pageSize > 500 {
		pageSize = 500
	}
	if ds.Conventions != nil && ds.Conventions.SnapPageSize && len(ds.Conventions.PageSizeOptions) > 0 {
		pageSize = snapPageSize(pageSize, ds.Conventions.PageSizeOptions)
	}
	totalPages := int(math.Ceil(float64(total) / float64(pageSize)))
	if totalPages == 0 {
		totalPages = 1
	}
	if ds.Conventions != nil && ds.Conventions.ClampPage {
		if page < 1 {
			page = 1
		}
		if page > totalPages {
			page = totalPages
		}
	}
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	pageItems := objs[start:end]
	if pageItems == nil {
		pageItems = []map[string]any{}
	}

	hdr.Set("X-Total-Count", strconv.Itoa(total))
	status := pickStatus(defaultStatus, http.StatusOK)

	var body []byte
	switch env {
	case "raw":
		body, _ = json.Marshal(pageItems)
	case "code":
		body, _ = json.Marshal(map[string]any{
			"code": 0,
			"data": map[string]any{
				"list":       pageItems,
				"total":      total,
				"page":       page,
				"pageSize":   pageSize,
				"totalPages": totalPages,
			},
		})
	default: // "data"
		body, _ = json.Marshal(map[string]any{
			"data": pageItems,
			"meta": map[string]any{
				"total":      total,
				"page":       page,
				"pageSize":   pageSize,
				"totalPages": totalPages,
			},
		})
	}
	return status, hdr, body
}

func wrapItem(env string, item any) []byte {
	switch env {
	case "raw":
		b, _ := json.Marshal(item)
		return b
	case "code":
		b, _ := json.Marshal(map[string]any{"code": 0, "data": item})
		return b
	default:
		b, _ := json.Marshal(map[string]any{"data": item})
		return b
	}
}

func writeDatasetErr(ds *store.Dataset, status int, code, msg string, fields map[string]string, hdr http.Header) (int, http.Header, []byte) {
	if ds != nil && ds.Conventions != nil {
		if strings.EqualFold(strings.TrimSpace(ds.Conventions.ErrorCodeStyle), "lower") {
			code = strings.ToLower(code)
		}
		if status == http.StatusConflict && ds.Conventions.ConflictStatus >= 400 && ds.Conventions.ConflictStatus <= 599 {
			status = ds.Conventions.ConflictStatus
		}
	}
	return writeErr(status, code, msg, fields, hdr)
}

func writeErr(status int, code, msg string, fields map[string]string, hdr http.Header) (int, http.Header, []byte) {
	errObj := map[string]any{
		"code":    code,
		"message": msg,
	}
	if len(fields) > 0 {
		errObj["fields"] = fields
	}
	b, _ := json.Marshal(map[string]any{"error": errObj})
	return status, hdr, b
}

func parseJSONBody(raw []byte) (map[string]any, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, fmt.Errorf("body is empty")
	}
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	if m == nil {
		return nil, fmt.Errorf("body must be a JSON object")
	}
	return m, nil
}

func decodeObj(raw json.RawMessage) map[string]any {
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil || m == nil {
		return map[string]any{}
	}
	return m
}

func resolveID(param string, vars map[string]string, query url.Values) string {
	if vars != nil {
		if v := strings.TrimSpace(vars[param]); v != "" {
			return v
		}
	}
	if query != nil {
		if v := strings.TrimSpace(query.Get(param)); v != "" {
			return v
		}
	}
	return ""
}

func parsePayload(raw []byte, preset map[string]any) (map[string]any, error) {
	out := map[string]any{}
	for k, v := range preset {
		out[k] = v
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		if len(out) == 0 {
			return nil, fmt.Errorf("body is empty")
		}
		return out, nil
	}
	m, err := parseJSONBody(raw)
	if err != nil {
		return nil, err
	}
	for k, v := range m {
		out[k] = v
	}
	return out, nil
}

func applyCreateDefaults(ds *store.Dataset, payload map[string]any) {
	if ds == nil || ds.Conventions == nil {
		return
	}
	for k, v := range ds.Conventions.CreateDefaults {
		if _, exists := payload[k]; !exists {
			payload[k] = v
		}
	}
}

func applyDerivedFields(ds *store.Dataset, obj map[string]any) {
	if ds == nil || len(ds.DerivedFields) == 0 {
		return
	}
	for _, rule := range ds.DerivedFields {
		vars := recordVars(obj)
		if derivedConditionMatch(rule.When, obj) {
			applyDerivedAction(rule.Set, rule.Clear, obj, vars)
		} else if rule.Else != nil {
			applyDerivedAction(rule.Else.Set, rule.Else.Clear, obj, vars)
		}
	}
}

func derivedConditionMatch(cond *store.DerivedCondition, obj map[string]any) bool {
	if cond == nil {
		return true
	}
	field := strings.TrimSpace(cond.Field)
	if field == "" {
		return true
	}
	v, ok := obj[field]
	if !ok {
		return false
	}
	if cond.Equals != nil && !valuesEqual(v, cond.Equals) {
		return false
	}
	if cond.NotEquals != nil && valuesEqual(v, cond.NotEquals) {
		return false
	}
	return true
}

func applyDerivedAction(set map[string]any, clear []string, obj map[string]any, vars map[string]string) {
	for _, f := range clear {
		if strings.TrimSpace(f) != "" {
			delete(obj, f)
		}
	}
	for k, raw := range set {
		if strings.TrimSpace(k) == "" {
			continue
		}
		if s, ok := raw.(string); ok {
			if rendered, err := mockgen.Render(s, vars, mockgen.Options{}); err == nil {
				obj[k] = rendered
			} else {
				obj[k] = mockgen.RenderText(s, vars, mockgen.Options{})
			}
			continue
		}
		if rendered, err := mockgen.Render(raw, vars, mockgen.Options{}); err == nil {
			obj[k] = rendered
		} else {
			obj[k] = raw
		}
	}
}

func recordVars(obj map[string]any) map[string]string {
	out := make(map[string]string, len(obj))
	for k, v := range obj {
		out[k] = stringifyID(v)
	}
	return out
}

func valuesEqual(a, b any) bool {
	if fa, okA := toFloat(a); okA {
		if fb, okB := toFloat(b); okB {
			return fa == fb
		}
	}
	return strings.EqualFold(strings.TrimSpace(stringifyID(a)), strings.TrimSpace(stringifyID(b)))
}

func validateDatasetPayload(ds *store.Dataset, payload map[string]any) map[string]string {
	fields := checkRequired(ds.RequiredFields, payload)
	ruleFields := checkFieldRules(ds.FieldRules, payload)
	if len(ruleFields) == 0 {
		return fields
	}
	if fields == nil {
		fields = map[string]string{}
	}
	for k, v := range ruleFields {
		if _, exists := fields[k]; !exists {
			fields[k] = v
		}
	}
	return fields
}

var emailRuleRe = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

func checkFieldRules(rules map[string]store.DatasetFieldRule, payload map[string]any) map[string]string {
	if len(rules) == 0 {
		return nil
	}
	var out map[string]string
	setErr := func(field, msg string) {
		if out == nil {
			out = map[string]string{}
		}
		if _, exists := out[field]; !exists {
			out[field] = msg
		}
	}
	for field, rule := range rules {
		v, ok := payload[field]
		if !ok || v == nil {
			continue
		}
		if rule.Int && !isIntegerValue(v) {
			setErr(field, "必须是整数")
			continue
		}
		if rule.Email {
			s := strings.TrimSpace(stringifyID(v))
			if !emailRuleRe.MatchString(s) {
				setErr(field, "必须是有效的邮箱地址")
				continue
			}
		}
		if rule.Pattern != "" {
			re, err := regexp.Compile(rule.Pattern)
			if err != nil {
				setErr(field, "字段校验规则 pattern 无效")
				continue
			}
			if !re.MatchString(stringifyID(v)) {
				setErr(field, "格式不正确")
				continue
			}
		}
		if len(rule.Enum) > 0 {
			matched := false
			for _, allowed := range rule.Enum {
				if valuesEqual(v, allowed) {
					matched = true
					break
				}
			}
			if !matched {
				setErr(field, "不在允许的枚举值中")
				continue
			}
		}
		if rule.Date {
			s := strings.TrimSpace(stringifyID(v))
			valid := false
			for _, layout := range []string{"2006-01-02", time.RFC3339, "2006-01-02 15:04:05"} {
				if _, err := time.Parse(layout, s); err == nil {
					valid = true
					break
				}
			}
			if !valid {
				setErr(field, "必须是有效日期（YYYY-MM-DD）")
				continue
			}
		}
		if rule.Min != nil || rule.Max != nil {
			f, ok := toFloat(v)
			if !ok {
				setErr(field, "必须是数字")
				continue
			}
			if rule.Min != nil && f < *rule.Min {
				setErr(field, fmt.Sprintf("不能小于 %v", *rule.Min))
				continue
			}
			if rule.Max != nil && f > *rule.Max {
				setErr(field, fmt.Sprintf("不能大于 %v", *rule.Max))
				continue
			}
		}
		if rule.Len != nil {
			length := -1
			switch x := v.(type) {
			case string:
				length = len([]rune(x))
			case []any:
				length = len(x)
			}
			if length < 0 {
				setErr(field, "无法校验长度")
			} else if length != *rule.Len {
				setErr(field, fmt.Sprintf("长度必须为 %d", *rule.Len))
			}
		}
	}
	return out
}

func isIntegerValue(v any) bool {
	switch x := v.(type) {
	case json.Number:
		_, err := x.Int64()
		return err == nil
	case int:
		return true
	case int64:
		return true
	case float64:
		return x == math.Trunc(x)
	case string:
		_, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return err == nil
	default:
		return false
	}
}

func checkPatchAllowlist(allowed []string, payload map[string]any, idField string) map[string]string {
	if len(allowed) == 0 {
		return nil
	}
	okFields := make(map[string]bool, len(allowed))
	for _, f := range allowed {
		if s := strings.TrimSpace(f); s != "" {
			okFields[s] = true
		}
	}
	var bad map[string]string
	for k := range payload {
		if k == idField || okFields[k] {
			continue
		}
		if bad == nil {
			bad = map[string]string{}
		}
		bad[k] = "不允许通过 PATCH 修改"
	}
	return bad
}

func checkAllUnique(ds *store.Dataset, payload map[string]any, existing []store.DatasetRecord, skipRecordID string) map[string]string {
	conflicts := checkUnique(ds.UniqueFields, payload, existing, skipRecordID)
	for _, constraint := range ds.UniqueConstraints {
		fields := make([]string, 0, len(constraint))
		for _, f := range constraint {
			if s := strings.TrimSpace(f); s != "" {
				fields = append(fields, s)
			}
		}
		if len(fields) == 0 {
			continue
		}
		targets := make([]string, len(fields))
		complete := true
		for i, f := range fields {
			v, ok := payload[f]
			if !ok || v == nil {
				complete = false
				break
			}
			s := strings.ToLower(strings.TrimSpace(stringifyID(v)))
			if s == "" {
				complete = false
				break
			}
			targets[i] = s
		}
		if !complete {
			continue
		}
		for _, ex := range existing {
			if skipRecordID != "" && ex.RecordID == skipRecordID {
				continue
			}
			obj := decodeObj(ex.Data)
			match := true
			for i, f := range fields {
				if strings.ToLower(strings.TrimSpace(stringifyID(obj[f]))) != targets[i] {
					match = false
					break
				}
			}
			if match {
				if conflicts == nil {
					conflicts = map[string]string{}
				}
				conflicts[strings.Join(fields, "+")] = "组合值已存在"
				break
			}
		}
	}
	return conflicts
}

func filterRecordsForPatchAll(recs []store.DatasetRecord, op *store.MockDatasetOp, query url.Values) []store.DatasetRecord {
	if len(query) == 0 {
		return recs
	}
	reserved := map[string]bool{
		"page": true, "pageSize": true, "page_size": true, "limit": true, "per_page": true,
		"search": true, "q": true, "keyword": true,
		"sort": true, "sortBy": true, "orderBy": true, "order": true, "dir": true, "direction": true,
	}
	if op != nil {
		for _, k := range []string{op.PageParam, op.SizeParam, op.SearchParam, op.SortParam} {
			if strings.TrimSpace(k) != "" {
				reserved[strings.TrimSpace(k)] = true
			}
		}
	}
	allowed := map[string]bool{}
	if op != nil {
		for _, f := range op.FilterFields {
			if s := strings.TrimSpace(f); s != "" {
				allowed[s] = true
			}
		}
	}
	filters := map[string]map[string]bool{}
	for k, vv := range query {
		if reserved[k] || len(vv) == 0 {
			continue
		}
		if len(allowed) > 0 && !allowed[k] {
			continue
		}
		val := strings.TrimSpace(vv[0])
		if val == "" || strings.EqualFold(val, "all") {
			continue
		}
		want := map[string]bool{}
		for _, p := range strings.Split(val, ",") {
			if s := strings.ToLower(strings.TrimSpace(p)); s != "" {
				want[s] = true
			}
		}
		if len(want) > 0 {
			filters[k] = want
		}
	}
	if len(filters) == 0 {
		return recs
	}
	out := make([]store.DatasetRecord, 0, len(recs))
	for _, rec := range recs {
		obj := decodeObj(rec.Data)
		match := true
		for k, want := range filters {
			if !want[strings.ToLower(strings.TrimSpace(stringifyID(obj[k])))] {
				match = false
				break
			}
		}
		if match {
			out = append(out, rec)
		}
	}
	return out
}

func snapPageSize(size int, options []int) int {
	opts := make([]int, 0, len(options))
	for _, o := range options {
		if o > 0 {
			opts = append(opts, o)
		}
	}
	if len(opts) == 0 {
		return size
	}
	sort.Ints(opts)
	best := opts[0]
	bestDiff := absInt(size - best)
	for _, o := range opts[1:] {
		d := absInt(size - o)
		if d < bestDiff {
			best, bestDiff = o, d
		}
	}
	return best
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func checkRequired(required []string, payload map[string]any) map[string]string {
	var missing map[string]string
	for _, f := range required {
		v, ok := payload[f]
		if !ok || v == nil || strings.TrimSpace(stringifyID(v)) == "" {
			if missing == nil {
				missing = map[string]string{}
			}
			missing[f] = "该字段为必填项"
		}
	}
	return missing
}

func checkUnique(unique []string, payload map[string]any, existing []store.DatasetRecord, skipRecordID string) map[string]string {
	if len(unique) == 0 {
		return nil
	}
	var conflicts map[string]string
	for _, f := range unique {
		v, ok := payload[f]
		if !ok || v == nil {
			continue
		}
		target := strings.ToLower(strings.TrimSpace(stringifyID(v)))
		if target == "" {
			continue
		}
		for _, ex := range existing {
			if skipRecordID != "" && ex.RecordID == skipRecordID {
				continue
			}
			obj := decodeObj(ex.Data)
			if strings.ToLower(strings.TrimSpace(stringifyID(obj[f]))) == target {
				if conflicts == nil {
					conflicts = map[string]string{}
				}
				conflicts[f] = "该值已存在"
				break
			}
		}
	}
	return conflicts
}

func nextID(existing []store.DatasetRecord, idField string, conv *store.DatasetConventions) (any, string) {
	prefix := ""
	start := int64(0)
	asString := false
	if conv != nil {
		prefix = conv.IDPrefix
		start = conv.IDStart
		asString = strings.EqualFold(strings.TrimSpace(conv.IDType), "string")
	}
	maxInt := int64(0)
	allInt := len(existing) > 0
	for _, ex := range existing {
		rid := ex.RecordID
		if prefix != "" {
			rid = strings.TrimPrefix(rid, prefix)
		}
		n, err := strconv.ParseInt(rid, 10, 64)
		if err != nil {
			allInt = false
			break
		}
		if n > maxInt {
			maxInt = n
		}
	}
	if allInt || len(existing) == 0 {
		base := maxInt
		if start > 0 && base < start-1 {
			base = start - 1
		}
		next := base + 1
		if prefix != "" || asString {
			s := prefix + strconv.FormatInt(next, 10)
			return s, s
		}
		return next, strconv.FormatInt(next, 10)
	}
	u := mockgen.RenderText("@uuid", nil, mockgen.Options{})
	if prefix != "" {
		u = prefix + u
	}
	return u, u
}

func matchSearch(obj map[string]any, fields []string, needle string) bool {
	if len(fields) > 0 {
		for _, f := range fields {
			if strings.Contains(strings.ToLower(stringifyID(obj[f])), needle) {
				return true
			}
		}
		return false
	}
	for _, v := range obj {
		if strings.Contains(strings.ToLower(stringifyID(v)), needle) {
			return true
		}
	}
	return false
}

func parseSort(expr, orderHint string) (string, bool) {
	expr = strings.TrimSpace(expr)
	desc := strings.EqualFold(strings.TrimSpace(orderHint), "desc")
	if strings.HasPrefix(expr, "-") {
		return strings.TrimPrefix(expr, "-"), true
	}
	if strings.HasPrefix(expr, "+") {
		return strings.TrimPrefix(expr, "+"), false
	}
	if idx := strings.Index(expr, ":"); idx > 0 {
		dir := strings.ToLower(strings.TrimSpace(expr[idx+1:]))
		return strings.TrimSpace(expr[:idx]), dir == "desc"
	}
	return expr, desc
}

func compareValues(a, b any) int {
	fa, okA := toFloat(a)
	fb, okB := toFloat(b)
	if okA && okB {
		switch {
		case fa < fb:
			return -1
		case fa > fb:
			return 1
		default:
			return 0
		}
	}
	sa := strings.ToLower(stringifyID(a))
	sb := strings.ToLower(stringifyID(b))
	return strings.Compare(sa, sb)
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	default:
		return 0, false
	}
}

func stringifyID(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case float64:
		if x == math.Trunc(x) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	default:
		return fmt.Sprint(x)
	}
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return b
}

func firstQuery(q url.Values, keys ...string) string {
	for _, k := range keys {
		if k == "" {
			continue
		}
		if v := strings.TrimSpace(q.Get(k)); v != "" {
			return v
		}
	}
	return ""
}

func parsePositiveInt(s string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n <= 0 {
		return def
	}
	return n
}

func pickStatus(configured, fallback int) int {
	if configured >= 100 && configured <= 599 {
		return configured
	}
	return fallback
}
