# Changelog

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

### Added

- MCP server with the same tools and `fetch_url`: on standard input and output with the command `mcp`, or at `/mcp` if `RESEARCH_MCP_API_KEY` is set.

### Changed

- README: rules for the system prompt, with an example.

## [0.3.1] - 2027-01-01

### Fixed

- `search_places` finds a place that is the only match, for example in a search for its name.
- `search_places` no longer reports notes such as "dogs allowed" or the price of a hotel as the status.
- `search_places` gives opening hours with their date and marks holidays.

## [0.3.0] - 2027-01-01

### Added

- `search_places`: search in Google Maps. For private use only, and off unless `RESEARCH_GOOGLE_MAPS_PRIVATE_USE=true` is set.
- `deploy/isolated` and `docs/deploy-isolated.md`: a setup without a route to the local network, also for an Open WebUI on another host.

### Changed

- README: how to keep the tools available when Tool Search is on in Open WebUI.

## [0.2.0] - 2026-12-31

### Added

- `search_science`: PubMed search with filters for publication type and year.
- PubMed addresses open as articles with abstract, MeSH terms, identifiers and retraction notices.
- `search_science` also searches Europe PMC (with preprints), Crossref and, with a key, OpenAlex. Hits of the same publication are merged; preprints and retractions are marked.
- PubMed Central articles open as full text with sections, tables, figure captions and references if their license allows reuse, otherwise with the abstract and a link.
- `doi.org` addresses open with the best available content: full text, abstract or bibliographic record.
- `search_hub`: search on GitHub, GitLab, Codeberg (or another Forgejo) and Hugging Face.
- Repositories, files, issues, pull requests, commits, comparisons and releases open through the API of their platform, pinned to a commit. `read_source` and `find_in_source` work on all files of a repository.
- Hugging Face models, datasets and spaces, and Docker Hub images open with their metadata. Weights are never downloaded.
- PDF and Office documents through docling-serve (`RESEARCH_DOCLING_URL`), with page numbers, `unit=pages` in `read_source`, and citations that name the page.
- `PUT /process`: external document loader for Open WebUI, off unless `RESEARCH_PROCESS_API_KEY` is set.
- `/ready` names optional backends that do not answer.
- `save_source`: saves a fetched source in a knowledge base of the calling user, through a separate write API.
- Guide for adding services: `docs/extending.md`.
- `make test-live` for tests against the real services.

## [0.1.1] - 2026-12-31

First published release. The tag v0.1.0 exists, but its release build failed and nothing was published.

### Added

- Service scaffold: configuration from environment variables with `_FILE` support for secrets, structured logging with request ids, `/health`, `/ready` and `/version`, graceful shutdown, `healthcheck` subcommand.
- Container image (static binary, non-root), Compose file, containerized build and test targets, CI.
- Guarded HTTP client: public targets only, checked again on every connection and redirect; limits for time, headers, redirects and decompressed size; per-host rate limit; shared concurrent fetches.
- Format detection from content, declared type and file name, with conversion of text to UTF-8.
- `POST /crawl`: external web loader for JSON, NDJSON, XML, CSV, TSV and text, with error documents, one retry and paging through `#research-part=N`.
- Splitting of large documents at structural boundaries without re-encoding.
- Source store on disk with memory cache, expiry and size limit. New variable `RESEARCH_CACHE_FRESH`.
- Prometheus metrics at `/metrics` and a daily fetch log without content and query values.
- Web pages: main content as Markdown, detection of login, access-check, cookie, error and JavaScript-only pages, optional HTML backend.
- Tool API with `read_source` and `find_in_source`, enabled by `RESEARCH_TOOLS_API_KEY`.
- Overview instead of the first part for documents of eight or more parts.
- End-to-end tests with Open WebUI v0.14.3 and a scripted model.
- Setup guide, multi-arch release images, and a guide for Dokploy.
