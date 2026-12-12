package builtin

import (
	"fmt"

	"mock_server/internal/rule"
	"mock_server/internal/store"
)

// samplesVersion 记录样例集合版本；新增样例时递增即可补写缺失项。
const samplesVersion = "1"

// EnsureSamples 幂等写入内置测试分组与样例规则。
// 规则按名称补齐：已存在的样例（即使被编辑或停用）不会被覆盖。
func EnsureSamples(st *store.Store) error {
	if v, ok := st.GetSetting("builtin_samples"); ok && v == samplesVersion {
		return nil
	}
	g, err := st.EnsureGroup("内置测试样例", "mock", "内置接口的演示规则，不允许删除；可停用或修改参数。调用前缀：/redirect/mock")
	if err != nil {
		return err
	}
	rules, err := st.ListRules()
	if err != nil {
		return err
	}
	existing := map[string]bool{}
	for i := range rules {
		if rules[i].GroupID == g.ID {
			existing[rules[i].Name] = true
		}
	}
	for _, s := range sampleRules(g.ID) {
		if existing[s.Name] {
			continue
		}
		s.GroupSlug, s.GroupName = g.Slug, g.Name
		if err := rule.Prepare(s); err != nil {
			return fmt.Errorf("内置样例 %q 无法初始化: %w", s.Name, err)
		}
		if err := rule.ValidateRule(s); err != nil {
			return fmt.Errorf("内置样例 %q 校验失败: %w", s.Name, err)
		}
		if err := st.CreateRule(s); err != nil {
			return fmt.Errorf("写入内置样例 %q 失败: %w", s.Name, err)
		}
	}
	return st.SetSetting("builtin_samples", samplesVersion)
}

func sampleRules(groupID string) []*store.Rule {
	return []*store.Rule{
		jsonSample(groupID),
		echoGetSample(groupID),
		echoPostSample(groupID),
		sseSample(groupID),
		statusSample(groupID),
		delaySample(groupID),
		binarySample(groupID),
		wsSample(groupID),
		interceptSample(groupID),
		failoverSample(groupID),
	}
}

func newSample(groupID, name string, priority int, mockMethod, mockPath string, cache bool, ttl int) *store.Rule {
	return &store.Rule{
		Name:         name,
		Enabled:      true,
		Priority:     priority,
		GroupID:      groupID,
		Mode:         store.ModeNormal,
		CacheEnabled: cache,
		CacheTTL:     ttl,
		Builtin:      true,
		Mock: &store.RequestSpec{
			Method: mockMethod,
			Path:   mockPath,
			Body:   &store.BodySpec{Mode: "none"},
		},
		Upstream: &store.RequestSpec{
			Method:     mockMethod,
			BaseURL:    "http://" + Host,
			Path:       mockPath,
			Body:       &store.BodySpec{Mode: "none"},
			HeaderMode: "all",
		},
	}
}

func jsonSample(groupID string) *store.Rule {
	return newSample(groupID, "内置 · JSON 缓存（GET /json）", 10, "GET", "/json", true, 300)
}

func echoGetSample(groupID string) *store.Rule {
	r := newSample(groupID, "内置 · 回显请求（GET /echo）", 11, "GET", "/echo", false, 0)
	r.Upstream.PassQuery = true
	return r
}

func echoPostSample(groupID string) *store.Rule {
	r := newSample(groupID, "内置 · 回显请求体（POST /echo）", 12, "POST", "/echo", false, 0)
	r.Upstream.PassQuery = true
	r.Upstream.Body = &store.BodySpec{Mode: "passthrough"}
	return r
}

func sseSample(groupID string) *store.Rule {
	r := newSample(groupID, "内置 · SSE 流（GET /sse）", 13, "GET", "/sse", true, 0)
	r.SSEReplay = "interval"
	r.Upstream.Query = []store.Field{
		{Name: "count", Value: "5"},
		{Name: "delay", Value: "300"},
	}
	return r
}

func statusSample(groupID string) *store.Rule {
	r := newSample(groupID, "内置 · 状态码（GET /status/{code}）", 14, "GET", "/status/${code}", true, 300)
	r.CacheStatus = []int{200, 404}
	r.Upstream.Path = "/status"
	r.Upstream.Query = []store.Field{{Name: "code", Value: "${code}"}}
	r.Examples = map[string]string{"code": "404"}
	return r
}

func delaySample(groupID string) *store.Rule {
	r := newSample(groupID, "内置 · 慢响应（GET /delay）", 15, "GET", "/delay", false, 0)
	r.Upstream.Query = []store.Field{{Name: "ms", Value: "800"}}
	return r
}

func binarySample(groupID string) *store.Rule {
	return newSample(groupID, "内置 · 二进制响应（GET /binary）", 16, "GET", "/binary", true, 600)
}

func interceptSample(groupID string) *store.Rule {
	r := newSample(groupID, "内置 · 拦截模式（GET /intercept）", 17, "GET", "/intercept", true, 600)
	r.Mode = store.ModeIntercept
	r.Upstream.Path = "/json"
	r.Fallback = &store.FallbackResponse{
		Enabled:     true,
		Status:      200,
		ContentType: "application/json; charset=utf-8",
		Body:        `{"source":"fallback","message":"拦截模式未命中缓存时的默认响应"}`,
	}
	return r
}

func failoverSample(groupID string) *store.Rule {
	r := newSample(groupID, "内置 · 失败默认响应（GET /fail）", 18, "GET", "/fail", false, 0)
	r.Upstream.Path = "/status"
	r.Upstream.Query = []store.Field{{Name: "code", Value: "500"}}
	r.Fallback = &store.FallbackResponse{
		Enabled:     true,
		Status:      200,
		ContentType: "application/json; charset=utf-8",
		Body:        `{"source":"fallback","message":"上游返回 500，已使用默认响应兜底"}`,
	}
	return r
}

func wsSample(groupID string) *store.Rule {
	r := newSample(groupID, "内置 · WebSocket 对话（GET /ws）", 19, "GET", "/ws", false, 0)
	r.WS = &store.WSSpec{
		Unsolicited: []store.WSFrame{
			{Kind: "text", Data: `{"type":"welcome","text":"连接成功：发送 hi 或 hello"}`},
		},
		Groups: []store.WSGroup{
			{
				Name:  "问候",
				Match: "exact",
				Value: "hi",
				Frames: []store.WSFrame{
					{Kind: "text", Data: `{"type":"greeting","text":"你好，我是内置 WebSocket 上游"}`},
					{Kind: "text", Data: `{"type":"hint","text":"发送 hello 试试"}`, DelayMs: 150},
				},
			},
			{
				Name:  "包含 hello",
				Match: "contains",
				Value: "hello",
				Frames: []store.WSFrame{
					{Kind: "text", Data: `{"type":"reply","text":"Hello! 这是第二组对话"}`},
					{Kind: "text", Data: `{"type":"bye","text":"发送 hi 可重新开始"}`, DelayMs: 200},
				},
			},
		},
	}
	return r
}
