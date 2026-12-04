#!/usr/bin/env bash
# Re-mint Docker Sandboxes access token + endpoint credential into /tmp.
set -euo pipefail
PAT=$(cat /tmp/docker_pat)
if [ ! -s /tmp/boxplane_access_token ] || [ ! -s /tmp/boxplane_access_token_exp ] || [ "$(date +%s)" -ge "$(cat /tmp/boxplane_access_token_exp)" ]; then
  RESP=$(curl -s -m 20 --request POST --url https://hub.docker.com/v2/auth/token \
    --header "Content-Type: application/json" \
    --data "{\"identifier\":\"taicorn\",\"secret\":\"$PAT\"}")
  umask 077
  echo "$RESP" | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])" > /tmp/boxplane_access_token
  echo $(( $(date +%s) + 800 )) > /tmp/boxplane_access_token_exp
fi
TOK=$(cat /tmp/boxplane_access_token)
RESP=$(curl -s -m 20 -X POST https://connect.docker.com/sandboxes/v1/sandboxes/sbx_001m8z67b4ng470cs3tjst9ayg1/endpoint-credentials \
  -H "Authorization: Bearer $TOK" -H "Content-Type: application/json" \
  -d '{"permissions":["sandboxesExec","sandboxesFilesRead","sandboxesFilesWrite"],"ttl":"300s"}')
umask 077
echo "$RESP" | python3 -c "import json,sys; print(json.load(sys.stdin)['token'])" > /tmp/boxplane_ep_cred
echo "credentials refreshed at $(date -u +%H:%M:%SZ)"
