package science

import (
	"errors"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine"
)

func contains(t *testing.T, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("missing %q in:\n%s", w, text)
		}
	}
}

func openURL(t *testing.T, o engine.Opener, raw string) (*engine.Document, error) {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	address, ok := o.Match(u)
	if !ok {
		t.Fatalf("no match for %s", raw)
	}
	return o.Open(t.Context(), address)
}

func TestPMCFullText(t *testing.T) {
	p, _ := newPubMed(t, map[string]string{"efetch.fcgi?db=pmc": "pmc.xml", "esummary.fcgi": "esummary.json"})
	doc, err := openURL(t, &PMC{PubMed: p}, "https://www.ncbi.nlm.nih.gov/pmc/articles/PMC42/")
	if err != nil {
		t.Fatal(err)
	}
	text := string(doc.Body)
	contains(t, text, "# A trial of examples\n", "- Authors: Doe Jane, Example Group\n", "- Published in: Example Journal. 2021;3(1):5-9\n",
		"- Flags: corrected\n", "- Content level: full_text\n", "creativecommons.org/licenses/by/4.0", "## Abstract\n\n### Background\n\nWhy.\n", "10^3 patients",
		"- Corrected in: Example J 2023 https://doi.org/10.1000/fix\n", "one; two", "\nOpening words [1].\n",
		"## 1 Methods\n\nWe did this:\n\n1. first\n2. second\n  - nested\n\nand then more.\n", "### Statistics\n\nFormula $a^2$ .",
		"**Table 1.** Doses.\n\n| Drug | Dose | Dose |\n| --- | --- | --- |\n| Drug | low | high |\n| A\\|B | 1 | 2 |\n| A\\|B | 3 |  |\n\nIn mg.\n",
		"**Figure 1.** Course. Over time.\n", "## Acknowledgements\n\nThanks.\n", "## References\n\n- [1] Roe R 2001 Old work link (https://old.example/1)\n")
	if strings.Contains(text, "Hidden") || strings.Contains(text, "Editor") || strings.Contains(text, "documentclass") {
		t.Error(text)
	}
	want := map[string]string{"pmcid": "PMC42", "pmid": "11111111", "doi": "10.1000/ex.1"}
	if !reflect.DeepEqual(doc.Source.IDs, want) || doc.Source.CiteURL != "https://pmc.ncbi.nlm.nih.gov/articles/PMC42/" {
		t.Errorf("%+v", doc.Source)
	}
}

func TestPMCWithoutLicense(t *testing.T) {
	raw, err := os.ReadFile("testdata/pmc.xml")
	if err != nil {
		t.Fatal(err)
	}
	closed := strings.Replace(string(raw), `xlink:href="https://creativecommons.org/licenses/by/4.0/"`, "", 1)
	start, end := strings.Index(string(raw), "<body>"), strings.Index(string(raw), "</body>")
	withheld := string(raw)[:start] + string(raw)[end+7:]
	for name, tc := range map[string][2]string{
		"no open license": {closed, "license does not allow"},
		"not provided":    {withheld, "does not provide the full text"},
	} {
		p, _ := newPubMed(t, map[string]string{"efetch.fcgi": tc[0]})
		doc, err := openURL(t, &PMC{PubMed: p}, "https://pmc.ncbi.nlm.nih.gov/articles/PMC42")
		if err != nil {
			t.Fatal(err)
		}
		contains(t, string(doc.Body), "- Content level: abstract. ", tc[1], "Why.")
		if strings.Contains(string(doc.Body), "Opening words") || strings.Contains(string(doc.Body), "Old work") {
			t.Errorf("%s: the full text is shown", name)
		}
	}
	p, _ := newPubMed(t, map[string]string{"efetch.fcgi": `<pmc-articleset><error id="1">not available</error></pmc-articleset>`})
	if _, err := openURL(t, &PMC{PubMed: p}, "https://pmc.ncbi.nlm.nih.gov/articles/PMC1/"); code(err) != core.CodeNotFound {
		t.Errorf("%v", err)
	}
	for _, other := range []string{"https://pmc.ncbi.nlm.nih.gov/articles/PMC42/pdf/x.pdf", "https://pmc.ncbi.nlm.nih.gov/about/", "https://a.example/articles/PMC42/"} {
		u, _ := url.Parse(other)
		if _, ok := (&PMC{}).Match(u); ok {
			t.Errorf("%s matches", other)
		}
	}
}

func TestDeepXMLIsRefused(t *testing.T) {
	if _, err := parseTree([]byte(strings.Repeat("<a>", 100_000))); err == nil {
		t.Error("accepted")
	}
}

const retracted = `{"message":{"DOI":"10.1/x","title":["A <i>bad</i> paper"],"type":"journal-article","container-title":["J"],"author":[{"given":"Jane","family":"Doe"},{"name":"Group"}],
"published":{"date-parts":[[1998,2]]},"volume":"351","page":"637-641","is-referenced-by-count":7,"abstract":"<jats:title>Abstract</jats:title><jats:sec><jats:title>Aim</jats:title><jats:p>To test.</jats:p></jats:sec>",
"updated-by":[{"DOI":"10.1/r","type":"retraction","label":"Retraction","updated":{"date-parts":[[2010,2,6]]}}],"resource":{"primary":{"URL":"https://publisher.example/x"}}}}`

func newDOI(t *testing.T, files map[string]string) (*DOI, *fakeAPI) {
	p, api := newPubMed(t, files)
	p.Email = "me@example.org"
	return &DOI{PubMed: p, PMC: &PMC{PubMed: p}, Crossref: &Crossref{Fetch: api, Email: "me@example.org", PageSize: 2}}, api
}

func TestDOISources(t *testing.T) {
	const none, one = `{"esearchresult":{"idlist":[]}}`, `{"esearchresult":{"idlist":["11111111"]}}`
	d, api := newDOI(t, map[string]string{"esearch.fcgi": none, "api.crossref.org/works/10.1000%2Fx": retracted})
	doc, err := openURL(t, d, "https://dx.doi.org/10.1000/X")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, string(doc.Body), "# A bad paper\n", "**This publication was retracted.**", "- Authors: Doe Jane, Group\n", "- Published in: J. 1998;351:637-641\n",
		"- Flags: retracted\n", "- Content level: abstract. ", "https://publisher.example/x", "### Aim\n\nTo test.\n", "- Retraction in: https://doi.org/10.1/r (2010)\n")
	if doc.Source.CiteURL != "https://doi.org/10.1000/x" {
		t.Errorf("%+v", doc.Source)
	}
	if last := api.seen[len(api.seen)-1]; last.Query().Get("mailto") != "me@example.org" {
		t.Errorf("%s", last)
	}

	efetch, err := os.ReadFile("testdata/efetch.xml")
	if err != nil {
		t.Fatal(err)
	}
	doi := between(string(efetch), `<ArticleId IdType="doi">`, "<")
	hasPMC := strings.Contains(string(efetch), `<ArticleId IdType="pmc">`)
	d, _ = newDOI(t, map[string]string{"esearch.fcgi": one, "efetch.fcgi?db=pubmed": "efetch.xml", "efetch.fcgi?db=pmc": "pmc.xml", "esummary.fcgi": "esummary.json"})
	doc, err = openURL(t, d, "https://doi.org/"+doi)
	if err != nil {
		t.Fatal(err)
	}
	if full := strings.Contains(string(doc.Body), "- Content level: full_text\n"); full != hasPMC || doc.Source.CiteURL != "https://doi.org/"+strings.ToLower(doi) {
		t.Errorf("full text %t, in PMC %t, %+v", full, hasPMC, doc.Source)
	}

	d, _ = newDOI(t, map[string]string{"esearch.fcgi": none})
	if _, err := openURL(t, d, "https://doi.org/10.5281/zenodo.1"); !errors.Is(err, engine.ErrGeneric) {
		t.Errorf("a DOI of another agency: %v", err)
	}
}

func between(s, from, to string) string {
	_, s, _ = strings.Cut(s, from)
	s, _, _ = strings.Cut(s, to)
	return s
}

func TestCrossrefSearch(t *testing.T) {
	_, api := newPubMed(t, map[string]string{"api.crossref.org/works?": `{"message":{"total-results":9,"items":[{"DOI":"10.1000/a","title":["T"],"type":"posted-content",
		"container-title":["J"],"author":[{"given":"Jane","family":"Doe"}],"issued":{"date-parts":[[2020]]},"is-referenced-by-count":3,"updated-by":[{"type":"correction"}]},{"DOI":"10.1000/b","issued":{"date-parts":[[null]]}}]}}`})
	c := &Crossref{Fetch: api, PageSize: 2}
	r, err := c.Search(t.Context(), Query{Text: "x y", YearFrom: 2015, YearTo: 2020, Sort: SortDate, Page: 3})
	if err != nil {
		t.Fatal(err)
	}
	want := Hit{DOI: "10.1000/a", Title: "T", FirstAuthor: "Doe Jane", Journal: "J", Year: 2020, PubTypes: []string{"posted-content"}, Flags: []string{"corrected", "preprint"},
		CitedBy: 3, OpenURL: "https://doi.org/10.1000/a", ContentLevel: LevelHit}
	if r.Total != 9 || len(r.Hits) != 2 || !reflect.DeepEqual(r.Hits[0], want) {
		t.Errorf("%+v", r)
	}
	if got := api.seen[0].Query().Encode(); got != "filter=from-pub-date%3A2015%2Cuntil-pub-date%3A2020&offset=4&order=desc&query=x+y&rows=2&sort=published" {
		t.Error(got)
	}
	if _, err := c.Search(t.Context(), Query{Text: "x", Types: []string{RCT}}); code(err) != core.CodeInvalidArgument {
		t.Errorf("%v", err)
	}
	if _, err := c.Search(t.Context(), Query{Text: "x", Page: 5001}); code(err) != core.CodeInvalidArgument {
		t.Errorf("%v", err)
	}
}

func TestEuropePMCSearch(t *testing.T) {
	_, api := newPubMed(t, map[string]string{"europepmc": `{"hitCount":7,"request":{"queryString":"(x) AND more"},"resultList":{"result":[{"id":"0"},
		{"id":"1","source":"MED","pmid":"1","pmcid":"PMC5","doi":"10.1000/a","title":"On &lt;i&gt;x&lt;/i&gt;","authorString":"Maes J, Ho E.","pubYear":"2026","pubType":"retracted publication; journal article","isOpenAccess":"Y"},
		{"id":"PPR9","source":"PPR","doi":"10.1000/p","title":"P","authorString":"","pubType":"preprint","citedByCount":2}]}}`})
	e := &EuropePMC{Fetch: api, PageSize: 2}
	r, err := e.Search(t.Context(), Query{Text: "x", Types: []string{RCT, Guideline}, YearFrom: 2020})
	if err != nil || len(r.Hits) != 3 {
		t.Fatalf("%+v %v", r, err)
	}
	if got := api.seen[0].Query().Get("query"); got != `(x) AND (PUB_TYPE:"randomized controlled trial" OR PUB_TYPE:"guideline" OR PUB_TYPE:"practice guideline") AND PUB_YEAR:[2020 TO 3000]` {
		t.Error(got)
	}
	want := Hit{PMID: "1", PMCID: "PMC5", DOI: "10.1000/a", Title: "On x", FirstAuthor: "Maes J", Year: 2026, PubTypes: []string{"retracted publication", "journal article"},
		Flags: []string{"retracted"}, OpenAccess: true, OpenURL: "https://pmc.ncbi.nlm.nih.gov/articles/PMC5/", ContentLevel: LevelHit}
	if !reflect.DeepEqual(r.Hits[1], want) {
		t.Errorf("got  %+v\nwant %+v", r.Hits[1], want)
	}
	if h := r.Hits[2]; !slices.Equal(h.Flags, []string{"preprint"}) || h.OpenURL != "https://doi.org/10.1000/p" || r.ExecutedQuery != "(x) AND more" {
		t.Errorf("%+v", r)
	}
	if r, err = e.Search(t.Context(), Query{Text: "x", Page: 2, Sort: SortDate}); err != nil || len(r.Hits) != 1 || api.seen[1].Query().Get("pageSize") != "4" {
		t.Errorf("%+v %v", r, err)
	}
}

func TestOpenAlexSearch(t *testing.T) {
	_, api := newPubMed(t, map[string]string{"api.openalex.org": `{"meta":{"count":5},"results":[{"id":"https://openalex.org/W1","doi":"https://doi.org/10.1000/a",
		"ids":{"pmid":"https://pubmed.ncbi.nlm.nih.gov/9","pmcid":"https://www.ncbi.nlm.nih.gov/pmc/articles/77"},"display_name":"T","publication_year":1998,"type":"article","is_retracted":true,"cited_by_count":4,
		"open_access":{"is_oa":true},"primary_location":{"source":{"display_name":"J"}},"authorships":[{"author":{"display_name":"Jane Doe"}}]},{"id":"https://openalex.org/W2","type":"preprint","primary_location":null}]}`})
	o := &OpenAlex{Fetch: api, PageSize: 2}
	if _, err := o.Search(t.Context(), Query{Text: "x"}); code(err) != core.CodeAccessRestricted || len(api.seen) != 0 {
		t.Errorf("without a key: %v", err)
	}
	o.APIKey = "hunter2"
	r, err := o.Search(t.Context(), Query{Text: "x", Types: []string{Review}, YearFrom: 2000, YearTo: 2001})
	if err != nil {
		t.Fatal(err)
	}
	want := []Hit{
		{DOI: "10.1000/a", PMID: "9", PMCID: "PMC77", Title: "T", FirstAuthor: "Jane Doe", Journal: "J", Year: 1998, PubTypes: []string{"article"}, Flags: []string{"retracted"},
			CitedBy: 4, OpenAccess: true, OpenURL: "https://doi.org/10.1000/a", ContentLevel: LevelHit},
		{PubTypes: []string{"preprint"}, Flags: []string{"preprint"}, OpenURL: "https://openalex.org/W2", ContentLevel: LevelHit},
	}
	if !reflect.DeepEqual(r.Hits, want) {
		t.Errorf("%+v", r.Hits)
	}
	if q := api.seen[0].Query(); q.Get("filter") != "type:review,from_publication_date:2000-01-01,to_publication_date:2001-12-31" || q.Get("api_key") != "hunter2" {
		t.Errorf("%v", q)
	}
	if _, err := o.Search(t.Context(), Query{Text: "x", Types: []string{RCT}}); code(err) != core.CodeInvalidArgument {
		t.Errorf("%v", err)
	}
}

func TestDedupe(t *testing.T) {
	const title = "A sufficiently long title of a study"
	got := Dedupe([]Hit{
		{DOI: "10.1000/A", Title: title, Year: 2020},
		{DOI: "10.1000/a", PMID: "1", Flags: []string{"retracted"}, CitedBy: 3},
		{PMID: "1", PMCID: "PMC1"},
		{PMCID: "PMC1", Title: "another"},
		{Title: "A Sufficiently long title - of a study.", Year: 2020},
		{DOI: "10.1000/pre", Title: title, Year: 2020, Flags: []string{"preprint"}},
		{Title: "Editorial", Year: 2020},
		{Title: "Editorial", Year: 2020},
	})
	want := []Hit{
		{DOI: "10.1000/A", PMID: "1", PMCID: "PMC1", Title: title, Year: 2020, Flags: []string{"retracted"}, CitedBy: 3},
		{DOI: "10.1000/pre", Title: title, Year: 2020, Flags: []string{"preprint"}},
		{Title: "Editorial", Year: 2020},
		{Title: "Editorial", Year: 2020},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
}

func FuzzJATS(f *testing.F) {
	raw, err := os.ReadFile("testdata/pmc.xml")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(raw)
	f.Fuzz(func(t *testing.T, b []byte) {
		root, err := parseTree(b)
		if err != nil {
			return
		}
		p, _ := newPubMed(t, nil)
		doc := (&PMC{PubMed: p}).document(t.Context(), root.find("pmc-articleset", "article"), "1")
		if !strings.HasPrefix(string(doc.Body), "# ") {
			t.Errorf("%q", doc.Body)
		}
	})
}
