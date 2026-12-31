# Changelog

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

### Added

- Service scaffold: configuration from environment variables with `_FILE` support for secrets, structured logging with request ids, `/health`, `/ready` and `/version`, graceful shutdown, `healthcheck` subcommand.
- Container image (static binary, non-root), Compose file, containerized build and test targets, CI.
- Guarded HTTP client, not connected to an endpoint yet: public targets only, checked again on every connection and redirect; limits for time, headers, redirects and decompressed size; per-host rate limit; shared concurrent fetches.
- Format detection from content, declared type and file name, with conversion of text to UTF-8.
