# Docker Sandboxes Cloud adapter

This adapter implements the Docker Sandboxes management API v1 lifecycle subset: create, list (including pagination), lookup by Boxplane operation label, get, start, stop, and delete. It speaks the documented REST API at `https://connect.docker.com/sandboxes`, appending `/v1/...` paths while preserving a configured base path.

Create accepts only a Boxplane template version that has an explicit `TemplateImages` mapping to an OCI `imageRef`. An optional `TemplateResources` entry (template version → `{cpus, memoryMib}`) sends sandbox sizing on create; `memoryMib` is a JSON string on the wire. Without a mapping the API's default sizing applies. The adapter forwards Boxplane operation/sandbox labels and sends the operation ID as `Idempotency-Key`. Start, stop, and delete first read the sandbox and use the exact `core.etag` value in `If-Match`; an API conflict is returned to the caller. A network interruption after a mutating request is reported as `core.ErrOutcomeUnknown` for reconciliation.

## Credentials

Supply `Config.AccessToken` as a fresh Docker-issued management access token. The Docker Sandboxes API does not accept the PAT itself. For unattended use, exchange Docker ID plus a Docker personal access token with the `sandbox:use` scope at `POST https://hub.docker.com/v2/auth/token` using JSON `{"identifier":"...","secret":"..."}`, then send the returned `access_token` as `Authorization: Bearer ...`. **Live-verified 2026-12-04**: the exchange works as documented and the returned token lives for 900 seconds, so refresh it per run. Token refresh and secret storage remain the caller's responsibility. Do not log or place the PAT/access token in sandbox environment variables.

## Live verification (M0 spike)

Verified against the production endpoint on 2026-12-04 with a real account — see [the spike record](../../docs/spike-docker-cloud.md) for the full evidence:

- PAT exchange, list, get, start (`If-Match` etag flow) and the `resources` create field behave as this adapter models them.
- Sandbox idle policy observed: auto-stop after 3600s idle, `stopMemoryOutcome: preserve`, `autoResume: true`.
- The sandbox also exposes an endpoint API (scoped `endpoint-credentials`, max TTL 300s; `POST /v1/processes` with `{"cmd":[...]}` and base64-chunk output) and port publication (`POST /v1/sandboxes/{sandbox}/ports` with `{"port":{"number":N}}` → public `https://{N}-{sbx-id}.sbx.sandboxes-cloud.docker.com` URL). These are outside this adapter's scope and are the intended path for the M3 terminal, files and preview work.

## Deliberately unsupported / not verified

- This adapter does not exchange PATs, perform interactive login, or refresh bearer tokens.
- Idempotency-Key replay after an interrupted create (LIF-03 reconciliation against a real account) is not yet measured.
- `TemplateImages` is an explicit integration mapping; resolving templates, building images, private registry credentials, and Docker's agent profile execution are not implemented.
- Port publication, endpoint credentials, process execution, file transfer, endpoint-scoped credentials, SSH, snapshots, volumes, secrets, network policies, MCP, and graceful force-delete are unsupported by this adapter. There is no generic passthrough for these API features.
- The Boxplane core runtime enum does not model Docker's `failed` or `degraded` states; the adapter preserves these values instead of collapsing them to running/stopped. Callers must handle those states explicitly.
- List inventory exposes the API's current sandbox records. The API's portable exact filters are documented, but this adapter currently does not offer server-side filter/order options.

## API references

- [Docker Sandboxes API v1 overview](https://docs.docker.com/reference/api/sandboxes/latest/)
- [CreateSandbox](https://docs.docker.com/reference/api/sandboxes/latest/operations/createSandbox/)
- [ListSandboxes](https://docs.docker.com/reference/api/sandboxes/latest/operations/listSandboxes/)
- [DeleteSandbox](https://docs.docker.com/reference/api/sandboxes/latest/operations/deleteSandbox/)
- [Docker authentication and authorization](https://docs.docker.com/ai/sandboxes-api/authentication/)
