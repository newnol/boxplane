package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/newnol/boxplane/internal/core"
	"github.com/newnol/boxplane/internal/dockercloud"
	"github.com/newnol/boxplane/internal/httpapi"
	"github.com/newnol/boxplane/internal/providers"
	"github.com/newnol/boxplane/internal/worker"
)

func main() {
	store, err := httpapi.ParseTokenStore(os.Getenv("BOXPLANE_TOKENS"))
	if err != nil {
		log.Fatalf("authentication configuration: %v", err)
	}
	provider, connections, err := configuredProviders()
	if err != nil {
		log.Fatalf("provider configuration: %v", err)
	}
	var quotas map[string]core.Quota
	if raw := os.Getenv("BOXPLANE_QUOTAS"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &quotas); err != nil {
			log.Fatalf("quota configuration: %v", err)
		}
	}
	state := os.Getenv("BOXPLANE_STATE_PATH")
	if state == "" {
		state = "./boxplane-state.json"
	}
	service, err := core.NewService(core.Config{StorePath: state, Quotas: quotas}, provider)
	if err != nil {
		log.Fatalf("initialize service: %v", err)
	}
	api := httpapi.New(service, store, http.Dir("web"))
	api.SetConnections(connections)
	addr := os.Getenv("BOXPLANE_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	log.Printf("Boxplane listening on %s", addr)
	server := &http.Server{Addr: addr, Handler: api.Handler(), ReadHeaderTimeout: 5 * time.Second}
	workerCtx, stopWorker := context.WithCancel(context.Background())
	defer stopWorker()
	go worker.Run(workerCtx, service, time.Second)
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.ListenAndServe() }()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	select {
	case sig := <-signals:
		log.Printf("received %s; shutting down", sig)
		stopWorker()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			log.Printf("shutdown: %v", err)
		}
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}
}

func configuredProvider() (core.Provider, httpapi.ConnectionInfo, error) {
	switch strings.ToLower(os.Getenv("BOXPLANE_PROVIDER")) {
	case "fixture":
		path := os.Getenv("BOXPLANE_FIXTURE_PATH")
		if path == "" {
			path = "./boxplane-fixture.json"
		}
		p, err := providers.NewFileFixture(path)
		return p, connectionInfo(envDefault("BOXPLANE_CONNECTION_ID", "fixture"), "fixture", "Local fixture", "file-backed fixture", []string{"create", "lookup", "delete", "start", "stop", "resume"}), err
	case "differently":
		p, err := providers.NewDifferently(providers.DifferentlyConfig{BaseURL: os.Getenv("DIFFERENTLY_URL"), Token: os.Getenv("DIFFERENTLY_TOKEN"), ProjectID: os.Getenv("DIFFERENTLY_PROJECT_ID")})
		return p, connectionInfo(envDefault("BOXPLANE_CONNECTION_ID", "differently"), "differently", "Differently", os.Getenv("DIFFERENTLY_URL"), []string{"create", "lookup", "delete", "start", "stop", "resume"}), err
	case "dockercloud":
		var images map[string]string
		if raw := os.Getenv("BOXPLANE_DOCKER_TEMPLATE_IMAGES"); raw != "" {
			if err := json.Unmarshal([]byte(raw), &images); err != nil {
				return nil, httpapi.ConnectionInfo{}, err
			}
		}
		var resources map[string]dockercloud.Resources
		if raw := os.Getenv("BOXPLANE_DOCKER_TEMPLATE_RESOURCES"); raw != "" {
			if err := json.Unmarshal([]byte(raw), &resources); err != nil {
				return nil, httpapi.ConnectionInfo{}, err
			}
		}
		p, err := dockercloud.New(dockercloud.Config{BaseURL: os.Getenv("DOCKER_CLOUD_API_URL"), AccessToken: os.Getenv("DOCKER_SANDBOXES_ACCESS_TOKEN"), TemplateImages: images, TemplateResources: resources})
		return p, connectionInfo(envDefault("BOXPLANE_CONNECTION_ID", "docker-cloud"), "docker-cloud", "Docker Cloud", envDefault("DOCKER_CLOUD_API_URL", dockercloud.DefaultBaseURL), []string{"create", "lookup", "delete", "start", "stop"}), err
	default:
		return nil, httpapi.ConnectionInfo{}, &configError{"BOXPLANE_PROVIDER must be explicitly set to fixture, differently, or dockercloud"}
	}
}

func connectionInfo(id, typ, name, endpoint string, caps []string) httpapi.ConnectionInfo {
	return httpapi.ConnectionInfo{ID: id, Type: typ, Name: name, Endpoint: endpoint, Status: "configured", Capabilities: caps}
}
func envDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

type configError struct{ message string }

func (e *configError) Error() string { return e.message }
