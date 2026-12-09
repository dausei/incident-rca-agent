package upstream

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"syscall"
	"time"

	"github.com/salikhP/incident-rca-agent/testbed/internal/telemetry"
)

type Config struct {
	Target   string
	BaseURL  string
	Timeout  time.Duration
	Attempts int
	Backoff  time.Duration
}

type Client struct {
	Config
	caller  string
	http    *http.Client
	log     *telemetry.Logger
	metrics *telemetry.Metrics
}

func New(cfg Config, caller string, log *telemetry.Logger, m *telemetry.Metrics) *Client {
	return &Client{
		Config:  cfg,
		caller:  caller,
		http:    &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 64, IdleConnTimeout: 90 * time.Second}},
		log:     log,
		metrics: m,
	}
}

type Response struct {
	Status int
	Body   []byte
}

// Error is returned after the last failed attempt; Outcome is the outcome of that attempt.
type Error struct {
	Outcome string
	Err     error
}

func (e *Error) Error() string { return e.Outcome + ": " + e.Err.Error() }

func (c *Client) Do(ctx context.Context, method, route, path string, body []byte) (*Response, error) {
	for attempt := 1; ; attempt++ {
		start := time.Now()
		resp, outcome, err := c.once(ctx, method, path, body)
		latency := time.Since(start)
		last := attempt >= c.Attempts || ctx.Err() != nil
		c.record(ctx, method, route, attempt, resp, outcome, latency, last, err)

		if outcome == "ok" {
			return resp, nil
		}
		if last {
			return resp, &Error{Outcome: outcome, Err: err}
		}
		select {
		case <-time.After(c.Backoff):
		case <-ctx.Done():
			return resp, &Error{Outcome: outcome, Err: err}
		}
	}
}

func (c *Client) once(ctx context.Context, method, path string, body []byte) (*Response, string, error) {
	actx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(actx, method, c.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, "conn_reset", err
	}
	req.Header.Set("X-Request-ID", telemetry.RequestID(ctx))
	req.Header.Set("X-Caller", c.caller)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, classify(err), err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, classify(err), err
	}
	r := &Response{Status: resp.StatusCode, Body: b}
	if resp.StatusCode >= 500 {
		return r, "http_error", fmt.Errorf("status %d", resp.StatusCode)
	}
	return r, "ok", nil
}

// A stopped container disappears from compose DNS, so a lookup failure means the same as a refused connection.
func classify(err error) string {
	var netErr net.Error
	var dnsErr *net.DNSError
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "timeout"
	case errors.Is(err, syscall.ECONNREFUSED), errors.As(err, &dnsErr):
		return "conn_refused"
	default:
		return "conn_reset"
	}
}

func (c *Client) record(ctx context.Context, method, route string, attempt int, resp *Response, outcome string, latency time.Duration, last bool, err error) {
	status := 0
	if resp != nil {
		status = resp.Status
	}
	level := "info"
	f := telemetry.Fields{
		"target":     c.Target,
		"method":     method,
		"route":      route,
		"attempt":    attempt,
		"status":     status,
		"latency_ms": telemetry.Ms(latency),
		"outcome":    outcome,
	}
	if outcome != "ok" {
		level = "warn"
		if last {
			level = "error"
		}
		f["error"] = err.Error()
	}
	msg := fmt.Sprintf("%s %s %s %s", method, c.Target, route, outcome)
	c.log.Log(level, "upstream_call", telemetry.RequestID(ctx), msg, f)
	c.metrics.UpstreamRequests.WithLabelValues(c.Target, outcome).Inc()
	c.metrics.UpstreamDuration.WithLabelValues(c.Target).Observe(latency.Seconds())
}
