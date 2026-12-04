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
	// Big negative jitter should be clamped to now.
	s.JitterFunc = func(d time.Duration) time.Duration { return -time.Hour }
	now := time.Date(2026, 12, 4, 7, 0, 0, 0, loc)
	got := s.NextRun(now)
	if got.Before(now) {
		t.Errorf("NextRun = %v before now %v", got, now)
	}
}

type fakeLocker struct {
	mu   sync.Mutex
	held bool
	err  error
	keys []int64
}

func (f *fakeLocker) TryAdvisoryLock(ctx context.Context, key int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, key)
	if f.err != nil {
		return false, f.err
	}
	if f.held {
		return false, nil
	}
	f.held = true
	return true, nil
}

func (f *fakeLocker) AdvisoryUnlock(ctx context.Context, key int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.held = false
	return nil
}

func (f *fakeLocker) isHeld() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.held
}

func TestTriggerNowAcquiresAndReleasesLock(t *testing.T) {
	loc := time.FixedZone("Asia/Ho_Chi_Minh", 7*3600)
	sched := &Schedule{Minute: 0, Hours: []int{7}, Location: loc}
	lock := &fakeLocker{}
	var triggered int
	var mu sync.Mutex
	onTrigger := func(ctx context.Context) error {
		mu.Lock()
		triggered++
		mu.Unlock()
		// Lock must be held while onTrigger runs.
		if !lock.isHeld() {
			t.Error("lock not held during onTrigger")
		}
		return nil
	}
	sc := New(sched, lock, defaultLockKey, onTrigger)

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
	lock := &fakeLocker{}
	sc := New(sched, lock, defaultLockKey, func(context.Context) error { return nil })

	// Hold the lock directly to simulate an in-progress crawl.
	if ok, err := lock.TryAdvisoryLock(context.Background(), defaultLockKey); err != nil || !ok {
		t.Fatalf("direct lock: ok=%v err=%v", ok, err)
	}
	if !lock.isHeld() {
		t.Error("lock should be held")
	}

	// TriggerNow while held -> ErrLocked.
	err := sc.TriggerNow(context.Background())
	if !errors.Is(err, ErrLocked) {
		t.Errorf("expected ErrLocked, got %v", err)
	}

	// Release; TriggerNow now succeeds.
	if err := lock.AdvisoryUnlock(context.Background(), defaultLockKey); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	if lock.isHeld() {
		t.Error("lock should be released")
	}
	if err := sc.TriggerNow(context.Background()); err != nil {
		t.Fatalf("TriggerNow after unlock: %v", err)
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
