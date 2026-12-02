package clashpool

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestPostgresNodeSettingsAndExitIntel runs against a real (or PGlite) Postgres when
// SLIPGATE_TEST_NET_PG_URL is set, e.g. postgres://postgres@127.0.0.1:55432/postgres?sslmode=disable.
func TestPostgresNodeSettingsAndExitIntel(t *testing.T) {
	url := os.Getenv("SLIPGATE_TEST_NET_PG_URL")
	if url == "" {
		t.Skip("SLIPGATE_TEST_NET_PG_URL not set")
	}
	ctx := context.Background()
	store, err := NewPostgresNetStore(url, "store-pg-test-secret")
	if err != nil {
		t.Fatalf("NewPostgresNetStore: %v", err)
	}
	defer store.Close()
	// Init twice: the DDL (including migration 0007's columns and constraint) is idempotent.
	for i := 0; i < 2; i++ {
		if err := store.Init(ctx); err != nil {
			t.Fatalf("Init #%d: %v", i+1, err)
		}
	}

	subID := "sub-pg-" + randomHex(3)
	if err := store.UpsertSubscription(ctx, Subscription{ID: subID, Name: subID, SourceKind: "inline", SourceURL: "proxies: []", UserAgent: "ua", Enabled: true, LastSyncStatus: "ok"}); err != nil {
		t.Fatalf("UpsertSubscription: %v", err)
	}
	defer func() { _ = store.DeleteSubscription(ctx, subID) }()

	checkedAt := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	countryAt := checkedAt.Add(-time.Hour)
	port := 26000 + int(time.Now().UnixNano()%1000)
	nodes := []Node{
		{
			ID: subID + "-a", SubscriptionID: subID, Name: "A", ProxySlotID: subID + "-slot-a", ListenerPort: port,
			SocksUsername: "u", SocksPassword: "p", RawConfig: map[string]any{"type": "socks5"},
			ExitIP: "203.0.113.10", Health: HealthHealthy, Enabled: true,
			MaxAccounts: 5, Hidden: true, ExitCountry: "JP", ExitCountryIP: "203.0.113.10", ExitCountryAt: &countryAt,
			PlatformChecks: []PlatformCheck{{Platform: PlatformOpenAI, Status: PlatformAvailable, Reason: "api_reachable", HTTPStatus: 401, ExitIP: "203.0.113.10", CheckedAt: checkedAt}},
		},
		{
			ID: subID + "-b", SubscriptionID: subID, Name: "B", ProxySlotID: subID + "-slot-b", ListenerPort: port + 1,
			SocksUsername: "u", SocksPassword: "p", RawConfig: map[string]any{"type": "socks5"},
			Health: HealthUnknown, Enabled: true,
		},
	}
	if err := store.UpsertNodes(ctx, nodes); err != nil {
		t.Fatalf("UpsertNodes: %v", err)
	}
	byID := func() map[string]Node {
		t.Helper()
		list, err := store.ListNodes(ctx)
		if err != nil {
			t.Fatalf("ListNodes: %v", err)
		}
		out := map[string]Node{}
		for _, n := range list {
			out[n.ID] = n
		}
		return out
	}
	got := byID()
	a, b := got[subID+"-a"], got[subID+"-b"]
	if a.MaxAccounts != 5 || !a.Hidden || a.ExitCountry != "JP" || a.ExitCountryIP != "203.0.113.10" ||
		a.ExitCountryAt == nil || !a.ExitCountryAt.Equal(countryAt) {
		t.Fatalf("inserted settings/geo of A = %+v", a)
	}
	if len(a.PlatformChecks) != 1 || a.PlatformChecks[0].Status != PlatformAvailable || a.PlatformChecks[0].HTTPStatus != 401 ||
		!a.PlatformChecks[0].CheckedAt.Equal(checkedAt) {
		t.Fatalf("inserted platform checks of A = %+v", a.PlatformChecks)
	}
	if b.MaxAccounts != 0 || b.Hidden || b.ExitCountry != "" || b.ExitCountryAt != nil || len(b.PlatformChecks) != 0 {
		t.Fatalf("defaults of B = %+v", b)
	}

	// Targeted writers.
	b.MaxAccounts, b.Hidden = UnlimitedAccounts, true
	if err := store.UpdateNodeSettings(ctx, b); err != nil {
		t.Fatalf("UpdateNodeSettings: %v", err)
	}
	b.ExitCountry, b.ExitCountryIP, b.ExitCountryAt = "SG", "198.51.100.9", &checkedAt
	if err := store.UpdateNodeExitCountry(ctx, b); err != nil {
		t.Fatalf("UpdateNodeExitCountry: %v", err)
	}
	b.PlatformChecks = []PlatformCheck{
		{Platform: PlatformAnthropic, Status: PlatformRestricted, Reason: "request_not_allowed", HTTPStatus: 403, CheckedAt: checkedAt},
		{Platform: PlatformGemini, Status: PlatformUnknown, Reason: "network: timeout", CheckedAt: checkedAt},
	}
	if err := store.UpdateNodePlatformChecks(ctx, b); err != nil {
		t.Fatalf("UpdateNodePlatformChecks: %v", err)
	}
	got = byID()
	b = got[subID+"-b"]
	if b.MaxAccounts != UnlimitedAccounts || !b.Hidden || b.ExitCountry != "SG" || len(b.PlatformChecks) != 2 ||
		b.PlatformChecks[0].Reason != "request_not_allowed" {
		t.Fatalf("targeted updates of B = %+v", b)
	}

	// A subscription resync re-upserts the nodes with stale settings: stored ones must win.
	stale := nodes
	stale[0].MaxAccounts, stale[0].Hidden, stale[0].ExitCountry, stale[0].PlatformChecks = 0, false, "", nil
	stale[1].MaxAccounts, stale[1].Hidden = 0, false
	stale[0].LatencyMS = 77
	if err := store.UpsertNodes(ctx, stale); err != nil {
		t.Fatalf("UpsertNodes (resync): %v", err)
	}
	got = byID()
	if a := got[subID+"-a"]; a.MaxAccounts != 5 || !a.Hidden || a.ExitCountry != "JP" || len(a.PlatformChecks) != 1 || a.LatencyMS != 77 {
		t.Fatalf("resync clobbered A: %+v", a)
	}
	if b := got[subID+"-b"]; b.MaxAccounts != UnlimitedAccounts || !b.Hidden {
		t.Fatalf("resync clobbered B: %+v", b)
	}

	// The CHECK constraint rejects nonsense capacities written behind the manager's back.
	b.MaxAccounts = -7
	if err := store.UpdateNodeSettings(ctx, b); err == nil {
		t.Fatal("max_accounts = -7 should violate clash_nodes_max_accounts_check")
	}
}
