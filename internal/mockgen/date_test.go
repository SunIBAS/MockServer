package mockgen

import (
	"encoding/json"
	"testing"
	"time"
)

func TestRenderJSON_DatePlaceholders(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 30, 0, 0, time.UTC)
	tpl := `{
		"ago": "@date_ago(7)",
		"ago_iso": "@date_ago(3,iso)",
		"ago_dt": "@date_ago(1,datetime)",
		"range_fixed": "@date_range(2026-12-01,2026-12-03)",
		"range_recent": "@date_range(-6,0)",
		"range_default": "@date_range"
	}`
	out, err := RenderJSON([]byte(tpl), nil, Options{Seed: 42, Now: now})
	if err != nil {
		t.Fatalf("RenderJSON error: %v", err)
	}
	var got map[string]string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal: %v raw=%s", err, string(out))
	}
	if got["ago"] != "2026-12-09" {
		t.Errorf("ago=%q want 2026-12-09", got["ago"])
	}
	if got["ago_iso"] != "2026-12-13T10:30:00Z" {
		t.Errorf("ago_iso=%q want 2026-12-13T10:30:00Z", got["ago_iso"])
	}
	if got["ago_dt"] != "2026-12-15 10:30:00" {
		t.Errorf("ago_dt=%q want 2026-12-15 10:30:00", got["ago_dt"])
	}
	if got["range_fixed"] < "2026-12-01" || got["range_fixed"] > "2026-12-03" {
		t.Errorf("range_fixed=%q out of range", got["range_fixed"])
	}
	if got["range_recent"] < "2026-12-10" || got["range_recent"] > "2026-12-16" {
		t.Errorf("range_recent=%q out of range", got["range_recent"])
	}
	if got["range_default"] < "2026-11-17" || got["range_default"] > "2026-12-16" {
		t.Errorf("range_default=%q out of range", got["range_default"])
	}
}
