// Package engine turns URLs into stored sources.
package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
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

// Opener opens the URLs of one service through its API.
type Opener interface {
	// Match reports whether the opener is responsible, and returns the
	// address under which the content is stored and cited.
	Match(u *url.URL) (address string, ok bool)
	// Open returns the content for an address from Match. The engine fills in
	// the general fields of the source.
	Open(ctx context.Context, address string) (*Document, error)
}

// Requester is a Fetcher that can send headers.
type Requester interface {
	Fetcher
	Request(ctx context.Context, req fetch.Request) (*fetch.Response, error)
}

// ErrGeneric is returned by an Opener that is not responsible after all. The
// engine then fetches the address like any other page.
var ErrGeneric = errors.New("not a known kind of page")

// Engine opens URLs.
type Engine struct {
	Guard   *security.Guard
	Fetch   Fetcher
	Openers []Opener // asked in order before the generic way
	HTML    *web.Engine
	// Documents is nil without a backend for PDF and Office documents.
	Documents Converter
	Store     *store.Store
	Fresh     time.Duration // maximum age for answering from the store
	Log       *slog.Logger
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
	var opener Opener
	for _, o := range e.Openers {
		if address, ok := o.Match(u); ok {
			key, opener = address, o
			break
		}
	}
	if src, err := e.Store.ByURL(key); err == nil && (stored || time.Since(src.FetchedAt) < e.Fresh) {
		if body, err := e.Store.Body(src); err == nil {
			return &Document{Source: *src, Body: body, Cached: true}, nil
		}
	}
	if opener != nil {
		doc, err := opener.Open(ctx, key)
		if err == nil {
			if doc.Source.Format.Kind() == core.KindDocument {
				if err := e.convert(ctx, doc); err != nil {
					return nil, &Failure{Error: err}
				}
			}
			e.complete(ctx, doc, key)
			return doc, nil
		}
		if !errors.Is(err, ErrGeneric) {
			return nil, &Failure{Error: core.AsError(err)}
		}
	}

	resp, err := e.Fetch.Get(ctx, key)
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
	doc := &Document{Body: resp.Body, Source: core.Source{
		Kind: resp.Class.Format.Kind(), Format: resp.Class.Format,
		OriginURL: key, FinalURL: resp.FinalURL, CiteURL: key,
		FetchedAt: resp.FetchedAt, HTTPStatus: resp.Status,
		MediaType: resp.Class.Declared, Mismatch: resp.Class.Mismatch, Lossy: resp.Class.Lossy,
		ETag: resp.ETag, Owner: core.OwnerPublic,
	}}
	switch doc.Source.Kind {
	case core.KindBinary:
		return nil, &Failure{Error: supported(doc.Source.Format)}
	case core.KindDocument:
		if err := e.convert(ctx, doc); err != nil {
			err.HTTPStatus = resp.Status
			return nil, &Failure{Error: err}
		}
	case core.KindWeb:
		page, problem := e.HTML.Extract(ctx, resp.Body, resp.FinalURL)
		if problem != nil {
			problem.HTTPStatus = resp.Status
			return nil, &Failure{Error: problem}
		}
		doc.Body, doc.Source.Title, doc.Source.Format = page.Markdown, page.Title, core.FormatMarkdown
	}
	e.store(ctx, doc)
	return doc, nil
}

// complete fills in the general fields of a source from an Opener.
func (e *Engine) complete(ctx context.Context, doc *Document, address string) {
	src := &doc.Source
	src.OriginURL, src.FetchedAt, src.HTTPStatus, src.Owner = address, time.Now().UTC(), 200, core.OwnerPublic
	if src.FinalURL == "" {
		src.FinalURL = address
	}
	if src.CiteURL == "" {
		src.CiteURL = address
	}
	e.store(ctx, doc)
}

func (e *Engine) store(ctx context.Context, doc *Document) {
	if err := e.Store.Put(&doc.Source, doc.Body); err != nil {
		e.Log.ErrorContext(ctx, "the content is delivered but not stored", "error", err)
	}
}

func supported(f core.Format) *core.Error {
	switch f.Kind() {
	case core.KindDocument:
		return &core.Error{Code: core.CodeUnsupportedType, Message: "PDF and Office documents need a converter, and none is configured; an administrator can set up Docling for this service (RESEARCH_DOCLING_URL) or as the document engine of Open WebUI"}
	case core.KindBinary:
		return &core.Error{Code: core.CodeUnsupportedType, Message: "this is a binary file without readable text"}
	}
	return nil
}

// Retry returns a Requester that tries again at most once. It is the only place
// that retries.
func Retry(r Requester) Requester { return retrier{r} }

type retrier struct{ next Requester }

func (r retrier) Get(ctx context.Context, url string) (*fetch.Response, error) {
	return r.Request(ctx, fetch.Request{URL: url})
}

func (r retrier) Request(ctx context.Context, req fetch.Request) (*fetch.Response, error) {
	resp, err := r.next.Request(ctx, req)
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
	resp, err = r.next.Request(ctx, req)
	if err != nil {
		again := *core.AsError(err)
		again.Message = fmt.Sprintf("%s, retried once", again.Message)
		return resp, &again
	}
	return resp, nil
}
