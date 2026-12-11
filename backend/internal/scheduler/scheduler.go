// Package scheduler computes the crawl schedule and serializes crawl triggers
// with a PostgreSQL advisory lock so only one crawl process runs at a time.
//
// Schedule form: "M H1,H2 * * *" (minute, comma-separated hours, then * * *),
// evaluated in Asia/Ho_Chi_Minh with an optional ±CRAWL_JITTER_MINUTES jitter.
package scheduler

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"time"

	"job-market-listener/backend/internal/store"
)

const (
	defaultLocation = "Asia/Ho_Chi_Minh"
	// DefaultLockKey is the shared PostgreSQL advisory lock key ("JMLL") used by
	// both the scheduled runner and manual crawl triggers.
	DefaultLockKey = int64(0x4A4D4C4C)
)

// ErrLocked is returned when an advisory lock is already held.
var ErrLocked = errors.New("crawl lock already held")

// Schedule describes the recurring crawl window.
type Schedule struct {
	Minute     int
	Hours      []int
	Location   *time.Location
	Jitter     time.Duration
	JitterFunc func(d time.Duration) time.Duration // offset applied to next run; default random [-d,d]
}

func (s *Schedule) jitterOffset(d time.Duration) time.Duration {
	if s.JitterFunc != nil {
		return s.JitterFunc(d)
	}
	if d <= 0 {
		return 0
	}
	max := big.NewInt(2 * int64(d))
	n, err := rand.Int(rand.Reader, max)
	if err != nil {
		return 0
	}
	return time.Duration(n.Int64()) - d
}

func Parse(schedule string, jitterMinutes int) (*Schedule, error) {
	fields := strings.Fields(schedule)
	if len(fields) < 5 {
		return nil, fmt.Errorf("schedule must have 5 cron fields: %q", schedule)
	}
	minute, err := strconv.Atoi(fields[0])
	if err != nil || minute < 0 || minute > 59 {
		return nil, fmt.Errorf("invalid minute field %q", fields[0])
	}
	hours, err := parseIntList(fields[1], 0, 23)
	if err != nil {
		return nil, fmt.Errorf("invalid hour field %q: %w", fields[1], err)
	}
	for i := 2; i <= 4; i++ {
		if fields[i] != "*" {
			return nil, fmt.Errorf("only '*' supported for day/month/weekday, got %q", fields[i])
		}
	}
	loc, err := time.LoadLocation(defaultLocation)
	if err != nil {
		loc = time.FixedZone(defaultLocation, 7*3600)
	}
	return &Schedule{
		Minute:   minute,
		Hours:    hours,
		Location: loc,
		Jitter:   time.Duration(jitterMinutes) * time.Minute,
	}, nil
}

func parseIntList(s string, lo, hi int) ([]int, error) {
	parts := strings.Split(s, ",")
	out := make([]int, 0, len(parts))
	seen := map[int]bool{}
	for _, p := range parts {
		v, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || v < lo || v > hi {
			return nil, fmt.Errorf("invalid value %q", p)
		}
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty list %q", s)
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out, nil
}

// NextSlot returns both the unjittered cron baseSlot at or after now and the
// jittered runAt time (clamped to never be before now). Tracking baseSlot
// prevents negative jitter from double-firing the same slot.
func (s *Schedule) NextSlot(now time.Time) (baseSlot time.Time, runAt time.Time) {
	loc := s.Location
	if loc == nil {
		loc = time.UTC
	}
	local := now.In(loc)
	var best time.Time
	for _, h := range s.Hours {
		cand := time.Date(local.Year(), local.Month(), local.Day(), h, s.Minute, 0, 0, loc)
		if !cand.Before(local) {
			if best.IsZero() || cand.Before(best) {
				best = cand
			}
		}
	}
	if best.IsZero() {
		nextDay := local.AddDate(0, 0, 1)
		best = time.Date(nextDay.Year(), nextDay.Month(), nextDay.Day(), s.Hours[0], s.Minute, 0, 0, loc)
	}
	runAt = best.Add(s.jitterOffset(s.Jitter))
	if runAt.Before(now) {
		runAt = now
	}
	return best, runAt
}

// NextRun returns the next scheduled run time at or after now, including jitter.
// The result is never before now.
func (s *Schedule) NextRun(now time.Time) time.Time {
	_, runAt := s.NextSlot(now)
	return runAt
}

// Scheduler drives scheduled and manual crawl triggers under one concrete DB advisory lock.
type Scheduler struct {
	sched     *Schedule
	store     *store.Store
	lockKey   int64
	onTrigger func(ctx context.Context) error

	nextMu    sync.RWMutex
	nextRunAt *time.Time

	// unexported test seams
	tryLockFn    func(ctx context.Context, key int64) (unlock func(context.Context) error, acquired bool, err error)
	nowFn        func() time.Time
	tickInterval time.Duration
}

// New builds a Scheduler backed by concrete *store.Store advisory locking.
// onTrigger performs the actual crawl when the lock is held.
func New(sched *Schedule, st *store.Store, lockKey int64, onTrigger func(context.Context) error) *Scheduler {
	if sched.Location == nil {
		sched.Location = time.UTC
	}
	if lockKey == 0 {
		lockKey = DefaultLockKey
	}
	return &Scheduler{
		sched:        sched,
		store:        st,
		lockKey:      lockKey,
		onTrigger:    onTrigger,
		nowFn:        time.Now,
		tickInterval: time.Minute,
	}
}

func (s *Scheduler) now() time.Time {
	if s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}

func (s *Scheduler) tryLock(ctx context.Context) (func(context.Context) error, bool, error) {
	if s.tryLockFn != nil {
		return s.tryLockFn(ctx, s.lockKey)
	}
	if s.store == nil {
		return nil, false, errors.New("scheduler: store is required")
	}
	lock, err := s.store.TryAdvisoryLock(ctx, s.lockKey)
	if err != nil {
		return nil, false, err
	}
	if lock == nil {
		return nil, false, nil
	}
	return lock.Unlock, true, nil
}

// TriggerNow runs a manual crawl, sharing the same advisory lock as the scheduler.
func (s *Scheduler) TriggerNow(ctx context.Context) error {
	unlock, ok, err := s.tryLock(ctx)
	if err != nil {
		return fmt.Errorf("try advisory lock: %w", err)
	}
	if !ok {
		return ErrLocked
	}
	defer func() { _ = unlock(context.WithoutCancel(ctx)) }()
	if s.onTrigger != nil {
		if err := s.onTrigger(ctx); err != nil {
			return fmt.Errorf("on trigger: %w", err)
		}
	}
	return nil
}

// NextRunAt returns a copy of the next scheduled crawl timestamp, or nil when stopped.
func (s *Scheduler) NextRunAt() *time.Time {
	if s == nil {
		return nil
	}
	s.nextMu.RLock()
	defer s.nextMu.RUnlock()
	if s.nextRunAt == nil {
		return nil
	}
	cp := *s.nextRunAt
	return &cp
}

func (s *Scheduler) setNextRunAt(t *time.Time) {
	s.nextMu.Lock()
	if t == nil {
		s.nextRunAt = nil
	} else {
		cp := *t
		s.nextRunAt = &cp
	}
	s.nextMu.Unlock()
}

// RunScheduler loops forever, firing onTrigger at each next run time under the
// advisory lock. Advances past baseSlot + 1m after each slot fires so negative
// jitter never causes double-firing. Returns when ctx is cancelled.
func (s *Scheduler) RunScheduler(ctx context.Context) error {
	baseSlot, next := s.sched.NextSlot(s.now())
	s.setNextRunAt(&next)
	defer s.setNextRunAt(nil)

	interval := s.tickInterval
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			now := s.now()
			if now.Before(next) {
				continue
			}
			// Attempt the lock; if another process holds it, skip this slot.
			unlock, ok, err := s.tryLock(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return fmt.Errorf("try advisory lock: %w", err)
			}
			if ok {
				func() {
					defer func() { _ = unlock(context.WithoutCancel(ctx)) }()
					if s.onTrigger != nil {
						_ = s.onTrigger(ctx)
					}
				}()
			}
			// Advance past baseSlot + 1m (or current time if already later) so
			// negative jitter cannot pick the same baseSlot twice.
			after := baseSlot.Add(time.Minute)
			if cur := s.now(); cur.After(after) {
				after = cur
			}
			baseSlot, next = s.sched.NextSlot(after)
			s.setNextRunAt(&next)
		}
	}
}
