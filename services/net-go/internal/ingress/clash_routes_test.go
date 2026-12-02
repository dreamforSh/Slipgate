package ingress

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dreamforSh/slipgate/services/net-go/internal/clashpool"
	"github.com/dreamforSh/slipgate/services/net-go/internal/config"
)

func TestClashNodePatchCapacityHiddenAndPlatformCheck(t *testing.T) {
	t.Parallel()

	cfg := config.Config{ListenAddr: ":0", CoreIPC: "127.0.0.1:19999", BFFAddr: "127.0.0.1:19998", InternalToken: "tok-clash-node"}
	pool := clashpool.NewManager(22100, 22199, 1)
	coord := clashpool.NewCoordinator(clashpool.CoordinatorOptions{
		Manager:      pool,
		Store:        clashpool.NewMemoryNetStore(),
		Logger:       log.New(io.Discard, "", 0),
		GeoTraceURLs: []string{},
		NodeHTTP: func(_ context.Context, _ clashpool.DialTarget, req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: req}, nil
		},
		PlatformProbes: []clashpool.PlatformProbe{{
			Platform: clashpool.PlatformOpenAI,
			Steps: []clashpool.PlatformProbeStep{{
				URL: "https://api.openai.test/v1/models",
				Classify: func(r clashpool.ProbeResponse) (clashpool.PlatformStatus, string, bool) {
					return clashpool.PlatformAvailable, "api_reachable", r.StatusCode == http.StatusUnauthorized
				},
			}},
		}},
	})
	if err := coord.Bootstrap(context.Background()); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	srv, err := NewServer(cfg, "0.1.0-test", pool, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.WithClashCoordinator(coord)
	handler := srv.Handler()

	call := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, path, reader)
		req.Header.Set("X-Slipgate-Internal-Token", cfg.InternalToken)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	subBody := `{"name":"Inline","sourceKind":"inline","sourceUrl":"proxies:\n  - name: 日本 01\n    type: socks5\n    server: 198.51.100.1\n    port: 1080","autoSync":true}`
	if code, out := call(http.MethodPost, "/internal/net/clash/subscriptions", subBody); code != http.StatusCreated {
		t.Fatalf("create subscription: %d %v", code, out)
	}
	nodes := coord.EnrichedNodes()
	if len(nodes) != 1 {
		t.Fatalf("nodes = %d", len(nodes))
	}
	nodeID := nodes[0].NodeID
	if nodes[0].CountryCode != "JP" || nodes[0].CountrySource != clashpool.CountrySourceName || nodes[0].CapacityMode != clashpool.CapacityModeDefault {
		t.Fatalf("fresh node view = %+v", nodes[0])
	}
	patchPath := "/internal/net/clash/nodes/" + nodeID
	nodeOf := func(out map[string]any) map[string]any {
		t.Helper()
		n, ok := out["node"].(map[string]any)
		if !ok {
			t.Fatalf("PATCH response without node view: %v", out)
		}
		return n
	}

	code, out := call(http.MethodPatch, patchPath, `{"maxAccounts":0}`)
	if n := nodeOf(out); code != http.StatusOK || n["capacityMode"] != "unlimited" || n["maxAccounts"] != float64(0) || n["freeSlots"] != float64(-1) {
		t.Fatalf("unlimited: %d %v", code, out)
	}
	code, out = call(http.MethodPatch, patchPath, `{"maxAccounts":5,"hidden":true}`)
	if n := nodeOf(out); code != http.StatusOK || n["capacityMode"] != "limit" || n["maxAccounts"] != float64(5) || n["hidden"] != true {
		t.Fatalf("limit+hidden: %d %v", code, out)
	}
	code, out = call(http.MethodPatch, patchPath, `{"maxAccounts":null}`)
	if n := nodeOf(out); code != http.StatusOK || n["capacityMode"] != "default" || n["maxAccounts"] != float64(1) || n["hidden"] != true {
		t.Fatalf("back to default: %d %v", code, out)
	}
	for _, bad := range []string{`{"maxAccounts":-3}`, `{"maxAccounts":"many"}`, `{"maxAccounts":1.5}`, `{}`, `{"hidden":"yes"}`} {
		if code, out := call(http.MethodPatch, patchPath, bad); code != http.StatusBadRequest {
			t.Fatalf("PATCH %s: want 400, got %d %v", bad, code, out)
		}
	}
	if code, _ := call(http.MethodPatch, "/internal/net/clash/nodes/node-missing", `{"hidden":false}`); code != http.StatusNotFound {
		t.Fatalf("missing node: want 404, got %d", code)
	}

	// A hidden node refuses new bindings with 409, once it is otherwise bindable.
	if err := pool.ReportProbe(nodeID, "203.0.113.5", 12, true); err != nil {
		t.Fatalf("ReportProbe: %v", err)
	}
	if code, out := call(http.MethodPost, "/internal/net/clash/bindings", `{"accountId":"acc-1","nodeId":"`+nodeID+`"}`); code != http.StatusConflict {
		t.Fatalf("bind on hidden node: want 409, got %d %v", code, out)
	}
	if code, out := call(http.MethodPatch, patchPath, `{"hidden":false}`); code != http.StatusOK || out["hidden"] != false {
		t.Fatalf("unhide: %d %v", code, out)
	}
	if code, out := call(http.MethodPost, "/internal/net/clash/bindings", `{"accountId":"acc-1","nodeId":"`+nodeID+`"}`); code != http.StatusOK {
		t.Fatalf("bind after unhide: %d %v", code, out)
	}
	// Lowering the cap below the bound accounts is a conflict, not a silent overbooking.
	if code, _ := call(http.MethodPatch, patchPath, `{"maxAccounts":4}`); code != http.StatusOK {
		t.Fatalf("cap 4: %d", code)
	}
	if code, _ := call(http.MethodPost, "/internal/net/clash/bindings", `{"accountId":"acc-2","nodeId":"`+nodeID+`"}`); code != http.StatusOK {
		t.Fatalf("second account on cap-4 node: %d", code)
	}
	if code, out := call(http.MethodPatch, patchPath, `{"maxAccounts":1}`); code != http.StatusConflict {
		t.Fatalf("cap below occupancy: want 409, got %d %v", code, out)
	}
	// The legacy body still toggles the node.
	if code, out := call(http.MethodPatch, patchPath, `{"enabled":false}`); code != http.StatusOK || out["enabled"] != false {
		t.Fatalf("legacy enabled toggle: %d %v", code, out)
	}
	if code, _ := call(http.MethodPatch, patchPath, `{"enabled":true}`); code != http.StatusOK {
		t.Fatalf("re-enable: %d", code)
	}

	code, out = call(http.MethodPost, "/internal/net/clash/nodes/platform-check", `{"nodeIds":["`+nodeID+`"]}`)
	results, _ := out["results"].([]any)
	if code != http.StatusOK || len(results) != 1 {
		t.Fatalf("platform-check: %d %v", code, out)
	}
	first, _ := results[0].(map[string]any)
	checks, _ := first["checks"].([]any)
	check, _ := checks[0].(map[string]any)
	if len(checks) != 1 || check["platform"] != "openai" || check["status"] != "available" || check["reason"] != "api_reachable" {
		t.Fatalf("platform-check result = %v", first)
	}
	view, _ := coord.EnrichedNode(nodeID)
	if len(view.PlatformChecks) != 1 || view.PlatformChecks[0].Status != clashpool.PlatformAvailable {
		t.Fatalf("overview platform checks = %+v", view.PlatformChecks)
	}
	if code, _ := call(http.MethodPost, "/internal/net/clash/nodes/platform-check", `not json`); code != http.StatusBadRequest {
		t.Fatalf("bad platform-check body: want 400, got %d", code)
	}
}
