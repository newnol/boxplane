#!/usr/bin/env bash
# Helper: run a command inside the Boxplane sandbox via the Docker Sandboxes endpoint API.
# Usage: boxplane_exec.sh '<shell command>'
# Requires: /tmp/boxplane_ep_cred (valid endpoint credential)
set -euo pipefail
EP=https://21417-001m8z67b4ng470cs3tjst9ayg1.sbx.sandboxes-cloud.docker.com
CRED=$(cat /tmp/boxplane_ep_cred)
CMD="$1"

resp=$(curl -s -m 30 -X POST "$EP/v1/processes" \
  -H "Authorization: Bearer $CRED" -H "Content-Type: application/json" \
  -d "$(python3 -c 'import json,sys; print(json.dumps({"cmd":["bash","-lc",sys.argv[1]]}))' "$CMD")")
pid=$(echo "$resp" | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d.get("uid") or d.get("process",{}).get("id") or d.get("id") or "")')
if [ -z "$pid" ]; then
  echo "ERROR creating process: $resp" >&2
  exit 1
fi
for _ in $(seq 1 60); do
  out=$(curl -s -m 15 "$EP/v1/processes/$pid" -H "Authorization: Bearer $CRED")
  state=$(echo "$out" | python3 -c 'import json,sys; d=json.load(sys.stdin); p=d.get("process",d); print(p.get("state",""))' 2>/dev/null || echo "")
  if [ "$state" = "exited" ] || [ "$state" = "stopped" ]; then
    code=$(echo "$out" | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d.get("exitCode",""))' 2>/dev/null || true)
    curl -s -m 15 "$EP/v1/processes/$pid/output" -H "Authorization: Bearer $CRED" \
      | python3 -c 'import json,sys,base64
d=json.load(sys.stdin)
for c in d.get("chunks",[]):
    sys.stdout.write(base64.b64decode(c.get("data","")).decode("utf-8","replace"))'
    echo "(exit=$code)" >&2
    exit 0
  fi
  sleep 0.5
done
echo "TIMEOUT waiting for process $pid; last: $out" >&2
exit 1
