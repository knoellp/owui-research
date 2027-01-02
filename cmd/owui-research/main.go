// Command owui-research gives Open WebUI access to external information.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/knoellp/owui-research/internal/api"
	"github.com/knoellp/owui-research/internal/config"
	"github.com/knoellp/owui-research/internal/engine"
	"github.com/knoellp/owui-research/internal/engine/docling"
	"github.com/knoellp/owui-research/internal/engine/hub"
	"github.com/knoellp/owui-research/internal/engine/places"
	"github.com/knoellp/owui-research/internal/engine/science"
	"github.com/knoellp/owui-research/internal/engine/web"
	"github.com/knoellp/owui-research/internal/fetch"
	"github.com/knoellp/owui-research/internal/obs"
	"github.com/knoellp/owui-research/internal/reader"
	"github.com/knoellp/owui-research/internal/save"
	"github.com/knoellp/owui-research/internal/security"
	"github.com/knoellp/owui-research/internal/store"
)

// Set at build time with -ldflags.
var (
	version = "dev"
	commit  = "unknown"
)

const (
	shutdownTimeout    = 10 * time.Second
	healthcheckTimeout = 3 * time.Second
	sweepInterval      = 10 * time.Minute
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Environ(), os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args, environ []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var err error
	switch {
	case len(args) == 0:
		err = serve(ctx, environ, stdout)
	case len(args) == 1 && args[0] == "mcp":
		err = serveMCP(ctx, environ, stdin, stdout, stderr)
	case len(args) == 1 && args[0] == "healthcheck":
		err = healthcheck(ctx, environ)
	case len(args) == 1 && args[0] == "version":
		_, err = fmt.Fprintf(stdout, "owui-research %s (%s)\n", version, commit)
	default:
		_, _ = fmt.Fprintln(stderr, "usage: owui-research [mcp|healthcheck|version]")
		return 2
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "owui-research: %v\n", err)
		return 1
	}
	return 0
}

func serve(ctx context.Context, environ []string, stdout io.Writer) error {
	cfg, err := config.Load(environ)
	if err != nil {
		return fmt.Errorf("invalid configuration:\n%w", err)
	}
	log := obs.NewLogger(stdout, cfg.LogLevel, cfg.LogFormat)
	for _, n := range cfg.Notices {
		log.WarnContext(ctx, n)
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		// Keep running: /ready reports the problem.
		log.ErrorContext(ctx, "cannot create the data directory", "error", err)
	}

	options, st, err := build(cfg, log)
	if err != nil {
		return err
	}
	go sweep(ctx, st)

	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", cfg.ListenAddr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           obs.Middleware(log, api.New(options)),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      cfg.RequestDeadline + 30*time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	log.InfoContext(ctx, "listening", "addr", ln.Addr().String(), "version", version, "commit", commit)

	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}

	log.Info("shutting down")
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(stopCtx); err != nil {
		return errors.Join(fmt.Errorf("shutdown: %w", err), srv.Close())
	}
	log.Info("stopped")
	return nil
}

// serveMCP serves one client on standard input and output until it disconnects.
// Standard output belongs to the protocol, so the log goes to stderr.
func serveMCP(ctx context.Context, environ []string, stdin io.Reader, stdout, stderr io.Writer) error {
	cfg, err := config.LoadLocal(environ)
	if err != nil {
		return fmt.Errorf("invalid configuration:\n%w", err)
	}
	log := obs.NewLogger(stderr, cfg.LogLevel, cfg.LogFormat)
	for _, n := range cfg.Notices {
		log.WarnContext(ctx, n)
	}
	options, st, err := build(cfg, log)
	if err != nil {
		return err
	}
	go sweep(ctx, st)
	err = options.MCP.Server().Run(ctx, &mcp.IOTransport{Reader: io.NopCloser(stdin), Writer: nopCloser{stdout}})
	if ctx.Err() != nil {
		return nil // stopped by a signal
	}
	return err
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

// build wires the components. The caller decides which of them to serve.
func build(cfg *config.Config, log *slog.Logger) (api.Options, *store.Store, error) {
	st, err := store.Open(store.Options{
		Dir: cfg.DataDir, MaxBytes: cfg.StoreMaxBytes, MemoryBytes: cfg.CacheMemoryBytes,
		TTL: cfg.TTLDefault, TTLPinned: cfg.TTLPinned, Log: log,
	})
	if err != nil {
		if st == nil {
			return api.Options{}, nil, err
		}
		log.Error("cannot use the data directory; nothing will be stored", "error", err)
	}
	var metrics *obs.Metrics
	if cfg.MetricsEnabled {
		metrics = obs.NewMetrics()
		metrics.Gauge("owui_research_store_sources", "Stored sources.", func() float64 { n, _ := st.Stats(); return float64(n) })
		metrics.Gauge("owui_research_store_bytes", "Size of the stored sources on disk.", func() float64 { _, n := st.Stats(); return float64(n) })
	}
	userAgent := cfg.UserAgent
	if userAgent == "" {
		userAgent = "owui-research/" + version + " (+https://github.com/knoellp/owui-research)"
	}
	guard := security.NewGuard(cfg.AllowPrivateTargets, cfg.ExtraBlockedCIDRs, nil)
	client := fetch.New(fetch.Options{
		Guard: guard, ProxyURL: cfg.EgressProxyURL, Timeout: cfg.FetchTimeout, QueueTimeout: cfg.RequestDeadline,
		MaxBytes: cfg.MaxDownloadBytes, MaxRedirects: cfg.MaxRedirects, HostRPS: cfg.HostRPS, HostRates: hostRates(cfg), UserAgent: userAgent,
	})
	fetcher := engine.Retry(client)
	pubmed := &science.PubMed{Fetch: fetcher, APIKey: cfg.NCBIAPIKey.Reveal(), Email: cfg.ContactEmail, PageSize: cfg.SearchPageSize}
	pmc := &science.PMC{PubMed: pubmed}
	crossref := &science.Crossref{Fetch: fetcher, Email: cfg.ContactEmail, PageSize: cfg.SearchPageSize}
	doi := &science.DOI{PubMed: pubmed, PMC: pmc, Crossref: crossref}
	searchers := []science.Searcher{
		pubmed, &science.EuropePMC{Fetch: fetcher, PageSize: cfg.SearchPageSize}, crossref,
		&science.OpenAlex{Fetch: fetcher, APIKey: cfg.OpenAlexAPIKey.Reveal(), PageSize: cfg.SearchPageSize},
	}
	h := &hub.Hub{API: fetcher, Stream: client, Store: st, MaxBytes: cfg.SnapshotMaxBytes, MaxFiles: cfg.SnapshotMaxFiles}
	gitHub := &hub.GitHub{Hub: h, Token: cfg.GitHubToken.Reveal(), PageSize: cfg.SearchPageSize}
	gitLab := &hub.GitLab{Hub: h, Base: cfg.GitLabBaseURL, Token: cfg.GitLabToken.Reveal(), PageSize: cfg.SearchPageSize}
	forgejo := &hub.Forgejo{Hub: h, Base: cfg.ForgejoBaseURL, PageSize: cfg.SearchPageSize}
	huggingFace := &hub.HuggingFace{Hub: h, Token: cfg.HFToken.Reveal(), PageSize: cfg.SearchPageSize}
	dockerHub := &hub.DockerHub{Hub: h}
	openers := []engine.Opener{pubmed, pmc, doi, dockerHub, &hub.Opener{Hub: h, Provider: huggingFace}}
	repos := map[string]api.Repository{}
	for _, p := range []hub.Provider{gitHub, gitLab, forgejo} {
		o := &hub.Opener{Hub: h, Provider: p}
		openers = append(openers, o)
		repos[p.Name()] = o
	}
	html := &web.Engine{Mode: cfg.HTMLMode}
	if cfg.HTMLBackendURL != nil {
		html.Backend = web.NewBackend(cfg.HTMLBackendURL, cfg.HTMLBackendAPIKey, cfg.MaxDownloadBytes)
	}
	eng := &engine.Engine{
		Guard: guard, Fetch: fetcher, Openers: openers, HTML: html, Store: st, Fresh: cfg.CacheFresh, Log: log,
	}
	backends := map[string]*url.URL{}
	if cfg.HTMLBackendURL != nil {
		backends["html_backend"] = cfg.HTMLBackendURL
	}
	var process http.Handler
	if cfg.DoclingURL != nil {
		documents := docling.New(cfg.DoclingURL, cfg.DoclingAPIKey)
		eng.Documents = documents
		backends["docling"] = cfg.DoclingURL.JoinPath("health")
		if cfg.ProcessAPIKey != "" {
			process = &api.Process{Key: cfg.ProcessAPIKey, Documents: documents, MaxBytes: cfg.MaxDownloadBytes, Metrics: metrics, Log: log}
		}
	}
	loader := &api.Loader{
		Key: cfg.LoaderAPIKey, Engine: eng,
		Budget: cfg.BudgetFetchChars, Concurrency: cfg.Concurrency, Deadline: cfg.RequestDeadline, Tools: cfg.ToolsAPIKey != "",
		Metrics: metrics, FetchLog: &obs.FetchLog{Dir: filepath.Join(cfg.DataDir, "log"), Log: log}, Log: log,
	}
	tools := &api.Tools{
		Key: cfg.ToolsAPIKey, Sources: st, ReadLimits: reader.Limits{Default: cfg.BudgetReadChars, Max: cfg.BudgetReadMaxChars},
		MaxMatches: cfg.FindMaxMatches, Science: searchers, Hub: []hub.Searcher{gitHub, gitLab, forgejo, huggingFace, dockerHub}, Repos: repos, Deadline: cfg.RequestDeadline, Metrics: metrics, Log: log,
	}
	if cfg.GoogleMaps {
		tools.Places = &places.Maps{Fetch: client} // without retries
	}
	mcpLoader := *loader
	mcpLoader.Tools = true // the hints in a document may name the tools
	var write *api.Write
	if cfg.OpenWebUIBaseURL != nil && cfg.WriteSharedSecret != "" {
		saver, err := save.New(save.Options{
			BaseURL: cfg.OpenWebUIBaseURL, Knowledge: cfg.SaveKnowledgeName, MaxPerChat: cfg.SaveMaxPerChat,
			Journal: filepath.Join(cfg.DataDir, "log", "saves.jsonl"), Sources: st, Log: log,
		})
		if err != nil {
			log.Error("cannot read the journal of saved sources; duplicates may not be recognised", "error", err)
		}
		write = &api.Write{Secret: cfg.WriteSharedSecret, Save: saver.Save, Deadline: cfg.RequestDeadline, Metrics: metrics, Log: log}
	}
	return api.Options{
		Build: api.Build{Version: version, Commit: commit}, DataDir: cfg.DataDir, Log: log, Loader: loader, Tools: tools,
		MCP:   &api.MCP{Key: cfg.MCPAPIKey, Tools: tools, Loader: &mcpLoader, Version: version},
		Write: write, Process: process, Backends: backends, Metrics: metrics,
	}, st, nil
}

// hostRates are the documented limits of the APIs.
func hostRates(cfg *config.Config) map[string]float64 {
	rates := map[string]float64{science.NCBIHost: science.NCBIRate, science.CrossrefHost: science.CrossrefRate, places.Host: places.Rate}
	if cfg.NCBIAPIKey != "" {
		rates[science.NCBIHost] = science.NCBIRateWithKey
	}
	return rates
}

func sweep(ctx context.Context, st *store.Store) {
	t := time.NewTicker(sweepInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			st.Sweep()
		}
	}
}

// healthcheck asks the local server whether it is ready. The image has no
// shell or curl, so the binary checks itself.
func healthcheck(ctx context.Context, environ []string) error {
	addr, err := config.ListenAddr(environ)
	if err != nil {
		return err
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "localhost"
	}
	ctx, cancel := context.WithTimeout(ctx, healthcheckTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, port)+"/ready", nil)
	if err != nil {
		return err
	}
	// A plain transport ignores HTTP_PROXY, which must not apply here.
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("not ready: HTTP %d", resp.StatusCode)
	}
	return nil
}
