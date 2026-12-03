package core

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

type fakeProvider struct {
	items       []ProviderSandbox
	pages       [][]ProviderSandbox
	pageErrAt   int
	pageCalls   int
	createCalls int
	createErr   error
	deleteErr   error
	found       ProviderSandbox
	foundOK     bool
	caps        Capabilities
	lookupKey   string
}

func (f *fakeProvider) Capabilities(context.Context) (Capabilities, error) { return f.caps, nil }
func (f *fakeProvider) ListInventory(_ context.Context, cursor string) (InventoryPage, error) {
	f.pageCalls++
	if f.pageErrAt == f.pageCalls {
		return InventoryPage{}, errors.New("page failed")
	}
	if len(f.pages) > 0 {
		idx := 0
		if cursor != "" {
			idx = 1
		}
		if idx >= len(f.pages) {
			return InventoryPage{}, nil
		}
		next := ""
		if idx+1 < len(f.pages) {
			next = "next"
		}
		return InventoryPage{Items: f.pages[idx], Next: InventoryCursor(next)}, nil
	}
	return InventoryPage{Items: f.items}, nil
}
func (f *fakeProvider) Create(_ context.Context, r ProviderCreateRequest) (ProviderSandbox, error) {
	f.createCalls++
	if f.createErr != nil {
		return ProviderSandbox{}, f.createErr
	}
	return ProviderSandbox{NativeID: "native-" + r.SandboxID, State: RuntimeRunning}, nil
}
func (f *fakeProvider) Lookup(_ context.Context, key string) (ProviderSandbox, bool, error) {
	f.lookupKey = key
	return f.found, f.foundOK, nil
}
func (f *fakeProvider) Delete(context.Context, string) error { return f.deleteErr }
func (f *fakeProvider) Action(_ context.Context, id string, a Action) (ProviderSandbox, error) {
	return ProviderSandbox{NativeID: id, State: RuntimeRunning}, nil
}

func testService(t *testing.T, p *fakeProvider, quota int) (*Service, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.json")
	s, e := NewService(Config{StorePath: path, Quotas: map[string]Quota{"p": {MaxConcurrent: quota}}}, p)
	if e != nil {
		t.Fatal(e)
	}
	return s, path
}
func request() CreateSandboxRequest {
	return CreateSandboxRequest{ActorID: "u", ProjectID: "p", ConnectionID: "c", IdempotencyKey: "k", TemplateVersion: "v1"}
}

func TestCreateIdempotencyAndDurableDispatch(t *testing.T) {
	p := &fakeProvider{caps: Capabilities{Create: true, Lookup: true, IdempotentCreate: true}}
	s, path := testService(t, p, 1)
	r := request()
	a, e := s.CreateSandbox(context.Background(), r)
	if e != nil {
		t.Fatal(e)
	}
	b, e := s.CreateSandbox(context.Background(), r)
	if e != nil || !b.Reused || a.Operation.ID != b.Operation.ID {
		t.Fatalf("expected idempotent result: %#v %v", b, e)
	}
	r.TemplateVersion = "v2"
	if _, e = s.CreateSandbox(context.Background(), r); !errors.Is(e, ErrConflict) {
		t.Fatalf("expected conflict, got %v", e)
	}
	// Reopening the store preserves the queued intent and dispatch identity.
	s2, e := NewService(Config{StorePath: path, Quotas: map[string]Quota{"p": {MaxConcurrent: 1}}}, p)
	if e != nil {
		t.Fatal(e)
	}
	op, e := s2.Dispatch(context.Background(), a.Operation.ID)
	if e != nil || op.State != OperationSucceeded {
		t.Fatalf("dispatch: %#v %v", op, e)
	}
	if p.createCalls != 1 {
		t.Fatalf("create called %d times", p.createCalls)
	}
	sb, e := s2.GetSandbox("u", "p", a.Sandbox.ID)
	if e != nil || sb.NativeID == "" {
		t.Fatalf("sandbox not linked: %#v %v", sb, e)
	}
}
func TestQuotaCountsQueuedReservations(t *testing.T) {
	s, _ := testService(t, &fakeProvider{}, 1)
	if _, e := s.CreateSandbox(context.Background(), request()); e != nil {
		t.Fatal(e)
	}
	r := request()
	r.IdempotencyKey = "k2"
	if _, e := s.CreateSandbox(context.Background(), r); !errors.Is(e, ErrQuota) {
		t.Fatalf("expected quota error, got %v", e)
	}
}
func TestUnknownCreateNeverReplaysWithoutEvidence(t *testing.T) {
	p := &fakeProvider{caps: Capabilities{Create: true, Lookup: true}, createErr: ErrOutcomeUnknown}
	s, _ := testService(t, p, 0)
	result, e := s.CreateSandbox(context.Background(), request())
	if e != nil {
		t.Fatal(e)
	}
	op, e := s.Dispatch(context.Background(), result.Operation.ID)
	if e != nil || op.State != OperationReconciling {
		t.Fatalf("want reconciling, got %#v %v", op, e)
	}
	op, e = s.Reconcile(context.Background(), op.ID)
	if e != nil || op.State != OperationReconciling || p.createCalls != 1 {
		t.Fatalf("uncertain create replayed: %#v calls=%d err=%v", op, p.createCalls, e)
	}
}
func TestReconcileFindsCreatedResource(t *testing.T) {
	p := &fakeProvider{caps: Capabilities{Create: true, Lookup: true}, createErr: ErrOutcomeUnknown, found: ProviderSandbox{NativeID: "existing", State: RuntimeRunning}, foundOK: true}
	s, _ := testService(t, p, 0)
	r, _ := s.CreateSandbox(context.Background(), request())
	op, _ := s.Dispatch(context.Background(), r.Operation.ID)
	op, e := s.Reconcile(context.Background(), op.ID)
	if e != nil || op.State != OperationSucceeded {
		t.Fatalf("reconcile: %#v %v", op, e)
	}
	sb, _ := s.GetSandbox("u", "p", r.Sandbox.ID)
	if sb.NativeID != "existing" {
		t.Fatalf("native ID not attached: %#v", sb)
	}
}

func TestDeleteReconciliationUsesCreateOperationCorrelation(t *testing.T) {
	p := &fakeProvider{caps: Capabilities{Create: true, Lookup: true}, found: ProviderSandbox{NativeID: "existing", State: RuntimeRunning}, foundOK: true}
	s, _ := testService(t, p, 0)
	created, _ := s.CreateSandbox(context.Background(), request())
	createOp, err := s.Dispatch(context.Background(), created.Operation.ID)
	if err != nil || createOp.State != OperationSucceeded {
		t.Fatalf("create: %#v %v", createOp, err)
	}
	p.deleteErr = ErrOutcomeUnknown
	del, err := s.RequestDelete(context.Background(), "u", "p", created.Sandbox.ID, "delete-key")
	if err != nil {
		t.Fatal(err)
	}
	del, err = s.DispatchAction(context.Background(), del.ID)
	if err != nil || del.State != OperationReconciling {
		t.Fatalf("expected uncertain delete: %#v %v", del, err)
	}
	del, err = s.Reconcile(context.Background(), del.ID)
	if err != nil || del.State != OperationReconciling {
		t.Fatalf("present sandbox must remain reconciling: %#v %v", del, err)
	}
	if p.lookupKey != createOp.ID {
		t.Fatalf("lookup used %q, want create correlation %q", p.lookupKey, createOp.ID)
	}
	if sb, _ := s.GetSandbox("u", "p", created.Sandbox.ID); sb.Runtime == RuntimeDeleted {
		t.Fatal("unconfirmed delete marked sandbox deleted")
	}
}

func TestLifecycleOperationsSerialize(t *testing.T) {
	s, _ := testService(t, &fakeProvider{}, 1)
	created, err := s.CreateSandbox(context.Background(), request())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.RequestAction(context.Background(), "u", "p", created.Sandbox.ID, ActionStop, "stop"); !errors.Is(err, ErrOperationInProgress) {
		t.Fatalf("expected pending create conflict, got %v", err)
	}
}
func TestInventoryPublishesOnlyCompleteSnapshotAndSeparatesExternal(t *testing.T) {
	p := &fakeProvider{caps: Capabilities{}, pages: [][]ProviderSandbox{{{NativeID: "m"}}, {{NativeID: "external"}}}}
	s, _ := testService(t, p, 0)
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	s.cfg.Now = func() time.Time { return now }
	s.mu.Lock()
	s.db.Sandboxes["sb"] = Sandbox{ID: "sb", ProjectID: "p", OwnerID: "u", ConnectionID: "c", NativeID: "m", Runtime: RuntimeRunning}
	s.mu.Unlock()
	snap, e := s.SyncInventory(context.Background(), "c")
	managedCount := 0
	for _, item := range snap.Items {
		if item.Managed {
			managedCount++
		}
	}
	if e != nil || len(snap.Items) != 2 || managedCount != 1 {
		t.Fatalf("snapshot: %#v %v", snap, e)
	}
	p.pageErrAt = p.pageCalls + 2
	old, e := s.SyncInventory(context.Background(), "c")
	if e == nil || !old.Stale || len(old.Items) != 2 {
		t.Fatalf("failed sync should preserve old rows and mark stale: %#v %v", old, e)
	}
}

func TestQueuedResumeReservesQuotaBeforeDispatch(t *testing.T) {
	s, err := NewService(Config{StorePath: t.TempDir() + "/state", Quotas: map[string]Quota{"p": {MaxConcurrent: 1}}}, &fakeProvider{})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"one", "two"} {
		s.db.Sandboxes[id] = Sandbox{ID: id, ProjectID: "p", OwnerID: "u", ConnectionID: "c", NativeID: id, Runtime: RuntimeStopped}
	}
	ctx := context.Background()
	if _, err := s.RequestAction(ctx, "u", "p", "one", ActionResume, "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RequestAction(ctx, "u", "p", "two", ActionStart, "second"); !errors.Is(err, ErrQuota) {
		t.Fatalf("start: %v", err)
	}
	if _, err := s.CreateSandbox(ctx, CreateSandboxRequest{ActorID: "u", ProjectID: "p", ConnectionID: "c", IdempotencyKey: "third", TemplateVersion: "v1"}); !errors.Is(err, ErrQuota) {
		t.Fatalf("create: %v", err)
	}
}
