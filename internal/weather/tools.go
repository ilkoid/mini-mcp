// Package weather — MCP tool definitions for mcp-weather. Four read-only
// tools (issue #13 §4.1) over the shared internal/result envelope, so the
// agent joins weather rows by ISO date with DB tables exactly like it
// already consumes pg/mssql/ozon results.
package weather

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"mini-mcp/internal/result"
)

// ptr returns a pointer to v — destructiveHint/OpenWorldHint are *bool with
// omitempty tags, so an explicit false must be taken by pointer to survive
// JSON marshalling (repo rule 3: the ZCode plan-mode predicate is
// `isMcp && !destructive`).
func ptr[T any](v T) *T { return &v }

// readOnlyAnnotations: open world — the tools call external weather APIs.
var readOnlyAnnotations = &mcp.ToolAnnotations{
	ReadOnlyHint:    true,
	DestructiveHint: ptr(false), // explicit false on the wire (plan-mode !destructive)
	IdempotentHint:  true,
	OpenWorldHint:   ptr(true), // open world: external HTTP APIs
}

// placeHint is the shared place-argument doc fragment.
const placeHint = "Place: a city name in Russian or Latin from the gazetteer (e.g. москва, спб, химки, ekb) — exact match after trimming, or unknown cities resolve via the ru.wikipedia geocoder — or direct \"lat,lon\" coordinates (e.g. 55.75,37.62)."

// sourceHint documents sources/licensing once, referenced by every tool.
const sourceHint = "Sources: open-meteo (primary; free non-commercial API, no availability guarantee) with met.no fallback for forecasts (MET Norway, CC BY 4.0 — attribution lands in the result notice; forecast-only, ≈9 days). Responses are cached in-memory (forecast/current 10 min, ERA5 archive 6 h)."

// dateRuleHint is the join-critical date contract (issue #13 §4.2).
const dateRuleHint = "All dates are ISO YYYY-MM-DD with \"today\" computed in Europe/Moscow, so rows join by date with local-time DB tables."

// Input types (inputSchema is inferred by the SDK).

type forecastInput struct {
	Place string `json:"place" jsonschema:"city name or lat,lon coordinates (e.g. москва or 55.75,37.62)"`
	Days  int    `json:"days,omitempty" jsonschema:"forecast length in days, 1..16 (default 7)"`
}

type actualInput struct {
	Place    string `json:"place" jsonschema:"city name or lat,lon coordinates (e.g. москва or 55.75,37.62)"`
	DateFrom string `json:"date_from" jsonschema:"range start, ISO YYYY-MM-DD (inclusive); up to 92 days back served by the forecast API, deeper past by the ERA5 archive (since 1940, freshness ≈ yesterday)"`
	DateTo   string `json:"date_to" jsonschema:"range end, ISO YYYY-MM-DD (inclusive); at most 366 days per call"`
}

type currentInput struct {
	Place string `json:"place" jsonschema:"city name or lat,lon coordinates (e.g. москва or 55.75,37.62)"`
}

type statsInput struct {
	Place    string `json:"place" jsonschema:"city name or lat,lon coordinates (e.g. москва or 55.75,37.62)"`
	DateFrom string `json:"date_from" jsonschema:"period start, ISO YYYY-MM-DD (inclusive)"`
	DateTo   string `json:"date_to" jsonschema:"period end, ISO YYYY-MM-DD (inclusive); at most 366 days per call"`
}

// maxSpanDays caps weather_actual / weather_stats (issue #13 §4.3).
const maxSpanDays = 366

// RegisterTools wires the four read-only tools onto the server.
func RegisterTools(s *mcp.Server, c *Client) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "weather_forecast",
		Title:       "Weather forecast (daily rows)",
		Description: "Daily weather forecast rows for a place. " + dateRuleHint + " Columns: date, tmin_c, tmax_c, precip_mm, wind_max_kmh, wmo_code, symbol (Russian). The result notice names the data source and its model update time. For current conditions use weather_current; for past days use weather_actual. " + placeHint + " " + sourceHint,
		Annotations: readOnlyAnnotations,
	}, func(ctx context.Context, req *mcp.CallToolRequest, in forecastInput) (*mcp.CallToolResult, any, error) {
		days := in.Days
		if days == 0 {
			days = 7
		}
		if days < 1 || days > 16 {
			return toolErr(fmt.Errorf("days должен быть 1..16, получено %d", in.Days))
		}
		today := Today(time.Now())
		from := today
		to := today.AddDate(0, 0, days-1)
		d, note, err := c.FetchDaily(ctx, in.Place, from, to)
		if err != nil {
			return toolErr(err)
		}
		return resultJSON(dailyEnvelope(d, note))
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "weather_actual",
		Title:       "Weather actuals / archive (daily rows)",
		Description: "Daily weather rows for a PAST or near-past date range (join them by date with business tables). " + dateRuleHint + " Ranges starting ≤92 days back are served by the forecast API (recent actuals); fully-past deeper ranges by the ERA5 archive (since 1940, preliminary ERA5T values, freshness ≈ yesterday). A range mixing deep past (>92 days back) with future dates is rejected — split it into weather_actual + weather_forecast calls. At most 366 days per call. Columns: date, tmin_c, tmax_c, precip_mm, wind_max_kmh, wmo_code, symbol (Russian). The notice names the source and model update time. " + placeHint + " " + sourceHint,
		Annotations: readOnlyAnnotations,
	}, func(ctx context.Context, req *mcp.CallToolRequest, in actualInput) (*mcp.CallToolResult, any, error) {
		from, to, err := parseRange(in.DateFrom, in.DateTo)
		if err != nil {
			return toolErr(err)
		}
		d, note, err := c.FetchDaily(ctx, in.Place, from, to)
		if err != nil {
			return toolErr(err)
		}
		return resultJSON(dailyEnvelope(d, note))
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "weather_current",
		Title:       "Current weather",
		Description: "Current conditions for a place as a single row: observed_at (RFC3339), t_c, feels_like_c (null from met.no), precip_mm, wind_kmh, wmo_code (null from met.no), symbol (Russian). Note: open-meteo precipitation here covers the past hour, met.no — the next hour. For the rest of today use weather_forecast. " + dateRuleHint + " " + placeHint + " " + sourceHint,
		Annotations: readOnlyAnnotations,
	}, func(ctx context.Context, req *mcp.CallToolRequest, in currentInput) (*mcp.CallToolResult, any, error) {
		cur, note, err := c.FetchCurrent(ctx, in.Place)
		if err != nil {
			return toolErr(err)
		}
		b := result.NewBuilder([]string{"observed_at", "t_c", "feels_like_c", "precip_mm", "wind_kmh", "wmo_code", "symbol"})
		b.TryAdd([]interface{}{cur.Current.ObservedAt, jsonNum(cur.Current.TempC), jsonNum(cur.Current.FeelsLike), round1(cur.Current.Precip), jsonNum(cur.Current.WindKMH), jsonInt(cur.Current.WMO), cur.Current.Symbol}, 128)
		return resultJSON(b.Build(sourceNotices(cur.Source, cur.ModelUpdated, note)))
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "weather_stats",
		Title:       "Weather aggregates for a period",
		Description: "One aggregate row over a date range: days, precip_mm_sum, tmin_avg_c, tmax_avg_c, precip_days_ge1mm, snow_days (WMO snow/sleet families), frost_days (tmin < 0°C). Same range rules as weather_actual (≤366 days; deep past via ERA5 archive). The notice names the source and model update time. " + dateRuleHint + " " + placeHint + " " + sourceHint,
		Annotations: readOnlyAnnotations,
	}, func(ctx context.Context, req *mcp.CallToolRequest, in statsInput) (*mcp.CallToolResult, any, error) {
		from, to, err := parseRange(in.DateFrom, in.DateTo)
		if err != nil {
			return toolErr(err)
		}
		d, note, err := c.FetchDaily(ctx, in.Place, from, to)
		if err != nil {
			return toolErr(err)
		}
		return resultJSON(statsEnvelope(d, note))
	})
}

// toolErr builds the standard error result (repo convention: IsError=true
// inside Content, not a protocol error, so the LLM can self-correct). Text
// is Russian per issue #13 §4.3.
func toolErr(err error) (*mcp.CallToolResult, any, error) {
	var r mcp.CallToolResult
	r.SetError(err)
	return &r, nil, nil
}

// resultJSON serializes an envelope into a single TextContent (repo shape).
func resultJSON(res *result.Result) (*mcp.CallToolResult, any, error) {
	b, err := json.Marshal(res)
	if err != nil {
		return toolErr(fmt.Errorf("не смог закодировать ответ: %v", err))
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(b)}},
	}, nil, nil
}

// parseRange validates ISO dates, ordering and the 366-day span cap.
func parseRange(fromS, toS string) (time.Time, time.Time, error) {
	from, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(fromS), msk)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("date_from: жду дату YYYY-MM-DD, получено %q", fromS)
	}
	to, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(toS), msk)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("date_to: жду дату YYYY-MM-DD, получено %q", toS)
	}
	if to.Before(from) {
		return time.Time{}, time.Time{}, fmt.Errorf("пустой диапазон дат: date_from=%s позже date_to=%s", from.Format("2006-01-02"), to.Format("2006-01-02"))
	}
	if to.Sub(from).Hours()/24 > maxSpanDays {
		return time.Time{}, time.Time{}, fmt.Errorf("диапазон больше %d дней (%s..%s) — разобью: продолжай следующим вызовом с date_from=%s", maxSpanDays, from.Format("2006-01-02"), to.Format("2006-01-02"), to.AddDate(0, 0, -maxSpanDays).Format("2006-01-02"))
	}
	return from, to, nil
}

// dailyEnvelope assembles the table Result for forecast/actual calls.
func dailyEnvelope(d dailyResult, fallbackNote string) *result.Result {
	b := result.NewBuilder([]string{"date", "tmin_c", "tmax_c", "precip_mm", "wind_max_kmh", "wmo_code", "symbol"})
	var lastDate string
	truncated := false
	for _, day := range d.Days {
		row := []interface{}{day.Date, jsonNum(day.Tmin), jsonNum(day.Tmax), day.Precip, jsonNum(day.WindMax), jsonInt(day.WMO), symbolsRussian(day.Symbols)}
		chunk := 24 + len(day.Date) + 48 // date + numeric cells + symbol allowance
		if !b.TryAdd(row, chunk) {
			truncated = true
			break
		}
		lastDate = day.Date
	}
	notices := sourceNotices(d.Source, d.ModelUpdated, fallbackNote)
	if truncated && lastDate != "" {
		notices = append(notices, fmt.Sprintf("продолжи с date_from=%s", nextDate(lastDate)))
	}
	return b.Build(notices)
}

// statsEnvelope aggregates day rows into the single weather_stats row.
func statsEnvelope(d dailyResult, fallbackNote string) *result.Result {
	var precipSum float64
	var tminSum, tmaxSum float64
	var tminN, tmaxN, precipDays, snowDays, frostDays int
	for _, day := range d.Days {
		precipSum += day.Precip
		if day.Precip >= 1.0 {
			precipDays++
		}
		if day.Tmin != nil {
			tminSum += *day.Tmin
			tminN++
			if *day.Tmin < 0 {
				frostDays++
			}
		}
		if day.Tmax != nil {
			tmaxSum += *day.Tmax
			tmaxN++
		}
		for _, s := range day.Symbols {
			if snowTokens[s] {
				snowDays++
				break
			}
		}
	}
	var tminAvg, tmaxAvg interface{}
	if tminN > 0 {
		tminAvg = round1(tminSum / float64(tminN))
	}
	if tmaxN > 0 {
		tmaxAvg = round1(tmaxSum / float64(tmaxN))
	}
	b := result.NewBuilder([]string{"days", "precip_mm_sum", "tmin_avg_c", "tmax_avg_c", "precip_days_ge1mm", "snow_days", "frost_days"})
	b.TryAdd([]interface{}{len(d.Days), round1(precipSum), tminAvg, tmaxAvg, precipDays, snowDays, frostDays}, 96)
	return b.Build(sourceNotices(d.Source, d.ModelUpdated, fallbackNote))
}

// sourceNotices is the provenance block: source label, model update time,
// met.no attribution (CC BY 4.0) and the fallback reason when present.
func sourceNotices(source, modelUpdated, fallbackNote string) []string {
	notices := []string{fmt.Sprintf("источник: %s (модель: %s)", source, modelUpdated)}
	if strings.Contains(source, "met.no") {
		notices = append(notices, "данные met.no — CC BY 4.0, атрибуция: MET Norway / yr.no")
	}
	if fallbackNote != "" {
		notices = append(notices, fallbackNote)
	}
	return notices
}

// jsonNum / jsonInt keep nullable cells JSON-native (nil marshals to null).
func jsonNum(x *float64) interface{} {
	if x == nil {
		return nil
	}
	return *x
}

func jsonInt(x *int) interface{} {
	if x == nil {
		return nil
	}
	return *x
}

// nextDate adds one day to an ISO date string.
func nextDate(iso string) string {
	t, err := time.ParseInLocation("2006-01-02", iso, msk)
	if err != nil {
		return iso
	}
	return t.AddDate(0, 0, 1).Format("2006-01-02")
}
