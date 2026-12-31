package hub

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine"
	"github.com/knoellp/owui-research/internal/fetch"
)

// GitLab is the provider for one GitLab instance.
type GitLab struct {
	Hub      *Hub
	Base     *url.URL
	Token    string
	PageSize int
}

// Name implements Searcher.
func (g *GitLab) Name() string { return "gitlab" }

func (g *GitLab) token() bool        { return g.Token != "" }
func (g *GitLab) lineAnchor() string { return "#L%d-%d" }
func (g *GitLab) web() string        { return strings.TrimSuffix(g.Base.String(), "/") }

// under returns the path of u below base.
func under(u, base *url.URL) ([]string, bool) {
	if u.Host != base.Host || u.Scheme != base.Scheme {
		return nil, false
	}
	rest, ok := strings.CutPrefix(u.Path, strings.TrimSuffix(base.Path, "/")+"/")
	return segments(&url.URL{Path: rest}), ok
}

func (g *GitLab) match(u *url.URL) (target, string, bool) {
	s, ok := under(u, g.Base)
	if !ok {
		return target{}, "", false
	}
	full := strings.Join(s, "/")
	repo, page, isPage := strings.Cut(full, "/-/")
	repo = strings.TrimSuffix(repo, ".git")
	if !strings.Contains(repo, "/") || s[0] == "-" || s[0] == "explore" || s[0] == "groups" || s[0] == "users" {
		return target{}, "", false
	}
	t := target{repo: repo}
	address := g.web() + "/" + escape(repo)
	if !isPage {
		t.kind = repoRoot
		return t, address, true
	}
	what, rest, _ := strings.Cut(page, "/")
	switch {
	case what == "tree" && rest != "":
		t.kind, t.rest = repoTree, trimRef(rest)
	case (what == "blob" || what == "raw" || what == "blame") && strings.Contains(rest, "/"):
		t.kind, t.rest = repoFile, trimRef(rest)
	case what == "issues" || what == "work_items" || what == "merge_requests":
		number, _, _ := strings.Cut(rest, "/")
		if !isNumber(number) {
			return target{}, "", false
		}
		if what == "work_items" {
			what = "issues"
		}
		t.kind, t.item, page = repoItem, []string{what, number}, what+"/"+number
	case what == "releases":
		t.kind, t.item = repoItem, []string{what, rest}
	default:
		return target{}, "", false
	}
	return t, address + "/-/" + escape(page), true
}

func (g *GitLab) project(repo string) string {
	return g.web() + "/api/v4/projects/" + url.PathEscape(repo)
}

func (g *GitLab) get(ctx context.Context, address string, out any) (http.Header, error) {
	req := fetch.Request{URL: address}
	if g.Token != "" && g.Base.Scheme == "https" {
		req.Header = http.Header{"Private-Token": {g.Token}}
	}
	return g.Hub.get(ctx, req, out)
}

type gitLabProject struct {
	Name        string   `json:"path_with_namespace"`
	Description string   `json:"description"`
	Branch      string   `json:"default_branch"`
	Stars       int      `json:"star_count"`
	Topics      []string `json:"topics"`
	URL         string   `json:"web_url"`
	Active      string   `json:"last_activity_at"`
	Archived    bool     `json:"archived"`
	Visibility  string   `json:"visibility"`
	License     struct {
		Name string `json:"name"`
	} `json:"license"`
}

func (p *gitLabProject) private() bool { return p.Visibility != "" && p.Visibility != "public" }

func (g *GitLab) info(ctx context.Context, repo string) (*Info, error) {
	var p gitLabProject
	if _, err := g.get(ctx, g.project(repo)+"?license=true", &p); err != nil {
		return nil, err
	}
	return &Info{
		Description: p.Description, DefaultBranch: p.Branch, License: p.License.Name, URL: p.URL, Topics: p.Topics,
		Stars: p.Stars, Updated: day(p.Active), Archived: p.Archived, Private: p.private(),
	}, nil
}

func (g *GitLab) commit(ctx context.Context, repo, ref string) (string, error) {
	var c struct {
		ID string `json:"id"`
	}
	if _, err := g.get(ctx, g.project(repo)+"/repository/commits/"+url.PathEscape(ref), &c); err != nil {
		return "", err
	}
	if !fullSHA.MatchString(c.ID) {
		return "", &core.Error{Code: core.CodeUpstream5xx, Message: "unexpected answer from the API"}
	}
	return c.ID, nil
}

func (g *GitLab) files(ctx context.Context, repo, sha, dir string) ([]file, error) {
	var list []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	v := url.Values{"ref": {sha}, "per_page": {"100"}, "path": {dir}}
	header, err := g.get(ctx, g.project(repo)+"/repository/tree?"+v.Encode(), &list)
	if err != nil {
		if dir != "" && isNotFound(err) {
			return nil, errIsFile // the API does not distinguish the two
		}
		return nil, err
	}
	out := make([]file, 0, len(list))
	for _, f := range list {
		out = append(out, file{name: f.Name, dir: f.Type == "tree", size: -1})
	}
	if header.Get("X-Next-Page") != "" {
		out = append(out, file{name: "[more, use read_source or find_in_source to see all]", size: -1})
	}
	return out, nil
}

func (g *GitLab) raw(repo, sha, name string) fetch.Request {
	return fetch.Request{URL: g.project(repo) + "/repository/files/" + url.PathEscape(name) + "/raw?ref=" + sha}
}

func (g *GitLab) archive(repo, sha string) fetch.Request {
	return fetch.Request{URL: g.project(repo) + "/repository/archive.tar.gz?include_lfs_blobs=false&sha=" + sha}
}

func (g *GitLab) permalink(repo, sha, name string, dir bool) string {
	what := "/-/blob/"
	if dir {
		what = "/-/tree/"
	}
	return strings.TrimSuffix(g.web()+"/"+escape(repo)+what+sha+"/"+escape(name), "/")
}

type gitLabIssue struct {
	Number  int      `json:"iid"`
	Title   string   `json:"title"`
	Body    string   `json:"description"`
	State   string   `json:"state"`
	Created string   `json:"created_at"`
	Updated string   `json:"updated_at"`
	Closed  string   `json:"closed_at"`
	Merged  string   `json:"merged_at"`
	Labels  []string `json:"labels"`
	URL     string   `json:"web_url"`
	Source  string   `json:"source_branch"`
	Target  string   `json:"target_branch"`
	Notes   int      `json:"user_notes_count"`
	Secret  bool     `json:"confidential"`
	Author  struct {
		Name string `json:"username"`
	} `json:"author"`
}

type gitLabRelease struct {
	Name     string `json:"name"`
	Tag      string `json:"tag_name"`
	Body     string `json:"description"`
	Released string `json:"released_at"`
	Author   struct {
		Name string `json:"username"`
	} `json:"author"`
}

func (g *GitLab) item(ctx context.Context, t target) (*engine.Document, error) {
	api, arg := g.project(t.repo), t.item[1]
	if t.item[0] == "releases" {
		var list []gitLabRelease
		title := t.repo + ": latest releases"
		if arg == "" {
			if _, err := g.get(ctx, api+"/releases?per_page=10", &list); err != nil {
				return nil, err
			}
		} else {
			title, list = t.repo+" "+arg, make([]gitLabRelease, 1)
			if _, err := g.get(ctx, api+"/releases/"+url.PathEscape(arg), &list[0]); err != nil {
				return nil, err
			}
		}
		posts := make([]post, len(list))
		for i, r := range list {
			posts[i] = post{r.Tag, r.Author.Name, r.Released, r.Body}
		}
		return document(title, thread(title, nil, "", "", posts), ""), nil
	}
	var i gitLabIssue
	if _, err := g.get(ctx, api+"/"+t.item[0]+"/"+arg, &i); err != nil {
		return nil, err
	}
	if i.Secret {
		return nil, notFound("a public issue " + arg)
	}
	var notes []struct {
		Body     string `json:"body"`
		Created  string `json:"created_at"`
		System   bool   `json:"system"`
		Internal bool   `json:"internal"`
		Author   struct {
			Name string `json:"username"`
		} `json:"author"`
	}
	var posts []post
	section := "Comments"
	if i.Notes > 0 {
		if _, err := g.get(ctx, api+"/"+t.item[0]+"/"+arg+"/notes?per_page=100&sort=asc&order_by=created_at", &notes); err != nil {
			// GitLab.com shows comments only to signed-in users.
			posts = []post{{heading: "not available", body: fmt.Sprintf("There are %d comments, but GitLab shows them only with a token.", i.Notes)}}
		}
		for _, n := range notes {
			if !n.System && !n.Internal {
				posts = append(posts, post{"", n.Author.Name, n.Created, n.Body})
			}
		}
		if len(notes) == 100 {
			section += " (the first ones)"
		}
	}
	mark, branches := "#", ""
	if t.item[0] == "merge_requests" {
		mark, branches = "!", i.Source+" into "+i.Target
	}
	text := thread(fmt.Sprintf("%s (%s%d)", i.Title, mark, i.Number), [][2]string{
		{"Repository", t.repo}, {"State", i.State}, {"Author", i.Author.Name}, {"Created", day(i.Created)}, {"Updated", day(i.Updated)},
		{"Closed", day(i.Closed)}, {"Merged", day(i.Merged)}, {"Labels", strings.Join(i.Labels, ", ")}, {"Branches", branches},
	}, i.Body, section, posts)
	return document(i.Title, text, i.URL), nil
}

// Kinds implements Searcher.
func (g *GitLab) Kinds() []string { return []string{KindRepositories, KindCode, KindIssues} }

// Search implements Searcher.
func (g *GitLab) Search(ctx context.Context, q Query) (*Results, error) {
	v := url.Values{"search": {q.Text}, "per_page": {strconv.Itoa(g.PageSize)}, "page": {strconv.Itoa(q.Page)}}
	out := &Results{}
	switch q.Kind {
	case KindCode:
		return nil, noCodeSearch("code search on GitLab is not supported", g.web())
	case KindRepositories:
		if q.Repo != "" {
			return nil, core.Invalid("repo cannot be combined with kind=repositories on gitlab")
		}
		v.Set("visibility", "public")
		v.Set("archived", "false")
		v.Set("order_by", "star_count") // there is no order by relevance
		if q.Sort == SortUpdated {
			v.Set("order_by", "last_activity_at")
		}
		var list []gitLabProject
		header, err := g.get(ctx, g.web()+"/api/v4/projects?"+v.Encode(), &list)
		if err != nil {
			return nil, err
		}
		out.Total = total(header, "X-Total")
		for _, p := range list {
			out.Hits = append(out.Hits, Hit{Name: p.Name, Description: p.Description, Popularity: &p.Stars, Updated: day(p.Active), OpenURL: p.URL})
		}
		out.Note = more(header.Get("X-Next-Page") != "", q.Page)
		if q.Sort == SortRelevance {
			out.Note = strings.TrimPrefix(out.Note+"; GitLab cannot sort by relevance, sorted by stars", "; ")
		}
		return out, nil
	}
	if q.Repo == "" {
		return nil, core.Invalid("searching issues on gitlab needs repo")
	}
	if g.token() {
		info, err := g.Hub.info(ctx, g, q.Repo)
		if err != nil {
			return nil, err
		}
		if info.Private {
			return nil, notFound("a public repository " + q.Repo)
		}
	}
	switch q.Sort {
	case SortUpdated:
		v.Set("order_by", "updated_at")
	case SortPopularity:
		v.Set("order_by", "popularity")
	}
	v.Set("confidential", "false")
	var list []gitLabIssue
	header, err := g.get(ctx, g.project(q.Repo)+"/issues?"+v.Encode(), &list)
	if err != nil {
		return nil, err
	}
	out.Total = total(header, "X-Total")
	for _, i := range list {
		out.Hits = append(out.Hits, Hit{Name: i.Title, State: "issue, " + i.State, Updated: day(i.Updated), OpenURL: i.URL})
	}
	out.Note = more(header.Get("X-Next-Page") != "", q.Page)
	return out, nil
}

func total(h http.Header, name string) *int {
	n, err := strconv.Atoi(h.Get(name))
	if err != nil {
		return nil
	}
	return &n
}

func more(yes bool, page int) string {
	if yes {
		return fmt.Sprintf("more results on page %d", page+1)
	}
	return ""
}
