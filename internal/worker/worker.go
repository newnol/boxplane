// Package worker resumes durable operations in a single control-plane process.
package worker

import (
	"context"
	"log"
	"time"

	"github.com/newnol/boxplane/internal/core"
)

type Service interface {
	PendingOperations() []core.Operation
	Dispatch(context.Context, string) (core.Operation, error)
	DispatchAction(context.Context, string) (core.Operation, error)
	Reconcile(context.Context, string) (core.Operation, error)
}

// Run scans at startup and periodically thereafter. A failed observation backs
// off per operation, so an offline provider does not trigger a tight retry loop.
func Run(ctx context.Context, service Service, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	type retry struct {
		next  time.Time
		delay time.Duration
	}
	retries := map[string]retry{}
	for {
		pending := service.PendingOperations()
		live := make(map[string]bool, len(pending))
		for _, op := range pending {
			if ctx.Err() != nil {
				return
			}
			live[op.ID] = true
			prior := retries[op.ID]
			if time.Now().Before(prior.next) {
				continue
			}
			call, cancel := context.WithTimeout(ctx, 25*time.Second)
			var result core.Operation
			var err error
			switch {
			case op.State != core.OperationQueued:
				result, err = service.Reconcile(call, op.ID)
			case op.Action == "create":
				result, err = service.Dispatch(call, op.ID)
			default:
				result, err = service.DispatchAction(call, op.ID)
			}
			cancel()
			if err != nil || result.State == core.OperationReconciling {
				if err != nil {
					log.Printf("could not advance operation %s", op.ID)
				}
				delay := max(interval, 2*prior.delay)
				delay = min(delay, 2*time.Minute)
				retries[op.ID] = retry{time.Now().Add(delay), delay}
			} else {
				delete(retries, op.ID)
			}
		}
		for id := range retries {
			if !live[id] {
				delete(retries, id)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
