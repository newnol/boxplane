package dockercloud

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/newnol/boxplane/internal/core"
)

func testAdapter(t *testing.T, h http.Handler) (*Adapter, *httptest.Server) {
	t.Helper()
	s := httptest.NewServer(h)
	a, err := New(Config{BaseURL: s.URL + "/prefix", AccessToken: "access-token", TemplateImages: map[string]string{"v1": "alpine:3"}, HTTPClient: s.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return a, s
}

func TestCreateUsesPublishedContractAndOperationIdempotencyKey(t *testing.T) {
	a, s := testAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/prefix/v1/sandboxes" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
		if got := r.Header.Get("Authorization"); got != "Bearer access-token" {
			t.Fatalf("Authorization=%q", got)
		}
		if got := r.Header.Get("Idempotency-Key"); got != "op-123" {
			t.Fatalf("Idempotency-Key=%q", got)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["imageRef"] != "alpine:3" || body["displayName"] != "sbx_01" {
			t.Fatalf("create payload=%v", body)
		}
		labels := body["labels"].(map[string]any)
		if labels["boxplane.operation_id"] != "op-123" {
			t.Fatalf("labels=%v", labels)
		}
		w.Header().Set("ETag", `"v1"`)
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"name":"sandboxes/native-1","displayName":"sbx_01","uid":"native-1","core":{"status":"running","etag":"\"v1\"","createdAt":"2026-11-30T00:00:00Z","labels":{"boxplane.operation_id":"op-123"}}}`)
	}))
	defer s.Close()
	p, err := a.Create(context.Background(), core.ProviderCreateRequest{OperationID: "op-123", SandboxID: "sbx_01", TemplateVersion: "v1", Labels: map[string]string{"boxplane.operation_id": "op-123"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.NativeID != "native-1" || p.State != core.RuntimeRunning {
		t.Fatalf("created=%+v", p)
	}
}

func TestUnknownTemplateFailsClosed(t *testing.T) {
	calls := 0
	a, s := testAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer s.Close()
	_, err := a.Create(context.Background(), core.ProviderCreateRequest{TemplateVersion: "unmapped"})
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err=%v; want ErrUnsupported", err)
	}
	if calls != 0 {
		t.Fatalf("made %d requests for unsupported template", calls)
	}
}

func TestCreateSendsTemplateResourcesWhenMapped(t *testing.T) {
	a, s := testAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		res, ok := body["resources"].(map[string]any)
		if !ok {
			t.Fatalf("resources missing from payload: %v", body)
		}
		if res["cpus"] != float64(8) || res["memoryMib"] != "16384" {
			t.Fatalf("resources=%v", res)
		}
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"name":"sandboxes/native-1","core":{"status":"running","etag":"\"v1\"","createdAt":"2026-12-04T00:00:00Z"}}`)
	}))
	defer s.Close()
	a.resources["v1"] = Resources{CPUs: 8, MemoryMib: "16384"}
	_, err := a.Create(context.Background(), core.ProviderCreateRequest{OperationID: "op-9", SandboxID: "sbx_09", TemplateVersion: "v1"})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCreateOmitsResourcesWhenUnmapped(t *testing.T) {
	a, s := testAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if _, ok := body["resources"]; ok {
			t.Fatalf("unexpected resources in payload: %v", body)
		}
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"name":"sandboxes/native-1","core":{"status":"running","etag":"\"v1\"","createdAt":"2026-12-04T00:00:00Z"}}`)
	}))
	defer s.Close()
	_, err := a.Create(context.Background(), core.ProviderCreateRequest{OperationID: "op-9", SandboxID: "sbx_09", TemplateVersion: "v1"})
	if err != nil {
		t.Fatal(err)
	}
}

func TestListInventoryPaginatesWithOpaquePageToken(t *testing.T) {
	var paths []string
	a, s := testAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.RequestURI())
		if r.URL.Path != "/prefix/v1/sandboxes" {
			t.Fatalf("path=%s", r.URL.Path)
		}
		if r.URL.Query().Get("pageToken") == "" {
			io.WriteString(w, `{"sandboxes":[{"name":"sandboxes/a","uid":"a","core":{"status":"stopped","etag":"\"1\"","createdAt":"2026-11-30T00:00:00Z"}}],"nextPageToken":"opaque / token"}`)
		} else {
			if r.URL.Query().Get("pageToken") != "opaque / token" {
				t.Fatalf("token=%q", r.URL.Query().Get("pageToken"))
			}
			io.WriteString(w, `{"sandboxes":[{"name":"sandboxes/b","uid":"b","core":{"status":"running","etag":"\"2\"","createdAt":"2026-11-30T00:00:00Z"}}]}`)
		}
	}))
	defer s.Close()
	first, err := a.ListInventory(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.ListInventory(context.Background(), string(first.Next))
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Items) != 1 || first.Items[0].State != core.RuntimeStopped || len(second.Items) != 1 {
		t.Fatalf("pages: %+v / %+v", first, second)
	}
	if len(paths) != 2 || !strings.Contains(paths[1], "pageToken=opaque+%2F+token") {
		t.Fatalf("request URIs=%v", paths)
	}
}

func TestStartAndDeleteUseObservedETag(t *testing.T) {
	var methods []string
	a, s := testAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodGet:
			io.WriteString(w, `{"name":"sandboxes/id-1","uid":"id-1","core":{"status":"stopped","etag":"\"current-tag\"","createdAt":"2026-11-30T00:00:00Z"}}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/start"):
			if got := r.Header.Get("If-Match"); got != `"current-tag"` {
				t.Errorf("start If-Match=%q", got)
			}
			w.WriteHeader(http.StatusAccepted)
			io.WriteString(w, `{"name":"sandboxes/id-1","uid":"id-1","core":{"status":"starting","etag":"\"next\"","createdAt":"2026-11-30T00:00:00Z"}}`)
		case r.Method == http.MethodDelete:
			if got := r.Header.Get("If-Match"); got != `"current-tag"` {
				t.Errorf("delete If-Match=%q", got)
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer s.Close()
	p, err := a.Action(context.Background(), "id-1", core.ActionStart)
	if err != nil {
		t.Fatal(err)
	}
	if p.State != core.RuntimePending {
		t.Fatalf("state=%q", p.State)
	}
	if err := a.Delete(context.Background(), "sandboxes/id-1"); err != nil {
		t.Fatal(err)
	}
	if len(methods) != 4 {
		t.Fatalf("requests=%v", methods)
	}
}

func TestMutationNetworkErrorIsAmbiguous(t *testing.T) {
	a, s := testAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			io.WriteString(w, `{"name":"sandboxes/id-1","uid":"id-1","core":{"status":"stopped","etag":"\"e\"","createdAt":"2026-11-30T00:00:00Z"}}`)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("hijacking unsupported")
		}
		conn, _, err := hj.Hijack()
		if err == nil {
			conn.Close()
		}
	}))
	defer s.Close()
	_, err := a.Action(context.Background(), "id-1", core.ActionStart)
	if !errors.Is(err, core.ErrOutcomeUnknown) {
		t.Fatalf("err=%v; want ErrOutcomeUnknown", err)
	}
}

func TestCreateMalformedSuccessIsAmbiguous(t *testing.T) {
	a, s := testAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{not-json`)
	}))
	defer s.Close()
	_, err := a.Create(context.Background(), core.ProviderCreateRequest{OperationID: "op", SandboxID: "sbx_01", TemplateVersion: "v1"})
	if !errors.Is(err, core.ErrOutcomeUnknown) {
		t.Fatalf("err=%v; want ErrOutcomeUnknown", err)
	}
}
