package obs

import (
	"encoding/json"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const fetchLogDays = 14

// FetchRecord is one line of the fetch log. It holds no content and no query
// values.
type FetchRecord struct {
	Time       time.Time `json:"time"`
	RequestID  string    `json:"request_id,omitempty"`
	URL        string    `json:"url"`
	Outcome    string    `json:"outcome"` // ok or an error code
	Kind       string    `json:"kind,omitempty"`
	HTTPStatus int       `json:"http_status,omitempty"`
	SourceID   string    `json:"source_id,omitempty"`
	Cached     bool      `json:"cached"`
	Bytes      int       `json:"bytes"`
	Part       int       `json:"part,omitempty"`
	Parts      int       `json:"parts,omitempty"`
	DurationMS int64     `json:"duration_ms"`
}

// FetchLog appends records to one file per day and keeps 14 days.
type FetchLog struct {
	Dir string
	Log *slog.Logger

	mu     sync.Mutex
	day    string
	file   *os.File
	failed bool
}

// Write adds a record. Problems are logged once and never affect a request.
func (l *FetchLog) Write(r FetchRecord) {
	if l == nil {
		return
	}
	r.URL = withoutQuery(r.URL)
	line, err := json.Marshal(r)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.append(r.Time.UTC().Format(time.DateOnly), append(line, '\n')); err != nil {
		if !l.failed {
			l.Log.Warn("cannot write the fetch log", "error", err)
		}
		l.failed = true
		return
	}
	l.failed = false
}

func (l *FetchLog) append(day string, line []byte) error {
	if l.file == nil || l.day != day {
		if l.file != nil {
			_ = l.file.Close()
			l.file = nil
		}
		if err := os.MkdirAll(l.Dir, 0o700); err != nil {
			return err
		}
		f, err := os.OpenFile(filepath.Join(l.Dir, "fetch-"+day+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) // #nosec G304 -- below the data directory
		if err != nil {
			return err
		}
		l.file, l.day = f, day
		l.prune()
	}
	_, err := l.file.Write(line)
	return err
}

func (l *FetchLog) prune() {
	files, err := filepath.Glob(filepath.Join(l.Dir, "fetch-*.jsonl"))
	if err != nil || len(files) <= fetchLogDays {
		return
	}
	slices.Sort(files) // the names sort by date
	for _, f := range files[:len(files)-fetchLogDays] {
		_ = os.Remove(f)
	}
}

func withoutQuery(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "invalid"
	}
	u.User, u.Fragment, u.RawFragment = nil, "", ""
	if u.RawQuery != "" {
		u.RawQuery = "..."
	}
	return u.String()
}
