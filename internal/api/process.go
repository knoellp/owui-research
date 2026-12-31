package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"runtime/debug"
	"strings"
	"time"

	"github.com/knoellp/owui-research/internal/config"
	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine"
	"github.com/knoellp/owui-research/internal/engine/docling"
	"github.com/knoellp/owui-research/internal/fetch"
	"github.com/knoellp/owui-research/internal/obs"
)

// uploadTimeout limits how long a client may take to send a file.
const uploadTimeout = 5 * time.Minute

// Process implements the external document loader protocol of Open WebUI. The
// files belong to users, so nothing of them is stored or logged.
type Process struct {
	Key       config.Secret
	Documents engine.Converter
	MaxBytes  int64
	Metrics   *obs.Metrics
	Log       *slog.Logger
}

func (p *Process) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !authorized(r, p.Key) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing or wrong API key"})
		return
	}
	// The limits of the server are too short for this.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(uploadTimeout))
	_ = rc.SetWriteDeadline(time.Now().Add(uploadTimeout + docling.Timeout + time.Minute))

	start := time.Now()
	docs, status, err := p.load(w, r)
	outcome := "ok"
	if err != nil {
		outcome = string(err.Code)
		writeJSON(w, status, map[string]string{"error": string(err.Code) + ": " + err.Message})
	} else {
		writeJSON(w, http.StatusOK, docs)
	}
	p.Metrics.Add("owui_research_processed_files_total", "Files converted for Open WebUI.", 1, "outcome", outcome)
	p.Metrics.Observe("owui_research_process_duration_seconds", "Time to convert one file.", time.Since(start).Seconds())
}

func (p *Process) load(w http.ResponseWriter, r *http.Request) (docs []loaderDoc, status int, err *core.Error) {
	defer func() {
		if v := recover(); v != nil {
			p.Log.ErrorContext(r.Context(), "panic while converting a file", "panic", fmt.Sprint(v), "stack", string(debug.Stack()))
			docs, status, err = nil, http.StatusInternalServerError, &core.Error{Code: core.CodeInternal, Message: "unexpected error"}
		}
	}()
	body, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, p.MaxBytes))
	if readErr != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](readErr); ok {
			return nil, http.StatusRequestEntityTooLarge, &core.Error{Code: core.CodeTooLarge, Message: fmt.Sprintf("the file is larger than %d bytes", p.MaxBytes)}
		}
		return nil, http.StatusBadRequest, core.Invalid("the request body is incomplete")
	}
	name, _ := url.QueryUnescape(strings.ReplaceAll(r.Header.Get("X-Filename"), "+", "%2B"))
	class, text := fetch.Classify(body, r.Header.Get("Content-Type"), name)
	switch class.Format.Kind() {
	case core.KindBinary:
		return nil, http.StatusUnsupportedMediaType, &core.Error{Code: core.CodeUnsupportedType, Message: "this is a binary file without readable text"}
	case core.KindDocument:
	default:
		if strings.TrimSpace(string(text)) == "" {
			return nil, http.StatusUnprocessableEntity, &core.Error{Code: core.CodeEmptyContent, Message: "the file is empty"}
		}
		return []loaderDoc{{PageContent: string(text), Metadata: map[string]any{}}}, 0, nil
	}
	ext, _ := engine.DocumentType(class.Format, body, class.Declared, name)
	ctx, cancel := context.WithTimeout(r.Context(), docling.Timeout)
	defer cancel()
	doc, err := p.Documents.Convert(ctx, ext, body)
	if err != nil {
		status := http.StatusBadGateway
		if err.Code == core.CodeEmptyContent {
			status = http.StatusUnprocessableEntity
		}
		return nil, status, err
	}
	for _, page := range core.Pages(doc.Markdown) {
		if s := strings.TrimSpace(string(doc.Markdown[page.Text:page.End])); s != "" {
			// Open WebUI counts pages from 0.
			docs = append(docs, loaderDoc{PageContent: s, Metadata: map[string]any{"page": page.No - 1}})
		}
	}
	if len(docs) == 0 {
		docs = []loaderDoc{{PageContent: string(doc.Markdown), Metadata: map[string]any{}}}
	}
	return docs, 0, nil
}
