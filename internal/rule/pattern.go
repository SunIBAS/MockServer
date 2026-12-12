package rule

import (
	"fmt"
	"regexp"
	"strings"
)

var varNameRe = regexp.MustCompile(`^\{(\*?)([A-Za-z_][A-Za-z0-9_]*)\}$`)

type segment struct {
	literal  string
	varName  string
	catchAll bool
}

// Pattern 编译后的本地路径匹配模式，如 /api/3000/{a}/{b}/{c} 或 /files/{*rest}。
type Pattern struct {
	Raw  string
	Vars []string // 按出现顺序的变量名
	segs []segment
}

// CompilePattern 编译路径模式。
// {name} 匹配单个路径段；{*name} 匹配末尾剩余全部路径（可为空），必须位于最后。
func CompilePattern(s string) (*Pattern, error) {
	if s == "" || !strings.HasPrefix(s, "/") {
		return nil, fmt.Errorf("路径必须以 / 开头")
	}
	p := &Pattern{Raw: s}
	body := strings.Trim(s, "/")
	if body == "" {
		return p, nil // 仅匹配根路径 /
	}
	parts := strings.Split(body, "/")
	for i, part := range parts {
		if part == "" {
			return nil, fmt.Errorf("路径中不允许出现连续或末尾的 /")
		}
		if m := varNameRe.FindStringSubmatch(part); m != nil {
			catchAll := m[1] == "*"
			name := m[2]
			if catchAll && i != len(parts)-1 {
				return nil, fmt.Errorf("通配变量 {*%s} 必须位于路径末尾", name)
			}
			for _, v := range p.Vars {
				if v == name {
					return nil, fmt.Errorf("变量 {%s} 重复定义", name)
				}
			}
			p.Vars = append(p.Vars, name)
			p.segs = append(p.segs, segment{varName: name, catchAll: catchAll})
		} else {
			if strings.ContainsAny(part, "{}?#") {
				return nil, fmt.Errorf("非法路径段 %q（占位符格式应为 {name}）", part)
			}
			p.segs = append(p.segs, segment{literal: part})
		}
	}
	return p, nil
}

// Match 尝试匹配请求路径（首尾 / 会被忽略），返回变量取值。
func (p *Pattern) Match(path string) (map[string]string, bool) {
	clean := strings.Trim(path, "/")
	vars := map[string]string{}
	if len(p.segs) == 0 {
		return vars, clean == ""
	}
	var parts []string
	if clean != "" {
		parts = strings.Split(clean, "/")
	}
	tail := p.segs[len(p.segs)-1]
	if tail.catchAll {
		if len(parts) < len(p.segs)-1 {
			return nil, false
		}
		for i, seg := range p.segs[:len(p.segs)-1] {
			if seg.varName != "" {
				if parts[i] == "" {
					return nil, false
				}
				vars[seg.varName] = parts[i]
			} else if seg.literal != parts[i] {
				return nil, false
			}
		}
		if len(parts) > len(p.segs)-1 {
			vars[tail.varName] = strings.Join(parts[len(p.segs)-1:], "/")
		} else {
			vars[tail.varName] = ""
		}
		return vars, true
	}
	if len(parts) != len(p.segs) {
		return nil, false
	}
	for i, seg := range p.segs {
		if seg.varName != "" {
			if parts[i] == "" {
				return nil, false
			}
			vars[seg.varName] = parts[i]
		} else if seg.literal != parts[i] {
			return nil, false
		}
	}
	return vars, true
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
