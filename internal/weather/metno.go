package weather

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

// metnoBaseURL is swapped by tests to a local httptest server.
var metnoBaseURL = "https://api.met.no/weatherapi/locationforecast/2.0/compact"

// metnoResponse is the compact locationforecast shape we decode.
type metnoResponse struct {
	Properties struct {
		Meta struct {
			UpdatedAt string `json:"updated_at"`
		} `json:"meta"`
		Timeseries []metnoElement `json:"timeseries"`
	} `json:"properties"`
}

type metnoElement struct {
	Time time.Time `json:"time"`
	Data struct {
		Instant struct {
			Details struct {
				AirTemperature *float64 `json:"air_temperature"` // °C
				WindSpeed      *float64 `json:"wind_speed"`      // m/s
			} `json:"details"`
		} `json:"instant"`
		Next1Hours *metnoNext `json:"next_1_hours"`
		Next6Hours *metnoNext `json:"next_6_hours"`
	} `json:"data"`
}

type metnoNext struct {
	Summary struct {
		SymbolCode string `json:"symbol_code"`
	} `json:"summary"`
	Details struct {
		PrecipitationAmount *float64 `json:"precipitation_amount"` // mm per window
	} `json:"details"`
}

// dayBucket accumulates one Moscow-local day while folding the hourly series.
type dayBucket struct {
	tmin, tmax, wind *float64
	prec             float64
	syms             map[string]bool
}

// metnoFetchDaily fetches the hourly series and aggregates it into Moscow
// days. met.no is FORECAST ONLY (~9 days) — callers refuse past ranges
// before reaching here (weather.py parity).
func (c *Client) metnoFetchDaily(ctx context.Context, loc Location, from, to time.Time) (dailyResult, error) {
	v := url.Values{}
	v.Set("lat", fmt.Sprintf("%.4f", loc.Lat))
	v.Set("lon", fmt.Sprintf("%.4f", loc.Lon))
	cacheKey := "daily:" + metnoBaseURL + "?" + v.Encode()
	if d, ok := c.cache.getDaily(cacheKey); ok {
		d.Days = filterDays(d.Days, from, to) // cached aggregate covers the full series
		return d, nil
	}
	var resp metnoResponse
	if err := c.fetchJSON(ctx, metnoBaseURL+"?"+v.Encode(), c.cfg.HTTPTimeout, &resp); err != nil {
		return dailyResult{}, err
	}
	// The cached value is aggregated for the FULL series range; the caller's
	// [from,to] filter is applied on every hit, so short cached ranges are
	// simply re-fetched after the TTL.
	d := dailyResult{
		Days:         metnoAggregate(resp, time.Time{}, time.Time{}), // full range, filtered below
		Source:       "met.no прогноз",
		ModelUpdated: resp.Properties.Meta.UpdatedAt,
	}
	if d.ModelUpdated == "" {
		d.ModelUpdated = time.Now().UTC().Format("2006-01-02T15:04:05Z")
	}
	c.cache.set(cacheKey, d, c.cfg.CacheTTLForecast)
	d.Days = filterDays(d.Days, from, to)
	return d, nil
}

// metnoAggregate folds the hourly series into per-day rows (Moscow-local
// day buckets). THE overlapping-window trap (weather.py metno_aggregate
// parity; a naive summation once produced 60 mm/day on live data):
// precipitation_amount in next_6_hours at HOURLY points is a rolling
// 6h-forward forecast — windows overlap and double-count. The honest daily
// total is next_1_hours at hourly steps PLUS next_6_hours only at genuine
// 6-hour series steps (a gap ≥5h30m from the previous element). Symbols
// come from the same chosen window; the token base (before _day/_night)
// dedupes per day.
func metnoAggregate(resp metnoResponse, from, to time.Time) []Day {
	buckets := map[string]*dayBucket{}
	var prev time.Time
	havePrev := false
	for i := range resp.Properties.Timeseries {
		e := &resp.Properties.Timeseries[i]
		t := e.Time.In(msk)
		b := buckets[t.Format("2006-01-02")]
		if b == nil {
			b = &dayBucket{syms: map[string]bool{}}
			buckets[t.Format("2006-01-02")] = b
		}
		// Window choice: only a genuine 6-hour step may consume next_6_hours.
		if havePrev && t.Sub(prev) >= 5*time.Hour+30*time.Minute {
			applyMetnoWindow(b, e.Data.Next6Hours)
		} else {
			applyMetnoWindow(b, e.Data.Next1Hours)
		}
		if d := e.Data.Instant.Details; d.AirTemperature != nil {
			tmp := round1(*d.AirTemperature)
			if b.tmin == nil || tmp < *b.tmin {
				b.tmin = &tmp
			}
			if b.tmax == nil || tmp > *b.tmax {
				b.tmax = &tmp
			}
		}
		if ws := e.Data.Instant.Details.WindSpeed; ws != nil {
			kmh := round1(*ws * 3.6) // m/s → km/h
			if b.wind == nil || kmh > *b.wind {
				b.wind = &kmh
			}
		}
		prev, havePrev = t, true
	}
	out := make([]Day, 0, len(buckets))
	for ds, b := range buckets {
		d, err := time.ParseInLocation("2006-01-02", ds, msk)
		if err != nil {
			continue
		}
		if (!from.IsZero() && d.Before(from)) || (!to.IsZero() && d.After(to)) {
			continue
		}
		out = append(out, Day{
			Date:    ds,
			Tmin:    b.tmin,
			Tmax:    b.tmax,
			Precip:  round1(b.prec),
			WindMax: b.wind,
			Symbols: sortedKeys(b.syms),
		})
	}
	sortDays(out)
	return out
}

// applyMetnoWindow adds one precipitation window and its symbol to a bucket.
func applyMetnoWindow(b *dayBucket, n *metnoNext) {
	if n == nil {
		return
	}
	if n.Details.PrecipitationAmount != nil {
		b.prec += *n.Details.PrecipitationAmount
	}
	if sc := n.Summary.SymbolCode; sc != "" {
		b.syms[strings.SplitN(sc, "_", 2)[0]] = true
	}
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// metnoFetchCurrent reads current conditions off the first series element
// (instant + next_1_hours). met.no has no apparent-temperature analogue —
// FeelsLike stays null; wmo_code stays null (met.no symbols are not WMO
// codes); precipitation is the next-1h window (open-meteo's current
// precipitation covers the past hour — close but not identical, noted in
// the tool description).
func (c *Client) metnoFetchCurrent(ctx context.Context, loc Location) (currentResult, error) {
	v := url.Values{}
	v.Set("lat", fmt.Sprintf("%.4f", loc.Lat))
	v.Set("lon", fmt.Sprintf("%.4f", loc.Lon))
	cacheKey := "current:" + metnoBaseURL + "?" + v.Encode()
	if cur, ok := c.cache.getCurrent(cacheKey); ok {
		return cur, nil
	}
	var resp metnoResponse
	if err := c.fetchJSON(ctx, metnoBaseURL+"?"+v.Encode(), c.cfg.HTTPTimeout, &resp); err != nil {
		return currentResult{}, err
	}
	if len(resp.Properties.Timeseries) == 0 {
		return currentResult{}, fmt.Errorf("met.no: пустой ряд locationforecast")
	}
	e := &resp.Properties.Timeseries[0]
	cur := currentResult{
		Current: Current{
			ObservedAt: e.Time.Format(time.RFC3339),
			TempC:      roundPtr(e.Data.Instant.Details.AirTemperature, 1),
			FeelsLike:  nil,
		},
		Source:       "met.no текущая",
		ModelUpdated: resp.Properties.Meta.UpdatedAt,
	}
	if ws := e.Data.Instant.Details.WindSpeed; ws != nil {
		kmh := round1(*ws * 3.6)
		cur.Current.WindKMH = &kmh
	}
	if n := e.Data.Next1Hours; n != nil {
		if n.Details.PrecipitationAmount != nil {
			cur.Current.Precip = round1(*n.Details.PrecipitationAmount)
		}
		if sc := n.Summary.SymbolCode; sc != "" {
			cur.Current.Symbol = symbolRussian(strings.SplitN(sc, "_", 2)[0], -1)
		}
	}
	if cur.Current.Symbol == "" {
		cur.Current.Symbol = "—"
	}
	if cur.ModelUpdated == "" {
		cur.ModelUpdated = time.Now().UTC().Format("2006-01-02T15:04:05Z")
	}
	c.cache.set(cacheKey, cur, c.cfg.CacheTTLCurrent)
	return cur, nil
}
