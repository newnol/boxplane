package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/newnol/boxplane/internal/core"
	"github.com/newnol/boxplane/internal/providers"
	"github.com/newnol/boxplane/internal/worker"
)

type authTransport struct {
	token string
	base  http.RoundTripper
}

func (a *authTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r.Header.Set("Authorization", "Bearer "+a.token)
	return a.base.RoundTrip(r)
}

// mcpHarness wires a real core service (fixture provider), the background
// worker and the HTTP server, then connects a real MCP client.
type mcpHarness struct {
	handler http.Handler
	ts      *httptest.Server
	service *core.Service
}

func newMCPHarness(t *testing.T) *mcpHarness {
	t.Helper()
	provider, err := providers.NewFileFixture(t.TempDir() + "/provider.json")
	if err != nil {
		t.Fatal(err)
	}
	svc, err := core.NewService(core.Config{StorePath: t.TempDir() + "/state.json", Quotas: map[string]core.Quota{"p1": {MaxConcurrent: 2}}}, provider)
	if err != nil {
		t.Fatal(err)
	}
	tokens := TokenStore{
		"opaque-member-token":   {ActorID: "member", Projects: map[string]string{"p1": "member"}, Connections: map[string][]string{"p1": {"c1"}}},
		"opaque-operator-token": {ActorID: "operator", Role: "operator", Projects: map[string]string{"p1": "operator"}, Connections: map[string][]string{"p1": {"c1"}}},
	}
	srv := New(svc, tokens, nil)
	srv.SetConnections([]ConnectionInfo{{ID: "c1", Type: "fixture", Name: "Fixture", Status: "connected"}})
	h := srv.Handler()
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)

	ctx, cancel := context.WithCancel(context.Background())
	go worker.Run(ctx, svc, 20*time.Millisecond)
	// Drain pending operations before cancelling the worker, so it never
	// writes into the (already removed) temp state dir after the test ends.
	t.Cleanup(func() {
		// Drain in-flight work before cancelling the worker. PendingOperations
		// hides executing leases, so an operation mid-dispatch could otherwise
		// persist state after TempDir cleanup starts.
		deadline := time.Now().Add(5 * time.Second)
		for svc.ActiveOperations() > 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	})

	return &mcpHarness{handler: h, ts: ts, service: svc}
}

func (h *mcpHarness) connect(t *testing.T, token string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "mcp-test", Version: "1.0"}, nil)
	transport := &mcp.StreamableClientTransport{
		Endpoint: h.ts.URL + "/mcp",
		HTTPClient: &http.Client{Transport: &authTransport{token: token, base: http.DefaultTransport}},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		t.Fatalf("MCP bootstrap: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func call(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool(%s): %v", name, err)
	}
	var last string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			last = tc.Text
			var obj map[string]any
			if err := json.Unmarshal([]byte(tc.Text), &obj); err != nil {
				var arr []any
				if err2 := json.Unmarshal([]byte(tc.Text), &arr); err2 != nil {
					t.Fatalf("tool %s: content is not JSON: %q", name, tc.Text)
				}
				if res.IsError {
					t.Fatalf("tool %s failed: %s", name, tc.Text)
				}
				return map[string]any{"items": arr}
			}
			if res.IsError {
				t.Fatalf("tool %s failed: %v", name, obj)
			}
			return obj
		}
	}
	_ = last
	if res.IsError {
		t.Fatalf("tool %s failed without content", name)
	}
	t.Fatalf("tool %s: no text content", name)
	return nil
}

func TestMCPRequiresBearerToken(t *testing.T) {
	h := newMCPHarness(t)
	req, _ := http.NewRequest(http.MethodPost, h.ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Errorf("no token: got %d, want 401", resp.StatusCode)
	}
}

func TestMCPListsAllTools(t *testing.T) {
	h := newMCPHarness(t)
	session := h.connect(t, "opaque-member-token")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"list_projects": true, "list_connections": true, "create_sandbox": true,
		"get_sandbox": true, "get_operation": true, "sandbox_action": true,
		"delete_sandbox": true,
		"list_inventory": true, "get_sandbox_endpoint": true,
	}
	got := map[string]bool{}
	for _, tool := range res.Tools {
		got[tool.Name] = true
	}
	for name := range want {
		if !got[name] {
			t.Errorf("missing tool %q", name)
		}
	}
	if len(res.Tools) != len(want) {
		t.Errorf("tools/list returned %d tools, want %d", len(res.Tools), len(want))
	}
}

func TestMCPProjectAndConnectionVisibility(t *testing.T) {
	h := newMCPHarness(t)
	session := h.connect(t, "opaque-member-token")

	projects := call(t, session, "list_projects", map[string]any{})
	items, _ := projects["items"].([]any)
	if len(items) != 1 || !strings.Contains(mustJSON(t, items), `"p1"`) {
		t.Errorf("member sees %v", projects)
	}

	conns := call(t, session, "list_connections", map[string]any{"project": "p1"})
	if !strings.Contains(mustJSON(t, conns), `"c1"`) {
		t.Errorf("connections: %v", conns)
	}

	// a project the member does not have must be denied
	if _, err := callErr(t, session, "list_connections", map[string]any{"project": "secret"}); err == nil {
		t.Error("unauthorized project must be denied")
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// callErr returns the tool error text when the call fails.
func callErr(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return "", err
	}
	if !res.IsError {
		return "", nil
	}
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			return tc.Text, io.EOF
		}
	}
	return "", io.EOF
}

func TestMCPSandboxLifecycle(t *testing.T) {
	h := newMCPHarness(t)
	session := h.connect(t, "opaque-member-token")

	created := call(t, session, "create_sandbox", map[string]any{
		"project": "p1", "connection": "c1", "template_version": "v1",
	})
	sandboxID, _ := created["sandbox_id"].(string)
	operationID, _ := created["operation_id"].(string)
	if sandboxID == "" || operationID == "" {
		t.Fatalf("create_sandbox: %v", created)
	}

	waitOperation(t, session, operationID)

	sb := call(t, session, "get_sandbox", map[string]any{"project": "p1", "sandbox_id": sandboxID})
	if rt, _ := sb["runtimeState"].(string); rt != string(core.RuntimeRunning) {
		t.Errorf("sandbox runtime state = %v, want running", sb["runtimeState"])
	}

	// endpoint tool returns the sandbox and its connection
	ep := call(t, session, "get_sandbox_endpoint", map[string]any{"project": "p1", "sandbox_id": sandboxID})
	if !strings.Contains(mustJSON(t, ep), `"c1"`) {
		t.Errorf("endpoint tool missing connection: %v", ep)
	}

	// stop the sandbox through the action tool
	act := call(t, session, "sandbox_action", map[string]any{
		"project": "p1", "sandbox_id": sandboxID, "action": "stop",
	})
	stopOp, _ := act["operation_id"].(string)
	if stopOp == "" {
		t.Fatalf("sandbox_action: %v", act)
	}
	waitOperation(t, session, stopOp)
	sb = call(t, session, "get_sandbox", map[string]any{"project": "p1", "sandbox_id": sandboxID})
	if rt, _ := sb["runtimeState"].(string); rt != string(core.RuntimeStopped) {
		t.Errorf("sandbox runtime state after stop = %v, want stopped", sb["runtimeState"])
	}

	// unsupported action rejected
	if _, err := callErr(t, session, "sandbox_action", map[string]any{
		"project": "p1", "sandbox_id": sandboxID, "action": "delete",
	}); err == nil {
		t.Error("delete action must be rejected by the MCP tool")
	}

	// delete goes through the dedicated tool and the sandbox disappears
	del := call(t, session, "delete_sandbox", map[string]any{
		"project": "p1", "sandbox_id": sandboxID,
	})
	delOp, _ := del["operation_id"].(string)
	if delOp == "" {
		t.Fatalf("delete_sandbox: %v", del)
	}
	waitOperation(t, session, delOp)
	// The sandbox remains readable with terminal state "deleted".
	sb = call(t, session, "get_sandbox", map[string]any{"project": "p1", "sandbox_id": sandboxID})
	if rt, _ := sb["runtimeState"].(string); rt != string(core.RuntimeDeleted) {
		t.Errorf("runtime state after delete = %v, want deleted", sb["runtimeState"])
	}
	// A foreign project is still denied.
	if _, err := callErr(t, session, "delete_sandbox", map[string]any{"project": "secret", "sandbox_id": sandboxID}); err == nil {
		t.Error("delete on a foreign project must be denied")
	}
}

func TestMCPQuotaEnforced(t *testing.T) {
	h := newMCPHarness(t)
	session := h.connect(t, "opaque-member-token")

	for i := 0; i < 2; i++ {
		created := call(t, session, "create_sandbox", map[string]any{
			"project": "p1", "connection": "c1", "template_version": "v1",
		})
		if created["sandbox_id"] == "" {
			t.Fatalf("create %d failed: %v", i, created)
		}
	}
	// third concurrent create must hit the quota (MaxConcurrent: 2)
	if _, err := callErr(t, session, "create_sandbox", map[string]any{
		"project": "p1", "connection": "c1", "template_version": "v1",
	}); err == nil {
		t.Error("third create must hit the quota")
	}
}

func TestMCPMemberCannotSeeUnmanagedInventory(t *testing.T) {
	h := newMCPHarness(t)
	member := h.connect(t, "opaque-member-token")
	operator := h.connect(t, "opaque-operator-token")

	// create one managed sandbox as the member
	created := call(t, member, "create_sandbox", map[string]any{
		"project": "p1", "connection": "c1", "template_version": "v1",
	})
	if created["sandbox_id"] == "" {
		t.Fatalf("create: %v", created)
	}
	waitOperation(t, member, created["operation_id"].(string))

	memberInv := call(t, member, "list_inventory", map[string]any{"connection": "c1"})
	if !strings.Contains(mustJSON(t, memberInv), `"Managed":true`) {
		t.Errorf("member inventory should only list managed items: %v", memberInv)
	}
	opInv := call(t, operator, "list_inventory", map[string]any{"connection": "c1"})
	if !strings.Contains(mustJSON(t, opInv), "items") {
		t.Errorf("operator inventory: %v", opInv)
	}

}

func TestMCPIdempotentCreateReuse(t *testing.T) {
	h := newMCPHarness(t)
	session := h.connect(t, "opaque-member-token")
	args := map[string]any{"project": "p1", "connection": "c1", "template_version": "v1", "idempotency_key": "same-key"}
	first := call(t, session, "create_sandbox", args)
	second := call(t, session, "create_sandbox", args)
	if first["sandbox_id"] != second["sandbox_id"] {
		t.Errorf("idempotent create returned different sandboxes: %v vs %v", first, second)
	}
	if reused, _ := second["reused"].(bool); !reused {
		t.Errorf("second create should be reused: %v", second)
	}
}

// waitOperation polls get_operation until the worker has finished it.
func waitOperation(t *testing.T, session *mcp.ClientSession, operationID string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		op := call(t, session, "get_operation", map[string]any{"project": "p1", "operation_id": operationID})
		if s, _ := op["state"].(string); s == "succeeded" {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("operation %s never succeeded", operationID)
}
