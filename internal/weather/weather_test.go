package weather

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newTestClient builds a client with test defaults; endpoints are swapped
// by each test to local httptest servers.
func newTestClient(source string) *Client {
	return NewClient(Config{
		Source:           source,
		UserAgent:        "mcp-weather-test",
		HTTPTimeout:      2 * time.Second,
		CacheTTLForecast: time.Minute,
		CacheTTLCurrent:  time.Minute,
		CacheTTLArchive:  time.Minute,
		CacheTTLGeocode:  time.Minute,
	})
}

// deadServer returns a closed httptest URL: connections refuse, producing
// the network-error path without any wire traffic.
func deadServer() string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Close()
	return srv.URL
}

// fixtureServer serves a fixed body on every request.
func fixtureServer(t *testing.T, body string, probe func(*http.Request)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if probe != nil {
			probe(r)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(body))
	}))
}

// withEndpoints swaps the package-level endpoint vars for the test and
// restores them after.
func withEndpoints(t *testing.T, omForecast, omArchive, metno, wiki string) {
	t.Helper()
	oldF, oldA, oldM, oldW := omForecastBaseURL, omArchiveBaseURL, metnoBaseURL, wikipediaBaseURL
	omForecastBaseURL, omArchiveBaseURL, metnoBaseURL, wikipediaBaseURL = omForecast, omArchive, metno, wiki
	t.Cleanup(func() {
		omForecastBaseURL, omArchiveBaseURL, metnoBaseURL, wikipediaBaseURL = oldF, oldA, oldM, oldW
	})
}

func mustDate(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.ParseInLocation("2006-01-02", s, msk)
	if err != nil {
		t.Fatalf("bad date %q: %v", s, err)
	}
	return d
}

// --- codes ---

func TestWMOKnownCodes(t *testing.T) {
	if WMO[0].Ru != "ясно" {
		t.Errorf("WMO[0].Ru = %q", WMO[0].Ru)
	}
	if WMO[71].Token != "lightsnow" {
		t.Errorf("WMO[71].Token = %q", WMO[71].Token)
	}
	if WMO[95].Ru != "гроза" {
		t.Errorf("WMO[95].Ru = %q", WMO[95].Ru)
	}
}

// TestWMOTokensAreSYMSKeys is the rendering invariant pinned by weather.py:
// every WMO token must resolve through SYMS.
func TestWMOTokensAreSYMSKeys(t *testing.T) {
	for code, e := range WMO {
		if _, ok := SYMS[e.Token]; !ok {
			t.Errorf("WMO %d token %q missing from SYMS", code, e.Token)
		}
	}
}

// TestWMOThunderstormFamily: 95/96/99 share one token (set-dedup collapses
// them) but keep distinct Russian texts.
func TestWMOThunderstormFamily(t *testing.T) {
	tokens := map[string]bool{}
	for _, code := range []int{95, 96, 99} {
		tokens[WMO[code].Token] = true
	}
	if len(tokens) != 1 || !tokens["thunderstorm"] {
		t.Errorf("95/96/99 tokens = %v, want one shared thunderstorm", tokens)
	}
	if WMO[95].Ru == WMO[96].Ru || WMO[96].Ru == WMO[99].Ru {
		t.Error("thunderstorm Russian texts must differ across 95/96/99")
	}
}

func TestSymbolsRussian(t *testing.T) {
	if got := symbolsRussian(nil); got != "—" {
		t.Errorf("symbolsRussian(nil) = %q", got)
	}
	got := symbolsRussian([]string{"lightsnow", "snow"})
	if got != "неб. снег, снег" {
		t.Errorf("symbolsRussian = %q", got)
	}
}

// --- geocode ---

func TestResolveGazetteerHitWithoutNetwork(t *testing.T) {
	c := newTestClient(SourceAuto)
	withEndpoints(t, deadServer(), deadServer(), deadServer(), deadServer())
	loc, err := c.resolvePlace(t.Context(), "спб")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if loc.Lat != 59.9386 || loc.Lon != 30.3141 {
		t.Errorf("coords = %v/%v", loc.Lat, loc.Lon)
	}
	if loc.Name != "спб" { // weather.py keeps the query as the name
		t.Errorf("name = %q", loc.Name)
	}
}

func TestResolveCoordinatesDirect(t *testing.T) {
	c := newTestClient(SourceAuto)
	loc, err := c.resolvePlace(t.Context(), "55.75,37.62")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if loc.Lat != 55.75 || loc.Lon != 37.62 {
		t.Errorf("coords = %v/%v", loc.Lat, loc.Lon)
	}
	if loc.Name != "55.7500,37.6200" {
		t.Errorf("name = %q", loc.Name)
	}
}

func TestResolveCoordinatesExtraFieldsIgnored(t *testing.T) {
	c := newTestClient(SourceAuto)
	loc, err := c.resolvePlace(t.Context(), "55.75,37.62,junk")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if loc.Lat != 55.75 || loc.Lon != 37.62 {
		t.Errorf("coords = %v/%v", loc.Lat, loc.Lon)
	}
}

// TestResolveCoordinatesInvalid pins the deliberate deviation from
// weather.py: a clean error instead of a traceback on non-numeric fields.
func TestResolveCoordinatesInvalid(t *testing.T) {
	c := newTestClient(SourceAuto)
	_, err := c.resolvePlace(t.Context(), "спб,россия")
	if err == nil || !strings.Contains(err.Error(), "не понял координаты") {
		t.Errorf("err = %v", err)
	}
}

func TestResolveCoordinatesOutOfRange(t *testing.T) {
	c := newTestClient(SourceAuto)
	if _, err := c.resolvePlace(t.Context(), "99,10"); err == nil || !strings.Contains(err.Error(), "вне диапазона") {
		t.Errorf("err = %v", err)
	}
	if _, err := c.resolvePlace(t.Context(), "55,181"); err == nil || !strings.Contains(err.Error(), "вне диапазона") {
		t.Errorf("err = %v", err)
	}
}

func TestResolveWikipedia(t *testing.T) {
	c := newTestClient(SourceAuto)
	var gotTitles string
	wiki := fixtureServer(t, wikipediaFixture, func(r *http.Request) {
		gotTitles = r.URL.Query().Get("titles")
	})
	withEndpoints(t, deadServer(), deadServer(), deadServer(), wiki.URL)
	// Wikipedia receives the ORIGINAL case (weather.py parity), not the
	// lowercased gazetteer key.
	loc, err := c.resolvePlace(t.Context(), "Тверь")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if loc.Lat != 56.8587 || loc.Lon != 35.9176 {
		t.Errorf("coords = %v/%v", loc.Lat, loc.Lon)
	}
	if loc.Name != "Тверь" {
		t.Errorf("name = %q", loc.Name)
	}
	if gotTitles != "Тверь" {
		t.Errorf("titles = %q, want original case", gotTitles)
	}
}

func TestResolveUnknownCity(t *testing.T) {
	c := newTestClient(SourceAuto)
	wiki := fixtureServer(t, wikipediaNoCoordsFixture, nil)
	withEndpoints(t, deadServer(), deadServer(), deadServer(), wiki.URL)
	_, err := c.resolvePlace(t.Context(), "васюки")
	if err == nil || !strings.Contains(err.Error(), "не знаю город") || !strings.Contains(err.Error(), "справочник") {
		t.Errorf("err = %v", err)
	}
}

func TestResolveEmptyPlace(t *testing.T) {
	c := newTestClient(SourceAuto)
	if _, err := c.resolvePlace(t.Context(), "  "); err == nil || !strings.Contains(err.Error(), "укажи город") {
		t.Errorf("err = %v", err)
	}
}

// --- chooseEndpoint (weather.py TestChooseEndpoint parity) ---

func TestChooseEndpoint(t *testing.T) {
	today := mustDate(t, "2026-12-04")
	cases := []struct {
		name       string
		from, to   string
		wantMode   endpointMode
		wantPast   int
		wantFut    int
		wantErr    string
	}{
		{"future_forecast", "2026-12-04", "2026-12-11", modeForecast, 0, 8, ""},
		{"recent_past_forecast", "2026-11-27", "2026-12-03", modeForecast, 7, 1, ""},
		{"past_at_92d_boundary_forecast", "2026-09-03", "2026-09-15", modeForecast, 92, 1, ""},
		{"93d_back_is_deep", "2026-09-02", "2026-09-15", modeArchive, 0, 0, ""}, // fully past → archive
		{"deep_past_archive", "2026-08-01", "2026-08-31", modeArchive, 0, 0, ""},
		{"mixed_deep_past_and_future_rejected", "2026-08-01", "2026-12-04", "", 0, 0, "смешивает"},
		{"too_far_future_rejected", "2026-12-04", "2026-12-21", "", 0, 0, "16 дней"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mode, past, fut, err := chooseEndpoint(mustDate(t, tc.from), mustDate(t, tc.to), today)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if mode != tc.wantMode || past != tc.wantPast || fut != tc.wantFut {
				t.Errorf("got %s/%d/%d, want %s/%d/%d", mode, past, fut, tc.wantMode, tc.wantPast, tc.wantFut)
			}
		})
	}
}

// --- open-meteo parsing / fetch ---

func TestOmParseValuesAndRangeFilter(t *testing.T) {
	var resp omResponse
	if err := json.Unmarshal([]byte(omDailyFixture), &resp); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	days := omParse(resp, mustDate(t, "2026-12-03"), mustDate(t, "2026-12-04"))
	if len(days) != 2 {
		t.Fatalf("days = %d, want 2 (range filter)", len(days))
	}
	d := days[0]
	if d.Date != "2026-12-03" || *d.Tmin != -5.8 || *d.Tmax != -4.0 || d.Precip != 1.7 || *d.WMO != 77 || *d.WindMax != 10.8 {
		t.Errorf("day = %+v", d)
	}
	if len(d.Symbols) != 1 || d.Symbols[0] != "snow" {
		t.Errorf("symbols = %v", d.Symbols)
	}
}

func TestOmParseEmptyWhenOutOfRange(t *testing.T) {
	var resp omResponse
	if err := json.Unmarshal([]byte(omDailyFixture), &resp); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	if days := omParse(resp, mustDate(t, "2027-01-01"), mustDate(t, "2027-01-07")); len(days) != 0 {
		t.Errorf("days = %d, want 0", len(days))
	}
}

func TestOmParseNullPrecipToZero(t *testing.T) {
	var resp omResponse
	if err := json.Unmarshal([]byte(omDailyNullPrecipFixture), &resp); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	days := omParse(resp, mustDate(t, "2026-12-03"), mustDate(t, "2026-12-03"))
	if len(days) != 1 {
		t.Fatalf("days = %d", len(days))
	}
	if days[0].Precip != 0 {
		t.Errorf("precip = %v, want 0 (null coerced)", days[0].Precip)
	}
	if days[0].WindMax != nil {
		t.Errorf("wind = %v, want nil preserved", days[0].WindMax)
	}
}

func TestOmFetchForecastURLParams(t *testing.T) {
	c := newTestClient(SourceOpenMeteo)
	var query strings.Builder
	srv := fixtureServer(t, omDailyFixture, func(r *http.Request) {
		query.WriteString(r.URL.RawQuery)
	})
	withEndpoints(t, srv.URL, deadServer(), deadServer(), deadServer())
	today := Today(time.Now())
	from, to := today.AddDate(0, 0, -2), today.AddDate(0, 0, 2)
	d, err := c.omFetchDaily(t.Context(), Location{Name: "москва", Lat: 55.7558, Lon: 37.6173}, modeForecast, 2, 3, from, to, today)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	q := query.String()
	for _, want := range []string{"past_days=2", "forecast_days=3", "timezone=Europe%2FMoscow", "daily=weather_code"} {
		if !strings.Contains(q, want) {
			t.Errorf("query %q missing %q", q, want)
		}
	}
	if d.Source != "open-meteo факт+прогноз" {
		t.Errorf("source = %q", d.Source)
	}
	if d.ModelUpdated == "" {
		t.Error("model_updated must be stamped (UTC snapshot)")
	}
}

func TestOmFetchArchiveURLParams(t *testing.T) {
	c := newTestClient(SourceOpenMeteo)
	var query strings.Builder
	srv := fixtureServer(t, omDailyFixture, func(r *http.Request) {
		query.WriteString(r.URL.RawQuery)
	})
	withEndpoints(t, deadServer(), srv.URL, deadServer(), deadServer())
	today := Today(time.Now())
	from, to := today.AddDate(0, 0, -120), today.AddDate(0, 0, -113)
	d, err := c.omFetchDaily(t.Context(), Location{Name: "москва", Lat: 55.7558, Lon: 37.6173}, modeArchive, 0, 0, from, to, today)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	q := query.String()
	for _, want := range []string{"start_date=" + from.Format("2006-01-02"), "end_date=" + to.Format("2006-01-02"), "timezone=Europe%2FMoscow"} {
		if !strings.Contains(q, want) {
			t.Errorf("query %q missing %q", q, want)
		}
	}
	if d.Source != "open-meteo архив ERA5" {
		t.Errorf("source = %q", d.Source)
	}
}

func TestOmCurrent(t *testing.T) {
	c := newTestClient(SourceOpenMeteo)
	srv := fixtureServer(t, omCurrentFixture, nil)
	withEndpoints(t, srv.URL, deadServer(), deadServer(), deadServer())
	cur, err := c.omFetchCurrent(t.Context(), Location{Name: "москва", Lat: 55.7558, Lon: 37.6173})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	got := cur.Current
	if got.ObservedAt != "2026-12-04T21:15:00+03:00" {
		t.Errorf("observed_at = %q (MSK wall clock must gain the offset)", got.ObservedAt)
	}
	if *got.TempC != -5.2 || *got.FeelsLike != -9.1 || got.Precip != 0.1 || *got.WindKMH != 11.2 || *got.WMO != 3 {
		t.Errorf("current = %+v", got)
	}
	if got.Symbol != "облачно" {
		t.Errorf("symbol = %q", got.Symbol)
	}
}

// --- met.no aggregation ---

func TestMetnoAggregateNoDoubleCount(t *testing.T) {
	var resp metnoResponse
	if err := json.Unmarshal([]byte(metnoSeriesFixture), &resp); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	days := metnoAggregate(resp, mustDate(t, "2026-12-04"), mustDate(t, "2026-12-04"))
	if len(days) != 1 {
		t.Fatalf("days = %d, want 1", len(days))
	}
	d := days[0]
	if d.Date != "2026-12-04" {
		t.Errorf("date = %q (Moscow-local bucket)", d.Date)
	}
	if d.Precip != 1.5 { // 0.2 + 0.3 + honest 6h 1.0; the 2.0 overlap must be excluded
		t.Errorf("precip = %v, want 1.5 (overlap trap!)", d.Precip)
	}
	if *d.Tmin != -3.9 || *d.Tmax != -1.2 {
		t.Errorf("tmin/tmax = %v/%v", d.Tmin, d.Tmax)
	}
	if *d.WindMax != 18 { // 5 m/s → 18 km/h
		t.Errorf("wind = %v, want 18 km/h", *d.WindMax)
	}
	if strings.Join(d.Symbols, ",") != "cloudy,lightsnow,snow" {
		t.Errorf("symbols = %v", d.Symbols)
	}
	if d.WMO != nil {
		t.Errorf("met.no days carry no WMO code, got %v", *d.WMO)
	}
}

func TestMetnoAggregateRangeFilter(t *testing.T) {
	var resp metnoResponse
	if err := json.Unmarshal([]byte(metnoSeriesFixture), &resp); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	if days := metnoAggregate(resp, mustDate(t, "2026-12-05"), mustDate(t, "2026-12-06")); len(days) != 0 {
		t.Errorf("days = %d, want 0", len(days))
	}
}

func TestMetnoCurrent(t *testing.T) {
	c := newTestClient(SourceMetno)
	srv := fixtureServer(t, metnoSeriesFixture, nil)
	withEndpoints(t, deadServer(), deadServer(), srv.URL, deadServer())
	cur, err := c.metnoFetchCurrent(t.Context(), Location{Name: "москва", Lat: 55.7558, Lon: 37.6173})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	got := cur.Current
	if *got.TempC != -3.5 {
		t.Errorf("t = %v", *got.TempC)
	}
	if got.FeelsLike != nil {
		t.Error("met.no has no feels-like — must stay null")
	}
	if got.WMO != nil {
		t.Error("met.no has no WMO code — must stay null")
	}
	if got.Precip != 0.2 {
		t.Errorf("precip = %v, want 0.2 (next_1_hours)", got.Precip)
	}
	if got.Symbol != "снег" { // "snow_day" → token "snow" → SYMS
		t.Errorf("symbol = %q", got.Symbol)
	}
	if got.ObservedAt != "2026-12-04T06:00:00Z" {
		t.Errorf("observed_at = %q", got.ObservedAt)
	}
	if got.WindKMH != nil {
		// first element has no wind — must stay nil
		t.Errorf("wind = %v, want nil", got.WindKMH)
	}
}
