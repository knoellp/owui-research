# Changelog

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

### Added

- Service scaffold: configuration from environment variables with `_FILE` support for secrets, structured logging with request ids, `/health`, `/ready` and `/version`, graceful shutdown, `healthcheck` subcommand.
- Container image (static binary, non-root), Compose file, containerized build and test targets, CI.
