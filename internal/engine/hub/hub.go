// Package hub searches code platforms and model hubs, and opens their
// repositories and pages through their APIs.
package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine"
	"github.com/knoellp/owui-research/internal/fetch"
	"github.com/knoellp/owui-research/internal/store"
)

const (
	infoLifetime = 10 * time.Minute
	maxInfos     = 1000
	// maxRefParts is how many path segments a branch name may have, as in
	// tree/feature/new/ui/docs.
	maxRefParts   = 4
	maxListed     = 200
	maxReadme     = 200_000
	maxUpstreamRe = 200
)

// Streamer downloads content that is too large for memory.
type Streamer interface {
	Stream(ctx context.Context, req fetch.Request, timeout time.Duration, limit int64, f func(io.Reader) error) error
}

// Hub holds what all providers share.
type Hub struct {
	API      engine.Requester
	Stream   Streamer
	Store    *store.Store
	MaxBytes int64 // of an unpacked snapshot
	MaxFiles int

	flight singleflight.Group
	mu     sync.Mutex
	infos  map[string]cachedInfo
}

type cachedInfo struct {
	info *Info
	at   time.Time
}

// Kinds of targets.
const (
	repoRoot = "repo"
	repoTree = "tree"
	repoFile = "file"
	repoItem = "item"
)

// target is what a URL of a code platform points to.
type target struct {
	kind string
	repo string // owner/name
	rest string // branch and path, separated by a slash
	item []string
}

// Info describes a repository.
type Info struct {
	Description, DefaultBranch, License, Language, Homepage, URL string

	Topics   []string
	Stars    int // -1 if there are none
	Extra    [][2]string
	Updated  string
	Archived bool
	Private  bool
}

// file is an entry of a directory.
type file struct {
	name string
	dir  bool
	size int64 // -1 if unknown
}

// errIsFile is returned by files for a path that is no directory.
var errIsFile = errors.New("a file")

// decodeList decodes a directory listing. The APIs of GitHub and Forgejo
// answer with a single object for a file.
func decodeList(raw json.RawMessage, out any) error {
	if len(raw) > 0 && raw[0] == '{' {
		return errIsFile
	}
	return json.Unmarshal(raw, out)
}

// Provider is a code platform. Its methods return a not_found error for
// anything that does not exist.
type Provider interface {
	Name() string
	// match returns the target and the address without variations.
	match(u *url.URL) (target, string, bool)
	info(ctx context.Context, repo string) (*Info, error)
	// commit resolves a branch, tag or short id to the full commit id.
	commit(ctx context.Context, repo, ref string) (string, error)
	files(ctx context.Context, repo, sha, dir string) ([]file, error)
	// raw and archive must not carry credentials, so that they fail for
	// private repositories.
	raw(repo, sha, name string) fetch.Request
	archive(repo, sha string) fetch.Request
	permalink(repo, sha, name string, dir bool) string
	lineAnchor() string
	// token reports whether requests carry credentials, which could open
	// private repositories.
	token() bool
	item(ctx context.Context, t target) (*engine.Document, error)
}

// Opener opens the URLs of a code platform.
type Opener struct {
	Hub      *Hub
	Provider Provider
}

// Match implements engine.Opener.
func (o *Opener) Match(u *url.URL) (string, bool) {
	_, address, ok := o.Provider.match(u)
	return address, ok
}

// Open implements engine.Opener.
func (o *Opener) Open(ctx context.Context, address string) (*engine.Document, error) {
	doc, err := o.open(ctx, address)
	if err != nil && core.AsError(err).Code == core.CodeRateLimited {
		// Without a token the quota of an API is small. The page itself is
		// better than nothing.
		return nil, engine.ErrGeneric
	}
	return doc, err
}

func (o *Opener) open(ctx context.Context, address string) (*engine.Document, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	t, _, ok := o.Provider.match(u)
	if !ok {
		return nil, engine.ErrGeneric
	}
	h, p := o.Hub, o.Provider
	if p.token() {
		info, err := h.info(ctx, p, t.repo)
		if err != nil {
			return nil, rootOnly(t, err)
		}
		if info.Private {
			// Sources are readable for everyone who uses the service.
			return nil, notFound("a public repository " + t.repo)
		}
	}
	switch t.kind {
	case repoItem:
		doc, err := p.item(ctx, t)
		if err != nil {
			return nil, err
		}
		doc.Source.Kind, doc.Source.Format = core.KindHubItem, core.FormatMarkdown
		if doc.Source.IDs == nil {
			doc.Source.IDs = map[string]string{"repo": t.repo}
		}
		return doc, nil
	case repoRoot:
		info, err := h.info(ctx, p, t.repo)
		if err != nil {
			return nil, rootOnly(t, err)
		}
		sha, err := p.commit(ctx, t.repo, info.DefaultBranch)
		if err != nil {
			return nil, err
		}
		return h.openDir(ctx, p, t.repo, info.DefaultBranch, sha, "", info)
	}
	ref, name, sha, err := resolve(ctx, p, t)
	if err != nil {
		return nil, err
	}
	if t.kind == repoFile && name != "" {
		return h.openFile(ctx, p, t.repo, ref, sha, name)
	}
	return h.openDir(ctx, p, t.repo, ref, sha, name, nil)
}

var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// resolve separates branch and path, which the URL does not mark.
func resolve(ctx context.Context, p Provider, t target) (ref, name, sha string, err error) {
	parts := strings.Split(t.rest, "/")
	if fullSHA.MatchString(parts[0]) {
		return parts[0], strings.Join(parts[1:], "/"), parts[0], nil
	}
	for n := 1; n <= min(len(parts), maxRefParts); n++ {
		ref = strings.Join(parts[:n], "/")
		if sha, err = p.commit(ctx, t.repo, ref); err == nil {
			return ref, strings.Join(parts[n:], "/"), sha, nil
		}
		if core.AsError(err).Code != core.CodeNotFound {
			return "", "", "", err
		}
	}
	return "", "", "", notFound(fmt.Sprintf("the branch, tag or commit %q in %s", parts[0], t.repo))
}

func (h *Hub) info(ctx context.Context, p Provider, repo string) (*Info, error) {
	key := p.Name() + "/" + strings.ToLower(repo)
	h.mu.Lock()
	c, ok := h.infos[key]
	h.mu.Unlock()
	if ok && time.Since(c.at) < infoLifetime {
		return c.info, nil
	}
	info, err := p.info(ctx, repo)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.infos == nil || len(h.infos) >= maxInfos {
		h.infos = map[string]cachedInfo{}
	}
	h.infos[key] = cachedInfo{info, time.Now()}
	return info, nil
}

func ids(p Provider, repo, ref, sha, name string) map[string]string {
	m := map[string]string{"host": p.Name(), "repo": repo, "ref": ref, "commit": sha}
	if name != "" {
		m["path"] = name
	}
	return m
}

func (h *Hub) openDir(ctx context.Context, p Provider, repo, ref, sha, dir string, info *Info) (*engine.Document, error) {
	list, err := p.files(ctx, repo, sha, dir)
	if errors.Is(err, errIsFile) {
		return h.openFile(ctx, p, repo, ref, sha, dir)
	}
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	title := repo
	if dir != "" {
		title += "/" + dir
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	if info != nil {
		b.WriteString(info.markdown())
	}
	fmt.Fprintf(&b, "- Commit: %s (%s)\n", sha, ref)
	fmt.Fprintf(&b, "\n## Files\n\n%s", listing(list))

	readme := findReadme(list)
	if readme != "" {
		if resp, err := h.API.Request(ctx, p.raw(repo, sha, path.Join(dir, readme))); err == nil && resp.Class.Format.Kind() != core.KindBinary {
			fmt.Fprintf(&b, "\n## %s\n\n%s\n", readme, short(string(resp.Body), maxReadme))
		}
	}
	kind := core.KindRepo
	if p.archive(repo, sha).URL == "" {
		kind = core.KindHubItem // there is no snapshot to search
	}
	return &engine.Document{Body: []byte(b.String()), Source: core.Source{
		Kind: kind, Format: core.FormatMarkdown, Title: title, Pinned: true,
		CiteURL: p.permalink(repo, sha, dir, true), IDs: ids(p, repo, ref, sha, dir),
	}}, nil
}

func listing(list []file) string {
	slices.SortStableFunc(list, func(a, b file) int {
		if a.dir != b.dir {
			if a.dir {
				return -1
			}
			return 1
		}
		return strings.Compare(a.name, b.name)
	})
	var b strings.Builder
	for i, f := range list {
		if i == maxListed {
			fmt.Fprintf(&b, "- [%d more]\n", len(list)-i)
			break
		}
		switch {
		case f.dir:
			fmt.Fprintf(&b, "- %s/\n", f.name)
		case f.size < 0:
			fmt.Fprintf(&b, "- %s\n", f.name)
		default:
			fmt.Fprintf(&b, "- %s (%d bytes)\n", f.name, f.size)
		}
	}
	return b.String()
}

func findReadme(list []file) string {
	best := ""
	for _, f := range list {
		name := strings.ToLower(f.name)
		if f.dir || !strings.HasPrefix(name, "readme") {
			continue
		}
		if name == "readme.md" {
			return f.name
		}
		if best == "" {
			best = f.name
		}
	}
	return best
}

func (h *Hub) openFile(ctx context.Context, p Provider, repo, ref, sha, name string) (*engine.Document, error) {
	resp, err := h.API.Request(ctx, p.raw(repo, sha, name))
	if err != nil {
		if e := core.AsError(err); e.Code == core.CodeHTTP4xx && e.HTTPStatus == http.StatusNotFound {
			return nil, notFound(fmt.Sprintf("the file %q in %s at %s", name, repo, ref))
		}
		return nil, err
	}
	format := resp.Class.Format
	switch format.Kind() {
	case core.KindBinary, core.KindDocument:
		return nil, &core.Error{Code: core.CodeUnsupportedType, Message: "this is a binary file without readable text"}
	case core.KindWeb:
		format = core.FormatText // the source code is wanted
	}
	format = textFormat(format, name)
	if pointer(resp.Body) {
		return nil, &core.Error{Code: core.CodeUnsupportedType, Message: "this is a large binary file kept outside the repository (Git LFS)"}
	}
	return &engine.Document{Body: resp.Body, Source: core.Source{
		Kind: format.Kind(), Format: format, Title: name, Pinned: true, FinalURL: resp.FinalURL, Lossy: resp.Class.Lossy,
		CiteURL: p.permalink(repo, sha, name, false), LineAnchor: p.lineAnchor(), IDs: ids(p, repo, ref, sha, name),
	}}, nil
}

// textFormat uses the file name, because an API address may not end with it.
func textFormat(f core.Format, name string) core.Format {
	if f != core.FormatText {
		return f
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".markdown":
		return core.FormatMarkdown
	}
	return f
}

// pointer recognises a Git LFS file, which only names the real content.
func pointer(b []byte) bool {
	return len(b) < 1024 && strings.HasPrefix(string(b), "version https://git-lfs.github.com/spec/")
}

func (i *Info) markdown() string {
	var b strings.Builder
	if i.Description != "" {
		b.WriteString(oneLine(i.Description) + "\n\n")
	}
	line := func(name, value string) {
		if value != "" {
			fmt.Fprintf(&b, "- %s: %s\n", name, oneLine(value))
		}
	}
	if i.Archived {
		line("Status", "archived, no longer maintained")
	}
	line("Homepage", i.Homepage)
	if i.Stars >= 0 {
		line("Stars", strconv.Itoa(i.Stars))
	}
	for _, e := range i.Extra {
		line(e[0], e[1])
	}
	line("License", i.License)
	line("Language", i.Language)
	line("Topics", strings.Join(i.Topics, ", "))
	line("Last update", i.Updated)
	line("Default branch", i.DefaultBranch)
	return b.String()
}

// get decodes a JSON answer and explains errors.
func (h *Hub) get(ctx context.Context, req fetch.Request, out any) (http.Header, error) {
	resp, err := h.API.Request(ctx, req)
	if err != nil {
		return nil, explain(resp, err)
	}
	if err := json.Unmarshal(resp.Body, out); err != nil {
		return nil, &core.Error{Code: core.CodeUpstream5xx, Message: "unexpected answer from the API", Err: err}
	}
	return resp.Header, nil
}

// explain adds what the API says about an error.
func explain(resp *fetch.Response, err error) error {
	e := *core.AsError(err)
	if resp == nil {
		return &e
	}
	var body struct {
		Message any `json:"message"`
		Error   any `json:"error"`
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	text := ""
	if json.Unmarshal(resp.Body, &body) == nil {
		if text, _ = body.Message.(string); text == "" {
			text, _ = body.Error.(string)
		}
		if len(body.Errors) > 0 && body.Errors[0].Message != "" {
			text += ": " + body.Errors[0].Message
		}
	} else if resp.Class.Format == core.FormatText {
		text = string(resp.Body)
	}
	switch e.HTTPStatus {
	case http.StatusNotFound:
		e.Code, e.Message = core.CodeNotFound, "not found"
		return &e
	case http.StatusUnprocessableEntity, http.StatusBadRequest:
		if e.Code == core.CodeHTTP4xx {
			e.Code = core.CodeInvalidArgument
		}
	}
	if text = oneLine(text); text != "" {
		e.Message += ": " + short(text, maxUpstreamRe)
	}
	return &e
}

func notFound(what string) *core.Error {
	return &core.Error{Code: core.CodeNotFound, Message: "there is no " + strings.TrimPrefix(strings.TrimPrefix(what, "the "), "a ")}
}

func isNotFound(err error) bool {
	e, ok := errors.AsType[*core.Error](err)
	return ok && e.Code == core.CodeNotFound
}

// rootOnly turns not_found into ErrGeneric for an address that looks like a
// repository but may be another kind of page.
func rootOnly(t target, err error) error {
	if t.kind == repoRoot && isNotFound(err) {
		return engine.ErrGeneric
	}
	return err
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func short(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + " [...]"
	}
	return s
}

func day(timestamp string) string { return timestamp[:min(len(timestamp), 10)] }

// segments splits a URL path and drops a trailing slash.
func segments(u *url.URL) []string {
	p := strings.Trim(u.Path, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

// escape encodes a path for use in a URL and keeps the slashes.
func escape(p string) string { return (&url.URL{Path: p}).EscapedPath() }
