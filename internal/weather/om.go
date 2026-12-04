package weather

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// open-meteo endpoints (swapped by tests to local httptest servers).
var (
	omForecastBaseURL = "https://api.open-meteo.com/v1/forecast"
	omArchiveBaseURL  = "https://archive-api.open-meteo.com/v1/archive"
)

const omDailyVars = "weather_code,temperature_2m_max,temperature_2m_min,precipitation_sum,wind_speed_10m_max"

// omCurrentVars feeds weather_current (issue #13 §4.1 live probe: HTTP 200).
const omCurrentVars = "temperature_2m,apparent_temperature,precipitation,weather_code,wind_speed_10m"

// endpointMode names the open-meteo API branch chosen for a date range.
type endpointMode string

const (
	modeForecast endpointMode = "forecast" // forecast API: past_days ≤ 92 + forecast_days ≤ 16
	modeArchive  endpointMode = "archive"  // ERA5 archive: since 1940, freshness ≈ yesterday (ERA5T preliminary)
)

// chooseEndpoint maps a [from,to] range onto an open-meteo API branch
// (weather.py parity, boundary-inclusive):
//   - to beyond today+15 → error (forecast horizon);
//   - from ≥ today−92 → forecast API (past_days/forecast_days);
//   - to < today → ERA5 archive;
//   - anything else mixes deep past with future → error, split the call.
//
// The horizon is today+15, NOT today+16: open-meteo's forecast_days counts
// days STARTING today (forecast_days=16 → today..today+15, verified live),
// so a range ending at today+16 would need forecast_days=17 — the API
// rejects it with HTTP 400 ("Forecast days is invalid. Allowed range 0 to
// 16"), which the caller would misread as "the source is down". Refuse it
// here with a clear message instead (weather.py has the same off-by-one and
// surfaces the raw 400 — a deliberate divergence, see the PR comment).
func chooseEndpoint(from, to, today time.Time) (mode endpointMode, past, fut int, err error) {
	if to.After(today.AddDate(0, 0, 15)) {
		return "", 0, 0, fmt.Errorf("прогноз максимум на 16 дней вперёд (до %s), а запрошено до %s",
			today.AddDate(0, 0, 15).Format("2006-01-02"), to.Format("2006-01-02"))
	}
	if !from.Before(today.AddDate(0, 0, -92)) {
		past = int(today.Sub(from).Hours() / 24)
		if past < 0 {
			past = 0
		}
		fut = int(to.Sub(today).Hours()/24) + 1
		if fut < 1 {
			fut = 1
		}
		return modeForecast, past, fut, nil
	}
	if to.Before(today) {
		return modeArchive, 0, 0, nil
	}
	return "", 0, 0, fmt.Errorf("диапазон %s..%s смешивает глубокое прошлое (> 92 дн.) с будущим — разбей на два вызова: weather_actual по архиву (до %s) и weather_forecast",
		from.Format("2006-01-02"), to.Format("2006-01-02"), today.AddDate(0, 0, -92).Format("2006-01-02"))
}

// omResponse is the shape we decode from both open-meteo APIs.
type omResponse struct {
	Latitude  float64    `json:"latitude"`
	Longitude float64    `json:"longitude"`
	Daily     omDaily    `json:"daily"`
	Current   *omCurrent `json:"current,omitempty"`
}

type omDaily struct {
	Time             []string   `json:"time"`
	WeatherCode      []*int     `json:"weather_code"`
	Temperature2mMin []*float64 `json:"temperature_2m_min"`
	Temperature2mMax []*float64 `json:"temperature_2m_max"`
	PrecipitationSum []*float64 `json:"precipitation_sum"`
	WindSpeed10mMax  []*float64 `json:"wind_speed_10m_max"`
}

type omCurrent struct {
	Time                string   `json:"time"` // local (timezone=) wall clock, no offset
	Temperature2m       *float64 `json:"temperature_2m"`
	ApparentTemperature *float64 `json:"apparent_temperature"`
	Precipitation       *float64 `json:"precipitation"`
	WeatherCode         *int     `json:"weather_code"`
	WindSpeed10m        *float64 `json:"wind_speed_10m"`
}

// omFetchDaily fetches one daily range from open-meteo. mode/past/fut come
// from chooseEndpoint; the label mirrors weather.py ("факт+прогноз" etc. —
// it describes the DATA, not the endpoint: the forecast API also serves the
// recent past). model_updated is a UTC snapshot — open-meteo exposes no
// model-run timestamp.
func (c *Client) omFetchDaily(ctx context.Context, loc Location, mode endpointMode, past, fut int, from, to, today time.Time) (dailyResult, error) {
	v := url.Values{}
	v.Set("latitude", fmt.Sprintf("%.4f", loc.Lat))
	v.Set("longitude", fmt.Sprintf("%.4f", loc.Lon))
	v.Set("daily", omDailyVars)
	v.Set("timezone", "Europe/Moscow")
	base := omForecastBaseURL
	switch mode {
	case modeForecast:
		v.Set("past_days", fmt.Sprintf("%d", past))
		v.Set("forecast_days", fmt.Sprintf("%d", fut))
	case modeArchive:
		base = omArchiveBaseURL
		v.Set("start_date", from.Format("2006-01-02"))
		v.Set("end_date", to.Format("2006-01-02"))
	}
	// Cache key MUST carry "today" and the source label MUST be computed
	// per request: the forecast API URL does not encode the dates (past_days
	// and forecast_days are relative to today), so several DIFFERENT date
	// ranges collapse onto ONE cache key. The cached value therefore holds
	// the WHOLE response window, and every read filters it down to the
	// caller's [from,to] — otherwise the second caller receives the first
	// caller's rows (review finding 2026-12-04: a request for 11 days
	// returned 29 rows with foreign dates).
	cacheKey := "daily:" + base + "?" + v.Encode() + "|today=" + today.Format("2006-01-02")
	label := omSourceLabel(from, to, today, mode)
	if d, ok := c.cache.getDaily(cacheKey); ok {
		return dailyResult{
			Days:         filterDays(d.Days, from, to),
			Source:       label,
			ModelUpdated: d.ModelUpdated,
		}, nil
	}
	var resp omResponse
	timeout := c.archiveTimeout()
	if err := c.fetchJSON(ctx, base+"?"+v.Encode(), timeout, &resp); err != nil {
		return dailyResult{}, err
	}
	d := dailyResult{
		Days:         omParseAll(resp),
		ModelUpdated: time.Now().UTC().Format("2006-01-02T15:04:05Z"),
	}
	c.cache.set(cacheKey, d, c.archiveCacheTTL(mode))
	return dailyResult{
		Days:         filterDays(d.Days, from, to),
		Source:       label,
		ModelUpdated: d.ModelUpdated,
	}, nil
}

// omSourceLabel is the weather.py source label for open-meteo.
func omSourceLabel(from, to, today time.Time, mode endpointMode) string {
	if mode == modeArchive {
		return "open-meteo архив ERA5"
	}
	switch {
	case !from.Before(today):
		return "open-meteo прогноз"
	case to.Before(today):
		return "open-meteo факт"
	default:
		return "open-meteo факт+прогноз"
	}
}

// omParseAll converts the daily arrays into sorted Day rows WITHOUT a range
// filter — the whole response window. The cache stores this full window and
// every read filters it to the caller's [from,to] (see omFetchDaily): the
// forecast API's URL does not encode the dates, so different ranges share
// one cache key. Nulls are tolerated per-field; precip null → 0.0 (weather.py
// parity — the "no precipitation" spelling in some archive rows).
func omParseAll(resp omResponse) []Day {
	byDate := map[string]Day{}
	for i, ds := range resp.Daily.Time {
		if _, err := time.ParseInLocation("2006-01-02", ds, msk); err != nil {
			continue
		}
		day := Day{Date: ds, Precip: 0}
		if i < len(resp.Daily.WeatherCode) {
			day.WMO = resp.Daily.WeatherCode[i]
		}
		if i < len(resp.Daily.Temperature2mMin) {
			day.Tmin = roundPtr(resp.Daily.Temperature2mMin[i], 1)
		}
		if i < len(resp.Daily.Temperature2mMax) {
			day.Tmax = roundPtr(resp.Daily.Temperature2mMax[i], 1)
		}
		if i < len(resp.Daily.PrecipitationSum) && resp.Daily.PrecipitationSum[i] != nil {
			day.Precip = round1(*resp.Daily.PrecipitationSum[i])
		}
		if i < len(resp.Daily.WindSpeed10mMax) {
			day.WindMax = roundPtr(resp.Daily.WindSpeed10mMax[i], 1)
		}
		if day.WMO != nil {
			if e, ok := WMO[*day.WMO]; ok {
				day.Symbols = []string{e.Token}
			}
		}
		byDate[ds] = day
	}
	out := make([]Day, 0, len(byDate))
	for _, d := range byDate {
		out = append(out, d)
	}
	sortDays(out)
	return out
}

// omParse converts the daily arrays into sorted Day rows filtered to
// [from,to]. A zero from/to means "no range filter" (the whole response).
func omParse(resp omResponse, from, to time.Time) []Day {
	days := omParseAll(resp)
	if from.IsZero() && to.IsZero() {
		return days
	}
	return filterDays(days, from, to)
}

// omFetchCurrent fetches current conditions (single request: current= vars).
func (c *Client) omFetchCurrent(ctx context.Context, loc Location) (currentResult, error) {
	v := url.Values{}
	v.Set("latitude", fmt.Sprintf("%.4f", loc.Lat))
	v.Set("longitude", fmt.Sprintf("%.4f", loc.Lon))
	v.Set("current", omCurrentVars)
	v.Set("timezone", "Europe/Moscow")
	cacheKey := "current:" + omForecastBaseURL + "?" + v.Encode()
	if cur, ok := c.cache.getCurrent(cacheKey); ok {
		return cur, nil
	}
	var resp omResponse
	if err := c.fetchJSON(ctx, omForecastBaseURL+"?"+v.Encode(), c.cfg.HTTPTimeout, &resp); err != nil {
		return currentResult{}, err
	}
	if resp.Current == nil {
		return currentResult{}, fmt.Errorf("open-meteo: ответ без блока current")
	}
	cur := currentResult{
		Current:      omCurrentToCurrent(*resp.Current),
		Source:       "open-meteo текущая",
		ModelUpdated: time.Now().UTC().Format("2006-01-02T15:04:05Z"),
	}
	c.cache.set(cacheKey, cur, c.cfg.CacheTTLCurrent)
	return cur, nil
}

// omCurrentToCurrent maps the open-meteo current block onto Current. The
// API returns local wall-clock time (timezone=Europe/Moscow, no offset) —
// normalize to RFC3339 with the MSK offset.
func omCurrentToCurrent(oc omCurrent) Current {
	cur := Current{
		ObservedAt: normalizeMSKWallClock(oc.Time),
		TempC:      roundPtr(oc.Temperature2m, 1),
		FeelsLike:  roundPtr(oc.ApparentTemperature, 1),
		Precip:     0,
		WindKMH:    roundPtr(oc.WindSpeed10m, 1),
	}
	if oc.Precipitation != nil {
		cur.Precip = round1(*oc.Precipitation)
	}
	if oc.WeatherCode != nil {
		cur.WMO = oc.WeatherCode
		if e, ok := WMO[*oc.WeatherCode]; ok {
			cur.Symbol = symbolRussian(e.Token, *oc.WeatherCode)
		}
	}
	if cur.Symbol == "" {
		cur.Symbol = "—"
	}
	return cur
}

// fetchJSON performs ONE sequential HTTP GET (the client mutex enforces the
// "no parallel bursts" posture of issue #13 §4.3) and decodes JSON.
// Errors are user-facing Russian, mirroring weather.py:
//   - HTTP ≥400 → "HTTP <code> от <host>: <reason from body, if any>";
//   - transport errors → "сеть: <cause> (<host>)".
func (c *Client) fetchJSON(ctx context.Context, rawURL string, timeout time.Duration, out any) error {
	reqURL := rawURL
	if c.cfg.APIKey != "" && (strings.HasPrefix(rawURL, omForecastBaseURL) || strings.HasPrefix(rawURL, omArchiveBaseURL)) {
		// Customer-API key: passed as the apikey query parameter (open-meteo
		// docs). Free tier (no key) sends nothing. Verify with a live call
		// when a real key is provisioned.
		sep := "?"
		if strings.Contains(rawURL, "?") {
			sep = "&"
		}
		reqURL = rawURL + sep + "apikey=" + url.QueryEscape(c.cfg.APIKey)
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, reqURL, nil)
	if err != nil {
		return fmt.Errorf("сеть: %v (%s)", err, hostOf(reqURL))
	}
	req.Header.Set("User-Agent", c.cfg.UserAgent)
	req.Header.Set("Accept", "application/json")

	c.mu.Lock()
	defer c.mu.Unlock()
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("сеть: %v (%s)", err, hostOf(reqURL))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return fmt.Errorf("сеть: %v (%s)", err, hostOf(reqURL))
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d от %s: %s", resp.StatusCode, hostOf(reqURL), httpReasonFromBody(body))
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("не понял ответ %s: %v", hostOf(reqURL), err)
	}
	return nil
}

// maxBodyBytes caps a downloaded payload (5 MiB, like mcp-websearch).
const maxBodyBytes = 5 << 20

// httpReasonFromBody extracts the human "reason" field open-meteo puts into
// error bodies; empty string when absent.
func httpReasonFromBody(body []byte) string {
	var e struct {
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(body, &e); err == nil && e.Reason != "" {
		return e.Reason
	}
	return ""
}

func hostOf(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		return u.Host
	}
	return rawURL
}
