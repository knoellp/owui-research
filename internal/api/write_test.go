package api

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/save"
)

func TestWriteAPI(t *testing.T) {
	var logs bytes.Buffer
	a := &Write{Secret: "shared", Deadline: time.Second, Log: slog.New(slog.NewTextHandler(&logs, nil)),
		Save: func(_ context.Context, token string, who core.Principal, id, title string) (*save.Result, error) {
			if id == "panic" {
				panic(errors.New("oops"))
			}
			return &save.Result{Knowledge: strings.Join([]string{token, who.UserID, who.ChatID, id, title}, "|")}, nil
		}}
	mux := http.NewServeMux()
	a.register(mux)
	send := func(method, path, key, auth, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		r.Header.Set("X-Research-Key", key)
		r.Header.Set("Authorization", auth)
		r.Header.Set("X-Research-User", "anna")
		r.Header.Set("X-Research-Chat", "c1")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	const path = "/write/tools/save_source"
	if w := send("POST", path, "shared", "Bearer user-token", `{"source_id":"src_a","title":"T"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"user-token|anna|c1|src_a|T"`) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	for _, c := range [][2]string{{"", "Bearer user-token"}, {"wrong", "Bearer user-token"}, {"shared", ""}, {"shared", "Bearer "}, {"shared", "Basic user-token"}} {
		if w := send("POST", path, c[0], c[1], `{}`); w.Code != 401 {
			t.Errorf("%q: %d", c, w.Code)
		}
	}
	if w := send("POST", path, "shared", "Bearer user-token", `{"source_id":"panic"}`); w.Code != 200 || !strings.Contains(w.Body.String(), "internal") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if strings.Contains(logs.String(), "user-token") || strings.Contains(logs.String(), "shared") {
		t.Errorf("log: %s", &logs)
	}
	if w := send("GET", "/write/openapi.json", "", "", ""); w.Code != 200 {
		t.Errorf("%d", w.Code)
	}
	checkOpenAPI(t, writeOpenAPI, "/write/tools/", map[string]tool{"save_source": a.tool("")})
}
