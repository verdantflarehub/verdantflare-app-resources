package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-app-resources/internal/resources"
)

type leaseCall struct {
	action string
	body   string
}

type mockLeaseSource struct {
	sourceFunc
	calls *[]leaseCall
}

func (m mockLeaseSource) GPULeases(_ context.Context, _ resources.Identity, action string, body []byte) (int, json.RawMessage, error) {
	*m.calls = append(*m.calls, leaseCall{action, string(body)})
	return 200, json.RawMessage(`{"result":{"holds":[]},"viewer_can_manage":true}`), nil
}

// The lease routes must be served for POST through ServeHTTP, ahead of the GET-only gate.
func TestGPULeaseRoutesThroughServeHTTP(t *testing.T) {
	station := "00000000-0000-4000-8000-000000000003"
	token := strings.Repeat("a", 32)
	var calls []leaseCall
	s, err := New(token, station, resources.Service{Source: mockLeaseSource{calls: &calls}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, body string) *httptest.ResponseRecorder {
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		r := httptest.NewRequest(method, path, rd)
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-User-Id", "00000000-0000-4000-8000-000000000001")
		r.Header.Set("X-Organization-Id", "00000000-0000-4000-8000-000000000002")
		r.Header.Set("X-Station-Id", station)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	if w := do(http.MethodGet, "/api/v1/gpu-leases", ""); w.Code != 200 {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	for _, action := range []string{"create", "detail", "suggest", "patch", "release", "force-clear", "lease-patch", "lease-terminate"} {
		if w := do(http.MethodPost, "/api/v1/gpu-leases/"+action, `{"hold_id":"x"}`); w.Code != 200 {
			t.Fatalf("POST %s: %d %s", action, w.Code, w.Body.String())
		}
	}
	if len(calls) != 9 || calls[1].action != "create" || calls[1].body != `{"hold_id":"x"}` {
		t.Fatalf("forwarded calls: %+v", calls)
	}
	if w := do(http.MethodPost, "/api/v1/gpu-leases", `{}`); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST on list must be 405, got %d", w.Code)
	}
	if w := do(http.MethodGet, "/api/v1/gpu-leases/create", ""); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET on action must be 405, got %d", w.Code)
	}
	if w := do(http.MethodPost, "/api/v1/gpu-leases/unknown", `{}`); w.Code != http.StatusNotFound {
		t.Fatalf("unknown action must be 404, got %d", w.Code)
	}
}
