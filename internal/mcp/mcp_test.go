package mcp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"mock_server/internal/admin"
	"mock_server/internal/store"
)

func TestMCP_HTTPAndStdio(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ad := admin.NewServer(st, nil)
	srv := New(st, ad)
	ad.MountMCP(srv)

	// 1. HTTP GET info (经由 admin.Server 路由分发，覆盖 ServeMux 路由冲突回归)
	rec := httptest.NewRecorder()
	ad.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/mcp", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"streamable-http"`) {
		t.Fatalf("GET /admin/mcp failed: %d %s", rec.Code, rec.Body.String())
	}

	// 2. HTTP initialize + tools/list + mock_apply + mock_dataset_inspect + mock_switch_scenario
	rpc := func(body string) map[string]any {
		r := httptest.NewRecorder()
		srv.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/admin/mcp", bytes.NewBufferString(body)))
		if r.Code != http.StatusOK {
			t.Fatalf("rpc status=%d body=%s", r.Code, r.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(r.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal rpc: %v", err)
		}
		if out["error"] != nil {
			t.Fatalf("rpc returned error: %+v", out["error"])
		}
		return out
	}

	initRes := rpc(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	if initRes["result"] == nil {
		t.Fatalf("missing initialize result")
	}

	listRes := rpc(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	tools := listRes["result"].(map[string]any)["tools"].([]any)
	if len(tools) < 7 {
		t.Fatalf("expected >=7 tools, got %d", len(tools))
	}

	applyRes := rpc(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"mock_apply","arguments":{
		"group":{"slug":"shop","name":"电商"},
		"datasets":[{"name":"items","seed":1,"seed_template":{"items|4":[{"id|+1":1,"title":"@ctitle"}]},"auto_crud":{"base_path":"/api/items"}}],
		"rules":[{"name":"健康检查","method":"GET","path":"/api/health","template":{"ok":true},"scenarios":[{"id":"down","name":"维护中","status":503,"template":{"ok":false}}]}]
	}}}`)
	if applyRes["result"].(map[string]any)["isError"] == true {
		t.Fatalf("mock_apply failed: %+v", applyRes)
	}

	// 3. stdio mode: mock_dataset_inspect + mock_switch_scenario
	stdioIn := strings.Join([]string{
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"mock_dataset_inspect","arguments":{"group_slug":"shop","name":"items"}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"mock_switch_scenario","arguments":{"group_slug":"shop","method":"GET","path":"/api/health","scenario":"down"}}}`,
	}, "\n") + "\n"
	var stdioOut bytes.Buffer
	if err := srv.ServeStdio(strings.NewReader(stdioIn), &stdioOut); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(stdioOut.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `\"total\": 4`) || !strings.Contains(lines[1], `\"active_scenario\": \"down\"`) {
		t.Fatalf("unexpected stdio output: %s", stdioOut.String())
	}
}
