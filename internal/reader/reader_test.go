package reader

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/knoellp/owui-research/internal/core"
)

var limits = Limits{Default: 1000, Max: 4000}

func source(f core.Format) *core.Source {
	return &core.Source{Format: f, CiteURL: "https://a.example/x"}
}

func read(t *testing.T, f core.Format, body string, loc core.Locator) *core.Slice {
	t.Helper()
	s, err := Read(source(f), []byte(body), loc, limits)
	if err != nil {
		t.Fatalf("%+v: %v", loc, err)
	}
	if n := utf8.RuneCountInString(s.Text); n > limits.Max || (loc.End == 0 && n > limits.Default) {
		t.Errorf("%+v: %d characters", loc, n)
	}
	if s.CiteURL == "" {
		t.Error("no citation URL")
	}
	return s
}

func readError(t *testing.T, f core.Format, body string, loc core.Locator, code core.Code, msg string) {
	t.Helper()
	_, err := Read(source(f), []byte(body), loc, limits)
	var e *core.Error
	if !errors.As(err, &e) || e.Code != code || !strings.Contains(e.Message, msg) {
		t.Errorf("%+v: %v, want %s %q", loc, err, code, msg)
	}
}

func find(t *testing.T, f core.Format, body, pattern string) ([]core.Match, int) {
	t.Helper()
	m, n, err := Find(source(f), []byte(body), core.FindQuery{Pattern: regexp.MustCompile(pattern), Context: 1, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	return m, n
}

func bigJSON(n int) string {
	var items []string
	for i := range n {
		items = append(items, fmt.Sprintf(`{"id": %d, "name": "item %d", "tags": ["a/b", "t%d"]}`, i, i, i))
	}
	return `{"meta": {"count": ` + fmt.Sprint(n) + `}, "data": {"rows": [` + strings.Join(items, ",\n") + `]}}`
}

func TestLines(t *testing.T) {
	var b strings.Builder
	for i := range 8000 {
		fmt.Fprintf(&b, "line %d\r\n", i+1)
	}
	s := read(t, core.FormatText, b.String(), core.Locator{Start: 4000, End: 4002})
	if s.Text != "line 4000\r\nline 4001\r\nline 4002\r\n" || s.Total != 8000 || !s.More || s.Locator.Unit != "lines" {
		t.Errorf("%+v", s)
	}
	s = read(t, core.FormatText, b.String(), core.Locator{})
	if s.Locator.Start != 1 || !s.More {
		t.Errorf("%+v", s.Locator)
	}
	next := read(t, core.FormatText, b.String(), core.Locator{Start: s.Locator.End + 1})
	if !strings.HasPrefix(next.Text, fmt.Sprintf("line %d\r\n", s.Locator.End+1)) {
		t.Error("the next read does not continue")
	}
	if s = read(t, core.FormatText, b.String(), core.Locator{Start: 7999, End: 9000}); s.More || s.Locator.End != 8000 {
		t.Errorf("%+v", s)
	}
	readError(t, core.FormatText, b.String(), core.Locator{Start: 8001}, core.CodeInvalidArgument, "there are 8000 lines")
	readError(t, core.FormatText, "x", core.Locator{Start: 3, End: 2}, core.CodeInvalidArgument, "end must not")
	readError(t, core.FormatText, "x", core.Locator{Section: "a"}, core.CodeInvalidArgument, "no sections")
	readError(t, core.FormatText, "x", core.Locator{Unit: "records"}, core.CodeInvalidArgument, "no records")
	if s = read(t, core.FormatText, strings.Repeat("ü", 5000)+"\nx", core.Locator{}); s.Note == "" || !s.More {
		t.Errorf("a cut line is not reported: %+v", s.Locator)
	}
}

const doc = "# Title\n\nintro\n\n## Methods [link](x)\n\nm1\n\n### Sub\n\ns1\n\n```\n# not a heading\n```\n\n## Results\n\nr1\n"

func TestSections(t *testing.T) {
	s := read(t, core.FormatMarkdown, doc, core.Locator{Section: "methods link"})
	if !strings.HasPrefix(s.Text, "## Methods") || !strings.Contains(s.Text, "s1") || strings.Contains(s.Text, "Results") || s.More {
		t.Errorf("%+v", s)
	}
	if s.Locator.Start != 5 || s.Locator.End != 16 {
		t.Errorf("%+v", s.Locator)
	}
	if s = read(t, core.FormatMarkdown, doc, core.Locator{Section: "result"}); s.Locator.Section != "Results" {
		t.Errorf("%+v", s.Locator)
	}
	readError(t, core.FormatMarkdown, doc, core.Locator{Section: "nothing"}, core.CodeNotFound, "Title | Methods link | Sub | Results")
	readError(t, core.FormatMarkdown, doc, core.Locator{Section: "Sub", Start: 1}, core.CodeInvalidArgument, "lines 9-16")
}

func TestJSON(t *testing.T) {
	body := bigJSON(500)
	s := read(t, core.FormatJSON, body, core.Locator{Start: 124, End: 125})
	if s.Text != `[{"id":123,"name":"item 123","tags":["a/b","t123"]},{"id":124,"name":"item 124","tags":["a/b","t124"]}]` ||
		s.Locator.Path != "/data/rows" || s.Total != 500 || !s.More {
		t.Errorf("%+v", s)
	}
	got := 0
	loc := core.Locator{}
	for {
		s := read(t, core.FormatJSON, body, loc)
		var v []struct{ ID int }
		if err := json.Unmarshal([]byte(s.Text), &v); err != nil || v[0].ID != got {
			t.Fatalf("record %d: %v", got, err)
		}
		got += len(v)
		loc = core.Locator{Start: s.Locator.End + 1}
		if !s.More {
			break
		}
	}
	if got != 500 {
		t.Errorf("%d records", got)
	}
	for path, want := range map[string]string{
		"/meta": `{"count":500}`, "meta/count": "500", "/data/rows/7/tags/1": `"t7"`, "/data/rows/7": `{"id":7,"name":"item 7","tags":["a/b","t7"]}`,
	} {
		if s := read(t, core.FormatJSON, body, core.Locator{Path: path}); s.Text != want {
			t.Errorf("%s: %s", path, s.Text)
		}
	}
	readError(t, core.FormatJSON, body, core.Locator{Path: "/data/x"}, core.CodeNotFound, "keys rows")
	readError(t, core.FormatJSON, body, core.Locator{Path: "/data/rows/500"}, core.CodeNotFound, "an array of 500")
	readError(t, core.FormatJSON, body, core.Locator{Start: 501}, core.CodeInvalidArgument, "there are 500 records")

	big := `{"a":1,"long/key":"` + strings.Repeat("x", 3000) + `","b":2}`
	s = read(t, core.FormatJSON, big, core.Locator{Start: 2})
	if !strings.Contains(s.Note, `path="/long~1key"`) {
		t.Errorf("note %q", s.Note)
	}
	if s = read(t, core.FormatJSON, big, core.Locator{Path: "/long~1key"}); !strings.Contains(s.Note, "3002 characters") {
		t.Errorf("note %q", s.Note)
	}
	if s = read(t, core.FormatJSON, big, core.Locator{Start: 3}); s.Text != `{"b":2}` {
		t.Errorf("%s", s.Text)
	}
}

func TestFindJSON(t *testing.T) {
	m, n := find(t, core.FormatJSON, bigJSON(500), `^item 123$`)
	if n != 1 || m[0].Locator.Path != "/data/rows/123/name" || m[0].Record != 124 || !strings.Contains(m[0].Text, `"id":123`) {
		t.Errorf("%d %+v", n, m)
	}
	if s := read(t, core.FormatJSON, bigJSON(500), m[0].Locator); s.Text != `"item 123"` {
		t.Errorf("the locator leads to %s", s.Text)
	}
	if m, n = find(t, core.FormatJSON, bigJSON(500), "item"); n != 500 || len(m) != 5 {
		t.Errorf("%d matches, %d returned", n, len(m))
	}
	for pattern, path := range map[string]string{"count": "/meta/count", "t499": "/data/rows/499/tags/1"} {
		if m, _ := find(t, core.FormatJSON, bigJSON(500), pattern); len(m) != 1 || m[0].Locator.Path != path {
			t.Errorf("%s: %+v", pattern, m)
		}
	}
	if _, n = find(t, core.FormatJSON, `{"a":"Gr\u00fc\u00dfe \"x\""}`, `Grüße "x"`); n != 1 {
		t.Error("escaped text is not found")
	}
	if _, n = find(t, core.FormatJSON, `"plain"`, `plain`); n != 1 {
		t.Error("a scalar document is not searched")
	}
}

func bigXML(n int) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><rss xmlns:dc="urn:x"><channel><title>T</title>`)
	for i := range n {
		fmt.Fprintf(&b, "\n<item id='%d'><title>Item %d</title><dc:who>A &amp; B</dc:who><tag>x</tag><tag>y%d</tag></item>", i, i, i)
	}
	return b.String() + "</channel></rss>"
}

func TestXML(t *testing.T) {
	body := bigXML(300)
	s := read(t, core.FormatXML, body, core.Locator{Start: 102, End: 103})
	if want := `<channel><item id='100'>`; !strings.HasPrefix(s.Text, want) || !strings.HasSuffix(s.Text, "</item></channel>") ||
		s.Locator.Path != "/rss/channel" || s.Total != 301 || strings.Count(s.Text, "<item") != 2 {
		t.Errorf("%+v", s)
	}
	got := 0
	loc := core.Locator{}
	for {
		s := read(t, core.FormatXML, body, loc)
		if err := xml.Unmarshal([]byte(s.Text), &struct{}{}); err != nil {
			t.Fatal(err)
		}
		got += strings.Count(s.Text, "<item")
		loc = core.Locator{Start: s.Locator.End + 1}
		if !s.More {
			break
		}
	}
	if got != 300 {
		t.Errorf("%d items", got)
	}
	if s := read(t, core.FormatXML, body, core.Locator{Path: "/rss/channel/item[8]/tag[2]"}); s.Text != "<tag>y7</tag>" {
		t.Errorf("%+v", s)
	}
	readError(t, core.FormatXML, body, core.Locator{Path: "/rss/channel/nope"}, core.CodeNotFound, "title (1), item (300)")

	m, n := find(t, core.FormatXML, body, "Item 299")
	if n != 1 || m[0].Locator.Path != "/rss/channel/item[300]/title" || m[0].Record != 301 {
		t.Errorf("%d %+v", n, m)
	}
	if s := read(t, core.FormatXML, body, m[0].Locator); s.Text != "<title>Item 299</title>" {
		t.Errorf("%s", s.Text)
	}
	if _, n = find(t, core.FormatXML, body, "A & B"); n != 300 {
		t.Errorf("%d matches with an entity", n)
	}
	if m, _ = find(t, core.FormatXML, body, "id='42'"); len(m) != 1 || m[0].Locator.Path != "/rss/channel/item[43]" {
		t.Errorf("%+v", m)
	}
}

func TestRows(t *testing.T) {
	body := "id,note\n" + strings.Repeat("1,\"two\nlines\"\n", 200) + "9,needle\n"
	s := read(t, core.FormatCSV, body, core.Locator{Start: 200, End: 201})
	if s.Text != "id,note\n1,\"two\nlines\"\n9,needle\n" || s.Total != 201 || s.More {
		t.Errorf("%+v", s)
	}
	m, n := find(t, core.FormatCSV, body, "needle")
	if n != 1 || m[0].Locator.Start != 201 || m[0].Text != "9,needle" {
		t.Errorf("%+v", m)
	}
	readError(t, core.FormatCSV, body, core.Locator{Start: 300}, core.CodeInvalidArgument, "201 records")
	read(t, core.FormatCSV, "a,b\n", core.Locator{})
	read(t, core.FormatCSV, strings.Repeat("h", 5000)+"\n1\n2\n", core.Locator{})
}

func TestFindLines(t *testing.T) {
	m, n := find(t, core.FormatText, "a\nneedle 1\nb\nc\nneedle 2", "needle")
	if n != 2 || m[0].Before != "a" || m[0].After != "b" || m[1].Locator.Start != 5 || m[1].After != "" || m[1].Text != "needle 2" {
		t.Errorf("%+v", m)
	}
	m, _ = find(t, core.FormatText, strings.Repeat("ü", 3000)+"needle"+strings.Repeat("ü", 3000), "needle")
	if !strings.Contains(m[0].Text, "needle") || len(m[0].Text) > 600 || !utf8.ValidString(m[0].Text) {
		t.Errorf("%q", m[0].Text)
	}
	if _, _, err := Find(source(core.FormatText), nil, core.FindQuery{PathGlob: "*"}); err == nil {
		t.Error("path_glob was ignored")
	}
}

func TestOverview(t *testing.T) {
	for f, tt := range map[core.Format]struct {
		body string
		want []string
	}{
		core.FormatJSON:     {bigJSON(500), []string{"/meta/count: 500", "/data/rows: array of 500", `path "/data/rows" with 500 records`, `{"id":0,`}},
		core.FormatXML:      {bigXML(300), []string{"/rss/channel: title (1), item (300)", "with 301 records"}},
		core.FormatCSV:      {"a,b\n" + strings.Repeat("1,2\n", 900), []string{"900 records", "a,b\n1,2\n"}},
		core.FormatMarkdown: {doc + strings.Repeat("text\n", 900), []string{"1: Title", "  5: Methods link", "    9: Sub", "Beginning:\n\n# Title"}},
		core.FormatText:     {strings.Repeat("text\n", 900), []string{"900 lines"}},
	} {
		s := Overview(source(f), []byte(tt.body), 2000)
		if utf8.RuneCountInString(s) > 2000 {
			t.Errorf("%s: %d characters", f, utf8.RuneCountInString(s))
		}
		for _, w := range tt.want {
			if !strings.Contains(s, w) {
				t.Errorf("%s: missing %q in\n%s", f, w, s)
			}
		}
	}
}

func FuzzReader(f *testing.F) {
	f.Add(`{"a":[1,{"b":"c\"d"}],"e":{}}`, uint8(0), 1, "/a/1", "c")
	f.Add("<a><b x='1'>t</b><b/></a>", uint8(1), 2, "/a/b[2]", "t")
	f.Add("a,b\n1,\"x\ny\"\n", uint8(2), 1, "", "x")
	f.Add("# T\n\n## S\n```\n# x\n", uint8(3), 1, "", "S")
	formats := []core.Format{core.FormatJSON, core.FormatXML, core.FormatCSV, core.FormatMarkdown}
	f.Fuzz(func(t *testing.T, body string, kind uint8, start int, path, needle string) {
		format := formats[int(kind)%len(formats)]
		if strings.TrimSpace(body) == "" || !utf8.ValidString(body) || !utf8.ValidString(needle) ||
			(format == core.FormatJSON && !json.Valid([]byte(body))) ||
			(format == core.FormatXML && xml.Unmarshal([]byte(body), &struct{}{}) != nil) {
			t.Skip()
		}
		small := Limits{Default: 30, Max: 60}
		for _, loc := range []core.Locator{{}, {Start: start}, {Path: path}, {Path: path, Start: 1, End: 2}} {
			_, _ = Read(source(format), []byte(body), loc, small)
		}
		ms, _, err := Find(source(format), []byte(body), core.FindQuery{Pattern: regexp.MustCompile(regexp.QuoteMeta(needle)), Max: 3})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ms {
			if m.Locator.Path == "" && m.Locator.Start == 0 {
				continue
			}
			if _, err := Read(source(format), []byte(body), m.Locator, small); err != nil {
				t.Fatalf("the locator %+v of a match cannot be read: %v", m.Locator, err)
			}
		}
		Overview(source(format), []byte(body), 200)
	})
}

// TestDeepNesting makes sure that nesting does not multiply the work.
func TestDeepNesting(t *testing.T) {
	const depth = 1000
	filler := strings.Repeat("x", 2_000_000)
	for f, body := range map[core.Format]string{
		core.FormatJSON: strings.Repeat(`{"a":`, depth) + `"` + filler + `needle"` + strings.Repeat("}", depth),
		core.FormatXML:  strings.Repeat("<a>", depth) + filler + "needle" + strings.Repeat("</a>", depth),
	} {
		start := time.Now()
		Overview(source(f), []byte(body), 2000)
		_, _ = Read(source(f), []byte(body), core.Locator{Start: 1}, limits)
		_, n := find(t, f, body, "needle")
		if n != 1 {
			t.Errorf("%s: %d matches", f, n)
		}
		readError(t, f, body, core.Locator{Path: strings.Repeat("/a", 200)}, core.CodeInvalidArgument, "deeper than")
		if d := time.Since(start); d > 15*time.Second {
			t.Errorf("%s: took %s", f, d)
		} else {
			t.Logf("%s: %s", f, d)
		}
	}
}
