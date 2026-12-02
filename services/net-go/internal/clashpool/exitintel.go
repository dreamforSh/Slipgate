package clashpool

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"
)

// Exit intelligence: the exit country and AI platform availability of each node, always measured
// through the node's own local SOCKS5 listener (never from the host), so they describe what an
// upstream sees from the exit. Listeners of disabled, drifted or circuit-open nodes REJECT.

// NodeHTTPDoer sends req through target's authenticated local SOCKS5 listener (remote DNS) and
// returns the first response without following redirects.
type NodeHTTPDoer func(ctx context.Context, target DialTarget, req *http.Request) (*http.Response, error)

// DefaultGeoTraceURLs are Cloudflare trace endpoints answering key=value lines with loc=<ISO2>.
var DefaultGeoTraceURLs = []string{
	"https://www.cloudflare.com/cdn-cgi/trace",
	"https://1.1.1.1/cdn-cgi/trace",
}

const (
	geoLookupTimeout    = 8 * time.Second
	geoRetryAfterFail   = time.Hour
	geoRefreshInterval  = 7 * 24 * time.Hour
	platformStepTimeout = 9 * time.Second
	platformBodyLimit   = 32 << 10
	// platformNodeConcurrency bounds nodes checked at once across all batches (each node runs
	// its platforms in parallel).
	platformNodeConcurrency = 6
)

var platformSem = make(chan struct{}, platformNodeConcurrency)

// SOCKSNodeHTTP is the default NodeHTTPDoer: plain net/http over SOCKS5h with TLS verification.
func SOCKSNodeHTTP(ctx context.Context, target DialTarget, req *http.Request) (*http.Response, error) {
	var auth *proxy.Auth
	if target.SocksUsername != "" || target.SocksPassword != "" {
		auth = &proxy.Auth{User: target.SocksUsername, Password: target.SocksPassword}
	}
	socks, err := proxy.SOCKS5("tcp", target.SOCKSAddr, auth, &net.Dialer{Timeout: 10 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("clashpool: socks5 dialer (%s): %w", target.SOCKSAddr, err)
	}
	ctxDialer, ok := socks.(proxy.ContextDialer)
	if !ok {
		return nil, errors.New("clashpool: socks5 dialer lacks DialContext")
	}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           ctxDialer.DialContext,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		DisableKeepAlives:     true,
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req.WithContext(ctx))
	if err != nil {
		transport.CloseIdleConnections()
		return nil, err
	}
	resp.Body = &closeTransportBody{ReadCloser: resp.Body, transport: transport}
	return resp, nil
}

type closeTransportBody struct {
	io.ReadCloser
	transport *http.Transport
}

func (b *closeTransportBody) Close() error {
	err := b.ReadCloser.Close()
	b.transport.CloseIdleConnections()
	return err
}

// nodeDialTarget is the local SOCKS5 endpoint of n.
func nodeDialTarget(n Node) DialTarget {
	return DialTarget{
		NodeID:        n.ID,
		ProxySlotID:   n.ProxySlotID,
		SOCKSAddr:     fmt.Sprintf("127.0.0.1:%d", n.ListenerPort),
		SocksUsername: n.SocksUsername,
		SocksPassword: n.SocksPassword,
		ExitIP:        n.ExitIP,
	}
}

// nodeListenerActive mirrors ReconcileRuntime: only these nodes get a working (non-REJECT) listener.
func nodeListenerActive(n Node) bool {
	return n.Enabled && !n.DriftUnconfirmed && n.Health != HealthCircuitOpen && len(n.RawConfig) > 0
}

// needsGeoLookup reports whether n's exit country should be (re)looked up now that the node
// answers with exit IP ip: new or changed IP, a failed lookup older than an hour, or a week-old one.
func (c *Coordinator) needsGeoLookup(n Node, ip string, now time.Time) bool {
	if len(c.geoTraceURLs) == 0 || ip == "" {
		return false
	}
	if n.ExitCountryIP != ip || n.ExitCountryAt == nil {
		return true
	}
	age := now.Sub(*n.ExitCountryAt)
	if n.ExitCountry == "" {
		return age >= geoRetryAfterFail
	}
	return age >= geoRefreshInterval
}

// lookupExitCountry asks the trace endpoints, through the node, which country its exit is in.
func (c *Coordinator) lookupExitCountry(ctx context.Context, target DialTarget) (string, error) {
	var lastErr error
	for _, traceURL := range c.geoTraceURLs {
		country, err := func() (string, error) {
			reqCtx, cancel := context.WithTimeout(ctx, geoLookupTimeout)
			defer cancel()
			req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, traceURL, nil)
			if err != nil {
				return "", err
			}
			req.Header.Set("User-Agent", "slipgate-probe/1.0")
			resp, err := c.nodeHTTP(reqCtx, target, req)
			if err != nil {
				return "", err
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
			if err != nil {
				return "", err
			}
			if resp.StatusCode != http.StatusOK {
				return "", fmt.Errorf("trace HTTP %d", resp.StatusCode)
			}
			loc := ParseTraceLoc(string(body))
			if loc == "" {
				return "", errors.New("trace answered without a usable loc")
			}
			return loc, nil
		}()
		if err == nil {
			return country, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("no trace endpoint configured")
	}
	return "", lastErr
}

// ParseTraceLoc extracts the ISO country from a /cdn-cgi/trace body ("loc=JP"); the unknown
// (XX) and Tor (T1) markers yield "".
func ParseTraceLoc(body string) string {
	for _, line := range strings.Split(body, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || key != "loc" {
			continue
		}
		v := strings.ToUpper(strings.TrimSpace(value))
		if len(v) != 2 || v == "XX" || v == "T1" || v[0] < 'A' || v[0] > 'Z' || v[1] < 'A' || v[1] > 'Z' {
			return ""
		}
		return v
	}
	return ""
}

// PlatformCheckOutcome reports one node's platform checks (or why it was skipped).
type PlatformCheckOutcome struct {
	NodeID  string          `json:"nodeId"`
	Name    string          `json:"name"`
	Checks  []PlatformCheck `json:"checks"`
	Skipped string          `json:"skipped,omitempty"`
}

// CheckPlatforms checks AI platform availability through each node's own exit (all enabled nodes
// when nodeIDs is empty), stores the results per node and returns them. Nodes whose listener is
// not active (disabled, drifted, circuit-open, not materialized) are skipped and keep their results.
func (c *Coordinator) CheckPlatforms(ctx context.Context, nodeIDs []string) ([]PlatformCheckOutcome, error) {
	targets := c.selectNodesForProbe(nodeIDs)
	outcomes := make([]PlatformCheckOutcome, len(targets))
	var wg sync.WaitGroup
	for i, n := range targets {
		outcomes[i] = PlatformCheckOutcome{NodeID: n.ID, Name: n.Name, Checks: []PlatformCheck{}}
		switch {
		case !n.Enabled:
			outcomes[i].Skipped = "node_disabled"
			continue
		case n.DriftUnconfirmed:
			outcomes[i].Skipped = "exit_drift_unconfirmed"
			continue
		case !nodeListenerActive(n):
			outcomes[i].Skipped = "node_inactive"
			continue
		}
		wg.Add(1)
		go func(idx int, node Node) {
			defer wg.Done()
			select {
			case platformSem <- struct{}{}:
			case <-ctx.Done():
				outcomes[idx].Skipped = "cancelled"
				return
			}
			defer func() { <-platformSem }()

			checks := c.runPlatformProbes(ctx, node)
			if ctx.Err() != nil {
				outcomes[idx].Skipped = "cancelled"
				return
			}
			outcomes[idx].Checks = checks
			updated, err := c.mgr.SetNodePlatformChecks(node.ID, checks)
			if err != nil {
				return // node vanished meanwhile (subscription removed)
			}
			if err := c.store.UpdateNodePlatformChecks(ctx, updated); err != nil {
				c.logger.Printf("[clashpool] persist platform checks for %s: %v", node.ID, err)
			}
		}(i, n)
	}
	wg.Wait()
	return outcomes, ctx.Err()
}

// runPlatformProbes runs every platform probe for node in parallel.
func (c *Coordinator) runPlatformProbes(ctx context.Context, node Node) []PlatformCheck {
	target := nodeDialTarget(node)
	countryHint := node.ExitCountry
	checks := make([]PlatformCheck, len(c.platformProbes))
	var wg sync.WaitGroup
	for i, probe := range c.platformProbes {
		wg.Add(1)
		go func(idx int, p PlatformProbe) {
			defer wg.Done()
			check := p.Run(ctx, func(req *http.Request) (*http.Response, error) {
				return c.nodeHTTP(req.Context(), target, req)
			}, countryHint)
			check.ExitIP = node.ExitIP
			checks[idx] = check
		}(i, probe)
	}
	wg.Wait()
	return checks
}
