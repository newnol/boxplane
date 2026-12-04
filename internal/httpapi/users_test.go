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

func TestOperatorDisablesAndReenablesUser(t *testing.T) {
	h, _ := testServerWithUsers(t)
	if w := doJSON(t, h, "POST", "/api/v1/users", "operator-token", `{"actorId":"alice","role":"member","projects":{"p1":"member"}}`); w.Code != 201 {
		t.Fatalf("create alice: %d %s", w.Code, w.Body.String())
	}
	w := doJSON(t, h, "POST", "/api/v1/users/alice/tokens", "operator-token", `{"name":"laptop"}`)
	if w.Code != 201 {
		t.Fatalf("issue: %d %s", w.Code, w.Body.String())
	}
	var issued struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &issued); err != nil {
		t.Fatal(err)
	}
	if w := doJSON(t, h, "GET", "/api/v1/projects", issued.Token, ""); w.Code != 200 {
		t.Fatalf("before disable: %d", w.Code)
	}
	// Disable: the credential stops resolving immediately.
	if w := doJSON(t, h, "POST", "/api/v1/users/alice/disable", "operator-token", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"disabled":true`) {
		t.Fatalf("disable: %d %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, h, "GET", "/api/v1/projects", issued.Token, ""); w.Code != 401 {
		t.Fatalf("disabled user's token: %d", w.Code)
	}
	// The user and their tokens remain listed for audit.
	if w := doJSON(t, h, "GET", "/api/v1/users/alice/tokens", "operator-token", ""); w.Code != 200 {
		t.Fatalf("tokens while disabled: %d", w.Code)
	}
	// Re-enable: the same credential works again.
	if w := doJSON(t, h, "POST", "/api/v1/users/alice/enable", "operator-token", ""); w.Code != 200 || strings.Contains(w.Body.String(), `"disabled":true`) {
		t.Fatalf("enable: %d %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, h, "GET", "/api/v1/projects", issued.Token, ""); w.Code != 200 {
		t.Fatalf("after enable: %d", w.Code)
	}
	// Only operators manage account state.
	if w := doJSON(t, h, "POST", "/api/v1/users/alice/disable", issued.Token, ""); w.Code != 403 {
		t.Fatalf("member disable: %d", w.Code)
	}
}

func TestOperatorSelfProtection(t *testing.T) {
	h, _ := testServerWithUsers(t)
	// A second runtime operator demotes, disables and deletes themselves
	// only through another operator.
	if w := doJSON(t, h, "POST", "/api/v1/users", "operator-token", `{"actorId":"bob","role":"operator","projects":{"p1":"operator"}}`); w.Code != 201 {
		t.Fatalf("create bob: %d %s", w.Code, w.Body.String())
	}
	w := doJSON(t, h, "POST", "/api/v1/users/bob/tokens", "operator-token", `{"name":"work"}`)
	if w.Code != 201 {
		t.Fatalf("issue: %d %s", w.Code, w.Body.String())
	}
	var issued struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &issued); err != nil {
		t.Fatal(err)
	}
	if w := doJSON(t, h, "PUT", "/api/v1/users/bob", issued.Token, `{"role":"member","projects":{"p1":"member"}}`); w.Code != 409 {
		t.Fatalf("self demote: %d", w.Code)
	}
	if w := doJSON(t, h, "POST", "/api/v1/users/bob/disable", issued.Token, ""); w.Code != 409 {
		t.Fatalf("self disable: %d", w.Code)
	}
	if w := doJSON(t, h, "DELETE", "/api/v1/users/bob", issued.Token, ""); w.Code != 409 {
		t.Fatalf("self delete: %d", w.Code)
	}
	// Another operator may demote bob: the caller remains an operator.
	if w := doJSON(t, h, "PUT", "/api/v1/users/bob", "operator-token", `{"role":"member","projects":{"p1":"member"}}`); w.Code != 200 {
		t.Fatalf("demote by other: %d %s", w.Code, w.Body.String())
	}
	// A demoted operator immediately loses admin access.
	if w := doJSON(t, h, "GET", "/api/v1/users", issued.Token, ""); w.Code != 403 {
		t.Fatalf("demoted operator still admin: %d", w.Code)
	}
}

func TestMemberSelfServiceTokens(t *testing.T) {
	h, _ := testServerWithUsers(t)
	if w := doJSON(t, h, "POST", "/api/v1/users", "operator-token", `{"actorId":"alice","role":"member","projects":{"p1":"member"}}`); w.Code != 201 {
		t.Fatalf("create alice: %d", w.Code)
	}
	w := doJSON(t, h, "POST", "/api/v1/users/alice/tokens", "operator-token", `{"name":"seed"}`)
	if w.Code != 201 {
		t.Fatalf("issue seed: %d %s", w.Code, w.Body.String())
	}
	var seed struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &seed); err != nil {
		t.Fatal(err)
	}
	// /me shows the caller's own record.
	if w := doJSON(t, h, "GET", "/api/v1/me", seed.Token, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"actorId":"alice"`) {
		t.Fatalf("me: %d %s", w.Code, w.Body.String())
	}
	// The member issues a self-service token with an expiry.
	w = doJSON(t, h, "POST", "/api/v1/me/tokens", seed.Token, `{"name":"cli","ttlHours":24}`)
	if w.Code != 201 {
		t.Fatalf("self issue: %d %s", w.Code, w.Body.String())
	}
	var issued struct {
		Token     string `json:"token"`
		TokenID   string `json:"tokenId"`
		ExpiresAt string `json:"expiresAt"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &issued); err != nil {
		t.Fatal(err)
	}
	if issued.Token == "" || issued.ExpiresAt == "" {
		t.Fatalf("issued=%+v", issued)
	}
	// Listing never exposes hashes or plaintext.
	w = doJSON(t, h, "GET", "/api/v1/me/tokens", seed.Token, "")
	if w.Code != 200 || strings.Contains(w.Body.String(), issued.Token) || strings.Contains(w.Body.String(), `"hash"`) {
		t.Fatalf("self list: %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"expiresAt"`) || !strings.Contains(w.Body.String(), `"active":true`) {
		t.Fatalf("token metadata missing: %s", w.Body.String())
	}
	// The new credential authenticates.
	if w := doJSON(t, h, "GET", "/api/v1/projects", issued.Token, ""); w.Code != 200 {
		t.Fatalf("new token: %d", w.Code)
	}
	// A negative ttl is refused.
	if w := doJSON(t, h, "POST", "/api/v1/me/tokens", seed.Token, `{"ttlHours":-1}`); w.Code != 400 {
		t.Fatalf("negative ttl: %d", w.Code)
	}
	// The member revokes their own token; it stops resolving at once.
	if w := doJSON(t, h, "DELETE", "/api/v1/me/tokens/"+issued.TokenID, seed.Token, ""); w.Code != 200 {
		t.Fatalf("self revoke: %d", w.Code)
	}
	if w := doJSON(t, h, "GET", "/api/v1/projects", issued.Token, ""); w.Code != 401 {
		t.Fatalf("revoked self token: %d", w.Code)
	}
	// Members still cannot use operator token routes.
	if w := doJSON(t, h, "GET", "/api/v1/users/alice/tokens", seed.Token, ""); w.Code != 403 {
		t.Fatalf("member on operator route: %d", w.Code)
	}
	// Configuration credentials have no runtime record.
	if w := doJSON(t, h, "GET", "/api/v1/me", "operator-token", ""); w.Code != 404 {
		t.Fatalf("env principal me: %d", w.Code)
	}
}

func TestUserViewCountsActiveTokens(t *testing.T) {
	h, _ := testServerWithUsers(t)
	if w := doJSON(t, h, "POST", "/api/v1/users", "operator-token", `{"actorId":"alice","role":"member","projects":{"p1":"member"}}`); w.Code != 201 {
		t.Fatalf("create alice: %d", w.Code)
	}
	for _, name := range []string{"a", "b", "c"} {
		if w := doJSON(t, h, "POST", "/api/v1/users/alice/tokens", "operator-token", `{"name":"`+name+`"}`); w.Code != 201 {
			t.Fatalf("issue %s: %d", name, w.Code)
		}
	}
	if w := doJSON(t, h, "GET", "/api/v1/users/alice", "operator-token", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"activeTokens":3`) {
		t.Fatalf("active count: %d %s", w.Code, w.Body.String())
	}
	// Revoke one; the count follows.
	w := doJSON(t, h, "GET", "/api/v1/users/alice/tokens", "operator-token", "")
	var tokens []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &tokens); err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 3 {
		t.Fatalf("tokens=%+v", tokens)
	}
	if w := doJSON(t, h, "DELETE", "/api/v1/users/alice/tokens/"+tokens[0].ID, "operator-token", ""); w.Code != 200 {
		t.Fatalf("revoke: %d", w.Code)
	}
	if w := doJSON(t, h, "GET", "/api/v1/users/alice", "operator-token", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"activeTokens":2`) {
		t.Fatalf("count after revoke: %d %s", w.Code, w.Body.String())
	}
}

func TestHasOtherOperatorCountsEnvAndEnabledRuntimeOperators(t *testing.T) {
	userStore, err := users.Open(filepath.Join(t.TempDir(), "users.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := userStore.Create(users.Record{ActorID: "rt-op", Role: "operator"}); err != nil {
		t.Fatal(err)
	}
	if _, err := userStore.Create(users.Record{ActorID: "rt-member", Role: "member"}); err != nil {
		t.Fatal(err)
	}
	s := &Server{
		tokens: TokenStore{
			"env-op":     {ActorID: "env-op", Role: "operator"},
			"env-member": {ActorID: "env-member", Role: "member"},
		},
		users: userStore,
	}
	for _, tt := range []struct {
		target string
		want   bool
	}{
		{"rt-op", true},    // the env operator remains
		{"env-op", true},   // the runtime operator remains
		{"rt-member", true}, // both operators remain
	} {
		if got := s.hasOtherOperator(tt.target); got != tt.want {
			t.Errorf("hasOtherOperator(%q)=%v want %v", tt.target, got, tt.want)
		}
	}
	// Without any other operator, none remains for the only operator.
	s.tokens = TokenStore{"env-member": {ActorID: "env-member", Role: "member"}}
	if s.hasOtherOperator("rt-op") {
		t.Error("the last runtime operator must not count as replaceable")
	}
	// A disabled operator cannot authenticate and must not count.
	if _, err := userStore.SetDisabled("rt-op", true); err != nil {
		t.Fatal(err)
	}
	s.tokens = TokenStore{"env-op": {ActorID: "env-op", Role: "operator"}}
	if s.hasOtherOperator("env-op") {
		t.Error("a disabled operator must not count as a remaining operator")
	}
}
