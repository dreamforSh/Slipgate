package clashpool

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestPostgresSubscriptionUsageAndTraffic runs against a real (or PGlite) Postgres when
// SLIPGATE_TEST_NET_PG_URL is set.
func TestPostgresSubscriptionUsageAndTraffic(t *testing.T) {
	url := os.Getenv("SLIPGATE_TEST_NET_PG_URL")
	if url == "" {
		t.Skip("SLIPGATE_TEST_NET_PG_URL not set")
	}
	ctx := context.Background()
	store, err := NewPostgresNetStore(url, "store-pg-usage-secret")
	if err != nil {
		t.Fatalf("NewPostgresNetStore: %v", err)
	}
	defer store.Close()
	for i := 0; i < 2; i++ {
		if err := store.Init(ctx); err != nil {
			t.Fatalf("Init #%d: %v", i+1, err)
		}
	}

	subID := "sub-pgu-" + randomHex(3)
	expire := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)
	updated := time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)
	sub := Subscription{ID: subID, Name: subID, SourceKind: "url", SourceURL: "https://sub.example/x", UserAgent: "ua", Enabled: true, LastSyncStatus: "ok"}
	if err := store.UpsertSubscription(ctx, sub); err != nil {
		t.Fatalf("UpsertSubscription without usage: %v", err)
	}
	defer func() { _ = store.DeleteSubscription(ctx, subID) }()
	got, err := store.GetSubscription(ctx, subID)
	if err != nil || got.Usage != nil {
		t.Fatalf("no usage yet: %+v err=%v", got.Usage, err)
	}

	sub.Usage = &SubscriptionUsage{Source: UsageSourceHeader, UploadBytes: 1, DownloadBytes: 2, TotalBytes: 1 << 40, RemainingBytes: (1 << 40) - 3, ExpireAt: &expire, UpdatedAt: updated}
	if err := store.UpsertSubscription(ctx, sub); err != nil {
		t.Fatalf("UpsertSubscription with usage: %v", err)
	}
	got, _ = store.GetSubscription(ctx, subID)
	if got.Usage == nil || got.Usage.TotalBytes != 1<<40 || got.Usage.RemainingBytes != (1<<40)-3 ||
		got.Usage.ExpireAt == nil || !got.Usage.ExpireAt.Equal(expire) || !got.Usage.UpdatedAt.Equal(updated) {
		t.Fatalf("usage round trip = %+v", got.Usage)
	}
	list, _ := store.ListSubscriptions(ctx)
	found := false
	for _, s := range list {
		if s.ID == subID {
			found = s.Usage != nil && s.Usage.Source == UsageSourceHeader
		}
	}
	if !found {
		t.Fatal("ListSubscriptions lost the usage")
	}

	// Daily traffic windows.
	port := 27000 + int(time.Now().UnixNano()%1000)
	nodeID := subID + "-n"
	if err := store.UpsertNodes(ctx, []Node{{
		ID: nodeID, SubscriptionID: subID, Name: "N", ProxySlotID: nodeID + "-slot", ListenerPort: port,
		SocksUsername: "u", SocksPassword: "p", RawConfig: map[string]any{"type": "socks5"}, Health: HealthUnknown, Enabled: true,
	}}); err != nil {
		t.Fatalf("UpsertNodes: %v", err)
	}
	now := time.Now().UTC()
	for _, row := range []struct {
		daysAgo  int
		up, down int64
	}{{0, 10, 20}, {0, 1, 1}, {3, 100, 200}, {20, 1000, 2000}, {40, 9, 9}} {
		if err := store.AddDailyTraffic(ctx, nodeID, now.AddDate(0, 0, -row.daysAgo), row.up, row.down); err != nil {
			t.Fatalf("AddDailyTraffic: %v", err)
		}
	}
	totals, err := store.TrafficTotals(ctx, now)
	if err != nil {
		t.Fatalf("TrafficTotals: %v", err)
	}
	tt := totals[nodeID]
	if tt.Today != (TrafficCounter{11, 21}) || tt.Last7d != (TrafficCounter{111, 221}) || tt.Last30d != (TrafficCounter{1111, 2221}) {
		t.Fatalf("windows = %+v", tt)
	}
	daily, err := store.NodeTrafficDaily(ctx, nodeID, now.AddDate(0, 0, -29), now)
	if err != nil || len(daily) != 3 || daily[0].DownloadBytes != 2000 || daily[2].Date != now.Format("2006-01-02") || daily[2].UploadBytes != 11 {
		t.Fatalf("daily = %+v err=%v", daily, err)
	}
}
