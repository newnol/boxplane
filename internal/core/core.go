// Package core implements Boxplane's provider-independent lifecycle control plane.
// Its JSON store is intended for local, single-process deployments only. It is
// not a substitute for a transactional shared database in a multi-replica setup.
package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrConflict            = errors.New("idempotency key reused with a different request")
	ErrNotFound            = errors.New("resource not found")
	ErrForbidden           = errors.New("operation is not visible to actor")
	ErrQuota               = errors.New("project sandbox quota reached")
	ErrOutcomeUnknown      = errors.New("provider outcome is unknown; reconciliation required")
	ErrOperationInProgress = errors.New("another lifecycle operation is already in progress for sandbox")
)

type OperationState string

const (
	OperationQueued      OperationState = "queued"
	OperationExecuting   OperationState = "executing"
	OperationReconciling OperationState = "reconciling"
	OperationSucceeded   OperationState = "succeeded"
	OperationFailed      OperationState = "failed"
)

type RuntimeState string

const (
	RuntimePending RuntimeState = "pending"
	RuntimeRunning RuntimeState = "running"
	RuntimeStopped RuntimeState = "stopped"
	RuntimeDeleted RuntimeState = "deleted"
)

type Action string

const (
	ActionStart      Action = "start"
	ActionStop       Action = "stop"
	ActionResume     Action = "resume"
	ActionRetrySetup Action = "retry-setup"
	ActionDelete     Action = "delete"
)

type Capabilities struct {
	Create, Lookup, Delete, IdempotentCreate bool
	Start, Stop, Resume                      bool
}
type InventoryCursor string
type InventoryPage struct {
	Items []ProviderSandbox
	Next  InventoryCursor
}
type ProviderCreateRequest struct {
	OperationID, SandboxID, ProjectID, OwnerID, TemplateVersion string
	Labels                                                      map[string]string
}
type ProviderSandbox struct {
	NativeID   string            `json:"nativeId"`
	Name       string            `json:"name"`
	State      RuntimeState      `json:"state"`
	Labels     map[string]string `json:"labels,omitempty"`
	ObservedAt time.Time         `json:"observedAt"`
}

// Provider methods must report ErrOutcomeUnknown when a request may have taken
// effect but its result cannot be established. Lookup keys are Boxplane's stable
// operation identifier, which adapters should persist as a provider label when
// possible. No live provider behavior is simulated by this package.
type Provider interface {
	Capabilities(context.Context) (Capabilities, error)
	ListInventory(context.Context, string) (InventoryPage, error)
	Create(context.Context, ProviderCreateRequest) (ProviderSandbox, error)
	Lookup(context.Context, string) (ProviderSandbox, bool, error)
	Delete(context.Context, string) error
	Action(context.Context, string, Action) (ProviderSandbox, error)
}

type Quota struct{ MaxConcurrent int }
type Config struct {
	StorePath string
	Quotas    map[string]Quota
	Now       func() time.Time
}
type CreateSandboxRequest struct {
	ActorID, ProjectID, ConnectionID, IdempotencyKey, TemplateVersion string
}
type CreateSandboxResult struct {
	Sandbox   Sandbox   `json:"sandbox"`
	Operation Operation `json:"operation"`
	Reused    bool      `json:"reused"`
}
type Sandbox struct {
	ID                  string       `json:"id"`
	ProjectID           string       `json:"projectId"`
	OwnerID             string       `json:"ownerId"`
	ConnectionID        string       `json:"connectionId"`
	TemplateVersion     string       `json:"templateVersion"`
	NativeID            string       `json:"nativeId,omitempty"`
	ProviderOperationID string       `json:"providerOperationId,omitempty"`
	Runtime             RuntimeState `json:"runtimeState"`
	CreatedAt           time.Time    `json:"createdAt"`
	UpdatedAt           time.Time    `json:"updatedAt"`
}
type Operation struct {
	ID             string         `json:"id"`
	ActorID        string         `json:"actorId"`
	ProjectID      string         `json:"projectId"`
	SandboxID      string         `json:"sandboxId"`
	ConnectionID   string         `json:"connectionId"`
	Action         string         `json:"action"`
	IdempotencyKey string         `json:"idempotencyKey"`
	PayloadHash    string         `json:"payloadHash"`
	State          OperationState `json:"state"`
	Reason         string         `json:"reason,omitempty"`
	CreatedAt      time.Time      `json:"createdAt"`
	UpdatedAt      time.Time      `json:"updatedAt"`
	LeaseUntil     time.Time      `json:"leaseUntil,omitempty"`
	Attempt        uint64         `json:"attempt"`
}
type InventoryItem struct {
	ProviderSandbox
	Managed   bool
	SandboxID string `json:"sandboxId,omitempty"`
}
type InventorySnapshot struct {
	ConnectionID string          `json:"connectionId"`
	Items        []InventoryItem `json:"items"`
	SyncedAt     time.Time       `json:"syncedAt"`
	Stale        bool            `json:"stale"`
	Error        string          `json:"error,omitempty"`
}

type diskState struct {
	Sandboxes  map[string]Sandbox           `json:"sandboxes"`
	Operations map[string]Operation         `json:"operations"`
	Keys       map[string]string            `json:"keys"`
	Inventory  map[string]InventorySnapshot `json:"inventory"`
}
type Service struct {
	mu       sync.Mutex
	cfg      Config
	provider Provider
	db       diskState
}

func NewService(cfg Config, provider Provider) (*Service, error) {
	if cfg.StorePath == "" {
		return nil, errors.New("StorePath is required")
	}
	if provider == nil {
		return nil, errors.New("Provider is required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	s := &Service{cfg: cfg, provider: provider, db: newState()}
	b, err := os.ReadFile(cfg.StorePath)
	if err == nil {
		if err = json.Unmarshal(b, &s.db); err != nil {
			return nil, fmt.Errorf("decode state: %w", err)
		}
		s.db.normalize()
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return s, nil
}
func newState() diskState {
	return diskState{map[string]Sandbox{}, map[string]Operation{}, map[string]string{}, map[string]InventorySnapshot{}}
}
func (d *diskState) normalize() {
	if d.Sandboxes == nil {
		d.Sandboxes = map[string]Sandbox{}
	}
	if d.Operations == nil {
		d.Operations = map[string]Operation{}
	}
	if d.Keys == nil {
		d.Keys = map[string]string{}
	}
	if d.Inventory == nil {
		d.Inventory = map[string]InventorySnapshot{}
	}
}
func (s *Service) persistLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.cfg.StorePath), 0700); err != nil {
		return err
	}
	b, err := json.Marshal(s.db)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(s.cfg.StorePath), ".boxplane-state-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err == nil {
		err = ce
	}
	if err != nil {
		return err
	}
	if err = os.Rename(tmp, s.cfg.StorePath); err != nil {
		return err
	}
	// Directory fsync is unsupported on Windows (Sync on a directory handle
	// fails with Access denied); the fsynced file above already carries the
	// data, so the rename is durable without it there.
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(filepath.Dir(s.cfg.StorePath))
	if err == nil {
		err = dir.Sync()
		_ = dir.Close()
	}
	return err
}
func (s *Service) now() time.Time { return s.cfg.Now().UTC() }
func key(actor, project, action, key string) string {
	return strings.Join([]string{project, actor, action, key}, "\x00")
}
func payloadHash(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func newID(prefix string) string {
	b := make([]byte, 16)
	if _, e := rand.Read(b); e != nil {
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return prefix + hex.EncodeToString(b)
}

// In-flight starts and resumes reserve a slot even while the last confirmed
// provider state remains stopped. The caller holds the state lock.
func (s *Service) quotaFullLocked(project, excluding string) bool {
	limit := s.cfg.Quotas[project].MaxConcurrent
	if limit <= 0 {
		return false
	}
	active := map[string]bool{}
	for id, sb := range s.db.Sandboxes {
		if sb.ProjectID == project && sb.Runtime != RuntimeStopped && sb.Runtime != RuntimeDeleted {
			active[id] = true
		}
	}
	for _, op := range s.db.Operations {
		if op.ProjectID == project && (op.Action == "start" || op.Action == "resume") && op.State != OperationFailed && op.State != OperationSucceeded {
			active[op.SandboxID] = true
		}
	}
	delete(active, excluding)
	return len(active) >= limit
}

func (s *Service) CreateSandbox(ctx context.Context, r CreateSandboxRequest) (CreateSandboxResult, error) {
	if r.ActorID == "" || r.ProjectID == "" || r.ConnectionID == "" || r.IdempotencyKey == "" {
		return CreateSandboxResult{}, errors.New("actor, project, connection, and idempotency key are required")
	}
	if _, err := s.provider.Capabilities(WithConnection(ctx, r.ConnectionID)); err != nil {
		return CreateSandboxResult{}, err
	}
	h := payloadHash(struct{ Connection, Template string }{r.ConnectionID, r.TemplateVersion})
	k := key(r.ActorID, r.ProjectID, "create", r.IdempotencyKey)
	s.mu.Lock()
	defer s.mu.Unlock()
	if opID := s.db.Keys[k]; opID != "" {
		op := s.db.Operations[opID]
		if op.PayloadHash != h {
			return CreateSandboxResult{}, ErrConflict
		}
		return CreateSandboxResult{Sandbox: s.db.Sandboxes[op.SandboxID], Operation: op, Reused: true}, nil
	}
	if s.quotaFullLocked(r.ProjectID, "") {
		return CreateSandboxResult{}, ErrQuota
	}
	now := s.now()
	sb := Sandbox{ID: newID("sbx_"), ProjectID: r.ProjectID, OwnerID: r.ActorID, ConnectionID: r.ConnectionID, TemplateVersion: r.TemplateVersion, Runtime: RuntimePending, CreatedAt: now, UpdatedAt: now}
	op := Operation{ID: newID("op_"), ActorID: r.ActorID, ProjectID: r.ProjectID, SandboxID: sb.ID, ConnectionID: r.ConnectionID, Action: "create", IdempotencyKey: r.IdempotencyKey, PayloadHash: h, State: OperationQueued, CreatedAt: now, UpdatedAt: now}
	s.db.Sandboxes[sb.ID] = sb
	s.db.Operations[op.ID] = op
	s.db.Keys[k] = op.ID
	if err := s.persistLocked(); err != nil {
		delete(s.db.Sandboxes, sb.ID)
		delete(s.db.Operations, op.ID)
		delete(s.db.Keys, k)
		return CreateSandboxResult{}, err
	}
	return CreateSandboxResult{Sandbox: sb, Operation: op}, nil
}

// Dispatch executes a queued operation once. Create ambiguity is retained as
// Reconciling; callers/workers must call Reconcile before any possible replay.
func (s *Service) Dispatch(ctx context.Context, id string) (Operation, error) {
	s.mu.Lock()
	op, ok := s.db.Operations[id]
	if !ok {
		s.mu.Unlock()
		return Operation{}, ErrNotFound
	}
	if op.State != OperationQueued {
		s.mu.Unlock()
		return op, nil
	}
	op.State = OperationExecuting
	op.Attempt++
	op.UpdatedAt = s.now()
	op.LeaseUntil = op.UpdatedAt.Add(30 * time.Second)
	s.db.Operations[id] = op
	if e := s.persistLocked(); e != nil {
		s.mu.Unlock()
		return Operation{}, e
	}
	sb := s.db.Sandboxes[op.SandboxID]
	s.mu.Unlock()
	ctx = WithConnection(ctx, op.ConnectionID)
	cap, e := s.provider.Capabilities(ctx)
	if e != nil {
		return s.finishFailureAttempt(id, e.Error(), op.Attempt)
	}
	if !cap.Create {
		return s.finishFailureAttempt(id, "provider create capability unavailable", op.Attempt)
	}
	created, e := s.provider.Create(ctx, ProviderCreateRequest{OperationID: op.ID, SandboxID: sb.ID, ProjectID: sb.ProjectID, OwnerID: sb.OwnerID, TemplateVersion: sb.TemplateVersion, Labels: map[string]string{"boxplane.operation_id": op.ID, "boxplane.sandbox_id": sb.ID}})
	if e != nil {
		if errors.Is(e, ErrOutcomeUnknown) {
			return s.markReconcilingAttempt(id, e.Error(), op.Attempt)
		}
		return s.finishFailureAttempt(id, e.Error(), op.Attempt)
	}
	return s.finishCreated(id, created, op.Attempt)
}
func (s *Service) finishFailure(id, reason string) (Operation, error) {
	return s.finishFailureAttempt(id, reason, 0)
}
func (s *Service) finishFailureAttempt(id, reason string, attempt uint64) (Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, ok := s.db.Operations[id]
	if !ok {
		return Operation{}, ErrNotFound
	}
	if attempt != 0 && op.Attempt != attempt {
		return op, nil
	}
	op.State = OperationFailed
	op.Reason = reason
	op.UpdatedAt = s.now()
	op.LeaseUntil = time.Time{}
	s.db.Operations[id] = op
	if sb, ok := s.db.Sandboxes[op.SandboxID]; ok && op.Action == "create" {
		sb.Runtime = RuntimeDeleted
		sb.UpdatedAt = op.UpdatedAt
		s.db.Sandboxes[sb.ID] = sb
	}
	if e := s.persistLocked(); e != nil {
		return Operation{}, e
	}
	return op, nil
}
func (s *Service) markReconciling(id, reason string) (Operation, error) {
	return s.markReconcilingAttempt(id, reason, 0)
}
func (s *Service) markReconcilingAttempt(id, reason string, attempt uint64) (Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, ok := s.db.Operations[id]
	if !ok {
		return Operation{}, ErrNotFound
	}
	if attempt != 0 && op.Attempt != attempt {
		return op, nil
	}
	op.State = OperationReconciling
	op.Reason = reason
	op.UpdatedAt = s.now()
	op.LeaseUntil = time.Time{}
	s.db.Operations[id] = op
	if e := s.persistLocked(); e != nil {
		return Operation{}, e
	}
	return op, nil
}
func (s *Service) finishCreated(id string, p ProviderSandbox, attempt uint64) (Operation, error) {
	if p.NativeID == "" {
		return s.markReconcilingAttempt(id, "provider returned no native ID", attempt)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	op, ok := s.db.Operations[id]
	if !ok {
		return Operation{}, ErrNotFound
	}
	if op.Attempt != attempt {
		return op, nil
	}
	sb := s.db.Sandboxes[op.SandboxID]
	sb.NativeID = p.NativeID
	sb.ProviderOperationID = op.ID
	sb.Runtime = p.State
	if sb.Runtime == "" {
		sb.Runtime = RuntimeRunning
	}
	sb.UpdatedAt = s.now()
	s.db.Sandboxes[sb.ID] = sb
	op.State = OperationSucceeded
	op.Reason = ""
	op.UpdatedAt = sb.UpdatedAt
	op.LeaseUntil = time.Time{}
	s.db.Operations[id] = op
	if e := s.persistLocked(); e != nil {
		return Operation{}, e
	}
	return op, nil
}

// Reconcile resolves an uncertain create by looking up the stable operation
// ID. It will never replay a create if lookup finds nothing: absent provider
// idempotency guarantees, absence can be temporary or stale.
func (s *Service) Reconcile(ctx context.Context, id string) (Operation, error) {
	s.mu.Lock()
	op, ok := s.db.Operations[id]
	if !ok {
		s.mu.Unlock()
		return Operation{}, ErrNotFound
	}
	if op.State != OperationReconciling && !(op.State == OperationExecuting && s.now().After(op.LeaseUntil)) {
		s.mu.Unlock()
		return op, nil
	}
	op.State = OperationReconciling
	op.Attempt++
	attempt := op.Attempt
	op.UpdatedAt = s.now()
	s.db.Operations[id] = op
	if e := s.persistLocked(); e != nil {
		s.mu.Unlock()
		return Operation{}, e
	}
	s.mu.Unlock()
	ctx = WithConnection(ctx, op.ConnectionID)
	cap, e := s.provider.Capabilities(ctx)
	if e != nil {
		return Operation{}, e
	}
	if !cap.Lookup {
		return s.markReconcilingAttempt(id, "provider lookup capability unavailable", attempt)
	}
	lookupKey := id
	if op.Action != "create" {
		s.mu.Lock()
		lookupKey = s.db.Sandboxes[op.SandboxID].ProviderOperationID
		s.mu.Unlock()
		if lookupKey == "" {
			return s.markReconcilingAttempt(id, "provider create correlation is unavailable", attempt)
		}
	}
	p, found, e := s.provider.Lookup(ctx, lookupKey)
	if e != nil {
		return Operation{}, e
	}
	if op.Action == string(ActionDelete) {
		if found && p.State != RuntimeDeleted {
			return s.markReconcilingAttempt(id, "delete outcome is unknown; provider still reports the sandbox", attempt)
		}
		return s.finishDeleted(id, attempt)
	}
	if found {
		if op.Action == "create" {
			return s.finishCreated(id, p, attempt)
		}
		want := RuntimeState("")
		switch Action(op.Action) {
		case ActionStart, ActionResume:
			want = RuntimeRunning
		case ActionStop:
			want = RuntimeStopped
		}
		if p.State == want {
			return s.finishActionObserved(id, p, attempt)
		}
		return s.markReconcilingAttempt(id, "provider state does not confirm requested action", attempt)
	}
	if op.Action != "create" {
		return s.markReconcilingAttempt(id, "provider lookup did not resolve action outcome", attempt)
	}
	if cap.IdempotentCreate {
		s.mu.Lock()
		cur := s.db.Operations[id]
		if cur.Attempt != attempt {
			s.mu.Unlock()
			return cur, nil
		}
		cur.State = OperationQueued
		cur.Reason = "lookup confirmed no resource; provider create is idempotent"
		cur.UpdatedAt = s.now()
		s.db.Operations[id] = cur
		e = s.persistLocked()
		s.mu.Unlock()
		if e != nil {
			return Operation{}, e
		}
		return s.Dispatch(ctx, id)
	}
	return s.markReconcilingAttempt(id, "provider resource not found; create replay is not proven safe", attempt)
}

func (s *Service) finishDeleted(id string, attempt uint64) (Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, ok := s.db.Operations[id]
	if !ok {
		return Operation{}, ErrNotFound
	}
	if op.Attempt != attempt {
		return op, nil
	}
	sb := s.db.Sandboxes[op.SandboxID]
	sb.Runtime = RuntimeDeleted
	sb.UpdatedAt = s.now()
	s.db.Sandboxes[sb.ID] = sb
	op.State = OperationSucceeded
	op.Reason = ""
	op.UpdatedAt = sb.UpdatedAt
	op.LeaseUntil = time.Time{}
	s.db.Operations[id] = op
	if err := s.persistLocked(); err != nil {
		return Operation{}, err
	}
	return op, nil
}

func (s *Service) finishActionObserved(id string, p ProviderSandbox, attempt uint64) (Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, ok := s.db.Operations[id]
	if !ok {
		return Operation{}, ErrNotFound
	}
	if op.Attempt != attempt {
		return op, nil
	}
	sb := s.db.Sandboxes[op.SandboxID]
	sb.Runtime = p.State
	sb.UpdatedAt = s.now()
	s.db.Sandboxes[sb.ID] = sb
	op.State = OperationSucceeded
	op.Reason = ""
	op.UpdatedAt = sb.UpdatedAt
	op.LeaseUntil = time.Time{}
	s.db.Operations[id] = op
	if err := s.persistLocked(); err != nil {
		return Operation{}, err
	}
	return op, nil
}

func (s *Service) GetOperation(ctx context.Context, actor, project, id string) (Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, ok := s.db.Operations[id]
	if !ok {
		return Operation{}, ErrNotFound
	}
	if op.ProjectID != project || op.ActorID != actor {
		return Operation{}, ErrForbidden
	}
	return op, nil
}

// ListRunnableOperations returns durable work for a worker after startup. Expired
// executing leases are included so the worker can reconcile them before replay.
func (s *Service) ListRunnableOperations(limit int) []Operation {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	items := make([]Operation, 0)
	for _, op := range s.db.Operations {
		if op.State == OperationQueued || op.State == OperationReconciling || (op.State == OperationExecuting && !now.Before(op.LeaseUntil)) {
			items = append(items, op)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].CreatedAt.Equal(items[j].CreatedAt) {
			return items[i].ID < items[j].ID
		}
		return items[i].CreatedAt.Before(items[j].CreatedAt)
	})
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items
}

// PendingOperations is the unbounded snapshot variant for small local deployments.
func (s *Service) PendingOperations() []Operation { return s.ListRunnableOperations(0) }

// ActiveOperations counts operations still in flight: queued, executing
// (including leases that have not expired) or reconciling. Callers that must
// wait until a worker can no longer write — test cleanup, graceful shutdown —
// drain on this, not on PendingOperations, whose lease semantics hide
// in-progress dispatches.
func (s *Service) ActiveOperations() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, op := range s.db.Operations {
		switch op.State {
		case OperationQueued, OperationExecuting, OperationReconciling:
			n++
		}
	}
	return n
}
func (s *Service) GetSandbox(actor, project, id string) (Sandbox, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sb, ok := s.db.Sandboxes[id]
	if !ok {
		return Sandbox{}, ErrNotFound
	}
	if sb.ProjectID != project || sb.OwnerID != actor {
		return Sandbox{}, ErrForbidden
	}
	return sb, nil
}

// GetOperationForProject and GetSandboxForProject permit project operators to
// inspect any member's resource while keeping project scoping server-side.
func (s *Service) GetOperationForProject(actor, project, id string, operator bool) (Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, ok := s.db.Operations[id]
	if !ok {
		return Operation{}, ErrNotFound
	}
	if op.ProjectID != project || (!operator && op.ActorID != actor) {
		return Operation{}, ErrForbidden
	}
	return op, nil
}
func (s *Service) GetSandboxForProject(actor, project, id string, operator bool) (Sandbox, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sb, ok := s.db.Sandboxes[id]
	if !ok {
		return Sandbox{}, ErrNotFound
	}
	if sb.ProjectID != project || (!operator && sb.OwnerID != actor) {
		return Sandbox{}, ErrForbidden
	}
	return sb, nil
}

// SyncInventory publishes a snapshot only after every provider page succeeds.
// Failed syncs leave the previous snapshot intact and mark it stale.
func (s *Service) SyncInventory(ctx context.Context, connection string) (InventorySnapshot, error) {
	ctx = WithConnection(ctx, connection)
	var rows []ProviderSandbox
	cursor := InventoryCursor("")
	seenCursors := map[InventoryCursor]bool{}
	for {
		page, e := s.provider.ListInventory(ctx, string(cursor))
		if e != nil {
			s.mu.Lock()
			old := s.db.Inventory[connection]
			old.ConnectionID = connection
			old.Stale = true
			old.Error = e.Error()
			s.db.Inventory[connection] = old
			_ = s.persistLocked()
			s.mu.Unlock()
			return old, e
		}
		rows = append(rows, page.Items...)
		if page.Next == "" {
			break
		}
		if seenCursors[page.Next] || page.Next == cursor {
			return InventorySnapshot{}, errors.New("provider returned an inventory cursor cycle")
		}
		seenCursors[page.Next] = true
		cursor = page.Next
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	managed := map[string]Sandbox{}
	for _, sb := range s.db.Sandboxes {
		if sb.ConnectionID == connection && sb.Runtime != RuntimeDeleted && sb.NativeID != "" {
			managed[sb.NativeID] = sb
		}
	}
	items := make([]InventoryItem, 0, len(rows))
	seenNative := map[string]bool{}
	for _, p := range rows {
		if p.NativeID == "" || seenNative[p.NativeID] {
			continue
		}
		seenNative[p.NativeID] = true
		it := InventoryItem{ProviderSandbox: p}
		if sb, ok := managed[p.NativeID]; ok {
			it.Managed = true
			it.SandboxID = sb.ID
		}
		items = append(items, it)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].NativeID < items[j].NativeID })
	snap := InventorySnapshot{ConnectionID: connection, Items: items, SyncedAt: s.now()}
	s.db.Inventory[connection] = snap
	if e := s.persistLocked(); e != nil {
		return InventorySnapshot{}, e
	}
	return snap, nil
}
func (s *Service) Inventory(connection string) InventorySnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Inventory[connection]
}

// ManagedOnConnection counts non-deleted sandboxes routed to a connection.
// The API refuses removing a connection while any remain.
func (s *Service) ManagedOnConnection(connection string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, sb := range s.db.Sandboxes {
		if sb.ConnectionID == connection && sb.Runtime != RuntimeDeleted {
			n++
		}
	}
	return n
}

func (s *Service) RequestDelete(ctx context.Context, actor, project, sandboxID, idempotencyKey string) (Operation, error) {
	return s.requestAction(ctx, actor, project, sandboxID, ActionDelete, idempotencyKey, false)
}
func (s *Service) RequestDeleteForProject(ctx context.Context, actor, project, sandboxID, idempotencyKey string, operator bool) (Operation, error) {
	return s.requestAction(ctx, actor, project, sandboxID, ActionDelete, idempotencyKey, operator)
}
func (s *Service) RequestAction(ctx context.Context, actor, project, sandboxID string, action Action, idempotencyKey string) (Operation, error) {
	if action != ActionStart && action != ActionStop && action != ActionResume && action != ActionRetrySetup {
		return Operation{}, errors.New("unsupported action")
	}
	return s.requestAction(ctx, actor, project, sandboxID, action, idempotencyKey, false)
}
func (s *Service) RequestActionForProject(ctx context.Context, actor, project, sandboxID string, action Action, idempotencyKey string, operator bool) (Operation, error) {
	if action != ActionStart && action != ActionStop && action != ActionResume && action != ActionRetrySetup {
		return Operation{}, errors.New("unsupported action")
	}
	return s.requestAction(ctx, actor, project, sandboxID, action, idempotencyKey, operator)
}
func (s *Service) requestAction(ctx context.Context, actor, project, sandboxID string, action Action, idempotencyKey string, operator bool) (Operation, error) {
	if idempotencyKey == "" {
		return Operation{}, errors.New("idempotency key required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sb, ok := s.db.Sandboxes[sandboxID]
	if !ok {
		return Operation{}, ErrNotFound
	}
	if sb.ProjectID != project || (!operator && sb.OwnerID != actor) {
		return Operation{}, ErrForbidden
	}
	h := payloadHash(struct {
		Sandbox string
		Action  Action
	}{sandboxID, action})
	k := key(actor, project, string(action), idempotencyKey)
	if prev := s.db.Keys[k]; prev != "" {
		op := s.db.Operations[prev]
		if op.PayloadHash != h {
			return Operation{}, ErrConflict
		}
		return op, nil
	}
	for _, existing := range s.db.Operations {
		if existing.SandboxID == sandboxID && existing.State != OperationSucceeded && existing.State != OperationFailed {
			return Operation{}, ErrOperationInProgress
		}
	}
	if sb.Runtime == RuntimeDeleted {
		return Operation{}, ErrNotFound
	}
	if (action == ActionStart || action == ActionResume) && s.quotaFullLocked(project, sandboxID) {
		return Operation{}, ErrQuota
	}
	op := Operation{ID: newID("op_"), ActorID: actor, ProjectID: project, SandboxID: sandboxID, ConnectionID: sb.ConnectionID, Action: string(action), IdempotencyKey: idempotencyKey, PayloadHash: h, State: OperationQueued, CreatedAt: s.now(), UpdatedAt: s.now()}
	s.db.Operations[op.ID] = op
	s.db.Keys[k] = op.ID
	if e := s.persistLocked(); e != nil {
		delete(s.db.Operations, op.ID)
		delete(s.db.Keys, k)
		return Operation{}, e
	}
	return op, nil
}

func (s *Service) DispatchAction(ctx context.Context, id string) (Operation, error) {
	s.mu.Lock()
	op, ok := s.db.Operations[id]
	if !ok {
		s.mu.Unlock()
		return Operation{}, ErrNotFound
	}
	if op.State != OperationQueued {
		s.mu.Unlock()
		return op, nil
	}
	op.State = OperationExecuting
	op.Attempt++
	op.UpdatedAt = s.now()
	op.LeaseUntil = op.UpdatedAt.Add(30 * time.Second)
	s.db.Operations[id] = op
	if e := s.persistLocked(); e != nil {
		s.mu.Unlock()
		return Operation{}, e
	}
	sb := s.db.Sandboxes[op.SandboxID]
	attempt := op.Attempt
	s.mu.Unlock()
	ctx = WithConnection(ctx, op.ConnectionID)
	var p ProviderSandbox
	var e error
	if Action(op.Action) == ActionDelete {
		if sb.NativeID == "" {
			return s.markReconcilingAttempt(id, "sandbox has no verified provider identity", attempt)
		}
		e = s.provider.Delete(ctx, sb.NativeID)
		if e == nil {
			caps, ce := s.provider.Capabilities(ctx)
			if ce != nil || !caps.Lookup {
				return s.markReconcilingAttempt(id, "delete sent; provider lookup unavailable to confirm completion", attempt)
			}
			observed, found, lookupErr := s.provider.Lookup(ctx, sb.ProviderOperationID)
			if lookupErr != nil {
				return s.markReconcilingAttempt(id, "delete sent; completion lookup failed: "+lookupErr.Error(), attempt)
			}
			if found && observed.State != RuntimeDeleted {
				return s.markReconcilingAttempt(id, "delete accepted but provider still reports sandbox", attempt)
			}
			p = ProviderSandbox{NativeID: sb.NativeID, State: RuntimeDeleted}
		}
	} else {
		caps, ce := s.provider.Capabilities(ctx)
		if ce != nil {
			return s.markReconcilingAttempt(id, ce.Error(), attempt)
		}
		if Action(op.Action) == ActionStart && !caps.Start || Action(op.Action) == ActionStop && !caps.Stop || Action(op.Action) == ActionResume && !caps.Resume {
			return s.finishFailureAttempt(id, "provider action capability unavailable", attempt)
		}
		p, e = s.provider.Action(ctx, sb.NativeID, Action(op.Action))
		if e == nil {
			want := RuntimeState("")
			switch Action(op.Action) {
			case ActionStart, ActionResume:
				want = RuntimeRunning
			case ActionStop:
				want = RuntimeStopped
			}
			if want != "" && p.State != want {
				return s.markReconcilingAttempt(id, "provider accepted action without confirming requested runtime state", attempt)
			}
		}
	}
	if e != nil {
		if errors.Is(e, ErrOutcomeUnknown) {
			return s.markReconcilingAttempt(id, e.Error(), attempt)
		}
		return s.finishFailureAttempt(id, e.Error(), attempt)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.db.Operations[id]
	if cur.Attempt != attempt {
		return cur, nil
	}
	current := s.db.Sandboxes[cur.SandboxID]
	if Action(cur.Action) == ActionDelete {
		current.Runtime = RuntimeDeleted
	} else {
		current.Runtime = p.State
	}
	current.UpdatedAt = s.now()
	s.db.Sandboxes[current.ID] = current
	cur.State = OperationSucceeded
	cur.Reason = ""
	cur.UpdatedAt = current.UpdatedAt
	cur.LeaseUntil = time.Time{}
	s.db.Operations[id] = cur
	if e = s.persistLocked(); e != nil {
		return Operation{}, e
	}
	return cur, nil
}
