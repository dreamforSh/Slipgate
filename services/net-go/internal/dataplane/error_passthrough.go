package dataplane

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// ErrorPassthroughRule mirrors DataPlaneSyncErrorPassthroughRuleSchema from @slipgate/contracts: a
// global admin rule deciding how an upstream error that reaches the caller is answered (sub2api
// parity). The snapshot carries enabled rules only, already in evaluation order.
//
// A rule matches on upstream status codes and/or case-insensitive keywords in the first 8 KiB of
// the error body: MatchMode "any" needs either kind of condition, "all" every kind the rule
// configures (a keyword list is still "any keyword"). Empty Platforms means every platform. A hit
// keeps the upstream status or sends ResponseCode, keeps the upstream message or sends
// CustomMessage, and SkipMonitoring keeps the error out of the request error center. Rules only
// touch the final answer: failover eligibility and account cooldowns are decided before them.
type ErrorPassthroughRule struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	ErrorCodes      []int    `json:"errorCodes"`
	Keywords        []string `json:"keywords"`
	MatchMode       string   `json:"matchMode"`
	Platforms       []string `json:"platforms"`
	PassthroughCode bool     `json:"passthroughCode"`
	ResponseCode    int      `json:"responseCode"`
	PassthroughBody bool     `json:"passthroughBody"`
	CustomMessage   string   `json:"customMessage"`
	SkipMonitoring  bool     `json:"skipMonitoring"`
}

// errorPassthroughBodyMatchBytes bounds the keyword search (ERROR_PASSTHROUGH_BODY_MATCH_BYTES).
const errorPassthroughBodyMatchBytes = 8 << 10

// compiledPassthroughRule pre-computes the lookups a match needs.
type compiledPassthroughRule struct {
	rule      ErrorPassthroughRule
	codes     map[int]struct{}
	keywords  []string
	platforms map[string]struct{}
}

// errorPassthroughSet is the coordinator's current rule list, swapped whole on each snapshot.
type errorPassthroughSet struct {
	mu    sync.RWMutex
	rules []compiledPassthroughRule
}

// apply replaces the rules (snapshot order kept). Rules without any condition can never match
// and are dropped.
func (s *errorPassthroughSet) apply(rules []ErrorPassthroughRule) {
	compiled := make([]compiledPassthroughRule, 0, len(rules))
	for _, r := range rules {
		cr := compiledPassthroughRule{rule: r}
		if len(r.ErrorCodes) > 0 {
			cr.codes = make(map[int]struct{}, len(r.ErrorCodes))
			for _, code := range r.ErrorCodes {
				cr.codes[code] = struct{}{}
			}
		}
		for _, kw := range r.Keywords {
			if kw = strings.ToLower(strings.TrimSpace(kw)); kw != "" {
				cr.keywords = append(cr.keywords, kw)
			}
		}
		if len(cr.codes) == 0 && len(cr.keywords) == 0 {
			continue
		}
		if len(r.Platforms) > 0 {
			cr.platforms = make(map[string]struct{}, len(r.Platforms))
			for _, p := range r.Platforms {
				if p = strings.ToLower(strings.TrimSpace(p)); p != "" {
					cr.platforms[p] = struct{}{}
				}
			}
		}
		compiled = append(compiled, cr)
	}
	s.mu.Lock()
	s.rules = compiled
	s.mu.Unlock()
}

// empty reports whether no rule is configured (lets the hot path skip peeking at error bodies).
func (s *errorPassthroughSet) empty() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.rules) == 0
}

// match returns the first rule matching an upstream error of `platform`.
func (s *errorPassthroughSet) match(platform string, status int, body []byte) (ErrorPassthroughRule, bool) {
	s.mu.RLock()
	rules := s.rules
	s.mu.RUnlock()
	if len(rules) == 0 || status < 400 {
		return ErrorPassthroughRule{}, false
	}
	lowerPlatform := strings.ToLower(strings.TrimSpace(platform))
	var lowerBody string
	lowered := false
	bodyHas := func(keywords []string) bool {
		if !lowered {
			b := body
			if len(b) > errorPassthroughBodyMatchBytes {
				b = b[:errorPassthroughBodyMatchBytes]
			}
			lowerBody = strings.ToLower(string(b))
			lowered = true
		}
		for _, kw := range keywords {
			if strings.Contains(lowerBody, kw) {
				return true
			}
		}
		return false
	}
	for i := range rules {
		cr := &rules[i]
		if cr.platforms != nil {
			if _, ok := cr.platforms[lowerPlatform]; !ok {
				continue
			}
		}
		hasCodes := len(cr.codes) > 0
		hasKeywords := len(cr.keywords) > 0
		codeHit := false
		if hasCodes {
			_, codeHit = cr.codes[status]
		}
		var hit bool
		if cr.rule.MatchMode == "all" {
			hit = (!hasCodes || codeHit) && (!hasKeywords || bodyHas(cr.keywords))
		} else {
			hit = codeHit || (hasKeywords && bodyHas(cr.keywords))
		}
		if hit {
			return cr.rule, true
		}
	}
	return ErrorPassthroughRule{}, false
}

// outcome is the status and message the caller gets under this rule.
func (r ErrorPassthroughRule) outcome(upstreamStatus int, upstreamMessage string) (int, string) {
	status := upstreamStatus
	if !r.PassthroughCode && r.ResponseCode >= 400 && r.ResponseCode <= 599 {
		status = r.ResponseCode
	}
	message := upstreamMessage
	if !r.PassthroughBody && strings.TrimSpace(r.CustomMessage) != "" {
		message = r.CustomMessage
	}
	return status, message
}

// matchErrorPassthrough checks the final upstream error against the global rules. The body bytes
// it reads are put back, so whatever relays the response still sees all of it.
func (c *Coordinator) matchErrorPassthrough(platform string, resp *http.Response) (ErrorPassthroughRule, bool) {
	if resp == nil || resp.StatusCode < 400 || c.errorPassthrough.empty() {
		return ErrorPassthroughRule{}, false
	}
	return c.errorPassthrough.match(platform, resp.StatusCode, peekErrorBody(resp, errorPassthroughBodyMatchBytes))
}

// relayErrorPassthrough answers an upstream error under a matched rule in the caller's protocol.
// The metrics keep the real upstream status and error (settlement, request error center); only
// the answer changes. With the upstream message replaced, the upstream error type and code go too.
func relayErrorPassthrough(w http.ResponseWriter, resp *http.Response, egress CodecKind, turn *CanonicalTurn, rule ErrorPassthroughRule) RelayMetrics {
	metrics := RelayMetrics{UpstreamStatus: resp.StatusCode, EgressCodec: egress}
	metrics.Window5hUsedBps, metrics.Window7dUsedBps = extractQuotaWatermarks(resp.Header)
	rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	copyRetryHeaders(w.Header(), resp.Header)
	errType, errCode, message := extractUpstreamError(rawErr, resp.Status)
	metrics.ErrorType = errType
	metrics.ErrorCode = errCode
	metrics.ErrorMessage = message
	metrics.ErrorBody = truncateUTF8(string(rawErr), requestErrorMaxBodyLen)

	status, outMessage := rule.outcome(resp.StatusCode, message)
	outType := firstNonEmpty(errType, "upstream_error")
	outCode := firstNonEmpty(errCode, "upstream_http_"+strconv.Itoa(status))
	if !rule.PassthroughBody && strings.TrimSpace(rule.CustomMessage) != "" {
		outType, outCode = "upstream_error", "upstream_error"
	}
	WriteProtocolError(w, turn.IngressCodec, status, outType, outCode, outMessage)
	return metrics
}

// errorPassthroughClientStatus is the status a caller got for an upstream error (rule applied).
func errorPassthroughClientStatus(rule ErrorPassthroughRule, matched bool, upstreamStatus int) int {
	if !matched {
		return upstreamStatus
	}
	status, _ := rule.outcome(upstreamStatus, "")
	return status
}
