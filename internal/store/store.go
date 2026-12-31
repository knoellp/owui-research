// Package store keeps fetched sources on disk, with a memory cache for
// bodies. There is no database: the index is rebuilt from the files at start.
package store

import (
	"cmp"
	"container/list"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/knoellp/owui-research/internal/core"
)

const (
	metaFile = "meta.json"
	bodyFile = "body.zst"
	packFile = "pack"
	// touchInterval limits how often an access is written to disk.
	touchInterval = time.Minute
)

var validID = regexp.MustCompile(`^src_[a-z2-7]{26}$`)

// ErrNotFound means that the source does not exist, has expired, or belongs
// to somebody else.
var ErrNotFound = &core.Error{Code: core.CodeNotFound, Message: "unknown or expired source"}

// Options configures a Store.
type Options struct {
	Dir         string
	MaxBytes    int64 // on disk, compressed
	MemoryBytes int64
	TTL         time.Duration // after the last access
	TTLPinned   time.Duration
	Log         *slog.Logger
	Now         func() time.Time // for tests
}

type entry struct {
	src      core.Source
	size     int64
	accessed time.Time
	touched  time.Time // last access recorded on disk
}

// Store is safe for concurrent use.
type Store struct {
	o   Options
	enc *zstd.Encoder
	dec *zstd.Decoder

	mu    sync.Mutex
	order *list.List // *entry, most recently used first
	byID  map[string]*list.Element
	byURL map[string]string // latest public source of a URL
	size  int64
	mem   memory
}

// Open reads the index. Damaged entries are removed.
func Open(o Options) (*Store, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		return nil, err
	}
	dec, err := zstd.NewReader(nil, zstd.WithDecoderMaxMemory(4<<30))
	if err != nil {
		return nil, err
	}
	s := &Store{
		o: o, enc: enc, dec: dec, order: list.New(),
		byID: map[string]*list.Element{}, byURL: map[string]string{},
		mem: memory{max: o.MemoryBytes, order: list.New(), m: map[string]*list.Element{}},
	}
	return s, s.load()
}

func (s *Store) root() string { return filepath.Join(s.o.Dir, "sources") }

func (s *Store) path(id string) string {
	name := strings.TrimPrefix(id, "src_")
	return filepath.Join(s.root(), name[:2], id)
}

func (s *Store) load() error {
	if err := os.MkdirAll(s.root(), 0o700); err != nil {
		return err
	}
	if stale, err := filepath.Glob(filepath.Join(s.root(), "tmp-*")); err == nil {
		for _, dir := range stale {
			_ = os.RemoveAll(dir)
		}
	}
	dirs, err := filepath.Glob(filepath.Join(s.root(), "??", "src_*"))
	if err != nil {
		return err
	}
	var entries []*entry
	for _, dir := range dirs {
		e, err := readEntry(dir)
		if err != nil {
			s.o.Log.Warn("removing a damaged source", "dir", filepath.Base(dir), "error", err)
			_ = os.RemoveAll(dir)
			continue
		}
		entries = append(entries, e)
	}
	slices.SortFunc(entries, func(a, b *entry) int { return cmp.Compare(b.accessed.UnixNano(), a.accessed.UnixNano()) })
	for _, e := range entries {
		s.byID[e.src.ID] = s.order.PushBack(e)
		s.size += e.size
		s.indexURL(&e.src)
	}
	s.evict()
	s.Sweep()
	return nil
}

func readEntry(dir string) (*entry, error) {
	b, err := os.ReadFile(filepath.Join(dir, metaFile)) // #nosec G304 -- below the data directory
	if err != nil {
		return nil, err
	}
	e := &entry{}
	if err := json.Unmarshal(b, &e.src); err != nil {
		return nil, err
	}
	if e.src.ID != filepath.Base(dir) || !validID.MatchString(e.src.ID) {
		return nil, errors.New("the id does not match the directory")
	}
	meta, err := os.Stat(filepath.Join(dir, metaFile))
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(dir, bodyFile)); err != nil {
		if _, err := os.Stat(filepath.Join(dir, packFile)); err != nil {
			return nil, err
		}
	}
	e.accessed, e.touched = meta.ModTime(), meta.ModTime()
	e.size, err = dirSize(dir)
	return e, err
}

func dirSize(dir string) (int64, error) {
	var n int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err == nil {
			n += info.Size()
		}
		return err
	})
	return n, err
}

// indexURL remembers the newest public source per URL. The caller holds mu.
func (s *Store) indexURL(src *core.Source) {
	if src.Owner != core.OwnerPublic {
		return
	}
	if old, ok := s.byID[s.byURL[src.OriginURL]]; ok && old.Value.(*entry).src.FetchedAt.After(src.FetchedAt) {
		return
	}
	s.byURL[src.OriginURL] = src.ID
}

// Put stores a body and sets ID, SHA256 and SizeBytes of src.
func (s *Store) Put(src *core.Source, body []byte) error {
	sum := sha256.Sum256(body)
	src.SHA256 = hex.EncodeToString(sum[:])
	src.SizeBytes = int64(len(body))
	return s.write(src, body, bodyFile, func(w io.Writer) error {
		_, err := w.Write(s.enc.EncodeAll(body, nil))
		return err
	})
}

// PutPack stores content that is too large for memory as a file whose format
// only the caller knows. It sets the ID of src.
func (s *Store) PutPack(src *core.Source, write func(io.Writer) error) error {
	return s.write(src, nil, packFile, write)
}

// OpenPack opens the file of a source from PutPack.
func (s *Store) OpenPack(src *core.Source) (*os.File, error) {
	if !validID.MatchString(src.ID) {
		return nil, ErrNotFound
	}
	f, err := os.Open(filepath.Join(s.path(src.ID), packFile))
	if err != nil {
		return nil, ErrNotFound
	}
	return f, nil
}

func (s *Store) write(src *core.Source, body []byte, name string, content func(io.Writer) error) error {
	src.ID = "src_" + strings.ToLower(rand.Text()[:26])
	if err := s.writeFiles(src, body, name, content); err != nil {
		src.ID = ""
		return fmt.Errorf("store source: %w", err)
	}
	return nil
}

func (s *Store) writeFiles(src *core.Source, body []byte, name string, content func(io.Writer) error) error {
	meta, err := json.Marshal(src)
	if err != nil {
		return err
	}
	// Written elsewhere and renamed, so that a crash leaves no half entry.
	tmp, err := os.MkdirTemp(s.root(), "tmp-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	f, err := os.OpenFile(filepath.Join(tmp, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- own directory
	if err != nil {
		return err
	}
	if err := errors.Join(content(f), f.Close()); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, metaFile), meta, 0o600); err != nil {
		return err
	}
	size, err := dirSize(tmp)
	if err != nil {
		return err
	}
	if size > s.o.MaxBytes {
		return errors.New("larger than the whole store")
	}
	dir := s.path(src.ID)
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	if err := os.Rename(tmp, dir); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.o.Now()
	s.byID[src.ID] = s.order.PushFront(&entry{src: *src, size: size, accessed: now, touched: now})
	s.size += size
	s.indexURL(src)
	if body != nil {
		s.mem.put(src.ID, body)
	}
	s.evict()
	return nil
}

// evict removes the least recently used sources. The caller holds mu.
func (s *Store) evict() {
	for s.size > s.o.MaxBytes && s.order.Len() > 0 {
		s.remove(s.order.Back())
	}
}

func (s *Store) remove(el *list.Element) {
	e := el.Value.(*entry)
	s.order.Remove(el)
	delete(s.byID, e.src.ID)
	if s.byURL[e.src.OriginURL] == e.src.ID {
		delete(s.byURL, e.src.OriginURL)
	}
	s.mem.drop(e.src.ID)
	s.size -= e.size
	if err := os.RemoveAll(s.path(e.src.ID)); err != nil {
		s.o.Log.Warn("cannot remove a source", "id", e.src.ID, "error", err)
	}
}

func (s *Store) expired(e *entry) bool {
	ttl := s.o.TTL
	if e.src.Pinned {
		ttl = s.o.TTLPinned
	}
	return s.o.Now().Sub(e.accessed) > ttl
}

// Sweep removes expired sources.
func (s *Store) Sweep() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for el := s.order.Back(); el != nil; {
		prev := el.Prev()
		if s.expired(el.Value.(*entry)) {
			s.remove(el)
		}
		el = prev
	}
}

// Get returns a source that owner may read. An empty owner reads public
// sources only.
func (s *Store) Get(id, owner string) (*core.Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.get(id, owner)
}

func (s *Store) get(id, owner string) (*core.Source, error) {
	el, ok := s.byID[id]
	if !ok {
		return nil, ErrNotFound
	}
	e := el.Value.(*entry)
	if e.src.Owner != core.OwnerPublic && (owner == "" || e.src.Owner != owner) {
		return nil, ErrNotFound
	}
	if s.expired(e) {
		s.remove(el)
		return nil, ErrNotFound
	}
	e.accessed = s.o.Now()
	s.order.MoveToFront(el)
	if e.accessed.Sub(e.touched) > touchInterval {
		e.touched = e.accessed
		_ = os.Chtimes(filepath.Join(s.path(id), metaFile), e.accessed, e.accessed)
	}
	src := e.src
	return &src, nil
}

// ByURL returns the latest public source of a normalized URL.
func (s *Store) ByURL(url string) (*core.Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.get(s.byURL[url], "")
}

// Body returns the content of a source. It must not be modified.
func (s *Store) Body(src *core.Source) ([]byte, error) {
	s.mu.Lock()
	b, ok := s.mem.get(src.ID)
	s.mu.Unlock()
	if ok {
		return b, nil
	}
	if !validID.MatchString(src.ID) {
		return nil, ErrNotFound
	}
	packed, err := os.ReadFile(filepath.Join(s.path(src.ID), bodyFile))
	if err == nil {
		b, err = s.dec.DecodeAll(packed, nil)
	}
	if err == nil && int64(len(b)) != src.SizeBytes {
		err = errors.New("unexpected size")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	el, ok := s.byID[src.ID]
	if err != nil {
		if ok {
			s.o.Log.Warn("removing a damaged source", "id", src.ID, "error", err)
			s.remove(el)
		}
		return nil, ErrNotFound
	}
	if ok {
		s.mem.put(src.ID, b)
	}
	return b, nil
}

// Stats returns the number of sources and their size on disk.
func (s *Store) Stats() (sources int, size int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.order.Len(), s.size
}

// memory is an LRU cache of bodies. The caller holds Store.mu.
type memory struct {
	max, size int64
	order     *list.List
	m         map[string]*list.Element
}

type cached struct {
	id   string
	body []byte
}

func (c *memory) get(id string) ([]byte, bool) {
	el, ok := c.m[id]
	if !ok {
		return nil, false
	}
	c.order.MoveToFront(el)
	return el.Value.(cached).body, true
}

func (c *memory) put(id string, body []byte) {
	c.drop(id)
	if int64(len(body)) > c.max {
		return
	}
	c.m[id] = c.order.PushFront(cached{id, body})
	c.size += int64(len(body))
	for c.size > c.max {
		c.drop(c.order.Back().Value.(cached).id)
	}
}

func (c *memory) drop(id string) {
	if el, ok := c.m[id]; ok {
		c.size -= int64(len(el.Value.(cached).body))
		c.order.Remove(el)
		delete(c.m, id)
	}
}
