package rule

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"mock_server/internal/store"
)

// Token 是模板中的一段：Literal 或 ${Var}。
type Token struct {
	Literal  string
	Var      string
	CatchAll bool
}

var varNameRe2 = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ParseTemplate 解析 ${name} / ${*rest}，支持 $$ { 与 \${ 两种字面量转义。
func ParseTemplate(s string) ([]Token, error) {
	var out []Token
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			out = append(out, Token{Literal: lit.String()})
			lit.Reset()
		}
	}
	for i := 0; i < len(s); {
		if s[i] == '$' && i+2 < len(s) && s[i+1] == '$' && s[i+2] == '{' {
			lit.WriteString("${")
			i += 3
			continue
		}
		if s[i] == '\\' && i+2 < len(s) && s[i+1] == '$' && s[i+2] == '{' {
			lit.WriteString("${")
			i += 3
			continue
		}
		if s[i] == '$' && i+1 < len(s) && s[i+1] == '{' {
			j := strings.IndexByte(s[i+2:], '}')
			if j < 0 {
				return nil, fmt.Errorf("占位符未闭合：%s", s[i:])
			}
			inner := s[i+2 : i+2+j]
			tok := Token{}
			if strings.HasPrefix(inner, "*") {
				tok.CatchAll = true
				inner = inner[1:]
			}
			if !varNameRe2.MatchString(inner) {
				return nil, fmt.Errorf("变量名 %q 无效（只允许字母、数字、下划线，且不能以数字开头）", inner)
			}
			tok.Var = inner
			flush()
			out = append(out, tok)
			i += 2 + j + 1
			continue
		}
		lit.WriteByte(s[i])
		i++
	}
	flush()
	return out, nil
}

// TemplateVars 返回模板中的全部变量名（含重复）。
func TemplateVars(s string) []string {
	toks, err := ParseTemplate(s)
	if err != nil {
		return nil
	}
	var out []string
	for _, t := range toks {
		if t.Var != "" {
			out = append(out, t.Var)
		}
	}
	return out
}

// PathVars 返回旧式路径中的变量名。
func PathVars(s string) []string {
	var out []string
	for _, m := range legacyVarRe.FindAllStringSubmatch(s, -1) {
		out = append(out, m[2])
	}
	return out
}

var legacyVarRe = regexp.MustCompile(`\{(\*?)([A-Za-z_][A-Za-z0-9_]*)\}`)

// Binding 一个变量的实际取值与类型。
type Binding struct {
	Text   string
	Kind   string // string / number / bool / null / object / array
	Source string
}

// Bindings 一次匹配捕获到的变量集合。
type Bindings struct {
	Values map[string]Binding
}

// NewBindings 创建空变量集合。
func NewBindings() *Bindings {
	return &Bindings{Values: map[string]Binding{}}
}

// Set 写入变量；同名变量重复出现时必须是同一个值。
func (b *Bindings) Set(name, text, kind, source string) error {
	if old, ok := b.Values[name]; ok {
		if old.Text != text {
			return fmt.Errorf("变量 ${%s} 在多处匹配到不同值：%q（%s） vs %q（%s）",
				name, old.Text, old.Source, text, source)
		}
		return nil
	}
	b.Values[name] = Binding{Text: text, Kind: kind, Source: source}
	return nil
}

// Snapshot 返回变量名到文本值的副本；涉及鉴权 Header 的值会被隐藏。
func (b *Bindings) Snapshot() map[string]string {
	if b == nil || len(b.Values) == 0 {
		return nil
	}
	out := make(map[string]string, len(b.Values))
	for name, v := range b.Values {
		if sensitiveBinding(v.Source) {
			out[name] = "***"
			continue
		}
		out[name] = v.Text
	}
	return out
}

// SensitiveBindingSource 判断变量来源是否为鉴权 Header（其值在快照中被隐藏）。
func SensitiveBindingSource(source string) bool { return sensitiveBinding(source) }

func sensitiveBinding(source string) bool {
	const prefix = "header:"
	if !strings.HasPrefix(source, prefix) {
		return false
	}
	name := strings.TrimSpace(source[len(prefix):])
	for _, h := range sensitiveHeaders {
		if strings.EqualFold(name, h) {
			return true
		}
	}
	return false
}

// Get 读取变量。
func (b *Bindings) Get(name string) (Binding, bool) {
	if b == nil {
		return Binding{}, false
	}
	v, ok := b.Values[name]
	return v, ok
}

// Names 返回排序后的变量名。
func (b *Bindings) Names() []string {
	if b == nil {
		return nil
	}
	out := make([]string, 0, len(b.Values))
	for k := range b.Values {
		out = append(out, k)
	}
	sortStrings(out)
	return out
}

func sortStrings(a []string) {
	for i := 1; i < len(a); i++ {
		for j := i; j > 0 && a[j] < a[j-1]; j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
}

// RenderText 渲染普通文本模板。
func RenderText(s string, b *Bindings, escape func(string) string, missingAsEmpty bool) (string, error) {
	toks, err := ParseTemplate(s)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	for _, t := range toks {
		if t.Var == "" {
			out.WriteString(t.Literal)
			continue
		}
		v, ok := b.Get(t.Var)
		if !ok {
			if missingAsEmpty {
				continue
			}
			return "", fmt.Errorf("缺少变量 ${%s}", t.Var)
		}
		if escape != nil {
			out.WriteString(escape(v.Text))
		} else {
			out.WriteString(v.Text)
		}
	}
	return out.String(), nil
}

// RenderPath 渲染路径模板：普通变量做 PathEscape，通配变量保留 / 但逐段转义。
func RenderPath(s string, b *Bindings, missingAsEmpty bool) (string, error) {
	toks, err := ParseTemplate(s)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	for _, t := range toks {
		if t.Var == "" {
			out.WriteString(t.Literal)
			continue
		}
		v, ok := b.Get(t.Var)
		if !ok {
			if missingAsEmpty {
				continue
			}
			return "", fmt.Errorf("缺少变量 ${%s}", t.Var)
		}
		if t.CatchAll {
			out.WriteString(escapePathSegments(v.Text))
		} else {
			out.WriteString(url.PathEscape(v.Text))
		}
	}
	return out.String(), nil
}

func escapePathSegments(s string) string {
	if s == "" {
		return ""
	}
	parts := strings.Split(s, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

func jsonEscapeString(s string) string {
	b, _ := json.Marshal(s)
	if len(b) >= 2 {
		return string(b[1 : len(b)-1])
	}
	return s
}

func rawJSONValue(b Binding) string {
	switch b.Kind {
	case "number", "bool", "object", "array":
		if json.Valid([]byte(b.Text)) {
			return b.Text
		}
	case "null":
		return "null"
	case "string":
		// 变量来自路径/Query/Header 时类型都是字符串；如果它的内容本身是合法
		// JSON（数字、布尔、对象等），放在值位置时可以保持类型。
		if json.Valid([]byte(b.Text)) {
			return b.Text
		}
	}
	q, _ := json.Marshal(b.Text)
	return string(q)
}

// RenderJSON 渲染 JSON Body 模板。
// 在字符串内出现的变量按 JSON 字符串转义；在值位置出现的变量按原始 JSON 值插入。
func RenderJSON(s string, b *Bindings, missingAsEmpty bool) (string, error) {
	var out strings.Builder
	inString := false
	for i := 0; i < len(s); {
		if s[i] == '$' && i+2 < len(s) && s[i+1] == '$' && s[i+2] == '{' {
			out.WriteString("${")
			i += 3
			continue
		}
		if s[i] == '\\' && i+2 < len(s) && s[i+1] == '$' && s[i+2] == '{' {
			out.WriteString("${")
			i += 3
			continue
		}
		if s[i] == '$' && i+1 < len(s) && s[i+1] == '{' {
			j := strings.IndexByte(s[i+2:], '}')
			if j < 0 {
				return "", fmt.Errorf("占位符未闭合：%s", s[i:])
			}
			inner := s[i+2 : i+2+j]
			name := strings.TrimPrefix(inner, "*")
			if !varNameRe2.MatchString(name) {
				return "", fmt.Errorf("变量名 %q 无效", name)
			}
			v, ok := b.Get(name)
			if !ok {
				if missingAsEmpty {
					if !inString {
						out.WriteString("null")
					}
				} else {
					return "", fmt.Errorf("缺少变量 ${%s}", name)
				}
			} else if inString {
				out.WriteString(jsonEscapeString(v.Text))
			} else {
				out.WriteString(rawJSONValue(v))
			}
			i += 2 + j + 1
			continue
		}
		if s[i] == '"' && (i == 0 || s[i-1] != '\\') {
			inString = !inString
		}
		out.WriteByte(s[i])
		i++
	}
	res := out.String()
	if !json.Valid([]byte(res)) {
		return "", fmt.Errorf("JSON Body 渲染后不是合法 JSON，请检查变量位置与引号")
	}
	return res, nil
}

// BodyTemplateVars 返回 Body 模板中出现的变量名。
func BodyTemplateVars(b *store.BodySpec) []string {
	if b == nil {
		return nil
	}
	var out []string
	switch b.Mode {
	case "json":
		if node, err := ParseJSONTemplate(b.Template); err == nil {
			walkJSONVars(node, func(name string, raw bool, path string) {
				out = append(out, name)
			})
		} else {
			out = append(out, TemplateVars(b.Template)...)
		}
		for _, c := range b.Captures {
			out = append(out, c.Name)
		}
	case "text":
		out = append(out, TemplateVars(b.Template)...)
	case "form":
		for _, f := range b.Fields {
			out = append(out, TemplateVars(f.Value)...)
		}
	}
	return out
}

// ---- JSON 模板匹配 ----

type jsonSentinel struct {
	name     string
	catchAll bool
	raw      bool
}

// JSONNode 解析后的 JSON 模板节点。
type JSONNode struct {
	Kind    string // var / string_template / string / number / bool / null / object / array
	VarName string
	VarRaw  bool
	Tokens  []Token
	Value   any
	Object  map[string]*JSONNode
	Array   []*JSONNode
}

const sentinelPrefix = "__MSV_"

// ParseJSONTemplate 把带 ${var} 的 JSON 模板解析成匹配树。
func ParseJSONTemplate(s string) (*JSONNode, error) {
	sentinels := map[string]jsonSentinel{}
	var b strings.Builder
	seq := 0
	inString := false
	for i := 0; i < len(s); {
		if s[i] == '$' && i+2 < len(s) && s[i+1] == '$' && s[i+2] == '{' {
			b.WriteString("${")
			i += 3
			continue
		}
		if s[i] == '\\' && i+2 < len(s) && s[i+1] == '$' && s[i+2] == '{' {
			b.WriteString("${")
			i += 3
			continue
		}
		if s[i] == '$' && i+1 < len(s) && s[i+1] == '{' {
			j := strings.IndexByte(s[i+2:], '}')
			if j < 0 {
				return nil, fmt.Errorf("占位符未闭合：%s", s[i:])
			}
			inner := s[i+2 : i+2+j]
			name := inner
			catchAll := false
			if strings.HasPrefix(name, "*") {
				catchAll = true
				name = name[1:]
			}
			if !varNameRe2.MatchString(name) {
				return nil, fmt.Errorf("变量名 %q 无效", name)
			}
			sent := fmt.Sprintf("%s%d__", sentinelPrefix, seq)
			seq++
			sentinels[sent] = jsonSentinel{name: name, catchAll: catchAll, raw: !inString}
			if inString {
				b.WriteString(sent)
			} else {
				b.WriteString(`"` + sent + `"`)
			}
			i += 2 + j + 1
			continue
		}
		if s[i] == '"' && (i == 0 || s[i-1] != '\\') {
			inString = !inString
		}
		b.WriteByte(s[i])
		i++
	}
	var raw any
	if err := json.Unmarshal([]byte(b.String()), &raw); err != nil {
		return nil, fmt.Errorf("JSON Body 解析失败: %w", err)
	}
	return buildJSONNode(raw, sentinels)
}

func buildJSONNode(v any, sentinels map[string]jsonSentinel) (*JSONNode, error) {
	switch x := v.(type) {
	case string:
		if si, ok := sentinels[x]; ok {
			if si.raw {
				return &JSONNode{Kind: "var", VarName: si.name, VarRaw: true}, nil
			}
			return &JSONNode{Kind: "var", VarName: si.name}, nil
		}
		if strings.Contains(x, sentinelPrefix) {
			// 字符串里混有变量和字面量
			escaped := strings.ReplaceAll(x, "${", "$${")
			for sent, si := range sentinels {
				marker := "${" + si.name + "}"
				if si.catchAll {
					marker = "${*" + si.name + "}"
				}
				escaped = strings.ReplaceAll(escaped, sent, marker)
			}
			toks, err := ParseTemplate(escaped)
			if err != nil {
				return nil, err
			}
			return &JSONNode{Kind: "string_template", Tokens: toks}, nil
		}
		return &JSONNode{Kind: "string", Value: x}, nil
	case float64:
		return &JSONNode{Kind: "number", Value: x}, nil
	case bool:
		return &JSONNode{Kind: "bool", Value: x}, nil
	case nil:
		return &JSONNode{Kind: "null"}, nil
	case map[string]any:
		node := &JSONNode{Kind: "object", Object: map[string]*JSONNode{}}
		for k, child := range x {
			if strings.Contains(k, sentinelPrefix) {
				return nil, fmt.Errorf("JSON 键名不支持变量：%s", k)
			}
			cn, err := buildJSONNode(child, sentinels)
			if err != nil {
				return nil, err
			}
			node.Object[k] = cn
		}
		return node, nil
	case []any:
		node := &JSONNode{Kind: "array"}
		for _, child := range x {
			cn, err := buildJSONNode(child, sentinels)
			if err != nil {
				return nil, err
			}
			node.Array = append(node.Array, cn)
		}
		return node, nil
	default:
		return nil, fmt.Errorf("不支持的 JSON 类型 %T", v)
	}
}

func walkJSONVars(n *JSONNode, fn func(name string, raw bool, path string)) {
	walkJSONVarsAt(n, "body", fn)
}

func walkJSONVarsAt(n *JSONNode, path string, fn func(name string, raw bool, path string)) {
	if n == nil {
		return
	}
	switch n.Kind {
	case "var":
		fn(n.VarName, n.VarRaw, path)
	case "string_template":
		for _, t := range n.Tokens {
			if t.Var != "" {
				fn(t.Var, false, path)
			}
		}
	case "object":
		for k, c := range n.Object {
			walkJSONVarsAt(c, path+"."+k, fn)
		}
	case "array":
		for i, c := range n.Array {
			walkJSONVarsAt(c, fmt.Sprintf("%s.%d", path, i), fn)
		}
	}
}

// MatchJSONTemplate 用模板树匹配请求 JSON。
func MatchJSONTemplate(node *JSONNode, incoming any, b *Bindings, path string, strict bool) (bool, error) {
	if node == nil {
		return true, nil
	}
	switch node.Kind {
	case "var":
		if !node.VarRaw {
			s, ok := incoming.(string)
			if !ok {
				return false, nil
			}
			return true, b.Set(node.VarName, s, "string", path)
		}
		text, kind := jsonBinding(incoming)
		return true, b.Set(node.VarName, text, kind, path)
	case "string_template":
		s, ok := incoming.(string)
		if !ok {
			return false, nil
		}
		return matchStringTemplate(node.Tokens, s, b, path)
	case "string":
		s, ok := incoming.(string)
		if !ok {
			return false, nil
		}
		return s == node.Value.(string), nil
	case "number":
		f, ok := incoming.(float64)
		if !ok {
			return false, nil
		}
		return f == node.Value.(float64), nil
	case "bool":
		v, ok := incoming.(bool)
		if !ok {
			return false, nil
		}
		return v == node.Value.(bool), nil
	case "null":
		return incoming == nil, nil
	case "object":
		m, ok := incoming.(map[string]any)
		if !ok {
			return false, nil
		}
		if strict && len(m) != len(node.Object) {
			return false, nil
		}
		for k, child := range node.Object {
			v, exists := m[k]
			if !exists {
				return false, nil
			}
			ok, err := MatchJSONTemplate(child, v, b, path+"."+k, strict)
			if err != nil || !ok {
				return false, err
			}
		}
		return true, nil
	case "array":
		arr, ok := incoming.([]any)
		if !ok {
			return false, nil
		}
		if len(arr) != len(node.Array) {
			return false, nil
		}
		for i, child := range node.Array {
			ok, err := MatchJSONTemplate(child, arr[i], b, fmt.Sprintf("%s.%d", path, i), strict)
			if err != nil || !ok {
				return false, err
			}
		}
		return true, nil
	}
	return false, nil
}

func matchStringTemplate(toks []Token, incoming string, b *Bindings, path string) (bool, error) {
	var pat strings.Builder
	pat.WriteString("(?s)^")
	for _, t := range toks {
		if t.Var == "" {
			pat.WriteString(regexp.QuoteMeta(t.Literal))
		} else {
			pat.WriteString("(.*?)")
		}
	}
	pat.WriteString("$")
	re, err := regexp.Compile(pat.String())
	if err != nil {
		return false, err
	}
	m := re.FindStringSubmatch(incoming)
	if m == nil {
		return false, nil
	}
	idx := 1
	for _, t := range toks {
		if t.Var == "" {
			continue
		}
		if err := b.Set(t.Var, m[idx], "string", path); err != nil {
			return false, err
		}
		idx++
	}
	return true, nil
}

func jsonBinding(v any) (string, string) {
	switch x := v.(type) {
	case string:
		return x, "string"
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), "number"
	case bool:
		if x {
			return "true", "bool"
		}
		return "false", "bool"
	case nil:
		return "", "null"
	default:
		b, _ := json.Marshal(x)
		if _, ok := x.([]any); ok {
			return string(b), "array"
		}
		return string(b), "object"
	}
}

// LookupJSONAny 按点路径读取 JSON 值。
func LookupJSONAny(root any, path string) (any, bool) {
	cur := root
	for _, seg := range strings.Split(path, ".") {
		switch node := cur.(type) {
		case map[string]any:
			v, ok := node[seg]
			if !ok {
				return nil, false
			}
			cur = v
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(node) {
				return nil, false
			}
			cur = node[i]
		default:
			return nil, false
		}
	}
	return cur, true
}

// BodyCaptureValue 把捕获到的 JSON 值转成绑定值。
func BodyCaptureValue(v any) (string, string) {
	return jsonBinding(v)
}

func isASCIILetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func isVarRune(r rune) bool {
	return isASCIILetter(r) || unicode.IsDigit(r) || r == '_'
}
