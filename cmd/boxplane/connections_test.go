package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/newnol/boxplane/internal/core"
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
	routes, _, err := configuredProviders()
	if err != nil {
		t.Fatal(err)
	}
	cfg := core.Config{StorePath: filepath.Join(dir, "state")}
	s, err := core.NewService(cfg, routes)
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]string{}
	for _, c := range entries {
		req := core.CreateSandboxRequest{ActorID: "tester", ProjectID: c.Projects[0], ConnectionID: c.ID, TemplateVersion: "v1", IdempotencyKey: "001"}
		result, err := s.CreateSandbox(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		expected[c.ID] = result.Sandbox.ID
	}
	routes, _, err = configuredProviders()
	if err != nil {
		t.Fatal(err)
	}
	s, err = core.NewService(cfg, routes)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); worker.Run(ctx, s, time.Millisecond*10) }()
	defer func() { cancel(); <-done }()
	for len(s.PendingOperations()) > 0 {
		select {
		case <-ctx.Done():
			t.Fatal("recovery timed out")
		case <-time.After(10 * time.Millisecond):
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
