package faults

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/salikhP/incident-rca-agent/testbed/internal/telemetry"
)

const (
	HighLatency      = "high_latency"
	ErrorRate        = "error_rate"
	DBSlow           = "db_slow"
	DBPoolExhaustion = "db_pool_exhaustion"
	CPUHog           = "cpu_hog"
	MemoryLeak       = "memory_leak"
)

type Request struct {
	FaultID   string          `json:"fault_id"`
	Type      string          `json:"type"`
	Params    json.RawMessage `json:"params"`
	DurationS float64         `json:"duration_s"`
}

type View struct {
	FaultID   string `json:"fault_id"`
	Type      string `json:"type"`
	Params    any    `json:"params,omitempty"`
	StartedAt string `json:"started_at"`
	ExpiresAt string `json:"expires_at"`
}

type LatencyParams struct {
	LatencyMS   int     `json:"latency_ms"`
	JitterMS    int     `json:"jitter_ms"`
	Probability float64 `json:"probability"`
}

type ErrorRateParams struct {
	Rate   float64 `json:"rate"`
	Status int     `json:"status"`
}

type DBSlowParams struct {
	LatencyMS int `json:"latency_ms"`
}

type PoolParams struct {
	HeldConns int `json:"held_conns"`
}

type CPUParams struct {
	Cores int `json:"cores"`
}

type LeakParams struct {
	RateMBPerS int `json:"rate_mb_per_s"`
	MaxMB      int `json:"max_mb"`
}

type Error struct {
	Status int
	Msg    string
}

func (e *Error) Error() string { return e.Msg }

func badRequest(format string, a ...any) error {
	return &Error{Status: http.StatusBadRequest, Msg: fmt.Sprintf(format, a...)}
}

type fault struct {
	id        string
	kind      string
	params    any
	startedAt time.Time
	expiresAt time.Time
	cancel    context.CancelFunc
	timer     *time.Timer
}

func (f *fault) view(withParams bool) View {
	v := View{
		FaultID:   f.id,
		Type:      f.kind,
		StartedAt: telemetry.FormatTime(f.startedAt),
		ExpiresAt: telemetry.FormatTime(f.expiresAt),
	}
	if withParams {
		v.Params = f.params
	}
	return v
}

type Manager struct {
	pool   *pgxpool.Pool
	mu     sync.Mutex
	byID   map[string]*fault
	byType map[string]*fault
}

// pool may be nil for services without a database; db_* faults are then rejected.
func NewManager(pool *pgxpool.Pool) *Manager {
	return &Manager{pool: pool, byID: map[string]*fault{}, byType: map[string]*fault{}}
}

func (m *Manager) Start(req Request) (View, error) {
	if req.FaultID == "" {
		return View{}, badRequest("fault_id is required")
	}
	if req.DurationS <= 0 {
		return View{}, badRequest("duration_s must be positive")
	}
	params, err := m.parse(req.Type, req.Params)
	if err != nil {
		return View{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.byID[req.FaultID]; ok {
		return View{}, &Error{Status: http.StatusConflict, Msg: "fault_id is already active"}
	}
	if _, ok := m.byType[req.Type]; ok {
		return View{}, &Error{Status: http.StatusConflict, Msg: "a fault of this type is already active"}
	}

	ctx, cancel := context.WithCancel(context.Background())
	dur := time.Duration(req.DurationS * float64(time.Second))
	now := time.Now()
	f := &fault{id: req.FaultID, kind: req.Type, params: params, startedAt: now, expiresAt: now.Add(dur), cancel: cancel}
	f.timer = time.AfterFunc(dur, func() { m.expire(f) })
	m.byID[f.id] = f
	m.byType[f.kind] = f
	m.launch(ctx, f)
	return f.view(false), nil
}

func (m *Manager) Stop(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, ok := m.byID[id]
	if ok {
		m.removeLocked(f)
	}
	return ok
}

func (m *Manager) StopAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, f := range m.byID {
		m.removeLocked(f)
	}
}

func (m *Manager) List() []View {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]View, 0, len(m.byID))
	for _, f := range m.byID {
		out = append(out, f.view(true))
	}
	return out
}

func (m *Manager) expire(f *fault) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.byID[f.id] == f {
		m.removeLocked(f)
	}
}

func (m *Manager) removeLocked(f *fault) {
	f.timer.Stop()
	f.cancel()
	delete(m.byID, f.id)
	delete(m.byType, f.kind)
}

func (m *Manager) active(kind string) (any, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, ok := m.byType[kind]
	if !ok {
		return nil, false
	}
	return f.params, true
}

// BeforeRequest applies high_latency and error_rate; fail=true means the request must end with status.
func (m *Manager) BeforeRequest(ctx context.Context) (status int, fail bool) {
	if p, ok := m.active(HighLatency); ok {
		lp := p.(LatencyParams)
		if rand.Float64() < lp.Probability {
			d := lp.LatencyMS
			if lp.JitterMS > 0 {
				d += rand.IntN(2*lp.JitterMS+1) - lp.JitterMS
			}
			_ = sleep(ctx, time.Duration(max(d, 0))*time.Millisecond)
		}
	}
	if p, ok := m.active(ErrorRate); ok {
		ep := p.(ErrorRateParams)
		if rand.Float64() < ep.Rate {
			return ep.Status, true
		}
	}
	return 0, false
}

// BeforeQuery runs after a connection is acquired, so db_slow keeps it out of the pool.
func (m *Manager) BeforeQuery(ctx context.Context) error {
	p, ok := m.active(DBSlow)
	if !ok {
		return nil
	}
	return sleep(ctx, time.Duration(p.(DBSlowParams).LatencyMS)*time.Millisecond)
}

func (m *Manager) parse(kind string, raw json.RawMessage) (any, error) {
	switch kind {
	case HighLatency:
		p := LatencyParams{Probability: 1}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		if p.LatencyMS <= 0 || p.JitterMS < 0 || p.Probability <= 0 || p.Probability > 1 {
			return nil, badRequest("high_latency needs latency_ms > 0, jitter_ms >= 0, probability in (0, 1]")
		}
		return p, nil
	case ErrorRate:
		p := ErrorRateParams{Status: http.StatusInternalServerError}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		if p.Rate <= 0 || p.Rate > 1 || (p.Status != 500 && p.Status != 503) {
			return nil, badRequest("error_rate needs rate in (0, 1] and status 500 or 503")
		}
		return p, nil
	case DBSlow:
		if m.pool == nil {
			return nil, badRequest("service has no database")
		}
		var p DBSlowParams
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		if p.LatencyMS <= 0 {
			return nil, badRequest("db_slow needs latency_ms > 0")
		}
		return p, nil
	case DBPoolExhaustion:
		if m.pool == nil {
			return nil, badRequest("service has no database")
		}
		p := PoolParams{HeldConns: 9}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		if maxConns := int(m.pool.Config().MaxConns); p.HeldConns < 1 || p.HeldConns > maxConns {
			return nil, badRequest("db_pool_exhaustion needs held_conns in [1, %d]", maxConns)
		}
		return p, nil
	case CPUHog:
		p := CPUParams{Cores: 1}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		if p.Cores < 1 {
			return nil, badRequest("cpu_hog needs cores >= 1")
		}
		return p, nil
	case MemoryLeak:
		p := LeakParams{RateMBPerS: 2, MaxMB: 150}
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		if p.RateMBPerS < 1 || p.MaxMB < p.RateMBPerS {
			return nil, badRequest("memory_leak needs rate_mb_per_s >= 1 and max_mb >= rate_mb_per_s")
		}
		return p, nil
	default:
		return nil, badRequest("unknown fault type %q", kind)
	}
}

func decode(raw json.RawMessage, v any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return badRequest("invalid params: %v", err)
	}
	return nil
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
