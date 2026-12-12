package proxy

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mock_server/internal/store"
)

func TestRedactQuery(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"空", "", ""},
		{"无敏感项", "x=1&y=2&z=3", "x=1&y=2&z=3"},
		{"token", "x=1&token=secret123", "token=%2A%2A%2A&x=1"},
		{"大小写", "TOKEN=abc", "TOKEN=%2A%2A%2A"},
		{"api_key", "api_key=k&page=2", "api_key=%2A%2A%2A&page=2"},
		{"多个敏感项", "sign=1&password=2", "password=%2A%2A%2A&sign=%2A%2A%2A"},
		{"无值参数保持", "flag", "flag"},
	}
	for _, c := range cases {
		if got := redactQuery(c.in); got != c.want {
			t.Errorf("%s: redactQuery(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
	if got := redactQuery("access_token=abcdef"); strings.Contains(got, "abcdef") {
		t.Errorf("token value leaked: %q", got)
	}
}

func TestRedactQueryFallback(t *testing.T) {
	// 含非法转义的查询串无法被 ParseQuery 解析，仍需打码，不能原样落盘。
	got := redactQuery("token=%zz&x=1")
	if strings.Contains(got, "zz") {
		t.Errorf("fallback leaked value: %q", got)
	}
	if !strings.Contains(got, "x=1") {
		t.Errorf("fallback lost non-sensitive params: %q", got)
	}
}

func TestRemoteIP(t *testing.T) {
	cases := map[string]string{
		"127.0.0.1:1234":     "127.0.0.1",
		"[::1]:5678":         "::1",
		"[fe80::1]:80":       "fe80::1",
		"192.168.1.10:65535": "192.168.1.10",
		"::1":                "::1",
	}
	for addr, want := range cases {
		r := &http.Request{}
		r.RemoteAddr = addr
		if got := remoteIP(r); got != want {
			t.Errorf("remoteIP(%q) = %q, want %q", addr, got, want)
		}
	}
}

func TestRemoteIPForwardedHeader(t *testing.T) {
	h, st, _ := newTestHandler(t)
	var forwarded string
	h.Client = &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		forwarded = r.Header.Get("X-Forwarded-For")
		return respWithBody(200, http.Header{}, []byte("ok")), nil
	})}
	if err := st.CreateRule(&store.Rule{
		Name: "fwd", Enabled: true, Methods: []string{"*"},
		LocalPath: "/fwd", TargetURL: "http://127.0.0.1:9/fwd", CacheEnabled: false,
	}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "http://x/fwd", nil)
	req.RemoteAddr = "[::1]:5678"
	do(h, req)
	if forwarded != "::1" {
		t.Errorf("X-Forwarded-For = %q, want ::1", forwarded)
	}
}
