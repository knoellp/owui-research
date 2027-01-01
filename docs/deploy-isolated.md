# Isolated deployment

The service checks every target itself and refuses private addresses. This setup adds a second barrier: the container has no route to the local network, the host or the internet, and a proxy that refuses private targets is its only way out. It is worth the effort if the host stands in a home or company network.

The files are in [`deploy/isolated`](../deploy/isolated). They need Docker Engine 28.0 or later.

| Container | Task |
| --- | --- |
| `owui-research` | The service, in internal networks only |
| `squid` | Opens all outbound connections; ports 80 and 443, public IPv4 addresses only |
| `dns` | Resolves names, because Docker does not do so in internal networks |
| `haproxy` | Only for an Open WebUI on another host: lets one address in, to three paths |

## Start

Copy the directory and create the keys in it:

```bash
cd deploy/isolated
(umask 077; printf 'RESEARCH_LOADER_API_KEY=%s\nRESEARCH_TOOLS_API_KEY=%s\n' "$(openssl rand -hex 32)" "$(openssl rand -hex 32)" > .env)
```

If you have public names or a fixed public address that lead back into your network, block them in `squid.conf`. Some routers answer on their public address from inside.

### Open WebUI on the same host

```bash
docker compose up -d
```

Attach Open WebUI to the network `owui-research-api` in addition to its own. In its Compose file:

```yaml
services:
  open-webui:
    networks: [default, research]

networks:
  research:
    external: true
    name: owui-research-api
```

The address of the service is `http://owui-research:8080`. Continue with [the setup in Open WebUI](../README.md#set-up-open-webui).

### Open WebUI on another host

The service speaks plain HTTP, so the keys can be read on the way. Connect the hosts through a VPN such as WireGuard or Tailscale, or use a private network you trust. Do not open the port to the internet.

Add two lines to `.env`, here with example addresses:

```
LISTEN_ADDRESS=10.8.0.2
OPEN_WEBUI_ADDRESS=10.8.0.1
```

`LISTEN_ADDRESS` is the VPN or private address of the host that runs the service, `OPEN_WEBUI_ADDRESS` the one of the host that runs Open WebUI. Then:

```bash
docker compose -f compose.yaml -f compose.remote.yaml up -d
```

The address of the service is `http://10.8.0.2:8767`. Test it from the other host:

```bash
curl -i http://10.8.0.2:8767/openapi.json
```

`401` is right: the connection works and the key is missing. `403` means that the request arrives from another address than `OPEN_WEBUI_ADDRESS`; `docker compose logs haproxy` shows which one.

Docker cannot publish a port on an address that does not exist yet. If the VPN starts after Docker, `haproxy` stays down after a reboot. Let Docker wait for the VPN in systemd, or run the command above again.

## Good to know

- The setup uses the range `172.30.250.0/28`. If it is taken, replace it in `compose.yaml` and `resolv.conf`.
- Pages on other ports than 80 and 443 and pages that only have an IPv6 address cannot be opened.
- Optional backends such as docling-serve are not reached through squid. Attach them to the network `owui-research-api`.
- `save_source` needs a connection from the service to Open WebUI. That works on the same host through `owui-research-api`. `haproxy.cfg` does not let it through from another host, because it carries the token of the user.
- Use fixed versions instead of `latest` if you want to decide about updates yourself.
