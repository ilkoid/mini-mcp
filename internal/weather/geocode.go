package weather

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// cities is the built-in gazetteer (weather.py parity: 16 cities, 34 lowercase
// keys, exact match after trim+lower — no substring/fuzzy matching, inner
// spacing must be exact). Wikipedia geocodes everything else.
var cities = map[string][2]float64{
	"moscow": {55.7558, 37.6173}, "москва": {55.7558, 37.6173},
	"khimki": {55.8892, 37.4406}, "химки": {55.8892, 37.4406},
	"spb": {59.9386, 30.3141}, "питер": {59.9386, 30.3141},
	"спб": {59.9386, 30.3141}, "санкт-петербург": {59.9386, 30.3141},
	"sochi": {43.5855, 39.7231}, "сочи": {43.5855, 39.7231},
	"kazan": {55.7963, 49.1088}, "казань": {55.7963, 49.1088},
	"ekb": {56.8389, 60.6057}, "екатеринбург": {56.8389, 60.6057},
	"novosibirsk": {55.0084, 82.9357}, "новосибирск": {55.0084, 82.9357},
	"nnov": {56.3269, 44.0059}, "нижний новгород": {56.3269, 44.0059},
	"krasnodar": {45.0355, 38.9753}, "краснодар": {45.0355, 38.9753},
	"samara": {53.1959, 50.1002}, "самара": {53.1959, 50.1002},
	"rostov": {47.2357, 39.7015}, "ростов-на-дону": {47.2357, 39.7015},
	"voronezh": {51.6606, 39.2006}, "воронеж": {51.6606, 39.2006},
	"volgograd": {48.7080, 44.5133}, "волгоград": {48.7080, 44.5133},
	"krasnoyarsk": {56.0153, 92.8932}, "красноярск": {56.0153, 92.8932},
	"tyumen": {57.1522, 65.5272}, "тюмень": {57.1522, 65.5272},
	"omsk": {54.9885, 73.3242}, "омск": {54.9885, 73.3242},
}

// wikipediaBaseURL is swapped by tests to a local httptest server.
var wikipediaBaseURL = "https://ru.wikipedia.org/w/api.php"

// Location is a resolved place: display name plus coordinates.
type Location struct {
	Name string
	Lat  float64
	Lon  float64
}

// resolvePlace resolves a user-supplied place string (weather.py order):
// (1) "lat,lon" direct coordinates — first two comma-separated fields,
// extra fields ignored; (2) gazetteer exact hit (name = the query itself,
// like weather.py); (3) ru.wikipedia.org coordinates lookup on the ORIGINAL
// (non-lowercased) query; (4) error listing the gazetteer.
//
// Deviations from weather.py (deliberate, listed in the PR): non-numeric
// lat,lon and out-of-range coordinates return a clean error instead of a
// traceback.
func (c *Client) resolvePlace(ctx context.Context, place string) (Location, error) {
	orig := strings.TrimSpace(place)
	q := strings.ToLower(orig)
	if q == "" {
		return Location{}, fmt.Errorf("укажи город (например «москва») или координаты lat,lon (например 55.75,37.62); справочник: %s", gazetteerList())
	}
	if strings.Contains(q, ",") {
		return parseLatLon(q)
	}
	if coords, ok := cities[q]; ok {
		return Location{Name: q, Lat: coords[0], Lon: coords[1]}, nil
	}
	if loc, ok := c.cache.getGeo(q); ok {
		return loc, nil
	}
	loc, err := c.geocodeWikipedia(ctx, orig)
	if err != nil {
		return Location{}, fmt.Errorf("не знаю город %q (справочник: %s), передай координаты lat,lon", orig, gazetteerList())
	}
	c.cache.setGeo(q, loc, c.cfg.CacheTTLGeocode)
	return loc, nil
}

// parseLatLon parses "lat,lon" (already trimmed+lowercased). Deliberate
// deviation from weather.py: validation instead of a traceback.
func parseLatLon(q string) (Location, error) {
	fields := strings.SplitN(q, ",", 3)
	lat, err := strconv.ParseFloat(strings.TrimSpace(fields[0]), 64)
	if err != nil {
		return Location{}, fmt.Errorf("не понял координаты %q: жду lat,lon числами (например 55.75,37.62)", q)
	}
	lon, err := strconv.ParseFloat(strings.TrimSpace(fields[1]), 64)
	if err != nil {
		return Location{}, fmt.Errorf("не понял координаты %q: жду lat,lon числами (например 55.75,37.62)", q)
	}
	if math.Abs(lat) > 90 || math.Abs(lon) > 180 {
		return Location{}, fmt.Errorf("координаты %q вне диапазона (lat ±90, lon ±180)", q)
	}
	return Location{Name: fmt.Sprintf("%.4f,%.4f", lat, lon), Lat: lat, Lon: lon}, nil
}

// geocodeWikipedia looks coordinates up via the ru.wikipedia API, passing
// the ORIGINAL query (native Cyrillic, original case). Any failure returns
// an error — the caller turns it into the "не знаю город" message, mirroring
// weather.py's silent except.
func (c *Client) geocodeWikipedia(ctx context.Context, orig string) (Location, error) {
	v := url.Values{}
	v.Set("action", "query")
	v.Set("format", "json")
	v.Set("prop", "coordinates")
	v.Set("titles", orig)
	var resp struct {
		Query struct {
			Pages map[string]struct {
				Title       string `json:"title"`
				Coordinates []struct {
					Lat float64 `json:"lat"`
					Lon float64 `json:"lon"`
				} `json:"coordinates"`
			} `json:"pages"`
		} `json:"query"`
	}
	if err := c.fetchJSON(ctx, wikipediaBaseURL+"?"+v.Encode(), c.cfg.HTTPTimeout, &resp); err != nil {
		return Location{}, err
	}
	for _, page := range resp.Query.Pages {
		if len(page.Coordinates) > 0 {
			name := page.Title
			if name == "" {
				name = orig
			}
			return Location{
				Name: name,
				Lat:  page.Coordinates[0].Lat,
				Lon:  page.Coordinates[0].Lon,
			}, nil
		}
	}
	return Location{}, fmt.Errorf("wikipedia: no coordinates for %q", orig)
}

// gazetteerList renders the sorted unique gazetteer keys, space-joined —
// the "справочник" fragment of the unknown-city error (weather.py parity).
func gazetteerList() string {
	keys := make([]string, 0, len(cities))
	for k := range cities {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, " ")
}
