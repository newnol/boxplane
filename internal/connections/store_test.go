package connections

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/newnol/boxplane/internal/core"
	"github.com/newnol/boxplane/internal/providers"
)

// fixtureFactory builds file-backed fixtures so tests exercise the real
// provider path without network I/O.
func fixtureFactory(t *testing.T) Factory {
	t.Helper()
	return func(rec Record, token string, getenv func(string) string) (core.Provider, []string, error) {
		if rec.Type != "fixture" {
			return nil, nil, ErrInvalidSpec
		}
		if rec.Path == "" {
			return nil, nil, ErrInvalidSpec
		}
		p, err := providers.NewFileFixture(rec.Path)
		if err != nil {
			return nil, nil, err
		}
		return p, []string{"create", "lookup", "delete", "start", "stop", "resume"}, nil
	}
}

func openStore(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path, os.Getenv, fixtureFactory(t))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAddPersistsGrantsAndSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "connections.json")
	s := openStore(t, path)
	rec, err := s.Add(Record{ID: "team", Type: "fixture", Path: filepath.Join(dir, "f.json"), Projects: []string{"demo"}})
	if err != nil {
		t.Fatal(err)
	}
	if rec.ID != "team" || rec.Source != SourceAPI || rec.Status != "configured" {
		t.Fatalf("record=%+v", rec)
	}
	if err := s.Grant("demo", "team"); err != nil {
		t.Fatal(err)
	}
	if err := s.Grant("demo", "team"); err != nil { // idempotent
		t.Fatal(err)
	}
	if !s.HasGrant("demo", "team") {
		t.Fatal("grant missing")
	}
	// Reopen: the runtime connection, its grant and its provider survive.
	s2 := openStore(t, path)
	got, err := s2.Get("team")
	if err != nil {
		t.Fatal(err)
	}
	if !s2.HasGrant("demo", "team") || got.Source != SourceAPI {
		t.Fatalf("reopened record=%+v", got)
	}
	ctx := core.WithConnection(context.Background(), "team")
	if _, err := s2.Capabilities(ctx); err != nil {
		t.Fatalf("lazy provider rebuild: %v", err)
	}
}

func TestAddConflictAndIdempotency(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, filepath.Join(dir, "connections.json"))
	base := Record{ID: "team", Type: "fixture", Path: filepath.Join(dir, "f.json")}
	if _, err := s.Add(base); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(base); err != nil { // same payload: idempotent
		t.Fatalf("idempotent add: %v", err)
	}
	other := base
	other.Path = filepath.Join(dir, "other.json")
	if _, err := s.Add(other); err == nil {
		t.Fatal("expected conflict for different payload")
	}
	if _, err := s.Add(Record{Type: "fixture", Path: filepath.Join(dir, "g.json")}); err != nil {
		t.Fatalf("generated ID add: %v", err)
	}
}

func TestEnvConnectionsAreNotRemovableAndNotPersisted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "connections.json")
	s := openStore(t, path)
	if err := s.RegisterEnv(Record{ID: "lab-a", Type: "fixture", Path: filepath.Join(dir, "a.json")}); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove("lab-a"); err == nil {
		t.Fatal("env connection must not be removable")
	}
	if _, err := s.Add(Record{ID: "lab-b", Type: "fixture", Path: filepath.Join(dir, "b.json")}); err != nil {
		t.Fatal(err)
	}
	s2 := openStore(t, path)
	if _, err := s2.Get("lab-a"); err == nil {
		t.Fatal("env connection must not be persisted")
	}
	if _, err := s2.Get("lab-b"); err != nil {
		t.Fatalf("api connection lost: %v", err)
	}
}

func TestRevokeRemovesGrantIdempotently(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "connections.json")
	s := openStore(t, path)
	if _, err := s.Add(Record{ID: "team", Type: "fixture", Path: filepath.Join(dir, "f.json")}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"demo", "staging"} {
		if err := s.Grant(p, "team"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Revoke("demo", "team"); err != nil {
		t.Fatal(err)
	}
	if err := s.Revoke("demo", "team"); err != nil {
		t.Fatalf("idempotent revoke: %v", err)
	}
	if s.HasGrant("demo", "team") || !s.HasGrant("staging", "team") {
		t.Fatal("unexpected grants after revoke")
	}
}

func TestRouterDispatchesByConnectionID(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, filepath.Join(dir, "connections.json"))
	if err := s.RegisterEnv(Record{ID: "lab-a", Type: "fixture", Path: filepath.Join(dir, "a.json")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(Record{ID: "lab-b", Type: "fixture", Path: filepath.Join(dir, "b.json")}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"lab-a", "lab-b"} {
		ctx := core.WithConnection(context.Background(), id)
		created, err := s.Create(ctx, core.ProviderCreateRequest{OperationID: "op-1", SandboxID: "sbx-1", TemplateVersion: "v1"})
		if err != nil {
			t.Fatalf("%s create: %v", id, err)
		}
		if created.NativeID == "" {
			t.Fatalf("%s: no native ID", id)
		}
	}
	ctx := core.WithConnection(context.Background(), "missing")
	if _, err := s.Create(ctx, core.ProviderCreateRequest{OperationID: "op-2", SandboxID: "sbx-2", TemplateVersion: "v1"}); err == nil {
		t.Fatal("unknown connection must fail")
	}
}

func TestTestExercisesProviderWithoutPersisting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "connections.json")
	s := openStore(t, path)
	res, err := s.Test(context.Background(), Record{Type: "fixture", Path: filepath.Join(dir, "f.json")}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Steps) != 3 || res.Steps[2].Status != "pass" {
		t.Fatalf("result=%+v", res)
	}
	if len(s.List()) != 0 {
		t.Fatal("test must not persist a connection")
	}
	if _, err := s.Test(context.Background(), Record{Type: "bogus", Path: "x"}, ""); err == nil {
		t.Fatal("invalid type must fail")
	}
}
