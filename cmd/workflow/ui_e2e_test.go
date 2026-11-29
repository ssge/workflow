//go:build e2e

package main

import (
	"bytes"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestL2UIE2E(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			h := l2Server(t, backend, 5*time.Minute)
			t.Run("L2_embedded_SPA_and_API_routing", func(t *testing.T) {
				home, headers := h.request(t, http.MethodGet, "/ui/", "", nil, 200)
				if !strings.HasPrefix(headers.Get("Content-Type"), "text/html") ||
					!bytes.Contains(bytes.ToLower(home), []byte("<html")) || !bytes.Contains(home, []byte("<script")) {
					t.Fatalf("/ui/ did not serve an HTML app: content-type %q, body %s", headers.Get("Content-Type"), home)
				}
				deep, headers := h.request(t, http.MethodGet, "/ui/instances/x", "", nil, 200)
				if !strings.HasPrefix(headers.Get("Content-Type"), "text/html") || !bytes.Equal(home, deep) {
					t.Fatal("/ui/instances/x did not fall back to the same index.html as /ui/")
				}
				notFound, headers := h.request(t, http.MethodGet, "/v1/not-a-workflow-route", "", nil, 404)
				var envelope struct{ Error l2Failure }
				l2Decode(t, notFound, &envelope)
				if !strings.HasPrefix(headers.Get("Content-Type"), "application/json") || envelope.Error.Code != "NOT_FOUND" {
					t.Fatalf("unknown API route: %s, %s", headers.Get("Content-Type"), notFound)
				}
			})
			t.Run("L2_browser_clients", func(t *testing.T) {
				runL2Playwright(t, h, backend, "l2.spec.ts")
			})
		})
	}
}

func TestL2cUIE2E(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			h := l2Server(t, backend, 5*time.Minute)
			runL2Playwright(t, h, backend, "l2c.spec.ts")
		})
	}
}

func runL2Playwright(t *testing.T, h l2HTTP, backend, spec string) {
	t.Helper()
	uiDir := filepath.Join("..", "..", "ui")
	if _, err := os.Stat(filepath.Join(uiDir, "node_modules", "@playwright", "test", "package.json")); err != nil {
		t.Fatalf("Playwright dependencies missing: run `cd ui && npm install` before UI e2e (%v)", err)
	}
	cmd := exec.CommandContext(h.ctx, "npx", "--no-install", "playwright", "test", spec)
	cmd.Dir = uiDir
	cmd.Env = append(os.Environ(), "WORKFLOW_UI_BASE_URL="+h.base)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Playwright against %s: %v\n%s", backend, err, output)
	}
	t.Logf("Playwright against %s:\n%s", backend, output)
}
