package clashpool

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/dreamforSh/slipgate/services/net-go/internal/clashcore"
)

// connRuntime is a mockRuntime whose Connections() the test controls.
type connRuntime struct {
	mockRuntime
	mu    sync.Mutex
	conns []clashcore.ConnectionStats
}

func (r *connRuntime) set(conns ...clashcore.ConnectionStats) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.conns = conns
}

func (r *connRuntime) Connections() []clashcore.ConnectionStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]clashcore.ConnectionStats(nil), r.conns...)
}

func TestSubscriptionUsageFromHeaderAndInfoNodes(t *testing.T) {
	t.Parallel()
	var (
		mu         sync.Mutex
		userinfo   = "upload=1073741824; download=3221225472; total=107374182400; expire=1798761600"
		feedExtras = ""
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if userinfo != "" {
			w.Header().Set("Subscription-Userinfo", userinfo)
		}
		_, _ = w.Write([]byte("proxies:\n  - name: \"Tokyo-A\"\n    type: socks5\n    server: 198.51.100.31\n    port: 1080\n" + feedExtras))
	}))
	defer srv.Close()

	store := NewMemoryNetStore()
	coord := NewCoordinator(CoordinatorOptions{
		Manager:              NewManager(23100, 23150, 1),
		Runtime:              &mockRuntime{},
		Store:                store,
		AllowLoopbackServers: true,
		Logger:               log.New(io.Discard, "", 0),
		GeoTraceURLs:         []string{},
	})
	ctx := context.Background()
	if err := coord.Bootstrap(ctx); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	sub, _, err := coord.CreateSubscription(ctx, CreateSubscriptionInput{ID: "sub-usage", Name: "Usage", SourceKind: "url", SourceURL: srv.URL + "/sub", AutoSync: true})
	if err != nil {
		t.Fatalf("CreateSubscription: %v", err)
	}
	if sub.Usage == nil || sub.Usage.Source != UsageSourceHeader || sub.Usage.TotalBytes != 100*gib ||
		sub.Usage.RemainingBytes != 96*gib || sub.Usage.ExpireAt == nil {
		t.Fatalf("header usage = %+v", sub.Usage)
	}
	stored, _ := store.GetSubscription(ctx, "sub-usage")
	if stored.Usage == nil || stored.Usage.DownloadBytes != 3*gib {
		t.Fatalf("usage not persisted: %+v", stored.Usage)
	}
	ov, _ := coord.Overview(ctx)
	if len(ov.Subscriptions) != 1 || ov.Subscriptions[0].Usage == nil {
		t.Fatalf("overview subscription usage missing: %+v", ov.Subscriptions)
	}

	// The provider drops the header but lists info nodes (excluded by the default regex).
	mu.Lock()
	userinfo = ""
	feedExtras = "  - name: \"剩余流量：50 GB\"\n    type: socks5\n    server: 198.51.100.99\n    port: 1\n" +
		"  - name: \"到期时间：2027-05-01\"\n    type: socks5\n    server: 198.51.100.99\n    port: 2\n"
	mu.Unlock()
	res, err := coord.SyncSubscription(ctx, "sub-usage", false)
	if err != nil {
		t.Fatalf("resync: %v", err)
	}
	u := res.Subscription.Usage
	if u == nil || u.Source != UsageSourceNodeName || u.RemainingBytes != 50*gib || u.ExpireAt == nil ||
		!u.ExpireAt.Equal(time.Date(2027, 5, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("info-node usage = %+v", u)
	}

	// Nothing reported any more: the last known usage stays (with its own updatedAt).
	mu.Lock()
	feedExtras = ""
	mu.Unlock()
	res, err = coord.SyncSubscription(ctx, "sub-usage", false)
	if err != nil {
		t.Fatalf("resync without usage: %v", err)
	}
	if res.Subscription.Usage == nil || res.Subscription.Usage.RemainingBytes != 50*gib {
		t.Fatalf("usage should be kept: %+v", res.Subscription.Usage)
	}

	// A body that fails to parse still records the header.
	srvBad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Subscription-Userinfo", "upload=7; download=8; total=1024")
		_, _ = w.Write([]byte("<html>not a subscription</html>"))
	}))
	defer srvBad.Close()
	if _, _, err := coord.CreateSubscription(ctx, CreateSubscriptionInput{ID: "sub-bad", Name: "Bad", SourceKind: "url", SourceURL: srvBad.URL, AutoSync: true}); err == nil {
		t.Fatal("expected a parse error")
	}
	bad, _ := store.GetSubscription(ctx, "sub-bad")
	if bad.Usage == nil || bad.Usage.TotalBytes != 1024 || bad.Usage.RemainingBytes != 1009 {
		t.Fatalf("usage of an unparsable feed = %+v", bad.Usage)
	}
}

func TestNodeTrafficSamplingTotalsAndHistory(t *testing.T) {
	t.Parallel()
	rt := &connRuntime{}
	store := NewMemoryNetStore()
	coord := NewCoordinator(CoordinatorOptions{
		Manager:              NewManager(23200, 23250, 1),
		Runtime:              rt,
		Store:                store,
		AllowLoopbackServers: true,
		Logger:               log.New(io.Discard, "", 0),
		GeoTraceURLs:         []string{},
	})
	ctx := context.Background()
	if err := coord.Bootstrap(ctx); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	if _, _, err := coord.CreateSubscription(ctx, CreateSubscriptionInput{
		ID: "sub-traffic", Name: "Traffic", SourceKind: "inline", AutoSync: true,
		SourceURL: "proxies:\n  - name: A\n    type: socks5\n    server: 198.51.100.41\n    port: 1080\n  - name: B\n    type: socks5\n    server: 198.51.100.42\n    port: 1080\n",
	}); err != nil {
		t.Fatalf("CreateSubscription: %v", err)
	}
	nodes := coord.EnrichedNodes()
	a, b := nodes[0].NodeID, nodes[1].NodeID
	if nodes[0].Traffic == nil || *nodes[0].Traffic != (NodeTraffic{}) {
		t.Fatalf("fresh node traffic = %+v", nodes[0].Traffic)
	}
	inbound := clashcore.ListenerName

	// Two connections on A, one on B, plus an unrelated inbound.
	rt.set(
		clashcore.ConnectionStats{ID: "c1", Inbound: inbound(a), Upload: 100, Download: 1000},
		clashcore.ConnectionStats{ID: "c2", Inbound: inbound(a), Upload: 10, Download: 20},
		clashcore.ConnectionStats{ID: "c3", Inbound: inbound(b), Upload: 5, Download: 50},
		clashcore.ConnectionStats{ID: "c4", Inbound: "mixed-in", Upload: 999, Download: 999},
	)
	coord.sampleTraffic()
	// c1 grows, c2 closes (its bytes after the last sample are lost), c3 grows.
	rt.set(
		clashcore.ConnectionStats{ID: "c1", Inbound: inbound(a), Upload: 150, Download: 3000},
		clashcore.ConnectionStats{ID: "c3", Inbound: inbound(b), Upload: 6, Download: 70},
	)
	coord.flushTrafficStats(ctx)

	view, _ := coord.EnrichedNode(a)
	if view.Traffic == nil || view.Traffic.Today != (TrafficCounter{UploadBytes: 160, DownloadBytes: 3020}) ||
		view.Traffic.Last30d != view.Traffic.Today || view.Traffic.Last7d != view.Traffic.Today {
		t.Fatalf("node A traffic = %+v", view.Traffic)
	}
	if v, _ := coord.EnrichedNode(b); v.Traffic.Today != (TrafficCounter{UploadBytes: 6, DownloadBytes: 70}) {
		t.Fatalf("node B traffic = %+v", v.Traffic)
	}

	// Older days only count in the longer windows.
	now := time.Now().UTC()
	_ = store.AddDailyTraffic(ctx, a, now.AddDate(0, 0, -3), 1, 2)
	_ = store.AddDailyTraffic(ctx, a, now.AddDate(0, 0, -20), 4, 8)
	_ = store.AddDailyTraffic(ctx, a, now.AddDate(0, 0, -40), 1000, 1000)
	totals, _ := store.TrafficTotals(ctx, now)
	ta := totals[a]
	if ta.Today.DownloadBytes != 3020 || ta.Last7d.DownloadBytes != 3022 || ta.Last30d.DownloadBytes != 3030 || ta.Last30d.UploadBytes != 165 {
		t.Fatalf("windows = %+v", ta)
	}

	history, fresh, err := coord.NodeTrafficHistory(ctx, a, 7)
	if err != nil || len(history) != 7 {
		t.Fatalf("history = %d days, err %v", len(history), err)
	}
	if history[6].Date != now.Format("2006-01-02") || history[6].DownloadBytes != 3020 ||
		history[3].DownloadBytes != 2 || history[0].DownloadBytes != 0 {
		t.Fatalf("history = %+v", history)
	}
	// Totals are read fresh (direct store writes above bypassed the cache) and refresh it.
	if fresh.Last30d.DownloadBytes != 3030 {
		t.Fatalf("fresh totals = %+v", fresh)
	}
	if v, _ := coord.EnrichedNode(a); v.Traffic.Last30d.DownloadBytes != 3030 {
		t.Fatalf("cache not refreshed: %+v", v.Traffic)
	}
	if h, _, _ := coord.NodeTrafficHistory(ctx, a, 500); len(h) != MaxTrafficHistoryDays {
		t.Fatalf("days are clamped to %d, got %d", MaxTrafficHistoryDays, len(h))
	}
	if _, _, err := coord.NodeTrafficHistory(ctx, "node-missing", 7); err != ErrNodeNotFound {
		t.Fatalf("missing node: %v", err)
	}

	// Nothing new to persist: no write, and a vanished connection leaves no stale sample.
	rt.set()
	coord.flushTrafficStats(ctx)
	coord.trafficMu.Lock()
	leftovers := len(coord.lastConnSamples) + len(coord.pendingTraffic)
	coord.trafficMu.Unlock()
	if leftovers != 0 {
		t.Fatalf("stale traffic state: %d entries", leftovers)
	}
}
