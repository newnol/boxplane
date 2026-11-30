# Docker Sandboxes Cloud adapter

This adapter implements the Docker Sandboxes management API v1 lifecycle subset: create, list (including pagination), lookup by Boxplane operation label, get, start, stop, and delete. It speaks the documented REST API at `https://connect.docker.com/sandboxes`, appending `/v1/...` paths while preserving a configured base path.

Create accepts only a Boxplane template version that has an explicit `TemplateImages` mapping to an OCI `imageRef`. The adapter forwards Boxplane operation/sandbox labels and sends the operation ID as `Idempotency-Key`. Start, stop, and delete first read the sandbox and use the exact `core.etag` value in `If-Match`; an API conflict is returned to the caller. A network interruption after a mutating request is reported as `core.ErrOutcomeUnknown` for reconciliation.

## Credentials

Supply `Config.AccessToken` as a fresh Docker-issued management access token. The Docker Sandboxes API does not accept the PAT itself. For unattended use, exchange Docker ID plus a Docker personal access token with the `sandbox:use` scope at `POST https://hub.docker.com/v2/auth/token` using JSON `{"identifier":"...","secret":"..."}`, then send the returned `access_token` as `Authorization: Bearer ...`. Token refresh and secret storage remain the caller's responsibility. Do not log or place the PAT/access token in sandbox environment variables.

## Deliberately unsupported / not verified

- This adapter does not exchange PATs, perform interactive login, or refresh bearer tokens.
- No provider SDK integration or live paid cloud operation has been exercised. The request/response contract was checked against Docker's published API v1 docs and local `httptest` fixtures only.
- `TemplateImages` is an explicit integration mapping; resolving templates, building images, private registry credentials, and Docker's agent profile execution are not implemented.
- Process execution, file transfer, endpoint-scoped credentials, ports, SSH, snapshots, volumes, secrets, network policies, MCP, and graceful force-delete are unsupported. There is no generic passthrough for these API features.
- The Boxplane core runtime enum does not model Docker's `failed` or `degraded` states; the adapter preserves these values instead of collapsing them to running/stopped. Callers must handle those states explicitly.
- List inventory exposes the API's current sandbox records. The API's portable exact filters are documented, but this adapter currently does not offer server-side filter/order options.

## API references

- [Docker Sandboxes API v1 overview](https://docs.docker.com/reference/api/sandboxes/latest/)
- [CreateSandbox](https://docs.docker.com/reference/api/sandboxes/latest/operations/createSandbox/)
- [ListSandboxes](https://docs.docker.com/reference/api/sandboxes/latest/operations/listSandboxes/)
- [DeleteSandbox](https://docs.docker.com/reference/api/sandboxes/latest/operations/deleteSandbox/)
- [Docker authentication and authorization](https://docs.docker.com/ai/sandboxes-api/authentication/)
