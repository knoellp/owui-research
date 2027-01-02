package api

import (
	"bytes"
	"context"
	_ "embed" // for the OpenAPI document
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/knoellp/owui-research/internal/config"
	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine/hub"
	"github.com/knoellp/owui-research/internal/engine/places"
	"github.com/knoellp/owui-research/internal/engine/science"
	"github.com/knoellp/owui-research/internal/obs"
	"github.com/knoellp/owui-research/internal/reader"
)

//go:embed openapi.json
var openAPI []byte

const (
	maxQueryChars     = 500
	maxSearchChars    = 2000
	maxMatches        = 100
	maxContext        = 20
	defaultContext    = 2
	maxFindCharacters = 30000
)

// Sources gives access to stored sources.
type Sources interface {
	Get(id, owner string) (*core.Source, error)
	Body(src *core.Source) ([]byte, error)
}

// Repository gives access to all files of a source of kind repo.
type Repository interface {
	Read(ctx context.Context, src *core.Source, loc core.Locator, limits reader.Limits) (*core.Slice, error)
	Find(ctx context.Context, src *core.Source, q core.FindQuery) ([]core.Match, int, error)
}

// Tools implements the tool API.
type Tools struct {
	Key        config.Secret
	Sources    Sources
	ReadLimits reader.Limits
	MaxMatches int                   // default of find_in_source
	Science    []science.Searcher    // the first one is the default
	Hub        []hub.Searcher        // the first one is the default
	Repos      map[string]Repository // by host
	Places     *places.Maps          // nil disables search_places
	Deadline   time.Duration
	Metrics    *obs.Metrics
	Log        *slog.Logger
}

// tool is a function that knows nothing about HTTP.
type tool struct {
	call func(ctx context.Context, who core.Principal, args []byte) (any, error)
	// in and out are zero values for checking the OpenAPI document.
	in, out any
}

func (t *Tools) tools() map[string]tool {
	tools := map[string]tool{
		"read_source":    newTool(t.readSource),
		"find_in_source": newTool(t.findInSource),
		"search_science": newTool(t.searchScience),
		"search_hub":     newTool(t.searchHub),
	}
	if t.Places != nil {
		tools["search_places"] = newTool(t.searchPlaces)
	}
	return tools
}

func newTool[In, Out any](f func(context.Context, core.Principal, In) (*Out, error)) tool {
	var in In
	var out Out
	return tool{in: in, out: out, call: func(ctx context.Context, who core.Principal, args []byte) (any, error) {
		var in In
		if err := decodeArgs(args, &in); err != nil {
			return nil, err
		}
		return f(ctx, who, in)
	}}
}

func decodeArgs(args []byte, in any) error {
	d := json.NewDecoder(bytes.NewReader(args))
	d.DisallowUnknownFields()
	err := d.Decode(in)
	if err == nil || errors.Is(err, io.EOF) {
		return nil
	}
	if e, ok := errors.AsType[*core.Error](err); ok {
		return e
	}
	if e, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		return core.Invalid(fmt.Sprintf("%s must be of type %s", e.Field, e.Type))
	}
	if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		return core.Invalid("unknown parameter " + name)
	}
	return core.Invalid("the arguments are not a valid JSON object")
}

// register adds the routes.
func (t *Tools) register(mux *http.ServeMux) {
	document := t.document()
	mux.HandleFunc("GET /openapi.json", func(w http.ResponseWriter, r *http.Request) {
		if !t.allow(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(document)
	})
	for name, tl := range t.tools() {
		mux.HandleFunc("POST /tools/"+name, func(w http.ResponseWriter, r *http.Request) {
			if t.allow(w, r) {
				t.serve(w, r, name, tl)
			}
		})
	}
}

func (t *Tools) allow(w http.ResponseWriter, r *http.Request) bool {
	if authorized(r, t.Key) {
		return true
	}
	w.Header().Set("WWW-Authenticate", "Bearer")
	writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing or wrong API key"})
	return false
}

// serve always answers with HTTP 200, because Open WebUI turns an error
// status into an exception without the explanation.
func (t *Tools) serve(w http.ResponseWriter, r *http.Request, name string, tl tool) {
	result, _ := t.run(r.Context(), name, func(ctx context.Context) (any, error) {
		args, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBytes))
		if err != nil {
			return nil, core.Invalid("the request body is too large or incomplete")
		}
		return tl.call(ctx, principal(r), args)
	})
	writeJSON(w, http.StatusOK, result)
}

// run calls a tool with a deadline and counts the call. An error becomes the
// result.
func (t *Tools) run(ctx context.Context, name string, call func(context.Context) (any, error)) (result any, failed bool) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, t.Deadline)
	defer cancel()
	outcome := "ok"
	result, err := func() (result any, err error) {
		defer func() {
			if p := recover(); p != nil {
				t.Log.ErrorContext(ctx, "panic in a tool", "tool", name, "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
				result, err = nil, &core.Error{Code: core.CodeInternal, Message: "unexpected error"}
			}
		}()
		return call(ctx)
	}()
	if err != nil {
		e := core.AsError(err)
		outcome, result, failed = string(e.Code), errorEnvelope(e), true
	}
	t.Metrics.Add("owui_research_tool_calls_total", "Tool calls.", 1, "tool", name, "outcome", outcome)
	t.Metrics.Observe("owui_research_tool_duration_seconds", "Time to answer a tool call.", time.Since(start).Seconds())
	return result, failed
}

type toolError struct {
	Code       core.Code `json:"code"`
	HTTPStatus int       `json:"http_status,omitempty"`
	Message    string    `json:"message"`
	Retryable  bool      `json:"retryable"`
	RetryAfter int       `json:"retry_after_seconds,omitempty"`
}

func errorEnvelope(e *core.Error) map[string]toolError {
	out := toolError{Code: e.Code, HTTPStatus: e.HTTPStatus, Message: e.Message, RetryAfter: int(e.RetryAfter.Seconds())}
	switch e.Code {
	case core.CodeRateLimited, core.CodeUpstream5xx, core.CodeTimeout, core.CodeConnect, core.CodeDNS:
		out.Retryable = true
	}
	return map[string]toolError{"error": out}
}

var contextID = regexp.MustCompile(`^[A-Za-z0-9._:@/-]{1,200}$`)

// principal reads the context headers. A missing or unresolved value, such as
// {{USER_ID}}, means that the caller is not known.
func principal(r *http.Request) core.Principal {
	value := func(name string) string {
		if v := r.Header.Get(name); contextID.MatchString(v) {
			return v
		}
		return ""
	}
	return core.Principal{UserID: value("X-Research-User"), ChatID: value("X-Research-Chat"), ModelID: value("X-Research-Model")}
}

// number accepts what models send for an integer: 3, 3.0, "3", "" and null.
type number int

func (n *number) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(strings.Trim(string(b), `"`))
	if s == "" || s == "null" {
		*n = 0
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f != float64(int(f)) || f < -1e9 || f > 1e9 {
		return core.Invalid("numbers must be integers, got " + clipArg(s))
	}
	*n = number(f)
	return nil
}

// flag accepts true, "true", "" and null.
type flag bool

func (f *flag) UnmarshalJSON(b []byte) error {
	switch strings.ToLower(strings.Trim(string(b), `"`)) {
	case "true", "1":
		*f = true
	case "false", "0", "", "null":
		*f = false
	default:
		return core.Invalid("a boolean must be true or false")
	}
	return nil
}

func clipArg(s string) string {
	if r := []rune(s); len(r) > 60 {
		return string(r[:60]) + "..."
	}
	return s
}

func (t *Tools) source(who core.Principal, id string) (*core.Source, []byte, error) {
	if id == "" {
		return nil, nil, core.Invalid("source_id is required; it is in the first line of a fetch_url result (source=src_...)")
	}
	src, err := t.Sources.Get(strings.TrimPrefix(strings.TrimSpace(id), "source="), who.UserID)
	var body []byte
	if err == nil {
		body, err = t.Sources.Body(src)
	}
	if err != nil {
		if core.AsError(err).Code == core.CodeNotFound {
			return nil, nil, &core.Error{Code: core.CodeNotFound, Message: "unknown or expired source_id; open the URL again with fetch_url"}
		}
		return nil, nil, err
	}
	return src, body, nil
}

// repository returns nil for a source that is not a repository.
func (t *Tools) repository(src *core.Source) Repository {
	if src.Kind != core.KindRepo {
		return nil
	}
	return t.Repos[src.IDs["host"]]
}

type readArgs struct {
	SourceID string `json:"source_id"`
	Path     string `json:"path"`
	Section  string `json:"section"`
	Unit     string `json:"unit"`
	Start    number `json:"start"`
	End      number `json:"end"`
}

type readResult struct {
	Content string       `json:"content"`
	Locator core.Locator `json:"locator"`
	Total   int          `json:"total"`
	HasMore bool         `json:"has_more"`
	Note    string       `json:"note,omitempty"`
	CiteURL string       `json:"cite_url"`
	Kind    core.Kind    `json:"kind"`
}

func (t *Tools) readSource(ctx context.Context, who core.Principal, a readArgs) (*readResult, error) {
	switch a.Unit {
	case "", core.UnitLines, core.UnitRecords, core.UnitPages:
	default:
		return nil, core.Invalid("unit must be one of: lines, records, pages")
	}
	src, body, err := t.source(who, a.SourceID)
	if err != nil {
		return nil, err
	}
	loc := core.Locator{Path: a.Path, Section: a.Section, Unit: a.Unit, Start: int(a.Start), End: int(a.End)}
	var s *core.Slice
	if repo := t.repository(src); repo != nil && a.Path != "" {
		s, err = repo.Read(ctx, src, loc, t.ReadLimits)
	} else {
		s, err = reader.Read(src, body, loc, t.ReadLimits)
	}
	if err != nil {
		return nil, err
	}
	return &readResult{
		Content: s.Text, Locator: s.Locator, Total: s.Total, HasMore: s.More, Note: s.Note, CiteURL: s.CiteURL, Kind: src.Kind,
	}, nil
}

type findArgs struct {
	SourceID   string  `json:"source_id"`
	Query      string  `json:"query"`
	PathGlob   string  `json:"path_glob"`
	Regex      flag    `json:"regex"`
	Context    *number `json:"context"`
	MaxMatches number  `json:"max_matches"`
}

type findMatch struct {
	Locator core.Locator `json:"locator"`
	Record  int          `json:"record,omitempty"`
	Line    string       `json:"line"`
	Before  string       `json:"before,omitempty"`
	After   string       `json:"after,omitempty"`
	CiteURL string       `json:"cite_url"`
}

type findResult struct {
	Matches []findMatch `json:"matches"`
	Total   int         `json:"total_matches"`
	Kind    core.Kind   `json:"kind"`
}

func (t *Tools) findInSource(ctx context.Context, who core.Principal, a findArgs) (*findResult, error) {
	if strings.TrimSpace(a.Query) == "" {
		return nil, core.Invalid("query is required")
	}
	if len([]rune(a.Query)) > maxQueryChars {
		return nil, core.Invalid(fmt.Sprintf("query is longer than %d characters", maxQueryChars))
	}
	expr := "(?i)" + regexp.QuoteMeta(a.Query)
	if a.Regex {
		expr = a.Query
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, core.Invalid("query is not a valid RE2 expression: " + clipArg(strings.TrimPrefix(err.Error(), "error parsing regexp: ")))
	}
	q := core.FindQuery{Pattern: re, PathGlob: a.PathGlob, Context: defaultContext, Max: t.MaxMatches}
	if a.Context != nil {
		q.Context = min(max(int(*a.Context), 0), maxContext)
	}
	if a.MaxMatches > 0 {
		q.Max = min(int(a.MaxMatches), maxMatches)
	}
	src, body, err := t.source(who, a.SourceID)
	if err != nil {
		return nil, err
	}
	var matches []core.Match
	total := 0
	if repo := t.repository(src); repo != nil {
		matches, total, err = repo.Find(ctx, src, q)
	} else {
		matches, total, err = reader.Find(src, body, q)
	}
	if err != nil {
		return nil, err
	}
	out := &findResult{Matches: []findMatch{}, Total: total, Kind: src.Kind}
	used := 0
	for _, m := range matches {
		used += len(m.Text) + len(m.Before) + len(m.After)
		if used > maxFindCharacters && len(out.Matches) > 0 {
			break // total_matches shows that there are more
		}
		out.Matches = append(out.Matches, findMatch{
			Locator: m.Locator, Record: m.Record, Line: m.Text, Before: m.Before, After: m.After, CiteURL: m.CiteURL,
		})
	}
	return out, nil
}
