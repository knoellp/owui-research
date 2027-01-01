//go:build live

package main

import (
	"os"
	"testing"
)

// TestLivePlaces sends one search, and only if the operator has enabled it.
func TestLivePlaces(t *testing.T) {
	if os.Getenv("RESEARCH_GOOGLE_MAPS_PRIVATE_USE") != "true" {
		t.Skip("RESEARCH_GOOGLE_MAPS_PRIVATE_USE is not set")
	}
	var r struct {
		Places []struct {
			Name, Address, Website string
			Rating                 float64
			Hours                  []string
		}
		Error any
	}
	startLive(t).post(t, "/tools/search_places", map[string]any{"query": "Apotheke in Münster", "language": "de", "min_rating": 4}, &r)
	if r.Error != nil || len(r.Places) < 3 {
		t.Fatalf("%+v", r)
	}
	for _, p := range r.Places {
		if p.Name == "" || p.Address == "" || p.Rating < 4 {
			t.Errorf("%+v", p)
		}
	}
	t.Logf("%+v", r.Places[0])
	first := r.Places[0]
	r.Places = nil
	startLive(t).post(t, "/tools/search_places", map[string]any{"query": first.Name + ", " + first.Address, "language": "de"}, &r)
	if r.Error != nil || len(r.Places) == 0 || len(r.Places[0].Hours) == 0 {
		t.Errorf("search for one place: %+v", r)
	}
	t.Logf("%d: %+v", len(r.Places), r.Places)
}
