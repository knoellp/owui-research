# Assumptions and verified facts

External facts this project relies on. Open items must be checked against the primary source before code depends on them.

## Verified

| Fact | How | Date |
| --- | --- | --- |
| `docker compose -f deploy/compose.yaml` does not use a `.env` file in the repository root for variables inside the Compose file. `--env-file .env` is needed. | Tested with Docker Compose 5.8.1 | 2026-12-31 |
| Ranges that are not globally reachable: the IANA IPv4 and IPv6 special-purpose address registries. For IPv6 only `2000::/3` minus its special ranges is allowed, so NAT64 (`64:ff9b::/96`) is blocked too. | iana.org registries, compared with `internal/security` | 2026-12-31 |
| `govulncheck` 1.1.4 crashes with Go 1.27; 1.11.0 works. | Tested; version from proxy.golang.org | 2026-12-31 |
| Open WebUI 0.14.3 sends `{"urls": [...]}` in batches of 20 without a timeout, reads `page_content` and `metadata`, and drops the whole batch on any HTTP error. | `retrieval/loaders/external_web.py` at tag v0.14.3 | 2026-12-31 |
| Go 1.27 has no public zstd package. `github.com/klauspost/compress/zstd` is pure Go under BSD-3-Clause, with xxhash code under MIT. | Go source tree; LICENSE files of v1.21.0 | 2026-12-31 |
| `github.com/go-shiori/go-readability` is archived. `codeberg.org/readeck/go-readability/v2` continues it: MIT, pure Go, v2.1.3 from September 2026. Chosen for finding the main content. | Repository state and LICENSE file | 2026-12-31 |
| `github.com/JohannesKaufmann/html-to-markdown/v2` v2.6.0: MIT, pure Go, active in December 2026. Chosen for the conversion. | Repository state and LICENSE file | 2026-12-31 |
| PubMed article pages answer automated clients with HTTP 203 and a browser check. Articles have to come from the E-utilities. | Live request | 2026-12-31 |
| Open WebUI builds tool definitions from `operationId`, `description` and the inline request schema of each operation. | `utils/tools.py`, `convert_openapi_to_tool_payload` at tag v0.14.3 | 2026-12-31 |
| A URL fragment passed to `fetch_url` reaches the external web loader unchanged. | `make e2e` with v0.14.3 | 2026-12-31 |
| Open WebUI 0.14.3 fills the custom headers with user, chat and model on every tool call, from the first turn on. Temporary chats were not tested: they need an open web socket. | `make e2e`; `utils/headers.py` | 2026-12-31 |
| Open WebUI 0.14.3 appends about 1,200 characters of citation instructions to each `fetch_url` result (measured with the default template), and none to results of tool servers. | `make e2e` | 2026-12-31 |
| Open WebUI 0.14.3 sends every earlier tool result again with each model call, in later turns too. | `make e2e` | 2026-12-31 |
| Open WebUI 0.14.3 requests a URL itself before it calls the loader, and calls the loader only for text types, including `application/json`, `application/xml`, `+json` and `+xml`. It extracts other files on its own. | `retrieval/utils.py`, `get_content_from_url` | 2026-12-31 |
| A tool server connection without `config.access_grants` is visible to admins only. | `utils/access_control`, `has_connection_access` at tag v0.14.3 | 2026-12-31 |
| Dokploy 0.32 writes the variables of a Compose service to `.env` next to the Compose file and does not pass them to containers by itself. | Dokploy documentation, "Docker Compose" | 2026-12-31 |
| NCBI E-utilities allow 3 requests per second without key, 10 with a key in the parameter `api_key`. | NCBI Insights, "New API Keys for the E-utilities"; header `X-RateLimit-Limit: 3` | 2026-12-31 |
| PubMed fields: `[pt]` publication type, `[dp]` date of publication with ranges such as `2000:2010[dp]`, `systematic[sb]` for systematic reviews. | PubMed User Guide | 2026-12-31 |
| ESearch returns `querytranslation`, `errorlist.phrasesnotfound` for ignored parts, and `ERROR` for unusable searches. ESummary has DOI and PMCID in `articleids` (`doi`, `pmc`), publication types in `pubtype`, notices in `references`. | Live requests | 2026-12-31 |

## Decisions

| Decision | Reason |
| --- | --- |
| Too many redirects are reported as `access_restricted`. | The list of error codes has no redirect code, and such loops usually come from cookie or login walls. |
| A 3xx status without a usable `Location` is reported as `empty_content`. | There is neither content nor a target. |
| Credentials in a URL are refused as `invalid_url`. | They would become an `Authorization` header controlled by the model. |
| `RESEARCH_CACHE_FRESH` limits how old an answer from the store may be. | The lifetime of a source is renewed on every access, so a frequently requested API would otherwise stay outdated for good. |
| If the article extraction keeps less than half of the text outside links, the cleaned page is used. | Reference pages, lists and forums are not articles, and lost content is worse than some clutter. |
| A document of eight or more parts is answered with an overview unless a part is requested. | The first part of a very large document rarely holds the answer; structure and record counts tell where to look. |
| Search results may have a `note`, such as search terms that PubMed ignored. | Otherwise a misspelled term silently changes the meaning of the search. |
| Superscripts are written with `^`. | `10<sup>3</sup>` must not become `103`. |
| With a proxy, a host that cannot be resolved locally is refused. | Otherwise the address check would be skipped. |

## Open

| Item | Needed for |
| --- | --- |
| Real models follow the `next:` hint and use `source_id` (the end-to-end tests use a script) | Paging of large documents |
| NCBI rules for `tool` and `email`: the guideline page refuses automated clients. Both parameters are sent as commonly documented, `email` only if configured. | PubMed search |
| GitHub archive and code-search limits | GitHub support |
| GitLab, Forgejo and Hugging Face API details | Further hosts |
| An official Docker Hub search endpoint | Docker Hub support |
| Normal users may upload files through the API; a token is present for API-key sessions | `save_source` |
| Retrieval of a single PMC article as JATS; Europe PMC primary documentation | Full-text articles |
| A Docling output format with page provenance | Documents |
| Whether to honour `robots.txt` for fetches started by the service | Maintainer decision |
