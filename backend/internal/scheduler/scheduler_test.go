package scheduler

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name       string
		schedule   string
		jitterMin  int
		wantMinute int
		wantHours  []int
		wantJitter time.Duration
		wantErr    string
	}{
		{
			name:       "valid",
			schedule:   "0 7,19 * * *",
			jitterMin:  20,
			wantMinute: 0,
			wantHours:  []int{7, 19},
			wantJitter: 20 * time.Minute,
		},
		{
			name:     "too few fields",
			schedule: "0 7",
			wantErr:  "schedule must have 5 cron fields",
		},
		{
			name:     "bad minute",
			schedule: "60 7 * * *",
			wantErr:  "invalid minute field",
		},
		{
			name:     "bad hour",
			schedule: "0 25 * * *",
			wantErr:  "invalid value",
		},
		{
			name:     "non-star dom",
			schedule: "0 7 1 * *",
			wantErr:  "only '*' supported",
		},
		{
			name:       "single hour",
			schedule:   "30 8 * * *",
			jitterMin:  0,
			wantMinute: 30,
			wantHours:  []int{8},
			wantJitter: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Parse(tc.schedule, tc.jitterMin)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("err = %v, want substring %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if s.Minute != tc.wantMinute {
				t.Errorf("Minute = %d, want %d", s.Minute, tc.wantMinute)
			}
			if !equalInts(s.Hours, tc.wantHours) {
				t.Errorf("Hours = %v, want %v", s.Hours, tc.wantHours)
			}
			if s.Jitter != tc.wantJitter {
				t.Errorf("Jitter = %v, want %v", s.Jitter, tc.wantJitter)
			}
		})
	}
}

func TestNextRun(t *testing.T) {
	loc := time.FixedZone("Asia/Ho_Chi_Minh", 7*3600)
	s := &Schedule{Minute: 0, Hours: []int{7, 19}, Location: loc, Jitter: 20 * time.Minute}
	s.JitterFunc = func(d time.Duration) time.Duration { return 0 } // deterministic

	cases := []struct {
		name string
		now  time.Time
		want time.Time
	}{
		{
			name: "before first hour",
			now:  time.Date(2026, 12, 4, 6, 0, 0, 0, loc),
			want: time.Date(2026, 12, 4, 7, 0, 0, 0, loc),
		},
		{
			name: "between hours",
			now:  time.Date(2026, 12, 4, 10, 0, 0, 0, loc),
			want: time.Date(2026, 12, 4, 19, 0, 0, 0, loc),
		},
		{
			name: "after last hour -> next day",
			now:  time.Date(2026, 12, 4, 20, 0, 0, 0, loc),
			want: time.Date(2026, 12, 5, 7, 0, 0, 0, loc),
		},
		{
			name: "exactly on hour",
			now:  time.Date(2026, 12, 4, 7, 0, 0, 0, loc),
			want: time.Date(2026, 12, 4, 7, 0, 0, 0, loc),
		},
		{
			name: "just after first hour -> second hour",
			now:  time.Date(2026, 12, 4, 7, 1, 0, 0, loc),
			want: time.Date(2026, 12, 4, 19, 0, 0, 0, loc),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := s.NextRun(tc.now)
			if !got.Equal(tc.want) {
				t.Errorf("NextRun(%v) = %v, want %v", tc.now, got, tc.want)
			}
			if got.Before(tc.now) {
				t.Errorf("NextRun(%v) = %v is before now", tc.now, got)
			}
		})
	}
}

func TestNextRunNeverBeforeNow(t *testing.T) {
	loc := time.FixedZone("Asia/Ho_Chi_Minh", 7*3600)
	s := &Schedule{Minute: 0, Hours: []int{7}, Location: loc, Jitter: 120 * time.Minute}
	s.JitterFunc = func(d time.Duration) time.Duration { return -time.Hour }
	now := time.Date(2026, 12, 4, 7, 0, 0, 0, loc)
	got := s.NextRun(now)
	if got.Before(now) {
		t.Errorf("NextRun = %v before now %v", got, now)
	}
}

func TestRunSchedulerNegativeJitterNoDoubleFire(t *testing.T) {
	loc := time.FixedZone("Asia/Ho_Chi_Minh", 7*3600)
	sched := &Schedule{
		Minute:     0,
		Hours:      []int{7, 19},
		Location:   loc,
		Jitter:     20 * time.Minute,
		JitterFunc: func(d time.Duration) time.Duration { return -15 * time.Minute },
	}

	var mu sync.Mutex
	// Start at 06:40; first slot is 07:00 -> jittered runAt = 06:45.
	// Advance clock by 2 minutes per check across 06:44..07:04: must fire ONCE for 07:00 slot, not twice!
	curTime := time.Date(2026, 12, 4, 6, 40, 0, 0, loc)
	ticks := 0
	var firedAt []time.Time

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sc := New(sched, nil, DefaultLockKey, func(ctx context.Context) error {
		mu.Lock()
		firedAt = append(firedAt, curTime)
		mu.Unlock()
		return nil
	})
	sc.tickInterval = 2 * time.Millisecond
	sc.tryLockFn = func(ctx context.Context, key int64) (func(context.Context) error, bool, error) {
		return func(context.Context) error { return nil }, true, nil
	}
	sc.nowFn = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		ticks++
		// First call is initial NextSlot(06:40). Subsequent calls advance through 06:45..07:10.
		if ticks > 1 {
			curTime = curTime.Add(3 * time.Minute)
			if curTime.After(time.Date(2026, 12, 4, 7, 15, 0, 0, loc)) {
				cancel()
			}
		}
		return curTime
	}

	err := sc.RunScheduler(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RunScheduler err = %v, want context.Canceled", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(firedAt) != 1 {
		t.Fatalf("fired %d times (%v), want exactly 1 (no negative-jitter double fire)", len(firedAt), firedAt)
	}
}

type fakeLockState struct {
	mu   sync.Mutex
	held bool
	err  error
}

func (f *fakeLockState) tryLock(ctx context.Context, key int64) (func(context.Context) error, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, false, f.err
	}
	if f.held {
		return nil, false, nil
	}
	f.held = true
	return func(context.Context) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.held = false
		return nil
	}, true, nil
}

func (f *fakeLockState) isHeld() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.held
}

func TestTriggerNowAcquiresAndReleasesLock(t *testing.T) {
	loc := time.FixedZone("Asia/Ho_Chi_Minh", 7*3600)
	sched := &Schedule{Minute: 0, Hours: []int{7}, Location: loc}
	lock := &fakeLockState{}
	var triggered int
	var mu sync.Mutex
	onTrigger := func(ctx context.Context) error {
		mu.Lock()
		triggered++
		mu.Unlock()
		if !lock.isHeld() {
			t.Error("lock not held during onTrigger")
		}
		return nil
	}
	sc := New(sched, nil, DefaultLockKey, onTrigger)
	sc.tryLockFn = lock.tryLock

	if err := sc.TriggerNow(context.Background()); err != nil {
		t.Fatalf("TriggerNow: %v", err)
	}
	if triggered != 1 {
		t.Errorf("triggered = %d, want 1", triggered)
	}
	if lock.isHeld() {
		t.Error("lock should be released after TriggerNow")
	}
}

func TestTriggerNowSerializes(t *testing.T) {
	loc := time.FixedZone("Asia/Ho_Chi_Minh", 7*3600)
	sched := &Schedule{Minute: 0, Hours: []int{7}, Location: loc}
	lock := &fakeLockState{}
	sc := New(sched, nil, DefaultLockKey, func(context.Context) error { return nil })
	sc.tryLockFn = lock.tryLock

	unlock, ok, err := lock.tryLock(context.Background(), DefaultLockKey)
	if err != nil || !ok {
		t.Fatalf("direct lock: ok=%v err=%v", ok, err)
	}
	if err := sc.TriggerNow(context.Background()); !errors.Is(err, ErrLocked) {
		t.Errorf("expected ErrLocked, got %v", err)
	}

	if err := unlock(context.Background()); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	if err := sc.TriggerNow(context.Background()); err != nil {
		t.Fatalf("TriggerNow after unlock: %v", err)
	}
}

func TestSchedulerNextRunAt(t *testing.T) {
	loc := time.FixedZone("Asia/Ho_Chi_Minh", 7*3600)
	sched := &Schedule{
		Minute:     0,
		Hours:      []int{7, 19},
		Location:   loc,
		JitterFunc: func(d time.Duration) time.Duration { return 0 },
	}
	sc := New(sched, nil, DefaultLockKey, func(ctx context.Context) error { return nil })
	sc.tickInterval = 2 * time.Millisecond
	sc.nowFn = func() time.Time {
		return time.Date(2026, 12, 4, 6, 0, 0, 0, loc)
	}

	if got := sc.NextRunAt(); got != nil {
		t.Fatalf("expected nil NextRunAt before RunScheduler, got %v", got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- sc.RunScheduler(ctx)
	}()

	var next *time.Time
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		next = sc.NextRunAt()
		if next != nil {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	want := time.Date(2026, 12, 4, 7, 0, 0, 0, loc)
	if next == nil || !next.Equal(want) {
		cancel()
		<-done
		t.Fatalf("NextRunAt = %v, want %v", next, want)
	}

	cancel()
	<-done
	if got := sc.NextRunAt(); got != nil {
		t.Fatalf("expected nil NextRunAt after stop, got %v", got)
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
