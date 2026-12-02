package dataplane

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dreamforSh/slipgate/services/net-go/internal/dpbridge"
)

func TestErrorPassthroughMatch(t *testing.T) {
	t.Parallel()
	var set errorPassthroughSet
	set.apply([]ErrorPassthroughRule{
		{ID: "anthropic-only", ErrorCodes: []int{400}, Platforms: []string{"Anthropic"}, MatchMode: "any"},
		{ID: "all-mode", ErrorCodes: []int{429}, Keywords: []string{"Quota Exceeded"}, MatchMode: "all"},
		{ID: "any-mode", ErrorCodes: []int{502}, Keywords: []string{"credit balance"}, MatchMode: "any"},
		{ID: "no-condition", MatchMode: "any"},
		{ID: "catch-403", ErrorCodes: []int{403}, MatchMode: "any"},
	})
	cases := []struct {
		name     string
		platform string
		status   int
		body     string
		want     string
	}{
		{"platform scoped rule hits its platform", "anthropic", 400, `{}`, "anthropic-only"},
		{"platform scoped rule skips others", "openai", 400, `{}`, ""},
		{"all mode needs code and keyword", "openai", 429, `{"error":"quota exceeded for today"}`, "all-mode"},
		{"all mode refuses code alone", "openai", 429, `{"error":"slow down"}`, ""},
		{"any mode takes the keyword alone", "gemini", 400, `{"error":{"message":"Your CREDIT BALANCE is too low"}}`, "any-mode"},
		{"any mode takes the code alone", "gemini", 502, `bad gateway`, "any-mode"},
		{"rules without conditions never match", "openai", 418, `teapot`, ""},
		{"first rule in order wins", "anthropic", 403, `credit balance`, "any-mode"},
		{"success never matches", "openai", 200, `credit balance`, ""},
	}
	for _, tc := range cases {
		rule, ok := set.match(tc.platform, tc.status, []byte(tc.body))
		got := ""
		if ok {
			got = rule.ID
		}
		if got != tc.want {
			t.Fatalf("%s: matched %q, want %q", tc.name, got, tc.want)
		}
	}
	// Keywords past the first 8 KiB are not searched.
	far := strings.Repeat("x", errorPassthroughBodyMatchBytes) + "credit balance"
	if _, ok := set.match("openai", 400, []byte(far)); ok {
		t.Fatal("keyword beyond the match window should not hit")
	}
	if set.empty() {
		t.Fatal("set with rules reported empty")
	}
	set.apply(nil)
	if !set.empty() {
		t.Fatal("an empty snapshot must clear the rules")
	}

	keep := ErrorPassthroughRule{PassthroughCode: true, PassthroughBody: true}
	if s, m := keep.outcome(429, "upstream says"); s != 429 || m != "upstream says" {
		t.Fatalf("passthrough outcome = %d %q", s, m)
	}
	replace := ErrorPassthroughRule{ResponseCode: 503, CustomMessage: "busy, retry later"}
	if s, m := replace.outcome(400, "upstream says"); s != 503 || m != "busy, retry later" {
		t.Fatalf("replacing outcome = %d %q", s, m)
	}
	// A replacement without a usable value keeps the upstream one.
	broken := ErrorPassthroughRule{ResponseCode: 42}
	if s, m := broken.outcome(400, "upstream says"); s != 400 || m != "upstream says" {
		t.Fatalf("broken rule outcome = %d %q", s, m)
	}
}

// passthroughHarness runs one account (openai, direct_api) whose upstream answers `status`/`body`.
type passthroughHarness struct {
	coord       *Coordinator
	apiKey      string
	upstreamURL string
	mu          sync.Mutex
	errors      []RequestErrorReport
}

func newPassthroughHarness(t *testing.T, status int, body string) *passthroughHarness {
	t.Helper()
	const (
		vaultSecret   = "error-passthrough-vault-secret"
		internalToken = "error-passthrough-internal-token"
	)
	h := &passthroughHarness{apiKey: "sk-sg-feedfacefeedfacefeedfacefeedfacefeedface"}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(upstream.Close)

	bff := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/internal/dataplane/request-errors" {
			var batch struct {
				Items []RequestErrorReport `json:"items"`
			}
			_ = json.NewDecoder(r.Body).Decode(&batch)
			h.mu.Lock()
			h.errors = append(h.errors, batch.Items...)
			h.mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(bff.Close)

	coreLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen core: %v", err)
	}
	t.Cleanup(func() { _ = coreLn.Close() })
	go func() {
		for {
			conn, err := coreLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				f, err := dpbridge.ReadFrame(c)
				if err != nil {
					return
				}
				if _, authErr := dpbridge.UnwrapAuthPayload(f.Flags, f.Payload, internalToken); authErr != nil {
					return
				}
				switch f.Type {
				case dpbridge.FrameSyncState:
					_ = dpbridge.WriteFrame(c, dpbridge.Frame{StreamID: f.StreamID, Type: dpbridge.FrameSyncAck, Flags: dpbridge.FlagEndStream, Payload: []byte(`{"ok":true}`)})
				case dpbridge.FrameReqHeaders:
					resp := `{"engine":"slipgate-core","action":"dispatch","status":200,"holdId":7,"userId":"u1","apiKeyId":"k1","groupId":"g1","accountId":"acc_err","provider":"openai","executionMode":"direct_api","authKind":"api_key","publicModel":"gpt-4o","upstreamModel":"gpt-4o"}`
					_ = dpbridge.WriteFrame(c, dpbridge.Frame{StreamID: f.StreamID, Type: dpbridge.FrameDispatchDirective, Flags: dpbridge.FlagEndStream, Payload: []byte(resp)})
				case dpbridge.FrameSettleReport:
					_ = dpbridge.WriteFrame(c, dpbridge.Frame{StreamID: f.StreamID, Type: dpbridge.FrameSettleAck, Flags: dpbridge.FlagEndStream, Payload: []byte(`{"ok":true,"settledCostNanoUsd":"0","balanceAfterNanoUsd":"1000000"}`)})
				}
			}(conn)
		}
	}()

	h.coord = NewCoordinator(CoordinatorOptions{
		CoreIPC:               coreLn.Addr().String(),
		BFFOrigin:             bff.URL,
		InternalToken:         internalToken,
		VaultSecret:           vaultSecret,
		AllowPrivateUpstreams: true,
	})
	h.upstreamURL = upstream.URL
	return h
}

// sync publishes the test account (its credential points at the fake upstream) and the rules.
func (h *passthroughHarness) sync(t *testing.T, revision int64, rules []ErrorPassthroughRule) {
	t.Helper()
	enc, err := h.coord.Vault().EncryptHex(h.upstreamURL + "/v1|sk-upstream")
	if err != nil {
		t.Fatalf("encrypt credential: %v", err)
	}
	if _, err := h.coord.SyncSnapshot(context.Background(), SyncSnapshot{
		RevisionUnixMs: revision,
		Accounts: []SyncAccountInput{{
			ID: "acc_err", GroupID: "g1", Platform: "openai", ExecutionMode: "direct_api", AuthKind: "api_key",
			CredentialsEncHex: enc, MaxConcurrency: 4, Status: "active",
		}},
		APIKeys:               []SyncApiKeyInput{{ID: "k1", UserID: "u1", GroupID: "g1", KeyHashHex: sha256HexOf(h.apiKey), Enabled: true}},
		ErrorPassthroughRules: rules,
	}); err != nil {
		t.Fatalf("sync snapshot: %v", err)
	}
}

func (h *passthroughHarness) call(t *testing.T, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+h.apiKey)
	req.Header.Set("x-api-key", h.apiKey)
	h.coord.HandleHTTP(rec, req)
	return rec
}

func (h *passthroughHarness) flushedErrors(t *testing.T) []RequestErrorReport {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	h.coord.FlushRequestErrors(ctx)
	h.mu.Lock()
	defer h.mu.Unlock()
	out := append([]RequestErrorReport(nil), h.errors...)
	h.errors = nil
	return out
}

func TestErrorPassthroughRewritesTheFinalUpstreamError(t *testing.T) {
	t.Parallel()
	const upstreamBody = `{"error":{"type":"invalid_request_error","code":"insufficient_quota","message":"Your credit balance is too low to access the API."}}`
	h := newPassthroughHarness(t, http.StatusBadRequest, upstreamBody)
	chat := `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`

	// No rules: the upstream error is relayed as before and recorded.
	h.sync(t, 1, nil)
	rec := h.call(t, "/v1/chat/completions", chat)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "credit balance is too low") {
		t.Fatalf("without rules: %d %s", rec.Code, rec.Body.String())
	}
	if errs := h.flushedErrors(t); len(errs) != 1 || errs[0].StatusCode != 400 || errs[0].UpstreamStatus != 400 {
		t.Fatalf("without rules the error is recorded as is: %+v", errs)
	}

	// A rule scoped to another platform is ignored; the matching one masks status and message and
	// keeps the error out of the request error center.
	h.sync(t, 2, []ErrorPassthroughRule{
		{ID: "other-platform", ErrorCodes: []int{400}, MatchMode: "any", Platforms: []string{"anthropic"}, ResponseCode: 500, CustomMessage: "wrong"},
		{ID: "mask-billing", Keywords: []string{"credit balance"}, MatchMode: "any", Platforms: []string{"openai"},
			ResponseCode: 503, CustomMessage: "服务暂时不可用，请稍后再试", SkipMonitoring: true},
	})
	rec = h.call(t, "/v1/chat/completions", chat)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("masked status = %d, body %s", rec.Code, rec.Body.String())
	}
	var openAIErr struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &openAIErr); err != nil {
		t.Fatalf("decode masked error: %v (%s)", err, rec.Body.String())
	}
	if openAIErr.Error.Message != "服务暂时不可用，请稍后再试" || openAIErr.Error.Type != "upstream_error" || openAIErr.Error.Code != "upstream_error" {
		t.Fatalf("masked error leaked or lost: %+v", openAIErr.Error)
	}
	if strings.Contains(rec.Body.String(), "credit balance") || strings.Contains(rec.Body.String(), "insufficient_quota") {
		t.Fatalf("upstream details leaked: %s", rec.Body.String())
	}
	if rec.Header().Get("Retry-After") != "7" {
		t.Fatalf("retry hints should still be forwarded, got %q", rec.Header().Get("Retry-After"))
	}
	if errs := h.flushedErrors(t); len(errs) != 0 {
		t.Fatalf("skipMonitoring must keep the error out of the error center: %+v", errs)
	}

	// Keeping the message but replacing the status: the record shows both statuses, the Anthropic
	// caller gets its own envelope with the upstream message and structured code.
	h.sync(t, 3, []ErrorPassthroughRule{
		{ID: "status-only", ErrorCodes: []int{400}, MatchMode: "all", Keywords: []string{"CREDIT"}, ResponseCode: 402, PassthroughBody: true},
	})
	rec = h.call(t, "/v1/messages", `{"model":"gpt-4o","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusPaymentRequired {
		t.Fatalf("status-only rule: %d %s", rec.Code, rec.Body.String())
	}
	var anthropicErr struct {
		Type  string `json:"type"`
		Error struct {
			Message string `json:"message"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &anthropicErr); err != nil {
		t.Fatalf("decode anthropic error: %v (%s)", err, rec.Body.String())
	}
	if anthropicErr.Type != "error" || !strings.Contains(anthropicErr.Error.Message, "credit balance is too low") || anthropicErr.Error.Code != "insufficient_quota" {
		t.Fatalf("passthrough body lost the upstream error: %s", rec.Body.String())
	}
	errs := h.flushedErrors(t)
	if len(errs) != 1 || errs[0].StatusCode != http.StatusPaymentRequired || errs[0].UpstreamStatus != http.StatusBadRequest {
		t.Fatalf("recorded error should carry the client and upstream statuses: %+v", errs)
	}
}
