// Package science searches scholarly databases and opens articles.
package science

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/fetch"
)

// Fetcher retrieves a URL. Error results may come with a response.
type Fetcher interface {
	Get(ctx context.Context, url string) (*fetch.Response, error)
}

// Types of publications for a Query.
const (
	RCT              = "rct"
	SystematicReview = "systematic_review"
	MetaAnalysis     = "meta_analysis"
	Guideline        = "guideline"
	Review           = "review"
	ClinicalTrial    = "clinical_trial"
)

// Types lists the valid values of Query.Types.
var Types = []string{RCT, SystematicReview, MetaAnalysis, Guideline, Review, ClinicalTrial}

// Sort orders.
const (
	SortRelevance = "relevance"
	SortDate      = "date"
)

// Query is a search. Zero values mean no restriction.
type Query struct {
	Text             string
	Types            []string
	YearFrom, YearTo int
	Sort             string
	Page             int // from 1
}

// Check fills in defaults and rejects invalid values.
func (q *Query) Check() error {
	if q.Text = strings.TrimSpace(q.Text); q.Text == "" {
		return core.Invalid("query is required")
	}
	for _, t := range q.Types {
		if !slices.Contains(Types, t) {
			return core.Invalid("types must be of: " + strings.Join(Types, ", "))
		}
	}
	for _, y := range []int{q.YearFrom, q.YearTo} {
		if y != 0 && (y < 1000 || y > 2999) {
			return core.Invalid("years must have four digits")
		}
	}
	if q.YearFrom > 0 && q.YearTo > 0 && q.YearFrom > q.YearTo {
		return core.Invalid("year_from is later than year_to")
	}
	switch q.Sort {
	case "":
		q.Sort = SortRelevance
	case SortRelevance, SortDate:
	default:
		return core.Invalid("sort must be relevance or date")
	}
	if q.Page < 0 {
		return core.Invalid("page counts from 1")
	}
	q.Page = max(q.Page, 1)
	return nil
}

// Levels of content.
const (
	LevelHit      = "search_hit"
	LevelAbstract = "abstract"
	LevelFullText = "full_text"
)

// Hit is a search result. It never holds content.
type Hit struct {
	PMID         string   `json:"pmid,omitempty"`
	DOI          string   `json:"doi,omitempty"`
	PMCID        string   `json:"pmcid,omitempty"`
	Title        string   `json:"title"`
	FirstAuthor  string   `json:"first_author,omitempty"`
	Journal      string   `json:"journal,omitempty"`
	Year         int      `json:"year,omitempty"`
	PubTypes     []string `json:"pub_types,omitempty"`
	Flags        []string `json:"flags,omitempty"` // such as retracted
	CitedBy      int      `json:"cited_by,omitempty"`
	OpenAccess   bool     `json:"open_access,omitempty"`
	OpenURL      string   `json:"open_url"`
	ContentLevel string   `json:"content_level"`
}

// Results is a page of hits.
type Results struct {
	Total         int    `json:"total"`
	ExecutedQuery string `json:"executed_query"` // as the database understood it
	Note          string `json:"note,omitempty"`
	Hits          []Hit  `json:"hits"`
}

// Searcher searches one database.
type Searcher interface {
	Name() string
	Search(ctx context.Context, q Query) (*Results, error)
}

func unexpected(host string, err error) error {
	return &core.Error{Code: core.CodeUpstream5xx, Message: "unexpected answer from " + host, Err: err}
}

func notFound(what string) error {
	return &core.Error{Code: core.CodeNotFound, Message: fmt.Sprintf("%s does not exist", what)}
}
