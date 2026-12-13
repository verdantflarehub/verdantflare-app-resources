package server

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/verdantflarehub/verdantflare-app-resources/internal/resources"
)

const gpuLeasesPath = "/api/v1/gpu-leases"

// serveGPULeases forwards the lease management page: GET list, POST /{action}.
func (s *Server) serveGPULeases(w http.ResponseWriter, r *http.Request) {
	action := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, gpuLeasesPath), "/")
	if !resources.ValidGPULeaseAction(action) {
		fail(w, 404, "NOT_FOUND")
		return
	}
	want := http.MethodPost
	if action == "" {
		want = http.MethodGet
	}
	if r.Method != want {
		w.Header().Set("Allow", want)
		fail(w, 405, "METHOD_NOT_ALLOWED")
		return
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.RawPath != "" || r.Header.Get("Content-Encoding") != "" {
		fail(w, 400, "INVALID_REQUEST")
		return
	}
	identity := resources.Identity{UserID: r.Header.Get("X-User-Id"), OrganizationID: r.Header.Get("X-Organization-Id"), StationID: r.Header.Get("X-Station-Id")}
	if len(r.Header.Values("X-User-Id")) != 1 || len(r.Header.Values("X-Organization-Id")) != 1 || len(r.Header.Values("X-Station-Id")) != 1 || !resources.ValidIdentity(identity) || identity.StationID != s.stationID {
		fail(w, 403, "FORBIDDEN")
		return
	}
	var body []byte
	if action != "" {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 16<<10+1))
		if err != nil || len(raw) > 16<<10 {
			fail(w, 400, "INVALID_ARGUMENT")
			return
		}
		body = raw
	}
	status, raw, err := s.resources.GPULeases(r.Context(), identity, action, body)
	if err != nil {
		var upstream *resources.SourceError
		if errors.As(err, &upstream) {
			failSourceError(w, upstream)
		} else {
			fail(w, 502, "TELEMETRY_INVALID")
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
