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
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/knoellp/owui-research/internal/api"
	"github.com/knoellp/owui-research/internal/config"
	"github.com/knoellp/owui-research/internal/obs"
)

// Set at build time with -ldflags.
var (
	version = "dev"
	commit  = "unknown"
)

const (
	shutdownTimeout    = 10 * time.Second
	healthcheckTimeout = 3 * time.Second
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Environ(), os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args, environ []string, stdout, stderr io.Writer) int {
	var err error
	switch {
	case len(args) == 0:
		err = serve(ctx, environ, stdout)
	case len(args) == 1 && args[0] == "healthcheck":
		err = healthcheck(ctx, environ)
	case len(args) == 1 && args[0] == "version":
		_, err = fmt.Fprintf(stdout, "owui-research %s (%s)\n", version, commit)
	default:
		_, _ = fmt.Fprintln(stderr, "usage: owui-research [healthcheck|version]")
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

	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", cfg.ListenAddr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler: obs.Middleware(log, api.New(api.Options{
			Build:   api.Build{Version: version, Commit: commit},
			DataDir: cfg.DataDir,
			Log:     log,
		})),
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
