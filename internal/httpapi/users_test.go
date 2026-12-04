package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/newnol/boxplane/internal/connections"
	"github.com/newnol/boxplane/internal/core"
	"github.com/newnol/boxplane/internal/users"
)

func testServerWithUsers(t *testing.T) (http.Handler, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := connections.Open(filepath.Join(dir, "connections.json"), os.Getenv, fixtureFactory)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterEnv(connections.Record{ID: "lab-a", Type: "fixture", Path: slash(filepath.Join(dir, "lab-a.json"))}); err != nil {
		t.Fatal(err)
	}
	svc, err := core.NewService(core.Config{StorePath: filepath.Join(dir, "state.json")}, store)
	if err != nil {
		t.Fatal(err)
	}
	userStore, err := users.Open(filepath.Join(dir, "users.json"))
	if err != nil {
		t.Fatal(err)
	}
	tokens := TokenStore{
		"operator-token": {ActorID: "root", Role: "operator", Projects: map[string]string{"p1": "operator"}, Connections: map[string][]string{"p1": {"lab-a"}}},
	}
	srv := New(svc, tokens, nil)
	srv.SetConnectionStore(store)
	srv.SetUserStore(userStore)
	return srv.Handler(), filepath.Join(dir, "users.json")
}

func TestOperatorCreatesIssuesAndRevokesUsers(t *testing.T) {
	h, usersPath := testServerWithUsers(t)
	// Create a member.
	w := doJSON(t, h, "POST", "/api/v1/users", "operator-token", `{"actorId":"alice","role":"member","projects":{"p1":"member"}}`)
	if w.Code != 201 {
		t.Fatalf("create user: %d %s", w.Code, w.Body.String())
	}
	// Duplicate and env-actor collisions are refused.
	if w := doJSON(t, h, "POST", "/api/v1/users", "operator-token", `{"actorId":"alice","role":"member"}`); w.Code != 409 {
		t.Fatalf("duplicate: %d", w.Code)
	}
	if w := doJSON(t, h, "POST", "/api/v1/users", "operator-token", `{"actorId":"root","role":"member"}`); w.Code != 409 {
		t.Fatalf("env actor collision: %d", w.Code)
	}
	// Issue a token; the plaintext comes back exactly once.
	w = doJSON(t, h, "POST", "/api/v1/users/alice/tokens", "operator-token", `{"name":"laptop"}`)
	if w.Code != 201 {
		t.Fatalf("issue token: %d %s", w.Code, w.Body.String())
	}
	var issued struct {
		Token   string `json:"token"`
		TokenID string `json:"tokenId"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &issued); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(issued.Token, "bpx_") || issued.TokenID == "" {
		t.Fatalf("issued=%+v", issued)
	}
	// Only the hash is stored.
	b, err := os.ReadFile(usersPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), issued.Token) {
		t.Fatal("plaintext token persisted")
	}
	// The member authenticates and sees only their project.
	w = doJSON(t, h, "GET", "/api/v1/projects", issued.Token, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"p1"`) {
		t.Fatalf("member projects: %d %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, h, "GET", "/api/v1/connections", issued.Token, ""); w.Code != 403 {
		t.Fatalf("member cannot manage connections: %d", w.Code)
	}
	if w := doJSON(t, h, "GET", "/api/v1/users", issued.Token, ""); w.Code != 403 {
		t.Fatalf("member cannot manage users: %d", w.Code)
	}
	// Token listing shows metadata only.
	w = doJSON(t, h, "GET", "/api/v1/users/alice/tokens", "operator-token", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), issued.Token) {
		t.Fatalf("token list: %d %s", w.Code, w.Body.String())
	}
	// Revoke; the credential stops resolving immediately.
	if w := doJSON(t, h, "DELETE", "/api/v1/users/alice/tokens/"+issued.TokenID, "operator-token", ""); w.Code != 200 {
		t.Fatalf("revoke: %d", w.Code)
	}
	if w := doJSON(t, h, "GET", "/api/v1/projects", issued.Token, ""); w.Code != 401 {
		t.Fatalf("revoked token: %d", w.Code)
	}
	// Update role, re-issue, then delete the user: tokens die with it.
	if w := doJSON(t, h, "PUT", "/api/v1/users/alice", "operator-token", `{"role":"operator","projects":{"p1":"operator"}}`); w.Code != 200 {
		t.Fatalf("update: %d %s", w.Code, w.Body.String())
	}
	w = doJSON(t, h, "POST", "/api/v1/users/alice/tokens", "operator-token", `{"name":"ci"}`)
	if w.Code != 201 {
		t.Fatalf("reissue: %d", w.Code)
	}
	var second struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &second)
	if w := doJSON(t, h, "GET", "/api/v1/users", second.Token, ""); w.Code != 200 {
		t.Fatalf("promoted operator cannot list users: %d", w.Code)
	}
	if w := doJSON(t, h, "DELETE", "/api/v1/users/alice", "operator-token", ""); w.Code != 200 {
		t.Fatalf("delete alice: %d", w.Code)
	}
	if w := doJSON(t, h, "GET", "/api/v1/projects", second.Token, ""); w.Code != 401 {
		t.Fatalf("deleted user token: %d", w.Code)
	}
}

func TestOperatorCannotDeleteOwnAccount(t *testing.T) {
	h, _ := testServerWithUsers(t)
	if w := doJSON(t, h, "DELETE", "/api/v1/users/root", "operator-token", ""); w.Code != 409 {
		t.Fatalf("self delete: %d", w.Code)
	}
}

func TestRuntimeUserGrantsAuthorizeSandboxCreation(t *testing.T) {
	h, _ := testServerWithUsers(t)
	// Member with a principal-level connection grant created at runtime.
	if w := doJSON(t, h, "POST", "/api/v1/users", "operator-token", `{"actorId":"bob","role":"member","projects":{"p1":"member"},"connections":{"p1":["lab-a"]}}`); w.Code != 201 {
		t.Fatalf("create bob: %d %s", w.Code, w.Body.String())
	}
	w := doJSON(t, h, "POST", "/api/v1/users/bob/tokens", "operator-token", `{"name":"work"}`)
	if w.Code != 201 {
		t.Fatalf("issue: %d", w.Code)
	}
	var issued struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &issued)
	req := httptest.NewRequest("POST", "/api/v1/projects/p1/sandboxes", strings.NewReader(`{"connectionId":"lab-a","templateVersion":"v1"}`))
	req.Header.Set("Authorization", "Bearer "+issued.Token)
	req.Header.Set("Idempotency-Key", "user-1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 202 {
		t.Fatalf("runtime member create: %d %s", rec.Code, rec.Body.String())
	}
}
