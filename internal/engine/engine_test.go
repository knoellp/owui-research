package engine

import (
	"context"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine/docling"
	"github.com/knoellp/owui-research/internal/fetch"
	"github.com/knoellp/owui-research/internal/security"
	"github.com/knoellp/owui-research/internal/store"
)

type step struct {
	body string
	err  *core.Error
}

type fakeFetcher struct {
	steps []step
	calls int
}

func (f *fakeFetcher) Get(ctx context.Context, url string) (*fetch.Response, error) {
	return f.Request(ctx, fetch.Request{URL: url})
}

func (f *fakeFetcher) Request(_ context.Context, req fetch.Request) (*fetch.Response, error) {
	s := f.steps[min(f.calls, len(f.steps)-1)]
	f.calls++
	r := &fetch.Response{FinalURL: req.URL, Status: 200, FetchedAt: time.Now(), Body: []byte(s.body), Class: fetch.Class{Format: core.FormatText}}
	if s.err != nil {
		return r, s.err
	}
	return r, nil
}

func newEngine(t *testing.T, dir string, steps ...step) (*Engine, *fakeFetcher) {
	t.Helper()
	log := slog.New(slog.DiscardHandler)
	st, err := store.Open(store.Options{Dir: dir, MaxBytes: 1 << 20, MemoryBytes: 1 << 20, TTL: time.Hour, Log: log})
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeFetcher{steps: steps}
	return &Engine{Guard: security.NewGuard(false, nil, nil), Fetch: Retry(f), Store: st, Fresh: time.Minute, Log: log}, f
}

func TestCache(t *testing.T) {
	e, f := newEngine(t, t.TempDir(), step{body: "one"}, step{body: "two"})
	open := func(url string, stored bool, want string, cached bool) string {
		t.Helper()
		d, fail := e.Open(t.Context(), url, stored)
		if fail != nil {
			t.Fatal(fail)
		}
		if string(d.Body) != want || d.Cached != cached {
			t.Errorf("%s: %q, cached %v", url, d.Body, d.Cached)
		}
		return d.Source.ID
	}
	id := open("https://A.example/x#frag", false, "one", false)
	if open("https://a.example/x", false, "one", true) != id {
		t.Error("another source for the same URL")
	}
	e.Fresh = 0
	open("https://a.example/x", true, "one", true)
	open("https://a.example/x", false, "two", false)
	open("https://a.example/x", true, "two", true)
	if f.calls != 2 {
		t.Errorf("%d fetches", f.calls)
	}
}

func TestRetries(t *testing.T) {
	fail := func(c core.Code, after time.Duration) step {
		return step{err: &core.Error{Code: c, Message: "failed", RetryAfter: after}}
	}
	tests := []struct {
		name  string
		first step
		calls int
	}{
		{"5xx", fail(core.CodeUpstream5xx, 0), 2},
		{"connect", fail(core.CodeConnect, 0), 2},
		{"rate limit with time", fail(core.CodeRateLimited, time.Millisecond), 2},
		{"rate limit without time", fail(core.CodeRateLimited, 0), 1},
		{"rate limit too long", fail(core.CodeRateLimited, time.Hour), 1},
		{"4xx", fail(core.CodeHTTP4xx, 0), 1},
		{"blocked", fail(core.CodeBlockedTarget, 0), 1},
		{"timeout", fail(core.CodeTimeout, 0), 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			e, f := newEngine(t, t.TempDir(), tt.first, step{body: "ok"})
			_, failure := e.Open(ctx, "https://a.example/", false)
			if f.calls != tt.calls || (failure == nil) != (tt.calls == 2) {
				t.Errorf("%d calls, %v", f.calls, failure)
			}
			e, f = newEngine(t, t.TempDir(), tt.first)
			_, failure = e.Open(ctx, "https://a.example/", false)
			if f.calls != tt.calls || strings.Contains(failure.Message, "retried once") != (tt.calls == 2) {
				t.Errorf("%d calls, %v", f.calls, failure)
			}
		})
	}
}

func TestContentSurvivesABrokenStore(t *testing.T) {
	dir := t.TempDir()
	e, _ := newEngine(t, dir, step{body: "x"})
	if err := os.RemoveAll(dir + "/sources"); err != nil {
		t.Fatal(err)
	}
	d, failure := e.Open(t.Context(), "https://a.example/", false)
	if failure != nil || string(d.Body) != "x" || d.Source.ID != "" {
		t.Errorf("%+v %v", d, failure)
	}
}

type converterFunc func(ext string) (*docling.Document, *core.Error)

func (f converterFunc) Convert(_ context.Context, ext string, _ []byte) (*docling.Document, *core.Error) {
	return f(ext)
}

type docFetcher struct{ class fetch.Class }

func (f docFetcher) Get(_ context.Context, url string) (*fetch.Response, error) {
	return &fetch.Response{FinalURL: url, Status: 200, FetchedAt: time.Now(), Body: []byte("%PDF-1.4"), Class: f.class}, nil
}

type docOpener struct{}

func (docOpener) Match(u *url.URL) (string, bool) { return u.String(), u.Host == "repo.example" }
func (docOpener) Open(context.Context, string) (*Document, error) {
	return &Document{Body: []byte("%PDF-1.4"), Source: core.Source{
		Kind: core.KindDocument, Format: core.FormatPDF, Title: "docs/x.pdf", LineAnchor: "#L%d-L%d", CiteURL: "https://repo.example/blob/x.pdf",
	}}, nil
}

func TestDocuments(t *testing.T) {
	e, _ := newEngine(t, t.TempDir())
	e.Fetch, e.Openers = docFetcher{fetch.Class{Format: core.FormatPDF, Declared: "text/html", Mismatch: true}}, []Opener{docOpener{}}
	for _, u := range []string{"https://a.example/dir/Report.pdf", "https://repo.example/x.pdf"} {
		if _, fail := e.Open(t.Context(), u, false); fail == nil || fail.Code != core.CodeUnsupportedType || !strings.Contains(fail.Message, "RESEARCH_DOCLING_URL") {
			t.Errorf("without a converter: %v", fail)
		}
	}

	e.Documents = converterFunc(func(ext string) (*docling.Document, *core.Error) {
		if ext != ".pdf" {
			t.Errorf("extension %q", ext)
		}
		return &docling.Document{Markdown: []byte("<!-- page 1 -->\n\ntext\n"), Pages: 1}, nil
	})
	d, fail := e.Open(t.Context(), "https://a.example/dir/Report.pdf", false)
	if fail != nil {
		t.Fatal(fail)
	}
	s := d.Source
	if s.Kind != core.KindDocument || s.Format != core.FormatMarkdown || s.MediaType != "application/pdf" || s.Mismatch || s.Title != "Report.pdf" || s.PageAnchor != "#page=%d" || s.ID == "" {
		t.Errorf("%+v", s)
	}
	d, fail = e.Open(t.Context(), "https://repo.example/x.pdf", false)
	if fail != nil {
		t.Fatal(fail)
	}
	if s := d.Source; s.Title != "docs/x.pdf" || s.PageAnchor != "" || s.LineAnchor != "" {
		t.Errorf("%+v", s)
	}
	e.Documents = converterFunc(func(string) (*docling.Document, *core.Error) {
		return nil, &core.Error{Code: core.CodeBackend, Message: "down"}
	})
	if _, fail = e.Open(t.Context(), "https://a.example/other.pdf", false); fail == nil || fail.Code != core.CodeBackend {
		t.Errorf("%v", fail)
	}
}

func TestDocumentType(t *testing.T) {
	for _, tc := range []struct {
		format                    core.Format
		body, declared, name, ext string
	}{
		{core.FormatPDF, "%PDF", "text/html", "x.html", ".pdf"},
		{core.FormatOffice, "PK [Content_Types].xml xl/workbook.xml", "", "x.docx", ".xlsx"},
		{core.FormatOffice, "PK mimetypeapplication/vnd.oasis.opendocument.textPK", "", "x", ".odt"},
		{core.FormatOffice, "\xd0\xcf", "application/vnd.ms-excel", "x", ".xls"},
		{core.FormatOffice, "\xd0\xcf", "", "Old.PPT", ".ppt"},
	} {
		if ext, mt := DocumentType(tc.format, []byte(tc.body), tc.declared, tc.name); ext != tc.ext || mt == "" {
			t.Errorf("%+v: %s %s", tc, ext, mt)
		}
	}
}
