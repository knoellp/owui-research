//go:build live

package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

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
	s := httptest.NewServer(h)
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
