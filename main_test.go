package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
