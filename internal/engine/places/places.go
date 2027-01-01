// Package places searches Google Maps. It is off by default and meant for
// private use only, see the README.
//
// It reads the undocumented answers that the website itself uses. The client
// says who it is and does nothing to get around limits: after a refusal it
// stops asking for a while.
package places

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/fetch"
)

// Limits of this client. Google documents none.
const (
	Host     = "maps.google.com"
	Rate     = 0.5 // requests per second
	perDay   = 200
	cooldown = time.Hour

	defaultLimit = 10
	maxLimit     = 20 // on one page of the answer
)

// request describes the page the website would show: 20 results from the
// first on, on a map of the world, so that only the query decides the place.
const request = "!4m12!1m3!1d20000000!2d0!3d0!2m3!1f0!2f0!3f0!3m2!1i600!2i800!4f15!7i20!8i0" +
	"!10b1!12m22!1m3!18b1!30b1!34e1!2m3!5m1!6e2!20e3!4b0!10b1!12b1!13b1!16b1!17m1!3e1!20m3!5e2!6b1!14b1!46m1!1b0" +
	"!96b1!19m4!2m3!1i360!2i120!4i8"

var language = regexp.MustCompile(`^[a-z]{2}(-[A-Za-z]{2,4})?$`)

// Fetcher fetches a URL. It must not repeat a failed request.
type Fetcher interface {
	Get(ctx context.Context, url string) (*fetch.Response, error)
}

// Maps searches Google Maps. Nothing is stored.
type Maps struct {
	Fetch Fetcher
	Now   func() time.Time // nil means time.Now

	mu     sync.Mutex
	day    string
	used   int
	paused time.Time
}

// Query is a search.
type Query struct {
	Text      string
	Language  string
	MinRating float64
	Limit     int
}

// Place is one result.
type Place struct {
	Name       string   `json:"name"`
	Categories []string `json:"categories,omitempty"`
	Rating     float64  `json:"rating,omitempty"`
	Reviews    int      `json:"reviews,omitempty"`
	Address    string   `json:"address,omitempty"`
	Phone      string   `json:"phone,omitempty"`
	Website    string   `json:"website,omitempty"`
	Status     string   `json:"status,omitempty"`
	Hours      []string `json:"hours,omitempty"`
	MapsURL    string   `json:"maps_url,omitempty"`
}

// Results is the answer to a search.
type Results struct {
	Source string  `json:"source"`
	Places []Place `json:"places"`
	Note   string  `json:"note,omitempty"`
}

// Search runs one request.
func (m *Maps) Search(ctx context.Context, q Query) (*Results, error) {
	q.Text = strings.TrimSpace(q.Text)
	switch {
	case q.Text == "":
		return nil, core.Invalid("query is required")
	case q.Language == "":
		q.Language = "en"
	case !language.MatchString(q.Language):
		return nil, core.Invalid("language must be a code such as en or de")
	}
	if q.MinRating < 0 || q.MinRating > 5 {
		return nil, core.Invalid("min_rating must be between 0 and 5")
	}
	if q.Limit <= 0 {
		q.Limit = defaultLimit
	}
	q.Limit = min(q.Limit, maxLimit)
	if err := m.take(); err != nil {
		return nil, err
	}
	params := url.Values{"tbm": {"map"}, "authuser": {"0"}, "hl": {q.Language}, "q": {q.Text}, "pb": {request}}
	resp, err := m.Fetch.Get(ctx, "https://"+Host+"/search?"+params.Encode())
	if err != nil {
		e := core.AsError(err)
		if e.Code == core.CodeRateLimited || e.HTTPStatus == 403 {
			return nil, m.pause()
		}
		return nil, e
	}
	if refused(resp.FinalURL) {
		return nil, m.pause()
	}
	all, err := parse(resp.Body)
	if err != nil {
		return nil, &core.Error{Code: core.CodeBackend, Err: err,
			Message: "Google Maps answered in an unknown format; search_places needs an update. Use another source."}
	}
	out := &Results{Source: "Google Maps", Places: []Place{}}
	matching := 0
	for _, p := range all {
		if p.Rating < q.MinRating {
			continue
		}
		if matching++; matching <= q.Limit {
			out.Places = append(out.Places, p)
		}
	}
	switch {
	case len(all) == 0:
		out.Note = "nothing found; name the kind of place and the town"
	case matching == 0:
		out.Note = fmt.Sprintf("none of the first %d places has this rating", len(all))
	case matching > q.Limit:
		out.Note = fmt.Sprintf("%d more places match; raise limit (at most %d) or name a district", matching-q.Limit, maxLimit)
	}
	return out, nil
}

// refused recognises the pages that ask for a captcha or for consent.
func refused(final string) bool {
	u, err := url.Parse(final)
	return err == nil && (strings.HasPrefix(u.Path, "/sorry") || strings.HasPrefix(u.Hostname(), "consent."))
}

func (m *Maps) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// take counts a request, unless the daily limit is used up or Google has
// refused an earlier one.
func (m *Maps) take() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now().UTC()
	if wait := m.paused.Sub(now); wait > 0 {
		return &core.Error{Code: core.CodeRateLimited, RetryAfter: wait.Round(time.Second),
			Message: "Google Maps refused an earlier request, so search_places pauses. Use another source."}
	}
	if day := now.Format(time.DateOnly); day != m.day {
		m.day, m.used = day, 0
	}
	if m.used >= perDay {
		return &core.Error{Code: core.CodeRateLimited, RetryAfter: now.Truncate(24 * time.Hour).Add(24 * time.Hour).Sub(now).Round(time.Second),
			Message: fmt.Sprintf("the daily limit of %d searches in Google Maps is used up. Use another source.", perDay)}
	}
	m.used++
	return nil
}

func (m *Maps) pause() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.paused = m.now().Add(cooldown)
	return &core.Error{Code: core.CodeRateLimited, RetryAfter: cooldown,
		Message: "Google Maps refused the request, so search_places pauses for an hour. Use another source."}
}

// parse reads the nested arrays of the answer. Their positions were compared
// with github.com/gosom/google-maps-scraper.
func parse(body []byte) ([]Place, error) {
	body, ok := bytes.CutPrefix(bytes.TrimSpace(body), []byte(")]}'"))
	if !ok {
		return nil, fmt.Errorf("missing prefix")
	}
	var data any
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}
	if _, ok := at[[]any](data, 0); !ok {
		return nil, fmt.Errorf("no result list")
	}
	items, _ := at[[]any](data, 0, 1)
	var out []Place
	// In a list the first entry describes the search. A search that matches
	// exactly one place has that place as its only entry.
	for _, item := range items {
		b, ok := at[[]any](item, 14)
		if !ok {
			continue
		}
		if p := place(b); p.Name != "" {
			out = append(out, p)
		}
	}
	if len(items) > 1 && len(out) == 0 {
		return nil, fmt.Errorf("%d entries without a name", len(items)-1)
	}
	return out, nil
}

func place(b any) Place {
	p := Place{}
	p.Name, _ = at[string](b, 11)
	p.Categories = texts(b, 13)
	p.Rating, _ = at[float64](b, 4, 7)
	reviews, _ := at[float64](b, 4, 8)
	p.Reviews = int(reviews)
	p.Address = strings.Join(texts(b, 2), ", ")
	p.Phone, _ = at[string](b, 178, 0, 0)
	site, _ := at[string](b, 7, 0)
	p.Website = website(site)
	days, _ := at[[]any](b, 203, 0)
	if closed, _ := at[float64](b, 23); closed == 1 {
		p.Status = "closed permanently or until further notice"
	} else if len(days) > 0 { // without hours this is something else, such as the price of a hotel
		p.Status, _ = at[string](b, 203, 1, 4, 0)
		p.Status = strings.ReplaceAll(p.Status, "\u00a0", " ")
	}
	for _, d := range days {
		name, _ := at[string](d, 0)
		slots, _ := at[[]any](d, 3)
		var times []string
		for _, s := range slots {
			if t, ok := at[string](s, 0); ok {
				times = append(times, t)
			}
		}
		if name != "" && len(times) > 0 {
			p.Hours = append(p.Hours, name+date(d)+": "+strings.Join(times, ", "))
		}
	}
	if id, _ := at[string](b, 78); id != "" {
		p.MapsURL = "https://www.google.com/maps/search/?" + url.Values{"api": {"1"}, "query": {p.Name}, "query_place_id": {id}}.Encode()
	}
	return p
}

// date returns the date of a day and its holiday. The hours are those of this
// date, so a holiday must not be mistaken for the regular closing day.
func date(day any) string {
	var s string
	y, _ := at[float64](day, 2, 0)
	m, _ := at[float64](day, 2, 1)
	d, ok := at[float64](day, 2, 2)
	if ok {
		s = fmt.Sprintf(" %04d-%02d-%02d", int(y), int(m), int(d))
	}
	if holiday, _ := at[string](day, 6, 1); holiday != "" {
		if kind, _ := at[float64](day, 6, 2); kind != 1 {
			holiday += ", hours may differ"
		}
		s += " (" + holiday + ")"
	}
	return s
}

// website unpacks the address from a link through google.com.
func website(s string) string {
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	if u.Host == "" && u.Path == "/url" {
		if u, err = url.Parse(u.Query().Get("q")); err != nil {
			return ""
		}
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return u.String()
}

// at follows positions through nested arrays.
func at[T any](v any, path ...int) (T, bool) {
	for _, i := range path {
		list, ok := v.([]any)
		if !ok || i >= len(list) {
			var zero T
			return zero, false
		}
		v = list[i]
	}
	t, ok := v.(T)
	return t, ok
}

func texts(v any, path ...int) []string {
	list, _ := at[[]any](v, path...)
	var out []string
	for _, e := range list {
		if s, ok := e.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}
