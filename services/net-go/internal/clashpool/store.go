package clashpool

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	_ "github.com/lib/pq"
)

var (
	ErrSubscriptionNotFound = errors.New("clashpool: subscription not found")
	ErrProfileNotFound      = errors.New("clashpool: TLS profile not found")
)

// Subscription describes a configured Clash proxy source (URL or inline YAML/URI payload).
type Subscription struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	SourceKind     string     `json:"sourceKind"` // "url" | "inline"
	SourceURL      string     `json:"sourceUrl,omitempty"`
	UserAgent      string     `json:"userAgent"`
	ExcludeRegex   string     `json:"excludeRegex"`
	Enabled        bool       `json:"enabled"`
	LastSyncAt     *time.Time `json:"lastSyncAt"`
	LastSyncStatus string     `json:"lastSyncStatus"`
	LastNodeCount  int        `json:"lastNodeCount"`
	CreatedAt      time.Time  `json:"createdAt"`
	// Usage is the provider-reported traffic and expiry, kept from the last fetch that reported
	// it (nil until one did). Never mutate it in place: assign a fresh value.
	Usage *SubscriptionUsage `json:"usage,omitempty"`
}

func cloneSubscription(s Subscription) Subscription {
	s.LastSyncAt = cloneTime(s.LastSyncAt)
	s.Usage = s.Usage.clone()
	return s
}

// TrafficCounter is upload / download bytes over some period.
type TrafficCounter struct {
	UploadBytes   int64 `json:"uploadBytes"`
	DownloadBytes int64 `json:"downloadBytes"`
}

func (t *TrafficCounter) add(up, down int64) {
	t.UploadBytes += up
	t.DownloadBytes += down
}

// NodeTraffic sums a node's traffic over the current UTC day, the last 7 and the last 30 days.
type NodeTraffic struct {
	Today   TrafficCounter `json:"today"`
	Last7d  TrafficCounter `json:"last7d"`
	Last30d TrafficCounter `json:"last30d"`
}

// DailyTraffic is one node's traffic on one UTC day (YYYY-MM-DD).
type DailyTraffic struct {
	Date          string `json:"date"`
	UploadBytes   int64  `json:"uploadBytes"`
	DownloadBytes int64  `json:"downloadBytes"`
}

// NetStore persists net.* schema entities exclusively owned by slipgate-net (Go).
type NetStore interface {
	Init(ctx context.Context) error
	ListSubscriptions(ctx context.Context) ([]Subscription, error)
	GetSubscription(ctx context.Context, subID string) (Subscription, error)
	UpsertSubscription(ctx context.Context, sub Subscription) error
	DeleteSubscription(ctx context.Context, subID string) error
	ListNodes(ctx context.Context) ([]Node, error)
	// UpsertNodes inserts new nodes and refreshes feed/runtime columns of existing ones; the admin
	// settings, exit country and platform checks of existing nodes are left to their own writers.
	UpsertNodes(ctx context.Context, nodes []Node) error
	UpdateNodeRuntime(ctx context.Context, n Node) error
	// UpdateNodeSettings persists the admin settings (hidden, max accounts) of n.
	UpdateNodeSettings(ctx context.Context, n Node) error
	// UpdateNodeExitCountry persists n's exit country lookup.
	UpdateNodeExitCountry(ctx context.Context, n Node) error
	// UpdateNodePlatformChecks persists n's platform availability results.
	UpdateNodePlatformChecks(ctx context.Context, n Node) error
	ListTLSProfiles(ctx context.Context) ([]TLSProfile, error)
	UpsertTLSProfile(ctx context.Context, p TLSProfile) error
	DeleteTLSProfile(ctx context.Context, profileID string) error
	ListBindings(ctx context.Context) ([]AccountBindingRecord, error)
	UpsertBinding(ctx context.Context, b AccountBindingRecord) error
	DeleteBinding(ctx context.Context, accountID string) error
	AddDailyTraffic(ctx context.Context, nodeID string, statDate time.Time, upDelta, downDelta int64) error
	// TrafficTotals sums each node's daily traffic for the UTC day of today, the 7 and the 30
	// days ending with it.
	TrafficTotals(ctx context.Context, today time.Time) (map[string]NodeTraffic, error)
	// NodeTrafficDaily lists a node's daily traffic from..to (UTC days, inclusive), oldest
	// first; days without traffic are left out.
	NodeTrafficDaily(ctx context.Context, nodeID string, from, to time.Time) ([]DailyTraffic, error)
	Close() error
}

// trafficWindows returns the first UTC day of the 7- and 30-day windows ending with today.
func trafficWindows(today time.Time) (day, from7, from30 string) {
	t := today.UTC()
	return t.Format("2006-01-02"), t.AddDate(0, 0, -6).Format("2006-01-02"), t.AddDate(0, 0, -29).Format("2006-01-02")
}

// -----------------------------------------------------------------------------
// Encrypted Vault Helpers (AES-256-GCM matching net.* BYTEA columns)
// -----------------------------------------------------------------------------

type vaultCipher struct {
	aead cipher.AEAD
}

func newVaultCipher(secret string) (*vaultCipher, error) {
	if strings.TrimSpace(secret) == "" {
		secret = "slipgate-dev-vault-secret-change-in-prod"
	}
	key := sha256.Sum256([]byte(secret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &vaultCipher{aead: aead}, nil
}

func (v *vaultCipher) encrypt(plain []byte) ([]byte, error) {
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return v.aead.Seal(nonce, nonce, plain, nil), nil
}

func (v *vaultCipher) decrypt(blob []byte) ([]byte, error) {
	ns := v.aead.NonceSize()
	if len(blob) < ns {
		return nil, errors.New("clashpool: ciphertext shorter than nonce")
	}
	return v.aead.Open(nil, blob[:ns], blob[ns:], nil)
}

// -----------------------------------------------------------------------------
// In-Memory Store (tests & standalone dev/container without Postgres)
// -----------------------------------------------------------------------------

type MemoryNetStore struct {
	mu       sync.RWMutex
	subs     map[string]Subscription
	nodes    map[string]Node
	profiles map[string]TLSProfile
	bindings map[string]AccountBindingRecord
	traffic  map[string][2]int64
}

func NewMemoryNetStore() *MemoryNetStore {
	return &MemoryNetStore{
		subs:     make(map[string]Subscription),
		nodes:    make(map[string]Node),
		profiles: make(map[string]TLSProfile),
		bindings: make(map[string]AccountBindingRecord),
		traffic:  make(map[string][2]int64),
	}
}

func (m *MemoryNetStore) Init(context.Context) error { return nil }
func (m *MemoryNetStore) Close() error              { return nil }

func (m *MemoryNetStore) ListSubscriptions(context.Context) ([]Subscription, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Subscription, 0, len(m.subs))
	for _, s := range m.subs {
		out = append(out, cloneSubscription(s))
	}
	slices.SortFunc(out, func(a, b Subscription) int {
		return strings.Compare(a.CreatedAt.Format(time.RFC3339Nano), b.CreatedAt.Format(time.RFC3339Nano))
	})
	return out, nil
}

func (m *MemoryNetStore) GetSubscription(_ context.Context, subID string) (Subscription, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.subs[subID]
	if !ok {
		return Subscription{}, ErrSubscriptionNotFound
	}
	return cloneSubscription(s), nil
}

func (m *MemoryNetStore) UpsertSubscription(_ context.Context, sub Subscription) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.subs[sub.ID]; ok {
		if sub.CreatedAt.IsZero() {
			sub.CreatedAt = existing.CreatedAt
		}
	}
	if sub.CreatedAt.IsZero() {
		sub.CreatedAt = time.Now().UTC()
	}
	m.subs[sub.ID] = cloneSubscription(sub)
	return nil
}

func (m *MemoryNetStore) DeleteSubscription(_ context.Context, subID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.subs[subID]; !ok {
		return ErrSubscriptionNotFound
	}
	delete(m.subs, subID)
	removedNodes := make(map[string]struct{})
	for id, n := range m.nodes {
		if n.SubscriptionID == subID {
			removedNodes[id] = struct{}{}
			delete(m.nodes, id)
		}
	}
	for accID, b := range m.bindings {
		if _, gone := removedNodes[b.NodeID]; gone {
			delete(m.bindings, accID)
		}
	}
	return nil
}

func (m *MemoryNetStore) ListNodes(context.Context) ([]Node, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Node, 0, len(m.nodes))
	for _, n := range m.nodes {
		out = append(out, cloneNode(n))
	}
	slices.SortFunc(out, func(a, b Node) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

func (m *MemoryNetStore) UpsertNodes(_ context.Context, nodes []Node) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, n := range nodes {
		c := cloneNode(n)
		if existing, ok := m.nodes[n.ID]; ok {
			// Same contract as PostgresNetStore: settings and exit intelligence keep their stored values.
			c.MaxAccounts = existing.MaxAccounts
			c.Hidden = existing.Hidden
			c.ExitCountry = existing.ExitCountry
			c.ExitCountryIP = existing.ExitCountryIP
			c.ExitCountryAt = cloneTime(existing.ExitCountryAt)
			c.PlatformChecks = slices.Clone(existing.PlatformChecks)
		}
		m.nodes[n.ID] = c
	}
	return nil
}

func (m *MemoryNetStore) UpdateNodeSettings(_ context.Context, n Node) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.nodes[n.ID]
	if !ok {
		return ErrNodeNotFound
	}
	existing.MaxAccounts = n.MaxAccounts
	existing.Hidden = n.Hidden
	m.nodes[n.ID] = existing
	return nil
}

func (m *MemoryNetStore) UpdateNodeExitCountry(_ context.Context, n Node) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.nodes[n.ID]
	if !ok {
		return ErrNodeNotFound
	}
	existing.ExitCountry = n.ExitCountry
	existing.ExitCountryIP = n.ExitCountryIP
	existing.ExitCountryAt = cloneTime(n.ExitCountryAt)
	m.nodes[n.ID] = existing
	return nil
}

func (m *MemoryNetStore) UpdateNodePlatformChecks(_ context.Context, n Node) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.nodes[n.ID]
	if !ok {
		return ErrNodeNotFound
	}
	existing.PlatformChecks = slices.Clone(n.PlatformChecks)
	m.nodes[n.ID] = existing
	return nil
}

func (m *MemoryNetStore) UpdateNodeRuntime(_ context.Context, n Node) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.nodes[n.ID]
	if !ok {
		return ErrNodeNotFound
	}
	existing.ExitIP = n.ExitIP
	existing.LatencyMS = n.LatencyMS
	existing.Health = n.Health
	existing.ConsecutiveFails = n.ConsecutiveFails
	existing.ConsecutivePass = n.ConsecutivePass
	existing.DriftUnconfirmed = n.DriftUnconfirmed
	existing.Enabled = n.Enabled
	existing.LastError = n.LastError
	if n.LastProbedAt != nil {
		t := *n.LastProbedAt
		existing.LastProbedAt = &t
	}
	m.nodes[n.ID] = existing
	return nil
}

func (m *MemoryNetStore) ListTLSProfiles(context.Context) ([]TLSProfile, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]TLSProfile, 0, len(m.profiles))
	for _, p := range m.profiles {
		out = append(out, p.Clone())
	}
	slices.SortFunc(out, func(a, b TLSProfile) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

func (m *MemoryNetStore) UpsertTLSProfile(_ context.Context, p TLSProfile) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.profiles[p.ID] = p.Clone()
	return nil
}

func (m *MemoryNetStore) DeleteTLSProfile(_ context.Context, profileID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.profiles[profileID]; !ok {
		return ErrProfileNotFound
	}
	delete(m.profiles, profileID)
	return nil
}

func (m *MemoryNetStore) ListBindings(context.Context) ([]AccountBindingRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]AccountBindingRecord, 0, len(m.bindings))
	for _, b := range m.bindings {
		out = append(out, b)
	}
	return out, nil
}

func (m *MemoryNetStore) UpsertBinding(_ context.Context, b AccountBindingRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bindings[b.AccountID] = b
	return nil
}

func (m *MemoryNetStore) DeleteBinding(_ context.Context, accountID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.bindings, accountID)
	return nil
}

func (m *MemoryNetStore) AddDailyTraffic(_ context.Context, nodeID string, statDate time.Time, upDelta, downDelta int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := nodeID + "|" + statDate.UTC().Format("2006-01-02")
	cur := m.traffic[key]
	cur[0] += upDelta
	cur[1] += downDelta
	m.traffic[key] = cur
	return nil
}

func (m *MemoryNetStore) TrafficTotals(_ context.Context, today time.Time) (map[string]NodeTraffic, error) {
	day, from7, from30 := trafficWindows(today)
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]NodeTraffic)
	for key, v := range m.traffic {
		nodeID, date, ok := strings.Cut(key, "|")
		if !ok || date < from30 || date > day {
			continue
		}
		t := out[nodeID]
		t.Last30d.add(v[0], v[1])
		if date >= from7 {
			t.Last7d.add(v[0], v[1])
		}
		if date == day {
			t.Today.add(v[0], v[1])
		}
		out[nodeID] = t
	}
	return out, nil
}

func (m *MemoryNetStore) NodeTrafficDaily(_ context.Context, nodeID string, from, to time.Time) ([]DailyTraffic, error) {
	lo, hi := from.UTC().Format("2006-01-02"), to.UTC().Format("2006-01-02")
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []DailyTraffic
	for key, v := range m.traffic {
		id, date, ok := strings.Cut(key, "|")
		if !ok || id != nodeID || date < lo || date > hi {
			continue
		}
		out = append(out, DailyTraffic{Date: date, UploadBytes: v[0], DownloadBytes: v[1]})
	}
	slices.SortFunc(out, func(a, b DailyTraffic) int { return strings.Compare(a.Date, b.Date) })
	return out, nil
}

// -----------------------------------------------------------------------------
// PostgreSQL Store (Single-Writer net.* Schema)
// -----------------------------------------------------------------------------

type PostgresNetStore struct {
	db    *sql.DB
	vault *vaultCipher
}

func NewPostgresNetStore(databaseURL, vaultSecret string) (*PostgresNetStore, error) {
	db, err := sql.Open("postgres", databaseURL)
	if err != nil {
		return nil, fmt.Errorf("clashpool: open postgres: %w", err)
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(4)
	db.SetConnMaxLifetime(15 * time.Minute)

	vault, err := newVaultCipher(vaultSecret)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &PostgresNetStore{db: db, vault: vault}, nil
}

func (p *PostgresNetStore) Close() error {
	if p.db != nil {
		return p.db.Close()
	}
	return nil
}

func (p *PostgresNetStore) Init(ctx context.Context) error {
	if err := p.db.PingContext(ctx); err != nil {
		return fmt.Errorf("clashpool: postgres ping failed: %w", err)
	}
	ddl := `
CREATE SCHEMA IF NOT EXISTS net;

CREATE TABLE IF NOT EXISTS net.clash_subscriptions (
    id                  TEXT PRIMARY KEY,
    name                TEXT NOT NULL UNIQUE,
    source_url_enc      BYTEA NOT NULL,
    source_kind         TEXT NOT NULL DEFAULT 'url',
    user_agent          TEXT NOT NULL DEFAULT 'clash.meta',
    exclude_regex       TEXT NOT NULL DEFAULT '剩余流量|到期时间|官网',
    enabled             BOOLEAN NOT NULL DEFAULT TRUE,
    last_sync_at        TIMESTAMPTZ,
    last_sync_status    TEXT NOT NULL DEFAULT 'pending',
    last_node_count     INTEGER NOT NULL DEFAULT 0,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

ALTER TABLE net.clash_subscriptions
    ADD COLUMN IF NOT EXISTS source_kind TEXT NOT NULL DEFAULT 'url';

-- migrations/net/0008_clash_subscription_usage.sql
ALTER TABLE net.clash_subscriptions
    ADD COLUMN IF NOT EXISTS usage_info JSONB;

CREATE TABLE IF NOT EXISTS net.clash_nodes (
    id                  TEXT PRIMARY KEY,
    subscription_id     TEXT NOT NULL REFERENCES net.clash_subscriptions(id) ON DELETE CASCADE,
    node_name           TEXT NOT NULL,
    proxy_slot_id       TEXT NOT NULL UNIQUE,
    listener_port       INTEGER NOT NULL UNIQUE,
    socks_username      TEXT NOT NULL,
    socks_password_enc  BYTEA NOT NULL,
    raw_config_enc      BYTEA NOT NULL,
    proxy_type          TEXT NOT NULL DEFAULT '',
    server              TEXT NOT NULL DEFAULT '',
    server_port         INTEGER NOT NULL DEFAULT 0,
    exit_ip             INET,
    latency_ms          INTEGER,
    health_status       TEXT NOT NULL DEFAULT 'unknown',
    consecutive_fails   INTEGER NOT NULL DEFAULT 0,
    consecutive_passes  INTEGER NOT NULL DEFAULT 0,
    drift_unconfirmed   BOOLEAN NOT NULL DEFAULT FALSE,
    enabled             BOOLEAN NOT NULL DEFAULT TRUE,
    last_probed_at      TIMESTAMPTZ,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

ALTER TABLE net.clash_nodes
    ADD COLUMN IF NOT EXISTS proxy_type TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS server TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS server_port INTEGER NOT NULL DEFAULT 0;

-- migrations/net/0007_clash_node_capacity_geo_platforms.sql
ALTER TABLE net.clash_nodes
    ADD COLUMN IF NOT EXISTS max_accounts INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS hidden BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS exit_country TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS exit_country_ip TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS exit_country_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS platform_checks JSONB NOT NULL DEFAULT '[]'::jsonb;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'clash_nodes_max_accounts_check' AND conrelid = 'net.clash_nodes'::regclass
    ) THEN
        ALTER TABLE net.clash_nodes
            ADD CONSTRAINT clash_nodes_max_accounts_check CHECK (max_accounts >= -1);
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS net.tls_profiles (
    id                   TEXT PRIMARY KEY,
    name                 TEXT NOT NULL UNIQUE,
    description          TEXT NOT NULL DEFAULT '',
    client_hello_preset  TEXT NOT NULL DEFAULT 'chrome_auto',
    ja3_fingerprint      TEXT,
    ja4_fingerprint      TEXT,
    alpn_protocols       JSONB NOT NULL DEFAULT '["h2","http/1.1"]'::jsonb,
    h2_settings          JSONB NOT NULL DEFAULT '{}'::jsonb,
    user_agent_template  TEXT,
    enable_grease        BOOLEAN NOT NULL DEFAULT FALSE,
    cipher_suites        JSONB NOT NULL DEFAULT '[]'::jsonb,
    curves               JSONB NOT NULL DEFAULT '[]'::jsonb,
    point_formats        JSONB NOT NULL DEFAULT '[]'::jsonb,
    signature_algorithms JSONB NOT NULL DEFAULT '[]'::jsonb,
    supported_versions   JSONB NOT NULL DEFAULT '[]'::jsonb,
    key_share_groups     JSONB NOT NULL DEFAULT '[]'::jsonb,
    psk_modes            JSONB NOT NULL DEFAULT '[]'::jsonb,
    extensions           JSONB NOT NULL DEFAULT '[]'::jsonb,
    os_hint              TEXT NOT NULL DEFAULT '',
    built_in             BOOLEAN NOT NULL DEFAULT FALSE,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

ALTER TABLE net.tls_profiles
    ADD COLUMN IF NOT EXISTS client_hello_preset TEXT NOT NULL DEFAULT 'chrome_auto',
    ADD COLUMN IF NOT EXISTS built_in BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS description TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS enable_grease BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS cipher_suites JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS curves JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS point_formats JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS signature_algorithms JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS supported_versions JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS key_share_groups JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS psk_modes JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS extensions JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS os_hint TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW();

CREATE TABLE IF NOT EXISTS net.proxy_bindings (
    account_id          TEXT PRIMARY KEY,
    node_id             TEXT NOT NULL REFERENCES net.clash_nodes(id) ON DELETE RESTRICT,
    utls_profile_id     TEXT REFERENCES net.tls_profiles(id) ON DELETE SET NULL,
    is_shadow_follower  BOOLEAN NOT NULL DEFAULT FALSE,
    bound_exit_ip       INET,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS net.node_traffic_daily (
    node_id             TEXT NOT NULL REFERENCES net.clash_nodes(id) ON DELETE CASCADE,
    stat_date           DATE NOT NULL,
    upload_bytes        BIGINT NOT NULL DEFAULT 0,
    download_bytes      BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (node_id, stat_date)
);`
	if _, err := p.db.ExecContext(ctx, ddl); err != nil {
		return fmt.Errorf("clashpool: init net schema: %w", err)
	}
	return nil
}

const subscriptionColumns = `id, name, source_url_enc, source_kind, user_agent, exclude_regex, enabled,
		       last_sync_at, last_sync_status, last_node_count, created_at, usage_info`

// scanSubscription reads one subscriptionColumns row (decrypting the source).
func (p *PostgresNetStore) scanSubscription(scan func(dest ...any) error) (Subscription, error) {
	var (
		s          Subscription
		encSource  []byte
		lastSyncAt sql.NullTime
		usageJSON  []byte
	)
	if err := scan(
		&s.ID, &s.Name, &encSource, &s.SourceKind, &s.UserAgent, &s.ExcludeRegex, &s.Enabled,
		&lastSyncAt, &s.LastSyncStatus, &s.LastNodeCount, &s.CreatedAt, &usageJSON,
	); err != nil {
		return Subscription{}, err
	}
	if lastSyncAt.Valid {
		t := lastSyncAt.Time.UTC()
		s.LastSyncAt = &t
	}
	if plain, decErr := p.vault.decrypt(encSource); decErr == nil {
		s.SourceURL = string(plain)
	}
	if len(usageJSON) > 0 && string(usageJSON) != "null" {
		var usage SubscriptionUsage
		if json.Unmarshal(usageJSON, &usage) == nil {
			s.Usage = &usage
		}
	}
	return s, nil
}

func (p *PostgresNetStore) ListSubscriptions(ctx context.Context) ([]Subscription, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT `+subscriptionColumns+`
		FROM net.clash_subscriptions
		ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Subscription
	for rows.Next() {
		s, err := p.scanSubscription(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (p *PostgresNetStore) GetSubscription(ctx context.Context, subID string) (Subscription, error) {
	s, err := p.scanSubscription(p.db.QueryRowContext(ctx, `
		SELECT `+subscriptionColumns+`
		FROM net.clash_subscriptions WHERE id = $1
	`, subID).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Subscription{}, ErrSubscriptionNotFound
	}
	if err != nil {
		return Subscription{}, err
	}
	return s, nil
}

func (p *PostgresNetStore) UpsertSubscription(ctx context.Context, sub Subscription) error {
	encSource, err := p.vault.encrypt([]byte(sub.SourceURL))
	if err != nil {
		return err
	}
	sourceKind := sub.SourceKind
	if sourceKind == "" {
		sourceKind = "url"
	}
	var lastSync any
	if sub.LastSyncAt != nil {
		lastSync = *sub.LastSyncAt
	}
	var usageArg any
	if sub.Usage != nil {
		raw, err := json.Marshal(sub.Usage)
		if err != nil {
			return err
		}
		usageArg = string(raw)
	}
	_, err = p.db.ExecContext(ctx, `
		INSERT INTO net.clash_subscriptions (
			id, name, source_url_enc, source_kind, user_agent, exclude_regex, enabled,
			last_sync_at, last_sync_status, last_node_count, usage_info, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, NOW())
		ON CONFLICT (id) DO UPDATE SET
			name = EXCLUDED.name,
			source_url_enc = EXCLUDED.source_url_enc,
			source_kind = EXCLUDED.source_kind,
			user_agent = EXCLUDED.user_agent,
			exclude_regex = EXCLUDED.exclude_regex,
			enabled = EXCLUDED.enabled,
			last_sync_at = EXCLUDED.last_sync_at,
			last_sync_status = EXCLUDED.last_sync_status,
			last_node_count = EXCLUDED.last_node_count,
			usage_info = EXCLUDED.usage_info,
			updated_at = NOW()
	`, sub.ID, sub.Name, encSource, sourceKind, sub.UserAgent, sub.ExcludeRegex, sub.Enabled, lastSync, sub.LastSyncStatus, sub.LastNodeCount, usageArg)
	return err
}

func (p *PostgresNetStore) DeleteSubscription(ctx context.Context, subID string) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		DELETE FROM net.proxy_bindings
		WHERE node_id IN (SELECT id FROM net.clash_nodes WHERE subscription_id = $1)
	`, subID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM net.clash_subscriptions WHERE id = $1`, subID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrSubscriptionNotFound
	}
	return tx.Commit()
}

func (p *PostgresNetStore) ListNodes(ctx context.Context) ([]Node, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, subscription_id, node_name, proxy_slot_id, listener_port,
		       socks_username, socks_password_enc, raw_config_enc,
		       proxy_type, server, server_port,
		       COALESCE(host(exit_ip), ''), COALESCE(latency_ms, 0), health_status,
		       consecutive_fails, consecutive_passes, drift_unconfirmed, enabled, last_probed_at,
		       max_accounts, hidden, exit_country, exit_country_ip, exit_country_at, platform_checks
		FROM net.clash_nodes
		ORDER BY id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Node
	for rows.Next() {
		var (
			n             Node
			passEnc       []byte
			rawCfgEnc     []byte
			latency       int
			healthStr     string
			lastProbedAt  sql.NullTime
			countryAt     sql.NullTime
			platformsJSON []byte
		)
		if err := rows.Scan(
			&n.ID, &n.SubscriptionID, &n.Name, &n.ProxySlotID, &n.ListenerPort,
			&n.SocksUsername, &passEnc, &rawCfgEnc,
			&n.ProxyType, &n.Server, &n.ServerPort,
			&n.ExitIP, &latency, &healthStr,
			&n.ConsecutiveFails, &n.ConsecutivePass, &n.DriftUnconfirmed, &n.Enabled, &lastProbedAt,
			&n.MaxAccounts, &n.Hidden, &n.ExitCountry, &n.ExitCountryIP, &countryAt, &platformsJSON,
		); err != nil {
			return nil, err
		}
		n.LatencyMS = uint32(max(0, latency))
		n.Health = HealthStatus(healthStr)
		if lastProbedAt.Valid {
			t := lastProbedAt.Time.UTC()
			n.LastProbedAt = &t
		}
		if countryAt.Valid {
			t := countryAt.Time.UTC()
			n.ExitCountryAt = &t
		}
		decodeJSONSlice(platformsJSON, &n.PlatformChecks)
		if passPlain, decErr := p.vault.decrypt(passEnc); decErr == nil {
			n.SocksPassword = string(passPlain)
		}
		if cfgPlain, decErr := p.vault.decrypt(rawCfgEnc); decErr == nil && len(cfgPlain) > 0 {
			_ = json.Unmarshal(cfgPlain, &n.RawConfig)
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (p *PostgresNetStore) UpsertNodes(ctx context.Context, nodes []Node) error {
	if len(nodes) == 0 {
		return nil
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Settings, exit country and platform checks are written on insert only: existing rows keep
	// what UpdateNodeSettings / UpdateNodeExitCountry / UpdateNodePlatformChecks stored.
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO net.clash_nodes (
			id, subscription_id, node_name, proxy_slot_id, listener_port,
			socks_username, socks_password_enc, raw_config_enc,
			proxy_type, server, server_port,
			exit_ip, latency_ms, health_status, consecutive_fails, consecutive_passes,
			drift_unconfirmed, enabled, last_probed_at,
			max_accounts, hidden, exit_country, exit_country_ip, exit_country_at, platform_checks,
			updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19,
			$20, $21, $22, $23, $24, $25::jsonb, NOW())
		ON CONFLICT (id) DO UPDATE SET
			node_name = EXCLUDED.node_name,
			proxy_slot_id = EXCLUDED.proxy_slot_id,
			listener_port = EXCLUDED.listener_port,
			socks_username = EXCLUDED.socks_username,
			socks_password_enc = EXCLUDED.socks_password_enc,
			raw_config_enc = EXCLUDED.raw_config_enc,
			proxy_type = EXCLUDED.proxy_type,
			server = EXCLUDED.server,
			server_port = EXCLUDED.server_port,
			exit_ip = EXCLUDED.exit_ip,
			latency_ms = EXCLUDED.latency_ms,
			health_status = EXCLUDED.health_status,
			consecutive_fails = EXCLUDED.consecutive_fails,
			consecutive_passes = EXCLUDED.consecutive_passes,
			drift_unconfirmed = EXCLUDED.drift_unconfirmed,
			enabled = EXCLUDED.enabled,
			last_probed_at = EXCLUDED.last_probed_at,
			updated_at = NOW()
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, n := range nodes {
		passEnc, encErr := p.vault.encrypt([]byte(n.SocksPassword))
		if encErr != nil {
			return encErr
		}
		rawJSON, _ := json.Marshal(n.RawConfig)
		cfgEnc, encErr := p.vault.encrypt(rawJSON)
		if encErr != nil {
			return encErr
		}
		var probed any
		if n.LastProbedAt != nil {
			probed = *n.LastProbedAt
		}
		platformsJSON, encErr := marshalJSONArray(n.PlatformChecks)
		if encErr != nil {
			return encErr
		}
		if _, err := stmt.ExecContext(
			ctx,
			n.ID, n.SubscriptionID, n.Name, n.ProxySlotID, n.ListenerPort,
			n.SocksUsername, passEnc, cfgEnc,
			n.ProxyType, n.Server, n.ServerPort,
			nullInet(n.ExitIP), int(n.LatencyMS), string(n.Health), n.ConsecutiveFails, n.ConsecutivePass,
			n.DriftUnconfirmed, n.Enabled, probed,
			n.MaxAccounts, n.Hidden, n.ExitCountry, n.ExitCountryIP, nullTime(n.ExitCountryAt), platformsJSON,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (p *PostgresNetStore) UpdateNodeSettings(ctx context.Context, n Node) error {
	_, err := p.db.ExecContext(ctx, `
		UPDATE net.clash_nodes SET max_accounts = $2, hidden = $3, updated_at = NOW() WHERE id = $1
	`, n.ID, n.MaxAccounts, n.Hidden)
	return err
}

func (p *PostgresNetStore) UpdateNodeExitCountry(ctx context.Context, n Node) error {
	_, err := p.db.ExecContext(ctx, `
		UPDATE net.clash_nodes
		SET exit_country = $2, exit_country_ip = $3, exit_country_at = $4, updated_at = NOW()
		WHERE id = $1
	`, n.ID, n.ExitCountry, n.ExitCountryIP, nullTime(n.ExitCountryAt))
	return err
}

func (p *PostgresNetStore) UpdateNodePlatformChecks(ctx context.Context, n Node) error {
	platformsJSON, err := marshalJSONArray(n.PlatformChecks)
	if err != nil {
		return err
	}
	_, err = p.db.ExecContext(ctx, `
		UPDATE net.clash_nodes SET platform_checks = $2::jsonb, updated_at = NOW() WHERE id = $1
	`, n.ID, platformsJSON)
	return err
}

func nullTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC()
}

func (p *PostgresNetStore) UpdateNodeRuntime(ctx context.Context, n Node) error {
	var probed any
	if n.LastProbedAt != nil {
		probed = *n.LastProbedAt
	}
	_, err := p.db.ExecContext(ctx, `
		UPDATE net.clash_nodes SET
			exit_ip = $2,
			latency_ms = $3,
			health_status = $4,
			consecutive_fails = $5,
			consecutive_passes = $6,
			drift_unconfirmed = $7,
			enabled = $8,
			last_probed_at = $9,
			updated_at = NOW()
		WHERE id = $1
	`, n.ID, nullInet(n.ExitIP), int(n.LatencyMS), string(n.Health), n.ConsecutiveFails, n.ConsecutivePass, n.DriftUnconfirmed, n.Enabled, probed)
	return err
}

func (p *PostgresNetStore) ListTLSProfiles(ctx context.Context) ([]TLSProfile, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, name, description, client_hello_preset,
		       COALESCE(ja3_fingerprint, ''), COALESCE(ja4_fingerprint, ''),
		       alpn_protocols, COALESCE(user_agent_template, ''),
		       enable_grease, cipher_suites, curves, point_formats,
		       signature_algorithms, supported_versions, key_share_groups,
		       psk_modes, extensions, os_hint, built_in
		FROM net.tls_profiles
		ORDER BY built_in DESC, id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []TLSProfile
	for rows.Next() {
		var (
			tp             TLSProfile
			alpnJSON       []byte
			ciphersJSON    []byte
			curvesJSON     []byte
			pointJSON      []byte
			sigAlgsJSON    []byte
			versionsJSON   []byte
			keyShareJSON   []byte
			pskJSON        []byte
			extensionsJSON []byte
		)
		if err := rows.Scan(
			&tp.ID, &tp.Name, &tp.Description, &tp.ClientHelloPreset,
			&tp.JA3Fingerprint, &tp.JA4Fingerprint,
			&alpnJSON, &tp.UserAgentTemplate,
			&tp.EnableGREASE, &ciphersJSON, &curvesJSON, &pointJSON,
			&sigAlgsJSON, &versionsJSON, &keyShareJSON,
			&pskJSON, &extensionsJSON, &tp.OSHint, &tp.BuiltIn,
		); err != nil {
			return nil, err
		}
		decodeJSONSlice(alpnJSON, &tp.ALPNProtocols)
		decodeJSONSlice(ciphersJSON, &tp.CipherSuites)
		decodeJSONSlice(curvesJSON, &tp.Curves)
		decodeJSONSlice(pointJSON, &tp.PointFormats)
		decodeJSONSlice(sigAlgsJSON, &tp.SignatureAlgorithms)
		decodeJSONSlice(versionsJSON, &tp.SupportedVersions)
		decodeJSONSlice(keyShareJSON, &tp.KeyShareGroups)
		decodeJSONSlice(pskJSON, &tp.PSKModes)
		decodeJSONSlice(extensionsJSON, &tp.Extensions)
		out = append(out, tp)
	}
	return out, rows.Err()
}

func (p *PostgresNetStore) UpsertTLSProfile(ctx context.Context, tp TLSProfile) error {
	alpnJSON, err := marshalJSONArray(tp.ALPNProtocols)
	if err != nil {
		return err
	}
	ciphersJSON, err := marshalJSONArray(tp.CipherSuites)
	if err != nil {
		return err
	}
	curvesJSON, err := marshalJSONArray(tp.Curves)
	if err != nil {
		return err
	}
	pointJSON, err := marshalJSONArray(tp.PointFormats)
	if err != nil {
		return err
	}
	sigAlgsJSON, err := marshalJSONArray(tp.SignatureAlgorithms)
	if err != nil {
		return err
	}
	versionsJSON, err := marshalJSONArray(tp.SupportedVersions)
	if err != nil {
		return err
	}
	keyShareJSON, err := marshalJSONArray(tp.KeyShareGroups)
	if err != nil {
		return err
	}
	pskJSON, err := marshalJSONArray(tp.PSKModes)
	if err != nil {
		return err
	}
	extensionsJSON, err := marshalJSONArray(tp.Extensions)
	if err != nil {
		return err
	}
	preset := strings.TrimSpace(tp.ClientHelloPreset)
	if preset == "" {
		if tp.HasCustomWireSpec() {
			preset = "custom_wire"
		} else {
			preset = "chrome_auto"
		}
	}
	_, err = p.db.ExecContext(ctx, `
		INSERT INTO net.tls_profiles (
			id, name, description, client_hello_preset, ja3_fingerprint, ja4_fingerprint,
			alpn_protocols, user_agent_template, enable_grease, cipher_suites, curves,
			point_formats, signature_algorithms, supported_versions, key_share_groups,
			psk_modes, extensions, os_hint, built_in, updated_at
		) VALUES (
			$1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, ''),
			$7::jsonb, NULLIF($8, ''), $9, $10::jsonb, $11::jsonb,
			$12::jsonb, $13::jsonb, $14::jsonb, $15::jsonb,
			$16::jsonb, $17::jsonb, $18, $19, NOW()
		)
		ON CONFLICT (id) DO UPDATE SET
			name = EXCLUDED.name,
			description = EXCLUDED.description,
			client_hello_preset = EXCLUDED.client_hello_preset,
			ja3_fingerprint = EXCLUDED.ja3_fingerprint,
			ja4_fingerprint = EXCLUDED.ja4_fingerprint,
			alpn_protocols = EXCLUDED.alpn_protocols,
			user_agent_template = EXCLUDED.user_agent_template,
			enable_grease = EXCLUDED.enable_grease,
			cipher_suites = EXCLUDED.cipher_suites,
			curves = EXCLUDED.curves,
			point_formats = EXCLUDED.point_formats,
			signature_algorithms = EXCLUDED.signature_algorithms,
			supported_versions = EXCLUDED.supported_versions,
			key_share_groups = EXCLUDED.key_share_groups,
			psk_modes = EXCLUDED.psk_modes,
			extensions = EXCLUDED.extensions,
			os_hint = EXCLUDED.os_hint,
			updated_at = NOW()
	`,
		tp.ID, tp.Name, tp.Description, preset, tp.JA3Fingerprint, tp.JA4Fingerprint,
		alpnJSON, tp.UserAgentTemplate, tp.EnableGREASE, ciphersJSON, curvesJSON,
		pointJSON, sigAlgsJSON, versionsJSON, keyShareJSON,
		pskJSON, extensionsJSON, tp.OSHint, tp.BuiltIn,
	)
	return err
}

func marshalJSONArray[T any](items []T) (string, error) {
	if len(items) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func decodeJSONSlice[T any](raw []byte, dst *[]T) {
	if len(raw) == 0 {
		return
	}
	_ = json.Unmarshal(raw, dst)
}

func (p *PostgresNetStore) DeleteTLSProfile(ctx context.Context, profileID string) error {
	res, err := p.db.ExecContext(ctx, `DELETE FROM net.tls_profiles WHERE id = $1 AND built_in = FALSE`, profileID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrProfileNotFound
	}
	return nil
}

func (p *PostgresNetStore) ListBindings(ctx context.Context) ([]AccountBindingRecord, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT account_id, node_id, COALESCE(utls_profile_id, ''), is_shadow_follower, COALESCE(host(bound_exit_ip), '')
		FROM net.proxy_bindings
		ORDER BY account_id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []AccountBindingRecord
	for rows.Next() {
		var b AccountBindingRecord
		if err := rows.Scan(&b.AccountID, &b.NodeID, &b.UTLSProfileID, &b.IsShadowFollower, &b.BoundExitIP); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (p *PostgresNetStore) UpsertBinding(ctx context.Context, b AccountBindingRecord) error {
	var profileArg any
	if strings.TrimSpace(b.UTLSProfileID) != "" {
		profileArg = strings.TrimSpace(b.UTLSProfileID)
	}
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO net.proxy_bindings (account_id, node_id, utls_profile_id, is_shadow_follower, bound_exit_ip, updated_at)
		VALUES ($1, $2, $3, $4, $5, NOW())
		ON CONFLICT (account_id) DO UPDATE SET
			node_id = EXCLUDED.node_id,
			utls_profile_id = EXCLUDED.utls_profile_id,
			is_shadow_follower = EXCLUDED.is_shadow_follower,
			bound_exit_ip = EXCLUDED.bound_exit_ip,
			updated_at = NOW()
	`, b.AccountID, b.NodeID, profileArg, b.IsShadowFollower, nullInet(b.BoundExitIP))
	return err
}

func (p *PostgresNetStore) DeleteBinding(ctx context.Context, accountID string) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM net.proxy_bindings WHERE account_id = $1`, accountID)
	return err
}

func (p *PostgresNetStore) AddDailyTraffic(ctx context.Context, nodeID string, statDate time.Time, upDelta, downDelta int64) error {
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO net.node_traffic_daily (node_id, stat_date, upload_bytes, download_bytes)
		VALUES ($1, $2::date, $3, $4)
		ON CONFLICT (node_id, stat_date) DO UPDATE SET
			upload_bytes = net.node_traffic_daily.upload_bytes + EXCLUDED.upload_bytes,
			download_bytes = net.node_traffic_daily.download_bytes + EXCLUDED.download_bytes
	`, nodeID, statDate.UTC().Format("2006-01-02"), upDelta, downDelta)
	return err
}

func (p *PostgresNetStore) TrafficTotals(ctx context.Context, today time.Time) (map[string]NodeTraffic, error) {
	day, from7, from30 := trafficWindows(today)
	rows, err := p.db.QueryContext(ctx, `
		SELECT node_id,
		       COALESCE(SUM(upload_bytes) FILTER (WHERE stat_date = $1::date), 0),
		       COALESCE(SUM(download_bytes) FILTER (WHERE stat_date = $1::date), 0),
		       COALESCE(SUM(upload_bytes) FILTER (WHERE stat_date >= $2::date), 0),
		       COALESCE(SUM(download_bytes) FILTER (WHERE stat_date >= $2::date), 0),
		       COALESCE(SUM(upload_bytes), 0),
		       COALESCE(SUM(download_bytes), 0)
		FROM net.node_traffic_daily
		WHERE stat_date >= $3::date AND stat_date <= $1::date
		GROUP BY node_id
	`, day, from7, from30)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]NodeTraffic)
	for rows.Next() {
		var (
			nodeID string
			t      NodeTraffic
		)
		if err := rows.Scan(&nodeID,
			&t.Today.UploadBytes, &t.Today.DownloadBytes,
			&t.Last7d.UploadBytes, &t.Last7d.DownloadBytes,
			&t.Last30d.UploadBytes, &t.Last30d.DownloadBytes,
		); err != nil {
			return nil, err
		}
		out[nodeID] = t
	}
	return out, rows.Err()
}

func (p *PostgresNetStore) NodeTrafficDaily(ctx context.Context, nodeID string, from, to time.Time) ([]DailyTraffic, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT to_char(stat_date, 'YYYY-MM-DD'), upload_bytes, download_bytes
		FROM net.node_traffic_daily
		WHERE node_id = $1 AND stat_date >= $2::date AND stat_date <= $3::date
		ORDER BY stat_date ASC
	`, nodeID, from.UTC().Format("2006-01-02"), to.UTC().Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DailyTraffic
	for rows.Next() {
		var d DailyTraffic
		if err := rows.Scan(&d.Date, &d.UploadBytes, &d.DownloadBytes); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func nullInet(s string) sql.NullString {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return sql.NullString{Valid: false}
	}
	return sql.NullString{String: trimmed, Valid: true}
}
