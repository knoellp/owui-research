# Assumptions and verified facts

External facts this project relies on. Open items must be checked against the primary source before code depends on them.

## Verified

| Fact | How | Date |
| --- | --- | --- |
| `docker compose -f deploy/compose.yaml` does not use a `.env` file in the repository root for variables inside the Compose file. `--env-file .env` is needed. | Tested with Docker Compose 5.8.1 | 2026-12-31 |

## Open

| Item | Needed for |
| --- | --- |
| A URL fragment passed to `fetch_url` reaches the external web loader unchanged | Paging of large documents |
| Models follow the `next:` hint and use `source_id` | Paging of large documents |
| Open WebUI fills the context headers on every tool call | Tool API |
| Size of the citation block Open WebUI appends; whether earlier tool results are resent | Output budgets |
| A maintained readability library for Go | HTML extraction |
| NCBI field tags, ESummary fields and usage rules | PubMed search |
| GitHub archive and code-search limits | GitHub support |
| GitLab, Forgejo and Hugging Face API details | Further hosts |
| An official Docker Hub search endpoint | Docker Hub support |
| Normal users may upload files through the API; a token is present for API-key sessions | `save_source` |
| Retrieval of a single PMC article as JATS; Europe PMC primary documentation | Full-text articles |
| A Docling output format with page provenance | Documents |
| Whether to honour `robots.txt` for fetches started by the service | Maintainer decision |
