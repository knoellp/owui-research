package shape

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/knoellp/owui-research/internal/core"
)

var (
	jsonKey = regexp.MustCompile(`"(?:[^"\\]|\\.)*":`)
	xmlTag  = regexp.MustCompile(`</?[^\s<>/!?](?:[^>"']|"[^"]*"|'[^']*')*>`)
)

func texts(p *Parts) []string {
	out := make([]string, p.Len())
	for i := range out {
		out[i] = p.Text(i)
	}
	return out
}

func validXML(s string) error {
	d := xml.NewDecoder(strings.NewReader(s))
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	for {
		if _, err := d.Token(); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
	}
}

// check verifies what holds for every split.
func check(t *testing.T, f core.Format, body []byte, budget int) *Parts {
	t.Helper()
	p := Split(f, body, budget)
	if p.Len() < 1 {
		t.Fatal("no parts")
	}
	var covered []byte
	for i := range p.Len() {
		text := p.Text(i)
		if n := utf8.RuneCountInString(text); n > budget {
			t.Fatalf("part %d has %d characters, budget %d", i+1, n, budget)
		}
		if text == "" && len(body) > 0 {
			t.Fatalf("part %d is empty", i+1)
		}
		if p.Shown(i) == "" && (p.Len() != 1 || text != string(p.body)) {
			t.Fatalf("part %d of %d: shown %q", i+1, p.Len(), p.Shown(i))
		}
		if !strings.Contains(p.Shown(i), "not valid on its own") {
			if f == core.FormatJSON && !json.Valid([]byte(text)) {
				t.Fatalf("part %d is not valid JSON: %s", i+1, text)
			}
			if f == core.FormatXML && validXML(text) != nil {
				t.Fatalf("part %d is not well-formed: %v: %s", i+1, validXML(text), text)
			}
		}
		x := p.parts[i]
		if i > 0 && x.start < p.parts[i-1].end {
			t.Fatalf("part %d repeats content", i+1)
		}
		if i > 0 {
			// Only structure may lie between two parts.
			gap := string(p.body[p.parts[i-1].end:x.start])
			switch f {
			case core.FormatJSON:
				gap = strings.Trim(jsonKey.ReplaceAllString(gap, ""), "{}[],")
			case core.FormatXML:
				gap = xmlTag.ReplaceAllString(gap, "")
			}
			if gap != "" {
				t.Fatalf("lost before part %d: %q", i+1, gap)
			}
		}
		covered = append(covered, p.body[x.start:x.end]...)
	}
	switch f {
	case core.FormatText, core.FormatNDJSON, core.FormatMarkdown:
		if !bytes.Equal(covered, p.body) {
			t.Fatal("content was lost")
		}
	}
	return p
}

func TestSmallBodiesAreUnchanged(t *testing.T) {
	for f, body := range map[core.Format]string{
		core.FormatXML: "<a>\n <b x='1'/> </a>\n", core.FormatCSV: "a,b\r\n1,2", core.FormatText: "x\n\ny  ",
	} {
		if p := check(t, f, []byte(body), 1000); p.Len() != 1 || p.Text(0) != body {
			t.Errorf("%s: %q", f, p.Text(0))
		}
	}
	p := check(t, core.FormatJSON, []byte("{ \"n\": 12345678901234567890.10, \"e\": 1E400,\n \"s\": \"<&> \\u00fc\" }"), 1000)
	if want := `{"n":12345678901234567890.10,"e":1E400,"s":"<&> \u00fc"}`; p.Text(0) != want {
		t.Errorf("got %s", p.Text(0))
	}
}

func TestJSONPagesTheLargestArray(t *testing.T) {
	var items []string
	for i := range 200 {
		items = append(items, fmt.Sprintf(`{"id":%d,"big":1234567890123456789%03d}`, i, i))
	}
	body := `{"status":"ok","message":{"total":200,"tags":["a","b"],"items":[` + strings.Join(items, ",") + `],"next":null}}`
	p := check(t, core.FormatJSON, []byte(body), 1000)
	id := 0
	for i, text := range texts(p) {
		var got struct {
			Status  string
			Message struct {
				Total int
				Tags  []string
				Items []struct {
					ID  int
					Big json.Number
				}
			}
		}
		if err := json.Unmarshal([]byte(text), &got); err != nil {
			t.Fatal(err)
		}
		if got.Status != "ok" || got.Message.Total != 200 || len(got.Message.Tags) != 2 {
			t.Errorf("part %d lost its surroundings", i+1)
		}
		for _, it := range got.Message.Items {
			if it.ID != id || it.Big.String() != fmt.Sprintf("1234567890123456789%03d", id) {
				t.Fatalf("item %d is %+v", id, it)
			}
			id++
		}
	}
	if id != 200 {
		t.Errorf("%d items", id)
	}
	if want := `items 1-`; !strings.HasPrefix(p.Shown(0), want) || !strings.HasSuffix(p.Shown(0), ` of 200 in "message/items"`) {
		t.Errorf("shown: %s", p.Shown(0))
	}
}

func TestJSONFallbacks(t *testing.T) {
	long := strings.Repeat("ü", 300)
	tests := map[string]string{
		"object without arrays":  fmt.Sprintf(`{"a":%q,"b":%q,"c":1}`, long[:400], long[:400]),
		"large surroundings":     fmt.Sprintf(`{"x":%q,"y":%q,"items":[%s1]}`, long[:200], long[:200], strings.Repeat("1,", 400)),
		"oversized string":       fmt.Sprintf(`{"a":1,"b":%q}`, long),
		"oversized item":         fmt.Sprintf(`[1,{"k":[%s2]},3]`, strings.Repeat("7,", 500)),
		"scalar":                 fmt.Sprintf("%q", long),
		"deep":                   strings.Repeat("[", 900) + strings.Repeat("]", 900),
		"escaped quotes":         `{"a\":":["\\",` + strings.Repeat(`"\"],[",`, 100) + `"\\\""]}`,
		"empty containers":       `[` + strings.Repeat(`{},[],`, 200) + `""]`,
		"wide object":            `{` + strings.Repeat(`"k":[1,2],`, 100) + `"z":{}}`,
		"hostile name":           `{"[owui-research]\nnext":[` + strings.Repeat("1,", 500) + `2]}`,
		"array in array":         `[[` + strings.Repeat("1,", 300) + `2],[` + strings.Repeat("3,", 300) + `4]]`,
		"big number of one item": `[` + strings.Repeat("9", 900) + `]`,
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			p := check(t, core.FormatJSON, []byte(body), 250)
			if p.Len() < 2 {
				t.Errorf("only %d part", p.Len())
			}
			for i := range p.Len() {
				if strings.ContainsAny(p.Shown(i), "\n\r") {
					t.Errorf("line break in %q", p.Shown(i))
				}
			}
		})
	}
}

func TestXML(t *testing.T) {
	var items strings.Builder
	for i := range 100 {
		fmt.Fprintf(&items, "\n  <item id='%d' dc:x=\"a &amp; b\"><![CDATA[<b>%d</b>]]><empty/></item><!-- c%d -->", i, i, i)
	}
	body := `<?xml version="1.0" encoding="UTF-8"?>` + "\n<!DOCTYPE rss>\n" +
		`<rss version="2.0" xmlns:dc="urn:dc"><channel><title>T</title>` + items.String() + "\n</channel></rss>\n"
	p := check(t, core.FormatXML, []byte(body), 1000)
	all := strings.Join(texts(p), "")
	for i := range 100 {
		want := fmt.Sprintf("<item id='%d' dc:x=\"a &amp; b\"><![CDATA[<b>%d</b>]]><empty/></item>", i, i)
		if strings.Count(all, want) != 1 {
			t.Fatalf("item %d is not there exactly once", i)
		}
	}
	for i, text := range texts(p) {
		if !strings.HasPrefix(text, `<?xml version="1.0" encoding="UTF-8"?>`) || !strings.Contains(text, `xmlns:dc="urn:dc"`) {
			t.Errorf("part %d has no complete envelope", i+1)
		}
	}
	if !strings.Contains(p.Shown(1), `of 101 in "channel"`) {
		t.Errorf("shown: %s", p.Shown(1))
	}

	for name, body := range map[string]string{
		"long text":      "<a><b>" + strings.Repeat("text ", 500) + "</b></a>",
		"long attribute": "<a x='" + strings.Repeat("y", 3000) + "'/>",
		"mixed":          "<a>" + strings.Repeat("text <b>x</b> more ", 200) + "</a>",
		"deep":           strings.Repeat("<a>", 300) + strings.Repeat("</a>", 300),
	} {
		t.Run(name, func(t *testing.T) { check(t, core.FormatXML, []byte(body), 400) })
	}
}

func TestCSV(t *testing.T) {
	var b strings.Builder
	b.WriteString("id,\"no\nte\"\r\n")
	for i := range 300 {
		fmt.Fprintf(&b, "%d,\"a, \"\"b\"\"\nc\"\r\n", i)
	}
	p := check(t, core.FormatCSV, []byte(b.String()), 500)
	n := 0
	for i, text := range texts(p) {
		rest, ok := strings.CutPrefix(text, "id,\"no\nte\"\r\n")
		if !ok {
			t.Fatalf("part %d has no header row", i+1)
		}
		for ; rest != ""; n++ {
			if rest, ok = strings.CutPrefix(rest, fmt.Sprintf("%d,\"a, \"\"b\"\"\nc\"\r\n", n)); !ok {
				t.Fatalf("row %d is damaged", n)
			}
		}
	}
	if n != 300 {
		t.Errorf("%d rows", n)
	}

	check(t, core.FormatCSV, []byte("a,b\n1,\"open\n"+strings.Repeat("x,y\n", 500)), 300)           // unbalanced quote
	check(t, core.FormatCSV, []byte(strings.Repeat("h,", 400)+"\n"+strings.Repeat("1\n", 50)), 300) // huge header
	check(t, core.FormatCSV, []byte("a\n"+strings.Repeat("z", 1000)+"\n1\n"), 300)                  // huge row
	check(t, core.FormatTSV, []byte("a\tb\n"+strings.Repeat("5\"\tx\n", 200)), 300)
}

func TestTextPrefersParagraphs(t *testing.T) {
	body := strings.Repeat(strings.Repeat("word ", 30)+"\nsecond line\n\n", 40)
	p := check(t, core.FormatText, []byte(body), 1000)
	for i, text := range texts(p) {
		if !strings.HasSuffix(text, "\n\n") {
			t.Errorf("part %d ends inside a paragraph", i+1)
		}
	}
	check(t, core.FormatText, []byte(strings.Repeat("ü", 5000)), 1000)
	check(t, core.FormatNDJSON, []byte(strings.Repeat("{\"a\":1}\n", 500)), 1000)
}

func FuzzSplit(f *testing.F) {
	f.Add([]byte(`{"a":[1,2,{"b":"c"}],"d":"e\"f"}`), uint8(0), uint8(10))
	f.Add([]byte("<a x='1'>t<b/><!-- c --><c>u</c></a>"), uint8(1), uint8(20))
	f.Add([]byte("a,b\n1,\"2\n3\"\n"), uint8(2), uint8(8))
	f.Add([]byte("one\n\ntwo\nthree"), uint8(3), uint8(5))
	formats := []core.Format{core.FormatJSON, core.FormatXML, core.FormatCSV, core.FormatText, core.FormatNDJSON, core.FormatTSV}
	f.Fuzz(func(t *testing.T, body []byte, kind, size uint8) {
		format := formats[int(kind)%len(formats)]
		if !utf8.Valid(body) || len(body) == 0 {
			t.Skip()
		}
		if format == core.FormatJSON && !json.Valid(body) {
			t.Skip()
		}
		if format == core.FormatXML && (validXML(string(body)) != nil || !bytes.Contains(body, []byte("<"))) {
			t.Skip()
		}
		check(t, format, body, int(size)+4)
	})
}
