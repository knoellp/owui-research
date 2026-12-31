package obs

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func serve(t *testing.T, level slog.Level, status int, target, requestID string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	var buf bytes.Buffer
	log := NewLogger(&buf, level, "json")
	h := Middleware(log, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if RequestID(r.Context()) == "" {
			t.Error("no request id in the context")
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte("hello"))
	}))
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	req.Header.Set(RequestIDHeader, requestID)
	req.Header.Set("Authorization", "Bearer hunter2")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec, buf.String()
}

func TestAccessLog(t *testing.T) {
	rec, out := serve(t, slog.LevelInfo, http.StatusTeapot, "/x?api_key=hunter2", "abc-1")
	var line map[string]any
	if err := json.Unmarshal([]byte(out), &line); err != nil {
		t.Fatalf("not one JSON line: %v: %s", err, out)
	}
	if line["path"] != "/x" || line["status"] != 418.0 || line["bytes"] != 5.0 || line["request_id"] != "abc-1" {
		t.Errorf("unexpected line: %s", out)
	}
	if strings.Contains(out, "hunter2") {
		t.Errorf("log leaks a secret: %s", out)
	}
	if rec.Header().Get(RequestIDHeader) != "abc-1" {
		t.Error("request id not returned")
	}
}

func TestInvalidRequestIDIsReplaced(t *testing.T) {
	for _, id := range []string{"", "has space", "a\nb", strings.Repeat("a", 65)} {
		rec, _ := serve(t, slog.LevelInfo, http.StatusOK, "/", id)
		if got := rec.Header().Get(RequestIDHeader); got == id || !validID.MatchString(got) {
			t.Errorf("id %q became %q", id, got)
		}
	}
}

func TestProbesAreQuietUnlessFailing(t *testing.T) {
	if _, out := serve(t, slog.LevelInfo, http.StatusOK, "/ready", ""); out != "" {
		t.Errorf("successful probe was logged: %s", out)
	}
	if _, out := serve(t, slog.LevelInfo, http.StatusServiceUnavailable, "/ready", ""); out == "" {
		t.Error("failing probe was not logged")
	}
}

func TestTextFormat(t *testing.T) {
	var buf bytes.Buffer
	NewLogger(&buf, slog.LevelInfo, "text").With("a", 1).WithGroup("g").Info("hi", "b", 2)
	if !strings.Contains(buf.String(), "msg=hi a=1 g.b=2") {
		t.Errorf("unexpected text output: %s", buf.String())
	}
}
