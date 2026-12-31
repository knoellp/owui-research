// Package save writes stored sources into a knowledge base of the calling
// user, through the API of Open WebUI and with the user's own token.
package save

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"

	"github.com/knoellp/owui-research/internal/core"
)

const (
	maxAnswer     = 64 << 20
	maxListPages  = 100
	maxDetailSize = 300
)

// webUI calls the few endpoints of Open WebUI that saving needs. A token is
// passed to every call and kept nowhere.
type webUI struct {
	base   *url.URL
	client *http.Client
}

func newWebUI(base *url.URL) *webUI {
	// The address comes from the configuration and is usually internal, so
	// there is no target check. A redirect could carry the token elsewhere.
	return &webUI{base: base, client: &http.Client{
		Transport:     &http.Transport{MaxIdleConnsPerHost: 4},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func failed(err error, format string, args ...any) *core.Error {
	return &core.Error{Code: core.CodeBackend, Message: "Open WebUI: " + fmt.Sprintf(format, args...), Err: err}
}

func (c *webUI) do(ctx context.Context, token, method, path string, body io.Reader, contentType string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.base.String(), "/")+path, body)
	if err != nil {
		return failed(err, "cannot build the request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return &core.Error{Code: core.CodeTimeout, Message: "Open WebUI did not answer in time; the source may have been saved nevertheless", Err: err}
		}
		return failed(err, "not reachable")
	}
	defer func() { _ = resp.Body.Close() }()
	answer := io.LimitReader(resp.Body, maxAnswer)
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Detail any `json:"detail"`
		}
		_ = json.NewDecoder(answer).Decode(&e)
		detail, _ := e.Detail.(string)
		detail = strings.Join(strings.Fields(strings.ReplaceAll(detail, token, "[token]")), " ")
		if r := []rune(detail); len(r) > maxDetailSize {
			detail = string(r[:maxDetailSize])
		}
		err := failed(nil, "HTTP %d %s", resp.StatusCode, detail)
		err.HTTPStatus = resp.StatusCode
		return err
	}
	if err := json.NewDecoder(answer).Decode(out); err != nil {
		return failed(err, "unexpected answer")
	}
	return nil
}

func (c *webUI) post(ctx context.Context, token, path string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return failed(err, "cannot build the request")
	}
	return c.do(ctx, token, http.MethodPost, path, bytes.NewReader(b), "application/json", out)
}

type knowledge struct {
	ID      string `json:"id"`
	UserID  string `json:"user_id"`
	Name    string `json:"name"`
	Created int64  `json:"created_at"`
}

// inbox returns the knowledge base with this name that belongs to the user.
// Others may be visible or even writable and are never used.
func (c *webUI) inbox(ctx context.Context, token, userID, name string) (*knowledge, error) {
	var found *knowledge
	seen := 0
	for page := 1; page <= maxListPages; page++ {
		var list struct {
			Items []knowledge `json:"items"`
			Total int         `json:"total"`
		}
		if err := c.do(ctx, token, http.MethodGet, fmt.Sprintf("/api/v1/knowledge/?page=%d", page), nil, "", &list); err != nil {
			if e := core.AsError(err); e.HTTPStatus == http.StatusUnauthorized || e.HTTPStatus == http.StatusForbidden {
				return nil, &core.Error{Code: core.CodeAccessRestricted, HTTPStatus: e.HTTPStatus, Message: "Open WebUI does not accept the token of the user"}
			}
			return nil, err
		}
		for _, k := range list.Items {
			// The oldest one, so that the choice does not change.
			if k.UserID == userID && k.Name == name && (found == nil || k.Created < found.Created) {
				found = &k
			}
		}
		if seen += len(list.Items); len(list.Items) == 0 || seen >= list.Total {
			return found, nil
		}
	}
	return nil, failed(nil, "too many knowledge bases")
}

func (c *webUI) create(ctx context.Context, token, userID, name string) (*knowledge, error) {
	var k knowledge
	err := c.post(ctx, token, "/api/v1/knowledge/create", map[string]any{
		"name": name, "description": "Sources saved from chats", "access_grants": []any{},
	}, &k)
	if err != nil {
		if e := core.AsError(err); e.HTTPStatus == http.StatusUnauthorized || e.HTTPStatus == http.StatusForbidden {
			return nil, &core.Error{Code: core.CodeAccessRestricted, HTTPStatus: e.HTTPStatus,
				Message: "the user may not create knowledge bases; an administrator has to grant the permission workspace.knowledge"}
		}
		return nil, err
	}
	if k.ID == "" || k.UserID != userID {
		return nil, wrongUser()
	}
	return &k, nil
}

func wrongUser() *core.Error {
	return &core.Error{Code: core.CodeAccessRestricted, Message: "the token does not belong to the user in X-Research-User; check the connection in Open WebUI"}
}

// upload stores a file and waits until its text is extracted.
func (c *webUI) upload(ctx context.Context, token, userID, name string, content []byte) (string, error) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	part, err := w.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="file"; filename="` + name + `"`}, // from fileName
		"Content-Type":        {"text/markdown"},
	})
	if err == nil {
		_, err = part.Write(content)
	}
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		return "", failed(err, "cannot build the request")
	}
	var file struct {
		ID     string `json:"id"`
		UserID string `json:"user_id"`
	}
	if err := c.do(ctx, token, http.MethodPost, "/api/v1/files/?process=true&process_in_background=false", &b, w.FormDataContentType(), &file); err != nil {
		return "", err
	}
	if file.ID == "" || file.UserID != userID {
		return "", wrongUser()
	}
	return file.ID, nil
}

func (c *webUI) add(ctx context.Context, token, knowledgeID, fileID string) error {
	var ignored json.RawMessage
	return c.post(ctx, token, "/api/v1/knowledge/"+url.PathEscape(knowledgeID)+"/file/add", map[string]string{"file_id": fileID}, &ignored)
}
