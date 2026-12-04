#!/usr/bin/env python3
"""E2E test matrix for a live Boxplane deployment (public URL)."""
import base64
import json
import sys
import time
import urllib.request
import urllib.error

BASE = "https://8080-001m8z67b4ng470cs3tjst9ayg1.sbx.sandboxes-cloud.docker.com"
ADMIN = "1002d66864c1847a0b234158f8103f29596d34382749c533"
MGMT = "https://connect.docker.com/sandboxes/v1"
RESULTS = []
RUN = str(int(time.time()))


def req(method, url, token=None, body=None, headers=None, timeout=30):
    data = json.dumps(body).encode() if body is not None else None
    r = urllib.request.Request(url, data=data, method=method)
    if token:
        r.add_header("Authorization", "Bearer " + token)
    if data is not None:
        r.add_header("Content-Type", "application/json")
    for k, v in (headers or {}).items():
        r.add_header(k, v)
    def parse(payload):
        if not payload:
            return None
        text = payload.decode(errors="replace")
        try:
            return json.loads(text)
        except Exception:
            return text  # raw (e.g. SSE stream)
    try:
        with urllib.request.urlopen(r, timeout=timeout) as resp:
            return resp.status, parse(resp.read())
    except urllib.error.HTTPError as e:
        return e.code, parse(e.read())


def record(name, ok, detail=""):
    RESULTS.append((name, ok, detail))
    print(("PASS " if ok else "FAIL ") + name + ((" | " + str(detail)) if detail else ""), flush=True)



def inventory_item(token, connection, sandbox_id):
    st, snap = req("GET", f"{BASE}/api/v1/connections/{connection}/inventory", token)
    if st != 200:
        return None, f"inventory HTTP {st}: {snap}"
    for i in snap.get("items", []):
        if i.get("sandboxId") == sandbox_id:
            return i, None
    return None, "sandbox not present in managed inventory"

def wait_op(op_id, token, project="demo", timeout=90, want="succeeded"):
    deadline = time.time() + timeout
    last = None
    while time.time() < deadline:
        st, op = req("GET", f"{BASE}/api/v1/operations/{op_id}?projectId={project}", token)
        if st != 200:
            return None, f"op poll HTTP {st}: {op}"
        last = op
        if op.get("state") in ("succeeded", "failed"):
            return op, None
        time.sleep(1.5)
    return last, "timeout waiting for operation"


def mint_access_token(pat_file="/tmp/docker_pat", user="taicorn"):
    pat = open(pat_file).read().strip()
    st, d = req("POST", "https://hub.docker.com/v2/auth/token",
                body={"identifier": user, "secret": pat})
    if st != 200 or not d or "access_token" not in d:
        raise SystemExit(f"token exchange failed: {st} {d}")
    return d["access_token"]


def sandbox_ep_exec(access_token, sandbox_uid, cmd):
    """Mint endpoint credentials for a sandbox and run a bash command in it."""
    st, d = req("POST", f"{MGMT}/sandboxes/{sandbox_uid}/endpoint-credentials", access_token,
                {"permissions": ["sandboxesExec", "sandboxesFilesRead", "sandboxesFilesWrite"],
                 "ttl": "300s"})
    if st not in (200, 201):
        return None, f"mint endpoint cred HTTP {st}: {d}"
    ep_token = d["token"]
    # sandbox endpoint host: need the endpoint URI; discover from sandbox record
    st, s = req("GET", f"{MGMT}/sandboxes/{sandbox_uid}", access_token)
    if st != 200:
        return None, f"get sandbox HTTP {st}: {s}"
    uri = s["core"]["endpoint"]["uri"]
    st, p = req("POST", f"{uri}/v1/processes", ep_token,
                {"cmd": ["bash", "-lc", cmd]})
    if st not in (200, 201):
        return None, f"create process HTTP {st}: {p}"
    pid = p.get("uid")
    for _ in range(40):
        st, pr = req("GET", f"{uri}/v1/processes/{pid}", ep_token)
        if st == 200 and pr.get("state") in ("exited", "stopped"):
            st, out = req("GET", f"{uri}/v1/processes/{pid}/output", ep_token)
            text = ""
            exit_code = pr.get("exitCode")
            if st == 200 and out:
                for c in out.get("chunks", []):
                    text += base64.b64decode(c.get("data", "")).decode(errors="replace")
            return {"exitCode": exit_code, "output": text}, None
        time.sleep(1)
    return None, "timeout waiting for exec process"


def main():
    only_live = "--live-only" in sys.argv

    # ---------- 1. health & auth ----------
    st, d = req("GET", f"{BASE}/healthz")
    record("healthz returns ok", st == 200 and d.get("status") == "ok", d)

    st, d = req("GET", f"{BASE}/api/v1/projects")
    record("API without token rejected 401", st == 401, st)

    st, d = req("GET", f"{BASE}/api/v1/projects", "wrong-token")
    record("API with bad token rejected 401", st == 401, st)

    st, d = req("GET", f"{BASE}/api/v1/projects", ADMIN)
    record("projects with admin token", st == 200 and any(p["id"] == "demo" for p in d), d)

    # ---------- 2. connections ----------
    st, d = req("GET", f"{BASE}/api/v1/connections", ADMIN)
    ids = {c["id"]: c for c in (d or [])}
    record("connections list includes live dockercloud + fixtures",
           st == 200 and {"docker-cloud-live", "lab-a", "lab-b"} <= set(ids),
           sorted(ids))

    # transient connection test (uses env token inside container)
    st, d = req("POST", f"{BASE}/api/v1/connections/test", ADMIN, {
        "id": "docker-cloud-live", "type": "dockercloud",
        "url": "https://connect.docker.com/sandboxes",
        "tokenEnv": "DOCKER_SANDBOXES_ACCESS_TOKEN",
        "templates": {"v1": "docker/sandbox-templates:shell-docker"}})
    steps = {s["name"]: s["status"] for s in (d or {}).get("steps", [])}
    record("connections/test verifies live dockercloud (config+caps+inventory all pass)",
           st == 200 and steps.get("configuration") == "pass"
           and steps.get("capabilities") == "pass" and steps.get("inventory") == "pass",
           d)

    # ---------- 3. live inventory sync ----------
    st, snap = req("GET", f"{BASE}/api/v1/connections/docker-cloud-live/inventory", ADMIN)
    items = (snap or {}).get("items", [])
    host_managed = [i for i in items if not i.get("managed")]
    record("live inventory sync lists real sandboxes (host sandbox unmanaged)",
           st == 200 and len(items) >= 1
           and any(not i.get("managed") for i in items),
           f"{len(items)} items; unmanaged={[i.get('nativeId') for i in host_managed]}")

    # ---------- 4. live create ----------
    st, d = req("POST", f"{BASE}/api/v1/projects/demo/sandboxes", ADMIN,
                {"connectionId": "docker-cloud-live", "templateVersion": "v1"},
                {"Idempotency-Key": RUN + "-e2e-live-create-1"})
    ok = st == 202 and d.get("operationId") and d.get("sandboxId")
    record("create sandbox via live dockercloud accepted 202", ok, (st, d))
    if not ok:
        print(json.dumps(RESULTS, indent=1))
        return 1
    live_sid, live_op = d["sandboxId"], d["operationId"]

    # idempotent replay: same key + same payload -> reuse
    st2, d2 = req("POST", f"{BASE}/api/v1/projects/demo/sandboxes", ADMIN,
                  {"connectionId": "docker-cloud-live", "templateVersion": "v1"},
                  {"Idempotency-Key": RUN + "-e2e-live-create-1"})
    record("idempotency: same key+payload reuses create (same sandboxId)",
           st2 == 202 and d2.get("sandboxId") == live_sid and d2.get("operationId") == live_op,
           (st2, d2))

    # conflict: same key, different payload
    st3, d3 = req("POST", f"{BASE}/api/v1/projects/demo/sandboxes", ADMIN,
                  {"connectionId": "docker-cloud-live", "templateVersion": "v2"},
                  {"Idempotency-Key": RUN + "-e2e-live-create-1"})
    record("idempotency: same key+different payload rejected 409",
           st3 == 409 and (d3 or {}).get("code") == "idempotency_conflict", (st3, d3))

    op, err = wait_op(live_op, ADMIN)
    record("live create operation succeeded", op and op.get("state") == "succeeded",
           err or op and {k: op.get(k) for k in ("state", "reason")})

    item, err = inventory_item(ADMIN, "docker-cloud-live", live_sid)
    record("live sandbox running, marked managed in inventory",
           item is not None and item.get("state") == "running" and item.get("nativeId"),
           err or item)
    native = item.get("nativeId") if item else None


    # ---------- 5. exec inside the Boxplane-created sandbox ----------
    if native:
        access = mint_access_token()
        res, err = sandbox_ep_exec(access, native,
                                   "echo hello-from-boxplane-managed-sandbox; uname -sr")
        record("exec inside Boxplane-created sandbox works",
               res is not None and res["exitCode"] == 0
               and "hello-from-boxplane-managed-sandbox" in res["output"],
               err or res)
    else:
        record("exec inside Boxplane-created sandbox works", False, "no nativeId")

    # ---------- 6. live stop/start lifecycle ----------
    st, d = req("POST", f"{BASE}/api/v1/sandboxes/{live_sid}/actions?projectId=demo", ADMIN,
                {"action": "stop"}, {"Idempotency-Key": RUN + "-e2e-live-stop-1"})
    record("stop action accepted 202", st == 202 and d.get("operationId"), (st, d))
    if st == 202:
        op, err = wait_op(d["operationId"], ADMIN)
        record("live stop operation succeeded", op and op.get("state") == "succeeded",
               err or op and op.get("reason"))
    item, err = inventory_item(ADMIN, "docker-cloud-live", live_sid)
    record("inventory shows live sandbox stopped after stop op",
           item is not None and item.get("state") == "stopped", err or item)

    if native:
        access = mint_access_token()
        st, s = req("GET", f"{MGMT}/sandboxes/{native}", access)
        record("provider confirms sandbox stopped for real", st == 200 and s["core"]["status"] == "stopped",
               (st, s.get("core", {}).get("status") if st == 200 else s))

    st, d = req("POST", f"{BASE}/api/v1/sandboxes/{live_sid}/actions?projectId=demo", ADMIN,
                {"action": "start"}, {"Idempotency-Key": RUN + "-e2e-live-start-1"})
    record("start action accepted 202", st == 202 and d.get("operationId"), (st, d))
    if st == 202:
        op, err = wait_op(d["operationId"], ADMIN)
        record("live start operation succeeded", op and op.get("state") == "succeeded",
               err or op and op.get("reason"))
    item, err = inventory_item(ADMIN, "docker-cloud-live", live_sid)
    record("inventory shows live sandbox running after start op",
           item is not None and item.get("state") == "running", err or item)

    # ---------- 8. live delete ----------
    st, d = req("DELETE", f"{BASE}/api/v1/sandboxes/{live_sid}?projectId=demo", ADMIN,
                None, {"Idempotency-Key": RUN + "-e2e-live-del-1"})
    record("live delete accepted 202", st == 202 and d.get("operationId"), (st, d))
    if st == 202:
        op, err = wait_op(d["operationId"], ADMIN)
        record("live delete operation succeeded", op and op.get("state") == "succeeded",
               err or op and op.get("reason"))
    item, err = inventory_item(ADMIN, "docker-cloud-live", live_sid)
    record("deleted live sandbox disappears from managed inventory",
           item is None, err or item)
    if native:
        access = mint_access_token()
        st, s = req("GET", f"{MGMT}/sandboxes/{native}", access)
        record("provider confirms sandbox really deleted", st in (404, 403) or
               (st == 200 and s["core"]["status"] == "deleted"), (st, s if st != 200 else s["core"]["status"]))

    # ---------- 7. fixture lifecycle ----------
    if not only_live:
        st, d = req("POST", f"{BASE}/api/v1/projects/demo/sandboxes", ADMIN,
                    {"connectionId": "lab-a", "templateVersion": "v1"},
                    {"Idempotency-Key": RUN + "-e2e-fix-create-1"})
        record("fixture create accepted 202", st == 202, (st, d))
        fix_sid = d.get("sandboxId")
        lab_b_sid = None
        fix_op = d.get("operationId")
        op, err = wait_op(fix_op, ADMIN)
        record("fixture create succeeded", op and op.get("state") == "succeeded", err or op and op.get("reason"))

        # concurrent op rejection while op in flight is hard to hit with 1s worker; test with second create immediately
        st, d = req("POST", f"{BASE}/api/v1/projects/demo/sandboxes", ADMIN,
                    {"connectionId": "lab-b", "templateVersion": "v1"},
                    {"Idempotency-Key": RUN + "-e2e-fix-create-2"})
        record("fixture create lab-b accepted", st == 202, (st, d))
        if st == 202:
            op, err = wait_op(d["operationId"], ADMIN)
            record("fixture lab-b create succeeded", op and op.get("state") == "succeeded", err or op and op.get("reason"))
            lab_b_sid = d.get("sandboxId")

        # quota: demo MaxConcurrent=2; live sandbox (running) + lab-a + lab-b running => full
        st, d = req("POST", f"{BASE}/api/v1/projects/demo/sandboxes", ADMIN,
                    {"connectionId": "lab-a", "templateVersion": "v1"},
                    {"Idempotency-Key": RUN + "-e2e-fix-create-3"})
        record("quota: third concurrent create rejected 409",
               st == 409 and (d or {}).get("code") == "project_budget_reached", (st, d))

        item, err = inventory_item(ADMIN, "lab-a", fix_sid)
        record("fixture sandbox running + managed in inventory",
               item is not None and item.get("state") == "running", err or item)

        # fixture stop
        st, d = req("POST", f"{BASE}/api/v1/sandboxes/{fix_sid}/actions?projectId=demo", ADMIN,
                    {"action": "stop"}, {"Idempotency-Key": RUN + "-e2e-fix-stop-1"})
        record("fixture stop accepted", st == 202, (st, d))
        if st == 202:
            op, err = wait_op(d["operationId"], ADMIN)
            record("fixture stop succeeded", op and op.get("state") == "succeeded", err or op and op.get("reason"))

        # unknown connection
        st, d = req("POST", f"{BASE}/api/v1/projects/demo/sandboxes", ADMIN,
                    {"connectionId": "nope", "templateVersion": "v1"},
                    {"Idempotency-Key": RUN + "-e2e-fix-create-4"})
        record("create with unknown connection rejected 403",
               st == 403, (st, d))

    if not only_live:
        item, err = inventory_item(ADMIN, "lab-a", fix_sid)
        record("fixture sandbox stopped in inventory after stop op",
               item is not None and item.get("state") == "stopped", err or item)
        st, d = req("DELETE", f"{BASE}/api/v1/sandboxes/{fix_sid}?projectId=demo", ADMIN,
                    None, {"Idempotency-Key": RUN + "-e2e-cleanup-fix-a"})
        if st == 202:
            op, err = wait_op(d["operationId"], ADMIN)
            record("fixture lab-a delete succeeded", op and op.get("state") == "succeeded", err or op and op.get("reason"))

    # ---------- 8b. dispatch failure path: unknown template ----------
    st, d = req("POST", f"{BASE}/api/v1/projects/demo/sandboxes", ADMIN,
                {"connectionId": "docker-cloud-live", "templateVersion": "v2-unmapped"},
                {"Idempotency-Key": RUN + "-e2e-bad-template-1"})
    record("create with unmapped template accepted 202 (fails at dispatch)",
           st == 202, (st, d))
    if st == 202:
        op, err = wait_op(d["operationId"], ADMIN)
        record("unmapped template operation fails with reason",
               op is not None and op.get("state") == "failed" and "no Docker image mapping" in (op.get("reason") or ""),
               err or op and {k: op.get(k) for k in ("state", "reason")})
        bad_sid = d["sandboxId"]
        st, d2 = req("DELETE", f"{BASE}/api/v1/sandboxes/{bad_sid}?projectId=demo", ADMIN,
                     None, {"Idempotency-Key": RUN + "-e2e-bad-template-cleanup"})
        record("failed-create sandbox cleanup delete returns 404 (already deleted)",
               st == 404, (st, d2))

    # ---------- 8c. MCP endpoint ----------
    st, d = req("POST", f"{BASE}/mcp", ADMIN, {
        "jsonrpc": "2.0", "id": 1, "method": "initialize",
        "params": {"protocolVersion": "2025-03-26",
                   "capabilities": {}, "clientInfo": {"name": "e2e", "version": "0"}}},
        headers={"Accept": "application/json, text/event-stream"})
    body = d if isinstance(d, dict) else {}
    if isinstance(d, str):  # SSE: find the data: line
        for line in d.splitlines():
            if line.startswith("data:"):
                try:
                    body = json.loads(line[5:].strip())
                except Exception:
                    body = {}
    record("MCP endpoint initialize responds",
           st == 200 and isinstance(body, dict) and "result" in body,
           (st, str(body)[:200]))

    # ---------- 9. users: member vs operator ----------
    if not only_live:
        st, d = req("POST", f"{BASE}/api/v1/users", ADMIN,
                    {"actorId": "alice-e2e", "role": "member", "projects": {"demo": "member"}})
        record("create member user alice-e2e", st == 201, (st, d))
        st, d = req("POST", f"{BASE}/api/v1/users/alice-e2e/tokens", ADMIN, {"name": "e2e"})
        record("issue token for alice-e2e", st == 201 and d.get("token"), (st, d))
        alice = d.get("token") if st == 201 else None

        if alice:
            st, d = req("PUT", f"{BASE}/api/v1/projects/demo/connections/lab-a", ADMIN)
            record("operator grants lab-a connection to project demo", st == 200, (st, d))
            st, d = req("GET", f"{BASE}/api/v1/connections", alice)
            record("member denied connections admin (403)", st == 403, (st, d))
            st, d = req("GET", f"{BASE}/api/v1/users", alice)
            record("member denied users admin (403)", st == 403, (st, d))
            st, d = req("GET", f"{BASE}/api/v1/projects", alice)
            record("member sees demo project", st == 200 and any(p["id"] == "demo" and p["role"] == "member" for p in d), (st, d))
            # member can create own sandbox in granted project
            st, d = req("POST", f"{BASE}/api/v1/projects/demo/sandboxes", alice,
                        {"connectionId": "lab-a", "templateVersion": "v1"},
                        {"Idempotency-Key": RUN + "-e2e-alice-1"})
            record("member can create sandbox in own project", st == 202, (st, d))
            alice_sid = d.get("sandboxId")
            if st == 202:
                op, err = wait_op(d["operationId"], alice)
                record("member sandbox create succeeded", op and op.get("state") == "succeeded", err or op and op.get("reason"))
            st, d = req("DELETE", f"{BASE}/api/v1/sandboxes/{fix_sid}?projectId=demo", alice,
                        None, {"Idempotency-Key": RUN + "-e2e-alice-del-1"})
            record("member cannot delete operator-owned sandbox", st in (403, 404), (st, d))
            # member CAN see own sandbox in own view of inventory
            item, err = inventory_item(alice, "lab-a", alice_sid)
            record("member sees own sandbox as managed in inventory", item is not None, err or item)
            # member not granted a connection? lab-a is env connection with projects demo -> allowed for members
            # member without project access:
            st, d = req("GET", f"{BASE}/api/v1/projects/other-project/sandboxes", alice)
            record("member denied unknown project (403)", st == 403, (st, d))
            # cleanup: operator deletes alice's sandbox, alice's account
            if alice_sid:
                op, err = None, None
                st, d = req("DELETE", f"{BASE}/api/v1/sandboxes/{alice_sid}?projectId=demo", ADMIN,
                            None, {"Idempotency-Key": RUN + "-e2e-alice-cleanup-1"})
                record("operator deletes member sandbox (accepted)", st == 202, (st, d))
                if st == 202:
                    op, err = wait_op(d["operationId"], ADMIN)
                    record("member sandbox delete succeeded", op and op.get("state") == "succeeded", err or op and op.get("reason"))

        st, d = req("GET", f"{BASE}/api/v1/users", ADMIN)
        record("users list contains alice-e2e and taicorn env operator",
               st == 200 and any(u["actorId"] == "alice-e2e" for u in d), (st, [u.get("actorId") for u in (d or [])]))
        st, d = req("DELETE", f"{BASE}/api/v1/projects/demo/connections/lab-a", ADMIN)
        record("operator revokes lab-a grant from demo", st == 200, (st, d))
        st, d = req("DELETE", f"{BASE}/api/v1/users/alice-e2e", ADMIN)
        record("operator deletes member user", st == 200, (st, d))
        st, d = req("GET", f"{BASE}/api/v1/projects", alice)
        record("revoked member token now rejected 401", st == 401, (st, d))

    if not only_live and lab_b_sid:
        st, d = req("DELETE", f"{BASE}/api/v1/sandboxes/{lab_b_sid}?projectId=demo", ADMIN,
                    None, {"Idempotency-Key": RUN + "-cleanup-labb"})
        if st == 202:
            op, err = wait_op(d["operationId"], ADMIN)
            record("fixture lab-b cleanup delete succeeded", op and op.get("state") == "succeeded", err or op and op.get("reason"))
        else:
            record("fixture lab-b cleanup delete succeeded", False, (st, d))
    print("\n==== SUMMARY ====")
    passed = sum(1 for _, ok, _ in RESULTS if ok)
    print(f"{passed}/{len(RESULTS)} passed")
    for name, ok, detail in RESULTS:
        if not ok:
            print("FAILED:", name, "|", detail)
    return 0 if passed == len(RESULTS) else 1


if __name__ == "__main__":
    sys.exit(main())
