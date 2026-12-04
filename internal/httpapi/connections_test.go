package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/newnol/boxplane/internal/connections"
	"github.com/newnol/boxplane/internal/core"
	"github.com/newnol/boxplane/internal/providers"
)

func fixtureFactory(rec connections.Record, token string, getenv func(string) string) (core.Provider, []string, error) {
	if rec.Type != "fixture" || rec.Path == "" {
		return nil, nil, connections.ErrInvalidSpec
	}
	p, err := providers.NewFileFixture(rec.Path)
	if err != nil {
		return nil, nil, err
	}
	return p, []string{"create", "lookup", "delete", "start", "stop", "resume"}, nil
}

// testServerWithStore wires a real runtime connection store through the API.
func testServerWithStore(t *testing.T) http.Handler {
	t.Helper()
	dir := t.TempDir()
	store, err := connections.Open(filepath.Join(dir, "connections.json"), os.Getenv, fixtureFactory)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterEnv(connections.Record{ID: "lab-a", Type: "fixture", Path: filepath.Join(dir, "lab-a.json")}); err != nil {
		t.Fatal(err)
	}
	svc, err := core.NewService(core.Config{StorePath: filepath.Join(dir, "state.json")}, store)
	if err != nil {
		t.Fatal(err)
	}
	tokens := TokenStore{
		"operator-token": {ActorID: "operator", Role: "operator", Projects: map[string]string{"p1": "operator"}},
		"member-token":   {ActorID: "member", Projects: map[string]string{"p2": "member"}},
	}
	srv := New(svc, tokens, nil)
	srv.SetConnectionStore(store)
	return srv.Handler()
}

func slash(path string) string { return filepath.ToSlash(path) }

func doJSON(t *testing.T, h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestOperatorManagesRuntimeConnections(t *testing.T) {
	h := testServerWithStore(t)
	// Members cannot manage connections.
	if w := doJSON(t, h, "GET", "/api/v1/connections", "member-token", ""); w.Code != 403 {
		t.Fatalf("member list: %d %s", w.Code, w.Body.String())
	}
	// Add a runtime connection.
	body := `{"id":"team-fixture","type":"fixture","name":"Team fixture","path":"` + slash(filepath.Join(t.TempDir(), "f.json")) + `"}`
	w := doJSON(t, h, "POST", "/api/v1/connections", "operator-token", body)
	if w.Code != 201 {
		t.Fatalf("add: %d %s", w.Code, w.Body.String())
	}
	var added ConnectionInfo
	if err := json.Unmarshal(w.Body.Bytes(), &added); err != nil {
		t.Fatal(err)
	}
	if added.ID != "team-fixture" || added.Source != "api" || added.Status != "configured" {
		t.Fatalf("added=%+v", added)
	}
	// Same payload is idempotent; a different payload conflicts.
	if w := doJSON(t, h, "POST", "/api/v1/connections", "operator-token", body); w.Code != 200 {
		t.Fatalf("idempotent add: %d %s", w.Code, w.Body.String())
	}
	conflict := `{"id":"team-fixture","type":"fixture","path":"/tmp/other.json"}`
	if w := doJSON(t, h, "POST", "/api/v1/connections", "operator-token", conflict); w.Code != 409 {
		t.Fatalf("conflict: %d %s", w.Code, w.Body.String())
	}
	// Secrets are never accepted inline.
	if w := doJSON(t, h, "POST", "/api/v1/connections", "operator-token", `{"id":"x","type":"fixture","path":"/tmp/x.json","token":"secret"}`); w.Code != 400 {
		t.Fatalf("inline token: %d %s", w.Code, w.Body.String())
	}
	// Listing merges env and runtime connections.
	w = doJSON(t, h, "GET", "/api/v1/connections", "operator-token", "")
	if w.Code != 200 {
		t.Fatalf("list: %d", w.Code)
	}
	var list []ConnectionInfo
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, c := range list {
		ids[c.ID] = c.Source
	}
	if ids["lab-a"] != "env" || ids["team-fixture"] != "api" {
		t.Fatalf("list=%v", ids)
	}
	// Env-managed connections cannot be removed; runtime ones can.
	if w := doJSON(t, h, "DELETE", "/api/v1/connections/lab-a", "operator-token", ""); w.Code != 403 {
		t.Fatalf("env remove: %d %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, h, "DELETE", "/api/v1/connections/team-fixture", "operator-token", ""); w.Code != 200 {
		t.Fatalf("remove: %d %s", w.Code, w.Body.String())
	}
}

func TestGrantAuthorizesMemberAndRevokeBlocksMutation(t *testing.T) {
	h := testServerWithStore(t)
	fixturePath := filepath.Join(t.TempDir(), "f.json")
	body := `{"id":"team","type":"fixture","path":"` + slash(fixturePath) + `"}`
	if w := doJSON(t, h, "POST", "/api/v1/connections", "operator-token", body); w.Code != 201 {
		t.Fatalf("add: %d %s", w.Code, w.Body.String())
	}
	// A member without a static grant is denied before the runtime grant.
	req := httptest.NewRequest("POST", "/api/v1/projects/p2/sandboxes", strings.NewReader(`{"connectionId":"team","templateVersion":"v1"}`))
	req.Header.Set("Authorization", "Bearer member-token")
	req.Header.Set("Idempotency-Key", "pre-grant")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("pre-grant create: %d %s", w.Code, w.Body.String())
	}
	// Grant is idempotent and visible.
	if w := doJSON(t, h, "PUT", "/api/v1/projects/p2/connections/team", "operator-token", ""); w.Code != 200 {
		t.Fatalf("grant: %d %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, h, "PUT", "/api/v1/projects/p2/connections/team", "operator-token", ""); w.Code != 200 {
		t.Fatalf("grant replay: %d", w.Code)
	}
	w = doJSON(t, h, "GET", "/api/v1/projects/p2/connections", "member-token", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"team"`) {
		t.Fatalf("project connections: %d %s", w.Code, w.Body.String())
	}
	// The member can now create through the runtime connection.
	r2 := httptest.NewRequest("POST", "/api/v1/projects/p2/sandboxes", strings.NewReader(`{"connectionId":"team","templateVersion":"v1"}`))
	r2.Header.Set("Authorization", "Bearer member-token")
	r2.Header.Set("Idempotency-Key", "post-grant")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r2)
	if w.Code != 202 {
		t.Fatalf("post-grant create: %d %s", w.Code, w.Body.String())
	}
	// Grants cannot be managed by members, and connection removal is blocked
	// while a sandbox still uses the connection.
	if w := doJSON(t, h, "DELETE", "/api/v1/projects/p2/connections/team", "member-token", ""); w.Code != 403 {
		t.Fatalf("member revoke: %d", w.Code)
	}
	if w := doJSON(t, h, "DELETE", "/api/v1/connections/team", "operator-token", ""); w.Code != 409 {
		t.Fatalf("remove in use: %d %s", w.Code, w.Body.String())
	}
	// Revoke blocks new mutations.
	if w := doJSON(t, h, "DELETE", "/api/v1/projects/p2/connections/team", "operator-token", ""); w.Code != 200 {
		t.Fatalf("revoke: %d %s", w.Code, w.Body.String())
	}
	r3 := httptest.NewRequest("POST", "/api/v1/projects/p2/sandboxes", strings.NewReader(`{"connectionId":"team","templateVersion":"v1"}`))
	r3.Header.Set("Authorization", "Bearer member-token")
	r3.Header.Set("Idempotency-Key", "post-revoke")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r3)
	if w.Code != 403 {
		t.Fatalf("post-revoke create: %d %s", w.Code, w.Body.String())
	}
}

func TestConnectionTestReportsStepsAndNeverEchoesToken(t *testing.T) {
	h := testServerWithStore(t)
	body := `{"type":"fixture","path":"` + slash(filepath.Join(t.TempDir(), "f.json")) + `","token":"supersecret"}`
	w := doJSON(t, h, "POST", "/api/v1/connections/test", "operator-token", body)
	if w.Code != 200 {
		t.Fatalf("test: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "supersecret") {
		t.Fatalf("test echoed the secret: %s", w.Body.String())
	}
	var res connections.TestResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Steps) != 3 || res.Steps[0].Status != "pass" || res.Steps[2].Status != "pass" {
		t.Fatalf("steps=%+v", res.Steps)
	}
	// An invalid configuration reports a failed configuration step.
	w = doJSON(t, h, "POST", "/api/v1/connections/test", "operator-token", `{"type":"bogus"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"fail"`) {
		t.Fatalf("invalid test: %d %s", w.Code, w.Body.String())
	}
}

// TestMemberSeesOwnSandboxWithStoreGrant is a regression test: the member
// inventory filter must honor a runtime project grant, like creation does.
// Before the fix, a member could create a sandbox on a store-granted
// connection, but GET inventory filtered it out because only the principal's
// own connection mapping was considered.
func TestMemberSeesOwnSandboxWithStoreGrant(t *testing.T) {
	dir := t.TempDir()
	store, err := connections.Open(filepath.Join(dir, "connections.json"), os.Getenv, fixtureFactory)
	if err != nil {
		t.Fatal(err)
	}
	fixturePath := filepath.Join(dir, "lab-a.json")
	if _, err := store.Add(connections.Record{ID: "lab-a", Type: "fixture", Path: fixturePath, Projects: []string{"p1"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.Grant("p1", "lab-a"); err != nil {
		t.Fatal(err)
	}
	svc, err := core.NewService(core.Config{StorePath: filepath.Join(dir, "state.json")}, store)
	if err != nil {
		t.Fatal(err)
	}
	// The member has no principal-level connections mapping at all.
	tokens := TokenStore{
		"member-token": {ActorID: "alice", Projects: map[string]string{"p1": "member"}},
	}
	srv := New(svc, tokens, nil)
	srv.SetConnectionStore(store)
	h := srv.Handler()

	// Create the sandbox as the member through the granted connection.
	w := doJSON(t, h, "POST", "/api/v1/projects/p1/sandboxes", "member-token",
		`{"connectionId":"lab-a","templateVersion":"v1","idempotencyKey":"m1"}`)
	if w.Code != 202 {
		t.Fatalf("member create on granted connection: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		OperationID string `json:"operationId"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	op, err := svc.Dispatch(context.Background(), created.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if op.State != core.OperationSucceeded {
		t.Fatalf("create did not succeed: %+v", op)
	}

	// The member's inventory view must show the sandbox it owns.
	w = doJSON(t, h, "GET", "/api/v1/connections/lab-a/inventory", "member-token", "")
	if w.Code != 200 {
		t.Fatalf("member inventory: %d %s", w.Code, w.Body.String())
	}
	var snap core.InventorySnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Items) != 1 || snap.Items[0].SandboxID != op.SandboxID {
		t.Fatalf("member does not see own sandbox in inventory: %+v", snap.Items)
	}
}

func TestOperatorUpdatesRuntimeConnection(t *testing.T) {
	h := testServerWithStore(t)
	add := `{"id":"team-fixture","type":"fixture","name":"Team fixture","path":"` + slash(filepath.Join(t.TempDir(), "f.json")) + `"}`
	if w := doJSON(t, h, "POST", "/api/v1/connections", "operator-token", add); w.Code != 201 {
		t.Fatalf("add: %d %s", w.Code, w.Body.String())
	}
	// Grant it to the member's project, then update: grants survive.
	if w := doJSON(t, h, "PUT", "/api/v1/projects/p2/connections/team-fixture", "operator-token", ""); w.Code != 200 {
		t.Fatalf("grant: %d", w.Code)
	}
	updated := `{"type":"fixture","name":"Renamed","path":"` + slash(filepath.Join(t.TempDir(), "f2.json")) + `"}`
	w := doJSON(t, h, "PUT", "/api/v1/connections/team-fixture", "operator-token", updated)
	if w.Code != 200 {
		t.Fatalf("update: %d %s", w.Code, w.Body.String())
	}
	var info ConnectionInfo
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if info.Name != "Renamed" || info.Source != "api" || info.Status != "configured" {
		t.Fatalf("updated=%+v", info)
	}
	if w := doJSON(t, h, "GET", "/api/v1/projects/p2/connections", "member-token", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"team-fixture"`) {
		t.Fatalf("grant lost after update: %d %s", w.Code, w.Body.String())
	}
	// Members cannot update; env-managed and unknown connections are refused;
	// inline secrets and invalid specs are refused.
	if w := doJSON(t, h, "PUT", "/api/v1/connections/team-fixture", "member-token", updated); w.Code != 403 {
		t.Fatalf("member update: %d", w.Code)
	}
	if w := doJSON(t, h, "PUT", "/api/v1/connections/lab-a", "operator-token", `{"type":"fixture","path":"/tmp/no.json"}`); w.Code != 403 {
		t.Fatalf("env update: %d", w.Code)
	}
	if w := doJSON(t, h, "PUT", "/api/v1/connections/missing", "operator-token", `{"type":"fixture","path":"/tmp/no.json"}`); w.Code != 404 {
		t.Fatalf("unknown update: %d", w.Code)
	}
	if w := doJSON(t, h, "PUT", "/api/v1/connections/team-fixture", "operator-token", `{"type":"fixture","token":"secret"}`); w.Code != 400 {
		t.Fatalf("inline secret: %d", w.Code)
	}
	if w := doJSON(t, h, "PUT", "/api/v1/connections/team-fixture", "operator-token", `{"type":"fixture"}`); w.Code != 400 {
		t.Fatalf("invalid spec: %d", w.Code)
	}
}
