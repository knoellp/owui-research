package api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/obs"
	"github.com/knoellp/owui-research/internal/reader"
	"github.com/knoellp/owui-research/internal/store"
)

func newTools(t *testing.T) (*Tools, *store.Store) {
	t.Helper()
	log := slog.New(slog.DiscardHandler)
	st, err := store.Open(store.Options{Dir: t.TempDir(), MaxBytes: 1 << 26, MemoryBytes: 1 << 20, TTL: time.Hour, Log: log})
	if err != nil {
		t.Fatal(err)
	}
	return &Tools{
		Key: "tools-key", Sources: st, ReadLimits: reader.Limits{Default: 12000, Max: 40000}, MaxMatches: 20,
		Deadline: time.Second, Metrics: obs.NewMetrics(), Log: log,
	}, st
}

func addSource(t *testing.T, st *store.Store, f core.Format, owner, body string) string {
	t.Helper()
	src := &core.Source{Format: f, Kind: f.Kind(), Owner: owner, CiteURL: "https://a.example/x", FetchedAt: time.Now()}
	if err := st.Put(src, []byte(body)); err != nil {
		t.Fatal(err)
	}
	return src.ID
}

// call uses HTTP like Open WebUI.
func call(t *testing.T, tl *Tools, user, name, args string) map[string]any {
	t.Helper()
	mux := http.NewServeMux()
	tl.register(mux)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/tools/"+name, strings.NewReader(args))
	req.Header.Set("Authorization", "Bearer tools-key")
	req.Header.Set("X-Research-User", user)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func errorCode(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

func TestReadAndFind(t *testing.T) {
	tl, st := newTools(t)
	var items []string
	for i := range 50000 {
		items = append(items, fmt.Sprintf(`{"id":%d,"name":"record number %d","text":"%s"}`, i, i, strings.Repeat("x", 60)))
	}
	id := addSource(t, st, core.FormatJSON, core.OwnerPublic, `{"results":[`+strings.Join(items, ",")+`]}`)

	out := call(t, tl, "", "find_in_source", fmt.Sprintf(`{"source_id":%q,"query":"RECORD number 43210"}`, id))
	if out["total_matches"] != 1.0 {
		t.Fatalf("%v", out)
	}
	m := out["matches"].([]any)[0].(map[string]any)
	if m["record"] != 43211.0 || m["cite_url"] != "https://a.example/x" {
		t.Errorf("%v", m)
	}
	out = call(t, tl, "", "read_source", fmt.Sprintf(`{"source_id":%q,"start":"43211","end":43212.0,"unit":null}`, id))
	var got []struct{ ID int }
	if err := json.Unmarshal([]byte(out["content"].(string)), &got); err != nil || len(got) != 2 || got[0].ID != 43210 {
		t.Errorf("%v %v", got, err)
	}
	if out["total"] != 50000.0 || out["has_more"] != true || out["kind"] != "json" {
		t.Errorf("%v", out)
	}
}

func TestOwnership(t *testing.T) {
	tl, st := newTools(t)
	private, public := addSource(t, st, core.FormatText, "user-1", "a"), addSource(t, st, core.FormatText, core.OwnerPublic, "b")
	for _, tt := range []struct{ user, id, code string }{
		{"user-1", private, ""}, {"user-2", private, "not_found"}, {"", private, "not_found"}, {"{{USER_ID}}", private, "not_found"},
		{"public", private, "not_found"}, {"", public, ""}, {"user-2", public, ""},
	} {
		for _, name := range []string{"read_source", "find_in_source"} {
			if got := errorCode(call(t, tl, tt.user, name, fmt.Sprintf(`{"source_id":%q%s}`, tt.id, map[bool]string{true: `,"query":"x"`}[name == "find_in_source"]))); got != tt.code {
				t.Errorf("%s as %q: %q, want %q", name, tt.user, got, tt.code)
			}
		}
	}
}

func TestToolErrors(t *testing.T) {
	tl, st := newTools(t)
	id := addSource(t, st, core.FormatText, core.OwnerPublic, "a\nb\n")
	for _, tt := range []struct{ name, args, code, message string }{
		{"read_source", `{}`, "invalid_argument", "source_id is required"},
		{"read_source", ``, "invalid_argument", "source_id is required"},
		{"read_source", `{"source_id":"src_nope"}`, "not_found", "fetch_url"},
		{"read_source", `{"source_id":"../../x"}`, "not_found", ""},
		{"read_source", `{"source_id":1}`, "invalid_argument", "source_id must be"},
		{"read_source", `{"source_id":"` + id + `","unit":"words"}`, "invalid_argument", "lines, records, pages"},
		{"read_source", `{"source_id":"` + id + `","start":"x"}`, "invalid_argument", "integers"},
		{"read_source", `{"source_id":"` + id + `","start":9}`, "invalid_argument", "2 lines"},
		{"read_source", `{"source_id":"` + id + `","limit":9}`, "invalid_argument", `"limit"`},
		{"read_source", `[1`, "invalid_argument", ""},
		{"find_in_source", `{"source_id":"` + id + `"}`, "invalid_argument", "query is required"},
		{"find_in_source", `{"source_id":"` + id + `","query":"(","regex":"true"}`, "invalid_argument", "RE2"},
		{"find_in_source", `{"source_id":"` + id + `","query":"` + strings.Repeat("x", 501) + `"}`, "invalid_argument", "longer"},
	} {
		out := call(t, tl, "", tt.name, tt.args)
		e, _ := out["error"].(map[string]any)
		if errorCode(out) != tt.code || !strings.Contains(fmt.Sprint(e["message"]), tt.message) {
			t.Errorf("%s %s: %v", tt.name, tt.args, out)
		}
	}
	if out := call(t, tl, "", "find_in_source", `{"source_id":"`+id+`","query":"(","context":0}`); fmt.Sprint(out["matches"]) != "[]" {
		t.Errorf("%v", out)
	}
}

func TestToolsNeedTheKey(t *testing.T) {
	tl, _ := newTools(t)
	mux := http.NewServeMux()
	tl.register(mux)
	for _, target := range []string{"GET /openapi.json", "POST /tools/read_source"} {
		method, path, _ := strings.Cut(target, " ")
		req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
		req.Header.Set("Authorization", "Bearer loader-key")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != 401 {
			t.Errorf("%s: status %d", target, rec.Code)
		}
	}
}

func jsonNames(v any) []string {
	var out []string
	for f := range reflect.TypeOf(v).Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// TestOpenAPIMatchesHandlers compares names, parameters and result fields.
func TestOpenAPIMatchesHandlers(t *testing.T) {
	tl, _ := newTools(t)
	checkOpenAPI(t, openAPI, "/tools/", tl.tools())
}

func checkOpenAPI(t *testing.T, document []byte, prefix string, tools map[string]tool) {
	t.Helper()
	type schema struct {
		Required   []string
		Properties map[string]struct {
			Description string
			Type        string
		}
	}
	type content struct {
		Content map[string]struct{ Schema schema }
	}
	var doc struct {
		Paths map[string]map[string]struct {
			OperationID string
			Description string
			RequestBody content
			Responses   map[string]content
		}
	}
	if err := json.Unmarshal(document, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Paths) != len(tools) {
		t.Errorf("%d documented tools, %d handlers", len(doc.Paths), len(tools))
	}
	for path, ops := range doc.Paths {
		op := ops["post"]
		h, ok := tools[op.OperationID]
		if !ok || path != prefix+op.OperationID {
			t.Errorf("%s: no handler for %q", path, op.OperationID)
			continue
		}
		in := op.RequestBody.Content["application/json"].Schema
		if got, want := slices.Sorted(maps.Keys(in.Properties)), jsonNames(h.in); !slices.Equal(got, want) {
			t.Errorf("%s: parameters %v, handler has %v", path, got, want)
		}
		if len(in.Properties) > 7 || len(in.Required) == 0 || len(in.Required) > 2 || len(op.Description) > 600 {
			t.Errorf("%s: too large: %d parameters, %d required, %d characters", path, len(in.Properties), len(in.Required), len(op.Description))
		}
		for name, p := range in.Properties {
			if p.Description == "" || p.Type == "" {
				t.Errorf("%s: %s has no description or type", path, name)
			}
		}
		out := slices.Sorted(maps.Keys(op.Responses["200"].Content["application/json"].Schema.Properties))
		want := append(jsonNames(h.out), "error")
		slices.Sort(want)
		if !slices.Equal(out, want) {
			t.Errorf("%s: result %v, handler has %v", path, out, want)
		}
	}
}
