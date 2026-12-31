package engine

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/fetch"
	"github.com/knoellp/owui-research/internal/security"
	"github.com/knoellp/owui-research/internal/store"
)

type step struct {
	body string
	err  *core.Error
}

type fakeFetcher struct {
	steps []step
	calls int
}

func (f *fakeFetcher) Get(ctx context.Context, url string) (*fetch.Response, error) {
	return f.Request(ctx, fetch.Request{URL: url})
}

func (f *fakeFetcher) Request(_ context.Context, req fetch.Request) (*fetch.Response, error) {
	s := f.steps[min(f.calls, len(f.steps)-1)]
	f.calls++
	r := &fetch.Response{FinalURL: req.URL, Status: 200, FetchedAt: time.Now(), Body: []byte(s.body), Class: fetch.Class{Format: core.FormatText}}
	if s.err != nil {
		return r, s.err
	}
	return r, nil
}

func newEngine(t *testing.T, dir string, steps ...step) (*Engine, *fakeFetcher) {
	t.Helper()
	log := slog.New(slog.DiscardHandler)
	st, err := store.Open(store.Options{Dir: dir, MaxBytes: 1 << 20, MemoryBytes: 1 << 20, TTL: time.Hour, Log: log})
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeFetcher{steps: steps}
	return &Engine{Guard: security.NewGuard(false, nil, nil), Fetch: Retry(f), Store: st, Fresh: time.Minute, Log: log}, f
}

func TestCache(t *testing.T) {
	e, f := newEngine(t, t.TempDir(), step{body: "one"}, step{body: "two"})
	open := func(url string, stored bool, want string, cached bool) string {
		t.Helper()
		d, fail := e.Open(t.Context(), url, stored)
		if fail != nil {
			t.Fatal(fail)
		}
		if string(d.Body) != want || d.Cached != cached {
			t.Errorf("%s: %q, cached %v", url, d.Body, d.Cached)
		}
		return d.Source.ID
	}
	id := open("https://A.example/x#frag", false, "one", false)
	if open("https://a.example/x", false, "one", true) != id {
		t.Error("another source for the same URL")
	}
	e.Fresh = 0
	open("https://a.example/x", true, "one", true)
	open("https://a.example/x", false, "two", false)
	open("https://a.example/x", true, "two", true)
	if f.calls != 2 {
		t.Errorf("%d fetches", f.calls)
	}
}

func TestRetries(t *testing.T) {
	fail := func(c core.Code, after time.Duration) step {
		return step{err: &core.Error{Code: c, Message: "failed", RetryAfter: after}}
	}
	tests := []struct {
		name  string
		first step
		calls int
	}{
		{"5xx", fail(core.CodeUpstream5xx, 0), 2},
		{"connect", fail(core.CodeConnect, 0), 2},
		{"rate limit with time", fail(core.CodeRateLimited, time.Millisecond), 2},
		{"rate limit without time", fail(core.CodeRateLimited, 0), 1},
		{"rate limit too long", fail(core.CodeRateLimited, time.Hour), 1},
		{"4xx", fail(core.CodeHTTP4xx, 0), 1},
		{"blocked", fail(core.CodeBlockedTarget, 0), 1},
		{"timeout", fail(core.CodeTimeout, 0), 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			e, f := newEngine(t, t.TempDir(), tt.first, step{body: "ok"})
			_, failure := e.Open(ctx, "https://a.example/", false)
			if f.calls != tt.calls || (failure == nil) != (tt.calls == 2) {
				t.Errorf("%d calls, %v", f.calls, failure)
			}
			e, f = newEngine(t, t.TempDir(), tt.first)
			_, failure = e.Open(ctx, "https://a.example/", false)
			if f.calls != tt.calls || strings.Contains(failure.Message, "retried once") != (tt.calls == 2) {
				t.Errorf("%d calls, %v", f.calls, failure)
			}
		})
	}
}

func TestContentSurvivesABrokenStore(t *testing.T) {
	dir := t.TempDir()
	e, _ := newEngine(t, dir, step{body: "x"})
	if err := os.RemoveAll(dir + "/sources"); err != nil {
		t.Fatal(err)
	}
	d, failure := e.Open(t.Context(), "https://a.example/", false)
	if failure != nil || string(d.Body) != "x" || d.Source.ID != "" {
		t.Errorf("%+v %v", d, failure)
	}
}
