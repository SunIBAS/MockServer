package admin

import (
	"crypto/subtle"
	"net/http"
	"strings"
	"sync/atomic"
)

// tokenHolder 保存当前令牌，用指针传递，支持运行时热更新（前端配置页改令牌后立即生效）。
type tokenHolder struct{ cur atomic.Value }

func newTokenHolder(token string) *tokenHolder {
	h := &tokenHolder{}
	h.set(token)
	return h
}

func (h *tokenHolder) get() string {
	if h == nil || h.cur.Load() == nil {
		return ""
	}
	return h.cur.Load().(string)
}
func (h *tokenHolder) set(t string) { h.cur.Store(strings.TrimSpace(t)) }

// Set 更新 holder 中的令牌（空字符串表示清除，之后不校验）。
func (h *tokenHolder) Set(t string) { h.set(t) }

// WithAuth 给管理端 API 加上令牌校验；token 为空时不限制（本机开发是默认行为）。
// 令牌用共享 holder 保存，可经返回的 setter 在运行时热更新（见 admin.WithSettings 的 applyToken）。
//
// 只拦截 /admin/api/：静态页面本身不含敏感数据，允许先打开页面，
// 由前端在拿到 401 后提示输入令牌并重试，避免出现「页面打不开、无从输入」的死结。
func WithAuth(token string, next http.Handler) http.Handler {
	h := newTokenHolder(token)
	return &authHandler{next: next, holder: h}
}

// WithAuthHolder 与 WithAuth 相同，但由调用方持有 holder 以便热更新令牌。
// main 启动时应先建 holder，再以它包装 admin 处理器；
// 配置页改令牌时调 holder.set(新令牌)，下一次请求即生效。
func WithAuthHolder(h *tokenHolder, next http.Handler) http.Handler {
	return &authHandler{next: next, holder: h}
}

// NewTokenHolder 创建一个可热更新的令牌 holder。
func NewTokenHolder(token string) *tokenHolder { return newTokenHolder(token) }

// TokenHolder 是调用方可见的令牌持有者类型别名。
type TokenHolder = tokenHolder

type authHandler struct {
	next   http.Handler
	holder *tokenHolder
}

func (a *authHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	want := strings.TrimSpace(a.holder.get())
	protected := strings.HasPrefix(r.URL.Path, "/admin/api/") || r.URL.Path == "/admin/mcp"
	if !protected || want == "" || adminTokenMatch(r, []byte(want)) {
		a.next.ServeHTTP(w, r)
		return
	}
	w.Header().Set("WWW-Authenticate", `Bearer realm="mock_server admin"`)
	writeJSON(w, http.StatusUnauthorized, map[string]any{
		"error": "需要管理令牌：请输入启动时 -admin-token（或环境变量 MOCK_ADMIN_TOKEN）设置的值",
		"code":  "admin_token_required",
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
