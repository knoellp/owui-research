package reader

import (
	"regexp"
	"strings"
	"testing"

	"github.com/knoellp/owui-research/internal/core"
)

func TestPages(t *testing.T) {
	src := &core.Source{Kind: core.KindDocument, Format: core.FormatMarkdown, CiteURL: "https://a.example/x.pdf", PageAnchor: "#page=%d"}
	body := []byte("<!-- page 1 -->\n\n# One\n\n<!-- page 2 -->\n\n<!-- page 3 -->\n\n## Three\n\n" + strings.Repeat("long line\n", 20))
	limits := Limits{Default: 60, Max: 1000}

	s, err := Read(src, body, core.Locator{Unit: core.UnitPages}, limits)
	if err != nil || s.Text != "<!-- page 1 -->\n\n# One\n\n<!-- page 2 -->\n\n" || s.Total != 3 || !s.More || s.Locator.End != 2 || s.CiteURL != "https://a.example/x.pdf#page=1" {
		t.Errorf("%+v %v", s, err)
	}
	s, err = Read(src, body, core.Locator{Unit: core.UnitPages, Start: 3}, limits)
	if err != nil || !strings.Contains(s.Note, "page 3") || s.More || s.CiteURL != "https://a.example/x.pdf#page=3" {
		t.Errorf("%+v %v", s, err)
	}
	s, err = Read(src, body, core.Locator{Unit: core.UnitPages, Start: 2, End: 3}, limits)
	if err != nil || !strings.HasSuffix(s.Text, "long line\n") || s.More {
		t.Errorf("%+v %v", s, err)
	}
	s, err = Read(src, body, core.Locator{Section: "Three"}, limits)
	if err != nil || s.CiteURL != "https://a.example/x.pdf#page=3" {
		t.Errorf("%+v %v", s, err)
	}
	m, _, err := Find(src, body, core.FindQuery{Pattern: regexp.MustCompile("One|Three"), Max: 5})
	if err != nil || len(m) != 2 || m[0].CiteURL != "https://a.example/x.pdf#page=1" || m[1].CiteURL != "https://a.example/x.pdf#page=3" {
		t.Errorf("%+v %v", m, err)
	}
	for _, loc := range []core.Locator{{Unit: core.UnitPages, Start: 4}, {Unit: core.UnitPages, Section: "One"}} {
		if _, err := Read(src, body, loc, limits); core.AsError(err).Code != core.CodeInvalidArgument {
			t.Errorf("%+v: %v", loc, err)
		}
	}
	if _, err := Read(src, []byte("no pages"), core.Locator{Unit: core.UnitPages}, limits); err == nil {
		t.Error("a source without pages was read by page")
	}
	if o := Overview(src, body, 2000); !strings.Contains(o, "3 pages") {
		t.Error(o)
	}
}
