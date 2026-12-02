package clashpool

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

// HealthStatus reflects the availability of a managed Clash exit listener.
type HealthStatus string

const (
	HealthUnknown     HealthStatus = "unknown"
	HealthHealthy     HealthStatus = "healthy"
	HealthDegraded    HealthStatus = "degraded"
	HealthCircuitOpen HealthStatus = "circuit_open"
)

var (
	ErrNodeNotFound         = errors.New("clashpool: exit node not found")
	ErrExitCircuitOpen      = errors.New("clashpool: exit circuit open (fail-closed, direct egress forbidden)")
	ErrExitCapacityExceeded = errors.New("clashpool: exit IP account capacity reached")
	ErrDropGuardTriggered   = errors.New("clashpool: subscription node drop exceeded safety threshold")
	// ErrNodeHidden refuses new bindings on a hidden node (accounts already on it keep routing).
	ErrNodeHidden = errors.New("clashpool: exit node is hidden and takes no new bindings")
	// ErrExitReserved refuses a primary binding on an exit a VM slot holds exclusively.
	ErrExitReserved = errors.New("clashpool: exit is reserved by a VM slot (1-slot-1-egress)")
	// ErrExitShared refuses a VM slot reservation on an exit other primary accounts already use.
	ErrExitShared = errors.New("clashpool: exit already serves other accounts")
	// ErrInvalidCapacity rejects a node capacity outside [UnlimitedAccounts, MaxNodeAccounts].
	ErrInvalidCapacity = errors.New("clashpool: invalid node account capacity")
	// ErrCapacityBelowOccupancy rejects a cap lower than the accounts already on the node's exit.
	ErrCapacityBelowOccupancy = errors.New("clashpool: capacity below the accounts already on this exit")
)

const (
	// UnlimitedAccounts as Node.MaxAccounts lifts the account cap of a node.
	UnlimitedAccounts = -1
	// MaxNodeAccounts bounds an explicit per-node cap.
	MaxNodeAccounts = 100000
)

// ExitConflictError explains why a node may not carry traffic on its current exit IP: accepting
// that exit would put the node's accounts (or its own VM slot) on an exit another account's VM
// slot holds (ErrExitReserved), put sibling nodes' accounts on the node's own VM slot exit
// (ErrExitShared), or carry more primary accounts than the exit's cap (ErrExitCapacityExceeded).
// errors.Is matches Reason, so callers treat it like the same refusal at bind time.
type ExitConflictError struct {
	Reason error
	NodeID string
	ExitIP string
	// Holder is the account whose VM slot holds the exit (reserved and shared conflicts).
	Holder string
	// Accounts are the primary accounts that would share the exit against the rules, sorted.
	Accounts []string
	// Occupied is how many primary accounts the exit would carry, against Limit, the tightest cap
	// among the nodes carrying them (the cap of LimitNodeID); capacity conflicts only.
	Occupied    int
	Limit       int
	LimitNodeID string
}

// Code is the stable API reason of the conflict.
func (e *ExitConflictError) Code() string {
	switch {
	case errors.Is(e.Reason, ErrExitShared):
		return "exit_shared"
	case errors.Is(e.Reason, ErrExitCapacityExceeded):
		return "exit_capacity_exceeded"
	default:
		return "exit_reserved"
	}
}

func (e *ExitConflictError) Error() string {
	switch {
	case errors.Is(e.Reason, ErrExitShared):
		return fmt.Sprintf("%v: node %s is the VM slot exit of account %s, but exit_ip=%s already serves %s",
			e.Reason, e.NodeID, e.Holder, e.ExitIP, strings.Join(e.Accounts, ", "))
	case errors.Is(e.Reason, ErrExitCapacityExceeded):
		return fmt.Sprintf("%v: exit_ip=%s would carry %d accounts with node %s, cap %d (node %s)",
			e.Reason, e.ExitIP, e.Occupied, e.NodeID, e.Limit, e.LimitNodeID)
	default:
		return fmt.Sprintf("%v: exit_ip=%s is held by account %s, so node %s cannot carry %s",
			e.Reason, e.ExitIP, e.Holder, e.NodeID, strings.Join(e.Accounts, ", "))
	}
}

func (e *ExitConflictError) Unwrap() error { return e.Reason }

// Node describes one materialized Clash listener allocated for account egress.
type Node struct {
	ID               string
	SubscriptionID   string
	Name             string
	ProxySlotID      string
	ListenerPort     int
	SocksUsername    string
	SocksPassword    string
	ProxyType        string
	Server           string
	ServerPort       int
	RawConfig        map[string]any
	ExitIP           string
	LatencyMS        uint32
	Health           HealthStatus
	ConsecutiveFails int
	ConsecutivePass  int
	DriftUnconfirmed bool
	Enabled          bool
	LastProbedAt     *time.Time
	LastError        string
	// MaxAccounts caps the primary (non-shadow) accounts sharing this node's exit IP: 0 (the zero
	// value) follows the pool default, UnlimitedAccounts lifts the cap, N > 0 allows N.
	MaxAccounts int
	// Hidden keeps the node out of pickers, auto-assignment and new bindings; accounts already
	// bound keep routing through it (hiding is not disabling).
	Hidden bool
	// ExitCountry is the ISO 3166-1 alpha-2 country of the exit as seen through the node itself,
	// looked up for ExitCountryIP at ExitCountryAt ("" when the lookup failed).
	ExitCountry   string
	ExitCountryIP string
	ExitCountryAt *time.Time
	// PlatformChecks holds the latest AI platform availability results seen through this exit.
	PlatformChecks []PlatformCheck
}

// PlatformStatus is the availability of one AI platform through an exit.
type PlatformStatus string

const (
	PlatformAvailable  PlatformStatus = "available"
	PlatformRestricted PlatformStatus = "restricted"
	PlatformUnknown    PlatformStatus = "unknown"
)

// PlatformCheck is one platform's availability as observed through a node's own exit.
type PlatformCheck struct {
	Platform   string         `json:"platform"`
	Status     PlatformStatus `json:"status"`
	Reason     string         `json:"reason,omitempty"`
	HTTPStatus int            `json:"httpStatus,omitempty"`
	// ExitIP is the node's exit IP when the check ran, so results can be shown as stale after drift.
	ExitIP    string    `json:"exitIp,omitempty"`
	CheckedAt time.Time `json:"checkedAt"`
}

// CapacityInfo summarizes how many more primary accounts a node's exit can take.
type CapacityInfo struct {
	// Limit is this node's effective cap (0 = unlimited).
	Limit int
	// ExitAccounts counts primary accounts egressing via this node's exit IP across all nodes.
	ExitAccounts int
	// FreeSlots is how many more primary accounts the node can take (-1 = unlimited); it honours
	// the tightest cap among the nodes already sharing the exit IP.
	FreeSlots int
	// ReservedBy is the account whose VM slot holds this exit exclusively ("" when none).
	ReservedBy string
	// Bound counts every binding on the node itself, shadow followers included.
	Bound int
}

// TLSProfile defines uTLS ClientHello and HTTP/2 fingerprint traits attached to an upstream account or pool binding.
type TLSProfile struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	Description         string   `json:"description,omitempty"`
	ClientHelloPreset   string   `json:"clientHelloPreset"`
	JA3Fingerprint      string   `json:"ja3Fingerprint"`
	JA4Fingerprint      string   `json:"ja4Fingerprint"`
	ALPNProtocols       []string `json:"alpnProtocols"`
	UserAgentTemplate   string   `json:"userAgentTemplate"`
	EnableGREASE        bool     `json:"enableGrease"`
	CipherSuites        []uint16 `json:"cipherSuites,omitempty"`
	Curves              []uint16 `json:"curves,omitempty"`
	PointFormats        []uint16 `json:"pointFormats,omitempty"`
	SignatureAlgorithms []uint16 `json:"signatureAlgorithms,omitempty"`
	SupportedVersions   []uint16 `json:"supportedVersions,omitempty"`
	KeyShareGroups      []uint16 `json:"keyShareGroups,omitempty"`
	PSKModes            []uint16 `json:"pskModes,omitempty"`
	Extensions          []uint16 `json:"extensions,omitempty"`
	OSHint              string   `json:"osHint,omitempty"`
	BuiltIn             bool     `json:"builtIn"`
}

// SupportsHTTP2 reports whether the profile permits negotiating HTTP/2 ALPN.
func (p TLSProfile) SupportsHTTP2() bool {
	for _, proto := range p.ALPNProtocols {
		if proto == "h2" || proto == "H2" {
			return true
		}
	}
	return false
}

// HasCustomWireSpec reports whether explicit wire-level ClientHello fields are configured on this profile.
func (p TLSProfile) HasCustomWireSpec() bool {
	return p.EnableGREASE ||
		len(p.CipherSuites) > 0 ||
		len(p.Curves) > 0 ||
		len(p.PointFormats) > 0 ||
		len(p.SignatureAlgorithms) > 0 ||
		len(p.SupportedVersions) > 0 ||
		len(p.KeyShareGroups) > 0 ||
		len(p.PSKModes) > 0 ||
		len(p.Extensions) > 0
}

// Clone returns a deep copy of TLSProfile with independent slice backing arrays.
func (p TLSProfile) Clone() TLSProfile {
	out := p
	if p.ALPNProtocols != nil {
		out.ALPNProtocols = append([]string(nil), p.ALPNProtocols...)
	}
	if p.CipherSuites != nil {
		out.CipherSuites = append([]uint16(nil), p.CipherSuites...)
	}
	if p.Curves != nil {
		out.Curves = append([]uint16(nil), p.Curves...)
	}
	if p.PointFormats != nil {
		out.PointFormats = append([]uint16(nil), p.PointFormats...)
	}
	if p.SignatureAlgorithms != nil {
		out.SignatureAlgorithms = append([]uint16(nil), p.SignatureAlgorithms...)
	}
	if p.SupportedVersions != nil {
		out.SupportedVersions = append([]uint16(nil), p.SupportedVersions...)
	}
	if p.KeyShareGroups != nil {
		out.KeyShareGroups = append([]uint16(nil), p.KeyShareGroups...)
	}
	if p.PSKModes != nil {
		out.PSKModes = append([]uint16(nil), p.PSKModes...)
	}
	if p.Extensions != nil {
		out.Extensions = append([]uint16(nil), p.Extensions...)
	}
	return out
}

// AccountBindingRecord represents a resolved account -> Clash node (+ optional uTLS profile) mapping.
type AccountBindingRecord struct {
	AccountID        string `json:"accountId"`
	NodeID           string `json:"nodeId"`
	UTLSProfileID    string `json:"utlsProfileId"`
	IsShadowFollower bool   `json:"isShadowFollower"`
	BoundExitIP      string `json:"boundExitIp"`
}

// DialTarget contains the local SOCKS5 listener parameters used to reach upstream via mihomo.
type DialTarget struct {
	NodeID        string
	ProxySlotID   string
	SOCKSAddr     string
	SocksUsername string
	SocksPassword string
	ExitIP        string
}

// SyncReport summarizes a Clash subscription synchronization pass.
type SyncReport struct {
	SubscriptionID     string
	PreviousCount      int
	CurrentCount       int
	SkippedByDropGuard bool
}

type accountBinding struct {
	NodeID           string
	UTLSProfileID    string
	IsShadowFollower bool
	BoundExitIP      string
}

// Manager enforces per-exit account capacity (one account per exit IP unless a node's cap says
// otherwise), VM slot exit reservations, subscription drop-guarding, and fail-closed routing.
//
// Each account resolves to exactly one node and every dial fails closed when that node is
// disabled, unhealthy, drifted or missing, however many accounts share it. Capacity is counted
// per exit IP (primary accounts on every node with that IP) and must fit the tightest cap among
// the nodes involved, so a node capped at 1 never ends up sharing its IP through a sibling node.
type Manager struct {
	mu                 sync.RWMutex
	portMin            int
	portMax            int
	maxAccountsPerExit int
	dropGuardThreshold float64
	nodes              map[string]*Node
	bindings           map[string]accountBinding
	// reservations maps a node ID to the account whose VM slot holds that exit exclusively.
	reservations map[string]string
}

// NewManager initializes a Clash exit pool coordinator; maxAccountsPerExit is the default cap of
// nodes without their own (values below 1 mean 1).
func NewManager(portMin, portMax, maxAccountsPerExit int) *Manager {
	if maxAccountsPerExit <= 0 {
		maxAccountsPerExit = 1
	}
	return &Manager{
		portMin:            portMin,
		portMax:            portMax,
		maxAccountsPerExit: maxAccountsPerExit,
		dropGuardThreshold: 0.50,
		nodes:              make(map[string]*Node),
		bindings:           make(map[string]accountBinding),
		reservations:       make(map[string]string),
	}
}

// DefaultMaxAccounts returns the cap of nodes that follow the pool default.
func (m *Manager) DefaultMaxAccounts() int {
	return m.maxAccountsPerExit
}

// capFor returns n's effective account cap (0 = unlimited).
func (m *Manager) capFor(n *Node) int {
	switch {
	case n.MaxAccounts == UnlimitedAccounts:
		return 0
	case n.MaxAccounts > 0:
		return n.MaxAccounts
	default:
		return m.maxAccountsPerExit
	}
}

// sameExit reports whether a egresses like b: the same node, or both probed to the same exit IP.
func sameExit(a, b *Node) bool {
	if a.ID == b.ID {
		return true
	}
	return a.ExitIP != "" && a.ExitIP == b.ExitIP
}

// exitOccupancyLocked counts the primary accounts other than except egressing via target's exit
// and returns the nodes involved (target plus every node carrying one of those accounts).
func (m *Manager) exitOccupancyLocked(target *Node, except string) (int, []*Node) {
	involved := []*Node{target}
	seen := map[string]struct{}{target.ID: {}}
	accounts := 0
	for accID, b := range m.bindings {
		if accID == except || b.IsShadowFollower {
			continue
		}
		bn, ok := m.nodes[b.NodeID]
		if !ok || !sameExit(bn, target) {
			continue
		}
		accounts++
		if _, dup := seen[bn.ID]; !dup {
			seen[bn.ID] = struct{}{}
			involved = append(involved, bn)
		}
	}
	return accounts, involved
}

// tightestCap returns the smallest effective cap among nodes (0 = all unlimited) and its node.
func (m *Manager) tightestCap(nodes []*Node) (int, *Node) {
	best := 0
	var who *Node
	for _, n := range nodes {
		if c := m.capFor(n); c > 0 && (best == 0 || c < best) {
			best, who = c, n
		}
	}
	return best, who
}

// reservationHolderLocked returns the account (other than accountID) whose VM slot holds target's
// exit, and the reserved node it holds it through.
func (m *Manager) reservationHolderLocked(target *Node, accountID string) (string, string, bool) {
	for nodeID, holder := range m.reservations {
		if holder == accountID {
			continue
		}
		rn, ok := m.nodes[nodeID]
		if !ok {
			continue
		}
		if sameExit(rn, target) {
			return holder, nodeID, true
		}
	}
	return "", "", false
}

// exitConflictLocked reports whether node carrying traffic on its current exit IP would join the
// accounts of sibling nodes on that IP in a way BindAccount and ReserveExclusive refuse: node's
// accounts (or its own VM slot) on an exit another account's VM slot holds, sibling accounts on
// node's own VM slot exit, or more primary accounts than the tightest cap among the nodes
// carrying them. Only conflicts across nodes count, so an overbooking of node alone (say after
// the pool default was lowered) never blocks it; shadow followers never count.
func (m *Manager) exitConflictLocked(node *Node) error {
	if node.ExitIP == "" {
		return nil
	}
	var own, others []string
	for accID, b := range m.bindings {
		if b.IsShadowFollower {
			continue
		}
		bn, ok := m.nodes[b.NodeID]
		if !ok || !sameExit(bn, node) {
			continue
		}
		if bn.ID == node.ID {
			own = append(own, accID)
		} else {
			others = append(others, accID)
		}
	}
	slices.Sort(own)
	slices.Sort(others)
	ownHolder := m.reservations[node.ID]

	// Another account's VM slot holds this exit IP through a sibling node.
	for _, nodeID := range slices.Sorted(maps.Keys(m.reservations)) {
		holder := m.reservations[nodeID]
		rn, ok := m.nodes[nodeID]
		if nodeID == node.ID || !ok || !sameExit(rn, node) || holder == ownHolder {
			continue
		}
		var clash []string
		if ownHolder != "" {
			clash = append(clash, ownHolder)
		}
		for _, acc := range own {
			if acc != holder && acc != ownHolder {
				clash = append(clash, acc)
			}
		}
		if len(clash) > 0 {
			slices.Sort(clash)
			return &ExitConflictError{Reason: ErrExitReserved, NodeID: node.ID, ExitIP: node.ExitIP, Holder: holder, Accounts: clash}
		}
	}

	// Node's own VM slot would share its exit with the accounts of sibling nodes.
	if ownHolder != "" {
		var clash []string
		for _, acc := range others {
			if acc != ownHolder {
				clash = append(clash, acc)
			}
		}
		if len(clash) > 0 {
			return &ExitConflictError{Reason: ErrExitShared, NodeID: node.ID, ExitIP: node.ExitIP, Holder: ownHolder, Accounts: clash}
		}
	}

	// Joining sibling nodes' accounts must fit the tightest cap among the nodes involved.
	if len(own) > 0 && len(others) > 0 {
		occupied, involved := m.exitOccupancyLocked(node, "")
		if limit, tight := m.tightestCap(involved); limit > 0 && occupied > limit {
			accounts := slices.Concat(own, others)
			slices.Sort(accounts)
			return &ExitConflictError{
				Reason:      ErrExitCapacityExceeded,
				NodeID:      node.ID,
				ExitIP:      node.ExitIP,
				Accounts:    accounts,
				Occupied:    occupied,
				Limit:       limit,
				LimitNodeID: tight.ID,
			}
		}
	}
	return nil
}

// SyncNodes reconciles nodes for a subscription while preventing sudden empty/partial airport drops.
func (m *Manager) SyncNodes(subscriptionID string, incoming []Node, force bool) (SyncReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	prevCount := 0
	for _, n := range m.nodes {
		if n.SubscriptionID == subscriptionID {
			prevCount++
		}
	}

	report := SyncReport{
		SubscriptionID: subscriptionID,
		PreviousCount:  prevCount,
		CurrentCount:   len(incoming),
	}

	if !force && prevCount > 0 {
		if len(incoming) == 0 {
			report.SkippedByDropGuard = true
			return report, ErrDropGuardTriggered
		}
		dropRatio := float64(prevCount-len(incoming)) / float64(prevCount)
		if dropRatio > m.dropGuardThreshold {
			report.SkippedByDropGuard = true
			return report, fmt.Errorf("%w: dropped %.0f%% (%d -> %d)", ErrDropGuardTriggered, dropRatio*100, prevCount, len(incoming))
		}
	}

	incomingIDs := make(map[string]struct{}, len(incoming))
	for _, n := range incoming {
		if n.ListenerPort < m.portMin || n.ListenerPort > m.portMax {
			return report, fmt.Errorf("clashpool: listener port %d outside [%d,%d]", n.ListenerPort, m.portMin, m.portMax)
		}
		nodeCopy := cloneNode(n)
		nodeCopy.SubscriptionID = subscriptionID
		if existing, ok := m.nodes[n.ID]; ok {
			if nodeCopy.ExitIP == "" {
				nodeCopy.ExitIP = existing.ExitIP
			}
			if nodeCopy.LatencyMS == 0 {
				nodeCopy.LatencyMS = existing.LatencyMS
			}
			if nodeCopy.Health == "" {
				nodeCopy.Health = existing.Health
			}
			if nodeCopy.LastProbedAt == nil && existing.LastProbedAt != nil {
				t := *existing.LastProbedAt
				nodeCopy.LastProbedAt = &t
			}
			nodeCopy.DriftUnconfirmed = existing.DriftUnconfirmed
			nodeCopy.ConsecutiveFails = existing.ConsecutiveFails
			nodeCopy.ConsecutivePass = existing.ConsecutivePass
			// Admin settings and exit intelligence belong to the node, not to the feed.
			nodeCopy.MaxAccounts = existing.MaxAccounts
			nodeCopy.Hidden = existing.Hidden
			nodeCopy.ExitCountry = existing.ExitCountry
			nodeCopy.ExitCountryIP = existing.ExitCountryIP
			nodeCopy.ExitCountryAt = cloneTime(existing.ExitCountryAt)
			nodeCopy.PlatformChecks = slices.Clone(existing.PlatformChecks)
		}
		if nodeCopy.Health == "" {
			nodeCopy.Health = HealthUnknown
		}
		m.nodes[n.ID] = &nodeCopy
		incomingIDs[n.ID] = struct{}{}
	}

	// Nodes absent from the latest subscription turn into circuit-open placeholders until unbound.
	for id, existing := range m.nodes {
		if existing.SubscriptionID == subscriptionID {
			if _, stillPresent := incomingIDs[id]; !stillPresent {
				existing.Enabled = false
				existing.Health = HealthCircuitOpen
			}
		}
	}

	return report, nil
}

// BindAccount attaches (or moves) an upstream account to a Clash exit node. The node must be
// enabled, probed, healthy and drift-free; a hidden node only keeps accounts already on it. A
// primary account must also fit the exit's capacity (primary accounts on every node sharing the
// exit IP, against the tightest cap among those nodes) and may not land on an exit a VM slot of
// another account reserves. Shadow followers share their parent's exit and skip both checks.
func (m *Manager) BindAccount(accountID, nodeID string, isShadowFollower bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	node, ok := m.nodes[nodeID]
	if !ok {
		return ErrNodeNotFound
	}
	if !node.Enabled || node.ExitIP == "" || node.Health != HealthHealthy || node.DriftUnconfirmed {
		return fmt.Errorf("%w: node %s cannot accept new bindings", ErrExitCircuitOpen, nodeID)
	}
	if prev, bound := m.bindings[accountID]; node.Hidden && (!bound || prev.NodeID != nodeID) {
		return fmt.Errorf("%w: node %s", ErrNodeHidden, nodeID)
	}

	if !isShadowFollower {
		if holder, heldNode, reserved := m.reservationHolderLocked(node, accountID); reserved {
			return fmt.Errorf("%w: node %s is held by account %s", ErrExitReserved, heldNode, holder)
		}
		occupied, involved := m.exitOccupancyLocked(node, accountID)
		if limit, tight := m.tightestCap(involved); limit > 0 && occupied+1 > limit {
			return fmt.Errorf("%w: exit_ip=%s node=%s (%d/%d)", ErrExitCapacityExceeded, node.ExitIP, tight.ID, occupied, limit)
		}
	}

	m.bindings[accountID] = accountBinding{
		NodeID:           nodeID,
		IsShadowFollower: isShadowFollower,
	}
	return nil
}

// SetNodeHidden hides or shows a node. Hiding never touches existing bindings or routing.
func (m *Manager) SetNodeHidden(nodeID string, hidden bool) (Node, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.nodes[nodeID]
	if !ok {
		return Node{}, ErrNodeNotFound
	}
	n.Hidden = hidden
	return cloneNode(*n), nil
}

// SetNodeCapacity sets a node's account cap (0 = pool default, UnlimitedAccounts, or N > 0). A
// cap below the primary accounts already sharing the node's exit is refused while the node
// itself carries one of them, so lowering a cap never silently overbooks bound accounts.
func (m *Manager) SetNodeCapacity(nodeID string, maxAccounts int) (Node, error) {
	if maxAccounts < UnlimitedAccounts || maxAccounts > MaxNodeAccounts {
		return Node{}, fmt.Errorf("%w: %d", ErrInvalidCapacity, maxAccounts)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.nodes[nodeID]
	if !ok {
		return Node{}, ErrNodeNotFound
	}
	next := *n
	next.MaxAccounts = maxAccounts
	if limit := m.capFor(&next); limit > 0 && m.hasPrimaryBindingLocked(nodeID) {
		if occupied, _ := m.exitOccupancyLocked(n, ""); occupied > limit {
			return Node{}, fmt.Errorf("%w: %d accounts already use exit %s, cap %d", ErrCapacityBelowOccupancy, occupied, n.ExitIP, limit)
		}
	}
	n.MaxAccounts = maxAccounts
	return cloneNode(*n), nil
}

func (m *Manager) hasPrimaryBindingLocked(nodeID string) bool {
	for _, b := range m.bindings {
		if b.NodeID == nodeID && !b.IsShadowFollower {
			return true
		}
	}
	return false
}

// ReserveExclusive marks nodeID as the dedicated egress of accountID's VM slot (1-slot-1-egress):
// it fails when another account's slot already holds this exit (or a node with the same exit IP)
// or another primary account already egresses through it, and afterwards refuses every other
// primary binding on that exit until ReleaseExclusive. Shadow followers stay allowed.
func (m *Manager) ReserveExclusive(nodeID, accountID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	node, ok := m.nodes[nodeID]
	if !ok {
		return ErrNodeNotFound
	}
	if holder, heldNode, reserved := m.reservationHolderLocked(node, accountID); reserved {
		return fmt.Errorf("%w: node %s is held by account %s", ErrExitReserved, heldNode, holder)
	}
	for accID, b := range m.bindings {
		if accID == accountID || b.IsShadowFollower {
			continue
		}
		if bn, exists := m.nodes[b.NodeID]; exists && sameExit(bn, node) {
			return fmt.Errorf("%w: account %s egresses via node %s", ErrExitShared, accID, bn.ID)
		}
	}
	m.reservations[nodeID] = accountID
	return nil
}

// RestoreExclusive re-registers a persisted VM slot reservation at startup without checks.
func (m *Manager) RestoreExclusive(nodeID, accountID string) {
	if nodeID == "" || accountID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reservations[nodeID] = accountID
}

// ReleaseExclusive drops accountID's reservation of nodeID (no-op when someone else holds it).
func (m *Manager) ReleaseExclusive(nodeID, accountID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.reservations[nodeID] == accountID {
		delete(m.reservations, nodeID)
	}
}

// Capacity reports, per node, its effective cap, exit-IP occupancy, free slots and reservation.
func (m *Manager) Capacity() map[string]CapacityInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()

	exitKey := func(n *Node) string {
		if n.ExitIP != "" {
			return "ip:" + n.ExitIP
		}
		return "node:" + n.ID
	}
	type group struct {
		accounts int
		limit    int // tightest cap among nodes carrying primary accounts (0 = unlimited)
		holder   string
	}
	groups := make(map[string]*group)
	groupOf := func(n *Node) *group {
		k := exitKey(n)
		g, ok := groups[k]
		if !ok {
			g = &group{}
			groups[k] = g
		}
		return g
	}
	bound := make(map[string]int, len(m.nodes))
	for _, b := range m.bindings {
		bound[b.NodeID]++
		if b.IsShadowFollower {
			continue
		}
		bn, ok := m.nodes[b.NodeID]
		if !ok {
			continue
		}
		g := groupOf(bn)
		g.accounts++
		if c := m.capFor(bn); c > 0 && (g.limit == 0 || c < g.limit) {
			g.limit = c
		}
	}
	for nodeID, holder := range m.reservations {
		if rn, ok := m.nodes[nodeID]; ok {
			groupOf(rn).holder = holder
		}
	}

	out := make(map[string]CapacityInfo, len(m.nodes))
	for id, n := range m.nodes {
		g := groupOf(n)
		own := m.capFor(n)
		limit := g.limit
		if own > 0 && (limit == 0 || own < limit) {
			limit = own
		}
		free := -1
		if limit > 0 {
			free = max(0, limit-g.accounts)
		}
		if g.holder != "" {
			free = 0
		}
		out[id] = CapacityInfo{Limit: own, ExitAccounts: g.accounts, FreeSlots: free, ReservedBy: g.holder, Bound: bound[id]}
	}
	return out
}

// UnbindAccount removes an account's exit binding.
func (m *Manager) UnbindAccount(accountID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.bindings, accountID)
}

// ReportProbe updates node latency, health state, and detects unexpected exit IP drift.
func (m *Manager) ReportProbe(nodeID, observedExitIP string, latencyMS uint32, success bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	node, ok := m.nodes[nodeID]
	if !ok {
		return ErrNodeNotFound
	}

	if !success {
		now := time.Now().UTC()
		node.LastProbedAt = &now
		node.ConsecutivePass = 0
		node.ConsecutiveFails++
		if node.ConsecutiveFails >= 3 {
			node.Health = HealthCircuitOpen
		} else {
			node.Health = HealthDegraded
		}
		return nil
	}

	now := time.Now().UTC()
	node.LastProbedAt = &now
	node.LastError = ""
	node.LatencyMS = latencyMS
	node.ConsecutiveFails = 0
	node.ConsecutivePass++

	if observedExitIP != "" {
		if node.ExitIP != "" && node.ExitIP != observedExitIP {
			node.DriftUnconfirmed = true
			node.Health = HealthCircuitOpen
		}
		node.ExitIP = observedExitIP
	}

	if !node.DriftUnconfirmed && node.ConsecutivePass >= 1 && node.ExitIP != "" {
		node.Health = HealthHealthy
	}
	return nil
}

// ConfirmExitDrift clears the drift pause after administrator verification. Accepting the new
// exit makes the node routable again, so it is refused with an *ExitConflictError while that
// would merge the node's accounts onto an exit a VM slot holds or that has no room left; the node
// then stays paused (fail-closed) until its accounts move or the caps change.
func (m *Manager) ConfirmExitDrift(nodeID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	node, ok := m.nodes[nodeID]
	if !ok {
		return ErrNodeNotFound
	}
	if err := m.exitConflictLocked(node); err != nil {
		return err
	}
	node.DriftUnconfirmed = false
	if node.Enabled && node.ExitIP != "" {
		node.Health = HealthHealthy
	}
	return nil
}

// ResolveDialTarget returns the local SOCKS5 listener for an account or fails closed.
func (m *Manager) ResolveDialTarget(accountID string) (DialTarget, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	binding, bound := m.bindings[accountID]
	if !bound {
		return DialTarget{}, fmt.Errorf("%w: account %s has no Clash exit binding", ErrExitCircuitOpen, accountID)
	}
	node, exists := m.nodes[binding.NodeID]
	if !exists {
		return DialTarget{}, fmt.Errorf("%w: bound node %s missing", ErrExitCircuitOpen, binding.NodeID)
	}
	if !node.Enabled || node.Health != HealthHealthy || node.DriftUnconfirmed || node.ExitIP == "" {
		return DialTarget{}, fmt.Errorf("%w: node=%s status=%s drift=%v", ErrExitCircuitOpen, node.ID, node.Health, node.DriftUnconfirmed)
	}

	return DialTarget{
		NodeID:        node.ID,
		ProxySlotID:   node.ProxySlotID,
		SOCKSAddr:     fmt.Sprintf("127.0.0.1:%d", node.ListenerPort),
		SocksUsername: node.SocksUsername,
		SocksPassword: node.SocksPassword,
		ExitIP:        node.ExitIP,
	}, nil
}

// Snapshot returns a copy of all known exit nodes.
func (m *Manager) Snapshot() []Node {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]Node, 0, len(m.nodes))
	for _, n := range m.nodes {
		out = append(out, cloneNode(*n))
	}
	return out
}

// GetNode returns a copy of a single Clash exit node by ID.
func (m *Manager) GetNode(nodeID string) (Node, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	n, ok := m.nodes[nodeID]
	if !ok {
		return Node{}, false
	}
	return cloneNode(*n), true
}

// UpsertNode inserts or replaces a single hydrated node without drop-guard checks (used on startup restore).
func (m *Manager) UpsertNode(n Node) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := cloneNode(n)
	if c.Health == "" {
		c.Health = HealthUnknown
	}
	m.nodes[c.ID] = &c
}

// SetNodeEnabled toggles whether a Clash node is eligible for traffic and new account bindings.
func (m *Manager) SetNodeEnabled(nodeID string, enabled bool) (Node, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.nodes[nodeID]
	if !ok {
		return Node{}, ErrNodeNotFound
	}
	n.Enabled = enabled
	return cloneNode(*n), nil
}

// RemoveSubscriptionNodes removes all nodes belonging to subID (and unbinds any accounts pointing to them).
func (m *Manager) RemoveSubscriptionNodes(subID string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var removed []string
	removedSet := make(map[string]struct{})
	for id, n := range m.nodes {
		if n.SubscriptionID == subID {
			removed = append(removed, id)
			removedSet[id] = struct{}{}
			delete(m.nodes, id)
		}
	}
	for accID, b := range m.bindings {
		if _, gone := removedSet[b.NodeID]; gone {
			delete(m.bindings, accID)
		}
	}
	return removed
}

// SetNodeProbeError updates LastProbedAt and LastError on nodeID.
func (m *Manager) SetNodeProbeError(nodeID string, probedAt time.Time, probeErr string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if n, ok := m.nodes[nodeID]; ok {
		ts := probedAt
		n.LastProbedAt = &ts
		n.LastError = probeErr
	}
}

// BindAccountWithProfile attaches an upstream account to a Clash exit node with optional uTLS profile metadata.
func (m *Manager) BindAccountWithProfile(accountID, nodeID string, isShadowFollower bool, utlsProfileID string) error {
	if err := m.BindAccount(accountID, nodeID, isShadowFollower); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.bindings[accountID]
	b.UTLSProfileID = utlsProfileID
	if n, ok := m.nodes[nodeID]; ok {
		b.BoundExitIP = n.ExitIP
	}
	m.bindings[accountID] = b
	return nil
}

// RestoreBinding loads a persisted binding during startup without requiring the node to have passed a fresh probe yet.
func (m *Manager) RestoreBinding(rec AccountBindingRecord) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bindings[rec.AccountID] = accountBinding{
		NodeID:           rec.NodeID,
		UTLSProfileID:    rec.UTLSProfileID,
		IsShadowFollower: rec.IsShadowFollower,
		BoundExitIP:      rec.BoundExitIP,
	}
}

// ListBindings returns all account -> Clash exit bindings.
func (m *Manager) ListBindings() []AccountBindingRecord {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]AccountBindingRecord, 0, len(m.bindings))
	for accID, b := range m.bindings {
		exitIP := b.BoundExitIP
		if n, ok := m.nodes[b.NodeID]; ok && n.ExitIP != "" {
			exitIP = n.ExitIP
		}
		out = append(out, AccountBindingRecord{
			AccountID:        accID,
			NodeID:           b.NodeID,
			UTLSProfileID:    b.UTLSProfileID,
			IsShadowFollower: b.IsShadowFollower,
			BoundExitIP:      exitIP,
		})
	}
	return out
}

// GetBinding returns the binding record for accountID if present.
func (m *Manager) GetBinding(accountID string) (AccountBindingRecord, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.bindings[accountID]
	if !ok {
		return AccountBindingRecord{}, false
	}
	exitIP := b.BoundExitIP
	if n, exists := m.nodes[b.NodeID]; exists && n.ExitIP != "" {
		exitIP = n.ExitIP
	}
	return AccountBindingRecord{
		AccountID:        accountID,
		NodeID:           b.NodeID,
		UTLSProfileID:    b.UTLSProfileID,
		IsShadowFollower: b.IsShadowFollower,
		BoundExitIP:      exitIP,
	}, true
}

// AllocatedPorts returns the set of listener ports currently held by known nodes.
func (m *Manager) AllocatedPorts() map[int]struct{} {
	m.mu.RLock()
	defer m.mu.RUnlock()
	used := make(map[int]struct{}, len(m.nodes))
	for _, n := range m.nodes {
		used[n.ListenerPort] = struct{}{}
	}
	return used
}

// BoundCount returns how many accounts currently bind to nodeID.
func (m *Manager) BoundCount(nodeID string) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	count := 0
	for _, b := range m.bindings {
		if b.NodeID == nodeID {
			count++
		}
	}
	return count
}

// SetNodeExitCountry records the exit country looked up through the node for exit IP forIP
// (country "" records a failed lookup, so it is retried later rather than on every probe).
func (m *Manager) SetNodeExitCountry(nodeID, country, forIP string, at time.Time) (Node, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.nodes[nodeID]
	if !ok {
		return Node{}, ErrNodeNotFound
	}
	ts := at.UTC()
	n.ExitCountry = country
	n.ExitCountryIP = forIP
	n.ExitCountryAt = &ts
	return cloneNode(*n), nil
}

// SetNodePlatformChecks stores fresh platform results, replacing older ones per platform.
func (m *Manager) SetNodePlatformChecks(nodeID string, checks []PlatformCheck) (Node, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.nodes[nodeID]
	if !ok {
		return Node{}, ErrNodeNotFound
	}
	merged := make([]PlatformCheck, 0, len(n.PlatformChecks)+len(checks))
	fresh := make(map[string]struct{}, len(checks))
	for _, c := range checks {
		fresh[c.Platform] = struct{}{}
	}
	for _, old := range n.PlatformChecks {
		if _, replaced := fresh[old.Platform]; !replaced {
			merged = append(merged, old)
		}
	}
	merged = append(merged, checks...)
	slices.SortFunc(merged, func(a, b PlatformCheck) int { return strings.Compare(a.Platform, b.Platform) })
	n.PlatformChecks = merged
	return cloneNode(*n), nil
}

func cloneTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := *t
	return &c
}

func cloneNode(in Node) Node {
	out := in
	if in.RawConfig != nil {
		out.RawConfig = maps.Clone(in.RawConfig)
	}
	out.LastProbedAt = cloneTime(in.LastProbedAt)
	out.ExitCountryAt = cloneTime(in.ExitCountryAt)
	out.PlatformChecks = slices.Clone(in.PlatformChecks)
	return out
}
