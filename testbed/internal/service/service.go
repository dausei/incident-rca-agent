package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/salikhP/incident-rca-agent/testbed/internal/faults"
	"github.com/salikhP/incident-rca-agent/testbed/internal/telemetry"
)

type Service struct {
	Name    string
	Version string
	Log     *telemetry.Logger
	Metrics *telemetry.Metrics
	Faults  *faults.Manager
	Ready   func(context.Context) error
	Reset   func(context.Context) error
	mux     *http.ServeMux
}

func New(name, version string) *Service {
	s := &Service{
		Name:    name,
		Version: version,
		Log:     telemetry.NewLogger(os.Stdout, name),
		Metrics: telemetry.NewMetrics(prometheus.DefaultRegisterer),
		mux:     http.NewServeMux(),
	}
	s.lifecycle("info", "starting", "starting")
	return s
}

func (s *Service) lifecycle(level, phase, msg string) {
	s.Log.Log(level, "lifecycle", "", msg, telemetry.Fields{"phase": phase, "version": s.Version})
}

func (s *Service) Fatal(err error) {
	s.lifecycle("error", "stopping", "fatal: "+err.Error())
	os.Exit(1)
}

// Handle registers a public route: logged, measured and subject to request faults.
func (s *Service) Handle(method, route string, h http.HandlerFunc) {
	s.mux.Handle(method+" "+route, s.instrument(method, route, h))
}

func (s *Service) instrument(method, route string, h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rid := r.Header.Get("X-Request-ID")
		if rid == "" {
			rid = uuid.Must(uuid.NewV7()).String()
		}
		caller := r.Header.Get("X-Caller")
		if caller == "" {
			caller = "client"
		}
		info := &telemetry.RequestInfo{ID: rid}
		// Detached like most real servers: a caller giving up does not abort the work, so the callee logs its true latency.
		r = r.WithContext(telemetry.WithRequest(context.WithoutCancel(r.Context()), info))
		w.Header().Set("X-Request-ID", rid)
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

		s.Metrics.HTTPInflight.Inc()
		if status, fail := s.Faults.BeforeRequest(r.Context()); fail {
			WriteError(rec, r, status, "internal", "internal error")
		} else {
			h(rec, r)
		}
		s.Metrics.HTTPInflight.Dec()

		elapsed := time.Since(start)
		level := "info"
		if rec.status >= 500 {
			level = "error"
		}
		f := telemetry.Fields{
			"caller":     caller,
			"method":     method,
			"route":      route,
			"status":     rec.status,
			"latency_ms": telemetry.Ms(elapsed),
		}
		if info.ErrorCode != "" {
			f["error_code"] = info.ErrorCode
		}
		s.Log.Log(level, "http_request", rid, fmt.Sprintf("%s %s %d", method, route, rec.status), f)
		s.Metrics.HTTPRequests.WithLabelValues(route, method, strconv.Itoa(rec.status)).Inc()
		s.Metrics.HTTPDuration.WithLabelValues(route).Observe(elapsed.Seconds())
	})
}

func (s *Service) routes() {
	s.mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, r *http.Request) {
		WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	s.mux.HandleFunc("GET /health/ready", s.ready)
	s.mux.Handle("GET /metrics", promhttp.Handler())
	s.mux.HandleFunc("POST /internal/faults", s.startFault)
	s.mux.HandleFunc("GET /internal/faults", func(w http.ResponseWriter, r *http.Request) {
		WriteJSON(w, http.StatusOK, s.Faults.List())
	})
	s.mux.HandleFunc("DELETE /internal/faults/{fault_id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.Faults.Stop(r.PathValue("fault_id")) {
			WriteError(w, r, http.StatusNotFound, "not_found", "fault not found")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	s.mux.HandleFunc("DELETE /internal/faults", func(w http.ResponseWriter, r *http.Request) {
		s.Faults.StopAll()
		w.WriteHeader(http.StatusNoContent)
	})
	s.mux.HandleFunc("POST /internal/reset", s.reset)
}

func (s *Service) ready(w http.ResponseWriter, r *http.Request) {
	if s.Ready == nil {
		WriteJSON(w, http.StatusOK, map[string]any{"status": "ok", "checks": map[string]string{}})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 500*time.Millisecond)
	defer cancel()
	if err := s.Ready(ctx); err != nil {
		WriteJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "fail", "checks": map[string]string{"db": "fail"}})
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"status": "ok", "checks": map[string]string{"db": "ok"}})
}

func (s *Service) startFault(w http.ResponseWriter, r *http.Request) {
	var req faults.Request
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	v, err := s.Faults.Start(req)
	if err != nil {
		var fe *faults.Error
		if errors.As(err, &fe) {
			code := "bad_request"
			if fe.Status == http.StatusConflict {
				code = "conflict"
			}
			WriteError(w, r, fe.Status, code, fe.Msg)
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	WriteJSON(w, http.StatusCreated, v)
}

func (s *Service) reset(w http.ResponseWriter, r *http.Request) {
	s.Faults.StopAll()
	if s.Reset != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if err := s.Reset(ctx); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal", "reset failed: "+err.Error())
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) Run(addr string) error {
	if s.Faults == nil {
		s.Faults = faults.NewManager(nil)
	}
	s.routes()

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: s.mux, ReadHeaderTimeout: 5 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	s.lifecycle("info", "ready", "ready on "+addr)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	select {
	case err := <-errc:
		return err
	case <-stop:
	}

	s.lifecycle("info", "stopping", "stopping")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(ctx)
}
