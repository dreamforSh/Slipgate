package clashpool

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

type cannedAnswer struct {
	status   int
	body     string
	header   map[string]string
	location string
	err      error
}

// scripted answers by request URL; a slice answers successive calls in order (last one repeats).
type scripted struct {
	mu      sync.Mutex
	answers map[string][]cannedAnswer
	seen    map[string]int
}

func (s *scripted) do(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen == nil {
		s.seen = map[string]int{}
	}
	key := req.URL.String()
	list, ok := s.answers[key]
	if !ok || len(list) == 0 {
		return nil, errors.New("dial tcp: connection refused")
	}
	i := min(s.seen[key], len(list)-1)
	s.seen[key]++
	a := list[i]
	if a.err != nil {
		return nil, a.err
	}
	h := http.Header{}
	for k, v := range a.header {
		h.Set(k, v)
	}
	if a.location != "" {
		h.Set("Location", a.location)
	}
	return &http.Response{StatusCode: a.status, Header: h, Body: io.NopCloser(strings.NewReader(a.body)), Request: req}, nil
}

func probeFor(t *testing.T, platform string) PlatformProbe {
	t.Helper()
	for _, p := range DefaultPlatformProbes() {
		if p.Platform == platform {
			p.ConfirmDelay = time.Millisecond
			return p
		}
	}
	t.Fatalf("no probe for %s", platform)
	return PlatformProbe{}
}

func runScripted(t *testing.T, platform, country string, answers map[string][]cannedAnswer) PlatformCheck {
	t.Helper()
	s := &scripted{answers: answers}
	return probeFor(t, platform).Run(context.Background(), s.do, country)
}

const (
	openAIModels   = "https://api.openai.com/v1/models"
	openAICookies  = "https://api.openai.com/compliance/cookie_requirements"
	anthropicAPI   = "https://api.anthropic.com/v1/models"
	claudeInstall  = "https://claude.ai/install.sh"
	geminiApp      = "https://gemini.google.com/app?hl=en"
	xaiModels      = "https://api.x.ai/v1/models"
	grokHome       = "https://grok.com/"
	cfChallengeDoc = `<!DOCTYPE html><html><head><title>Just a moment...</title></head><body><script>window._cf_chl_opt={}</script></body></html>`
)

func TestOpenAIProbe(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		country    string
		answers    map[string][]cannedAnswer
		wantStatus PlatformStatus
		wantReason string
	}{
		{
			name:       "keyless 401 means the country gate passed",
			answers:    map[string][]cannedAnswer{openAIModels: {{status: 401, body: `{"error":{"message":"Missing bearer authentication in header","type":"invalid_request_error","param":null,"code":null}}`, header: map[string]string{"WWW-Authenticate": `Bearer realm="OpenAI API"`}}}},
			wantStatus: PlatformAvailable, wantReason: "api_reachable",
		},
		{
			name:       "unsupported country",
			answers:    map[string][]cannedAnswer{openAIModels: {{status: 403, body: `{"error":{"code":"unsupported_country_region_territory","message":"Country, region, or territory not supported","param":null,"type":"request_forbidden"}}`}}},
			wantStatus: PlatformRestricted, wantReason: "unsupported_country",
		},
		{
			name: "challenge on the API, cookie endpoint decides",
			answers: map[string][]cannedAnswer{
				openAIModels:  {{status: 403, body: cfChallengeDoc, header: map[string]string{"cf-mitigated": "challenge"}}},
				openAICookies: {{status: 200, body: `{"cookie_consent_required": false}`}},
			},
			wantStatus: PlatformAvailable, wantReason: "api_reachable",
		},
		{
			name:       "both inconclusive: unknown even in a supported country",
			country:    "JP",
			answers:    map[string][]cannedAnswer{openAIModels: {{status: 503, body: "upstream"}}, openAICookies: {{status: 429, body: "slow down"}}},
			wantStatus: PlatformUnknown, wantReason: "rate_limited",
		},
		{
			name:       "unreachable from an unsupported country: the official list decides",
			country:    "hk",
			answers:    map[string][]cannedAnswer{},
			wantStatus: PlatformRestricted, wantReason: "country_list:HK",
		},
	}
	for _, tc := range cases {
		got := runScripted(t, PlatformOpenAI, tc.country, tc.answers)
		if got.Status != tc.wantStatus || got.Reason != tc.wantReason || got.Platform != PlatformOpenAI || got.CheckedAt.IsZero() {
			t.Errorf("%s: got %+v, want %s/%s", tc.name, got, tc.wantStatus, tc.wantReason)
		}
	}
}

func TestAnthropicProbe(t *testing.T) {
	t.Parallel()
	forbidden := cannedAnswer{status: 403, body: `{"error":{"type":"forbidden","message":"Request not allowed"}}`, header: map[string]string{"Content-Type": "application/json"}}
	authErr := cannedAnswer{status: 401, body: `{"type":"error","error":{"type":"authentication_error","message":"x-api-key header is required"},"request_id":"req_1"}`}
	cases := []struct {
		name       string
		answers    map[string][]cannedAnswer
		wantStatus PlatformStatus
		wantReason string
		wantHTTP   int
	}{
		{"keyless 401", map[string][]cannedAnswer{anthropicAPI: {authErr}}, PlatformAvailable, "api_reachable", 401},
		{"edge 403 twice", map[string][]cannedAnswer{anthropicAPI: {forbidden, forbidden}}, PlatformRestricted, "request_not_allowed", 403},
		{"intermittent 403 then 401", map[string][]cannedAnswer{anthropicAPI: {forbidden, authErr}}, PlatformAvailable, "api_reachable", 401},
		{
			"403 then nothing: claude.ai decides",
			map[string][]cannedAnswer{
				anthropicAPI:  {forbidden, {err: errors.New("i/o timeout")}},
				claudeInstall: {{status: 301, location: "https://claude.com/app-unavailable-in-region"}},
			},
			PlatformRestricted, "app_unavailable_in_region", 301,
		},
		{
			"challenge page is not a region verdict",
			map[string][]cannedAnswer{
				anthropicAPI:  {{status: 403, body: `<html><title>Attention Required! | Cloudflare</title>Sorry, you have been blocked</html>`}},
				claudeInstall: {{status: 302, location: "https://downloads.claude.ai/claude-code-releases/bootstrap.sh"}},
			},
			PlatformAvailable, "web_reachable", 302,
		},
	}
	for _, tc := range cases {
		got := runScripted(t, PlatformAnthropic, "", tc.answers)
		if got.Status != tc.wantStatus || got.Reason != tc.wantReason || got.HTTPStatus != tc.wantHTTP {
			t.Errorf("%s: got %+v, want %s/%s/%d", tc.name, got, tc.wantStatus, tc.wantReason, tc.wantHTTP)
		}
	}
}

func TestGeminiProbe(t *testing.T) {
	t.Parallel()
	page := func(alpha3 string) cannedAnswer {
		return cannedAnswer{status: 200, body: `<html><script>WIZ_global_data={"x":"[null,2,1,200,\"` + alpha3 + `\"]","45631641":true}</script></html>`}
	}
	cases := []struct {
		name, country string
		answers       map[string][]cannedAnswer
		wantStatus    PlatformStatus
		wantReason    string
	}{
		{"Google says USA", "", map[string][]cannedAnswer{geminiApp: {page("USA")}}, PlatformAvailable, "google_country:USA"},
		{"Google says HKG even if Cloudflare says JP", "JP", map[string][]cannedAnswer{geminiApp: {page("HKG")}}, PlatformRestricted, "google_country:HKG"},
		{"flag only", "", map[string][]cannedAnswer{geminiApp: {{status: 200, body: `{\"45631641\":true}`}}}, PlatformAvailable, "gemini_flag"},
		{"consent wall", "", map[string][]cannedAnswer{geminiApp: {{status: 302, location: "https://consent.google.com/ml?continue=x"}}}, PlatformUnknown, "google_consent_or_sorry"},
		{"sorry page in a blocked country", "RU", map[string][]cannedAnswer{geminiApp: {{status: 302, location: "https://www.google.com/sorry/index"}}}, PlatformRestricted, "country_list:RU"},
		{"unrecognized page", "SG", map[string][]cannedAnswer{geminiApp: {{status: 200, body: "<html></html>"}}}, PlatformUnknown, "unrecognized_page"},
	}
	for _, tc := range cases {
		got := runScripted(t, PlatformGemini, tc.country, tc.answers)
		if got.Status != tc.wantStatus || got.Reason != tc.wantReason {
			t.Errorf("%s: got %+v, want %s/%s", tc.name, got, tc.wantStatus, tc.wantReason)
		}
	}
}

func TestXAIProbe(t *testing.T) {
	t.Parallel()
	noCreds := cannedAnswer{status: 401, body: `{"code":"unauthenticated:no-credentials","error":"No credentials presented."}`}
	plain403 := cannedAnswer{status: 403, body: `{"error":"forbidden"}`}
	cases := []struct {
		name, country string
		answers       map[string][]cannedAnswer
		wantStatus    PlatformStatus
		wantReason    string
	}{
		{"keyless 401", "", map[string][]cannedAnswer{xaiModels: {noCreds}}, PlatformAvailable, "api_reachable"},
		{"403 in a sanctioned country", "IR", map[string][]cannedAnswer{xaiModels: {plain403}}, PlatformRestricted, "forbidden_sanctioned_region"},
		{"403 elsewhere, grok.com loads", "JP", map[string][]cannedAnswer{xaiModels: {plain403}, grokHome: {{status: 200, body: "<html>Grok</html>"}}}, PlatformAvailable, "web_reachable"},
		{"nothing answers: no list to fall back on", "CN", map[string][]cannedAnswer{}, PlatformUnknown, "network: connection refused"},
	}
	for _, tc := range cases {
		got := runScripted(t, PlatformXAI, tc.country, tc.answers)
		if got.Status != tc.wantStatus || got.Reason != tc.wantReason {
			t.Errorf("%s: got %+v, want %s/%s", tc.name, got, tc.wantStatus, tc.wantReason)
		}
	}
}

func TestPlatformProbeHonoursCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := &scripted{answers: map[string][]cannedAnswer{}}
	got := probeFor(t, PlatformOpenAI).Run(ctx, func(req *http.Request) (*http.Response, error) {
		if err := req.Context().Err(); err != nil {
			return nil, err
		}
		return s.do(req)
	}, "")
	if got.Status != PlatformUnknown || !strings.HasPrefix(got.Reason, "network: ") {
		t.Fatalf("cancelled probe = %+v", got)
	}
}
