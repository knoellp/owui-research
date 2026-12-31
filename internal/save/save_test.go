package save

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/knoellp/owui-research/internal/core"
)

type fakeSources map[string]*core.Source

func (f fakeSources) Get(id, owner string) (*core.Source, error) {
	if s := f[id]; s != nil && (s.Owner == core.OwnerPublic || s.Owner == owner) {
		return s, nil
	}
	return nil, &core.Error{Code: core.CodeNotFound, Message: "unknown"}
}

func (f fakeSources) Body(s *core.Source) ([]byte, error) { return []byte("content of " + s.ID), nil }

// fakeUI behaves like Open WebUI 0.14. The token of a user is "token-" and
// the id.
type fakeUI struct {
	t         *testing.T
	mu        sync.Mutex
	forbidden bool // no permission workspace.knowledge
	bases     []knowledge
	files     map[string]string // id to content
	names     map[string]string
	linked    map[string][]string
}

func (f *fakeUI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	user, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer token-")
	fail := func(status int, detail string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"detail": detail})
	}
	if !ok {
		fail(401, "Invalid token")
		return
	}
	switch {
	case r.URL.Path == "/ui/api/v1/knowledge/":
		// One per page, and everything is visible to everyone.
		page := 0
		_, _ = fmt.Sscan(r.URL.Query().Get("page"), &page)
		items := []knowledge{}
		if page <= len(f.bases) {
			items = f.bases[page-1 : page]
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "total": len(f.bases)})
	case r.URL.Path == "/ui/api/v1/knowledge/create":
		if f.forbidden {
			fail(401, "You do not have permission")
			return
		}
		var in struct{ Name string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		k := knowledge{ID: fmt.Sprintf("kb%d", len(f.bases)), UserID: user, Name: in.Name}
		f.bases = append(f.bases, k)
		_ = json.NewEncoder(w).Encode(k)
	case r.URL.Path == "/ui/api/v1/files/":
		if r.URL.RawQuery != "process=true&process_in_background=false" {
			f.t.Errorf("query %s", r.URL.RawQuery)
		}
		file, h, err := r.FormFile("file")
		if err != nil {
			f.t.Error(err)
			return
		}
		b, _ := io.ReadAll(file)
		id := fmt.Sprintf("file%d", len(f.files))
		f.files[id], f.names[id] = string(b), h.Filename
		_ = json.NewEncoder(w).Encode(map[string]string{"id": id, "user_id": user})
	case strings.HasSuffix(r.URL.Path, "/file/add"):
		var in struct {
			ID string `json:"file_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if strings.Contains(f.files[in.ID], "src_bad") {
			fail(400, "cannot process, sent with "+r.Header.Get("Authorization"))
			return
		}
		kb := strings.Split(r.URL.Path, "/")[5]
		f.linked[kb] = append(f.linked[kb], in.ID)
		_, _ = io.WriteString(w, "{}")
	default:
		f.t.Errorf("unexpected endpoint %s", r.URL.Path)
	}
}

func setup(t *testing.T, limit int) (*Saver, *fakeUI, *bytes.Buffer, Options) {
	t.Helper()
	ui := &fakeUI{t: t, files: map[string]string{}, names: map[string]string{}, linked: map[string][]string{}}
	srv := httptest.NewServer(ui)
	t.Cleanup(srv.Close)
	base, err := url.Parse(srv.URL + "/ui/")
	if err != nil {
		t.Fatal(err)
	}
	sources := fakeSources{}
	for _, id := range []string{"src_a", "src_b", "src_c", "src_bad", "src_same"} {
		sha := id
		if id == "src_same" {
			sha = "src_a"
		}
		sources[id] = &core.Source{ID: id, SHA256: sha, Owner: core.OwnerPublic, Title: "Title: of/" + id, Format: core.FormatMarkdown,
			CiteURL: "https://a.example/" + id, FetchedAt: time.Unix(0, 0), IDs: map[string]string{"doi": "10.1/x", "commit": "c0"}}
	}
	sources["src_private"] = &core.Source{ID: "src_private", Owner: "anna", SHA256: "p"}
	logs := &bytes.Buffer{}
	o := Options{BaseURL: base, Knowledge: "Research Inbox", MaxPerChat: limit, Journal: filepath.Join(t.TempDir(), "log", "saves.jsonl"),
		Sources: sources, Log: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return s, ui, logs, o
}

func code(err error) core.Code {
	if err == nil {
		return ""
	}
	return core.AsError(err).Code
}

var anna, ben = core.Principal{UserID: "anna", ChatID: "c1"}, core.Principal{UserID: "ben", ChatID: "c2"}

func TestEveryUserHasAnInbox(t *testing.T) {
	s, ui, logs, o := setup(t, 10)
	ui.bases = []knowledge{{ID: "shared", UserID: "carl", Name: "Research Inbox"}, {ID: "other", UserID: "anna", Name: "Notes"}}
	r, err := s.Save(t.Context(), "token-anna", anna, "source=src_a", "")
	if err != nil || r.File != "Title of src_a.md" || r.Knowledge != "Research Inbox" {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := s.Save(t.Context(), "token-ben", ben, "src_a", "Mein Käse \"x\"\r\nY: z"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(t.Context(), "token-anna", anna, "src_b", ""); err != nil {
		t.Fatal(err)
	}
	if len(ui.bases) != 4 || len(ui.linked["kb2"]) != 2 || len(ui.linked["kb3"]) != 1 || len(ui.linked["shared"])+len(ui.linked["other"]) != 0 {
		t.Errorf("%+v %+v", ui.bases, ui.linked)
	}
	if n := ui.names["file1"]; n != "Mein Käse x Y z.md" {
		t.Errorf("%q", n)
	}
	for _, w := range []string{"# Title: of/src_a\n", "- Source: https://a.example/src_a\n", "- Fetched: 1970-01-01T00:00:00Z\n", "- DOI: 10.1/x\n", "- Commit: c0\n", "- Source id: src_a\n", "\ncontent of src_a\n"} {
		if !strings.Contains(ui.files["file0"], w) {
			t.Errorf("missing %q in %s", w, ui.files["file0"])
		}
	}

	// Duplicates are recognised after a restart too, and only within an inbox.
	again, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	r, err = again.Save(t.Context(), "token-anna", anna, "src_same", "")
	if err != nil || r.File != "Title of src_a.md" || r.Note == "" || len(ui.files) != 3 {
		t.Errorf("%+v %v", r, err)
	}
	ui.bases[2].Name = "Renamed"
	if r, err = again.Save(t.Context(), "token-anna", anna, "src_same", ""); err != nil || r.Note != "" {
		t.Errorf("a new inbox does not have the content yet: %+v %v", r, err)
	}
	if strings.Contains(logs.String(), "token-") || strings.Contains(logs.String(), "content of") || !strings.Contains(logs.String(), "source_id=src_a") {
		t.Errorf("log: %s", logs)
	}
}

func TestRefusals(t *testing.T) {
	s, ui, logs, _ := setup(t, 1)
	for name, tc := range map[string]struct {
		token  string
		who    core.Principal
		source string
		code   core.Code
		text   string
	}{
		"no user":        {"token-anna", core.Principal{}, "src_a", core.CodeAccessRestricted, "X-Research-User"},
		"no source":      {"token-anna", anna, " ", core.CodeInvalidArgument, "source_id"},
		"foreign source": {"token-ben", ben, "src_private", core.CodeNotFound, "fetch_url"},
		"bad token":      {"wrong", anna, "src_a", core.CodeAccessRestricted, "does not accept"},
		"other user":     {"token-ben", anna, "src_a", core.CodeAccessRestricted, "does not belong"},
		"not processed":  {"token-anna", anna, "src_bad", core.CodeBackend, "sent with Bearer [token]"},
	} {
		if _, err := s.Save(t.Context(), tc.token, tc.who, tc.source, ""); code(err) != tc.code || !strings.Contains(err.Error(), tc.text) || strings.Contains(err.Error(), "token-") {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, files := range ui.linked {
		if len(files) > 0 {
			t.Errorf("something was saved: %v", ui.linked)
		}
	}
	if _, err := s.Save(t.Context(), "token-anna", anna, "src_a", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(t.Context(), "token-anna", anna, "src_b", ""); code(err) != core.CodeAccessRestricted || !strings.Contains(err.Error(), "limit of 1") {
		t.Errorf("%v", err)
	}
	if _, err := s.Save(t.Context(), "token-anna", core.Principal{UserID: "anna", ChatID: "c9"}, "src_b", ""); err != nil {
		t.Errorf("another chat: %v", err)
	}
	ui.forbidden = true
	if _, err := s.Save(t.Context(), "token-carl", core.Principal{UserID: "carl"}, "src_a", ""); code(err) != core.CodeAccessRestricted || !strings.Contains(err.Error(), "workspace.knowledge") {
		t.Errorf("%v", err)
	}
	if strings.Contains(logs.String(), "token-") {
		t.Errorf("log: %s", logs)
	}
}

func TestConcurrentSavesShareOneInbox(t *testing.T) {
	s, ui, _, _ := setup(t, 10)
	var wg sync.WaitGroup
	for _, id := range []string{"src_a", "src_b", "src_c", "src_same"} {
		wg.Go(func() {
			if _, err := s.Save(t.Context(), "token-anna", anna, id, ""); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if len(ui.bases) != 1 || len(ui.linked["kb0"]) != 3 {
		t.Errorf("%+v %+v", ui.bases, ui.linked)
	}
}

func TestRedirectsAndTimeouts(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the token left Open WebUI") }))
	defer other.Close()
	srv := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	base, _ := url.Parse(srv.URL)
	if _, err := newWebUI(base).inbox(t.Context(), "token-anna", "anna", "x"); code(err) != core.CodeBackend {
		t.Errorf("%v", err)
	}
	srv.Close()
	if _, err := newWebUI(base).inbox(t.Context(), "token-anna", "anna", "x"); code(err) != core.CodeBackend {
		t.Errorf("%v", err)
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(errors.New("late"))
	if _, err := newWebUI(base).inbox(ctx, "token-anna", "anna", "x"); code(err) != core.CodeTimeout {
		t.Errorf("%v", err)
	}
}

func TestStructuredContentIsFenced(t *testing.T) {
	got := string(render(&core.Source{Format: core.FormatJSON, CiteURL: "u"}, "", []byte("{\"a\":\"```\"}")))
	if !strings.HasPrefix(got, "# u\n") || !strings.HasSuffix(got, "````json\n{\"a\":\"```\"}\n````\n") {
		t.Error(got)
	}
	if n := fileName("", &core.Source{CiteURL: "https://a.example/x?y=1"}); n != "a.example x y 1.md" {
		t.Error(n)
	}
	if n := fileName("../..", &core.Source{ID: "src_a"}); n != "src_a.md" {
		t.Error(n)
	}
}
