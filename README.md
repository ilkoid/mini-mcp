# mcp-pg-readonly / mcp-mssql-readonly

Two tiny **read-only MCP servers** for the ZCode agent sharing one
anonymization engine and result envelope.

**mcp-pg-readonly** (PostgreSQL) — three non-destructive tools over stdio
JSON-RPC:

| Tool | What it does |
|---|---|
| `pg_readonly_query` | Run a single SQL statement (`$1,$2` params) under the `mcp_ro` role, in a READ ONLY txn, with row/byte caps. |
| `pg_list_tables` | List tables in a schema (defaults to `public`). |
| `pg_describe_table` | Columns + PK/unique constraints + indexes for one table. |

**mcp-mssql-readonly** (SQL Server / DWH) — four tools:

| Tool | What it does |
|---|---|
| `mssql_readonly_query` | Run a single T-SQL statement (`@p1,@p2` params) under the `ai_reader` role, with the same caps and anonymization. |
| `mssql_list_dbs` | List databases on the instance (`sys.databases`). |
| `mssql_list_tables` | List tables/views (`sys.objects`, all schemas or one). |
| `mssql_describe_table` | Columns + PK/unique constraints + indexes (key columns) for one table (`sys.columns`/`sys.key_constraints`/`sys.indexes`). |

Read-only is enforced **at the database** by a dedicated role (`mcp_ro` /
`ai_reader` — see `role-bootstrap.sql`, `role-bootstrap-mssql.sql`). The
servers add belt-and-suspenders: a `READ ONLY` transaction (PG) or grants
catalog selftest (MSSQL — SQL Server has no RO txn mode), a statement
timeout (2min defaults; the prod entry runs 10min), and 4000-row / 48KB output caps. SQL parsing is **not** the security
boundary — it's only a DX precheck.

## Anonymization (keyword masking)

Every string that leaves the process is passed through a YAML rules file
(`--anon-config`, **required**, fail-closed):

```yaml
rules:
  - read_substring: "ООО Ромашка"  # real value in the DB (SECRET); matched case-insensitively
    write_substring: "Клиент-7"    # alias inserted verbatim, non-empty; what the agent sees
```

- **Outbound masking** — cell values (text, json/jsonb insides, numeric cells
  for digit-only keywords like INN), column names, notices, and **error texts**
  (DB errors happily echo values) all have keywords replaced with aliases.
- **Inbound reverse mapping** — the agent only knows aliases, so its
  `WHERE client = 'Клиент-7'` is translated back to the real value *inside the
  MCP process* before execution. The session never observes a real keyword in
  either direction; filtering by alias works transparently.
- Matching is case-insensitive substring, longest keyword first; per-rule
  `case_sensitive: true` / `exact: true` overrides. Validation fails closed on
  ambiguous/chained rules (see `anonymize.example.yaml`).
- **The rules file is a secret** — it contains the keywords being hidden. Same
  handling as `env.cmd`: out of git (`anonymize.yaml` is gitignored), locked
  ACL, never logged. The binary only ever reports rule *counts*.
- An instance that must not mask anything uses a file with `rules: []` — a
  deliberate, visible choice.

Layout: the engine lives in `internal/anon` (shared — the upcoming
`mcp-mssql-readonly` binary will use the same package), the PG wiring in
`internal/pg`.

## Paths

| Artifact | Path |
|---|---|
| Sources | `~/dev/mini-mcp/` (`cmd/mcp-pg-readonly/`, `internal/pg/`, `internal/anon/`) |
| Binary | `~/bin/mcp-pg-readonly` (stable path — used as the MCP `command`) |
| Wrapper | `~/bin/mcp-pg-readonly-run` (sources secrets → execs the binary) |
| Secrets | `~/.config/mcp-pg-readonly/env` (chmod 600) |
| Anonymization rules | `~/.config/mcp-pg-readonly/anonymize.yaml` (chmod 600 — SECRET) |
| Go module | `mini-mcp` |

> The folder is `mini-mcp`; the binary name follows the design
> doc's canon (`mcp-pg-readonly`) so the user-scope MCP `command` path is
> stable across repo renames.

## Build & install

```bash
cd ~/dev/mini-mcp
go build -o ~/bin/mcp-pg-readonly ./cmd/mcp-pg-readonly
chmod +x mcp-pg-readonly-run.sh
cp mcp-pg-readonly-run.sh ~/bin/mcp-pg-readonly-run

# secrets (fill PG_RO_PWD — and PG_ADMIN_PWD for the one-time bootstrap)
mkdir -p ~/.config/mcp-pg-readonly
chmod 700 ~/.config/mcp-pg-readonly
cat > ~/.config/mcp-pg-readonly/env <<'EOF'
export PG_RO_PWD='...'
export PG_ADMIN_PWD='...'   # only needed for role-bootstrap.sql, not at runtime
EOF
chmod 600 ~/.config/mcp-pg-readonly/env

# anonymization rules (SECRET — fill with real keywords, template inside)
cp anonymize.example.yaml ~/.config/mcp-pg-readonly/anonymize.yaml
chmod 600 ~/.config/mcp-pg-readonly/anonymize.yaml
```

`PG_RO_PWD` is **distinct** from `PG_PWD` (the admin/app password poncho-ai
downloaders use). Don't reuse them.

## One-time role bootstrap (Phase A)

```bash
set -a; source ~/.config/mcp-pg-readonly/env; set +a   # PG_RO_PWD, PG_ADMIN_PWD
PGPASSWORD="$PG_ADMIN_PWD" psql -h localhost -p 5432 -U postgres \
  -d wb_data_test -v pwd="$PG_RO_PWD" -f role-bootstrap.sql
# prod — only after smoke on test:
# PGPASSWORD="$PG_ADMIN_PWD" psql ... -d wb_data_prod -v pwd="$PG_RO_PWD" -f role-bootstrap.sql
```

**Before running**, find the real table owner so future tables are readable:
```sql
SELECT DISTINCT tableowner FROM pg_tables WHERE schemaname='public';
```
Then edit `role-bootstrap.sql` §4 — replace `postgres` in
`ALTER DEFAULT PRIVILEGES FOR ROLE postgres ...` with the real owner (repeat
the block if owners are mixed).

Phase B (`analytical` / `recommendation` schemas) lives in
`role-bootstrap-layers.sql` — run it only after those schemas exist.

## Selftest

```bash
~/bin/mcp-pg-readonly --selftest --database wb_data_test
```
Connects as `mcp_ro`, runs `SELECT 1` and the numeric probe, verifies the
**client-side** precheck rejects a write statement (no write is ever sent to
the server — the working databases are never written to, not even by
"expected to fail" probes), checks the role holds no non-SELECT table grants
via the read-only catalog, confirms the READ ONLY transaction mode, and
reports the loaded anonymizer rule count. Prints to stderr; exits non-zero on
failure. Never runs against prod implicitly — you choose the database via
`--database`.

## Timeouts

A long query faces **three independent limits**; the tightest one wins:

| Layer | Default | Set via |
|---|---|---|
| PG `statement_timeout` (DB cancels the query) | **2min** default; ARM prod entry: **10min** | `--statement-timeout` flag |
| Whole-call ctx deadline in the binary | **3min** | `--query-timeout` flag (must exceed statement-timeout) |
| ZCode client `timeoutMs` (client gives up on the tool call) | 30s (!) | `"timeoutMs"` in the server's config.json entry |

Defaults live in `ro.go`; flags override them per server entry via `args`.
`--query-timeout` must be **greater** than `--statement-timeout` so the
DB-side cancel (clean 57014 error with a hint) fires before the ctx cut —
the binary refuses to start otherwise. The DB-side value is sent as plain
milliseconds (`set_config('statement_timeout', …)`): PG does not parse Go's
`2m0s` duration format.

```jsonc
// raise per server in ~/.zcode/cli/config.json if a shared instance is slower
// (this is the LIVE prod posture since 2026-09-04; keep statement < query < timeoutMs)
"args": ["--database", "wb_data_prod",
         "--statement-timeout", "10m", "--query-timeout", "12m"],
"timeoutMs": 800000
```

Always set `"timeoutMs"` above `--query-timeout`, or the client aborts a call
the server is still legitimately running. **Don't** remove the timeouts
entirely — they cap the damage a runaway query does to the shared instance,
and while one runs, that session's next tool call waits (pool `MaxConns=1`).
For genuinely heavy reports, use `psql` under `mcp_ro` directly — MCP is built
for the agent's iterative, bounded-result exploration, not batch analytics.

Output caps (4000 rows / 48KB, then ZCode's own result budget) are **not**
timeouts — a slow-but-successful query can still come back truncated. By design.

### Heavy read-only analytics — psql bypass

When a SELECT is too big for the MCP caps (huge GROUP BY, multi-minute scan),
run it directly through `psql` with the **same read-only role** — the `mcp_ro`
grants still apply, so nothing can be written. This path is also mentioned in
the `pg_readonly_query` tool description so the agent can find it on its own.

```bash
# macOS / Linux — heavy SELECT bypassing MCP caps (still SELECT-only via mcp_ro)
set -a; source ~/.config/mcp-pg-readonly/env; set +a
PGPASSWORD="$PG_RO_PWD" PGOPTIONS='-c statement_timeout=10min' \
  psql -h localhost -p 5432 -U mcp_ro -d wb_data_prod \
  -c "SELECT date_trunc('day', dt) AS day, count(*), sum(price) FROM sales GROUP BY 1"
```

- `PGOPTIONS` sets the session's own `statement_timeout` — the MCP timeouts
  don't apply here, so pick one explicitly instead of running unbounded.
- Use **`$PG_RO_PWD` / role `mcp_ro` only**. `PG_ADMIN_PWD` lives in the same
  env file but is for bootstrap/maintenance, never for agent-driven queries.
- On the Windows VPS the same works if `psql` is installed there — source the
  vars from `%USERPROFILE%\.config\mcp-pg-readonly\env.cmd` first.

## Register in ZCode (user scope)

Create/edit **`~/.zcode/cli/config.json`** (NOT `~/.zcode/v2/config.json` —
that's the provider config). Add two server entries for prod/test isolation:

```jsonc
{
  "mcp": {
    "servers": {
      "pg-readonly": {
        "type": "stdio",
        "command": "/Users/ilkoid/bin/mcp-pg-readonly-run",
        "args": ["--database", "wb_data_prod", "--statement-timeout", "10m", "--query-timeout", "12m"],
        "timeoutMs": 800000
        // no env: defaults are localhost:5432 — set PGHOST/PGPORT for a remote PG
      },
      "pg-readonly-test": {
        "type": "stdio",
        "command": "/Users/ilkoid/bin/mcp-pg-readonly-run",
        "args": ["--database", "wb_data_test", "--statement-timeout", "4m", "--query-timeout", "6m"],
        "timeoutMs": 400000
      }
    }
  }
}
```

Rules (from `diagnosing-mcp`):
- `command` is an **absolute path string** (not an array — that triggers
  `command.trim is not a function`).
- Use `env`, not the legacy `environment`.
- `timeoutMs` must be set above the server's `--query-timeout` (client default
  is only 30s — see Timeouts above).
- Prod and test are **different server names** so a selftest can't hit prod.

Restart ZCode → **Settings → MCP** should show both servers green with
`toolCount ≥ 3`.

The password is **not** in this JSON — the wrapper sources it from
`~/.config/mcp-pg-readonly/env`.

## Multiple databases / VPS

This server runs **one MCP process per database** — there is no in-process
multi-DB mode, and a `connections.yaml` would just shadow what flags + env
already express. To connect a second VPS or database, register **another
server entry** in `~/.zcode/cli/config.json` with its own host/port/args. The
agent then sees each DB under its own tool namespace
(`mcp__pg-prod__…`, `mcp__pg-vps2__…`) and picks the right one per task.

The setup assumes a **shared `mcp_ro` role with the same password across all
hosts** (the default). That keeps one secrets file (`env`) working for every
server — each entry differs only by `PGHOST` / `PGPORT` / `PGSSLMODE` /
`--database`.

```jsonc
// ~/.zcode/cli/config.json
{
  "mcp": {
    "servers": {
      "pg-prod": {
        "type": "stdio",
        "command": "/Users/ilkoid/bin/mcp-pg-readonly-run",
        "args": ["--database", "wb_data_prod", "--statement-timeout", "10m", "--query-timeout", "12m"],
        "timeoutMs": 800000,
        // remote PG needs env; a local PG (localhost:5432) needs none
        "env": { "PGHOST": "10.120.24.155", "PGPORT": "5432" }
      },
      "pg-vps2": {
        "type": "stdio",
        "command": "/Users/ilkoid/bin/mcp-pg-readonly-run",
        "args": ["--database", "main", "--statement-timeout", "4m", "--query-timeout", "6m"],
        "timeoutMs": 400000,
        "env": {
          "PGHOST": "vps2.example.com", "PGPORT": "5432",
          "PGSSLMODE": "require"
        }
      }
    }
  }
}
```

### Per-host checklist

- **Bootstrap the `mcp_ro` role on every host** with `role-bootstrap.sql`.
  That role is the security boundary — its absence means no read-only
  guarantee, just SQL parsing. (Or point the entry at an existing, verified
  RO role — see the next subsection.)
- **Use `PGSSLMODE=require` (or `verify-full`) over the open internet.**
  `disable` is only fine on a LAN/trusted tunnel.
- **Distinct server names per DB** so a selftest can never hit the wrong host.
- **Keep the password out of `config.json`** — it stays in the shared
  `~/.config/mcp-pg-readonly/env`.

### Existing read-only role instead of `mcp_ro`

A host may already have its own RO role — e.g. the poncho-ai prod instance
(`10.120.24.155:5432`, db `wb_data_prod`) runs `arm_ai_ro` with the password
in `PG_USER_PWD`. No bootstrap needed; point the entry at that role:

```jsonc
"pg-readonly-arm": {
  "type": "stdio",
  "command": "/Users/ilkoid/bin/mcp-pg-readonly-run",   // .cmd on Windows
  "args": ["--database", "wb_data_prod",
           "--user", "arm_ai_ro", "--password-env", "PG_USER_PWD",
           "--statement-timeout", "10m", "--query-timeout", "12m"],
  "timeoutMs": 800000,
  "env": { "PGHOST": "10.120.24.155", "PGPORT": "5432" }
}
```

The wrapper's secrets file gains a matching line (`export PG_USER_PWD='...'`
on Unix, `set PG_USER_PWD=...` — no quotes — on Windows). The
`pg_readonly_query` description interpolates the actual role + password-env
name, so the psql-bypass hint always names the right credentials. That bypass
inherits whatever the role can do, so verify the role really is SELECT-only
first (empty result = safe):

```sql
SELECT table_schema, table_name, privilege_type
FROM information_schema.role_table_grants
WHERE grantee = current_user AND privilege_type <> 'SELECT';
```

> Per-host password instead of a shared one? The wrapper sources a secrets file
> whose path can be overridden per server via `MCP_PG_SECRETS` (see
> `mcp-pg-readonly-run.sh`). Drop one file per host under
> `~/.config/mcp-pg-readonly/env.d/<name>` and point each server's `env` at it.

## MSSQL (DWH, Windows VPS)

The SQL Server sibling. Same anonymization rules file as PG (the deployment
points both `--anon-config` at `E:\ARM_AI\.config\mcp-pg-readonly\anonymize.yaml`),
same envelope/caps/notice behavior.

```cmd
go build -o %PUBLIC%\bin\mcp-mssql-readonly.exe .\cmd\mcp-mssql-readonly
copy /Y mcp-mssql-readonly-run.cmd %PUBLIC%\bin\mcp-mssql-readonly-run.cmd
%PUBLIC%\bin\mcp-mssql-readonly.exe --selftest --database DWH_MART ^
  --anon-config E:\ARM_AI\.config\mcp-pg-readonly\anonymize.yaml
```

Secrets: `E:\ARM_AI\.config\mcp-mssql-readonly\env.cmd` with
`set MSSQL_AI_PWD=<...>` (cmd syntax, no quotes; ACL-locked like the PG
`env.cmd`; the repo ships only the template with a placeholder). Endpoint
defaults: `MSSQL_HOST=10.120.11.233`, `MSSQL_PORT=1433` (overridable via env
or the ZCode `env` block). TDS encryption via `--encrypt`
(`disable|false|true|strict`, default `disable`).

Role: `ai_reader` (already exists, SELECT-only — see
`role-bootstrap-mssql.sql` for the verification queries; SQL Server has no
READ ONLY transaction, so the role grants ARE the write boundary and
`--selftest` checks them via `sys.database_permissions` + `IS_ROLEMEMBER`).

ZCode entries in `~/.zcode/cli/config.json` (same command wrapper, role,
secrets and shared anonymize.yaml; `--statement-timeout 4m --query-timeout 6m` + `timeoutMs: 400000`):

- `mssql-readonly` — args `--database DWH_MART …`;
- `mssql-readonly-bi` — args `--database bi_playtoday …` (the WB/Ozon/
  LAMODA/mpstats BI base; the NAME contains a rule keyword, so it displays
  masked in tool output — queries by the masked name are translated back
  transparently).

Dialect notes (vs PG): values bind as `@p1,@p2`; BIGINT/DECIMAL/MONEY arrive
as JSON strings (DECIMAL travels exactly — the driver hands it over as
text); full-literal alias filters expand to `IN (N'…', …)` covering both
data eras; `N'…'` literals are understood; blocked leak functions are the
T-SQL set (LEFT/RIGHT/SUBSTRING/STUFF/REPLACE/HASHBYTES/COMPRESS/LEN/
DATALENGTH/CHARINDEX/…) plus CAST/CONVERT-to-VARBINARY.

## Weather (mcp-weather)

Fourth server: **mcp-weather** — daily weather rows as an analysis tool
(issue #13). Same `internal/result` envelope as the DB servers, so the agent
joins weather by ISO date with business tables. Sources: **open-meteo**
primary (forecast + recent actuals + ERA5 archive back to 1940; free
non-commercial tier, keyless) with **met.no** fallback for forecasts
(CC BY 4.0, forecast-only ≈9 days). No secrets, no anonymization — a
deliberate exception (issue #13 §4.4); `--api-key-env` is wired for a
future paid open-meteo key.

| Tool | What it does |
|---|---|
| `weather_forecast` | Daily forecast rows (`place`, `days` 1..16): date, tmin_c, tmax_c, precip_mm, wind_max_kmh, wmo_code, symbol (Russian). |
| `weather_actual` | Fact/archive rows (`place`, `date_from`, `date_to`): ≤92 days back via forecast API, deeper via ERA5 archive; ≤366 days per call; mixed deep-past+future ranges rejected with a split hint. |
| `weather_current` | One row of current conditions: observed_at (RFC3339, MSK), t_c, feels_like_c, precip_mm, wind_kmh, wmo_code, symbol. |
| `weather_stats` | One aggregate row for a period: precip sum, avg tmin/tmax, precip/snow/frost day counts. |

All dates are ISO `YYYY-MM-DD` with "today" computed in **Europe/Moscow**.
Behavioral spec: `weather.py` (stays the human CLI); parity is checked by
`scripts/weather_parity.py` (runs both against the live APIs and diffs the
fields). met.no's overlapping `next_6_hours` trap is handled exactly as in
`weather.py` (hourly steps count `next_1_hours` only).

```bash
go build -o ~/bin/mcp-weather ./cmd/mcp-weather
~/bin/mcp-weather --selftest                 # live: current + forecast + archive
python3 scripts/weather_parity.py --place москва --past 3 --days 3
```

Register (project scope — the analysts' project `.zcode/config.json`, so every
analyst gets it auto-connected; no wrapper needed — no secrets):

```jsonc
"weather": {
  "type": "stdio",
  "command": "/Users/ilkoid/bin/mcp-weather",
  "args": [],
  "timeoutMs": 60000
}
```

The default User-Agent carries no contact email (met.no ToS asks for one) —
override with `--user-agent` at deploy time once a contact is chosen.

## Windows (VPS)

> Full from-scratch walkthrough — prerequisites, networking to the PG host,
> secrets/ACL, git rules, troubleshooting, checklist (in Russian):
> **[DEPLOY-WINDOWS.md](DEPLOY-WINDOWS.md)**. The section below is the quick version.

The repo ships two launchers with identical behavior — pick the one matching
your platform:

| Platform | Wrapper | Secrets file syntax |
|---|---|---|
| Linux / macOS | `mcp-pg-readonly-run.sh` | `export PG_RO_PWD='...'` |
| Windows | `mcp-pg-readonly-run.cmd` | `set PG_RO_PWD=...` (**no quotes!**) |

The Windows secrets file uses **`set`** (cmd syntax), **not** `export` and
**not** PowerShell `$env:`. It is sourced via `call`, so the vars reach the
`.exe`. Do **not** quote the value — cmd `set` treats the quotes as part of
the value, so `set PG_RO_PWD='abc'` stores literally `'abc'`.

> Build/run these in **cmd.exe**, not PowerShell — the wrapper was written for
> cmd. (ZCode itself invokes the `.cmd` via cmd.exe directly; no PowerShell or
> WSL layer is needed.)

### 1. Get the sources onto the VPS

Either `git clone`, or SCP the `~/dev/mini-mcp/` folder from your Mac. You
need the `.go` files, `go.mod`, `role-bootstrap.sql`, and
`mcp-pg-readonly-run.cmd`.

### 2. Build the `.exe` on the VPS (Go is installed there)

```cmd
cd %USERPROFILE%\dev\mini-mcp
mkdir %USERPROFILE%\bin 2>nul
go build -o %USERPROFILE%\bin\mcp-pg-readonly.exe .\cmd\mcp-pg-readonly
copy mcp-pg-readonly-run.cmd %USERPROFILE%\bin\mcp-pg-readonly-run.cmd
```

> Don't copy the macOS-built binary (`Mach-O arm64`) to Windows — it won't
> run. Build the `.exe` on the VPS (or cross-compile with
> `GOOS=windows GOARCH=amd64 go build`).

### 3. Create the secrets file (run in PowerShell for ACL support)

```powershell
$dir = "$env:USERPROFILE\.config\mcp-pg-readonly"
New-Item -ItemType Directory -Force -Path $dir | Out-Null

# cmd `set` syntax, NOT export / $env:. Values must match what's in the DB.
# SAME password as on the Mac if you share one mcp_ro role across hosts.
$content = @'
set PG_RO_PWD=CHANGE_ME_mcp_ro_password
set PG_ADMIN_PWD=CHANGE_ME_postgres_admin_password
'@

$path = "$dir\env.cmd"
Set-Content -Path $path -Value $content -Encoding ASCII
# chmod 600 equivalent: strip inherited ACLs, leave only the current user.
icacls.exe $path /inheritance:r /grant:r "$($env:USERNAME):(R,W)"
Get-Content $path

# anonymization rules — SAME secret handling (the file contains the keywords
# being hidden). Template: anonymize.example.yaml in the repo.
Copy-Item .\anonymize.example.yaml "$dir\anonymize.yaml"
notepad "$dir\anonymize.yaml"    # fill in the real keywords
icacls.exe "$dir\anonymize.yaml" /inheritance:r /grant:r "$($env:USERNAME):(R,W)"
```

> If ZCode runs as a **different user** than your RDP session, replace
> `$($env:USERNAME)` in the `icacls` line with that user — otherwise the
> wrapper can't read the file and you'll get "empty password".

### 4. Bootstrap the role — only if the VPS has its OWN database

**Skip this step if the VPS connects to a PostgreSQL that already has the
`mcp_ro` role** (the role and grants live in the PG cluster — any machine
that was bootstrapped before has them). Only run
`role-bootstrap.sql` if the VPS has a separate PG instance:

```cmd
set PG_RO_PWD=CHANGE_ME_mcp_ro_password
set PG_ADMIN_PWD=CHANGE_ME_postgres_admin_password
"%ProgramFiles%\PostgreSQL\17\bin\psql.exe" -h 127.0.0.1 -p 5432 -U postgres ^
  -d wb_data_test -v ON_ERROR_STOP=1 -v pwd="%PG_RO_PWD%" ^
  -f %USERPROFILE%\dev\mini-mcp\role-bootstrap.sql
```

(adjust the psql path / host / port to your install)

### 5. Register in ZCode on the VPS

Edit `%USERPROFILE%\.zcode\cli\config.json`. Use **forward slashes** in the
path (ZCode's JSON parser is happier with them than bare backslashes), and
keep `command` as a **string** (not an array):

```jsonc
{
  "mcp": {
    "servers": {
      "pg-readonly": {
        "type": "stdio",
        "command": "C:/Users/YOUR_USER/bin/mcp-pg-readonly-run.cmd",
        "args": ["--database", "wb_data_prod", "--statement-timeout", "10m", "--query-timeout", "12m"],
        "timeoutMs": 800000,
        // remote PG needs env; a local PG (localhost:5432) needs none — that's the default
        "env": { "PGHOST": "10.120.24.155", "PGPORT": "5432" }
      }
    }
  }
}
```

Replace `YOUR_USER` with the actual Windows username. Add a
`pg-readonly-test` entry with `--database wb_data_test` if you want both.

### 6. Selftest on the VPS

```cmd
%USERPROFILE%\bin\mcp-pg-readonly-run.cmd --selftest --database wb_data_test
```

Expect `selftest: PASS`. Then **fully restart ZCode** on the VPS →
Settings → MCP → green, `toolCount: 3`.

### Windows gotchas

- **`set` value must not be quoted.** `set PG_RO_PWD=abc`, not `'abc'` —
  cmd stores the quotes literally.
- **`command` is a string, not an array**, and points at the **launcher**
  (`.cmd`), not the `.exe` directly — same as on Unix where it points at the
  `.sh` wrapper. The launcher sources the password.
- **`.cmd` is kept CRLF by convention** (see `.gitattributes`). cmd.exe
  tolerates LF for simple scripts, so if something misbehaves line endings
  are rarely the culprit — look at the secrets file and its `set` syntax
  first.
- **`PGSSLMODE`**: if the VPS reaches PG over the open internet, set
  `require` (or `verify-full`). `disable` is only fine on a LAN/tunnel.
- **No WSL/PowerShell layer.** The `.cmd` runs under plain `cmd.exe`. Don't
  wrap it in `powershell -File ...` — that adds an ExecutionPolicy layer for
  nothing.
- **`setx` is not recommended.** It writes the password to the registry
  (`HKCU\Environment`), visible to every process of your user. The `env.cmd`
  + ACL approach mirrors the Unix `chmod 600` design and keeps the secret in
  one place.

## Debug

```bash
# MCP inspector (interactive):
npx @modelcontextprotocol/inspector ~/bin/mcp-pg-readonly --database wb_data_test

# Raw JSON-RPC (watch that the binary writes NOTHING to stdout except frames):
echo '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"smoke","version":"0"}}}' \
  | ~/bin/mcp-pg-readonly-run --database wb_data_test
```

If Settings → MCP shows `toolCount=0` or the server fails to start: the binary
is almost certainly writing something other than protocol frames to stdout.
All logging here goes to stderr; don't add `fmt.Println`.

## Multi-session connection math

- Pool `MaxConns = 1` per stdio process (tool calls in a session are serial).
- Role `CONNECTION LIMIT = 8` globally — covers several ZCode sessions + the
  inspector + a selftest. Each session = one stdio process = one backend conn.
- If you see `too many connections for role "mcp_ro"`: raise the role limit,
  **don't** bump pool `MaxConns` (that would starve other sessions).

Monitor: `SELECT * FROM pg_stat_activity WHERE usename = 'mcp_ro';`

## JSON type notes

BIGINT (`int8`) and `numeric` are returned as **JSON strings** to avoid float64
precision loss (WB `nm_id` values exceed 2^53). Timestamps are RFC3339 UTC.
`json`/`jsonb` are embedded raw. Large `bytea` (>1KB) is rejected.

Practical consequence for agents: `count(*)`, `sum/avg/round(...)` results are
int8/numeric and arrive as strings (`"3.4"`). When a JSON number is needed,
cast in SQL: `round(...)::float8` or `count(*)::int`. Never cast IDs (`nm_id`)
to float — their string form is the precision-safe representation.

## UX caveat — approval in plan mode

The ZCode bundle currently sets `needsApproval: true` for **all** MCP tools
regardless of `readOnlyHint`. So in plan mode this may prompt for approval per
call (or per tool) — *more* friction than the patched silent `psql` in
`~/dev/zcode-tweaks`. **The bundle patch is intentionally kept in parallel.**

Removing the patch is a separate decision, only after SQL skills migrate to
MCP **or** "plan-mode SQL only via MCP" is adopted, and approval UX is
acceptable. See design doc §6.4 / §9.

Live-check after install: invoke `pg_readonly_query` from plan mode, note how
many approvals are prompted, and record the result here.

## Tests

```bash
go test ./...                                  # unit + annotations (no DB needed)
PG_TEST_DSN="postgres://mcp_ro:...@host:port/wb_data_test?sslmode=disable" \
  go test -run TestReadOnly -v ./...           # integration (skipped without DSN)
```

Never point `PG_TEST_DSN` at prod.

## Residual risks (honest)

- No row/column RLS in MVP — `mcp_ro` reads all granted business tables.
- A query can burn CPU/IO until `statement_timeout` (mitigated, not eliminated).
- `SECURITY DEFINER` functions with PUBLIC `EXECUTE` could still write — audit
  and narrow `EXECUTE` grants; this server is not a full sandbox.

## Design source

`/Users/ilkoid/dev/poncho-ai/reports/2026-07-25_mcp-pg-readonly-design.md` (Rev 2).
