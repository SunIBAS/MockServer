package proxy

import (
	"net/url"
	"strings"
)

// redactedQueryValue 敏感 Query 参数被打码后的值。
const redactedQueryValue = "***"

// sensitiveQueryParams 是不应明文落盘的 Query 参数名（大小写不敏感）。
// 请求日志会写入 SQLite 并在管理界面「日志」页原样展示，
// `?token=...`、`?api_key=...` 这类凭据必须在入库前打码。
var sensitiveQueryParams = map[string]bool{
	"token":           true,
	"access_token":    true,
	"refresh_token":   true,
	"id_token":        true,
	"auth":            true,
	"authorization":   true,
	"apikey":          true,
	"api_key":         true,
	"api-key":         true,
	"key":             true,
	"secret":          true,
	"client_secret":   true,
	"password":        true,
	"passwd":          true,
	"pwd":             true,
	"sign":            true,
	"signature":       true,
	"sig":             true,
	"ticket":          true,
	"session":         true,
	"sessionid":       true,
	"session_id":      true,
	"jsessionid":      true,
	"cookie":          true,
	"credential":      true,
	"credentials":     true,
	"private_key":     true,
	"accesskey":       true,
	"access_key":      true,
	"access_key_id":   true,
	"awsaccesskeyid":  true,
	"x-amz-signature": true,
}

// isSensitiveQueryParam 判断 Query 参数名是否属于凭据类字段。
func isSensitiveQueryParam(name string) bool {
	return sensitiveQueryParams[strings.ToLower(strings.TrimSpace(name))]
}

// redactQuery 把 Query 中的敏感参数值替换为 `***`，保留参数名便于排查。
// 解析失败时退回按 `&`/`=` 逐段处理，保证不会把原文漏进日志。
func redactQuery(raw string) string {
	if raw == "" {
		return ""
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return redactQueryFallback(raw)
	}
	redacted := false
	for name := range values {
		if !isSensitiveQueryParam(name) {
			continue
		}
		values[name] = []string{redactedQueryValue}
		redacted = true
	}
	if !redacted {
		return raw
	}
	return values.Encode()
}

// redactQueryFallback 在 Query 无法解析时逐段打码，尽量保留原始顺序。
func redactQueryFallback(raw string) string {
	parts := strings.Split(raw, "&")
	for i, part := range parts {
		name, _, hasValue := strings.Cut(part, "=")
		if hasValue && isSensitiveQueryParam(name) {
			parts[i] = name + "=" + redactedQueryValue
		}
	}
	return strings.Join(parts, "&")
}
