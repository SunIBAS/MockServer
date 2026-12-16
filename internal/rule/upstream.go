package rule

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"mock_server/internal/store"
)

// UpstreamRequest 规则构造出的真实上游请求。
type UpstreamRequest struct {
	Method  string
	URL     string
	Headers http.Header
	Body    []byte
}

var sensitiveHeaders = []string{
	"Authorization", "Cookie", "Proxy-Authorization",
	"X-Token", "X-Auth-Token", "X-Api-Key",
}

// IsSensitiveHeader 判断请求头是否为不应落盘/展示的凭据类字段。
func IsSensitiveHeader(name string) bool {
	name = strings.TrimSpace(name)
	for _, h := range sensitiveHeaders {
		if strings.EqualFold(name, h) {
			return true
		}
	}
	return false
}

// BuildUpstream 根据变量和上游定义构造请求。
// 同 MatchRule：已具备 mock/upstream 的规则不做改写，保证可被并发请求共享。
func BuildUpstream(ru *store.Rule, b *Bindings, data *RequestData) (*UpstreamRequest, error) {
	if ru.Mock == nil || ru.Upstream == nil {
		if err := EnsureSpec(ru); err != nil {
			return nil, err
		}
	}
	up := ru.Upstream
	if up == nil {
		return nil, fmt.Errorf("规则缺少 upstream 定义")
	}
	method := strings.ToUpper(strings.TrimSpace(up.Method))
	if method == "" || method == "*" {
		if data != nil && data.Method != "" {
			method = data.Method
		} else {
			method = "GET"
		}
	}
	base := strings.TrimRight(strings.TrimSpace(up.BaseURL), "/")
	if base == "" {
		return nil, fmt.Errorf("上游 Base URL 不能为空")
	}
	path, err := RenderPath(up.Path, b, false)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	q := url.Values{}
	defined := map[string]bool{}
	for _, f := range up.Query {
		if f.Name == "" {
			continue
		}
		v, err := RenderText(f.Value, b, nil, true)
		if err != nil {
			return nil, err
		}
		q.Add(f.Name, v)
		defined[f.Name] = true
	}
	if up.PassQuery && data != nil {
		for name, vs := range data.Query {
			if defined[name] {
				if !up.QueryOverride {
					continue
				}
				q.Del(name)
			}
			for _, v := range vs {
				q.Add(name, v)
			}
		}
	}
	finalURL := base + path
	if enc := q.Encode(); enc != "" {
		finalURL += "?" + enc
	}
	u, err := url.Parse(finalURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("上游 URL 无效: %s", finalURL)
	}

	headers := http.Header{}
	if up.HeaderMode != "defined" && data != nil {
		copyUpstreamHeaders(headers, data.Headers)
	}
	definedContentType := false
	for _, f := range up.Headers {
		name := strings.TrimSpace(f.Name)
		if name == "" {
			continue
		}
		if strings.EqualFold(name, "Content-Type") {
			definedContentType = true
		}
		v, err := RenderText(f.Value, b, nil, true)
		if err != nil {
			return nil, err
		}
		if strings.ContainsAny(v, "\r\n") {
			return nil, fmt.Errorf("Header %s 的值包含换行符", name)
		}
		headers.Set(name, v)
	}

	var body []byte
	mode := "none"
	if up.Body != nil && up.Body.Mode != "" {
		mode = up.Body.Mode
	}
	switch mode {
	case "none":
	case "passthrough":
		if data != nil {
			body = data.Body
		}
	case "json":
		if up.Body.Template == "" {
			return nil, fmt.Errorf("JSON Body 模板不能为空")
		}
		s, err := RenderJSON(up.Body.Template, b, false)
		if err != nil {
			return nil, err
		}
		body = []byte(s)
		if !definedContentType {
			headers.Set("Content-Type", "application/json")
		}
	case "text":
		s, err := RenderText(up.Body.Template, b, nil, false)
		if err != nil {
			return nil, err
		}
		body = []byte(s)
		if !definedContentType {
			headers.Set("Content-Type", "text/plain; charset=utf-8")
		}
	case "form":
		vals := url.Values{}
		for _, f := range up.Body.Fields {
			if f.Name == "" {
				continue
			}
			v, err := RenderText(f.Value, b, nil, true)
			if err != nil {
				return nil, err
			}
			vals.Add(f.Name, v)
		}
		body = []byte(vals.Encode())
		if !definedContentType {
			headers.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	default:
		return nil, fmt.Errorf("未知上游 Body 模式: %s", mode)
	}
	if (method == "GET" || method == "HEAD") && len(body) > 0 {
		return nil, fmt.Errorf("%s 请求不能携带 Body", method)
	}
	return &UpstreamRequest{Method: method, URL: finalURL, Headers: headers, Body: body}, nil
}

func copyUpstreamHeaders(dst, src http.Header) {
	for k, vv := range src {
		if hopHeaders[k] || k == "Host" || k == "Content-Length" || k == "Accept-Encoding" {
			continue
		}
		for _, v := range vv {
			dst.Add(k, v)
		}
	}
}

var hopHeaders = map[string]bool{
	"Connection":          true,
	"Proxy-Connection":    true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Te":                  true,
	"Trailer":             true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
}

// BuildMockRequest 用变量值重建“本服务侧收到”的请求数据，供管理端重算缓存 Key。
// method 为客户端请求方法，空值取规则声明的 mock 方法（任意方法按 GET 处理）；
// reqHeaders 用于补齐规则未声明的请求头（例如透传的鉴权 Header）。
// 请求体按规则模板渲染，因此仅适用于客户端请求体与模板一致的场景。
func BuildMockRequest(ru *store.Rule, b *Bindings, method string, reqHeaders http.Header) (*RequestData, error) {
	if err := EnsureSpec(ru); err != nil {
		return nil, err
	}
	mock := ru.Mock
	if method == "" {
		method = strings.ToUpper(strings.TrimSpace(mock.Method))
		if method == "" || method == "*" {
			method = "GET"
		}
	}
	rel, err := RenderPath(mock.Path, b, false)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(rel, "/") {
		rel = "/" + rel
	}
	reqPath := rel
	if ru.GroupSlug != "" {
		reqPath = "/redirect/" + ru.GroupSlug + rel
	}

	query := url.Values{}
	for _, f := range mock.Query {
		if f.Name == "" {
			continue
		}
		if f.Match == "exists" {
			query.Add(f.Name, "")
			continue
		}
		if f.Optional && templateHasMissingVar(f.Value, b) {
			continue
		}
		v, err := RenderText(f.Value, b, nil, f.Optional)
		if err != nil {
			return nil, fmt.Errorf("Query %s: %w", f.Name, err)
		}
		query.Add(f.Name, v)
	}

	headers := http.Header{}
	for k, vv := range reqHeaders {
		headers[k] = append([]string(nil), vv...)
	}
	for _, f := range mock.Headers {
		if f.Name == "" {
			continue
		}
		if f.Optional && templateHasMissingVar(f.Value, b) {
			continue
		}
		v, err := RenderText(f.Value, b, nil, f.Optional)
		if err != nil {
			return nil, fmt.Errorf("Header %s: %w", f.Name, err)
		}
		headers.Set(f.Name, v)
	}

	var body []byte
	if mock.Body != nil {
		switch mock.Body.Mode {
		case "json":
			if mock.Body.Template != "" {
				s, err := RenderJSON(mock.Body.Template, b, false)
				if err != nil {
					return nil, fmt.Errorf("Body: %w", err)
				}
				body = []byte(s)
			}
		case "text":
			s, err := RenderText(mock.Body.Template, b, nil, false)
			if err != nil {
				return nil, fmt.Errorf("Body: %w", err)
			}
			body = []byte(s)
		case "form":
			vals := url.Values{}
			for _, f := range mock.Body.Fields {
				if f.Name == "" {
					continue
				}
				if f.Optional && templateHasMissingVar(f.Value, b) {
					continue
				}
				v, err := RenderText(f.Value, b, nil, f.Optional)
				if err != nil {
					return nil, fmt.Errorf("Body 字段 %s: %w", f.Name, err)
				}
				vals.Add(f.Name, v)
			}
			body = []byte(vals.Encode())
		}
	}
	return &RequestData{Method: method, Path: reqPath, Query: query, Headers: headers, Body: body}, nil
}

func templateHasMissingVar(tpl string, b *Bindings) bool {
	for _, name := range TemplateVars(tpl) {
		if _, ok := b.Get(name); !ok {
			return true
		}
	}
	return false
}

// BuildSpecKey 计算缓存 Key；bypass=true 表示必须绕过缓存。
// 当 up 为 nil（例如 mode=mock 无上游规则）时，以请求路径与生效场景替代 target_url。
func BuildSpecKey(ru *store.Rule, b *Bindings, data *RequestData, up *UpstreamRequest) (hash, display string, bypass bool, err error) {
	targetURL := ""
	if up != nil {
		targetURL = up.URL
	} else {
		targetURL = "mock://" + data.Path
		if enc := data.Query.Encode(); enc != "" {
			targetURL += "?" + enc
		}
		if ru.MockResp != nil {
			if _, scID := ru.MockResp.ResolveScenarioFor(data.Query, data.Headers); scID != "" {
				targetURL += "#scenario=" + scID
			}
		}
	}
	if len(ru.KeyParts) > 0 {
		pathVars := map[string]string{}
		for name, v := range b.Values {
			if strings.HasPrefix(v.Source, "path") {
				pathVars[name] = v.Text
			}
		}
		req := &http.Request{
			Method: data.Method,
			URL:    &url.URL{Path: data.Path, RawQuery: data.Query.Encode()},
			Header: data.Headers,
		}
		kvs := BuildKeyValues(ru.KeyParts, pathVars, req, data.Body, targetURL)
		for _, kv := range kvs {
			if kv.Missing && kv.Required {
				return "", "", true, nil
			}
		}
		if ru.MockResp != nil {
			if _, scID := ru.MockResp.ResolveScenarioFor(data.Query, data.Headers); scID != "" {
				kvs = append(kvs, KeyValue{Source: "scenario", Value: scID})
			}
		}
		return HashKey(ru.ID, kvs), KeyDisplay(kvs), false, nil
	}

	kvs := []KeyValue{{Source: "method", Value: data.Method}}
	for _, name := range b.Names() {
		kvs = append(kvs, KeyValue{
			Source:    "var",
			Name:      name,
			Value:     b.Values[name].Text,
			Sensitive: sensitiveBinding(b.Values[name].Source),
		})
	}
	kvs = append(kvs, KeyValue{Source: "target_url", Value: targetURL})
	includeBody := ru.Mock != nil && (ru.Mock.Body == nil || ru.Mock.Body.Mode != "none" || (ru.Upstream != nil && ru.Upstream.Body != nil && ru.Upstream.Body.Mode == "passthrough"))
	if !includeBody && ru.Mode == store.ModeMock && len(data.Body) > 0 {
		includeBody = true
	}
	if includeBody {
		sum := sha256.Sum256(data.Body)
		kvs = append(kvs, KeyValue{Source: "body", Value: hex.EncodeToString(sum[:])})
	}
	if ru.Upstream != nil && ru.Upstream.HeaderMode != "defined" {
		for _, name := range sensitiveHeaders {
			if vs := data.Headers.Values(name); len(vs) > 0 {
				kvs = append(kvs, KeyValue{Source: "header", Name: name, Value: strings.Join(vs, ", ")})
			}
		}
	}
	return HashKey(ru.ID, kvs), KeyDisplay(kvs), false, nil
}
