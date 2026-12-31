package science

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine"
)

const (
	// NCBIHost serves the E-utilities.
	NCBIHost = "eutils.ncbi.nlm.nih.gov"
	// Requests per second that NCBI allows without and with an API key.
	NCBIRate, NCBIRateWithKey = 3, 10

	pubmedMaxHits = 10000 // ESearch returns no hits beyond
	maxAuthors    = 12
)

// PubMed uses the NCBI E-utilities.
type PubMed struct {
	Fetch    Fetcher
	APIKey   string // optional
	Email    string // optional
	PageSize int
}

// Name implements Searcher.
func (*PubMed) Name() string { return "pubmed" }

func (p *PubMed) get(ctx context.Context, tool string, params url.Values) ([]byte, error) {
	return p.eutils(ctx, "pubmed", tool, params)
}

func (p *PubMed) eutils(ctx context.Context, db, tool string, params url.Values) ([]byte, error) {
	params.Set("db", db)
	params.Set("tool", "owui-research")
	if p.Email != "" {
		params.Set("email", p.Email)
	}
	if p.APIKey != "" {
		params.Set("api_key", p.APIKey)
	}
	resp, err := p.Fetch.Get(ctx, "https://"+NCBIHost+"/entrez/eutils/"+tool+".fcgi?"+params.Encode())
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// Filters from the PubMed help. systematic[sb] finds more than the
// publication type, which is assigned late.
var pubmedTypes = map[string]string{
	RCT:              `"randomized controlled trial"[pt]`,
	SystematicReview: `systematic[sb]`,
	MetaAnalysis:     `"meta-analysis"[pt]`,
	Guideline:        `guideline[pt] OR "practice guideline"[pt]`,
	Review:           `review[pt]`,
	ClinicalTrial:    `"clinical trial"[pt]`,
}

func pubmedTerm(q Query) string {
	var filters []string
	if len(q.Types) > 0 {
		var types []string
		for _, t := range q.Types {
			types = append(types, pubmedTypes[t])
		}
		filters = append(filters, "("+strings.Join(types, " OR ")+")")
	}
	if q.YearFrom > 0 || q.YearTo > 0 {
		from, to := q.YearFrom, q.YearTo
		if from == 0 {
			from = 1000
		}
		if to == 0 {
			to = 3000
		}
		filters = append(filters, fmt.Sprintf("%d:%d[dp]", from, to))
	}
	if len(filters) == 0 {
		return q.Text
	}
	return "(" + q.Text + ") AND " + strings.Join(filters, " AND ")
}

// Search implements Searcher.
func (p *PubMed) Search(ctx context.Context, q Query) (*Results, error) {
	if err := q.Check(); err != nil {
		return nil, err
	}
	start := (q.Page - 1) * p.PageSize
	if start+p.PageSize > pubmedMaxHits {
		return nil, core.Invalid(fmt.Sprintf("PubMed returns only the first %d hits; narrow the search", pubmedMaxHits))
	}
	sort := "relevance"
	if q.Sort == SortDate {
		sort = "pub_date"
	}
	body, err := p.get(ctx, "esearch", url.Values{
		"term": {pubmedTerm(q)}, "retmode": {"json"}, "sort": {sort},
		"retstart": {strconv.Itoa(start)}, "retmax": {strconv.Itoa(p.PageSize)},
	})
	if err != nil {
		return nil, err
	}
	var search struct {
		Result struct {
			Error       string   `json:"ERROR"`
			Count       string   `json:"count"`
			IDs         []string `json:"idlist"`
			Translation string   `json:"querytranslation"`
			Errors      struct {
				Phrases []string `json:"phrasesnotfound"`
				Fields  []string `json:"fieldsnotfound"`
			} `json:"errorlist"`
		} `json:"esearchresult"`
	}
	if err := json.Unmarshal(body, &search); err != nil {
		return nil, unexpected(NCBIHost, err)
	}
	r := search.Result
	if r.Error != "" {
		return nil, core.Invalid("PubMed rejected the search; check its syntax. PubMed says: " + short(r.Error, 300))
	}
	total, err := strconv.Atoi(r.Count)
	if err != nil {
		return nil, unexpected(NCBIHost, err)
	}
	out := &Results{Total: total, ExecutedQuery: r.Translation, Hits: []Hit{}}
	if ignored := append(r.Errors.Phrases, r.Errors.Fields...); len(ignored) > 0 {
		out.Note = "PubMed found nothing for these parts and ignored them: " + short(strings.Join(ignored, "; "), 300)
	}
	if len(r.IDs) == 0 {
		return out, nil
	}
	if out.Hits, err = p.summaries(ctx, r.IDs); err != nil {
		return nil, err
	}
	return out, nil
}

// byDOI returns the PMID, or nothing if there is no unique match.
func (p *PubMed) byDOI(ctx context.Context, doi string) (string, error) {
	body, err := p.get(ctx, "esearch", url.Values{"term": {`"` + doi + `"[aid]`}, "retmode": {"json"}})
	if err != nil {
		return "", err
	}
	var search struct {
		Result struct {
			IDs []string `json:"idlist"`
		} `json:"esearchresult"`
	}
	if err := json.Unmarshal(body, &search); err != nil {
		return "", unexpected(NCBIHost, err)
	}
	if len(search.Result.IDs) != 1 {
		return "", nil
	}
	return search.Result.IDs[0], nil
}

func (p *PubMed) summaries(ctx context.Context, ids []string) ([]Hit, error) {
	body, err := p.get(ctx, "esummary", url.Values{"id": {strings.Join(ids, ",")}, "retmode": {"json"}})
	if err != nil {
		return nil, err
	}
	var answer struct {
		Result map[string]json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, unexpected(NCBIHost, err)
	}
	hits := []Hit{}
	for _, id := range ids {
		var s struct {
			Error   string `json:"error"`
			Title   string `json:"title"`
			Book    string `json:"booktitle"`
			Source  string `json:"source"`
			Date    string `json:"sortpubdate"`
			Authors []struct {
				Name string `json:"name"`
			} `json:"authors"`
			PubTypes   []string `json:"pubtype"`
			ArticleIDs []struct {
				Type  string `json:"idtype"`
				Value string `json:"value"`
			} `json:"articleids"`
			References []struct {
				Type string `json:"reftype"`
			} `json:"references"`
		}
		if json.Unmarshal(answer.Result[id], &s) != nil || s.Error != "" {
			continue
		}
		h := Hit{
			PMID: id, Title: plain(s.Title), Journal: s.Source, PubTypes: s.PubTypes,
			OpenURL: pubmedURL(id), ContentLevel: LevelHit,
		}
		if h.Title == "" {
			h.Title = plain(s.Book)
		}
		if len(s.Authors) > 0 {
			h.FirstAuthor = s.Authors[0].Name
		}
		h.Year, _ = strconv.Atoi(s.Date[:min(4, len(s.Date))])
		for _, a := range s.ArticleIDs {
			switch a.Type {
			case "doi":
				h.DOI = a.Value
			case "pmc":
				h.PMCID = a.Value
			}
		}
		var refs []string
		for _, r := range s.References {
			refs = append(refs, strings.ReplaceAll(r.Type, " ", ""))
		}
		h.Flags = flags(s.PubTypes, refs)
		hits = append(hits, h)
	}
	return hits, nil
}

// flags warns about publications that need care. refs are the types of linked
// notices without spaces.
func flags(types, refs []string) []string {
	var out []string
	has := func(list []string, name string) bool {
		return slices.ContainsFunc(list, func(s string) bool { return strings.EqualFold(s, name) })
	}
	if has(types, "Retracted Publication") || has(refs, "RetractionIn") {
		out = append(out, "retracted")
	}
	if has(types, "Retraction of Publication") || has(types, "Retraction Notice") {
		out = append(out, "retraction_notice")
	}
	if has(refs, "ExpressionOfConcernIn") {
		out = append(out, "expression_of_concern")
	}
	if has(refs, "ErratumIn") {
		out = append(out, "corrected")
	}
	if has(types, "Preprint") {
		out = append(out, "preprint")
	}
	return out
}

var (
	tag        = regexp.MustCompile(`</?[a-zA-Z][^<>]*>`)
	pubmedPath = regexp.MustCompile(`^(?:/pubmed)?/([1-9][0-9]{0,8})/?$`)
)

// plain removes markup from a title.
func plain(s string) string {
	return strings.Join(strings.Fields(tag.ReplaceAllString(strings.ReplaceAll(s, "<sup>", "^"), "")), " ")
}

func short(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + " [...]"
	}
	return s
}

func pubmedURL(id string) string { return "https://pubmed.ncbi.nlm.nih.gov/" + id + "/" }

// Match implements engine.Opener.
func (*PubMed) Match(u *url.URL) (string, bool) {
	m := pubmedPath.FindStringSubmatch(u.Path)
	if m == nil {
		return "", false
	}
	switch old := strings.HasPrefix(u.Path, "/pubmed/"); u.Hostname() {
	case "pubmed.ncbi.nlm.nih.gov":
		return pubmedURL(m[1]), !old
	case "www.ncbi.nlm.nih.gov", "ncbi.nlm.nih.gov":
		return pubmedURL(m[1]), old
	}
	return "", false
}

// Open implements engine.Opener.
func (p *PubMed) Open(ctx context.Context, address string) (*engine.Document, error) {
	id := strings.Trim(strings.TrimPrefix(address, "https://pubmed.ncbi.nlm.nih.gov/"), "/")
	body, err := p.get(ctx, "efetch", url.Values{"id": {id}, "retmode": {"xml"}})
	if err != nil {
		return nil, err
	}
	var set articleSet
	if err := xml.Unmarshal(body, &set); err != nil {
		return nil, unexpected(NCBIHost, err)
	}
	var a article
	switch {
	case len(set.Articles) > 0:
		a = set.Articles[0]
	case len(set.Books) > 0:
		a = set.Books[0].article()
	default:
		return nil, notFound("PMID " + id)
	}
	text, ids := a.markdown(id)
	return &engine.Document{Body: []byte(text), Source: core.Source{
		Kind: core.KindArticle, Format: core.FormatMarkdown, Title: string(a.Title), IDs: ids,
	}}, nil
}
