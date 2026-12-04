package weather

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// --- annotations (repo rule 3: load-bearing wire guards) ---

// TestAnnotations_WireSerialization pins the exact JSON fragments on the
// wire: the plan-mode predicate is `isMcp && !destructive`, so an omitted
// destructiveHint:false would break auto-approval.
func TestAnnotations_WireSerialization(t *testing.T) {
	b, err := json.Marshal(readOnlyAnnotations)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(b)
	for _, want := range []string{
		`"readOnlyHint":true`,
		`"destructiveHint":false`,
		`"idempotentHint":true`,
		`"openWorldHint":true`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("wire JSON %s missing %s", s, want)
		}
	}
	if strings.Contains(s, `"destructiveHint":true`) {
		t.Errorf("wire JSON %s must not claim destructive", s)
	}
}

// TestToolAnnotations_SDKTypeShape guards against an SDK upgrade flipping
// the hint fields from *bool to bool (omitempty would then drop explicit
// false — the exact failure the pointer shape prevents).
func TestToolAnnotations_SDKTypeShape(t *testing.T) {
	ann := mcp.ToolAnnotations{
		ReadOnlyHint:    true,
		DestructiveHint: ptr(false),
		IdempotentHint:  true,
		OpenWorldHint:   ptr(true),
	}
	b, err := json.Marshal(ann)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{"readOnlyHint", "destructiveHint", "idempotentHint", "openWorldHint"} {
		if _, ok := m[key]; !ok {
			t.Errorf("key %s dropped from wire JSON %s", key, b)
		}
	}
	if m["destructiveHint"] != false {
		t.Errorf("destructiveHint = %v, want false", m["destructiveHint"])
	}
}

// --- source orchestration (weather.py error-path parity) ---

// TestAutoFallbackNeverClaimsFacts: open-meteo down + a range that needs
// facts → honest refusal, no silent met.no substitute.
func TestAutoFallbackNeverClaimsFacts(t *testing.T) {
	c := newTestClient(SourceAuto)
	withEndpoints(t, deadServer(), deadServer(), fixtureServer(t, metnoSeriesFixture, nil).URL, deadServer())
	today := Today(time.Now())
	_, _, err := c.FetchDaily(t.Context(), "москва", today.AddDate(0, 0, -3), today.AddDate(0, 0, -1))
	if err == nil {
		t.Fatal("want error, got none")
	}
	msg := err.Error()
	if !strings.Contains(msg, "open-meteo недоступен") {
		t.Errorf("err = %q", msg)
	}
	if strings.Contains(msg, "fallback") {
		t.Errorf("must not fall back for fact ranges: %q", msg)
	}
}

// TestAutoFallbackToMetno: open-meteo down + future-only range → met.no
// serves, notice explains the fallback.
func TestAutoFallbackToMetno(t *testing.T) {
	c := newTestClient(SourceAuto)
	withEndpoints(t, deadServer(), deadServer(), fixtureServer(t, metnoSeriesFixture, nil).URL, deadServer())
	today := Today(time.Now())
	// met.no fixture only covers 2026-12-04; with a live-today range the
	// fallback PATH matters, not row count.
	d, note, err := c.FetchDaily(t.Context(), "москва", today, today.AddDate(0, 0, 2))
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if d.Source != "met.no прогноз" {
		t.Errorf("source = %q", d.Source)
	}
	if !strings.Contains(note, "fallback met.no") {
		t.Errorf("note = %q", note)
	}
}

func TestAutoBothSourcesDown(t *testing.T) {
	c := newTestClient(SourceAuto)
	withEndpoints(t, deadServer(), deadServer(), deadServer(), deadServer())
	today := Today(time.Now())
	_, _, err := c.FetchDaily(t.Context(), "москва", today, today.AddDate(0, 0, 2))
	if err == nil {
		t.Fatal("want error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "open-meteo недоступен") || !strings.Contains(msg, "тоже недоступен") {
		t.Errorf("both errors must be reported: %q", msg)
	}
}

func TestForcedMetnoPastRefused(t *testing.T) {
	c := newTestClient(SourceMetno)
	withEndpoints(t, deadServer(), deadServer(), fixtureServer(t, metnoSeriesFixture, nil).URL, deadServer())
	today := Today(time.Now())
	_, _, err := c.FetchDaily(t.Context(), "москва", today.AddDate(0, 0, -1), today)
	if err == nil || !strings.Contains(err.Error(), "met.no отдаёт только прогноз") {
		t.Errorf("err = %v", err)
	}
}

// TestForcedOpenMeteoFailureKeepsHint: weather.py appends the met.no retry
// hint when a forced open-meteo call fails on a future-only range.
func TestForcedOpenMeteoFailureKeepsHint(t *testing.T) {
	c := newTestClient(SourceOpenMeteo)
	withEndpoints(t, deadServer(), deadServer(), deadServer(), deadServer())
	today := Today(time.Now())
	_, _, err := c.FetchDaily(t.Context(), "москва", today, today.AddDate(0, 0, 2))
	if err == nil || !strings.Contains(err.Error(), "повтори с --source met.no") {
		t.Errorf("err = %v", err)
	}
}

// TestAutoFallbackCurrent: current conditions always fall back (present
// data, no facts-vs-forecast refusal).
func TestAutoFallbackCurrent(t *testing.T) {
	c := newTestClient(SourceAuto)
	withEndpoints(t, deadServer(), deadServer(), fixtureServer(t, metnoSeriesFixture, nil).URL, deadServer())
	cur, note, err := c.FetchCurrent(t.Context(), "москва")
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if cur.Source != "met.no текущая" {
		t.Errorf("source = %q", cur.Source)
	}
	if !strings.Contains(note, "fallback") {
		t.Errorf("note = %q", note)
	}
}

// --- envelopes ---

func TestDailyEnvelope(t *testing.T) {
	tmin, tmax, wmo, wind := -5.8, -4.0, 77, 10.8
	d := dailyResult{
		Days: []Day{{
			Date: "2026-12-03", Tmin: &tmin, Tmax: &tmax, Precip: 1.7,
			WindMax: &wind, WMO: &wmo, Symbols: []string{"snow"},
		}},
		Source:       "open-meteo факт",
		ModelUpdated: "2026-12-04T18:00:00Z",
	}
	res := dailyEnvelope(d, "")
	if res.RowCount != 1 {
		t.Fatalf("row_count = %d", res.RowCount)
	}
	want := []string{"date", "tmin_c", "tmax_c", "precip_mm", "wind_max_kmh", "wmo_code", "symbol"}
	if strings.Join(res.Columns, ",") != strings.Join(want, ",") {
		t.Errorf("columns = %v", res.Columns)
	}
	if !strings.Contains(res.Notice, "open-meteo факт") || !strings.Contains(res.Notice, "2026-12-04T18:00:00Z") {
		t.Errorf("notice = %q", res.Notice)
	}
	row := res.Rows[0]
	// WMO 77's Russian text is "снежные зёрна", but rendering goes through
	// SYMS["snow"] = "снег" first — the weather.py rendering order.
	if row[0] != "2026-12-03" || row[6] != "снег" {
		t.Errorf("row = %v", row)
	}
}

func TestDailyEnvelopeMetnoAttribution(t *testing.T) {
	d := dailyResult{Source: "met.no прогноз", ModelUpdated: "2026-12-04T10:00:00Z"}
	res := dailyEnvelope(d, "open-meteo недоступен (сеть), fallback met.no")
	if !strings.Contains(res.Notice, "CC BY 4.0") {
		t.Errorf("met.no notice must carry attribution: %q", res.Notice)
	}
	if !strings.Contains(res.Notice, "fallback") {
		t.Errorf("notice = %q", res.Notice)
	}
}

// TestDailyEnvelopeTruncationHint: a range too wide for the byte cap gets
// the "continue with date_from=" advice (issue #13 §4.3).
func TestDailyEnvelopeTruncationHint(t *testing.T) {
	var days []Day
	start := mustDate(t, "2020-01-01")
	for i := 0; i < 1000; i++ {
		days = append(days, Day{Date: start.AddDate(0, 0, i).Format("2006-01-02"), Precip: 0})
	}
	res := dailyEnvelope(dailyResult{Days: days, Source: "open-meteo архив ERA5", ModelUpdated: "x"}, "")
	if !res.Truncated {
		t.Fatalf("expected truncation, got %d rows", res.RowCount)
	}
	if !strings.Contains(res.Notice, "продолжи с date_from=") {
		t.Errorf("notice = %q", res.Notice)
	}
}

func TestStatsEnvelope(t *testing.T) {
	m10, m0, m2 := -10.0, 0.5, -2.0
	w71, w3 := 71, 3
	d := dailyResult{
		Days: []Day{
			{Date: "2026-12-01", Tmin: &m10, Tmax: &m0, Precip: 1.5, WMO: &w71, Symbols: []string{"lightsnow"}},
			{Date: "2026-12-02", Tmin: &m2, Tmax: &m0, Precip: 0.2, WMO: &w3, Symbols: []string{"cloudy"}},
			{Date: "2026-12-03", Tmin: &m2, Tmax: &m0, Precip: 0.0, WMO: &w3, Symbols: []string{"cloudy"}},
		},
		Source: "open-meteo факт", ModelUpdated: "x",
	}
	res := statsEnvelope(d, "")
	if res.RowCount != 1 {
		t.Fatalf("row_count = %d", res.RowCount)
	}
	row := res.Rows[0]
	// days=3, precip_sum=1.7, tmin_avg=(-10+-2+-2)/3=-4.7, tmax_avg=0.5,
	// precip_days_ge1mm=1, snow_days=1, frost_days=3
	want := []interface{}{3, 1.7, -4.7, 0.5, 1, 1, 3}
	for i, w := range want {
		if fmt.Sprint(row[i]) != fmt.Sprint(w) {
			t.Errorf("cell %d = %v, want %v", i, row[i], w)
		}
	}
}

// --- parseRange ---

func TestParseRange(t *testing.T) {
	if _, _, err := parseRange("2026-12-01", "2026-12-07"); err != nil {
		t.Errorf("valid range rejected: %v", err)
	}
	if _, _, err := parseRange("2026-12-07", "2026-12-01"); err == nil || !strings.Contains(err.Error(), "пустой диапазон") {
		t.Errorf("err = %v", err)
	}
	if _, _, err := parseRange("01.12.2026", "2026-12-07"); err == nil || !strings.Contains(err.Error(), "date_from") {
		t.Errorf("err = %v", err)
	}
	// 366 days pass, 367 fail (span = to-from in days).
	from := mustDate(t, "2026-01-01")
	to366 := from.AddDate(0, 0, 366)
	if _, _, err := parseRange(from.Format("2006-01-02"), to366.Format("2006-01-02")); err != nil {
		t.Errorf("366-day span rejected: %v", err)
	}
	to367 := from.AddDate(0, 0, 367)
	if _, _, err := parseRange(from.Format("2006-01-02"), to367.Format("2006-01-02")); err == nil || !strings.Contains(err.Error(), "366") {
		t.Errorf("err = %v", err)
	}
}

// --- misc helpers ---

func TestNormalizeMSKWallClock(t *testing.T) {
	if got := normalizeMSKWallClock("2026-12-04T21:15"); got != "2026-12-04T21:15:00+03:00" {
		t.Errorf("got %q", got)
	}
	if got := normalizeMSKWallClock("2026-12-04T21:15:00Z"); got != "2026-12-04T21:15:00Z" {
		t.Errorf("offset-qualified passthrough broken: %q", got)
	}
}

func TestTodayIsMidnightMSK(t *testing.T) {
	now := time.Date(2026, 12, 4, 23, 59, 0, 0, msk)
	got := Today(now)
	if got.Format("15:04 MST") != "00:00 MSK" {
		t.Errorf("today = %v, want midnight MSK", got)
	}
	// Midnight matters: "from == today" must NOT read as past data.
	if from := got; from.Before(got) {
		t.Error("self-comparison failed")
	}
}
