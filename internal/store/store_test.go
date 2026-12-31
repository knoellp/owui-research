package store

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/knoellp/owui-research/internal/core"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func open(t *testing.T, dir string, c *clock, change func(*Options)) *Store {
	t.Helper()
	o := Options{
		Dir: dir, MaxBytes: 1 << 20, MemoryBytes: 1 << 20, TTL: time.Hour, TTLPinned: 3 * time.Hour,
		Log: slog.New(slog.DiscardHandler), Now: c.now,
	}
	if change != nil {
		change(&o)
	}
	s, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func put(t *testing.T, s *Store, src core.Source, body string) *core.Source {
	t.Helper()
	if src.Owner == "" {
		src.Owner = core.OwnerPublic
	}
	src.FetchedAt = s.o.Now()
	if err := s.Put(&src, []byte(body)); err != nil {
		t.Fatal(err)
	}
	return &src
}

func mustBody(t *testing.T, s *Store, src *core.Source, want string) {
	t.Helper()
	b, err := s.Body(src)
	if err != nil || string(b) != want {
		t.Fatalf("body %q, %v", b, err)
	}
}

func TestSurvivesRestart(t *testing.T) {
	c, dir := &clock{time.Now()}, t.TempDir()
	s := open(t, dir, c, nil)
	old := put(t, s, core.Source{OriginURL: "https://a.test/"}, "old")
	c.t = c.t.Add(time.Second)
	latest := put(t, s, core.Source{OriginURL: "https://a.test/", Title: "T"}, "new")

	s = open(t, dir, c, nil)
	got, err := s.ByURL("https://a.test/")
	if err != nil || got.ID != latest.ID || got.Title != "T" {
		t.Fatalf("%+v %v", got, err)
	}
	mustBody(t, s, got, "new")
	mustBody(t, s, old, "old")
	if n, size := s.Stats(); n != 2 || size == 0 {
		t.Errorf("%d sources, %d bytes", n, size)
	}
}

func TestExpiry(t *testing.T) {
	c, dir := &clock{time.Now()}, t.TempDir()
	s := open(t, dir, c, nil)
	a := put(t, s, core.Source{OriginURL: "a"}, "a")
	b := put(t, s, core.Source{OriginURL: "b"}, "b")
	p := put(t, s, core.Source{OriginURL: "p", Pinned: true}, "p")

	c.t = c.t.Add(50 * time.Minute)
	if _, err := s.Get(a.ID, ""); err != nil { // the access renews it
		t.Fatal(err)
	}
	c.t = c.t.Add(50 * time.Minute)
	if _, err := s.Get(b.ID, ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("b: %v", err)
	}
	s = open(t, dir, c, nil) // the renewal is on disk
	if _, err := s.Get(a.ID, ""); err != nil {
		t.Errorf("a: %v", err)
	}
	if _, err := s.Get(p.ID, ""); err != nil {
		t.Errorf("p: %v", err)
	}
	c.t = c.t.Add(4 * time.Hour)
	s.Sweep()
	if n, size := s.Stats(); n != 0 || size != 0 {
		t.Errorf("%d sources, %d bytes left", n, size)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "sources", "*", "*")); len(left) != 0 {
		t.Errorf("files left: %v", left)
	}
}

func TestOwners(t *testing.T) {
	c := &clock{time.Now()}
	s := open(t, t.TempDir(), c, nil)
	src := put(t, s, core.Source{OriginURL: "x", Owner: "user-1"}, "secret")
	for owner, ok := range map[string]bool{"user-1": true, "user-2": false, "": false, core.OwnerPublic: false} {
		if _, err := s.Get(src.ID, owner); (err == nil) != ok {
			t.Errorf("owner %q: %v", owner, err)
		}
	}
	if _, err := s.ByURL("x"); err == nil {
		t.Error("a private source is found by its URL")
	}
}

func TestEvictionBySize(t *testing.T) {
	c := &clock{time.Now()}
	s := open(t, t.TempDir(), c, func(o *Options) { o.MaxBytes = 1500 })
	var all []*core.Source
	for i := range 10 {
		c.t = c.t.Add(time.Second)
		all = append(all, put(t, s, core.Source{OriginURL: fmt.Sprint(i)}, fmt.Sprint(i)))
		if i > 0 {
			if _, err := s.Get(all[0].ID, ""); err != nil {
				t.Fatalf("the most used source was evicted at %d", i)
			}
		}
	}
	if _, size := s.Stats(); size > 1500 {
		t.Errorf("%d bytes", size)
	}
	if _, err := s.Get(all[1].ID, ""); err == nil {
		t.Error("the least used source is still there")
	}
	if err := s.Put(&core.Source{Owner: core.OwnerPublic, Title: string(bytes.Repeat([]byte("x"), 4000))}, nil); err == nil {
		t.Error("a source larger than the store was accepted")
	}
}

func TestDamagedFiles(t *testing.T) {
	c, dir := &clock{time.Now()}, t.TempDir()
	s := open(t, dir, c, func(o *Options) { o.MemoryBytes = 0 })
	a := put(t, s, core.Source{OriginURL: "a"}, "content a")
	b := put(t, s, core.Source{OriginURL: "b"}, "content b")
	good := put(t, s, core.Source{OriginURL: "c"}, "content c")
	for _, p := range []string{filepath.Join(s.path(a.ID), bodyFile), filepath.Join(s.path(b.ID), metaFile)} {
		if err := os.WriteFile(p, []byte("garbage"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "sources", "tmp-1", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Body(a); !errors.Is(err, ErrNotFound) {
		t.Errorf("damaged body: %v", err)
	}
	s = open(t, dir, c, nil)
	if left, _ := filepath.Glob(filepath.Join(dir, "sources", "tmp-*")); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
	if n, _ := s.Stats(); n != 1 {
		t.Errorf("%d sources", n)
	}
	mustBody(t, s, good, "content c")
	if _, err := s.Body(&core.Source{ID: "../../etc"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("invalid id: %v", err)
	}
}

func TestMemoryCache(t *testing.T) {
	c := &clock{time.Now()}
	s := open(t, t.TempDir(), c, func(o *Options) { o.MemoryBytes = 10 })
	a := put(t, s, core.Source{OriginURL: "a"}, "aaaaaa")
	put(t, s, core.Source{OriginURL: "b"}, "bbbbbb")
	put(t, s, core.Source{OriginURL: "c"}, "cccccccccccccccc")
	if s.mem.size != 6 || len(s.mem.m) != 1 {
		t.Errorf("%d bytes, %d bodies", s.mem.size, len(s.mem.m))
	}
	mustBody(t, s, a, "aaaaaa")
}

func TestConcurrentUse(t *testing.T) {
	c := &clock{time.Now()}
	s := open(t, t.TempDir(), c, func(o *Options) { o.MaxBytes = 5000; o.MemoryBytes = 20 })
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for j := range 20 {
				src := &core.Source{OriginURL: fmt.Sprint(j % 3), Owner: core.OwnerPublic, FetchedAt: c.now()}
				body := fmt.Sprintf("%d-%d", i, j)
				if err := s.Put(src, []byte(body)); err != nil {
					t.Error(err)
				}
				if b, err := s.Body(src); err == nil && string(b) != body {
					t.Errorf("got %q", b)
				}
				_, _ = s.ByURL(fmt.Sprint(j % 3))
				s.Sweep()
			}
		})
	}
	wg.Wait()
}
