package hub

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine"
	"github.com/knoellp/owui-research/internal/fetch"
)

const huggingFaceWeb = "https://huggingface.co"

// HuggingFace is the provider for models, datasets and spaces. A repository
// name includes the type as in the address: datasets/owner/name.
type HuggingFace struct {
	Hub      *Hub
	Token    string
	PageSize int
}

// Name implements Searcher.
func (f *HuggingFace) Name() string { return "huggingface" }

func (f *HuggingFace) token() bool        { return f.Token != "" }
func (f *HuggingFace) lineAnchor() string { return "#L%d-L%d" }

func (f *HuggingFace) match(u *url.URL) (target, string, bool) {
	s := segments(u)
	if u.Port() != "" || u.Hostname() != "huggingface.co" || len(s) == 0 {
		return target{}, "", false
	}
	n := 2
	switch s[0] {
	case KindDatasets, KindSpaces:
		n = 3
	case "api", "blog", "docs", "papers", "collections", "learn", "tasks", "organizations", "settings", "join", "login", "posts", "models", "pricing", "chat":
		return target{}, "", false
	}
	if len(s) < n {
		return target{}, "", false
	}
	t := target{kind: repoRoot, repo: strings.Join(s[:n], "/")}
	if len(s) > n {
		rest := trimRef(strings.Join(s[n+1:], "/"))
		switch {
		case s[n] == "tree" && rest != "":
			t.kind, t.rest = repoTree, rest
		case (s[n] == "blob" || s[n] == "raw" || s[n] == "resolve") && strings.Contains(rest, "/"):
			t.kind, t.rest = repoFile, rest
		default:
			return target{}, "", false
		}
	}
	return t, huggingFaceWeb + "/" + escape(strings.Join(s, "/")), true
}

func (f *HuggingFace) api(repo string) string {
	if !strings.HasPrefix(repo, KindDatasets+"/") && !strings.HasPrefix(repo, KindSpaces+"/") {
		repo = KindModels + "/" + repo
	}
	return huggingFaceWeb + "/api/" + escape(repo)
}

func (f *HuggingFace) get(ctx context.Context, address string, out any) error {
	req := fetch.Request{URL: address}
	if f.Token != "" {
		req.Header = http.Header{"Authorization": {"Bearer " + f.Token}}
	}
	_, err := f.Hub.get(ctx, req, out)
	if err != nil {
		if e := core.AsError(err); e.HTTPStatus == http.StatusUnauthorized {
			return notFound("such public repository") // the answer for an unknown name
		}
	}
	return err
}

type huggingFaceRepo struct {
	ID          string   `json:"id"`
	SHA         string   `json:"sha"`
	Private     bool     `json:"private"`
	Gated       any      `json:"gated"` // false, "auto" or "manual"
	Downloads   int      `json:"downloads"`
	Likes       int      `json:"likes"`
	Modified    string   `json:"lastModified"`
	Task        string   `json:"pipeline_tag"`
	Library     string   `json:"library_name"`
	SDK         string   `json:"sdk"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
}

func (r *huggingFaceRepo) license() string {
	for _, t := range r.Tags {
		if l, ok := strings.CutPrefix(t, "license:"); ok {
			return l
		}
	}
	return ""
}

func (f *HuggingFace) info(ctx context.Context, repo string) (*Info, error) {
	var r huggingFaceRepo
	if err := f.get(ctx, f.api(repo), &r); err != nil {
		return nil, err
	}
	gated := ""
	if s, ok := r.Gated.(string); ok {
		gated = "files need an approved account (" + s + ")"
	}
	downloads := ""
	if r.Downloads > 0 {
		downloads = strconv.Itoa(r.Downloads) + " in the last month"
	}
	return &Info{
		Description: r.Description, DefaultBranch: "main", License: r.license(), URL: huggingFaceWeb + "/" + repo,
		Stars: -1, Updated: day(r.Modified), Private: r.Private, Topics: r.Tags, Extra: [][2]string{
			{"Likes", strconv.Itoa(r.Likes)}, {"Downloads", downloads}, {"Task", r.Task}, {"Library", r.Library}, {"SDK", r.SDK}, {"Access", gated},
		},
	}, nil
}

func (f *HuggingFace) commit(ctx context.Context, repo, ref string) (string, error) {
	var r huggingFaceRepo
	if err := f.get(ctx, f.api(repo)+"/revision/"+url.PathEscape(ref), &r); err != nil {
		return "", err
	}
	if !fullSHA.MatchString(r.SHA) {
		return "", &core.Error{Code: core.CodeUpstream5xx, Message: "unexpected answer from the API"}
	}
	return r.SHA, nil
}

func (f *HuggingFace) files(ctx context.Context, repo, sha, dir string) ([]file, error) {
	var list []struct {
		Type string `json:"type"`
		Path string `json:"path"`
		Size int64  `json:"size"`
	}
	address := f.api(repo) + "/tree/" + sha
	if dir != "" {
		address += "/" + escape(dir)
	}
	if err := f.get(ctx, address, &list); err != nil {
		return nil, err
	}
	out := make([]file, 0, len(list))
	for _, e := range list {
		out = append(out, file{name: path.Base(e.Path), dir: e.Type == "directory", size: e.Size})
	}
	return out, nil
}

// raw returns the pointer for a large file, never its content.
func (f *HuggingFace) raw(repo, sha, name string) fetch.Request {
	return fetch.Request{URL: huggingFaceWeb + "/" + escape(repo+"/raw/"+sha+"/"+name)}
}

// archive returns nothing: repositories consist mainly of weights.
func (f *HuggingFace) archive(string, string) fetch.Request { return fetch.Request{} }

func (f *HuggingFace) permalink(repo, sha, name string, dir bool) string {
	what := "/blob/"
	if dir {
		what = "/tree/"
	}
	return strings.TrimSuffix(huggingFaceWeb+"/"+escape(repo)+what+sha+"/"+escape(name), "/")
}

func (f *HuggingFace) item(context.Context, target) (*engine.Document, error) {
	return nil, engine.ErrGeneric
}

// Kinds implements Searcher.
func (f *HuggingFace) Kinds() []string { return []string{KindModels, KindDatasets, KindSpaces} }

// Search implements Searcher.
func (f *HuggingFace) Search(ctx context.Context, q Query) (*Results, error) {
	if q.Repo != "" {
		return nil, core.Invalid("repo is not supported for huggingface; put the owner into query")
	}
	order := map[string]string{SortRelevance: "trendingScore", SortPopularity: "downloads", SortUpdated: "lastModified"}[q.Sort]
	fields := []string{"likes", "lastModified", "tags"}
	switch q.Kind {
	case KindSpaces:
		if q.Sort == SortPopularity {
			order = "likes"
		}
	case KindDatasets:
		fields = append(fields, "downloads", "description")
	default:
		fields = append(fields, "downloads", "pipeline_tag")
	}
	// The API pages with a cursor, so later pages repeat the earlier ones. One
	// more hit than needed shows whether there is another page.
	skip := (q.Page - 1) * f.PageSize
	v := url.Values{"search": {q.Text}, "sort": {order}, "direction": {"-1"}, "limit": {strconv.Itoa(skip + f.PageSize + 1)}, "expand[]": fields}
	var list []huggingFaceRepo
	if err := f.get(ctx, huggingFaceWeb+"/api/"+q.Kind+"?"+v.Encode(), &list); err != nil {
		return nil, err
	}
	list = list[min(skip, len(list)):]
	out := &Results{Note: more(len(list) > f.PageSize, q.Page)}
	prefix := ""
	if q.Kind != KindModels {
		prefix = q.Kind + "/"
	}
	for _, r := range list[:min(len(list), f.PageSize)] {
		if r.Private {
			continue
		}
		description := r.Description
		if r.Task != "" {
			description = fmt.Sprintf("Task: %s. %s", r.Task, description)
		}
		out.Hits = append(out.Hits, Hit{
			Name: r.ID, Description: description, Popularity: &r.Likes, Downloads: r.Downloads, Updated: day(r.Modified), License: r.license(),
			OpenURL: huggingFaceWeb + "/" + prefix + r.ID,
		})
	}
	return out, nil
}
