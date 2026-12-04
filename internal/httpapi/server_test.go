package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/newnol/boxplane/internal/core"
	"github.com/newnol/boxplane/internal/providers"
)

func testServer(t *testing.T) http.Handler {
	t.Helper()
	provider, err := providers.NewFileFixture(t.TempDir() + "/provider.json")
	if err != nil {
		t.Fatal(err)
	}
	svc, err := core.NewService(core.Config{StorePath: t.TempDir() + "/state.json"}, provider)
	if err != nil {
		t.Fatal(err)
	}
	tokens := TokenStore{"opaque-member-token": {ActorID: "member", Projects: map[string]string{"p1": "member"}, Connections: map[string][]string{"p1": {"c1"}}}, "opaque-operator-token": {ActorID: "operator", Role: "operator", Projects: map[string]string{"p1": "operator"}}}
	srv := New(svc, tokens, nil)
	srv.SetConnections([]ConnectionInfo{{ID: "c1", Type: "fixture", Name: "Fixture", Status: "connected"}})
	return srv.Handler()
}
func TestHealthIsPublicAndProjectsRequireBearer(t *testing.T) {
	h := testServer(t)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/healthz", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"ok"`) {
		t.Fatalf("health: %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/projects", nil))
	if w.Code != 401 {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}
func TestCreateSandboxUsesServerResolvedIdentityAndGrant(t *testing.T) {
	h := testServer(t)
	req := httptest.NewRequest("POST", "/api/v1/projects/p1/sandboxes", strings.NewReader(`{"connectionId":"c1","templateVersion":"v1"}`))
	req.Header.Set("Authorization", "Bearer opaque-member-token")
	req.Header.Set("Idempotency-Key", "req-1")
	req.Header.Set("X-Actor-ID", "attacker")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 202 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"sandboxId":"sbx_`) {
		t.Fatalf("unexpected response: %s", w.Body.String())
	}
	bad := httptest.NewRequest("POST", "/api/v1/projects/p1/sandboxes", strings.NewReader(`{"connectionId":"not-granted","templateVersion":"v1"}`))
	bad.Header.Set("Authorization", "Bearer opaque-member-token")
	bad.Header.Set("Idempotency-Key", "req-2")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, bad)
	if w.Code != 403 {
		t.Fatalf("expected ungranted connection denial, got %d", w.Code)
	}
}
func TestClientIdentityHeadersCannotGrantProject(t *testing.T) {
	h := testServer(t)
	req := httptest.NewRequest("POST", "/api/v1/projects/secret/sandboxes", strings.NewReader(`{"connectionId":"c1","templateVersion":"v1"}`))
	req.Header.Set("Authorization", "Bearer opaque-member-token")
	req.Header.Set("X-Project-ID", "secret")
	req.Header.Set("X-Actor-ID", "operator")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("expected 403, got %d", w.Code)
	}
}

func TestProjectOperatorInventoryIsProjectScopedAndGrantRevocationBlocksMutation(t *testing.T) {
	fixturePath := t.TempDir() + "/provider.json"
	if err := os.WriteFile(fixturePath, []byte(`{"sandboxes":[{"nativeId":"external","name":"external","state":"running"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	fixture, err := providers.NewFileFixture(fixturePath)
	if err != nil {
		t.Fatal(err)
	}
	service, err := core.NewService(core.Config{StorePath: t.TempDir() + "/state.json"}, fixture)
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []struct{ actor, project, key string }{{"alice", "p1", "a"}, {"bob", "p2", "b"}} {
		result, e := service.CreateSandbox(context.Background(), core.CreateSandboxRequest{ActorID: input.actor, ProjectID: input.project, ConnectionID: "shared", TemplateVersion: "v1", IdempotencyKey: input.key})
		if e != nil {
			t.Fatal(e)
		}
		if _, e = service.Dispatch(context.Background(), result.Operation.ID); e != nil {
			t.Fatal(e)
		}
	}
	if _, err = service.SyncInventory(context.Background(), "shared"); err != nil {
		t.Fatal(err)
	}
	tokens := TokenStore{
		"project-operator": {ActorID: "admin", Projects: map[string]string{"p1": "operator"}, Connections: map[string][]string{"p1": {"shared"}}},
		"revoked-member":   {ActorID: "alice", Projects: map[string]string{"p1": "member"}},
	}
	srv := New(service, tokens, nil)
	srv.SetConnections([]ConnectionInfo{{ID: "shared", Type: "fixture", Status: "configured", Projects: map[string]bool{"p1": true, "p2": true}}})
	h := srv.Handler()
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v1/connections/shared/inventory", nil)
	req.Header.Set("Authorization", "Bearer project-operator")
	h.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("inventory: %d %s", w.Code, w.Body.String())
	}
	var snapshot core.InventorySnapshot
	if err = json.Unmarshal(w.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Items) != 1 || snapshot.Items[0].SandboxID == "" {
		t.Fatalf("project operator saw cross-project or external inventory: %+v", snapshot.Items)
	}
	w = httptest.NewRecorder()
	req = httptest.NewRequest("DELETE", "/api/v1/sandboxes/"+snapshot.Items[0].SandboxID+"?projectId=p1", nil)
	req.Header.Set("Authorization", "Bearer revoked-member")
	req.Header.Set("Idempotency-Key", "delete-1")
	h.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("revoked grant should block mutation, got %d: %s", w.Code, w.Body.String())
	}
}

func TestGetSandboxRouteIsProjectScoped(t *testing.T) {
	h := testServer(t)
	req := httptest.NewRequest("POST", "/api/v1/projects/p1/sandboxes", strings.NewReader(`{"connectionId":"c1","templateVersion":"v1"}`))
	req.Header.Set("Authorization", "Bearer opaque-member-token")
	req.Header.Set("Idempotency-Key", "get-1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 202 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		SandboxID string `json:"sandboxId"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	// Read within the granted project.
	w = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/v1/sandboxes/"+created.SandboxID+"?projectId=p1", nil)
	req.Header.Set("Authorization", "Bearer opaque-member-token")
	h.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), created.SandboxID) {
		t.Fatalf("get with project: %d %s", w.Code, w.Body.String())
	}
	// The project is resolved from membership when omitted.
	w = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/v1/sandboxes/"+created.SandboxID, nil)
	req.Header.Set("Authorization", "Bearer opaque-member-token")
	h.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("get without project: %d %s", w.Code, w.Body.String())
	}
	// A project the caller does not have is denied.
	w = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/v1/sandboxes/"+created.SandboxID+"?projectId=secret", nil)
	req.Header.Set("Authorization", "Bearer opaque-member-token")
	h.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("get foreign project: %d", w.Code)
	}
}
