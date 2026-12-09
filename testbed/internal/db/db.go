package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/salikhP/incident-rca-agent/testbed/internal/faults"
	"github.com/salikhP/incident-rca-agent/testbed/internal/telemetry"
)

const (
	MaxConns       = 10
	AcquireTimeout = 500 * time.Millisecond
	QueryTimeout   = time.Second
)

type DB struct {
	Pool *pgxpool.Pool
	// Admin serves readiness and reset, so pool faults never touch /health or /internal.
	Admin  *pgxpool.Pool
	Faults *faults.Manager

	log      *telemetry.Logger
	metrics  *telemetry.Metrics
	waitSecs prometheus.Counter
}

func Connect(ctx context.Context, url string, log *telemetry.Logger, m *telemetry.Metrics, reg prometheus.Registerer) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = MaxConns
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}

	adminCfg := cfg.Copy()
	adminCfg.MaxConns = 2
	admin, err := pgxpool.NewWithConfig(ctx, adminCfg)
	if err != nil {
		pool.Close()
		return nil, err
	}

	d := &DB{Pool: pool, Admin: admin, log: log, metrics: m}
	d.waitSecs = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "db_pool_acquire_wait_seconds_total", Help: "Time spent waiting for a pool connection.",
	})
	reg.MustRegister(
		d.waitSecs,
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "db_pool_acquired_conns", Help: "Connections checked out of the pool.",
		}, func() float64 { return float64(pool.Stat().AcquiredConns()) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "db_pool_idle_conns", Help: "Idle connections in the pool.",
		}, func() float64 { return float64(pool.Stat().IdleConns()) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "db_pool_max_conns", Help: "Pool size limit.",
		}, func() float64 { return float64(pool.Stat().MaxConns()) }),
	)
	return d, nil
}

type QueryFunc func(ctx context.Context, c *pgxpool.Conn) error

type abortError struct{ err error }

func (e abortError) Error() string { return e.err.Error() }
func (e abortError) Unwrap() error { return e.err }

// Abort rolls back a transaction for a business reason (not found, no stock); the query itself counts as ok.
func Abort(err error) error { return abortError{err} }

// Run executes one logged query: op and table go to the db_query line, fn does the actual SQL.
func (d *DB) Run(ctx context.Context, op, table string, fn QueryFunc) error {
	start := time.Now()
	actx, cancel := context.WithTimeout(ctx, AcquireTimeout)
	conn, err := d.Pool.Acquire(actx)
	cancel()
	wait := time.Since(start)
	d.waitSecs.Add(wait.Seconds())
	if err != nil {
		outcome := "error"
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			outcome = "pool_timeout"
			err = fmt.Errorf("pool acquire timeout after %s", AcquireTimeout)
		}
		d.record(ctx, op, table, outcome, wait, 0, err)
		return err
	}
	defer conn.Release()

	qstart := time.Now()
	qctx, qcancel := context.WithTimeout(ctx, QueryTimeout)
	defer qcancel()
	if d.Faults != nil {
		err = d.Faults.BeforeQuery(qctx)
	}
	if err == nil {
		err = fn(qctx, conn)
	}
	latency := time.Since(qstart)

	outcome := "ok"
	switch {
	case err == nil, errors.Is(err, pgx.ErrNoRows), errors.As(err, new(abortError)):
	case ctx.Err() == nil && (errors.Is(err, context.DeadlineExceeded) || qctx.Err() != nil):
		outcome = "timeout"
		err = fmt.Errorf("query timeout after %s", QueryTimeout)
	default:
		outcome = "error"
	}
	d.record(ctx, op, table, outcome, wait, latency, err)
	return err
}

func (d *DB) record(ctx context.Context, op, table, outcome string, wait, latency time.Duration, err error) {
	level := "info"
	f := telemetry.Fields{
		"op":           op,
		"table":        table,
		"pool_wait_ms": telemetry.Ms(wait),
		"latency_ms":   telemetry.Ms(latency),
		"outcome":      outcome,
	}
	if outcome != "ok" {
		level = "error"
		f["error"] = err.Error()
	}
	d.log.Log(level, "db_query", telemetry.RequestID(ctx), fmt.Sprintf("%s %s %s", op, table, outcome), f)
	d.metrics.DBQueries.WithLabelValues(op, outcome).Inc()
	d.metrics.DBDuration.WithLabelValues(op).Observe(latency.Seconds())
}
