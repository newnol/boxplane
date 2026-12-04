package users

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateIssueTokenResolveRevokeAndRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "users.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := s.Create(Record{ActorID: "alice", Role: "member", Projects: map[string]string{"demo": "member"}})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Source != "api" || rec.CreatedAt.IsZero() {
		t.Fatalf("record=%+v", rec)
	}
	if _, err := s.Create(Record{ActorID: "alice", Role: "member"}); err == nil {
		t.Fatal("duplicate actorId must conflict")
	}
	plaintext, tok, err := s.IssueToken("alice", "laptop")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(plaintext, "bpx_") || tok.ID == "" || tok.Hash == hashToken(plaintext) == false {
		t.Fatalf("token=%q tok=%+v", plaintext, tok)
	}
	got, ok := s.PrincipalByToken(plaintext)
	if !ok || got.ActorID != "alice" || got.Projects["demo"] != "member" {
		t.Fatalf("resolve=%+v ok=%v", got, ok)
	}
	if _, ok := s.PrincipalByToken("bpx_wrong"); ok {
		t.Fatal("wrong token resolved")
	}
	// The store keeps only hashes; the plaintext must not appear on disk.
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), plaintext) {
		t.Fatal("plaintext token persisted")
	}
	if err := s.RevokeToken("alice", tok.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeToken("alice", tok.ID); err != nil {
		t.Fatalf("idempotent revoke: %v", err)
	}
	if _, ok := s.PrincipalByToken(plaintext); ok {
		t.Fatal("revoked token still resolves")
	}
	// A second token survives the restart; the revoked one stays dead.
	second, tok2, err := s.IssueToken("alice", "ci")
	if err != nil {
		t.Fatal(err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s2.PrincipalByToken(second); !ok {
		t.Fatal("active token lost across restart")
	}
	if _, ok := s2.PrincipalByToken(plaintext); ok {
		t.Fatal("revoked token resurrected across restart")
	}
	if err := s2.RevokeToken("alice", tok2.ID); err != nil {
		t.Fatalf("revoke after restart: %v", err)
	}
}

func TestUpdateDeleteAndValidation(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "users.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(Record{ActorID: "bob", Role: "wizard"}); err == nil {
		t.Fatal("invalid role must fail")
	}
	if _, err := s.Create(Record{Role: "member"}); err == nil {
		t.Fatal("missing actorId must fail")
	}
	if _, err := s.Create(Record{ActorID: "bob", Role: "member", Projects: map[string]string{"demo": "member"}}); err != nil {
		t.Fatal(err)
	}
	upd, err := s.Update("bob", Record{Role: "operator", Projects: map[string]string{"demo": "operator"}})
	if err != nil {
		t.Fatal(err)
	}
	if upd.Role != "operator" || upd.CreatedAt.IsZero() {
		t.Fatalf("update=%+v", upd)
	}
	if _, err := s.Update("nobody", Record{Role: "member"}); err == nil {
		t.Fatal("updating a missing user must fail")
	}
	tok, _, err := s.IssueToken("bob", "t")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.PrincipalByToken(tok); !ok {
		t.Fatal("token before delete")
	}
	if err := s.Delete("bob"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("bob"); err == nil {
		t.Fatal("deleting twice must fail")
	}
	if _, ok := s.PrincipalByToken(tok); ok {
		t.Fatal("token outlived its user")
	}
	if err := s.Delete("ghost"); err == nil {
		t.Fatal("deleting a missing user must fail")
	}
}
