package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/knoellp/owui-research/internal/config"
	"github.com/knoellp/owui-research/internal/core"
)

const pageURL = "https://site.example/docs/page.html?x=1"

func extract(t *testing.T, e *Engine, name string) (*Page, *core.Error) {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".html")
	if err != nil {
		t.Fatal(err)
	}
	return e.Extract(t.Context(), b, pageURL)
}

func TestExtraction(t *testing.T) {
	tests := []struct {
		name, title string
		want        []string
		not         []string
	}{
		{"article", "Treatment of an example disease", []string{
			"# Treatment of an example disease\n", "Author: Jane Example\n", "Published: 2026-03-04\n", "## Methods\n", "## Results\n",
			"[methods page](https://site.example/methods.html#top)", "- First point\n- Second **bold** point\n", "> A quoted remark.",
		}, []string{"Menu A", "Related stories", "Copyright", "tooltip"}},
		{"documentation", "Configuration", []string{
			"# Configuration\n", "## Environment variables\n", "`EXAMPLE_KEY`", "```sh\nexport EXAMPLE_KEY=1\n  indented --flag\n```", "1. One\n2. Two\n", "   - Nested",
		}, []string{"Menu A", "Copyright"}},
		{"table", "Dosage table", []string{"| Drug | Dose | Note |", "| Drug 1 | 10 mg | a \\| b", "| Drug 40 | 400 mg |"}, nil},
		{"table_spans", "Spans", []string{"| Group | A |", "| Group | B |", "| Total | Total |"}, nil},
		{"code", "API reference", []string{"## func F19\n", "\tif a < b && c { return }\n"}, nil},
		{"index", "All articles", []string{"[Article number 0](https://site.example/post/0) (0 comments)", "[Article number 59]"}, []string{"Menu A", "Copyright"}},
		{"forum", "how does it work?", []string{"Answer 0:", "Answer 7:", "user7"}, nil},
		{"aspnet_form", "Old site", []string{"This paragraph explains"}, []string{"Send"}},
		{"short", "Example Domain", []string{"This domain is for use in examples."}, nil},
		{"cookie_banner_with_content", "News item", []string{"This paragraph explains"}, []string{"cookies"}},
		{"login_article", "How to log in", []string{"This paragraph explains"}, nil},
		{"about_captcha", "What is a captcha?", []string{"are you human?"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, problem := extract(t, &Engine{Mode: config.HTMLBuiltin}, tt.name)
			if problem != nil {
				t.Fatal(problem)
			}
			md := string(p.Markdown)
			if !strings.Contains(p.Title, tt.title) {
				t.Errorf("title %q", p.Title)
			}
			for _, w := range tt.want {
				if !strings.Contains(md, w) {
					t.Errorf("missing %q", w)
				}
			}
			for _, n := range tt.not {
				if strings.Contains(md, n) {
					t.Errorf("unexpected %q", n)
				}
			}
			if strings.Contains(md, "[](") {
				t.Error("empty link")
			}
			if t.Failed() {
				t.Logf("%.1200s", md)
			}
		})
	}
}

var unusable = map[string]core.Code{
	"login": core.CodeLoginRequired, "js_shell": core.CodeJSRequired, "js_empty": core.CodeJSRequired,
	"error_page": core.CodeEmptyContent, "cookie_wall": core.CodeAccessRestricted, "captcha": core.CodeAccessRestricted,
	"challenge": core.CodeAccessRestricted, "denied": core.CodeAccessRestricted, "empty": core.CodeEmptyContent,
}

func TestUnusablePages(t *testing.T) {
	for name, code := range unusable {
		p, problem := extract(t, &Engine{Mode: config.HTMLBuiltin}, name)
		if problem == nil || problem.Code != code {
			t.Errorf("%s: %v %t, want %s", name, problem, p != nil, code)
		}
	}
}

func TestEveryFixtureIsTested(t *testing.T) {
	files, err := os.ReadDir("testdata")
	if err != nil || len(files) != 12+len(unusable) {
		t.Errorf("%d fixtures, %v", len(files), err)
	}
}

func TestLinks(t *testing.T) {
	html := `<base href="/base/"><p>` + strings.Repeat("Some text. ", 10) + `<a href="x">rel</a> <a href="javascript:evil()">script</a>
		<a href="/icon"><svg></svg></a> <a href="/pic"><img src="p.png" alt="Photo"></a> <img src="data:image/png;base64,AAAA" alt="inline"> <img src="i.png" alt="Chart"></p>`
	p, problem := (&Engine{}).Extract(t.Context(), []byte(html), pageURL)
	if problem != nil {
		t.Fatal(problem)
	}
	md := string(p.Markdown)
	for _, w := range []string{"[rel](https://site.example/base/x)", "script", "[Photo](https://site.example/pic)", "![Chart](https://site.example/base/i.png)"} {
		if !strings.Contains(md, w) {
			t.Errorf("missing %q in %s", w, md)
		}
	}
	for _, n := range []string{"evil", "base64", "/icon"} {
		if strings.Contains(md, n) {
			t.Errorf("unexpected %q in %s", n, md)
		}
	}
}

func TestSuperscripts(t *testing.T) {
	html := `<p>` + strings.Repeat("Some text. ", 10) + `10<sup>3</sup> cells, 5<sup>−2</sup> m, CO<sub>2</sub>, a claim<sup>[1]</sup>, x<sup> </sup>.</p>`
	p, problem := (&Engine{}).Extract(t.Context(), []byte(html), pageURL)
	if problem != nil {
		t.Fatal(problem)
	}
	md := string(p.Markdown)
	if !strings.Contains(md, "10^3 cells, 5^−2 m, CO2") || strings.Contains(md, "claim^") || strings.Contains(md, "x^") {
		t.Error(md)
	}
}

func TestBackend(t *testing.T) {
	answer, status := `[{"page_content":"# From backend","metadata":{"title":"B"}}]`, 200
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var req struct{ URLs []string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.URLs) != 1 || req.URLs[0] != pageURL {
			t.Errorf("request: %+v %v", req, err)
		}
		if r.Header.Get("Authorization") != "Bearer hunter2" {
			t.Error("no key")
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer s.Close()
	u, _ := url.Parse(s.URL)
	e := &Engine{Mode: config.HTMLBuiltinThenBackend, Backend: NewBackend(u, "hunter2", 1000)}

	if _, problem := extract(t, e, "article"); problem != nil || calls != 0 {
		t.Errorf("a usable page went to the backend: %v", problem)
	}
	p, problem := extract(t, e, "js_shell")
	if problem != nil || string(p.Markdown) != "# From backend" || p.Title != "B" || calls != 1 {
		t.Errorf("%+v %v", p, problem)
	}
	e.Mode = config.HTMLBackend
	if p, _ := extract(t, e, "article"); p == nil || p.Title != "B" {
		t.Error("backend mode did not use the backend")
	}

	for name, a := range map[string]struct {
		body   string
		status int
	}{
		"empty list": {"[]", 200}, "empty content": {`[{"page_content":" "}]`, 200}, "no json": {"x", 200},
		"status": {"[]", 502}, "too large": {`[{"page_content":"` + strings.Repeat("x", 2000) + `"}]`, 200},
	} {
		answer, status = a.body, a.status
		e.Mode = config.HTMLBackend
		if _, problem := extract(t, e, "article"); problem == nil || problem.Code != core.CodeBackend {
			t.Errorf("%s: %v", name, problem)
		}
		e.Mode = config.HTMLBuiltinThenBackend
		_, problem := extract(t, e, "js_shell")
		if problem == nil || problem.Code != core.CodeJSRequired || !strings.Contains(problem.Message, "backend did not help") {
			t.Errorf("%s: %v", name, problem)
		}
	}
	s.Close()
	e.Mode = config.HTMLBackend
	if _, problem := extract(t, e, "article"); problem == nil || problem.Code != core.CodeBackend || strings.Contains(problem.Error(), "hunter2") {
		t.Errorf("unreachable: %v", problem)
	}
}

func FuzzExtract(f *testing.F) {
	files, _ := os.ReadDir("testdata")
	for _, x := range files {
		if b, err := os.ReadFile("testdata/" + x.Name()); err == nil && len(b) < 3000 {
			f.Add(string(b))
		}
	}
	f.Fuzz(func(t *testing.T, s string) {
		p, problem := (&Engine{}).Extract(t.Context(), []byte(s), pageURL)
		if (p == nil) == (problem == nil) {
			t.Fatal("neither page nor error")
		}
		if p != nil && strings.TrimSpace(string(p.Markdown)) == "" {
			t.Fatal("empty content")
		}
	})
}
