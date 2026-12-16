package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"mock_server/internal/dataset"
	"mock_server/internal/mockgen"
	"mock_server/internal/rule"
	"mock_server/internal/store"
)

// AISchema 返回面向 AI 的接口能力、数据集 CRUD 语法、模板语法与全部内置占位符。
func AISchema() map[string]any {
	return map[string]any{
		"version": "2.0",
		"endpoints": []map[string]string{
			{"method": "GET", "path": "/admin/api/ai/schema", "description": "获取 AI 接口结构、模板语法、数据集 CRUD 规范与全部内置占位符"},
			{"method": "POST", "path": "/admin/api/ai/preview", "description": "预览模板渲染结果（支持传 template/body 或已有 rule_id）"},
			{"method": "POST", "path": "/admin/api/ai/apply", "description": "声明式幂等创建/更新分组、有状态 CRUD 数据集与多条模拟接口，支持 dry_run 与 prune"},
			{"method": "GET", "path": "/admin/api/datasets", "description": "列出所有有状态数据集（可按 group_slug 过滤）"},
			{"method": "GET", "path": "/admin/api/datasets/{id}", "description": "查看数据集元信息与当前记录"},
			{"method": "POST", "path": "/admin/api/datasets/{id}/reset", "description": "按 seed_template 一键重置数据集记录"},
			{"method": "POST", "path": "/admin/mcp", "description": "MCP Streamable HTTP（JSON-RPC 2.0）入口"},
		},
		"template_syntax": map[string]any{
			"key_rules": []map[string]string{
				{"syntax": "list|10", "description": "将模板数组重复渲染 10 次"},
				{"syntax": "list|5-15", "description": "将模板数组随机渲染 5 到 15 次"},
				{"syntax": "list|${pageSize|10}", "description": "按请求参数动态决定数组长度"},
				{"syntax": "role|1", "description": "从数组枚举中随机挑选 1 项（返回单个值）"},
				{"syntax": "id|+1", "description": "在数组展开时以初始值为起点每次自增 1"},
				{"syntax": "age|18-60", "description": "生成 18 到 60 之间的随机整数"},
				{"syntax": "price|10-99.2", "description": "生成 10 到 99 之间保留 2 位小数的浮点数"},
				{"syntax": "active|1", "description": "按 50% 概率生成布尔值（支持 active|1-3 权重）"},
				{"syntax": "stars|3", "description": "将字符串重复 3 次（支持 stars|1-5）"},
			},
			"variables": []map[string]string{
				{"syntax": "${id}", "description": "引用请求中捕获的路径/Query/Header/Body 变量（字符串）"},
				{"syntax": "${q|default}", "description": "变量未提供时使用默认值"},
				{"syntax": "${int:page|1}", "description": "解析为 JSON 整数（同样支持 ${float:...}、${bool:...}）"},
			},
			"persist_hint": "persist=false（默认）每次请求实时生成新数据；persist=true 开启响应缓存落盘；若需要真实增删改查/分页/过滤/排序，请使用 datasets 声明有状态数据集",
		},
		"dataset_syntax": map[string]any{
			"how_it_works":         "列表/详情数据来自 SQLite 数据集表，不是模板随机生成。两种绑定方式：1) 在 apply 里传 datasets + auto_crud（推荐，自动生成 5 条 CRUD 规则）；2) 规则里直接写 mock_response.dataset = {name, op, ...}。只写 template 不会产生有状态 CRUD 数据。修改数据：调用接口 PATCH 更新，或再调一次 ai/apply 改 seed_template 并设 reset:true，或调 mock_dataset_reset 重置。",
			"ops":                  []string{"list", "get", "create", "update", "patch", "patch_all", "delete", "batch_delete"},
			"envelopes":            []string{"data (默认: {data, meta})", "code ({code:0, data})", "raw (直接返回数组/对象)"},
			"error_envelope":       `{"error": {"code": "NOT_FOUND|CONFLICT|VALIDATION_ERROR|BAD_REQUEST", "message": "...", "fields": {...}}}`,
			"list_query":           "支持 page / pageSize(page_size,limit,per_page) / search(q,keyword) / sort(-field, field:desc, sort+order) 及任意字段精确过滤（逗号分隔多值）",
			"field_rules":          "dataset.field_rules 按字段声明校验：{email:true} / {pattern:\"^[A-Z]+$\"} / {enum:[\"a\",\"b\"]} / {min:0,max:999} / {len:6} / {int:true} / {date:true}；校验失败返回 422 VALIDATION_ERROR，fields 给出字段错误",
			"unique_constraints":   "dataset.unique_constraints 为组合唯一约束，如 [[\"name\",\"client\"]]；与 single unique_fields 同时生效；冲突默认 409 CONFLICT，可用 conventions.conflict_status 改为 422",
			"patch_fields":         "dataset.patch_fields 为 PATCH 可修改字段白名单（不含主键）；不在白名单内的字段返回 422 validation_error",
			"conventions":          "dataset.conventions 可配置：page_size_options+snap_page_size（如 [5,10,20,50] 就近取整）、clamp_page（页码越界取最后一页）、delete_status（如 204 或 200）、error_code_style=lower（小写错误码）、conflict_status（如 422）、id_prefix/id_start/id_type=string（如 ORD-1001）、create_defaults（创建默认字段）、insert_at_front（新记录插最前）、daily_seed（同一天种子稳定、跨天变化）",
			"derived_fields":       "dataset.derived_fields 派生字段：[{when:{field:\"status\",equals:\"paid\"}, set:{paidAt:\"@iso_now\"}, clear:[\"cancelledAt\"], else:{clear:[\"paidAt\"]}}]，在 create/update/patch/patch_all 后计算；set 值支持 @占位符与 ${字段}",
			"preset_and_patch_all": "mock_response.dataset.preset 可作为无 Body 的 create/update/patch/patch_all 的预置 Body（如 POST /:id/read => preset:{read:true}）；op=patch_all 按 Query 过滤批量更新，配合规则 status:204 可无内容返回",
			"tips":                 "分页/过滤/搜索/排序/增删改查用数据集；固定操作（已读、置顶）用 preset + patch；状态联动字段用 derived_fields；异常码/未登录用 scenarios/conditional_scenarios；批量操作慎用 patch_all",
		},
		"conditional_scenarios": map[string]any{
			"description": "mock_response.conditional_scenarios 在未手动设置 active_scenario 时按顺序匹配请求；适合无状态条件分支（缺参默认值、非法参数 400、无 Token 401）",
			"example": []map[string]any{
				{"scenario": "range-default", "when": map[string]any{"source": "query", "name": "range", "op": "missing"}},
				{"scenario": "bad-range", "when": map[string]any{"source": "query", "name": "range", "op": "invalid", "format": "int"}},
				{"scenario": "unauth", "when": map[string]any{"source": "header", "name": "Authorization", "op": "missing"}},
			},
			"ops": "missing / present / invalid（invalid 支持 format: int|number|date|regex，regex 需 pattern）；source: query|header",
		},
		"capability_boundaries": map[string]any{
			"supported": []string{
				"静态模板与 Mock.js 风格动态数据（无需后端、可落盘缓存）",
				"SQLite 有状态 CRUD 数据集（分页/过滤/搜索/排序/必填/字段规则/组合唯一/PATCH 白名单/约定/派生字段/预设 Body/patch_all）",
				"无状态异常场景与条件场景（Query 缺失/非法、Header 有/无，按顺序匹配）",
				"真实上游缓存代理（normal/passthrough/intercept）、WebSocket 录制回放、SSE",
				"轻量日期占位符 @date_ago(n) / @date_range",
			},
			"not_supported": []string{
				"完整账号/登录态/权限/Token 校验与吊销（无会话状态机）",
				"跨数据表事务、订单与明细金额勾稽、真实业务规则引擎",
				"多表 JOIN / SQL 查询 / 聚合分析引擎（7/30/90 天哈希、环比同比）",
				"复杂业务状态机（订单流转、库存扣减并发一致性）",
			},
			"how_to_avoid_or_workaround": []string{
				"登录态：用固定 Token + conditional_scenarios（Header missing/present）模拟 401/200；不需要真正签发或吊销",
				"跨表勾稽：把关联结果预生成为单表字段（如 order.total 与 items 一并落库），或每个接口分别声明数据集并保持种子一致；不要期待服务端自动汇总",
				"统计/报表：用模板生成合理随机值或用 seed_template 预置多天数据 + list 的过滤/排序/分页返回；需要固定数字时直接写静态 template 或用 derived_fields/preset",
				"业务状态流转：用 derived_fields 在 patch/update 时写入时间戳或状态派生字段；复杂多步流程拆成多个接口/数据表并在测试脚本里驱动",
				"日期筛选：params 校验用 conditional_scenarios；数据日期用 @date_ago/@date_range 生成，或种子模板按天生成（conventions.daily_seed）",
				"无法满足的业务规则：不要硬塞进数据集字段校验，改为在客户端/测试脚本中做断言，或只 mock 前端所需的最终响应形态",
			},
		},
		"placeholders": mockgen.SupportedPlaceholders(),
		"apply_example": map[string]any{
			"group": map[string]string{
				"slug":        "cms",
				"name":        "后台管理系统",
				"description": "前端联调用模拟接口",
			},
			"prune":   false,
			"dry_run": false,
			"datasets": []map[string]any{
				{
					"name":            "users",
					"id_field":        "id",
					"unique_fields":   []string{"email"},
					"required_fields": []string{"name", "email"},
					"search_fields":   []string{"name", "email"},
					"field_rules": map[string]any{
						"email":  map[string]any{"email": true},
						"role":   map[string]any{"enum": []string{"admin", "editor", "viewer"}},
						"status": map[string]any{"enum": []string{"invited", "active", "disabled"}},
					},
					"unique_constraints": [][]string{{"name", "role"}},
					"patch_fields":       []string{"name", "role", "status"},
					"conventions": map[string]any{
						"page_size_options": []int{5, 10, 20, 50},
						"snap_page_size":    true,
						"clamp_page":        true,
						"error_code_style":  "lower",
						"create_defaults":   map[string]any{"status": "invited", "avatarUrl": nil},
					},
					"derived_fields": []map[string]any{
						{"when": map[string]any{"field": "status", "equals": "disabled"}, "set": map[string]any{"disabledAt": "@iso_now"}, "else": map[string]any{"clear": []string{"disabledAt"}}},
					},
					"seed_template": map[string]any{
						"items|15": []map[string]any{
							{"id|+1": 1, "name": "@cname", "email": "@email", "role|1": []string{"admin", "editor", "viewer"}, "status|1": []string{"active", "inactive"}, "createdAt": "@iso"},
						},
					},
					"auto_crud": map[string]any{
						"base_path": "/api/users",
						"envelope":  "data",
					},
				},
			},
			"rules": []map[string]any{
				{
					"name":     "仪表盘概览",
					"method":   "GET",
					"path":     "/api/dashboard/summary",
					"persist":  true,
					"status":   200,
					"delay_ms": 80,
					"template": map[string]any{
						"data": map[string]any{
							"totalUsers|100-999": 1,
							"updatedAt":          "@iso_now",
						},
					},
					"scenarios": []map[string]any{
						{"id": "unauth", "name": "未登录", "status": 401, "template": map[string]any{"error": map[string]any{"code": "UNAUTHORIZED", "message": "登录已过期"}}},
					},
				},
			},
		},
	}
}

func (s *Server) AISchemaMap() map[string]any {
	return AISchema()
}

func (s *Server) aiSchema(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, AISchema())
}

type aiPreviewRequest struct {
	RuleID      string            `json:"rule_id,omitempty"`
	Scenario    string            `json:"scenario,omitempty"`
	Template    json.RawMessage   `json:"template,omitempty"`
	Body        string            `json:"body,omitempty"`
	ContentType string            `json:"content_type,omitempty"`
	Vars        map[string]string `json:"vars,omitempty"`
	Seed        int64             `json:"seed,omitempty"`
}

// AIPreview 供 HTTP 与 MCP 共享的预览实现。
func (s *Server) AIPreview(raw []byte) (int, map[string]any, error) {
	var req aiPreviewRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return http.StatusBadRequest, nil, fmt.Errorf("请求体不是有效的 JSON: %w", err)
	}
	vars := req.Vars
	if vars == nil {
		vars = map[string]string{}
	}
	status := http.StatusOK
	ct := strings.TrimSpace(req.ContentType)
	tpl := req.Template
	body := req.Body

	if strings.TrimSpace(req.RuleID) != "" {
		ru, err := s.st.GetRule(strings.TrimSpace(req.RuleID))
		if errors.Is(err, store.ErrNotFound) {
			return http.StatusNotFound, nil, fmt.Errorf("规则不存在")
		}
		if err != nil {
			return http.StatusInternalServerError, nil, err
		}
		if ru.Mode != store.ModeMock || ru.MockResp == nil {
			return http.StatusBadRequest, nil, fmt.Errorf("该规则不是模拟模式（mode=mock）")
		}
		mr := *ru.MockResp
		if strings.TrimSpace(req.Scenario) != "" {
			mr.ActiveScenario = strings.TrimSpace(req.Scenario)
		}
		sc, _ := mr.ResolveScenario()
		status = sc.Status
		if status < 100 || status > 599 {
			status = http.StatusOK
		}
		if ct == "" {
			ct = sc.ContentType
		}
		tpl = sc.Template
		body = sc.Body
		for k, v := range ru.Examples {
			if _, ok := vars[k]; !ok {
				vars[k] = v
			}
		}
	}
	if ct == "" {
		ct = "application/json; charset=utf-8"
	}

	opts := mockgen.Options{Seed: req.Seed}
	var outBytes []byte
	var err error
	if len(bytes.TrimSpace(tpl)) > 0 {
		outBytes, err = mockgen.RenderJSON(tpl, vars, opts)
	} else if strings.Contains(strings.ToLower(ct), "json") && strings.TrimSpace(body) != "" {
		outBytes, err = mockgen.RenderJSON([]byte(body), vars, opts)
	} else {
		outBytes = []byte(mockgen.RenderText(body, vars, opts))
	}
	if err != nil {
		return http.StatusBadRequest, nil, fmt.Errorf("模板渲染失败: %w", err)
	}

	resp := map[string]any{
		"status":        status,
		"content_type":  ct,
		"rendered_text": string(outBytes),
	}
	var parsed any
	if json.Unmarshal(outBytes, &parsed) == nil {
		resp["rendered"] = parsed
	}
	return http.StatusOK, resp, nil
}

func (s *Server) aiPreview(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		httpError(w, http.StatusBadRequest, "读取请求体失败: "+err.Error())
		return
	}
	code, resp, err := s.AIPreview(raw)
	if err != nil {
		httpError(w, code, err.Error())
		return
	}
	writeJSON(w, code, resp)
}

type aiApplyGroup struct {
	Slug        string `json:"slug"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	CacheDBID   string `json:"cache_db_id,omitempty"`
}

type aiAutoCRUD struct {
	BasePath     string               `json:"base_path"`
	Envelope     string               `json:"envelope,omitempty"`
	DefaultSize  int                  `json:"default_size,omitempty"`
	DelayMs      int                  `json:"delay_ms,omitempty"`
	FilterFields []string             `json:"filter_fields,omitempty"`
	Scenarios    []store.MockScenario `json:"scenarios,omitempty"`
}

type aiApplyDataset struct {
	Name              string                            `json:"name"`
	IDField           string                            `json:"id_field,omitempty"`
	SeedTemplate      json.RawMessage                   `json:"seed_template,omitempty"`
	UniqueFields      []string                          `json:"unique_fields,omitempty"`
	RequiredFields    []string                          `json:"required_fields,omitempty"`
	SearchFields      []string                          `json:"search_fields,omitempty"`
	FieldRules        map[string]store.DatasetFieldRule `json:"field_rules,omitempty"`
	UniqueConstraints [][]string                        `json:"unique_constraints,omitempty"`
	PatchFields       []string                          `json:"patch_fields,omitempty"`
	Conventions       *store.DatasetConventions         `json:"conventions,omitempty"`
	DerivedFields     []store.DatasetDerivedRule        `json:"derived_fields,omitempty"`
	Reset             bool                              `json:"reset,omitempty"`
	Seed              int64                             `json:"seed,omitempty"`
	AutoCRUD          *aiAutoCRUD                       `json:"auto_crud,omitempty"`
}

type aiApplyRule struct {
	Name                 string                      `json:"name"`
	Enabled              *bool                       `json:"enabled,omitempty"`
	Priority             int                         `json:"priority,omitempty"`
	Mode                 string                      `json:"mode,omitempty"`
	Method               string                      `json:"method,omitempty"`
	Path                 string                      `json:"path,omitempty"`
	Query                []store.Field               `json:"query,omitempty"`
	Headers              []store.Field               `json:"headers,omitempty"`
	Persist              *bool                       `json:"persist,omitempty"`
	CacheEnabled         *bool                       `json:"cache_enabled,omitempty"`
	CacheTTL             int                         `json:"cache_ttl,omitempty"`
	Status               int                         `json:"status,omitempty"`
	ContentType          string                      `json:"content_type,omitempty"`
	RespHeaders          map[string]string           `json:"resp_headers,omitempty"`
	DelayMs              int                         `json:"delay_ms,omitempty"`
	Body                 string                      `json:"body,omitempty"`
	Template             json.RawMessage             `json:"template,omitempty"`
	Dataset              *store.MockDatasetOp        `json:"dataset,omitempty"`
	ActiveScenario       string                      `json:"active_scenario,omitempty"`
	Scenarios            []store.MockScenario        `json:"scenarios,omitempty"`
	ConditionalScenarios []store.ConditionalScenario `json:"conditional_scenarios,omitempty"`
	Examples             map[string]string           `json:"examples,omitempty"`
	Mock                 *store.RequestSpec          `json:"mock,omitempty"`
	Upstream             *store.RequestSpec          `json:"upstream,omitempty"`
	MockResponse         *store.MockResponse         `json:"mock_response,omitempty"`
	Fallback             *store.FallbackResponse     `json:"fallback,omitempty"`
}

type aiApplyRequest struct {
	Group     *aiApplyGroup    `json:"group,omitempty"`
	GroupSlug string           `json:"group_slug,omitempty"`
	Prune     bool             `json:"prune,omitempty"`
	DryRun    bool             `json:"dry_run,omitempty"`
	Datasets  []aiApplyDataset `json:"datasets,omitempty"`
	Rules     []aiApplyRule    `json:"rules,omitempty"`
}

type aiApplyDatasetResult struct {
	Action      string `json:"action"`
	ID          string `json:"id,omitempty"`
	Name        string `json:"name"`
	RecordCount int    `json:"record_count"`
}

type aiApplyRuleResult struct {
	Action    string   `json:"action"`
	ID        string   `json:"id,omitempty"`
	Name      string   `json:"name"`
	Method    string   `json:"method"`
	Path      string   `json:"path"`
	EntryURL  string   `json:"entry_url"`
	SampleURL string   `json:"sample_url"`
	Mode      string   `json:"mode"`
	Persist   bool     `json:"persist"`
	Dataset   string   `json:"dataset,omitempty"`
	Scenarios []string `json:"scenarios,omitempty"`
	Preview   any      `json:"preview,omitempty"`
}

// AIApply 声明式幂等创建/更新分组、有状态数据集与多条模拟规则（供 HTTP 与 MCP 共用）。
func (s *Server) AIApply(raw []byte) (int, map[string]any) {
	var req aiApplyRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return http.StatusBadRequest, map[string]any{"error": "请求体不是有效的 JSON: " + err.Error()}
	}
	slug := strings.TrimSpace(req.GroupSlug)
	groupName := ""
	groupDesc := ""
	cacheDBID := ""
	if req.Group != nil {
		if s := strings.TrimSpace(req.Group.Slug); s != "" {
			slug = s
		}
		groupName = strings.TrimSpace(req.Group.Name)
		groupDesc = strings.TrimSpace(req.Group.Description)
		cacheDBID = strings.TrimSpace(req.Group.CacheDBID)
	}
	if !store.ValidSlug(slug) {
		return http.StatusBadRequest, map[string]any{"error": "group.slug 无效：仅允许小写字母、数字和中划线，长度 1–40"}
	}
	if groupName == "" {
		groupName = slug
	}

	// 校验 datasets 并展开 auto_crud 规则
	allRules := make([]aiApplyRule, 0, len(req.Rules)+len(req.Datasets)*5)
	manualKeys := map[string]bool{}
	for _, r := range req.Rules {
		allRules = append(allRules, r)
		m := strings.ToUpper(strings.TrimSpace(r.Method))
		if m == "" && r.Mock != nil {
			m = strings.ToUpper(strings.TrimSpace(r.Mock.Method))
		}
		if m == "" {
			m = "GET"
		}
		p := strings.TrimSpace(r.Path)
		if p == "" && r.Mock != nil {
			p = strings.TrimSpace(r.Mock.Path)
		}
		if p != "" && !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		manualKeys[m+" "+p] = true
	}

	for i, ds := range req.Datasets {
		name := strings.TrimSpace(ds.Name)
		if !store.ValidSlug(name) {
			return http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("datasets[%d].name %q 无效：仅允许小写字母、数字和中划线", i, ds.Name)}
		}
		if len(bytes.TrimSpace(ds.SeedTemplate)) > 0 {
			if _, err := mockgen.RenderJSON(ds.SeedTemplate, nil, mockgen.Options{Seed: 1}); err != nil {
				return http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("datasets[%d](%s) seed_template 无效: %v", i, name, err)}
			}
		}
		if ds.AutoCRUD != nil {
			base := strings.TrimRight(strings.TrimSpace(ds.AutoCRUD.BasePath), "/")
			if base == "" {
				base = "/api/" + name
			}
			if !strings.HasPrefix(base, "/") {
				base = "/" + base
			}
			idField := strings.TrimSpace(ds.IDField)
			if idField == "" {
				idField = "id"
			}
			itemPath := base + "/${" + idField + "}"
			genDefs := []struct {
				method string
				path   string
				op     string
				status int
				label  string
			}{
				{"GET", base, "list", 200, name + " 列表"},
				{"GET", itemPath, "get", 200, name + " 详情"},
				{"POST", base, "create", 201, name + " 创建"},
				{"PATCH", itemPath, "patch", 200, name + " 更新"},
				{"DELETE", itemPath, "delete", 200, name + " 删除"},
			}
			for _, gd := range genDefs {
				if manualKeys[gd.method+" "+gd.path] {
					continue
				}
				allRules = append(allRules, aiApplyRule{
					Name:     gd.label,
					Method:   gd.method,
					Path:     gd.path,
					Status:   gd.status,
					DelayMs:  ds.AutoCRUD.DelayMs,
					Examples: map[string]string{idField: "1"},
					Dataset: &store.MockDatasetOp{
						Name:         name,
						Op:           gd.op,
						IDParam:      idField,
						Envelope:     ds.AutoCRUD.Envelope,
						DefaultSize:  ds.AutoCRUD.DefaultSize,
						FilterFields: ds.AutoCRUD.FilterFields,
					},
					Scenarios: ds.AutoCRUD.Scenarios,
				})
			}
		}
	}

	if len(allRules) == 0 && len(req.Datasets) == 0 {
		return http.StatusBadRequest, map[string]any{"error": "rules 与 datasets 不能同时为空"}
	}

	// 查找或准备分组
	group, err := s.st.GetGroupBySlug(slug)
	groupCreated := false
	if errors.Is(err, store.ErrNotFound) {
		group = &store.Group{
			Name:        groupName,
			Slug:        slug,
			Description: groupDesc,
			CacheDBID:   cacheDBID,
		}
		groupCreated = true
	} else if err != nil {
		return http.StatusInternalServerError, map[string]any{"error": err.Error()}
	}

	// 逐条构建并预先校验，任何错误都不落库
	prepared := make([]*store.Rule, 0, len(allRules))
	reports := make([]*rule.ValidationReport, 0, len(allRules))
	var valErrs []map[string]any
	for i, item := range allRules {
		ru := buildRuleFromAIItem(item, group, i)
		if err := normalizeRule(ru); err != nil {
			valErrs = append(valErrs, map[string]any{"index": i, "name": item.Name, "errors": []string{err.Error()}})
			continue
		}
		if err := rule.Prepare(ru); err != nil {
			valErrs = append(valErrs, map[string]any{"index": i, "name": item.Name, "errors": []string{err.Error()}})
			continue
		}
		rep := rule.ValidateSpec(ru)
		if !rep.Valid {
			valErrs = append(valErrs, map[string]any{"index": i, "name": ru.Name, "errors": rep.Errors})
			continue
		}
		prepared = append(prepared, ru)
		reports = append(reports, rep)
	}
	if len(valErrs) > 0 {
		return http.StatusBadRequest, map[string]any{
			"error":  fmt.Sprintf("共 %d 条规则校验失败，未写入任何变更", len(valErrs)),
			"failed": valErrs,
		}
	}

	if !req.DryRun && groupCreated {
		if err := s.st.CreateGroup(group); err != nil {
			return http.StatusInternalServerError, map[string]any{"error": "创建分组失败: " + err.Error()}
		}
	}

	// 落库数据集
	dsResults := make([]aiApplyDatasetResult, 0, len(req.Datasets))
	for _, dReq := range req.Datasets {
		name := strings.TrimSpace(dReq.Name)
		exDS, err := s.st.GetDatasetByName(group.ID, name)
		exists := err == nil && !groupCreated
		if !exists && err != nil && !errors.Is(err, store.ErrNotFound) {
			return http.StatusInternalServerError, map[string]any{"error": err.Error()}
		}
		if exists {
			action := "updated"
			recCount := exDS.RecordCount
			if req.DryRun {
				action = "would_update"
			} else {
				exDS.IDField = strings.TrimSpace(dReq.IDField)
				if len(bytes.TrimSpace(dReq.SeedTemplate)) > 0 {
					exDS.SeedTemplate = dReq.SeedTemplate
				}
				exDS.UniqueFields = dReq.UniqueFields
				exDS.RequiredFields = dReq.RequiredFields
				exDS.SearchFields = dReq.SearchFields
				exDS.FieldRules = dReq.FieldRules
				exDS.UniqueConstraints = dReq.UniqueConstraints
				exDS.PatchFields = dReq.PatchFields
				exDS.Conventions = dReq.Conventions
				exDS.DerivedFields = dReq.DerivedFields
				if err := s.st.UpdateDataset(exDS); err != nil {
					return http.StatusInternalServerError, map[string]any{"error": "更新数据集失败: " + err.Error()}
				}
				if dReq.Reset {
					n, err := dataset.Seed(s.st, exDS, dReq.Seed)
					if err != nil {
						return http.StatusBadRequest, map[string]any{"error": "重置数据集失败: " + err.Error()}
					}
					recCount = n
				}
			}
			dsResults = append(dsResults, aiApplyDatasetResult{Action: action, ID: exDS.ID, Name: name, RecordCount: recCount})
		} else {
			action := "created"
			recCount := 0
			ds := &store.Dataset{
				GroupID:           group.ID,
				Name:              name,
				IDField:           strings.TrimSpace(dReq.IDField),
				SeedTemplate:      dReq.SeedTemplate,
				UniqueFields:      dReq.UniqueFields,
				RequiredFields:    dReq.RequiredFields,
				SearchFields:      dReq.SearchFields,
				FieldRules:        dReq.FieldRules,
				UniqueConstraints: dReq.UniqueConstraints,
				PatchFields:       dReq.PatchFields,
				Conventions:       dReq.Conventions,
				DerivedFields:     dReq.DerivedFields,
			}
			if req.DryRun {
				action = "would_create"
			} else {
				if err := s.st.CreateDataset(ds); err != nil {
					return http.StatusInternalServerError, map[string]any{"error": "创建数据集失败: " + err.Error()}
				}
				n, err := dataset.Seed(s.st, ds, dReq.Seed)
				if err != nil {
					_ = s.st.DeleteDataset(ds.ID)
					return http.StatusBadRequest, map[string]any{"error": "初始化数据集失败: " + err.Error()}
				}
				recCount = n
			}
			dsResults = append(dsResults, aiApplyDatasetResult{Action: action, ID: ds.ID, Name: name, RecordCount: recCount})
		}
	}

	// 查出同分组已有规则，按 method + local_path 建立自然键索引
	existingAll, err := s.st.ListRules()
	if err != nil {
		return http.StatusInternalServerError, map[string]any{"error": err.Error()}
	}
	existingByKey := map[string]store.Rule{}
	groupExisting := []store.Rule{}
	if !groupCreated {
		for _, er := range existingAll {
			if er.GroupID != group.ID {
				continue
			}
			groupExisting = append(groupExisting, er)
			if er.Builtin {
				continue
			}
			existingByKey[aiRuleNaturalKey(&er)] = er
		}
	}

	createdCount, updatedCount, deletedCount := 0, 0, 0
	keptIDs := map[string]bool{}
	results := make([]aiApplyRuleResult, 0, len(prepared))

	for i, ru := range prepared {
		ru.GroupID = group.ID
		ru.GroupSlug = group.Slug
		ru.GroupName = group.Name
		ru.Builtin = false

		natKey := aiRuleNaturalKey(ru)
		ex, exists := existingByKey[natKey]
		action := "created"
		if exists {
			ru.ID = ex.ID
			ru.CreatedAt = ex.CreatedAt
			action = "updated"
			if req.DryRun {
				action = "would_update"
			} else {
				if err := s.st.UpdateRule(ru); err != nil {
					return http.StatusInternalServerError, map[string]any{"error": fmt.Sprintf("更新规则 %q 失败: %v", ru.Name, err)}
				}
			}
			updatedCount++
			keptIDs[ru.ID] = true
		} else {
			if req.DryRun {
				action = "would_create"
			} else {
				if err := s.st.CreateRule(ru); err != nil {
					return http.StatusInternalServerError, map[string]any{"error": fmt.Sprintf("创建规则 %q 失败: %v", ru.Name, err)}
				}
			}
			createdCount++
			keptIDs[ru.ID] = true
		}

		var preview any
		var scIDs []string
		dsLabel := ""
		if ru.Mode == store.ModeMock && ru.MockResp != nil {
			for _, sc := range ru.MockResp.Scenarios {
				scIDs = append(scIDs, sc.ID)
			}
			if ru.MockResp.Dataset != nil {
				dsLabel = ru.MockResp.Dataset.Name + ":" + ru.MockResp.Dataset.Op
			} else {
				sc, _ := ru.MockResp.ResolveScenario()
				if len(bytes.TrimSpace(sc.Template)) > 0 {
					if b, err := mockgen.RenderJSON(sc.Template, ru.Examples, mockgen.Options{Seed: 1}); err == nil {
						if len(b) <= 4096 {
							var parsed any
							if json.Unmarshal(b, &parsed) == nil {
								preview = parsed
							}
						} else {
							preview = string(b[:4096]) + "...(truncated)"
						}
					}
				}
			}
		}

		sampleURL := ru.EffectivePath()
		if reports[i].Sample != nil && reports[i].Sample.URL != "" {
			sampleURL = reports[i].Sample.URL
		}
		results = append(results, aiApplyRuleResult{
			Action:    action,
			ID:        ru.ID,
			Name:      ru.Name,
			Method:    ru.Mock.Method,
			Path:      ru.Mock.Path,
			EntryURL:  ru.EffectivePath(),
			SampleURL: sampleURL,
			Mode:      ru.Mode,
			Persist:   ru.CacheEnabled,
			Dataset:   dsLabel,
			Scenarios: scIDs,
			Preview:   preview,
		})
	}

	if req.Prune && !groupCreated {
		for _, er := range groupExisting {
			if er.Builtin || keptIDs[er.ID] {
				continue
			}
			if !req.DryRun {
				_ = s.st.DeleteRule(er.ID)
			}
			deletedCount++
		}
	}

	return http.StatusOK, map[string]any{
		"dry_run":       req.DryRun,
		"group":         group,
		"group_created": groupCreated,
		"datasets":      dsResults,
		"summary": map[string]int{
			"created":  createdCount,
			"updated":  updatedCount,
			"deleted":  deletedCount,
			"datasets": len(dsResults),
		},
		"rules": results,
	}
}

func (s *Server) aiApply(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		httpError(w, http.StatusBadRequest, "读取请求体失败: "+err.Error())
		return
	}
	code, resp := s.AIApply(raw)
	writeJSON(w, code, resp)
}

func buildRuleFromAIItem(item aiApplyRule, group *store.Group, idx int) *store.Rule {
	mode := strings.TrimSpace(item.Mode)
	if mode == "" {
		if item.Upstream != nil && item.MockResponse == nil && item.Dataset == nil && len(bytes.TrimSpace(item.Template)) == 0 && item.Body == "" {
			mode = store.ModeNormal
		} else {
			mode = store.ModeMock
		}
	}
	mode = store.NormalizeMode(mode)

	enabled := true
	if item.Enabled != nil {
		enabled = *item.Enabled
	}
	persist := false
	if item.Persist != nil {
		persist = *item.Persist
	} else if item.CacheEnabled != nil {
		persist = *item.CacheEnabled
	} else if mode != store.ModeMock {
		persist = true
	}

	mockSpec := item.Mock
	if mockSpec == nil {
		m := strings.ToUpper(strings.TrimSpace(item.Method))
		if m == "" {
			m = "GET"
		}
		p := strings.TrimSpace(item.Path)
		if p == "" {
			p = "/"
		}
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		mockSpec = &store.RequestSpec{
			Method:  m,
			Path:    p,
			Query:   item.Query,
			Headers: item.Headers,
			Body:    &store.BodySpec{Mode: "none"},
		}
	}

	name := strings.TrimSpace(item.Name)
	if name == "" {
		name = fmt.Sprintf("%s %s", mockSpec.Method, mockSpec.Path)
	}

	var mr *store.MockResponse
	if mode == store.ModeMock {
		if item.MockResponse != nil {
			cp := *item.MockResponse
			mr = &cp
		} else {
			mr = &store.MockResponse{
				Status:               item.Status,
				ContentType:          item.ContentType,
				Headers:              item.RespHeaders,
				DelayMs:              item.DelayMs,
				Body:                 item.Body,
				Template:             item.Template,
				Dataset:              item.Dataset,
				ActiveScenario:       item.ActiveScenario,
				Scenarios:            item.Scenarios,
				ConditionalScenarios: item.ConditionalScenarios,
			}
		}
	}

	return &store.Rule{
		Name:         name,
		Enabled:      enabled,
		Priority:     item.Priority,
		SpecVersion:  2,
		GroupID:      group.ID,
		GroupSlug:    group.Slug,
		GroupName:    group.Name,
		Mode:         mode,
		CacheEnabled: persist,
		CacheTTL:     item.CacheTTL,
		Mock:         mockSpec,
		Upstream:     item.Upstream,
		MockResp:     mr,
		Fallback:     item.Fallback,
		Examples:     item.Examples,
	}
}

func aiRuleNaturalKey(r *store.Rule) string {
	method := "GET"
	if r.Mock != nil && r.Mock.Method != "" {
		method = strings.ToUpper(r.Mock.Method)
	} else if len(r.Methods) > 0 {
		method = strings.ToUpper(r.Methods[0])
	}
	return method + " " + r.RulePath()
}
