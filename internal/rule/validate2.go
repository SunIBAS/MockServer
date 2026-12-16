package rule

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"mock_server/internal/mockgen"
	"mock_server/internal/store"
)

// VariableInfo 变量映射表的一行。
type VariableInfo struct {
	Name    string   `json:"name"`
	Sources []string `json:"sources"`
	Uses    []string `json:"uses"`
	Example string   `json:"example"`
	Status  string   `json:"status"` // ok / warning / error
	Message string   `json:"message,omitempty"`
}

// SampleRequest 可直接发给本服务的示例请求。
type SampleRequest struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
}

// UpstreamPreview 用示例值渲染出的真实上游请求。
type UpstreamPreview struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
}

// ValidationReport 规则校验结果。
type ValidationReport struct {
	Valid     bool             `json:"valid"`
	Errors    []string         `json:"errors,omitempty"`
	Warnings  []string         `json:"warnings,omitempty"`
	Variables []VariableInfo   `json:"variables"`
	Sample    *SampleRequest   `json:"sample,omitempty"`
	Upstream  *UpstreamPreview `json:"upstream,omitempty"`
	Summary   string           `json:"summary"`

	// 兼容旧前端/旧脚本
	Example string   `json:"example,omitempty"`
	Vars    []string `json:"vars,omitempty"`
}

// Prepare 规范化规则（含旧规则转换），供管理端与校验使用。
func Prepare(ru *store.Rule) error {
	ru.Name = strings.TrimSpace(ru.Name)
	ru.LocalPath = strings.TrimSpace(ru.LocalPath)
	ru.TargetURL = strings.TrimSpace(ru.TargetURL)
	ru.QueryMode = strings.ToLower(strings.TrimSpace(ru.QueryMode))
	ru.Mode = store.NormalizeMode(ru.Mode)
	ru.SSEReplay = store.NormalizeSSEReplay(ru.SSEReplay)
	if ru.Fallback != nil {
		if ru.Fallback.Status == 0 {
			ru.Fallback.Status = 200
		}
		if ru.Fallback.Headers == nil {
			ru.Fallback.Headers = map[string]string{}
		}
	}
	if len(ru.Methods) > 0 {
		ms := make([]string, 0, len(ru.Methods))
		for _, m := range ru.Methods {
			m = strings.ToUpper(strings.TrimSpace(m))
			if m != "" {
				ms = append(ms, m)
			}
		}
		ru.Methods = ms
	}
	if ru.KeyParts == nil {
		ru.KeyParts = []store.KeyPart{}
	}
	if ru.CacheStatus == nil {
		ru.CacheStatus = []int{}
	}
	if ru.Examples == nil {
		ru.Examples = map[string]string{}
	}
	ru.WS = normalizeWS(ru.WS)
	ru.MockResp = normalizeMockResp(ru.MockResp, ru.Mode == store.ModeMock)
	return EnsureSpec(ru)
}

func normalizeMockResp(m *store.MockResponse, isMock bool) *store.MockResponse {
	if m == nil {
		if !isMock {
			return nil
		}
		return &store.MockResponse{
			Status:      200,
			ContentType: "application/json; charset=utf-8",
			Headers:     map[string]string{},
			Body:        "{}",
		}
	}
	if m.Status == 0 {
		m.Status = 200
	}
	if m.ContentType == "" {
		m.ContentType = "application/json; charset=utf-8"
	}
	if m.Headers == nil {
		m.Headers = map[string]string{}
	}
	m.ActiveScenario = strings.TrimSpace(m.ActiveScenario)
	for i := range m.ConditionalScenarios {
		cs := &m.ConditionalScenarios[i]
		cs.Scenario = strings.TrimSpace(cs.Scenario)
		cs.When.Source = strings.ToLower(strings.TrimSpace(cs.When.Source))
		if cs.When.Source == "" {
			cs.When.Source = "query"
		}
		cs.When.Name = strings.TrimSpace(cs.When.Name)
		cs.When.Op = strings.ToLower(strings.TrimSpace(cs.When.Op))
		cs.When.Format = strings.ToLower(strings.TrimSpace(cs.When.Format))
		cs.When.Pattern = strings.TrimSpace(cs.When.Pattern)
	}
	for i := range m.Scenarios {
		sc := &m.Scenarios[i]
		sc.ID = strings.TrimSpace(sc.ID)
		sc.Name = strings.TrimSpace(sc.Name)
		if sc.ID == "" {
			if sc.Name != "" {
				sc.ID = sc.Name
			} else {
				sc.ID = fmt.Sprintf("scenario-%d", i+1)
			}
		}
		if sc.Name == "" {
			sc.Name = sc.ID
		}
		if sc.Status == 0 {
			sc.Status = 200
		}
		if sc.ContentType == "" {
			sc.ContentType = "application/json; charset=utf-8"
		}
		if sc.Headers == nil {
			sc.Headers = map[string]string{}
		}
	}
	return m
}

// ValidateRule 校验并规范化规则；有错误时返回第一个错误的汇总。
func ValidateRule(ru *store.Rule) error {
	if err := Prepare(ru); err != nil {
		return err
	}
	report := ValidateSpec(ru)
	if !report.Valid {
		if len(report.Errors) == 0 {
			return fmt.Errorf("规则无效")
		}
		return fmt.Errorf("%s", strings.Join(report.Errors, "；"))
	}
	return nil
}

// ValidateSpec 返回完整校验报告（含变量映射、示例请求、上游预览）。
func ValidateSpec(ru *store.Rule) *ValidationReport {
	r := &ValidationReport{Valid: true, Variables: []VariableInfo{}}
	ru.Mode = store.NormalizeMode(ru.Mode)
	isMock := ru.Mode == store.ModeMock
	if ru.Mock == nil || (!isMock && ru.Upstream == nil) {
		r.addError("规则缺少完整的 mock/upstream 定义")
		r.finish()
		return r
	}
	if ru.Name == "" {
		r.addError("规则名称不能为空")
	}
	mock, up := ru.Mock, ru.Upstream

	// 分组
	if ru.GroupID != "" && !store.ValidSlug(ru.GroupSlug) {
		r.addError("规则关联的分组不存在，请重新选择分组")
	}

	// 运行模式与默认响应
	if ru.Mode == store.ModeIntercept {
		if !ru.CacheEnabled {
			r.addWarning("拦截模式未开启缓存：将始终返回失败默认响应")
		}
		if ru.Fallback == nil || !ru.Fallback.Enabled {
			r.addWarning("拦截模式未配置“失败默认响应”：未命中缓存时将返回 502")
		}
	}
	if isMock {
		validateMockResponse(ru, r)
	}
	validateFallback(ru, r)

	// 方法
	if !validMethodOrAny(mock.Method) {
		r.addError("本服务方法无效: " + mock.Method)
	}
	if mock.Method == "*" {
		r.addWarning("本服务方法为“任意”，建议选择具体方法，以便区分 GET/POST 的 Body 行为")
	}
	if !isMock {
		if strings.Contains(up.Method, ",") {
			r.addError("上游方法只能选择一个（不支持多方法）")
		} else if !validMethodOrAny(up.Method) {
			r.addError("上游方法无效: " + up.Method)
		}
		if up.Method == "*" {
			r.addWarning("上游方法为“任意”，转发时将沿用请求方法")
		}
	}

	// 路径
	mockPattern, err := CompilePathTemplate(mock.Path)
	if err != nil {
		r.addError("本服务路径错误: " + err.Error())
	} else {
		p := strings.TrimSuffix(mock.Path, "/")
		if p == "/admin" || strings.HasPrefix(p, "/admin/") {
			r.addError("本地路径不能以 /admin 开头（该前缀被管理界面保留）")
		}
		if p == "/redirect" || strings.HasPrefix(p, "/redirect/") {
			r.addError("本地路径不要包含 /redirect 前缀，系统会自动加上 /redirect/{分组}")
		}
		if strings.ContainsAny(mock.Path, "?#") {
			r.addError("本服务路径不能包含 ? 或 #，Query 请单独填写")
		}
	}
	if !isMock {
		if _, err := CompilePathTemplate(up.Path); err != nil {
			r.addError("上游路径错误: " + err.Error())
		}
		if strings.Contains(up.Path, "?") {
			r.addError("上游路径不能包含 ?，Query 请单独填写")
		}
		if v := TemplateVars(up.BaseURL); len(v) > 0 {
			r.addError("上游 Base URL 不支持变量，请把变量放到 Path/Query/Header/Body 中")
		}
		u, err := url.Parse(strings.TrimSpace(up.BaseURL))
		if err != nil || u.Scheme == "" || u.Host == "" {
			r.addError("上游 Base URL 必须包含协议与主机，例如 http://192.168.1.10:8080")
		} else {
			if u.Scheme != "http" && u.Scheme != "https" {
				r.addError("上游 Base URL 只支持 http/https")
			}
			if strings.Trim(u.Path, "/") != "" {
				r.addError("上游 Base URL 只填写协议+主机，不要包含路径；路径请填在 Path 中")
			}
			if u.RawQuery != "" || u.Fragment != "" {
				r.addError("上游 Base URL 不能包含 Query 或 #")
			}
		}
	}
	if strings.Contains(mock.Path, "//") {
		r.addError("本服务路径中不允许连续的 //")
	}

	// Query / Header 字段
	validateFields(mock.Query, "query", true, r)
	validateFields(mock.Headers, "header", true, r)
	if !isMock {
		validateFields(up.Query, "query", false, r)
		validateFields(up.Headers, "header", false, r)
	}

	// Body
	validateBody(mock.Body, true, mock.Method, r)
	if !isMock {
		validateBody(up.Body, false, up.Method, r)
		validateMethodBodyHints(mock, up, r)
		if up.Body != nil && up.Body.Mode == "json" && up.Body.Template == "" {
			r.addError("上游 JSON Body 模板为空")
		}
	}
	if mock.Body != nil && len(mock.Body.Captures) > 0 && mock.Body.Mode != "json" {
		r.addError("Body 取值（captures）需要把本服务 Body 模式设为 json")
	}
	if mock.Body != nil && mock.Body.Mode == "json" && mock.Body.Template == "" && len(mock.Body.Captures) == 0 {
		r.addError("本服务 JSON Body 模板为空；如不需要匹配 Body，请把模式设为“无”")
	}

	// 缓存
	if ru.CacheTTL < 0 {
		r.addError("缓存 TTL 不能为负数")
	}
	for _, c := range ru.CacheStatus {
		if c < 100 || c > 599 {
			r.addError(fmt.Sprintf("缓存状态码 %d 无效", c))
		}
	}

	// KeyParts
	validateKeyParts(ru, mockPattern, r)

	// WebSocket 对话组
	validateWS(ru, r)

	// 变量映射
	src := map[string]map[string]bool{}
	use := map[string]map[string]bool{}
	collectMockVars(mock, src, r)
	if !isMock {
		collectUpstreamVars(up, use, r)
	}

	names := map[string]bool{}
	for n := range src {
		names[n] = true
	}
	for n := range use {
		names[n] = true
	}
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	for _, name := range sorted {
		info := VariableInfo{
			Name:    name,
			Sources: setList(src[name]),
			Uses:    setList(use[name]),
			Example: ru.Examples[name],
			Status:  "ok",
		}
		if info.Example == "" {
			info.Example = name
		}
		if isMock {
			if len(info.Sources) > 1 {
				info.Status = "error"
				info.Message = "存在多个捕获来源：" + strings.Join(info.Sources, "、")
				r.addError(fmt.Sprintf("变量 ${%s} 有多个捕获来源：%s。请只保留一个来源，或改用不同变量名",
					name, strings.Join(info.Sources, "、")))
			} else {
				info.Uses = []string{"mock_response"}
			}
		} else if len(info.Sources) == 0 {
			info.Status = "error"
			info.Message = "上游引用了该变量，但本服务请求中没有捕获来源"
			r.addError(fmt.Sprintf("上游引用了 ${%s}，但本服务请求中没有捕获来源", name))
		} else if len(info.Sources) > 1 {
			info.Status = "error"
			info.Message = "存在多个捕获来源：" + strings.Join(info.Sources, "、")
			r.addError(fmt.Sprintf("变量 ${%s} 有多个捕获来源：%s。请只保留一个来源，或改用不同变量名",
				name, strings.Join(info.Sources, "、")))
		} else if len(info.Uses) == 0 {
			if ru.AllowMatchOnly {
				info.Status = "warning"
				info.Message = "仅用于匹配，不参与转发"
				r.addWarning(fmt.Sprintf("变量 ${%s} 仅用于匹配，不参与转发", name))
			} else {
				info.Status = "error"
				info.Message = "本服务中定义，但上游没有使用"
				r.addError(fmt.Sprintf("变量 ${%s} 在本服务中定义，但上游没有使用；如仅用于匹配，请开启“仅匹配变量”", name))
			}
		}
		r.Variables = append(r.Variables, info)
	}
	r.Vars = sorted

	// 示例值与预览
	if len(r.Errors) == 0 {
		buildPreview(ru, r)
	}
	r.finish()
	return r
}

func (r *ValidationReport) addError(s string) {
	r.Valid = false
	r.Errors = append(r.Errors, s)
}

func validateMockResponse(ru *store.Rule, r *ValidationReport) {
	m := ru.MockResp
	if m == nil {
		return
	}
	checkOne := func(label string, status int, ct string, headers map[string]string, delayMs int, body string, tpl json.RawMessage) {
		if status < 100 || status > 599 {
			r.addError(fmt.Sprintf("%s状态码 %d 无效", label, status))
		}
		if delayMs < 0 || delayMs > 60000 {
			r.addError(fmt.Sprintf("%s延迟 delay_ms 需在 0–60000 毫秒之间", label))
		}
		if strings.ContainsAny(ct, "\r\n") {
			r.addError(label + " Content-Type 不能包含换行符")
		}
		for name, value := range headers {
			if !headerNameRe.MatchString(name) {
				r.addError(fmt.Sprintf("%s Header 名 %q 无效", label, name))
			}
			if strings.ContainsAny(value, "\r\n") {
				r.addError(fmt.Sprintf("%s Header %s 的值不能包含换行符", label, name))
			}
		}
		if len(bytes.TrimSpace(tpl)) > 0 {
			if _, err := mockgen.RenderJSON(tpl, ru.Examples, mockgen.Options{Seed: 1}); err != nil {
				r.addError(fmt.Sprintf("%s JSON 模板无效: %v", label, err))
			}
		} else if strings.Contains(strings.ToLower(ct), "json") && strings.TrimSpace(body) != "" {
			if _, err := mockgen.RenderJSON([]byte(body), ru.Examples, mockgen.Options{Seed: 1}); err != nil {
				r.addWarning(fmt.Sprintf("%s Body 不是合法 JSON（将按纯文本输出）: %v", label, err))
			}
		}
	}
	checkOne("模拟响应", m.Status, m.ContentType, m.Headers, m.DelayMs, m.Body, m.Template)
	if m.Dataset != nil {
		if strings.TrimSpace(m.Dataset.Name) == "" {
			r.addError("模拟数据集名称 dataset.name 不能为空")
		}
		op := strings.ToLower(strings.TrimSpace(m.Dataset.Op))
		switch op {
		case "list", "get", "create", "update", "patch", "patch_all", "delete", "batch_delete":
		default:
			r.addError(fmt.Sprintf("模拟数据集操作 dataset.op %q 无效（支持 list/get/create/update/patch/patch_all/delete/batch_delete）", m.Dataset.Op))
		}
		env := strings.ToLower(strings.TrimSpace(m.Dataset.Envelope))
		if env != "" && env != "data" && env != "code" && env != "raw" {
			r.addError(fmt.Sprintf("模拟数据集信封 dataset.envelope %q 无效（支持 data/code/raw）", m.Dataset.Envelope))
		}
	}
	seen := map[string]bool{}
	foundActive := m.ActiveScenario == ""
	for i, sc := range m.Scenarios {
		lbl := fmt.Sprintf("场景 #%d(%s)", i+1, sc.Name)
		if seen[sc.ID] {
			r.addError(fmt.Sprintf("模拟场景 ID %q 重复", sc.ID))
		}
		seen[sc.ID] = true
		if m.ActiveScenario != "" && (sc.ID == m.ActiveScenario || sc.Name == m.ActiveScenario) {
			foundActive = true
		}
		checkOne(lbl, sc.Status, sc.ContentType, sc.Headers, sc.DelayMs, sc.Body, sc.Template)
	}
	if !foundActive {
		r.addError(fmt.Sprintf("当前生效场景 %q 不存在", m.ActiveScenario))
	}
	for i, cs := range m.ConditionalScenarios {
		lbl := fmt.Sprintf("条件场景 #%d", i+1)
		if strings.TrimSpace(cs.Scenario) == "" {
			r.addError(lbl + " 缺少 scenario")
		} else if !seen[cs.Scenario] {
			r.addError(fmt.Sprintf("%s 引用的场景 %q 不存在", lbl, cs.Scenario))
		}
		if cs.When.Name == "" {
			r.addError(lbl + " 缺少 when.name（Query 参数名或 Header 名）")
		}
		switch cs.When.Source {
		case "", "query", "header":
		default:
			r.addError(fmt.Sprintf("%s when.source %q 无效（支持 query/header）", lbl, cs.When.Source))
		}
		switch cs.When.Op {
		case "missing", "present", "invalid":
		default:
			r.addError(fmt.Sprintf("%s when.op %q 无效（支持 missing/present/invalid）", lbl, cs.When.Op))
		}
		if cs.When.Op == "invalid" {
			switch cs.When.Format {
			case "", "int", "integer", "number", "float", "date", "regex":
			default:
				r.addError(fmt.Sprintf("%s when.format %q 无效（支持 int/number/date/regex）", lbl, cs.When.Format))
			}
			if cs.When.Format == "regex" {
				if cs.When.Pattern == "" {
					r.addError(lbl + " format=regex 时必须提供 when.pattern")
				} else if _, err := regexp.Compile(cs.When.Pattern); err != nil {
					r.addError(fmt.Sprintf("%s when.pattern 正则无效: %v", lbl, err))
				}
			}
		}
	}
}

func validateFallback(ru *store.Rule, r *ValidationReport) {
	f := ru.Fallback
	if f == nil || !f.Enabled {
		return
	}
	if f.Status < 100 || f.Status > 599 {
		r.addError(fmt.Sprintf("默认响应状态码 %d 无效", f.Status))
	}
	if strings.ContainsAny(f.ContentType, "\r\n") {
		r.addError("默认响应 Content-Type 不能包含换行符")
	}
	for name, value := range f.Headers {
		if !headerNameRe.MatchString(name) {
			r.addError(fmt.Sprintf("默认响应 Header 名 %q 无效", name))
		}
		if strings.ContainsAny(value, "\r\n") {
			r.addError(fmt.Sprintf("默认响应 Header %s 的值不能包含换行符", name))
		}
	}
	if ru.Mode == store.ModePassthrough {
		r.addWarning("透传模式下默认响应只在回源失败或上游返回 5xx 时使用")
	}
}

func (r *ValidationReport) addWarning(s string) {
	r.Warnings = append(r.Warnings, s)
}

func (r *ValidationReport) finish() {
	mapped := 0
	for _, v := range r.Variables {
		if len(v.Sources) > 0 && len(v.Uses) > 0 {
			mapped++
		}
	}
	r.Summary = fmt.Sprintf("%d 个变量，%d 个已映射，%d 个错误",
		len(r.Variables), mapped, len(r.Errors))
}

func validMethodOrAny(m string) bool {
	if m == "*" {
		return true
	}
	if m == "" {
		return false
	}
	for _, part := range strings.Split(m, ",") {
		if !validMethod(strings.TrimSpace(part)) {
			return false
		}
	}
	return true
}

func methodHasNoBody(m string) bool {
	for _, part := range strings.Split(m, ",") {
		part = strings.TrimSpace(part)
		if part == "GET" || part == "HEAD" {
			return true
		}
	}
	return false
}

var headerNameRe = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

func validateFields(fs []store.Field, kind string, mock bool, r *ValidationReport) {
	seen := map[string]bool{}
	for i, f := range fs {
		name := strings.TrimSpace(f.Name)
		if name == "" {
			if strings.TrimSpace(f.Value) != "" {
				r.addError(fmt.Sprintf("%s 第 %d 行缺少名称", fieldLabel(kind), i+1))
			}
			continue
		}
		key := name
		if kind == "header" {
			if !headerNameRe.MatchString(name) {
				r.addError(fmt.Sprintf("Header 名 %q 无效", name))
			}
			key = strings.ToLower(name)
		}
		if seen[key] {
			r.addWarning(fmt.Sprintf("%s 字段 %q 重复，后者会覆盖前者", fieldLabel(kind), name))
		}
		seen[key] = true
		if mock {
			switch f.Match {
			case "", "exact", "exists":
			default:
				r.addError(fmt.Sprintf("%s 字段 %q 的匹配方式 %q 无效", fieldLabel(kind), name, f.Match))
			}
		}
		if _, err := ParseTemplate(f.Value); err != nil {
			r.addError(fmt.Sprintf("%s 字段 %q 的值模板错误: %v", fieldLabel(kind), name, err))
		}
		if mock && f.Match == "exists" && len(TemplateVars(f.Value)) > 0 {
			r.addWarning(fmt.Sprintf("%s 字段 %q 使用 exists 模式，值里的变量不会被捕获", fieldLabel(kind), name))
		}
	}
}

func fieldLabel(kind string) string {
	switch kind {
	case "header":
		return "Header"
	case "form":
		return "表单"
	default:
		return "Query"
	}
}

func validateBody(b *store.BodySpec, mock bool, method string, r *ValidationReport) {
	if b == nil {
		return
	}
	mode := b.Mode
	if mode == "" {
		mode = "none"
	}
	allowed := map[string]bool{"none": true, "json": true, "text": true, "form": true}
	if !mock {
		allowed["passthrough"] = true
	}
	if !allowed[mode] {
		r.addError("未知 Body 模式: " + mode)
		return
	}
	isNoBody := methodHasNoBody(method)
	if isNoBody && mode != "none" {
		if mock {
			r.addError(fmt.Sprintf("%s 请求不能配置 Body（当前模式 %s）", method, mode))
		} else {
			r.addError(fmt.Sprintf("上游为 %s，不能发送 Body（当前模式 %s）；GET/HEAD 请求没有请求体", method, mode))
		}
	}
	if mock && method == "*" && mode != "none" {
		r.addError("本服务方法为“任意”时不能配置 Body（GET/HEAD 没有 Body）")
	}
	switch mode {
	case "json":
		if b.Template != "" {
			if _, err := ParseJSONTemplate(b.Template); err != nil {
				r.addError("JSON Body 模板错误: " + err.Error())
			}
		}
		for _, c := range b.Captures {
			if c.Name == "" || c.Path == "" {
				r.addError("Body 取值的变量名和点路径都不能为空")
				continue
			}
			if !varNameRe2.MatchString(c.Name) {
				r.addError(fmt.Sprintf("Body 取值变量名 %q 无效", c.Name))
			}
		}
	case "text":
		if _, err := ParseTemplate(b.Template); err != nil {
			r.addError("文本 Body 模板错误: " + err.Error())
		}
	case "form":
		validateFields(b.Fields, "form", mock, r)
	}
}

// validateMethodBodyHints 提示方法转换带来的 Body 语义变化。
func validateMethodBodyHints(mock, up *store.RequestSpec, r *ValidationReport) {
	mockNoBody := methodHasNoBody(mock.Method)
	upNoBody := methodHasNoBody(up.Method)
	mockMode, upMode := "none", "none"
	if mock.Body != nil && mock.Body.Mode != "" {
		mockMode = mock.Body.Mode
	}
	if up.Body != nil && up.Body.Mode != "" {
		upMode = up.Body.Mode
	}
	if mockNoBody && !upNoBody && (upMode == "json" || upMode == "text" || upMode == "form") {
		r.addWarning("上游 Body 只能由本服务 Path/Query/Header 中的变量和常量构造，无法从客户端 Body 取值")
	}
	if !mockNoBody && mockMode != "none" && upNoBody {
		r.addWarning("本服务 Body 中的变量必须在上游 Path/Query/Header 中使用，否则校验失败")
	}
	if (mock.Method == "OPTIONS" && mockMode != "none") || (up.Method == "OPTIONS" && upMode != "none") {
		r.addWarning("OPTIONS 允许携带 Body，但多数上游会忽略；请确认上游是否会读取")
	}
}

func validateKeyParts(ru *store.Rule, pat *PathPattern, r *ValidationReport) {
	pathVars := map[string]bool{}
	if pat != nil {
		for _, v := range pat.Vars {
			pathVars[v] = true
		}
	}
	for _, kp := range ru.KeyParts {
		switch kp.Source {
		case "method", "target_url", "path", "body":
		case "path_var":
			if kp.Name == "" || !pathVars[kp.Name] {
				r.addError(fmt.Sprintf("缓存 Key 中的路径变量 %q 不存在于本服务路径", kp.Name))
			}
		case "query", "header", "body_json":
			if kp.Name == "" {
				r.addError("缓存 Key 来源 " + kp.Source + " 需要填写名称")
			}
		default:
			r.addError("未知缓存 Key 来源: " + kp.Source)
		}
	}
	if len(ru.KeyParts) == 0 || !ru.CacheEnabled || ru.Upstream == nil {
		return
	}
	if ru.Upstream.HeaderMode == "defined" {
		return
	}
	covered := false
	for _, kp := range ru.KeyParts {
		if kp.Source != "header" {
			continue
		}
		for _, name := range sensitiveHeaders {
			if strings.EqualFold(kp.Name, name) {
				covered = true
				break
			}
		}
	}
	if !covered {
		r.addWarning("自定义缓存 Key 未包含透传的鉴权 Header（如 Authorization / Cookie），不同凭据可能命中同一缓存")
	}
}

func collectMockVars(m *store.RequestSpec, src map[string]map[string]bool, r *ValidationReport) {
	for _, n := range TemplateVars(m.Path) {
		addSet(src, n, "path")
	}
	for _, f := range m.Query {
		if f.Name == "" || f.Match == "exists" {
			continue
		}
		for _, n := range TemplateVars(f.Value) {
			addSet(src, n, "query:"+f.Name)
		}
	}
	for _, f := range m.Headers {
		if f.Name == "" || f.Match == "exists" {
			continue
		}
		for _, n := range TemplateVars(f.Value) {
			addSet(src, n, "header:"+f.Name)
		}
	}
	if m.Body == nil {
		return
	}
	switch m.Body.Mode {
	case "json":
		if m.Body.Template != "" {
			node, err := ParseJSONTemplate(m.Body.Template)
			if err == nil {
				walkJSONVars(node, func(name string, raw bool, path string) {
					addSet(src, name, path)
				})
			}
		}
		for _, c := range m.Body.Captures {
			if c.Name != "" {
				addSet(src, c.Name, "body:"+c.Path)
			}
		}
	case "text":
		for _, n := range TemplateVars(m.Body.Template) {
			addSet(src, n, "body")
		}
	case "form":
		for _, f := range m.Body.Fields {
			if f.Name == "" || f.Match == "exists" {
				continue
			}
			for _, n := range TemplateVars(f.Value) {
				addSet(src, n, "body:"+f.Name)
			}
		}
	}
}

func collectUpstreamVars(u *store.RequestSpec, use map[string]map[string]bool, r *ValidationReport) {
	for _, n := range TemplateVars(u.Path) {
		addSet(use, n, "path")
	}
	for _, f := range u.Query {
		for _, n := range TemplateVars(f.Value) {
			addSet(use, n, "query:"+f.Name)
		}
	}
	for _, f := range u.Headers {
		for _, n := range TemplateVars(f.Value) {
			addSet(use, n, "header:"+f.Name)
		}
	}
	if u.Body == nil {
		return
	}
	switch u.Body.Mode {
	case "json":
		if u.Body.Template != "" {
			node, err := ParseJSONTemplate(u.Body.Template)
			if err == nil {
				walkJSONVars(node, func(name string, raw bool, path string) {
					addSet(use, name, path)
				})
			}
		}
	case "text":
		for _, n := range TemplateVars(u.Body.Template) {
			addSet(use, n, "body")
		}
	case "form":
		for _, f := range u.Body.Fields {
			for _, n := range TemplateVars(f.Value) {
				addSet(use, n, "body:"+f.Name)
			}
		}
	}
}

func addSet(m map[string]map[string]bool, name, label string) {
	if name == "" {
		return
	}
	if m[name] == nil {
		m[name] = map[string]bool{}
	}
	m[name][label] = true
}

func setList(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for v := range m {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func buildPreview(ru *store.Rule, r *ValidationReport) {
	ex := map[string]string{}
	for _, v := range r.Variables {
		ex[v.Name] = v.Example
	}
	b := NewBindings()
	for n, v := range ex {
		_ = b.Set(n, v, "string", "example")
	}
	mock := ru.Mock
	method := mock.Method
	if method == "" || method == "*" {
		method = "GET"
	}
	path, err := RenderPath(mock.Path, b, false)
	if err != nil {
		r.addWarning("无法生成示例请求: " + err.Error())
		return
	}
	q := url.Values{}
	for _, f := range mock.Query {
		if f.Name == "" {
			continue
		}
		if f.Match == "exists" {
			q.Add(f.Name, "")
			continue
		}
		v, err := RenderText(f.Value, b, nil, true)
		if err != nil {
			r.addWarning("无法生成示例 Query: " + err.Error())
			return
		}
		q.Add(f.Name, v)
	}
	headers := map[string]string{}
	for _, f := range mock.Headers {
		if f.Name == "" {
			continue
		}
		v, err := RenderText(f.Value, b, nil, true)
		if err != nil {
			r.addWarning("无法生成示例 Header: " + err.Error())
			return
		}
		headers[f.Name] = v
	}
	body := ""
	if mock.Body != nil {
		switch mock.Body.Mode {
		case "json":
			if mock.Body.Template != "" {
				body, err = RenderJSON(mock.Body.Template, b, true)
				if err != nil {
					r.addWarning("无法生成示例 Body: " + err.Error())
					return
				}
			}
		case "text":
			body, err = RenderText(mock.Body.Template, b, nil, true)
			if err != nil {
				r.addWarning("无法生成示例 Body: " + err.Error())
				return
			}
		case "form":
			vals := url.Values{}
			for _, f := range mock.Body.Fields {
				if f.Name == "" {
					continue
				}
				v, _ := RenderText(f.Value, b, nil, true)
				vals.Add(f.Name, v)
			}
			body = vals.Encode()
		}
	}
	sampleURL := path
	if ru.GroupSlug != "" {
		if !strings.HasPrefix(sampleURL, "/") {
			sampleURL = "/" + sampleURL
		}
		sampleURL = "/redirect/" + ru.GroupSlug + sampleURL
	}
	if enc := q.Encode(); enc != "" {
		sampleURL += "?" + enc
	}
	r.Sample = &SampleRequest{Method: method, URL: sampleURL, Headers: headers, Body: body}

	if ru.Mode == store.ModeMock {
		r.Example = sampleURL
		return
	}

	// 构造上游预览
	data := &RequestData{
		Method:  method,
		Path:    path,
		Query:   q,
		Headers: http.Header{},
		Body:    []byte(body),
	}
	for k, v := range headers {
		data.Headers.Set(k, v)
	}
	upReq, err := BuildUpstream(ru, b, data)
	if err != nil {
		r.addWarning("无法生成上游预览: " + err.Error())
		return
	}
	r.Upstream = &UpstreamPreview{
		Method:  upReq.Method,
		URL:     upReq.URL,
		Headers: flattenHeaders(upReq.Headers),
		Body:    string(upReq.Body),
	}
	r.Example = upReq.URL
}

func flattenHeaders(h http.Header) map[string]string {
	out := map[string]string{}
	for k, vv := range h {
		out[k] = strings.Join(vv, ", ")
	}
	return out
}
