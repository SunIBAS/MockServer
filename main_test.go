package main

import (
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mock_server/internal/store"
)

// TestMuxAdminRedirect /admin 必须跳到 /admin/，否则相对路径的静态资源会解析错。
func TestMuxAdminRedirect(t *testing.T) {
	h := newMux(http.NotFoundHandler(), http.NotFoundHandler())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "http://x/admin", nil))
	if w.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/admin/" {
		t.Errorf("Location = %q, want /admin/", loc)
	}
}

// TestMuxRoutesAdminAndProxy 确认 /admin/* 与其余路径分别进入管理端与代理。
func TestMuxRoutesAdminAndProxy(t *testing.T) {
	adminH := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	proxyH := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	})
	h := newMux(adminH, proxyH)

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "http://x/admin/api/rules", nil))
	if w.Code != http.StatusTeapot {
		t.Errorf("admin 路由 = %d, want 418", w.Code)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "http://x/redirect/demo/x", nil))
	if w.Code != http.StatusAccepted {
		t.Errorf("代理路由 = %d, want 202", w.Code)
	}
}

// TestRecoverWrapReturns500 handler panic 时必须返回 500 JSON，而不是断开连接。
func TestRecoverWrapReturns500(t *testing.T) {
	h := recoverWrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom")
	}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "http://x/anything", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", w.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是 JSON: %s", w.Body.String())
	}
	if _, ok := body["error"]; !ok {
		t.Errorf("响应缺少 error 字段: %v", body)
	}
}

// TestApplySavedRuntimeConfigPriority 优先级：显式参数 > 设置页保存值 > 默认值。
func TestApplySavedRuntimeConfigPriority(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.SetRuntimeConfig(store.RuntimeConfig{
		Addr: "0.0.0.0:9000", MaxBodyMB: 64, UpstreamTimeoutSec: 45,
	}); err != nil {
		t.Fatal(err)
	}

	old := flag.CommandLine
	defer func() { flag.CommandLine = old }()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:8080", "")
	mb := fs.Int64("max-body", 32, "")
	to := fs.Duration("upstream-timeout", 30*time.Second, "")
	tk := fs.String("admin-token", "", "")
	flag.CommandLine = fs

	// 未显式传参：使用已保存的地址、上限与超时。
	gotAddr, gotMB, gotTO, _ := applySavedRuntimeConfig(st, *addr, *mb, *to, *tk)
	if gotAddr != "0.0.0.0:9000" || gotMB != 64 || gotTO != 45*time.Second {
		t.Fatalf("saved config not applied: %q %d %v", gotAddr, gotMB, gotTO)
	}

	// 显式传参覆盖保存值。
	if err := fs.Set("addr", "127.0.0.1:9999"); err != nil {
		t.Fatal(err)
	}
	if err := fs.Set("max-body", "8"); err != nil {
		t.Fatal(err)
	}
	if err := fs.Set("upstream-timeout", "5s"); err != nil {
		t.Fatal(err)
	}
	gotAddr, gotMB, gotTO, _ = applySavedRuntimeConfig(st, *addr, *mb, *to, *tk)
	if gotAddr != "127.0.0.1:9999" || gotMB != 8 || gotTO != 5*time.Second {
		t.Fatalf("explicit flags should win: %q %d %v", gotAddr, gotMB, gotTO)
	}
}

// TestProtectedNote 启动日志的授权提示不能把「未设令牌 + 非本机监听」说成安全。
func TestProtectedNote(t *testing.T) {
	cases := []struct {
		addr, token string
		wantWarn    bool
	}{
		{"127.0.0.1:8080", "", false},
		{"127.0.0.1:8080", "t", false},
		{"0.0.0.0:8080", "", true},
		{"0.0.0.0:8080", "t", false},
	}
	for _, c := range cases {
		got := protectedNote(c.addr, c.token)
		isWarn := strings.HasPrefix(got, "警告")
		if isWarn != c.wantWarn {
			t.Errorf("protectedNote(%q,%q) = %q, wantWarn=%v", c.addr, c.token, got, c.wantWarn)
		}
	}
}
