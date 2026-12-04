#!/usr/bin/env python3
"""weather_test — юнит-тесты weather.py на фикстурах (сеть не трогаем).

Прогон: python3 -m unittest weather_test -v
"""
import unittest
from datetime import date, datetime, timedelta
from unittest import mock

import weather

TODAY = date(2026, 12, 4)

OM_FIXTURE = {  # обрезок живого ответа forecast API (Москва, 2026-12-03..05)
    "latitude": 55.78, "longitude": 37.57, "utc_offset_seconds": 10800,
    "daily": {
        "time": ["2026-12-03", "2026-12-04", "2026-12-05"],
        "weather_code": [77, 71, 3],
        "temperature_2m_max": [-4.0, -4.4, -6.3],
        "temperature_2m_min": [-5.8, -7.2, -8.1],
        "precipitation_sum": [1.7, 6.7, 0.0],
        "wind_speed_10m_max": [10.8, 9.4, 6.6],
    },
}

METNO_SERIES = [  # ловушка next_6_hours на часовой точке (шапка weather.py)
    {"time": "2026-12-04T06:00:00Z", "data": {"instant": {"details": {"air_temperature": -3.5}},
     "next_1_hours": {"summary": {"symbol_code": "snow_day"},
                       "details": {"precipitation_amount": 0.2}}}},
    # часовой шаг + next_6_hours=2.0 — перекрывающееся окно, НЕ считать
    {"time": "2026-12-04T07:00:00Z", "data": {"instant": {"details": {"air_temperature": -3.9}},
     "next_1_hours": {"summary": {"symbol_code": "lightsnow_day"},
                       "details": {"precipitation_amount": 0.3}},
     "next_6_hours": {"details": {"precipitation_amount": 2.0}}}},
    # шаг серии 6ч — вот тут next_6_hours честный
    {"time": "2026-12-04T13:00:00Z", "data": {"instant": {"details": {"air_temperature": -1.2}},
     "next_6_hours": {"summary": {"symbol_code": "cloudy_day"},
                      "details": {"precipitation_amount": 1.0}}}},
]


class TestParseDates(unittest.TestCase):
    def test_single(self):
        self.assertEqual(weather.parse_dates("2026-10-01"), (date(2026, 10, 1), date(2026, 10, 1)))

    def test_range(self):
        self.assertEqual(weather.parse_dates("2026-10-01..2026-10-07"),
                         (date(2026, 10, 1), date(2026, 10, 7)))

    def test_bad_format_exits(self):
        with self.assertRaises(SystemExit):
            weather.parse_dates("01.10.2026")

    def test_reversed_exits(self):
        with self.assertRaises(SystemExit):
            weather.parse_dates("2026-10-07..2026-10-01")


class TestChooseEndpoint(unittest.TestCase):
    def test_future_forecast(self):
        self.assertEqual(weather.choose_endpoint(TODAY, TODAY + timedelta(days=7), TODAY),
                         ("forecast", 0, 8))

    def test_recent_past_forecast(self):
        self.assertEqual(weather.choose_endpoint(TODAY - timedelta(days=7), TODAY - timedelta(days=1), TODAY),
                         ("forecast", 7, 1))

    def test_past_at_92d_boundary_forecast(self):
        self.assertEqual(weather.choose_endpoint(TODAY - timedelta(days=92), TODAY - timedelta(days=80), TODAY),
                         ("forecast", 92, 1))

    def test_deep_past_archive(self):
        self.assertEqual(weather.choose_endpoint(date(2026, 8, 1), date(2026, 8, 31), TODAY),
                         ("archive",))

    def test_mixed_deep_past_and_future_rejected(self):
        self.assertIsNone(weather.choose_endpoint(date(2026, 8, 1), TODAY, TODAY))

    def test_too_far_future_exits(self):
        with self.assertRaises(SystemExit):
            weather.choose_endpoint(TODAY, TODAY + timedelta(days=17), TODAY)


class TestOmParse(unittest.TestCase):
    def test_values_and_range_filter(self):
        days = weather.om_parse(OM_FIXTURE, date(2026, 12, 3), date(2026, 12, 4))
        self.assertEqual([d.isoformat() for d, _ in days], ["2026-12-03", "2026-12-04"])
        d3 = days[0][1]
        self.assertEqual((d3["tmin"], d3["tmax"], d3["prec"], d3["wmo"], d3["wind"]),
                         (-5.8, -4.0, 1.7, 77, 10.8))
        self.assertEqual(d3["sym"], {"snow"})  # WMO 77 → токен snow

    def test_empty_when_out_of_range(self):
        self.assertEqual(weather.om_parse(OM_FIXTURE, date(2026, 11, 1), date(2026, 11, 2)), [])


class TestOmFetch(unittest.TestCase):
    def test_forecast_url_params(self):
        seen = {}

        def fake_http_json(url):
            seen["url"] = url
            return OM_FIXTURE

        with mock.patch.object(weather, "http_json", fake_http_json):
            label, _, days = weather.om_fetch(55.75, 37.62, TODAY - timedelta(days=2),
                                              TODAY + timedelta(days=2), TODAY)
        self.assertEqual(label, "open-meteo факт+прогноз")
        self.assertIn("past_days=2", seen["url"])
        self.assertIn("forecast_days=3", seen["url"])
        self.assertIn("timezone=Europe%2FMoscow", seen["url"])
        self.assertEqual(len(days), 3)  # 03..05 дек из фикстуры, диапазон 02..06

    def test_archive_url_params(self):
        seen = {}

        def fake_http_json(url):
            seen["url"] = url
            return OM_FIXTURE

        with mock.patch.object(weather, "http_json", fake_http_json):
            label, _, _ = weather.om_fetch(55.75, 37.62, date(2026, 8, 1), date(2026, 8, 31), TODAY)
        self.assertEqual(label, "open-meteo архив ERA5")
        self.assertIn("start_date=2026-08-01", seen["url"])
        self.assertIn("end_date=2026-08-31", seen["url"])
        self.assertIn("archive-api", seen["url"])


class TestMetnoAggregate(unittest.TestCase):
    def test_precip_no_double_count(self):
        agg = weather.metno_aggregate(METNO_SERIES)
        day = agg[datetime.fromisoformat("2026-12-04T06:00:00+00:00").astimezone(weather.TZ).date()]
        # 0.2 + 0.3 (часовые) + 1.0 (честный 6ч-шаг); 2.0 перекрывающегося окна НЕ входит
        self.assertAlmostEqual(day["prec"], 1.5)
        self.assertEqual((day["tmin"], day["tmax"]), (-3.9, -1.2))
        self.assertEqual(day["sym"], {"snow", "lightsnow", "cloudy"})


class TestWMO(unittest.TestCase):
    def test_known_codes(self):
        self.assertEqual(weather.WMO[0][1], "ясно")
        self.assertEqual(weather.WMO[71][0], "lightsnow")
        self.assertEqual(weather.WMO[95][1], "гроза")

    def test_tokens_are_syms_keys(self):
        # человеческий вывод гоняет токены через SYMS; неизвестные выведутся как есть
        for tok, _ in weather.WMO.values():
            if tok not in weather.SYMS:
                self.fail(f"токен {tok!r} из WMO отсутствует в SYMS")


class TestResolve(unittest.TestCase):
    def test_gazetteer_hit_without_network(self):
        lat, lon, name = weather.resolve("спб")
        self.assertEqual((lat, lon), (59.9386, 30.3141))
        self.assertEqual(name, "спб")

    def test_coordinates_direct(self):
        lat, lon, name = weather.resolve("55.75,37.62")
        self.assertAlmostEqual(lat, 55.75)
        self.assertAlmostEqual(lon, 37.62)


class TestErrorPaths(unittest.TestCase):
    """Источник недоступен → внятное сообщение в stderr/exit, а НЕ traceback."""

    def _run_main(self, argv):
        with mock.patch.object(weather.sys, "argv", ["weather"] + argv), \
             mock.patch.object(weather, "resolve", lambda q: (55.75, 37.62, "москва")), \
             mock.patch.object(weather, "http_json", side_effect=RuntimeError("сеть: оборвалось")):
            with self.assertRaises(SystemExit) as ctx:
                weather.main()
        return str(ctx.exception.code)

    def test_source_metno_failure_is_clean(self):
        msg = self._run_main(["--source", "met.no", "--days", "3", "москва"])
        self.assertIn("met.no недоступен", msg)
        self.assertNotIn("Traceback", msg)

    def test_auto_fallback_failure_is_clean(self):
        msg = self._run_main(["--days", "3", "москва"])
        self.assertIn("open-meteo недоступен", msg)
        self.assertIn("met.no тоже недоступен", msg)

    def test_auto_fallback_never_claims_facts(self):
        # факт/архив при упавшем open-meteo — честный отказ, а не тихий met.no
        msg = self._run_main(["--past", "3", "--days", "3", "москва"])
        self.assertIn("open-meteo недоступен", msg)
        self.assertNotIn("fallback met.no", msg)


if __name__ == "__main__":
    unittest.main()
