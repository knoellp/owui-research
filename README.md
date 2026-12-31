# owui-research

A Go service that gives [Open WebUI](https://github.com/open-webui/open-webui) reliable access to external information: an external web loader, a store for fetched sources, and an OpenAPI tool server.

**Status: early development.** So far only the scaffold exists: configuration, logging, health endpoints and the container image. The loader and the tools are not implemented yet.

## Run

Requires Docker with Compose.

```bash
cp .env.example .env        # then set RESEARCH_LOADER_API_KEY
docker compose --env-file .env -f deploy/compose.yaml up -d --build
```

`--env-file .env` is needed because Compose otherwise looks for the file next to `compose.yaml`.

The service publishes no port. To put it into the Docker network of an existing Open WebUI, set `RESEARCH_DOCKER_NETWORK` to the name of that network and `RESEARCH_DOCKER_NETWORK_EXTERNAL=true`.

## Configuration

Environment variables only. [`.env.example`](.env.example) lists all of them with their defaults and marks those without effect so far. Invalid values stop the start with a message that names every affected variable.

## Endpoints

| Endpoint | Purpose |
| --- | --- |
| `GET /health` | The process is alive |
| `GET /ready` | The data directory is writable; 503 otherwise |
| `GET /version` | Version, commit and Go version |

## Development

All Go commands run in containers; the host needs only Docker and `make`.

```bash
make -j check   # vet, lint, tests with the race detector
make vuln       # known vulnerabilities
make docker     # build the image
make smoke      # check the built image
make help       # all targets
```

## License

MIT, see [LICENSE](LICENSE).
