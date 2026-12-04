package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/newnol/boxplane/internal/connections"
	"github.com/newnol/boxplane/internal/core"
	"github.com/newnol/boxplane/internal/users"
	"github.com/newnol/boxplane/internal/worker"
)

// A queued request must survive a control-plane restart and reach exactly the
// requested backend even when two projects use identical template names.
func TestRestartRoutesQueuedCreatesToDistinctProviders(t *testing.T) {
	dir := t.TempDir()
	entries := []connectionConfig{{ID: "east", Type: "fixture", Path: filepath.Join(dir, "east"), Projects: []string{"alpha"}}, {ID: "west", Type: "fixture", Path: filepath.Join(dir, "west"), Projects: []string{"beta"}}}
	raw, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BOXPLANE_CONNECTIONS", string(raw))
	providers, err := configuredStore(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := core.Config{StorePath: filepath.Join(dir, "state")}
	s, err := core.NewService(cfg, providers)
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]string{}
	operationIDs := map[string]string{}
	for _, c := range entries {
		req := core.CreateSandboxRequest{ActorID: "tester", ProjectID: c.Projects[0], ConnectionID: c.ID, TemplateVersion: "v1", IdempotencyKey: "001"}
		result, err := s.CreateSandbox(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		expected[c.ID] = result.Sandbox.ID
		operationIDs[c.ID] = result.Operation.ID
	}
	// Simulate a restart: rebuild providers and the service from disk.
	providers, err = configuredStore(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	s, err = core.NewService(cfg, providers)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); worker.Run(ctx, s, time.Millisecond*10) }()
	defer func() { cancel(); <-done }()
	// An executing lease is not "pending" work, so also wait for each
	// operation to reach a terminal state before asserting on inventory.
	for _, c := range entries {
		for {
			op, err := s.GetOperationForProject("tester", c.Projects[0], operationIDs[c.ID], true)
			if err != nil {
				t.Fatal(err)
			}
			if op.State == core.OperationSucceeded || op.State == core.OperationFailed {
				if op.State != core.OperationSucceeded {
					t.Fatalf("%s create did not succeed: %+v", c.ID, op)
				}
				break
			}
			select {
			case <-ctx.Done():
				t.Fatal("recovery timed out")
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	for _, c := range entries {
		snap, err := s.SyncInventory(ctx, c.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.Items) != 1 || !snap.Items[0].Managed || snap.Items[0].SandboxID != expected[c.ID] {
			t.Fatalf("%s snapshot: %+v", c.ID, snap)
		}
	}
	if _, err := s.SyncInventory(ctx, "wrong"); err == nil {
		t.Fatal("unconfigured backend accepted")
	}
}

// Env-configured connections must not be persisted into the runtime registry,
// and a runtime connection survives the restart with its grants.
func TestRuntimeConnectionSurvivesRestartAlongsideEnvConnections(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	entries := []connectionConfig{{ID: "east", Type: "fixture", Path: filepath.Join(dir, "east"), Projects: []string{"alpha"}}}
	raw, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BOXPLANE_CONNECTIONS", string(raw))
	providers, err := configuredStore(statePath)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := providers.Add(connections.Record{ID: "api-team", Type: "fixture", Path: filepath.Join(dir, "api-fixture")})
	if err != nil {
		t.Fatal(err)
	}
	if rec.ID != "api-team" {
		t.Fatalf("record=%+v", rec)
	}
	if err := providers.Grant("alpha", "api-team"); err != nil {
		t.Fatal(err)
	}
	providers, err = configuredStore(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !providers.HasGrant("alpha", "api-team") {
		t.Fatal("runtime grant lost across restart")
	}
	if _, err := providers.Get("east"); err != nil {
		t.Fatalf("env connection missing after restart: %v", err)
	}
	if err := providers.Remove("east"); err == nil {
		t.Fatal("env connection must not be removable")
	}
}

func TestBootstrapAdminSeedsOnlyFreshInstall(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "users.json")

	// No bootstrap token: nothing happens, even on a fresh store.
	store, err := users.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := bootstrapAdmin(store); err != nil {
		t.Fatal(err)
	}
	if recs := store.List(); len(recs) != 0 {
		t.Fatalf("unexpected users: %+v", recs)
	}

	// Fresh install: the configured token becomes the operator credential.
	t.Setenv("BOXPLANE_BOOTSTRAP_TOKEN", "install-secret")
	t.Setenv("BOXPLANE_BOOTSTRAP_ACTOR_ID", "root-admin")
	if err := bootstrapAdmin(store); err != nil {
		t.Fatal(err)
	}
	rec, ok := store.PrincipalByToken("install-secret")
	if !ok || rec.ActorID != "root-admin" || rec.Role != "operator" {
		t.Fatalf("bootstrap resolve=%+v ok=%v", rec, ok)
	}

	// Every later run is a no-op, even with a different token.
	t.Setenv("BOXPLANE_BOOTSTRAP_TOKEN", "attacker-secret")
	t.Setenv("BOXPLANE_BOOTSTRAP_ACTOR_ID", "attacker")
	if err := bootstrapAdmin(store); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.PrincipalByToken("attacker-secret"); ok {
		t.Fatal("bootstrap must not run once any user exists")
	}

	// The default actor ID is "admin".
	s2, err := users.Open(filepath.Join(t.TempDir(), "users.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BOXPLANE_BOOTSTRAP_TOKEN", "fresh-secret")
	t.Setenv("BOXPLANE_BOOTSTRAP_ACTOR_ID", "")
	if err := bootstrapAdmin(s2); err != nil {
		t.Fatal(err)
	}
	rec, ok = s2.PrincipalByToken("fresh-secret")
	if !ok || rec.ActorID != "admin" {
		t.Fatalf("default actor resolve=%+v ok=%v", rec, ok)
	}
}
