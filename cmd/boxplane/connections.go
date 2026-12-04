package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/newnol/boxplane/internal/core"
	"github.com/newnol/boxplane/internal/dockercloud"
	"github.com/newnol/boxplane/internal/httpapi"
	"github.com/newnol/boxplane/internal/providers"
)

type connectionConfig struct {
	ID, Name, Type, URL, TokenEnv, ProjectID, Path string
	Projects                                       []string
	Templates                                      map[string]string
	Resources                                      map[string]dockercloud.Resources
}

type router map[string]core.Provider

func (r router) selectProvider(ctx context.Context) (core.Provider, error) {
	p := r[core.ConnectionID(ctx)]
	if p == nil {
		return nil, fmt.Errorf("unknown provider connection %q", core.ConnectionID(ctx))
	}
	return p, nil
}
func (r router) Capabilities(ctx context.Context) (core.Capabilities, error) {
	p, err := r.selectProvider(ctx)
	if err != nil {
		return core.Capabilities{}, err
	}
	return p.Capabilities(ctx)
}
func (r router) ListInventory(ctx context.Context, cursor string) (core.InventoryPage, error) {
	p, err := r.selectProvider(ctx)
	if err != nil {
		return core.InventoryPage{}, err
	}
	return p.ListInventory(ctx, cursor)
}
func (r router) Create(ctx context.Context, req core.ProviderCreateRequest) (core.ProviderSandbox, error) {
	p, err := r.selectProvider(ctx)
	if err != nil {
		return core.ProviderSandbox{}, err
	}
	return p.Create(ctx, req)
}
func (r router) Lookup(ctx context.Context, operation string) (core.ProviderSandbox, bool, error) {
	p, err := r.selectProvider(ctx)
	if err != nil {
		return core.ProviderSandbox{}, false, err
	}
	return p.Lookup(ctx, operation)
}
func (r router) Delete(ctx context.Context, id string) error {
	p, err := r.selectProvider(ctx)
	if err != nil {
		return err
	}
	return p.Delete(ctx, id)
}
func (r router) Action(ctx context.Context, id string, action core.Action) (core.ProviderSandbox, error) {
	p, err := r.selectProvider(ctx)
	if err != nil {
		return core.ProviderSandbox{}, err
	}
	return p.Action(ctx, id, action)
}

func configuredProviders() (core.Provider, []httpapi.ConnectionInfo, error) {
	raw := os.Getenv("BOXPLANE_CONNECTIONS")
	if raw == "" {
		p, c, err := configuredProvider()
		return router{c.ID: p}, []httpapi.ConnectionInfo{c}, err
	}
	var entries []connectionConfig
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return nil, nil, err
	}
	if len(entries) == 0 {
		return nil, nil, errors.New("configure at least one connection")
	}
	routes := router{}
	var infos []httpapi.ConnectionInfo
	fixturePaths := map[string]bool{}
	for _, c := range entries {
		if c.ID == "" || routes[c.ID] != nil || len(c.Projects) == 0 {
			return nil, nil, errors.New("each connection requires a unique ID and allowed projects")
		}
		var p core.Provider
		var err error
		caps := []string{"create", "lookup", "delete", "start", "stop"}
		switch c.Type {
		case "fixture":
			if c.Path == "" || fixturePaths[c.Path] {
				return nil, nil, errors.New("each fixture needs a distinct path")
			}
			fixturePaths[c.Path] = true
			p, err = providers.NewFileFixture(c.Path)
			caps = append(caps, "resume")
		case "differently":
			p, err = providers.NewDifferently(providers.DifferentlyConfig{BaseURL: c.URL, Token: os.Getenv(c.TokenEnv), ProjectID: c.ProjectID})
			caps = append(caps, "resume")
		case "dockercloud":
			p, err = dockercloud.New(dockercloud.Config{BaseURL: c.URL, AccessToken: os.Getenv(c.TokenEnv), TemplateImages: c.Templates, TemplateResources: c.Resources})
		default:
			return nil, nil, fmt.Errorf("unsupported provider type for %s", c.ID)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("connection %s: %w", c.ID, err)
		}
		routes[c.ID] = p
		if c.Name == "" {
			c.Name = c.ID
		}
		info := httpapi.ConnectionInfo{ID: c.ID, Name: c.Name, Type: c.Type, Capabilities: caps, Status: "configured", Projects: map[string]bool{}}
		for _, id := range c.Projects {
			info.Projects[id] = true
		}
		infos = append(infos, info)
	}
	return routes, infos, nil
}
