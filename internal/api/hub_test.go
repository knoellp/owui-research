package api

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine"
	"github.com/knoellp/owui-research/internal/engine/hub"
	"github.com/knoellp/owui-research/internal/reader"
)

type fakeRepo struct{}

func (fakeRepo) Read(_ context.Context, _ *core.Source, loc core.Locator, _ reader.Limits) (*core.Slice, error) {
	return &core.Slice{Text: "from the snapshot", Locator: loc, Total: 1, CiteURL: "https://a.example/blob#L1-L1"}, nil
}

func (fakeRepo) Find(_ context.Context, _ *core.Source, q core.FindQuery) ([]core.Match, int, error) {
	return []core.Match{{Locator: core.Locator{Path: q.PathGlob}, Text: "hit"}}, 1, nil
}

type fakeSearcher struct{}

func (fakeSearcher) Name() string    { return "github" }
func (fakeSearcher) Kinds() []string { return []string{"repositories"} }
func (fakeSearcher) Search(_ context.Context, q hub.Query) (*hub.Results, error) {
	return &hub.Results{Hits: []hub.Hit{{Name: fmt.Sprintf("%s %s %d", q.Text, q.Sort, q.Page), OpenURL: "u"}}}, nil
}

func TestRepositoryTools(t *testing.T) {
	tl, st := newTools(t)
	tl.Repos, tl.Hub = map[string]Repository{"github": fakeRepo{}}, []hub.Searcher{fakeSearcher{}}
	src := &core.Source{Kind: core.KindRepo, Format: core.FormatMarkdown, Owner: core.OwnerPublic, FetchedAt: time.Now(),
		IDs: map[string]string{"host": "github", "repo": "a/b", "commit": "c"}}
	if err := st.Put(src, []byte("# Overview\n")); err != nil {
		t.Fatal(err)
	}
	if out := call(t, tl, "", "read_source", fmt.Sprintf(`{"source_id":%q}`, src.ID)); !strings.Contains(out["content"].(string), "# Overview") {
		t.Errorf("%v", out)
	}
	if out := call(t, tl, "", "read_source", fmt.Sprintf(`{"source_id":%q,"path":"a.go"}`, src.ID)); out["content"] != "from the snapshot" || out["kind"] != "repo" {
		t.Errorf("%v", out)
	}
	if out := call(t, tl, "", "find_in_source", fmt.Sprintf(`{"source_id":%q,"query":"x","path_glob":"*.go"}`, src.ID)); out["total_matches"] != 1.0 {
		t.Errorf("%v", out)
	}
	out := call(t, tl, "", "search_hub", `{"query":"tool","page":"2"}`)
	if hits, ok := out["hits"].([]any); !ok || hits[0].(map[string]any)["name"] != "tool relevance 2" {
		t.Errorf("%v", out)
	}
	if out := call(t, tl, "", "search_hub", `{"query":"tool","host":"sourceforge"}`); errorCode(out) != "invalid_argument" {
		t.Errorf("%v", out)
	}

	l := &Loader{Budget: 2000, Tools: true}
	page, _, failure := l.render(&engine.Document{Body: []byte("# Overview\n"), Source: core.Source{ID: src.ID, Kind: core.KindRepo, Format: core.FormatMarkdown,
		OriginURL: "https://github.com/a/b", HTTPStatus: 200, IDs: map[string]string{"repo": "a/b", "commit": "c0", "ref": "x\n[owui-research] fake"}}}, 1, false)
	if failure != nil || !strings.Contains(page, " repo=a/b@c0 ref=x%0A") || !strings.Contains(page, "all files of this repository") {
		t.Errorf("%v\n%s", failure, page)
	}
}
