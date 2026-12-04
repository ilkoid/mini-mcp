// mcp-weather — read-only weather MCP server (open-meteo primary, met.no
// fallback) over the shared internal/result envelope. Behavioral spec:
// weather.py v1.1; request: issue #13.
//
// Stdout discipline (repo rule 2): stdout carries ONLY MCP protocol frames;
// all logging (and --selftest output) goes to stderr.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"mini-mcp/internal/weather"
)

const (
	serverVersion = "0.1.0"
	defaultUA     = "mcp-weather/" + serverVersion + " (+https://github.com/ilkoid/mini-mcp)"
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("mcp-weather: ")
	// All logger output goes to stderr (stdout discipline — repo rule 2).
	log.SetOutput(os.Stderr)

	var (
		source           = flag.String("source", weather.SourceAuto, "weather source: auto | open-meteo | met.no")
		httpTimeout      = flag.Duration("timeout", 20*time.Second, "per-request HTTP timeout (archive uses max(45s, this))")
		apiKeyEnv        = flag.String("api-key-env", "", "environment variable holding the open-meteo customer API key (empty = free tier)")
		userAgent        = flag.String("user-agent", defaultUA, "identifying User-Agent (met.no ToS wants contact info — override at deploy time)")
		cacheTTLForecast = flag.Duration("cache-ttl-forecast", 10*time.Minute, "in-memory cache TTL for forecast responses")
		cacheTTLCurrent  = flag.Duration("cache-ttl-current", 10*time.Minute, "in-memory cache TTL for current-conditions responses")
		cacheTTLArchive  = flag.Duration("cache-ttl-archive", 6*time.Hour, "in-memory cache TTL for ERA5 archive responses")
		cacheTTLGeocode  = flag.Duration("cache-ttl-geocode", 24*time.Hour, "in-memory cache TTL for geocoded places")
		selftest         = flag.Bool("selftest", false, "run live checks (current + forecast + archive) and exit")
	)
	flag.Parse()

	switch *source {
	case weather.SourceAuto, weather.SourceOpenMeteo, weather.SourceMetno:
	default:
		fmt.Fprintf(os.Stderr, "invalid --source %q: auto | open-meteo | met.no\n", *source)
		os.Exit(2)
	}

	cfg := weather.Config{
		Source:           *source,
		UserAgent:        *userAgent,
		HTTPTimeout:      *httpTimeout,
		CacheTTLForecast: *cacheTTLForecast,
		CacheTTLCurrent:  *cacheTTLCurrent,
		CacheTTLArchive:  *cacheTTLArchive,
		CacheTTLGeocode:  *cacheTTLGeocode,
	}
	if *apiKeyEnv != "" {
		key := os.Getenv(*apiKeyEnv)
		if key == "" {
			fmt.Fprintf(os.Stderr, "--api-key-env %s: variable is not set or empty\n", *apiKeyEnv)
			os.Exit(2)
		}
		cfg.APIKey = key // never logged, never part of any tool output
	}

	client := weather.NewClient(cfg)

	if *selftest {
		os.Exit(runSelftest(context.Background(), client))
	}

	server := mcp.NewServer(&mcp.Implementation{
		Name:    "mcp-weather",
		Title:   "Weather (read-only, open-meteo / met.no)",
		Version: serverVersion,
	}, nil)
	weather.RegisterTools(server, client)

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil {
		fmt.Fprintf(os.Stderr, "serve error: %v\n", err)
		os.Exit(1)
	}
}

// runSelftest exercises the three live paths (issue #13 §4.5): current
// conditions, a short forecast and one archive request. Output goes to
// stderr only; exit code 0 = pass, 1 = fail.
func runSelftest(ctx context.Context, c *weather.Client) int {
	today := weather.Today(time.Now())

	fmt.Fprintf(os.Stderr, "selftest: source pipeline for москва\n")

	cur, _, err := c.FetchCurrent(ctx, "москва")
	if err != nil {
		fmt.Fprintf(os.Stderr, "FAIL: weather_current москва: %v\n", err)
		return 1
	}
	fmt.Fprintf(os.Stderr, "ok: weather_current москва: %s t=%s°C осадки %.1f мм (%s)\n",
		cur.Current.ObservedAt, numToStr(cur.Current.TempC), cur.Current.Precip, cur.Source)

	fc, _, err := c.FetchDaily(ctx, "москва", today, today.AddDate(0, 0, 2))
	if err != nil {
		fmt.Fprintf(os.Stderr, "FAIL: weather_forecast москва 3 дня: %v\n", err)
		return 1
	}
	fmt.Fprintf(os.Stderr, "ok: weather_forecast москва 3 дня: %d строк (%s)\n", len(fc.Days), fc.Source)

	// The DEEP PAST week (>92 days back) — this range is served by the ERA5
	// ARCHIVE API, not the forecast API, so the selftest covers both branches
	// (issue #13 §4.5: current + forecast + one archive request). A recent
	// past week would silently exercise the forecast API again and leave the
	// archive path untested.
	ac, _, err := c.FetchDaily(ctx, "москва", today.AddDate(0, 0, -120), today.AddDate(0, 0, -114))
	if err != nil {
		fmt.Fprintf(os.Stderr, "FAIL: weather_actual москва архив (120..114 дня назад): %v\n", err)
		return 1
	}
	fmt.Fprintf(os.Stderr, "ok: weather_actual москва архив (120..114 дня назад): %d строк (%s)\n", len(ac.Days), ac.Source)

	fmt.Fprintln(os.Stderr, "selftest: PASS")
	return 0
}

func numToStr(x *float64) string {
	if x == nil {
		return "n/a"
	}
	return fmt.Sprintf("%.1f", *x)
}
