package clashpool

import "testing"

func TestCountryFromName(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"🇯🇵 东京 01":                "JP",
		"🇺🇸 美国 | 原生 IP":           "US",
		"香港 HKT 家宽":               "HK",
		"中国香港 IPLC":               "HK",
		"台湾 HiNet 02":             "TW",
		"新加坡-AWS":                 "SG",
		"日本大阪 x1.5":               "JP",
		"美国 CN2 GIA 洛杉矶":          "US",
		"广港 IPLC 日本 01":           "JP",
		"白俄罗斯 01":                 "BY",
		"印度尼西亚 雅加达":               "ID",
		"印度 孟买":                   "IN",
		"澳洲悉尼":                    "AU",
		"HK01":                    "HK",
		"JP-Tokyo-03":             "JP",
		"UK London":               "GB",
		"US-LosAngeles-02":        "US",
		"Hong Kong 05":            "HK",
		"Singapore Premium":       "SG",
		"Seoul KT":                "KR",
		"IPLC-SG-01":              "SG",
		"VIP | 剩余":                "",
		"node-1":                  "",
		"CN2 GIA":                 "",
		"india-ish":               "IN",
		"Indiana Jones":           "",
		"Dubai-01":                "AE",
		"Türkiye Istanbul":        "TR",
		"🇭🇰 HK → 🇯🇵 JP relay":     "HK", // the first flag wins
		"Frankfurt DE":            "DE",
		"美西 圣何塞 | Silicon Valley": "US",
	}
	for name, want := range cases {
		if got := CountryFromName(name); got != want {
			t.Errorf("CountryFromName(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestParseTraceLoc(t *testing.T) {
	t.Parallel()
	body := "fl=123f\nh=www.cloudflare.com\nip=203.0.113.5\nts=1733040000.1\nvisit_scheme=https\nloc=JP\ntls=TLSv1.3\n"
	if got := ParseTraceLoc(body); got != "JP" {
		t.Fatalf("loc = %q", got)
	}
	for _, unknown := range []string{"loc=XX\n", "loc=T1\n", "loc=\n", "ip=1.2.3.4\n", "loc=J1\n", "loc=jpn\n"} {
		if got := ParseTraceLoc(unknown); got != "" {
			t.Fatalf("ParseTraceLoc(%q) = %q, want empty", unknown, got)
		}
	}
	if got := ParseTraceLoc("loc=us\r\n"); got != "US" {
		t.Fatalf("lower-case loc = %q", got)
	}
}
