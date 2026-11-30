package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/newnol/boxplane/internal/core"
)

// FileFixture is a deterministic, local provider backed by one JSON file.
// It is for development and tests, not concurrent multi-process use.
type FileFixture struct {
	mu    sync.Mutex
	path  string
	items map[string]core.ProviderSandbox
}

type fixtureDocument struct {
	Sandboxes []core.ProviderSandbox `json:"sandboxes"`
}

// NewFileFixture opens an existing fixture or creates an empty in-memory
// inventory that is written on its first mutation.
func NewFileFixture(path string) (*FileFixture, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("fixture path is required")
	}
	f := &FileFixture{path: path, items: map[string]core.ProviderSandbox{}}
	b, err := os.ReadFile(path)
	if err == nil {
		var doc fixtureDocument
		if e := json.Unmarshal(b, &doc); e != nil {
			return nil, fmt.Errorf("decode fixture: %w", e)
		}
		for _, item := range doc.Sandboxes {
			if item.NativeID == "" {
				return nil, errors.New("fixture sandbox nativeId is required")
			}
			if item.State == "" {
				item.State = core.RuntimeRunning
			}
			if item.Labels == nil {
				item.Labels = map[string]string{}
			}
			f.items[item.NativeID] = item
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return f, nil
}

func (*FileFixture) Capabilities(context.Context) (core.Capabilities, error) {
	return core.Capabilities{Create: true, Lookup: true, Delete: true, IdempotentCreate: true, Start: true, Stop: true, Resume: true}, nil
}
func (f *FileFixture) ListInventory(ctx context.Context, cursor string) (core.InventoryPage, error) {
	if err := ctx.Err(); err != nil {
		return core.InventoryPage{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := f.sortedIDs()
	start := 0
	if cursor != "" {
		n, e := strconv.Atoi(cursor)
		if e != nil || n < 0 || n > len(ids) {
			return core.InventoryPage{}, errors.New("invalid fixture inventory cursor")
		}
		start = n
	}
	end := start + 100
	if end > len(ids) {
		end = len(ids)
	}
	out := core.InventoryPage{Items: make([]core.ProviderSandbox, 0, end-start)}
	for _, id := range ids[start:end] {
		out.Items = append(out.Items, copySandbox(f.items[id]))
	}
	if end < len(ids) {
		out.Next = core.InventoryCursor(strconv.Itoa(end))
	}
	return out, nil
}

func (f *FileFixture) Create(ctx context.Context, req core.ProviderCreateRequest) (core.ProviderSandbox, error) {
	if err := ctx.Err(); err != nil {
		return core.ProviderSandbox{}, err
	}
	if req.OperationID == "" {
		return core.ProviderSandbox{}, errors.New("operation ID is required")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.items {
		if p.Labels[operationLabel] == req.OperationID {
			return copySandbox(p), nil
		}
	}
	id := "fixture-" + req.SandboxID
	if req.SandboxID == "" {
		id = "fixture-" + req.OperationID
	}
	labels := cloneLabels(req.Labels)
	labels[operationLabel] = req.OperationID
	labels[sandboxLabel] = req.SandboxID
	labels[projectLabel] = req.ProjectID
	labels[ownerLabel] = req.OwnerID
	now := time.Now().UTC()
	p := core.ProviderSandbox{NativeID: id, Name: req.SandboxID, State: core.RuntimeRunning, Labels: labels, ObservedAt: now}
	f.items[id] = p
	if err := f.persist(); err != nil {
		delete(f.items, id)
		return core.ProviderSandbox{}, err
	}
	return copySandbox(p), nil
}

func (f *FileFixture) Lookup(ctx context.Context, operationID string) (core.ProviderSandbox, bool, error) {
	if err := ctx.Err(); err != nil {
		return core.ProviderSandbox{}, false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.items {
		if p.Labels[operationLabel] == operationID {
			return copySandbox(p), true, nil
		}
	}
	return core.ProviderSandbox{}, false, nil
}
func (f *FileFixture) Delete(ctx context.Context, nativeID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.items[nativeID]
	if !ok {
		return core.ErrNotFound
	}
	old := copySandbox(p)
	p.State = core.RuntimeDeleted
	p.ObservedAt = time.Now().UTC()
	f.items[nativeID] = p
	if err := f.persist(); err != nil {
		f.items[nativeID] = old
		return err
	}
	return nil
}
func (f *FileFixture) Action(ctx context.Context, nativeID string, action core.Action) (core.ProviderSandbox, error) {
	if err := ctx.Err(); err != nil {
		return core.ProviderSandbox{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.items[nativeID]
	if !ok {
		return core.ProviderSandbox{}, core.ErrNotFound
	}
	old := copySandbox(p)
	switch action {
	case core.ActionStart, core.ActionResume:
		p.State = core.RuntimeRunning
	case core.ActionStop:
		p.State = core.RuntimeStopped
	default:
		return core.ProviderSandbox{}, fmt.Errorf("unsupported action %q", action)
	}
	p.ObservedAt = time.Now().UTC()
	f.items[nativeID] = p
	if err := f.persist(); err != nil {
		f.items[nativeID] = old
		return core.ProviderSandbox{}, err
	}
	return copySandbox(p), nil
}

func (f *FileFixture) sortedIDs() []string {
	ids := make([]string, 0, len(f.items))
	for id := range f.items {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
func (f *FileFixture) persist() error {
	if err := os.MkdirAll(filepath.Dir(f.path), 0700); err != nil {
		return err
	}
	doc := fixtureDocument{Sandboxes: make([]core.ProviderSandbox, 0, len(f.items))}
	for _, id := range f.sortedIDs() {
		doc.Sandboxes = append(doc.Sandboxes, copySandbox(f.items[id]))
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(f.path), ".fixture-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err = tmp.Chmod(0600); err == nil {
		_, err = tmp.Write(b)
	}
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(name, f.path)
}
func copySandbox(p core.ProviderSandbox) core.ProviderSandbox {
	p.Labels = cloneLabels(p.Labels)
	return p
}

var _ core.Provider = (*FileFixture)(nil)
