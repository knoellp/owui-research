package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine"
	"github.com/knoellp/owui-research/internal/fetch"
)

// Forgejo is the provider for one Forgejo instance, by default Codeberg.
type Forgejo struct {
	Hub      *Hub
	Base     *url.URL
	PageSize int
}

// Name implements Searcher.
func (f *Forgejo) Name() string { return "codeberg" }

func (f *Forgejo) token() bool        { return false }
func (f *Forgejo) lineAnchor() string { return "#L%d-L%d" }
func (f *Forgejo) web() string        { return strings.TrimSuffix(f.Base.String(), "/") }

func (f *Forgejo) match(u *url.URL) (target, string, bool) {
	s, ok := under(u, f.Base)
	if !ok || len(s) < 2 {
		return target{}, "", false
	}
	switch s[0] {
	case "api", "explore", "user", "org", "assets", "-":
		return target{}, "", false
	}
	s[1] = strings.TrimSuffix(s[1], ".git")
	t := target{repo: s[0] + "/" + s[1]}
	what := ""
	if len(s) > 2 {
		what = s[2]
	}
	switch {
	case what == "":
		t.kind = repoRoot
	case (what == "src" || what == "raw") && len(s) > 4 && (s[3] == "branch" || s[3] == "tag" || s[3] == "commit"):
		// The address does not tell a file from a directory.
		t.kind, t.rest = repoTree, strings.Join(s[4:], "/")
	case (what == "issues" || what == "pulls") && len(s) > 3 && isNumber(s[3]):
		t.kind, t.item = repoItem, []string{what, s[3]}
		s = s[:4]
	case what == "releases" && len(s) == 3:
		t.kind, t.item = repoItem, []string{what, ""}
	case what == "releases" && len(s) > 4 && s[3] == "tag":
		t.kind, t.item = repoItem, []string{what, strings.Join(s[4:], "/")}
	default:
		return target{}, "", false
	}
	return t, f.web() + "/" + escape(strings.Join(s, "/")), true
}

func (f *Forgejo) api(repo string) string { return f.web() + "/api/v1/repos/" + escape(repo) }

func (f *Forgejo) get(ctx context.Context, address string, out any) (http.Header, error) {
	return f.Hub.get(ctx, fetch.Request{URL: address}, out)
}

type forgejoRepo struct {
	Name        string   `json:"full_name"`
	Description string   `json:"description"`
	Stars       int      `json:"stars_count"`
	Updated     string   `json:"updated_at"`
	URL         string   `json:"html_url"`
	Branch      string   `json:"default_branch"`
	Private     bool     `json:"private"`
	Archived    bool     `json:"archived"`
	Topics      []string `json:"topics"`
	Language    string   `json:"language"`
	Website     string   `json:"website"`
}

func (f *Forgejo) info(ctx context.Context, repo string) (*Info, error) {
	var r forgejoRepo
	if _, err := f.get(ctx, f.api(repo), &r); err != nil {
		return nil, err
	}
	return &Info{
		Description: r.Description, DefaultBranch: r.Branch, Language: r.Language, Homepage: r.Website, URL: r.URL, Topics: r.Topics,
		Stars: r.Stars, Updated: day(r.Updated), Archived: r.Archived, Private: r.Private,
	}, nil
}

func (f *Forgejo) commit(ctx context.Context, repo, ref string) (string, error) {
	var list []gitHubCommit
	if _, err := f.get(ctx, f.api(repo)+"/commits?limit=1&stat=false&files=false&verification=false&sha="+url.QueryEscape(ref), &list); err != nil {
		return "", err
	}
	if len(list) == 0 || !fullSHA.MatchString(list[0].SHA) {
		return "", notFound("commit " + ref)
	}
	return list[0].SHA, nil
}

func (f *Forgejo) files(ctx context.Context, repo, sha, dir string) ([]file, error) {
	var raw json.RawMessage
	if _, err := f.get(ctx, f.api(repo)+"/contents/"+escape(dir)+"?ref="+sha, &raw); err != nil {
		return nil, err
	}
	return contents(raw)
}

func (f *Forgejo) raw(repo, sha, name string) fetch.Request {
	return fetch.Request{URL: f.api(repo) + "/raw/" + escape(name) + "?ref=" + sha}
}

func (f *Forgejo) archive(repo, sha string) fetch.Request {
	return fetch.Request{URL: f.api(repo) + "/archive/" + sha + ".tar.gz"}
}

func (f *Forgejo) permalink(repo, sha, name string, _ bool) string {
	return strings.TrimSuffix(f.web()+"/"+escape(repo)+"/src/commit/"+sha+"/"+escape(name), "/")
}

func (f *Forgejo) item(ctx context.Context, t target) (*engine.Document, error) {
	arg := t.item[1]
	if t.item[0] == "releases" {
		if arg != "" {
			var r gitHubRelease
			if _, err := f.get(ctx, f.api(t.repo)+"/releases/tags/"+escape(arg), &r); err != nil {
				return nil, err
			}
			return release(t.repo, r), nil
		}
		var list []gitHubRelease
		if _, err := f.get(ctx, f.api(t.repo)+"/releases?limit=10", &list); err != nil {
			return nil, err
		}
		title := t.repo + ": latest releases"
		return document(title, thread(title, nil, "", "", releasePosts(list)), ""), nil
	}
	var i gitHubIssue
	if _, err := f.get(ctx, f.api(t.repo)+"/"+t.item[0]+"/"+arg, &i); err != nil {
		return nil, err
	}
	var comments []gitHubComment
	if i.Comments > 0 {
		if _, err := f.get(ctx, f.api(t.repo)+"/issues/"+arg+"/comments", &comments); err != nil {
			return nil, err
		}
	}
	return document(i.Title, issueText(t.repo, i, comments), i.URL), nil
}

// Kinds implements Searcher.
func (f *Forgejo) Kinds() []string { return []string{KindRepositories, KindCode, KindIssues} }

// Search implements Searcher.
func (f *Forgejo) Search(ctx context.Context, q Query) (*Results, error) {
	v := url.Values{"q": {q.Text}, "limit": {strconv.Itoa(f.PageSize)}, "page": {strconv.Itoa(q.Page)}}
	out := &Results{}
	switch q.Kind {
	case KindCode:
		return nil, noCodeSearch("Forgejo has no API for code search", f.web())
	case KindRepositories:
		if q.Repo != "" {
			return nil, core.Invalid("repo cannot be combined with kind=repositories on codeberg")
		}
		v.Set("includeDesc", "true")
		v.Set("archived", "false")
		v.Set("sort", "stars") // there is no order by relevance
		v.Set("order", "desc")
		if q.Sort == SortUpdated {
			v.Set("sort", "updated")
		}
		var r struct {
			Data []forgejoRepo `json:"data"`
		}
		header, err := f.get(ctx, f.web()+"/api/v1/repos/search?"+v.Encode(), &r)
		if err != nil {
			return nil, err
		}
		out.Total = total(header, "X-Total-Count")
		for _, p := range r.Data {
			out.Hits = append(out.Hits, Hit{Name: p.Name, Description: p.Description, Popularity: &p.Stars, Updated: day(p.Updated), OpenURL: p.URL})
		}
		return out, nil
	}
	if q.Repo == "" {
		return nil, core.Invalid("searching issues on codeberg needs repo")
	}
	v.Set("state", "all")
	var list []gitHubIssue
	header, err := f.get(ctx, f.api(q.Repo)+"/issues?"+v.Encode(), &list)
	if err != nil {
		return nil, err
	}
	out.Total = total(header, "X-Total-Count")
	for _, i := range list {
		what := "issue, "
		if strings.Contains(i.URL, "/pulls/") {
			what = "pull request, "
		}
		out.Hits = append(out.Hits, Hit{Name: i.Title, State: what + i.State, Updated: day(i.Updated), OpenURL: i.URL})
	}
	return out, nil
}
