package proxy

import (
	"net/http"
	"strings"
)

const corsExposedHeaders = "X-Cache, X-Cache-Key, X-Cache-Variant, X-Mock-Scenario, X-Mock-Dataset, X-Total-Count, X-SSE-Cache, X-WS-Groups, Content-Length, Content-Disposition"

var corsMethods = []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"}

// WithCORS 为代理入口开启跨域：回显任意 Origin（允许携带凭据）、允许任意方法与请求头，
// 并直接响应预检请求，不再进入规则匹配与上游转发。
func WithCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == "" {
			next.ServeHTTP(w, r)
			return
		}

		h := w.Header()
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Access-Control-Allow-Credentials", "true")
		h.Set("Access-Control-Expose-Headers", corsExposedHeaders)
		addVary(h, "Origin")

		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			addVary(h, "Access-Control-Request-Method")
			addVary(h, "Access-Control-Request-Headers")
			h.Set("Access-Control-Allow-Methods", corsAllowMethods(r.Header.Get("Access-Control-Request-Method")))
			if reqHeaders := strings.TrimSpace(r.Header.Get("Access-Control-Request-Headers")); reqHeaders != "" {
				h.Set("Access-Control-Allow-Headers", reqHeaders)
			}
			if strings.EqualFold(r.Header.Get("Access-Control-Request-Private-Network"), "true") {
				h.Set("Access-Control-Allow-Private-Network", "true")
			}
			h.Set("Access-Control-Max-Age", "86400")
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// corsAllowMethods 返回允许的方法列表；自定义方法（如 PROPFIND）直接回显。
func corsAllowMethods(requested string) string {
	for _, m := range corsMethods {
		if strings.EqualFold(m, requested) {
			return strings.Join(corsMethods, ", ")
		}
	}
	if requested == "" {
		return strings.Join(corsMethods, ", ")
	}
	return requested + ", " + strings.Join(corsMethods, ", ")
}

func addVary(h http.Header, value string) {
	for _, line := range h.Values("Vary") {
		for _, item := range strings.Split(line, ",") {
			if strings.EqualFold(strings.TrimSpace(item), value) {
				return
			}
		}
	}
	h.Add("Vary", value)
}

// isCORSHeader 判断上游/缓存中的跨域响应头，写出时统一丢弃，改用入口中间件生成的值。
func isCORSHeader(key string) bool {
	return strings.HasPrefix(http.CanonicalHeaderKey(key), "Access-Control-")
}
