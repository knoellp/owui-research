package api

import (
	"context"
	"strings"
	"testing"

	"github.com/knoellp/owui-research/internal/engine/places"
	"github.com/knoellp/owui-research/internal/fetch"
)

type fakeMaps struct{}

func (fakeMaps) Get(_ context.Context, u string) (*fetch.Response, error) {
	return &fetch.Response{FinalURL: u, Status: 200, Body: []byte(")]}'\n[[\"x\",[[]," +
		`[0,0,0,0,0,0,0,0,0,0,0,0,0,0,[0,0,0,0,[0,0,0,0,0,0,0,4.5,7],0,0,0,0,0,0,"Good Bread"]]]]]`)}, nil
}

func TestPlacesAreOptIn(t *testing.T) {
	tl, _ := newTools(t)
	if strings.Contains(string(tl.document()), "search_places") {
		t.Error("search_places is documented although it is disabled")
	}
	if _, ok := tl.tools()["search_places"]; ok {
		t.Error("search_places has a handler although it is disabled")
	}

	tl.Places = &places.Maps{Fetch: fakeMaps{}}
	checkOpenAPI(t, tl.document(), "/tools/", tl.tools())
	out := call(t, tl, "", "search_places", `{"query":"bakery","min_rating":"4.5","limit":"5"}`)
	if hits, ok := out["places"].([]any); !ok || len(hits) != 1 || hits[0].(map[string]any)["name"] != "Good Bread" {
		t.Errorf("%v", out)
	}
	for _, args := range []string{`{}`, `{"query":"x","min_rating":"good"}`, `{"query":"x","min_rating":"NaN"}`, `{"query":"` + strings.Repeat("x", 501) + `"}`} {
		if out := call(t, tl, "", "search_places", args); errorCode(out) != "invalid_argument" {
			t.Errorf("%.60s: %v", args, out)
		}
	}
}
