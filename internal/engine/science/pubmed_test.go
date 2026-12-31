package science

import (
	"context"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/fetch"
)

// fakeAPI answers from files, by the first matching part of the URL.
type fakeAPI struct {
	t     *testing.T
	files map[string]string // part of the URL to file, or to literal content
	seen  []*url.URL
}

func (f *fakeAPI) Get(_ context.Context, address string) (*fetch.Response, error) {
	u, err := url.Parse(address)
	if err != nil {
		f.t.Fatal(err)
	}
	f.seen = append(f.seen, u)
	for part, file := range f.files {
		if strings.Contains(address, part) {
			b, err := os.ReadFile("testdata/" + file)
			if err != nil {
				b = []byte(file)
			}
			return &fetch.Response{FinalURL: address, Status: 200, Body: b}, nil
		}
	}
	return nil, &core.Error{Code: core.CodeHTTP4xx, HTTPStatus: 404, Message: "HTTP 404"}
}

func newPubMed(t *testing.T, files map[string]string) (*PubMed, *fakeAPI) {
	api := &fakeAPI{t: t, files: files}
	return &PubMed{Fetch: api, PageSize: 3}, api
}

func code(err error) core.Code {
	if err == nil {
		return ""
	}
	return core.AsError(err).Code
}

func TestPubMedSearch(t *testing.T) {
	p, api := newPubMed(t, map[string]string{"esearch.fcgi": "esearch.json", "esummary.fcgi": "esummary.json"})
	p.APIKey, p.Email = "hunter2", "contact@example.org"
	r, err := p.Search(t.Context(), Query{Text: "example disease OR qqqx", Types: []string{RCT, Guideline}, YearFrom: 2015, Sort: SortDate, Page: 2})
	if err != nil {
		t.Fatal(err)
	}
	if r.Total != 41 || !strings.Contains(r.ExecutedQuery, "[MeSH Terms]") || !strings.Contains(r.Note, "qqqx") {
		t.Errorf("%+v", r)
	}
	want := []Hit{
		{PMID: "11111111", DOI: "10.1000/ex.1", PMCID: "PMC1234567", Title: "A trial of examples.", FirstAuthor: "Doe J", Journal: "Example J", Year: 2021,
			PubTypes: []string{"Journal Article", "Randomized Controlled Trial"}, Flags: []string{"corrected"},
			OpenURL: "https://pubmed.ncbi.nlm.nih.gov/11111111/", ContentLevel: "search_hit"},
		{PMID: "22222222", Title: "A trial of examples.", Journal: "Example J", PubTypes: []string{"Journal Article", "Retracted Publication"},
			Flags: []string{"retracted", "expression_of_concern"}, OpenURL: "https://pubmed.ncbi.nlm.nih.gov/22222222/", ContentLevel: "search_hit"},
	}
	if !reflect.DeepEqual(r.Hits, want) {
		t.Errorf("got  %+v\nwant %+v", r.Hits, want)
	}
	q := api.seen[0].Query()
	if got, want := q.Get("term"), `(example disease OR qqqx) AND ("randomized controlled trial"[pt] OR guideline[pt] OR "practice guideline"[pt]) AND 2015:3000[dp]`; got != want {
		t.Errorf("term %s", got)
	}
	if q.Get("retstart") != "3" || q.Get("retmax") != "3" || q.Get("sort") != "pub_date" || q.Get("api_key") != "hunter2" ||
		q.Get("email") != "contact@example.org" || q.Get("tool") == "" || api.seen[0].Host != NCBIHost || api.seen[0].Scheme != "https" {
		t.Errorf("%v", q)
	}
}

func TestPubMedTermIsUnchangedWithoutFilters(t *testing.T) {
	const text = `"example"[mh] NOT (a OR b)`
	if got := pubmedTerm(Query{Text: text}); got != text {
		t.Error(got)
	}
	if got := pubmedTerm(Query{Text: "a", YearTo: 1999}); got != "(a) AND 1000:1999[dp]" {
		t.Error(got)
	}
}

func TestPubMedSearchErrors(t *testing.T) {
	p, api := newPubMed(t, map[string]string{"esearch.fcgi": `{"esearchresult":{"ERROR":"Empty Term in the request"}}`})
	for _, q := range []Query{
		{Text: " "}, {Text: "a", Types: []string{"x"}}, {Text: "a", YearFrom: 99}, {Text: "a", YearFrom: 2020, YearTo: 2010},
		{Text: "a", Sort: "x"}, {Text: "a", Page: -1}, {Text: "a", Page: 5000},
	} {
		if _, err := p.Search(t.Context(), q); code(err) != core.CodeInvalidArgument {
			t.Errorf("%+v: %v", q, err)
		}
	}
	if len(api.seen) != 0 {
		t.Error("an invalid search was sent")
	}
	if _, err := p.Search(t.Context(), Query{Text: "((("}); code(err) != core.CodeInvalidArgument || !strings.Contains(err.Error(), "Empty Term") {
		t.Error(err)
	}
	p, _ = newPubMed(t, map[string]string{"esearch.fcgi": `<html>`})
	if _, err := p.Search(t.Context(), Query{Text: "a"}); code(err) != core.CodeUpstream5xx {
		t.Error(err)
	}
	p, _ = newPubMed(t, map[string]string{"esearch.fcgi": `{"esearchresult":{"count":"0","idlist":[]}}`})
	if r, err := p.Search(t.Context(), Query{Text: "a"}); err != nil || r.Hits == nil || len(r.Hits) != 0 {
		t.Errorf("%+v %v", r, err)
	}
}

func TestPubMedMatch(t *testing.T) {
	for in, want := range map[string]string{
		"https://pubmed.ncbi.nlm.nih.gov/123/":           "https://pubmed.ncbi.nlm.nih.gov/123/",
		"https://pubmed.ncbi.nlm.nih.gov/123?dopt=x":     "https://pubmed.ncbi.nlm.nih.gov/123/",
		"https://www.ncbi.nlm.nih.gov/pubmed/123":        "https://pubmed.ncbi.nlm.nih.gov/123/",
		"https://pubmed.ncbi.nlm.nih.gov/?term=x":        "",
		"https://pubmed.ncbi.nlm.nih.gov/help/":          "",
		"https://pubmed.ncbi.nlm.nih.gov/123/similar":    "",
		"https://www.ncbi.nlm.nih.gov/123/":              "",
		"https://pubmed.ncbi.nlm.nih.gov.evil.test/123/": "",
		"https://example.org/pubmed/123":                 "",
	} {
		u, _ := url.Parse(in)
		if got, ok := (*PubMed)(nil).Match(u); ok != (want != "") || (ok && got != want) {
			t.Errorf("%s: %q %t", in, got, ok)
		}
	}
}

func TestPubMedOpen(t *testing.T) {
	p, _ := newPubMed(t, map[string]string{"id=11111111": "efetch.xml", "id=44444444": "efetch_book.xml", "id=5": `<?xml version="1.0"?><PubmedArticleSet></PubmedArticleSet>`})
	doc, err := p.Open(t.Context(), pubmedURL("11111111"))
	if err != nil {
		t.Fatal(err)
	}
	const want = `# A trial of examples & H2O.

**This publication was retracted.**

- Authors: Doe J, Example Study Group
- Published in: Example Journal. 2021 Mar 29;12(3):1-9
- PMID: 11111111
- DOI: 10.1000/ex.1 (https://doi.org/10.1000/ex.1)
- PMCID: PMC1234567
- Publication types: Journal Article; Retracted Publication
- Flags: retracted
- Language: eng
- Trial registration: NCT00000000
- Content level: abstract. This is not the full text. Free full text: https://pmc.ncbi.nlm.nih.gov/articles/PMC1234567/

## Abstract

### Background

Examples are common.

### Methods and findings

We compared 10^3 examples (p < 0.05).

## Corrections and retractions

- Retracted in: Example J. 2022 Jan;13(1):1. https://pubmed.ncbi.nlm.nih.gov/22222222/

## MeSH terms

Major topics are marked with *.

- Examples / therapy*
- Humans

## Keywords

example
`
	if string(doc.Body) != want {
		t.Errorf("got\n%s", doc.Body)
	}
	if doc.Source.Kind != core.KindArticle || doc.Source.IDs["doi"] != "10.1000/ex.1" || doc.Source.IDs["pmcid"] != "PMC1234567" {
		t.Errorf("%+v", doc.Source)
	}
	if doc, err = p.Open(t.Context(), pubmedURL("44444444")); err != nil || !strings.Contains(string(doc.Body), "# Example Chapter\n") || !strings.Contains(string(doc.Body), "Example Handbook. 2020") {
		t.Errorf("%v %s", err, doc.Body)
	}
	if _, err = p.Open(t.Context(), pubmedURL("5")); code(err) != core.CodeNotFound {
		t.Error(err)
	}
}
