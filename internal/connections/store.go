// Package connections owns Boxplane's runtime provider connection registry:
// records added by operators through the API, their project grants, durable
// persistence, and provider construction through an injected factory. The
// Store also routes core.Provider calls by connection ID, so the control plane
// dispatches to connections that did not exist at process start.
//
// Secrets are never persisted. Records reference credentials through the name
// of an environment variable (TokenEnv); the value is resolved at provider
// construction time by the injected getenv function.
package connections

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/newnol/boxplane/internal/core"
	"github.com/newnol/boxplane/internal/dockercloud"
)

var (
	ErrNotFound    = errors.New("connection not found")
	ErrConflict    = errors.New("connection ID already exists with a different configuration")
	ErrEnvManaged  = errors.New("connection is managed by server configuration and cannot be removed through the API")
	ErrInvalidSpec = errors.New("invalid connection configuration")
)

const (
	SourceEnv = "env" // connection registered from server configuration
	SourceAPI = "api" // connection added by an operator at runtime
)

// Resources mirrors the Docker Cloud create-time sizing contract.
type Resources = dockercloud.Resources

// Record is the durable configuration of one provider connection. JSON field
// names are the public API contract.
type Record struct {
	ID                string               `json:"id"`
	Name              string               `json:"name"`
	Type              string               `json:"type"`
	URL               string               `json:"url,omitempty"`
	TokenEnv          string               `json:"tokenEnv,omitempty"`
	Path              string               `json:"path,omitempty"`
	ProviderProjectID string               `json:"projectID,omitempty"`
	Templates         map[string]string    `json:"templates,omitempty"`
	Resources         map[string]Resources `json:"resources,omitempty"`
	// Projects scopes the connection to these projects; empty means any
	// granted project may use it.
	Projects []string `json:"projects,omitempty"`
	// Grants lists projects explicitly granted this connection by operators.
	Grants        []string  `json:"grants,omitempty"`
	Source        string    `json:"source"`
	Status        string    `json:"status"`
	StatusMessage string    `json:"statusMessage,omitempty"`
	Capabilities  []string  `json:"capabilities,omitempty"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// Factory builds a live provider from a record. Token is an optional
// caller-supplied secret used for connection testing; when empty the factory
// resolves TokenEnv through getenv. It returns the provider and the
// capabilities the type advertises without contacting the provider.
type Factory func(rec Record, token string, getenv func(string) string) (core.Provider, []string, error)

type Store struct {
	mu        sync.Mutex
	path      string
	getenv    func(string) string
	factory   Factory
	records   map[string]Record
	providers map[string]core.Provider
}

type diskFile struct {
	Connections []Record `json:"connections"`
}

// Open loads persisted runtime connections from path. The file is created on
// first persist; a missing file is not an error.
func Open(path string, getenv func(string) string, factory Factory) (*Store, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if factory == nil {
		return nil, errors.New("connections: factory is required")
	}
	s := &Store{path: path, getenv: getenv, factory: factory, records: map[string]Record{}, providers: map[string]core.Provider{}}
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
	var f diskFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("connections: decode %s: %w", path, err)
	}
	for _, rec := range f.Connections {
		if rec.ID == "" || rec.Source != SourceAPI {
			continue
		}
		if rec.Grants == nil {
			rec.Grants = []string{}
		}
		s.records[rec.ID] = rec
	}
	// Persisted providers are rebuilt lazily on first use.
	return s, nil
}

// RegisterEnv adds a connection from server configuration. It is never
// persisted and cannot be removed through the API.
func (s *Store) RegisterEnv(rec Record) error {
	rec.Source = SourceEnv
	rec.Grants = nil
	return s.register(rec, false)
}

// Add persists a new runtime connection. An existing record with the same ID
// and identical configuration is an idempotent no-op; a different
// configuration is ErrConflict. A record without ID gets a generated one.
func (s *Store) Add(rec Record) (Record, error) {
	if rec.ID == "" {
		rec.ID = "conn_" + newHex(8)
	}
	rec.Source = SourceAPI
	rec.Name = trimSpace(rec.Name)
	if rec.Name == "" {
		rec.Name = rec.ID
	}
	s.mu.Lock()
	existing, exists := s.records[rec.ID]
	s.mu.Unlock()
	if exists {
		if existing.Source != SourceAPI || !sameConfig(existing, rec) {
			return existing, ErrConflict
		}
		return existing, nil
	}
	if err := s.register(rec, true); err != nil {
		return Record{}, err
	}
	return s.Get(rec.ID)
}

func (s *Store) register(rec Record, persist bool) error {
	rec.Name = trimSpace(rec.Name)
	if rec.Name == "" {
		rec.Name = rec.ID
	}
	provider, caps, err := s.factory(rec, "", s.getenv)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidSpec, err)
	}
	now := time.Now().UTC()
	rec.Status = "configured"
	rec.StatusMessage = ""
	rec.Capabilities = caps
	rec.CreatedAt = now
	rec.UpdatedAt = now
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.records[rec.ID]; ok && persist && old.Source == SourceAPI {
		// Re-registration keeps the original audit fields.
		rec.CreatedAt = old.CreatedAt
		rec.Grants = old.Grants
	}
	if rec.Grants == nil {
		rec.Grants = []string{}
	}
	s.records[rec.ID] = rec
	s.providers[rec.ID] = provider
	if persist {
		return s.persistLocked()
	}
	return nil
}

// persistLocked writes only API-sourced records; env connections live in
// process configuration and are re-registered on every start.
func (s *Store) persistLocked() error {
	if s.path == "" {
		return nil
	}
	out := diskFile{}
	for _, rec := range s.records {
		if rec.Source == SourceAPI {
			out.Connections = append(out.Connections, rec)
		}
	}
	sort.Slice(out.Connections, func(i, j int) bool { return out.Connections[i].ID < out.Connections[j].ID })
	b, err := json.MarshalIndent(out, "", "  ")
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

func (s *Store) Get(id string) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[id]
	if !ok {
		return Record{}, ErrNotFound
	}
	return rec, nil
}

func (s *Store) List() []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Record, 0, len(s.records))
	for _, rec := range s.records {
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Update replaces the editable configuration of a runtime (API-sourced)
// connection and rebuilds its provider. Grants, source and creation time are
// preserved; env-managed connections and unknown IDs are refused.
func (s *Store) Update(id string, rec Record) (Record, error) {
	if id == "" {
		return Record{}, ErrNotFound
	}
	rec.ID = id
	rec.Name = trimSpace(rec.Name)
	if rec.Name == "" {
		rec.Name = id
	}
	provider, caps, err := s.factory(rec, "", s.getenv)
	if err != nil {
		return Record{}, fmt.Errorf("%w: %v", ErrInvalidSpec, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, ok := s.records[id]
	if !ok {
		return Record{}, ErrNotFound
	}
	if old.Source != SourceAPI {
		return Record{}, ErrEnvManaged
	}
	now := time.Now().UTC()
	rec.Source = SourceAPI
	rec.Grants = old.Grants
	if rec.Grants == nil {
		rec.Grants = []string{}
	}
	rec.Status = "configured"
	rec.StatusMessage = ""
	rec.Capabilities = caps
	rec.CreatedAt = old.CreatedAt
	rec.UpdatedAt = now
	s.records[id] = rec
	s.providers[id] = provider
	return rec, s.persistLocked()
}

// Remove deletes a runtime connection. Env-managed connections are refused.
func (s *Store) Remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[id]
	if !ok {
		return ErrNotFound
	}
	if rec.Source != SourceAPI {
		return ErrEnvManaged
	}
	delete(s.records, id)
	delete(s.providers, id)
	return s.persistLocked()
}

// Grant adds project to the connection's grants. Idempotent.
func (s *Store) Grant(project, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[id]
	if !ok {
		return ErrNotFound
	}
	if !contains(rec.Grants, project) {
		rec.Grants = append(rec.Grants, project)
		sort.Strings(rec.Grants)
		rec.UpdatedAt = time.Now().UTC()
		s.records[id] = rec
		if err := s.persistLocked(); err != nil {
			return err
		}
	}
	return nil
}

// Revoke removes a project grant. Idempotent.
func (s *Store) Revoke(project, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[id]
	if !ok {
		return ErrNotFound
	}
	grants := make([]string, 0, len(rec.Grants))
	for _, p := range rec.Grants {
		if p != project {
			grants = append(grants, p)
		}
	}
	if len(grants) != len(rec.Grants) {
		rec.Grants = grants
		rec.UpdatedAt = time.Now().UTC()
		s.records[id] = rec
		if err := s.persistLocked(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) HasGrant(project, id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return contains(s.records[id].Grants, project)
}

// ---- connection testing ----

// TestResult reports each verification step without leaking secrets.
type TestResult struct {
	Steps            []TestStep `json:"steps"`
	Capabilities     []string   `json:"capabilities,omitempty"`
	InventoryItems   int        `json:"inventoryItems"`
	InventoryHasMore bool       `json:"inventoryHasMore"`
}

type TestStep struct {
	Name   string `json:"name"`
	Status string `json:"status"` // pass | fail
	Detail string `json:"detail,omitempty"`
}

// Test builds a transient provider for rec and exercises it. A non-empty
// token overrides the TokenEnv lookup so operators can verify a credential
// before saving its reference. Nothing is persisted or logged.
func (s *Store) Test(ctx context.Context, rec Record, token string) (TestResult, error) {
	res := TestResult{Steps: []TestStep{}}
	fail := func(step, detail string) (TestResult, error) {
		res.Steps = append(res.Steps, TestStep{Name: step, Status: "fail", Detail: detail})
		return res, ErrInvalidSpec
	}
	rec.Name = trimSpace(rec.Name)
	provider, caps, err := s.factory(rec, token, s.getenv)
	if err != nil {
		return fail("configuration", err.Error())
	}
	res.Steps = append(res.Steps, TestStep{Name: "configuration", Status: "pass"})
	if _, err := provider.Capabilities(ctx); err != nil {
		return fail("capabilities", err.Error())
	}
	res.Steps = append(res.Steps, TestStep{Name: "capabilities", Status: "pass"})
	res.Capabilities = caps
	page, err := provider.ListInventory(ctx, "")
	if err != nil {
		res.Steps = append(res.Steps, TestStep{Name: "inventory", Status: "fail", Detail: err.Error()})
		return res, nil
	}
	res.InventoryItems = len(page.Items)
	res.InventoryHasMore = page.Next != ""
	res.Steps = append(res.Steps, TestStep{Name: "inventory", Status: "pass"})
	return res, nil
}

// ---- core.Provider routing by connection ID ----

func (s *Store) selectProvider(ctx context.Context) (core.Provider, error) {
	id := core.ConnectionID(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.providers[id]
	if p == nil {
		// A persisted record without a live provider is rebuilt on demand so
		// recovery after a restart does not depend on registration order.
		rec, ok := s.records[id]
		if !ok {
			return nil, fmt.Errorf("unknown provider connection %q", id)
		}
		provider, _, err := s.factory(rec, "", s.getenv)
		if err != nil {
			return nil, fmt.Errorf("connection %s: %w", id, err)
		}
		s.providers[id] = provider
		return provider, nil
	}
	return p, nil
}

func (s *Store) Capabilities(ctx context.Context) (core.Capabilities, error) {
	p, err := s.selectProvider(ctx)
	if err != nil {
		return core.Capabilities{}, err
	}
	return p.Capabilities(ctx)
}
func (s *Store) ListInventory(ctx context.Context, cursor string) (core.InventoryPage, error) {
	p, err := s.selectProvider(ctx)
	if err != nil {
		return core.InventoryPage{}, err
	}
	return p.ListInventory(ctx, cursor)
}
func (s *Store) Create(ctx context.Context, r core.ProviderCreateRequest) (core.ProviderSandbox, error) {
	p, err := s.selectProvider(ctx)
	if err != nil {
		return core.ProviderSandbox{}, err
	}
	return p.Create(ctx, r)
}
func (s *Store) Lookup(ctx context.Context, op string) (core.ProviderSandbox, bool, error) {
	p, err := s.selectProvider(ctx)
	if err != nil {
		return core.ProviderSandbox{}, false, err
	}
	return p.Lookup(ctx, op)
}
func (s *Store) Delete(ctx context.Context, id string) error {
	p, err := s.selectProvider(ctx)
	if err != nil {
		return err
	}
	return p.Delete(ctx, id)
}
func (s *Store) Action(ctx context.Context, id string, a core.Action) (core.ProviderSandbox, error) {
	p, err := s.selectProvider(ctx)
	if err != nil {
		return core.ProviderSandbox{}, err
	}
	return p.Action(ctx, id, a)
}

// ---- helpers ----

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func trimSpace(v string) string {
	for len(v) > 0 && (v[0] == ' ' || v[0] == '\t') {
		v = v[1:]
	}
	for len(v) > 0 && (v[len(v)-1] == ' ' || v[len(v)-1] == '\t') {
		v = v[:len(v)-1]
	}
	return v
}

// sameConfig compares the operator-editable configuration of two records.
func sameConfig(a, b Record) bool {
	if a.Type != b.Type || a.Name != b.Name || a.URL != b.URL || a.TokenEnv != b.TokenEnv ||
		a.Path != b.Path || a.ProviderProjectID != b.ProviderProjectID {
		return false
	}
	if len(a.Projects) != len(b.Projects) {
		return false
	}
	ap := append([]string(nil), a.Projects...)
	bp := append([]string(nil), b.Projects...)
	sort.Strings(ap)
	sort.Strings(bp)
	for i := range ap {
		if ap[i] != bp[i] {
			return false
		}
	}
	return stringMapsEqual(a.Templates, b.Templates)
}

func stringMapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

func newHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	const hexDigits = "0123456789abcdef"
	out := make([]byte, 0, n*2)
	for _, v := range b {
		out = append(out, hexDigits[v>>4], hexDigits[v&0xf])
	}
	return string(out)
}
