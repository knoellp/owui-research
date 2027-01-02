//go:build live

package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/knoellp/owui-research/internal/api"
	"github.com/knoellp/owui-research/internal/config"
)

// live is the complete service, connected to the real internet. API keys come
// from the usual variables.
type live struct{ *httptest.Server }

func startLive(t *testing.T) *live {
	t.Helper()
	cfg, err := config.Load(append(os.Environ(), "RESEARCH_LOADER_API_KEY=k", "RESEARCH_TOOLS_API_KEY=k", "RESEARCH_DATA_DIR="+t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	h, _, err := build(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(api.New(h))
	t.Cleanup(s.Close)
	return &live{s}
}

func (l *live) post(t *testing.T, path string, in, out any) {
	t.Helper()
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", l.URL+path, strings.NewReader(string(b)))
	req.RequestURI = ""
	req.Header.Set("Authorization", "Bearer k")
	resp, err := l.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("%s: HTTP %d %v", path, resp.StatusCode, err)
	}
	if err := json.Unmarshal(body, out); err != nil {
		t.Fatal(err)
	}
}

func (l *live) crawl(t *testing.T, url string) string {
	t.Helper()
	var docs []struct {
		Content string `json:"page_content"`
	}
	l.post(t, "/crawl", map[string]any{"urls": []string{url}}, &docs)
	if len(docs) != 1 || docs[0].Content == "" {
		t.Fatalf("%s: %+v", url, docs)
	}
	return docs[0].Content
}

func contains(t *testing.T, s string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(s, w) {
			t.Errorf("missing %q in\n%.1500s", w, s)
		}
	}
}

func TestLivePubMed(t *testing.T) {
	l := startLive(t)
	var r struct {
		Error any
		Total int
		Query string `json:"executed_query"`
		Hits  []struct {
			PMID string
			URL  string `json:"open_url"`
		}
	}
	l.post(t, "/tools/search_science", map[string]any{
		"query": "vertebral osteomyelitis antibiotic duration", "types": []string{"rct"}, "year_from": 2010,
	}, &r)
	if r.Error != nil || r.Total < 1 || len(r.Hits) == 0 || r.Hits[0].PMID == "" || r.Query == "" {
		t.Fatalf("%+v", r)
	}
	contains(t, l.crawl(t, r.Hits[0].URL), "- PMID: "+r.Hits[0].PMID, "## Abstract")
	contains(t, l.crawl(t, "https://pubmed.ncbi.nlm.nih.gov/9500320/"), "**This publication was retracted.**", "Retracted in: ")
	contains(t, l.crawl(t, "https://pubmed.ncbi.nlm.nih.gov/33782057/"), "PMC8005924", "10.1136/bmj.n71")
	contains(t, l.crawl(t, "https://pubmed.ncbi.nlm.nih.gov/999999999/"), "ERROR not_found")
}

func TestLiveRepository(t *testing.T) {
	l := startLive(t)
	const sha = "dd63cdd5ee1124ca10ac73bdea8fae7744dc5be5"
	text := l.crawl(t, "https://github.com/open-webui/open-webui/tree/v0.14.3")
	contains(t, text, "repo=open-webui/open-webui@"+sha+" ref=v0.14.3", "- backend/")
	id := regexp.MustCompile(`source=(src_\w+)`).FindStringSubmatch(text)
	if id == nil {
		t.Fatalf("no source in %.300s", text)
	}
	var found struct {
		Error   any
		Total   int `json:"total_matches"`
		Matches []struct {
			Locator struct{ Path string }
			Line    string
		}
	}
	const file = "backend/open_webui/tools/builtin.py"
	l.post(t, "/tools/find_in_source", map[string]any{"source_id": id[1], "query": "async def fetch_url", "path_glob": "backend/**/*.py"}, &found)
	if found.Error != nil || len(found.Matches) == 0 || found.Matches[0].Locator.Path != file {
		t.Fatalf("%+v", found)
	}
	var read struct {
		Error   any
		Content string
		URL     string `json:"cite_url"`
	}
	l.post(t, "/tools/read_source", map[string]any{"source_id": id[1], "path": file, "unit": "lines", "start": 292, "end": 321}, &read)
	if read.Error != nil || read.URL != "https://github.com/open-webui/open-webui/blob/"+sha+"/"+file+"#L292-L321" {
		t.Fatalf("%+v", read)
	}
	contains(t, read.Content, "async def fetch_url(")
}

func TestLiveHubs(t *testing.T) {
	l := startLive(t)
	for _, tc := range []struct {
		url  string
		want []string
	}{
		{"https://gitlab.com/gitlab-org/cli/-/tree/v1.50.0", []string{"repo=gitlab-org/cli@", "- cmd/"}},
		{"https://gitlab.com/gitlab-org/cli/-/blob/v1.50.0/README.md", []string{"GLab"}},
		{"https://codeberg.org/Codeberg/pages-server/src/tag/v6.0/README.md", []string{"repo=Codeberg/pages-server@", "Codeberg Pages"}},
		{"https://codeberg.org/Codeberg/pages-server/issues/549", []string{"## Comments"}},
		{"https://huggingface.co/openai/whisper-large-v3", []string{"License: ", "model.safetensors"}},
		{"https://hub.docker.com/_/nginx", []string{"linux/amd64", "Quick reference"}},
	} {
		contains(t, l.crawl(t, tc.url), tc.want...)
	}
	for _, args := range []map[string]any{
		{"query": "open-webui", "sort": "popularity"},
		{"query": "fetch_url", "kind": "issues", "repo": "open-webui/open-webui"},
		{"query": "runner", "host": "gitlab"},
		{"query": "whisper", "host": "huggingface"},
		{"query": "forgejo", "host": "codeberg"},
	} {
		var r struct {
			Error *struct{ Code, Message string }
			Hits  []struct {
				URL string `json:"open_url"`
			}
		}
		l.post(t, "/tools/search_hub", args, &r)
		if r.Error != nil && r.Error.Code == "rate_limited" {
			t.Logf("%v: %s", args, r.Error.Message) // Codeberg does so under load
			continue
		}
		if r.Error != nil || len(r.Hits) == 0 || r.Hits[0].URL == "" {
			t.Errorf("%v: %+v", args, r)
		}
	}
}

// TestLiveGolden checks properties of real pages, not their exact text. A
// failure may also mean that the page has changed.
func TestLiveGolden(t *testing.T) {
	raw, err := os.ReadFile("testdata/golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var pages []struct {
		URL, Type, Error string
		Min              int
		Contains         []string
		Repo             bool
	}
	if err := json.Unmarshal(raw, &pages); err != nil {
		t.Fatal(err)
	}
	l := startLive(t)
	chars := regexp.MustCompile(` chars=(\d+) `)
	for _, p := range pages {
		t.Run(p.URL, func(t *testing.T) {
			t.Parallel()
			text := l.crawl(t, p.URL)
			first, _, _ := strings.Cut(text, "\n")
			if p.Error != "" {
				if !strings.HasPrefix(first, "[owui-research] ERROR "+p.Error+":") {
					t.Errorf("%.300s", text)
				}
				return
			}
			m := chars.FindStringSubmatch(first)
			if m == nil {
				t.Fatalf("%.500s", text)
			}
			if n, _ := strconv.Atoi(m[1]); n < p.Min {
				t.Errorf("only %d characters: %.500s", n, text)
			}
			if p.Type != "" && !strings.Contains(first, " type="+p.Type) || p.Repo != strings.Contains(first, " repo=") {
				t.Errorf("unexpected header: %s", first)
			}
			contains(t, text, p.Contains...)
		})
	}
}

func TestLiveScience(t *testing.T) {
	l := startLive(t)
	for _, source := range []string{"europepmc", "crossref", "openalex"} {
		if source == "openalex" && os.Getenv("RESEARCH_OPENALEX_API_KEY") == "" {
			continue
		}
		var r struct {
			Error any
			Total int
			Hits  []struct {
				Title string
				URL   string `json:"open_url"`
			}
		}
		l.post(t, "/tools/search_science", map[string]any{"query": "spondylodiscitis", "source": source, "year_from": 2015}, &r)
		if r.Error != nil || r.Total == 0 || len(r.Hits) == 0 || r.Hits[0].Title == "" || r.Hits[0].URL == "" {
			t.Errorf("%s: %+v", source, r)
		}
	}
}
