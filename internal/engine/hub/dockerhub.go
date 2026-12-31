package hub

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine"
	"github.com/knoellp/owui-research/internal/fetch"
)

const dockerHubWeb = "https://hub.docker.com"

// DockerHub opens the pages of images.
type DockerHub struct{ Hub *Hub }

// Name implements Searcher.
func (d *DockerHub) Name() string { return "dockerhub" }

// Kinds implements Searcher.
func (d *DockerHub) Kinds() []string { return []string{KindImages} }

// Search implements Searcher. The API reference has no search.
func (d *DockerHub) Search(context.Context, Query) (*Results, error) {
	return nil, &core.Error{Code: core.CodeInvalidArgument, Message: "Docker Hub has no public search API; use search_web to find the image, " +
		"then fetch_url on https://hub.docker.com/r/owner/name, or https://hub.docker.com/_/name for an official image"}
}

// image returns the namespace and name of an image page.
func image(u *url.URL) (string, string, bool) {
	s := segments(u)
	switch {
	case u.Hostname() != "hub.docker.com" || u.Port() != "":
	case len(s) >= 2 && s[0] == "_":
		return "library", s[1], true
	case len(s) >= 3 && s[0] == "r":
		return s[1], s[2], true
	}
	return "", "", false
}

// Match implements engine.Opener.
func (d *DockerHub) Match(u *url.URL) (string, bool) {
	namespace, name, ok := image(u)
	if namespace == "library" {
		return dockerHubWeb + "/_/" + escape(name), ok
	}
	return dockerHubWeb + "/r/" + escape(namespace+"/"+name), ok
}

// Open implements engine.Opener.
func (d *DockerHub) Open(ctx context.Context, address string) (*engine.Document, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	namespace, name, ok := image(u)
	if !ok {
		return nil, engine.ErrGeneric
	}
	api := dockerHubWeb + "/v2/namespaces/" + escape(namespace) + "/repositories/" + escape(name)
	var r struct {
		Description string `json:"description"`
		Full        string `json:"full_description"`
		Stars       int    `json:"star_count"`
		Pulls       int64  `json:"pull_count"`
		Updated     string `json:"last_updated"`
		Private     bool   `json:"is_private"`
	}
	if _, err := d.Hub.get(ctx, fetch.Request{URL: api}, &r); err != nil {
		return nil, err
	}
	var tags struct {
		Count   int `json:"count"`
		Results []struct {
			Name    string `json:"name"`
			Size    int64  `json:"full_size"`
			Updated string `json:"last_updated"`
			Digest  string `json:"digest"`
			Images  []struct {
				OS   string `json:"os"`
				Arch string `json:"architecture"`
			} `json:"images"`
		} `json:"results"`
	}
	if _, err := d.Hub.get(ctx, fetch.Request{URL: api + "/tags?page_size=25"}, &tags); err != nil {
		return nil, err
	}
	title := namespace + "/" + name
	if namespace == "library" {
		title = name
	}
	var b strings.Builder
	b.WriteString(thread(title, [][2]string{
		{"Description", r.Description}, {"Stars", strconv.Itoa(r.Stars)}, {"Pulls", strconv.FormatInt(r.Pulls, 10)}, {"Last update", day(r.Updated)},
	}, "", "", nil))
	fmt.Fprintf(&b, "\n## Tags%s\n\n| Tag | Updated | Compressed size | Platforms | Digest |\n| --- | --- | --- | --- | --- |\n", ofTotal(len(tags.Results), tags.Count))
	for _, t := range tags.Results {
		var platforms []string
		for _, i := range t.Images {
			if p := i.OS + "/" + i.Arch; i.OS != "unknown" && !slices.Contains(platforms, p) {
				platforms = append(platforms, p)
			}
		}
		fmt.Fprintf(&b, "| %s | %s | %d bytes | %s | %s |\n", t.Name, day(t.Updated), t.Size, strings.Join(platforms, ", "), t.Digest)
	}
	if full := strings.TrimSpace(r.Full); full != "" {
		fmt.Fprintf(&b, "\n## Overview\n\n%s\n", full)
	}
	doc := document(title, b.String(), address)
	doc.Source.Kind, doc.Source.Format = core.KindHubItem, core.FormatMarkdown
	doc.Source.IDs = map[string]string{"host": d.Name(), "image": namespace + "/" + name}
	return doc, nil
}
