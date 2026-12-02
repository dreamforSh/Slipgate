package ingress

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dreamforSh/slipgate/services/net-go/internal/clashpool"
	"github.com/dreamforSh/slipgate/services/net-go/internal/config"
)

func TestClashNodeTrafficRoute(t *testing.T) {
	t.Parallel()

	cfg := config.Config{ListenAddr: ":0", CoreIPC: "127.0.0.1:19999", BFFAddr: "127.0.0.1:19998", InternalToken: "tok-clash-traffic"}
	pool := clashpool.NewManager(22200, 22299, 1)
	store := clashpool.NewMemoryNetStore()
	coord := clashpool.NewCoordinator(clashpool.CoordinatorOptions{
		Manager:      pool,
		Store:        store,
		Logger:       log.New(io.Discard, "", 0),
		GeoTraceURLs: []string{},
	})
	ctx := context.Background()
	if err := coord.Bootstrap(ctx); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	if _, _, err := coord.CreateSubscription(ctx, clashpool.CreateSubscriptionInput{
		Name: "Inline", SourceKind: "inline", AutoSync: true,
		SourceURL: "proxies:\n  - name: N1\n    type: socks5\n    server: 198.51.100.7\n    port: 1080",
	}); err != nil {
		t.Fatalf("CreateSubscription: %v", err)
	}
	nodeID := coord.EnrichedNodes()[0].NodeID
	now := time.Now().UTC()
	_ = store.AddDailyTraffic(ctx, nodeID, now, 10, 20)
	_ = store.AddDailyTraffic(ctx, nodeID, now.AddDate(0, 0, -2), 1, 2)

	srv, err := NewServer(cfg, "0.1.0-test", pool, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.WithClashCoordinator(coord)
	handler := srv.Handler()
	get := func(path string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Slipgate-Internal-Token", cfg.InternalToken)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	code, out := get("/internal/net/clash/nodes/" + nodeID + "/traffic?days=3")
	days, _ := out["days"].([]any)
	if code != http.StatusOK || len(days) != 3 {
		t.Fatalf("traffic: %d %v", code, out)
	}
	first, _ := days[0].(map[string]any)
	last, _ := days[2].(map[string]any)
	if first["downloadBytes"] != float64(2) || last["downloadBytes"] != float64(20) || last["date"] != now.Format("2006-01-02") {
		t.Fatalf("days = %v", days)
	}
	totals, _ := out["totals"].(map[string]any)
	today, _ := totals["today"].(map[string]any)
	if today["uploadBytes"] != float64(10) {
		t.Fatalf("totals = %v", out["totals"])
	}
	if code, out := get("/internal/net/clash/nodes/" + nodeID + "/traffic"); code != http.StatusOK || len(out["days"].([]any)) != 30 {
		t.Fatalf("default 30 days: %d", code)
	}
	for _, bad := range []string{"0", "91", "x"} {
		if code, _ := get("/internal/net/clash/nodes/" + nodeID + "/traffic?days=" + bad); code != http.StatusBadRequest {
			t.Fatalf("days=%s: want 400, got %d", bad, code)
		}
	}
	if code, _ := get("/internal/net/clash/nodes/node-missing/traffic"); code != http.StatusNotFound {
		t.Fatalf("missing node: want 404, got %d", code)
	}

	// The overview carries the per-node totals.
	_, ov := get("/internal/net/clash/overview")
	ovNodes, _ := ov["nodes"].([]any)
	node, _ := ovNodes[0].(map[string]any)
	traffic, _ := node["traffic"].(map[string]any)
	last30d, _ := traffic["last30d"].(map[string]any)
	if last30d["uploadBytes"] != float64(11) || last30d["downloadBytes"] != float64(22) {
		raw, _ := json.Marshal(node)
		t.Fatalf("overview node traffic: %s", raw)
	}
}
