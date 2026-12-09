package telemetry

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var Buckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 3, 5, 10}

type Metrics struct {
	HTTPRequests     *prometheus.CounterVec
	HTTPDuration     *prometheus.HistogramVec
	HTTPInflight     prometheus.Gauge
	UpstreamRequests *prometheus.CounterVec
	UpstreamDuration *prometheus.HistogramVec
	DBQueries        *prometheus.CounterVec
	DBDuration       *prometheus.HistogramVec
}

func NewMetrics(reg prometheus.Registerer) *Metrics {
	f := promauto.With(reg)
	return &Metrics{
		HTTPRequests: f.NewCounterVec(prometheus.CounterOpts{
			Name: "http_requests_total", Help: "Completed incoming HTTP requests.",
		}, []string{"route", "method", "status"}),
		HTTPDuration: f.NewHistogramVec(prometheus.HistogramOpts{
			Name: "http_request_duration_seconds", Help: "Incoming HTTP request latency.", Buckets: Buckets,
		}, []string{"route"}),
		HTTPInflight: f.NewGauge(prometheus.GaugeOpts{
			Name: "http_inflight_requests", Help: "Incoming HTTP requests in progress.",
		}),
		UpstreamRequests: f.NewCounterVec(prometheus.CounterOpts{
			Name: "upstream_requests_total", Help: "Outgoing call attempts.",
		}, []string{"target", "outcome"}),
		UpstreamDuration: f.NewHistogramVec(prometheus.HistogramOpts{
			Name: "upstream_request_duration_seconds", Help: "Outgoing call attempt latency.", Buckets: Buckets,
		}, []string{"target"}),
		DBQueries: f.NewCounterVec(prometheus.CounterOpts{
			Name: "db_queries_total", Help: "Database queries.",
		}, []string{"op", "outcome"}),
		DBDuration: f.NewHistogramVec(prometheus.HistogramOpts{
			Name: "db_query_duration_seconds", Help: "Database query latency.", Buckets: Buckets,
		}, []string{"op"}),
	}
}
