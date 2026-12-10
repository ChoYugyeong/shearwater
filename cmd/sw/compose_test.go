package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunComposeHelpAndValidation(t *testing.T) {
	var out bytes.Buffer
	if err := runCompose([]string{"-h"}, &out); err != nil {
		t.Fatalf("compose -h failed: %v", err)
	}
	if !strings.Contains(out.String(), "usage: sw compose serve") {
		t.Fatalf("unexpected help output: %q", out.String())
	}
	out.Reset()
	if err := runCompose([]string{"help"}, &out); err != nil || !strings.Contains(out.String(), "usage: sw compose serve") {
		t.Fatalf("compose help failed: %v %q", err, out.String())
	}

	cfile := filepath.Join(t.TempDir(), "compose.yaml")
	if err := os.WriteFile(cfile, []byte("services:\n  web:\n    image: nginx:1.27\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runCompose([]string{"serve", "--file", cfile, "--project", "shop", "--up-timeout=-1s"}, &out); err == nil || !strings.Contains(err.Error(), "up-timeout") {
		t.Fatalf("expected negative up-timeout to be rejected, got: %v", err)
	}
	if err := runCompose([]string{"serve", "--file", cfile, "--project", "shop", "extra-arg"}, &out); err == nil || !strings.Contains(err.Error(), "unexpected compose arguments") {
		t.Fatalf("expected extra positional args to be rejected, got: %v", err)
	}
}

func TestComposeServeHintUsesRealTaskFlags(t *testing.T) {
	hint := composeServeHint("/tmp/cfg", "127.0.0.1:16444", "shop")
	if !strings.Contains(hint, "--config-dir /tmp/cfg") || !strings.Contains(hint, "-n shop") {
		t.Fatalf("hint must use --config-dir and -n: %q", hint)
	}
	if strings.Contains(hint, "--config ") || strings.Contains(hint, "--namespace ") {
		t.Fatalf("hint must not use nonexistent task flags: %q", hint)
	}
}

func TestOperationsOnlyReturnsJSONAndAllowsHealthAndOperations(t *testing.T) {
	var reached []string
	h := operationsOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = append(reached, r.URL.Path)
		w.WriteHeader(http.StatusOK)
	}))

	for _, allowed := range []string{"/healthz", "/readyz", "/livez", "/shearwater/operations", "/shearwater/operations/abc"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, allowed, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: got status %d", allowed, rec.Code)
		}
	}
	if len(reached) != 5 {
		t.Fatalf("expected all 5 allowed paths to reach handler, got %v", reached)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/pods", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for /api/v1/pods, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("expected application/json Content-Type, got %q", ct)
	}
	if !strings.Contains(rec.Body.String(), `"NOT_FOUND"`) {
		t.Fatalf("unexpected 404 body: %q", rec.Body.String())
	}
}
