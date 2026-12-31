package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestOpsEndpoints(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing")
	tests := []struct {
		name, method, path, dataDir string
		status                      int
		key, value                  string
	}{
		{"health", http.MethodGet, "/health", dir, 200, "status", "ok"},
		{"health ignores the data dir", http.MethodGet, "/health", missing, 200, "status", "ok"},
		{"ready", http.MethodGet, "/ready", dir, 200, "status", "ready"},
		{"not ready", http.MethodGet, "/ready", missing, 503, "status", "not_ready"},
		{"version", http.MethodGet, "/version", dir, 200, "version", "v1.2.3"},
		{"wrong method", http.MethodPost, "/health", dir, 405, "", ""},
		{"unknown path", http.MethodGet, "/nope", dir, 404, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := New(Options{
				Build: Build{Version: "v1.2.3", Commit: "abc"}, DataDir: tt.dataDir, Log: slog.New(slog.DiscardHandler),
			})
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), tt.method, tt.path, nil))
			if rec.Code != tt.status {
				t.Fatalf("status %d, want %d", rec.Code, tt.status)
			}
			if tt.key == "" {
				return
			}
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body[tt.key] != tt.value {
				t.Errorf("%s = %v, want %s", tt.key, body[tt.key], tt.value)
			}
		})
	}
	left, err := os.ReadDir(dir)
	if err != nil || len(left) != 0 {
		t.Errorf("readiness check left files behind: %v %v", left, err)
	}
}
