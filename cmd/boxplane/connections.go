package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/newnol/boxplane/internal/connections"
	"github.com/newnol/boxplane/internal/core"
	"github.com/newnol/boxplane/internal/dockercloud"
	"github.com/newnol/boxplane/internal/providers"
	"github.com/newnol/boxplane/internal/users"
)

type connectionConfig struct {
	ID, Name, Type, URL, TokenEnv, ProjectID, Path string
	Projects                                       []string
	Templates                                      map[string]string
	Resources                                      map[string]dockercloud.Resources
}

// connectionFactory builds a provider for one connection record. A non-empty
// token (used transiently by connection tests) overrides the TokenEnv lookup.
func connectionFactory(rec connections.Record, token string, getenv func(string) string) (core.Provider, []string, error) {
	resolveToken := func() (string, error) {
		if token != "" {
			return token, nil
		}
		if rec.TokenEnv == "" {
			return "", errors.New("tokenEnv is required for this connection type")
		}
		v := strings.TrimSpace(getenv(rec.TokenEnv))
		if v == "" {
			return "", fmt.Errorf("token environment variable %s is not set", rec.TokenEnv)
		}
		return v, nil
	}
	switch rec.Type {
	case "fixture":
		if rec.Path == "" {
			return nil, nil, errors.New("fixture connection requires a path")
		}
		p, err := providers.NewFileFixture(rec.Path)
		return p, []string{"create", "lookup", "delete", "start", "stop", "resume"}, err
	case "differently":
		token, err := resolveToken()
		if err != nil {
			return nil, nil, err
		}
		p, err := providers.NewDifferently(providers.DifferentlyConfig{BaseURL: rec.URL, Token: token, ProjectID: rec.ProviderProjectID})
		return p, []string{"create", "lookup", "delete", "start", "stop", "resume"}, err
	case "dockercloud":
		token, err := resolveToken()
		if err != nil {
			return nil, nil, err
		}
		p, err := dockercloud.New(dockercloud.Config{BaseURL: rec.URL, AccessToken: token, TemplateImages: rec.Templates, TemplateResources: rec.Resources})
		return p, []string{"create", "lookup", "delete", "start", "stop"}, err
	default:
		return nil, nil, fmt.Errorf("unsupported provider type %q", rec.Type)
	}
}

// connectionsStorePath defaults to a file next to the control plane state so
// runtime connections survive restarts together with queued work.
func connectionsStorePath(statePath string) string {
	if v := os.Getenv("BOXPLANE_CONNECTIONS_STATE_PATH"); v != "" {
		return v
	}
	return filepath.Join(filepath.Dir(statePath), "connections.json")
}

// usersStorePath defaults next to the control plane state so runtime users
// survive restarts together with queued work.
func usersStorePath(statePath string) string {
	if v := os.Getenv("BOXPLANE_USERS_STATE_PATH"); v != "" {
		return v
	}
	return filepath.Join(filepath.Dir(statePath), "users.json")
}

// bootstrapAdmin seeds the first operator on a fresh install. When
// BOXPLANE_BOOTSTRAP_TOKEN is set and the registry holds no users yet, the
// named actor (BOXPLANE_BOOTSTRAP_ACTOR_ID, default "admin") is created as an
// operator whose bearer credential is that token. It is a no-op once any user
// exists, so it can run on every start; unset the variable afterwards.
func bootstrapAdmin(store *users.Store) error {
	token := strings.TrimSpace(os.Getenv("BOXPLANE_BOOTSTRAP_TOKEN"))
	if token == "" {
		return nil
	}
	actor := strings.TrimSpace(os.Getenv("BOXPLANE_BOOTSTRAP_ACTOR_ID"))
	if actor == "" {
		actor = "admin"
	}
	rec, created, err := store.Bootstrap(actor, token)
	if err != nil {
		return err
	}
	if created {
		log.Printf("bootstrapped first operator %s from BOXPLANE_BOOTSTRAP_TOKEN; unset the variable now", rec.ActorID)
	}
	return nil
}

// configuredStore loads the runtime connection store and registers the
// connections declared by server configuration as env-managed records.
func configuredStore(statePath string) (*connections.Store, error) {
	store, err := connections.Open(connectionsStorePath(statePath), os.Getenv, connectionFactory)
	if err != nil {
		return nil, err
	}
	if raw := os.Getenv("BOXPLANE_CONNECTIONS"); raw != "" {
		var entries []connectionConfig
		if err := jsonUnmarshal(raw, &entries); err != nil {
			return nil, err
		}
		if len(entries) == 0 {
			return nil, errors.New("configure at least one connection")
		}
		seen := map[string]bool{}
		fixturePaths := map[string]bool{}
		for _, c := range entries {
			if c.ID == "" || seen[c.ID] || len(c.Projects) == 0 {
				return nil, errors.New("each connection requires a unique ID and allowed projects")
			}
			seen[c.ID] = true
			if c.Type == "fixture" {
				if c.Path == "" || fixturePaths[c.Path] {
					return nil, errors.New("each fixture needs a distinct path")
				}
				fixturePaths[c.Path] = true
			}
			if err := store.RegisterEnv(connections.Record{
				ID: c.ID, Name: c.Name, Type: c.Type, URL: c.URL, TokenEnv: c.TokenEnv,
				Path: c.Path, ProviderProjectID: c.ProjectID, Projects: c.Projects,
				Templates: c.Templates, Resources: c.Resources,
			}); err != nil {
				return nil, fmt.Errorf("connection %s: %w", c.ID, err)
			}
		}
		return store, nil
	}
	rec, err := singleProviderRecord()
	if err != nil {
		return nil, err
	}
	if err := store.RegisterEnv(rec); err != nil {
		return nil, err
	}
	return store, nil
}

func singleProviderRecord() (connections.Record, error) {
	switch strings.ToLower(os.Getenv("BOXPLANE_PROVIDER")) {
	case "fixture":
		path := os.Getenv("BOXPLANE_FIXTURE_PATH")
		if path == "" {
			path = "./boxplane-fixture.json"
		}
		return connections.Record{ID: envDefault("BOXPLANE_CONNECTION_ID", "fixture"), Name: "Local fixture", Type: "fixture", Path: path}, nil
	case "differently":
		return connections.Record{ID: envDefault("BOXPLANE_CONNECTION_ID", "differently"), Name: "Differently", Type: "differently", URL: os.Getenv("DIFFERENTLY_URL"), TokenEnv: "DIFFERENTLY_TOKEN", ProviderProjectID: os.Getenv("DIFFERENTLY_PROJECT_ID")}, nil
	case "dockercloud":
		return connections.Record{
			ID: envDefault("BOXPLANE_CONNECTION_ID", "docker-cloud"), Name: "Docker Cloud", Type: "dockercloud",
			URL: envDefault("DOCKER_CLOUD_API_URL", dockercloud.DefaultBaseURL), TokenEnv: "DOCKER_SANDBOXES_ACCESS_TOKEN",
			Templates: envJSONMap("BOXPLANE_DOCKER_TEMPLATE_IMAGES"), Resources: envResources("BOXPLANE_DOCKER_TEMPLATE_RESOURCES"),
		}, nil
	default:
		return connections.Record{}, &configError{"BOXPLANE_PROVIDER must be explicitly set to fixture, differently, or dockercloud"}
	}
}

func envDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envJSONMap(key string) map[string]string {
	var m map[string]string
	if raw := os.Getenv(key); raw != "" {
		if err := jsonUnmarshal(raw, &m); err != nil {
			return nil
		}
	}
	return m
}

func envResources(key string) map[string]dockercloud.Resources {
	var m map[string]dockercloud.Resources
	if raw := os.Getenv(key); raw != "" {
		if err := jsonUnmarshal(raw, &m); err != nil {
			return nil
		}
	}
	return m
}

func jsonUnmarshal(raw string, v any) error {
	return json.Unmarshal([]byte(raw), v)
}

type configError struct{ message string }

func (e *configError) Error() string { return e.message }
