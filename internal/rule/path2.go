package rule

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// PathSegment 一个路径段的匹配器。
type PathSegment struct {
	Raw      string
	Regex    *regexp.Regexp
	VarNames []string
}

// PathPattern 新式路径模板，如 /api/${name}/${*rest}。
type PathPattern struct {
	Raw          string
	Segments     []PathSegment
	CatchAll     bool
	CatchAllName string
	Vars         []string
}

// CompilePathTemplate 编译 ${var} / ${*rest} 路径模板。
func CompilePathTemplate(s string) (*PathPattern, error) {
	if s == "" || !strings.HasPrefix(s, "/") {
		return nil, fmt.Errorf("路径必须以 / 开头")
	}
	p := &PathPattern{Raw: s}
	body := strings.Trim(s, "/")
	if body == "" {
		return p, nil
	}
	parts := strings.Split(body, "/")
	for i, part := range parts {
		if part == "" {
			return nil, fmt.Errorf("路径中不允许出现连续或末尾的 /")
		}
		toks, err := ParseTemplate(part)
		if err != nil {
			return nil, err
		}
		catch := false
		for _, t := range toks {
			if t.CatchAll {
				catch = true
			}
		}
		if catch {
			if len(toks) != 1 || toks[0].Var == "" {
				return nil, fmt.Errorf("通配变量 ${*name} 必须独占一个路径段")
			}
			if i != len(parts)-1 {
				return nil, fmt.Errorf("通配变量 ${*%s} 必须位于路径末尾", toks[0].Var)
			}
			p.CatchAll = true
			p.CatchAllName = toks[0].Var
			p.Vars = append(p.Vars, toks[0].Var)
			continue
		}
		seg := PathSegment{Raw: part}
		var pat strings.Builder
		pat.WriteString("(?s)^")
		prevVar := false
		for _, t := range toks {
			if t.Var == "" {
				pat.WriteString(regexp.QuoteMeta(t.Literal))
				prevVar = false
				continue
			}
			if prevVar {
				return nil, fmt.Errorf("路径段 %q 中两个变量之间需要至少一个分隔字符", part)
			}
			if t.CatchAll {
				return nil, fmt.Errorf("通配变量必须独占一个路径段")
			}
			pat.WriteString("(.+?)")
			seg.VarNames = append(seg.VarNames, t.Var)
			p.Vars = append(p.Vars, t.Var)
			prevVar = true
		}
		pat.WriteString("$")
		re, err := regexp.Compile(pat.String())
		if err != nil {
			return nil, err
		}
		seg.Regex = re
		p.Segments = append(p.Segments, seg)
	}
	return p, nil
}

// pathPatternCache 进程内路径模板编译缓存：模板字符串 → 已编译的正则。
// PathPattern 一旦编译完成即只读，可安全地被多个请求并发共享。
var pathPatternCache struct {
	sync.Mutex
	m map[string]*PathPattern
}

// maxPathPatternCache 缓存条目上限；超过后整体重置，避免规则频繁变更导致内存无限增长。
const maxPathPatternCache = 2048

// CompilePathTemplateCached 带缓存的 CompilePathTemplate：
// 同一模板只编译一次，避免每个代理请求都重新编译正则。
func CompilePathTemplateCached(s string) (*PathPattern, error) {
	pathPatternCache.Lock()
	if p, ok := pathPatternCache.m[s]; ok {
		pathPatternCache.Unlock()
		return p, nil
	}
	pathPatternCache.Unlock()

	p, err := CompilePathTemplate(s)
	if err != nil {
		return nil, err
	}
	pathPatternCache.Lock()
	if pathPatternCache.m == nil || len(pathPatternCache.m) >= maxPathPatternCache {
		pathPatternCache.m = map[string]*PathPattern{}
	}
	pathPatternCache.m[s] = p
	pathPatternCache.Unlock()
	return p, nil
}

// NameValue 一个路径变量取值。
type NameValue struct {
	Name  string
	Value string
}

// MatchValues 匹配路径并返回变量列表。
func (p *PathPattern) MatchValues(path string) ([]NameValue, bool) {
	clean := strings.Trim(path, "/")
	var parts []string
	if clean != "" {
		parts = strings.Split(clean, "/")
	}
	if p.CatchAll {
		fixed := len(p.Segments)
		if len(parts) < fixed {
			return nil, false
		}
		var out []NameValue
		for i, seg := range p.Segments {
			nv, ok := matchSegment(seg, parts[i])
			if !ok {
				return nil, false
			}
			out = append(out, nv...)
		}
		rest := ""
		if len(parts) > fixed {
			rest = strings.Join(parts[fixed:], "/")
		}
		out = append(out, NameValue{Name: p.CatchAllName, Value: rest})
		return out, true
	}
	if len(parts) != len(p.Segments) {
		return nil, false
	}
	var out []NameValue
	for i, seg := range p.Segments {
		nv, ok := matchSegment(seg, parts[i])
		if !ok {
			return nil, false
		}
		out = append(out, nv...)
	}
	return out, true
}

func matchSegment(seg PathSegment, part string) ([]NameValue, bool) {
	if len(seg.VarNames) == 0 {
		return nil, seg.Regex.MatchString(part)
	}
	m := seg.Regex.FindStringSubmatch(part)
	if m == nil {
		return nil, false
	}
	out := make([]NameValue, 0, len(seg.VarNames))
	for i, name := range seg.VarNames {
		if i+1 >= len(m) {
			return nil, false
		}
		out = append(out, NameValue{Name: name, Value: m[i+1]})
	}
	return out, true
}

// Match 匹配并返回变量 map（同变量多次出现时后者覆盖前者，仅用于简单场景）。
func (p *PathPattern) Match(path string) (map[string]string, bool) {
	nvs, ok := p.MatchValues(path)
	if !ok {
		return nil, false
	}
	out := map[string]string{}
	for _, nv := range nvs {
		out[nv.Name] = nv.Value
	}
	return out, true
}

// MatchInto 匹配并把变量写入 Bindings，同名变量值必须一致。
func (p *PathPattern) MatchInto(path string, b *Bindings, prefix string) (bool, error) {
	nvs, ok := p.MatchValues(path)
	if !ok {
		return false, nil
	}
	for _, nv := range nvs {
		if err := b.Set(nv.Name, nv.Value, "string", prefix); err != nil {
			return false, err
		}
	}
	return true, nil
}
