# Security

## Reporting a vulnerability

Please report vulnerabilities privately through [GitHub's private vulnerability reporting](https://github.com/knoellp/owui-research/security/advisories/new), not in a public issue. Describe how to reproduce the problem and what an attacker gains. You can expect a first answer within a week.

Only the latest release receives fixes.

## What matters most here

The service fetches URLs that a language model chooses, and a model can be influenced by the content it reads. Of particular interest:

- reaching a private, local or otherwise non-public address, including through DNS, redirects or unusual spellings of an address
- reading a source that belongs to another user
- API keys or tokens in logs, error messages or tool results
- exhausting memory, disk or CPU with a single document
- writing outside the data directory

## Running it safely

- Do not publish the port. Only Open WebUI needs to reach the service.
- Never set `RESEARCH_ALLOW_PRIVATE_TARGETS=true` in production. It switches the address check off.
- Devices in a local network often have public IPv6 addresses, which the service cannot tell from others. Docker gives containers no IPv6 by default. If yours have it, block your own range with `RESEARCH_EXTRA_BLOCKED_CIDRS`.
- In a home or company network, consider the [isolated deployment](docs/deploy-isolated.md), which leaves the container no route into it.
- With `RESEARCH_EGRESS_PROXY_URL`, the proxy opens the connections, so it has to refuse private targets itself.
- With `save_source`, Open WebUI passes the token of the user to this service. Whoever can read the traffic between the two can act as that user.
- docling-serve parses files from the internet. Run it in its own container, without a published port, and keep it up to date.
- With `PUT /process`, every file that users upload to Open WebUI passes through this service and docling-serve.
- Fetched content is untrusted. The service marks it as such, but no marking prevents prompt injection reliably. Be careful with tools that act on behalf of the user in the same chat.
