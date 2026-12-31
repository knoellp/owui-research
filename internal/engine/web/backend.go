package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/knoellp/owui-research/internal/config"
	"github.com/knoellp/owui-research/internal/core"
)

// Backend is a service that speaks the external web loader protocol of Open
// WebUI. Its address comes from the configuration only.
type Backend struct {
	URL      *url.URL
	Key      config.Secret
	MaxBytes int64
	Client   *http.Client
}

// NewBackend returns a client that ignores proxy settings and redirects.
func NewBackend(u *url.URL, key config.Secret, maxBytes int64) *Backend {
	return &Backend{URL: u, Key: key, MaxBytes: maxBytes, Client: &http.Client{
		Transport:     &http.Transport{MaxIdleConnsPerHost: 4},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func backendError(err error, format string, args ...any) *core.Error {
	return &core.Error{Code: core.CodeBackend, Message: "HTML backend: " + fmt.Sprintf(format, args...), Err: err}
}

// Load asks the backend for one page.
func (b *Backend) Load(ctx context.Context, pageURL string) (*Page, *core.Error) {
	body, err := json.Marshal(map[string][]string{"urls": {pageURL}})
	if err != nil {
		return nil, backendError(err, "cannot build the request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.URL.String(), bytes.NewReader(body))
	if err != nil {
		return nil, backendError(err, "cannot build the request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if b.Key != "" {
		req.Header.Set("Authorization", "Bearer "+b.Key.Reveal())
	}
	resp, err := b.Client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, backendError(err, "no answer in time")
		}
		return nil, backendError(err, "not reachable")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, backendError(nil, "HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, b.MaxBytes+1))
	if err != nil {
		return nil, backendError(err, "the answer is incomplete")
	}
	if int64(len(raw)) > b.MaxBytes {
		return nil, backendError(nil, "the answer is too large")
	}
	var docs []struct {
		PageContent string `json:"page_content"`
		Metadata    struct {
			Title any `json:"title"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(raw, &docs); err != nil {
		return nil, backendError(err, "the answer is not a list of documents")
	}
	if len(docs) == 0 || strings.TrimSpace(docs[0].PageContent) == "" {
		return nil, backendError(nil, "no content and no reason given")
	}
	title, _ := docs[0].Metadata.Title.(string)
	return &Page{Title: title, Markdown: []byte(docs[0].PageContent)}, nil
}
