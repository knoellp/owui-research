package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine/science"
)

// list accepts an array of strings, and a single string with commas.
type list []string

func (l *list) UnmarshalJSON(b []byte) error {
	var values []string
	if json.Unmarshal(b, &values) != nil {
		var s string
		if json.Unmarshal(b, &s) != nil {
			return core.Invalid("a list must be an array of strings")
		}
		values = strings.Split(s, ",")
	}
	*l = nil
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			*l = append(*l, v)
		}
	}
	return nil
}

type scienceArgs struct {
	Query    string `json:"query"`
	Source   string `json:"source"`
	Types    list   `json:"types"`
	YearFrom number `json:"year_from"`
	YearTo   number `json:"year_to"`
	Sort     string `json:"sort"`
	Page     number `json:"page"`
}

func (t *Tools) searchScience(ctx context.Context, _ core.Principal, a scienceArgs) (*science.Results, error) {
	if len([]rune(a.Query)) > maxSearchChars {
		return nil, core.Invalid(fmt.Sprintf("query is longer than %d characters", maxSearchChars))
	}
	var names []string
	for _, s := range t.Science {
		if a.Source == "" || a.Source == s.Name() {
			r, err := s.Search(ctx, science.Query{
				Text: a.Query, Types: a.Types, YearFrom: int(a.YearFrom), YearTo: int(a.YearTo), Sort: a.Sort, Page: int(a.Page),
			})
			if err != nil {
				return nil, err
			}
			r.Hits = science.Dedupe(r.Hits)
			return r, nil
		}
		names = append(names, s.Name())
	}
	return nil, core.Invalid("source must be one of: " + strings.Join(names, ", "))
}
