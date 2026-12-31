package config

// Var describes one supported environment variable.
type Var struct {
	Name    string
	Default string
	// Secret values are never printed and also accept a NAME_FILE variant.
	Secret bool
	// Implemented is false while the variable is validated but has no effect yet.
	Implemented bool
}

// Vars lists every supported variable. .env.example is tested against it.
var Vars = []Var{
	// Core
	{Name: "RESEARCH_LISTEN_ADDR", Default: ":8080", Implemented: true},
	{Name: "RESEARCH_LOADER_API_KEY", Secret: true, Implemented: true},
	{Name: "RESEARCH_TOOLS_API_KEY", Secret: true, Implemented: true},
	{Name: "RESEARCH_DATA_DIR", Default: "/data", Implemented: true},
	{Name: "RESEARCH_LOG_LEVEL", Default: "info", Implemented: true},
	{Name: "RESEARCH_LOG_FORMAT", Default: "json", Implemented: true},
	{Name: "RESEARCH_METRICS_ENABLED", Default: "true", Implemented: true},

	// Fetching
	{Name: "RESEARCH_EGRESS_PROXY_URL", Implemented: true},
	{Name: "RESEARCH_REQUEST_DEADLINE", Default: "60s", Implemented: true},
	{Name: "RESEARCH_FETCH_TIMEOUT", Default: "20s", Implemented: true},
	{Name: "RESEARCH_MAX_DOWNLOAD_BYTES", Default: "10485760", Implemented: true},
	{Name: "RESEARCH_MAX_REDIRECTS", Default: "5", Implemented: true},
	{Name: "RESEARCH_CONCURRENCY", Default: "4", Implemented: true},
	{Name: "RESEARCH_HOST_RPS", Default: "2", Implemented: true},
	{Name: "RESEARCH_USER_AGENT", Implemented: true},
	{Name: "RESEARCH_ALLOW_PRIVATE_TARGETS", Default: "false", Implemented: true},
	{Name: "RESEARCH_EXTRA_BLOCKED_CIDRS", Implemented: true},

	// Budgets and store
	{Name: "RESEARCH_BUDGET_FETCH_CHARS", Default: "24000", Implemented: true},
	{Name: "RESEARCH_BUDGET_READ_CHARS", Default: "12000", Implemented: true},
	{Name: "RESEARCH_BUDGET_READ_MAX_CHARS", Default: "40000", Implemented: true},
	{Name: "RESEARCH_FIND_MAX_MATCHES", Default: "20", Implemented: true},
	{Name: "RESEARCH_SEARCH_PAGE_SIZE", Default: "10", Implemented: true},
	{Name: "RESEARCH_STORE_MAX_BYTES", Default: "2147483648", Implemented: true},
	{Name: "RESEARCH_CACHE_MEMORY_BYTES", Default: "134217728", Implemented: true},
	{Name: "RESEARCH_CACHE_FRESH", Default: "5m", Implemented: true},
	{Name: "RESEARCH_TTL_DEFAULT", Default: "24h", Implemented: true},
	{Name: "RESEARCH_TTL_PINNED", Default: "168h", Implemented: true},

	// Optional backends and credentials
	{Name: "RESEARCH_HTML_BACKEND_URL", Implemented: true},
	{Name: "RESEARCH_HTML_BACKEND_API_KEY", Secret: true, Implemented: true},
	{Name: "RESEARCH_HTML_MODE", Implemented: true},
	{Name: "RESEARCH_DOCLING_URL"},
	{Name: "RESEARCH_DOCLING_API_KEY", Secret: true},
	{Name: "RESEARCH_NCBI_API_KEY", Secret: true, Implemented: true},
	{Name: "RESEARCH_CONTACT_EMAIL", Implemented: true},
	{Name: "RESEARCH_OPENALEX_API_KEY", Secret: true, Implemented: true},
	{Name: "RESEARCH_GITHUB_TOKEN", Secret: true, Implemented: true},
	{Name: "RESEARCH_GITLAB_TOKEN", Secret: true, Implemented: true},
	{Name: "RESEARCH_HF_TOKEN", Secret: true, Implemented: true},
	{Name: "RESEARCH_GITLAB_BASE_URL", Default: "https://gitlab.com", Implemented: true},
	{Name: "RESEARCH_FORGEJO_BASE_URL", Default: "https://codeberg.org", Implemented: true},
	{Name: "RESEARCH_SNAPSHOT_MAX_BYTES", Default: "209715200", Implemented: true},
	{Name: "RESEARCH_SNAPSHOT_MAX_FILES", Default: "50000", Implemented: true},
	{Name: "RESEARCH_OPENWEBUI_BASE_URL", Implemented: true},
	{Name: "RESEARCH_WRITE_SHARED_SECRET", Secret: true, Implemented: true},
	{Name: "RESEARCH_SAVE_KNOWLEDGE_NAME", Default: "Research Inbox", Implemented: true},
	{Name: "RESEARCH_SAVE_MAX_PER_CHAT", Default: "10", Implemented: true},
}

// DeploymentVars are read by deploy/compose.yaml, not by the service. They
// reach the container through env_file and must not be reported as unknown.
var DeploymentVars = []string{
	"RESEARCH_DOCKER_NETWORK",
	"RESEARCH_DOCKER_NETWORK_EXTERNAL",
}
