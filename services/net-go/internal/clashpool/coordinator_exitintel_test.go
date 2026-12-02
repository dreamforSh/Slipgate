package clashpool

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeExits answers exit-intelligence requests per node listener without any network.
type fakeExits struct {
	mu    sync.Mutex
	calls []string // "<socksAddr> <url>"
	// answer returns status and body for a request through the listener at socksAddr.
	answer func(socksAddr string, req *http.Request) (int, string, error)
}

func (f *fakeExits) do(_ context.Context, target DialTarget, req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.calls = append(f.calls, target.SOCKSAddr+" "+req.URL.String())
	f.mu.Unlock()
	status, body, err := f.answer(target.SOCKSAddr, req)
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}, nil
}

func (f *fakeExits) count(substr string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.Contains(c, substr) {
			n++
		}
	}
	return n
}

const exitIntelSub = `
proxies:
  - name: "Plain-A"
    type: socks5
    server: 198.51.100.21
    port: 1080
  - name: "香港 B"
    type: socks5
    server: 198.51.100.22
    port: 1080
  - name: "Plain-C"
    type: socks5
    server: 198.51.100.23
    port: 1080
`

func newExitIntelCoordinator(t *testing.T, exits *fakeExits, probes []PlatformProbe) (*Coordinator, *MemoryNetStore, *mockStealthBridge, map[string]string) {
	t.Helper()
	bridge := &mockStealthBridge{}
	bridge.exitIPToReturn.Store("203.0.113.77")
	store := NewMemoryNetStore()
	coord := NewCoordinator(CoordinatorOptions{
		Manager:              NewManager(23000, 23050, 1),
		Runtime:              &mockRuntime{},
		Store:                store,
		Stealth:              bridge,
		AllowLoopbackServers: true,
		Logger:               log.New(io.Discard, "", 0),
		NodeHTTP:             exits.do,
		GeoTraceURLs:         []string{"https://trace.test/cdn-cgi/trace"},
		PlatformProbes:       probes,
	})
	ctx := context.Background()
	if err := coord.Bootstrap(ctx); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	if _, _, err := coord.CreateSubscription(ctx, CreateSubscriptionInput{
		ID: "sub-intel", Name: "Intel", SourceKind: "inline", SourceURL: exitIntelSub, AutoSync: true,
	}); err != nil {
		t.Fatalf("CreateSubscription: %v", err)
	}
	byName := map[string]string{}
	for _, n := range coord.EnrichedNodes() {
		byName[n.Name] = n.NodeID
	}
	return coord, store, bridge, byName
}

func listenerOf(coord *Coordinator, nodeID string) string {
	n, _ := coord.mgr.GetNode(nodeID)
	return nodeDialTarget(n).SOCKSAddr
}

func TestProbeLooksUpExitCountryThroughEachNode(t *testing.T) {
	t.Parallel()
	exits := &fakeExits{}
	coord, store, bridge, ids := newExitIntelCoordinator(t, exits, []PlatformProbe{})
	listenerA := listenerOf(coord, ids["Plain-A"])
	exits.answer = func(addr string, req *http.Request) (int, string, error) {
		if !strings.Contains(req.URL.Host, "trace.test") {
			return 0, "", errors.New("unexpected host")
		}
		if addr == listenerA {
			return 200, "ip=203.0.113.77\nloc=JP\n", nil
		}
		return 0, "", errors.New("connection reset")
	}
	ctx := context.Background()
	if _, err := coord.ProbeNodes(ctx, nil, true, false); err != nil {
		t.Fatalf("ProbeNodes: %v", err)
	}
	if got := exits.count("trace.test"); got != 3 {
		t.Fatalf("trace lookups = %d, want one per node", got)
	}
	views := map[string]EnrichedNode{}
	for _, n := range coord.EnrichedNodes() {
		views[n.Name] = n
	}
	if a := views["Plain-A"]; a.CountryCode != "JP" || a.CountrySource != CountrySourceExit || a.CountryCheckedAtIso == "" {
		t.Fatalf("node A country = %q/%q (%q)", a.CountryCode, a.CountrySource, a.CountryCheckedAtIso)
	}
	// Failed lookup: the name decides; a nameless guess stays unknown.
	if b := views["香港 B"]; b.CountryCode != "HK" || b.CountrySource != CountrySourceName {
		t.Fatalf("node B country = %q/%q", b.CountryCode, b.CountrySource)
	}
	if c := views["Plain-C"]; c.CountryCode != "" || c.CountrySource != "" {
		t.Fatalf("node C country = %q/%q", c.CountryCode, c.CountrySource)
	}
	stored, _ := store.ListNodes(ctx)
	for _, n := range stored {
		if n.ID == ids["Plain-A"] && (n.ExitCountry != "JP" || n.ExitCountryIP != "203.0.113.77" || n.ExitCountryAt == nil) {
			t.Fatalf("country not persisted: %+v", n)
		}
	}

	// Same exit IP: no new lookup (failed ones wait an hour before retrying).
	if _, err := coord.ProbeNodes(ctx, nil, true, false); err != nil {
		t.Fatalf("second ProbeNodes: %v", err)
	}
	if got := exits.count("trace.test"); got != 3 {
		t.Fatalf("trace lookups after re-probe = %d, want still 3", got)
	}

	// A new exit IP is looked up again even while the drift is unconfirmed.
	bridge.exitIPToReturn.Store("203.0.113.88")
	exits.answer = func(addr string, req *http.Request) (int, string, error) {
		return 200, "loc=SG\n", nil
	}
	if _, err := coord.ProbeNodes(ctx, []string{ids["Plain-A"]}, true, false); err != nil {
		t.Fatalf("drift ProbeNodes: %v", err)
	}
	a, _ := coord.EnrichedNode(ids["Plain-A"])
	if !a.DriftUnconfirmed || a.CountryCode != "SG" {
		t.Fatalf("after drift: drift=%v country=%q", a.DriftUnconfirmed, a.CountryCode)
	}
}

func TestCheckPlatformsStoresResultsPerNodeAndSkipsInactiveOnes(t *testing.T) {
	t.Parallel()
	exits := &fakeExits{}
	probes := []PlatformProbe{
		{
			Platform: "alpha",
			Steps: []PlatformProbeStep{{
				URL: "https://alpha.test/v1/models",
				Classify: func(r ProbeResponse) (PlatformStatus, string, bool) {
					if r.StatusCode == http.StatusUnauthorized {
						return PlatformAvailable, "api_reachable", true
					}
					if strings.Contains(r.Body, "unsupported_country") {
						return PlatformRestricted, "unsupported_country", true
					}
					return PlatformUnknown, unexpected(r), false
				},
			}},
		},
		{
			Platform: "beta",
			Steps: []PlatformProbeStep{{
				URL:      "https://beta.test/",
				Classify: func(r ProbeResponse) (PlatformStatus, string, bool) { return PlatformUnknown, unexpected(r), false },
			}},
			UnsupportedCountries: countrySet("HK"),
		},
	}
	coord, store, _, ids := newExitIntelCoordinator(t, exits, probes)
	listenerA, listenerB := listenerOf(coord, ids["Plain-A"]), listenerOf(coord, ids["香港 B"])
	exits.answer = func(addr string, req *http.Request) (int, string, error) {
		switch {
		case strings.Contains(req.URL.Host, "trace.test"):
			return 200, "loc=HK\n", nil
		case addr == listenerA && req.URL.Host == "alpha.test":
			return 401, `{"error":{"code":"invalid_api_key"}}`, nil
		case addr == listenerB && req.URL.Host == "alpha.test":
			return 403, `{"error":{"code":"unsupported_country_region_territory"}}`, nil
		case req.URL.Host == "beta.test":
			return 502, "bad gateway", nil
		}
		return 0, "", errors.New("connection reset")
	}
	ctx := context.Background()
	// B gets its exit country (HK) from the probe; the beta probe falls back to the country list.
	if _, err := coord.ProbeNodes(ctx, []string{ids["香港 B"]}, true, false); err != nil {
		t.Fatalf("ProbeNodes: %v", err)
	}
	if _, err := coord.SetNodeEnabled(ctx, ids["Plain-C"], false); err != nil {
		t.Fatalf("SetNodeEnabled: %v", err)
	}

	outcomes, err := coord.CheckPlatforms(ctx, []string{ids["Plain-A"], ids["香港 B"], ids["Plain-C"]})
	if err != nil {
		t.Fatalf("CheckPlatforms: %v", err)
	}
	byNode := map[string]PlatformCheckOutcome{}
	for _, o := range outcomes {
		byNode[o.NodeID] = o
	}
	statusOf := func(o PlatformCheckOutcome, platform string) PlatformCheck {
		for _, c := range o.Checks {
			if c.Platform == platform {
				return c
			}
		}
		t.Fatalf("no %s check in %+v", platform, o)
		return PlatformCheck{}
	}
	a, b, c := byNode[ids["Plain-A"]], byNode[ids["香港 B"]], byNode[ids["Plain-C"]]
	if got := statusOf(a, "alpha"); got.Status != PlatformAvailable || got.Reason != "api_reachable" || got.HTTPStatus != 401 {
		t.Fatalf("A alpha = %+v", got)
	}
	if got := statusOf(a, "beta"); got.Status != PlatformUnknown || got.Reason != "server_error:502" {
		t.Fatalf("A beta (no country known) = %+v", got)
	}
	if got := statusOf(b, "alpha"); got.Status != PlatformRestricted || got.Reason != "unsupported_country" {
		t.Fatalf("B alpha = %+v", got)
	}
	if got := statusOf(b, "beta"); got.Status != PlatformRestricted || got.Reason != "country_list:HK" {
		t.Fatalf("B beta = %+v", got)
	}
	if got := statusOf(b, "alpha"); got.ExitIP != "203.0.113.77" || got.CheckedAt.IsZero() {
		t.Fatalf("B alpha metadata = %+v", got)
	}
	if c.Skipped != "node_disabled" || len(c.Checks) != 0 {
		t.Fatalf("disabled node outcome = %+v", c)
	}

	// Persisted, and visible in the overview.
	stored, _ := store.ListNodes(ctx)
	for _, n := range stored {
		if n.ID == ids["Plain-A"] && len(n.PlatformChecks) != 2 {
			t.Fatalf("A checks not persisted: %+v", n.PlatformChecks)
		}
		if n.ID == ids["Plain-C"] && len(n.PlatformChecks) != 0 {
			t.Fatalf("skipped node got checks: %+v", n.PlatformChecks)
		}
	}
	view, _ := coord.EnrichedNode(ids["Plain-A"])
	if len(view.PlatformChecks) != 2 || view.PlatformChecks[0].Platform != "alpha" {
		t.Fatalf("overview checks = %+v", view.PlatformChecks)
	}
	ov, _ := coord.Overview(ctx)
	if strings.Join(ov.Policy.Platforms, ",") != "alpha,beta" {
		t.Fatalf("policy platforms = %v", ov.Policy.Platforms)
	}

	// No node ids = every enabled node; the disabled one is not even listed.
	all, err := coord.CheckPlatforms(ctx, nil)
	if err != nil || len(all) != 2 {
		t.Fatalf("CheckPlatforms(all) = %d outcomes, err=%v", len(all), err)
	}
}

func TestScheduledPlatformChecksRun(t *testing.T) {
	t.Parallel()
	exits := &fakeExits{answer: func(string, *http.Request) (int, string, error) { return 401, "", nil }}
	probes := []PlatformProbe{{
		Platform: "alpha",
		Steps: []PlatformProbeStep{{
			URL:      "https://alpha.test/",
			Classify: func(ProbeResponse) (PlatformStatus, string, bool) { return PlatformAvailable, "api_reachable", true },
		}},
	}}
	coord, _, _, _ := newExitIntelCoordinator(t, exits, probes)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go coord.runScheduledPlatformChecks(ctx, 20*time.Millisecond)
	deadline := time.Now().Add(3 * time.Second)
	for exits.count("alpha.test") < 6 { // two rounds over three nodes
		if time.Now().After(deadline) {
			t.Fatalf("scheduled checks did not run twice (calls=%d)", exits.count("alpha.test"))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestUpdateNodeAppliesAndPersistsSettings(t *testing.T) {
	t.Parallel()
	exits := &fakeExits{answer: func(string, *http.Request) (int, string, error) { return 0, "", errors.New("offline") }}
	coord, store, _, ids := newExitIntelCoordinator(t, exits, []PlatformProbe{})
	ctx := context.Background()
	if _, err := coord.ProbeNodes(ctx, nil, true, false); err != nil {
		t.Fatalf("ProbeNodes: %v", err)
	}
	a := ids["Plain-A"]
	three, unlimited, hidden := 3, UnlimitedAccounts, true
	if _, err := coord.UpdateNode(ctx, a, NodePatch{MaxAccounts: &three, Hidden: &hidden}); err != nil {
		t.Fatalf("UpdateNode: %v", err)
	}
	view, _ := coord.EnrichedNode(a)
	if view.MaxAccounts != 3 || view.CapacityMode != CapacityModeLimit || !view.Hidden || view.FreeSlots != 3 {
		t.Fatalf("view after patch = %+v", view)
	}
	stored, _ := store.ListNodes(ctx)
	for _, n := range stored {
		if n.ID == a && (n.MaxAccounts != 3 || !n.Hidden) {
			t.Fatalf("settings not persisted: %+v", n)
		}
	}

	// Hidden nodes refuse new bindings through the coordinator too.
	if _, err := coord.BindAccount(ctx, "acc-1", a, "", false); !errors.Is(err, ErrNodeHidden) {
		t.Fatalf("bind on hidden node: want ErrNodeHidden, got %v", err)
	}
	shown := false
	if _, err := coord.UpdateNode(ctx, a, NodePatch{Hidden: &shown, MaxAccounts: &unlimited}); err != nil {
		t.Fatalf("UpdateNode: %v", err)
	}
	for i := 0; i < 4; i++ {
		if _, err := coord.BindAccount(ctx, "acc-"+string(rune('a'+i)), a, "", false); err != nil {
			t.Fatalf("bind %d on unlimited node: %v", i, err)
		}
	}
	view, _ = coord.EnrichedNode(a)
	if view.CapacityMode != CapacityModeUnlimited || view.MaxAccounts != 0 || view.FreeSlots != -1 || view.BoundAccounts != 4 {
		t.Fatalf("unlimited view = %+v", view)
	}

	// A refused capacity leaves the rest of the patch unapplied.
	two := 2
	if _, err := coord.UpdateNode(ctx, a, NodePatch{MaxAccounts: &two, Hidden: &hidden}); !errors.Is(err, ErrCapacityBelowOccupancy) {
		t.Fatalf("cap below occupancy: want ErrCapacityBelowOccupancy, got %v", err)
	}
	if view, _ = coord.EnrichedNode(a); view.Hidden || view.CapacityMode != CapacityModeUnlimited {
		t.Fatalf("refused patch leaked: %+v", view)
	}

	disabled := false
	node, err := coord.UpdateNode(ctx, a, NodePatch{Enabled: &disabled})
	if err != nil || node.Enabled {
		t.Fatalf("disable via patch: node=%+v err=%v", node, err)
	}
	if _, err := coord.UpdateNode(ctx, "missing", NodePatch{Enabled: &disabled}); !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("missing node: want ErrNodeNotFound, got %v", err)
	}
}
