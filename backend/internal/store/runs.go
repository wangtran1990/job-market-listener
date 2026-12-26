package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	defaultCrawlRunsLimit = 50
	maxCrawlRunsLimit     = 200
	advisoryOpTimeout     = 5 * time.Second
)

// StartCrawlRun inserts a new 'running' crawl run and returns its id.
func (s *Store) StartCrawlRun(ctx context.Context, source string) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
INSERT INTO crawl_runs (source, status, started_at)
VALUES ($1, 'running', now())
RETURNING id
`, source).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("start crawl run: %w", err)
	}
	return id, nil
}

// FinishCrawlRun marks a crawl run finished with status and counters.
func (s *Store) FinishCrawlRun(ctx context.Context, runID int64, status string, fetched, new_, updated, skipped, failed int, errorSummary *string) error {
	_, err := s.pool.Exec(ctx, `
UPDATE crawl_runs
SET status = $2, finished_at = now(),
    fetched_count = $3, new_count = $4, updated_count = $5,
    skipped_count = $6, failed_count = $7, error_summary = $8
WHERE id = $1
`, runID, status, fetched, new_, updated, skipped, failed, errorSummary)
	if err != nil {
		return fmt.Errorf("finish crawl run: %w", err)
	}
	return nil
}

// ListCrawlRuns returns recent crawl runs, newest first. Limit is clamped to [1, 200] (default 50).
func (s *Store) ListCrawlRuns(ctx context.Context, limit int) ([]CrawlRun, error) {
	if limit < 1 {
		limit = defaultCrawlRunsLimit
	}
	if limit > maxCrawlRunsLimit {
		limit = maxCrawlRunsLimit
	}
	rows, err := s.pool.Query(ctx, `
SELECT id, source, status, started_at, finished_at, fetched_count, new_count,
       updated_count, skipped_count, failed_count, error_summary
FROM crawl_runs
ORDER BY started_at DESC
LIMIT $1
`, limit)
	if err != nil {
		return nil, fmt.Errorf("list crawl runs: %w", err)
	}
	defer rows.Close()
	var out []CrawlRun
	for rows.Next() {
		var r CrawlRun
		if err := rows.Scan(&r.ID, &r.Source, &r.Status, &r.StartedAt, &r.FinishedAt,
			&r.FetchedCount, &r.NewCount, &r.UpdatedCount, &r.SkippedCount, &r.FailedCount, &r.ErrorSummary); err != nil {
			return nil, fmt.Errorf("scan crawl run: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListSources returns source configurations.
func (s *Store) ListSources(ctx context.Context) ([]SourceConfig, error) {
	rows, err := s.pool.Query(ctx, `
SELECT source, enabled, updated_at FROM source_configs ORDER BY source
`)
	if err != nil {
		return nil, fmt.Errorf("list sources: %w", err)
	}
	defer rows.Close()
	var out []SourceConfig
	for rows.Next() {
		var sc SourceConfig
		if err := rows.Scan(&sc.Source, &sc.Enabled, &sc.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan source: %w", err)
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

// SetSourceEnabled toggles a source's enabled flag.
// Returns pgx.ErrNoRows if the source does not exist.
func (s *Store) SetSourceEnabled(ctx context.Context, source string, enabled bool) error {
	cmd, err := s.pool.Exec(ctx, `
UPDATE source_configs
SET enabled = $2, updated_at = now()
WHERE source = $1
`, source, enabled)
	if err != nil {
		return fmt.Errorf("set source enabled: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return fmt.Errorf("source %q not found: %w", source, pgx.ErrNoRows)
	}
	return nil
}

// PruneOldCrawlRuns deletes finished crawl run records older than olderThanDays.
func (s *Store) PruneOldCrawlRuns(ctx context.Context, olderThanDays int) (int64, error) {
	if olderThanDays <= 0 {
		return 0, nil
	}
	const q = `
DELETE FROM crawl_runs
WHERE started_at < NOW() - make_interval(days => $1)
  AND status <> 'running'
`
	cmd, err := s.pool.Exec(ctx, q, olderThanDays)
	if err != nil {
		return 0, fmt.Errorf("prune old crawl runs: %w", err)
	}
	return cmd.RowsAffected(), nil
}

// AdvisoryLock holds a dedicated pgx connection for a PostgreSQL session advisory lock.
// Unlock is idempotent and concurrency-safe via sync.Once; if unlocking fails,
// the underlying connection is closed before release to prevent pool poisoning.
type AdvisoryLock struct {
	conn *pgxpool.Conn
	key  int64
	once sync.Once
	err  error
}

// TryAdvisoryLock acquires pg_try_advisory_lock on a dedicated connection.
// Returns (nil, nil) if the lock is already held by another caller.
func (s *Store) TryAdvisoryLock(ctx context.Context, key int64) (*AdvisoryLock, error) {
	lconn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("acquire lock conn: %w", err)
	}
	var ok bool
	if err := lconn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", key).Scan(&ok); err != nil {
		// Close underlying connection so an indeterminate lock state cannot poison the pool.
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), advisoryOpTimeout)
		_ = lconn.Conn().Close(closeCtx)
		cancel()
		lconn.Release()
		return nil, fmt.Errorf("try advisory lock: %w", err)
	}
	if !ok {
		lconn.Release()
		return nil, nil
	}
	return &AdvisoryLock{conn: lconn, key: key}, nil
}

// Unlock releases the advisory lock and returns the connection to the pool.
// Calling Unlock multiple times is safe and returns the result of the first call.
func (l *AdvisoryLock) Unlock(ctx context.Context) error {
	if l == nil {
		return nil
	}
	l.once.Do(func() {
		if l.conn == nil {
			return
		}
		if ctx == nil {
			ctx = context.Background()
		}
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), advisoryOpTimeout)
		defer cancel()

		var ok bool
		err := l.conn.QueryRow(unlockCtx, "SELECT pg_advisory_unlock($1)", l.key).Scan(&ok)
		if err != nil || !ok {
			_ = l.conn.Conn().Close(unlockCtx)
			l.conn.Release()
			l.conn = nil
			if err != nil {
				l.err = fmt.Errorf("advisory unlock: %w", err)
			} else {
				l.err = errors.New("advisory unlock: lock not held")
			}
			return
		}
		l.conn.Release()
		l.conn = nil
	})
	return l.err
}
