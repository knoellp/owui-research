// Package web turns HTML pages into Markdown.
package web

import (
	"context"
	"fmt"
	"net/url"

	"github.com/knoellp/owui-research/internal/config"
	"github.com/knoellp/owui-research/internal/core"
)

// Page is the readable content of an HTML page.
type Page struct {
	Title    string
	Markdown []byte
}

// Engine extracts pages with the built-in extraction, a backend, or both.
type Engine struct {
	Mode    config.HTMLMode
	Backend *Backend // nil without a configured backend
}

// Extract converts a fetched page. finalURL is the address it came from,
// after validated redirects.
func (e *Engine) Extract(ctx context.Context, html []byte, finalURL string) (*Page, *core.Error) {
	if e.Mode == config.HTMLBackend && e.Backend != nil {
		return e.Backend.Load(ctx, finalURL)
	}
	u, err := url.Parse(finalURL)
	if err != nil {
		return nil, core.AsError(err)
	}
	page, problem := builtin(html, u)
	if problem == nil || e.Mode != config.HTMLBuiltinThenBackend || e.Backend == nil {
		return page, problem
	}
	page, second := e.Backend.Load(ctx, finalURL)
	if second != nil {
		problem.Message += fmt.Sprintf("; the HTML backend did not help either (%s)", second.Message)
		return nil, problem
	}
	return page, nil
}
