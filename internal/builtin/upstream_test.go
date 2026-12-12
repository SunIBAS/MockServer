package builtin

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func builtinClient() *http.Client {
	return &http.Client{Transport: Transport(nil)}
}

func TestJSONAndHEAD(t *testing.T) {
	c := builtinClient()
	resp, err := c.Get("http://builtin.mock/json")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("X-Builtin") != "1" {
		t.Fatalf("status=%d header=%q", resp.StatusCode, resp.Header.Get("X-Builtin"))
	}
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body["message"] != "hello from builtin.mock" || body["method"] != "GET" {
		t.Fatalf("unexpected body: %+v", body)
	}

	head, err := c.Head("http://builtin.mock/json")
	if err != nil {
		t.Fatal(err)
	}
	defer head.Body.Close()
	if b, _ := io.ReadAll(head.Body); len(b) != 0 {
		t.Fatalf("HEAD body should be empty, got %q", b)
	}
}

func TestEchoRedactsSensitiveHeaders(t *testing.T) {
	req, _ := http.NewRequest("POST", "http://builtin.mock/echo?q=1", strings.NewReader(`{"a":1}`))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Content-Type", "application/json")
	resp, err := builtinClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Headers  map[string]string   `json:"headers"`
		Body     string              `json:"body"`
		BodyJSON map[string]any      `json:"body_json"`
		Query    map[string][]string `json:"query"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Headers["Authorization"] != "<redacted>" {
		t.Fatalf("authorization not redacted: %+v", body.Headers)
	}
	if body.Body != `{"a":1}` || body.BodyJSON["a"] != float64(1) {
		t.Fatalf("body mismatch: %+v", body)
	}
	if len(body.Query["q"]) != 1 || body.Query["q"][0] != "1" {
		t.Fatalf("query mismatch: %+v", body.Query)
	}
}

func TestStatusAndInvalidCode(t *testing.T) {
	c := builtinClient()
	resp, err := c.Get("http://builtin.mock/status?code=404")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("status = %d", resp.StatusCode)
	}

	bad, err := c.Get("http://builtin.mock/status?code=99")
	if err != nil {
		t.Fatal(err)
	}
	defer bad.Body.Close()
	if bad.StatusCode != 400 {
		t.Fatalf("invalid code status = %d", bad.StatusCode)
	}
}

func TestSSEStream(t *testing.T) {
	resp, err := builtinClient().Get("http://builtin.mock/sse?count=2&delay=0")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("content type = %q", ct)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Count(text, "event: message") != 2 ||
		!strings.Contains(text, `"seq":1`) || !strings.Contains(text, `"seq":2`) {
		t.Fatalf("unexpected sse body:\n%s", text)
	}
}

func TestUnknownPath(t *testing.T) {
	resp, err := builtinClient().Get("http://builtin.mock/nope")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTransportLeavesOtherHostsAlone(t *testing.T) {
	called := false
	base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		called = true
		return &http.Response{
			StatusCode: 204,
			Header:     http.Header{},
			Body:       http.NoBody,
			Request:    r,
		}, nil
	})
	c := &http.Client{Transport: Transport(base)}
	resp, err := c.Get("http://example.com/health")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !called || resp.StatusCode != 204 {
		t.Fatalf("base transport not used: called=%v status=%d", called, resp.StatusCode)
	}
}
