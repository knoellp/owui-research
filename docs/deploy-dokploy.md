# Deploying with Dokploy

Checked against the Dokploy documentation for version 0.32. The service needs no domain. Open WebUI must share a Docker network with it.

## Option 1: Docker Compose from the Git repository

1. Create a Compose service of the type *Docker Compose* (not *Stack*, which cannot build images) with this repository as the source and `deploy/compose.yaml` as the Compose path.
2. Enter the variables from `.env.example` in the **Environment** tab. At least `RESEARCH_LOADER_API_KEY` is required. Keep **Create .env file** switched on: Dokploy then writes them next to the Compose file, where `compose.yaml` reads them.
3. Put the service into a network with Open WebUI, in one of two ways:
   - In **General → Networking → Networks**, attach a network that Open WebUI also uses.
   - Or set `RESEARCH_DOCKER_NETWORK` to the name of an existing network, such as `dokploy-network`, and `RESEARCH_DOCKER_NETWORK_EXTERNAL=true`.
4. Deploy. The named volume `data` keeps the store across deployments.

Every service in `dokploy-network` can reach every other one. A separate network for Open WebUI and this service is the tighter choice.

## Option 2: the published image

1. Create an *Application* with the Docker image `ghcr.io/knoellp/owui-research:latest`, or better a fixed version.
2. Enter the variables in the **Environment** tab.
3. Add a volume mount for `/data`.
4. Attach a network that Open WebUI also uses. Applications run as Swarm services, so it has to be an `overlay` network.
5. Deploy without a domain and without a published port.

The image has its own health check; none has to be configured.

## Address of the service

Open WebUI reaches it at `http://<service name>:8080`. With Compose the service name is `owui-research`. For an application, use the internal host name that Dokploy shows. Continue with [the setup in Open WebUI](../README.md#set-up-open-webui).
