package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandlerFallsBackOnlyForClientRoutes(t *testing.T) {
	handler := Handler()
	get := func(path string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		return recorder
	}
	index := get("/ui/")
	if index.Code != http.StatusOK || !strings.HasPrefix(index.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("/ui/: %d %q", index.Code, index.Header().Get("Content-Type"))
	}
	for _, path := range []string{"/ui/tasks", "/ui/instances/i.4", "/ui/tasks/t%2F9"} {
		if got := get(path); got.Code != http.StatusOK || got.Body.String() != index.Body.String() {
			t.Errorf("%s: %d, want index.html", path, got.Code)
		}
	}
	for _, path := range []string{"/ui/assets/missing.js", "/ui/favicon.ico"} {
		if got := get(path); got.Code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", path, got.Code)
		}
	}
	if got := get("/ui/"); got.Header().Get("Content-Security-Policy") == "" || got.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("index headers: %v", got.Header())
	}
}
