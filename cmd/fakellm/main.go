// Command fakellm is the counterpart for the end-to-end tests. It plays four
// roles: an OpenAI-compatible provider that follows a script, a small website,
// docling-serve, and a proxy in front of owui-research. Everything it receives as provider
// and as proxy can be read at /captures.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

type step struct {
	Tool      string         `json:"tool"`
	Arguments map[string]any `json:"arguments"`
	Text      string         `json:"text"`
}

type capture struct {
	Role   string          `json:"role"` // provider or proxy
	Path   string          `json:"path"`
	Header http.Header     `json:"header"`
	Body   json.RawMessage `json:"body"`
}

type harness struct {
	scripts map[string][]step // by model name
	mu      sync.Mutex
	seen    []capture
}

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: fakellm SCENARIOS.json SERVICE_URL")
	}
	raw, err := os.ReadFile(os.Args[1]) //nolint:gosec // a test tool that reads the file it is told to
	if err != nil {
		log.Fatal(err)
	}
	h := &harness{}
	if err := json.Unmarshal(raw, &h.scripts); err != nil {
		log.Fatal(err)
	}
	service, err := url.Parse(os.Args[2])
	if err != nil {
		log.Fatal(err)
	}
	errs := make(chan error)
	for addr, handler := range map[string]http.Handler{":9000": h.provider(), ":80": site(), ":5001": converter(), ":9002": h.proxy(service)} {
		s := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
		go func() { errs <- s.ListenAndServe() }()
	}
	log.Fatal(<-errs)
}

func (h *harness) record(role string, r *http.Request) []byte {
	body, _ := io.ReadAll(r.Body)
	c := capture{Role: role, Path: r.URL.Path, Header: r.Header.Clone()}
	if json.Valid(body) {
		c.Body = body
	}
	h.mu.Lock()
	h.seen = append(h.seen, c)
	h.mu.Unlock()
	return body
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (h *harness) proxy(service *url.URL) http.Handler {
	p := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(service) }}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = io.NopCloser(bytes.NewReader(h.record("proxy", r)))
		p.ServeHTTP(w, r)
	})
}

func (h *harness) provider() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /captures", func(w http.ResponseWriter, _ *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		reply(w, h.seen)
	})
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, _ *http.Request) {
		var data []map[string]string
		for name := range h.scripts {
			data = append(data, map[string]string{"id": name, "object": "model", "owned_by": "test"})
		}
		reply(w, map[string]any{"object": "list", "data": data})
	})
	mux.HandleFunc("POST /v1/chat/completions", h.complete)
	mux.HandleFunc("POST /v1/embeddings", embeddings)
	return mux
}

// embeddings returns the same vector for every text.
func embeddings(w http.ResponseWriter, r *http.Request) {
	var req struct{ Input any }
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	n := 1
	if list, ok := req.Input.([]any); ok {
		n = len(list)
	}
	data := make([]map[string]any, n)
	for i := range data {
		data[i] = map[string]any{"object": "embedding", "index": i, "embedding": []float64{0.6, 0.8, 0, 0}}
	}
	reply(w, map[string]any{"object": "list", "data": data})
}

type chatRequest struct {
	Model    string
	Stream   bool
	Messages []struct {
		Role    string
		Content any
	}
}

var sourceID = regexp.MustCompile(`source=(src_[a-z2-7]+)`)

// complete plays the next step of the script. Its position is the number of
// assistant messages so far.
func (h *harness) complete(w http.ResponseWriter, r *http.Request) {
	var req chatRequest
	if err := json.Unmarshal(h.record("provider", r), &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	position, source := 0, ""
	for _, m := range req.Messages {
		if m.Role == "assistant" {
			position++
		}
		if m.Role == "tool" {
			if id := sourceID.FindStringSubmatch(fmt.Sprint(m.Content)); id != nil {
				source = id[1]
			}
		}
	}
	next := step{Text: "done"}
	if script := h.scripts[req.Model]; position < len(script) {
		next = script[position]
	}
	message, reason := map[string]any{"role": "assistant", "content": next.Text}, "stop"
	if next.Tool != "" {
		args, _ := json.Marshal(next.Arguments)
		message = map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{
			"index": 0, "id": fmt.Sprintf("call_%d", position), "type": "function",
			"function": map[string]string{"name": next.Tool, "arguments": strings.ReplaceAll(string(args), "SOURCE_ID", source)},
		}}}
		reason = "tool_calls"
	}
	answer := func(object, key string, message any, reason any) map[string]any {
		return map[string]any{"id": "chatcmpl-1", "object": object, "created": time.Now().Unix(), "model": req.Model,
			"choices": []any{map[string]any{"index": 0, key: message, "finish_reason": reason}}}
	}
	if !req.Stream {
		reply(w, answer("chat.completion", "message", message, reason))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, chunk := range []any{
		answer("chat.completion.chunk", "delta", message, nil),
		answer("chat.completion.chunk", "delta", map[string]any{}, reason),
	} {
		b, _ := json.Marshal(chunk)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

// site is the website that the tests fetch from.
func site() http.Handler {
	mux := http.NewServeMux()
	page := func(path, contentType string, status int, body string) {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", contentType)
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		})
	}
	page("/small.json", "application/json", 200, SmallJSON)
	page("/feed.xml", "application/xml", 200, FeedXML)
	page("/large.json", "application/json", 200, LargeJSON())
	page("/page.html", "text/html; charset=utf-8", 200, `<!DOCTYPE html><html><head><title>Test page</title></head><body><nav><a href="/x">Menu</a></nav><main><h1>Test page</h1><p>`+
		strings.Repeat("This sentence is the content of the page. ", 20)+`</p><table><tr><th>Drug</th><th>Dose</th></tr><tr><td>A</td><td>5 mg</td></tr></table></main></body></html>`)
	page("/report.pdf", "application/pdf", 200, "%PDF-1.4\n%\x00")
	mux.HandleFunc("GET /moved", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/report.pdf", http.StatusFound) })
	page("/broken", "text/plain", 500, "database is down")
	return mux
}

// converter answers like docling-serve, with the same document for every file.
func converter() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/convert/file/async", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "e2e-docling-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		reply(w, map[string]string{"task_id": "1", "task_status": "pending"})
	})
	mux.HandleFunc("GET /v1/status/poll/1", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, map[string]string{"task_id": "1", "task_status": "success"})
	})
	mux.HandleFunc("GET /v1/result/1", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"success","document":{"json_content":{"pages":{"1":{},"2":{},"3":{}},
			"body":{"children":[{"$ref":"#/texts/0"},{"$ref":"#/texts/1"}]},"texts":[
			{"label":"title","text":"Bridge report","prov":[{"page_no":1}]},
			{"label":"text","text":"Twenty bridges need repair.","prov":[{"page_no":3}]}]}}}`)
	})
	return mux
}

// SmallJSON fits into one answer.
const SmallJSON = `{"count": 2, "big": 12345678901234567890, "items": [{"id": 1, "name": "Ärzte <b>"}, {"id": 2, "name": "two"}]}`

// FeedXML has attributes, a namespace and an entity.
const FeedXML = `<?xml version="1.0"?><set xmlns:dc="urn:dc" count="2"><doc id="1" type="a"><dc:title lang="en">One &amp; two</dc:title></doc><doc id="2" type="b"/></set>`

// LargeJSON has 600 records in more than one part, but fewer than an overview needs.
func LargeJSON() string {
	var b strings.Builder
	b.WriteString(`{"results":[`)
	for i := range 600 {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":%d,"text":%q}`, i, strings.Repeat("x", 100))
	}
	return b.String() + "]}"
}
