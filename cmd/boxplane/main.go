package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/newnol/boxplane/internal/core"
	"github.com/newnol/boxplane/internal/httpapi"
	"github.com/newnol/boxplane/internal/users"
	"github.com/newnol/boxplane/internal/worker"
)

func main() {
	tokenStore, err := httpapi.ParseTokenStore(os.Getenv("BOXPLANE_TOKENS"))
	if err != nil {
		log.Fatalf("authentication configuration: %v", err)
	}
	state := os.Getenv("BOXPLANE_STATE_PATH")
	if state == "" {
		state = "./boxplane-state.json"
	}
	userStore, err := users.Open(usersStorePath(state))
	if err != nil {
		log.Fatalf("user store: %v", err)
	}
	if err := bootstrapAdmin(userStore); err != nil {
		log.Fatalf("bootstrap admin: %v", err)
	}
	providers, err := configuredStore(state)
	if err != nil {
		log.Fatalf("provider configuration: %v", err)
	}
	var quotas map[string]core.Quota
	if raw := os.Getenv("BOXPLANE_QUOTAS"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &quotas); err != nil {
			log.Fatalf("quota configuration: %v", err)
		}
	}
	service, err := core.NewService(core.Config{StorePath: state, Quotas: quotas}, providers)
	if err != nil {
		log.Fatalf("initialize service: %v", err)
	}
	api := httpapi.New(service, tokenStore, http.Dir("web"))
	api.SetConnectionStore(providers)
	api.SetUserStore(userStore)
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
