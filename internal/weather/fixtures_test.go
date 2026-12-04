package weather

// Fixtures mirror weather_test.py (trimmed live payloads) so the Go port is
// pinned to the same behavior — no network, httptest servers only.

const omDailyFixture = `{
  "latitude": 55.78, "longitude": 37.57, "utc_offset_seconds": 10800,
  "daily": {
    "time": ["2026-12-03", "2026-12-04", "2026-12-05"],
    "weather_code": [77, 71, 3],
    "temperature_2m_max": [-4.0, -4.4, -6.3],
    "temperature_2m_min": [-5.8, -7.2, -8.1],
    "precipitation_sum": [1.7, 6.7, 0.0],
    "wind_speed_10m_max": [10.8, 9.4, 6.6]
  }
}`

// omDailyNullPrecipFixture pins the null→0.0 coercion (some archive rows
// spell "no precipitation" as null).
const omDailyNullPrecipFixture = `{
  "daily": {
    "time": ["2026-12-03"],
    "weather_code": [0],
    "temperature_2m_max": [-1.0],
    "temperature_2m_min": [-2.0],
    "precipitation_sum": [null],
    "wind_speed_10m_max": [null]
  }
}`

// omCurrentFixture feeds weather_current (open-meteo path). Note the local
// wall-clock "time" without offset (timezone=Europe/Moscow request).
const omCurrentFixture = `{
  "current": {
    "time": "2026-12-04T21:15",
    "temperature_2m": -5.2,
    "apparent_temperature": -9.1,
    "precipitation": 0.1,
    "weather_code": 3,
    "wind_speed_10m": 11.2
  }
}`

// metnoSeriesFixture carries THE trap: the 07:00Z element has BOTH
// next_1_hours (0.3, honest) and next_6_hours (2.0, rolling overlapping
// window — a decoy that must NOT be summed). The 13:00Z element sits 6h
// after 07:00Z → genuine 6-hour step → its next_6_hours (1.0) counts.
// Honest day total: 0.2 + 0.3 + 1.0 = 1.5 mm (naive sum would say 3.5).
const metnoSeriesFixture = `{
  "properties": {
    "meta": {"updated_at": "2026-12-04T10:00:00Z"},
    "timeseries": [
      {"time": "2026-12-04T06:00:00Z", "data": {
        "instant": {"details": {"air_temperature": -3.5}},
        "next_1_hours": {"summary": {"symbol_code": "snow_day"},
                          "details": {"precipitation_amount": 0.2}}}},
      {"time": "2026-12-04T07:00:00Z", "data": {
        "instant": {"details": {"air_temperature": -3.9, "wind_speed": 5.0}},
        "next_1_hours": {"summary": {"symbol_code": "lightsnow_day"},
                          "details": {"precipitation_amount": 0.3}},
        "next_6_hours": {"summary": {"symbol_code": "cloudy_day"},
                          "details": {"precipitation_amount": 2.0}}}},
      {"time": "2026-12-04T13:00:00Z", "data": {
        "instant": {"details": {"air_temperature": -1.2}},
        "next_6_hours": {"summary": {"symbol_code": "cloudy_day"},
                          "details": {"precipitation_amount": 1.0}}}}
    ]
  }
}`

// wikipediaFixture is a coordinates lookup answer for an out-of-gazetteer
// city (Тверь).
const wikipediaFixture = `{
  "query": {"pages": {"12345": {
    "title": "Тверь",
    "coordinates": [{"lat": 56.8587, "lon": 35.9176}]
  }}}
}`

const wikipediaNoCoordsFixture = `{
  "query": {"pages": {"12345": {"title": "Тверь"}}}
}`
