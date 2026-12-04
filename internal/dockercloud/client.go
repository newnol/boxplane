// Package dockercloud implements the supported lifecycle subset of the Docker
// Sandboxes management API. It intentionally does not expose arbitrary API
// fields: unsupported Boxplane templates and actions fail before network I/O.
package dockercloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/newnol/boxplane/internal/core"
)

const DefaultBaseURL = "https://connect.docker.com/sandboxes"

var ErrUnsupported = errors.New("docker cloud capability is unsupported by this adapter")

// Resources is the create-time sandbox sizing accepted by
// POST /v1/sandboxes. The API reports memoryMib as a JSON string; the same
// wire format is accepted on create. Live-verified 2026-12-04 against
// https://connect.docker.com/sandboxes (8 CPUs / 16384 MiB).
type Resources struct {
	CPUs      int    `json:"cpus,omitempty"`
	MemoryMib string `json:"memoryMib,omitempty"`
}

type Config struct {
	// BaseURL is the Docker Sandboxes management API prefix. Defaults to the
	// official production endpoint; tests and enterprise gateways may override it.
	BaseURL string
	// AccessToken is a Docker-issued short-lived bearer access token, not a PAT.
	AccessToken string
	// TemplateImages maps Boxplane template versions to OCI image references.
	// An unmapped template fails closed instead of silently selecting an image.
	TemplateImages map[string]string
	// TemplateResources optionally maps Boxplane template versions to sandbox
	// sizing. Unmapped templates keep the API's default sizing.
	TemplateResources map[string]Resources
	HTTPClient        *http.Client
}

type Adapter struct {
	base      *url.URL
	token     string
	images    map[string]string
	resources map[string]Resources
	client    *http.Client
}

func New(cfg Config) (*Adapter, error) {
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("invalid Docker Sandboxes API base URL %q", base)
	}
	if u.Scheme == "http" && !isLoopbackHost(u.Hostname()) {
		return nil, errors.New("Docker Sandboxes API requires HTTPS except for loopback test servers")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("Docker Sandboxes API base URL must not contain credentials, query, or fragment")
	}
	if cfg.AccessToken == "" {
		return nil, errors.New("Docker Sandboxes access token is required")
	}
	c := cfg.HTTPClient
	if c == nil {
		c = &http.Client{Timeout: 45 * time.Second}
	}
	images := make(map[string]string, len(cfg.TemplateImages))
	for k, v := range cfg.TemplateImages {
		images[k] = v
	}
	resources := make(map[string]Resources, len(cfg.TemplateResources))
	for k, v := range cfg.TemplateResources {
		resources[k] = v
	}
	return &Adapter{base: u, token: cfg.AccessToken, images: images, resources: resources, client: c}, nil
}

func (a *Adapter) Capabilities(context.Context) (core.Capabilities, error) {
	return core.Capabilities{Create: true, Lookup: true, Delete: true, IdempotentCreate: true, Start: true, Stop: true}, nil
}

type sandbox struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Core        struct {
		Status    string            `json:"status"`
		ETag      string            `json:"etag"`
		CreatedAt string            `json:"createdAt"`
		Labels    map[string]string `json:"labels"`
	} `json:"core"`
	Labels map[string]string `json:"labels"`
}

type listResponse struct {
	Sandboxes     []sandbox `json:"sandboxes"`
	NextPageToken string    `json:"nextPageToken"`
}

func (a *Adapter) Create(ctx context.Context, r core.ProviderCreateRequest) (core.ProviderSandbox, error) {
	image := a.images[r.TemplateVersion]
	if image == "" {
		return core.ProviderSandbox{}, fmt.Errorf("template %q has no Docker image mapping: %w", r.TemplateVersion, ErrUnsupported)
	}
	labels := make(map[string]string, len(r.Labels))
	for k, v := range r.Labels {
		labels[k] = v
	}
	body := struct {
		ImageRef    string            `json:"imageRef"`
		DisplayName string            `json:"displayName,omitempty"`
		Labels      map[string]string `json:"labels,omitempty"`
		Resources   *Resources        `json:"resources,omitempty"`
	}{ImageRef: image, DisplayName: r.SandboxID, Labels: labels}
	if res, ok := a.resources[r.TemplateVersion]; ok {
		body.Resources = &res
	}
	var out sandbox
	err := a.doJSON(ctx, http.MethodPost, "/v1/sandboxes", "", r.OperationID, body, &out, http.StatusCreated)
	if err != nil {
		return core.ProviderSandbox{}, err
	}
	return convert(out), nil
}

func (a *Adapter) ListInventory(ctx context.Context, cursor string) (core.InventoryPage, error) {
	q := url.Values{}
	if cursor != "" {
		q.Set("pageToken", cursor)
	}
	path := "/v1/sandboxes"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var out listResponse
	if err := a.doJSON(ctx, http.MethodGet, path, "", "", nil, &out, http.StatusOK); err != nil {
		return core.InventoryPage{}, err
	}
	items := make([]core.ProviderSandbox, 0, len(out.Sandboxes))
	for _, s := range out.Sandboxes {
		items = append(items, convert(s))
	}
	return core.InventoryPage{Items: items, Next: core.InventoryCursor(out.NextPageToken)}, nil
}

func (a *Adapter) Lookup(ctx context.Context, operationID string) (core.ProviderSandbox, bool, error) {
	cursor := ""
	seen := map[string]bool{}
	for {
		page, err := a.ListInventory(ctx, cursor)
		if err != nil {
			return core.ProviderSandbox{}, false, err
		}
		for _, p := range page.Items {
			if p.Labels["boxplane.operation_id"] == operationID {
				return p, true, nil
			}
		}
		if page.Next == "" {
			return core.ProviderSandbox{}, false, nil
		}
		if seen[string(page.Next)] {
			return core.ProviderSandbox{}, false, errors.New("Docker Sandboxes API repeated page token")
		}
		seen[string(page.Next)] = true
		cursor = string(page.Next)
	}
}

func (a *Adapter) Get(ctx context.Context, nativeID string) (core.ProviderSandbox, error) {
	s, err := a.get(ctx, nativeID)
	if err != nil {
		return core.ProviderSandbox{}, err
	}
	return convert(s), nil
}

func (a *Adapter) Delete(ctx context.Context, nativeID string) error {
	s, err := a.get(ctx, nativeID)
	if err != nil {
		return err
	}
	path, err := a.resourcePath(nativeID)
	if err != nil {
		return err
	}
	return a.doJSON(ctx, http.MethodDelete, path, s.Core.ETag, "", nil, nil, http.StatusNoContent, http.StatusAccepted)
}

func (a *Adapter) Action(ctx context.Context, nativeID string, action core.Action) (core.ProviderSandbox, error) {
	var suffix string
	switch action {
	case core.ActionStart:
		suffix = "/start"
	case core.ActionStop:
		suffix = "/stop"
	default:
		return core.ProviderSandbox{}, fmt.Errorf("action %q: %w", action, ErrUnsupported)
	}
	s, err := a.get(ctx, nativeID)
	if err != nil {
		return core.ProviderSandbox{}, err
	}
	path, err := a.resourcePath(nativeID)
	if err != nil {
		return core.ProviderSandbox{}, err
	}
	var updated sandbox
	err = a.doJSON(ctx, http.MethodPost, path+suffix, s.Core.ETag, "", map[string]any{}, &updated, http.StatusOK, http.StatusAccepted)
	if err != nil {
		return core.ProviderSandbox{}, err
	}
	return convert(updated), nil
}

func (a *Adapter) get(ctx context.Context, id string) (sandbox, error) {
	path, err := a.resourcePath(id)
	if err != nil {
		return sandbox{}, err
	}
	var out sandbox
	err = a.doJSON(ctx, http.MethodGet, path, "", "", nil, &out, http.StatusOK)
	return out, err
}

func (a *Adapter) resourcePath(id string) (string, error) {
	if strings.HasPrefix(id, "sandboxes/") {
		id = strings.TrimPrefix(id, "sandboxes/")
	}
	if id == "" || strings.ContainsAny(id, "/\\?#\x00\r\n") || id == "." || id == ".." {
		return "", errors.New("invalid Docker sandbox ID")
	}
	return "/v1/sandboxes/" + id, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (a *Adapter) doJSON(ctx context.Context, method, path, etag, idem string, in, out any, success ...int) error {
	u := *a.base
	basePath := strings.TrimRight(u.Path, "/")
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	u.Path = basePath + path
	// Preserve the management base path prefix and any query string.
	if i := strings.IndexByte(path, '?'); i >= 0 {
		u.Path = basePath + path[:i]
		u.RawQuery = path[i+1:]
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if etag != "" {
		req.Header.Set("If-Match", etag)
	}
	if idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		wrapped := fmt.Errorf("Docker Sandboxes API request failed: %w", err)
		if method == http.MethodPost || method == http.MethodDelete {
			return fmt.Errorf("%w: %v", core.ErrOutcomeUnknown, wrapped)
		}
		return wrapped
	}
	defer resp.Body.Close()
	for _, code := range success {
		if resp.StatusCode == code {
			if out == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				return nil
			}
			if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
				wrapped := fmt.Errorf("decode Docker Sandboxes API response: %w", err)
				if method == http.MethodPost || method == http.MethodDelete {
					return fmt.Errorf("%w: %v", core.ErrOutcomeUnknown, wrapped)
				}
				return wrapped
			}
			return nil
		}
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && (method == http.MethodPost || method == http.MethodDelete) {
		return fmt.Errorf("%w: Docker Sandboxes API returned unexpected HTTP %d after %s %s", core.ErrOutcomeUnknown, resp.StatusCode, method, path)
	}
	if (method == http.MethodPost || method == http.MethodDelete) && resp.StatusCode >= 500 {
		return fmt.Errorf("%w: Docker Sandboxes API returned HTTP %d", core.ErrOutcomeUnknown, resp.StatusCode)
	}
	return fmt.Errorf("Docker Sandboxes API %s: HTTP %d", method, resp.StatusCode)
}

func convert(s sandbox) core.ProviderSandbox {
	id := s.Name
	if strings.HasPrefix(id, "sandboxes/") {
		id = strings.TrimPrefix(id, "sandboxes/")
	}
	labels := s.Labels
	if labels == nil {
		labels = s.Core.Labels
	}
	created, _ := time.Parse(time.RFC3339Nano, s.Core.CreatedAt)
	state := core.RuntimeState(strings.ToLower(s.Core.Status))
	switch state {
	case "running":
		state = core.RuntimeRunning
	case "stopped":
		state = core.RuntimeStopped
	case "deleting":
		state = core.RuntimeDeleted
	case "creating", "starting", "stopping", "unspecified":
		state = core.RuntimePending
		// Preserve Docker's failed/degraded states. The core model currently has no
		// dedicated values for these; flattening them into running/stopped would lie.
	}
	return core.ProviderSandbox{NativeID: id, Name: s.DisplayName, State: state, Labels: labels, ObservedAt: created}
}
