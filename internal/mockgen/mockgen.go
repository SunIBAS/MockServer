package mockgen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxArrayLen = 1000
	maxDepth    = 32
)

// Options 控制模板渲染行为。
type Options struct {
	Seed int64 // 非 0 时使用固定随机种子（便于测试与可复现预览）
	Now  time.Time
}

// PlaceholderDoc 描述一个内置占位符，供 /admin/api/ai/schema 与文档共用。
type PlaceholderDoc struct {
	Name        string `json:"name"`
	Example     string `json:"example"`
	Description string `json:"description"`
}

// SupportedPlaceholders 返回全部内置占位符说明。
func SupportedPlaceholders() []PlaceholderDoc {
	return []PlaceholderDoc{
		{Name: "@uuid", Example: "@uuid", Description: "随机 UUID v4"},
		{Name: "@guid", Example: "@guid", Description: "同 @uuid"},
		{Name: "@id", Example: "@id", Description: "18 位随机数字 ID 字符串"},
		{Name: "@increment", Example: "@increment 或 @increment(10)", Description: "本次渲染内递增整数"},
		{Name: "@cname", Example: "@cname", Description: "随机中文姓名"},
		{Name: "@name", Example: "@name", Description: "随机英文姓名"},
		{Name: "@username", Example: "@username", Description: "随机登录用户名"},
		{Name: "@email", Example: "@email", Description: "随机邮箱地址"},
		{Name: "@phone", Example: "@phone", Description: "随机 11 位中国大陆手机号（同 @mobile）"},
		{Name: "@ctitle", Example: "@ctitle 或 @ctitle(4,10)", Description: "随机中文标题"},
		{Name: "@title", Example: "@title 或 @title(2,5)", Description: "随机英文标题"},
		{Name: "@csentence", Example: "@csentence", Description: "随机中文句子"},
		{Name: "@sentence", Example: "@sentence", Description: "随机英文句子"},
		{Name: "@cparagraph", Example: "@cparagraph", Description: "随机中文段落"},
		{Name: "@paragraph", Example: "@paragraph", Description: "随机英文段落"},
		{Name: "@int", Example: "@int(1,100)", Description: "指定范围随机整数（同 @integer）"},
		{Name: "@natural", Example: "@natural(0,1000)", Description: "非负随机整数"},
		{Name: "@float", Example: "@float(1,100,2)", Description: "指定范围与小数位数的随机浮点数"},
		{Name: "@bool", Example: "@bool", Description: "随机布尔值（同 @boolean）"},
		{Name: "@now", Example: "@now", Description: "当前时间 YYYY-MM-DD HH:MM:SS"},
		{Name: "@iso_now", Example: "@iso_now", Description: "当前 ISO 8601 UTC 时间 YYYY-MM-DDTHH:MM:SSZ"},
		{Name: "@iso", Example: "@iso", Description: "近一年内随机 ISO 8601 UTC 时间"},
		{Name: "@datetime", Example: "@datetime", Description: "近一年内随机时间 YYYY-MM-DD HH:MM:SS"},
		{Name: "@date", Example: "@date", Description: "近一年内随机日期 YYYY-MM-DD"},
		{Name: "@date_ago", Example: "@date_ago(7)", Description: "N 天前的日期 YYYY-MM-DD（可选第二参数 iso/datetime）"},
		{Name: "@date_range", Example: "@date_range 或 @date_range(-30,0)", Description: "默认近 30 天内随机日期；也可传天数范围或起止日期 YYYY-MM-DD"},
		{Name: "@time", Example: "@time", Description: "随机时分秒 HH:MM:SS"},
		{Name: "@timestamp", Example: "@timestamp", Description: "当前 Unix 毫秒时间戳"},
		{Name: "@url", Example: "@url", Description: "随机 HTTP(S) URL"},
		{Name: "@domain", Example: "@domain", Description: "随机域名"},
		{Name: "@ip", Example: "@ip", Description: "随机 IPv4 地址（同 @ipv4）"},
		{Name: "@province", Example: "@province", Description: "随机中国省份"},
		{Name: "@city", Example: "@city", Description: "随机中国城市"},
		{Name: "@address", Example: "@address", Description: "随机中文地址"},
		{Name: "@color", Example: "@color", Description: "随机十六进制颜色 #RRGGBB（同 @hex）"},
		{Name: "@image", Example: "@image(200x120,#4f46e5,Demo)", Description: "离线可用的 SVG Data URI 占位图"},
		{Name: "@pick", Example: "@pick(pending,paid,done)", Description: "从参数列表中随机选一项"},
	}
}

// RenderJSON 把 JSON 模板字节渲染为格式化后的 JSON 字节。
func RenderJSON(raw []byte, vars map[string]string, opts Options) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("模板内容为空")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var tpl any
	if err := dec.Decode(&tpl); err != nil {
		return nil, fmt.Errorf("模板不是合法 JSON: %w", err)
	}
	out, err := Render(tpl, vars, opts)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

// Render 把已解码的 JSON 模板对象渲染为真实数据。
func Render(template any, vars map[string]string, opts Options) (any, error) {
	e := newEngine(vars, opts)
	return e.eval(template, 0, 0)
}

// RenderText 渲染纯文本模板（支持 ${var}、${var|default} 与 @placeholder）。
func RenderText(text string, vars map[string]string, opts Options) string {
	e := newEngine(vars, opts)
	v := e.evalString(text)
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

type engine struct {
	rng  *rand.Rand
	vars map[string]string
	now  time.Time
	seq  int64
}

var (
	seedMu  sync.Mutex
	seedSeq uint64
)

func newEngine(vars map[string]string, opts Options) *engine {
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	var s1, s2 uint64
	if opts.Seed != 0 {
		s1 = uint64(opts.Seed)
		s2 = uint64(opts.Seed) ^ 0x9e3779b97f4a7c15
	} else {
		seedMu.Lock()
		seedSeq++
		seq := seedSeq
		seedMu.Unlock()
		s1 = uint64(time.Now().UnixNano())
		s2 = seq*0x9e3779b97f4a7c15 + 0xbf58476d1ce4e5b9
	}
	return &engine{
		rng:  rand.New(rand.NewPCG(s1, s2)),
		vars: vars,
		now:  now,
	}
}

func (e *engine) eval(v any, depth int, itemIdx int) (any, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("模板嵌套层数超过上限 %d", maxDepth)
	}
	switch val := v.(type) {
	case map[string]any:
		return e.evalObject(val, depth, itemIdx)
	case []any:
		out := make([]any, len(val))
		for i, elem := range val {
			r, err := e.eval(elem, depth+1, i)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	case string:
		return e.evalString(val), nil
	case json.Number:
		return normalizeNumber(val), nil
	default:
		return val, nil
	}
}

func (e *engine) evalObject(obj map[string]any, depth int, itemIdx int) (map[string]any, error) {
	out := make(map[string]any, len(obj))
	for rawKey, rawVal := range obj {
		name, rule, hasRule := strings.Cut(rawKey, "|")
		if !hasRule || strings.TrimSpace(rule) == "" {
			v, err := e.eval(rawVal, depth+1, itemIdx)
			if err != nil {
				return nil, err
			}
			out[rawKey] = v
			continue
		}
		v, err := e.applyRule(strings.TrimSpace(rule), rawVal, depth+1, itemIdx)
		if err != nil {
			return nil, fmt.Errorf("字段 %q 规则 %q 错误: %w", name, rule, err)
		}
		out[name] = v
	}
	return out, nil
}

func (e *engine) applyRule(rule string, rawVal any, depth int, itemIdx int) (any, error) {
	switch val := rawVal.(type) {
	case []any:
		return e.applyArrayRule(rule, val, depth)
	case string:
		return e.applyStringRule(rule, val)
	case bool:
		return e.applyBoolRule(rule, val)
	case json.Number:
		return e.applyNumberRule(rule, normalizeNumber(val), itemIdx)
	case float64:
		return e.applyNumberRule(rule, val, itemIdx)
	case int:
		return e.applyNumberRule(rule, float64(val), itemIdx)
	case int64:
		return e.applyNumberRule(rule, float64(val), itemIdx)
	case map[string]any:
		return e.applyObjectRule(rule, val, depth)
	default:
		return e.eval(rawVal, depth, itemIdx)
	}
}

func (e *engine) applyArrayRule(rule string, arr []any, depth int) (any, error) {
	if len(arr) == 0 {
		return []any{}, nil
	}
	// rule == "1": 随机挑选 1 个元素（返回该元素本身，Mock.js 经典语法）
	if rule == "1" {
		pick := arr[e.rng.IntN(len(arr))]
		return e.eval(pick, depth, 0)
	}
	// count 或 min-max：重复生成数组
	n, err := e.parseCount(rule)
	if err != nil {
		return nil, err
	}
	if n > maxArrayLen {
		n = maxArrayLen
	}
	// 如果模板数组只有 1 项，重复渲染该项 n 次（最常见：list|10: [{...}]）
	// 如果模板数组有多项，按 Mock.js 语义重复整个数组 n 次或随机拼接；为了直观，
	// 当 len(arr) == 1 时生成 n 项，当 len(arr) > 1 时循环取项共生成 n 项。
	out := make([]any, 0, n)
	for i := 0; i < n; i++ {
		elem := arr[i%len(arr)]
		v, err := e.eval(elem, depth, i)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (e *engine) applyObjectRule(rule string, obj map[string]any, depth int) (any, error) {
	n, err := e.parseCount(rule)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	if n >= len(keys) {
		return e.evalObject(obj, depth, 0)
	}
	e.rng.Shuffle(len(keys), func(i, j int) { keys[i], keys[j] = keys[j], keys[i] })
	sub := make(map[string]any, n)
	for _, k := range keys[:n] {
		sub[k] = obj[k]
	}
	return e.evalObject(sub, depth, 0)
}

func (e *engine) applyStringRule(rule string, s string) (any, error) {
	n, err := e.parseCount(rule)
	if err != nil {
		return nil, err
	}
	if n > maxArrayLen {
		n = maxArrayLen
	}
	base := e.evalString(s)
	str, ok := base.(string)
	if !ok {
		str = fmt.Sprint(base)
	}
	return strings.Repeat(str, n), nil
}

func (e *engine) applyBoolRule(rule string, b bool) (any, error) {
	if rule == "1" {
		return e.rng.IntN(2) == 0, nil
	}
	if left, right, ok := strings.Cut(rule, "-"); ok {
		a, err1 := strconv.Atoi(strings.TrimSpace(left))
		c, err2 := strconv.Atoi(strings.TrimSpace(right))
		if err1 != nil || err2 != nil || a < 0 || c < 0 || a+c == 0 {
			return nil, fmt.Errorf("无效布尔权重 %q", rule)
		}
		if e.rng.IntN(a+c) < a {
			return b, nil
		}
		return !b, nil
	}
	return b, nil
}

func (e *engine) applyNumberRule(rule string, base any, itemIdx int) (any, error) {
	// 自增：+1 / +10
	if strings.HasPrefix(rule, "+") {
		step, err := strconv.ParseInt(strings.TrimPrefix(rule, "+"), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("无效步长 %q", rule)
		}
		start := toInt64(base)
		return start + int64(itemIdx)*step, nil
	}
	// 小数：min-max.dmin-dmax 或 min-max.dcount
	if intPart, decPart, hasDot := strings.Cut(rule, "."); hasDot {
		lo, hi, err := parseIntRange(intPart)
		if err != nil {
			return nil, err
		}
		dmin, dmax, err := parseIntRange(decPart)
		if err != nil {
			return nil, err
		}
		if dmin < 0 {
			dmin = 0
		}
		if dmax > 8 {
			dmax = 8
		}
		digits := dmin
		if dmax > dmin {
			digits = dmin + e.rng.IntN(dmax-dmin+1)
		}
		val := float64(lo) + e.rng.Float64()*float64(hi-lo)
		pow := math.Pow10(digits)
		return math.Round(val*pow) / pow, nil
	}
	// 整数范围：min-max
	lo, hi, err := parseIntRange(rule)
	if err != nil {
		return nil, err
	}
	if hi == lo {
		return int64(lo), nil
	}
	return int64(lo) + int64(e.rng.IntN(hi-lo+1)), nil
}

func (e *engine) parseCount(rule string) (int, error) {
	if strings.Contains(rule, "${") {
		rule = varExprRe.ReplaceAllStringFunc(rule, func(tok string) string {
			sm := varExprRe.FindStringSubmatch(tok)
			val, _ := e.resolveVarExpr(sm[1], sm[2])
			return fmt.Sprint(val)
		})
	}
	lo, hi, err := parseIntRange(rule)
	if err != nil {
		return 0, err
	}
	if lo < 0 {
		lo = 0
	}
	if hi < lo {
		hi = lo
	}
	if hi == lo {
		return lo, nil
	}
	return lo + e.rng.IntN(hi-lo+1), nil
}

func parseIntRange(s string) (int, int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, 0, fmt.Errorf("范围为空")
	}
	// 处理负数起点，如 -10-20
	idx := strings.Index(s[1:], "-")
	if idx < 0 {
		v, err := strconv.Atoi(s)
		if err != nil {
			return 0, 0, fmt.Errorf("无效数字 %q", s)
		}
		return v, v, nil
	}
	idx++ // 还原相对于 s 的位置
	lo, err1 := strconv.Atoi(strings.TrimSpace(s[:idx]))
	hi, err2 := strconv.Atoi(strings.TrimSpace(s[idx+1:]))
	if err1 != nil || err2 != nil {
		return 0, 0, fmt.Errorf("无效范围 %q", s)
	}
	if hi < lo {
		lo, hi = hi, lo
	}
	return lo, hi, nil
}

func normalizeNumber(n json.Number) any {
	if i, err := n.Int64(); err == nil {
		return i
	}
	if f, err := n.Float64(); err == nil {
		return f
	}
	return n.String()
}

func toInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case float64:
		return int64(x)
	case json.Number:
		i, _ := x.Int64()
		return i
	default:
		return 0
	}
}

// ${var}、${var|default}、${int:var|1}、${bool:var|true}、${float:var|1.5}
var varExprRe = regexp.MustCompile(`\$\{([A-Za-z0-9_:]+)(?:\|([^}]*))?\}`)

// @name 或 @name(arg1, arg2)
var placeholderRe = regexp.MustCompile(`@([a-zA-Z][a-zA-Z0-9_]*)(?:\(([^)]*)\))?`)

func (e *engine) evalString(s string) any {
	trimmed := strings.TrimSpace(s)

	// 1) 整个字符串是单个类型化变量表达式，如 "${int:page|1}" 或 "${bool:ok|true}"
	if m := varExprRe.FindStringSubmatchIndex(trimmed); m != nil && m[0] == 0 && m[1] == len(trimmed) {
		val, typed := e.resolveVarExpr(trimmed[m[2]:m[3]], submatch(trimmed, m[4], m[5]))
		if typed {
			return val
		}
		s = fmt.Sprint(val)
		trimmed = strings.TrimSpace(s)
	} else if strings.Contains(s, "${") {
		s = varExprRe.ReplaceAllStringFunc(s, func(tok string) string {
			sm := varExprRe.FindStringSubmatch(tok)
			val, _ := e.resolveVarExpr(sm[1], sm[2])
			return fmt.Sprint(val)
		})
		trimmed = strings.TrimSpace(s)
	}

	// 2) 整个字符串是单个占位符，如 "@int(1,100)" 或 "@bool"，保留其原始类型（数字/布尔）
	if m := placeholderRe.FindStringSubmatchIndex(trimmed); m != nil && m[0] == 0 && m[1] == len(trimmed) {
		name := strings.ToLower(trimmed[m[2]:m[3]])
		args := submatch(trimmed, m[4], m[5])
		if val, ok := e.evalPlaceholder(name, args); ok {
			return val
		}
		return s
	}

	// 3) 字符串内嵌多个占位符，如 "用户-@cname-@int(10,99)"
	if strings.Contains(s, "@") {
		return placeholderRe.ReplaceAllStringFunc(s, func(tok string) string {
			sm := placeholderRe.FindStringSubmatch(tok)
			if val, ok := e.evalPlaceholder(strings.ToLower(sm[1]), sm[2]); ok {
				return fmt.Sprint(val)
			}
			return tok
		})
	}
	return s
}

func submatch(s string, start, end int) string {
	if start < 0 || end < 0 {
		return ""
	}
	return s[start:end]
}

func (e *engine) resolveVarExpr(key, def string) (any, bool) {
	typ := ""
	name := key
	if prefix, rest, ok := strings.Cut(key, ":"); ok {
		typ = strings.ToLower(prefix)
		name = rest
	}
	raw := ""
	if e.vars != nil {
		raw = e.vars[name]
	}
	if raw == "" {
		raw = def
	}
	switch typ {
	case "int", "integer":
		if n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err == nil {
			return n, true
		}
		return int64(0), true
	case "float", "number":
		if f, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil {
			return f, true
		}
		return float64(0), true
	case "bool", "boolean":
		b, _ := strconv.ParseBool(strings.TrimSpace(raw))
		return b, true
	default:
		return raw, false
	}
}

func (e *engine) evalPlaceholder(name, rawArgs string) (any, bool) {
	args := splitArgs(rawArgs)
	switch name {
	case "uuid", "guid":
		return e.genUUID(), true
	case "id":
		return e.genNumericID(18), true
	case "increment", "inc":
		step := int64(1)
		if len(args) > 0 {
			if n, err := strconv.ParseInt(args[0], 10, 64); err == nil {
				step = n
			}
		}
		e.seq += step
		return e.seq, true
	case "cname":
		return cnSurnames[e.rng.IntN(len(cnSurnames))] + cnGivenNames[e.rng.IntN(len(cnGivenNames))], true
	case "name":
		return enFirstNames[e.rng.IntN(len(enFirstNames))] + " " + enLastNames[e.rng.IntN(len(enLastNames))], true
	case "username":
		first := strings.ToLower(enFirstNames[e.rng.IntN(len(enFirstNames))])
		return fmt.Sprintf("%s_%03d", first, e.rng.IntN(1000)), true
	case "email":
		first := strings.ToLower(enFirstNames[e.rng.IntN(len(enFirstNames))])
		dom := emailDomains[e.rng.IntN(len(emailDomains))]
		return fmt.Sprintf("%s%d@%s", first, 10+e.rng.IntN(990), dom), true
	case "phone", "mobile":
		prefix := mobilePrefixes[e.rng.IntN(len(mobilePrefixes))]
		return fmt.Sprintf("%s%08d", prefix, e.rng.IntN(100000000)), true
	case "cword":
		n := e.argRange(args, 1, 1)
		return e.genCNChars(n), true
	case "word":
		return enWords[e.rng.IntN(len(enWords))], true
	case "ctitle":
		n := e.argRange(args, 4, 10)
		return e.genCNChars(n), true
	case "title":
		n := e.argRange(args, 2, 5)
		return e.genENWords(n, true), true
	case "csentence":
		n := e.argRange(args, 10, 22)
		return e.genCNChars(n) + "。", true
	case "sentence":
		n := e.argRange(args, 6, 14)
		return e.genENWords(n, false) + ".", true
	case "cparagraph":
		cnt := e.argRange(args, 2, 4)
		parts := make([]string, cnt)
		for i := range parts {
			parts[i] = e.genCNChars(10+e.rng.IntN(14)) + "。"
		}
		return strings.Join(parts, ""), true
	case "paragraph":
		cnt := e.argRange(args, 2, 4)
		parts := make([]string, cnt)
		for i := range parts {
			parts[i] = e.genENWords(7+e.rng.IntN(8), false) + "."
		}
		return strings.Join(parts, " "), true
	case "int", "integer":
		lo, hi := int64(0), int64(100)
		if len(args) >= 1 {
			if v, err := strconv.ParseInt(args[0], 10, 64); err == nil {
				lo = v
				hi = v + 100
			}
		}
		if len(args) >= 2 {
			if v, err := strconv.ParseInt(args[1], 10, 64); err == nil {
				hi = v
			}
		}
		if hi < lo {
			lo, hi = hi, lo
		}
		if hi == lo {
			return lo, true
		}
		return lo + int64(e.rng.Int64N(hi-lo+1)), true
	case "natural":
		lo, hi := int64(0), int64(1000)
		if len(args) >= 1 {
			if v, err := strconv.ParseInt(args[0], 10, 64); err == nil && v >= 0 {
				lo = v
			}
		}
		if len(args) >= 2 {
			if v, err := strconv.ParseInt(args[1], 10, 64); err == nil && v >= lo {
				hi = v
			}
		}
		if hi == lo {
			return lo, true
		}
		return lo + e.rng.Int64N(hi-lo+1), true
	case "float":
		lo, hi, digits := 0.0, 100.0, 2
		if len(args) >= 1 {
			if v, err := strconv.ParseFloat(args[0], 64); err == nil {
				lo = v
			}
		}
		if len(args) >= 2 {
			if v, err := strconv.ParseFloat(args[1], 64); err == nil {
				hi = v
			}
		}
		if len(args) >= 3 {
			if v, err := strconv.Atoi(args[2]); err == nil && v >= 0 && v <= 8 {
				digits = v
			}
		}
		if hi < lo {
			lo, hi = hi, lo
		}
		val := lo + e.rng.Float64()*(hi-lo)
		pow := math.Pow10(digits)
		return math.Round(val*pow) / pow, true
	case "bool", "boolean":
		return e.rng.IntN(2) == 0, true
	case "now":
		return e.now.Format("2006-01-02 15:04:05"), true
	case "iso_now":
		return e.now.UTC().Format(time.RFC3339), true
	case "iso":
		t := e.now.UTC().Add(-time.Duration(e.rng.Int64N(365*24*3600)) * time.Second)
		return t.Format(time.RFC3339), true
	case "datetime":
		t := e.now.Add(-time.Duration(e.rng.Int64N(365*24*3600)) * time.Second)
		return t.Format("2006-01-02 15:04:05"), true
	case "date":
		t := e.now.Add(-time.Duration(e.rng.Int64N(365*24*3600)) * time.Second)
		return t.Format("2006-01-02"), true
	case "date_ago":
		days := int64(0)
		if len(args) >= 1 {
			if n, err := strconv.ParseInt(strings.TrimSuffix(strings.ToLower(args[0]), "d"), 10, 64); err == nil {
				days = n
			}
		}
		t := e.now.AddDate(0, 0, -int(days))
		format := ""
		if len(args) >= 2 {
			format = strings.ToLower(strings.TrimSpace(args[1]))
		}
		switch format {
		case "iso", "rfc3339":
			return t.UTC().Format(time.RFC3339), true
		case "datetime":
			return t.Format("2006-01-02 15:04:05"), true
		default:
			return t.Format("2006-01-02"), true
		}
	case "date_range":
		start := e.now.AddDate(0, 0, -29)
		end := e.now
		switch len(args) {
		case 1:
			if n, err := strconv.Atoi(strings.TrimSpace(args[0])); err == nil && n > 0 {
				start = e.now.AddDate(0, 0, -(n - 1))
			}
		case 2:
			if a, ok := e.parseDateArg(args[0]); ok {
				start = a
			}
			if b, ok := e.parseDateArg(args[1]); ok {
				end = b
			}
		}
		sd := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, start.Location())
		ed := time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, end.Location())
		if ed.Before(sd) {
			sd, ed = ed, sd
		}
		spanDays := int64(ed.Sub(sd)/(24*time.Hour)) + 1
		offset := int64(0)
		if spanDays > 1 {
			offset = e.rng.Int64N(spanDays)
		}
		return sd.AddDate(0, 0, int(offset)).Format("2006-01-02"), true
	case "time":
		return fmt.Sprintf("%02d:%02d:%02d", e.rng.IntN(24), e.rng.IntN(60), e.rng.IntN(60)), true
	case "timestamp":
		return e.now.UnixMilli(), true
	case "domain":
		return enWords[e.rng.IntN(len(enWords))] + ".example.com", true
	case "url":
		return "https://" + enWords[e.rng.IntN(len(enWords))] + ".example.com/" + enWords[e.rng.IntN(len(enWords))], true
	case "ip", "ipv4":
		return fmt.Sprintf("%d.%d.%d.%d", 10+e.rng.IntN(200), e.rng.IntN(256), e.rng.IntN(256), 1+e.rng.IntN(254)), true
	case "province":
		return cnProvinces[e.rng.IntN(len(cnProvinces))], true
	case "city":
		return cnCities[e.rng.IntN(len(cnCities))], true
	case "address":
		p := cnProvinces[e.rng.IntN(len(cnProvinces))]
		c := cnCities[e.rng.IntN(len(cnCities))]
		return fmt.Sprintf("%s%s%s路%d号", p, c, e.genCNChars(2), 1+e.rng.IntN(299)), true
	case "color", "hex":
		return fmt.Sprintf("#%06x", e.rng.IntN(0x1000000)), true
	case "image":
		return e.genImageDataURI(args), true
	case "pick":
		if len(args) == 0 {
			return "", true
		}
		return args[e.rng.IntN(len(args))], true
	default:
		return nil, false
	}
}

func (e *engine) parseDateArg(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	if layout := "2006-01-02"; len(s) == 10 {
		if t, err := time.ParseInLocation(layout, s, e.now.Location()); err == nil {
			return t, true
		}
	}
	if n, err := strconv.Atoi(s); err == nil {
		return e.now.AddDate(0, 0, n), true
	}
	return time.Time{}, false
}

func splitArgs(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		p = strings.Trim(p, `"'`)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (e *engine) argRange(args []string, defMin, defMax int) int {
	lo, hi := defMin, defMax
	if len(args) >= 1 {
		if v, err := strconv.Atoi(args[0]); err == nil && v > 0 {
			lo, hi = v, v
		}
	}
	if len(args) >= 2 {
		if v, err := strconv.Atoi(args[1]); err == nil && v >= lo {
			hi = v
		}
	}
	if hi > 200 {
		hi = 200
	}
	if hi <= lo {
		return lo
	}
	return lo + e.rng.IntN(hi-lo+1)
}

func (e *engine) genUUID() string {
	var b [16]byte
	for i := 0; i < 16; i++ {
		b[i] = byte(e.rng.IntN(256))
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func (e *engine) genNumericID(n int) string {
	var b strings.Builder
	b.Grow(n)
	b.WriteByte(byte('1' + e.rng.IntN(9)))
	for i := 1; i < n; i++ {
		b.WriteByte(byte('0' + e.rng.IntN(10)))
	}
	return b.String()
}

func (e *engine) genCNChars(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteRune(cnPool[e.rng.IntN(len(cnPool))])
	}
	return b.String()
}

func (e *engine) genENWords(n int, titleCase bool) string {
	parts := make([]string, n)
	for i := 0; i < n; i++ {
		w := enWords[e.rng.IntN(len(enWords))]
		if titleCase || i == 0 {
			w = strings.ToUpper(w[:1]) + w[1:]
		}
		parts[i] = w
	}
	return strings.Join(parts, " ")
}

func (e *engine) genImageDataURI(args []string) string {
	w, h := 200, 120
	bg := fmt.Sprintf("#%06x", 0x303030+e.rng.IntN(0x909090))
	text := ""
	if len(args) >= 1 {
		if a, b, ok := strings.Cut(strings.ToLower(args[0]), "x"); ok {
			if ww, err := strconv.Atoi(a); err == nil && ww > 0 && ww <= 2000 {
				w = ww
			}
			if hh, err := strconv.Atoi(b); err == nil && hh > 0 && hh <= 2000 {
				h = hh
			}
		}
	}
	if len(args) >= 2 && args[1] != "" {
		bg = args[1]
	}
	if len(args) >= 3 && args[2] != "" {
		text = args[2]
	}
	if text == "" {
		text = fmt.Sprintf("%dx%d", w, h)
	}
	svg := fmt.Sprintf(
		`<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d"><rect width="100%%" height="100%%" fill="%s"/><text x="50%%" y="50%%" dominant-baseline="middle" text-anchor="middle" fill="#ffffff" font-family="sans-serif" font-size="16">%s</text></svg>`,
		w, h, bg, text,
	)
	return "data:image/svg+xml;utf8," + url.PathEscape(svg)
}

var (
	cnSurnames     = []string{"王", "李", "张", "刘", "陈", "杨", "黄", "赵", "吴", "周", "徐", "孙", "马", "朱", "胡", "林", "郭", "何", "高", "罗"}
	cnGivenNames   = []string{"伟", "芳", "娜", "敏", "静", "磊", "洋", "勇", "艳", "杰", "明", "秀英", "子轩", "梓涵", "宇航", "思琪", "嘉豪", "雨桐", "欣怡", "浩然"}
	enFirstNames   = []string{"Alice", "Bob", "Carol", "David", "Emma", "Frank", "Grace", "Henry", "Ivy", "Jack", "Kate", "Leo", "Mia", "Noah", "Olivia", "Paul"}
	enLastNames    = []string{"Smith", "Johnson", "Brown", "Taylor", "Miller", "Wilson", "Moore", "Clark", "Lewis", "Walker", "Hall", "Young", "King", "Wright"}
	emailDomains   = []string{"example.com", "mock.dev", "demo.org", "test.cn"}
	mobilePrefixes = []string{"138", "139", "136", "137", "150", "151", "158", "186", "188", "189"}
	cnProvinces    = []string{"北京市", "上海市", "广东省", "浙江省", "江苏省", "四川省", "湖北省", "山东省", "福建省", "重庆市"}
	cnCities       = []string{"朝阳区", "浦东新区", "深圳市", "杭州市", "南京市", "成都市", "武汉市", "青岛市", "厦门市", "渝北区"}
	enWords        = []string{"alpha", "beta", "cloud", "data", "edge", "flow", "grid", "hub", "index", "kernel", "link", "metric", "node", "order", "panel", "query", "route", "service", "task", "user", "view", "worker"}
	cnPool         = []rune("天地人和山水风云光明安康盛世创新智联数智服务管理平台系统接口数据任务用户订单配置详情状态列表")
)
