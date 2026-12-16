package dataset

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"testing"

	"mock_server/internal/store"
)

func TestDatasetCRUD_FilterSortPageAndValidation(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	g := &store.Group{Name: "CMS", Slug: "cms"}
	if err := st.CreateGroup(g); err != nil {
		t.Fatalf("create group: %v", err)
	}
	ds := &store.Dataset{
		GroupID:        g.ID,
		Name:           "users",
		IDField:        "id",
		UniqueFields:   []string{"email"},
		RequiredFields: []string{"name", "email"},
		SearchFields:   []string{"name", "email"},
		SeedTemplate: json.RawMessage(`[
			{"id": 1, "name": "Alice", "email": "alice@example.com", "role": "admin", "score": 90},
			{"id": 2, "name": "Bob", "email": "bob@example.com", "role": "editor", "score": 70},
			{"id": 3, "name": "Charlie", "email": "charlie@example.com", "role": "editor", "score": 85}
		]`),
	}
	if err := st.CreateDataset(ds); err != nil {
		t.Fatalf("create dataset: %v", err)
	}
	n, err := Seed(st, ds, 1)
	if err != nil || n != 3 {
		t.Fatalf("seed failed: n=%d err=%v", n, err)
	}
	ru := &store.Rule{GroupID: g.ID}

	// 1. list with filter + sort + pagination
	q := url.Values{"role": {"editor"}, "sort": {"-score"}, "page": {"1"}, "pageSize": {"1"}}
	status, _, body := Execute(st, ru, &store.MockDatasetOp{Name: "users", Op: "list"}, nil, q, nil, 200)
	if status != http.StatusOK {
		t.Fatalf("list status=%d body=%s", status, string(body))
	}
	var listRes struct {
		Data []struct {
			ID    int    `json:"id"`
			Name  string `json:"name"`
			Score int    `json:"score"`
		} `json:"data"`
		Meta struct {
			Total      int `json:"total"`
			Page       int `json:"page"`
			PageSize   int `json:"pageSize"`
			TotalPages int `json:"totalPages"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(body, &listRes); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if listRes.Meta.Total != 2 || listRes.Meta.TotalPages != 2 || len(listRes.Data) != 1 || listRes.Data[0].Name != "Charlie" {
		t.Fatalf("unexpected list result: %+v", listRes)
	}

	// 2. create missing required field -> 422
	status, _, body = Execute(st, ru, &store.MockDatasetOp{Name: "users", Op: "create"}, nil, nil, []byte(`{"name":"Dave"}`), 201)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("want 422, got %d body=%s", status, string(body))
	}

	// 3. create duplicate email -> 409
	status, _, body = Execute(st, ru, &store.MockDatasetOp{Name: "users", Op: "create"}, nil, nil, []byte(`{"name":"Dup","email":"alice@example.com"}`), 201)
	if status != http.StatusConflict {
		t.Fatalf("want 409, got %d body=%s", status, string(body))
	}

	// 4. create valid -> 201 with auto id=4
	status, _, body = Execute(st, ru, &store.MockDatasetOp{Name: "users", Op: "create"}, nil, nil, []byte(`{"name":"Dave","email":"dave@example.com","role":"viewer"}`), 201)
	if status != http.StatusCreated {
		t.Fatalf("want 201, got %d body=%s", status, string(body))
	}
	var created struct {
		Data struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		} `json:"data"`
	}
	_ = json.Unmarshal(body, &created)
	if created.Data.ID != 4 || created.Data.Name != "Dave" {
		t.Fatalf("unexpected created: %+v", created)
	}

	// 5. patch id=4 -> persists
	status, _, _ = Execute(st, ru, &store.MockDatasetOp{Name: "users", Op: "patch"}, map[string]string{"id": "4"}, nil, []byte(`{"role":"admin"}`), 200)
	if status != http.StatusOK {
		t.Fatalf("patch want 200, got %d", status)
	}
	status, _, body = Execute(st, ru, &store.MockDatasetOp{Name: "users", Op: "get"}, map[string]string{"id": "4"}, nil, nil, 200)
	if status != http.StatusOK || !json.Valid(body) {
		t.Fatalf("get after patch failed: %d %s", status, string(body))
	}
	var got struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(body, &got)
	if got.Data["role"] != "admin" || got.Data["name"] != "Dave" {
		t.Fatalf("patch did not merge/persist: %+v", got.Data)
	}

	// 6. delete id=4 -> subsequent get returns 404
	status, _, _ = Execute(st, ru, &store.MockDatasetOp{Name: "users", Op: "delete"}, map[string]string{"id": "4"}, nil, nil, 200)
	if status != http.StatusOK {
		t.Fatalf("delete want 200, got %d", status)
	}
	status, _, _ = Execute(st, ru, &store.MockDatasetOp{Name: "users", Op: "get"}, map[string]string{"id": "4"}, nil, nil, 200)
	if status != http.StatusNotFound {
		t.Fatalf("get after delete want 404, got %d", status)
	}
}
