package docling

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/knoellp/owui-research/internal/core"
)

// server imitates docling-serve. While hold is open, a task stays pending.
func server(t *testing.T, result string, hold chan struct{}) (*Client, *atomic.Int32) {
	t.Helper()
	var posts atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("POST /base/v1/convert/file/async", func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		f, h, err := r.FormFile("files")
		if err != nil {
			t.Error(err)
			return
		}
		b, _ := io.ReadAll(f)
		if string(b) != "%PDF-x" || h.Filename != "document.pdf" || r.FormValue("to_formats") != "json" || r.FormValue("image_export_mode") != "placeholder" {
			t.Errorf("%q %q %v", b, h.Filename, r.Form)
		}
		_, _ = io.WriteString(w, `{"task_id":"a-1","task_status":"pending"}`)
	})
	mux.HandleFunc("GET /base/v1/status/poll/a-1", func(w http.ResponseWriter, _ *http.Request) {
		select {
		case <-hold:
			_, _ = io.WriteString(w, `{"task_id":"a-1","task_status":"success"}`)
		case <-time.After(50 * time.Millisecond):
			_, _ = io.WriteString(w, `{"task_id":"a-1","task_status":"started"}`)
		}
	})
	mux.HandleFunc("GET /base/v1/result/a-1", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, result) })
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "hunter2" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	u, err := url.Parse(s.URL + "/base/")
	if err != nil {
		t.Fatal(err)
	}
	return New(u, "hunter2"), &posts
}

func released() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

const small = `{"status":"success","document":{"json_content":{"body":{"children":[{"$ref":"#/texts/0"}]},"texts":[{"label":"text","text":"Hello"}]}}}`

func TestConvert(t *testing.T) {
	c, _ := server(t, small, released())
	doc, err := c.Convert(t.Context(), ".pdf", []byte("%PDF-x"))
	if err != nil || string(doc.Markdown) != "Hello\n" || doc.Pages != 0 {
		t.Fatalf("%+v %v", doc, err)
	}
	c.Key = "wrong"
	if _, err := c.Convert(t.Context(), ".pdf", []byte("%PDF-x")); err == nil || err.Code != core.CodeBackend || !strings.Contains(err.Message, "HTTP 401") || strings.Contains(err.Message, "wrong") {
		t.Errorf("%v", err)
	}
}

// TestSlowConversion checks that a conversion is neither lost nor repeated if
// the caller cannot wait for it.
func TestSlowConversion(t *testing.T) {
	hold := make(chan struct{})
	c, posts := server(t, small, hold)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := c.Convert(ctx, ".pdf", []byte("%PDF-x")); err == nil || err.Code != core.CodeTimeout || !strings.Contains(err.Message, "still being converted") {
		t.Fatalf("%v", err)
	}
	close(hold)
	doc, err := c.Convert(t.Context(), ".pdf", []byte("%PDF-x"))
	if err != nil || string(doc.Markdown) != "Hello\n" || posts.Load() != 1 {
		t.Errorf("%+v %v after %d uploads", doc, err, posts.Load())
	}
}

func TestTooManyConversions(t *testing.T) {
	hold := make(chan struct{})
	c, _ := server(t, small, hold)
	defer close(hold)
	for range maxJobs {
		c.jobs[[32]byte{byte(len(c.jobs) + 1)}] = &job{done: make(chan struct{})}
	}
	if _, err := c.Convert(t.Context(), ".pdf", []byte("%PDF-x")); err == nil || !strings.Contains(err.Message, "too many") {
		t.Errorf("%v", err)
	}
}

func TestFailedConversion(t *testing.T) {
	for name, tc := range map[string]struct {
		result string
		code   core.Code
		want   string
	}{
		"failure":   {`{"status":"failure","errors":[{"error_message":"File is\nencrypted"}]}`, core.CodeBackend, "(File is encrypted)"},
		"task":      {`{"kind":"TaskFailureResult","failure":{}}`, core.CodeBackend, "no reason given"},
		"no text":   {`{"status":"success","document":{"json_content":{"pages":{"1":{}},"body":{}}}}`, core.CodeEmptyContent, "no text"},
		"something": {`<html>`, core.CodeBackend, "not what docling-serve sends"},
	} {
		c, _ := server(t, tc.result, released())
		if _, err := c.Convert(t.Context(), ".pdf", []byte("%PDF-x")); err == nil || err.Code != tc.code || !strings.Contains(err.Message, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func renderFile(t *testing.T, name string) *Document {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var d document
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	return d.render()
}

func TestRender(t *testing.T) {
	got := renderFile(t, "testdata/synthetic.json")
	want := `<!-- page 1 -->

# Title

[Figure]

` + `\# not a heading &lt;!-- page 9 -->

<!-- page 2 -->

<!-- page 3 -->

## Methods

- first
  1) nested
- a bold word

[link](https://a.example/x)

` + "```\nif x:\n  <!-- Page 7 -->\n```" + `

$$a^2$$

**Table:** Doses

| Drug | Dose | Dose |
| --- | --- | --- |
| A\|B | 1 | 2 |

In mg.

[x] done

**Figure:** Course

Name

Jane

<!-- page 4 -->
`
	if string(got.Markdown) != want {
		t.Errorf("got:\n%s", got.Markdown)
	}
	if got.Title != "Title" || got.Pages != 4 {
		t.Errorf("%q, %d pages", got.Title, got.Pages)
	}
}

// TestRecordedAnswer uses an answer of docling-serve 1.43.0 for a PDF whose
// second page is empty.
func TestRecordedAnswer(t *testing.T) {
	raw, err := os.ReadFile("testdata/report.json")
	if err != nil {
		t.Fatal(err)
	}
	c, _ := server(t, string(raw), released())
	doc, problem := c.Convert(t.Context(), ".pdf", []byte("%PDF-x"))
	if problem != nil {
		t.Fatal(problem)
	}
	want := `<!-- page 1 -->

## Annual Report on Bridges

## 1 Introduction

This report describes the state of the bridges in the region. Inspections took place in spring and covered every structure that is older than ten years.

<!-- page 2 -->

<!-- page 3 -->

## 2 Results

**Table 1: Bridges by condition.**

| Condition | Bridges | Share |
| --- | --- | --- |
| Good | 120 | 60 % |
| Fair | 60 | 30 % |
| Poor | 20 | 10 % |

<!-- page 4 -->

## 3 Conclusion

Twenty bridges need repair within the next two years.
`
	if string(doc.Markdown) != want || doc.Title != "Annual Report on Bridges" || doc.Pages != 4 {
		t.Errorf("%q, %d pages:\n%s", doc.Title, doc.Pages, doc.Markdown)
	}
}

func FuzzRender(f *testing.F) {
	raw, err := os.ReadFile("testdata/synthetic.json")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(raw)
	f.Fuzz(func(t *testing.T, b []byte) {
		var d document
		if json.Unmarshal(b, &d) != nil {
			return
		}
		doc := d.render()
		if doc != nil && len(core.Pages(doc.Markdown)) != doc.Pages {
			t.Errorf("%d pages in:\n%s", doc.Pages, doc.Markdown)
		}
	})
}
