package providers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/newnol/boxplane/internal/core"
)

func TestDifferentlyCreateLookupActionAndDelete(t *testing.T) {
	var stored sandboxWire
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected auth header")
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes":
			if got := r.Header.Get("Idempotency-Key"); got != "op-123" {
				t.Errorf("idempotency key=%q", got)
			}
			var body struct {
				ProjectID string            `json:"projectId"`
				Template  string            `json:"template"`
				Labels    map[string]string `json:"labels"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body.ProjectID != "project-1" || body.Template != "linux-v1" || body.Labels[ownerLabel] != "actor-1" {
				t.Errorf("unexpected create body: %#v", body)
			}
			stored = sandboxWire{ID: "sb-native", Status: "running", Template: "linux-v1", Labels: map[string]string{operationLabel: "op-123", sandboxLabel: "sb-1", projectLabel: "project-1", ownerLabel: "actor-1"}, CreatedAt: time.Now(), UpdatedAt: time.Now()}
			_ = json.NewEncoder(w).Encode(stored)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandboxes":
			_ = json.NewEncoder(w).Encode(listWire{Items: []sandboxWire{stored}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes/sb-native/stop":
			stored.Status = "stopped"
			_ = json.NewEncoder(w).Encode(stored)
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/sandboxes/sb-native":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	d, err := NewDifferently(DifferentlyConfig{BaseURL: srv.URL, Token: "test-token", ProjectID: "project-1"})
	if err != nil {
		t.Fatal(err)
	}
	created, err := d.Create(context.Background(), core.ProviderCreateRequest{OperationID: "op-123", SandboxID: "sb-1", ProjectID: "project-1", OwnerID: "actor-1", TemplateVersion: "linux-v1"})
	if err != nil {
		t.Fatal(err)
	}
	if created.NativeID != "sb-native" || created.State != core.RuntimeRunning || created.Labels[ownerLabel] != "actor-1" {
		t.Fatalf("unexpected created record: %+v", created)
	}
	found, ok, err := d.Lookup(context.Background(), "op-123")
	if err != nil || !ok || found.NativeID != "sb-native" {
		t.Fatalf("lookup: %+v %v %v", found, ok, err)
	}
	stopped, err := d.Action(context.Background(), "sb-native", core.ActionStop)
	if err != nil || stopped.State != core.RuntimeStopped {
		t.Fatalf("stop: %+v %v", stopped, err)
	}
	if err := d.Delete(context.Background(), "sb-native"); err != nil {
		t.Fatal(err)
	}
}

func TestDifferentlyUnknownOutcomeOnTransportFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Close()
	d, err := NewDifferently(DifferentlyConfig{BaseURL: srv.URL, Token: "x"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.Create(context.Background(), core.ProviderCreateRequest{OperationID: "op"})
	if !errors.Is(err, core.ErrOutcomeUnknown) {
		t.Fatalf("got %v, want ErrOutcomeUnknown", err)
	}
}

func TestFileFixturePersistsAndDoesNotClaimUnownedRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixtures", "provider.json")
	f, err := NewFileFixture(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := f.Create(context.Background(), core.ProviderCreateRequest{OperationID: "op-1", SandboxID: "sb-1", ProjectID: "prj-1", OwnerID: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Labels[ownerLabel] != "alice" || p.Labels[projectLabel] != "prj-1" {
		t.Fatalf("ownership labels missing: %#v", p.Labels)
	}
	f2, err := NewFileFixture(path)
	if err != nil {
		t.Fatal(err)
	}
	p2, ok, err := f2.Lookup(context.Background(), "op-1")
	if err != nil || !ok || p2.NativeID != p.NativeID {
		t.Fatalf("fixture reload: %+v %v %v", p2, ok, err)
	}
	page, err := f2.ListInventory(context.Background(), "")
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("fixture inventory: %+v %v", page, err)
	}
}
