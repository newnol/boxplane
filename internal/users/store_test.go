package users

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
	plaintext, tok, err := s.IssueToken("alice", "laptop", 0)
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
	second, tok2, err := s.IssueToken("alice", "ci", 0)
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
	tok, _, err := s.IssueToken("bob", "t", 0)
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

func TestTokenExpiry(t *testing.T) {
	for _, tt := range []struct {
		name   string
		ttl    time.Duration
		expiry bool // want ExpiresAt set
		err    bool
	}{{
		name: "no ttl mints a non-expiring token",
		ttl:  0,
	}, {
		name:   "positive ttl sets an expiry",
		ttl:    time.Hour,
		expiry: true,
	}, {
		name: "negative ttl is invalid",
		ttl:  -time.Second,
		err:  true,
	}} {
		t.Run(tt.name, func(t *testing.T) {
			s, err := Open(filepath.Join(t.TempDir(), "users.json"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Create(Record{ActorID: "alice", Role: "member"}); err != nil {
				t.Fatal(err)
			}
			plaintext, tok, err := s.IssueToken("alice", "t", tt.ttl)
			if tt.err {
				if err == nil || !errors.Is(err, ErrInvalid) {
					t.Fatalf("want ErrInvalid, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := !tok.ExpiresAt.IsZero(); got != tt.expiry {
				t.Fatalf("ExpiresAt=%v want set=%v", tok.ExpiresAt, tt.expiry)
			}
			if _, ok := s.PrincipalByToken(plaintext); !ok {
				t.Fatal("fresh token must resolve")
			}
		})
	}

	// An expired token stops resolving immediately, frees its active slot and
	// stays dead across a restart.
	dir := t.TempDir()
	path := filepath.Join(dir, "users.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(Record{ActorID: "alice", Role: "member"}); err != nil {
		t.Fatal(err)
	}
	plaintext, _, err := s.IssueToken("alice", "flash", time.Nanosecond)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if _, ok := s.PrincipalByToken(plaintext); ok {
		t.Fatal("expired token must not resolve")
	}
	if s.ActiveTokens("alice") != 0 {
		t.Fatal("expired token must not count as active")
	}
	// The failed resolve prunes the dead credential from the listing too.
	tokens, err := s.Tokens("alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 0 {
		t.Fatalf("expired token must be pruned after use: %+v", tokens)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s2.PrincipalByToken(plaintext); ok {
		t.Fatal("expired token must stay dead across restart")
	}
	tokens, err = s2.Tokens("alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 0 {
		t.Fatalf("expired token must be pruned on load: %+v", tokens)
	}
}

func TestActiveTokenLimit(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "users.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(Record{ActorID: "alice", Role: "member"}); err != nil {
		t.Fatal(err)
	}
	first := ""
	firstID := ""
	for i := 0; i < MaxActiveTokens; i++ {
		plaintext, tok, err := s.IssueToken("alice", "t", 0)
		if err != nil {
			t.Fatalf("issue %d: %v", i, err)
		}
		if i == 0 {
			first = plaintext
			firstID = tok.ID
		}
	}
	if _, _, err := s.IssueToken("alice", "one too many", 0); !errors.Is(err, ErrTokenLimit) {
		t.Fatalf("want ErrTokenLimit, got %v", err)
	}
	// Revoking frees the slot again.
	if err := s.RevokeToken("alice", firstID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.IssueToken("alice", "replacement", 0); err != nil {
		t.Fatalf("issue after revoke: %v", err)
	}
	if _, ok := s.PrincipalByToken(first); ok {
		t.Fatal("revoked token must not resolve")
	}
}

func TestDisableEnableBlocksAuthAndSurvivesUpdate(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "users.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(Record{ActorID: "alice", Role: "member", Projects: map[string]string{"demo": "member"}}); err != nil {
		t.Fatal(err)
	}
	plaintext, _, err := s.IssueToken("alice", "laptop", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.PrincipalByToken(plaintext); !ok {
		t.Fatal("token must resolve before disable")
	}
	rec, err := s.SetDisabled("alice", true)
	if err != nil {
		t.Fatal(err)
	}
	if rec.DisabledAt.IsZero() {
		t.Fatal("DisabledAt must be set")
	}
	if _, ok := s.PrincipalByToken(plaintext); ok {
		t.Fatal("disabled user's token must stop resolving immediately")
	}
	// Update is an edit of role/projects, not a re-enable.
	if _, err := s.Update("alice", Record{Role: "member", Projects: map[string]string{"demo": "operator"}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.PrincipalByToken(plaintext); ok {
		t.Fatal("update must not re-enable a disabled user")
	}
	rec, err = s.SetDisabled("alice", false)
	if err != nil {
		t.Fatal(err)
	}
	if !rec.DisabledAt.IsZero() {
		t.Fatal("DisabledAt must be cleared")
	}
	if _, ok := s.PrincipalByToken(plaintext); !ok {
		t.Fatal("re-enabled user's token must resolve again")
	}
	if _, err := s.SetDisabled("ghost", true); err == nil {
		t.Fatal("disabling a missing user must fail")
	}
}

func TestLastUsedRecordedOnResolve(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// Persist every resolve for the test.
	s.lastUsedInterval = 0
	if _, err := s.Create(Record{ActorID: "alice", Role: "member"}); err != nil {
		t.Fatal(err)
	}
	plaintext, tok, err := s.IssueToken("alice", "laptop", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !tok.LastUsedAt.IsZero() {
		t.Fatal("a fresh token has no last use yet")
	}
	if _, ok := s.PrincipalByToken(plaintext); !ok {
		t.Fatal("resolve failed")
	}
	tokens, err := s.Tokens("alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 1 || tokens[0].LastUsedAt.IsZero() {
		t.Fatalf("lastUsedAt not recorded: %+v", tokens)
	}
	// The metadata is durable.
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	tokens, err = s2.Tokens("alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 1 || tokens[0].LastUsedAt.IsZero() {
		t.Fatalf("lastUsedAt lost across restart: %+v", tokens)
	}
}

func TestBootstrapSeedsFirstOperatorOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name   string
		actor  string
		token  string
		err    bool
		created bool
	}{{
		name: "empty actor is invalid",
		err:  true,
	}, {
		name:  "empty token is invalid",
		actor: "admin",
		err:   true,
	}, {
		name:   "fresh store creates the operator",
		actor:  "admin",
		token:  "bootstrap-secret",
		created: true,
	}} {
		t.Run(tt.name, func(t *testing.T) {
			_, created, err := s.Bootstrap(tt.actor, tt.token)
			if tt.err {
				if err == nil || !errors.Is(err, ErrInvalid) {
					t.Fatalf("want ErrInvalid, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if created != tt.created {
				t.Fatalf("created=%v want %v", created, tt.created)
			}
		})
	}
	// The bootstrap credential authenticates as the operator.
	rec, ok := s.PrincipalByToken("bootstrap-secret")
	if !ok || rec.ActorID != "admin" || rec.Role != "operator" {
		t.Fatalf("resolve=%+v ok=%v", rec, ok)
	}
	// Only the hash is persisted.
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "bootstrap-secret") {
		t.Fatal("bootstrap plaintext persisted")
	}
	// A second run, even with a different token, changes nothing.
	_, created, err := s.Bootstrap("intruder", "intruder-secret")
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Fatal("bootstrap must not run once any user exists")
	}
	if _, ok := s.PrincipalByToken("intruder-secret"); ok {
		t.Fatal("intruder bootstrap token must not resolve")
	}
}
