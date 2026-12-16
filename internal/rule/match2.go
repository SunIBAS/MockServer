package rule

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"mock_server/internal/store"
)

// RequestData 一次请求中匹配需要的全部数据（Body JSON 惰性解析）。
type RequestData struct {
	Method  string
	Path    string
	Query   url.Values
	Headers http.Header
	Host    string
	Body    []byte

	jsonParsed bool
	jsonVal    any
	jsonErr    error
}

// NewRequestData 从 HTTP 请求构造匹配数据。
func NewRequestData(r *http.Request, body []byte) *RequestData {
	return &RequestData{
		Method:  r.Method,
		Path:    r.URL.Path,
		Query:   r.URL.Query(),
		Headers: r.Header,
		Host:    r.Host,
		Body:    body,
	}
}

// JSON 惰性解析请求体 JSON。
func (d *RequestData) JSON() (any, error) {
	if d.jsonParsed {
		return d.jsonVal, d.jsonErr
	}
	d.jsonParsed = true
	if len(d.Body) == 0 {
		d.jsonErr = fmt.Errorf("请求体为空")
		return nil, d.jsonErr
	}
	if err := json.Unmarshal(d.Body, &d.jsonVal); err != nil {
		d.jsonErr = err
		return nil, err
	}
	return d.jsonVal, nil
}

// MatchRule 用 v2 规则匹配请求。matched=false 表示不匹配；err 表示规则配置/解析错误。
// 已具备 mock/upstream 定义的规则不会被改写，因此同一份规则可被并发请求安全共享
// （代理层的规则缓存依赖这一点）。
func MatchRule(ru *store.Rule, data *RequestData) (*Bindings, bool, error) {
	if ru.Mock == nil || (ru.Mode != store.ModeMock && ru.Upstream == nil) {
		if err := EnsureSpec(ru); err != nil {
			return nil, false, err
		}
	}
	mock := ru.Mock
	if mock == nil {
		return nil, false, fmt.Errorf("规则缺少 mock 定义")
	}
	if !methodMatches(mock.Method, data.Method) {
		return nil, false, nil
	}
	pat, err := CompilePathTemplateCached(ru.EffectivePath())
	if err != nil {
		return nil, false, fmt.Errorf("本地路径错误: %w", err)
	}
	b := NewBindings()
	ok, err := pat.MatchInto(data.Path, b, "path")
	if err != nil {
		return nil, false, nil
	}
	if !ok {
		return nil, false, nil
	}

	// Query
	definedQuery := map[string]bool{}
	for _, f := range mock.Query {
		if f.Name == "" {
			continue
		}
		definedQuery[f.Name] = true
		vals, exists := data.Query[f.Name]
		if !exists || len(vals) == 0 {
			if f.Optional {
				continue
			}
			return nil, false, nil
		}
		if f.Match == "exists" {
			continue
		}
		ok, err := matchFieldValue(f.Value, vals[0], b, "query:"+f.Name)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			return nil, false, nil
		}
	}
	if mock.StrictQuery {
		for name := range data.Query {
			if !definedQuery[name] {
				return nil, false, nil
			}
		}
	}

	// Headers
	for _, f := range mock.Headers {
		if f.Name == "" {
			continue
		}
		var vals []string
		if strings.EqualFold(f.Name, "Host") {
			if data.Host != "" {
				vals = []string{data.Host}
			}
		} else {
			vals = data.Headers.Values(f.Name)
		}
		if len(vals) == 0 {
			if f.Optional {
				continue
			}
			return nil, false, nil
		}
		if f.Match == "exists" {
			continue
		}
		value := strings.Join(vals, ", ")
		ok, err := matchFieldValue(f.Value, value, b, "header:"+f.Name)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			return nil, false, nil
		}
	}

	// Body
	if mock.Body != nil {
		ok, err := matchBody(mock.Body, data, b, mock.Method)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			return nil, false, nil
		}
	}
	return b, true, nil
}

func methodMatches(want, got string) bool {
	if want == "" || want == "*" {
		return true
	}
	for _, m := range strings.Split(want, ",") {
		m = strings.TrimSpace(m)
		if m == "*" || strings.EqualFold(m, got) {
			return true
		}
	}
	return false
}

func matchFieldValue(template, value string, b *Bindings, source string) (bool, error) {
	toks, err := ParseTemplate(template)
	if err != nil {
		return false, err
	}
	hasVar := false
	onlyVar := len(toks) == 1 && toks[0].Var != ""
	for _, t := range toks {
		if t.Var != "" {
			hasVar = true
			break
		}
	}
	if !hasVar {
		return renderLiteral(template) == value, nil
	}
	if onlyVar {
		return true, b.Set(toks[0].Var, value, "string", source)
	}
	ok, err := matchStringTemplate(toks, value, b, source)
	if err != nil {
		return false, err
	}
	return ok, nil
}

func renderLiteral(s string) string {
	toks, err := ParseTemplate(s)
	if err != nil {
		return s
	}
	var b strings.Builder
	for _, t := range toks {
		if t.Var == "" {
			b.WriteString(t.Literal)
		}
	}
	return b.String()
}

func matchBody(spec *store.BodySpec, data *RequestData, b *Bindings, method string) (bool, error) {
	mode := spec.Mode
	if mode == "" {
		mode = "none"
	}
	switch mode {
	case "none":
		return true, nil
	case "json":
		if method == "GET" || method == "HEAD" {
			return false, fmt.Errorf("GET/HEAD 不能匹配 Body")
		}
		root, err := data.JSON()
		if err != nil {
			return false, nil
		}
		if spec.Template != "" {
			node, err := ParseJSONTemplate(spec.Template)
			if err != nil {
				return false, err
			}
			ok, err := MatchJSONTemplate(node, root, b, "body", spec.Strict)
			if err != nil {
				return false, nil
			}
			if !ok {
				return false, nil
			}
		}
		for _, c := range spec.Captures {
			v, ok := LookupJSONAny(root, c.Path)
			if !ok {
				if c.Optional {
					continue
				}
				return false, nil
			}
			text, kind := BodyCaptureValue(v)
			if err := b.Set(c.Name, text, kind, "body:"+c.Path); err != nil {
				return false, nil
			}
		}
		return true, nil
	case "text":
		if method == "GET" || method == "HEAD" {
			return false, fmt.Errorf("GET/HEAD 不能匹配 Body")
		}
		toks, err := ParseTemplate(spec.Template)
		if err != nil {
			return false, err
		}
		hasVar := false
		for _, t := range toks {
			if t.Var != "" {
				hasVar = true
				break
			}
		}
		if !hasVar {
			return spec.Template == string(data.Body), nil
		}
		ok, err := matchStringTemplate(toks, string(data.Body), b, "body")
		if err != nil {
			return false, nil
		}
		return ok, nil
	case "form":
		if method == "GET" || method == "HEAD" {
			return false, fmt.Errorf("GET/HEAD 不能匹配 Body")
		}
		vals, err := url.ParseQuery(string(data.Body))
		if err != nil {
			return false, nil
		}
		defined := map[string]bool{}
		for _, f := range spec.Fields {
			if f.Name == "" {
				continue
			}
			defined[f.Name] = true
			vs, exists := vals[f.Name]
			if !exists || len(vs) == 0 {
				if f.Optional {
					continue
				}
				return false, nil
			}
			if f.Match == "exists" {
				continue
			}
			ok, err := matchFieldValue(f.Value, vs[0], b, "body:"+f.Name)
			if err != nil || !ok {
				return false, err
			}
		}
		if spec.Strict {
			for name := range vals {
				if !defined[name] {
					return false, nil
				}
			}
		}
		return true, nil
	default:
		return false, fmt.Errorf("未知 Body 模式: %s", mode)
	}
}
