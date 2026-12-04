# Boxplane

Boxplane is an open-source control plane for sandbox providers. Operators can see inventory across connections. Project members can create sandboxes on granted connections and manage their own resources. Sandboxes discovered directly on a provider appear in the operator inventory as read-only.

## Try it locally

From the repository root, use Go 1.23 or later. This example runs two local fixture providers in one process. Each fixture persists lifecycle state in its own file and simulates a provider without starting containers.

```sh
mkdir -p .boxplane
export BOXPLANE_STATE_PATH=.boxplane/state.json
export BOXPLANE_CONNECTIONS='[
  {"id":"lab-a","type":"fixture","name":"Lab A","path":".boxplane/a.json","projects":["demo"]},
  {"id":"lab-b","type":"fixture","name":"Lab B","path":".boxplane/b.json","projects":["demo"]}
]'
export BOXPLANE_QUOTAS='{"demo":{"MaxConcurrent":2}}'
BOXPLANE_DEMO_TOKEN="$(openssl rand -hex 24)"
export BOXPLANE_TOKENS="{\"$BOXPLANE_DEMO_TOKEN\":{\"actorId\":\"local-admin\",\"role\":\"operator\",\"projects\":{\"demo\":\"operator\"},\"connections\":{\"demo\":[\"lab-a\",\"lab-b\"]}}}"
echo "$BOXPLANE_DEMO_TOKEN"
go run ./cmd/boxplane
```

Open **http://127.0.0.1:8080** and enter the printed token. Under **Create sandbox**, select Lab A and use template version `v1`. Repeat with Lab B. Refresh the inventory to see one managed resource on each connection. A third concurrent create in the demo project should hit its quota. Reuse the same configuration and state paths when restarting the server.

To try a member account, add a second token with a principal such as `{"actorId":"alice","role":"member","projects":{"demo":"member"},"connections":{"demo":["lab-a"]}}` to the token map. The server resolves identity, project membership and grants from that map.

## Manage connections at runtime (SaaS mode)

Operators can add, test and grant provider connections through the API and
dashboard while the server runs — no restart, no env-file editing:

| Route | Who | What |
| --- | --- | --- |
| `POST /api/v1/connections/test` | Operator | Build a transient provider and report step-by-step results (configuration, capabilities, inventory). An optional `token` verifies a credential without storing it. |
| `POST /api/v1/connections` | Operator | Persist a runtime connection (idempotent per ID + payload; 409 on a different payload). Secrets are referenced by `tokenEnv`, never stored. |
| `GET /api/v1/connections` | Operator | List every connection (server config and runtime) with its grants. |
| `DELETE /api/v1/connections/{id}` | Operator | Remove a runtime connection (refused while it manages sandboxes). |
| `PUT /api/v1/projects/{p}/connections/{id}` | Project operator | Grant a connection to a project (idempotent). |
| `DELETE /api/v1/projects/{p}/connections/{id}` | Project operator | Revoke the grant; members lose access immediately. |

Runtime connections persist in `connections.json` next to the state file (or
`BOXPLANE_CONNECTIONS_STATE_PATH`) and survive restarts with their grants.
Connections from `BOXPLANE_CONNECTIONS` remain available, are marked
`source: env` and cannot be removed through the API. The dashboard's
**Providers** page exposes the same flows: add, test, grant and revoke.

Example — add and grant a Docker Cloud connection for a team:

```sh
curl -X POST https://<host>/api/v1/connections \n  -H "Authorization: Bearer <operator-token>" -H "Content-Type: application/json"   -d '{"id":"docker-team","type":"dockercloud","tokenEnv":"DOCKER_SANDBOXES_ACCESS_TOKEN","templates":{"v1":"alpine:3.22"},"resources":{"v1":{"cpus":8,"memoryMib":"16384"}}}'
curl -X PUT https://<host>/api/v1/projects/team-a/connections/docker-team \n  -H "Authorization: Bearer <operator-token>"
```

Per-user bearer tokens still come from `BOXPLANE_TOKENS`; runtime users below
complement them.

## Manage users and tokens at runtime

Operators can invite members and operators through the API and dashboard
while the server runs, and issue or revoke their bearer tokens instantly:

| Route | Who | What |
| --- | --- | --- |
| `GET /api/v1/users` | Operator | List runtime users with roles and projects. |
| `POST /api/v1/users` | Operator | Create a user (`actorId`, `role`, `projects`, optional per-project `connections` grants). An `actorId` used by a `BOXPLANE_TOKENS` credential is refused. |
| `PUT /api/v1/users/{actorId}` | Operator | Replace role, projects and connection grants. |
| `DELETE /api/v1/users/{actorId}` | Operator | Delete a user; all their tokens stop resolving immediately. Self-deletion is refused. |
| `GET /api/v1/users/{actorId}/tokens` | Operator | Token metadata (never the credential). |
| `POST /api/v1/users/{actorId}/tokens` | Operator | Issue a token; the plaintext is returned exactly once. |
| `DELETE /api/v1/users/{actorId}/tokens/{tokenId}` | Operator | Revoke; the credential stops working immediately. |

Tokens are `bpx_…` random strings; **only their SHA-256 hash is stored** in
`users.json` (or `BOXPLANE_USERS_STATE_PATH`), so the file never contains a
usable credential. `BOXPLANE_TOKENS` keeps working for bootstrap operators and
takes precedence per request. The dashboard's **Users** page exposes the same
flows: add or edit a user, issue a token (shown once, with a copy button),
revoke tokens, delete a user.

Example — invite a member and hand them a token:

```sh
curl -X POST https://<host>/api/v1/users   -H "Authorization: Bearer <operator-token>" -H "Content-Type: application/json"   -d '{"actorId":"alice","role":"member","projects":{"team-a":"member"}}'
curl -X POST https://<host>/api/v1/users/alice/tokens   -H "Authorization: Bearer <operator-token>" -H "Content-Type: application/json"   -d '{"name":"laptop"}'
```

## MCP endpoint

The control plane also speaks **MCP** at `POST /mcp` (stateless Streamable
HTTP), so AI agents (Mistral Vibe, Claude, Cursor, any MCP client) can drive
sandboxes through the same API. Authentication is identical to the REST API:
each user connects with **their own Boxplane bearer token**, and the control
plane enforces their role, project membership, connection grants and quotas
per call.

| Tool | What it does |
| --- | --- |
| `list_projects` | Projects the credential can access, with the caller's role |
| `list_connections` | Connections granted to a project |
| `create_sandbox` | Create a sandbox on a granted connection (idempotent) |
| `get_sandbox` | Read sandbox state |
| `get_operation` | Track create/action operations to completion |
| `sandbox_action` | start / stop / resume / retry-setup a sandbox |
| `list_inventory` | Provider inventory (member-scoped; operators see all) |
| `get_sandbox_endpoint` | Connection details and provider-native identifiers |

Connect a client:

```bash
vibe mcp add boxplane --url https://<your-boxplane-host>/mcp \
  --transport streamable-http --header "Authorization=Bearer <user-token>"
```

Any MCP client works: endpoint `<host>/mcp`, header
`Authorization: Bearer <token>`. No `Mcp-Session-Id` handling is required.

## Connect a backend

Configure `BOXPLANE_CONNECTIONS` as a JSON array. Give each entry a stable `id`, a `type`, and an array of allowed `projects`. Names and template mappings are local to the installation. Keep connection IDs bound to the same provider accounts when reusing a state file. Secrets are read from the environment variable named by `tokenEnv`.

| Type | Additional fields | Behavior |
| --- | --- | --- |
| `fixture` | `path` | Development provider with a distinct JSON file per connection |
| `differently` | `url`, `tokenEnv`, optional `projectID` | Differently HTTP API for lifecycle and inventory. When set, the provider project ID must match the Boxplane project ID used for create. |
| `dockercloud` | `tokenEnv`, `templates`, optional `resources`, optional `url` | Docker Sandboxes management access token, explicit template-to-image mappings and optional per-template sizing (`{"cpus":8,"memoryMib":"16384"}`) |

Example Docker Cloud entry, using a token supplied by the operator:

```json
{"id":"docker-team","type":"dockercloud","projects":["demo"],"tokenEnv":"DOCKER_SANDBOXES_ACCESS_TOKEN","templates":{"v1":"alpine:3.22"},"resources":{"v1":{"cpus":8,"memoryMib":"16384"}}}
```

See the [Docker adapter notes](internal/dockercloud/README.md) for credential lifetime and API coverage. Integration tests use local HTTP servers. Live compatibility and cleanup on a real account are pending verification.

## Current scope

The API persists accepted operations before dispatch, reserves project concurrency on admission and tracks uncertain outcomes for reconciliation. The worker resumes queued work after restart. Inventory classifies ownership using recorded provider IDs on the selected connection. The control plane uses a single-process JSON store. Run one instance per state directory and keep the dashboard's `web/` directory available when launching the binary.

The design also covers interactive terminals, files, previews, custom setup scripts, scheduled starts, idle-stop, credit policy, notifications, relay and hosted SaaS. Those features remain in the [implementation plan](docs/implementation.md). The [acceptance matrix](docs/test-plan.md) lists planned coverage.

## Deploy

```bash
cp .env.example .env    # tokens, connections, quotas
docker compose up -d --build
```

The state file lives on the `boxplane-state` volume, so queued work survives
restarts. For Docker Sandbox Cloud (or any host with TLS in front), expose the
container port and register the MCP endpoint `https://<host>/mcp` with a
per-user bearer token.

### Host on Docker Sandbox Cloud

Boxplane can host itself on a Docker Sandboxes sandbox (any image with Docker
inside, e.g. `docker/sandbox-templates:shell-docker`):

1. Create the sandbox, then `docker compose up -d --build` inside it through
   the sandbox endpoint API (`POST {endpoint}/v1/processes` with
   `{"cmd":[...]}`, credentials from
   `POST /v1/sandboxes/{sandbox}/endpoint-credentials`, max TTL 300s).
2. Publish the port once: `POST /v1/sandboxes/{sandbox}/ports` with
   `{"port":{"number":8080}}` returns the public URL
   `https://8080-{sandbox-id}.sbx.sandboxes-cloud.docker.com`.
3. Sandboxes auto-stop after ~1h idle (`autoResume` is available); start the
   sandbox again to bring the deployment back.

A live run of this setup — including the PAT exchange, lifecycle calls,
sizing and the endpoint/exec API — is recorded in
[the Docker Cloud spike](docs/spike-docker-cloud.md).

## Verify

```sh
go test -race ./...
go vet ./...
node --check web/app.js
./scripts/smoke.sh
```

The smoke test starts a temporary server, authenticates an operator, creates a fixture sandbox, checks the operation result and verifies shutdown. It requires Bash, curl and Python 3. Contributors can find branch, review and release rules in [AGENTS.md](AGENTS.md).
