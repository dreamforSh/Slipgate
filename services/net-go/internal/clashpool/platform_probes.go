package clashpool

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// AI platforms checked through each exit.
const (
	PlatformOpenAI    = "openai"
	PlatformAnthropic = "anthropic"
	PlatformGemini    = "gemini"
	PlatformXAI       = "xai"
)

// PlatformProbe checks one AI platform through an exit without credentials.
//
// Steps run in order until one is decisive. Only explicit region markers make a step say
// "restricted"; Cloudflare challenges, Google consent/sorry pages, 429, 5xx, timeouts and TLS
// failures are never decisive. When no step decides, an exit country on the platform's official
// unsupported list still yields "restricted" (reason "country_list:<CC>"), but a list never
// proves availability: everything else stays "unknown" with the last reason.
type PlatformProbe struct {
	Platform string
	Steps    []PlatformProbeStep
	// UnsupportedCountries (ISO alpha-2) from the platform's official supported-regions page.
	UnsupportedCountries map[string]struct{}
	// ConfirmDelay spaces a Confirm step's second request (0 = defaultConfirmDelay).
	ConfirmDelay time.Duration
}

// PlatformProbeStep is one unauthenticated request and how to read its answer.
type PlatformProbeStep struct {
	Method string
	URL    string
	Header map[string]string
	Body   string
	// MaxBody bounds the bytes read (default platformBodyLimit).
	MaxBody int64
	// Confirm re-runs the step once before trusting a "restricted" verdict (edges that 403
	// intermittently); a different second answer wins, an indecisive one leaves it unknown.
	Confirm bool
	// Classify returns the status and a reason code; decisive=false moves on to the next step.
	Classify func(ProbeResponse) (status PlatformStatus, reason string, decisive bool)
}

// ProbeResponse is what a step sees of the platform's answer (redirects are not followed).
type ProbeResponse struct {
	StatusCode int
	Header     http.Header
	Body       string
	Location   string
	// ExitCountry is the exit's country as looked up through the node ("" = unknown).
	ExitCountry string
}

// defaultConfirmDelay spaces the confirmation request of a restricted verdict.
const defaultConfirmDelay = 1500 * time.Millisecond

// Run executes the probe; do sends a request through the exit being checked.
func (p PlatformProbe) Run(ctx context.Context, do func(*http.Request) (*http.Response, error), exitCountry string) PlatformCheck {
	exitCountry = strings.ToUpper(exitCountry)
	confirmDelay := p.ConfirmDelay
	if confirmDelay <= 0 {
		confirmDelay = defaultConfirmDelay
	}
	check := PlatformCheck{Platform: p.Platform, Status: PlatformUnknown, Reason: "no_probe"}
	for _, step := range p.Steps {
		status, reason, httpStatus, decisive := evalStep(ctx, do, step, exitCountry)
		if decisive && status == PlatformRestricted && step.Confirm {
			select {
			case <-ctx.Done():
				decisive, reason = false, "network: cancelled"
			case <-time.After(confirmDelay):
				status2, reason2, httpStatus2, decisive2 := evalStep(ctx, do, step, exitCountry)
				switch {
				case decisive2:
					status, reason, httpStatus = status2, reason2, httpStatus2
				default:
					decisive, reason, httpStatus = false, "inconsistent:"+reason, httpStatus2
				}
			}
		}
		check.Reason, check.HTTPStatus = reason, httpStatus
		if decisive {
			check.Status = status
			check.CheckedAt = time.Now().UTC()
			return check
		}
	}
	if _, blocked := p.UnsupportedCountries[exitCountry]; exitCountry != "" && blocked {
		check.Status = PlatformRestricted
		check.Reason = "country_list:" + exitCountry
		check.HTTPStatus = 0
	}
	check.CheckedAt = time.Now().UTC()
	return check
}

func evalStep(ctx context.Context, do func(*http.Request) (*http.Response, error), step PlatformProbeStep, exitCountry string) (PlatformStatus, string, int, bool) {
	resp, err := runProbeStep(ctx, do, step)
	if err != nil {
		return PlatformUnknown, "network: " + shortError(err), 0, false
	}
	resp.ExitCountry = exitCountry
	if reason := inconclusiveResponse(resp); reason != "" {
		return PlatformUnknown, reason, resp.StatusCode, false
	}
	status, reason, decisive := step.Classify(resp)
	return status, reason, resp.StatusCode, decisive
}

func runProbeStep(ctx context.Context, do func(*http.Request) (*http.Response, error), step PlatformProbeStep) (ProbeResponse, error) {
	stepCtx, cancel := context.WithTimeout(ctx, platformStepTimeout)
	defer cancel()
	method := step.Method
	if method == "" {
		method = http.MethodGet
	}
	var body io.Reader
	if step.Body != "" {
		body = strings.NewReader(step.Body)
	}
	req, err := http.NewRequestWithContext(stepCtx, method, step.URL, body)
	if err != nil {
		return ProbeResponse{}, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	for k, v := range step.Header {
		req.Header.Set(k, v)
	}
	resp, err := do(req)
	if err != nil {
		return ProbeResponse{}, err
	}
	defer resp.Body.Close()
	limit := step.MaxBody
	if limit <= 0 {
		limit = platformBodyLimit
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && len(raw) == 0 {
		return ProbeResponse{}, err
	}
	return ProbeResponse{
		StatusCode: resp.StatusCode,
		Header:     resp.Header,
		Body:       string(raw),
		Location:   resp.Header.Get("Location"),
	}, nil
}

var cloudflareErrorCode = regexp.MustCompile(`(?i)error(?: code)?[: ]+10(0[6-9]|1[0-2]|15|20)\b`)

// inconclusiveResponse names answers that say nothing about region availability: bot challenges
// and blocks, consent walls, rate limits and server errors.
func inconclusiveResponse(r ProbeResponse) string {
	if strings.EqualFold(r.Header.Get("cf-mitigated"), "challenge") {
		return "cloudflare_challenge"
	}
	if strings.Contains(r.Location, "consent.google.com") || strings.Contains(r.Location, "google.com/sorry") {
		return "google_consent_or_sorry"
	}
	if r.StatusCode == http.StatusForbidden || r.StatusCode == http.StatusServiceUnavailable || r.StatusCode == http.StatusTooManyRequests {
		if containsAny(r.Body, "Just a moment", "Attention Required! | Cloudflare", "_cf_chl_opt",
			"/cdn-cgi/challenge-platform/", "Sorry, you have been blocked") || cloudflareErrorCode.MatchString(r.Body) {
			return "cloudflare_challenge"
		}
	}
	switch {
	case r.StatusCode == http.StatusTooManyRequests:
		return "rate_limited"
	case r.StatusCode >= 500:
		return fmt.Sprintf("server_error:%d", r.StatusCode)
	}
	return ""
}

func shortError(err error) string {
	msg := err.Error()
	switch {
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(msg, "deadline exceeded") || strings.Contains(msg, "Client.Timeout"):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case strings.Contains(msg, "connection refused"):
		return "connection refused"
	case strings.Contains(msg, "tls:") || strings.Contains(msg, "x509:"):
		return "tls error"
	}
	if len(msg) > 120 {
		msg = msg[:120]
	}
	return msg
}

func containsAny(s string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}

func countrySet(codes ...string) map[string]struct{} {
	out := make(map[string]struct{}, len(codes))
	for _, c := range codes {
		out[c] = struct{}{}
	}
	return out
}

func unexpected(r ProbeResponse) string {
	return fmt.Sprintf("unexpected_status:%d", r.StatusCode)
}

// isJSON reports whether the answer is an API (JSON) error rather than an HTML edge page.
func isJSON(r ProbeResponse) bool {
	return strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "json") || strings.HasPrefix(strings.TrimSpace(r.Body), "{")
}

// DefaultPlatformProbes returns the built-in probes for OpenAI, Anthropic, Gemini and xAI.
//
// Unsupported lists (sovereign countries only) as published in late 2026:
// OpenAI help.openai.com/en/articles/7947663, Anthropic anthropic.com/legal/supported-regions,
// Gemini API ai.google.dev / aistudio "available regions". xAI publishes none.
func DefaultPlatformProbes() []PlatformProbe {
	return []PlatformProbe{openAIProbe(), anthropicProbe(), geminiProbe(), xaiProbe()}
}

// OpenAI gates by country before authentication: without a key the API answers 401 where it
// serves and 403 unsupported_country_region_territory where it does not.
func openAIProbe() PlatformProbe {
	classify := func(r ProbeResponse) (PlatformStatus, string, bool) {
		switch {
		case containsAny(r.Body, "unsupported_country"):
			return PlatformRestricted, "unsupported_country", true
		case r.StatusCode == http.StatusUnauthorized:
			return PlatformAvailable, "api_reachable", true
		case r.StatusCode == http.StatusOK && strings.Contains(r.Body, "cookie_consent_required"):
			return PlatformAvailable, "api_reachable", true
		}
		return PlatformUnknown, unexpected(r), false
	}
	return PlatformProbe{
		Platform: PlatformOpenAI,
		Steps: []PlatformProbeStep{
			{URL: "https://api.openai.com/v1/models", Classify: classify},
			{
				URL: "https://api.openai.com/compliance/cookie_requirements",
				Header: map[string]string{
					"Authorization": "Bearer null",
					"Origin":        "https://platform.openai.com",
					"Referer":       "https://platform.openai.com/",
				},
				Classify: classify,
			},
		},
		UnsupportedCountries: countrySet("BY", "CN", "CU", "HK", "IR", "KP", "MO", "RU", "SY", "VE"),
	}
}

// Anthropic: without a key the API answers 401 authentication_error where it serves; its edge
// answers 403 forbidden "Request not allowed" (no request id) for unsupported regions, VPNs and
// some hosting networks. claude.ai/install.sh redirects unsupported regions to
// .../app-unavailable-in-region and others to downloads.claude.ai.
func anthropicProbe() PlatformProbe {
	return PlatformProbe{
		Platform: PlatformAnthropic,
		Steps: []PlatformProbeStep{
			{
				URL:     "https://api.anthropic.com/v1/models",
				Header:  map[string]string{"anthropic-version": "2023-06-01"},
				Confirm: true,
				Classify: func(r ProbeResponse) (PlatformStatus, string, bool) {
					switch {
					case r.StatusCode == http.StatusUnauthorized || strings.Contains(r.Body, "authentication_error"):
						return PlatformAvailable, "api_reachable", true
					case r.StatusCode == http.StatusForbidden && isJSON(r) && containsAny(r.Body, "Request not allowed", `"forbidden"`):
						return PlatformRestricted, "request_not_allowed", true
					}
					return PlatformUnknown, unexpected(r), false
				},
			},
			{
				URL: "https://claude.ai/install.sh",
				Classify: func(r ProbeResponse) (PlatformStatus, string, bool) {
					switch {
					case strings.Contains(r.Location, "app-unavailable-in-region"):
						return PlatformRestricted, "app_unavailable_in_region", true
					case r.StatusCode >= 300 && r.StatusCode < 400 && strings.Contains(r.Location, "downloads.claude.ai"):
						return PlatformAvailable, "web_reachable", true
					case r.StatusCode == http.StatusOK:
						return PlatformAvailable, "web_reachable", true
					}
					return PlatformUnknown, unexpected(r), false
				},
			},
		},
		UnsupportedCountries: countrySet("AF", "BY", "CN", "CU", "HK", "IR", "KP", "MM", "MO", "RU", "SY", "VE", "YE"),
	}
}

// geminiPageCountry captures Google's own country verdict embedded in the Gemini web app
// (",2,1,200,\"USA\"", ISO alpha-3); geminiAvailableFlag is a secondary availability marker.
var (
	geminiPageCountry   = regexp.MustCompile(`,2,1,200,\\?"([A-Z]{3})\\?"`)
	geminiAvailableFlag = regexp.MustCompile(`\\?"45631641\\?":true`)
)

// geminiUnsupportedAlpha3 mirrors the Gemini API unsupported list in ISO alpha-3.
var geminiUnsupportedAlpha3 = countrySet("AFG", "BLR", "CHN", "CUB", "HKG", "IRN", "PRK", "MMR", "MAC", "RUS")

// Gemini: the API cannot tell the region without a valid key (403 / API_KEY_INVALID first), so the
// probe reads the country Google itself assigns the exit on gemini.google.com (Google's geo data
// differs from Cloudflare's) and checks it against the Gemini API list.
func geminiProbe() PlatformProbe {
	return PlatformProbe{
		Platform: PlatformGemini,
		Steps: []PlatformProbeStep{{
			URL:     "https://gemini.google.com/app?hl=en",
			Header:  map[string]string{"Cookie": "SOCS=CAI", "Accept": "text/html,application/xhtml+xml"},
			MaxBody: 6 << 20,
			Classify: func(r ProbeResponse) (PlatformStatus, string, bool) {
				if r.StatusCode != http.StatusOK {
					return PlatformUnknown, unexpected(r), false
				}
				if m := geminiPageCountry.FindStringSubmatch(r.Body); m != nil {
					if _, blocked := geminiUnsupportedAlpha3[m[1]]; blocked {
						return PlatformRestricted, "google_country:" + m[1], true
					}
					return PlatformAvailable, "google_country:" + m[1], true
				}
				if geminiAvailableFlag.MatchString(r.Body) {
					return PlatformAvailable, "gemini_flag", true
				}
				return PlatformUnknown, "unrecognized_page", false
			},
		}},
		UnsupportedCountries: countrySet("AF", "BY", "CN", "CU", "HK", "IR", "KP", "MM", "MO", "RU"),
	}
}

// xaiSanctioned approximates where xAI refuses service (its terms bar US-sanctioned regions; no
// official table exists), used only to read a non-challenge 403.
var xaiSanctioned = countrySet("CN", "CU", "IR", "KP", "RU", "SY")

// xAI has no documented region error: a keyless 401 ("No credentials presented") only shows the
// API is reachable from the exit; a plain 403 counts as restricted inside sanctioned regions only.
func xaiProbe() PlatformProbe {
	forbidden := func(r ProbeResponse) (PlatformStatus, string, bool) {
		if _, sanctioned := xaiSanctioned[r.ExitCountry]; sanctioned {
			return PlatformRestricted, "forbidden_sanctioned_region", true
		}
		return PlatformUnknown, "forbidden", false
	}
	return PlatformProbe{
		Platform: PlatformXAI,
		Steps: []PlatformProbeStep{
			{
				URL: "https://api.x.ai/v1/models",
				Classify: func(r ProbeResponse) (PlatformStatus, string, bool) {
					switch r.StatusCode {
					case http.StatusUnauthorized, http.StatusBadRequest:
						return PlatformAvailable, "api_reachable", true
					case http.StatusForbidden:
						return forbidden(r)
					}
					return PlatformUnknown, unexpected(r), false
				},
			},
			{
				URL:    "https://grok.com/",
				Header: map[string]string{"Accept": "text/html,application/xhtml+xml"},
				Classify: func(r ProbeResponse) (PlatformStatus, string, bool) {
					switch {
					case r.StatusCode == http.StatusOK:
						return PlatformAvailable, "web_reachable", true
					case r.StatusCode == http.StatusForbidden:
						return forbidden(r)
					}
					return PlatformUnknown, unexpected(r), false
				},
			},
		},
	}
}
