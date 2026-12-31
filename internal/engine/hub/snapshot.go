package hub

import (
	"archive/tar"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/reader"
)

const (
	archiveTimeout = 5 * time.Minute
	maxFileBytes   = 5 << 20 // larger files are listed without content
	maxNameMatches = 5
	magic          = "OWUIPAK1"
	trailerSize    = 8 + len(magic)
)

// A snapshot is one file: every text file of the repository as a zstd frame,
// then the index as a zstd frame, its length, and the magic. Nothing is
// unpacked into the file system, so names and links in an archive are
// harmless.
type packed struct {
	Path   string `json:"p"`
	Size   int64  `json:"s"`
	Offset int64  `json:"o,omitempty"`
	Length int64  `json:"l,omitempty"`
	Note   string `json:"n,omitempty"` // why there is no content
}

const (
	noteBinary = "binary"
	noteLarge  = "too large"
	noteLink   = "symbolic link"
)

func tooLarge(format string, args ...any) error {
	return &core.Error{Code: core.CodeTooLarge,
		Message: fmt.Sprintf(format, args...) + "; open single files or directories with fetch_url instead"}
}

type counter struct {
	r         io.Reader
	n, limit  int64
	exhausted error
}

func (c *counter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if c.n += int64(n); c.n > c.limit {
		return 0, c.exhausted
	}
	return n, err
}

// pack converts a .tar.gz archive into a snapshot.
func pack(w io.Writer, archive io.Reader, maxBytes int64, maxFiles int) error {
	zr, err := gzip.NewReader(archive)
	if err != nil {
		return err
	}
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return err
	}
	tr := tar.NewReader(&counter{r: zr, limit: maxBytes, exhausted: tooLarge("the repository is larger than %d bytes", maxBytes)})
	index := []packed{}
	seen := map[string]bool{}
	offset := int64(0)
	for {
		hd, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if hd.Typeflag != tar.TypeReg && hd.Typeflag != tar.TypeSymlink {
			continue
		}
		name, ok := cleanName(hd.Name)
		if !ok || seen[name] {
			continue
		}
		if len(index) >= maxFiles {
			return tooLarge("the repository has more than %d files", maxFiles)
		}
		seen[name] = true
		f := packed{Path: name, Size: hd.Size}
		switch {
		case hd.Typeflag == tar.TypeSymlink:
			f.Note = noteLink
		case hd.Size > maxFileBytes:
			f.Note = noteLarge
		default:
			body, err := io.ReadAll(tr)
			if err != nil {
				return err
			}
			if bytes.IndexByte(body[:min(len(body), 8<<10)], 0) >= 0 {
				f.Note = noteBinary
				break
			}
			frame := enc.EncodeAll(body, nil)
			if _, err := w.Write(frame); err != nil {
				return err
			}
			f.Offset, f.Length = offset, int64(len(frame))
			offset += f.Length
		}
		index = append(index, f)
	}
	if len(index) == 0 {
		return &core.Error{Code: core.CodeEmptyContent, Message: "the repository has no files"}
	}
	slices.SortFunc(index, func(a, b packed) int { return cmp.Compare(a.Path, b.Path) })
	b, err := json.Marshal(index)
	if err != nil {
		return err
	}
	frame := enc.EncodeAll(b, nil)
	trailer := binary.LittleEndian.AppendUint64(nil, uint64(len(frame)))
	_, err = w.Write(append(append(frame, trailer...), magic...))
	return err
}

// cleanName removes the top directory that archives add, and rejects names
// that leave it.
func cleanName(name string) (string, bool) {
	_, name, ok := strings.Cut(strings.TrimPrefix(name, "./"), "/")
	if !ok || name == "" || strings.HasPrefix(name, "/") || strings.ContainsFunc(name, func(r rune) bool { return r < ' ' }) || !utf8.ValidString(name) {
		return "", false
	}
	if slices.Contains(strings.Split(name, "/"), "..") {
		return "", false
	}
	return path.Clean(name), true
}

type snapshot struct {
	f     *os.File
	dec   *zstd.Decoder
	index []packed
}

func openSnapshot(f *os.File) (*snapshot, error) {
	damaged := errors.New("damaged snapshot")
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	trailer := make([]byte, trailerSize)
	if info.Size() < int64(trailerSize) {
		return nil, damaged
	}
	if _, err := f.ReadAt(trailer, info.Size()-int64(trailerSize)); err != nil {
		return nil, err
	}
	length := binary.LittleEndian.Uint64(trailer)
	if string(trailer[8:]) != magic || length > uint64(info.Size())-uint64(trailerSize) { // #nosec G115 -- checked above
		return nil, damaged
	}
	dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	s := &snapshot{f: f, dec: dec}
	b, err := s.frame(info.Size()-int64(trailerSize)-int64(length), int64(length)) // #nosec G115 -- checked above
	if err == nil {
		err = json.Unmarshal(b, &s.index)
	}
	if err != nil {
		dec.Close()
		return nil, err
	}
	return s, nil
}

func (s *snapshot) close() {
	s.dec.Close()
	_ = s.f.Close()
}

func (s *snapshot) frame(offset, length int64) ([]byte, error) {
	b := make([]byte, length)
	if _, err := s.f.ReadAt(b, offset); err != nil {
		return nil, err
	}
	return s.dec.DecodeAll(b, nil)
}

func (s *snapshot) content(p packed) ([]byte, error) {
	b, err := s.frame(p.Offset, p.Length)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(b) {
		b = bytes.ToValidUTF8(b, []byte("\uFFFD"))
	}
	return b, nil
}

// load returns the snapshot for a source and downloads it if necessary. The
// download continues when the caller gives up, so that a second attempt
// succeeds.
func (o *Opener) load(ctx context.Context, src *core.Source) (*snapshot, error) {
	h, p := o.Hub, o.Provider
	repo, sha := src.IDs["repo"], src.IDs["commit"]
	key := "snapshot:" + p.Name() + "/" + repo + "@" + sha
	for range 2 {
		if stored, err := h.Store.ByURL(key); err == nil {
			f, err := h.Store.OpenPack(stored)
			if err != nil {
				return nil, err
			}
			s, err := openSnapshot(f)
			if err != nil {
				_ = f.Close()
			}
			return s, err
		}
		done := h.flight.DoChan(key, func() (any, error) {
			snap := &core.Source{
				Kind: core.KindRepo, OriginURL: key, FinalURL: key, CiteURL: p.permalink(repo, sha, "", true),
				FetchedAt: time.Now().UTC(), Owner: core.OwnerPublic, Pinned: true, IDs: src.IDs,
			}
			err := h.Stream.Stream(context.WithoutCancel(ctx), p.archive(repo, sha), archiveTimeout, h.MaxBytes, func(r io.Reader) error {
				return h.Store.PutPack(snap, func(w io.Writer) error { return pack(w, r, h.MaxBytes, h.MaxFiles) })
			})
			return nil, err
		})
		select {
		case <-ctx.Done():
			return nil, &core.Error{Code: core.CodeTimeout, Message: "the repository is still being downloaded; try again in a moment"}
		case r := <-done:
			if r.Err != nil {
				return nil, r.Err
			}
		}
	}
	return nil, &core.Error{Code: core.CodeInternal, Message: "the snapshot was removed again; the store may be too small"}
}

// Read reads a file or lists a directory of the snapshot.
func (o *Opener) Read(ctx context.Context, src *core.Source, loc core.Locator, limits reader.Limits) (*core.Slice, error) {
	s, err := o.load(ctx, src)
	if err != nil {
		return nil, err
	}
	defer s.close()
	name := strings.Trim(path.Clean("/"+loc.Path), "/")
	if loc.Path == "" {
		name = src.IDs["path"]
	}
	repo, sha := src.IDs["repo"], src.IDs["commit"]
	view := &core.Source{Format: core.FormatText, CiteURL: o.Provider.permalink(repo, sha, name, false), LineAnchor: o.Provider.lineAnchor()}
	var body []byte
	if i, ok := slices.BinarySearchFunc(s.index, name, func(p packed, n string) int { return cmp.Compare(p.Path, n) }); ok {
		f := s.index[i]
		if f.Note != "" {
			return nil, &core.Error{Code: core.CodeUnsupportedType, Message: fmt.Sprintf("%s has no readable content here: %s, %d bytes", name, f.Note, f.Size)}
		}
		if body, err = s.content(f); err != nil {
			return nil, err
		}
		if len(body) == 0 {
			return &core.Slice{Text: "", Locator: core.Locator{Path: name}, Note: "the file is empty", CiteURL: view.CiteURL}, nil
		}
		view.Format = textFormat(core.FormatText, name)
	} else {
		list := s.dir(name)
		if len(list) == 0 {
			return nil, s.missing(name)
		}
		body = []byte(listAll(list))
		view.CiteURL, view.LineAnchor = o.Provider.permalink(repo, sha, name, true), ""
	}
	loc.Path = ""
	out, err := reader.Read(view, body, loc, limits)
	if err != nil {
		return nil, err
	}
	out.Locator.Path = name
	return out, nil
}

// dir lists the direct content of a directory.
func (s *snapshot) dir(name string) []file {
	prefix := ""
	if name != "" {
		prefix = name + "/"
	}
	var out []file
	for _, p := range s.index {
		rest, ok := strings.CutPrefix(p.Path, prefix)
		if !ok {
			continue
		}
		child, _, deeper := strings.Cut(rest, "/")
		if deeper {
			if !slices.ContainsFunc(out[max(0, len(out)-1):], func(f file) bool { return f.dir && f.name == child }) {
				out = append(out, file{name: child, dir: true})
			}
			continue
		}
		out = append(out, file{name: child, size: p.Size})
	}
	return out
}

func listAll(list []file) string {
	var b strings.Builder
	for chunk := range slices.Chunk(list, maxListed) {
		b.WriteString(listing(chunk))
	}
	return b.String()
}

// missing suggests files with the same name elsewhere.
func (s *snapshot) missing(name string) error {
	var similar []string
	base := strings.ToLower(path.Base(name))
	for _, p := range s.index {
		if strings.ToLower(path.Base(p.Path)) == base && len(similar) < 10 {
			similar = append(similar, p.Path)
		}
	}
	msg := fmt.Sprintf("no file or directory %q", name)
	if len(similar) > 0 {
		msg += "; similar: " + strings.Join(similar, ", ")
	}
	return &core.Error{Code: core.CodeNotFound, Message: msg}
}

// Find searches all text files, and the file names.
func (o *Opener) Find(ctx context.Context, src *core.Source, q core.FindQuery) ([]core.Match, int, error) {
	s, err := o.load(ctx, src)
	if err != nil {
		return nil, 0, err
	}
	defer s.close()
	glob, err := compileGlob(q.PathGlob)
	if err != nil {
		return nil, 0, err
	}
	repo, sha := src.IDs["repo"], src.IDs["commit"]
	var matches []core.Match
	total := 0
	for _, p := range s.index {
		if glob.MatchString(p.Path) && q.Pattern.MatchString(p.Path) {
			if total++; len(matches) < min(q.Max, maxNameMatches) {
				matches = append(matches, core.Match{Locator: core.Locator{Path: p.Path}, Text: "(file name)", CiteURL: o.Provider.permalink(repo, sha, p.Path, false)})
			}
		}
	}
	for _, p := range s.index {
		if p.Note != "" || !glob.MatchString(p.Path) {
			continue
		}
		if ctx.Err() != nil {
			return nil, 0, &core.Error{Code: core.CodeTimeout, Message: "the search took too long; limit it with path_glob"}
		}
		body, err := s.content(p)
		if err != nil {
			return nil, 0, err
		}
		// Anchors and classes mean something else for a whole file than for a
		// line, so only plain patterns can rule out a file at once.
		if !strings.ContainsAny(q.Pattern.String(), `^$\`) && !q.Pattern.Match(body) {
			continue
		}
		reader.FindLines(body, q, core.UnitLines, func(m core.Match) {
			if total++; len(matches) < q.Max {
				m.Locator.Path = p.Path
				m.CiteURL = o.Provider.permalink(repo, sha, p.Path, false) + fmt.Sprintf(o.Provider.lineAnchor(), m.Locator.Start, m.Locator.End)
				matches = append(matches, m)
			}
		})
	}
	return matches, total, nil
}

// compileGlob supports *, **, ? and {a,b}. A pattern without a slash applies
// to the file name in any directory.
func compileGlob(glob string) (*regexp.Regexp, error) {
	if glob == "" {
		return regexp.Compile("")
	}
	if len(glob) > 300 {
		return nil, core.Invalid("path_glob is too long")
	}
	var b strings.Builder
	b.WriteString("^")
	glob = strings.TrimPrefix(glob, "/")
	if !strings.Contains(glob, "/") {
		b.WriteString("(?:.*/)?")
	}
	depth := 0
	for i := 0; i < len(glob); i++ {
		switch c := glob[i]; {
		case strings.HasPrefix(glob[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(glob[i:], "**"):
			b.WriteString(".*")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		case c == '{':
			depth++
			b.WriteString("(?:")
		case c == '}' && depth > 0:
			depth--
			b.WriteString(")")
		case c == ',' && depth > 0:
			b.WriteString("|")
		default:
			b.WriteString(regexp.QuoteMeta(glob[i : i+1]))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, core.Invalid("path_glob is not valid")
	}
	return re, nil
}
