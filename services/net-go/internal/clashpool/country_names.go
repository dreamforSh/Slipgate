package clashpool

import (
	"sort"
	"strings"
	"sync"
	"unicode"
)

// Country fallback from proxy node names ("🇯🇵 东京 01", "香港 HKT 家宽", "US-LosAngeles-02").
// It only fills in when the exit country could not be looked up through the node itself.

// cjkPlaceNames maps Chinese country, region and city names used by airports to ISO 3166-1
// alpha-2 codes. Single characters ("美", "港") are deliberately absent: too ambiguous.
var cjkPlaceNames = map[string]string{
	"香港": "HK", "九龙": "HK", "新界": "HK",
	"澳门": "MO",
	"台湾": "TW", "台北": "TW", "新北": "TW", "台中": "TW", "高雄": "TW", "彰化": "TW",
	"日本": "JP", "东京": "JP", "大阪": "JP", "埼玉": "JP", "名古屋": "JP", "福冈": "JP",
	"韩国": "KR", "首尔": "KR", "春川": "KR", "釜山": "KR",
	"新加坡": "SG", "狮城": "SG",
	"美国": "US", "洛杉矶": "US", "圣何塞": "US", "硅谷": "US", "西雅图": "US", "纽约": "US",
	"芝加哥": "US", "达拉斯": "US", "凤凰城": "US", "迈阿密": "US", "亚特兰大": "US",
	"弗吉尼亚": "US", "俄勒冈": "US", "拉斯维加斯": "US", "旧金山": "US", "波特兰": "US",
	"阿什本": "US", "费利蒙": "US", "弗里蒙特": "US", "盐湖城": "US", "丹佛": "US",
	"英国": "GB", "伦敦": "GB", "曼彻斯特": "GB",
	"德国": "DE", "法兰克福": "DE", "柏林": "DE", "杜塞尔多夫": "DE", "慕尼黑": "DE",
	"法国": "FR", "巴黎": "FR", "马赛": "FR",
	"荷兰": "NL", "阿姆斯特丹": "NL",
	"加拿大": "CA", "多伦多": "CA", "温哥华": "CA", "蒙特利尔": "CA",
	"澳大利亚": "AU", "澳洲": "AU", "悉尼": "AU", "墨尔本": "AU",
	"新西兰": "NZ", "奥克兰": "NZ",
	"俄罗斯": "RU", "莫斯科": "RU", "伯力": "RU", "圣彼得堡": "RU", "新西伯利亚": "RU",
	"印度": "IN", "孟买": "IN", "班加罗尔": "IN",
	"印度尼西亚": "ID", "印尼": "ID", "雅加达": "ID",
	"土耳其": "TR", "伊斯坦布尔": "TR",
	"巴西": "BR", "圣保罗": "BR",
	"阿根廷": "AR", "布宜诺斯艾利斯": "AR",
	"智利": "CL", "圣地亚哥": "CL",
	"哥伦比亚": "CO", "秘鲁": "PE", "墨西哥": "MX",
	"越南": "VN", "胡志明": "VN", "河内": "VN",
	"泰国": "TH", "曼谷": "TH",
	"马来西亚": "MY", "吉隆坡": "MY",
	"菲律宾": "PH", "马尼拉": "PH",
	"柬埔寨": "KH", "金边": "KH",
	"老挝": "LA", "缅甸": "MM", "尼泊尔": "NP", "斯里兰卡": "LK", "文莱": "BN",
	"孟加拉": "BD", "巴基斯坦": "PK", "蒙古": "MN",
	"哈萨克斯坦": "KZ", "乌兹别克斯坦": "UZ", "吉尔吉斯斯坦": "KG",
	"爱尔兰": "IE", "都柏林": "IE",
	"瑞士": "CH", "苏黎世": "CH",
	"瑞典": "SE", "斯德哥尔摩": "SE",
	"挪威": "NO", "丹麦": "DK", "芬兰": "FI", "赫尔辛基": "FI", "冰岛": "IS",
	"意大利": "IT", "米兰": "IT", "罗马": "IT",
	"西班牙": "ES", "马德里": "ES",
	"葡萄牙": "PT", "里斯本": "PT",
	"比利时": "BE", "卢森堡": "LU", "奥地利": "AT", "维也纳": "AT",
	"波兰": "PL", "华沙": "PL",
	"捷克": "CZ", "布拉格": "CZ",
	"匈牙利": "HU", "罗马尼亚": "RO", "保加利亚": "BG", "希腊": "GR",
	"塞尔维亚": "RS", "克罗地亚": "HR", "斯洛伐克": "SK", "斯洛文尼亚": "SI",
	"乌克兰": "UA", "基辅": "UA", "白俄罗斯": "BY", "摩尔多瓦": "MD",
	"立陶宛": "LT", "拉脱维亚": "LV", "爱沙尼亚": "EE",
	"格鲁吉亚": "GE", "亚美尼亚": "AM", "阿塞拜疆": "AZ",
	"塞浦路斯": "CY", "马耳他": "MT",
	"以色列": "IL", "约旦": "JO", "伊朗": "IR", "伊拉克": "IQ",
	"阿联酋": "AE", "迪拜": "AE", "沙特": "SA", "卡塔尔": "QA", "科威特": "KW", "巴林": "BH", "阿曼": "OM",
	"埃及": "EG", "南非": "ZA", "约翰内斯堡": "ZA", "尼日利亚": "NG", "肯尼亚": "KE",
	"摩洛哥": "MA", "阿尔及利亚": "DZ", "突尼斯": "TN",
	"委内瑞拉": "VE", "厄瓜多尔": "EC", "乌拉圭": "UY", "巴拉圭": "PY", "玻利维亚": "BO",
	"哥斯达黎加": "CR", "巴拿马": "PA", "波多黎各": "PR",
	"朝鲜": "KP",
	"中国": "CN", "回国": "CN", "大陆": "CN",
}

// latinPlaceNames maps lower-case English names (matched on ASCII-letter word boundaries).
var latinPlaceNames = map[string]string{
	"hong kong": "HK", "hongkong": "HK", "kowloon": "HK",
	"macau": "MO", "macao": "MO",
	"taiwan": "TW", "taipei": "TW",
	"japan": "JP", "tokyo": "JP", "osaka": "JP",
	"korea": "KR", "seoul": "KR", "chuncheon": "KR",
	"singapore":     "SG",
	"united states": "US", "america": "US", "los angeles": "US", "losangeles": "US", "san jose": "US",
	"silicon valley": "US", "seattle": "US", "new york": "US", "chicago": "US", "dallas": "US",
	"miami": "US", "atlanta": "US", "ashburn": "US", "virginia": "US", "oregon": "US",
	"phoenix": "US", "las vegas": "US", "san francisco": "US", "fremont": "US",
	"united kingdom": "GB", "britain": "GB", "england": "GB", "london": "GB",
	"germany": "DE", "frankfurt": "DE", "berlin": "DE",
	"france": "FR", "paris": "FR",
	"netherlands": "NL", "holland": "NL", "amsterdam": "NL",
	"canada": "CA", "toronto": "CA", "vancouver": "CA", "montreal": "CA",
	"australia": "AU", "sydney": "AU", "melbourne": "AU",
	"new zealand": "NZ",
	"russia":      "RU", "moscow": "RU",
	"india": "IN", "mumbai": "IN",
	"indonesia": "ID", "jakarta": "ID",
	"turkey": "TR", "turkiye": "TR", "türkiye": "TR", "istanbul": "TR",
	"brazil": "BR", "sao paulo": "BR", "são paulo": "BR",
	"argentina": "AR", "chile": "CL", "colombia": "CO", "peru": "PE", "mexico": "MX",
	"vietnam": "VN", "viet nam": "VN", "hanoi": "VN",
	"thailand": "TH", "bangkok": "TH",
	"malaysia": "MY", "kuala lumpur": "MY",
	"philippines": "PH", "manila": "PH",
	"cambodia": "KH", "mongolia": "MN", "kazakhstan": "KZ", "pakistan": "PK", "bangladesh": "BD",
	"ireland": "IE", "dublin": "IE",
	"switzerland": "CH", "zurich": "CH",
	"sweden": "SE", "stockholm": "SE", "norway": "NO", "oslo": "NO", "denmark": "DK",
	"finland": "FI", "helsinki": "FI", "iceland": "IS",
	"italy": "IT", "milan": "IT", "spain": "ES", "madrid": "ES", "portugal": "PT", "lisbon": "PT",
	"belgium": "BE", "brussels": "BE", "luxembourg": "LU", "austria": "AT", "vienna": "AT",
	"poland": "PL", "warsaw": "PL", "czech": "CZ", "prague": "CZ",
	"hungary": "HU", "romania": "RO", "bulgaria": "BG", "greece": "GR",
	"ukraine": "UA", "kyiv": "UA", "kiev": "UA",
	"israel": "IL", "dubai": "AE", "saudi": "SA", "qatar": "QA",
	"egypt": "EG", "south africa": "ZA", "johannesburg": "ZA", "nigeria": "NG", "kenya": "KE", "morocco": "MA",
	"china": "CN",
}

// upperCodes are upper-case tokens taken as country codes ("HK01", "JP-Tokyo", "UK London").
// CN is left out on purpose: it mostly appears as a carrier ("CN2 GIA"), not as the exit.
var upperCodes = map[string]string{
	"HK": "HK", "HKG": "HK", "MO": "MO", "TW": "TW", "TWN": "TW",
	"JP": "JP", "JPN": "JP", "KR": "KR", "KOR": "KR", "SG": "SG", "SGP": "SG",
	"US": "US", "USA": "US", "UK": "GB", "GB": "GB", "GBR": "GB",
	"DE": "DE", "DEU": "DE", "FR": "FR", "FRA": "FR", "NL": "NL", "NLD": "NL",
	"CA": "CA", "CAN": "CA", "AU": "AU", "AUS": "AU", "NZ": "NZ",
	"RU": "RU", "RUS": "RU", "IN": "IN", "IND": "IN", "ID": "ID", "TR": "TR", "TUR": "TR",
	"BR": "BR", "BRA": "BR", "AR": "AR", "CL": "CL", "CO": "CO", "PE": "PE", "MX": "MX",
	"VN": "VN", "TH": "TH", "MY": "MY", "PH": "PH", "KH": "KH",
	"IE": "IE", "CH": "CH", "SE": "SE", "NO": "NO", "DK": "DK", "FI": "FI", "IS": "IS",
	"IT": "IT", "ES": "ES", "PT": "PT", "BE": "BE", "LU": "LU", "AT": "AT",
	"PL": "PL", "CZ": "CZ", "HU": "HU", "RO": "RO", "BG": "BG", "GR": "GR", "UA": "UA",
	"IL": "IL", "AE": "AE", "UAE": "AE", "SA": "SA", "QA": "QA",
	"ZA": "ZA", "EG": "EG", "NG": "NG", "KE": "KE", "MA": "MA",
	"KZ": "KZ", "PK": "PK", "BD": "BD", "MN": "MN",
}

type placeKey struct {
	runes []rune
	code  string
}

// placeKeys returns the table's keys as rune slices, longest first (leftmost-longest matching).
func placeKeys(table map[string]string) []placeKey {
	keys := make([]placeKey, 0, len(table))
	for k, code := range table {
		keys = append(keys, placeKey{runes: []rune(k), code: code})
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i].runes) != len(keys[j].runes) {
			return len(keys[i].runes) > len(keys[j].runes)
		}
		return string(keys[i].runes) < string(keys[j].runes)
	})
	return keys
}

var (
	cjkKeys   = placeKeys(cjkPlaceNames)
	latinKeys = placeKeys(latinPlaceNames)
	// nameCountryCache memoises CountryFromName: overviews ask for every node on each load.
	nameCountryCache sync.Map
)

func hasRunesAt(s []rune, at int, key []rune) bool {
	if at+len(key) > len(s) {
		return false
	}
	for i, r := range key {
		if s[at+i] != r {
			return false
		}
	}
	return true
}

func isASCIILetter(r rune) bool { return r < unicode.MaxASCII && unicode.IsLetter(r) }

// CountryFromName guesses a node's country from its name: the first flag emoji wins; otherwise
// the last place name or upper-case code (relay names such as "广港 IPLC 日本" end with the exit).
// Matches never overlap, longest first, so "白俄罗斯" is not read as "俄罗斯". "" = no guess.
func CountryFromName(name string) string {
	if cached, ok := nameCountryCache.Load(name); ok {
		return cached.(string)
	}
	code := countryFromName(name)
	nameCountryCache.Store(name, code)
	return code
}

func countryFromName(name string) string {
	if code := flagEmojiCountry(name); code != "" {
		return code
	}
	type hit struct {
		at   int
		code string
	}
	var hits []hit
	runes := []rune(name)
	lower := []rune(strings.ToLower(name))

	// Chinese place names: leftmost-longest, non-overlapping.
	for i := 0; i < len(runes); {
		matched := false
		if runes[i] >= 0x2E80 {
			for _, k := range cjkKeys {
				if hasRunesAt(runes, i, k.runes) {
					hits = append(hits, hit{at: i, code: k.code})
					i += len(k.runes)
					matched = true
					break
				}
			}
		}
		if !matched {
			i++
		}
	}

	// English names on ASCII word boundaries.
	for i := 0; i < len(lower); {
		if !isASCIILetter(lower[i]) || (i > 0 && isASCIILetter(lower[i-1])) {
			i++
			continue
		}
		matched := false
		for _, k := range latinKeys {
			end := i + len(k.runes)
			if !hasRunesAt(lower, i, k.runes) || (end < len(lower) && isASCIILetter(lower[end])) {
				continue
			}
			hits = append(hits, hit{at: i, code: k.code})
			i = end
			matched = true
			break
		}
		if !matched {
			i++
		}
	}

	// Upper-case code tokens: maximal runs of ASCII capitals (digits may follow: "HK01").
	for i := 0; i < len(runes); {
		if runes[i] < 'A' || runes[i] > 'Z' || (i > 0 && isASCIILetter(runes[i-1])) {
			i++
			continue
		}
		j := i
		for j < len(runes) && runes[j] >= 'A' && runes[j] <= 'Z' {
			j++
		}
		if j == len(runes) || !isASCIILetter(runes[j]) {
			if code, ok := upperCodes[string(runes[i:j])]; ok {
				hits = append(hits, hit{at: i, code: code})
			}
		}
		i = j
	}

	if len(hits) == 0 {
		return ""
	}
	last := hits[0]
	for _, h := range hits[1:] {
		if h.at >= last.at {
			last = h
		}
	}
	return last.code
}

// flagEmojiCountry returns the code of the first regional-indicator pair ("🇯🇵" -> "JP").
func flagEmojiCountry(name string) string {
	const base = 0x1F1E6
	runes := []rune(name)
	for i := 0; i+1 < len(runes); i++ {
		a, b := runes[i], runes[i+1]
		if a >= base && a <= base+25 && b >= base && b <= base+25 {
			return string([]rune{'A' + (a - base), 'A' + (b - base)})
		}
	}
	return ""
}
