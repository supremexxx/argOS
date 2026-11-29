// Package worker runs one durable job at a time for a specific project and type.
package worker

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/supremexxx/argOS/core/internal/jobs"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type Store interface {
	Claim(context.Context, platform.Project, string, string, time.Duration) (jobs.Lease, error)
	Renew(context.Context, jobs.Lease, time.Duration) (jobs.Lease, error)
	Complete(context.Context, jobs.Lease, func(context.Context, *sql.Tx) error) error
	FailWithRetry(context.Context, jobs.Lease, bool, jobs.RetryPolicy, time.Duration, func(int64) (int64, error)) error
	RecoverExpiredWithRetry(context.Context, platform.Project, string, jobs.RetryPolicy, int, func(int64) (int64, error)) (int64, error)
	ReleaseDue(context.Context, platform.Project) (int64, error)
	StopCancelled(context.Context, jobs.Lease) error
}

// Handler performs cancellable work and returns its database effect. The effect
// runs inside the fenced completion transaction. External effects require a
// stable idempotency key and must tolerate repeated execution.
type Handler func(context.Context, jobs.Lease) (effect func(context.Context, *sql.Tx) error, permanent bool, err error)

type Worker struct {
	Store                                      Store
	Project                                    platform.Project
	Kind, Owner                                string
	LeaseDuration, RenewInterval, PollInterval time.Duration
	Policy                                     jobs.RetryPolicy
	RecoveryLimit                              int
	Random                                     func(int64) (int64, error)
	Handle                                     Handler
}

// Validate checks all required worker settings without starting work.
func (w Worker) Validate() error {
	if w.Store == nil || w.Project == "" || w.Kind == "" || w.Owner == "" || w.Handle == nil || w.Random == nil || w.LeaseDuration < time.Microsecond || w.LeaseDuration > 24*time.Hour || w.RenewInterval <= 0 || w.RenewInterval >= w.LeaseDuration || w.PollInterval <= 0 || w.RecoveryLimit < 1 || w.RecoveryLimit > 1000 {
		return platform.Validation
	}
	_, err := w.Policy.Delay(1, func(int64) (int64, error) { return 0, nil })
	return err
}

// Run stops taking work on cancellation. Handlers must respond to cancellation.
// Unfinished work remains leased until recovery after expiry.
func (w Worker) Run(ctx context.Context) error {
	if err := w.Validate(); err != nil {
		return err
	}
	for {
		if ctx.Err() != nil {
			return nil
		}
		worked, err := w.runOnce(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		if worked {
			continue
		}
		timer := time.NewTimer(w.PollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}

// RunOnce recovers expired work, releases retries and processes at most one job.
func (w Worker) RunOnce(ctx context.Context) (bool, error) {
	if err := w.Validate(); err != nil {
		return false, err
	}
	return w.runOnce(ctx)
}

func (w Worker) runOnce(ctx context.Context) (bool, error) {
	if w.Kind == "process_event" {
		if reconciler, ok := w.Store.(interface {
			ReconcileSpanParents(context.Context, platform.Project, int) (int64, error)
		}); ok {
			if _, err := reconciler.ReconcileSpanParents(ctx, w.Project, w.RecoveryLimit); err != nil {
				return false, err
			}
		}
		if reconciler, ok := w.Store.(interface {
			ReconcileLogTraces(context.Context, platform.Project, int) (int64, error)
		}); ok {
			if _, err := reconciler.ReconcileLogTraces(ctx, w.Project, w.RecoveryLimit); err != nil {
				return false, err
			}
		}
	}
	if _, err := w.Store.RecoverExpiredWithRetry(ctx, w.Project, w.Kind, w.Policy, w.RecoveryLimit, w.Random); err != nil {
		return false, err
	}
	if _, err := w.Store.ReleaseDue(ctx, w.Project); err != nil {
		return false, err
	}
	lease, err := w.Store.Claim(ctx, w.Project, w.Kind, w.Owner, w.LeaseDuration)
	if errors.Is(err, platform.NotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		effect    func(context.Context, *sql.Tx) error
		permanent bool
		err       error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		defer func() {
			if recover() != nil {
				r.err = platform.Internal
			}
			done <- r
		}()
		r.effect, r.permanent, r.err = w.Handle(workCtx, lease)
	}()
	ticker := time.NewTicker(w.RenewInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			cancel()
			<-done
			return true, ctx.Err()
		case <-ticker.C:
			_, err = w.Store.Renew(ctx, lease, w.LeaseDuration)
			if err != nil {
				cancel()
				<-done
				if errors.Is(err, platform.Conflict) {
					stopErr := w.Store.StopCancelled(ctx, lease)
					if stopErr == nil {
						return true, nil
					}
					if !errors.Is(stopErr, platform.Conflict) {
						return true, stopErr
					}
				}
				return true, err
			}
		case r := <-done:
			if ctx.Err() != nil {
				return true, ctx.Err()
			}
			if r.err == nil && r.effect == nil {
				r.err = platform.Internal
			}
			if r.err == nil {
				err = w.Store.Complete(ctx, lease, r.effect)
				if err == nil {
					return true, nil
				}
				if errors.Is(err, platform.Conflict) {
					stopErr := w.Store.StopCancelled(ctx, lease)
					if stopErr == nil {
						return true, nil
					}
					return true, err
				}
				r.err = err
			}
			if ctx.Err() != nil {
				return true, ctx.Err()
			}
			code := platform.Public(r.err)
			permanent := r.permanent || code == platform.Validation
			if store, ok := w.Store.(interface {
				FailWithReason(context.Context, jobs.Lease, bool, jobs.RetryPolicy, time.Duration, func(int64) (int64, error), platform.Code) error
			}); ok {
				err = store.FailWithReason(ctx, lease, permanent, w.Policy, 0, w.Random, code)
			} else {
				err = w.Store.FailWithRetry(ctx, lease, permanent, w.Policy, 0, w.Random)
			}
			if errors.Is(err, platform.Conflict) {
				stopErr := w.Store.StopCancelled(ctx, lease)
				if stopErr == nil {
					return true, nil
				}
			}
			return true, err
		}
	}
}
