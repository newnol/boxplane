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
	ErrTokenLimit  = errors.New("active token limit reached")
)

// MaxActiveTokens caps the unrevoked, unexpired credentials one user may hold.
const MaxActiveTokens = 20

// Record is one managed principal. JSON field names are the public API
// contract and mirror httpapi.Principal.
type Record struct {
	ActorID     string              `json:"actorId"`
	Role        string              `json:"role"` // member | operator
	Projects    map[string]string   `json:"projects"`
	Connections map[string][]string `json:"connections,omitempty"`
	Source      string              `json:"source"`
	// DisabledAt is non-zero while the user is suspended: their tokens stop
	// resolving immediately until an operator re-enables the account.
	DisabledAt time.Time `json:"disabledAt,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

// Token is one bearer credential. Hash is the SHA-256 of the plaintext and
// is never exposed through the API (httpapi maps to a view without it).
// ExpiresAt is zero for non-expiring tokens; LastUsedAt records the most
// recent successful authentication.
type Token struct {
	ID         string    `json:"id"`
	Name       string    `json:"name,omitempty"`
	Hash       string    `json:"hash"`
	CreatedAt  time.Time `json:"createdAt"`
	ExpiresAt  time.Time `json:"expiresAt,omitempty"`
	LastUsedAt time.Time `json:"lastUsedAt,omitempty"`
	RevokedAt  time.Time `json:"revokedAt,omitempty"`
}

// Expired reports whether the token's expiry has passed. Revocation is
// reported separately through RevokedAt.
func (t Token) Expired() bool { return expired(t) }

// Store owns Boxplane's runtime user registry.
type Store struct {
	mu     sync.Mutex
	path   string
	users  map[string]Record
	tokens map[string][]Token // actorID -> tokens (newest first)
	index  map[string]string  // token hash -> actorID
	// lastUsedPersist throttles how often LastUsedAt updates hit the disk:
	// authentication stays cheap while usage metadata remains durable.
	lastUsedPersist  time.Time
	lastUsedInterval time.Duration
}

type diskFile struct {
	Users  map[string]Record  `json:"users"`
	Tokens map[string][]Token `json:"tokens"`
}

// Open loads persisted users from path. A missing file is not an error; the
// file is created on the first change.
func Open(path string) (*Store, error) {
	s := &Store{path: path, users: map[string]Record{}, tokens: map[string][]Token{}, index: map[string]string{}, lastUsedInterval: time.Minute}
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
			// Skip duplicate active hashes instead of failing the whole load,
			// and drop credentials already expired on disk.
			if t.RevokedAt.IsZero() {
				if expired(t) {
					continue
				}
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
	rec.DisabledAt = old.DisabledAt // disable/enable goes through SetDisabled, not Update
	rec.UpdatedAt = time.Now().UTC()
	s.users[actorID] = rec
	return rec, s.persistLocked()
}

// SetDisabled suspends or re-enables an account. A disabled user's tokens
// stop resolving immediately and resume when the account is re-enabled.
func (s *Store) SetDisabled(actorID string, disabled bool) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	actorID = strings.TrimSpace(actorID)
	rec, ok := s.users[actorID]
	if !ok {
		return Record{}, ErrNotFound
	}
	now := time.Now().UTC()
	if disabled {
		rec.DisabledAt = now
	} else {
		rec.DisabledAt = time.Time{}
	}
	rec.UpdatedAt = now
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

// IssueToken mints one bearer credential. A positive ttl adds an expiry; a
// zero ttl mints a non-expiring token. The plaintext is returned exactly
// once; only its hash is stored. The number of active (unrevoked, unexpired)
// credentials per user is capped at MaxActiveTokens.
func (s *Store) IssueToken(actorID, name string, ttl time.Duration) (string, Token, error) {
	if ttl < 0 {
		return "", Token{}, fmt.Errorf("%w: ttl must be positive", ErrInvalid)
	}
	actorID = strings.TrimSpace(actorID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[actorID]; !ok {
		return "", Token{}, ErrNotFound
	}
	if s.activeLocked(actorID) >= MaxActiveTokens {
		return "", Token{}, ErrTokenLimit
	}
	plaintext := newToken()
	hash := hashToken(plaintext)
	if _, dup := s.index[hash]; dup {
		return "", Token{}, ErrTokenExists
	}
	now := time.Now().UTC()
	tok := Token{ID: "tok_" + newHex(8), Name: strings.TrimSpace(name), Hash: hash, CreatedAt: now}
	if ttl > 0 {
		tok.ExpiresAt = now.Add(ttl)
	}
	s.tokens[actorID] = append([]Token{tok}, s.tokens[actorID]...)
	s.index[hash] = actorID
	return plaintext, tok, s.persistLocked()
}

// activeLocked counts unrevoked, unexpired tokens; the store lock must be held.
func (s *Store) activeLocked(actorID string) int {
	n := 0
	for _, t := range s.tokens[actorID] {
		if t.RevokedAt.IsZero() && !expired(t) {
			n++
		}
	}
	return n
}

// ActiveTokens reports how many usable credentials the user currently holds.
func (s *Store) ActiveTokens(actorID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeLocked(strings.TrimSpace(actorID))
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

// PrincipalByToken resolves a bearer credential to its user, if it is
// active: not revoked, not expired, and the account not disabled. A
// successful resolve refreshes the token's LastUsedAt, persisted at most
// once per interval so authentication stays cheap.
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
	if !ok || !rec.DisabledAt.IsZero() {
		return Record{}, false
	}
	now := time.Now().UTC()
	list := s.tokens[actorID]
	for i, t := range list {
		if t.Hash != hash {
			continue
		}
		if t.RevokedAt.IsZero() && expiredAt(t, now) {
			// Expiry is also enforced at resolve time so credentials minted
			// before a restart cannot outlive their ttl.
			delete(s.index, hash)
			list = append(list[:i], list[i+1:]...)
			s.tokens[actorID] = list
			_ = s.persistLocked()
			return Record{}, false
		}
		if t.LastUsedAt.IsZero() || now.Sub(t.LastUsedAt) >= s.lastUsedInterval {
			list[i].LastUsedAt = now
			s.tokens[actorID] = list
			if s.path != "" && (s.lastUsedPersist.IsZero() || now.Sub(s.lastUsedPersist) >= s.lastUsedInterval) {
				s.lastUsedPersist = now
				_ = s.persistLocked()
			}
		}
		break
	}
	return rec, true
}

// Bootstrap seeds the first operator on a fresh install. It is a no-op when
// any user already exists, so it can run on every start. The given token
// becomes the operator's bearer credential; only its hash is stored.
func (s *Store) Bootstrap(actorID, token string) (Record, bool, error) {
	actorID = strings.TrimSpace(actorID)
	if actorID == "" {
		return Record{}, false, fmt.Errorf("%w: actorId is required", ErrInvalid)
	}
	if strings.TrimSpace(token) == "" {
		return Record{}, false, fmt.Errorf("%w: bootstrap token is required", ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.users) > 0 {
		return Record{}, false, nil
	}
	now := time.Now().UTC()
	rec := Record{ActorID: actorID, Role: "operator", Projects: map[string]string{}, Source: "api", CreatedAt: now, UpdatedAt: now}
	s.users[actorID] = rec
	hash := hashToken(token)
	if _, dup := s.index[hash]; dup {
		delete(s.users, actorID)
		return Record{}, false, ErrTokenExists
	}
	tok := Token{ID: "tok_" + newHex(8), Name: "bootstrap", Hash: hash, CreatedAt: now}
	s.tokens[actorID] = []Token{tok}
	s.index[hash] = actorID
	return rec, true, s.persistLocked()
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

// expired reports whether a token's expiry has passed relative to now.
func expiredAt(t Token, now time.Time) bool {
	return !t.ExpiresAt.IsZero() && !now.Before(t.ExpiresAt)
}

func expired(t Token) bool { return expiredAt(t, time.Now().UTC()) }

func newHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString([]byte(fmt.Sprintf("%x", time.Now().UnixNano())))[:n*2]
	}
	return hex.EncodeToString(b)
}
