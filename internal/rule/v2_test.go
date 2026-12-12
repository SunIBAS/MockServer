package rule

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"mock_server/internal/store"
)

func v2Rule() *store.Rule {
	return &store.Rule{
		Name: "v2", Enabled: true,
		Mock: &store.RequestSpec{
			Method: "GET",
			Path:   "/api/${hash}/${id}",
			Query: []store.Field{
				{Name: "q", Value: "${q}"},
				{Name: "page", Value: "${page}"},
			},
			Headers: []store.Field{{Name: "X-Token", Value: "${token}"}},
			Body:    &store.BodySpec{Mode: "none"},
		},
		Upstream: &store.RequestSpec{
			Method:  "POST",
			BaseURL: "http://up",
			Path:    "/v1/${hash}",
			Query:   []store.Field{{Name: "id", Value: "${id}"}},
			Headers: []store.Field{{Name: "Authorization", Value: "Bearer ${token}"}},
			Body: &store.BodySpec{
				Mode:     "json",
				Template: `{"page": ${page}, "hash": "${hash}", "q": "${q}"}`,
			},
		},
		Examples: map[string]string{
			"hash": "h1", "id": "42", "q": "hello", "page": "2", "token": "tok",
		},
	}
}

func TestV2MatchAndUpstream(t *testing.T) {
	ru := v2Rule()
	report := ValidateSpec(ru)
	if !report.Valid {
		t.Fatalf("report invalid: %v", report.Errors)
	}
	if len(report.Variables) != 5 {
		t.Fatalf("variables = %+v", report.Variables)
	}

	req := httptest.NewRequest("GET", "http://x/api/h1/42?q=hello&page=2", nil)
	req.Header.Set("X-Token", "tok")
	data := NewRequestData(req, nil)
	b, ok, err := MatchRule(ru, data)
	if err != nil || !ok {
		t.Fatalf("MatchRule = %v, %v", ok, err)
	}
	want := map[string]string{"hash": "h1", "id": "42", "q": "hello", "page": "2", "token": "tok"}
	for k, v := range want {
		if got := b.Values[k].Text; got != v {
			t.Errorf("binding %s = %q, want %q", k, got, v)
		}
	}

	up, err := BuildUpstream(ru, b, data)
	if err != nil {
		t.Fatal(err)
	}
	if up.Method != "POST" {
		t.Errorf("method = %q", up.Method)
	}
	if up.URL != "http://up/v1/h1?id=42" {
		t.Errorf("url = %q", up.URL)
	}
	if got := up.Headers.Get("Authorization"); got != "Bearer tok" {
		t.Errorf("authorization = %q", got)
	}
	if got := up.Headers.Get("Content-Type"); got != "application/json" {
		t.Errorf("content-type = %q", got)
	}
	var body map[string]any
	if err := json.Unmarshal(up.Body, &body); err != nil {
		t.Fatalf("upstream body invalid: %s: %v", up.Body, err)
	}
	if body["page"] != float64(2) || body["hash"] != "h1" || body["q"] != "hello" {
		t.Errorf("body = %#v", body)
	}

	hash, display, bypass, err := BuildSpecKey(ru, b, data, up)
	if err != nil || bypass || hash == "" {
		t.Fatalf("key = %q %v %v", hash, bypass, err)
	}
	if !strings.Contains(display, "var:hash=h1") || !strings.Contains(display, "target_url=") {
		t.Errorf("display = %q", display)
	}
}

func TestV2JSONBodyMatch(t *testing.T) {
	ru := &store.Rule{
		Name: "json", Enabled: true,
		Mock: &store.RequestSpec{
			Method: "POST",
			Path:   "/api",
			Body: &store.BodySpec{
				Mode:     "json",
				Template: `{"user":{"id":"${uid}"},"page":${page},"tags":["${tag}"]}`,
			},
		},
		Upstream: &store.RequestSpec{
			Method: "POST", BaseURL: "http://up", Path: "/api",
			Body: &store.BodySpec{Mode: "json", Template: `{"ok":true}`},
		},
	}
	req := httptest.NewRequest("POST", "http://x/api", strings.NewReader(
		`{"user":{"id":"u1","extra":1},"page":3,"tags":["a"],"other":"x"}`))
	data := NewRequestData(req, []byte(`{"user":{"id":"u1","extra":1},"page":3,"tags":["a"],"other":"x"}`))
	b, ok, err := MatchRule(ru, data)
	if err != nil || !ok {
		t.Fatalf("match = %v, %v", ok, err)
	}
	if b.Values["uid"].Text != "u1" || b.Values["page"].Text != "3" || b.Values["tag"].Text != "a" {
		t.Errorf("bindings = %#v", b.Values)
	}
	if b.Values["page"].Kind != "number" {
		t.Errorf("page kind = %q", b.Values["page"].Kind)
	}

	// 静态字段不匹配
	bad := *ru
	bad.Mock = &store.RequestSpec{
		Method: "POST", Path: "/api",
		Body: &store.BodySpec{Mode: "json", Template: `{"page":4}`},
	}
	if _, ok, _ := MatchRule(&bad, data); ok {
		t.Error("static mismatch should not match")
	}

	// strict 拒绝额外字段
	strict := *ru
	strict.Mock = &store.RequestSpec{
		Method: "POST", Path: "/api",
		Body: &store.BodySpec{Mode: "json", Template: `{"page":3}`, Strict: true},
	}
	if _, ok, _ := MatchRule(&strict, data); ok {
		t.Error("strict body should reject extra fields")
	}
}

func TestV2ValidationMapping(t *testing.T) {
	base := func() *store.Rule {
		return &store.Rule{
			Name: "map",
			Mock: &store.RequestSpec{
				Method: "GET", Path: "/api/${a}",
				Body: &store.BodySpec{Mode: "none"},
			},
			Upstream: &store.RequestSpec{
				Method: "GET", BaseURL: "http://up", Path: "/v1/${a}",
				Body: &store.BodySpec{Mode: "none"},
			},
		}
	}

	missingSource := base()
	missingSource.Upstream.Path = "/v1/${b}"
	if r := ValidateSpec(missingSource); r.Valid {
		t.Error("upstream-only variable should be invalid")
	}

	unused := base()
	unused.Upstream.Path = "/v1"
	if r := ValidateSpec(unused); r.Valid {
		t.Error("unused local variable should be invalid")
	}
	unused.AllowMatchOnly = true
	if r := ValidateSpec(unused); !r.Valid {
		t.Errorf("allow_match_only should make it valid: %v", r.Errors)
	}

	multi := base()
	multi.Mock.Query = []store.Field{{Name: "a", Value: "${a}"}}
	if r := ValidateSpec(multi); r.Valid || !strings.Contains(strings.Join(r.Errors, " "), "多个捕获来源") {
		t.Errorf("multiple sources should be invalid: %+v", r.Errors)
	}

	getBody := base()
	getBody.Mock.Body = &store.BodySpec{Mode: "json", Template: `{"a":"${a}"}`}
	if r := ValidateSpec(getBody); r.Valid {
		t.Error("GET + body should be invalid")
	}
}

func TestValidationMethodBodyHints(t *testing.T) {
	getToPost := v2Rule()
	r := ValidateSpec(getToPost)
	if !r.Valid {
		t.Fatalf("get->post should be valid: %v", r.Errors)
	}
	if !strings.Contains(strings.Join(r.Warnings, " "), "无法从客户端 Body 取值") {
		t.Errorf("missing get->post warning: %v", r.Warnings)
	}

	postToGet := &store.Rule{
		Name: "post-get",
		Mock: &store.RequestSpec{
			Method: "POST", Path: "/api",
			Body: &store.BodySpec{Mode: "json", Template: `{"id":"${id}"}`},
		},
		Upstream: &store.RequestSpec{
			Method: "GET", BaseURL: "http://up", Path: "/v1/${id}",
			Body: &store.BodySpec{Mode: "none"},
		},
	}
	r = ValidateSpec(postToGet)
	if !r.Valid {
		t.Fatalf("post->get should be valid: %v", r.Errors)
	}
	if !strings.Contains(strings.Join(r.Warnings, " "), "本服务 Body 中的变量") {
		t.Errorf("missing post->get warning: %v", r.Warnings)
	}

	upstreamGETBody := &store.Rule{
		Name: "up-get-body",
		Mock: &store.RequestSpec{Method: "GET", Path: "/api", Body: &store.BodySpec{Mode: "none"}},
		Upstream: &store.RequestSpec{
			Method: "GET", BaseURL: "http://up", Path: "/api",
			Body: &store.BodySpec{Mode: "passthrough"},
		},
	}
	r = ValidateSpec(upstreamGETBody)
	if r.Valid {
		t.Error("upstream GET body (even passthrough) should be invalid")
	}

	optionsBody := &store.Rule{
		Name: "options-body",
		Mock: &store.RequestSpec{
			Method: "OPTIONS", Path: "/api",
			Body: &store.BodySpec{Mode: "text", Template: "hello"},
		},
		Upstream: &store.RequestSpec{Method: "OPTIONS", BaseURL: "http://up", Path: "/api", Body: &store.BodySpec{Mode: "none"}},
	}
	r = ValidateSpec(optionsBody)
	if !r.Valid {
		t.Fatalf("options with body should be allowed: %v", r.Errors)
	}
	if !strings.Contains(strings.Join(r.Warnings, " "), "OPTIONS") {
		t.Errorf("missing options warning: %v", r.Warnings)
	}
}

func TestValidationKeyPartAuthWarning(t *testing.T) {
	ru := v2Rule()
	ru.CacheEnabled = true
	ru.KeyParts = []store.KeyPart{{Source: "query", Name: "q"}}
	ru.Upstream.HeaderMode = "all"
	r := ValidateSpec(ru)
	if !r.Valid {
		t.Fatalf("rule should stay valid: %v", r.Errors)
	}
	if !strings.Contains(strings.Join(r.Warnings, " "), "鉴权 Header") {
		t.Errorf("missing key auth warning: %v", r.Warnings)
	}

	ru.KeyParts = append(ru.KeyParts, store.KeyPart{Source: "header", Name: "Authorization"})
	r = ValidateSpec(ru)
	if strings.Contains(strings.Join(r.Warnings, " "), "鉴权 Header") {
		t.Errorf("warning should disappear when auth header is in key: %v", r.Warnings)
	}
}

func TestLegacyDirectiveConversion(t *testing.T) {
	ru := &store.Rule{
		Name: "legacy", LocalPath: "/api/{a}",
		TargetURL: "http://h/api/{a}?token={header:X-Auth}&page={query:page}&uid={body_json:user.id}&name=1234",
		Methods:   []string{"POST"}, QueryMode: "merge",
	}
	if err := EnsureSpec(ru); err != nil {
		t.Fatal(err)
	}
	if ru.SpecVersion != 2 || ru.Mock == nil || ru.Upstream == nil {
		t.Fatalf("not converted: %+v", ru)
	}
	if ru.Mock.Path != "/api/${a}" || ru.Upstream.Path != "/api/${a}" {
		t.Errorf("paths = %q -> %q", ru.Mock.Path, ru.Upstream.Path)
	}
	if ru.Mock.Body.Mode != "json" || len(ru.Mock.Body.Captures) != 1 {
		t.Errorf("body = %+v", ru.Mock.Body)
	}
	if ru.Mock.Body.Captures[0].Path != "user.id" {
		t.Errorf("capture = %+v", ru.Mock.Body.Captures[0])
	}
	if ru.Upstream.Method != "POST" || !ru.Upstream.PassQuery || !ru.Upstream.QueryOverride {
		t.Errorf("upstream = %+v", ru.Upstream)
	}
	r := ValidateSpec(ru)
	if !r.Valid {
		t.Fatalf("converted rule invalid: %v", r.Errors)
	}
	var tokenUse, pageUse, uidUse bool
	for _, v := range r.Variables {
		for _, u := range v.Uses {
			if u == "query:token" {
				tokenUse = v.Name == "X_Auth"
			}
			if u == "query:page" {
				pageUse = v.Name == "page"
			}
			if u == "query:uid" {
				uidUse = v.Name == "user_id"
			}
		}
	}
	if !tokenUse || !pageUse || !uidUse {
		t.Errorf("directive variables not mapped: %+v", r.Variables)
	}
}

func TestPathTemplateVariants(t *testing.T) {
	p, err := CompilePathTemplate("/api/${version}/user-${id}.json")
	if err != nil {
		t.Fatal(err)
	}
	vars, ok := p.Match("/api/v1/user-42.json")
	if !ok || vars["version"] != "v1" || vars["id"] != "42" {
		t.Errorf("match = %v %v", vars, ok)
	}
	if _, err := CompilePathTemplate("/x/${a}${b}"); err == nil {
		t.Error("adjacent vars should fail")
	}
	if _, err := CompilePathTemplate("/x/${*rest}/y"); err == nil {
		t.Error("catchall not last should fail")
	}
	if _, err := CompilePathTemplate("/x/${1a}"); err == nil {
		t.Error("invalid var name should fail")
	}
}

func TestJSONTemplateEscape(t *testing.T) {
	b := NewBindings()
	if err := b.Set("x", `a"b`, "string", "test"); err != nil {
		t.Fatal(err)
	}
	out, err := RenderJSON(`{"text":"$${literal} ${x}"}`, b, false)
	if err != nil {
		t.Fatal(err)
	}
	if out != `{"text":"${literal} a\"b"}` {
		t.Errorf("render = %s", out)
	}
	node, err := ParseJSONTemplate(`{"text":"$${literal} ${x}"}`)
	if err != nil {
		t.Fatal(err)
	}
	ok, err := MatchJSONTemplate(node, map[string]any{"text": `${literal} a"b`}, NewBindings(), "body", false)
	if err != nil || !ok {
		t.Fatalf("match = %v, %v", ok, err)
	}
}

// TestFormFieldErrorLabel 表单 Body 的字段错误应标注「表单」，避免用户去 Query 里找。
func TestFormFieldErrorLabel(t *testing.T) {
	ru := &store.Rule{
		Enabled: true,
		Mock: &store.RequestSpec{
			Method: "POST",
			Path:   "/form",
			Body: &store.BodySpec{
				Mode:   "form",
				Fields: []store.Field{{Name: "a", Value: "${"}},
			},
		},
		Upstream: &store.RequestSpec{Method: "POST", BaseURL: "http://up", Path: "/form"},
	}
	report := ValidateSpec(ru)
	joined := strings.Join(report.Errors, " | ")
	if !strings.Contains(joined, "表单") {
		t.Fatalf("表单字段错误未标注「表单」: %s", joined)
	}
	if strings.Contains(joined, "Query 字段") {
		t.Fatalf("表单字段错误被写成 Query: %s", joined)
	}
}
