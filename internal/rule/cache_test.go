package rule

import (
	"net/http/httptest"
	"testing"
)

func TestCompilePathTemplateCached(t *testing.T) {
	p1, err := CompilePathTemplateCached("/api/${id}")
	if err != nil {
		t.Fatal(err)
	}
	p2, err := CompilePathTemplateCached("/api/${id}")
	if err != nil {
		t.Fatal(err)
	}
	if p1 != p2 {
		t.Error("同一模板应复用同一份编译结果")
	}
	vars, ok := p1.Match("/api/42")
	if !ok || vars["id"] != "42" {
		t.Errorf("缓存结果匹配失败: %v %v", vars, ok)
	}

	if _, err := CompilePathTemplateCached("no-slash"); err == nil {
		t.Error("非法模板应返回错误")
	}
	// 错误结果不能被缓存成「成功」
	if _, err := CompilePathTemplateCached("no-slash"); err == nil {
		t.Error("非法模板第二次调用也应返回错误")
	}
}

// TestMatchRuleDoesNotMutateRule 匹配不能改写传入的规则：
// 代理层会跨请求共享同一份规则快照，任何写入都是数据竞争。
func TestMatchRuleDoesNotMutateRule(t *testing.T) {
	ru := v2Rule()
	if err := EnsureSpec(ru); err != nil {
		t.Fatal(err)
	}
	queryBefore := ru.Mock.Query[0].Value
	for i := 0; i < 3; i++ {
		req := httptest.NewRequest("GET", "http://x/api/h1/42?q=hello&page=2", nil)
		req.Header.Set("X-Token", "tok")
		if _, ok, err := MatchRule(ru, NewRequestData(req, nil)); err != nil || !ok {
			t.Fatalf("MatchRule = %v, %v", ok, err)
		}
	}
	if len(ru.Mock.Query) != 2 || ru.Mock.Query[0].Value != queryBefore {
		t.Errorf("Mock.Query 被改写: %+v", ru.Mock.Query)
	}
	if ru.SpecVersion != 2 {
		t.Errorf("SpecVersion = %d", ru.SpecVersion)
	}
}
