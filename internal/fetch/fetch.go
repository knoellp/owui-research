// Package fetch retrieves external resources through the target guard, with
// hard limits, and determines what was received.
package fetch

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
	"golang.org/x/time/rate"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/security"
)

const (
	dialTimeout      = 10 * time.Second
	maxHeaderBytes   = 256 << 10
	maxErrorBody     = 64 << 10
	maxTrackedHosts  = 1024
	redirectBodySize = 4 << 10
)

// Options configures a Client.
type Options struct {
	Guard        *security.Guard
	Resolver     *net.Resolver // nil means the system resolver
	ProxyURL     *url.URL      // nil means direct connections
	Timeout      time.Duration // one fetch including redirects
	QueueTimeout time.Duration // waiting for the rate limit before the fetch
	MaxBytes     int64         // decompressed
	MaxRedirects int
	HostRPS      float64
	HostRates    map[string]float64 // requests per second for single hosts
	UserAgent    string
}

// Client fetches resources. It is safe for concurrent use.
type Client struct {
	o      Options
	http   *http.Client
	flight singleflight.Group
	hosts  hostLimits
}

// Response is a received resource. It may be shared between callers and must
// not be modified.
type Response struct {
	FinalURL    string // after redirects, without fragment
	Status      int
	Header      http.Header
	ContentType string // as sent
	ETag        string
	FetchedAt   time.Time
	Body        []byte // UTF-8 for text formats, original bytes otherwise
	Truncated   bool   // only possible for the body of an error status
	Class       Class
}

// New returns a client. Proxy settings from the environment are ignored.
func New(o Options) *Client {
	dialer := &net.Dialer{Timeout: dialTimeout, Resolver: o.Resolver}
	t := &http.Transport{
		DialContext:            dialer.DialContext,
		TLSHandshakeTimeout:    dialTimeout,
		MaxResponseHeaderBytes: maxHeaderBytes,
		MaxIdleConns:           100,
		MaxIdleConnsPerHost:    4,
		IdleConnTimeout:        time.Minute,
		ForceAttemptHTTP2:      true,
		DisableCompression:     true, // decompressed here, so that MaxBytes applies
	}
	if o.ProxyURL != nil {
		// The only address dialed is the configured proxy. The proxy itself
		// has to enforce rules for the final destination.
		t.Proxy = http.ProxyURL(o.ProxyURL)
	} else {
		dialer.Control = o.Guard.Control
	}
	return &Client{
		o: o,
		http: &http.Client{
			Transport:     t,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		hosts: hostLimits{rps: o.HostRPS, rates: o.HostRates, m: map[string]*rate.Limiter{}},
	}
}

// Request is a URL with additional headers. They are sent to the host of the
// URL only, and never over an insecure connection after a redirect.
type Request struct {
	URL    string
	Header http.Header
}

// Get fetches a URL without additional headers.
func (c *Client) Get(ctx context.Context, rawURL string) (*Response, error) {
	return c.Request(ctx, Request{URL: rawURL})
}

// Request fetches a URL. Errors are always *core.Error. For an error status both
// results are set, because the body often explains the error. Concurrent calls
// for the same URL share one fetch, which goes on when a single caller leaves.
func (c *Client) Request(ctx context.Context, req Request) (*Response, error) {
	u, err := c.o.Guard.Parse(req.URL)
	if err != nil {
		return nil, core.AsError(err)
	}
	type result struct {
		resp *Response
		err  error
	}
	var key strings.Builder
	key.WriteString(u.String() + "\n")
	_ = req.Header.Write(&key)
	ch := c.flight.DoChan(key.String(), func() (v any, _ error) {
		var r result
		defer func() {
			if p := recover(); p != nil { // singleflight would end the process
				r = result{err: &core.Error{Code: core.CodeInternal, Message: "unexpected error", Err: fmt.Errorf("panic: %v", p)}}
			}
			v = r
		}()
		r.resp, r.err = c.fetch(context.WithoutCancel(ctx), u, req.Header)
		return r, nil
	})
	select {
	case <-ctx.Done():
		return nil, core.AsError(ctx.Err())
	case res := <-ch:
		r := res.Val.(result)
		if r.err != nil {
			return r.resp, core.AsError(r.err)
		}
		return r.resp, nil
	}
}

func (c *Client) fetch(ctx context.Context, u *url.URL, header http.Header) (*Response, error) {
	u, resp, cancel, err := c.open(ctx, u, header, c.o.Timeout)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer func() { _ = resp.Body.Close() }()
	return c.read(u, resp)
}

// Stream passes the body of a successful response to f, for content that is
// too large for memory. More than limit bytes are an error.
func (c *Client) Stream(ctx context.Context, req Request, timeout time.Duration, limit int64, f func(io.Reader) error) error {
	u, err := c.o.Guard.Parse(req.URL)
	if err != nil {
		return core.AsError(err)
	}
	header := req.Header.Clone()
	if header == nil {
		header = http.Header{}
	}
	header.Set("Accept-Encoding", "identity")
	u, resp, cancel, err := c.open(ctx, u, header, timeout)
	if err != nil {
		return core.AsError(err)
	}
	defer cancel()
	defer func() { _ = resp.Body.Close() }()
	if err := statusError(u.Hostname(), resp); err != nil {
		return err
	}
	err = f(&cappedReader{r: resp.Body, left: limit, err: &core.Error{
		Code: core.CodeTooLarge, HTTPStatus: resp.StatusCode, Message: fmt.Sprintf("the response is larger than %d bytes", limit),
	}})
	if err != nil {
		return transferError(err, "the response ended early or is damaged")
	}
	return nil
}

// open follows redirects to the final response. The caller calls cancel after
// reading the body.
func (c *Client) open(ctx context.Context, u *url.URL, header http.Header, timeout time.Duration) (
	final *url.URL, _ *http.Response, cancel context.CancelFunc, err error,
) {
	queueCtx, cancelQueue := context.WithTimeout(ctx, c.o.QueueTimeout)
	defer cancelQueue()
	if err := c.hosts.wait(queueCtx, u.Hostname()); err != nil {
		return nil, nil, nil, err
	}
	ctx, stop := context.WithTimeout(ctx, timeout)
	defer func() {
		if err != nil {
			stop()
		}
	}()

	for hop := 0; ; hop++ {
		if err := c.o.Guard.Resolve(ctx, u); err != nil {
			return nil, nil, nil, err
		}
		resp, err := c.do(ctx, u, header)
		if err != nil {
			return nil, nil, nil, err
		}
		next, err := c.redirect(u, resp)
		if next == nil && err == nil {
			return u, resp, stop, nil
		}
		// Reading a short body lets the connection be reused.
		_, _ = io.CopyN(io.Discard, resp.Body, redirectBodySize)
		_ = resp.Body.Close()
		if err != nil {
			return nil, nil, nil, err
		}
		if hop >= c.o.MaxRedirects {
			return nil, nil, nil, &core.Error{
				Code: core.CodeAccessRestricted, HTTPStatus: resp.StatusCode,
				Message: fmt.Sprintf("more than %d redirects; the site may require cookies or a login", c.o.MaxRedirects),
			}
		}
		if next.Hostname() != u.Hostname() {
			if err := c.hosts.wait(ctx, next.Hostname()); err != nil {
				return nil, nil, nil, err
			}
		}
		if next.Host != u.Host || next.Scheme != "https" {
			header = nil
		}
		u = next
	}
}

func (c *Client) do(ctx context.Context, u *url.URL, header http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.o.UserAgent)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Encoding", "gzip")
	for name, values := range header {
		req.Header[http.CanonicalHeaderKey(name)] = values
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, transferError(err, "no valid HTTP response from "+u.Hostname())
	}
	return resp, nil
}

// transferError keeps what core.AsError recognises and turns the rest, mostly
// untyped protocol errors of net/http, into connect_error.
func transferError(err error, msg string) error {
	if e := core.AsError(err); e.Code != core.CodeInternal {
		return e
	}
	return &core.Error{Code: core.CodeConnect, Message: msg, Err: err}
}

// redirect returns the validated next URL, or nil if resp is not a redirect.
func (c *Client) redirect(from *url.URL, resp *http.Response) (*url.URL, error) {
	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return nil, nil
	}
	loc := resp.Header.Get("Location")
	if loc == "" {
		return nil, nil
	}
	ref, err := url.Parse(loc)
	if err != nil {
		return nil, &core.Error{Code: core.CodeInvalidURL, Message: "the server redirects to an invalid URL"}
	}
	next, err := c.o.Guard.Parse(from.ResolveReference(ref).String())
	if err != nil {
		e := *core.AsError(err)
		e.Message = "redirect refused: " + e.Message
		return nil, &e
	}
	return next, nil
}

func (c *Client) read(u *url.URL, resp *http.Response) (*Response, error) {
	out := &Response{
		FinalURL:    u.String(),
		Status:      resp.StatusCode,
		Header:      resp.Header,
		ContentType: resp.Header.Get("Content-Type"),
		ETag:        resp.Header.Get("ETag"),
		FetchedAt:   time.Now().UTC(),
	}
	statusErr := statusError(u.Hostname(), resp)
	limit := c.o.MaxBytes
	if statusErr != nil {
		limit = min(limit, maxErrorBody)
	}
	body, err := readBody(resp, limit)
	if err != nil {
		if statusErr == nil {
			return nil, err
		}
		out.Truncated = true // the status matters more than a broken error page
	}
	out.Class, out.Body = classify(body, out.ContentType, filename(resp.Header.Get("Content-Disposition"), u))
	if statusErr != nil {
		return out, statusErr
	}
	if len(strings.TrimSpace(string(out.Body[:min(len(out.Body), 4096)]))) == 0 && len(out.Body) <= 4096 {
		return out, &core.Error{Code: core.CodeEmptyContent, HTTPStatus: out.Status,
			Message: fmt.Sprintf("HTTP %d from %s without content", out.Status, u.Hostname())}
	}
	return out, nil
}

func statusError(host string, resp *http.Response) error {
	s := resp.StatusCode
	e := &core.Error{HTTPStatus: s, Message: fmt.Sprintf("HTTP %d from %s", s, host)}
	switch {
	case s >= 200 && s < 300:
		return nil
	case s == http.StatusTooManyRequests, s == http.StatusForbidden && resp.Header.Get("X-RateLimit-Remaining") == "0":
		e.Code = core.CodeRateLimited
	case s >= 500:
		e.Code = core.CodeUpstream5xx
	case s >= 400:
		e.Code = core.CodeHTTP4xx
	default:
		e.Code = core.CodeEmptyContent
		e.Message += " without a usable redirect target"
	}
	e.RetryAfter = retryAfter(resp.Header.Get("Retry-After"), time.Now())
	if e.Code == core.CodeRateLimited && e.RetryAfter == 0 {
		// GitHub names the end of the period as Unix time.
		if n, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			if d := time.Until(time.Unix(n, 0)); d > 0 && d < 24*time.Hour {
				e.RetryAfter = d.Round(time.Second)
			}
		}
	}
	return e
}

func retryAfter(v string, now time.Time) time.Duration {
	if n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 31); err == nil {
		return time.Duration(n) * time.Second // #nosec G115 -- limited to 31 bits
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

// readBody returns at most limit decompressed bytes. If there is more it
// returns the first limit bytes together with a too_large error.
func readBody(resp *http.Response, limit int64) ([]byte, error) {
	tooLarge := &core.Error{Code: core.CodeTooLarge, HTTPStatus: resp.StatusCode,
		Message: fmt.Sprintf("the response is larger than %d bytes", limit)}

	// The compressed size is limited too: a gzip stream can be endless
	// without ever producing output.
	raw := &cappedReader{r: resp.Body, left: limit, err: tooLarge}
	var r io.Reader = raw
	switch enc := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding"))); enc {
	case "", "identity":
	case "gzip", "x-gzip":
		zr, err := gzip.NewReader(raw)
		if errors.Is(err, io.EOF) {
			return nil, nil // no body at all
		}
		if err != nil {
			return nil, transferError(err, "the response is not valid gzip")
		}
		r = &cappedReader{r: zr, left: limit, err: tooLarge}
	default:
		return nil, &core.Error{Code: core.CodeUnsupportedType, HTTPStatus: resp.StatusCode,
			Message: "the server used a content encoding that was not requested"}
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return b, transferError(err, "the response ended early or is damaged")
	}
	return b, nil
}

// cappedReader fails with err once more than left bytes are available.
type cappedReader struct {
	r    io.Reader
	left int64
	err  error
}

func (c *cappedReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if c.left <= 0 {
		var probe [1]byte
		n, err := io.ReadFull(c.r, probe[:])
		if n > 0 {
			return 0, c.err
		}
		return 0, err
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}

// providerShare is the part of a provider's limit that is used.
const providerShare = 0.8

// hostLimits keeps one rate limiter per host.
type hostLimits struct {
	rps   float64
	rates map[string]float64
	mu    sync.Mutex
	m     map[string]*rate.Limiter
}

func (h *hostLimits) wait(ctx context.Context, host string) error {
	if err := h.get(host).Wait(ctx); err != nil {
		return &core.Error{Code: core.CodeTimeout, Err: err,
			Message: "too many queued requests for " + host + "; the local rate limit was not available in time"}
	}
	return nil
}

func (h *hostLimits) get(host string) *rate.Limiter {
	host = strings.TrimSuffix(host, ".")
	h.mu.Lock()
	defer h.mu.Unlock()
	if l := h.m[host]; l != nil {
		return l
	}
	if rps, ok := h.rates[host]; ok {
		// These are limits of the provider: no burst, and some distance,
		// because requests do not arrive as evenly as they are sent.
		l := rate.NewLimiter(rate.Limit(rps*providerShare), 1)
		h.m[host] = l
		return l
	}
	burst := max(1, int(math.Ceil(h.rps)))
	if len(h.m) >= maxTrackedHosts {
		for k, l := range h.m {
			if l.Tokens() >= float64(burst) { // idle: a new limiter behaves the same
				delete(h.m, k)
			}
		}
	}
	l := rate.NewLimiter(rate.Limit(h.rps), burst)
	h.m[host] = l
	return l
}
