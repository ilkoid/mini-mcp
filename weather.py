#!/usr/bin/env python3
# weather — погода без ключей и квот: open-meteo (primary) + api.met.no (fallback).
# Разведка: 2026-11-12 met.no 0.4с, open-meteo TCP-блок с RU-IP; 2026-12-04
# open-meteo разблокирован (200 за 0.2с) — стал primary: готовые дневные
# агрегаты + архив ERA5 с 1940 г. (свежесть ~вчера, ERA5T может уточняться).
# Бесплатный тариф open-meteo — non-commercial (личный конвейер — ок).
#
#   weather                          # Москва: 7 дней вперёд
#   weather химки                    # город (справочник или wiki-геокодер)
#   weather 55.75,37.62              # координаты lat,lon
#   weather --days 3 spb             # прогноз N дней
#   weather --past 7 казань          # факт за последние 7 завершённых дней
#   weather --past 3 --days 3 москва # факт + прогноз одним вызовом
#   weather --date 2026-10-01..2026-10-07 сочи  # диапазон (глубокое прошлое — архив ERA5)
#   weather --json ...               # машинный вывод для конвейера
#   weather --source met.no ...      # принудительный источник (default auto)
#
# Нюанс данных met.no (важно, нашли на живых): precipitation_amount в
# next_6_hours на ЧАСОВЫХ точках — это «прогноз на 6ч вперёд» (перекрывающиеся
# окна; сумма по ним дала 60 мм/день). Честный дневной итог: next_1_hours на
# часовых шагах + next_6_hours только там, где шаг серии сам 6-часовой.
# open-meteo путь свободен от этой ловушки: сутки режет сервер (timezone=).
import argparse, json, sys, urllib.error, urllib.parse, urllib.request
from datetime import date, datetime, timedelta, timezone

try:
    from zoneinfo import ZoneInfo
    TZ = ZoneInfo("Europe/Moscow")
except Exception:
    TZ = timezone(timedelta(hours=3))

UA = "mini-mcp-weather/1.1 (+https://github.com/ilkoid/mini-mcp; personal pipeline use)"
OM_FORECAST = "https://api.open-meteo.com/v1/forecast"
OM_ARCHIVE = "https://archive-api.open-meteo.com/v1/archive"
OM_DAILY = "weather_code,temperature_2m_max,temperature_2m_min,precipitation_sum,wind_speed_10m_max"
OM_PAST_MAX, OM_FUT_MAX = 92, 16  # лимиты forecast API (дней)
CITIES = {  # офлайн-справочник частых городов: (lat, lon)
    "moscow": (55.7558, 37.6173), "москва": (55.7558, 37.6173),
    "khimki": (55.8892, 37.4406), "химки": (55.8892, 37.4406),
    "spb": (59.9386, 30.3141), "питер": (59.9386, 30.3141), "спб": (59.9386, 30.3141),
    "санкт-петербург": (59.9386, 30.3141),
    "sochi": (43.5855, 39.7231), "сочи": (43.5855, 39.7231),
    "kazan": (55.7963, 49.1088), "казань": (55.7963, 49.1088),
    "ekb": (56.8389, 60.6057), "екатеринбург": (56.8389, 60.6057),
    "novosibirsk": (55.0084, 82.9357), "новосибирск": (55.0084, 82.9357),
    "nnov": (56.3269, 44.0059), "нижний новгород": (56.3269, 44.0059),
    "krasnodar": (45.0355, 38.9753), "краснодар": (45.0355, 38.9753),
    "samara": (53.1959, 50.1002), "самара": (53.1959, 50.1002),
    "rostov": (47.2357, 39.7015), "ростов-на-дону": (47.2357, 39.7015),
    "voronezh": (51.6606, 39.2006), "воронеж": (51.6606, 39.2006),
    "volgograd": (48.7080, 44.5133), "волгоград": (48.7080, 44.5133),
    "krasnoyarsk": (56.0153, 92.8932), "красноярск": (56.0153, 92.8932),
    "tyumen": (57.1522, 65.5272), "тюмень": (57.1522, 65.5272),
    "omsk": (54.9885, 73.3242), "омск": (54.9885, 73.3242),
}
SYMS = {  # символы met.no → русский текст
    "clearsky": "ясно", "fair": "ясно", "partlycloudy": "перем. облачн.",
    "cloudy": "облачно", "fog": "туман", "rain": "дождь", "lightrain": "неб. дождь",
    "heavyrain": "ливень", "rainshowers": "ливни", "lightrainshowers": "неб. ливни",
    "sleet": "снег с дождём", "lightsleet": "неб. снег с дождём",
    "snow": "снег", "lightsnow": "неб. снег", "heavysnow": "снегопад",
    "snowshowers": "снегопад", "lightsnowshowers": "неб. снегопад",
    "thunderstorm": "гроза",
}
WMO = {  # WMO 4677 (weather_code open-meteo) → (токен для symbols, русский текст)
    0: ("clearsky", "ясно"), 1: ("fair", "преим. ясно"), 2: ("partlycloudy", "перем. облачн."),
    3: ("cloudy", "облачно"), 45: ("fog", "туман"), 48: ("fog", "изморозь"),
    51: ("lightrain", "слабая морось"), 53: ("lightrain", "морось"), 55: ("lightrain", "сил. морось"),
    56: ("lightsleet", "ледяная морось"), 57: ("sleet", "сил. ледяная морось"),
    61: ("lightrain", "неб. дождь"), 63: ("rain", "дождь"), 65: ("heavyrain", "ливень"),
    66: ("lightsleet", "ледяной дождь"), 67: ("sleet", "сил. ледяной дождь"),
    71: ("lightsnow", "неб. снег"), 73: ("snow", "снег"), 75: ("heavysnow", "снегопад"),
    77: ("snow", "снежные зёрна"),
    80: ("lightrainshowers", "неб. ливни"), 81: ("rainshowers", "ливни"),
    82: ("rainshowers", "сил. ливни"), 85: ("lightsnowshowers", "неб. снегопад"),
    86: ("snowshowers", "снегопад"),
    95: ("thunderstorm", "гроза"), 96: ("thunderstorm", "гроза с градом"),
    99: ("thunderstorm", "гроза с сил. градом"),
}


def http_json(url):
    req = urllib.request.Request(url, headers={"User-Agent": UA})
    try:
        with urllib.request.urlopen(req, timeout=20) as r:
            return json.load(r)
    except urllib.error.HTTPError as e:  # тело open-meteo несёт reason
        try:
            reason = json.load(e).get("reason", "")
        except Exception:
            reason = e.reason
        raise RuntimeError(f"HTTP {e.code} от {urllib.parse.urlsplit(url).netloc}: {reason}") from None
    except urllib.error.URLError as e:  # таймауты, DNS, обрывы маршрута (RKN-прецедент)
        raise RuntimeError(f"сеть: {e.reason} ({urllib.parse.urlsplit(url).netloc})") from None


def resolve(query):
    q = query.strip().lower()
    if "," in q:  # lat,lon
        lat, lon = (float(x) for x in q.split(",")[:2])
        return lat, lon, f"{lat:.4f},{lon:.4f}"
    if q in CITIES:
        lat, lon = CITIES[q]
        return lat, lon, q
    # геокодинг без ключей: координаты из статьи ru.wikipedia (met.no свой
    # location/2.0/name API retired; open-meteo-геокодер с RU-IP недоступен)
    url = ("https://ru.wikipedia.org/w/api.php?" + urllib.parse.urlencode(
        {"action": "query", "format": "json", "prop": "coordinates", "titles": query}))
    try:
        pages = http_json(url).get("query", {}).get("pages", {})
        for page in pages.values():
            coords = page.get("coordinates") or []
            if coords:
                lat, lon = coords[0]["lat"], coords[0]["lon"]
                return lat, lon, page.get("title", query)
    except Exception:
        pass
    sys.exit(f"не знаю город {query!r} (справочник: {' '.join(sorted(set(CITIES)))}), передай координаты lat,lon")


def parse_dates(spec):
    """'YYYY-MM-DD' | 'A..B' → (date_from, date_to), обе границы включительно."""
    try:
        parts = [datetime.strptime(p, "%Y-%m-%d").date() for p in spec.split("..")]
        if len(parts) == 1:
            parts.append(parts[0])
        if len(parts) != 2 or parts[0] > parts[1]:
            raise ValueError
        return parts[0], parts[1]
    except ValueError:
        sys.exit(f"--date: жду YYYY-MM-DD или YYYY-MM-DD..YYYY-MM-DD, получено {spec!r}")


def choose_endpoint(d_from, d_to, today):
    """Диапазон → ('forecast', past_days, forecast_days) | ('archive',) | None.

    forecast API покрывает [сегодня-92 … сегодня+16] одним запросом (факт
    недавнего прошлого + прогноз); глубже — архив ERA5 (только прошлое).
    None = диапазон смешивает глубокое прошлое с будущим — просим разбить.
    """
    if d_to > today + timedelta(days=OM_FUT_MAX):
        sys.exit(f"прогноз максимум на {OM_FUT_MAX} дней вперёд, а запрошено до {d_to}")
    if d_from >= today - timedelta(days=OM_PAST_MAX):
        past = max(0, (today - d_from).days)
        # forecast_days=N = сегодня + N-1 вперёд; min 1 (сегодня), лишнее отфильтруем
        fut = max(1, (d_to - today).days + 1)
        return "forecast", past, fut
    if d_to < today:
        return "archive",
    return None


def om_parse(data, d_from, d_to):
    """Ответ open-meteo (daily-массивы) → [(date, день)], обрезанный по диапазону."""
    daily = data["daily"]
    cols = dict(zip(daily["time"], zip(daily.get("weather_code") or [], daily.get("temperature_2m_min") or [],
                                       daily.get("temperature_2m_max") or [], daily.get("precipitation_sum") or [],
                                       daily.get("wind_speed_10m_max") or [])))
    out = []
    for ds in sorted(cols):
        d = date.fromisoformat(ds)
        if d_from <= d <= d_to:
            wmo, tmin, tmax, prec, wind = cols[ds]
            out.append((d, {"tmin": tmin, "tmax": tmax, "prec": prec or 0.0,
                            "wmo": wmo, "wind": wind, "sym": {WMO[wmo][0]} if wmo in WMO else set()}))
    return out


def om_fetch(lat, lon, d_from, d_to, today):
    """open-meteo: (source_label, model_updated, days). Выбор endpoint см. choose_endpoint."""
    kind = choose_endpoint(d_from, d_to, today)
    if kind is None:
        sys.exit(f"диапазон {d_from}..{d_to} смешивает глубокое прошлое (> {OM_PAST_MAX} дн.) с будущим — "
                 "разбей на два вызова: --date A..B (архив) и --days N (прогноз)")
    base = {"latitude": lat, "longitude": lon, "daily": OM_DAILY, "timezone": "Europe/Moscow"}
    if kind[0] == "forecast":
        _, past, fut = kind
        base.update(past_days=past, forecast_days=fut)
        url = OM_FORECAST
        # метка — про смысл данных, не про endpoint: forecast API отдаёт и факт
        label = ("open-meteo прогноз" if d_from >= today
                 else "open-meteo факт" if d_to < today
                 else "open-meteo факт+прогноз")
    else:
        base.update(start_date=d_from.isoformat(), end_date=d_to.isoformat())
        url, label = OM_ARCHIVE, "open-meteo архив ERA5"
    # свежего model_updated у open-meteo нет — метим временем снимка
    updated = datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    return label, updated, om_parse(http_json(f"{url}?{urllib.parse.urlencode(base)}"), d_from, d_to)


def metno_aggregate(series):
    """Часовая серия met.no → {date: день}; окна без пересечений (шапка файла)."""
    out, prev = {}, None
    for e in series:
        t = datetime.fromisoformat(e["time"]).astimezone(TZ)
        day = out.setdefault(t.date(), {"tmin": None, "tmax": None, "prec": 0.0, "sym": set()})
        temp = e["data"]["instant"]["details"].get("air_temperature")
        if temp is not None:
            day["tmin"] = temp if day["tmin"] is None else min(day["tmin"], temp)
            day["tmax"] = temp if day["tmax"] is None else max(day["tmax"], temp)
        step6 = prev is not None and (t - prev) >= timedelta(hours=5, minutes=30)
        n = e["data"].get("next_6_hours" if step6 else "next_1_hours")
        if n:
            day["prec"] += n["details"].get("precipitation_amount") or 0
            sc = (n.get("summary") or {}).get("symbol_code")
            if sc:
                day["sym"].add(sc.split("_")[0])
        prev = t
    return out


def metno_fetch(lat, lon):
    url = (f"https://api.met.no/weatherapi/locationforecast/2.0/compact"
           f"?lat={lat}&lon={lon}")
    d = http_json(url)
    agg = metno_aggregate(d["properties"]["timeseries"])
    return "met.no прогноз", d["properties"]["meta"]["updated_at"], sorted(agg.items())


def render_json(name, lat, lon, source, updated, days):
    payload = {
        "place": name, "lat": lat, "lon": lon, "source": source, "model_updated": updated,
        "days": [{"date": d.isoformat(),
                  "tmin": None if v["tmin"] is None else round(v["tmin"], 1),
                  "tmax": None if v["tmax"] is None else round(v["tmax"], 1),
                  "precip_mm": round(v["prec"], 1), "symbols": sorted(v["sym"]),
                  "wmo": v.get("wmo"), "wind_max_kmh": None if v.get("wind") is None else round(v["wind"], 1)}
                 for d, v in days],
    }
    print(json.dumps(payload, ensure_ascii=False))


def render_human(name, source, updated, days):
    kind = "модель" if "прогноз" in source else "снимок"  # для факта нет «обновлений модели»
    print(f"{name} · {source} ({kind} {updated.replace('Z', '')[:16]}Z)")
    for d, v in days:
        rng = "  —  " if v["tmin"] is None or v["tmax"] is None else f"{v['tmin']:+.0f}…{v['tmax']:+.0f}°C"
        syms = ", ".join(sorted({SYMS.get(s) or (WMO.get(v.get("wmo"), (None, s))[1]) for s in v["sym"]} or {"—"}))
        wind = "" if v.get("wind") is None else f"   ветер {v['wind']:3.0f} км/ч"
        print(f"{d.strftime('%d.%m %a')}  {rng}   осадки {v['prec']:4.1f} мм{wind}   {syms}")


def main():
    p = argparse.ArgumentParser(description="погода: open-meteo (факт+прогноз, архив с 1940), fallback met.no; без ключей")
    p.add_argument("place", nargs="?", default="москва", help="город или lat,lon")
    p.add_argument("-d", "--days", type=int, default=None, help="прогноз N дней (default 7, если нет --past/--date)")
    p.add_argument("--past", type=int, default=0, help="факт за последние N завершённых дней")
    p.add_argument("--date", dest="date_spec", help="дата YYYY-MM-DD или диапазон A..B (прошлое — архив ERA5)")
    p.add_argument("--source", choices=["auto", "open-meteo", "met.no"], default="auto",
                   help="принудительный источник (default auto: open-meteo → met.no)")
    p.add_argument("--json", action="store_true", help="машинный вывод для конвейера")
    a = p.parse_args()
    if a.date_spec and (a.days is not None or a.past):
        sys.exit("--date не комбинируется с --days/--past: диапазон задаётся целиком в --date")
    today = datetime.now(TZ).date()  # «сегодня» — по МСК, не по TZ машины
    if a.date_spec:
        d_from, d_to = parse_dates(a.date_spec)
    else:
        days = a.days if a.days is not None else (0 if a.past else 7)
        d_from = today - timedelta(days=a.past)
        d_to = today - timedelta(days=1) if days <= 0 else today + timedelta(days=days - 1)
    if d_to < d_from:
        sys.exit("пустой диапазон дат")
    lat, lon, name = resolve(a.place)

    source = updated = days_out = None
    if a.source == "met.no":
        if d_from < today:
            sys.exit("met.no отдаёт только прогноз (≈9 дней); прошлое бери у open-meteo (--source auto)")
        try:
            source, updated, days_out = metno_fetch(lat, lon)
        except RuntimeError as e:  # сеть/HTTP: таймаут, TLS, 4xx-5xx
            sys.exit(f"met.no недоступен ({e})")
    else:
        try:
            source, updated, days_out = om_fetch(lat, lon, d_from, d_to, today)
        except RuntimeError as e:  # сеть/HTTP: 4xx-5xx, таймауты, блокировки
            if a.source == "open-meteo" or d_from < today:
                sys.exit(f"open-meteo недоступен ({e}); "
                         + ("" if d_from < today else "повтори с --source met.no (только прогноз)"))
            print(f"open-meteo недоступен ({e}), fallback met.no", file=sys.stderr)
            try:
                source, updated, days_out = metno_fetch(lat, lon)
            except RuntimeError as e2:  # оба источника лежат — сообщаем оба
                sys.exit(f"open-meteo недоступен ({e}); fallback met.no тоже недоступен ({e2})")
    days_out = [(d, v) for d, v in days_out if d_from <= d <= d_to]  # met.no: срезать хвост серии

    if a.json:
        render_json(name, lat, lon, source, updated, days_out)
    else:
        render_human(name, source, updated, days_out)


if __name__ == "__main__":
    main()
