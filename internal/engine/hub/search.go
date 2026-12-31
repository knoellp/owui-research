package hub

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/knoellp/owui-research/internal/core"
)

// Kinds of search results.
const (
	KindRepositories = "repositories"
	KindCode         = "code"
	KindIssues       = "issues"
	KindModels       = "models"
	KindDatasets     = "datasets"
	KindSpaces       = "spaces"
	KindImages       = "images"
)

// Orders of search results.
const (
	SortRelevance  = "relevance"
	SortPopularity = "popularity"
	SortUpdated    = "updated"
)

const (
	maxDescription = 300
	maxPage        = 50
)

// Query is a search on one host.
type Query struct {
	Text, Kind, Repo, Sort string

	Page int // from 1
}

// Hit is a search result.
type Hit struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Popularity  *int   `json:"popularity,omitempty"` // stars, or likes on Hugging Face
	Downloads   int    `json:"downloads,omitempty"`
	Updated     string `json:"updated,omitempty"`
	License     string `json:"license,omitempty"`
	State       string `json:"state,omitempty"`
	OpenURL     string `json:"open_url"`
}

// Results is a page of hits.
type Results struct {
	Total *int   `json:"total,omitempty"` // nil if the host does not tell
	Note  string `json:"note,omitempty"`
	Hits  []Hit  `json:"hits"`
}

// Searcher searches one host.
type Searcher interface {
	Name() string
	Kinds() []string // the first one is the default
	Search(ctx context.Context, q Query) (*Results, error)
}

var repoName = regexp.MustCompile(`^[\w.-]+(/[\w.-]+)+$`)

// Search checks the arguments and asks the host. The first searcher is the
// default.
func Search(ctx context.Context, searchers []Searcher, host string, q Query) (*Results, error) {
	var names []string
	for _, s := range searchers {
		if host != "" && host != s.Name() {
			names = append(names, s.Name())
			continue
		}
		if q.Kind == "" {
			q.Kind = s.Kinds()[0]
		}
		if !slices.Contains(s.Kinds(), q.Kind) {
			return nil, core.Invalid(fmt.Sprintf("kind for %s must be one of: %s", s.Name(), strings.Join(s.Kinds(), ", ")))
		}
		switch q.Sort {
		case "":
			q.Sort = SortRelevance
		case SortRelevance, SortPopularity, SortUpdated:
		default:
			return nil, core.Invalid("sort must be one of: relevance, popularity, updated")
		}
		if q.Text = strings.TrimSpace(q.Text); q.Text == "" {
			return nil, core.Invalid("query is required")
		}
		if q.Repo = strings.Trim(q.Repo, "/ "); q.Repo != "" && !repoName.MatchString(q.Repo) {
			return nil, core.Invalid("repo must have the form owner/name")
		}
		if q.Page = max(q.Page, 1); q.Page > maxPage {
			return nil, core.Invalid(fmt.Sprintf("page must be at most %d; refine the query instead", maxPage))
		}
		r, err := s.Search(ctx, q)
		if err != nil {
			return nil, err
		}
		if r.Hits == nil {
			r.Hits = []Hit{}
		}
		for i := range r.Hits {
			r.Hits[i].Description = short(oneLine(r.Hits[i].Description), maxDescription)
		}
		return r, nil
	}
	return nil, core.Invalid("host must be one of: " + strings.Join(names, ", "))
}

// noCodeSearch explains how to search code on a host without a public API
// for it.
func noCodeSearch(why, root string) error {
	return &core.Error{Code: core.CodeAccessRestricted, Message: why +
		"; to search one repository, open " + root + "/owner/name with fetch_url and use find_in_source on it"}
}
