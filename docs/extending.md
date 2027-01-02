# Extending the service

Four small interfaces cover most additions. All of them work with `core.Source`, an immutable copy of something that was fetched.

| You want to | Implement | Register it in |
| --- | --- | --- |
| open the URLs of a service through its API | `engine.Opener` | `Openers` in `cmd/owui-research/main.go` |
| search scholarly literature | `science.Searcher` | `Science` |
| search another kind of platform | `hub.Searcher` | `Hub` |
| support a code platform with repositories | `hub.Provider` and `hub.Searcher` | the list of providers |

A new searcher needs no new tool: it becomes another value of `source` in `search_science` or of `host` in `search_hub`. Add the value to the description of that parameter in `internal/api/openapi.json`.

A new tool is a function in `internal/api`, an entry in `Tools.tools` and its description in `internal/api/openapi.json`. The MCP server takes names, descriptions and parameters from that document, so the tool appears there as well.

A new format of content is read by a function in `internal/reader`; `Read`, `Find` and `Overview` choose it by `Source.Format`.

## Rules

- Check the API in its own documentation or with real requests, and add a line with the source to [assumptions.md](assumptions.md).
- Fetch through the client you are given. It checks targets, limits rates and sizes, and is the only place that retries.
- A credential goes into the `Header` of a request to the host it belongs to, and only over HTTPS. The client drops it when a redirect leads elsewhere.
- Sources are public for everyone who uses the service. Never store something that only a configured token may see.
- Return a `core.Error` with a code from `internal/core`. Its message is read by a model: say what to do next.
- Never return empty content.
- Tests use recorded or shortened answers and no network. Real requests belong into `cmd/owui-research/live_test.go`.

## Example: an opener

This opens `https://rfc.example/rfc9110` as Markdown from an API.

```go
type RFC struct{ Fetch engine.Fetcher }

var number = regexp.MustCompile(`^/rfc(\d+)/?$`)

// Match returns the address under which the content is stored and cited, so
// all variants of a URL have to lead to the same one.
func (r *RFC) Match(u *url.URL) (string, bool) {
	m := number.FindStringSubmatch(u.Path)
	if u.Host != "rfc.example" || m == nil {
		return "", false
	}
	return "https://rfc.example/rfc" + m[1], true
}

func (r *RFC) Open(ctx context.Context, address string) (*engine.Document, error) {
	resp, err := r.Fetch.Get(ctx, address+".json")
	if err != nil {
		return nil, err
	}
	var doc struct{ Title, Text string }
	if err := json.Unmarshal(resp.Body, &doc); err != nil {
		return nil, &core.Error{Code: core.CodeUpstream5xx, Message: "unexpected answer from the API", Err: err}
	}
	return &engine.Document{
		Body:   []byte("# " + doc.Title + "\n\n" + doc.Text),
		Source: core.Source{Kind: core.KindText, Format: core.FormatMarkdown, Title: doc.Title},
	}, nil
}
```

The engine fills in the address, time and owner, and stores the source. `read_source` and `find_in_source` work on it without further code. Return `engine.ErrGeneric` if the address turns out not to be yours; it is then fetched like any other page.

`internal/engine/hub/dockerhub.go` is a complete small opener.

## A code platform

A `hub.Provider` translates addresses and API answers; snapshots, reading, searching and permalinks are shared. Three points need care:

- `match` cannot know where a branch name ends in `tree/feature/x/docs`. Return the rest as it is; the shared code asks `commit` for one candidate after another, so `commit` must return `not_found` for an unknown name.
- `raw` and `archive` must work without credentials, so that they fail for private repositories. `info` has to report `Private`.
- An empty `archive` URL means that there is no snapshot, as for Hugging Face.

Add the platform to `suites` in `hub_test.go`. Every provider has to pass the same tests.
