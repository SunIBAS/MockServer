package mockgen

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRenderJSON_MockJSSyntax(t *testing.T) {
	tpl := `{
		"code": 0,
		"page": "${int:page|1}",
		"keyword": "${q|all}",
		"user_id": "${id}",
		"list|5": [{
			"id|+1": 1001,
			"name": "@cname",
			"email": "@email",
			"phone": "@phone",
			"role|1": ["admin", "editor", "viewer"],
			"age|18-60": 1,
			"price|10-99.2": 1,
			"active|1": true,
			"created_at": "@datetime",
			"avatar": "@image(120x120,#2563eb,U)"
		}]
	}`
	vars := map[string]string{"id": "42", "page": "3"}
	out, err := RenderJSON([]byte(tpl), vars, Options{Seed: 12345, Now: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatalf("RenderJSON error: %v", err)
	}
	var got struct {
		Code    int    `json:"code"`
		Page    int    `json:"page"`
		Keyword string `json:"keyword"`
		UserID  string `json:"user_id"`
		List    []struct {
			ID        int64   `json:"id"`
			Name      string  `json:"name"`
			Email     string  `json:"email"`
			Phone     string  `json:"phone"`
			Role      string  `json:"role"`
			Age       int     `json:"age"`
			Price     float64 `json:"price"`
			Active    bool    `json:"active"`
			CreatedAt string  `json:"created_at"`
			Avatar    string  `json:"avatar"`
		} `json:"list"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal result: %v, raw=%s", err, string(out))
	}
	if got.Page != 3 {
		t.Fatalf("want page=3, got %d", got.Page)
	}
	if got.Keyword != "all" {
		t.Fatalf("want default keyword=all, got %q", got.Keyword)
	}
	if got.UserID != "42" {
		t.Fatalf("want user_id=42, got %q", got.UserID)
	}
	if len(got.List) != 5 {
		t.Fatalf("want 5 items, got %d", len(got.List))
	}
	for i, item := range got.List {
		if item.ID != int64(1001+i) {
			t.Fatalf("item %d want id=%d, got %d", i, 1001+i, item.ID)
		}
		if item.Name == "" || !strings.Contains(item.Email, "@") || len(item.Phone) != 11 {
			t.Fatalf("item %d invalid profile: %+v", i, item)
		}
		if item.Age < 18 || item.Age > 60 {
			t.Fatalf("item %d age out of range: %d", i, item.Age)
		}
		if item.Price < 10 || item.Price > 99.99 {
			t.Fatalf("item %d price out of range: %v", i, item.Price)
		}
		if !strings.HasPrefix(item.Avatar, "data:image/svg+xml;utf8,") {
			t.Fatalf("item %d invalid avatar: %s", i, item.Avatar)
		}
	}
}

func TestRenderTextAndPlaceholders(t *testing.T) {
	got := RenderText("hello ${name|world}, code=@int(1000,9999), uuid=@uuid", map[string]string{"name": "alice"}, Options{Seed: 99})
	if !strings.HasPrefix(got, "hello alice, code=") || !strings.Contains(got, "uuid=") {
		t.Fatalf("unexpected RenderText output: %s", got)
	}
	if len(SupportedPlaceholders()) < 20 {
		t.Fatalf("expected rich placeholder list")
	}
}
