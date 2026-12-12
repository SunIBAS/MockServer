package rule

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"mock_server/internal/store"
)

// DefaultKeyParts 未配置时的默认缓存 Key 组成：
// 方法 + 最终目标 URL（含路径变量与合并后的查询串）+ 请求体哈希。
var DefaultKeyParts = []store.KeyPart{
	{Source: "method"},
	{Source: "target_url"},
	{Source: "body"},
}

// KeyValue 缓存 Key 中一个组成部分的实际取值。
type KeyValue struct {
	Source    string `json:"source"`
	Name      string `json:"name,omitempty"`
	Value     string `json:"value"`
	Missing   bool   `json:"missing"`
	Required  bool   `json:"required"`
	Sensitive bool   `json:"sensitive,omitempty"` // 仅影响展示，Hash 仍使用原值
}

// BuildKeyValues 按规则配置从请求中提取各组成部分的取值。
func BuildKeyValues(parts []store.KeyPart, pathVars map[string]string, r *http.Request, body []byte, targetURL string) []KeyValue {
	out := make([]KeyValue, 0, len(parts))
	var (
		jsonFn   func(string) (string, bool)
		jsonInit bool
	)
	getJSON := func() func(string) (string, bool) {
		if !jsonInit {
			jsonInit = true
			jsonFn = JSONBodyLookup(body)
		}
		return jsonFn
	}
	for _, p := range parts {
		kv := KeyValue{Source: p.Source, Name: p.Name, Required: p.Required}
		switch p.Source {
		case "method":
			kv.Value = r.Method
		case "target_url":
			kv.Value = targetURL
		case "path":
			kv.Value = r.URL.Path
		case "path_var":
			if v, ok := pathVars[p.Name]; ok {
				kv.Value = v
			} else {
				kv.Missing = true
			}
		case "query":
			if p.Name == "*" {
				kv.Value = canonicalQuery(r.URL.RawQuery)
			} else if vs, ok := r.URL.Query()[p.Name]; ok && len(vs) > 0 {
				kv.Value = vs[0]
			} else {
				kv.Missing = true
			}
		case "header":
			if vs := r.Header.Values(p.Name); len(vs) > 0 {
				kv.Value = vs[0]
			} else {
				kv.Missing = true
			}
			kv.Sensitive = IsSensitiveHeader(p.Name)
		case "body":
			sum := sha256.Sum256(body)
			kv.Value = hex.EncodeToString(sum[:])
		case "body_json":
			if len(body) == 0 {
				kv.Missing = true
			} else if v, ok := getJSON()(p.Name); ok {
				kv.Value = v
			} else {
				kv.Missing = true
			}
		}
		out = append(out, kv)
	}
	return out
}

// HashKey 计算缓存的唯一 Key（以规则 ID 为前缀，规则之间天然隔离）。
func HashKey(ruleID string, kvs []KeyValue) string {
	h := sha256.New()
	h.Write([]byte(ruleID))
	for _, kv := range kvs {
		h.Write([]byte{0x1e})
		h.Write([]byte(kv.Value))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// KeyDisplay 生成可读的 Key 描述。
func KeyDisplay(kvs []KeyValue) string {
	var b strings.Builder
	for i, kv := range kvs {
		if i > 0 {
			b.WriteString(" | ")
		}
		var label string
		switch kv.Source {
		case "method", "target_url", "path", "body":
			label = kv.Source
		case "path_var":
			label = "path:" + kv.Name
		case "query":
			label = "query:" + kv.Name
		case "header":
			label = "header:" + kv.Name
		case "body_json":
			label = "json:" + kv.Name
		case "var":
			label = "var:" + kv.Name
		default:
			label = kv.Source
		}
		b.WriteString(label)
		b.WriteString("=")
		if kv.Sensitive || (kv.Source == "header" && IsSensitiveHeader(kv.Name)) {
			b.WriteString("***")
			continue
		}
		b.WriteString(truncate(kv.Value, 80))
	}
	return truncate(b.String(), 400)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func canonicalQuery(raw string) string {
	if raw == "" {
		return ""
	}
	qv, err := url.ParseQuery(raw)
	if err != nil {
		return raw
	}
	return qv.Encode()
}

// JSONBodyLookup 返回按点路径从 JSON 请求体中取值的函数（惰性解析，仅在首次取值时解析）。
func JSONBodyLookup(body []byte) func(string) (string, bool) {
	var root any
	parsed := false
	ok := true
	return func(path string) (string, bool) {
		if len(body) == 0 {
			return "", false
		}
		if !parsed {
			parsed = true
			if err := json.Unmarshal(body, &root); err != nil {
				ok = false
			}
		}
		if !ok {
			return "", false
		}
		cur := root
		for _, seg := range strings.Split(path, ".") {
			switch node := cur.(type) {
			case map[string]any:
				nv, exists := node[seg]
				if !exists {
					return "", false
				}
				cur = nv
			case []any:
				idx, err := strconv.Atoi(seg)
				if err != nil || idx < 0 || idx >= len(node) {
					return "", false
				}
				cur = node[idx]
			default:
				return "", false
			}
		}
		switch n := cur.(type) {
		case string:
			return n, true
		case float64:
			return strconv.FormatFloat(n, 'f', -1, 64), true
		case bool:
			return strconv.FormatBool(n), true
		case nil:
			return "", true
		default:
			b, err := json.Marshal(n)
			if err != nil {
				return "", false
			}
			return string(b), true
		}
	}
}
