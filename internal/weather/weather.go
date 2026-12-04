// Package weather — orchestration layer: source selection (auto / forced),
// fallback semantics and the day-row assembly feeding internal/result.
package weather

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"sort"
	"sync"
	"time"

	_ "time/tzdata" // embedded tz database — Europe/Moscow must resolve on Windows too
)

// msk is THE day-boundary timezone: "today" and every daily row are
// Moscow-local dates so they join cleanly with local-time DB dates
// (issue #13 §4.2; weather.py parity).
var msk = mustMSK()

func mustMSK() *time.Location {
	loc, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		// Unreachable with time/tzdata imported; keep a fixed-offset fallback
		// anyway (weather.py does the same on broken zoneinfo installs).
		return time.FixedZone("MSK", 3*60*60)
	}
	return loc
}

// Source selectors (flag --source values).
const (
	SourceAuto      = "auto"
	SourceOpenMeteo = "open-meteo"
	SourceMetno     = "met.no"
)

// Config is the server configuration assembled by cmd/mcp-weather from flags.
type Config struct {
	Source           string        // auto | open-meteo | met.no
	UserAgent        string        // identifying UA (met.no ToS)
	APIKey           string        // open-meteo customer API key; "" = free tier
	HTTPTimeout      time.Duration // per-request; archive uses max(45s, this)
	CacheTTLForecast time.Duration
	CacheTTLCurrent  time.Duration
	CacheTTLArchive  time.Duration
	CacheTTLGeocode  time.Duration
}

// Client is the weather source client. HTTP fetches serialize on mu (issue
// #13 §4.3: sequential requests, no parallel bursts); the cache is safe on
// its own lock.
type Client struct {
	cfg   Config
	http  *http.Client
	mu    sync.Mutex
	cache *ttlCache
}

// NewClient builds a client (call after flag validation in main).
func NewClient(cfg Config) *Client {
	return &Client{
		cfg:   cfg,
		http:  &http.Client{},
		cache: newTTLCache(),
	}
}

// Day is one aggregated calendar day (source-agnostic).
type Day struct {
	Date    string   `json:"date"` // YYYY-MM-DD, Moscow-local
	Tmin    *float64 `json:"tmin"`
	Tmax    *float64 `json:"tmax"`
	Precip  float64  `json:"precip_mm"`
	WindMax *float64 `json:"wind_max_kmh"`
	WMO     *int     `json:"wmo"`
	Symbols []string `json:"symbols,omitempty"` // met.no base tokens / one WMO token
}

// Current is a point-in-time observation.
type Current struct {
	ObservedAt string   `json:"observed_at"` // RFC3339
	TempC      *float64 `json:"t_c"`
	FeelsLike  *float64 `json:"feels_like_c"`
	Precip     float64  `json:"precip_mm"`
	WindKMH    *float64 `json:"wind_kmh"`
	WMO        *int     `json:"wmo_code"`
	Symbol     string   `json:"symbol"` // Russian
}

// dailyResult is a source response: day rows plus provenance.
type dailyResult struct {
	Days         []Day
	Source       string
	ModelUpdated string
}

// currentResult is the current-conditions analogue of dailyResult.
type currentResult struct {
	Current      Current
	Source       string
	ModelUpdated string
}

// Today returns the Moscow-local calendar date (midnight MSK) of now.
// Midnight matters: every range comparison below is a DATE comparison, and
// a today with a time-of-day component would misclassify "from == today"
// as past data.
func Today(now time.Time) time.Time {
	y, m, d := now.In(msk).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, msk)
}

// archiveTimeout: ERA5 archive serves long ranges slowly (issue #13 §4.3).
func (c *Client) archiveTimeout() time.Duration {
	if c.cfg.HTTPTimeout > 45*time.Second {
		return c.cfg.HTTPTimeout
	}
	return 45 * time.Second
}

func (c *Client) archiveCacheTTL(mode endpointMode) time.Duration {
	if mode == modeArchive {
		return c.cfg.CacheTTLArchive
	}
	return c.cfg.CacheTTLForecast
}

// FetchDaily resolves source selection + fallback for a [from,to] daily
// range (weather.py main() parity):
//   - range validation first (no network): horizon ≤ today+16, deep-past
//     mixing rejected, forecast-vs-archive branch chosen;
//   - forced met.no: past ranges are refused outright (forecast-only API);
//   - forced open-meteo: no fallback; a network failure on a future-only
//     range appends the "retry with met.no" hint;
//   - auto: open-meteo first; on failure a range that needs facts/archive
//     refuses honestly (never a silent met.no substitute), a future-only
//     range falls back to met.no; if both fail, both errors are reported.
//
// The returned fallbackNote lands in the result notice (empty on success).
func (c *Client) FetchDaily(ctx context.Context, place string, from, to time.Time) (dailyResult, string, error) {
	today := Today(time.Now())
	loc, err := c.resolvePlace(ctx, place)
	if err != nil {
		return dailyResult{}, "", err
	}
	mode, past, fut, err := chooseEndpoint(from, to, today)
	if err != nil {
		return dailyResult{}, "", err
	}
	switch c.cfg.Source {
	case SourceMetno:
		if from.Before(today) {
			return dailyResult{}, "", fmt.Errorf("met.no отдаёт только прогноз (≈9 дней); прошлое бери у open-meteo (--source auto)")
		}
		d, err := c.metnoFetchDaily(ctx, loc, from, to)
		return d, "", err
	case SourceOpenMeteo:
		d, err := c.omFetchDaily(ctx, loc, mode, past, fut, from, to, today)
		if err != nil && !from.Before(today) {
			return dailyResult{}, "", fmt.Errorf("open-meteo недоступен (%v); повтори с --source met.no (только прогноз)", err)
		}
		return d, "", err
	default: // auto
		d, omErr := c.omFetchDaily(ctx, loc, mode, past, fut, from, to, today)
		if omErr == nil {
			return d, "", nil
		}
		if from.Before(today) {
			return dailyResult{}, "", fmt.Errorf("open-meteo недоступен (%v)", omErr)
		}
		md, metnoErr := c.metnoFetchDaily(ctx, loc, from, to)
		if metnoErr != nil {
			return dailyResult{}, "", fmt.Errorf("open-meteo недоступен (%v); fallback met.no тоже недоступен (%v)", omErr, metnoErr)
		}
		return md, fmt.Sprintf("open-meteo недоступен (%v), fallback met.no", omErr), nil
	}
}

// FetchCurrent resolves source selection for current conditions. auto falls
// back to met.no on open-meteo failure (current data is always "present",
// so the facts-vs-forecast refusal logic does not apply).
func (c *Client) FetchCurrent(ctx context.Context, place string) (currentResult, string, error) {
	loc, err := c.resolvePlace(ctx, place)
	if err != nil {
		return currentResult{}, "", err
	}
	switch c.cfg.Source {
	case SourceMetno:
		cur, err := c.metnoFetchCurrent(ctx, loc)
		return cur, "", err
	case SourceOpenMeteo:
		cur, err := c.omFetchCurrent(ctx, loc)
		return cur, "", err
	default: // auto
		cur, omErr := c.omFetchCurrent(ctx, loc)
		if omErr == nil {
			return cur, "", nil
		}
		mc, metnoErr := c.metnoFetchCurrent(ctx, loc)
		if metnoErr != nil {
			return currentResult{}, "", fmt.Errorf("open-meteo недоступен (%v); fallback met.no тоже недоступен (%v)", omErr, metnoErr)
		}
		return mc, fmt.Sprintf("open-meteo недоступен (%v), fallback met.no", omErr), nil
	}
}

// --- small numeric / row helpers ---

// round1 mirrors Python's round(x, 1) for display values.
func round1(x float64) float64 {
	return math.Round(x*10) / 10
}

// roundPtr rounds a nullable value for display.
func roundPtr(x *float64, digits int) *float64 {
	if x == nil {
		return nil
	}
	v := *x
	if digits == 1 {
		v = round1(v)
	}
	return &v
}

// sortDays orders rows by ISO date ascending.
func sortDays(days []Day) {
	sort.Slice(days, func(i, j int) bool { return days[i].Date < days[j].Date })
}

// filterDays keeps rows within [from,to] (inclusive).
func filterDays(days []Day, from, to time.Time) []Day {
	out := make([]Day, 0, len(days))
	for _, d := range days {
		t, err := time.ParseInLocation("2006-01-02", d.Date, msk)
		if err != nil {
			continue
		}
		if t.Before(from) || t.After(to) {
			continue
		}
		out = append(out, d)
	}
	return out
}

// normalizeMSKWallClock turns the open-meteo local wall-clock string
// ("2026-12-04T21:15") into RFC3339 with the MSK offset.
func normalizeMSKWallClock(s string) string {
	t, err := time.ParseInLocation("2006-01-02T15:04", s, msk)
	if err != nil {
		// Already offset-qualified or unexpected — pass through.
		return s
	}
	return t.Format(time.RFC3339)
}
