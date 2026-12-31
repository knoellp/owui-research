package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine"
	"github.com/knoellp/owui-research/internal/fetch"
)

const (
	gitHubAPI = "https://api.github.com"
	gitHubWeb = "https://github.com"
	gitHubRaw = "https://raw.githubusercontent.com"
	jsonType  = "application/vnd.github+json"
)

// GitHub is the provider for github.com.
type GitHub struct {
	Hub      *Hub
	Token    string
	PageSize int
}

// gitHubPages are first path segments that are no account.
var gitHubPages = []string{
	"about", "apps", "collections", "contact", "customer-stories", "enterprise", "events", "explore", "features", "issues",
	"login", "marketplace", "new", "notifications", "orgs", "pricing", "pulls", "search", "security", "sessions", "settings",
	"signup", "site", "sponsors", "stars", "topics", "trending", "users",
}

// Name implements Searcher.
func (g *GitHub) Name() string { return "github" }

func (g *GitHub) token() bool        { return g.Token != "" }
func (g *GitHub) lineAnchor() string { return "#L%d-L%d" }

func (g *GitHub) match(u *url.URL) (target, string, bool) {
	s := segments(u)
	if u.Port() != "" || len(s) < 2 {
		return target{}, "", false
	}
	switch strings.TrimPrefix(u.Hostname(), "www.") {
	case "raw.githubusercontent.com":
		if len(s) < 4 {
			return target{}, "", false
		}
		return target{kind: repoFile, repo: s[0] + "/" + s[1], rest: trimRef(strings.Join(s[2:], "/"))},
			gitHubRaw + "/" + escape(strings.Join(s, "/")), true
	case "github.com":
	default:
		return target{}, "", false
	}
	if slices.Contains(gitHubPages, strings.ToLower(s[0])) {
		return target{}, "", false
	}
	s[1] = strings.TrimSuffix(s[1], ".git")
	t := target{repo: s[0] + "/" + s[1]}
	what, rest := "", ""
	if len(s) > 2 {
		what, rest = s[2], strings.Join(s[3:], "/")
	}
	switch {
	case what == "":
		t.kind = repoRoot
	case what == "tree" && rest != "":
		t.kind, t.rest = repoTree, trimRef(rest)
	case (what == "blob" || what == "raw" || what == "blame") && len(s) > 4:
		t.kind, t.rest = repoFile, trimRef(rest)
	case what == "releases" && (rest == "" || rest == "latest"):
		t.kind, t.item = repoItem, []string{what, rest}
	case what == "releases" && strings.HasPrefix(rest, "tag/"):
		t.kind, t.item = repoItem, []string{"release", strings.TrimPrefix(rest, "tag/")}
	case (what == "issues" || what == "pull") && len(s) > 3 && isNumber(s[3]):
		t.kind, t.item = repoItem, []string{what, s[3]}
		s = s[:4]
	case what == "commit" && len(s) == 4, what == "compare" && strings.Contains(rest, ".."):
		t.kind, t.item = repoItem, []string{what, rest}
	case what == "commits":
		t.kind, t.item = repoItem, []string{what, trimRef(rest)}
	default:
		return target{}, "", false
	}
	return t, gitHubWeb + "/" + escape(strings.Join(s, "/")), true
}

// trimRef removes the long form of a branch or tag name.
func trimRef(s string) string {
	return strings.TrimPrefix(strings.TrimPrefix(s, "refs/heads/"), "refs/tags/")
}

func isNumber(s string) bool {
	_, err := strconv.ParseUint(s, 10, 32)
	return err == nil
}

func (g *GitHub) request(path, accept string) fetch.Request {
	h := http.Header{"Accept": {accept}, "X-Github-Api-Version": {"2022-11-28"}}
	if g.Token != "" {
		h.Set("Authorization", "Bearer "+g.Token)
	}
	return fetch.Request{URL: gitHubAPI + path, Header: h}
}

func (g *GitHub) get(ctx context.Context, path string, out any) error {
	_, err := g.Hub.get(ctx, g.request(path, jsonType), out)
	return err
}

type gitHubRepo struct {
	FullName    string   `json:"full_name"`
	Description string   `json:"description"`
	Stars       int      `json:"stargazers_count"`
	PushedAt    string   `json:"pushed_at"`
	URL         string   `json:"html_url"`
	Private     bool     `json:"private"`
	Archived    bool     `json:"archived"`
	Topics      []string `json:"topics"`
	Language    string   `json:"language"`
	Homepage    string   `json:"homepage"`
	Branch      string   `json:"default_branch"`
	License     struct {
		SPDX string `json:"spdx_id"`
	} `json:"license"`
}

func (r *gitHubRepo) license() string {
	if r.License.SPDX == "NOASSERTION" {
		return "other"
	}
	return r.License.SPDX
}

func (g *GitHub) info(ctx context.Context, repo string) (*Info, error) {
	var r gitHubRepo
	if err := g.get(ctx, "/repos/"+escape(repo), &r); err != nil {
		return nil, err
	}
	return &Info{
		Description: r.Description, DefaultBranch: r.Branch, License: r.license(), Language: r.Language, Homepage: r.Homepage, URL: r.URL,
		Topics: r.Topics, Stars: r.Stars, Updated: day(r.PushedAt), Archived: r.Archived, Private: r.Private,
	}, nil
}

func (g *GitHub) commit(ctx context.Context, repo, ref string) (string, error) {
	resp, err := g.Hub.API.Request(ctx, g.request("/repos/"+escape(repo)+"/commits/"+escape(ref), "application/vnd.github.sha"))
	if err != nil {
		if e := core.AsError(err); e.HTTPStatus == http.StatusUnprocessableEntity {
			return "", notFound("commit " + ref)
		}
		return "", explain(resp, err)
	}
	sha := strings.TrimSpace(string(resp.Body))
	if !fullSHA.MatchString(sha) {
		return "", &core.Error{Code: core.CodeUpstream5xx, Message: "unexpected answer from the API"}
	}
	return sha, nil
}

func (g *GitHub) files(ctx context.Context, repo, sha, dir string) ([]file, error) {
	var raw json.RawMessage
	if err := g.get(ctx, "/repos/"+escape(repo)+"/contents/"+escape(dir)+"?ref="+sha, &raw); err != nil {
		return nil, err
	}
	return contents(raw)
}

// contents decodes the listing that GitHub and Forgejo have in common.
func contents(raw json.RawMessage) ([]file, error) {
	var list []struct {
		Name string `json:"name"`
		Type string `json:"type"`
		Size int64  `json:"size"`
	}
	if err := decodeList(raw, &list); err != nil {
		return nil, err
	}
	out := make([]file, 0, len(list))
	for _, f := range list {
		out = append(out, file{name: f.Name, dir: f.Type == "dir", size: f.Size})
	}
	return out, nil
}

func (g *GitHub) raw(repo, sha, name string) fetch.Request {
	return fetch.Request{URL: gitHubRaw + "/" + escape(repo+"/"+sha+"/"+name)}
}

func (g *GitHub) archive(repo, sha string) fetch.Request {
	return fetch.Request{URL: "https://codeload.github.com/" + escape(repo) + "/tar.gz/" + sha}
}

func (g *GitHub) permalink(repo, sha, name string, dir bool) string {
	what := "/blob/"
	if dir {
		what = "/tree/"
	}
	return strings.TrimSuffix(gitHubWeb+"/"+escape(repo)+what+sha+"/"+escape(name), "/")
}

type gitHubUser struct {
	Login string `json:"login"`
}

type gitHubRelease struct {
	Name       string     `json:"name"`
	Tag        string     `json:"tag_name"`
	Body       string     `json:"body"`
	Published  string     `json:"published_at"`
	URL        string     `json:"html_url"`
	Prerelease bool       `json:"prerelease"`
	Author     gitHubUser `json:"author"`
	Assets     []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	} `json:"assets"`
}

type gitHubIssue struct {
	Number    int        `json:"number"`
	Title     string     `json:"title"`
	State     string     `json:"state"`
	Reason    string     `json:"state_reason"`
	Body      string     `json:"body"`
	URL       string     `json:"html_url"`
	User      gitHubUser `json:"user"`
	Created   string     `json:"created_at"`
	Updated   string     `json:"updated_at"`
	Closed    string     `json:"closed_at"`
	Merged    string     `json:"merged_at"`
	Comments  int        `json:"comments"`
	ChangedNo int        `json:"changed_files"`
	Labels    []struct {
		Name string `json:"name"`
	} `json:"labels"`
	Base, Head struct {
		Label string `json:"label"`
	}
}

type gitHubComment struct {
	User    gitHubUser `json:"user"`
	Created string     `json:"created_at"`
	Body    string     `json:"body"`
	Path    string     `json:"path"`
	Line    int        `json:"line"`
}

type gitHubFile struct {
	Name    string `json:"filename"`
	Status  string `json:"status"`
	Added   int    `json:"additions"`
	Deleted int    `json:"deletions"`
	Patch   string `json:"patch"`
}

type gitHubCommit struct {
	SHA    string `json:"sha"`
	URL    string `json:"html_url"`
	Commit struct {
		Message string `json:"message"`
		Author  struct {
			Name string `json:"name"`
			Date string `json:"date"`
		} `json:"author"`
	} `json:"commit"`
	Files []gitHubFile `json:"files"`
}

func gitHubChanges(list []gitHubFile) string {
	out := make([]change, len(list))
	for i, f := range list {
		out[i] = change{f.Name, f.Status, f.Patch, f.Added, f.Deleted}
	}
	return changes(out)
}

func commitPosts(list []gitHubCommit) []post {
	out := make([]post, len(list))
	for i, c := range list {
		out[i] = post{c.SHA, c.Commit.Author.Name, c.Commit.Author.Date, c.Commit.Message}
	}
	return out
}

func releasePosts(list []gitHubRelease) []post {
	out := make([]post, len(list))
	for i, r := range list {
		var b strings.Builder
		b.WriteString(r.Body)
		if len(r.Assets) > 0 {
			b.WriteString("\n\nAssets:\n\n")
			for _, a := range r.Assets {
				fmt.Fprintf(&b, "- %s (%d bytes)\n", a.Name, a.Size)
			}
		}
		name := r.Tag
		if r.Name != "" && r.Name != r.Tag {
			name += " (" + r.Name + ")"
		}
		if r.Prerelease {
			name += ", pre-release"
		}
		out[i] = post{name, r.Author.Login, r.Published, b.String()}
	}
	return out
}

func document(title, text, cite string) *engine.Document {
	return &engine.Document{Body: []byte(text), Source: core.Source{Title: oneLine(title), CiteURL: cite}}
}

func (g *GitHub) item(ctx context.Context, t target) (*engine.Document, error) {
	api, arg := "/repos/"+escape(t.repo), t.item[1]
	switch t.item[0] {
	case "releases":
		if arg == "latest" {
			var r gitHubRelease
			if err := g.get(ctx, api+"/releases/latest", &r); err != nil {
				return nil, err
			}
			return release(t.repo, r), nil
		}
		var list []gitHubRelease
		if err := g.get(ctx, api+"/releases?per_page=10", &list); err != nil {
			return nil, err
		}
		title := t.repo + ": latest releases"
		return document(title, thread(title, nil, "", "", releasePosts(list)), ""), nil
	case "release":
		var r gitHubRelease
		if err := g.get(ctx, api+"/releases/tags/"+escape(arg), &r); err != nil {
			return nil, err
		}
		return release(t.repo, r), nil
	case "commit":
		var c gitHubCommit
		if err := g.get(ctx, api+"/commits/"+escape(arg), &c); err != nil {
			return nil, err
		}
		title, body, _ := strings.Cut(c.Commit.Message, "\n")
		text := thread(title, [][2]string{
			{"Repository", t.repo}, {"Commit", c.SHA}, {"Author", c.Commit.Author.Name}, {"Date", c.Commit.Author.Date},
		}, body, "", nil)
		doc := document(title, text+gitHubChanges(c.Files), c.URL)
		doc.Source.Pinned = fullSHA.MatchString(arg)
		return doc, nil
	case "commits":
		ref, name, query := "", "", "?per_page=30"
		if arg != "" {
			t.rest = arg
			var err error
			if ref, name, _, err = resolve(ctx, g, t); err != nil {
				return nil, err
			}
			query += "&sha=" + url.QueryEscape(ref) + "&path=" + url.QueryEscape(name)
		}
		var list []gitHubCommit
		if err := g.get(ctx, api+"/commits"+query, &list); err != nil {
			return nil, err
		}
		title := t.repo + ": latest commits"
		return document(title, thread(title, [][2]string{{"Branch", ref}, {"Path", name}}, "", "", commitPosts(list)), ""), nil
	case "compare":
		var c struct {
			Status string         `json:"status"`
			Ahead  int            `json:"ahead_by"`
			Behind int            `json:"behind_by"`
			Total  int            `json:"total_commits"`
			List   []gitHubCommit `json:"commits"`
			Files  []gitHubFile   `json:"files"`
		}
		base, head, ok := strings.Cut(arg, "...")
		if !ok {
			base, head, _ = strings.Cut(arg, "..")
		}
		if err := g.get(ctx, api+"/compare/"+escape(base)+"..."+escape(head)+"?per_page=100", &c); err != nil {
			return nil, err
		}
		title := fmt.Sprintf("%s: %s...%s", t.repo, base, head)
		text := thread(title, [][2]string{
			{"Status", c.Status}, {"Ahead by", strconv.Itoa(c.Ahead)}, {"Behind by", strconv.Itoa(c.Behind)},
		}, "", "Commits"+ofTotal(len(c.List), c.Total), commitPosts(c.List))
		return document(title, text+gitHubChanges(c.Files), ""), nil
	}
	return g.issue(ctx, t, api, arg)
}

func release(repo string, r gitHubRelease) *engine.Document {
	title := repo + " " + r.Tag
	return document(title, thread(title, nil, "", "", releasePosts([]gitHubRelease{r})), r.URL)
}

func (g *GitHub) issue(ctx context.Context, t target, api, number string) (*engine.Document, error) {
	var i gitHubIssue
	pull := t.item[0] == "pull"
	what := "/issues/"
	if pull {
		what = "/pulls/"
	}
	if err := g.get(ctx, api+what+number, &i); err != nil {
		return nil, err
	}
	var comments []gitHubComment
	if i.Comments > 0 {
		if err := g.get(ctx, api+"/issues/"+number+"/comments?per_page=100", &comments); err != nil {
			return nil, err
		}
	}
	text := issueText(t.repo, i, comments)
	if pull {
		var review []gitHubComment
		var files []gitHubFile
		if err := g.get(ctx, api+"/pulls/"+number+"/comments?per_page=100", &review); err != nil {
			return nil, err
		}
		if err := g.get(ctx, api+"/pulls/"+number+"/files?per_page=100", &files); err != nil {
			return nil, err
		}
		if len(review) > 0 {
			text += "\n## Review comments\n"
			for _, c := range review {
				text += fmt.Sprintf("\n### %s, %s:%d\n\n%s\n", c.User.Login, c.Path, c.Line, strings.TrimSpace(c.Body))
			}
		}
		text += gitHubChanges(files)
		if n := ofTotal(len(files), i.ChangedNo); n != "" {
			text += "\nThe list of files is incomplete" + n + ".\n"
		}
	}
	return document(i.Title, text, i.URL), nil
}

// issueText is shared with Forgejo, whose API has the same fields.
func issueText(repo string, i gitHubIssue, comments []gitHubComment) string {
	labels := make([]string, len(i.Labels))
	for n, l := range i.Labels {
		labels[n] = l.Name
	}
	state := i.State
	if i.Reason != "" && i.State == "closed" {
		state += " (" + i.Reason + ")"
	}
	branches := ""
	if i.Head.Label != "" {
		branches = i.Head.Label + " into " + i.Base.Label
	}
	posts := make([]post, len(comments))
	for n, c := range comments {
		posts[n] = post{"", c.User.Login, c.Created, c.Body}
	}
	return thread(fmt.Sprintf("%s (#%d)", i.Title, i.Number), [][2]string{
		{"Repository", repo}, {"State", state}, {"Author", i.User.Login}, {"Created", day(i.Created)}, {"Updated", day(i.Updated)},
		{"Closed", day(i.Closed)}, {"Merged", day(i.Merged)}, {"Labels", strings.Join(labels, ", ")}, {"Branches", branches},
	}, i.Body, "Comments"+ofTotal(len(comments), i.Comments), posts)
}

// Kinds implements Searcher.
func (g *GitHub) Kinds() []string { return []string{KindRepositories, KindCode, KindIssues} }

// Search implements Searcher.
func (g *GitHub) Search(ctx context.Context, q Query) (*Results, error) {
	text, sort := q.Text, ""
	if q.Repo != "" {
		text += " repo:" + q.Repo
	}
	accept := jsonType
	switch q.Kind {
	case KindRepositories:
		if !strings.Contains(text, "archived:") {
			text += " archived:false"
		}
		sort = map[string]string{SortPopularity: "stars", SortUpdated: "updated"}[q.Sort]
	case KindIssues:
		sort = map[string]string{SortPopularity: "comments", SortUpdated: "updated"}[q.Sort]
	case KindCode:
		if g.Token == "" {
			return nil, noCodeSearch("GitHub allows code search only with a token, and none is configured", gitHubWeb)
		}
		accept = "application/vnd.github.text-match+json"
	}
	v := url.Values{"q": {text}, "per_page": {strconv.Itoa(g.PageSize)}, "page": {strconv.Itoa(q.Page)}}
	if sort != "" {
		v.Set("sort", sort)
		v.Set("order", "desc")
	}
	var r struct {
		Total      int  `json:"total_count"`
		Incomplete bool `json:"incomplete_results"`
		Items      []struct {
			gitHubRepo
			Title   string    `json:"title"`
			State   string    `json:"state"`
			Updated string    `json:"updated_at"`
			Pull    *struct{} `json:"pull_request"`
			Path    string    `json:"path"`
			Repo    struct {
				FullName string `json:"full_name"`
				Private  bool   `json:"private"`
			} `json:"repository"`
			Matches []struct {
				Fragment string `json:"fragment"`
			} `json:"text_matches"`
		} `json:"items"`
	}
	if _, err := g.Hub.get(ctx, g.request("/search/"+q.Kind+"?"+v.Encode(), accept), &r); err != nil {
		return nil, err
	}
	out := &Results{Total: &r.Total}
	if r.Incomplete {
		out.Note = "the search took too long at GitHub, so results may be missing"
	}
	for _, i := range r.Items {
		if i.Private || i.Repo.Private {
			continue // the token may see more than the users should
		}
		h := Hit{OpenURL: i.URL}
		switch q.Kind {
		case KindRepositories:
			h.Name, h.Description, h.Popularity, h.Updated, h.License = i.FullName, i.Description, &i.Stars, day(i.PushedAt), i.license()
			if i.Archived {
				h.State = "archived"
			}
		case KindIssues:
			h.Name, h.State, h.Updated = i.Title, "issue, "+i.State, day(i.Updated)
			if i.Pull != nil {
				h.State = "pull request, " + i.State
			}
		case KindCode:
			h.Name = i.Repo.FullName + "/" + i.Path
			for _, m := range i.Matches {
				h.Description += m.Fragment + " "
			}
		}
		out.Hits = append(out.Hits, h)
	}
	return out, nil
}
