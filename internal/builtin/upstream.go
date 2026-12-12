// Package builtin 提供内置测试上游与内置规则样例。
//
// 上游域名 builtin.mock 不会真正解析，而是在 HTTP 传输层被本地接管，
// 因此内置样例无需启动额外进程、也不占用端口。
package builtin

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Host 是内置上游使用的虚拟域名。
const Host = "builtin.mock"

// Transport 包装真实传输层，拦截发往 builtin.mock 的请求。
func Transport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &transport{base: base}
}

type transport struct{ base http.RoundTripper }

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL == nil || !strings.EqualFold(req.URL.Hostname(), Host) {
		return t.base.RoundTrip(req)
	}
	resp := serve(req)
	if strings.EqualFold(req.Method, "HEAD") {
		resp.Body.Close()
		resp.Body = http.NoBody
		resp.ContentLength = 0
	}
	return resp, nil
}

var redactedHeaders = map[string]bool{
	"authorization":       true,
	"proxy-authorization": true,
	"cookie":              true,
	"set-cookie":          true,
	"x-api-key":           true,
}

func serve(req *http.Request) *http.Response {
	path := "/"
	if req.URL != nil && req.URL.Path != "" {
		path = strings.TrimSuffix(req.URL.Path, "/")
		if path == "" {
			path = "/"
		}
	}
	switch path {
	case "/", "/index":
		return jsonResponse(req, 200, map[string]any{
			"service":   "mock_server builtin upstream",
			"endpoints": []string{"/json", "/echo", "/text", "/sse", "/status", "/delay", "/binary"},
		})
	case "/json":
		return jsonResponse(req, 200, map[string]any{
			"message":      "hello from builtin.mock",
			"method":       req.Method,
			"path":         path,
			"query":        req.URL.Query(),
			"generated_at": time.Now().UTC().Format(time.RFC3339Nano),
			"nonce":        randomHex(),
		})
	case "/echo":
		return echoResponse(req)
	case "/text":
		body := "Mock Server 内置文本上游\n" +
			"method: " + req.Method + "\n" +
			"path: " + path + "\n" +
			"query: " + req.URL.RawQuery + "\n" +
			"time: " + time.Now().UTC().Format(time.RFC3339Nano) + "\n"
		return textResponse(req, 200, "text/plain; charset=utf-8", body)
	case "/sse":
		count := clampInt(queryInt(req, "count", 5), 1, 50)
		delay := clampInt(queryInt(req, "delay", 300), 0, 5000)
		return sseResponse(req, count, delay)
	case "/status":
		code := queryInt(req, "code", 200)
		if code < 200 || code > 599 {
			return jsonResponse(req, 400, map[string]any{
				"error": "code 必须在 200-599 之间",
				"code":  code,
			})
		}
		body := map[string]any{"status": code, "reason": http.StatusText(code)}
		if code == 204 || code == 304 {
			return emptyResponse(req, code)
		}
		return jsonResponse(req, code, body)
	case "/delay":
		ms := clampInt(queryInt(req, "ms", 800), 0, 10000)
		timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-req.Context().Done():
			return jsonResponse(req, 499, map[string]any{"error": "request canceled", "delayed_ms": ms})
		}
		return jsonResponse(req, 200, map[string]any{
			"delayed_ms":   ms,
			"finished_at":  time.Now().UTC().Format(time.RFC3339Nano),
			"request_path": path,
		})
	case "/binary":
		data := make([]byte, 256)
		for i := range data {
			data[i] = byte(i)
		}
		h := http.Header{}
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", `attachment; filename="builtin.bin"`)
		h.Set("X-Builtin-Preview", base64.StdEncoding.EncodeToString(data[:16]))
		return newResponse(req, 200, h, io.NopCloser(bytes.NewReader(data)), int64(len(data)))
	case "/ws":
		return textResponse(req, http.StatusUpgradeRequired, "text/plain; charset=utf-8",
			"builtin.mock 的 /ws 只用于规则占位；WebSocket 回放不会真的连接上游。\n")
	default:
		return jsonResponse(req, 404, map[string]any{
			"error":     "builtin.mock 没有这个接口",
			"path":      path,
			"endpoints": []string{"/json", "/echo", "/text", "/sse", "/status", "/delay", "/binary"},
		})
	}
}

func echoResponse(req *http.Request) *http.Response {
	raw, _ := io.ReadAll(io.LimitReader(req.Body, 1<<20))
	req.Body.Close()
	headers := map[string]string{}
	for name, values := range req.Header {
		if redactedHeaders[strings.ToLower(name)] {
			headers[name] = "<redacted>"
			continue
		}
		headers[name] = strings.Join(values, ", ")
	}
	body := map[string]any{
		"method":       req.Method,
		"path":         req.URL.Path,
		"query":        req.URL.Query(),
		"headers":      headers,
		"body":         string(raw),
		"body_bytes":   len(raw),
		"content_type": req.Header.Get("Content-Type"),
		"received_at":  time.Now().UTC().Format(time.RFC3339Nano),
	}
	if len(raw) > 0 {
		var v any
		if json.Unmarshal(raw, &v) == nil {
			body["body_json"] = v
		}
	}
	return jsonResponse(req, 200, body)
}

func sseResponse(req *http.Request, count, delay int) *http.Response {
	pr, pw := io.Pipe()
	h := http.Header{}
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	go func() {
		for i := 1; i <= count; i++ {
			if i > 1 && delay > 0 {
				timer := time.NewTimer(time.Duration(delay) * time.Millisecond)
				select {
				case <-timer.C:
				case <-req.Context().Done():
					timer.Stop()
					pw.CloseWithError(req.Context().Err())
					return
				}
			}
			payload, _ := json.Marshal(map[string]any{
				"seq":  i,
				"of":   count,
				"text": fmt.Sprintf("第 %d/%d 条内置事件", i, count),
				"ts":   time.Now().UTC().Format(time.RFC3339Nano),
			})
			if _, err := fmt.Fprintf(pw, "event: message\nid: %d\ndata: %s\n\n", i, payload); err != nil {
				return
			}
		}
		pw.Close()
	}()
	return newResponse(req, 200, h, pr, -1)
}

func jsonResponse(req *http.Request, status int, v any) *http.Response {
	b, _ := json.MarshalIndent(v, "", "  ")
	b = append(b, '\n')
	h := http.Header{}
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	return newResponse(req, status, h, io.NopCloser(bytes.NewReader(b)), int64(len(b)))
}

func textResponse(req *http.Request, status int, contentType, body string) *http.Response {
	h := http.Header{}
	h.Set("Content-Type", contentType)
	return newResponse(req, status, h, io.NopCloser(strings.NewReader(body)), int64(len(body)))
}

func emptyResponse(req *http.Request, status int) *http.Response {
	return newResponse(req, status, http.Header{}, http.NoBody, 0)
}

func newResponse(req *http.Request, status int, header http.Header, body io.ReadCloser, length int64) *http.Response {
	header.Set("X-Builtin", "1")
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", status, http.StatusText(status)),
		StatusCode:    status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        header,
		Body:          body,
		ContentLength: length,
		Request:       req,
	}
}

func queryInt(req *http.Request, key string, def int) int {
	v := req.URL.Query().Get(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func clampInt(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func randomHex() string {
	return fmt.Sprintf("%x", time.Now().UnixNano())
}

// UpstreamURL 返回内置上游某个接口的完整地址。
func UpstreamURL(path string, query url.Values) string {
	u := url.URL{Scheme: "http", Host: Host, Path: path}
	if len(query) > 0 {
		u.RawQuery = query.Encode()
	}
	return u.String()
}
