package rule

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Ref 目标 URL 模板中引用的变量。
type Ref struct {
	Kind     string // path / query / header / body_json
	Name     string
	CatchAll bool
	InQuery  bool // 出现在模板的查询串部分
}

var tplRe = regexp.MustCompile(`\{([^{}]*)\}`)

// ScanTemplate 扫描目标 URL 模板中的占位符并做静态检查。
// 支持 {pathVar}、{*catchAll}、{query:名}、{header:名}、{body_json:点路径}。
func ScanTemplate(tpl string) ([]Ref, error) {
	pathPart, queryPart := tpl, ""
	if i := strings.Index(tpl, "?"); i >= 0 {
		pathPart, queryPart = tpl[:i], tpl[i+1:]
	}
	var refs []Ref
	scan := func(part string, inQuery bool) error {
		for _, m := range tplRe.FindAllStringSubmatch(part, -1) {
			inner := m[1]
			ref := Ref{InQuery: inQuery}
			switch {
			case strings.HasPrefix(inner, "*"):
				ref.Kind, ref.Name, ref.CatchAll = "path", inner[1:], true
				if inQuery {
					return fmt.Errorf("通配变量 {*%s} 不能出现在查询串中", ref.Name)
				}
			case strings.Contains(inner, ":"):
				idx := strings.Index(inner, ":")
				ref.Kind, ref.Name = inner[:idx], inner[idx+1:]
				if ref.Kind != "query" && ref.Kind != "header" && ref.Kind != "body_json" {
					return fmt.Errorf("未知占位符 {%s}（支持 {var}、{query:名}、{header:名}、{body_json:点路径}）", inner)
				}
				if ref.Name == "" {
					return fmt.Errorf("占位符 {%s} 缺少名称", inner)
				}
			default:
				ref.Kind, ref.Name = "path", inner
			}
			refs = append(refs, ref)
		}
		return nil
	}
	if err := scan(pathPart, false); err != nil {
		return nil, err
	}
	if err := scan(queryPart, true); err != nil {
		return nil, err
	}
	return refs, nil
}

// Vars 变量取值来源。
type Vars struct {
	Path     map[string]string
	Query    func(name string) (string, bool)
	Header   func(name string) (string, bool)
	BodyJSON func(path string) (string, bool)
}

func lookupVar(inner string, v *Vars) (string, error) {
	if strings.HasPrefix(inner, "*") {
		name := inner[1:]
		val, ok := v.Path[name]
		if !ok {
			return "", fmt.Errorf("未定义的通配变量 {*%s}", name)
		}
		return val, nil
	}
	if i := strings.Index(inner, ":"); i >= 0 {
		kind, name := inner[:i], inner[i+1:]
		var fn func(string) (string, bool)
		switch kind {
		case "query":
			fn = v.Query
		case "header":
			fn = v.Header
		case "body_json":
			fn = v.BodyJSON
		default:
			return "", fmt.Errorf("未知占位符 {%s}", inner)
		}
		if fn == nil {
			return "", nil
		}
		if s, ok := fn(name); ok {
			return s, nil
		}
		return "", nil
	}
	val, ok := v.Path[inner]
	if !ok {
		return "", fmt.Errorf("未定义的变量 {%s}", inner)
	}
	return val, nil
}

// ResolveTarget 将目标 URL 模板中的占位符替换为实际值，并按 queryMode 合并查询串，
// 返回最终要请求的上游 URL。
func ResolveTarget(tpl string, v *Vars, queryMode, rawQuery string) (string, error) {
	if v == nil {
		v = &Vars{}
	}
	if v.Path == nil {
		v.Path = map[string]string{}
	}
	pathTpl, queryTpl := tpl, ""
	if i := strings.Index(tpl, "?"); i >= 0 {
		pathTpl, queryTpl = tpl[:i], tpl[i+1:]
	}

	sub := func(part string, inQuery bool) (string, error) {
		var subErr error
		out := tplRe.ReplaceAllStringFunc(part, func(m string) string {
			if subErr != nil {
				return ""
			}
			inner := m[1 : len(m)-1]
			val, err := lookupVar(inner, v)
			if err != nil {
				subErr = err
				return ""
			}
			if strings.HasPrefix(inner, "*") {
				return val // 通配变量为路径本身，不转义
			}
			if inQuery {
				return url.QueryEscape(val)
			}
			return url.PathEscape(val)
		})
		if subErr != nil {
			return "", subErr
		}
		return out, nil
	}

	pathPart, err := sub(pathTpl, false)
	if err != nil {
		return "", err
	}
	queryPart, err := sub(queryTpl, true)
	if err != nil {
		return "", err
	}

	finalQ := url.Values{}
	switch queryMode {
	case "", "merge", "template":
		if queryPart != "" {
			qv, err := url.ParseQuery(queryPart)
			if err != nil {
				return "", fmt.Errorf("目标URL查询串无效: %w", err)
			}
			for k, vs := range qv {
				for _, s := range vs {
					finalQ.Add(k, s)
				}
			}
		}
	}
	if queryMode == "" || queryMode == "merge" || queryMode == "passthrough" {
		if rawQuery != "" {
			qv, err := url.ParseQuery(rawQuery)
			if err != nil {
				return "", fmt.Errorf("请求查询串无效: %w", err)
			}
			for k, vs := range qv { // 请求参数覆盖模板中的同名参数
				finalQ.Del(k)
				for _, s := range vs {
					finalQ.Add(k, s)
				}
			}
		}
	}

	out := pathPart
	if enc := finalQ.Encode(); enc != "" {
		out += "?" + enc
	}
	u, err := url.Parse(out)
	if err != nil {
		return "", fmt.Errorf("目标URL无效: %w", err)
	}
	if u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("目标URL必须包含协议与主机，例如 http://localhost:3000")
	}
	return out, nil
}

// validMethod 基础 HTTP 方法校验；新规则校验在 validate2.go 中。
func validMethod(m string) bool {
	if m == "" {
		return false
	}
	for _, c := range m {
		if !((c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}
