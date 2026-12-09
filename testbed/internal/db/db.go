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

type TxFunc func(ctx context.Context, tx pgx.Tx) error

// Run executes one logged query on its own connection: op and table go to the db_query line, fn does the SQL.
func (d *DB) Run(ctx context.Context, op, table string, fn QueryFunc) error {
	conn, wait, err := d.acquire(ctx, op, table)
	if err != nil {
		return err
	}
	defer conn.Release()
	return d.query(ctx, op, table, wait, func(qctx context.Context) error { return fn(qctx, conn) })
}

// Tx logs every statement as its own db_query; the connection is taken by the first one, so only it carries pool wait.
type Tx struct {
	d    *DB
	ctx  context.Context
	conn *pgxpool.Conn
	tx   pgx.Tx
}

// InTx commits when fn returns nil and rolls back otherwise; BEGIN and COMMIT are not logged.
func (d *DB) InTx(ctx context.Context, fn func(t *Tx) error) error {
	t := &Tx{d: d, ctx: ctx}
	err := fn(t)
	if t.conn == nil {
		return err
	}
	defer t.conn.Release()
	if t.tx == nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	if err != nil {
		_ = t.tx.Rollback(cctx)
		return err
	}
	return t.tx.Commit(cctx)
}

func (t *Tx) Run(op, table string, fn TxFunc) error {
	var wait time.Duration
	if t.conn == nil {
		conn, w, err := t.d.acquire(t.ctx, op, table)
		if err != nil {
			return err
		}
		t.conn, wait = conn, w
	}
	return t.d.query(t.ctx, op, table, wait, func(qctx context.Context) error {
		if t.tx == nil {
			tx, err := t.conn.Begin(qctx)
			if err != nil {
				return err
			}
			t.tx = tx
		}
		return fn(qctx, t.tx)
	})
}

// acquire logs the db_query line itself when no connection could be taken.
func (d *DB) acquire(ctx context.Context, op, table string) (*pgxpool.Conn, time.Duration, error) {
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
		return nil, wait, err
	}
	return conn, wait, nil
}

func (d *DB) query(ctx context.Context, op, table string, wait time.Duration, fn func(context.Context) error) error {
	start := time.Now()
	qctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	var err error
	if d.Faults != nil {
		err = d.Faults.BeforeQuery(qctx)
	}
	if err == nil {
		err = fn(qctx)
	}
	latency := time.Since(start)

	outcome := "ok"
	switch {
	case err == nil, errors.Is(err, pgx.ErrNoRows):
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
