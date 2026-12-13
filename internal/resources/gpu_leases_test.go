package resources

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestStationSourceGPULeasesForwardsActionsAndStatuses(t *testing.T) {
	i := Identity{"00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002", "00000000-0000-4000-8000-000000000003"}
	var seen []*http.Request
	var bodies []string
	s, err := NewStationSource("https://station.example", strings.Repeat("s", 32), roundTrip(func(r *http.Request) (*http.Response, error) {
		seen = append(seen, r)
		b := ""
		if r.Body != nil {
			raw, _ := io.ReadAll(r.Body)
			b = string(raw)
		}
		bodies = append(bodies, b)
		status, out := 200, `{"result":{"holds":[]},"viewer_can_manage":true}`
		if strings.HasSuffix(r.URL.Path, "/create") {
			status, out = 409, `{"code":"CONFLICT","message":"x","request_id":"r"}`
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(out)), Header: http.Header{}}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	status, raw, err := s.GPULeases(context.Background(), i, "", nil)
	if err != nil || status != 200 || !strings.Contains(string(raw), "viewer_can_manage") {
		t.Fatalf("list: %d %s %v", status, raw, err)
	}
	if r := seen[0]; r.Method != http.MethodGet || r.URL.Path != "/internal/v1/resources/gpu-leases" || r.Header.Get("X-User-Id") != i.UserID || r.Header.Get("Authorization") != "Bearer "+strings.Repeat("s", 32) {
		t.Fatalf("list request: %s %s", r.Method, r.URL.Path)
	}
	status, raw, err = s.GPULeases(context.Background(), i, "create", []byte(`{"holder_app_id":"app-music"}`))
	if err != nil || status != 409 || !strings.Contains(string(raw), "CONFLICT") {
		t.Fatalf("create conflict passthrough: %d %s %v", status, raw, err)
	}
	if r := seen[1]; r.Method != http.MethodPost || r.URL.Path != "/internal/v1/resources/gpu-leases/create" || bodies[1] != `{"holder_app_id":"app-music"}` {
		t.Fatalf("create request: %s %s %s", r.Method, r.URL.Path, bodies[1])
	}
	if _, _, err := s.GPULeases(context.Background(), i, "../snapshot", nil); err == nil {
		t.Fatal("unknown action must be rejected")
	}
}
