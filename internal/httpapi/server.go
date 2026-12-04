package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/newnol/boxplane/internal/connections"
	"github.com/newnol/boxplane/internal/core"
	"github.com/newnol/boxplane/internal/users"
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
	ManagedOnConnection(string) int
}

type ConnectionInfo struct {
	ID           string          `json:"id"`
	Type         string          `json:"type"`
	Name         string          `json:"name"`
	Endpoint     string          `json:"endpoint,omitempty"`
	Status       string          `json:"status"`
	Capabilities []string        `json:"capabilities"`
	Projects     map[string]bool `json:"-"`
	// Grants lists projects an operator granted this connection at runtime.
	Grants []string `json:"grants,omitempty"`
	// Source is "env" for server configuration or "api" for runtime-added.
	Source string `json:"source,omitempty"`
}
type Server struct {
	service     Service
	tokens      TokenStore
	web         http.FileSystem
	connections map[string]ConnectionInfo
	store       *connections.Store
	users       *users.Store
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

// SetUserStore registers the runtime user registry. Principals from
// BOXPLANE_TOKENS resolve first, then tokens issued through the API.
func (s *Server) SetUserStore(store *users.Store) {
	s.users = store
}

// resolvePrincipal authenticates a request against configuration credentials
// first, then runtime-issued tokens. Revoked runtime tokens stop resolving
// immediately.
func (s *Server) resolvePrincipal(r *http.Request) (Principal, bool) {
	if p, ok := s.tokens.Principal(r); ok {
		return p, true
	}
	if s.users != nil {
		if rec, ok := s.users.PrincipalByToken(BearerToken(r)); ok {
			return principalFromRecord(rec), true
		}
	}
	return Principal{}, false
}

func principalFromRecord(rec users.Record) Principal {
	return Principal{ActorID: rec.ActorID, Role: rec.Role, Projects: rec.Projects, Connections: rec.Connections}
}

// SetConnectionStore registers the runtime connection registry. Connections
// added by operators through the API are authorized, listed and routed
// through it; nil keeps the static, configuration-only behavior.
func (s *Server) SetConnectionStore(store *connections.Store) {
	s.store = store
}

// connectionInfo resolves a connection from static configuration or the
// runtime store.
func (s *Server) connectionInfo(id string) (ConnectionInfo, bool) {
	if c, ok := s.connections[id]; ok {
		return c, true
	}
	if s.store != nil {
		if rec, err := s.store.Get(id); err == nil {
			return recordInfo(rec), true
		}
	}
	return ConnectionInfo{}, false
}

func recordInfo(rec connections.Record) ConnectionInfo {
	projects := map[string]bool{}
	for _, p := range rec.Projects {
		projects[p] = true
	}
	caps := rec.Capabilities
	if caps == nil {
		caps = []string{}
	}
	grants := rec.Grants
	if grants == nil {
		grants = []string{}
	}
	return ConnectionInfo{ID: rec.ID, Type: rec.Type, Name: rec.Name, Endpoint: rec.URL, Status: rec.Status, Capabilities: caps, Projects: projects, Grants: grants, Source: rec.Source}
}

// allConnections merges static configuration and runtime records, keyed by ID.
func (s *Server) allConnections() []ConnectionInfo {
	out := make([]ConnectionInfo, 0, len(s.connections))
	seen := map[string]bool{}
	for id, c := range s.connections {
		if s.store != nil {
			if rec, err := s.store.Get(id); err == nil {
				merged := recordInfo(rec)
				merged.Source = "env"
				out = append(out, merged)
				seen[id] = true
				continue
			}
		}
		out = append(out, c)
		seen[id] = true
	}
	if s.store != nil {
		for _, rec := range s.store.List() {
			if !seen[rec.ID] {
				out = append(out, recordInfo(rec))
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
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
		p, ok := s.resolvePrincipal(r)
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
		// Deterministic ordering: map iteration is randomized in Go.
		sort.Slice(projects, func(i, j int) bool { return projects[i]["id"] < projects[j]["id"] })
		jsonOut(w, 200, projects)
		return
	}
	if len(parts) == 5 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "projects" && parts[3] != "" {
		project := parts[3]
		if !p.CanProject(project, false) {
			writeError(w, 403, "forbidden", "project access denied", "")
			return
		}
		if r.Method == "GET" && len(parts) == 5 && parts[4] == "connections" {
			var out []ConnectionInfo
			for _, c := range s.allConnections() {
				if s.connectionAuthorized(p, project, c.ID) {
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
		if r.Method == "GET" {
			sb, e := s.service.GetSandboxForProject(p.ActorID, project, id, operator)
			if e != nil {
				serviceError(w, e)
				return
			}
			if !s.connectionAuthorized(p, project, sb.ConnectionID) {
				writeError(w, 403, "forbidden", "connection access revoked", "")
				return
			}
			jsonOut(w, 200, sb)
			return
		}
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
					// Same authorization as creation: the principal's own
					// connection mapping or an operator's project grant.
					// Without the grant fallback, a member could create a
					// sandbox on a granted connection but never see it.
					if !p.canUseProjectConnection(project, connection) && !(s.store != nil && s.store.HasGrant(project, connection)) {
						continue
					}
					// Scope by the record's project list, from static config
					// or the runtime store, so runtime connections honor
					// their configured scoping here too.
					if info, ok := s.connectionInfo(connection); !ok || (len(info.Projects) > 0 && !info.Projects[project]) {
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
	if len(parts) >= 3 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "connections" {
		if !s.requireOperator(w, p) {
			return
		}
		if s.store == nil {
			writeError(w, 501, "not_enabled", "runtime connection management is not enabled on this server", "")
			return
		}
		if len(parts) == 3 {
			switch r.Method {
			case http.MethodGet:
				out := s.allConnections()
				if out == nil {
					out = []ConnectionInfo{}
				}
				jsonOut(w, 200, out)
				return
			case http.MethodPost:
				s.addConnection(w, r)
				return
			}
		}
		if len(parts) == 4 {
			id := parts[3]
			switch {
			case r.Method == http.MethodPut:
				s.updateConnection(w, r, id)
				return
			case r.Method == http.MethodDelete:
				s.removeConnection(w, r, p, id)
				return
			}
		}
	}
	if len(parts) == 4 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "connections" && parts[3] == "test" && r.Method == http.MethodPost {
		if !s.requireOperator(w, p) {
			return
		}
		if s.store == nil {
			writeError(w, 501, "not_enabled", "runtime connection management is not enabled on this server", "")
			return
		}
		var body struct {
			connections.Record
			// Token verifies a credential transiently; it is never persisted
			// or echoed back.
			Token string `json:"token,omitempty"`
		}
		if err := decode(r, &body); err != nil {
			writeError(w, 400, "invalid_request", "invalid connection request", "")
			return
		}
		body.Record.ID = strings.TrimSpace(body.Record.ID)
		body.Record.Type = strings.ToLower(strings.TrimSpace(body.Record.Type))
		res, err := s.store.Test(r.Context(), body.Record, body.Token)
		if err != nil && !errors.Is(err, connections.ErrInvalidSpec) {
			serviceError(w, err)
			return
		}
		jsonOut(w, 200, res)
		return
	}
	if len(parts) == 6 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "projects" && parts[4] == "connections" {
		project, id := parts[3], parts[5]
		// Workspace operators manage grants for any project; a project
		// operator only for their own project.
		if p.Role != "operator" {
			if !p.CanProject(project, false) || p.Projects[project] != "operator" {
				writeError(w, 403, "forbidden", "only operators manage connection grants", "")
				return
			}
		}
		if s.store == nil {
			writeError(w, 501, "not_enabled", "runtime connection management is not enabled on this server", "")
			return
		}
		switch r.Method {
		case http.MethodPut:
			if err := s.store.Grant(project, id); err != nil {
				s.connectionStoreError(w, err)
				return
			}
			jsonOut(w, 200, map[string]any{"projectId": project, "connectionId": id, "granted": true})
			return
		case http.MethodDelete:
			if err := s.store.Revoke(project, id); err != nil {
				s.connectionStoreError(w, err)
				return
			}
			jsonOut(w, 200, map[string]any{"projectId": project, "connectionId": id, "granted": false})
			return
		}
	}
	if len(parts) >= 3 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "users" {
		if !s.requireOperator(w, p) {
			return
		}
		if s.users == nil {
			writeError(w, 501, "not_enabled", "runtime user management is not enabled on this server", "")
			return
		}
		if len(parts) == 3 {
			switch r.Method {
			case http.MethodGet:
				out := make([]map[string]any, 0)
				for _, rec := range s.users.List() {
					out = append(out, userView(rec, s.users.ActiveTokens(rec.ActorID)))
				}
				jsonOut(w, 200, out)
				return
			case http.MethodPost:
				s.createUser(w, r)
				return
			}
		}
		if len(parts) == 4 {
			actor := parts[3]
			switch r.Method {
			case http.MethodGet:
				rec, err := s.users.Get(actor)
				if err != nil {
					s.userStoreError(w, err)
					return
				}
				jsonOut(w, 200, userView(rec, s.users.ActiveTokens(actor)))
				return
			case http.MethodPut:
				s.updateUser(w, r, p, actor)
				return
			case http.MethodDelete:
				if actor == p.ActorID {
					writeError(w, 409, "self_delete", "operators cannot delete their own account; another operator must do it", "")
					return
				}
				rec, err := s.users.Get(actor)
				if err != nil {
					s.userStoreError(w, err)
					return
				}
				if rec.Role == "operator" && !s.hasOtherOperator(actor) {
					writeError(w, 409, "last_operator", "cannot remove the last operator; promote another operator first", "")
					return
				}
				if err := s.users.Delete(actor); err != nil {
					s.userStoreError(w, err)
					return
				}
				jsonOut(w, 200, map[string]any{"actorId": actor, "deleted": true})
				return
			}
		}
		if len(parts) == 5 && (parts[4] == "disable" || parts[4] == "enable") && r.Method == http.MethodPost {
			s.setUserDisabled(w, p, parts[3], parts[4] == "disable")
			return
		}
		if len(parts) == 5 && parts[4] == "tokens" {
			actor := parts[3]
			switch r.Method {
			case http.MethodGet:
				s.listTokens(w, actor)
				return
			case http.MethodPost:
				s.issueToken(w, r, actor)
				return
			}
		}
		if len(parts) == 6 && parts[4] == "tokens" && r.Method == http.MethodDelete {
			if err := s.users.RevokeToken(parts[3], parts[5]); err != nil {
				s.userStoreError(w, err)
				return
			}
			jsonOut(w, 200, map[string]any{"actorId": parts[3], "tokenId": parts[5], "revoked": true})
			return
		}
	}
	// Self-service: any runtime user manages their own tokens without an
	// operator. Configuration (env) credentials have no runtime record.
	if len(parts) >= 3 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "me" {
		if s.users == nil {
			writeError(w, 501, "not_enabled", "runtime user management is not enabled on this server", "")
			return
		}
		rec, err := s.users.Get(p.ActorID)
		if err != nil {
			writeError(w, 404, "no_runtime_user", "this credential does not belong to a runtime user", "")
			return
		}
		if len(parts) == 3 && r.Method == http.MethodGet {
			jsonOut(w, 200, userView(rec, s.users.ActiveTokens(p.ActorID)))
			return
		}
		if len(parts) == 4 && parts[3] == "tokens" {
			switch r.Method {
			case http.MethodGet:
				s.listTokens(w, p.ActorID)
				return
			case http.MethodPost:
				s.issueToken(w, r, p.ActorID)
				return
			}
		}
		if len(parts) == 5 && parts[3] == "tokens" && r.Method == http.MethodDelete {
			if err := s.users.RevokeToken(p.ActorID, parts[4]); err != nil {
				s.userStoreError(w, err)
				return
			}
			jsonOut(w, 200, map[string]any{"actorId": p.ActorID, "tokenId": parts[4], "revoked": true})
			return
		}
	}
	writeError(w, 404, "not_found", "route not found", "")
}

func userView(rec users.Record, activeTokens int) map[string]any {
	out := map[string]any{
		"actorId":      rec.ActorID,
		"role":         rec.Role,
		"projects":     rec.Projects,
		"connections":  rec.Connections,
		"source":       rec.Source,
		"disabled":     !rec.DisabledAt.IsZero(),
		"disabledAt":   rec.DisabledAt,
		"createdAt":    rec.CreatedAt,
		"updatedAt":    rec.UpdatedAt,
		"activeTokens": activeTokens,
	}
	if out["projects"] == nil {
		out["projects"] = map[string]string{}
	}
	if rec.DisabledAt.IsZero() {
		out["disabledAt"] = nil
	}
	return out
}

// tokenView maps a credential to its API view: metadata only, never the hash
// or plaintext. Zero timestamps are omitted rather than serialized as the
// zero time.
func tokenView(t users.Token) map[string]any {
	var expiresAt, lastUsedAt, revokedAt any
	if !t.ExpiresAt.IsZero() {
		expiresAt = t.ExpiresAt
	}
	if !t.LastUsedAt.IsZero() {
		lastUsedAt = t.LastUsedAt
	}
	if !t.RevokedAt.IsZero() {
		revokedAt = t.RevokedAt
	}
	return map[string]any{
		"id":         t.ID,
		"name":       t.Name,
		"createdAt":  t.CreatedAt,
		"expiresAt":  expiresAt,
		"lastUsedAt": lastUsedAt,
		"revokedAt":  revokedAt,
		"active":     t.RevokedAt.IsZero() && !t.Expired(),
	}
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	var body struct {
		users.Record
	}
	if err := decode(r, &body); err != nil {
		writeError(w, 400, "invalid_request", "invalid user request", "")
		return
	}
	body.Record.ActorID = strings.TrimSpace(body.Record.ActorID)
	if body.Record.ActorID == "" {
		writeError(w, 400, "invalid_request", "actorId is required", "")
		return
	}
	// Actor IDs are the join key for ownership; refusing overlaps with
	// configuration credentials keeps one identity per actor.
	for _, existing := range s.tokens {
		if existing.ActorID == body.Record.ActorID {
			writeError(w, 409, "actor_conflict", "actorId is already used by a configuration credential", "")
			return
		}
	}
	rec, err := s.users.Create(body.Record)
	if err != nil {
		s.userStoreError(w, err)
		return
	}
	jsonOut(w, 201, userView(rec, 0))
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request, p Principal, actor string) {
	var body struct {
		users.Record
	}
	if err := decode(r, &body); err != nil {
		writeError(w, 400, "invalid_request", "invalid user request", "")
		return
	}
	old, err := s.users.Get(actor)
	if err != nil {
		s.userStoreError(w, err)
		return
	}
	// Self- and lockout-protection: an operator cannot demote or remove
	// themselves, and the last operator cannot be demoted by anyone.
	if actor == p.ActorID && old.Role == "operator" && body.Role != "operator" {
		writeError(w, 409, "self_demote", "operators cannot demote their own account; another operator must do it", "")
		return
	}
	if old.Role == "operator" && body.Role != "operator" && !s.hasOtherOperator(actor) {
		writeError(w, 409, "last_operator", "cannot demote the last operator; promote another operator first", "")
		return
	}
	rec, err := s.users.Update(actor, body.Record)
	if err != nil {
		s.userStoreError(w, err)
		return
	}
	jsonOut(w, 200, userView(rec, s.users.ActiveTokens(actor)))
}

// setUserDisabled suspends or re-enables an account. Disabling yourself and
// disabling the last operator are refused.
func (s *Server) setUserDisabled(w http.ResponseWriter, p Principal, actor string, disabled bool) {
	if disabled {
		if actor == p.ActorID {
			writeError(w, 409, "self_disable", "operators cannot disable their own account; another operator must do it", "")
			return
		}
		rec, err := s.users.Get(actor)
		if err != nil {
			s.userStoreError(w, err)
			return
		}
		if rec.Role == "operator" && !s.hasOtherOperator(actor) {
			writeError(w, 409, "last_operator", "cannot disable the last operator; promote another operator first", "")
			return
		}
	}
	rec, err := s.users.SetDisabled(actor, disabled)
	if err != nil {
		s.userStoreError(w, err)
		return
	}
	jsonOut(w, 200, userView(rec, s.users.ActiveTokens(actor)))
}

// hasOtherOperator reports whether an operator other than actor would remain
// after a change, counting configuration credentials and enabled runtime
// users. Disabled runtime operators cannot authenticate and do not count.
func (s *Server) hasOtherOperator(actor string) bool {
	for _, p := range s.tokens {
		if p.Role == "operator" && p.ActorID != actor {
			return true
		}
	}
	if s.users != nil {
		for _, rec := range s.users.List() {
			if rec.Role == "operator" && rec.ActorID != actor && rec.DisabledAt.IsZero() {
				return true
			}
		}
	}
	return false
}

// listTokens writes the credential list of one user: metadata only.
func (s *Server) listTokens(w http.ResponseWriter, actor string) {
	tokens, err := s.users.Tokens(actor)
	if err != nil {
		s.userStoreError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(tokens))
	for _, t := range tokens {
		out = append(out, tokenView(t))
	}
	jsonOut(w, 200, out)
}

// issueToken mints one credential for actor, shared by the operator route and
// the self-service /me route. A positive ttlHours adds an expiry; zero mints
// a non-expiring token. The plaintext is returned exactly once and never
// stored.
func (s *Server) issueToken(w http.ResponseWriter, r *http.Request, actor string) {
	var body struct {
		Name     string `json:"name,omitempty"`
		TTLHours int64  `json:"ttlHours,omitempty"`
	}
	if err := decode(r, &body); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, 400, "invalid_request", "invalid token request", "")
		return
	}
	if body.TTLHours < 0 {
		writeError(w, 400, "invalid_request", "ttlHours must be positive", "")
		return
	}
	var ttl time.Duration
	if body.TTLHours > 0 {
		ttl = time.Duration(body.TTLHours) * time.Hour
	}
	plaintext, tok, err := s.users.IssueToken(actor, body.Name, ttl)
	if err != nil {
		s.userStoreError(w, err)
		return
	}
	var expiresAt any
	if !tok.ExpiresAt.IsZero() {
		expiresAt = tok.ExpiresAt
	}
	jsonOut(w, 201, map[string]any{"actorId": actor, "tokenId": tok.ID, "name": tok.Name, "token": plaintext, "expiresAt": expiresAt})
}

func (s *Server) userStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, users.ErrNotFound):
		writeError(w, 404, "not_found", "user not found", "")
	case errors.Is(err, users.ErrConflict):
		writeError(w, 409, "actor_conflict", "actorId already exists", "")
	case errors.Is(err, users.ErrInvalid):
		writeError(w, 400, "invalid_user", err.Error(), "")
	case errors.Is(err, users.ErrTokenLimit):
		writeError(w, 409, "token_limit", "active token limit reached; revoke unused tokens first", "")
	default:
		writeError(w, 502, "provider_error", "user operation failed", "")
	}
}

func (s *Server) requireOperator(w http.ResponseWriter, p Principal) bool {
	if p.Role != "operator" {
		writeError(w, 403, "forbidden", "operator role required", "")
		return false
	}
	return true
}

func (s *Server) addConnection(w http.ResponseWriter, r *http.Request) {
	var body struct {
		connections.Record
		Token string `json:"token,omitempty"`
	}
	if err := decode(r, &body); err != nil {
		writeError(w, 400, "invalid_request", "invalid connection request", "")
		return
	}
	body.Record.ID = strings.TrimSpace(body.Record.ID)
	body.Record.Type = strings.ToLower(strings.TrimSpace(body.Record.Type))
	body.Record.Name = strings.TrimSpace(body.Record.Name)
	if body.Token != "" {
		writeError(w, 400, "invalid_request", "connection secrets are referenced by tokenEnv, not stored inline; use /connections/test to verify a credential", "")
		return
	}
	_, existed := func() (connections.Record, bool) {
		rec, err := s.store.Get(body.Record.ID)
		return rec, err == nil
	}()
	rec, err := s.store.Add(body.Record)
	if err != nil {
		s.connectionStoreError(w, err)
		return
	}
	status := 201
	if existed {
		status = 200
	}
	jsonOut(w, status, recordInfo(rec))
}

// updateConnection replaces the editable configuration of a runtime
// connection. Grants and creation time are preserved; like add, inline
// secrets are refused.
func (s *Server) updateConnection(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		connections.Record
		Token string `json:"token,omitempty"`
	}
	if err := decode(r, &body); err != nil {
		writeError(w, 400, "invalid_request", "invalid connection request", "")
		return
	}
	body.Record.Type = strings.ToLower(strings.TrimSpace(body.Record.Type))
	if body.Token != "" {
		writeError(w, 400, "invalid_request", "connection secrets are referenced by tokenEnv, not stored inline; use /connections/test to verify a credential", "")
		return
	}
	rec, err := s.store.Update(id, body.Record)
	if err != nil {
		s.connectionStoreError(w, err)
		return
	}
	jsonOut(w, 200, recordInfo(rec))
}

func (s *Server) removeConnection(w http.ResponseWriter, r *http.Request, p Principal, id string) {
	rec, err := s.store.Get(id)
	if err != nil {
		s.connectionStoreError(w, err)
		return
	}
	if rec.Source != connections.SourceAPI {
		writeError(w, 403, "env_managed", "connection is managed by server configuration", "")
		return
	}
	if n := s.service.ManagedOnConnection(id); n > 0 {
		writeError(w, 409, "connection_in_use", fmt.Sprintf("connection still manages %d sandbox(es); delete them or move them first", n), "")
		return
	}
	if err := s.store.Remove(id); err != nil {
		s.connectionStoreError(w, err)
		return
	}
	jsonOut(w, 200, map[string]any{"id": id, "removed": true})
}

func (s *Server) connectionStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, connections.ErrNotFound):
		writeError(w, 404, "not_found", "connection not found", "")
	case errors.Is(err, connections.ErrConflict):
		writeError(w, 409, "connection_conflict", "connection ID already exists with a different configuration", "")
	case errors.Is(err, connections.ErrEnvManaged):
		writeError(w, 403, "env_managed", "connection is managed by server configuration", "")
	case errors.Is(err, connections.ErrInvalidSpec):
		writeError(w, 400, "invalid_connection", err.Error(), "")
	default:
		writeError(w, 502, "provider_error", "connection operation failed", "")
	}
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
	info, ok := s.connectionInfo(connection)
	if !ok {
		return false
	}
	granted := func(project string) bool {
		if !p.CanProject(project, false) {
			return false
		}
		if p.canUseProjectConnection(project, connection) {
			return true
		}
		return s.store != nil && s.store.HasGrant(project, connection)
	}
	scopeOK := func(project string) bool {
		return len(info.Projects) == 0 || info.Projects[project]
	}
	if project != "" {
		return granted(project) && scopeOK(project)
	}
	for project := range p.Projects {
		if granted(project) && scopeOK(project) {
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
