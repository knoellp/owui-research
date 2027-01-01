package config

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const key = "RESEARCH_LOADER_API_KEY=loader-secret"

func mustLoad(t *testing.T, env ...string) *Config {
	t.Helper()
	c, err := Load(append([]string{key}, env...))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return c
}

func TestDefaults(t *testing.T) {
	c := mustLoad(t, "RESEARCH_LOG_LEVEL=", "PATH=/bin")
	if c.ListenAddr != ":8080" || c.DataDir != "/data" || c.LogLevel != slog.LevelInfo || c.LogFormat != "json" {
		t.Errorf("unexpected core defaults: %+v", c)
	}
	if !c.MetricsEnabled || c.AllowPrivateTargets {
		t.Error("unexpected boolean defaults")
	}
	if c.RequestDeadline != time.Minute || c.TTLPinned != 168*time.Hour || c.StoreMaxBytes != 2<<30 {
		t.Error("unexpected limits")
	}
	if c.HTMLMode != HTMLBuiltin || c.EgressProxyURL != nil || c.GitLabBaseURL.String() != "https://gitlab.com" {
		t.Error("unexpected backend defaults")
	}
	if c.LoaderAPIKey.Reveal() != "loader-secret" {
		t.Error("loader key not read")
	}
}

func TestInvalidValues(t *testing.T) {
	tests := []struct{ name, value string }{
		{"RESEARCH_LISTEN_ADDR", "8080"},
		{"RESEARCH_LISTEN_ADDR", ":http"},
		{"RESEARCH_LISTEN_ADDR", ":70000"},
		{"RESEARCH_LOG_LEVEL", "loud"},
		{"RESEARCH_LOG_FORMAT", "xml"},
		{"RESEARCH_METRICS_ENABLED", "maybe"},
		{"RESEARCH_EGRESS_PROXY_URL", "http://user:hunter2@bad host"},
		{"RESEARCH_EGRESS_PROXY_URL", "socks5://proxy:1080"},
		{"RESEARCH_REQUEST_DEADLINE", "60"},
		{"RESEARCH_FETCH_TIMEOUT", "-1s"},
		{"RESEARCH_CACHE_FRESH", "-1s"},
		{"RESEARCH_BUDGET_FETCH_CHARS", "100"},
		{"RESEARCH_MAX_DOWNLOAD_BYTES", "10MB"},
		{"RESEARCH_MAX_REDIRECTS", "-1"},
		{"RESEARCH_CONCURRENCY", "0"},
		{"RESEARCH_HOST_RPS", "NaN"},
		{"RESEARCH_HOST_RPS", "0"},
		{"RESEARCH_USER_AGENT", "agent\r\nX-Evil: 1"},
		{"RESEARCH_EXTRA_BLOCKED_CIDRS", "10.0.0.0/8,nonsense"},
		{"RESEARCH_BUDGET_READ_CHARS", "50000"},
		{"RESEARCH_HTML_MODE", "magic"},
		{"RESEARCH_HTML_BACKEND_URL", "backend:8000"},
		{"RESEARCH_CONTACT_EMAIL", "Someone <a@example.org>"},
	}
	for _, tt := range tests {
		t.Run(tt.name+"="+tt.value, func(t *testing.T) {
			_, err := Load([]string{key, tt.name + "=" + tt.value})
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), tt.name) {
				t.Errorf("error does not name the variable: %v", err)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Errorf("error leaks the value: %v", err)
			}
		})
	}
}

func TestAllProblemsAreReportedTogether(t *testing.T) {
	_, err := Load([]string{"RESEARCH_CONCURRENCY=x", "RESEARCH_TTL_DEFAULT=x"})
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, name := range []string{"RESEARCH_LOADER_API_KEY", "RESEARCH_CONCURRENCY", "RESEARCH_TTL_DEFAULT"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("missing %s in: %v", name, err)
		}
	}
}

func TestSecretFiles(t *testing.T) {
	write := func(content string) string {
		p := filepath.Join(t.TempDir(), "secret")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, v := range Vars {
		if !v.Secret {
			continue
		}
		t.Run(v.Name, func(t *testing.T) {
			env := []string{v.Name + "_FILE=" + write("from-file\n")}
			if v.Name != "RESEARCH_LOADER_API_KEY" {
				env = append(env, key)
			}
			if _, err := Load(env); err != nil {
				t.Fatal(err)
			}
			l := newLoader(env)
			if got := l.secret(v.Name).Reveal(); got != "from-file" {
				t.Errorf("got %q", got)
			}
		})
	}

	failures := map[string][]string{
		"both set": {key, "RESEARCH_LOADER_API_KEY_FILE=" + write("x")},
		"missing":  {"RESEARCH_LOADER_API_KEY_FILE=/nonexistent/hunter2"},
		"empty":    {"RESEARCH_LOADER_API_KEY_FILE=" + write("\n")},
	}
	for name, env := range failures {
		t.Run(name, func(t *testing.T) {
			_, err := Load(env)
			if err == nil {
				t.Fatal("expected an error")
			}
			if strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "loader-secret") {
				t.Errorf("error leaks a value: %v", err)
			}
			if strings.Contains(err.Error(), "is required") {
				t.Errorf("misleading follow-up error: %v", err)
			}
		})
	}
}

func TestSecretIsNeverPrinted(t *testing.T) {
	c := mustLoad(t)
	js, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	slog.New(slog.NewJSONHandler(&log, nil)).Info("x", "key", c.LoaderAPIKey, "config", c)
	out := fmt.Sprintf("%v %+v %#v %s %q", c, *c, *c, c.LoaderAPIKey, c.LoaderAPIKey) + string(js) + log.String()
	if strings.Contains(out, "loader-secret") {
		t.Error("secret value was printed")
	}
}

func TestHTMLMode(t *testing.T) {
	backend := "RESEARCH_HTML_BACKEND_URL=http://backend:8000/crawl"
	tests := []struct {
		name string
		env  []string
		want HTMLMode
	}{
		{"backend set", []string{backend}, HTMLBuiltinThenBackend},
		{"explicit builtin", []string{backend, "RESEARCH_HTML_MODE=builtin"}, HTMLBuiltin},
		{"explicit backend", []string{backend, "RESEARCH_HTML_MODE=backend"}, HTMLBackend},
		{"backend mode without URL", []string{"RESEARCH_HTML_MODE=backend"}, HTMLBuiltin},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mustLoad(t, tt.env...).HTMLMode; got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNotices(t *testing.T) {
	c := mustLoad(t,
		"RESEARCH_TYPO=hunter2",
		"RESEARCH_PROCESS_API_KEY=hunter2",
		"RESEARCH_GOOGLE_MAPS_PRIVATE_USE=true",
		"RESEARCH_ALLOW_PRIVATE_TARGETS=true",
		"RESEARCH_DOCKER_NETWORK=owui",
	)
	all := strings.Join(c.Notices, "\n")
	for _, want := range []string{
		"tool API disabled", "save_source disabled", "RESEARCH_ALLOW_PRIVATE_TARGETS",
		"unknown variables ignored: RESEARCH_TYPO", "/process disabled", "search_places disabled",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("missing notice %q in:\n%s", want, all)
		}
	}
	if strings.Contains(all, "hunter2") || strings.Contains(all, "RESEARCH_DOCKER_NETWORK") {
		t.Errorf("unexpected content in notices:\n%s", all)
	}
}

// TestEnvExample keeps .env.example complete and its defaults correct.
func TestEnvExample(t *testing.T) {
	f, err := os.Open("../../.env.example")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()

	line := regexp.MustCompile(`^#?(RESEARCH_[A-Z_]+)=(.*)$`)
	got := map[string]string{}
	for sc := bufio.NewScanner(f); sc.Scan(); {
		if m := line.FindStringSubmatch(sc.Text()); m != nil {
			if _, dup := got[m[1]]; dup {
				t.Errorf("%s is listed twice", m[1])
			}
			got[m[1]] = m[2]
		}
	}
	for _, v := range Vars {
		value, ok := got[v.Name]
		if !ok {
			t.Errorf("%s is missing", v.Name)
		} else if value != v.Default {
			t.Errorf("%s: example has %q, default is %q", v.Name, value, v.Default)
		}
		delete(got, v.Name)
	}
	for _, name := range DeploymentVars {
		delete(got, name)
	}
	for name := range got {
		t.Errorf("%s is not a supported variable", name)
	}
}

// TestDocumentedNames finds misspelled variables in the documentation.
func TestDocumentedNames(t *testing.T) {
	known := map[string]bool{
		"RESEARCH_DOCKER_NETWORK": true, "RESEARCH_DOCKER_NETWORK_EXTERNAL": true, // Compose only
	}
	for _, v := range Vars {
		known[v.Name] = true
	}
	files, err := filepath.Glob("../../docs/*.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range append(files, "../../README.md", "../../SECURITY.md", "../../CONTRIBUTING.md", "../../CHANGELOG.md") {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range regexp.MustCompile(`RESEARCH_[A-Z_]*[A-Z]`).FindAllString(string(b), -1) {
			if !known[name] {
				t.Errorf("%s: unknown variable %s", f, name)
			}
		}
	}
}
