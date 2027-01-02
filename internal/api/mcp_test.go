package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine"
	"github.com/knoellp/owui-research/internal/engine/places"
	"github.com/knoellp/owui-research/internal/store"
)

// storedPage opens every address as the same stored text.
type storedPage struct{ st *store.Store }

func (p storedPage) Open(_ context.Context, url string, _ bool) (*engine.Document, *engine.Failure) {
	if strings.Contains(url, "broken") {
		return nil, &engine.Failure{Error: &core.Error{Code: core.CodeUpstream5xx, HTTPStatus: 500, Message: "the server failed"}}
	}
	body := []byte("first <line>\nsecond line\n")
	src := core.Source{Format: core.FormatText, Kind: core.KindText, Owner: core.OwnerPublic, OriginURL: url, FinalURL: url, CiteURL: url, HTTPStatus: 200, FetchedAt: time.Now()}
	if err := p.st.Put(&src, body); err != nil {
		return nil, &engine.Failure{Error: core.AsError(err)}
	}
	return &engine.Document{Source: src, Body: body}, nil
}

type withKey string

func (k withKey) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(k))
	r.Header.Set("X-Research-User", "user-1") // must have no effect
	return http.DefaultTransport.RoundTrip(r)
}

func mcpServer(t *testing.T, maps bool) (*httptest.Server, *store.Store) {
	t.Helper()
	tl, st := newTools(t)
	if maps {
		tl.Places = &places.Maps{Fetch: fakeMaps{}}
	}
	loader := &Loader{Engine: storedPage{st}, Budget: 24000, Concurrency: 1, Deadline: time.Second, Tools: true, Metrics: tl.Metrics, Log: tl.Log}
	srv := httptest.NewServer(New(Options{Log: slog.New(slog.DiscardHandler), MCP: &MCP{Key: "mcp-key", Tools: tl, Loader: loader, Version: "v1"}}))
	t.Cleanup(srv.Close)
	return srv, st
}

func connect(t *testing.T, srv *httptest.Server, key string) (*mcp.ClientSession, error) {
	t.Helper()
	return mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: srv.URL + "/mcp", HTTPClient: &http.Client{Transport: withKey(key)},
	}, nil)
}

func callMCP(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	r, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return r.Content[0].(*mcp.TextContent).Text, r.IsError
}

func TestMCP(t *testing.T) {
	srv, st := mcpServer(t, false)
	s, err := connect(t, srv, "mcp-key")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()

	list, err := s.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
		schema, _ := tool.InputSchema.(map[string]any)
		if tool.Description == "" || tool.Title == "" || len(tool.Description) > 600 || schema["type"] != "object" || schema["properties"] == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%+v", tool)
		}
	}
	slices.Sort(names)
	if want := []string{"fetch_url", "find_in_source", "read_source", "search_hub", "search_science"}; !slices.Equal(names, want) {
		t.Errorf("tools %v, want %v", names, want)
	}

	text, failed := callMCP(t, s, "fetch_url", map[string]any{"url": "https://a.example/x"})
	_, rest, _ := strings.Cut(text, "source=")
	id, _, _ := strings.Cut(rest, " ")
	if failed || !strings.HasPrefix(id, "src_") || !strings.Contains(text, "first <line>") {
		t.Fatalf("%t %s", failed, text)
	}
	if text, failed = callMCP(t, s, "find_in_source", map[string]any{"source_id": id, "query": "<LINE>"}); failed || !strings.Contains(text, `"line":"first <line>"`) {
		t.Errorf("%t %s", failed, text)
	}
	if text, failed = callMCP(t, s, "read_source", map[string]any{"source_id": id, "start": 2}); failed || !strings.Contains(text, "second line") {
		t.Errorf("%t %s", failed, text)
	}

	private := addSource(t, st, core.FormatText, "user-1", "secret")
	for _, tt := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"fetch_url", map[string]any{"url": "https://broken.example/"}, "ERROR upstream_5xx"},
		{"fetch_url", nil, "url is required"},
		{"fetch_url", map[string]any{"uri": "x"}, "unknown parameter"},
		{"read_source", map[string]any{"source_id": private}, "not_found"},
		{"find_in_source", map[string]any{"source_id": id}, "query is required"},
	} {
		if text, failed := callMCP(t, s, tt.name, tt.args); !failed || !strings.Contains(text, tt.want) {
			t.Errorf("%s %v: %t %s", tt.name, tt.args, failed, text)
		}
	}
}

func TestMCPOffersEveryDocumentedTool(t *testing.T) {
	srv, _ := mcpServer(t, true)
	s, err := connect(t, srv, "mcp-key")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if text, failed := callMCP(t, s, "search_places", map[string]any{"query": "bakery"}); failed || !strings.Contains(text, "Good Bread") {
		t.Errorf("%t %s", failed, text)
	}
}

func TestMCPNeedsTheKey(t *testing.T) {
	srv, _ := mcpServer(t, false)
	for _, key := range []string{"", "tools-key"} {
		if _, err := connect(t, srv, key); err == nil {
			t.Errorf("connected with key %q", key)
		}
	}
	// Without a key of its own, the endpoint does not exist.
	tl, _ := newTools(t)
	rec := httptest.NewRecorder()
	New(Options{MCP: &MCP{Tools: tl}}).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/mcp", nil))
	if rec.Code != http.StatusNotFound {
		t.Error(fmt.Sprint("status ", rec.Code, " without a configured key"))
	}
}
