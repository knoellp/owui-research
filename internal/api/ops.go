// Package api contains the HTTP handlers.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/knoellp/owui-research/internal/obs"
)

// Build identifies the running binary.
type Build struct {
	Version string
	Commit  string
}

// Options configures the handler returned by New.
type Options struct {
	Build   Build
	DataDir string
	Log     *slog.Logger
	Loader  http.Handler // POST /crawl
	Write   *Write       // nil if saving is disabled
	Tools   *Tools       // nil disables the tool API
	MCP     *MCP         // nil or an empty key disables /mcp
	Process http.Handler // PUT /process, or nil
	// Backends are optional services by name. If one is missing, the service
	// is ready nevertheless.
	Backends map[string]*url.URL
	Metrics  *obs.Metrics // nil disables /metrics
}

// New returns the router with all enabled endpoints.
func New(o Options) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /ready", o.ready)
	if o.Loader != nil {
		mux.Handle("POST /crawl", o.Loader)
	}
	if o.Tools != nil && o.Tools.Key != "" {
		o.Tools.register(mux)
	}
	if o.MCP != nil && o.MCP.Key != "" {
		o.MCP.register(mux)
	}
	if o.Write != nil {
		o.Write.register(mux)
	}
	if o.Process != nil {
		mux.Handle("PUT /process", o.Process)
	}
	if o.Metrics != nil {
		mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
			o.Metrics.Write(w)
		})
	}
	mux.HandleFunc("GET /version", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"version": o.Build.Version, "commit": o.Build.Commit, "go": runtime.Version(),
		})
	})
	return mux
}

// ready reports whether the service can work. The configuration is valid
// whenever this handler runs, because the process exits on invalid values.
func (o Options) ready(w http.ResponseWriter, r *http.Request) {
	if err := checkWritable(o.DataDir); err != nil {
		o.Log.ErrorContext(r.Context(), "data directory is not writable", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status": "not_ready", "checks": map[string]string{"data_dir": "not writable"},
		})
		return
	}
	checks := map[string]string{"data_dir": "ok"}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for name, u := range o.Backends {
		wg.Go(func() {
			state := "ok"
			if !answers(r.Context(), u) {
				state = "degraded: not reachable"
			}
			mu.Lock()
			checks[name] = state
			mu.Unlock()
		})
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, map[string]any{"status": "ready", "checks": checks})
}

// probe ignores proxy settings and redirects.
var probe = &http.Client{
	Timeout:       2 * time.Second,
	Transport:     &http.Transport{DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// answers reports whether a backend sends any HTTP answer.
func answers(ctx context.Context, u *url.URL) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return false
	}
	resp, err := probe.Do(req)
	if err != nil {
		return false
	}
	return resp.Body.Close() == nil
}

func checkWritable(dir string) error {
	f, err := os.CreateTemp(dir, ".ready-*")
	if err != nil {
		return err
	}
	_, werr := f.WriteString("ok")
	cerr := f.Close()
	rerr := os.Remove(f.Name())
	for _, err := range []error{werr, cerr, rerr} {
		if err != nil {
			return err
		}
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v) // the client is gone if this fails
}

// marshal encodes like writeJSON.
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return bytes.TrimSpace(b.Bytes()), err
}
