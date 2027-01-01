package places

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/fetch"
)

type fake struct {
	body, final string
	err         error
	urls        []string
}

func (f *fake) Get(_ context.Context, u string) (*fetch.Response, error) {
	f.urls = append(f.urls, u)
	if f.err != nil {
		return nil, f.err
	}
	final := f.final
	if final == "" {
		final = u
	}
	return &fetch.Response{FinalURL: final, Status: 200, Body: []byte(f.body)}, nil
}

type values map[int]any

// array puts values at their positions and null everywhere else.
func array(v values) []any {
	n := 0
	for i := range v {
		n = max(n, i+1)
	}
	out := make([]any, n)
	for i, e := range v {
		out[i] = e
	}
	return out
}

// answer has the structure of a real answer with invented places.
func answer(t *testing.T, places ...[]any) string {
	t.Helper()
	items := []any{[]any{"about the search"}}
	for _, p := range places {
		items = append(items, array(values{14: p}))
	}
	b, err := json.Marshal([]any{[]any{"bakery", items}})
	if err != nil {
		t.Fatal(err)
	}
	return ")]}'\n" + string(b)
}

func bakery(name string, rating float64) []any {
	return array(values{
		2:  []any{"Example Street 1", "12345 Example Town"},
		4:  array(values{7: rating, 8: 213}),
		7:  []any{"/url?q=https://bakery.example/%3Fa%3Db&opi=1&sa=U"},
		11: name, 13: []any{"Bakery", "Café"}, 78: "ChIJexample",
		178: []any{[]any{"030 123456"}},
		203: []any{
			[]any{
				[]any{"Friday", 5, []any{2027, 1, 1}, []any{[]any{"Closed"}}, 1, 2, []any{"Holiday hours", "New Year", 1}},
				[]any{"Saturday", 6, []any{2027, 1, 2}, []any{[]any{"07:00–12:00"}, []any{"14:00–18:00"}}},
				[]any{"Wednesday", 3, []any{2027, 1, 6}, []any{[]any{"07:00–12:00"}}, 0, 1, []any{"Hours may not apply", "Epiphany", 2}},
			},
			array(values{4: []any{"Open\u00a0· Closes 18:00"}}),
		},
	})
}

func TestSearch(t *testing.T) {
	f := &fake{body: answer(t, bakery("Good Bread", 4.6), bakery("Old Bread", 3.1), array(values{11: "Gone", 23: 1, 88: []any{"GESCHLOSSEN"}}))}
	m := &Maps{Fetch: f}
	r, err := m.Search(t.Context(), Query{Text: " bakery in Example Town ", Language: "de"})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(f.urls[0])
	if err != nil || u.Host != Host || u.Query().Get("q") != "bakery in Example Town" || u.Query().Get("hl") != "de" {
		t.Errorf("request %v %v", u, err)
	}
	if len(r.Places) != 3 || r.Source != "Google Maps" || r.Note != "" {
		t.Fatalf("%+v", r)
	}
	p := r.Places[0]
	if p.Name != "Good Bread" || p.Rating != 4.6 || p.Reviews != 213 || p.Address != "Example Street 1, 12345 Example Town" ||
		p.Phone != "030 123456" || p.Website != "https://bakery.example/?a=b" || p.Status != "Open · Closes 18:00" ||
		!strings.Contains(p.MapsURL, "query_place_id=ChIJexample") || !slices.Equal(p.Categories, []string{"Bakery", "Café"}) ||
		!slices.Equal(p.Hours, []string{
			"Friday 2027-01-01 (New Year): Closed", "Saturday 2027-01-02: 07:00–12:00, 14:00–18:00",
			"Wednesday 2027-01-06 (Epiphany, hours may differ): 07:00–12:00",
		}) {
		t.Errorf("%+v", p)
	}
	if !strings.HasPrefix(r.Places[2].Status, "closed permanently") {
		t.Errorf("%+v", r.Places[2])
	}

	r, err = m.Search(t.Context(), Query{Text: "bakery", MinRating: 4})
	if err != nil || len(r.Places) != 1 {
		t.Errorf("min_rating: %+v %v", r, err)
	}
	r, err = m.Search(t.Context(), Query{Text: "bakery", MinRating: 5})
	if err != nil || len(r.Places) != 0 || !strings.Contains(r.Note, "none of the first 3") {
		t.Errorf("no match: %+v %v", r, err)
	}
	r, err = m.Search(t.Context(), Query{Text: "bakery", Limit: 1})
	if err != nil || len(r.Places) != 1 || !strings.Contains(r.Note, "2 more") {
		t.Errorf("limit: %+v %v", r, err)
	}
	f.body = answer(t)
	r, err = m.Search(t.Context(), Query{Text: "nothing"})
	if err != nil || r.Places == nil || len(r.Places) != 0 || !strings.Contains(r.Note, "nothing found") {
		t.Errorf("empty: %+v %v", r, err)
	}
}

// Other notes stand where the status is expected.
func TestNoStatus(t *testing.T) {
	f := &fake{body: answer(t,
		array(values{11: "Café", 88: []any{"Dogs allowed"}}),
		array(values{11: "Hotel", 203: []any{nil, array(values{4: []any{"111 €"}})}}))}
	r, err := (&Maps{Fetch: f}).Search(t.Context(), Query{Text: "x"})
	if err != nil || len(r.Places) != 2 || r.Places[0].Status != "" || r.Places[1].Status != "" {
		t.Errorf("%+v %v", r, err)
	}
}

// A search for a name has its only hit where a list has its header.
func TestSinglePlace(t *testing.T) {
	b, err := json.Marshal([]any{[]any{"good bread", []any{array(values{14: bakery("Good Bread", 4.6)})}}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := (&Maps{Fetch: &fake{body: ")]}'\n" + string(b)}}).Search(t.Context(), Query{Text: "Good Bread"})
	if err != nil || len(r.Places) != 1 || r.Places[0].Name != "Good Bread" {
		t.Errorf("%+v %v", r, err)
	}
}

func TestArguments(t *testing.T) {
	f := &fake{}
	m := &Maps{Fetch: f}
	for _, q := range []Query{{}, {Text: "x", Language: "de&q=y"}, {Text: "x", MinRating: 6}, {Text: "x", MinRating: -1}} {
		if _, err := m.Search(t.Context(), q); core.AsError(err).Code != core.CodeInvalidArgument {
			t.Errorf("%+v: %v", q, err)
		}
	}
	if len(f.urls) != 0 {
		t.Error("invalid arguments must not cause a request")
	}
}

func TestUnknownFormat(t *testing.T) {
	for _, body := range []string{"", "<html>", ")]}'\n", ")]}'\n{}", ")]}'\n[]", ")]}'\n" + `[["x",[[],[1],[2]]]]`, answer(t, array(values{11: 5}))} {
		_, err := (&Maps{Fetch: &fake{body: body}}).Search(t.Context(), Query{Text: "x"})
		if err == nil || core.AsError(err).Code != core.CodeBackend {
			t.Errorf("%q: %v", body, err)
		}
	}
}

func TestPauseAfterRefusal(t *testing.T) {
	for name, f := range map[string]*fake{
		"429":     {err: &core.Error{Code: core.CodeRateLimited, HTTPStatus: 429}},
		"403":     {err: &core.Error{Code: core.CodeHTTP4xx, HTTPStatus: 403}},
		"captcha": {final: "https://www.google.com/sorry/index?continue=x"},
		"consent": {final: "https://consent.google.com/m?continue=x"},
	} {
		now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
		m := &Maps{Fetch: f, Now: func() time.Time { return now }}
		for range 3 {
			_, err := m.Search(t.Context(), Query{Text: "x"})
			if e := core.AsError(err); e == nil || e.Code != core.CodeRateLimited || e.RetryAfter != cooldown {
				t.Errorf("%s: %v", name, err)
			}
		}
		if len(f.urls) != 1 {
			t.Errorf("%s: %d requests during the pause", name, len(f.urls))
		}
		now = now.Add(cooldown + time.Second)
		f.err, f.final, f.body = nil, "", answer(t)
		if _, err := m.Search(t.Context(), Query{Text: "x"}); err != nil {
			t.Errorf("%s: after the pause: %v", name, err)
		}
	}
}

func TestDailyLimit(t *testing.T) {
	now := time.Date(2027, 1, 1, 22, 0, 0, 0, time.UTC)
	f := &fake{body: answer(t)}
	m := &Maps{Fetch: f, Now: func() time.Time { return now }}
	for range perDay {
		if _, err := m.Search(t.Context(), Query{Text: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	_, err := m.Search(t.Context(), Query{Text: "x"})
	if e := core.AsError(err); e == nil || e.Code != core.CodeRateLimited || e.RetryAfter != 2*time.Hour || len(f.urls) != perDay {
		t.Errorf("%v after %d requests", err, len(f.urls))
	}
	now = now.Add(3 * time.Hour)
	if _, err := m.Search(t.Context(), Query{Text: "x"}); err != nil {
		t.Errorf("next day: %v", err)
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(")]}'\n" + `[["x",[[],[0,0,0,0,0,0,0,0,0,0,0,0,0,0,[0,0,[1],0,[2],0,0,["/url?q=%zz"],0,0,0,"n"]]]]]`))
	f.Fuzz(func(t *testing.T, b []byte) {
		places, err := parse(b)
		if err != nil {
			return
		}
		for _, p := range places {
			if p.Name == "" {
				t.Error("a place without a name")
			}
		}
	})
}
