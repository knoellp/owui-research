// Package engine turns URLs into stored sources.
package engine

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine/web"
	"github.com/knoellp/owui-research/internal/fetch"
	"github.com/knoellp/owui-research/internal/security"
	"github.com/knoellp/owui-research/internal/store"
)

const (
	retryDelay = 500 * time.Millisecond
	// retryReserve is the time a second attempt needs at least.
	retryReserve = 2 * time.Second
)

// Fetcher retrieves a URL. Error results may come with a response.
type Fetcher interface {
	Get(ctx context.Context, url string) (*fetch.Response, error)
}

// Engine opens URLs.
type Engine struct {
	Guard *security.Guard
	Fetch Fetcher
	HTML  *web.Engine
	Store *store.Store
	Fresh time.Duration // maximum age for answering from the store
	Log   *slog.Logger
}

// Document is an opened source with its content.
type Document struct {
	Source core.Source // ID is empty if the source could not be stored
	Body   []byte
	Cached bool
}

// Failure is an error together with the explanation the upstream sent.
type Failure struct {
	*core.Error
	Body []byte // text, may be nil
}

// Open returns the content of a URL. With stored set, a stored source is used
// whatever its age, so that paging stays within one snapshot.
func (e *Engine) Open(ctx context.Context, rawURL string, stored bool) (*Document, *Failure) {
	u, err := e.Guard.Parse(rawURL)
	if err != nil {
		return nil, &Failure{Error: core.AsError(err)}
	}
	key := u.String()
	if src, err := e.Store.ByURL(key); err == nil && (stored || time.Since(src.FetchedAt) < e.Fresh) {
		if body, err := e.Store.Body(src); err == nil {
			return &Document{Source: *src, Body: body, Cached: true}, nil
		}
	}

	resp, err := e.fetch(ctx, key)
	if err != nil {
		f := &Failure{Error: core.AsError(err)}
		if resp != nil {
			switch resp.Class.Format.Kind() {
			case core.KindJSON, core.KindXML, core.KindText, core.KindCSV:
				f.Body = resp.Body
			}
		}
		return nil, f
	}
	if err := supported(resp.Class.Format); err != nil {
		err.HTTPStatus = resp.Status
		return nil, &Failure{Error: err}
	}
	doc := &Document{Body: resp.Body, Source: core.Source{
		Kind: resp.Class.Format.Kind(), Format: resp.Class.Format,
		OriginURL: key, FinalURL: resp.FinalURL, CiteURL: key,
		FetchedAt: resp.FetchedAt, HTTPStatus: resp.Status,
		MediaType: resp.Class.Declared, Mismatch: resp.Class.Mismatch, Lossy: resp.Class.Lossy,
		ETag: resp.ETag, Owner: core.OwnerPublic,
	}}
	if doc.Source.Kind == core.KindWeb {
		page, problem := e.HTML.Extract(ctx, resp.Body, resp.FinalURL)
		if problem != nil {
			problem.HTTPStatus = resp.Status
			return nil, &Failure{Error: problem}
		}
		doc.Body, doc.Source.Title, doc.Source.Format = page.Markdown, page.Title, core.FormatMarkdown
	}
	if err := e.Store.Put(&doc.Source, doc.Body); err != nil {
		e.Log.ErrorContext(ctx, "the content is delivered but not stored", "error", err)
	}
	return doc, nil
}

func supported(f core.Format) *core.Error {
	switch f.Kind() {
	case core.KindDocument:
		return &core.Error{Code: core.CodeUnsupportedType, Message: "PDF and Office documents are not supported here"}
	case core.KindBinary:
		return &core.Error{Code: core.CodeUnsupportedType, Message: "this is a binary file without readable text"}
	}
	return nil
}

// fetch retries at most once. It is the only place that retries.
func (e *Engine) fetch(ctx context.Context, url string) (*fetch.Response, error) {
	resp, err := e.Fetch.Get(ctx, url)
	if err == nil {
		return resp, nil
	}
	first := core.AsError(err)
	delay := max(retryDelay, first.RetryAfter)
	switch first.Code {
	case core.CodeConnect, core.CodeTLS, core.CodeUpstream5xx:
	case core.CodeRateLimited:
		if first.RetryAfter == 0 {
			return resp, err
		}
	default:
		return resp, err
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < delay+retryReserve {
		return resp, err
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return resp, err
	case <-timer.C:
	}
	resp, err = e.Fetch.Get(ctx, url)
	if err != nil {
		again := *core.AsError(err)
		again.Message = fmt.Sprintf("%s, retried once", again.Message)
		return resp, &again
	}
	return resp, nil
}
