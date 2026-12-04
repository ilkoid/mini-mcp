#!/usr/bin/env python3
"""Parity check: weather.py (CLI) vs mcp-weather (MCP server).

Issue #13 §5.6: both implementations hit the same endpoints with the same
parameters, so a field mismatch is a regression. Runs both against the LIVE
open-meteo/met.no APIs back-to-back (same model-run window), then compares
per-day fields with a small tolerance.

Compared fields: days[].date (exact), tmin/tmax/precip_mm/wind_max_kmh
(abs diff ≤ 0.05 — rounding only). model_updated is informational.

Usage:
  python3 scripts/weather_parity.py [--place москва] [--past N] [--days N]
                                    [--binary ~/bin/mcp-weather]
Stdlib only. Exit 0 = parity, 1 = mismatch/tool failure.

Note: the MCP server caches responses (10 min TTL for forecasts); both
tools run within seconds of each other so the same upstream snapshot is
compared. If open-meteo rolls a new model run exactly between the two
calls, re-run the script (rare flake, documented in PR).
"""

import argparse
import json
import subprocess
import sys
import time

TOLERANCE = 0.05


def run_cli(place: str, past: int, days: int) -> dict:
    cmd = [sys.executable, "weather.py", place, "--json"]
    if past:
        cmd += ["--past", str(past)]
    if days:
        cmd += ["--days", str(days)]
    out = subprocess.run(cmd, capture_output=True, text=True, check=True)
    return json.loads(out.stdout)


def mcp_call(binary: str, extra_args: list, method: str, params: dict) -> dict:
    """One JSON-RPC call over stdio. The SDK server tears down on stdin EOF
    before answering, so the pipe must stay OPEN while we read the reply —
    only then close it."""
    init = {
        "jsonrpc": "2.0", "id": 1, "method": "initialize",
        "params": {"protocolVersion": "2025-06-18",
                    "capabilities": {},
                    "clientInfo": {"name": "parity-check", "version": "0"}}}
    initialized = {"jsonrpc": "2.0", "method": "notifications/initialized"}
    call = {"jsonrpc": "2.0", "id": 2, "method": method, "params": params}

    proc = subprocess.Popen([binary] + extra_args, stdin=subprocess.PIPE,
                            stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                            text=True)
    try:
        for msg in (init, initialized, call):
            proc.stdin.write(json.dumps(msg) + "\n")
        proc.stdin.flush()

        result = None
        deadline = time.monotonic() + 45
        while time.monotonic() < deadline:
            line = _readline_with_timeout(proc.stdout, 45)
            if line is None:
                break
            line = line.strip()
            if not line:
                continue
            try:
                frame = json.loads(line)
            except json.JSONDecodeError:
                continue
            if frame.get("id") == 2:
                result = frame
                break
        if result is None:
            err = ""
            try:
                err = proc.stderr.read(400)
            except Exception:
                pass
            raise RuntimeError(f"no JSON-RPC answer from {binary}: "
                               f"stderr={err.strip()}")
        if "error" in result:
            raise RuntimeError(f"JSON-RPC error: {result['error']}")
        return result.get("result", result)
    finally:
        try:
            proc.stdin.close()
        except Exception:
            pass
        try:
            proc.terminate()
        except Exception:
            pass
        proc.wait(timeout=10)


def _readline_with_timeout(stream, timeout_s: float):
    """readline guarded by select (POSIX); falls back to plain blocking on
    platforms without select-on-pipes (Windows)."""
    try:
        import select
        ready, _, _ = select.select([stream], [], [], timeout_s)
        if not ready:
            return None
        return stream.readline()
    except (ImportError, OSError):
        return stream.readline()


def run_mcp(binary: str, source: str, place: str, past: int, days: int) -> dict:
    today = time.strftime("%Y-%m-%d")
    import datetime as dt
    t = dt.date.fromisoformat(today)
    params = {
        "name": "weather_actual",
        "arguments": {
            "place": place,
            "date_from": (t - dt.timedelta(days=past)).isoformat(),
            "date_to": (t + dt.timedelta(days=days - 1)).isoformat(),
        },
    }
    resp = mcp_call(binary, ["--source", source], "tools/call", params)
    if resp.get("isError"):
        text = resp.get("content", [{}])[0].get("text", "")
        raise RuntimeError(f"weather_actual failed: {text[:300]}")
    text = resp["content"][0]["text"]
    return json.loads(text)


def compare(cli: dict, mcp: dict) -> list:
    problems = []
    cli_days = {d["date"]: d for d in cli["days"]}
    if mcp["row_count"] != len(cli["days"]):
        problems.append(f"row_count: cli={len(cli['days'])} mcp={mcp['row_count']}")
    for row in mcp["rows"]:
        # columns: date, tmin_c, tmax_c, precip_mm, wind_max_kmh, wmo_code, symbol
        date, tmin, tmax, prec, wind, wmo, sym = row
        cd = cli_days.get(date)
        if cd is None:
            problems.append(f"{date}: extra row in mcp output")
            continue
        for name, got, want in (
            ("tmin", tmin, cd["tmin"]),
            ("tmax", tmax, cd["tmax"]),
            ("precip_mm", prec, cd["precip_mm"]),
            ("wind_max_kmh", wind, cd["wind_max_kmh"]),
        ):
            if got is None and want is None:
                continue
            if got is None or want is None:
                problems.append(f"{date}.{name}: cli={want} mcp={got} (null mismatch)")
                continue
            if abs(got - want) > TOLERANCE:
                problems.append(f"{date}.{name}: cli={want} mcp={got}")
        if wmo != cd.get("wmo"):
            problems.append(f"{date}.wmo: cli={cd.get('wmo')} mcp={wmo}")
    for date in cli_days:
        if not any(r[0] == date for r in mcp["rows"]):
            problems.append(f"{date}: missing from mcp output")
    return problems


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--place", default="москва")
    ap.add_argument("--past", type=int, default=3)
    ap.add_argument("--days", type=int, default=3)
    ap.add_argument("--binary", default="~/bin/mcp-weather")
    ap.add_argument("--source", default="auto", help="passed to the MCP server")
    args = ap.parse_args()

    binary = args.binary
    if binary.startswith("~"):
        import os
        binary = os.path.expanduser(binary)

    print(f"parity: place={args.place} past={args.past} days={args.days} "
          f"binary={binary}")
    try:
        cli = run_cli(args.place, args.past, args.days)
    except subprocess.CalledProcessError as e:
        print(f"FAIL: weather.py exited {e.returncode}: {e.stderr.strip()[:300]}")
        return 1
    print(f"  weather.py: {len(cli['days'])} days, source={cli['source']}, "
          f"updated={cli['model_updated']}")

    try:
        mcp = run_mcp(binary, args.source, args.place, args.past, args.days)
    except RuntimeError as e:
        print(f"FAIL: mcp-weather: {e}")
        return 1
    notice = mcp.get("notice", "")
    print(f"  mcp-weather: {mcp['row_count']} rows, notice={notice[:120]}")

    problems = compare(cli, mcp)
    if problems:
        print(f"FAIL: {len(problems)} field mismatches:")
        for p in problems:
            print(f"  - {p}")
        return 1
    print("parity: PASS")
    return 0


if __name__ == "__main__":
    sys.exit(main())
