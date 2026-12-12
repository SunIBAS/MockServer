package admin

import (
	"crypto/subtle"
	"net/http"
	"strings"
)

// WithAuth 给管理端 API 加上令牌校验；token 为空时不限制（本机开发是默认行为）。
//
// 只拦截 /admin/api/：静态页面本身不含敏感数据，允许先打开页面，
// 由前端在拿到 401 后提示输入令牌并重试，避免出现「页面打不开、无从输入」的死结。
func WithAuth(token string, next http.Handler) http.Handler {
	token = strings.TrimSpace(token)
	if token == "" {
		return next
	}
	want := []byte(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/admin/api/") || adminTokenMatch(r, want) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="mock_server admin"`)
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error": "需要管理令牌：请输入启动时 -admin-token（或环境变量 MOCK_ADMIN_TOKEN）设置的值",
			"code":  "admin_token_required",
		})
	})
}

// adminTokenMatch 依次接受 Bearer 头、X-Admin-Token 头与 Cookie，
// 用常量时间比较，避免通过响应时间猜令牌。
func adminTokenMatch(r *http.Request, want []byte) bool {
	got := ""
	if h := strings.TrimSpace(r.Header.Get("Authorization")); h != "" {
		if v, ok := strings.CutPrefix(h, "Bearer "); ok {
			got = strings.TrimSpace(v)
		} else if strings.HasPrefix(strings.ToLower(h), "bearer ") {
			got = strings.TrimSpace(h[len("bearer "):])
		}
	}
	if got == "" {
		got = strings.TrimSpace(r.Header.Get("X-Admin-Token"))
	}
	if got == "" {
		if c, err := r.Cookie(AdminTokenCookie); err == nil {
			got = c.Value
		}
	}
	if got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), want) == 1
}

// AdminTokenCookie 是管理令牌的 Cookie 名；前端登录后写入它，
// 这样直接打开下载链接（如缓存正文）也能带上凭据。
const AdminTokenCookie = "mock_admin_token"
