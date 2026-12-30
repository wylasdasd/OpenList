package sub

import (
	"context"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
)

var (
	schedulerMu     sync.Mutex
	schedulerCancel context.CancelFunc
)

// StartScheduler starts a lightweight periodic loop checking enabled rules
// whose CheckIntervalMin > 0.
func StartScheduler() {
	schedulerMu.Lock()
	defer schedulerMu.Unlock()
	if schedulerCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	schedulerCancel = cancel

	go func() {
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runDueChecks(ctx)
			}
		}
	}()
	log.Info("sub scheduler started")
}

// StopScheduler stops the background upstream check loop.
func StopScheduler() {
	schedulerMu.Lock()
	defer schedulerMu.Unlock()
	if schedulerCancel != nil {
		schedulerCancel()
		schedulerCancel = nil
	}
}

func runDueChecks(parent context.Context) {
	svc := Default()
	rules, err := svc.store.ListEnabledSubRules()
	if err != nil {
		log.Warnf("sub scheduler: list enabled rules failed: %v", err)
		return
	}
	now := time.Now()
	for _, r := range rules {
		if parent.Err() != nil {
			return
		}
		if r.CheckIntervalMin <= 0 {
			continue
		}
		interval := time.Duration(r.CheckIntervalMin) * time.Minute
		if r.LastCheckAt != nil && now.Sub(*r.LastCheckAt) < interval {
			continue
		}
		checkCtx, cancel := context.WithTimeout(parent, 60*time.Second)
		res, err := svc.CheckUpstream(checkCtx, r.ID, false)
		cancel()
		if err != nil {
			log.Warnf("sub scheduler: check rule [%s] failed: %v", r.Slug, err)
			continue
		}
		if res.Changed {
			log.Infof("sub scheduler: upstream changed for rule [%s]", r.Slug)
		}
	}
}
