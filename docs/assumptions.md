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
| With Tool Search on, Open WebUI 0.14.3 withholds every tool whose definition is longer than 400 characters (default) unless it is in the always loaded list. The definitions of this service have 900 to 1,300. | `utils/tool_search.py`, `config.py` at tag v0.14.3; seen in a chat with a real model | 2027-01-01 |
| Bridge networks with `gateway_mode_ipv4=isolated` need Docker Engine 28.0. Docker's DNS does not forward names from internal networks. | Docker release notes, moby/moby#49262; `deploy/isolated` tested by hand on 29.10.2, without a second host | 2027-01-01 |
| `maps.google.com/search?tbm=map` answers a plain request with the user agent of this service with JSON, 20 places per page. The town in the query decides the place, not the center of the map in the request. Undocumented; positions compared with `gosom/google-maps-scraper` v1.33.1 (MIT). | Real requests | 2027-01-01 |
| The Google Maps Platform terms forbid scraping and caching of its content. Hence `search_places` is opt-in, for private use only, and stores nothing. | cloud.google.com/maps-platform/terms, 3.2.3 | 2027-01-01 |
| Open WebUI 0.14.3 requests a URL itself before it calls the loader, and calls the loader only for text types, including `application/json`, `application/xml`, `+json` and `+xml`. It extracts other files on its own. | `retrieval/utils.py`, `get_content_from_url` | 2026-12-31 |
| A tool server connection without `config.access_grants` is visible to admins only. | `utils/access_control`, `has_connection_access` at tag v0.14.3 | 2026-12-31 |
| Dokploy 0.32 writes the variables of a Compose service to `.env` next to the Compose file and does not pass them to containers by itself. | Dokploy documentation, "Docker Compose" | 2026-12-31 |
| NCBI E-utilities allow 3 requests per second without key, 10 with a key in the parameter `api_key`. | NCBI Insights, "New API Keys for the E-utilities"; header `X-RateLimit-Limit: 3` | 2026-12-31 |
| PubMed fields: `[pt]` publication type, `[dp]` date of publication with ranges such as `2000:2010[dp]`, `systematic[sb]` for systematic reviews. | PubMed User Guide | 2026-12-31 |
| ESearch returns `querytranslation`, `errorlist.phrasesnotfound` for ignored parts, and `ERROR` for unusable searches. ESummary has DOI and PMCID in `articleids` (`doi`, `pmc`), publication types in `pubtype`, notices in `references`. | Live requests | 2026-12-31 |
| GitHub: 60 API requests per hour without token (header `X-RateLimit-Limit`), search 10 per minute without and 30 with token. Code search needs a token, covers only the default branch and files below 384 KB. An unknown ref is answered with 422. | GitHub REST documentation and OpenAPI description; live requests | 2026-12-31 |
| GitHub serves archives at `codeload.github.com/{owner}/{repo}/tar.gz/{sha}`, the target to which the documented tarball endpoint redirects. They do not count against the API quota. | Live requests | 2026-12-31 |
| GitLab.com limits archives to 5 per minute. Listing projects offers no order by relevance except for the member's own projects. Comments and code search are answered with 401 without token. | GitLab API documentation; live requests | 2026-12-31 |
| Forgejo has no API for code search. Codeberg answered every anonymous repository search with 429 and a note about high load; opening repositories works. The search is tested only against recorded answers. | `swagger.v1.json` of Codeberg; live requests | 2026-12-31 |
| Hugging Face: 500 API requests per 5 minutes without token. `/raw/` returns the LFS pointer, not the weights. An unknown repository is answered with 401. | Header `RateLimit-Policy`; live requests | 2026-12-31 |
| The Docker Hub API reference has endpoints for a repository and its tags, and no public search. | `docs.docker.com/reference/api/hub/latest.yaml` | 2026-12-31 |
| EFetch with `db=pmc&id=<number>&retmode=xml` returns one article as JATS. If the publisher does not allow it, the answer has no `<body>`. NCBI prohibits other automated retrieval of PMC pages. | Live requests; PMC page on text mining | 2026-12-31 |
| NCBI answers with 429 when requests are sent at exactly the allowed rate, because they arrive unevenly. The service uses 80 % of a provider's limit. | Live tests | 2026-12-31 |
| Crossref: `mailto` selects the polite pool; the anonymous pool allows 1 request per second. `updated-by` lists corrections and retractions. | Response headers `x-rate-limit-limit` and `x-api-pool`; live requests | 2026-12-31 |
| OpenAlex: a free key in the parameter `api_key` gives a daily budget of $1. Without key all clients of an address share $0.10, so the source needs a key here. | Note in the API's own answers | 2026-12-31 |
| Europe PMC: `search` with `PUB_TYPE`, `PUB_YEAR` and `sort=P_PDATE_D desc`. It pages with a cursor only; `SRC:PPR` are preprints. | Live requests | 2026-12-31 |
| Not every DOI is registered at Crossref. Others, such as those of DataCite, are opened as web pages. | `doi.org/ra/`; live requests | 2026-12-31 |
| Open WebUI 0.14.3 loads the OpenAPI document of a `session` connection without authentication and without the custom headers. Tool calls carry the token of the user and the headers. | `utils/tools.py`, `get_tool_servers_data`; `make e2e` | 2026-12-31 |
| In Open WebUI 0.14.3, users without admin rights may upload files through the API. Creating a knowledge base needs `workspace.knowledge` and is answered with 401 otherwise. | `routers/files.py`, `routers/knowledge.py`; `make e2e` | 2026-12-31 |
| A chat started with an API key passes that key on to `session` connections, and saving works with it. | `make e2e` | 2026-12-31 |
| docling-serve 1.43.0: `POST /v1/convert/file/async`, `GET /v1/status/poll/{id}?wait=`, `GET /v1/result/{id}`, header `X-Api-Key`. A synchronous request ends after 120 seconds. | `docling_serve/app.py`, `docs/configuration.md` at tag v1.43.0 | 2026-12-31 |
| Only the JSON format of Docling has page numbers (`prov[].page_no`). The Markdown export marks page breaks without numbers and skips empty pages. | `docling_core/transforms/serializer` at v2.110.0 | 2026-12-31 |
| Docling 1.43.0 loses superscripts in PDF files (`10^20` becomes `1020`) and marks the title of a PDF as an ordinary heading. | Conversion of arXiv 1706.03762 with the real service | 2026-12-31 |
| Open WebUI 0.14.3 sends files to an external document loader with `PUT /process`. `{{USER_ID}}` and `{{FILE_ID}}` in its custom headers are filled for uploads and empty for documents opened with `fetch_url`. | `retrieval/loaders`, `routers/retrieval.py`; `make e2e` | 2026-12-31 |
| Open WebUI counts `metadata.page` from 0 and links citations of a file to that page. | `CitationModal.svelte` at tag v0.14.3 | 2026-12-31 |

| MCP 2026-07-28 has no sessions and no `initialize`; older clients still send it. The Go SDK v1.9.1 serves both. | specification changelog 2026-07-28; README of `modelcontextprotocol/go-sdk` | 2027-01-02 |
| The MCP registry accepts images on ghcr.io and compares the label `io.modelcontextprotocol.server.name` with the name of the entry. | `package-types.mdx` in `modelcontextprotocol/registry` | 2027-01-02 |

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
| Full text is shown only for a Creative Commons license, public domain, or a license marked as open access. | Being readable in PMC does not include permission to reuse. |
| `types` with Crossref or OpenAlex is refused, except `review` at OpenAlex. | They do not know these types; ignoring the filter would mislead. |
| A preprint and its publication are not merged. | Their content can differ. |
| Every conversion uses the asynchronous API and goes on when the request has ended. The same file sent again gets the result. | Large documents take longer than a request may. |
| Files from `PUT /process` are not stored. | They belong to a user, and sources are readable for all users. |
| `RESEARCH_PROCESS_API_KEY` enables `PUT /process`. | It must be a deliberate choice, and an own key fits the other endpoints. |
| Text inside pictures of a document is left out; the caption stays. | It is mostly axis labels and similar fragments. |
| Superscripts are written with `^`. | `10<sup>3</sup>` must not become `103`. |
| A repository snapshot is one packed file, not a directory. | Names and links inside an archive cannot do harm, and thousands of small files are avoided. |
| Private repositories are refused even if a configured token could open them. | Sources are readable for all users of the service. |
| When an API quota is used up, the web page is fetched instead. | The page is better than an error; without token the quota is small. |
| Code search on GitLab is answered with a hint to use `find_in_source`. | It needs a token and depends on the instance; the snapshot search works everywhere. |
| `/write/openapi.json` can be read without a key. | Open WebUI sends none for this kind of connection, and the document is public anyway. |
| Saving compares the owner of the uploaded file with `X-Research-User`. | A wrongly configured connection must not mix up users. |
| Already saved content is recognised from a journal of this service, not by asking Open WebUI. | It needs no further endpoint with the user's token. |
| The MCP server uses the official Go SDK (Apache-2.0 and MIT, pure Go). | It follows a protocol that changed a lot in 2026 and keeps older clients working. |
| MCP calls have no user and read public sources only. | A client could claim to be anyone. |
| With a proxy, a host that cannot be resolved locally is refused. | Otherwise the address check would be skipped. |

## Open

| Item | Needed for |
| --- | --- |
| Real models follow the `next:` hint and use `source_id` (the end-to-end tests use a script) | Paging of large documents |
| NCBI rules for `tool` and `email`: the guideline page refuses automated clients. Both parameters are sent as commonly documented, `email` only if configured. | PubMed search |
| `robots.txt` of Codeberg excludes `/api/` and `/raw/` for crawlers. The service uses them only for addresses a user asked for. | Maintainer decision |
| Requests with a GitHub, GitLab or Hugging Face token were tested only against recorded answers. | Use with tokens |
| `search_science` with an OpenAlex key was tested only against recorded answers. | Use of OpenAlex |
| Whether to honour `robots.txt` for fetches started by the service | Maintainer decision |
