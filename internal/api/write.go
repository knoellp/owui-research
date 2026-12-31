package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed" // for the OpenAPI document
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/knoellp/owui-research/internal/config"
	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/obs"
	"github.com/knoellp/owui-research/internal/save"
)

//go:embed openapi_write.json
var writeOpenAPI []byte

// Write implements the write API. It is separate from Tools, because Open
// WebUI authenticates here with the token of the user.
type Write struct {
	Secret   config.Secret
	Save     func(ctx context.Context, token string, who core.Principal, sourceID, title string) (*save.Result, error)
	Deadline time.Duration
	Metrics  *obs.Metrics
	Log      *slog.Logger
}

type saveArgs struct {
	SourceID string `json:"source_id"`
	Title    string `json:"title"`
}

func (a *Write) tool(token string) tool {
	return newTool(func(ctx context.Context, who core.Principal, in saveArgs) (*save.Result, error) {
		return a.Save(ctx, token, who, in.SourceID, in.Title)
	})
}

func (a *Write) register(mux *http.ServeMux) {
	// Open WebUI loads the document of a session connection without any
	// authentication. It is public anyway.
	mux.HandleFunc("GET /write/openapi.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(writeOpenAPI)
	})
	runner := &Tools{Deadline: a.Deadline, Metrics: a.Metrics, Log: a.Log}
	mux.HandleFunc("POST /write/tools/save_source", func(w http.ResponseWriter, r *http.Request) {
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		token = strings.TrimSpace(token)
		got, want := sha256.Sum256([]byte(r.Header.Get("X-Research-Key"))), sha256.Sum256([]byte(a.Secret.Reveal()))
		if a.Secret == "" || subtle.ConstantTimeCompare(got[:], want[:]) != 1 || !strings.EqualFold(scheme, "Bearer") || token == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing or wrong X-Research-Key, or no user token"})
			return
		}
		runner.serve(w, r, "save_source", a.tool(token))
	})
}
