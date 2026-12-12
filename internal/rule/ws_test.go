package rule

import (
	"strings"
	"testing"

	"mock_server/internal/store"
)

func wsRule() *store.Rule {
	ru := v2Rule()
	ru.Mock.Method = "GET"
	ru.Mock.Query = nil
	ru.Mock.Headers = nil
	ru.Mock.Path = "/chat"
	ru.Upstream.Method = "GET"
	ru.Upstream.Path = "/socket"
	ru.Upstream.Query = nil
	ru.Upstream.Headers = nil
	ru.Upstream.Body = &store.BodySpec{Mode: "none"}
	ru.Examples = nil
	return ru
}

func TestWSValidateAndNormalize(t *testing.T) {
	ru := wsRule()
	ru.WS = &store.WSSpec{
		Unsolicited: []store.WSFrame{{Kind: "", Data: "hello"}},
		Groups: []store.WSGroup{
			{Name: "  a  ", Match: " EXACT ", Kind: "", Value: "a", Frames: []store.WSFrame{
				{Kind: "", Data: "a1", DelayMs: -5},
				{Kind: "binary", Data: "AQID"},
			}},
			{Name: "b", Match: "regex", Value: `^b\d+$`, Close: true},
		},
	}
	if err := Prepare(ru); err != nil {
		t.Fatal(err)
	}
	if ru.WS.Groups[0].Name != "a" || ru.WS.Groups[0].Match != "exact" || ru.WS.Groups[0].Kind != "text" {
		t.Fatalf("group not normalized: %+v", ru.WS.Groups[0])
	}
	if ru.WS.Groups[0].Frames[0].DelayMs != 0 || ru.WS.Groups[0].Frames[0].Kind != "text" {
		t.Fatalf("frame not normalized: %+v", ru.WS.Groups[0].Frames[0])
	}
	if !ru.WS.Groups[1].Close || ru.WS.Groups[1].CloseCode != 1000 {
		t.Fatalf("close defaults = %+v", ru.WS.Groups[1])
	}
	report := ValidateSpec(ru)
	if !report.Valid {
		t.Fatalf("valid rule rejected: %v", report.Errors)
	}
}

func TestWSEmptyConfigNormalizesToNil(t *testing.T) {
	ru := wsRule()
	ru.WS = &store.WSSpec{}
	if err := Prepare(ru); err != nil {
		t.Fatal(err)
	}
	if ru.WS != nil {
		t.Fatalf("empty ws should normalize to nil, got %+v", ru.WS)
	}
}

func TestWSEnabledWithoutGroups(t *testing.T) {
	ru := wsRule()
	ru.WS = &store.WSSpec{Enabled: true}
	if err := Prepare(ru); err != nil {
		t.Fatal(err)
	}
	if ru.WS == nil || !ru.WS.Enabled {
		t.Fatalf("enabled ws without groups should be kept: %+v", ru.WS)
	}
	report := ValidateSpec(ru)
	if !report.Valid {
		t.Fatalf("declared ws rejected: %v", report.Errors)
	}
	if !strings.Contains(strings.Join(report.Warnings, "；"), "还没有对话组") {
		t.Fatalf("warnings = %v, want missing-groups hint", report.Warnings)
	}

	ru.Mode = store.ModePassthrough
	report = ValidateSpec(ru)
	if !report.Valid {
		t.Fatalf("passthrough ws rejected: %v", report.Errors)
	}
	if !strings.Contains(strings.Join(report.Warnings, "；"), "自动录制") {
		t.Fatalf("warnings = %v, want auto-record hint", report.Warnings)
	}
}

func TestWSDeclaredWithoutGroupsRequiresGET(t *testing.T) {
	ru := wsRule()
	ru.WS = &store.WSSpec{Enabled: true}
	ru.Mock.Method = "POST"
	ru.Mode = store.ModePassthrough
	report := ValidateSpec(ru)
	if report.Valid || !strings.Contains(strings.Join(report.Errors, "；"), "GET") {
		t.Fatalf("report = %+v, want GET error", report)
	}
}

func TestWSValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		mut  func(ru *store.Rule)
		want string
	}{
		{
			name: "unknown match",
			mut: func(ru *store.Rule) {
				ru.WS = &store.WSSpec{Groups: []store.WSGroup{{Match: "startsWith", Value: "x"}}}
			},
			want: "匹配方式",
		},
		{
			name: "empty value",
			mut: func(ru *store.Rule) {
				ru.WS = &store.WSSpec{Groups: []store.WSGroup{{Match: "exact", Value: ""}}}
			},
			want: "匹配内容不能为空",
		},
		{
			name: "bad regex",
			mut: func(ru *store.Rule) {
				ru.WS = &store.WSSpec{Groups: []store.WSGroup{{Match: "regex", Value: "["}}}
			},
			want: "正则表达式错误",
		},
		{
			name: "json without path",
			mut: func(ru *store.Rule) {
				ru.WS = &store.WSSpec{Groups: []store.WSGroup{{Match: "json", Value: "x"}}}
			},
			want: "点路径",
		},
		{
			name: "binary value not base64",
			mut: func(ru *store.Rule) {
				ru.WS = &store.WSSpec{Groups: []store.WSGroup{{Match: "exact", Kind: "binary", Value: "not base64!"}}}
			},
			want: "base64",
		},
		{
			name: "binary frame not base64",
			mut: func(ru *store.Rule) {
				ru.WS = &store.WSSpec{Groups: []store.WSGroup{{
					Match: "exact", Value: "x",
					Frames: []store.WSFrame{{Kind: "binary", Data: "%%%"}},
				}}}
			},
			want: "二进制帧",
		},
		{
			name: "reserved close code",
			mut: func(ru *store.Rule) {
				ru.WS = &store.WSSpec{Groups: []store.WSGroup{{
					Match: "exact", Value: "x", Close: true, CloseCode: 1005,
				}}}
			},
			want: "关闭码",
		},
		{
			name: "method without GET",
			mut: func(ru *store.Rule) {
				ru.Mock.Method = "POST"
				ru.Upstream.Method = "POST"
				ru.Mock.Path = "/chat/${id}"
				ru.Upstream.Path = "/socket/${id}"
				ru.Examples = map[string]string{"id": "1"}
				ru.WS = &store.WSSpec{Groups: []store.WSGroup{{Match: "exact", Value: "x", Frames: []store.WSFrame{{Data: "y"}}}}}
			},
			want: "必须包含 GET",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ru := wsRule()
			tc.mut(ru)
			report := ValidateSpec(ru)
			if report.Valid {
				t.Fatalf("expected invalid report")
			}
			found := false
			for _, e := range report.Errors {
				if strings.Contains(e, tc.want) {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("errors = %v, want one containing %q", report.Errors, tc.want)
			}
		})
	}
}

func TestWSDuplicateGroupsWarn(t *testing.T) {
	ru := wsRule()
	ru.WS = &store.WSSpec{Groups: []store.WSGroup{
		{Name: "first", Match: "exact", Value: "a", Frames: []store.WSFrame{{Data: "1"}}},
		{Name: "second", Match: "exact", Value: "a", Frames: []store.WSFrame{{Data: "2"}}},
	}}
	report := ValidateSpec(ru)
	if !report.Valid {
		t.Fatalf("duplicate groups should only warn: %v", report.Errors)
	}
	found := false
	for _, w := range report.Warnings {
		if strings.Contains(w, "匹配条件相同") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("warnings = %v", report.Warnings)
	}
}
