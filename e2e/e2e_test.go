//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

const (
	webui   = "http://open-webui:8080"
	harness = "http://harness:9000"
)

type message struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type capture struct {
	Role, Path string
	Header     http.Header
	Body       json.RawMessage
}

type providerRequest struct {
	Model    string
	Messages []message
	Tools    []struct{ Function struct{ Name string } }
}

func do(t *testing.T, method, url, token string, in, out any) error {
	t.Helper()
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s: HTTP %d: %.500s", url, resp.StatusCode, body)
	}
	return json.Unmarshal(body, out)
}

func eventually(t *testing.T, what string, limit time.Duration, f func() error) {
	t.Helper()
	var err error
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
		if err = f(); err == nil {
			return
		}
	}
	t.Fatalf("%s: %v", what, err)
}

func signIn(t *testing.T) (token, userID string) {
	t.Helper()
	var out struct{ Token, ID string }
	eventually(t, "sign in", 150*time.Second, func() error {
		return do(t, "POST", webui+"/api/v1/auths/signin", "", map[string]string{"email": "admin@example.org", "password": "e2e-password"}, &out)
	})
	return out.Token, out.ID
}

func captures(t *testing.T) []capture {
	t.Helper()
	var out []capture
	if err := do(t, "GET", harness+"/captures", "", nil, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func providerRequests(t *testing.T, model string) []providerRequest {
	t.Helper()
	var out []providerRequest
	for _, c := range captures(t) {
		var r providerRequest
		if c.Role == "provider" && json.Unmarshal(c.Body, &r) == nil && r.Model == model {
			out = append(out, r)
		}
	}
	return out
}

type turn struct{ chat, assistant string }

// ask sends a user message the way the web client does and waits until the
// model has been called n times in total.
func ask(t *testing.T, token, model string, previous turn, n int) (turn, []providerRequest) {
	t.Helper()
	now := time.Now().UnixNano()
	user, assistant := fmt.Sprintf("user-%d", now), fmt.Sprintf("assistant-%d", now)
	var parent any
	if previous.assistant != "" {
		parent = previous.assistant
	}
	req := map[string]any{
		"model": model, "stream": true, "session_id": "e2e", "id": assistant, "parent_id": parent,
		"messages":     []message{{"user", "Please look."}},
		"user_message": map[string]any{"id": user, "parentId": parent, "role": "user", "content": "Please look.", "timestamp": time.Now().Unix(), "models": []string{model}},
		"features":     map[string]bool{"web_search": true},
		"tool_ids":     []string{"server:research"},
		"params":       map[string]string{"function_calling": "native"},
	}
	if previous.chat != "" {
		req["chat_id"] = previous.chat
	}
	var out struct {
		ChatID string `json:"chat_id"`
	}
	if err := do(t, "POST", webui+"/api/chat/completions", token, req, &out); err != nil {
		t.Fatal(err)
	}
	var got []providerRequest
	eventually(t, model, 40*time.Second, func() error {
		if got = providerRequests(t, model); len(got) < n {
			return fmt.Errorf("%d of %d model calls", len(got), n)
		}
		return nil
	})
	return turn{out.ChatID, assistant}, got
}

// results returns the tool results in a request.
func results(r providerRequest) []string {
	var out []string
	for _, m := range r.Messages {
		if m.Role == "tool" {
			s, ok := m.Content.(string)
			if !ok {
				b, _ := json.Marshal(m.Content)
				s = string(b)
			}
			out = append(out, s)
		}
	}
	return out
}

func last(t *testing.T, r providerRequest) string {
	t.Helper()
	all := results(r)
	if len(all) == 0 {
		b, _ := json.Marshal(r)
		t.Fatalf("no tool result in %.3000s", b)
	}
	return all[len(all)-1]
}

func body(t *testing.T, result string) string {
	t.Helper()
	header, rest, ok := strings.Cut(result, "\n\n")
	if !ok || !strings.HasPrefix(header, "[owui-research] source=src_") {
		t.Fatalf("unexpected result: %.1500s", result)
	}
	return rest
}

// firstJSON returns the JSON value at the start and what follows it.
func firstJSON(t *testing.T, s string) (value json.RawMessage, rest string) {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(s))
	if err := d.Decode(&value); err != nil {
		t.Fatalf("%v in %.500s", err, s)
	}
	return value, s[d.InputOffset():]
}

func TestEndToEnd(t *testing.T) {
	token, userID := signIn(t)
	// Loads the list of models.
	var models struct{ Data []struct{ ID string } }
	eventually(t, "models", 30*time.Second, func() error {
		if err := do(t, "GET", webui+"/api/models", token, nil, &models); err != nil {
			return err
		}
		if len(models.Data) < 5 {
			return fmt.Errorf("%d models", len(models.Data))
		}
		return nil
	})

	t.Run("JSON arrives complete", func(t *testing.T) {
		_, reqs := ask(t, token, "json", turn{}, 2)
		names := ""
		for _, tool := range reqs[0].Tools {
			names += tool.Function.Name + " "
		}
		for _, w := range []string{"fetch_url", "read_source", "find_in_source"} {
			if !strings.Contains(names, w) {
				t.Errorf("%s is not offered: %s", w, names)
			}
		}
		result := last(t, reqs[1])
		value, rest := firstJSON(t, body(t, result))
		// Only white space between the values may be missing.
		const want = `{"count":2,"big":12345678901234567890,"items":[{"id":1,"name":"Ärzte <b>"},{"id":2,"name":"two"}]}`
		if string(value) != want {
			t.Errorf("got %s", value)
		}
		t.Logf("Open WebUI appended %d characters to a result of %d: %.600q", len(rest), len(result), rest)
	})

	t.Run("XML keeps its attributes", func(t *testing.T) {
		_, reqs := ask(t, token, "xml", turn{}, 2)
		var doc struct {
			Count int `xml:"count,attr"`
			Docs  []struct {
				ID    string `xml:"id,attr"`
				Type  string `xml:"type,attr"`
				Title struct {
					Lang string `xml:"lang,attr"`
					Text string `xml:",chardata"`
				} `xml:"urn:dc title"`
			} `xml:"doc"`
		}
		if err := xml.NewDecoder(strings.NewReader(body(t, last(t, reqs[1])))).Decode(&doc); err != nil {
			t.Fatal(err)
		}
		if doc.Count != 2 || len(doc.Docs) != 2 || doc.Docs[1].Type != "b" || doc.Docs[0].Title.Text != "One & two" || doc.Docs[0].Title.Lang != "en" {
			t.Errorf("%+v", doc)
		}
	})

	t.Run("web page as Markdown", func(t *testing.T) {
		_, reqs := ask(t, token, "html", turn{}, 2)
		if s := body(t, last(t, reqs[1])); !strings.Contains(s, "| Drug | Dose |") || strings.Contains(s, "Menu") {
			t.Errorf("%.1000s", s)
		}
	})

	t.Run("a failed fetch explains itself", func(t *testing.T) {
		_, reqs := ask(t, token, "broken", turn{}, 2)
		if s := last(t, reqs[1]); !strings.HasPrefix(s, "[owui-research] ERROR upstream_5xx: ") || !strings.Contains(s, "database is down") {
			t.Errorf("%.1000s", s)
		}
	})

	t.Run("paging and tools", func(t *testing.T) {
		first, reqs := ask(t, token, "large", turn{}, 5)
		var part1, part2 struct{ Results []struct{ ID int } }
		value, _ := firstJSON(t, body(t, last(t, reqs[1])))
		if err := json.Unmarshal(value, &part1); err != nil {
			t.Fatal(err)
		}
		result := last(t, reqs[2])
		value, _ = firstJSON(t, body(t, result))
		if err := json.Unmarshal(value, &part2); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(result, "part=2/") || len(part1.Results) == 0 || len(part2.Results) == 0 || part2.Results[0].ID != len(part1.Results) {
			t.Errorf("part 2 does not continue part 1: %.300s", result)
		}
		for i, r := range reqs {
			for _, s := range results(r) {
				if strings.Contains(s, "[Content truncated...]") {
					t.Errorf("request %d was truncated by Open WebUI", i)
				}
			}
		}
		if s := last(t, reqs[3]); !strings.Contains(s, "/results/599/id") {
			t.Errorf("find_in_source: %.1000s", s)
		}
		if s := last(t, reqs[4]); !strings.Contains(s, "599") || !strings.Contains(s, "has_more") {
			t.Errorf("read_source: %.1000s", s)
		}
		t.Logf("tool results per model call in the first turn: %v", sizes(reqs[:5]))

		time.Sleep(time.Second) // the first turn has to be saved
		_, reqs = ask(t, token, "large", first, 7)
		t.Logf("tool results per model call in the second turn: %v", sizes(reqs[5:]))
		if s := last(t, reqs[6]); !strings.Contains(s, `"id":0`) && !strings.Contains(s, `\"id\":0`) {
			t.Errorf("a source of an earlier turn cannot be read: %.500s", s)
		}

		fragment, calls := false, 0
		for _, c := range captures(t) {
			if c.Path == "/crawl" && strings.Contains(string(c.Body), "large.json#research-part=2") {
				fragment = true
			}
			if strings.HasPrefix(c.Path, "/tools/") {
				calls++
				if got := c.Header.Get("X-Research-User"); got != userID {
					t.Errorf("%s: user %q, want %q", c.Path, got, userID)
				}
				if got := c.Header.Get("X-Research-Chat"); got != first.chat {
					t.Errorf("%s: chat %q, want %q", c.Path, got, first.chat)
				}
				if got := c.Header.Get("X-Research-Model"); got != "large" {
					t.Errorf("%s: model %q", c.Path, got)
				}
			}
		}
		if !fragment || calls != 3 {
			t.Errorf("fragment arrived: %t, tool calls: %d", fragment, calls)
		}
	})
}

// sizes lists the lengths of the tool results in each request.
func sizes(reqs []providerRequest) [][]int {
	var out [][]int
	for _, r := range reqs {
		n := []int{}
		for _, s := range results(r) {
			n = append(n, len(s))
		}
		out = append(out, n)
	}
	return out
}
