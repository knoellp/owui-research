package hub

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine"
	"github.com/knoellp/owui-research/internal/fetch"
	"github.com/knoellp/owui-research/internal/reader"
	"github.com/knoellp/owui-research/internal/store"
)

const (
	sha      = "dd63cdd5ee1124ca10ac73bdea8fae7744dc5be5"
	otherSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

// fakeAPI answers exact URLs.
type fakeAPI struct {
	answers map[string]string
	status  map[string]int
	header  http.Header
	archive []byte

	mu   sync.Mutex
	seen []fetch.Request
}

func (f *fakeAPI) Get(ctx context.Context, u string) (*fetch.Response, error) {
	return f.Request(ctx, fetch.Request{URL: u})
}

func (f *fakeAPI) Request(_ context.Context, req fetch.Request) (*fetch.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seen = append(f.seen, req)
	resp := &fetch.Response{FinalURL: req.URL, Status: 200, Header: f.header, Class: fetch.Class{Format: core.FormatText}}
	body, ok := f.answers[req.URL]
	if status := f.status[req.URL]; status != 0 || !ok {
		if status == 0 {
			status = 404
		}
		resp.Status, resp.Body = status, []byte(body)
		e := &core.Error{Code: core.CodeHTTP4xx, HTTPStatus: status, Message: fmt.Sprintf("HTTP %d", status)}
		if status == 429 {
			e.Code = core.CodeRateLimited
		}
		return resp, e
	}
	resp.Body = []byte(body)
	return resp, nil
}

func (f *fakeAPI) Stream(_ context.Context, req fetch.Request, _ time.Duration, _ int64, read func(io.Reader) error) error {
	f.mu.Lock()
	f.seen = append(f.seen, req)
	f.mu.Unlock()
	return read(bytes.NewReader(f.archive))
}

func (f *fakeAPI) count(part string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.seen {
		if strings.Contains(r.URL, part) {
			n++
		}
	}
	return n
}

func newHub(t *testing.T, api *fakeAPI) *Hub {
	t.Helper()
	st, err := store.Open(store.Options{Dir: t.TempDir(), MaxBytes: 1 << 24, MemoryBytes: 1 << 20, TTL: time.Hour, TTLPinned: time.Hour, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	return &Hub{API: api, Stream: api, Store: st, MaxBytes: 1 << 20, MaxFiles: 100}
}

type entry struct {
	name, body, link string
}

func tarball(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: 0o600, Size: int64(len(e.body)), Typeflag: tar.TypeReg}
		if e.link != "" {
			h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, e.link, 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			if _, err := io.WriteString(tw, e.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := errors.Join(tw.Close(), zw.Close()); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func numbered(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		if i == 300 {
			b.WriteString("async def fetch_url(\n")
			continue
		}
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

func code(err error) core.Code {
	if err == nil {
		return ""
	}
	return core.AsError(err).Code
}

func wantText(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in:\n%s", w, got)
		}
	}
}

// suite is what every provider with snapshots has to pass. All of them serve
// the repository acme/tool with a tag v1 and a branch feature/x.
type suite struct {
	provider        func(h *Hub) Provider
	answers         map[string]string
	root, tree      string // of tag v1
	treeSlash       string // directory docs of the branch feature/x
	blob            string // src/big.py at v1
	missingRef      string
	missingFile     string
	permalink       string // src/big.py, lines 292 to 321
	issue, releases string
	other           string // not a page of a repository
}

func suites(t *testing.T) map[string]suite {
	parse := func(s string) *url.URL {
		u, err := url.Parse(s)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	big := numbered(400)
	const (
		gh = "https://api.github.com/repos/acme/tool"
		gl = "https://git.example.org/lab/api/v4/projects/acme%2Ftool"
		fj = "https://codeberg.org/api/v1/repos/acme/tool"
	)
	fjCommit := fj + "/commits?limit=1&stat=false&files=false&verification=false&sha="
	list := `[{"name":"README.md","type":"file","size":20},{"name":"src","type":"dir","size":0}]`
	glTree := func(sha, dir string) string {
		return gl + "/repository/tree?" + url.Values{"ref": {sha}, "per_page": {"100"}, "path": {dir}}.Encode()
	}
	glList := `[{"name":"README.md","type":"blob"},{"name":"src","type":"tree"}]`
	issue := `{"number":7,"title":"It breaks","state":"open","body":"Steps","html_url":"%s","user":{"login":"ann"},"comments":1,"created_at":"2026-01-02T03:04:05Z","labels":[{"name":"bug"}]}`
	comments := `[{"user":{"login":"bob"},"created_at":"2026-01-03T00:00:00Z","body":"Confirmed"}]`
	releases := `[{"tag_name":"v1","name":"First","body":"Notes","published_at":"2026-01-01T00:00:00Z","author":{"login":"ann"}}]`
	return map[string]suite{
		"github": {
			provider: func(h *Hub) Provider { return &GitHub{Hub: h, PageSize: 10} },
			answers: map[string]string{
				gh:                           `{"full_name":"acme/tool","description":"A tool","stargazers_count":12,"default_branch":"main","license":{"spdx_id":"MIT"}}`,
				gh + "/commits/main":         sha,
				gh + "/commits/v1":           sha,
				gh + "/commits/feature/x":    otherSHA,
				gh + "/contents/?ref=" + sha: list, gh + "/contents/docs?ref=" + otherSHA: list,
				gh + "/contents/src/big.py?ref=" + sha:                               `{"name":"big.py"}`,
				"https://raw.githubusercontent.com/acme/tool/" + sha + "/src/big.py": big,
				"https://raw.githubusercontent.com/acme/tool/" + sha + "/README.md":  "# Hello",
				gh + "/issues/7": fmt.Sprintf(issue, "https://github.com/acme/tool/issues/7"), gh + "/issues/7/comments?per_page=100": comments,
				gh + "/releases?per_page=10": releases,
			},
			root: "https://github.com/acme/tool", tree: "https://github.com/acme/tool/tree/v1", treeSlash: "https://github.com/acme/tool/tree/feature/x/docs",
			blob: "https://github.com/acme/tool/blob/v1/src/big.py", missingRef: "https://github.com/acme/tool/tree/nope",
			missingFile: "https://github.com/acme/tool/blob/v1/nope.py",
			permalink:   "https://github.com/acme/tool/blob/" + sha + "/src/big.py#L292-L321",
			issue:       "https://github.com/acme/tool/issues/7", releases: "https://github.com/acme/tool/releases", other: "https://github.com/topics/tool",
		},
		"gitlab": {
			provider: func(h *Hub) Provider {
				return &GitLab{Hub: h, Base: parse("https://git.example.org/lab"), PageSize: 10}
			},
			answers: map[string]string{
				gl + "?license=true":                                             `{"path_with_namespace":"acme/tool","description":"A tool","star_count":12,"default_branch":"main","visibility":"public","license":{"name":"MIT"}}`,
				gl + "/repository/commits/main":                                  `{"id":"` + sha + `"}`,
				gl + "/repository/commits/v1":                                    `{"id":"` + sha + `"}`,
				gl + "/repository/commits/feature%2Fx":                           `{"id":"` + otherSHA + `"}`,
				glTree(sha, ""):                                                  glList,
				glTree(otherSHA, "docs"):                                         glList,
				gl + "/repository/files/src%2Fbig.py/raw?ref=" + sha:             big,
				gl + "/repository/files/README.md/raw?ref=" + sha:                "# Hello",
				gl + "/issues/7":                                                 `{"iid":7,"title":"It breaks","state":"opened","description":"Steps","user_notes_count":1,"author":{"username":"ann"},"created_at":"2026-01-02T03:04:05Z","labels":["bug"]}`,
				gl + "/issues/7/notes?per_page=100&sort=asc&order_by=created_at": `[{"body":"Confirmed","author":{"username":"bob"}},{"body":"hidden","internal":true}]`,
				gl + "/releases?per_page=10":                                     `[{"tag_name":"v1","description":"Notes","released_at":"2026-01-01T00:00:00Z","author":{"username":"ann"}}]`,
			},
			root: "https://git.example.org/lab/acme/tool", tree: "https://git.example.org/lab/acme/tool/-/tree/v1",
			treeSlash: "https://git.example.org/lab/acme/tool/-/tree/feature/x/docs",
			blob:      "https://git.example.org/lab/acme/tool/-/blob/v1/src/big.py", missingRef: "https://git.example.org/lab/acme/tool/-/tree/nope",
			missingFile: "https://git.example.org/lab/acme/tool/-/blob/v1/nope.py",
			permalink:   "https://git.example.org/lab/acme/tool/-/blob/" + sha + "/src/big.py#L292-321",
			issue:       "https://git.example.org/lab/acme/tool/-/issues/7", releases: "https://git.example.org/lab/acme/tool/-/releases",
			other: "https://git.example.org/lab/explore/projects",
		},
		"codeberg": {
			provider: func(h *Hub) Provider { return &Forgejo{Hub: h, Base: parse("https://codeberg.org"), PageSize: 10} },
			answers: map[string]string{
				fj:                           `{"full_name":"acme/tool","description":"A tool","stars_count":12,"default_branch":"main"}`,
				fjCommit + "main":            `[{"sha":"` + sha + `"}]`,
				fjCommit + "v1":              `[{"sha":"` + sha + `"}]`,
				fjCommit + "feature%2Fx":     `[{"sha":"` + otherSHA + `"}]`,
				fj + "/contents/?ref=" + sha: list, fj + "/contents/docs?ref=" + otherSHA: list,
				fj + "/contents/src/big.py?ref=" + sha: `{"name":"big.py"}`,
				fj + "/raw/src/big.py?ref=" + sha:      big,
				fj + "/raw/README.md?ref=" + sha:       "# Hello",
				fj + "/issues/7":                       fmt.Sprintf(issue, "https://codeberg.org/acme/tool/issues/7"), fj + "/issues/7/comments": comments,
				fj + "/releases?limit=10": releases,
			},
			root: "https://codeberg.org/acme/tool", tree: "https://codeberg.org/acme/tool/src/tag/v1",
			treeSlash: "https://codeberg.org/acme/tool/src/branch/feature/x/docs",
			blob:      "https://codeberg.org/acme/tool/src/tag/v1/src/big.py", missingRef: "https://codeberg.org/acme/tool/src/branch/nope",
			missingFile: "https://codeberg.org/acme/tool/src/tag/v1/nope.py",
			permalink:   "https://codeberg.org/acme/tool/src/commit/" + sha + "/src/big.py#L292-L321",
			issue:       "https://codeberg.org/acme/tool/issues/7", releases: "https://codeberg.org/acme/tool/releases", other: "https://codeberg.org/explore/repos",
		},
	}
}

func open(t *testing.T, o engine.Opener, address string) (*engine.Document, error) {
	t.Helper()
	u, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	address, ok := o.Match(u)
	if !ok {
		t.Fatalf("no match for %s", u)
	}
	u, err = url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	if again, ok := o.Match(u); !ok || again != address {
		t.Errorf("the address %s is not stable: %s", address, again)
	}
	return o.Open(t.Context(), address)
}

func TestProviders(t *testing.T) {
	for name, s := range suites(t) {
		t.Run(name, func(t *testing.T) {
			api := &fakeAPI{answers: s.answers, archive: tarball(t,
				entry{name: "tool-1/README.md", body: "# Hello"},
				entry{name: "tool-1/src/big.py", body: numbered(400)},
				entry{name: "tool-1/src/deep/a_test.go", body: "package deep // fetch_url\n"},
				entry{name: "tool-1/logo.png", body: "\x89PNG\x00\x00"},
			)}
			h := newHub(t, api)
			p := s.provider(h)
			o := &Opener{Hub: h, Provider: p}
			if p.Name() != name {
				t.Errorf("name %s", p.Name())
			}

			doc, err := open(t, o, s.root)
			if err != nil {
				t.Fatal(err)
			}
			wantText(t, string(doc.Body), "# acme/tool", "A tool", "Stars: 12", "Commit: "+sha+" (main)", "- src/", "# Hello")
			if strings.Index(string(doc.Body), "- src/") > strings.Index(string(doc.Body), "- README.md") {
				t.Error("directories come first")
			}

			doc, err = open(t, o, s.tree)
			if err != nil {
				t.Fatal(err)
			}
			src := doc.Source
			if src.Kind != core.KindRepo || !src.Pinned || src.IDs["commit"] != sha || src.IDs["ref"] != "v1" || !strings.Contains(src.CiteURL, sha) {
				t.Errorf("%+v", src)
			}
			if api.count("tar.gz") != 0 {
				t.Error("the snapshot was loaded although nobody needs it")
			}
			slash, err := open(t, o, s.treeSlash)
			if err != nil || slash.Source.IDs["ref"] != "feature/x" || slash.Source.IDs["path"] != "docs" || slash.Source.IDs["commit"] != otherSHA {
				t.Errorf("%+v %v", slash, err)
			}

			limits := reader.Limits{Default: 20000, Max: 40000}
			file, err := o.Read(t.Context(), &src, core.Locator{Path: "/src/big.py", Unit: core.UnitLines, Start: 292, End: 321}, limits)
			if err != nil {
				t.Fatal(err)
			}
			if file.CiteURL != s.permalink || file.Total != 400 || file.Locator.Path != "src/big.py" {
				t.Errorf("%+v", file)
			}
			wantText(t, file.Text, "line 292", "fetch_url", "line 321")
			if strings.Contains(file.Text, "line 291") || strings.Contains(file.Text, "line 322") {
				t.Errorf("wrong lines:\n%s", file.Text)
			}
			dir, err := o.Read(t.Context(), &src, core.Locator{Path: "src"}, limits)
			if err != nil {
				t.Fatal(err)
			}
			wantText(t, dir.Text, "deep/", "big.py")
			if _, err := o.Read(t.Context(), &src, core.Locator{Path: "logo.png"}, limits); code(err) != core.CodeUnsupportedType {
				t.Errorf("%v", err)
			}
			if _, err := o.Read(t.Context(), &src, core.Locator{Path: "lib/big.py"}, limits); code(err) != core.CodeNotFound || !strings.Contains(err.Error(), "src/big.py") {
				t.Errorf("%v", err)
			}

			find := func(pattern, glob string) []core.Match {
				t.Helper()
				m, total, err := o.Find(t.Context(), &src, core.FindQuery{Pattern: regexp.MustCompile(pattern), PathGlob: glob, Max: 20})
				if err != nil || total != len(m) {
					t.Fatalf("%d %v", total, err)
				}
				return m
			}
			if m := find("(?i)fetch_url", ""); len(m) != 2 || m[0].Locator.Path != "src/big.py" || m[0].Locator.Start != 300 || !strings.Contains(m[0].CiteURL, sha) {
				t.Errorf("%+v", m)
			}
			if m := find("fetch_url", "**/*_test.go"); len(m) != 1 || m[0].Locator.Path != "src/deep/a_test.go" {
				t.Errorf("%+v", m)
			}
			if m := find("^line 17$", ""); len(m) != 1 || m[0].Locator.Start != 17 {
				t.Errorf("%+v", m)
			}
			if m := find("big", ""); len(m) != 1 || m[0].Locator.Path != "src/big.py" {
				t.Errorf("file names are searched too: %+v", m)
			}
			if n := api.count("tar.gz"); n != 1 {
				t.Errorf("%d downloads of the snapshot", n)
			}

			doc, err = open(t, o, s.blob)
			if err != nil {
				t.Fatal(err)
			}
			part, err := reader.Read(&doc.Source, doc.Body, core.Locator{Unit: core.UnitLines, Start: 292, End: 321}, limits)
			if err != nil || part.CiteURL != s.permalink || part.Text != file.Text {
				t.Errorf("%+v %v", part, err)
			}
			for _, address := range []string{s.missingRef, s.missingFile} {
				if _, err := open(t, o, address); code(err) != core.CodeNotFound {
					t.Errorf("%s: %v", address, err)
				}
			}
			for address, want := range map[string][]string{
				s.issue:    {"# It breaks (#7)", "Steps", "bug", "bob", "Confirmed"},
				s.releases: {"### v1", "Notes", "ann, 2026-01-01"},
			} {
				doc, err := open(t, o, address)
				if err != nil {
					t.Errorf("%s: %v", address, err)
					continue
				}
				wantText(t, string(doc.Body), want...)
				if strings.Contains(string(doc.Body), "hidden") || doc.Source.Kind != core.KindHubItem {
					t.Errorf("%+v", doc)
				}
			}
			u, _ := url.Parse(s.other)
			if _, ok := o.Match(u); ok {
				t.Errorf("%s is no repository", s.other)
			}
		})
	}
}

func TestUnknownRootAndQuotaFallBack(t *testing.T) {
	api := &fakeAPI{status: map[string]int{"https://api.github.com/repos/acme/tool/commits/v1": 429}}
	h := newHub(t, api)
	o := &Opener{Hub: h, Provider: &GitHub{Hub: h}}
	for _, address := range []string{"https://github.com/some/page", "https://github.com/acme/tool/tree/v1"} {
		if _, err := open(t, o, address); !errors.Is(err, engine.ErrGeneric) {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func TestTokenDoesNotOpenPrivateRepositories(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"https://api.github.com/repos/acme/secret": `{"private":true,"default_branch":"main"}`,
		"https://api.github.com/search/repositories?order=desc&page=1&per_page=5&q=x+archived%3Afalse&sort=stars": `{"total_count":2,"items":[` +
			`{"full_name":"acme/secret","private":true},{"full_name":"acme/open","html_url":"https://github.com/acme/open"}]}`,
		"https://api.github.com/search/code?page=1&per_page=5&q=x+repo%3Aacme%2Fopen": `{"total_count":2,"items":[` +
			`{"path":"a.go","html_url":"u1","repository":{"full_name":"acme/secret","private":true}},` +
			`{"path":"b.go","html_url":"u2","repository":{"full_name":"acme/open"},"text_matches":[{"fragment":"func\n x"}]}]}`,
	}}
	h := newHub(t, api)
	g := &GitHub{Hub: h, Token: "hunter2", PageSize: 5}
	o := &Opener{Hub: h, Provider: g}
	for _, address := range []string{"https://github.com/acme/secret/issues/1", "https://github.com/acme/secret/blob/main/a.go"} {
		if _, err := open(t, o, address); code(err) != core.CodeNotFound {
			t.Errorf("%v", err)
		}
	}
	r, err := Search(t.Context(), []Searcher{g}, "", Query{Text: "x", Sort: SortPopularity})
	if err != nil || len(r.Hits) != 1 || r.Hits[0].Name != "acme/open" {
		t.Errorf("%+v %v", r, err)
	}
	r, err = Search(t.Context(), []Searcher{g}, "", Query{Text: "x", Kind: KindCode, Repo: "acme/open"})
	if err != nil || len(r.Hits) != 1 || r.Hits[0].Name != "acme/open/b.go" || r.Hits[0].Description != "func x" {
		t.Errorf("%+v %v", r, err)
	}
	for _, req := range api.seen {
		if u, _ := url.Parse(req.URL); (u.Host == "api.github.com") != (req.Header.Get("Authorization") == "Bearer hunter2") {
			t.Errorf("token and host do not fit: %s", req.URL)
		}
	}
	for _, req := range []fetch.Request{g.raw("a/b", sha, "x"), g.archive("a/b", sha)} {
		if len(req.Header) != 0 {
			t.Errorf("%s carries headers", req.URL)
		}
	}
	base, _ := url.Parse("http://git.example.org")
	_, _ = (&GitLab{Hub: h, Base: base, Token: "hunter2"}).info(t.Context(), "a/b")
	if last := api.seen[len(api.seen)-1]; len(last.Header) != 0 {
		t.Error("the token was sent without encryption")
	}
}

func TestSearch(t *testing.T) {
	base, _ := url.Parse("https://codeberg.org")
	lab, _ := url.Parse("https://gitlab.com")
	api := &fakeAPI{header: http.Header{"X-Total-Count": {"41"}, "X-Next-Page": {"2"}}, answers: map[string]string{
		"https://api.github.com/search/issues?page=2&per_page=2&q=crash+repo%3Aacme%2Ftool":                                        `{"total_count":9,"incomplete_results":true,"items":[{"title":"It\nbreaks","state":"open","html_url":"u","pull_request":{}}]}`,
		"https://codeberg.org/api/v1/repos/search?archived=false&includeDesc=true&limit=2&order=desc&page=1&q=x&sort=stars":        `{"data":[{"full_name":"a/b","stars_count":3,"html_url":"u"}]}`,
		"https://gitlab.com/api/v4/projects?archived=false&order_by=last_activity_at&page=1&per_page=2&search=x&visibility=public": `[{"path_with_namespace":"a/b","star_count":0,"web_url":"u"}]`,
		"https://huggingface.co/api/datasets?direction=-1&expand%5B%5D=likes&expand%5B%5D=lastModified&expand%5B%5D=tags&expand%5B%5D=downloads&expand%5B%5D=description&limit=5&search=x&sort=downloads": `[{"id":"a/1"},{"id":"a/2"},` +
			`{"id":"a/3","likes":4,"tags":["license:mit"]},{"id":"a/4"},{"id":"a/5"}]`,
	}}
	h := newHub(t, api)
	all := []Searcher{&GitHub{Hub: h, PageSize: 2}, &GitLab{Hub: h, Base: lab, PageSize: 2}, &Forgejo{Hub: h, Base: base, PageSize: 2}, &HuggingFace{Hub: h, PageSize: 2}, &DockerHub{Hub: h}}
	for _, tc := range []struct {
		host string
		q    Query
		want string
	}{
		{"", Query{Text: "crash", Kind: KindIssues, Repo: "acme/tool", Page: 2}, `{"total":9,"note":"the search took too long at GitHub, so results may be missing","hits":[{"name":"It\nbreaks","state":"pull request, open","open_url":"u"}]}`},
		{"codeberg", Query{Text: "x"}, `{"total":41,"hits":[{"name":"a/b","popularity":3,"open_url":"u"}]}`},
		{"gitlab", Query{Text: "x", Sort: SortUpdated}, `{"note":"more results on page 2","hits":[{"name":"a/b","popularity":0,"open_url":"u"}]}`},
		{"huggingface", Query{Text: "x", Kind: KindDatasets, Sort: SortPopularity, Page: 2}, `{"note":"more results on page 3","hits":[{"name":"a/3","popularity":4,"license":"mit","open_url":"https://huggingface.co/datasets/a/3"},{"name":"a/4","popularity":0,"open_url":"https://huggingface.co/datasets/a/4"}]}`},
	} {
		r, err := Search(t.Context(), all, tc.host, tc.q)
		if err != nil {
			t.Errorf("%s: %v (%s)", tc.host, err, api.seen[len(api.seen)-1].URL)
			continue
		}
		if b, _ := json.Marshal(r); string(b) != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.host, b, tc.want)
		}
	}
	for _, tc := range []struct {
		host string
		q    Query
		want string
	}{
		{"nowhere", Query{Text: "x"}, "github, gitlab, codeberg, huggingface, dockerhub"},
		{"github", Query{Text: "x", Kind: KindModels}, "repositories, code, issues"},
		{"github", Query{Text: " "}, "query is required"},
		{"github", Query{Text: "x", Sort: "stars"}, "relevance, popularity, updated"},
		{"github", Query{Text: "x", Repo: "tool is:issue"}, "owner/name"},
		{"github", Query{Text: "x", Page: 51}, "at most 50"},
		{"github", Query{Text: "x", Kind: KindCode}, "find_in_source"},
		{"gitlab", Query{Text: "x", Kind: KindCode}, "find_in_source"},
		{"gitlab", Query{Text: "x", Kind: KindIssues}, "needs repo"},
		{"codeberg", Query{Text: "x", Kind: KindIssues}, "needs repo"},
		{"huggingface", Query{Text: "x", Repo: "a/b"}, "not supported"},
		{"dockerhub", Query{Text: "x"}, "search_web"},
	} {
		if _, err := Search(t.Context(), all, tc.host, tc.q); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}

func TestUpstreamExplanation(t *testing.T) {
	address := "https://api.github.com/search/repositories?page=1&per_page=5&q=x+archived%3Afalse"
	api := &fakeAPI{answers: map[string]string{address: `{"message":"Validation Failed","errors":[{"message":"No such user."}]}`}, status: map[string]int{address: 422}}
	h := newHub(t, api)
	_, err := Search(t.Context(), []Searcher{&GitHub{Hub: h, PageSize: 5}}, "", Query{Text: "x"})
	if code(err) != core.CodeInvalidArgument || !strings.Contains(err.Error(), "Validation Failed: No such user.") {
		t.Errorf("%v", err)
	}
}

func TestHuggingFaceAndDockerHub(t *testing.T) {
	const hf = "https://huggingface.co/api/models/acme/model"
	const dh = "https://hub.docker.com/v2/namespaces/library/repositories/nginx"
	api := &fakeAPI{answers: map[string]string{
		hf:                    `{"id":"acme/model","likes":5,"downloads":77,"gated":"manual","tags":["license:mit"],"pipeline_tag":"text-generation"}`,
		hf + "/revision/main": `{"sha":"` + sha + `"}`,
		hf + "/tree/" + sha:   `[{"type":"file","path":"README.md","size":7},{"type":"file","path":"model.safetensors","size":3087130976}]`,
		"https://huggingface.co/acme/model/raw/" + sha + "/README.md":         "# The card",
		"https://huggingface.co/acme/model/raw/" + sha + "/model.safetensors": "version https://git-lfs.github.com/spec/v1\noid sha256:a8\nsize 3087130976\n",
		dh:                        `{"description":"Web server","star_count":3,"pull_count":4,"full_description":"# Quick reference"}`,
		dh + "/tags?page_size=25": `{"count":9,"results":[{"name":"latest","full_size":12,"digest":"sha256:ab","images":[{"os":"linux","architecture":"amd64"},{"os":"unknown","architecture":"unknown"}]}]}`,
	}}
	h := newHub(t, api)
	o := &Opener{Hub: h, Provider: &HuggingFace{Hub: h}}
	doc, err := open(t, o, "https://huggingface.co/acme/model")
	if err != nil {
		t.Fatal(err)
	}
	wantText(t, string(doc.Body), "Likes: 5", "Downloads: 77", "approved account (manual)", "model.safetensors (3087130976 bytes)", "# The card")
	if doc.Source.Kind != core.KindHubItem {
		t.Errorf("%+v", doc.Source)
	}
	if _, err := open(t, o, "https://huggingface.co/acme/model/resolve/main/model.safetensors"); code(err) != core.CodeUnsupportedType {
		t.Errorf("%v", err)
	}
	for _, r := range api.seen {
		if strings.Contains(r.URL, "/resolve/") {
			t.Errorf("weights were requested: %s", r.URL)
		}
	}
	doc, err = open(t, &DockerHub{Hub: h}, "https://hub.docker.com/_/nginx/tags")
	if err != nil {
		t.Fatal(err)
	}
	wantText(t, string(doc.Body), "# nginx", "Web server", "## Tags (the first 1 of 9)", "| latest |  | 12 bytes | linux/amd64 | sha256:ab |", "# Quick reference")
}

func TestPullRequestCommitAndCompare(t *testing.T) {
	const gh = "https://api.github.com/repos/acme/tool"
	files := `[{"filename":"a.md","status":"modified","additions":1,"deletions":2,"patch":"@@ -1 +1 @@\n+` + "```" + `"}]`
	commit := `{"sha":"` + sha + `","html_url":"u","commit":{"message":"Fix it\n\nBecause","author":{"name":"Ann","date":"2026-01-01"}}`
	api := &fakeAPI{answers: map[string]string{
		gh + "/pulls/8":                                `{"number":8,"title":"Fix","state":"closed","merged_at":"2026-01-02","base":{"label":"acme:main"},"head":{"label":"ann:fix"},"changed_files":4}`,
		gh + "/pulls/8/comments?per_page=100":          `[{"user":{"login":"bob"},"path":"a.md","line":3,"body":"Why?"}]`,
		gh + "/pulls/8/files?per_page=100":             files,
		gh + "/commits/" + sha:                         commit + `,"files":` + files + `}`,
		gh + "/commits/main":                           sha,
		gh + "/commits?per_page=30&sha=main&path=docs": `[` + commit + `}]`,
		gh + "/compare/v1...v2?per_page=100":           `{"status":"ahead","ahead_by":1,"total_commits":2,"commits":[` + commit + `}],"files":` + files + `}`,
		gh + "/releases/latest":                        `{"tag_name":"v2","name":"v2","assets":[{"name":"tool.zip","size":9}]}`,
	}}
	h := newHub(t, api)
	o := &Opener{Hub: h, Provider: &GitHub{Hub: h}}
	for address, want := range map[string][]string{
		"pull/8/files":      {"Merged: 2026-01-02", "ann:fix into acme:main", "bob, a.md:3", "Why?", "- a.md (modified, +1 -2)", "````diff", "the first 1 of 4"},
		"commit/" + sha:     {"# Fix it", "Because", "a.md"},
		"commits/main/docs": {"Path: docs", "Fix it"},
		"compare/v1..v2":    {"Ahead by: 1", "the first 1 of 2", "a.md"},
		"releases/latest":   {"### v2", "tool.zip (9 bytes)"},
	} {
		doc, err := open(t, o, "https://github.com/acme/tool/"+address)
		if err != nil {
			t.Errorf("%s: %v", address, err)
			continue
		}
		wantText(t, string(doc.Body), want...)
	}
}

func TestUnsafeArchives(t *testing.T) {
	files := func(archive []byte, maxBytes int64, maxFiles int) ([]string, error) {
		h := newHub(t, &fakeAPI{archive: archive})
		h.MaxBytes, h.MaxFiles = maxBytes, maxFiles
		o := &Opener{Hub: h, Provider: &GitHub{Hub: h}}
		s, err := o.load(t.Context(), &core.Source{IDs: map[string]string{"repo": "a/b", "commit": sha}})
		if err != nil {
			return nil, err
		}
		defer s.close()
		var names []string
		for _, p := range s.index {
			names = append(names, p.Path+p.Note)
		}
		return names, nil
	}
	got, err := files(tarball(t,
		entry{name: "top/ok.txt", body: "x"},
		entry{name: "top/../../etc/passwd", body: "x"},
		entry{name: "top//etc/passwd", body: "x"},
		entry{name: "/etc/passwd2/../../x", body: "x"},
		entry{name: "top/link", link: "/etc/passwd"},
		entry{name: "top/ok.txt", body: "second"},
		entry{name: "top/new\nline", body: "x"},
	), 1<<20, 100)
	if err != nil || strings.Join(got, "|") != "link"+noteLink+"|ok.txt" {
		t.Errorf("%q %v", got, err)
	}
	if _, err := files(tarball(t, entry{name: "t/a", body: strings.Repeat("0", 1<<20)}), 100_000, 100); code(err) != core.CodeTooLarge {
		t.Errorf("a small archive with large content: %v", err)
	}
	if _, err := files(tarball(t, entry{name: "t/a"}, entry{name: "t/b"}, entry{name: "t/c"}), 1<<20, 2); code(err) != core.CodeTooLarge {
		t.Errorf("too many files: %v", err)
	}
	for _, broken := range [][]byte{nil, []byte("no gzip"), tarball(t, entry{name: "t/a", body: "abc"})[:40]} {
		if _, err := files(broken, 1<<20, 2); err == nil {
			t.Error("a damaged archive was accepted")
		}
	}
}

func TestGlob(t *testing.T) {
	for _, tc := range []struct {
		glob, path string
		want       bool
	}{
		{"", "a/b.go", true},
		{"*.go", "a/b.go", true},
		{"*.go", "a/b.go.txt", false},
		{"**/*.go", "b.go", true},
		{"a/*.go", "a/c/b.go", false},
		{"a/**", "a/c/b.go", true},
		{"/a/b.go", "a/b.go", true},
		{"src/**/x.{go,py}", "src/x.py", true},
		{"src/**/x.{go,py}", "src/1/2/x.go", true},
		{"src/**/x.{go,py}", "src/x.rs", false},
		{"a?.go", "ab.go", true},
		{"a.go", "abgo", false},
		{"ä*.go", "äb.go", true},
	} {
		re, err := compileGlob(tc.glob)
		if err != nil || re.MatchString(tc.path) != tc.want {
			t.Errorf("%q %q: %v", tc.glob, tc.path, err)
		}
	}
	if _, err := compileGlob("{a"); code(err) != core.CodeInvalidArgument {
		t.Errorf("%v", err)
	}
}

func FuzzPack(f *testing.F) {
	var plain bytes.Buffer
	tw := tar.NewWriter(&plain)
	for _, name := range []string{"t/a.txt", "t/../../b", "t/dir/c"} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Size: 3, Mode: 0o600}); err != nil {
			f.Fatal(err)
		}
		_, _ = io.WriteString(tw, "abc")
	}
	_ = tw.Close()
	f.Add(plain.Bytes())
	f.Fuzz(func(t *testing.T, b []byte) {
		var zipped bytes.Buffer
		zw := gzip.NewWriter(&zipped)
		_, _ = zw.Write(b)
		_ = zw.Close()
		file, err := os.CreateTemp(t.TempDir(), "")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = file.Close() }()
		if pack(file, &zipped, 1<<20, 50) != nil {
			return
		}
		s, err := openSnapshot(file)
		if err != nil {
			t.Fatal(err)
		}
		defer s.close()
		for _, p := range s.index {
			if strings.HasPrefix(p.Path, "/") || p.Path == ".." || strings.HasPrefix(p.Path, "../") || strings.Contains(p.Path, "/../") {
				t.Errorf("unsafe name %q", p.Path)
			}
			if p.Note == "" {
				if _, err := s.content(p); err != nil {
					t.Errorf("%s: %v", p.Path, err)
				}
			}
		}
	})
}
