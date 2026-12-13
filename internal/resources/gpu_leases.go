package resources

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
)

// GPU lease management passthrough. Station Core validates fields, roles and the
// actor; this app only forwards the dashboard request with the delegated identity.

var gpuLeaseActions = map[string]bool{
	"detail": true, "suggest": true, "create": true, "patch": true, "release": true,
	"force-clear": true, "lease-patch": true, "lease-terminate": true,
}

// ValidGPULeaseAction reports whether action ("" = list) is a known lease route.
func ValidGPULeaseAction(action string) bool { return action == "" || gpuLeaseActions[action] }

type GPULeaseSource interface {
	GPULeases(ctx context.Context, identity Identity, action string, body []byte) (int, json.RawMessage, error)
}

func (s Service) GPULeases(ctx context.Context, identity Identity, action string, body []byte) (int, json.RawMessage, error) {
	gl, ok := s.Source.(GPULeaseSource)
	if !ok {
		return 0, nil, &SourceError{Status: 503, Code: "STATION_UNAVAILABLE"}
	}
	return gl.GPULeases(ctx, identity, action, body)
}

func (s *StationSource) GPULeases(ctx context.Context, identity Identity, action string, body []byte) (int, json.RawMessage, error) {
	if !ValidIdentity(identity) {
		return 0, nil, sourceErr(403, "FORBIDDEN")
	}
	if !ValidGPULeaseAction(action) {
		return 0, nil, sourceErr(404, "NOT_FOUND")
	}
	path := "/internal/v1/resources/gpu-leases"
	method := http.MethodGet
	var rd io.Reader
	if action != "" {
		path += "/" + action
		method = http.MethodPost
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.baseURL+path, rd)
	if err != nil {
		return 0, nil, sourceErr(503, "STATION_UNAVAILABLE")
	}
	req.Header.Set("Authorization", "Bearer "+s.credential)
	req.Header.Set("X-User-Id", identity.UserID)
	req.Header.Set("X-Organization-Id", identity.OrganizationID)
	req.Header.Set("X-Station-Id", identity.StationID)
	req.Header.Set("Accept", "application/json")
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := s.client.Do(req)
	if err != nil {
		return 0, nil, sourceErr(503, "STATION_UNAVAILABLE")
	}
	defer response.Body.Close()
	const max = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(response.Body, max+1))
	if err != nil || len(raw) > max || !json.Valid(raw) {
		return 0, nil, sourceErr(502, "TELEMETRY_INVALID")
	}
	switch response.StatusCode {
	case 200, 400, 403, 404, 409, 503:
		return response.StatusCode, raw, nil
	case 401:
		return 403, json.RawMessage(`{"code":"FORBIDDEN"}`), nil
	}
	return 0, nil, sourceErr(502, "TELEMETRY_UNAVAILABLE")
}
