package rule

import (
	"fmt"
	"net/url"
	"strings"

	"mock_server/internal/store"
)

// EnsureSpec 把规则统一成 v2 的“双请求 + 变量”模型（mode=mock 时允许省略 upstream）。
// 旧规则会在内存中完成转换；转换失败时保留旧字段并给出警告。
func EnsureSpec(ru *store.Rule) error {
	isMock := store.NormalizeMode(ru.Mode) == store.ModeMock
	if isMock {
		if ru.Mock == nil {
			ru.Mock = &store.RequestSpec{
				Method: "GET",
				Path:   ru.LocalPath,
				Body:   &store.BodySpec{Mode: "none"},
			}
			if len(ru.Methods) > 0 && ru.Methods[0] != "" {
				ru.Mock.Method = ru.Methods[0]
			}
		}
		if err := NormalizeSpec(ru); err != nil {
			ru.Legacy = true
			ru.SpecWarning = err.Error()
			return err
		}
		SyncLegacyFields(ru)
		return nil
	}
	if ru.Mock != nil || ru.Upstream != nil {
		if ru.Mock == nil || ru.Upstream == nil {
			ru.Legacy = true
			ru.SpecWarning = "规则同时缺少 mock 或 upstream 定义"
			return fmt.Errorf("规则缺少完整的 mock/upstream 定义")
		}
		if err := NormalizeSpec(ru); err != nil {
			ru.Legacy = true
			ru.SpecWarning = err.Error()
			return err
		}
		SyncLegacyFields(ru)
		return nil
	}

	mock, upstream, examples, err := FromLegacy(ru)
	if err != nil {
		ru.Legacy = true
		ru.SpecWarning = err.Error()
		return err
	}
	ru.Mock = mock
	ru.Upstream = upstream
	ru.Examples = examples
	ru.SpecVersion = 2
	ru.Legacy = false
	ru.SpecWarning = ""
	if err := NormalizeSpec(ru); err != nil {
		ru.Legacy = true
		ru.SpecWarning = err.Error()
		return err
	}
	SyncLegacyFields(ru)
	return nil
}

// MigrateLegacyRules 把数据库中的旧规则持久化为 v2 模型，返回迁移条数。
// 单条规则转换失败不会阻断其他规则。
func MigrateLegacyRules(st *store.Store) (int, error) {
	rules, err := st.ListRules()
	if err != nil {
		return 0, err
	}
	n := 0
	for i := range rules {
		ru := &rules[i]
		if ru.SpecVersion >= 2 && ru.Mock != nil && ru.Upstream != nil {
			continue
		}
		if err := EnsureSpec(ru); err != nil {
			continue
		}
		if err := st.UpdateRule(ru); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// NormalizeSpec 规范化方法、默认值、字段名与示例值。
func NormalizeSpec(ru *store.Rule) error {
	isMock := store.NormalizeMode(ru.Mode) == store.ModeMock
	if ru.Mock == nil || (!isMock && ru.Upstream == nil) {
		return fmt.Errorf("规则缺少完整的 mock/upstream 定义")
	}
	ru.SpecVersion = 2
	ru.Mock.Method = normalizeMethod(ru.Mock.Method, "GET")
	if ru.Mock.Body == nil {
		ru.Mock.Body = &store.BodySpec{Mode: "none"}
	}
	ru.Mock.Body.Mode = normalizeBodyMode(ru.Mock.Body.Mode, "none")
	normalizeFields(&ru.Mock.Query)
	normalizeFields(&ru.Mock.Headers)
	normalizeFields(&ru.Mock.Body.Fields)
	if ru.Mock.Path == "" {
		ru.Mock.Path = "/"
	}
	if ru.Upstream != nil {
		if ru.Upstream.Method == "" {
			ru.Upstream.Method = ru.Mock.Method
		}
		ru.Upstream.Method = normalizeMethod(ru.Upstream.Method, ru.Mock.Method)
		if ru.Upstream.Body == nil {
			ru.Upstream.Body = &store.BodySpec{Mode: "none"}
		}
		ru.Upstream.Body.Mode = normalizeBodyMode(ru.Upstream.Body.Mode, "none")
		if ru.Upstream.HeaderMode == "" {
			ru.Upstream.HeaderMode = "all"
		}
		if ru.Upstream.HeaderMode != "all" && ru.Upstream.HeaderMode != "defined" {
			ru.Upstream.HeaderMode = "all"
		}
		normalizeFields(&ru.Upstream.Query)
		normalizeFields(&ru.Upstream.Headers)
		normalizeFields(&ru.Upstream.Body.Fields)
	}
	if ru.Examples == nil {
		ru.Examples = map[string]string{}
	}
	return nil
}

func normalizeMethod(m, def string) string {
	m = strings.ToUpper(strings.TrimSpace(m))
	if m == "" {
		m = def
	}
	return m
}

func normalizeBodyMode(m, def string) string {
	m = strings.ToLower(strings.TrimSpace(m))
	if m == "" {
		m = def
	}
	return m
}

func normalizeFields(fs *[]store.Field) {
	out := (*fs)[:0]
	for _, f := range *fs {
		f.Name = strings.TrimSpace(f.Name)
		f.Match = strings.ToLower(strings.TrimSpace(f.Match))
		if f.Match == "" {
			f.Match = "exact"
		}
		if f.Name == "" && f.Value == "" {
			continue
		}
		out = append(out, f)
	}
	*fs = out
}

// SyncLegacyFields 把新模型同步回旧字段，保证旧脚本/旧前端仍能读到。
func SyncLegacyFields(ru *store.Rule) {
	if ru.Mock == nil {
		return
	}
	if ru.Mock.Method == "*" && len(ru.Methods) > 1 {
		// 旧规则可能是多方法，保留给旧调用方
	} else if strings.Contains(ru.Mock.Method, ",") {
		ru.Methods = strings.Split(ru.Mock.Method, ",")
	} else {
		ru.Methods = []string{ru.Mock.Method}
	}
	ru.LocalPath = dollarToLegacy(ru.Mock.Path)
	if ru.Upstream == nil {
		ru.TargetURL = ""
		ru.QueryMode = "template"
		return
	}
	ru.TargetURL = legacyTarget(ru.Upstream)
	switch {
	case !ru.Upstream.PassQuery:
		ru.QueryMode = "template"
	case ru.Upstream.QueryOverride && len(ru.Upstream.Query) == 0:
		ru.QueryMode = "passthrough"
	default:
		ru.QueryMode = "merge"
	}
}

// UpstreamURL 返回规则上游地址的规范化文本（变量转回 {} 写法），用于展示与比较。
func UpstreamURL(ru *store.Rule) string {
	if ru == nil || ru.Upstream == nil {
		return ""
	}
	return legacyTarget(ru.Upstream)
}

// ApplyUpstreamURL 用给定 URL 覆盖规则上游的主机、路径与 Query，
// 保留方法、请求头与请求体配置，并同步旧字段。
func ApplyUpstreamURL(ru *store.Rule, raw string) error {
	if ru.Mock == nil || ru.Upstream == nil {
		return fmt.Errorf("规则缺少完整的 mock/upstream 定义")
	}
	base, path, rawQuery, err := splitLegacyTarget(raw)
	if err != nil {
		return err
	}
	if strings.Contains(base, "{") {
		return fmt.Errorf("上游主机部分不支持变量，请把变量放到路径或 Query 中")
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("上游 URL 必须包含协议与主机，例如 https://api.example.com")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("上游 URL 只支持 http 或 https")
	}
	used := map[string]bool{}
	for _, name := range PathVars(dollarToLegacy(ru.Mock.Path)) {
		used[name] = true
	}
	upPath, err := convertLegacyValue(path, ru.Mock, ru.Upstream, used)
	if err != nil {
		return fmt.Errorf("上游路径无效: %w", err)
	}
	query := make([]store.Field, 0)
	for _, pair := range strings.Split(rawQuery, "&") {
		if pair == "" {
			continue
		}
		name, value, _ := strings.Cut(pair, "=")
		name, err = url.QueryUnescape(name)
		if err != nil {
			return fmt.Errorf("上游 Query 参数名无效: %w", err)
		}
		value, err = url.QueryUnescape(value)
		if err != nil {
			return fmt.Errorf("上游 Query 参数 %s 的值无效: %w", name, err)
		}
		if name == "" {
			continue
		}
		nv, err := convertLegacyValue(value, ru.Mock, ru.Upstream, used)
		if err != nil {
			return fmt.Errorf("上游 Query 参数 %s 无效: %w", name, err)
		}
		query = append(query, store.Field{Name: name, Value: nv})
	}
	ru.Upstream.BaseURL = base
	ru.Upstream.Path = upPath
	ru.Upstream.Query = query
	SyncLegacyFields(ru)
	return nil
}

func legacyTarget(up *store.RequestSpec) string {
	var b strings.Builder
	b.WriteString(strings.TrimRight(up.BaseURL, "/"))
	p := dollarToLegacy(up.Path)
	if p == "" {
		p = "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	b.WriteString(p)
	if len(up.Query) > 0 {
		vals := url.Values{}
		for _, f := range up.Query {
			if f.Name == "" {
				continue
			}
			vals.Add(f.Name, dollarToLegacy(f.Value))
		}
		if enc := vals.Encode(); enc != "" {
			b.WriteString("?")
			b.WriteString(enc)
		}
	}
	return b.String()
}

// FromLegacy 把旧字段（Methods/LocalPath/TargetURL/QueryMode）转换为新模型。
func FromLegacy(ru *store.Rule) (*store.RequestSpec, *store.RequestSpec, map[string]string, error) {
	local := strings.TrimSpace(ru.LocalPath)
	if local == "" {
		return nil, nil, nil, fmt.Errorf("本地匹配路径不能为空")
	}
	mockPath, err := legacyPathToDollar(local)
	if err != nil {
		return nil, nil, nil, err
	}
	if !strings.HasPrefix(mockPath, "/") {
		return nil, nil, nil, fmt.Errorf("本地匹配路径必须以 / 开头")
	}
	if hasLegacyBrace(mockPath) {
		return nil, nil, nil, fmt.Errorf("本地匹配路径中的旧占位符无法自动转换，请改用 ${变量名}")
	}

	base, upPath, rawQuery, err := splitLegacyTarget(ru.TargetURL)
	if err != nil {
		return nil, nil, nil, err
	}
	upPath, err = legacyPathToDollar(upPath)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("目标 URL 路径错误: %w", err)
	}

	qm := strings.ToLower(strings.TrimSpace(ru.QueryMode))
	if qm == "" {
		qm = "merge"
	}
	if qm != "merge" && qm != "template" && qm != "passthrough" {
		return nil, nil, nil, fmt.Errorf("Query 处理方式取值无效")
	}

	method := legacyMethod(ru.Methods)
	upMethod := method
	if strings.Contains(method, ",") {
		upMethod = "*" // 多方法规则转发时沿用请求方法
	}
	mock := &store.RequestSpec{
		Method: method,
		Path:   mockPath,
		Body:   &store.BodySpec{Mode: "none"},
	}
	// GET/HEAD 与多方法规则没有可靠请求体，迁移时不要生成非法的透传 Body。
	upBodyMode := "passthrough"
	if methodHasNoBody(method) || strings.Contains(method, ",") {
		upBodyMode = "none"
	}
	up := &store.RequestSpec{
		Method:     upMethod,
		BaseURL:    base,
		Path:       upPath,
		Body:       &store.BodySpec{Mode: upBodyMode},
		HeaderMode: "all",
	}
	used := map[string]bool{}
	for _, name := range PathVars(ru.LocalPath) {
		used[name] = true
	}

	if qm != "passthrough" {
		qs, err := url.ParseQuery(rawQuery)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("目标 URL 查询串无效: %w", err)
		}
		for key, vals := range qs {
			for _, v := range vals {
				nv, err := convertLegacyValue(v, mock, up, used)
				if err != nil {
					return nil, nil, nil, err
				}
				up.Query = append(up.Query, store.Field{Name: key, Value: nv})
			}
		}
	}
	if qm == "merge" || qm == "passthrough" {
		up.PassQuery = true
		up.QueryOverride = true
	}
	if strings.Contains(ru.TargetURL, "{body_json:") {
		mock.Body.Mode = "json"
	}
	// 目标 URL 的路径部分也可能出现 {query:...}/{header:...}/{body_json:...}
	if strings.Contains(up.Path, "{") {
		nv, err := convertLegacyValue(up.Path, mock, up, used)
		if err != nil {
			return nil, nil, nil, err
		}
		up.Path = nv
	}
	if hasLegacyBrace(up.Path) {
		return nil, nil, nil, fmt.Errorf("目标 URL 路径中的占位符无法自动转换")
	}
	if strings.Contains(base, "{") {
		return nil, nil, nil, fmt.Errorf("目标 URL 的主机部分不支持变量")
	}

	examples := defaultExamples(mock, up)
	return mock, up, examples, nil
}

func legacyMethod(methods []string) string {
	if len(methods) == 0 {
		return "*"
	}
	var out []string
	for _, raw := range methods {
		m := strings.ToUpper(strings.TrimSpace(raw))
		if m == "" {
			continue
		}
		if m == "*" {
			return "*"
		}
		out = append(out, m)
	}
	switch len(out) {
	case 0:
		return "*"
	case 1:
		return out[0]
	default:
		return strings.Join(out, ",")
	}
}

// legacyPathToDollar 把 {name}/{*name} 转成 ${name}/${*name}。
func legacyPathToDollar(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '\\' && i+2 < len(s) && s[i+1] == '$' && s[i+2] == '{' {
			b.WriteString(`\${`)
			i += 3
			continue
		}
		if s[i] == '$' && i+1 < len(s) && s[i+1] == '{' {
			// 已经是新语法，原样保留
			j := strings.IndexByte(s[i+2:], '}')
			if j < 0 {
				return "", fmt.Errorf("路径中存在未闭合的 ${")
			}
			b.WriteString(s[i : i+2+j+1])
			i += 2 + j + 1
			continue
		}
		if s[i] == '{' {
			j := strings.IndexByte(s[i:], '}')
			if j < 0 {
				return "", fmt.Errorf("路径中存在未闭合的 {")
			}
			inner := s[i+1 : i+j]
			if strings.Contains(inner, ":") {
				// 指令留给 convertLegacyValue 处理
				b.WriteString(s[i : i+j+1])
			} else {
				b.WriteString("${")
				b.WriteString(inner)
				b.WriteString("}")
			}
			i += j + 1
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String(), nil
}

func splitLegacyTarget(t string) (base, path, rawQuery string, err error) {
	t = strings.TrimSpace(t)
	if t == "" {
		return "", "", "", fmt.Errorf("目标 URL 不能为空")
	}
	idx := strings.Index(t, "://")
	if idx < 0 {
		return "", "", "", fmt.Errorf("目标 URL 必须包含协议与主机，例如 http://localhost:3000")
	}
	rest := t[idx+3:]
	cut := len(rest)
	for i, c := range rest {
		if c == '/' || c == '?' {
			cut = i
			break
		}
	}
	base = t[:idx+3+cut]
	tail := rest[cut:]
	if tail == "" {
		tail = "/"
	}
	if strings.HasPrefix(tail, "?") {
		rawQuery = tail[1:]
		tail = "/"
	} else if qi := strings.IndexByte(tail, '?'); qi >= 0 {
		rawQuery = tail[qi+1:]
		tail = tail[:qi]
	}
	if tail == "" {
		tail = "/"
	}
	return base, tail, rawQuery, nil
}

// convertLegacyValue 把旧模板值里的 {a}/{query:q}/{header:h}/{body_json:p} 转成 ${var}。
// 已经使用 ${...} 的新语法会原样保留；同时把 query/header/body_json 指令补成 mock 侧捕获字段。
func convertLegacyValue(s string, mock, up *store.RequestSpec, used map[string]bool) (string, error) {
	var out strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '$' && i+1 < len(s) && s[i+1] == '{' {
			j := strings.IndexByte(s[i+2:], '}')
			if j < 0 {
				return "", fmt.Errorf("占位符未闭合：%s", s[i:])
			}
			out.WriteString(s[i : i+2+j+1])
			i += 2 + j + 1
			continue
		}
		if s[i] == '\\' && i+2 < len(s) && s[i+1] == '$' && s[i+2] == '{' {
			j := strings.IndexByte(s[i+3:], '}')
			if j < 0 {
				return "", fmt.Errorf("占位符未闭合：%s", s[i:])
			}
			out.WriteString(s[i : i+3+j+1])
			i += 3 + j + 1
			continue
		}
		if s[i] == '{' {
			j := strings.IndexByte(s[i:], '}')
			if j < 0 {
				return "", fmt.Errorf("占位符未闭合：%s", s[i:])
			}
			inner := s[i+1 : i+j]
			if inner == "" {
				return "", fmt.Errorf("存在空的 {} 占位符")
			}
			if inner[0] == '*' {
				name := inner[1:]
				if name == "" {
					return "", fmt.Errorf("通配变量缺少名称")
				}
				if !varNameRe2.MatchString(name) {
					return "", fmt.Errorf("变量名 %q 无效", name)
				}
				used[name] = true
				out.WriteString("${*" + name + "}")
				i += j + 1
				continue
			}
			if idx := strings.Index(inner, ":"); idx >= 0 {
				kind, name := inner[:idx], inner[idx+1:]
				if name == "" {
					return "", fmt.Errorf("占位符 {%s} 缺少名称", inner)
				}
				baseName := sanitizeVarName(name)
				varName := uniqueVarName(baseName, used)
				used[varName] = true
				switch kind {
				case "query":
					if !hasVarField(mock.Query, varName) {
						mock.Query = append(mock.Query, store.Field{Name: name, Value: "${" + varName + "}", Optional: true})
					}
				case "header":
					if !hasVarField(mock.Headers, varName) {
						mock.Headers = append(mock.Headers, store.Field{Name: name, Value: "${" + varName + "}", Optional: true})
					}
				case "body_json":
					mock.Body.Captures = append(mock.Body.Captures, store.BodyCapture{Name: varName, Path: name, Optional: true})
				default:
					return "", fmt.Errorf("未知占位符 {%s}", inner)
				}
				_ = up
				out.WriteString("${" + varName + "}")
				i += j + 1
				continue
			}
			if !varNameRe2.MatchString(inner) {
				return "", fmt.Errorf("变量名 %q 无效", inner)
			}
			used[inner] = true
			out.WriteString("${" + inner + "}")
			i += j + 1
			continue
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String(), nil
}

// hasLegacyBrace 判断字符串里是否还有未转换的旧式 {var}（忽略 ${var}）。
func hasLegacyBrace(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != '{' {
			continue
		}
		if i > 0 && s[i-1] == '$' {
			j := strings.IndexByte(s[i:], '}')
			if j < 0 {
				return true
			}
			i += j
			continue
		}
		return true
	}
	return false
}

func hasVarField(fs []store.Field, varName string) bool {
	want := "${" + varName + "}"
	for _, f := range fs {
		if f.Value == want {
			return true
		}
	}
	return false
}

func sanitizeVarName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		out = "v"
	}
	if out[0] >= '0' && out[0] <= '9' {
		out = "v_" + out
	}
	return out
}

func uniqueVarName(base string, used map[string]bool) string {
	if !used[base] {
		return base
	}
	for i := 2; ; i++ {
		n := fmt.Sprintf("%s_%d", base, i)
		if !used[n] {
			return n
		}
	}
}

// defaultExamples 给每个变量一个可编辑的默认示例值。
func defaultExamples(mock, up *store.RequestSpec) map[string]string {
	out := map[string]string{}
	add := func(name string) {
		name = strings.TrimPrefix(name, "*")
		if name != "" && out[name] == "" {
			out[name] = name
		}
	}
	for _, n := range TemplateVars(mock.Path) {
		add(n)
	}
	for _, f := range mock.Query {
		for _, n := range TemplateVars(f.Value) {
			add(n)
		}
	}
	for _, f := range mock.Headers {
		for _, n := range TemplateVars(f.Value) {
			add(n)
		}
	}
	if mock.Body != nil {
		for _, n := range BodyTemplateVars(mock.Body) {
			add(n)
		}
		for _, c := range mock.Body.Captures {
			add(c.Name)
		}
	}
	for _, n := range TemplateVars(up.Path) {
		add(n)
	}
	for _, f := range up.Query {
		for _, n := range TemplateVars(f.Value) {
			add(n)
		}
	}
	for _, f := range up.Headers {
		for _, n := range TemplateVars(f.Value) {
			add(n)
		}
	}
	if up.Body != nil {
		for _, n := range BodyTemplateVars(up.Body) {
			add(n)
		}
	}
	return out
}

// dollarToLegacy 把 ${name} 转回 {name}，仅用于兼容旧字段展示。
func dollarToLegacy(s string) string {
	s = strings.ReplaceAll(s, `\${`, "\x00")
	s = strings.ReplaceAll(s, "${*", "{\x01")
	s = strings.ReplaceAll(s, "${", "{")
	s = strings.ReplaceAll(s, "\x01", "*")
	s = strings.ReplaceAll(s, "\x00", "${")
	return s
}
