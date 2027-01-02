// Package config reads and validates the service configuration from
// environment variables.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/mail"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

const redacted = "[redacted]"

// Secret is a string that never prints its value. Use Reveal to read it.
type Secret string

func (Secret) String() string               { return redacted }
func (Secret) GoString() string             { return redacted }
func (Secret) LogValue() slog.Value         { return slog.StringValue(redacted) }
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }

// Reveal returns the plain value.
func (s Secret) Reveal() string { return string(s) }

// HTMLMode selects how HTML is extracted.
type HTMLMode string

// Supported HTML modes.
const (
	HTMLBuiltin            HTMLMode = "builtin"
	HTMLBackend            HTMLMode = "backend"
	HTMLBuiltinThenBackend HTMLMode = "builtin-then-backend"
)

// Config is the validated configuration.
type Config struct {
	ListenAddr     string
	LoaderAPIKey   Secret
	ToolsAPIKey    Secret
	MCPAPIKey      Secret
	DataDir        string
	LogLevel       slog.Level
	LogFormat      string
	MetricsEnabled bool

	EgressProxyURL      *url.URL
	RequestDeadline     time.Duration
	FetchTimeout        time.Duration
	MaxDownloadBytes    int64
	MaxRedirects        int
	Concurrency         int
	HostRPS             float64
	UserAgent           string // empty means the built-in default
	AllowPrivateTargets bool
	ExtraBlockedCIDRs   []netip.Prefix

	BudgetFetchChars   int
	BudgetReadChars    int
	BudgetReadMaxChars int
	FindMaxMatches     int
	SearchPageSize     int
	StoreMaxBytes      int64
	CacheMemoryBytes   int64
	CacheFresh         time.Duration
	TTLDefault         time.Duration
	TTLPinned          time.Duration

	HTMLBackendURL    *url.URL
	HTMLBackendAPIKey Secret
	HTMLMode          HTMLMode
	DoclingURL        *url.URL
	DoclingAPIKey     Secret
	ProcessAPIKey     Secret
	NCBIAPIKey        Secret
	ContactEmail      string
	OpenAlexAPIKey    Secret
	GitHubToken       Secret
	GitLabToken       Secret
	HFToken           Secret
	GitLabBaseURL     *url.URL
	ForgejoBaseURL    *url.URL
	GoogleMaps        bool
	SnapshotMaxBytes  int64
	SnapshotMaxFiles  int
	OpenWebUIBaseURL  *url.URL
	WriteSharedSecret Secret
	SaveKnowledgeName string
	SaveMaxPerChat    int

	// Notices are messages for the startup log, for example about disabled
	// features. They never contain values.
	Notices []string
}

// Load reads the configuration from environ, a list in the format of
// os.Environ. The returned error joins every problem found; it names variables
// but never contains their values.
func Load(environ []string) (*Config, error) { return load(environ, false) }

// LoadLocal reads the configuration for a server on standard input and output.
// It has no HTTP endpoints, so it needs no keys for them.
func LoadLocal(environ []string) (*Config, error) { return load(environ, true) }

func load(environ []string, local bool) (*Config, error) {
	l := newLoader(environ)
	c := &Config{
		ListenAddr:     l.listenAddr("RESEARCH_LISTEN_ADDR"),
		LoaderAPIKey:   l.secret("RESEARCH_LOADER_API_KEY"),
		ToolsAPIKey:    l.secret("RESEARCH_TOOLS_API_KEY"),
		MCPAPIKey:      l.secret("RESEARCH_MCP_API_KEY"),
		DataDir:        l.get("RESEARCH_DATA_DIR"),
		LogLevel:       l.logLevel("RESEARCH_LOG_LEVEL"),
		LogFormat:      l.oneOf("RESEARCH_LOG_FORMAT", "json", "text"),
		MetricsEnabled: l.bool("RESEARCH_METRICS_ENABLED"),

		EgressProxyURL:      l.url("RESEARCH_EGRESS_PROXY_URL"),
		RequestDeadline:     l.duration("RESEARCH_REQUEST_DEADLINE"),
		FetchTimeout:        l.duration("RESEARCH_FETCH_TIMEOUT"),
		MaxDownloadBytes:    l.int64("RESEARCH_MAX_DOWNLOAD_BYTES", 1),
		MaxRedirects:        l.int("RESEARCH_MAX_REDIRECTS", 0),
		Concurrency:         l.int("RESEARCH_CONCURRENCY", 1),
		HostRPS:             l.rate("RESEARCH_HOST_RPS"),
		UserAgent:           l.headerValue("RESEARCH_USER_AGENT"),
		AllowPrivateTargets: l.bool("RESEARCH_ALLOW_PRIVATE_TARGETS"),
		ExtraBlockedCIDRs:   l.prefixes("RESEARCH_EXTRA_BLOCKED_CIDRS"),

		BudgetFetchChars:   l.int("RESEARCH_BUDGET_FETCH_CHARS", 2000),
		BudgetReadChars:    l.int("RESEARCH_BUDGET_READ_CHARS", 1),
		BudgetReadMaxChars: l.int("RESEARCH_BUDGET_READ_MAX_CHARS", 1),
		FindMaxMatches:     l.int("RESEARCH_FIND_MAX_MATCHES", 1),
		SearchPageSize:     l.int("RESEARCH_SEARCH_PAGE_SIZE", 1),
		StoreMaxBytes:      l.int64("RESEARCH_STORE_MAX_BYTES", 1),
		CacheMemoryBytes:   l.int64("RESEARCH_CACHE_MEMORY_BYTES", 0),
		CacheFresh:         l.durationOrZero("RESEARCH_CACHE_FRESH"),
		TTLDefault:         l.duration("RESEARCH_TTL_DEFAULT"),
		TTLPinned:          l.duration("RESEARCH_TTL_PINNED"),

		HTMLBackendURL:    l.url("RESEARCH_HTML_BACKEND_URL"),
		HTMLBackendAPIKey: l.secret("RESEARCH_HTML_BACKEND_API_KEY"),
		HTMLMode: HTMLMode(l.oneOf("RESEARCH_HTML_MODE",
			string(HTMLBuiltin), string(HTMLBackend), string(HTMLBuiltinThenBackend))),
		DoclingURL:        l.url("RESEARCH_DOCLING_URL"),
		DoclingAPIKey:     l.secret("RESEARCH_DOCLING_API_KEY"),
		ProcessAPIKey:     l.secret("RESEARCH_PROCESS_API_KEY"),
		NCBIAPIKey:        l.secret("RESEARCH_NCBI_API_KEY"),
		ContactEmail:      l.email("RESEARCH_CONTACT_EMAIL"),
		OpenAlexAPIKey:    l.secret("RESEARCH_OPENALEX_API_KEY"),
		GitHubToken:       l.secret("RESEARCH_GITHUB_TOKEN"),
		GitLabToken:       l.secret("RESEARCH_GITLAB_TOKEN"),
		HFToken:           l.secret("RESEARCH_HF_TOKEN"),
		GitLabBaseURL:     l.url("RESEARCH_GITLAB_BASE_URL"),
		ForgejoBaseURL:    l.url("RESEARCH_FORGEJO_BASE_URL"),
		GoogleMaps:        l.bool("RESEARCH_GOOGLE_MAPS_PRIVATE_USE"),
		SnapshotMaxBytes:  l.int64("RESEARCH_SNAPSHOT_MAX_BYTES", 1),
		SnapshotMaxFiles:  l.int("RESEARCH_SNAPSHOT_MAX_FILES", 1),
		OpenWebUIBaseURL:  l.url("RESEARCH_OPENWEBUI_BASE_URL"),
		WriteSharedSecret: l.secret("RESEARCH_WRITE_SHARED_SECRET"),
		SaveKnowledgeName: l.get("RESEARCH_SAVE_KNOWLEDGE_NAME"),
		SaveMaxPerChat:    l.int("RESEARCH_SAVE_MAX_PER_CHAT", 1),
	}

	if !local && c.LoaderAPIKey == "" && !l.failed["RESEARCH_LOADER_API_KEY"] {
		l.fail("RESEARCH_LOADER_API_KEY", "is required (or set RESEARCH_LOADER_API_KEY_FILE)")
	}
	if c.BudgetReadChars > c.BudgetReadMaxChars && !l.failed["RESEARCH_BUDGET_READ_MAX_CHARS"] {
		l.fail("RESEARCH_BUDGET_READ_CHARS", "must not exceed RESEARCH_BUDGET_READ_MAX_CHARS")
	}
	if err := errors.Join(l.errs...); err != nil {
		return nil, err
	}

	c.resolveHTMLMode()
	c.addNotices(l, local)
	return c, nil
}

// ListenAddr reads only the listen address, for the healthcheck subcommand.
func ListenAddr(environ []string) (string, error) {
	l := newLoader(environ)
	addr := l.listenAddr("RESEARCH_LISTEN_ADDR")
	return addr, errors.Join(l.errs...)
}

func (c *Config) resolveHTMLMode() {
	switch {
	case c.HTMLBackendURL == nil:
		if c.HTMLMode != "" && c.HTMLMode != HTMLBuiltin {
			c.Notices = append(c.Notices,
				"RESEARCH_HTML_MODE needs RESEARCH_HTML_BACKEND_URL; using builtin")
		}
		c.HTMLMode = HTMLBuiltin
	case c.HTMLMode == "":
		c.HTMLMode = HTMLBuiltinThenBackend
	}
}

func (c *Config) addNotices(l *loader, local bool) {
	if !local {
		c.addEndpointNotices()
	}
	c.addGeneralNotices(l, local)
}

func (c *Config) addEndpointNotices() {
	if c.ToolsAPIKey == "" {
		c.Notices = append(c.Notices, "tool API disabled: RESEARCH_TOOLS_API_KEY is not set")
	}
	if c.OpenWebUIBaseURL == nil || c.WriteSharedSecret == "" {
		c.Notices = append(c.Notices,
			"save_source disabled: needs RESEARCH_OPENWEBUI_BASE_URL and RESEARCH_WRITE_SHARED_SECRET")
	}
	if c.ProcessAPIKey != "" && c.DoclingURL == nil {
		c.Notices = append(c.Notices, "/process disabled: RESEARCH_PROCESS_API_KEY needs RESEARCH_DOCLING_URL")
	}
}

func (c *Config) addGeneralNotices(l *loader, local bool) {
	switch {
	case c.GoogleMaps && !local && c.ToolsAPIKey == "" && c.MCPAPIKey == "":
		c.Notices = append(c.Notices, "search_places disabled: RESEARCH_GOOGLE_MAPS_PRIVATE_USE needs RESEARCH_TOOLS_API_KEY or RESEARCH_MCP_API_KEY")
	case c.GoogleMaps:
		c.Notices = append(c.Notices,
			"search_places enabled: for private use only; the terms of Google forbid automated extraction, and you are responsible for the use")
	}
	if c.AllowPrivateTargets {
		c.Notices = append(c.Notices,
			"RESEARCH_ALLOW_PRIVATE_TARGETS disables the outbound target check; never use it in production")
	}
	if unknown := l.unknown(); len(unknown) > 0 {
		c.Notices = append(c.Notices, "unknown variables ignored: "+strings.Join(unknown, ", "))
	}
}

type loader struct {
	env    map[string]string
	specs  map[string]Var
	failed map[string]bool
	errs   []error
}

func newLoader(environ []string) *loader {
	l := &loader{env: map[string]string{}, specs: map[string]Var{}, failed: map[string]bool{}}
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, "RESEARCH_") {
			l.env[k] = strings.TrimSpace(v)
		}
	}
	for _, v := range Vars {
		l.specs[v.Name] = v
	}
	return l
}

func (l *loader) fail(name, msg string) {
	l.failed[name] = true
	l.errs = append(l.errs, fmt.Errorf("%s %s", name, msg))
}

func (l *loader) unknown() []string {
	var names []string
	for k := range l.env {
		_, known := l.specs[k]
		if base, isFile := strings.CutSuffix(k, "_FILE"); isFile && l.specs[base].Secret {
			known = true
		}
		if !known && !slices.Contains(DeploymentVars, k) {
			names = append(names, k)
		}
	}
	slices.Sort(names)
	return names
}

func (l *loader) get(name string) string {
	spec, ok := l.specs[name]
	if !ok {
		panic("config: variable missing from Vars: " + name)
	}
	if v := l.env[name]; v != "" {
		return v
	}
	return spec.Default
}

func (l *loader) secret(name string) Secret {
	value, path := l.get(name), l.env[name+"_FILE"]
	if path == "" {
		return Secret(value)
	}
	if value != "" {
		l.fail(name, "and "+name+"_FILE are both set; use one")
		return ""
	}
	b, err := os.ReadFile(path) // #nosec G304 G703 -- the operator chooses the path
	if err != nil {
		// Keep the reason, drop the path: a secret pasted here by mistake must not be printed.
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		l.failed[name] = true
		l.fail(name+"_FILE", "cannot be read: "+err.Error())
		return ""
	}
	value = strings.TrimSpace(string(b))
	if value == "" {
		l.failed[name] = true
		l.fail(name+"_FILE", "points to an empty file")
	}
	return Secret(value)
}

func (l *loader) listenAddr(name string) string {
	v := l.get(name)
	_, port, err := net.SplitHostPort(v)
	if err == nil {
		_, err = strconv.ParseUint(port, 10, 16)
	}
	if err != nil {
		l.fail(name, "must be host:port or :port with a numeric port")
	}
	return v
}

func (l *loader) logLevel(name string) slog.Level {
	levels := map[string]slog.Level{
		"debug": slog.LevelDebug, "info": slog.LevelInfo, "warn": slog.LevelWarn, "error": slog.LevelError,
	}
	return levels[l.oneOf(name, "debug", "info", "warn", "error")]
}

// oneOf accepts an empty value only when the variable has no default.
func (l *loader) oneOf(name string, allowed ...string) string {
	v := l.get(name)
	if v != "" && !slices.Contains(allowed, v) {
		l.fail(name, "must be one of: "+strings.Join(allowed, ", "))
	}
	return v
}

func (l *loader) bool(name string) bool {
	switch strings.ToLower(l.get(name)) {
	case "true", "1":
		return true
	case "false", "0":
		return false
	}
	l.fail(name, "must be true or false")
	return false
}

func (l *loader) int64(name string, minimum int64) int64 {
	n, err := strconv.ParseInt(l.get(name), 10, 64)
	if err != nil || n < minimum {
		l.fail(name, fmt.Sprintf("must be an integer of at least %d", minimum))
	}
	return n
}

func (l *loader) int(name string, minimum int) int {
	n, err := strconv.Atoi(l.get(name))
	if err != nil || n < minimum {
		l.fail(name, fmt.Sprintf("must be an integer of at least %d", minimum))
	}
	return n
}

func (l *loader) rate(name string) float64 {
	f, err := strconv.ParseFloat(l.get(name), 64)
	if err != nil || !(f > 0 && f <= 1e6) { // the negated form also rejects NaN
		l.fail(name, "must be a number greater than 0")
	}
	return f
}

func (l *loader) duration(name string) time.Duration {
	d, err := time.ParseDuration(l.get(name))
	if err != nil || d <= 0 {
		l.fail(name, "must be a positive duration such as 30s or 24h")
	}
	return d
}

func (l *loader) durationOrZero(name string) time.Duration {
	d, err := time.ParseDuration(l.get(name))
	if err != nil || d < 0 {
		l.fail(name, "must be a duration such as 5m, or 0")
	}
	return d
}

func (l *loader) url(name string) *url.URL {
	v := l.get(name)
	if v == "" {
		return nil
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		l.fail(name, "must be an absolute http or https URL")
		return nil
	}
	return u
}

func (l *loader) headerValue(name string) string {
	v := l.get(name)
	if strings.ContainsFunc(v, func(r rune) bool { return r < ' ' || r > '~' }) {
		l.fail(name, "must contain only printable ASCII characters")
	}
	return v
}

func (l *loader) email(name string) string {
	v := l.get(name)
	if v == "" {
		return ""
	}
	if a, err := mail.ParseAddress(v); err != nil || a.Address != v {
		l.fail(name, "must be a plain email address")
	}
	return v
}

func (l *loader) prefixes(name string) []netip.Prefix {
	var out []netip.Prefix
	for part := range strings.SplitSeq(l.get(name), ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		p, err := netip.ParsePrefix(part)
		if err != nil {
			l.fail(name, "must be a comma-separated list of CIDR ranges")
			return nil
		}
		out = append(out, p.Masked())
	}
	return out
}
