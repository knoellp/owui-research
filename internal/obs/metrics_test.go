package obs

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMetrics(t *testing.T) {
	m := NewMetrics()
	m.Add("a_total", "A.", 1, "code", "ok")
	m.Add("a_total", "A.", 2, "code", "ok")
	m.Add("b_total", "B.", 1)
	m.Observe("d_seconds", "D.", 0.2)
	m.Gauge("g", "G.", func() float64 { return 7 })
	var b strings.Builder
	m.Write(&b)
	for _, want := range []string{
		"# TYPE a_total counter\na_total{code=\"ok\"} 3\n", "\nb_total 1\n",
		"d_seconds_bucket{le=\"0.1\"} 0\nd_seconds_bucket{le=\"0.25\"} 1\n", "d_seconds_count 1\n", "# TYPE g gauge\ng 7\n",
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in\n%s", want, b.String())
		}
	}
	(*Metrics)(nil).Add("x", "", 1)
}

func TestFetchLog(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "log")
	l := &FetchLog{Dir: dir, Log: slog.New(slog.DiscardHandler)}
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 20 {
		l.Write(FetchRecord{Time: day.AddDate(0, 0, i), URL: "https://a.test/p?api_key=hunter2&term=x#f", Outcome: "ok"})
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(files) != fetchLogDays || !strings.HasSuffix(files[len(files)-1], "fetch-2026-01-20.jsonl") {
		t.Errorf("files: %v", files)
	}
	b, err := os.ReadFile(files[0])
	if err != nil || strings.Contains(string(b), "hunter2") || !strings.Contains(string(b), `"url":"https://a.test/p?..."`) {
		t.Errorf("%s %v", b, err)
	}
}
