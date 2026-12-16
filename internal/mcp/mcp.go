// Package mcp 实现轻量级 Model Context Protocol (MCP) Server（JSON-RPC 2.0）。
// 同时支持：
//  1. Streamable HTTP：挂载到 /admin/mcp（POST 发送 JSON-RPC 请求，GET 返回服务信息）
//  2. stdio 模式：通过 `mock_server -mcp` 启动，供 Claude Code / Cursor / Codex 等直接挂载
package mcp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"mock_server/internal/dataset"
	"mock_server/internal/store"
)

const (
	ProtocolVersion = "2024-11-05"
	ServerName      = "mock-server"
	ServerVersion   = "2.0.0"
)

// AIBackend 复用 internal/admin 中的声明式 Schema / Preview / Apply 能力，避免逻辑重复。
type AIBackend interface {
	AISchemaMap() map[string]any
	AIPreview(raw []byte) (int, map[string]any, error)
	AIApply(raw []byte) (int, map[string]any)
}

type Server struct {
	st *store.Store
	ai AIBackend
}

func New(st *store.Store, ai AIBackend) *Server {
	return &Server{st: st, ai: ai}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func toolDefinitions() []toolDef {
	return []toolDef{
		{
			Name:        "mock_get_schema",
			Description: "获取 Mock Server 的模板语法、全部内置占位符、有状态 CRUD 数据集规范与 apply 示例",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "mock_apply",
			Description: "声明式幂等创建/更新分组、有状态 CRUD 数据集（必须传 datasets 并为数据集配 auto_crud 才能一键生成分页/过滤/排序/增删改查接口；规则里也可直接写 dataset）与多条模拟规则。只写静态 template 不会产生有状态数据。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"group":      map[string]any{"type": "object", "description": "分组定义 {slug, name, description}"},
					"group_slug": map[string]any{"type": "string", "description": "已有分组的 slug（与 group 二选一）"},
					"datasets":   map[string]any{"type": "array", "description": "有状态数据集定义列表（支持 seed_template、unique_fields、required_fields、auto_crud）"},
					"rules":      map[string]any{"type": "array", "description": "模拟规则列表（method、path、template/dataset、persist、scenarios 等）"},
					"dry_run":    map[string]any{"type": "boolean", "description": "为 true 时只校验与预览变更，不落库"},
					"prune":      map[string]any{"type": "boolean", "description": "为 true 时删除同分组下本次未声明的非内置规则"},
				},
			},
		},
		{
			Name:        "mock_preview",
			Description: "实时渲染一段 Mock.js 风格模板或已有模拟规则，用于自检响应结构",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"rule_id":      map[string]any{"type": "string", "description": "已有模拟规则 ID（可选）"},
					"scenario":     map[string]any{"type": "string", "description": "指定场景 ID（可选）"},
					"template":     map[string]any{"description": "JSON 模板对象或数组"},
					"body":         map[string]any{"type": "string", "description": "纯文本模板（可选）"},
					"content_type": map[string]any{"type": "string"},
					"vars":         map[string]any{"type": "object", "description": "示例变量键值"},
					"seed":         map[string]any{"type": "integer", "description": "固定随机种子（可选）"},
				},
			},
		},
		{
			Name:        "mock_list_rules",
			Description: "列出分组与模拟规则（可按 group_slug 过滤）",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"group_slug": map[string]any{"type": "string", "description": "按分组 slug 过滤（留空返回全部）"},
				},
			},
		},
		{
			Name:        "mock_switch_scenario",
			Description: "切换指定模拟规则的当前生效场景（如 empty、unauth、err500，传空字符串恢复默认响应）",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"rule_id":    map[string]any{"type": "string", "description": "规则 ID（优先使用）"},
					"group_slug": map[string]any{"type": "string", "description": "不传 rule_id 时按 group_slug + method + path 定位"},
					"method":     map[string]any{"type": "string"},
					"path":       map[string]any{"type": "string"},
					"scenario":   map[string]any{"type": "string", "description": "目标场景 ID；空字符串表示切回默认响应"},
				},
				"required": []string{"scenario"},
			},
		},
		{
			Name:        "mock_dataset_inspect",
			Description: "列出有状态数据集，或查看指定数据集的当前记录",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"dataset_id": map[string]any{"type": "string", "description": "数据集 ID（可选）"},
					"group_slug": map[string]any{"type": "string", "description": "分组 slug（按 name 查找或过滤列表时使用）"},
					"name":       map[string]any{"type": "string", "description": "数据集名称（可选）"},
					"limit":      map[string]any{"type": "integer", "description": "返回记录条数上限，默认 50"},
				},
			},
		},
		{
			Name:        "mock_dataset_reset",
			Description: "将指定有状态数据集一键重置回初始 seed_template 数据",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"dataset_id": map[string]any{"type": "string", "description": "数据集 ID（可选）"},
					"group_slug": map[string]any{"type": "string", "description": "分组 slug（按 name 定位时使用）"},
					"name":       map[string]any{"type": "string", "description": "数据集名称"},
					"seed":       map[string]any{"type": "integer", "description": "随机种子（可选）"},
				},
			},
		},
		{
			Name:        "mock_recent_logs",
			Description: "查看最近的代理/模拟请求日志，便于排查接口路径、状态码与 X-Cache 命中情况",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"limit": map[string]any{"type": "integer", "description": "返回条数，默认 20，最大 100"},
				},
			},
		},
	}
}

// ServeHTTP 提供 Streamable HTTP 模式的 MCP 接入（挂载于 /admin/mcp）。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name":             ServerName,
			"version":          ServerVersion,
			"protocol_version": ProtocolVersion,
			"transport":        "streamable-http",
			"endpoint":         "/admin/mcp",
			"tools_count":      len(toolDefinitions()),
		})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		writeRPC(w, rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "read body failed"}})
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeRPC(w, rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "parse error: " + err.Error()}})
		return
	}
	resp, ok := s.handleRPC(req)
	if !ok {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeRPC(w, resp)
}

// ServeStdio 以行分隔 JSON-RPC 2.0 方式通过标准输入/输出提供 MCP 服务。
func (s *Server) ServeStdio(in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	enc := json.NewEncoder(out)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "parse error: " + err.Error()}})
			continue
		}
		if resp, ok := s.handleRPC(req); ok {
			if err := enc.Encode(resp); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}

func (s *Server) handleRPC(req rpcRequest) (rpcResponse, bool) {
	isNotification := len(req.ID) == 0 || string(req.ID) == "null"
	switch req.Method {
	case "initialize":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": ProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]string{"name": ServerName, "version": ServerVersion},
			},
		}, true
	case "notifications/initialized", "initialized":
		if isNotification {
			return rpcResponse{}, false
		}
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, true
	case "ping":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, true
	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": toolDefinitions()},
		}, true
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "invalid params: " + err.Error()}}, true
		}
		res, isErr := s.callTool(params.Name, params.Arguments)
		text, _ := json.MarshalIndent(res, "", "  ")
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]string{{"type": "text", "text": string(text)}},
				"isError": isErr,
			},
		}, true
	default:
		if isNotification {
			return rpcResponse{}, false
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}, true
	}
}

func (s *Server) callTool(name string, args json.RawMessage) (any, bool) {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	switch name {
	case "mock_get_schema":
		return s.ai.AISchemaMap(), false

	case "mock_apply":
		code, resp := s.ai.AIApply(args)
		return resp, code >= 400

	case "mock_preview":
		code, resp, err := s.ai.AIPreview(args)
		if err != nil {
			return map[string]any{"error": err.Error(), "status": code}, true
		}
		return resp, false

	case "mock_list_rules":
		var p struct {
			GroupSlug string `json:"group_slug"`
		}
		_ = json.Unmarshal(args, &p)
		groups, err := s.st.ListGroups()
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		rules, err := s.st.ListRules()
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		slug := strings.TrimSpace(p.GroupSlug)
		outRules := make([]map[string]any, 0, len(rules))
		for _, r := range rules {
			if slug != "" && r.GroupSlug != slug {
				continue
			}
			method := "GET"
			if r.Mock != nil && r.Mock.Method != "" {
				method = r.Mock.Method
			}
			item := map[string]any{
				"id":            r.ID,
				"name":          r.Name,
				"group_slug":    r.GroupSlug,
				"mode":          r.Mode,
				"enabled":       r.Enabled,
				"method":        method,
				"entry_url":     r.EffectivePath(),
				"cache_enabled": r.CacheEnabled,
			}
			if r.MockResp != nil {
				item["active_scenario"] = r.MockResp.ActiveScenario
				if r.MockResp.Dataset != nil {
					item["dataset"] = r.MockResp.Dataset.Name + ":" + r.MockResp.Dataset.Op
				}
			}
			outRules = append(outRules, item)
		}
		return map[string]any{"groups": groups, "rules": outRules}, false

	case "mock_switch_scenario":
		var p struct {
			RuleID    string `json:"rule_id"`
			GroupSlug string `json:"group_slug"`
			Method    string `json:"method"`
			Path      string `json:"path"`
			Scenario  string `json:"scenario"`
		}
		if err := json.Unmarshal(args, &p); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		var ru *store.Rule
		var err error
		if strings.TrimSpace(p.RuleID) != "" {
			ru, err = s.st.GetRule(strings.TrimSpace(p.RuleID))
		} else {
			rules, lerr := s.st.ListRules()
			if lerr != nil {
				return map[string]any{"error": lerr.Error()}, true
			}
			wantMethod := strings.ToUpper(strings.TrimSpace(p.Method))
			wantPath := strings.TrimSpace(p.Path)
			for i := range rules {
				r := &rules[i]
				if p.GroupSlug != "" && r.GroupSlug != p.GroupSlug {
					continue
				}
				rm := ""
				if r.Mock != nil {
					rm = strings.ToUpper(r.Mock.Method)
				}
				if (wantMethod == "" || rm == wantMethod) && (r.RulePath() == wantPath || r.EffectivePath() == wantPath) {
					ru = r
					break
				}
			}
			if ru == nil {
				err = store.ErrNotFound
			}
		}
		if errors.Is(err, store.ErrNotFound) {
			return map[string]any{"error": "找不到目标规则"}, true
		}
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		if ru.Mode != store.ModeMock || ru.MockResp == nil {
			return map[string]any{"error": "该规则不是模拟模式（mode=mock）"}, true
		}
		target := strings.TrimSpace(p.Scenario)
		if target != "" {
			found := false
			for _, sc := range ru.MockResp.Scenarios {
				if sc.ID == target || sc.Name == target {
					target = sc.ID
					found = true
					break
				}
			}
			if !found {
				return map[string]any{"error": fmt.Sprintf("场景 %q 不存在", target)}, true
			}
		}
		ru.MockResp.ActiveScenario = target
		if err := s.st.UpdateRule(ru); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return map[string]any{
			"rule_id":         ru.ID,
			"name":            ru.Name,
			"entry_url":       ru.EffectivePath(),
			"active_scenario": ru.MockResp.ActiveScenario,
		}, false

	case "mock_dataset_inspect":
		var p struct {
			DatasetID string `json:"dataset_id"`
			GroupSlug string `json:"group_slug"`
			Name      string `json:"name"`
			Limit     int    `json:"limit"`
		}
		_ = json.Unmarshal(args, &p)
		if p.Limit <= 0 || p.Limit > 500 {
			p.Limit = 50
		}
		if strings.TrimSpace(p.DatasetID) == "" && strings.TrimSpace(p.Name) == "" {
			groupID := ""
			if slug := strings.TrimSpace(p.GroupSlug); slug != "" {
				if g, err := s.st.GetGroupBySlug(slug); err == nil {
					groupID = g.ID
				}
			}
			list, err := s.st.ListDatasets(groupID)
			if err != nil {
				return map[string]any{"error": err.Error()}, true
			}
			return map[string]any{"datasets": list}, false
		}
		ds, err := s.findDataset(p.DatasetID, p.GroupSlug, p.Name)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		recs, err := s.st.ListDatasetRecords(ds.ID)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		items := make([]json.RawMessage, 0, min(len(recs), p.Limit))
		for i := 0; i < len(recs) && i < p.Limit; i++ {
			items = append(items, recs[i].Data)
		}
		return map[string]any{"dataset": ds, "total": len(recs), "records": items}, false

	case "mock_dataset_reset":
		var p struct {
			DatasetID string `json:"dataset_id"`
			GroupSlug string `json:"group_slug"`
			Name      string `json:"name"`
			Seed      int64  `json:"seed"`
		}
		if err := json.Unmarshal(args, &p); err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		ds, err := s.findDataset(p.DatasetID, p.GroupSlug, p.Name)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		n, err := dataset.Seed(s.st, ds, p.Seed)
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return map[string]any{"reset": true, "dataset_id": ds.ID, "name": ds.Name, "record_count": n}, false

	case "mock_recent_logs":
		var p struct {
			Limit int `json:"limit"`
		}
		_ = json.Unmarshal(args, &p)
		if p.Limit <= 0 || p.Limit > 100 {
			p.Limit = 20
		}
		logs, total, _, err := s.st.ListLogs(p.Limit, 0, store.LogFilter{})
		if err != nil {
			return map[string]any{"error": err.Error()}, true
		}
		return map[string]any{"total": total, "logs": logs}, false

	default:
		return map[string]any{"error": "unknown tool: " + name}, true
	}
}

func (s *Server) findDataset(id, groupSlug, name string) (*store.Dataset, error) {
	if strings.TrimSpace(id) != "" {
		ds, err := s.st.GetDataset(strings.TrimSpace(id))
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("数据集 %q 不存在", id)
		}
		return ds, err
	}
	groupID := ""
	if strings.TrimSpace(groupSlug) != "" {
		g, err := s.st.GetGroupBySlug(strings.TrimSpace(groupSlug))
		if err != nil {
			return nil, fmt.Errorf("分组 %q 不存在", groupSlug)
		}
		groupID = g.ID
	}
	ds, err := s.st.GetDatasetByName(groupID, strings.TrimSpace(name))
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("数据集 %q 不存在", name)
	}
	return ds, err
}

func writeRPC(w http.ResponseWriter, resp rpcResponse) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(resp)
}
