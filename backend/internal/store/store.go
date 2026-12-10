package store

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	pgxvec "github.com/pgvector/pgvector-go/pgx"
)

// ErrInvalidPeriod is returned when a trend period is not one of week|month|year.
var ErrInvalidPeriod = errors.New("invalid period")

const (
	defaultMaxConns          int32 = 16
	defaultMinConns          int32 = 2
	defaultMaxConnLifetime         = 30 * time.Minute
	defaultMaxConnIdleTime         = 10 * time.Minute
	defaultHealthCheckPeriod       = 30 * time.Second
	defaultPingTimeout             = 10 * time.Second
)

// Store wraps a pgx pool with pgvector type registration.
type Store struct {
	pool *pgxpool.Pool
}

func New(ctx context.Context, databaseURL string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	applyPoolDefaults(cfg, databaseURL)
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		return pgxvec.RegisterTypes(ctx, conn)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create pgx pool: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, defaultPingTimeout)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return &Store{pool: pool}, nil
}

// applyPoolDefaults sets production pool defaults unless explicitly specified in the DSN.
func applyPoolDefaults(cfg *pgxpool.Config, dsn string) {
	has := dsnPoolParamSet(dsn)
	if !has("pool_max_conns") {
		cfg.MaxConns = defaultMaxConns
	}
	if !has("pool_min_conns") {
		cfg.MinConns = defaultMinConns
	}
	if cfg.MinConns > cfg.MaxConns {
		cfg.MinConns = cfg.MaxConns
	}
	if !has("pool_max_conn_lifetime") {
		cfg.MaxConnLifetime = defaultMaxConnLifetime
	}
	if !has("pool_max_conn_idle_time") {
		cfg.MaxConnIdleTime = defaultMaxConnIdleTime
	}
	if !has("pool_health_check_period") {
		cfg.HealthCheckPeriod = defaultHealthCheckPeriod
	}
}

func dsnPoolParamSet(dsn string) func(string) bool {
	params := map[string]struct{}{}
	if u, err := url.Parse(dsn); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") {
		for k := range u.Query() {
			params[strings.ToLower(k)] = struct{}{}
		}
	} else {
		for _, field := range strings.Fields(dsn) {
			if k, _, ok := strings.Cut(field, "="); ok {
				params[strings.ToLower(k)] = struct{}{}
			}
		}
	}
	return func(k string) bool {
		_, ok := params[strings.ToLower(k)]
		return ok
	}
}

func (s *Store) Close() {
	if s != nil && s.pool != nil {
		s.pool.Close()
	}
}

func (s *Store) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

func (s *Store) WithTx(ctx context.Context, fn func(pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}
