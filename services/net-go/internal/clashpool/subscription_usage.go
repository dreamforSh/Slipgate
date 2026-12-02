package clashpool

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Subscription usage: the traffic quota and expiry a Clash provider reports for a subscription.
// Providers send it in the `subscription-userinfo` response header
// ("upload=…; download=…; total=…; expire=<unix seconds>"), and many also put it in
// info-only "nodes" ("剩余流量：98.5 GB", "套餐到期：2026-03-01") that the exclude regex drops.

// Usage sources.
const (
	UsageSourceHeader   = "header"    // subscription-userinfo response header
	UsageSourceNodeName = "node_name" // info "nodes" in the feed
)

// SubscriptionUsage is the provider-reported traffic and expiry of a subscription.
type SubscriptionUsage struct {
	Source string `json:"source"`
	// UploadBytes / DownloadBytes are the bytes used so far (header only).
	UploadBytes   int64 `json:"uploadBytes"`
	DownloadBytes int64 `json:"downloadBytes"`
	// TotalBytes is the quota (0 = not reported).
	TotalBytes int64 `json:"totalBytes"`
	// RemainingBytes is what is left (-1 = not reported; derived from the header when it has a total).
	RemainingBytes int64      `json:"remainingBytes"`
	ExpireAt       *time.Time `json:"expireAt,omitempty"`
	UpdatedAt      time.Time  `json:"updatedAt"`
}

func (u *SubscriptionUsage) clone() *SubscriptionUsage {
	if u == nil {
		return nil
	}
	c := *u
	c.ExpireAt = cloneTime(u.ExpireAt)
	return &c
}

// ParseSubscriptionUserinfo reads a subscription-userinfo header. ok is false when the header
// carries none of upload / download / total / expire.
func ParseSubscriptionUserinfo(header string, now time.Time) (SubscriptionUsage, bool) {
	usage := SubscriptionUsage{Source: UsageSourceHeader, RemainingBytes: -1, UpdatedAt: now.UTC()}
	found := false
	for _, part := range strings.Split(header, ";") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		f, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
			continue
		}
		n := int64(math.Min(f, math.MaxInt64))
		switch key {
		case "upload":
			usage.UploadBytes, found = n, true
		case "download":
			usage.DownloadBytes, found = n, true
		case "total":
			usage.TotalBytes, found = n, true
		case "expire":
			found = true
			if n <= 0 {
				continue // 0 = never expires
			}
			if n > 1e12 { // a few providers send milliseconds
				n /= 1000
			}
			at := time.Unix(n, 0).UTC()
			usage.ExpireAt = &at
		}
	}
	if !found {
		return SubscriptionUsage{}, false
	}
	if usage.TotalBytes > 0 {
		usage.RemainingBytes = max(0, usage.TotalBytes-usage.UploadBytes-usage.DownloadBytes)
	}
	return usage, true
}

// Every pattern is anchored on a traffic or expiry keyword, so ordinary node names such as
// "HK 1G/10G" are never read as a quota. Sizes need a unit (K/M/G/T/P, optional i and B).
var (
	// "剩余流量：98.5 GB", "流量剩余 1.2T", "Traffic left: 300 GiB", "Remaining 12.5GB"
	reRemaining = regexp.MustCompile(`(?i)(?:剩余流量|流量剩余|剩余|remaining(?:\s+traffic)?|traffic\s+left)\s*[:：=]?\s*([\d.]+)\s*([KMGTP]I?B?)\b`)
	// "流量：12.3G/200G", "已用 12.3 GB / 200 GB", "Used 12.3 GB of 200 GB" (with a traffic keyword)
	reUsedTotal   = regexp.MustCompile(`(?i)([\d.]+)\s*([KMGTP]I?B?)\s*(?:/|／|of)\s*([\d.]+)\s*([KMGTP]I?B?)\b`)
	reTrafficWord = regexp.MustCompile(`(?i)流量|已用|traffic|used`)
	// "总流量：200 GB", "套餐流量 1T", "Total: 500GB"
	reTotal = regexp.MustCompile(`(?i)(?:总流量|套餐流量|总量|total(?:\s+traffic)?)\s*[:：=]?\s*([\d.]+)\s*([KMGTP]I?B?)\b`)
	// "套餐到期：2026-03-01", "到期时间 2026/3/1", "过期时间：2026年3月1日", "Expire: 2026-03-01"
	reExpire = regexp.MustCompile(`(?i)(?:到期|过期|有效期|expire[sd]?|expiry|expiration)[^\d]{0,12}(\d{4})\s*[-/.年]\s*(\d{1,2})\s*[-/.月]\s*(\d{1,2})`)
)

var sizeMultipliers = map[string]float64{"K": 1 << 10, "M": 1 << 20, "G": 1 << 30, "T": 1 << 40, "P": 1 << 50}

// parseSize turns "98.5" + "GB" into bytes (binary multiples, as airports use them).
func parseSize(num, unit string) (int64, bool) {
	f, err := strconv.ParseFloat(num, 64)
	if err != nil || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	u := strings.TrimSuffix(strings.TrimSuffix(strings.ToUpper(strings.TrimSpace(unit)), "B"), "I")
	mult, ok := sizeMultipliers[u]
	if !ok {
		return 0, false
	}
	v := f * mult
	if v > math.MaxInt64 {
		return 0, false
	}
	return int64(v), true
}

// UsageFromInfoNodes reads remaining / used / total traffic and the expiry date out of the
// info-only node names a provider puts in its feed. Dates are taken as UTC midnight. ok is false
// when none of the names says anything about traffic or expiry.
func UsageFromInfoNodes(names []string, now time.Time) (SubscriptionUsage, bool) {
	usage := SubscriptionUsage{Source: UsageSourceNodeName, RemainingBytes: -1, UpdatedAt: now.UTC()}
	found := false
	for _, name := range names {
		if m := reExpire.FindStringSubmatch(name); m != nil && usage.ExpireAt == nil {
			y, _ := strconv.Atoi(m[1])
			mo, _ := strconv.Atoi(m[2])
			d, _ := strconv.Atoi(m[3])
			if y >= 2000 && y <= 2200 && mo >= 1 && mo <= 12 && d >= 1 && d <= 31 {
				at := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
				usage.ExpireAt = &at
				found = true
			}
		}
		if m := reUsedTotal.FindStringSubmatch(name); m != nil && usage.TotalBytes == 0 && reTrafficWord.MatchString(name) {
			used, okUsed := parseSize(m[1], m[2])
			total, okTotal := parseSize(m[3], m[4])
			if okUsed && okTotal && total > 0 {
				usage.DownloadBytes = used // the split between up and down is unknown
				usage.TotalBytes = total
				usage.RemainingBytes = max(0, total-used)
				found = true
				continue
			}
		}
		if m := reRemaining.FindStringSubmatch(name); m != nil && usage.RemainingBytes < 0 {
			if n, ok := parseSize(m[1], m[2]); ok {
				usage.RemainingBytes = n
				found = true
			}
		}
		if m := reTotal.FindStringSubmatch(name); m != nil && usage.TotalBytes == 0 {
			if n, ok := parseSize(m[1], m[2]); ok && n > 0 {
				usage.TotalBytes = n
				found = true
			}
		}
	}
	if !found {
		return SubscriptionUsage{}, false
	}
	if usage.TotalBytes > 0 && usage.RemainingBytes >= 0 && usage.DownloadBytes == 0 && usage.UploadBytes == 0 {
		usage.DownloadBytes = max(0, usage.TotalBytes-usage.RemainingBytes)
	}
	return usage, true
}
