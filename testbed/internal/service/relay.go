package service

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/salikhP/incident-rca-agent/testbed/internal/upstream"
)

func DecodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(v); err != nil {
		WriteError(w, r, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return false
	}
	return true
}

func PathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		WriteError(w, r, http.StatusBadRequest, "bad_request", name+" must be a positive integer")
		return 0, false
	}
	return id, true
}

func WriteRaw(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// Relay writes the error response for a failed dependency call and reports whether it did.
// 4xx from the dependency keep their status and code; transport failures map by outcome.
func Relay(w http.ResponseWriter, r *http.Request, resp *upstream.Response, err error) bool {
	var ue *upstream.Error
	switch {
	case errors.As(err, &ue):
		switch ue.Outcome {
		case "timeout":
			WriteError(w, r, http.StatusGatewayTimeout, "upstream_timeout", "dependency timed out")
		case "conn_refused":
			WriteError(w, r, http.StatusServiceUnavailable, "upstream_unavailable", "dependency unavailable")
		default:
			WriteError(w, r, http.StatusBadGateway, "upstream_error", "dependency failed")
		}
		return true
	case err != nil:
		WriteError(w, r, http.StatusBadGateway, "upstream_error", "dependency failed")
		return true
	case resp.Status >= 400:
		var body ErrorBody
		if json.Unmarshal(resp.Body, &body) != nil || body.Error.Code == "" {
			WriteError(w, r, http.StatusBadGateway, "upstream_error", "dependency failed")
			return true
		}
		WriteError(w, r, resp.Status, body.Error.Code, body.Error.Message)
		return true
	}
	return false
}
