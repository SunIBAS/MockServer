package proxy

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"mock_server/internal/rule"
	"mock_server/internal/store"
)

var errSSETooLarge = errors.New("SSE 消息超过缓存上限")

func isSSEHeader(h http.Header) bool {
	return isSSEContent(h.Get("Content-Type"))
}

func isSSEContent(ct string) bool {
	return strings.Contains(strings.ToLower(ct), "text/event-stream")
}

// nextSSEBlock 读取一个完整事件块（直到空行）；eof 表示流已结束。
func nextSSEBlock(br *bufio.Reader, max int64) (block []byte, eof bool, err error) {
	var buf bytes.Buffer
	for {
		line, rerr := br.ReadBytes('\n')
		if len(line) > 0 {
			if int64(buf.Len()+len(line)) > max {
				return nil, false, errSSETooLarge
			}
			buf.Write(line)
			if isBlankSSELine(line) {
				return buf.Bytes(), false, nil
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				if buf.Len() > 0 {
					return buf.Bytes(), true, nil
				}
				return nil, true, nil
			}
			return nil, false, rerr
		}
	}
}

func isBlankSSELine(line []byte) bool {
	s := strings.TrimRight(string(line), "\r\n")
	return s == ""
}

// streamSSE 首次请求：边转发事件边记录，流结束后把完整消息与时间间隔写入缓存。
// detach 非空时表示本次可缓存：客户端提前断开后仍继续读完上游，保证录制完整。
func (h *Handler) streamSSE(w http.ResponseWriter, r *http.Request, ru *store.Rule, resp *http.Response,
	upReq *rule.UpstreamRequest, data *rule.RequestData, keyHash, keyDisplay string,
	vars map[string]string, label string, start time.Time, detach func()) {
	defer resp.Body.Close()

	keepRecording := detach != nil
	if keepRecording {
		detach()
	}

	header := resp.Header.Clone()
	writeStreamHead(w, header, label, keyHash)
	w.WriteHeader(resp.StatusCode)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	br := bufio.NewReader(resp.Body)
	var body bytes.Buffer
	var delays []int64
	last := time.Now()
	remaining := h.effectiveMaxBody()
	clientGone := false

	for {
		block, eof, err := nextSSEBlock(br, remaining)
		if err != nil {
			h.log(r, ru, label, resp.StatusCode, start, "SSE 录制中断: "+err.Error(), keyHash, vars)
			return
		}
		if len(block) > 0 {
			body.Write(block)
			remaining -= int64(len(block))
			delays = append(delays, time.Since(last).Milliseconds())
			last = time.Now()
			if !clientGone {
				if _, werr := w.Write(block); werr != nil {
					if !keepRecording {
						// 客户端已断开：不缓存不完整的流。
						h.log(r, ru, label, resp.StatusCode, start, "客户端断开，SSE 未写入缓存", keyHash, vars)
						return
					}
					// 客户端断开但缓存可用：停止写客户端，继续把上游读完。
					clientGone = true
				} else if flusher != nil {
					flusher.Flush()
				}
			}
		}
		if eof {
			break
		}
	}

	if keyHash != "" && body.Len() > 0 {
		h.storeEntry(ru, r, data, upReq, &fetchResult{
			status: resp.StatusCode, header: header, body: body.Bytes(), sseDelays: delays,
		}, keyHash, keyDisplay, vars)
	}
	h.log(r, ru, label, resp.StatusCode, start, "", keyHash, vars)
}

// replaySSE 命中缓存后回放：burst 立即推送，interval 按上次事件间隔推送。
func (h *Handler) replaySSE(w http.ResponseWriter, r *http.Request, status int, header map[string][]string,
	body []byte, delays []int64, mode, label, keyHash string) {
	hdr := http.Header{}
	for k, vv := range header {
		hdr[k] = append([]string(nil), vv...)
	}
	writeStreamHead(w, hdr, label, keyHash)
	w.WriteHeader(status)
	flusher, _ := w.(http.Flusher)

	if mode != "interval" || len(delays) == 0 {
		_, _ = w.Write(body)
		if flusher != nil {
			flusher.Flush()
		}
		return
	}

	br := bufio.NewReader(bytes.NewReader(body))
	i := 0
	for {
		block, eof, err := nextSSEBlock(br, int64(len(body))+1)
		if err != nil {
			return
		}
		if len(block) > 0 {
			if i < len(delays) && delays[i] > 0 {
				timer := time.NewTimer(time.Duration(delays[i]) * time.Millisecond)
				select {
				case <-timer.C:
				case <-r.Context().Done():
					timer.Stop()
					return
				}
			}
			i++
			if _, werr := w.Write(block); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if eof {
			return
		}
	}
}

// writeStreamHead 写出流式响应头；不使用 Content-Length，交给分块传输。
func writeStreamHead(w http.ResponseWriter, header http.Header, label, keyHash string) {
	for k, vv := range header {
		if hopHeaders[k] || k == "Content-Length" || k == "X-Cache" || isCORSHeader(k) {
			continue
		}
		for _, v := range vv {
			w.Header().Add(k, v)
		}
	}
	w.Header().Set("X-Cache", label)
	if keyHash != "" {
		w.Header().Set("X-Cache-Key", keyHash)
	}
	mode := "RECORD"
	if label == "HIT" {
		mode = "REPLAY"
	}
	w.Header().Set("X-SSE-Cache", mode)
	w.Header().Del("Content-Length")
}
