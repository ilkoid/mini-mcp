// Package weather — mcp-weather internals: open-meteo / met.no clients,
// city gazetteer + geocoder, in-memory TTL cache and the MCP tool layer.
// Behavioral spec: weather.py v1.1 (parity is reviewed field by field);
// request shape: issue #13.
package weather

import "strings"

// wmoEntry maps a WMO weather code to (met.no-style symbol token, Russian
// text). Tokens are the SAME keys met.no uses in symbol_code (minus the
// _day/_night suffix), so one SYMS table renders both sources. Thunderstorm
// gotcha: 95/96/99 share the token "thunderstorm" (dedup by set collapses
// them) but keep distinct Russian texts — weather.py pins this.
type wmoEntry struct {
	Token string
	Ru    string
}

// WMO is the WMO 4677 weather-code table (weather.py parity, incl. 95/96/99).
var WMO = map[int]wmoEntry{
	0:  {"clearsky", "ясно"},
	1:  {"fair", "преим. ясно"},
	2:  {"partlycloudy", "перем. облачн."},
	3:  {"cloudy", "облачно"},
	45: {"fog", "туман"},
	48: {"fog", "изморозь"},
	51: {"lightrain", "слабая морось"},
	53: {"lightrain", "морось"},
	55: {"lightrain", "сил. морось"},
	56: {"lightsleet", "ледяная морось"},
	57: {"sleet", "сил. ледяная морось"},
	61: {"lightrain", "неб. дождь"},
	63: {"rain", "дождь"},
	65: {"heavyrain", "ливень"},
	66: {"lightsleet", "ледяной дождь"},
	67: {"sleet", "сил. ледяной дождь"},
	71: {"lightsnow", "неб. снег"},
	73: {"snow", "снег"},
	75: {"heavysnow", "снегопад"},
	77: {"snow", "снежные зёрна"},
	80: {"lightrainshowers", "неб. ливни"},
	81: {"rainshowers", "ливни"},
	82: {"rainshowers", "сил. ливни"},
	85: {"lightsnowshowers", "неб. снегопад"},
	86: {"snowshowers", "снегопад"},
	95: {"thunderstorm", "гроза"},
	96: {"thunderstorm", "гроза с градом"},
	99: {"thunderstorm", "гроза с сил. градом"},
}

// SYMS renders met.no symbol tokens into Russian (weather.py parity; SYMS
// wins over the WMO Russian text in human rendering — test-pinned there).
var SYMS = map[string]string{
	"clearsky":         "ясно",
	"fair":             "ясно",
	"partlycloudy":     "перем. облачн.",
	"cloudy":           "облачно",
	"fog":              "туман",
	"rain":             "дождь",
	"lightrain":        "неб. дождь",
	"heavyrain":        "ливень",
	"rainshowers":      "ливни",
	"lightrainshowers": "неб. ливни",
	"sleet":            "снег с дождём",
	"lightsleet":       "неб. снег с дождём",
	"snow":             "снег",
	"lightsnow":        "неб. снег",
	"heavysnow":        "снегопад",
	"snowshowers":      "снегопад",
	"lightsnowshowers": "неб. снегопад",
	"thunderstorm":     "гроза",
}

// snowTokens are the symbol tokens counted as "snow days" by weather_stats
// (snow, sleet and ice families — WMO 56/57/66/67/71–77/85/86 and the same
// phenomena arriving as met.no tokens).
var snowTokens = map[string]bool{
	"lightsleet":       true,
	"sleet":            true,
	"lightsnow":        true,
	"snow":             true,
	"heavysnow":        true,
	"lightsnowshowers": true,
	"snowshowers":      true,
}

// symbolRussian renders one symbol token (or a WMO code when the token did
// not come from the table) as its Russian text. SYMS first, the richer WMO
// text only as a fallback — the weather.py rendering order.
func symbolRussian(token string, wmo int) string {
	if ru, ok := SYMS[token]; ok {
		return ru
	}
	if e, ok := WMO[wmo]; ok {
		return e.Ru
	}
	return token
}

// symbolsRussian renders a sorted set of tokens into a comma-joined Russian
// string ("—" when empty), matching the human output of weather.py.
func symbolsRussian(tokens []string) string {
	if len(tokens) == 0 {
		return "—"
	}
	out := make([]string, 0, len(tokens))
	for _, t := range tokens {
		out = append(out, symbolRussian(t, -1))
	}
	return strings.Join(out, ", ")
}
