package api

import (
	"context"
	_ "embed" // for the description of search_places
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine/places"
)

// placesAPI is the part of the OpenAPI document that is only published when
// the search in Google Maps is enabled.
//
//go:embed openapi_places.json
var placesAPI []byte

// decimal accepts what models send for a number: 4, 4.5, "4.5", "" and null.
type decimal float64

func (d *decimal) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(strings.Trim(string(b), `"`))
	if s == "" || s == "null" {
		*d = 0
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f != f {
		return core.Invalid("expected a number, got " + clipArg(s))
	}
	*d = decimal(f)
	return nil
}

type placesArgs struct {
	Query     string  `json:"query"`
	Language  string  `json:"language"`
	MinRating decimal `json:"min_rating"`
	Limit     number  `json:"limit"`
}

func (t *Tools) searchPlaces(ctx context.Context, _ core.Principal, a placesArgs) (*places.Results, error) {
	if len([]rune(a.Query)) > maxQueryChars {
		return nil, core.Invalid(fmt.Sprintf("query is longer than %d characters", maxQueryChars))
	}
	return t.Places.Search(ctx, places.Query{Text: a.Query, Language: a.Language, MinRating: float64(a.MinRating), Limit: int(a.Limit)})
}

// document returns the OpenAPI document of the enabled tools.
func (t *Tools) document() []byte {
	if t.Places == nil {
		return openAPI
	}
	var doc, extra map[string]any
	if err := json.Unmarshal(openAPI, &doc); err != nil {
		panic(err) // embedded and covered by tests
	}
	if err := json.Unmarshal(placesAPI, &extra); err != nil {
		panic(err)
	}
	paths := doc["paths"].(map[string]any)
	for path, operation := range extra {
		paths[path] = operation
	}
	b, err := json.Marshal(doc)
	if err != nil {
		panic(err)
	}
	return b
}
