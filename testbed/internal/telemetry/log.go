package telemetry

import (
	"context"
	"encoding/json"
	"io"
	"sync"
	"time"
)

const TimeFormat = "2006-01-02T15:04:05.000Z"

func FormatTime(t time.Time) string { return t.UTC().Format(TimeFormat) }

func Ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

type Fields map[string]any

type Logger struct {
	mu      sync.Mutex
	enc     *json.Encoder
	service string
}

func NewLogger(w io.Writer, service string) *Logger {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return &Logger{enc: enc, service: service}
}

func (l *Logger) Log(level, event, requestID, msg string, f Fields) {
	rec := make(map[string]any, len(f)+6)
	for k, v := range f {
		rec[k] = v
	}
	rec["ts"] = FormatTime(time.Now())
	rec["level"] = level
	rec["service"] = l.service
	rec["event"] = event
	rec["request_id"] = nil
	if requestID != "" {
		rec["request_id"] = requestID
	}
	rec["msg"] = msg

	l.mu.Lock()
	defer l.mu.Unlock()
	_ = l.enc.Encode(rec)
}

type RequestInfo struct {
	ID        string
	ErrorCode string
}

type requestKey struct{}

func WithRequest(ctx context.Context, info *RequestInfo) context.Context {
	return context.WithValue(ctx, requestKey{}, info)
}

func Request(ctx context.Context) *RequestInfo {
	info, _ := ctx.Value(requestKey{}).(*RequestInfo)
	return info
}

func RequestID(ctx context.Context) string {
	if info := Request(ctx); info != nil {
		return info.ID
	}
	return ""
}
