// Package docling converts documents with docling-serve.
package docling

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/knoellp/owui-research/internal/config"
	"github.com/knoellp/owui-research/internal/core"
)

const (
	// Timeout limits one conversion.
	Timeout = 10 * time.Minute

	maxAnswer = 64 << 20
	maxJobs   = 4
	// keep is how long a result waits for someone to ask again.
	keep = 10 * time.Minute
	// pollWait is how long docling-serve holds a status request.
	pollWait = 5
)

var taskID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)

// Document is a converted document.
type Document struct {
	Title    string
	Markdown []byte // with page markers, see core.PageMarker
	Pages    int    // 0 if the format has none
}

// Client sends documents to docling-serve. Its address comes from the
// configuration only, and it never asks docling-serve to fetch anything.
type Client struct {
	URL  *url.URL
	Key  config.Secret
	HTTP *http.Client

	mu   sync.Mutex
	jobs map[[sha256.Size]byte]*job
}

type job struct {
	done     chan struct{}
	finished time.Time
	doc      *Document
	err      *core.Error
}

// New returns a client that ignores proxy settings and redirects.
func New(u *url.URL, key config.Secret) *Client {
	return &Client{URL: u, Key: key, jobs: map[[sha256.Size]byte]*job{}, HTTP: &http.Client{
		Transport:     &http.Transport{MaxIdleConnsPerHost: 4},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func failed(err error, format string, args ...any) *core.Error {
	return &core.Error{Code: core.CodeBackend, Message: "document backend: " + fmt.Sprintf(format, args...), Err: err}
}

// Convert returns the content of a document. ext is the file name extension,
// from which docling-serve derives the format. A conversion goes on when the
// caller has no more time, and the next call with the same content gets its
// result.
func (c *Client) Convert(ctx context.Context, ext string, body []byte) (*Document, *core.Error) {
	key := sha256.Sum256(append([]byte(ext+"\n"), body...))
	c.mu.Lock()
	running := 0
	for k, j := range c.jobs {
		switch {
		case j.finished.IsZero():
			running++
		case time.Since(j.finished) > keep:
			delete(c.jobs, k)
		}
	}
	j := c.jobs[key]
	if j == nil {
		if running >= maxJobs {
			c.mu.Unlock()
			return nil, failed(nil, "too many conversions are running; try again in a minute")
		}
		j = &job{done: make(chan struct{})}
		c.jobs[key] = j
		go c.run(context.WithoutCancel(ctx), j, ext, body)
	}
	c.mu.Unlock()

	select {
	case <-ctx.Done():
		return nil, &core.Error{Code: core.CodeTimeout, Err: ctx.Err(),
			Message: "the document is still being converted; open the same address again in a minute"}
	case <-j.done:
	}
	c.mu.Lock()
	if c.jobs[key] == j {
		delete(c.jobs, key) // delivered; the caller stores it
	}
	c.mu.Unlock()
	return j.doc, j.err
}

func (c *Client) run(ctx context.Context, j *job, ext string, body []byte) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	defer func() {
		if p := recover(); p != nil {
			j.doc, j.err = nil, &core.Error{Code: core.CodeInternal, Message: "unexpected error", Err: fmt.Errorf("panic: %v", p)}
		}
		c.mu.Lock()
		j.finished = time.Now()
		c.mu.Unlock()
		close(j.done)
	}()
	j.doc, j.err = c.convert(ctx, ext, body)
}

func (c *Client) convert(ctx context.Context, ext string, body []byte) (*Document, *core.Error) {
	var form bytes.Buffer
	w := multipart.NewWriter(&form)
	part, err := w.CreateFormFile("files", "document"+ext)
	if err == nil {
		_, err = part.Write(body)
	}
	for _, f := range [][2]string{{"to_formats", "json"}, {"image_export_mode", "placeholder"}} {
		if err == nil {
			err = w.WriteField(f[0], f[1])
		}
	}
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		return nil, failed(err, "cannot build the request")
	}
	var task struct {
		ID     string `json:"task_id"`
		Status string `json:"task_status"`
	}
	if e := c.call(ctx, http.MethodPost, c.at("/v1/convert/file/async"), w.FormDataContentType(), &form, &task); e != nil {
		return nil, e
	}
	if !taskID.MatchString(task.ID) {
		return nil, failed(nil, "the answer has no usable task")
	}
	id := task.ID
	poll := c.at("/v1/status/poll/" + id)
	poll.RawQuery = fmt.Sprintf("wait=%d", pollWait)
	for task.Status == "pending" || task.Status == "started" {
		asked := time.Now()
		if e := c.call(ctx, http.MethodGet, poll, "", nil, &task); e != nil {
			return nil, e
		}
		// In case the server does not wait.
		if d := time.Second - time.Since(asked); d > 0 && (task.Status == "pending" || task.Status == "started") {
			select {
			case <-ctx.Done():
			case <-time.After(d):
			}
		}
	}
	var result struct {
		Status   string `json:"status"`
		Document struct {
			JSON *document `json:"json_content"`
		} `json:"document"`
		Errors []struct {
			Message string `json:"error_message"`
		} `json:"errors"`
	}
	if e := c.call(ctx, http.MethodGet, c.at("/v1/result/"+id), "", nil, &result); e != nil {
		return nil, e
	}
	if result.Document.JSON == nil || (result.Status != "success" && result.Status != "partial_success") {
		reason := "no reason given"
		if len(result.Errors) > 0 {
			reason = clip(result.Errors[0].Message, 300)
		}
		return nil, failed(nil, "the document could not be converted (%s)", reason)
	}
	doc := result.Document.JSON.render()
	if doc == nil {
		return nil, &core.Error{Code: core.CodeEmptyContent, Message: "no text was found in the document"}
	}
	return doc, nil
}

// at returns the address of an endpoint below the configured one.
func (c *Client) at(path string) *url.URL {
	u := *c.URL
	u.Path, u.RawPath = strings.TrimSuffix(u.Path, "/")+path, ""
	return &u
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + " [...]"
	}
	return s
}

func (c *Client) call(ctx context.Context, method string, u *url.URL, contentType string, body io.Reader, out any) *core.Error {
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return failed(err, "cannot build the request")
	}
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if c.Key != "" {
		req.Header.Set("X-Api-Key", c.Key.Reveal())
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return failed(err, "the conversion took longer than %s", Timeout)
		}
		return failed(err, "not reachable")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return failed(nil, "HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	switch {
	case err != nil:
		return failed(err, "the answer is incomplete")
	case len(raw) > maxAnswer:
		return failed(nil, "the answer is too large")
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return failed(err, "the answer is not what docling-serve sends")
	}
	return nil
}
