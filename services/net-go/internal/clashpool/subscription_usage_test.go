package clashpool

import (
	"testing"
	"time"
)

const gib = int64(1) << 30

func TestParseSubscriptionUserinfo(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)

	u, ok := ParseSubscriptionUserinfo("upload=455727941; download=6174315083; total=1073741824000; expire=1798761600", now)
	if !ok || u.Source != UsageSourceHeader || u.UploadBytes != 455727941 || u.DownloadBytes != 6174315083 ||
		u.TotalBytes != 1073741824000 || u.RemainingBytes != 1073741824000-455727941-6174315083 {
		t.Fatalf("usage = %+v ok=%v", u, ok)
	}
	if u.ExpireAt == nil || !u.ExpireAt.Equal(time.Unix(1798761600, 0)) || !u.UpdatedAt.Equal(now) {
		t.Fatalf("expire / updated = %v / %v", u.ExpireAt, u.UpdatedAt)
	}

	// expire=0 means no expiry; floats, odd spacing and unknown keys are tolerated.
	u, ok = ParseSubscriptionUserinfo(" Upload = 1.5e3 ;download=0;total=2048;expire=0; foo=bar ", now)
	if !ok || u.UploadBytes != 1500 || u.TotalBytes != 2048 || u.RemainingBytes != 548 || u.ExpireAt != nil {
		t.Fatalf("lenient usage = %+v ok=%v", u, ok)
	}
	// Millisecond timestamps are scaled down; no total leaves the remainder unknown.
	u, ok = ParseSubscriptionUserinfo("download=10; expire=1798761600000", now)
	if !ok || u.RemainingBytes != -1 || u.ExpireAt == nil || u.ExpireAt.Year() != 2027 {
		t.Fatalf("ms expire usage = %+v ok=%v", u, ok)
	}
	// Used beyond the quota never goes negative.
	if u, _ := ParseSubscriptionUserinfo("upload=10;download=20;total=25", now); u.RemainingBytes != 0 {
		t.Fatalf("over quota remaining = %d", u.RemainingBytes)
	}
	for _, bad := range []string{"", "foo=bar", "upload=-1", "total=abc", "expire=NaN"} {
		if _, ok := ParseSubscriptionUserinfo(bad, now); ok {
			t.Fatalf("ParseSubscriptionUserinfo(%q) should report nothing", bad)
		}
	}
}

func TestUsageFromInfoNodes(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)

	u, ok := UsageFromInfoNodes([]string{"官网：example.com", "剩余流量：98.5 GB", "套餐到期：2027-03-01"}, now)
	if !ok || u.Source != UsageSourceNodeName || u.RemainingBytes != int64(98.5*float64(gib)) || u.TotalBytes != 0 {
		t.Fatalf("remaining-only usage = %+v ok=%v", u, ok)
	}
	if u.ExpireAt == nil || !u.ExpireAt.Equal(time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("expire = %v", u.ExpireAt)
	}

	u, ok = UsageFromInfoNodes([]string{"流量：12G/200G", "过期时间：2027年1月5日"}, now)
	if !ok || u.TotalBytes != 200*gib || u.DownloadBytes != 12*gib || u.RemainingBytes != 188*gib {
		t.Fatalf("used/total usage = %+v ok=%v", u, ok)
	}
	if u.ExpireAt == nil || u.ExpireAt.Month() != time.January || u.ExpireAt.Day() != 5 {
		t.Fatalf("chinese date expire = %v", u.ExpireAt)
	}

	u, ok = UsageFromInfoNodes([]string{"Traffic left: 1.5 TiB", "Total: 2TB", "Expire: 2027/06/30"}, now)
	if !ok || u.RemainingBytes != int64(1.5*float64(int64(1)<<40)) || u.TotalBytes != 2<<40 ||
		u.DownloadBytes != (2<<40)-int64(1.5*float64(int64(1)<<40)) || u.ExpireAt == nil {
		t.Fatalf("english usage = %+v ok=%v", u, ok)
	}

	// Ordinary node names are never read as quota or expiry.
	for _, names := range [][]string{
		{"HK 1G/10G 专线", "🇯🇵 东京 01", "US-LA x1.5"},
		{"剩余流量：很多"},
		{"到期时间：2026-13-40"},
		nil,
	} {
		if u, ok := UsageFromInfoNodes(names, now); ok {
			t.Fatalf("UsageFromInfoNodes(%q) = %+v, want nothing", names, u)
		}
	}
}

func TestParseSize(t *testing.T) {
	t.Parallel()
	cases := map[[2]string]int64{
		{"1", "K"}: 1 << 10, {"1", "kb"}: 1 << 10, {"2", "MiB"}: 2 << 20, {"1.5", "G"}: 3 << 29,
		{"3", "TB"}: 3 << 40, {"1", "PB"}: 1 << 50,
	}
	for in, want := range cases {
		if got, ok := parseSize(in[0], in[1]); !ok || got != want {
			t.Fatalf("parseSize(%q,%q) = %d,%v want %d", in[0], in[1], got, ok, want)
		}
	}
	for _, in := range [][2]string{{"1", ""}, {"1", "B"}, {"x", "G"}, {"1", "Q"}, {"-1", "G"}} {
		if _, ok := parseSize(in[0], in[1]); ok {
			t.Fatalf("parseSize(%q,%q) should fail", in[0], in[1])
		}
	}
}
