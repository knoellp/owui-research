package api

import (
	"context"
	"fmt"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine/hub"
)

type hubArgs struct {
	Query string `json:"query"`
	Host  string `json:"host"`
	Kind  string `json:"kind"`
	Repo  string `json:"repo"`
	Sort  string `json:"sort"`
	Page  number `json:"page"`
}

func (t *Tools) searchHub(ctx context.Context, _ core.Principal, a hubArgs) (*hub.Results, error) {
	if len([]rune(a.Query)) > maxQueryChars {
		return nil, core.Invalid(fmt.Sprintf("query is longer than %d characters", maxQueryChars))
	}
	return hub.Search(ctx, t.Hub, a.Host, hub.Query{Text: a.Query, Kind: a.Kind, Repo: a.Repo, Sort: a.Sort, Page: int(a.Page)})
}
