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
	"time"
)

const (
	defaultLocation = "Asia/Ho_Chi_Minh"
	defaultLockKey  = int64(0x4A4D4C4C) // "JMLL"
)

// ErrLocked is returned when an advisory lock is already held.
var ErrLocked = errors.New("crawl lock already held")

// Locker serializes crawl triggers across processes/manual triggers.
type Locker interface {
	TryAdvisoryLock(ctx context.Context, key int64) (bool, error)
	AdvisoryUnlock(ctx context.Context, key int64) error
}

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

// NextRun returns the next scheduled run time at or after now, including jitter.
// The result is never before now.
func (s *Schedule) NextRun(now time.Time) time.Time {
	local := now.In(s.Location)
	var best time.Time
	for _, h := range s.Hours {
		cand := time.Date(local.Year(), local.Month(), local.Day(), h, s.Minute, 0, 0, s.Location)
		if !cand.Before(local) {
			if best.IsZero() || cand.Before(best) {
				best = cand
			}
		}
	}
	if best.IsZero() {
		nextDay := local.AddDate(0, 0, 1)
		best = time.Date(nextDay.Year(), nextDay.Month(), nextDay.Day(), s.Hours[0], s.Minute, 0, 0, s.Location)
	}
	result := best.Add(s.jitterOffset(s.Jitter))
	if result.Before(now) {
		result = now
	}
	return result
}

// Scheduler drives scheduled and manual crawl triggers under one advisory lock.
type Scheduler struct {
	sched     *Schedule
	lock      Locker
	lockKey   int64
	onTrigger func(ctx context.Context) error
}

// New builds a Scheduler. onTrigger performs the actual crawl when the lock is held.
func New(sched *Schedule, lock Locker, lockKey int64, onTrigger func(context.Context) error) *Scheduler {
	if sched.Location == nil {
		sched.Location = time.UTC
	}
	if lockKey == 0 {
		lockKey = defaultLockKey
	}
	return &Scheduler{sched: sched, lock: lock, lockKey: lockKey, onTrigger: onTrigger}
}

// TriggerNow runs a manual crawl, sharing the same advisory lock as the scheduler.
func (s *Scheduler) TriggerNow(ctx context.Context) error {
	ok, err := s.lock.TryAdvisoryLock(ctx, s.lockKey)
	if err != nil {
		return fmt.Errorf("try advisory lock: %w", err)
	}
	if !ok {
		return ErrLocked
	}
	defer func() { _ = s.lock.AdvisoryUnlock(ctx, s.lockKey) }()
	if s.onTrigger != nil {
		if err := s.onTrigger(ctx); err != nil {
			return fmt.Errorf("on trigger: %w", err)
		}
	}
	return nil
}

// RunScheduler loops forever, firing onTrigger at each next run time under the
// advisory lock. Returns when ctx is cancelled.
func (s *Scheduler) RunScheduler(ctx context.Context) error {
	next := s.sched.NextRun(time.Now())
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if time.Now().Before(next) {
				continue
			}
			// Attempt the lock; if another process holds it, skip this tick.
			ok, err := s.lock.TryAdvisoryLock(ctx, s.lockKey)
			if err != nil {
				return fmt.Errorf("try advisory lock: %w", err)
			}
			if ok {
				func() {
					defer func() { _ = s.lock.AdvisoryUnlock(ctx, s.lockKey) }()
					if s.onTrigger != nil {
						_ = s.onTrigger(ctx)
					}
				}()
			}
			next = s.sched.NextRun(time.Now())
		}
	}
}
