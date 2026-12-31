package save

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/knoellp/owui-research/internal/core"
)

const maxNameChars = 80

// Sources gives access to stored sources.
type Sources interface {
	Get(id, owner string) (*core.Source, error)
	Body(src *core.Source) ([]byte, error)
}

// Options configures a Saver.
type Options struct {
	BaseURL    *url.URL // of Open WebUI
	Knowledge  string   // name of the knowledge base
	MaxPerChat int
	Journal    string // file with one line per saved source
	Sources    Sources
	Log        *slog.Logger
}

// Saver is safe for concurrent use.
type Saver struct {
	o  Options
	ui *webUI

	mu    sync.Mutex
	users map[string]*sync.Mutex // one save at a time per user
	saved map[[3]string]Record   // by user, knowledge base and content
	chats map[[2]string]int      // by user and chat
}

// Record is a line of the journal. It is the audit log as well as the memory
// for duplicates and limits.
type Record struct {
	Time      time.Time `json:"time"`
	User      string    `json:"user"`
	Chat      string    `json:"chat,omitempty"`
	Source    string    `json:"source_id"`
	SHA256    string    `json:"sha256"`
	Knowledge string    `json:"knowledge_id"`
	File      string    `json:"file_id"`
	Name      string    `json:"file_name"`
}

// Result tells where a source was saved.
type Result struct {
	Knowledge string `json:"knowledge_base"`
	File      string `json:"file_name"`
	Note      string `json:"note,omitempty"`
}

// New reads the journal.
func New(o Options) (*Saver, error) {
	s := &Saver{o: o, ui: newWebUI(o.BaseURL), users: map[string]*sync.Mutex{}, saved: map[[3]string]Record{}, chats: map[[2]string]int{}}
	f, err := os.Open(o.Journal)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	defer func() { _ = f.Close() }()
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		var r Record
		if json.Unmarshal(lines.Bytes(), &r) == nil { // a crash may leave half a line
			s.remember(r)
		}
	}
	return s, lines.Err()
}

func (s *Saver) remember(r Record) {
	s.saved[[3]string{r.User, r.Knowledge, r.SHA256}] = r
	s.chats[[2]string{r.User, r.Chat}]++
}

func (s *Saver) lock(user string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.users[user]
	if m == nil {
		m = &sync.Mutex{}
		s.users[user] = m
	}
	return m
}

// Save stores a source in the user's knowledge base. The token is used for
// this call only.
func (s *Saver) Save(ctx context.Context, token string, who core.Principal, sourceID, title string) (*Result, error) {
	if who.UserID == "" {
		return nil, &core.Error{Code: core.CodeAccessRestricted, Message: "the header X-Research-User is missing; check the connection in Open WebUI"}
	}
	if strings.TrimSpace(sourceID) == "" {
		return nil, core.Invalid("source_id is required; it is in the first line of a fetch_url result (source=src_...)")
	}
	src, err := s.o.Sources.Get(strings.TrimPrefix(strings.TrimSpace(sourceID), "source="), who.UserID)
	var body []byte
	if err == nil {
		body, err = s.o.Sources.Body(src)
	}
	if err != nil {
		if core.AsError(err).Code == core.CodeNotFound {
			return nil, &core.Error{Code: core.CodeNotFound, Message: "unknown or expired source_id; open the URL again with fetch_url"}
		}
		return nil, err
	}

	user := s.lock(who.UserID)
	user.Lock()
	defer user.Unlock()

	kb, err := s.ui.inbox(ctx, token, who.UserID, s.o.Knowledge)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	count := s.chats[[2]string{who.UserID, who.ChatID}]
	var old Record
	duplicate := false
	if kb != nil {
		old, duplicate = s.saved[[3]string{who.UserID, kb.ID, src.SHA256}]
	}
	s.mu.Unlock()
	if duplicate {
		return &Result{Knowledge: kb.Name, File: old.Name, Note: "the same content was already saved on " + old.Time.Format(time.DateOnly) + "; nothing was changed"}, nil
	}
	if count >= s.o.MaxPerChat {
		return nil, &core.Error{Code: core.CodeAccessRestricted, Message: fmt.Sprintf("this chat has reached its limit of %d saved sources", s.o.MaxPerChat)}
	}
	if kb == nil {
		if kb, err = s.ui.create(ctx, token, who.UserID, s.o.Knowledge); err != nil {
			return nil, err
		}
	}
	if title = oneLine(title); title == "" {
		title = oneLine(src.Title)
	}
	name := fileName(title, src)
	fileID, err := s.ui.upload(ctx, token, who.UserID, name, render(src, title, body))
	if err != nil {
		return nil, err
	}
	if err := s.ui.add(ctx, token, kb.ID, fileID); err != nil {
		s.o.Log.WarnContext(ctx, "a file was uploaded but not added to the knowledge base", "user", who.UserID, "file_id", fileID)
		return nil, err
	}
	r := Record{
		Time: time.Now().UTC(), User: who.UserID, Chat: who.ChatID, Source: src.ID, SHA256: src.SHA256, Knowledge: kb.ID, File: fileID, Name: name,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.remember(r)
	if err := s.write(r); err != nil {
		s.o.Log.ErrorContext(ctx, "cannot write the journal of saved sources", "error", err)
	}
	s.o.Log.InfoContext(ctx, "saved a source", "user", r.User, "chat", r.Chat, "source_id", r.Source, "knowledge_id", r.Knowledge, "file_id", r.File)
	return &Result{Knowledge: kb.Name, File: name}, nil
}

func (s *Saver) write(r Record) error {
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.o.Journal), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(s.o.Journal, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return errors.Join(err, f.Close())
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// fileName allows only letters, digits and a few signs.
func fileName(title string, src *core.Source) string {
	if title == "" {
		title = strings.TrimPrefix(strings.TrimPrefix(src.CiteURL, "https://"), "http://")
	}
	var b strings.Builder
	n := 0
	gap := false
	for _, r := range title {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) && !strings.ContainsRune("-_.,()", r) {
			gap = true
			continue
		}
		if gap && n > 0 {
			b.WriteByte(' ')
			n++
		}
		gap = false
		b.WriteRune(r)
		if n++; n >= maxNameChars {
			break
		}
	}
	name := strings.Trim(b.String(), ". ")
	if name == "" {
		name = src.ID
	}
	return name + ".md"
}

// render puts the origin in front of the content.
func render(src *core.Source, title string, body []byte) []byte {
	var b strings.Builder
	if title == "" {
		title = src.CiteURL
	}
	fmt.Fprintf(&b, "# %s\n\n- Source: %s\n- Fetched: %s\n", title, src.CiteURL, src.FetchedAt.UTC().Format(time.RFC3339))
	for _, f := range [][2]string{{"doi", "DOI"}, {"pmid", "PMID"}, {"pmcid", "PMCID"}, {"repo", "Repository"}, {"commit", "Commit"}, {"path", "Path"}} {
		if v := oneLine(src.IDs[f[0]]); v != "" {
			fmt.Fprintf(&b, "- %s: %s\n", f[1], v)
		}
	}
	fmt.Fprintf(&b, "- Source id: %s\n\n---\n\n", src.ID)
	text := string(body)
	switch src.Format {
	case core.FormatMarkdown, core.FormatText:
		b.WriteString(text)
	default:
		mark := "```"
		for strings.Contains(text, mark) {
			mark += "`"
		}
		b.WriteString(mark + string(src.Format) + "\n" + text + "\n" + mark)
	}
	b.WriteByte('\n')
	return []byte(b.String())
}
