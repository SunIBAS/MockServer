package rule

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mock_server/internal/store"
)

func httptestRequest(method, target string) *http.Request {
	return httptest.NewRequest(method, target, nil)
}

func TestPatternMatch(t *testing.T) {
	cases := []struct {
		pattern string
		path    string
		ok      bool
		vars    map[string]string
	}{
		{"/api/3000/{a}/{b}/{c}", "/api/3000/0/0/1", true, map[string]string{"a": "0", "b": "0", "c": "1"}},
		{"/api/3000/{a}/{b}/{c}", "/api/3000/0/0", false, nil},
		{"/api/3000/{a}/{b}/{c}", "/api/3000/0/0/1/x", false, nil},
		{"/api/3000/{a}/{b}/{c}", "/api/3000/0/0/1/", true, map[string]string{"a": "0", "b": "0", "c": "1"}},
		{"/api/3000/{a}/{b}/{c}", "/api/3001/0/0/1", false, nil},
		{"/files/{*rest}", "/files/a/b/c", true, map[string]string{"rest": "a/b/c"}},
		{"/files/{*rest}", "/files", true, map[string]string{"rest": ""}},
		{"/files/{*rest}", "/file/a", false, nil},
		{"/", "/", true, map[string]string{}},
		{"/", "/x", false, nil},
		{"/user/{id}/posts", "/user/42/posts", true, map[string]string{"id": "42"}},
	}
	for _, c := range cases {
		p, err := CompilePattern(c.pattern)
		if err != nil {
			t.Fatalf("compile %q: %v", c.pattern, err)
		}
		vars, ok := p.Match(c.path)
		if ok != c.ok {
			t.Errorf("Match(%q on %q) = %v, want %v", c.path, c.pattern, ok, c.ok)
			continue
		}
		if ok {
			for k, v := range c.vars {
				if vars[k] != v {
					t.Errorf("Match(%q on %q) var %s = %q, want %q", c.path, c.pattern, k, vars[k], v)
				}
			}
		}
	}
}

func TestPatternCompileErrors(t *testing.T) {
	bad := []string{"", "api/{a}", "/x/{a}/{*b}/c", "/x/{a}/{a}", "/x//y", "/x/{a}{b}", "/x/?{a}"}
	for _, p := range bad {
		if _, err := CompilePattern(p); err == nil {
			t.Errorf("CompilePattern(%q) should fail", p)
		}
	}
}

func demoVars() *Vars {
	return &Vars{
		Path:     map[string]string{"a": "1", "b": "2", "c": "3", "rest": "x/y"},
		Query:    func(name string) (string, bool) { return "qv_" + name, true },
		Header:   func(name string) (string, bool) { return "hv_" + name, true },
		BodyJSON: func(path string) (string, bool) { return "jv", true },
	}
}

func TestResolveTarget(t *testing.T) {
	v := demoVars()

	got, err := ResolveTarget("http://localhost:3000/{a}/{b}/{c}?name=1234", v, "merge", "")
	if err != nil {
		t.Fatal(err)
	}
	if got != "http://localhost:3000/1/2/3?name=1234" {
		t.Errorf("basic = %q", got)
	}

	// 请求参数覆盖模板参数
	got, _ = ResolveTarget("http://h/{a}?name=1234&x=1", v, "merge", "name=999&y=2")
	if got != "http://h/1?name=999&x=1&y=2" {
		t.Errorf("merge = %q", got)
	}

	// 仅模板
	got, _ = ResolveTarget("http://h/{a}?name=1234", v, "template", "name=999&y=2")
	if got != "http://h/1?name=1234" {
		t.Errorf("template = %q", got)
	}

	// 仅透传
	got, _ = ResolveTarget("http://h/{a}?name=1234", v, "passthrough", "name=999&y=2")
	if got != "http://h/1?name=999&y=2" {
		t.Errorf("passthrough = %q", got)
	}

	// query/header/body_json 占位符
	got, _ = ResolveTarget("http://h/api?token={header:X-Auth}&page={query:page}&uid={body_json:user.id}", v, "template", "")
	if got != "http://h/api?page=qv_page&token=hv_X-Auth&uid=jv" {
		t.Errorf("placeholders = %q", got)
	}

	// 通配变量
	got, _ = ResolveTarget("http://h/files/{*rest}", v, "merge", "")
	if got != "http://h/files/x/y" {
		t.Errorf("catchall = %q", got)
	}

	// 路径变量转义
	v.Path["a"] = "a b/c"
	got, _ = ResolveTarget("http://h/{a}", v, "merge", "")
	if got != "http://h/a%20b%2Fc" {
		t.Errorf("escape = %q", got)
	}

	// 未定义变量
	if _, err := ResolveTarget("http://h/{zzz}", v, "merge", ""); err == nil {
		t.Error("undefined var should fail")
	}
	// 缺协议
	if _, err := ResolveTarget("localhost:3000/{a}", v, "merge", ""); err == nil {
		t.Error("missing scheme should fail")
	}
}

func TestValidateRule(t *testing.T) {
	ok := &store.Rule{
		Name: "t", LocalPath: "/api/3000/{a}/{b}/{c}",
		TargetURL: "http://localhost:3000/{a}/{b}/{c}?name=1234",
		Methods:   []string{"*"}, QueryMode: "merge",
	}
	if err := ValidateRule(ok); err != nil {
		t.Fatalf("valid rule rejected: %v", err)
	}

	// 目标引用了未定义变量
	bad := &store.Rule{Name: "t", LocalPath: "/x/{a}", TargetURL: "http://h/{b}", Methods: []string{"*"}}
	if err := ValidateRule(bad); err == nil {
		t.Error("undefined target var should fail")
	}
	// key part 引用不存在的路径变量
	bad2 := &store.Rule{Name: "t", LocalPath: "/x/{a}", TargetURL: "http://h/{a}",
		Methods: []string{"*"}, KeyParts: []store.KeyPart{{Source: "path_var", Name: "zz"}}}
	if err := ValidateRule(bad2); err == nil {
		t.Error("unknown path_var key part should fail")
	}
	// /admin 保留前缀
	bad3 := &store.Rule{Name: "t", LocalPath: "/admin/{a}", TargetURL: "http://h/{a}", Methods: []string{"*"}}
	if err := ValidateRule(bad3); err == nil {
		t.Error("/admin prefix should be rejected")
	}
	// 方法规范化
	bad4 := &store.Rule{Name: "t", LocalPath: "/x/{a}", TargetURL: "http://h/{a}", Methods: []string{"get", "post"}}
	if err := ValidateRule(bad4); err != nil {
		t.Fatalf("lowercase methods should pass: %v", err)
	}
	if bad4.Methods[0] != "GET" || bad4.Methods[1] != "POST" {
		t.Errorf("methods not normalized: %v", bad4.Methods)
	}
}

func TestBuildKeyAndHash(t *testing.T) {
	parts := []store.KeyPart{
		{Source: "method"},
		{Source: "target_url"},
		{Source: "header", Name: "X-Token"},
		{Source: "header", Name: "X-User", Required: true},
		{Source: "body_json", Name: "user.id"},
	}
	r := httptestRequest("POST", "/api/3000/0/0/1?page=2")
	r.Header.Set("X-Token", "abc")
	body := []byte(`{"user":{"id":42},"x":1}`)
	target := "http://localhost:3000/0/0/1?name=1234"

	kvs := BuildKeyValues(parts, map[string]string{"a": "0", "b": "0", "c": "1"}, r, body, target)
	if len(kvs) != len(parts) {
		t.Fatalf("got %d key values", len(kvs))
	}
	if kvs[0].Value != "POST" {
		t.Errorf("method value = %q", kvs[0].Value)
	}
	if kvs[1].Value != target {
		t.Errorf("target value = %q", kvs[1].Value)
	}
	if kvs[2].Value != "abc" {
		t.Errorf("header value = %q", kvs[2].Value)
	}
	if !kvs[3].Missing || !kvs[3].Required {
		t.Errorf("X-User should be missing+required: %+v", kvs[3])
	}
	if kvs[4].Value != "42" {
		t.Errorf("body_json value = %q", kvs[4].Value)
	}

	// 同输入同 Key，不同 Header 不同 Key
	h1 := HashKey("rule1", kvs)
	r2 := httptestRequest("POST", "/api/3000/0/0/1?page=2")
	r2.Header.Set("X-Token", "abc")
	r2.Header.Set("X-User", "u1")
	kvs2 := BuildKeyValues(parts, map[string]string{"a": "0", "b": "0", "c": "1"}, r2, body, target)
	h2 := HashKey("rule1", kvs2)
	if h1 == h2 {
		t.Error("different header should give different hash")
	}
	kvs3 := BuildKeyValues(parts, map[string]string{"a": "0", "b": "0", "c": "1"}, r2, body, target)
	if h2 != HashKey("rule1", kvs3) {
		t.Error("same input should give same hash")
	}
	// 不同规则隔离
	if h2 == HashKey("rule2", kvs3) {
		t.Error("different rule should give different hash")
	}
	d := KeyDisplay(kvs2)
	if !strings.Contains(d, "header:X-Token=***") {
		t.Errorf("sensitive header should be masked in KeyDisplay = %q", d)
	}
	if strings.Contains(d, "abc") {
		t.Errorf("KeyDisplay leaked sensitive header value = %q", d)
	}
	if !strings.Contains(d, "header:X-User=u1") {
		t.Errorf("non-sensitive header should stay visible = %q", d)
	}
}

func TestDefaultKeyPartsQueryDifference(t *testing.T) {
	target := "http://h/1?name=1234"
	r1 := httptestRequest("GET", "/api/1")
	r2 := httptestRequest("GET", "/api/1?page=2")
	// merge 模式下 target_url 会体现请求参数差异
	t1 := target + "&page=2"
	kvs1 := BuildKeyValues(DefaultKeyParts, nil, r1, nil, target)
	kvs2 := BuildKeyValues(DefaultKeyParts, nil, r2, nil, t1)
	if HashKey("r", kvs1) == HashKey("r", kvs2) {
		t.Error("different query should give different default hash")
	}
}
