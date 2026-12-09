package service

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/salikhP/incident-rca-agent/testbed/internal/db"
	"github.com/salikhP/incident-rca-agent/testbed/internal/faults"
	"github.com/salikhP/incident-rca-agent/testbed/internal/upstream"
)

// WithDB connects the service database and wires readiness and db faults to it.
func (s *Service) WithDB(url string) *db.DB {
	d, err := db.Connect(context.Background(), url, s.Log, s.Metrics, prometheus.DefaultRegisterer)
	if err != nil {
		s.Fatal(err)
	}
	s.Faults = faults.NewManager(d.Pool)
	d.Faults = s.Faults
	s.Ready = func(ctx context.Context) error { return d.Admin.Ping(ctx) }
	return d
}

func (s *Service) Client(target, baseURL string, timeout time.Duration, attempts int) *upstream.Client {
	return upstream.New(upstream.Config{
		Target:   target,
		BaseURL:  baseURL,
		Timeout:  timeout,
		Attempts: attempts,
		Backoff:  100 * time.Millisecond,
	}, s.Name, s.Log, s.Metrics)
}
