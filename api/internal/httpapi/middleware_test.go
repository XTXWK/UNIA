package httpapi_test

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAccessLogIsStructuredJSON(t *testing.T) {
	h, logs := newTestHandler(fakePinger{})
	req := httptest.NewRequest(http.MethodGet, "/healthz?token=abc123", nil)
	req.Header.Set("Authorization", "Bearer segredo-do-header")
	h.ServeHTTP(httptest.NewRecorder(), req)

	var access map[string]any
	sc := bufio.NewScanner(strings.NewReader(logs.String()))
	for sc.Scan() {
		var line map[string]any
		if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
			t.Fatalf("log line is not JSON: %q", sc.Text())
		}
		if line["msg"] == "http request" {
			access = line
		}
	}
	if access == nil {
		t.Fatalf("no access log line found in: %s", logs.String())
	}
	for _, k := range []string{"method", "path", "status", "duration_ms", "request_id"} {
		if _, ok := access[k]; !ok {
			t.Errorf("access log missing %q: %v", k, access)
		}
	}
	if access["method"] != "GET" || access["path"] != "/healthz" || access["status"] != float64(200) {
		t.Errorf("unexpected access log values: %v", access)
	}
	if strings.Contains(logs.String(), "abc123") || strings.Contains(logs.String(), "segredo-do-header") {
		t.Errorf("logs leak query string or headers: %s", logs.String())
	}
}

func TestRequestIDHeader(t *testing.T) {
	h, _ := newTestHandler(fakePinger{})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Header().Get("X-Request-Id") == "" {
		t.Error("response should carry X-Request-Id")
	}
}
