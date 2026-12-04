package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sort"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/newnol/boxplane/internal/core"
)

// ServeMCP exposes the control plane as MCP tools over Streamable HTTP at
// /mcp. It resolves the caller's principal from the same bearer credential
// store as /api/v1, so every token, role, project grant and quota applies
// identically to the REST API. The transport is stateless: each request is
// self-contained, which is the most client- and proxy-friendly mode.
func (s *Server) ServeMCP(w http.ResponseWriter, r *http.Request) {
	p, ok := s.resolvePrincipal(r)
	if !ok {
		writeError(w, 401, "unauthorized", "valid bearer credential required", "")
		return
	}
	server := newMCPServer(s, p)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless: true,
	})
	handler.ServeHTTP(w, r)
}

// toolError keeps the REST API's error semantics inside MCP tool results.
func toolError(err error) error {
	switch {
	case errors.Is(err, core.ErrNotFound):
		return fmt.Errorf("not found: %w", err)
	case errors.Is(err, core.ErrForbidden):
		return fmt.Errorf("forbidden: %w", err)
	case errors.Is(err, core.ErrConflict):
		return fmt.Errorf("idempotency conflict (same key, different payload): %w", err)
	case errors.Is(err, core.ErrQuota):
		return fmt.Errorf("project concurrency quota reached: %w", err)
	case errors.Is(err, core.ErrOutcomeUnknown):
		return fmt.Errorf("outcome unknown, reconciliation in progress: %w", err)
	default:
		return err
	}
}

func randomKey() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}

func (s *Server) opRole(p Principal, project string) bool {
	return p.Projects[project] == "operator" || p.Role == "operator"
}

func newMCPServer(s *Server, p Principal) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{
		Name:    "boxplane",
		Version: "0.1.0",
	}, &mcp.ServerOptions{
		Instructions: "Boxplane sandbox control plane. List your projects and connections, create sandboxes on granted connections, track operations, control sandbox runtime state and inspect inventory. Permissions and quotas follow your Boxplane token.",
	})

	// ---------- identity and inventory of what the caller may use ----------

	type projectOut struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Role string `json:"role"`
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_projects",
		Description: "List the projects this credential can access, with the caller's role in each.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, []projectOut, error) {
		out := make([]projectOut, 0, len(p.Projects))
		for id, role := range p.Projects {
			out = append(out, projectOut{ID: id, Name: id, Role: role})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
		return nil, out, nil
	})

	type listConnsIn struct {
		Project string `json:"project" jsonschema:"project ID"`
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_connections",
		Description: "List the provider connections granted to a project, with type, status and capabilities. Use the connection id when creating a sandbox.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in listConnsIn) (*mcp.CallToolResult, []ConnectionInfo, error) {
		if !p.CanProject(in.Project, false) {
			return nil, nil, fmt.Errorf("project access denied: %s", in.Project)
		}
		var out []ConnectionInfo
		for _, c := range s.allConnections() {
			if s.connectionAuthorized(p, in.Project, c.ID) {
				out = append(out, c)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
		if out == nil {
			out = []ConnectionInfo{}
		}
		return nil, out, nil
	})

	// ---------- sandbox lifecycle ----------

	type createIn struct {
		Project         string `json:"project" jsonschema:"project ID from list_projects"`
		Connection      string `json:"connection" jsonschema:"connection ID from list_connections"`
		TemplateVersion string `json:"template_version" jsonschema:"template version to create, e.g. v1"`
		IdempotencyKey  string `json:"idempotency_key,omitempty" jsonschema:"optional; reuse to safely retry the same create"`
	}
	type createOut struct {
		SandboxID   string `json:"sandbox_id"`
		OperationID string `json:"operation_id"`
		State       string `json:"state"`
		Reused      bool   `json:"reused"`
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "create_sandbox",
		Description: "Create a sandbox on a granted connection. Returns the sandbox and the queued operation; track it with get_operation until state is succeeded.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in createIn) (*mcp.CallToolResult, *createOut, error) {
		if !p.CanProject(in.Project, false) {
			return nil, nil, fmt.Errorf("project access denied: %s", in.Project)
		}
		if !s.connectionAuthorized(p, in.Project, in.Connection) {
			return nil, nil, fmt.Errorf("connection %q is not granted to project %s", in.Connection, in.Project)
		}
		if in.IdempotencyKey == "" {
			in.IdempotencyKey = randomKey()
		}
		result, err := s.service.CreateSandbox(ctx, core.CreateSandboxRequest{
			ActorID:         p.ActorID,
			ProjectID:       in.Project,
			ConnectionID:    in.Connection,
			TemplateVersion: in.TemplateVersion,
			IdempotencyKey:  in.IdempotencyKey,
		})
		if err != nil {
			return nil, nil, toolError(err)
		}
		return nil, &createOut{
			SandboxID:   result.Sandbox.ID,
			OperationID: result.Operation.ID,
			State:       string(result.Operation.State),
			Reused:      result.Reused,
		}, nil
	})

	type getSandboxIn struct {
		Project   string `json:"project" jsonschema:"project ID"`
		SandboxID string `json:"sandbox_id" jsonschema:"sandbox ID"`
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_sandbox",
		Description: "Read one sandbox: runtime state, connection, template, provider native ID, timestamps.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in getSandboxIn) (*mcp.CallToolResult, *core.Sandbox, error) {
		if !p.CanProject(in.Project, false) {
			return nil, nil, fmt.Errorf("project access denied: %s", in.Project)
		}
		sb, err := s.service.GetSandboxForProject(p.ActorID, in.Project, in.SandboxID, s.opRole(p, in.Project))
		if err != nil {
			return nil, nil, toolError(err)
		}
		return nil, &sb, nil
	})

	type getOpIn struct {
		Project     string `json:"project" jsonschema:"project ID"`
		OperationID string `json:"operation_id" jsonschema:"operation ID from create_sandbox or sandbox_action"`
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_operation",
		Description: "Track a queued or running operation (create/action) until it reaches succeeded or failed. Reconciling means the provider outcome is being verified.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in getOpIn) (*mcp.CallToolResult, *core.Operation, error) {
		if !p.CanProject(in.Project, false) {
			return nil, nil, fmt.Errorf("project access denied: %s", in.Project)
		}
		op, err := s.service.GetOperationForProject(p.ActorID, in.Project, in.OperationID, s.opRole(p, in.Project))
		if err != nil {
			return nil, nil, toolError(err)
		}
		return nil, &op, nil
	})

	type actionIn struct {
		Project        string `json:"project" jsonschema:"project ID"`
		SandboxID      string `json:"sandbox_id" jsonschema:"sandbox ID"`
		Action         string `json:"action" jsonschema:"one of: start, stop, resume, retry-setup"`
		IdempotencyKey string `json:"idempotency_key,omitempty" jsonschema:"optional; reuse to safely retry the same action"`
	}
	type actionOut struct {
		SandboxID   string `json:"sandbox_id"`
		OperationID string `json:"operation_id"`
		State       string `json:"state"`
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "sandbox_action",
		Description: "Start, stop, resume or retry-setup of a sandbox the caller can access. Returns the queued operation; track it with get_operation.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in actionIn) (*mcp.CallToolResult, *actionOut, error) {
		if !p.CanProject(in.Project, false) {
			return nil, nil, fmt.Errorf("project access denied: %s", in.Project)
		}
		switch core.Action(in.Action) {
		case core.ActionStart, core.ActionStop, core.ActionResume, core.ActionRetrySetup:
		default:
			return nil, nil, fmt.Errorf("unsupported action %q (use start, stop, resume or retry-setup)", in.Action)
		}
		opRole := s.opRole(p, in.Project)
		sb, err := s.service.GetSandboxForProject(p.ActorID, in.Project, in.SandboxID, opRole)
		if err != nil {
			return nil, nil, toolError(err)
		}
		if !s.connectionAuthorized(p, in.Project, sb.ConnectionID) {
			return nil, nil, fmt.Errorf("connection access revoked")
		}
		if in.IdempotencyKey == "" {
			in.IdempotencyKey = randomKey()
		}
		op, err := s.service.RequestActionForProject(ctx, p.ActorID, in.Project, in.SandboxID, core.Action(in.Action), in.IdempotencyKey, opRole)
		if err != nil {
			return nil, nil, toolError(err)
		}
		return nil, &actionOut{
			SandboxID:   in.SandboxID,
			OperationID: op.ID,
			State:       string(op.State),
		}, nil
	})

	type deleteIn struct {
		Project        string `json:"project" jsonschema:"project ID"`
		SandboxID      string `json:"sandbox_id" jsonschema:"sandbox ID"`
		IdempotencyKey string `json:"idempotency_key,omitempty" jsonschema:"optional; reuse to safely retry the same delete"`
	}
	type deleteOut struct {
		SandboxID   string `json:"sandbox_id"`
		OperationID string `json:"operation_id"`
		State       string `json:"state"`
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "delete_sandbox",
		Description: "Delete a sandbox the caller can access. Returns the queued delete operation; track it with get_operation.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, *deleteOut, error) {
		if !p.CanProject(in.Project, false) {
			return nil, nil, fmt.Errorf("project access denied: %s", in.Project)
		}
		sb, err := s.service.GetSandboxForProject(p.ActorID, in.Project, in.SandboxID, s.opRole(p, in.Project))
		if err != nil {
			return nil, nil, toolError(err)
		}
		if !s.connectionAuthorized(p, in.Project, sb.ConnectionID) {
			return nil, nil, fmt.Errorf("connection access revoked")
		}
		if in.IdempotencyKey == "" {
			in.IdempotencyKey = randomKey()
		}
		op, err := s.service.RequestDeleteForProject(ctx, p.ActorID, in.Project, in.SandboxID, in.IdempotencyKey, s.opRole(p, in.Project))
		if err != nil {
			return nil, nil, toolError(err)
		}
		return nil, &deleteOut{
			SandboxID:   in.SandboxID,
			OperationID: op.ID,
			State:       string(op.State),
		}, nil
	})

	// ---------- inventory ----------

	type inventoryIn struct {
		Connection string `json:"connection" jsonschema:"connection ID"`
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_inventory",
		Description: "Provider inventory for a connection the caller may use. Members see only their project's managed sandboxes; operators see everything.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in inventoryIn) (*mcp.CallToolResult, *core.InventorySnapshot, error) {
		if !s.connectionAuthorized(p, "", in.Connection) {
			return nil, nil, fmt.Errorf("connection access denied: %s", in.Connection)
		}
		snap, e := s.service.SyncInventory(ctx, in.Connection)
		if e != nil {
			// A failed refresh preserves the previous snapshot as stale.
			snap = s.service.Inventory(in.Connection)
		}
		if p.Role != "operator" {
			filtered := make([]core.InventoryItem, 0, len(snap.Items))
			for _, item := range snap.Items {
				if !item.Managed || item.SandboxID == "" {
					continue
				}
				info, infoOK := s.connectionInfo(in.Connection)
				for project, role := range p.Projects {
					if !p.canUseProjectConnection(project, in.Connection) && !(s.store != nil && s.store.HasGrant(project, in.Connection)) {
						continue
					}
					if infoOK && len(info.Projects) > 0 && !info.Projects[project] {
						continue
					}
					if _, err := s.service.GetSandboxForProject(p.ActorID, project, item.SandboxID, role == "operator"); err == nil {
						filtered = append(filtered, item)
						break
					}
				}
			}
			snap.Items = filtered
		}
		return nil, &snap, nil
	})

	// ---------- endpoint ----------

	type endpointOut struct {
		Sandbox    core.Sandbox     `json:"sandbox"`
		Connection ConnectionInfo   `json:"connection"`
		Note       string           `json:"note"`
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_sandbox_endpoint",
		Description: "Connection details and provider-native identifiers for a sandbox: where it runs and how to reach it. Per-sandbox URLs are not yet modeled by the control plane; use the native ID with the provider.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in getSandboxIn) (*mcp.CallToolResult, *endpointOut, error) {
		if !p.CanProject(in.Project, false) {
			return nil, nil, fmt.Errorf("project access denied: %s", in.Project)
		}
		sb, err := s.service.GetSandboxForProject(p.ActorID, in.Project, in.SandboxID, s.opRole(p, in.Project))
		if err != nil {
			return nil, nil, toolError(err)
		}
		if !s.connectionAuthorized(p, in.Project, sb.ConnectionID) {
			return nil, nil, fmt.Errorf("connection access revoked")
		}
		c, _ := s.connectionInfo(sb.ConnectionID)
		return nil, &endpointOut{
			Sandbox:    sb,
			Connection: c,
			Note:       "The control plane does not yet expose a per-sandbox URL; the nativeId identifies the sandbox on the provider, and connection.endpoint is the provider API.",
		}, nil
	})

	return server
}
