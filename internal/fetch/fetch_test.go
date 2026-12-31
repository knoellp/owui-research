package fetch

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/security"
)

func options() Options {
	return Options{
		Guard:   security.NewGuard(true, nil, nil),
		Timeout: 5 * time.Second, QueueTimeout: 5 * time.Second,
		MaxBytes: 1 << 20, MaxRedirects: 3, HostRPS: 1000, UserAgent: "test-agent",
	}
}

func server(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

func errorWithCode(t *testing.T, err error, code core.Code) *core.Error {
	t.Helper()
	var e *core.Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("got %v, want code %s", err, code)
	}
	return e
}

func wantCode(t *testing.T, err error, code core.Code) {
	t.Helper()
	_ = errorWithCode(t, err, code)
}

func gz(b []byte) []byte {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, _ = w.Write(b)
	_ = w.Close()
	return buf.Bytes()
}

func TestGet(t *testing.T) {
	s := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "test-agent" || r.Header.Get("Accept-Encoding") != "gzip" {
			t.Errorf("unexpected headers: %v", r.Header)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"v1"`)
		if r.URL.Path == "/gzip" {
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(gz([]byte(`{"a":1}`)))
			return
		}
		_, _ = w.Write([]byte(`{"a":1}`))
	})
	for _, p := range []string{"/plain?q=1#part", "/gzip"} {
		resp, err := New(options()).Get(t.Context(), s.URL+p)
		if err != nil {
			t.Fatal(err)
		}
		want, _, _ := strings.Cut(s.URL+p, "#")
		if string(resp.Body) != `{"a":1}` || resp.Class.Format != core.FormatJSON || resp.ETag != `"v1"` || resp.FinalURL != want {
			t.Errorf("%s: %+v", p, resp)
		}
	}
}

func TestFailures(t *testing.T) {
	bomb := gz(make([]byte, 5<<20))
	emptyMembers := bytes.Repeat(gz(nil), 60000)
	h := map[string]http.HandlerFunc{
		"/404": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"error":"unknown id"}`)
		},
		"/429": func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Retry-After", "7"); w.WriteHeader(429) },
		"/503": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) },
		"/500-large": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(500)
			_, _ = w.Write(bytes.Repeat([]byte("x"), 2*maxErrorBody))
		},
		"/304":   func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(304) },
		"/empty": func(http.ResponseWriter, *http.Request) {},
		"/blank": func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, " \n ") },
		"/large": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(bytes.Repeat([]byte("x"), 1<<20+1)) },
		"/bomb": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(bomb)
		},
		"/endless-gzip": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(emptyMembers)
		},
		"/bad-gzip": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = io.WriteString(w, "this is not gzip data")
		},
		"/brotli": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Encoding", "br")
			_, _ = io.WriteString(w, "x")
		},
		"/short": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, "x")
		},
		"/headers": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X", strings.Repeat("x", 2*maxHeaderBytes))
		},
	}
	s := server(t, func(w http.ResponseWriter, r *http.Request) { h[r.URL.Path](w, r) })
	tests := []struct {
		path   string
		code   core.Code
		status int
	}{
		{"/404", core.CodeHTTP4xx, 404},
		{"/429", core.CodeRateLimited, 429},
		{"/503", core.CodeUpstream5xx, 503},
		{"/500-large", core.CodeUpstream5xx, 500},
		{"/304", core.CodeEmptyContent, 304},
		{"/empty", core.CodeEmptyContent, 200},
		{"/blank", core.CodeEmptyContent, 200},
		{"/large", core.CodeTooLarge, 200},
		{"/bomb", core.CodeTooLarge, 200},
		{"/endless-gzip", core.CodeTooLarge, 200},
		{"/bad-gzip", core.CodeConnect, 0},
		{"/brotli", core.CodeUnsupportedType, 200},
		{"/short", core.CodeConnect, 0},
		{"/headers", core.CodeConnect, 0},
	}
	c := New(options())
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			resp, err := c.Get(t.Context(), s.URL+tt.path+"?api_key=hunter2")
			e := errorWithCode(t, err, tt.code)
			if e.HTTPStatus != tt.status {
				t.Errorf("status %d, want %d", e.HTTPStatus, tt.status)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Errorf("error leaks the query: %v", err)
			}
			switch tt.path {
			case "/404":
				if string(resp.Body) != `{"error":"unknown id"}` {
					t.Errorf("error body lost: %q", resp.Body)
				}
			case "/429":
				if e.RetryAfter != 7*time.Second {
					t.Errorf("Retry-After %v", e.RetryAfter)
				}
			case "/500-large":
				if !resp.Truncated || len(resp.Body) != maxErrorBody {
					t.Errorf("truncated %v, %d bytes", resp.Truncated, len(resp.Body))
				}
			}
		})
	}
}

func TestExactLimitIsAllowed(t *testing.T) {
	body := bytes.Repeat([]byte("x"), 1<<20)
	s := server(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
	resp, err := New(options()).Get(t.Context(), s.URL)
	if err != nil || len(resp.Body) != len(body) {
		t.Fatalf("%v", err)
	}
}

func TestSlowResponses(t *testing.T) {
	s := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/body" {
			_, _ = io.WriteString(w, "start")
			_ = http.NewResponseController(w).Flush()
		}
		<-r.Context().Done()
	})
	o := options()
	o.Timeout = 100 * time.Millisecond
	c := New(o)
	for _, p := range []string{"/header", "/body"} {
		_, err := c.Get(t.Context(), s.URL+p)
		wantCode(t, err, core.CodeTimeout)
	}
}

func TestConnectionErrors(t *testing.T) {
	s := httptest.NewServer(http.NotFoundHandler())
	closed := s.URL
	s.Close()
	_, err := New(options()).Get(t.Context(), closed)
	wantCode(t, err, core.CodeConnect)

	tlsServer := httptest.NewUnstartedServer(http.NotFoundHandler())
	tlsServer.Config.ErrorLog = log.New(io.Discard, "", 0)
	tlsServer.StartTLS()
	defer tlsServer.Close()
	_, err = New(options()).Get(t.Context(), tlsServer.URL) // certificate of an unknown authority
	wantCode(t, err, core.CodeTLS)
}

func TestRedirects(t *testing.T) {
	s := server(t, func(w http.ResponseWriter, r *http.Request) {
		var n int
		if _, err := fmt.Sscanf(r.URL.Path, "/hop/%d", &n); err == nil && n > 0 {
			http.Redirect(w, r, fmt.Sprintf("/hop/%d#x", n-1), http.StatusFound)
			return
		}
		switch r.URL.Path {
		case "/file":
			w.Header().Set("Location", "file:///etc/passwd")
			w.WriteHeader(302)
		case "/user":
			w.Header().Set("Location", "http://a:b@example.org/")
			w.WriteHeader(301)
		case "/none":
			w.WriteHeader(302)
		default:
			_, _ = io.WriteString(w, "done")
		}
	})
	c := New(options())
	resp, err := c.Get(t.Context(), s.URL+"/hop/3")
	if err != nil || resp.FinalURL != s.URL+"/hop/0" || string(resp.Body) != "done" {
		t.Fatalf("%+v %v", resp, err)
	}
	for p, code := range map[string]core.Code{
		"/hop/4": core.CodeAccessRestricted, "/file": core.CodeInvalidURL,
		"/user": core.CodeInvalidURL, "/none": core.CodeEmptyContent,
	} {
		_, err := c.Get(t.Context(), s.URL+p)
		wantCode(t, err, code)
	}
}

// The proxy stands in for public servers, so the real address rules apply.
func TestRedirectIntoBlockedRangeAndProxyMode(t *testing.T) {
	var internalHits atomic.Int32
	proxy := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "1.1.1.1" {
			internalHits.Add(1)
			return
		}
		if to := r.URL.Query().Get("to"); to != "" {
			w.Header().Set("Location", to)
			w.WriteHeader(307)
			return
		}
		_, _ = io.WriteString(w, "public")
	})
	o := options()
	o.Guard = security.NewGuard(false, nil, nil)
	o.ProxyURL, _ = url.Parse(proxy.URL)
	c := New(o)

	resp, err := c.Get(t.Context(), "http://1.1.1.1/")
	if err != nil || string(resp.Body) != "public" {
		t.Fatalf("proxy not used: %v", err)
	}
	for _, target := range []string{
		"http://127.0.0.1/", "http://169.254.169.254/latest/", "//10.0.0.1/", "http://[::ffff:10.0.0.1]/", "http://localhost/", proxy.URL,
	} {
		_, err := c.Get(t.Context(), "http://1.1.1.1/?to="+url.QueryEscape(target))
		wantCode(t, err, core.CodeBlockedTarget)
	}
	if internalHits.Load() != 0 {
		t.Error("a blocked target was requested")
	}
}

// fakeDNS answers A queries with the given addresses in turn; the last one
// repeats.
func fakeDNS(t *testing.T, answers ...string) *net.Resolver {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0") //nolint:noctx // test helper
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		buf := make([]byte, 1500)
		for n := 0; ; {
			size, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			var m dnsmessage.Message
			if m.Unpack(buf[:size]) != nil || len(m.Questions) != 1 {
				continue
			}
			q := m.Questions[0]
			reply := dnsmessage.Message{
				Header:    dnsmessage.Header{ID: m.ID, Response: true, RecursionAvailable: true},
				Questions: m.Questions,
			}
			if q.Type == dnsmessage.TypeA {
				a := netip.MustParseAddr(answers[min(n, len(answers)-1)]).As4()
				n++
				reply.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: q.Name, Type: q.Type, Class: q.Class},
					Body:   &dnsmessage.AResource{A: a},
				}}
			}
			if out, err := reply.Pack(); err == nil {
				_, _ = pc.WriteTo(out, from)
			}
		}
	}()
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "udp", pc.LocalAddr().String())
	}}
}

func TestDNSRebinding(t *testing.T) {
	var hits atomic.Int32
	s := server(t, func(http.ResponseWriter, *http.Request) { hits.Add(1) })
	_, port, _ := net.SplitHostPort(s.Listener.Addr().String())

	for name, answers := range map[string][]string{
		"changes after the check": {"1.1.1.1", "127.0.0.1"},
		"private from the start":  {"127.0.0.1"},
	} {
		t.Run(name, func(t *testing.T) {
			o := options()
			o.Resolver = fakeDNS(t, answers...)
			o.Guard = security.NewGuard(false, nil, o.Resolver)
			_, err := New(o).Get(t.Context(), "http://rebind.example.:"+port+"/")
			wantCode(t, err, core.CodeBlockedTarget)
		})
	}
	if hits.Load() != 0 {
		t.Error("the internal server was reached")
	}

	// The same setup without the guard reaches the server, so the test above
	// really exercises the dial check.
	o := options()
	o.Resolver = fakeDNS(t, "1.1.1.1", "127.0.0.1")
	o.Guard = security.NewGuard(true, nil, o.Resolver)
	_, err := New(o).Get(t.Context(), "http://rebind.example.:"+port+"/")
	wantCode(t, err, core.CodeEmptyContent)
	if hits.Load() != 1 {
		t.Error("the control request did not arrive")
	}
}

func TestConcurrentCallsShareOneFetch(t *testing.T) {
	var hits atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	s := server(t, func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) == 1 {
			close(started)
		}
		<-release
		_, _ = io.WriteString(w, "shared")
	})
	c := New(options())

	leaving, leave := context.WithCancel(t.Context())
	first := make(chan error, 1)
	go func() { _, err := c.Get(leaving, s.URL+"/#a"); first <- err }()
	<-started

	var wg sync.WaitGroup
	for i := range 5 {
		wg.Go(func() {
			resp, err := c.Get(t.Context(), fmt.Sprintf("%s/#%d", s.URL, i))
			if err != nil || string(resp.Body) != "shared" {
				t.Errorf("%v", err)
			}
		})
	}
	leave()
	wantCode(t, <-first, core.CodeTimeout)
	time.Sleep(50 * time.Millisecond) // let the others join
	close(release)
	wg.Wait()
	if hits.Load() != 1 {
		t.Errorf("%d requests, want 1", hits.Load())
	}
}

func TestRateLimit(t *testing.T) {
	s := server(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "x") })
	o := options()
	o.HostRPS = 20 // the burst is 20 as well
	c := New(o)
	start := time.Now()
	for i := range 24 {
		if _, err := c.Get(t.Context(), fmt.Sprintf("%s/%d", s.URL, i)); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d < 150*time.Millisecond {
		t.Errorf("24 requests took only %v", d)
	}

	o.HostRPS, o.QueueTimeout = 0.01, 50*time.Millisecond
	c = New(o)
	_, _ = c.Get(t.Context(), s.URL+"/a")
	_, err := c.Get(t.Context(), s.URL+"/b")
	wantCode(t, err, core.CodeTimeout)
}

func TestHostLimitsStayBounded(t *testing.T) {
	h := hostLimits{rps: 1, m: nil}
	c := New(options())
	h.m = c.hosts.m
	for i := range 3 * maxTrackedHosts {
		h.get(fmt.Sprintf("h%d.example", i))
	}
	if len(h.m) > maxTrackedHosts {
		t.Errorf("%d limiters", len(h.m))
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Duration{
		"": 0, "5": 5 * time.Second, "-1": 0, "soon": 0, "99999999999999": 0,
		"Thu, 01 Jan 2026 00:01:00 GMT": time.Minute, "Wed, 31 Dec 2025 00:00:00 GMT": 0,
	} {
		if got := retryAfter(v, now); got != want {
			t.Errorf("%q: %v, want %v", v, got, want)
		}
	}
}

// Some APIs take their key in the URL.
func TestErrorsDoNotShowTheQuery(t *testing.T) {
	c := New(options())
	for _, u := range []string{"http://127.0.0.1:1/?api_key=hunter2", "https://127.0.0.1:1/?api_key=hunter2", "http://no-such-host.invalid/?api_key=hunter2"} {
		_, err := c.Get(t.Context(), u)
		if err == nil {
			t.Fatal("no error")
		}
		for e := err; e != nil; e = errors.Unwrap(e) {
			if strings.Contains(fmt.Sprintf("%v %+v", e, e), "hunter2") {
				t.Errorf("%s: %v", u, e)
			}
		}
	}
}

func TestHeadersStayWithTheirHost(t *testing.T) {
	var got atomic.Value
	other := server(t, func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, "other")
	})
	first := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer hunter2" {
			t.Error("the header did not arrive")
		}
		http.Redirect(w, r, other.URL, http.StatusFound)
	})
	c := New(options())
	req := Request{URL: first.URL, Header: http.Header{"Authorization": {"Bearer hunter2"}}}
	if _, err := c.Request(t.Context(), req); err != nil || got.Load() != "" {
		t.Errorf("%v, the other host received %q", err, got.Load())
	}
	got.Store("x")
	if err := c.Stream(t.Context(), req, time.Second, 100, func(r io.Reader) error { _, err := io.Copy(io.Discard, r); return err }); err != nil || got.Load() != "" {
		t.Errorf("%v, the other host received %q", err, got.Load())
	}
}

func TestStream(t *testing.T) {
	s := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			w.WriteHeader(404)
		}
		_, _ = io.WriteString(w, strings.Repeat("x", 1000))
	})
	c := New(options())
	n := int64(0)
	read := func(r io.Reader) (err error) { n, err = io.Copy(io.Discard, r); return err }
	if err := c.Stream(t.Context(), Request{URL: s.URL}, time.Second, 1000, read); err != nil || n != 1000 {
		t.Errorf("%d %v", n, err)
	}
	wantCode(t, c.Stream(t.Context(), Request{URL: s.URL}, time.Second, 999, read), core.CodeTooLarge)
	wantCode(t, c.Stream(t.Context(), Request{URL: s.URL + "/missing"}, time.Second, 999, read), core.CodeHTTP4xx)
}

func TestExhaustedQuota(t *testing.T) {
	s := server(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
		w.WriteHeader(403)
	})
	_, err := New(options()).Get(t.Context(), s.URL)
	if e := errorWithCode(t, err, core.CodeRateLimited); e.RetryAfter < 59*time.Minute || e.RetryAfter > time.Hour {
		t.Errorf("%v", e.RetryAfter)
	}
}
