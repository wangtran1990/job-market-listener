package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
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

// ListCrawlRuns returns recent crawl runs, newest first.
func (s *Store) ListCrawlRuns(ctx context.Context, limit int) ([]CrawlRun, error) {
	if limit < 1 {
		limit = 50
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
func (s *Store) SetSourceEnabled(ctx context.Context, source string, enabled bool) error {
	_, err := s.pool.Exec(ctx, `
UPDATE source_configs
SET enabled = $2, updated_at = now()
WHERE source = $1
`, source, enabled)
	if err != nil {
		return fmt.Errorf("set source enabled: %w", err)
	}
	return nil
}

// advisoryConn holds a dedicated connection for an advisory lock session.
type advisoryConn struct {
	conn *pgxpool.Conn
}

// TryAdvisoryLock acquires pg_try_advisory_lock on a dedicated connection.
// Returns (nil, nil) if the lock is already held by another caller.
func (s *Store) TryAdvisoryLock(ctx context.Context, key int64) (*advisoryConn, error) {
	lconn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("acquire lock conn: %w", err)
	}
	var ok bool
	if err := lconn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", key).Scan(&ok); err != nil || !ok {
		lconn.Release()
		if err != nil {
			return nil, fmt.Errorf("try advisory lock: %w", err)
		}
		return nil, nil
	}
	return &advisoryConn{conn: lconn}, nil
}

// AdvisoryUnlock releases the advisory lock and the dedicated connection.
func (a *advisoryConn) AdvisoryUnlock(ctx context.Context, key int64) error {
	if a == nil || a.conn == nil {
		return nil
	}
	defer a.conn.Release()
	var ok bool
	if err := a.conn.QueryRow(ctx, "SELECT pg_advisory_unlock($1)", key).Scan(&ok); err != nil {
		return fmt.Errorf("advisory unlock: %w", err)
	}
	if !ok {
		return fmt.Errorf("advisory unlock: lock not held")
	}
	return nil
}
