package rule

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"

	"mock_server/internal/store"
)

// normalizeWS 规范化 WebSocket 对话组：补默认值、裁剪空白、丢弃空配置。
func normalizeWS(ws *store.WSSpec) *store.WSSpec {
	if ws == nil {
		return nil
	}
	out := &store.WSSpec{
		Enabled:     ws.Enabled,
		Groups:      make([]store.WSGroup, 0, len(ws.Groups)),
		Unsolicited: normalizeWSFrames(ws.Unsolicited),
	}
	for _, g := range ws.Groups {
		g.Name = strings.TrimSpace(g.Name)
		g.Match = strings.ToLower(strings.TrimSpace(g.Match))
		if g.Match == "" {
			g.Match = "exact"
		}
		g.Path = strings.TrimSpace(g.Path)
		g.Kind = store.FrameKind(g.Kind)
		g.Frames = normalizeWSFrames(g.Frames)
		if g.Close && g.CloseCode == 0 {
			g.CloseCode = 1000
		}
		out.Groups = append(out.Groups, g)
	}
	if !out.Enabled && len(out.Groups) == 0 && len(out.Unsolicited) == 0 {
		return nil
	}
	return out
}

func normalizeWSFrames(frames []store.WSFrame) []store.WSFrame {
	if len(frames) == 0 {
		return nil
	}
	out := make([]store.WSFrame, len(frames))
	for i, f := range frames {
		f.Kind = store.FrameKind(f.Kind)
		if f.DelayMs < 0 {
			f.DelayMs = 0
		}
		out[i] = f
	}
	return out
}

var reservedCloseCodes = map[int]bool{1004: true, 1005: true, 1006: true, 1015: true}

func validateWS(ru *store.Rule, r *ValidationReport) {
	ws := ru.WS
	if ws == nil || (!ws.Enabled && len(ws.Groups) == 0 && len(ws.Unsolicited) == 0) {
		return
	}
	if !methodAllowsWS(ru.Mock.Method) {
		r.addError("WebSocket 规则的方法必须包含 GET（握手请求固定为 GET）")
	}
	if len(ws.Groups) == 0 && len(ws.Unsolicited) == 0 && store.NormalizeMode(ru.Mode) != store.ModePassthrough {
		r.addWarning("已标记为 WebSocket，但还没有对话组：正常/拦截模式无法建立连接，建议改用透传模式或先录制对话组")
	}
	if ru.CacheEnabled {
		r.addWarning("WebSocket 会话会在连接结束后记录日志，但不经过 HTTP 缓存")
	}
	if store.NormalizeMode(ru.Mode) == store.ModePassthrough {
		if len(ws.Groups) == 0 && len(ws.Unsolicited) == 0 {
			r.addWarning("透传模式会实时转发上游消息，连接结束后自动录制对话组")
		} else {
			r.addWarning("透传模式实时转发上游消息，连接结束后会用录制结果覆盖当前对话组")
		}
	}

	for i, g := range ws.Groups {
		label := strings.TrimSpace(g.Name)
		if label == "" {
			label = fmt.Sprintf("第 %d 组", i+1)
		}
		switch g.Match {
		case "exact", "contains", "regex":
			if g.Value == "" {
				r.addError(fmt.Sprintf("对话组 %s 的匹配内容不能为空", label))
			}
		case "json":
			if g.Path == "" {
				r.addError(fmt.Sprintf("对话组 %s 使用 JSON 匹配，需要填写点路径", label))
			}
			if g.Value == "" {
				r.addError(fmt.Sprintf("对话组 %s 的匹配内容不能为空", label))
			}
		default:
			r.addError(fmt.Sprintf("对话组 %s 的匹配方式 %q 无效（exact/contains/regex/json）", label, g.Match))
		}
		if g.Match == "regex" {
			if _, err := regexp.Compile(g.Value); err != nil {
				r.addError(fmt.Sprintf("对话组 %s 的正则表达式错误: %v", label, err))
			}
		}
		if store.FrameKind(g.Kind) == "binary" {
			if _, err := base64.StdEncoding.DecodeString(strings.TrimSpace(g.Value)); err != nil {
				r.addError(fmt.Sprintf("对话组 %s 匹配的是二进制消息，匹配内容必须是 base64: %v", label, err))
			}
		}
		validateWSFrames(g.Frames, "对话组 "+label, r)
		if len(g.Frames) == 0 && !g.Close {
			r.addWarning(fmt.Sprintf("对话组 %s 没有预设消息，命中后不会返回任何内容", label))
		}
		if g.Close {
			code := g.CloseCode
			if code != 0 && (code < 1000 || code > 4999 || reservedCloseCodes[code]) {
				r.addError(fmt.Sprintf("对话组 %s 的关闭码 %d 无效（可用 1000-4999，1004/1005/1006/1015 为保留码）", label, code))
			}
		}
	}
	validateWSFrames(ws.Unsolicited, "开场消息", r)

	seen := map[string]int{}
	for i, g := range ws.Groups {
		if g.Match != "exact" {
			continue
		}
		key := store.FrameKind(g.Kind) + "\x00" + g.Value
		if j, ok := seen[key]; ok {
			r.addWarning(fmt.Sprintf("第 %d 组与第 %d 组的匹配条件相同，后面的不会生效", i+1, j+1))
			continue
		}
		seen[key] = i
	}
}

func validateWSFrames(frames []store.WSFrame, label string, r *ValidationReport) {
	for i, f := range frames {
		pos := fmt.Sprintf("%s第 %d 帧", label, i+1)
		if f.DelayMs < 0 {
			r.addError(pos + "的延迟不能为负数")
		} else if f.DelayMs > 600000 {
			r.addWarning(pos + "的延迟超过 10 分钟")
		}
		if store.FrameKind(f.Kind) == "binary" {
			b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(f.Data))
			if err != nil {
				r.addError(pos + "是二进制帧，内容必须是 base64: " + err.Error())
			} else if len(b) > store.MaxWSFrameBytes {
				r.addError(fmt.Sprintf("%s超过单帧上限 %d 字节", pos, store.MaxWSFrameBytes))
			}
		} else if len(f.Data) > store.MaxWSFrameBytes {
			r.addError(fmt.Sprintf("%s超过单帧上限 %d 字节", pos, store.MaxWSFrameBytes))
		}
	}
}

func methodAllowsWS(m string) bool {
	if m == "" || m == "*" {
		return true
	}
	for _, part := range strings.Split(m, ",") {
		if strings.EqualFold(strings.TrimSpace(part), "GET") {
			return true
		}
	}
	return false
}
