# Contributing

Issues and pull requests are welcome. For larger changes, please open an issue first.

## Setup

You need Docker and `make`. All Go commands run in containers.

```bash
make -j check             # vet, lint, tests; has to pass
make docker smoke e2e     # image, container check, end-to-end tests with Open WebUI
```

## Rules

- Standard library first. A new dependency needs a reason, a permissive license, and no cgo.
- Check external behaviour (APIs, limits, parameter names) against the primary source, and record it in [`docs/assumptions.md`](docs/assumptions.md).
- The service needs environment variables only. A missing optional variable switches a feature off and never stops the service. New variables go into `internal/config/vars.go` and `.env.example`; a test compares the two.
- `page_content` is never empty: a failed fetch is a document that explains the error.
- Every outbound request goes through the address check in `internal/security`.
- Logs contain no fetched content, no complete search queries, and no secrets.
- Structured data is cut from the original bytes at structural boundaries, never decoded and encoded again.
- Default tests do not use the internet. A bug fix comes with a test. Do not commit third-party pages or articles as test data.
- Tool names, parameters, environment variables and the `/crawl` format are public interfaces. Changes to them need an issue first.

Commits follow [Conventional Commits](https://www.conventionalcommits.org).
