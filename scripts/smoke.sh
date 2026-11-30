#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
tmp_dir="$(mktemp -d)"
server_pid=""

cleanup() {
  if [[ -n "${server_pid}" ]] && kill -0 "${server_pid}" 2>/dev/null; then
    kill -TERM "${server_pid}" 2>/dev/null || true
    wait "${server_pid}" 2>/dev/null || true
  fi
  rm -rf "${tmp_dir}"
}
trap cleanup EXIT INT TERM

port="${BOXPLANE_SMOKE_PORT:-18765}"
addr="127.0.0.1:${port}"
base_url="http://${addr}"
token='{"smoke-token":{"actorId":"operator1","role":"operator","projects":{"demo":"operator"},"connections":{"demo":["connection-demo"]}}}'

cd "${repo_root}"
go build -buildvcs=false -o "${tmp_dir}/boxplane" ./cmd/boxplane
printf '{"sandboxes":[]}' >"${tmp_dir}/fixture.json"

# A disposable state file keeps the smoke isolated from a developer's data.
BOXPLANE_ADDR="${addr}" \
BOXPLANE_CONNECTION_ID=connection-demo \
BOXPLANE_PROVIDER=fixture \
BOXPLANE_FIXTURE_PATH="${tmp_dir}/fixture.json" \
BOXPLANE_STATE_PATH="${tmp_dir}/state.json" \
BOXPLANE_TOKENS="${token}" \
  "${tmp_dir}/boxplane" >"${tmp_dir}/server.log" 2>&1 &
server_pid=$!

ready=0
for _ in $(seq 1 50); do
  if curl --silent --fail "${base_url}/healthz" >"${tmp_dir}/health.json"; then
    ready=1
    break
  fi
  if ! kill -0 "${server_pid}" 2>/dev/null; then
    cat "${tmp_dir}/server.log" >&2
    echo "Boxplane exited before becoming healthy" >&2
    exit 1
  fi
  sleep 0.1
done
if [[ "${ready}" != 1 ]]; then
  cat "${tmp_dir}/server.log" >&2
  echo "Boxplane did not become healthy in time" >&2
  exit 1
fi

if ! grep -q '"status"[[:space:]]*:[[:space:]]*"ok"' "${tmp_dir}/health.json"; then
  cat "${tmp_dir}/health.json" >&2
  echo "Unexpected health response" >&2
  exit 1
fi

unauthorized_status="$(curl --silent --output /dev/null --write-out '%{http_code}' "${base_url}/api/v1/projects")"
if [[ "${unauthorized_status}" != 401 ]]; then
  echo "Expected unauthenticated API request to return 401; got ${unauthorized_status}" >&2
  exit 1
fi

authorized_status="$(curl --silent --output "${tmp_dir}/projects.json" --write-out '%{http_code}' \
  --header 'Authorization: Bearer smoke-token' "${base_url}/api/v1/projects")"
if [[ "${authorized_status}" != 200 ]]; then
  cat "${tmp_dir}/server.log" >&2
  echo "Expected authenticated API request to return 200; got ${authorized_status}" >&2
  exit 1
fi
if ! grep -q 'demo' "${tmp_dir}/projects.json"; then
  cat "${tmp_dir}/projects.json" >&2
  echo "Expected the configured demo project in the API response" >&2
  exit 1
fi

create_status="$(curl --silent --output "${tmp_dir}/create.json" --write-out '%{http_code}' \
  --request POST \
  --header 'Authorization: Bearer smoke-token' \
  --header 'Content-Type: application/json' \
  --header 'Idempotency-Key: smoke-create' \
  --data '{"connectionId":"connection-demo","templateVersion":"v1"}' \
  "${base_url}/api/v1/projects/demo/sandboxes")"
if [[ "${create_status}" != 202 ]]; then
  cat "${tmp_dir}/create.json" >&2
  echo "Expected sandbox creation to return 202; got ${create_status}" >&2
  exit 1
fi
operation_id="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["operationId"])' "${tmp_dir}/create.json")"
operation_url="${base_url}/api/v1/operations/${operation_id}?projectId=demo"
created=0
for _ in $(seq 1 50); do
  if curl --silent --fail --header 'Authorization: Bearer smoke-token' \
      "${operation_url}" >"${tmp_dir}/operation.json"; then
    operation_state="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["state"])' "${tmp_dir}/operation.json")"
    if [[ "${operation_state}" == succeeded ]]; then
      created=1
      break
    elif [[ "${operation_state}" == failed ]]; then
      cat "${tmp_dir}/operation.json" >&2
      echo "Fixture sandbox creation failed" >&2
      exit 1
    fi
  fi
  sleep 0.1
done
if [[ "${created}" != 1 ]]; then
  cat "${tmp_dir}/operation.json" >&2 2>/dev/null || true
  echo "Fixture sandbox creation did not complete in time" >&2
  exit 1
fi

kill -TERM "${server_pid}"
if ! wait "${server_pid}"; then
  cat "${tmp_dir}/server.log" >&2
  echo "Boxplane did not shut down cleanly" >&2
  exit 1
fi
server_pid=""
echo "Boxplane smoke passed (fixture provider, health, auth, shutdown)"
