// Package users owns Boxplane's runtime user registry: principals created
// by operators through the API, their bearer tokens and project membership.
// Tokens are high-entropy random strings; only their SHA-256 hashes are
// persisted, so a leaked users.json does not leak credentials.
package users

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrNotFound    = errors.New("user not found")
	ErrConflict    = errors.New("actorId already exists")
	ErrInvalid     = errors.New("invalid user record")
	ErrTokenExists = errors.New("token already exists")
)

// Record is one managed principal. JSON field names are the public API
// contract and mirror httpapi.Principal.
type Record struct {
	ActorID     string              `json:"actorId"`
	Role        string              `json:"role"` // member | operator
	Projects    map[string]string   `json:"projects"`
	Connections map[string][]string `json:"connections,omitempty"`
	Source      string              `json:"source"`
	CreatedAt   time.Time           `json:"createdAt"`
	UpdatedAt   time.Time           `json:"updatedAt"`
}

// Token is one bearer credential. Hash is the SHA-256 of the plaintext and
// is never exposed through the API (httpapi maps to a view without it).
type Token struct {
	ID        string    `json:"id"`
	Name      string    `json:"name,omitempty"`
	Hash      string    `json:"hash"`
	CreatedAt time.Time `json:"createdAt"`
	RevokedAt time.Time `json:"revokedAt,omitempty"`
}

type Store struct {
	mu     sync.Mutex
	path   string
	users  map[string]Record
	tokens map[string][]Token // actorID -> tokens (newest first)
	index  map[string]string  // token hash -> actorID
}

type diskFile struct {
	Users  map[string]Record  `json:"users"`
	Tokens map[string][]Token `json:"tokens"`
}

// Open loads persisted users from path. A missing file is not an error; the
// file is created on the first change.
func Open(path string) (*Store, error) {
	s := &Store{path: path, users: map[string]Record{}, tokens: map[string][]Token{}, index: map[string]string{}}
	if path == "" {
		return s, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return s, nil
	}
	if err := s.load(b); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) load(b []byte) error {
	var f diskFile
	if err := json.Unmarshal(b, &f); err != nil {
		return fmt.Errorf("users: decode %s: %w", s.path, err)
	}
	s.loadUsers(f.Users)
	s.loadTokens(f.Tokens)
	return nil
}

func (s *Store) loadUsers(records map[string]Record) {
	for id, rec := range records {
		if id == "" || rec.ActorID == "" {
			continue
		}
		if rec.Source == "" {
			rec.Source = "api"
		}
		s.users[rec.ActorID] = rec
	}
}

func (s *Store) loadTokens(tokens map[string][]Token) {
	for actor, list := range tokens {
		if _, ok := s.users[actor]; !ok {
			continue
		}
		kept := make([]Token, 0, len(list))
		for _, t := range list {
			// Skip duplicate active hashes instead of failing the whole load.
			if t.RevokedAt.IsZero() {
				if _, dup := s.index[t.Hash]; dup {
					continue
				}
				s.index[t.Hash] = actor
			}
			kept = append(kept, t)
		}
		s.tokens[actor] = kept
	}
}

func validate(rec Record) error {
	rec.ActorID = strings.TrimSpace(rec.ActorID)
	if rec.ActorID == "" {
		return fmt.Errorf("%w: actorId is required", ErrInvalid)
	}
	switch rec.Role {
	case "member", "operator":
	default:
		return fmt.Errorf("%w: role must be member or operator", ErrInvalid)
	}
	for project, role := range rec.Projects {
		if strings.TrimSpace(project) == "" {
			return fmt.Errorf("%w: empty project ID", ErrInvalid)
		}
		switch role {
		case "member", "operator":
		default:
			return fmt.Errorf("%w: project %s role must be member or operator", ErrInvalid, project)
		}
	}
	return nil
}

// Create persists a new user. An existing actorId is ErrConflict.
func (s *Store) Create(rec Record) (Record, error) {
	rec.ActorID = strings.TrimSpace(rec.ActorID)
	if err := validate(rec); err != nil {
		return Record{}, err
	}
	now := time.Now().UTC()
	rec.Source = "api"
	rec.CreatedAt = now
	rec.UpdatedAt = now
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[rec.ActorID]; ok {
		return Record{}, ErrConflict
	}
	s.users[rec.ActorID] = rec
	return rec, s.persistLocked()
}

// Update replaces role, projects and connections of an existing user.
func (s *Store) Update(actorID string, rec Record) (Record, error) {
	actorID = strings.TrimSpace(actorID)
	rec.ActorID = actorID
	if err := validate(rec); err != nil {
		return Record{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, ok := s.users[actorID]
	if !ok {
		return Record{}, ErrNotFound
	}
	rec.Source = old.Source
	rec.CreatedAt = old.CreatedAt
	rec.UpdatedAt = time.Now().UTC()
	s.users[actorID] = rec
	return rec, s.persistLocked()
}

func (s *Store) Get(actorID string) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.users[strings.TrimSpace(actorID)]
	if !ok {
		return Record{}, ErrNotFound
	}
	return rec, nil
}

func (s *Store) List() []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Record, 0, len(s.users))
	for _, rec := range s.users {
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ActorID < out[j].ActorID })
	return out
}

// Delete removes a user and revokes every token issued to them.
func (s *Store) Delete(actorID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	actorID = strings.TrimSpace(actorID)
	if _, ok := s.users[actorID]; !ok {
		return ErrNotFound
	}
	for _, t := range s.tokens[actorID] {
		if t.RevokedAt.IsZero() {
			delete(s.index, t.Hash)
		}
	}
	delete(s.users, actorID)
	delete(s.tokens, actorID)
	return s.persistLocked()
}

// Tokens lists the credentials of one user, newest first.
func (s *Store) Tokens(actorID string) ([]Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[strings.TrimSpace(actorID)]; !ok {
		return nil, ErrNotFound
	}
	return append([]Token(nil), s.tokens[strings.TrimSpace(actorID)]...), nil
}

// IssueToken mints one bearer credential. The plaintext is returned exactly
// once; only its hash is stored.
func (s *Store) IssueToken(actorID, name string) (string, Token, error) {
	actorID = strings.TrimSpace(actorID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[actorID]; !ok {
		return "", Token{}, ErrNotFound
	}
	plaintext := newToken()
	hash := hashToken(plaintext)
	if _, dup := s.index[hash]; dup {
		return "", Token{}, ErrTokenExists
	}
	tok := Token{ID: "tok_" + newHex(8), Name: strings.TrimSpace(name), Hash: hash, CreatedAt: time.Now().UTC()}
	s.tokens[actorID] = append([]Token{tok}, s.tokens[actorID]...)
	s.index[hash] = actorID
	return plaintext, tok, s.persistLocked()
}

// RevokeToken retires one credential. Idempotent for already-revoked tokens.
func (s *Store) RevokeToken(actorID, tokenID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	actorID = strings.TrimSpace(actorID)
	if _, ok := s.users[actorID]; !ok {
		return ErrNotFound
	}
	list := s.tokens[actorID]
	for i, t := range list {
		if t.ID != tokenID {
			continue
		}
		if t.RevokedAt.IsZero() {
			list[i].RevokedAt = time.Now().UTC()
			delete(s.index, t.Hash)
			s.tokens[actorID] = list
			return s.persistLocked()
		}
		return nil
	}
	return ErrNotFound
}

// PrincipalByToken resolves a bearer credential to its user, if active.
func (s *Store) PrincipalByToken(token string) (Record, bool) {
	if strings.TrimSpace(token) == "" {
		return Record{}, false
	}
	hash := hashToken(token)
	s.mu.Lock()
	defer s.mu.Unlock()
	actorID, ok := s.index[hash]
	if !ok {
		return Record{}, false
	}
	rec, ok := s.users[actorID]
	return rec, ok
}

func (s *Store) persistLocked() error {
	if s.path == "" {
		return nil
	}
	f := diskFile{Users: map[string]Record{}, Tokens: map[string][]Token{}}
	for id, rec := range s.users {
		f.Users[id] = rec
	}
	for actor, list := range s.tokens {
		if len(list) > 0 {
			f.Tokens[actor] = list
		}
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func newToken() string {
	return "bpx_" + newHex(24)
}

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func newHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString([]byte(fmt.Sprintf("%x", time.Now().UnixNano())))[:n*2]
	}
	return hex.EncodeToString(b)
}
