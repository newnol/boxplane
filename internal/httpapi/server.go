package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/newnol/boxplane/internal/core"
)

type Service interface {
	CreateSandbox(context.Context, core.CreateSandboxRequest) (core.CreateSandboxResult, error)
	GetOperationForProject(string, string, string, bool) (core.Operation, error)
	GetSandboxForProject(string, string, string, bool) (core.Sandbox, error)
	RequestDeleteForProject(context.Context, string, string, string, string, bool) (core.Operation, error)
	RequestActionForProject(context.Context, string, string, string, core.Action, string, bool) (core.Operation, error)
	Dispatch(context.Context, string) (core.Operation, error)
	DispatchAction(context.Context, string) (core.Operation, error)
	Inventory(string) core.InventorySnapshot
	SyncInventory(context.Context, string) (core.InventorySnapshot, error)
}

type ConnectionInfo struct {
	ID           string          `json:"id"`
	Type         string          `json:"type"`
	Name         string          `json:"name"`
	Endpoint     string          `json:"endpoint,omitempty"`
	Status       string          `json:"status"`
	Capabilities []string        `json:"capabilities"`
	Projects     map[string]bool `json:"-"`
}
type Server struct {
	service     Service
	tokens      TokenStore
	web         http.FileSystem
	connections map[string]ConnectionInfo
}

func New(s Service, tokens TokenStore, web http.FileSystem) *Server {
	return &Server{service: s, tokens: tokens, web: web, connections: map[string]ConnectionInfo{}}
}

// SetConnections registers provider connections loaded from server configuration.
// Client-supplied connection IDs are accepted only when present here and granted.
func (s *Server) SetConnections(connections []ConnectionInfo) {
	for _, c := range connections {
		s.connections[c.ID] = c
	}
}
func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serve) }

type principalKey struct{}

func actor(r *http.Request) Principal {
	p, _ := r.Context().Value(principalKey{}).(Principal)
	return p
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/healthz" {
		if r.Method != "GET" {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		jsonOut(w, 200, map[string]string{"status": "ok"})
		return
	}
	if r.URL.Path == "/mcp" {
		s.ServeMCP(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/v1/") {
		p, ok := s.tokens.Principal(r)
		if !ok {
			writeError(w, 401, "unauthorized", "valid bearer credential required", "")
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), principalKey{}, p))
		s.api(w, r)
		return
	}
	if s.web == nil {
		http.NotFound(w, r)
		return
	}
	name := path.Clean("/" + r.URL.Path)
	if name == "/" {
		name = "/index.html"
	}
	f, err := s.web.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}
func (s *Server) api(w http.ResponseWriter, r *http.Request) {
	p := actor(r)
	parts := splitPath(r.URL.Path)
	if r.URL.Path == "/api/v1/projects" && r.Method == "GET" {
		projects := make([]map[string]string, 0, len(p.Projects))
		for id, role := range p.Projects {
			projects = append(projects, map[string]string{"id": id, "name": id, "role": role})
		}
		jsonOut(w, 200, projects)
		return
	}
	if len(parts) >= 4 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "projects" && parts[3] != "" {
		project := parts[3]
		if !p.CanProject(project, false) {
			writeError(w, 403, "forbidden", "project access denied", "")
			return
		}
		if r.Method == "GET" && len(parts) == 5 && parts[4] == "connections" {
			var out []ConnectionInfo
			for id, c := range s.connections {
				if s.connectionAuthorized(p, project, id) {
					out = append(out, c)
				}
			}
			jsonOut(w, 200, out)
			return
		}
		if r.Method == "POST" && len(parts) == 5 && parts[4] == "sandboxes" {
			s.createSandbox(w, r, p, project)
			return
		}
	}
	if len(parts) == 4 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "operations" && r.Method == "GET" {
		project := r.URL.Query().Get("projectId")
		if project != "" && !p.CanProject(project, false) {
			writeError(w, 403, "forbidden", "project access denied", "")
			return
		}
		var op core.Operation
		var err error
		projects := []string{project}
		if project == "" {
			projects = make([]string, 0, len(p.Projects))
			for id := range p.Projects {
				projects = append(projects, id)
			}
		}
		for _, candidate := range projects {
			if !p.CanProject(candidate, false) {
				continue
			}
			op, err = s.service.GetOperationForProject(p.ActorID, candidate, parts[3], p.Projects[candidate] == "operator" || p.Role == "operator")
			if err == nil {
				break
			}
		}
		if err != nil {
			serviceError(w, err)
			return
		}
		jsonOut(w, 200, op)
		return
	}
	if len(parts) == 4 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "sandboxes" {
		id := parts[3]
		project := r.URL.Query().Get("projectId")
		if project == "" {
			project = p.projectForSandbox(s.service, id)
		}
		if !p.CanProject(project, false) {
			writeError(w, 403, "forbidden", "project access denied", "")
			return
		}
		operator := p.Projects[project] == "operator" || p.Role == "operator"
		if r.Method == "DELETE" {
			sb, e := s.service.GetSandboxForProject(p.ActorID, project, id, operator)
			if e != nil {
				serviceError(w, e)
				return
			}
			if !s.connectionAuthorized(p, project, sb.ConnectionID) {
				writeError(w, 403, "forbidden", "connection access revoked", "")
				return
			}
			op, e := s.service.RequestDeleteForProject(r.Context(), p.ActorID, project, id, idempotency(r), operator)
			if e != nil {
				serviceError(w, e)
				return
			}
			jsonOut(w, 202, map[string]any{"sandboxId": id, "operationId": op.ID, "state": op.State})
			return
		}
	}
	if len(parts) == 5 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "sandboxes" && parts[4] == "actions" && r.Method == "POST" {
		id := parts[3]
		project := r.URL.Query().Get("projectId")
		if project == "" {
			project = p.projectForSandbox(s.service, id)
		}
		if !p.CanProject(project, false) {
			writeError(w, 403, "forbidden", "project access denied", "")
			return
		}
		opRole := p.Projects[project] == "operator" || p.Role == "operator"
		sb, e := s.service.GetSandboxForProject(p.ActorID, project, id, opRole)
		if e != nil {
			serviceError(w, e)
			return
		}
		if !s.connectionAuthorized(p, project, sb.ConnectionID) {
			writeError(w, 403, "forbidden", "connection access revoked", "")
			return
		}
		var body struct {
			Action core.Action `json:"action"`
		}
		if decode(r, &body) != nil {
			writeError(w, 400, "invalid_request", "invalid action request", "")
			return
		}
		op, e := s.service.RequestActionForProject(r.Context(), p.ActorID, project, id, body.Action, idempotency(r), opRole)
		if e != nil {
			serviceError(w, e)
			return
		}
		jsonOut(w, 202, map[string]any{"sandboxId": id, "operationId": op.ID, "state": op.State})
		return
	}
	if len(parts) == 5 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "connections" && parts[4] == "inventory" && r.Method == "GET" {
		connection := parts[3]
		if !s.connectionAuthorized(p, "", connection) {
			writeError(w, 403, "forbidden", "connection access denied", "")
			return
		}
		snap, e := s.service.SyncInventory(r.Context(), connection)
		if e != nil {
			// A failed refresh preserves and returns the previous snapshot as stale;
			// provider error remains visible without replacing good inventory.
			snap = s.service.Inventory(connection)
		}
		if p.Role != "operator" {
			filtered := make([]core.InventoryItem, 0, len(snap.Items))
			for _, item := range snap.Items {
				if !item.Managed || item.SandboxID == "" {
					continue
				}
				for project, role := range p.Projects {
					if !p.canUseProjectConnection(project, connection) {
						continue
					}
					if len(s.connections[connection].Projects) > 0 && !s.connections[connection].Projects[project] {
						continue
					}
					if _, e := s.service.GetSandboxForProject(p.ActorID, project, item.SandboxID, role == "operator"); e == nil {
						filtered = append(filtered, item)
						break
					}
				}
			}
			snap.Items = filtered
		}
		jsonOut(w, 200, snap)
		return
	}
	writeError(w, 404, "not_found", "route not found", "")
}
func (s *Server) createSandbox(w http.ResponseWriter, r *http.Request, p Principal, project string) {
	var body struct {
		ConnectionID    string `json:"connectionId"`
		Template        string `json:"template"`
		TemplateVersion string `json:"templateVersion"`
		IdempotencyKey  string `json:"idempotencyKey"`
	}
	if err := decode(r, &body); err != nil {
		writeError(w, 400, "invalid_request", "invalid JSON body", "")
		return
	}
	if body.IdempotencyKey == "" {
		body.IdempotencyKey = idempotency(r)
	}
	if body.IdempotencyKey == "" {
		writeError(w, 400, "idempotency_key_required", "Idempotency-Key is required", "")
		return
	}
	if !s.connectionAuthorized(p, project, body.ConnectionID) {
		writeError(w, 403, "forbidden", "connection is not granted to project", "")
		return
	}
	result, err := s.service.CreateSandbox(r.Context(), core.CreateSandboxRequest{ActorID: p.ActorID, ProjectID: project, ConnectionID: body.ConnectionID, TemplateVersion: body.TemplateVersion, IdempotencyKey: body.IdempotencyKey})
	if err != nil {
		serviceError(w, err)
		return
	}
	jsonOut(w, 202, map[string]any{"sandboxId": result.Sandbox.ID, "operationId": result.Operation.ID, "state": result.Operation.State})
}
func (s *Server) connectionAuthorized(p Principal, project, connection string) bool {
	c, ok := s.connections[connection]
	if !ok {
		return false
	}
	if project != "" {
		if !p.CanProject(project, false) || !p.canUseProjectConnection(project, connection) {
			return false
		}
		if len(c.Projects) > 0 && !c.Projects[project] {
			return false
		}
		return true
	}
	for project := range p.Projects {
		if p.canUseProjectConnection(project, connection) && (len(c.Projects) == 0 || c.Projects[project]) {
			return true
		}
	}
	return false
}

func (p Principal) canUseConnection(connection string) bool {
	if p.Role == "operator" {
		return true
	}
	for project := range p.Projects {
		if p.canUseProjectConnection(project, connection) {
			return true
		}
	}
	return false
}
func (p Principal) canUseProjectConnection(project, connection string) bool {
	if !p.CanProject(project, false) || connection == "" {
		return false
	}
	for _, id := range p.Connections[project] {
		if id == connection {
			return true
		}
	}
	return false
}
func (p Principal) projectForSandbox(s Service, id string) string {
	for project, role := range p.Projects {
		sb, e := s.GetSandboxForProject(p.ActorID, project, id, role == "operator" || p.Role == "operator")
		if e == nil && sb.ID != "" {
			return project
		}
	}
	return ""
}
func splitPath(v string) []string        { a := strings.Split(strings.Trim(v, "/"), "/"); return a }
func idempotency(r *http.Request) string { return strings.TrimSpace(r.Header.Get("Idempotency-Key")) }
func decode(r *http.Request, v any) error {
	defer r.Body.Close()
	d := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	d.DisallowUnknownFields()
	return d.Decode(v)
}
func jsonOut(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func writeError(w http.ResponseWriter, status int, code, msg, op string) {
	x := map[string]string{"code": code, "message": msg}
	if op != "" {
		x["operationId"] = op
	}
	jsonOut(w, status, x)
}
func serviceError(w http.ResponseWriter, err error) {
	var status int
	var code string
	switch {
	case errors.Is(err, core.ErrNotFound):
		status, code = 404, "not_found"
	case errors.Is(err, core.ErrForbidden):
		status, code = 403, "forbidden"
	case errors.Is(err, core.ErrConflict):
		status, code = 409, "idempotency_conflict"
	case errors.Is(err, core.ErrQuota):
		status, code = 409, "project_budget_reached"
	case errors.Is(err, core.ErrOutcomeUnknown):
		status, code = 202, "outcome_unknown"
		writeError(w, status, code, "Provider result is being reconciled", "")
		return
	default:
		status, code = 502, "provider_error"
		writeError(w, status, code, "Provider operation failed", "")
		return
	}
	writeError(w, status, code, err.Error(), "")
}
