package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0") //nolint:noctx // test helper
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().String()
}

func TestServeHealthcheckShutdown(t *testing.T) {
	env := []string{
		"RESEARCH_LOADER_API_KEY=hunter2",
		"RESEARCH_LISTEN_ADDR=" + freeAddr(t),
		"RESEARCH_DATA_DIR=" + t.TempDir() + "/data",
	}
	var out, errOut syncBuffer
	if code := run(t.Context(), []string{"healthcheck"}, env, nil, &out, &errOut); code != 1 {
		t.Fatalf("healthcheck without a server returned %d", code)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- run(ctx, nil, env, nil, &out, &errOut) }()

	deadline := time.Now().Add(5 * time.Second)
	for run(t.Context(), []string{"healthcheck"}, env, nil, &out, &errOut) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("server not ready: %s%s", out.String(), errOut.String())
		}
		time.Sleep(20 * time.Millisecond)
	}

	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit code %d: %s", code, errOut.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop")
	}
	if logs := out.String(); !strings.Contains(logs, `"msg":"stopped"`) || strings.Contains(logs, "hunter2") {
		t.Errorf("unexpected log: %s", logs)
	}
}

func TestInvalidStart(t *testing.T) {
	tests := []struct {
		name string
		args []string
		env  []string
		code int
		want string
	}{
		{"missing key", nil, nil, 1, "RESEARCH_LOADER_API_KEY is required"},
		{"unknown command", []string{"bogus"}, nil, 2, "usage:"},
		{"mcp with a bad value", []string{"mcp"}, []string{"RESEARCH_CONCURRENCY=x"}, 1, "RESEARCH_CONCURRENCY"},
		{"healthcheck with bad address", []string{"healthcheck"}, []string{"RESEARCH_LISTEN_ADDR=x"}, 1, "RESEARCH_LISTEN_ADDR"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if code := run(t.Context(), tt.args, tt.env, nil, &out, &errOut); code != tt.code {
				t.Errorf("exit code %d, want %d", code, tt.code)
			}
			if !strings.Contains(errOut.String(), tt.want) {
				t.Errorf("stderr %q does not contain %q", errOut.String(), tt.want)
			}
		})
	}
}

func TestMCPOnStandardStreams(t *testing.T) {
	stdin, toServer := io.Pipe()
	fromServer, stdout := io.Pipe()
	var errOut syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- run(t.Context(), []string{"mcp"}, []string{"RESEARCH_DATA_DIR=" + t.TempDir()}, stdin, stdout, &errOut)
	}()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).
		Connect(t.Context(), &mcp.IOTransport{Reader: fromServer, Writer: toServer}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "fetch_url", Arguments: map[string]any{"url": "http://127.0.0.1/"}})
	if err != nil {
		t.Fatal(err)
	}
	if text := r.Content[0].(*mcp.TextContent).Text; !r.IsError || !strings.Contains(text, "ERROR blocked_target") {
		t.Errorf("%t %s", r.IsError, text)
	}
	_ = session.Close()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit code %d: %s", code, errOut.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not stop after the client had gone")
	}
}
