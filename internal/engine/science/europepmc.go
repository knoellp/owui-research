package science

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"strconv"
	"strings"

	"github.com/knoellp/owui-research/internal/core"
)

const (
	europePMCHost    = "www.ebi.ac.uk"
	europePMCMaxHits = 1000 // on one page of the API
)

// EuropePMC searches Europe PMC, which adds preprints and full texts to
// PubMed.
type EuropePMC struct {
	Fetch    Fetcher
	PageSize int
}

// Name implements Searcher.
func (*EuropePMC) Name() string { return "europepmc" }

var europePMCTypes = map[string]string{
	RCT:              `PUB_TYPE:"randomized controlled trial"`,
	SystematicReview: `PUB_TYPE:"systematic review"`,
	MetaAnalysis:     `PUB_TYPE:"meta-analysis"`,
	Guideline:        `PUB_TYPE:"guideline" OR PUB_TYPE:"practice guideline"`,
	Review:           `PUB_TYPE:"review"`,
	ClinicalTrial:    `PUB_TYPE:"clinical trial"`,
}

// Search implements Searcher.
func (e *EuropePMC) Search(ctx context.Context, q Query) (*Results, error) {
	if err := q.Check(); err != nil {
		return nil, err
	}
	// The API pages with a cursor, so later pages repeat the earlier ones.
	size := q.Page * e.PageSize
	if size > europePMCMaxHits {
		return nil, core.Invalid(fmt.Sprintf("only the first %d hits of Europe PMC are available; narrow the search", europePMCMaxHits))
	}
	parts := []string{"(" + q.Text + ")"}
	if len(q.Types) > 0 {
		var types []string
		for _, t := range q.Types {
			types = append(types, europePMCTypes[t])
		}
		parts = append(parts, "("+strings.Join(types, " OR ")+")")
	}
	if q.YearFrom > 0 || q.YearTo > 0 {
		to := q.YearTo
		if to == 0 {
			to = 3000
		}
		parts = append(parts, fmt.Sprintf("PUB_YEAR:[%d TO %d]", max(q.YearFrom, 1000), to))
	}
	params := url.Values{"query": {strings.Join(parts, " AND ")}, "format": {"json"}, "resultType": {"lite"}, "pageSize": {strconv.Itoa(size)}}
	if q.Sort == SortDate {
		params.Set("sort", "P_PDATE_D desc")
	}
	resp, err := e.Fetch.Get(ctx, "https://"+europePMCHost+"/europepmc/webservices/rest/search?"+params.Encode())
	if err != nil {
		return nil, err
	}
	var r struct {
		Total   int `json:"hitCount"`
		Request struct {
			Query string `json:"queryString"`
		} `json:"request"`
		List struct {
			Result []struct {
				ID      string `json:"id"`
				Source  string `json:"source"`
				PMID    string `json:"pmid"`
				PMCID   string `json:"pmcid"`
				DOI     string `json:"doi"`
				Title   string `json:"title"`
				Authors string `json:"authorString"`
				Journal string `json:"journalTitle"`
				Year    string `json:"pubYear"`
				Types   string `json:"pubType"`
				Open    string `json:"isOpenAccess"`
				Cited   int    `json:"citedByCount"`
			} `json:"result"`
		} `json:"resultList"`
	}
	if err := json.Unmarshal(resp.Body, &r); err != nil {
		return nil, unexpected(europePMCHost, err)
	}
	out := &Results{Total: r.Total, ExecutedQuery: r.Request.Query, Hits: []Hit{}}
	list := r.List.Result
	for _, i := range list[min(size-e.PageSize, len(list)):] {
		h := Hit{
			PMID: i.PMID, PMCID: i.PMCID, DOI: i.DOI, Title: plain(html.UnescapeString(i.Title)), Journal: i.Journal,
			OpenAccess: i.Open == "Y", CitedBy: i.Cited, ContentLevel: LevelHit,
		}
		h.FirstAuthor, _, _ = strings.Cut(strings.TrimSuffix(i.Authors, "."), ",")
		h.Year, _ = strconv.Atoi(i.Year)
		for _, t := range strings.Split(i.Types, ";") {
			if t = strings.TrimSpace(t); t != "" {
				h.PubTypes = append(h.PubTypes, t)
			}
		}
		h.Flags = flags(h.PubTypes, nil)
		if i.Source == "PPR" {
			h.Flags = appendNew(h.Flags, "preprint")
		}
		switch {
		case h.OpenAccess && h.PMCID != "":
			h.OpenURL = pmcURL(strings.TrimPrefix(h.PMCID, "PMC"))
		case h.PMID != "":
			h.OpenURL = pubmedURL(h.PMID)
		case h.PMCID != "":
			h.OpenURL = pmcURL(strings.TrimPrefix(h.PMCID, "PMC"))
		case h.DOI != "":
			h.OpenURL = doiURL(h.DOI)
		default:
			h.OpenURL = "https://europepmc.org/article/" + url.PathEscape(i.Source) + "/" + url.PathEscape(i.ID)
		}
		out.Hits = append(out.Hits, h)
	}
	return out, nil
}
