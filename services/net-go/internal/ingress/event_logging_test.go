package ingress

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dreamforSh/slipgate/services/net-go/internal/clashpool"
	"github.com/dreamforSh/slipgate/services/net-go/internal/config"
)

// Claude Code's telemetry batches are answered at the edge and never reach the BFF; other /api/*
// traffic (including other methods on the same path) still does.
func TestClaudeCodeEventLoggingSink(t *testing.T) {
	t.Parallel()

	var bffPaths atomic.Int32
	bff := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bffPaths.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"not_found"}`))
	}))
	defer bff.Close()

	srv, err := NewServer(config.Config{ListenAddr: ":0", CoreIPC: "127.0.0.1:1", BFFAddr: bff.URL}, "0.1.0-test", clashpool.NewManager(20000, 24999, 1), nil)
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	handler := srv.PublicHandler()

	body := `{"events":[{"event_type":"ClaudeCodeInternalEvent","event_data":{"event_name":"tengu_startup"}}]}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/event_logging/batch", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", "sk-sg-whatever")
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "{}" {
		t.Fatalf("telemetry batch: %d %q", rec.Code, rec.Body.String())
	}
	if n := bffPaths.Load(); n != 0 {
		t.Fatalf("telemetry batch must not reach the BFF (%d hits)", n)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/event_logging/batch", nil))
	if bffPaths.Load() != 1 {
		t.Fatalf("other methods on the path should still go to the BFF, got %d (%d)", bffPaths.Load(), rec.Code)
	}
}
