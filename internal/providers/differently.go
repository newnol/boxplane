// Package providers contains adapters for external sandbox APIs and local fixtures.
package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/newnol/boxplane/internal/core"
)

const (
	operationLabel = "boxplane.operation-id"
	sandboxLabel   = "boxplane.sandbox-id"
	projectLabel   = "boxplane.project-id"
	ownerLabel     = "boxplane.owner-id"
)

// DifferentlyConfig configures the public Differently /v1 API client.
type DifferentlyConfig struct {
	BaseURL    string
	Token      string
	ProjectID  string
	HTTPClient *http.Client
}

// Differently adapts Differently's public sandbox API to core.Provider.
type Differently struct {
	base             *url.URL
	token, projectID string
	http             *http.Client
}

func NewDifferently(cfg DifferentlyConfig) (*Differently, error) {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		return nil, errors.New("Differently base URL is required")
	}
	u, err := url.Parse(strings.TrimRight(cfg.BaseURL, "/"))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, errors.New("Differently base URL must be absolute")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, errors.New("Differently base URL must use HTTP or HTTPS")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("endpoint must not contain credentials, query or fragment")
	}
	if cfg.Token == "" {
		return nil, errors.New("Differently API token is required")
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &Differently{base: u, token: cfg.Token, projectID: cfg.ProjectID, http: cfg.HTTPClient}, nil
}

func (d *Differently) Capabilities(context.Context) (core.Capabilities, error) {
	return core.Capabilities{Create: true, Lookup: true, Delete: true, IdempotentCreate: false, Start: true, Stop: true, Resume: true}, nil
}

type sandboxWire struct {
	ID        string            `json:"id"`
	ProjectID string            `json:"projectId"`
	Status    string            `json:"status"`
	Template  string            `json:"template"`
	Labels    map[string]string `json:"labels"`
	CreatedAt time.Time         `json:"createdAt"`
	UpdatedAt time.Time         `json:"updatedAt"`
}
type listWire struct {
	Items      []sandboxWire `json:"items"`
	NextCursor string        `json:"nextCursor"`
}

func (d *Differently) ListInventory(ctx context.Context, cursor string) (core.InventoryPage, error) {
	q := url.Values{"limit": {"500"}}
	if d.projectID != "" {
		q.Set("projectId", d.projectID)
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	var out listWire
	if err := d.do(ctx, http.MethodGet, "/v1/sandboxes?"+q.Encode(), nil, "", &out, false); err != nil {
		return core.InventoryPage{}, err
	}
	page := core.InventoryPage{Next: core.InventoryCursor(out.NextCursor), Items: make([]core.ProviderSandbox, 0, len(out.Items))}
	for _, w := range out.Items {
		page.Items = append(page.Items, fromWire(w))
	}
	return page, nil
}

func (d *Differently) Create(ctx context.Context, req core.ProviderCreateRequest) (core.ProviderSandbox, error) {
	if d.projectID != "" && req.ProjectID != "" && d.projectID != req.ProjectID {
		return core.ProviderSandbox{}, errors.New("request project does not match configured Differently project")
	}
	labels := cloneLabels(req.Labels)
	labels[operationLabel] = req.OperationID
	labels[sandboxLabel] = req.SandboxID
	labels[projectLabel] = req.ProjectID
	labels[ownerLabel] = req.OwnerID
	body := map[string]any{"projectId": d.projectID, "labels": labels}
	if d.projectID == "" {
		body["projectId"] = req.ProjectID
	}
	if req.TemplateVersion != "" {
		body["template"] = req.TemplateVersion
	}
	var out sandboxWire
	err := d.do(ctx, http.MethodPost, "/v1/sandboxes", body, req.OperationID, &out, true)
	if err != nil {
		return core.ProviderSandbox{}, err
	}
	if out.ID == "" {
		return core.ProviderSandbox{}, core.ErrOutcomeUnknown
	}
	return fromWire(out), nil
}

func (d *Differently) Lookup(ctx context.Context, operationID string) (core.ProviderSandbox, bool, error) {
	if operationID == "" {
		return core.ProviderSandbox{}, false, errors.New("operation ID is required")
	}
	q := url.Values{"limit": {"500"}, "label": {operationLabel + "=" + operationID}}
	if d.projectID != "" {
		q.Set("projectId", d.projectID)
	}
	cursor := ""
	seen := map[string]bool{}
	for {
		if cursor != "" {
			q.Set("cursor", cursor)
		} else {
			q.Del("cursor")
		}
		var out listWire
		if err := d.do(ctx, http.MethodGet, "/v1/sandboxes?"+q.Encode(), nil, "", &out, false); err != nil {
			return core.ProviderSandbox{}, false, err
		}
		for _, w := range out.Items {
			if w.Labels[operationLabel] == operationID {
				return fromWire(w), true, nil
			}
		}
		if out.NextCursor == "" {
			return core.ProviderSandbox{}, false, nil
		}
		if seen[out.NextCursor] {
			return core.ProviderSandbox{}, false, errors.New("Differently returned repeated inventory cursor")
		}
		seen[out.NextCursor] = true
		cursor = out.NextCursor
	}
}

func (d *Differently) Delete(ctx context.Context, nativeID string) error {
	if nativeID == "" {
		return errors.New("native sandbox ID is required")
	}
	return d.do(ctx, http.MethodDelete, "/v1/sandboxes/"+url.PathEscape(nativeID), nil, "", nil, true)
}

func (d *Differently) Action(ctx context.Context, nativeID string, action core.Action) (core.ProviderSandbox, error) {
	paths := map[core.Action]string{core.ActionStart: "start", core.ActionStop: "stop", core.ActionResume: "resume"}
	verb, ok := paths[action]
	if !ok {
		return core.ProviderSandbox{}, fmt.Errorf("unsupported Differently action %q", action)
	}
	var out sandboxWire
	err := d.do(ctx, http.MethodPost, "/v1/sandboxes/"+url.PathEscape(nativeID)+"/"+verb, map[string]any{}, "", &out, true)
	if err != nil {
		return core.ProviderSandbox{}, err
	}
	return fromWire(out), nil
}

func (d *Differently) do(ctx context.Context, method, path string, body any, idempotency string, out any, sideEffect bool) error {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = strings.NewReader(string(b))
	}
	u := *d.base
	if strings.HasPrefix(path, "/") {
		u.Path = strings.TrimRight(d.base.Path, "/") + path
		u.RawQuery = ""
		if i := strings.IndexByte(path, '?'); i >= 0 {
			u.Path = strings.TrimRight(d.base.Path, "/") + path[:i]
			u.RawQuery = path[i+1:]
		}
	} else {
		u.Path = strings.TrimRight(d.base.Path, "/") + "/" + path
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+d.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idempotency != "" {
		req.Header.Set("Idempotency-Key", idempotency)
	}
	resp, err := d.http.Do(req)
	if err != nil {
		if sideEffect {
			return fmt.Errorf("%w: Differently request: %v", core.ErrOutcomeUnknown, err)
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		e := fmt.Errorf("Differently API %s: HTTP %d", method, resp.StatusCode)
		if sideEffect && resp.StatusCode >= 500 {
			return fmt.Errorf("%w: %v", core.ErrOutcomeUnknown, e)
		}
		return e
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out); err != nil {
		if sideEffect {
			return fmt.Errorf("%w: decode Differently response: %v", core.ErrOutcomeUnknown, err)
		}
		return fmt.Errorf("decode Differently response: %w", err)
	}
	return nil
}

func cloneLabels(src map[string]string) map[string]string {
	out := make(map[string]string, len(src)+4)
	for k, v := range src {
		out[k] = v
	}
	return out
}
func fromWire(w sandboxWire) core.ProviderSandbox {
	state := core.RuntimePending
	switch w.Status {
	case "running":
		state = core.RuntimeRunning
	case "stopped", "paused":
		state = core.RuntimeStopped
	case "failed":
		state = core.RuntimeState("failed")
	case "terminated":
		state = core.RuntimeDeleted
	}
	name := w.Labels["name"]
	if name == "" {
		name = w.Template
	}
	if name == "" {
		name = w.ID
	}
	observed := w.UpdatedAt
	if observed.IsZero() {
		observed = w.CreatedAt
	}
	return core.ProviderSandbox{NativeID: w.ID, Name: name, State: state, Labels: cloneLabels(w.Labels), ObservedAt: observed}
}

var _ core.Provider = (*Differently)(nil)
