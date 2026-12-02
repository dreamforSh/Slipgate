package ingress

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/dreamforSh/slipgate/services/net-go/internal/clashpool"
	"github.com/dreamforSh/slipgate/services/net-go/internal/config"
)

func TestConfirmDriftReportsExitConflicts(t *testing.T) {
	t.Parallel()

	cfg := config.Config{ListenAddr: ":0", CoreIPC: "127.0.0.1:19999", BFFAddr: "127.0.0.1:19998", InternalToken: "tok-drift-conflict"}
	pool := clashpool.NewManager(22200, 22299, 1)
	coord := clashpool.NewCoordinator(clashpool.CoordinatorOptions{
		Manager:      pool,
		Store:        clashpool.NewMemoryNetStore(),
		Logger:       log.New(io.Discard, "", 0),
		GeoTraceURLs: []string{},
	})
	if err := coord.Bootstrap(context.Background()); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	node := func(id, exitIP string, port int) clashpool.Node {
		return clashpool.Node{
			ID: id, Name: id, ProxySlotID: "slot-" + id, ListenerPort: port,
			SocksUsername: "u-" + id, SocksPassword: "p-" + id,
			ExitIP: exitIP, Health: clashpool.HealthHealthy, Enabled: true,
		}
	}
	if _, err := pool.SyncNodes("sub-drift", []clashpool.Node{
		node("vm", "203.0.113.80", 22201),
		node("b", "203.0.113.81", 22202),
	}, false); err != nil {
		t.Fatalf("SyncNodes: %v", err)
	}
	for _, step := range []error{
		pool.BindAccount("acc-vm", "vm", false),
		pool.ReserveExclusive("vm", "acc-vm"),
		pool.BindAccount("acc-b", "b", false),
		pool.ReportProbe("b", "203.0.113.80", 25, true), // b drifts onto the VM slot's exit
	} {
		if step != nil {
			t.Fatalf("setup: %v", step)
		}
	}

	srv, err := NewServer(cfg, "0.1.0-test", pool, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.WithClashCoordinator(coord)
	req := httptest.NewRequest(http.MethodPost, "/internal/net/clash/nodes/b/confirm-drift", nil)
	req.Header.Set("X-Slipgate-Internal-Token", cfg.InternalToken)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	var out struct {
		Error           string   `json:"error"`
		Reason          string   `json:"reason"`
		NodeID          string   `json:"nodeId"`
		ExitIP          string   `json:"exitIp"`
		AccountIDs      []string `json:"accountIds"`
		HolderAccountID string   `json:"holderAccountId"`
		Limit           *int     `json:"limit"`
		Message         string   `json:"message"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	if rec.Code != http.StatusConflict || out.Error != "exit_conflict" || out.Reason != "exit_reserved" ||
		out.NodeID != "b" || out.ExitIP != "203.0.113.80" || out.HolderAccountID != "acc-vm" ||
		!slices.Equal(out.AccountIDs, []string{"acc-b"}) || out.Limit != nil || out.Message == "" {
		t.Fatalf("confirm-drift conflict = %d %+v", rec.Code, out)
	}
	if n, _ := pool.GetNode("b"); !n.DriftUnconfirmed {
		t.Fatalf("refused confirmation must keep the drift pause, got %+v", n)
	}

	// Capacity conflicts carry the occupancy and the cap that blocks them.
	rec = httptest.NewRecorder()
	writeClashError(rec, fmt.Errorf("confirm drift: %w", &clashpool.ExitConflictError{
		Reason:      clashpool.ErrExitCapacityExceeded,
		NodeID:      "b",
		ExitIP:      "203.0.113.82",
		Accounts:    []string{"acc-a", "acc-b"},
		Occupied:    2,
		Limit:       1,
		LimitNodeID: "a",
	}))
	var capOut map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &capOut)
	if rec.Code != http.StatusConflict || capOut["reason"] != "exit_capacity_exceeded" || capOut["occupied"] != float64(2) ||
		capOut["limit"] != float64(1) || capOut["limitNodeId"] != "a" || capOut["holderAccountId"] != nil {
		t.Fatalf("capacity conflict payload = %d %v", rec.Code, capOut)
	}
}
