package store

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// 数据库角色：系统库存分组/规则/日志/设置，缓存库只存缓存条目与副本。
const (
	DBKindSystem = "system"
	DBKindCache  = "cache"
)

// SQLiteDB 是一个已登记的 SQLite 文件（path 为绝对路径，可位于任意磁盘）。
type SQLiteDB struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	Kind       string `json:"kind"` // system / cache
	IsDefault  bool   `json:"is_default"`
	GroupCount int64  `json:"group_count"`
	EntryCount int64  `json:"entry_count"`
	TotalBytes int64  `json:"total_bytes"`
	CreatedAt  string `json:"created_at"`
}

// Group 规则分组；所有规则入口统一为 /redirect/{slug}/{规则路径}。
// CacheDBID 为该组绑定的缓存库；空表示使用默认缓存库。
type Group struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	Description string `json:"description,omitempty"`
	CacheDBID   string `json:"cache_db_id"`
	RuleCount   int64  `json:"rule_count"`
	CacheDBName string `json:"cache_db_name,omitempty"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// PathPrefix 返回该分组对应的入口前缀。
func (g *Group) PathPrefix() string {
	if g == nil || g.Slug == "" {
		return ""
	}
	return "/redirect/" + g.Slug
}

// FallbackResponse 上游失败或拦截模式无缓存时返回的默认响应。
type FallbackResponse struct {
	Enabled     bool              `json:"enabled"`
	Status      int               `json:"status"`
	ContentType string            `json:"content_type,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Body        string            `json:"body,omitempty"`
	SourceHash  string            `json:"source_hash,omitempty"`
	SourceNote  string            `json:"source_note,omitempty"`
}

// KeyPart 描述缓存 Key 的一个组成来源。
// Source 取值：method / target_url / path / path_var / query / header / body / body_json
type KeyPart struct {
	Source   string `json:"source"`
	Name     string `json:"name,omitempty"`
	Required bool   `json:"required,omitempty"` // 值缺失时绕过缓存（直接转发，不读写缓存）
}

// Field 一条 Query / Header / Form 字段定义。
// 在本服务侧，Value 是匹配模板；在上游侧，Value 是构造模板。
type Field struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Match    string `json:"match,omitempty"`    // exact / exists（仅本服务侧）
	Optional bool   `json:"optional,omitempty"` // 缺失时是否仍允许匹配
}

// BodyCapture 从 JSON Body 的指定点路径取值（兼容旧规则，也可作为高级用法）。
type BodyCapture struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Optional bool   `json:"optional,omitempty"`
}

// BodySpec 请求体定义。
// 本服务侧 Mode：none / json / text / form
// 上游侧 Mode：none / passthrough / json / text / form
type BodySpec struct {
	Mode     string        `json:"mode"`
	Template string        `json:"template,omitempty"`
	Fields   []Field       `json:"fields,omitempty"`
	Captures []BodyCapture `json:"captures,omitempty"`
	Strict   bool          `json:"strict,omitempty"` // JSON 是否拒绝模板之外的字段
}

// RequestSpec 一份完整请求定义。
// 本服务侧使用 Method/Path/Query/Headers/Body/StrictQuery；
// 上游侧使用 Method/BaseURL/Path/Query/Headers/Body/PassQuery/QueryOverride/HeaderMode。
type RequestSpec struct {
	Method  string    `json:"method"`
	BaseURL string    `json:"base_url,omitempty"` // 仅上游，例如 http://127.0.0.1:3000
	Path    string    `json:"path"`
	Query   []Field   `json:"query,omitempty"`
	Headers []Field   `json:"headers,omitempty"`
	Body    *BodySpec `json:"body,omitempty"`

	// 本服务侧
	StrictQuery bool `json:"strict_query,omitempty"` // 拒绝规则未声明的 Query

	// 上游侧
	PassQuery     bool   `json:"pass_query,omitempty"`     // 透传未声明的 Query
	QueryOverride bool   `json:"query_override,omitempty"` // 请求 Query 覆盖规则 Query（兼容旧 merge）
	HeaderMode    string `json:"header_mode,omitempty"`    // all / defined；空 = all
}

// 规则运行模式。
const (
	ModeNormal      = "normal"      // 正常：缓存优先，未命中回源
	ModePassthrough = "passthrough" // 透传：始终回源，并覆盖记录最后一次响应
	ModeIntercept   = "intercept"   // 拦截：只读缓存，未命中返回默认响应
	ModeMock        = "mock"        // 模拟：无需上游，按模板/场景本地生成响应（可配合缓存落盘）
)

// MockScenario 纯模拟模式下的命名响应场景（如正常、空列表、401 未登录、500 报错）。
type MockScenario struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Status      int               `json:"status"`
	ContentType string            `json:"content_type,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	DelayMs     int               `json:"delay_ms,omitempty"`
	Body        string            `json:"body,omitempty"`
	Template    json.RawMessage   `json:"template,omitempty"`
}

// MockDatasetOp 将纯模拟规则绑定到有状态数据集的 CRUD 操作。
type MockDatasetOp struct {
	Name         string         `json:"name"`                    // 数据集名称（同分组内唯一）
	Op           string         `json:"op"`                      // list | get | create | update | patch | patch_all | delete | batch_delete
	IDParam      string         `json:"id_param,omitempty"`      // 路径/Query 中的主键变量名，默认 id
	PageParam    string         `json:"page_param,omitempty"`    // 页码 Query 名，默认 page
	SizeParam    string         `json:"size_param,omitempty"`    // 页大小 Query 名，默认 pageSize（兼容 page_size/limit/per_page）
	SearchParam  string         `json:"search_param,omitempty"`  // 搜索词 Query 名，默认 search（兼容 q/keyword）
	SortParam    string         `json:"sort_param,omitempty"`    // 排序 Query 名，默认 sort（兼容 sortBy/orderBy）
	FilterFields []string       `json:"filter_fields,omitempty"` // 允许过滤的字段白名单；留空则允许所有非保留 Query 参数
	Envelope     string         `json:"envelope,omitempty"`      // data（默认）| code | raw
	DefaultSize  int            `json:"default_size,omitempty"`  // 默认每页条数，默认 10
	Preset       map[string]any `json:"preset,omitempty"`        // 无 Body 的 create/update/patch/patch_all 预置 Body
}

// ScenarioCondition 描述无状态条件场景的触发条件。
// Source 为 query（默认）或 header；Op 为 missing / present / invalid；
// Format 仅用于 invalid：int（默认）/ number / date / regex（配合 Pattern）。
type ScenarioCondition struct {
	Source  string `json:"source,omitempty"`
	Name    string `json:"name"`
	Op      string `json:"op"`
	Format  string `json:"format,omitempty"`
	Pattern string `json:"pattern,omitempty"`
}

// ConditionalScenario 将一个条件绑定到已有场景（按 ID 或名称）。
type ConditionalScenario struct {
	Scenario string            `json:"scenario"`
	When     ScenarioCondition `json:"when"`
}

// MockResponse 纯模拟模式（mode=mock）的响应定义。
// ActiveScenario 为空时使用顶层默认字段（或 Dataset CRUD）；非空时优先匹配 Scenarios 中对应 ID 或名称的场景。
// ConditionalScenarios 在未手动指定 active_scenario 时按顺序匹配，命中后切换到对应命名场景。
type MockResponse struct {
	Status               int                   `json:"status"`
	ContentType          string                `json:"content_type,omitempty"`
	Headers              map[string]string     `json:"headers,omitempty"`
	DelayMs              int                   `json:"delay_ms,omitempty"`
	Body                 string                `json:"body,omitempty"`
	Template             json.RawMessage       `json:"template,omitempty"`
	Dataset              *MockDatasetOp        `json:"dataset,omitempty"`
	ActiveScenario       string                `json:"active_scenario,omitempty"`
	Scenarios            []MockScenario        `json:"scenarios,omitempty"`
	ConditionalScenarios []ConditionalScenario `json:"conditional_scenarios,omitempty"`
}

// DatasetFieldRule 声明式字段校验规则。
type DatasetFieldRule struct {
	Email   bool     `json:"email,omitempty"`
	Pattern string   `json:"pattern,omitempty"`
	Enum    []any    `json:"enum,omitempty"`
	Min     *float64 `json:"min,omitempty"`
	Max     *float64 `json:"max,omitempty"`
	Len     *int     `json:"len,omitempty"`
	Int     bool     `json:"int,omitempty"`
	Date    bool     `json:"date,omitempty"`
}

// DerivedCondition 派生字段规则的匹配条件：When 不填时总是匹配。
type DerivedCondition struct {
	Field     string `json:"field,omitempty"`
	Equals    any    `json:"equals,omitempty"`
	NotEquals any    `json:"not_equals,omitempty"`
}

// DerivedAction 派生字段动作：Set 写入（值支持 @占位符与 ${字段}），Clear 删除字段。
type DerivedAction struct {
	Set   map[string]any `json:"set,omitempty"`
	Clear []string       `json:"clear,omitempty"`
}

// DatasetDerivedRule 条件派生字段规则，例如 status=paid 时写入 paidAt 并清除 cancelledAt。
type DatasetDerivedRule struct {
	When  *DerivedCondition `json:"when,omitempty"`
	Set   map[string]any    `json:"set,omitempty"`
	Clear []string          `json:"clear,omitempty"`
	Else  *DerivedAction    `json:"else,omitempty"`
}

// DatasetConventions 数据集行为约定（全部可选，不配置时保持原有默认行为）。
type DatasetConventions struct {
	PageSizeOptions []int          `json:"page_size_options,omitempty"`
	SnapPageSize    bool           `json:"snap_page_size,omitempty"`
	ClampPage       bool           `json:"clamp_page,omitempty"`
	DeleteStatus    int            `json:"delete_status,omitempty"`
	ErrorCodeStyle  string         `json:"error_code_style,omitempty"` // upper（默认）| lower
	ConflictStatus  int            `json:"conflict_status,omitempty"`  // 默认 409
	IDPrefix        string         `json:"id_prefix,omitempty"`
	IDStart         int64          `json:"id_start,omitempty"`
	IDType          string         `json:"id_type,omitempty"` // int（默认）| string
	CreateDefaults  map[string]any `json:"create_defaults,omitempty"`
	InsertAtFront   bool           `json:"insert_at_front,omitempty"`
	DailySeed       bool           `json:"daily_seed,omitempty"`
}

// Dataset 有状态模拟数据集（存储在 SQLite，支持 CRUD、分页、过滤、排序与一键重置）。
type Dataset struct {
	ID                string                      `json:"id"`
	GroupID           string                      `json:"group_id,omitempty"`
	GroupSlug         string                      `json:"group_slug,omitempty"`
	Name              string                      `json:"name"`
	IDField           string                      `json:"id_field"`
	SeedTemplate      json.RawMessage             `json:"seed_template,omitempty"`
	UniqueFields      []string                    `json:"unique_fields,omitempty"`
	RequiredFields    []string                    `json:"required_fields,omitempty"`
	SearchFields      []string                    `json:"search_fields,omitempty"`
	FieldRules        map[string]DatasetFieldRule `json:"field_rules,omitempty"`
	UniqueConstraints [][]string                  `json:"unique_constraints,omitempty"`
	PatchFields       []string                    `json:"patch_fields,omitempty"`
	Conventions       *DatasetConventions         `json:"conventions,omitempty"`
	DerivedFields     []DatasetDerivedRule        `json:"derived_fields,omitempty"`
	RecordCount       int                         `json:"record_count"`
	CreatedAt         int64                       `json:"created_at"`
	UpdatedAt         int64                       `json:"updated_at"`
}

// DatasetRecord 数据集中的单条 JSON 记录。
type DatasetRecord struct {
	DatasetID string          `json:"dataset_id,omitempty"`
	RecordID  string          `json:"record_id"`
	Seq       int64           `json:"seq"`
	Data      json.RawMessage `json:"data"`
}

// ResolveScenario 返回当前生效的场景配置及标识（默认场景返回 ""，只看 active_scenario）。
func (m *MockResponse) ResolveScenario() (MockScenario, string) {
	if m == nil {
		return MockScenario{Status: 200, ContentType: "application/json; charset=utf-8", Body: "{}"}, ""
	}
	active := strings.TrimSpace(m.ActiveScenario)
	if active != "" {
		for _, sc := range m.Scenarios {
			if sc.ID == active || sc.Name == active {
				return sc, sc.ID
			}
		}
	}
	return MockScenario{
		Status:      m.Status,
		ContentType: m.ContentType,
		Headers:     m.Headers,
		DelayMs:     m.DelayMs,
		Body:        m.Body,
		Template:    m.Template,
	}, ""
}

// ResolveScenarioFor 结合请求的 Query 与 Header 解析生效场景：
// 1) active_scenario 显式指定时优先；2) 否则按顺序匹配 conditional_scenarios；3) 最后用默认响应。
func (m *MockResponse) ResolveScenarioFor(query url.Values, header http.Header) (MockScenario, string) {
	if m == nil {
		return MockScenario{Status: 200, ContentType: "application/json; charset=utf-8", Body: "{}"}, ""
	}
	active := strings.TrimSpace(m.ActiveScenario)
	if active != "" {
		for _, sc := range m.Scenarios {
			if sc.ID == active || sc.Name == active {
				return sc, sc.ID
			}
		}
	}
	for _, cs := range m.ConditionalScenarios {
		if !MatchScenarioCondition(cs.When, query, header) {
			continue
		}
		target := strings.TrimSpace(cs.Scenario)
		if target == "" {
			continue
		}
		for _, sc := range m.Scenarios {
			if sc.ID == target || sc.Name == target {
				return sc, sc.ID
			}
		}
	}
	return MockScenario{
		Status:      m.Status,
		ContentType: m.ContentType,
		Headers:     m.Headers,
		DelayMs:     m.DelayMs,
		Body:        m.Body,
		Template:    m.Template,
	}, ""
}

// MatchScenarioCondition 判断单个条件是否命中（无条件时返回 false）。
func MatchScenarioCondition(c ScenarioCondition, query url.Values, header http.Header) bool {
	name := strings.TrimSpace(c.Name)
	if name == "" {
		return false
	}
	source := strings.ToLower(strings.TrimSpace(c.Source))
	if source == "" {
		source = "query"
	}
	raw := ""
	switch source {
	case "query":
		if query != nil {
			raw = query.Get(name)
		}
	case "header":
		if header != nil {
			raw = header.Get(name)
		}
	default:
		return false
	}
	rawTrim := strings.TrimSpace(raw)
	op := strings.ToLower(strings.TrimSpace(c.Op))
	switch op {
	case "missing":
		return rawTrim == ""
	case "present":
		return rawTrim != ""
	case "invalid":
		if rawTrim == "" {
			return false
		}
		return !scenarioValueValid(rawTrim, c.Format, c.Pattern)
	default:
		return false
	}
}

func scenarioValueValid(raw, format, pattern string) bool {
	f := strings.ToLower(strings.TrimSpace(format))
	if f == "" {
		f = "int"
	}
	switch f {
	case "int", "integer":
		_, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		return err == nil
	case "number", "float":
		_, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		return err == nil
	case "date":
		for _, layout := range []string{"2006-01-02", time.RFC3339, "2006-01-02 15:04:05"} {
			if _, err := time.Parse(layout, strings.TrimSpace(raw)); err == nil {
				return true
			}
		}
		return false
	case "regex":
		if strings.TrimSpace(pattern) == "" {
			return false
		}
		re, err := regexp.Compile(pattern)
		return err == nil && re.MatchString(raw)
	default:
		return true
	}
}

// WSFrame 回放序列中的一帧。
// Kind 为 text 或 binary；binary 的 Data 是 base64。
type WSFrame struct {
	Kind    string `json:"kind"`
	Data    string `json:"data"`
	DelayMs int    `json:"delay_ms"` // 相对组内上一帧；首帧相对收到入站消息
}

// WSGroup 一条入站消息对应的预设回放序列。
// 服务端不保存跨消息上下文，命中后总是从第一帧开始播。
type WSGroup struct {
	Name      string    `json:"name,omitempty"`
	Match     string    `json:"match"`          // exact / contains / regex / json
	Value     string    `json:"value"`          // 入站消息内容（binary 时为 base64）
	Path      string    `json:"path,omitempty"` // match=json 时的点路径
	Kind      string    `json:"kind,omitempty"` // 入站帧类型 text / binary，空 = text
	Frames    []WSFrame `json:"frames"`
	Close     bool      `json:"close,omitempty"`      // 本组播完关闭连接
	CloseCode int       `json:"close_code,omitempty"` // 关闭码，空 = 1000
}

// WSSpec 规则的 WebSocket 对话组配置。
// Unsolicited 是连接建立后主动推送的帧（例如服务端问候语）。
// Enabled 表示用户明确把规则标记为 WebSocket；没有对话组时仍然保留该标记。
type WSSpec struct {
	Enabled     bool      `json:"enabled,omitempty"`
	Groups      []WSGroup `json:"groups"`
	Unsolicited []WSFrame `json:"unsolicited,omitempty"`
}

// FrameKind 返回规范化后的帧类型。
func FrameKind(kind string) string {
	if strings.EqualFold(strings.TrimSpace(kind), "binary") {
		return "binary"
	}
	return "text"
}

// MaxWSFrameBytes 单帧内容上限（二进制帧按解码后计算）。
const MaxWSFrameBytes = 8 << 20

// Rule 一条缓存代理规则。
type Rule struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Enabled      bool      `json:"enabled"`
	Priority     int       `json:"priority"` // 数字越小越先匹配
	Methods      []string  `json:"methods"`  // 兼容旧字段；新规则为单方法
	LocalPath    string    `json:"local_path"`
	TargetURL    string    `json:"target_url"`
	QueryMode    string    `json:"query_mode"` // 兼容旧字段
	CacheEnabled bool      `json:"cache_enabled"`
	CacheTTL     int       `json:"cache_ttl"`    // 秒；0 = 永不过期
	CacheStatus  []int     `json:"cache_status"` // 仅缓存这些状态码；空 = 全部 2xx
	KeyParts     []KeyPart `json:"key_parts"`    // 空 = 默认 Key
	CreatedAt    string    `json:"created_at"`
	UpdatedAt    string    `json:"updated_at"`

	// 分组与运行模式
	GroupID   string            `json:"group_id"`
	Mode      string            `json:"mode"`                 // normal / passthrough / intercept
	SSEReplay string            `json:"sse_replay,omitempty"` // burst / interval，仅 SSE 缓存回放
	Fallback  *FallbackResponse `json:"fallback,omitempty"`
	GroupName string            `json:"group_name,omitempty"` // 联表得出，不落库
	GroupSlug string            `json:"group_slug,omitempty"` // 联表得出，不落库

	// 新规则模型
	SpecVersion    int               `json:"spec_version"`
	Mock           *RequestSpec      `json:"mock,omitempty"`
	Upstream       *RequestSpec      `json:"upstream,omitempty"`
	Examples       map[string]string `json:"examples,omitempty"`
	AllowMatchOnly bool              `json:"allow_match_only,omitempty"`

	// 内置测试样例：由服务启动时写入，不允许删除
	Builtin bool `json:"builtin,omitempty"`

	// WebSocket 对话组（可选）
	WS *WSSpec `json:"ws,omitempty"`

	// 纯模拟模式响应配置（mode=mock 使用）
	MockResp *MockResponse `json:"mock_response,omitempty"`

	// 仅响应使用，不落库
	Legacy      bool   `json:"legacy,omitempty"`
	SpecWarning string `json:"spec_warning,omitempty"`

	// 仅响应使用：由 ListRules 校验后填充，不落库
	Valid              bool   `json:"valid"`
	ValidationSummary  string `json:"validation_summary,omitempty"`
	ValidationErrors   int    `json:"validation_errors"`
	ValidationWarnings int    `json:"validation_warnings"`
	VarCount           int    `json:"var_count"`

	// 由 ListRules 联表统计得出
	EntryCount int64 `json:"entry_count"`
	TotalSize  int64 `json:"total_size"`
}

// RulePath 返回规则自身的匹配路径（不含分组前缀）。
func (r *Rule) RulePath() string {
	if r == nil {
		return "/"
	}
	if r.Mock != nil && r.Mock.Path != "" {
		return r.Mock.Path
	}
	if r.LocalPath != "" {
		return r.LocalPath
	}
	return "/"
}

// EffectivePath 返回客户端实际请求的入口路径：/redirect/{分组标识}{规则路径}。
func (r *Rule) EffectivePath() string {
	p := r.RulePath()
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if r == nil || r.GroupSlug == "" {
		return p
	}
	prefix := "/redirect/" + r.GroupSlug
	if p == "/" {
		return prefix + "/"
	}
	return prefix + p
}

// NormalizeMode 返回合法的运行模式，空值视为 normal。
func NormalizeMode(m string) string {
	m = strings.ToLower(strings.TrimSpace(m))
	switch m {
	case ModePassthrough, ModeIntercept, ModeMock:
		return m
	default:
		return ModeNormal
	}
}

// NormalizeSSEReplay 返回合法的 SSE 回放方式，空值视为 burst。
func NormalizeSSEReplay(v string) string {
	if strings.EqualFold(strings.TrimSpace(v), "interval") {
		return "interval"
	}
	return "burst"
}

// RuntimeConfig 前端可改的运行配置（存系统库 settings，改后即时生效）。
type RuntimeConfig struct {
	Addr               string `json:"addr"`
	MaxBodyMB          int64  `json:"max_body_mb"`
	UpstreamTimeoutSec int    `json:"upstream_timeout_sec"`
	AdminTokenSet      bool   `json:"admin_token_set"`
}

// MigrationState 一次整组缓存迁移的持久化意图与阶段（存系统库 settings）。
// Phase：copy（复制中）/ verify（校验中）/ switch（已校验、正在改绑）/ cleanup（已改绑、清理源库）。
type MigrationState struct {
	GroupID    string   `json:"group_id"`
	SourceDBID string   `json:"source_db_id"`
	TargetDBID string   `json:"target_db_id"`
	Phase      string   `json:"phase"`
	RuleIDs    []string `json:"rule_ids,omitempty"`
	Entries    int64    `json:"entries"`
	Bytes      int64    `json:"bytes"`
	StartedAt  string   `json:"started_at"`
	UpdatedAt  string   `json:"updated_at"`
}

// DefaultCacheImpact 切换默认缓存库会影响的历史空绑定分组与条目。
type DefaultCacheImpact struct {
	TargetDBID string `json:"target_db_id"`
	Groups     int64  `json:"groups"`
	Entries    int64  `json:"entries"`
	Bytes      int64  `json:"bytes"`
}

// CacheEntry 缓存条目（列表视图）。
type CacheEntry struct {
	KeyHash     string            `json:"key_hash"`
	RuleID      string            `json:"rule_id"`
	RuleName    string            `json:"rule_name"`
	Method      string            `json:"method"`
	KeyDisplay  string            `json:"key_display"`
	TargetURL   string            `json:"target_url"`
	Status      int               `json:"status"`
	ContentType string            `json:"content_type"`
	BodySize    int               `json:"body_size"`
	ReqBodySize int               `json:"req_body_size"`
	CreatedAt   string            `json:"created_at"`
	ExpiresAt   string            `json:"expires_at"`
	Hits        int64             `json:"hits"`
	Vars        map[string]string `json:"vars,omitempty"`
	Priority    int64             `json:"priority"`
	// StorageBytes 条目响应体占用：源本 + 全部副本（不含 Key / Headers / 请求体）。
	StorageBytes int64 `json:"storage_bytes"`

	// 列表视图：副本统计与当前生效版本（非空表示回放使用副本）。
	VariantCount      int64  `json:"variant_count"`
	ActiveVariantID   string `json:"active_variant_id,omitempty"`
	ActiveVariantName string `json:"active_variant_name,omitempty"`
}

// FullEntry 缓存条目完整数据（供代理回放与管理端详情）。
type FullEntry struct {
	CacheEntry
	RespHeaders map[string][]string
	ReqHeaders  map[string][]string
	Body        []byte
	ReqBody     []byte
	SSEDelays   []int64 // SSE 事件间隔（毫秒），仅流式响应
	// VariantID/Name 非空表示本次回放使用副本而非源本。
	VariantID   string `json:"variant_id,omitempty"`
	VariantName string `json:"variant_name,omitempty"`
}

// EntryVariant 缓存响应的一个副本（版本）。
type EntryVariant struct {
	ID          string              `json:"id"`
	KeyHash     string              `json:"key_hash"`
	Name        string              `json:"name"`
	Status      int                 `json:"status"`
	ContentType string              `json:"content_type"`
	RespHeaders map[string][]string `json:"resp_headers,omitempty"`
	Body        []byte              `json:"-"`
	BodySize    int                 `json:"body_size"`
	SSEDelays   []int64             `json:"sse_delays,omitempty"`
	Priority    int64               `json:"priority"`
	CreatedAt   string              `json:"created_at"`
	UpdatedAt   string              `json:"updated_at"`
}

// LogEntry 请求日志。
type LogEntry struct {
	ID         int64             `json:"id"`
	Ts         string            `json:"ts"`
	Method     string            `json:"method"`
	Path       string            `json:"path"`
	Query      string            `json:"query"`
	RuleID     string            `json:"rule_id"`
	RuleName   string            `json:"rule_name"`
	Cache      string            `json:"cache"` // HIT / MISS / BYPASS / PASS
	Status     int               `json:"status"`
	DurationMs int64             `json:"duration_ms"`
	Error      string            `json:"error"`
	KeyHash    string            `json:"key_hash,omitempty"`
	Vars       map[string]string `json:"vars,omitempty"`
}

// Stats 总览统计。
type Stats struct {
	Rules       int64   `json:"rules"`
	Groups      int64   `json:"groups"`
	Entries     int64   `json:"entries"`
	TotalBytes  int64   `json:"total_bytes"`
	Hits        int64   `json:"hits"`
	Misses      int64   `json:"misses"`
	Bypass      int64   `json:"bypass"`
	Pass        int64   `json:"pass"`
	Passthrough int64   `json:"passthrough"`
	Fallback    int64   `json:"fallback"`
	Mock        int64   `json:"mock"`
	HitRate     float64 `json:"hit_rate"`
}

// LogFilter 日志列表的筛选条件。
type LogFilter struct {
	Cache  string
	Method string
	Query  string
}

// LogCounts 当前搜索/方法筛选下的聚合计数（缓存状态维度）。
type LogCounts struct {
	All         int64 `json:"all"`
	Hits        int64 `json:"hit"`
	Misses      int64 `json:"miss"`
	Bypass      int64 `json:"bypass"`
	Pass        int64 `json:"pass"`
	Passthrough int64 `json:"passthrough"`
	Fallback    int64 `json:"fallback"`
	Errors      int64 `json:"errors"`
}
