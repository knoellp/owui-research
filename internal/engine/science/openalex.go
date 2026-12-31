package science

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/knoellp/owui-research/internal/core"
)

const (
	openAlexHost    = "api.openalex.org"
	openAlexMaxHits = 10000
)

// OpenAlex searches OpenAlex, which covers all disciplines and counts
// citations.
type OpenAlex struct {
	Fetch    Fetcher
	APIKey   string // required
	PageSize int
}

// Name implements Searcher.
func (*OpenAlex) Name() string { return "openalex" }

// Search implements Searcher.
func (o *OpenAlex) Search(ctx context.Context, q Query) (*Results, error) {
	if o.APIKey == "" {
		return nil, &core.Error{Code: core.CodeAccessRestricted, Message: "source openalex needs an API key, and none is configured; use pubmed, europepmc or crossref"}
	}
	if err := q.Check(); err != nil {
		return nil, err
	}
	var filter []string
	if len(q.Types) == 1 && q.Types[0] == Review {
		filter = append(filter, "type:review")
	} else if err := noTypes(q, "openalex", " except review"); err != nil {
		return nil, err
	}
	if q.Page*o.PageSize > openAlexMaxHits {
		return nil, core.Invalid(fmt.Sprintf("OpenAlex returns only the first %d hits; narrow the search", openAlexMaxHits))
	}
	if q.YearFrom > 0 {
		filter = append(filter, fmt.Sprintf("from_publication_date:%d-01-01", q.YearFrom))
	}
	if q.YearTo > 0 {
		filter = append(filter, fmt.Sprintf("to_publication_date:%d-12-31", q.YearTo))
	}
	params := url.Values{
		"search": {q.Text}, "per-page": {strconv.Itoa(o.PageSize)}, "page": {strconv.Itoa(q.Page)}, "api_key": {o.APIKey},
		"select": {"id,doi,ids,display_name,publication_year,type,is_retracted,cited_by_count,open_access,primary_location,authorships"},
	}
	if len(filter) > 0 {
		params.Set("filter", strings.Join(filter, ","))
	}
	if q.Sort == SortDate {
		params.Set("sort", "publication_date:desc")
	}
	resp, err := o.Fetch.Get(ctx, "https://"+openAlexHost+"/works?"+params.Encode())
	if err != nil {
		return nil, err
	}
	var r struct {
		Meta struct {
			Count int `json:"count"`
		} `json:"meta"`
		Results []struct {
			ID  string `json:"id"`
			DOI string `json:"doi"`
			IDs struct {
				PMID  string `json:"pmid"`
				PMCID string `json:"pmcid"`
			} `json:"ids"`
			Title     string `json:"display_name"`
			Year      int    `json:"publication_year"`
			Type      string `json:"type"`
			Retracted bool   `json:"is_retracted"`
			Cited     int    `json:"cited_by_count"`
			Access    struct {
				Open bool `json:"is_oa"`
			} `json:"open_access"`
			Location struct {
				Page   string `json:"landing_page_url"`
				Source struct {
					Name string `json:"display_name"`
				} `json:"source"`
			} `json:"primary_location"`
			Authors []struct {
				Author struct {
					Name string `json:"display_name"`
				} `json:"author"`
			} `json:"authorships"`
		} `json:"results"`
	}
	if err := json.Unmarshal(resp.Body, &r); err != nil {
		return nil, unexpected(openAlexHost, err)
	}
	out := &Results{Total: r.Meta.Count, ExecutedQuery: q.Text, Hits: []Hit{}}
	for _, w := range r.Results {
		h := Hit{
			DOI: strings.TrimPrefix(w.DOI, "https://doi.org/"), PMID: lastSegment(w.IDs.PMID), PMCID: lastSegment(w.IDs.PMCID),
			Title: plain(w.Title), Journal: w.Location.Source.Name, Year: w.Year, PubTypes: []string{w.Type},
			CitedBy: w.Cited, OpenAccess: w.Access.Open, ContentLevel: LevelHit,
		}
		if h.PMCID != "" && !strings.HasPrefix(h.PMCID, "PMC") {
			h.PMCID = "PMC" + h.PMCID
		}
		if len(w.Authors) > 0 {
			h.FirstAuthor = w.Authors[0].Author.Name
		}
		if w.Retracted {
			h.Flags = append(h.Flags, "retracted")
		}
		if w.Type == "preprint" {
			h.Flags = append(h.Flags, "preprint")
		}
		switch {
		case h.DOI != "":
			h.OpenURL = doiURL(h.DOI)
		case h.PMID != "":
			h.OpenURL = pubmedURL(h.PMID)
		case w.Location.Page != "":
			h.OpenURL = w.Location.Page
		default:
			h.OpenURL = w.ID
		}
		out.Hits = append(out.Hits, h)
	}
	return out, nil
}

func lastSegment(s string) string { return s[strings.LastIndexByte(s, '/')+1:] }
