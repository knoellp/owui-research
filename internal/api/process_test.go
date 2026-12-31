package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine/docling"
)

type fakeConverter struct {
	ext string
	doc *docling.Document
	err *core.Error
}

func (f *fakeConverter) Convert(_ context.Context, ext string, _ []byte) (*docling.Document, *core.Error) {
	f.ext = ext
	return f.doc, f.err
}

func TestProcess(t *testing.T) {
	conv := &fakeConverter{doc: &docling.Document{Pages: 3, Markdown: []byte("<!-- page 1 -->\n\n# One\n\n<!-- page 2 -->\n\n<!-- page 3 -->\n\nThree\n")}}
	var log strings.Builder
	h := New(Options{Process: &Process{Key: "k", Documents: conv, MaxBytes: 100, Log: slog.New(slog.NewTextHandler(&log, nil))}})
	put := func(key, contentType, name, body string) (int, string) {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/process", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("Content-Type", contentType)
		r.Header.Set("X-Filename", name)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	pages := func(body string) (out []loaderDoc) {
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		return out
	}

	status, body := put("k", "application/pdf", "my%20file.pdf", "%PDF-1.4")
	want := []loaderDoc{{PageContent: "# One", Metadata: map[string]any{"page": 0.0}}, {PageContent: "Three", Metadata: map[string]any{"page": 2.0}}}
	if status != 200 || !reflect.DeepEqual(pages(body), want) || conv.ext != ".pdf" {
		t.Errorf("%d %s %s", status, conv.ext, body)
	}
	conv.doc = &docling.Document{Markdown: []byte("text\n")}
	if status, body = put("k", "application/octet-stream", "a.docx", "PK\x03\x04\x00[Content_Types].xml word/document.xml"); status != 200 || conv.ext != ".docx" || pages(body)[0].PageContent != "text\n" {
		t.Errorf("%d %s %s", status, conv.ext, body)
	}
	if status, body = put("k", "text/plain", "a%2Bb.txt", "plain"); status != 200 || pages(body)[0].PageContent != "plain" {
		t.Errorf("%d %s", status, body)
	}
	conv.err = &core.Error{Code: core.CodeBackend, Message: "document backend: not reachable"}
	for _, tc := range []struct {
		key, contentType, body string
		status                 int
	}{
		{"wrong", "application/pdf", "%PDF-1.4", 401},
		{"k", "application/pdf", "%PDF-1.4", 502},
		{"k", "image/png", "\x89PNG\x00\x00", 415},
		{"k", "text/plain", " \n", 422},
		{"k", "text/plain", strings.Repeat("x", 101), 413},
	} {
		if status, body = put(tc.key, tc.contentType, "f", tc.body); status != tc.status || !strings.Contains(body, `"error"`) {
			t.Errorf("%+v: %d %s", tc, status, body)
		}
	}
	if log.Len() > 0 {
		t.Errorf("logged: %s", log.String())
	}
}

func TestReadyNamesMissingBackends(t *testing.T) {
	up := httptest.NewServer(http.NotFoundHandler())
	defer up.Close()
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	a, _ := url.Parse(up.URL)
	b, _ := url.Parse(down.URL)
	w := httptest.NewRecorder()
	New(Options{DataDir: t.TempDir(), Backends: map[string]*url.URL{"a": a, "b": b}}).ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/ready", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"a":"ok"`) || !strings.Contains(w.Body.String(), `"b":"degraded`) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}
