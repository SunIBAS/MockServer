package store

import "strings"

// Group 规则分组；所有规则入口统一为 /redirect/{slug}/{规则路径}。
type Group struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	Description string `json:"description,omitempty"`
	RuleCount   int64  `json:"rule_count"`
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
)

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
	case ModePassthrough, ModeIntercept:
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
