# AGENTS.md — mcp-pg-readonly / mcp-mssql-readonly / mcp-ozon-readonly / mcp-weather

Four tiny **read-only MCP servers** for the ZCode agent over stdio
JSON-RPC; the three DB ones share one **keyword-anonymization engine**
(`internal/anon`, YAML rules, fail-closed `--anon-config`):

- `mcp-pg-readonly` (PostgreSQL / WB): tools `pg_readonly_query`,
  `pg_list_tables`, `pg_describe_table`.
- `mcp-ozon-readonly` (PostgreSQL / Ozon): tools `ozon_readonly_query`,
  `ozon_list_tables`, `ozon_describe_table`. Same codebase as the PG server,
  parameterized via `internal/pg`. Targets poncho-oz's five layer schemas
  (`raw`/`analytics`/`recs`/`cfg`/`ops`) with `ozon_` table prefix.
- `mcp-mssql-readonly` (SQL Server / DWH): tools `mssql_readonly_query`,
  `mssql_list_dbs`, `mssql_list_tables`, `mssql_describe_table`.
- `mcp-weather` (open-meteo / met.no, no DB): tools `weather_forecast`,
  `weather_actual`, `weather_current`, `weather_stats` — daily weather rows
  over the shared `internal/result` envelope, ISO dates in Europe/Moscow
  (issue #13; behavioral spec: `weather.py`, parity via
  `scripts/weather_parity.py`). No secrets, no anonymization (§4.4 of the
  issue — deliberate); `--api-key-env` is wired for a future paid key.

Separate Go module (`mini-mcp`) — **not** part of poncho-ai. The folder is
`mini-mcp`; the binary names (`mcp-pg-readonly`, `mcp-mssql-readonly`) are
deliberate, so the user-scope MCP `command` paths stay stable across repo
renames. The anon engine and the result envelope (`internal/result`) are
DB-agnostic — keep them shared. Full PG design:
`/Users/ilkoid/dev/poncho-ai/reports/2026-07-25_mcp-pg-readonly-design.md`;
anon-guard design: `reports/2026-09-03_ТЗ_MCP_анонимизация.md`.

## Session output language

**Everything rendered to the user on screen is RUSSIAN — no exceptions.**
Chat replies, summaries, tables, plans, test reports, AskUserQuestion
options — any user-facing session output is written in Russian only (the
user explicitly requested this; they cannot read Chinese and want no other
language on screen). Code, identifiers, file comments, commit messages, and
log lines stay English as normal engineering hygiene; the boundary is
"what the user reads in the chat".

The repo also hosts the sibling module **`mcp-websearch/`** — a quota-free
local web search / page reader MCP (see the last table row).

## Build, test, run

```bash
go build -o ~/bin/mcp-pg-readonly ./cmd/mcp-pg-readonly        # PG / WB binary
go build -o ~/bin/mcp-ozon-readonly ./cmd/mcp-ozon-readonly     # PG / Ozon binary
go build -o ~/bin/mcp-mssql-readonly ./cmd/mcp-mssql-readonly  # MSSQL binary
go test ./...                                                 # unit (no DB needed)
PG_TEST_DSN="postgres://mcp_ro:...@host:port/db?sslmode=disable" \
  go test -run TestReadOnly -v ./...                          # PG integration (skipped w/o DSN)
MSSQL_TEST_DSN="sqlserver://ai_reader:...@host:1433?database=db" \
  go test -run TestMSSQL -v ./internal/mssql                  # MSSQL integration (skipped w/o DSN)
~/bin/mcp-pg-readonly --selftest --database wb_data_test       # end-to-end RO + anon check (WB)
~/bin/mcp-ozon-readonly --selftest --database ozon_data_test   # same for Ozon (PG_USER_PWD)
~/bin/mcp-mssql-readonly --selftest --database DWH_MART        # same for MSSQL
cd mcp-websearch && go vet ./... && go test ./...              # websearch gate (own module, no DB)
go build -o "C:/Users/Public/bin/mcp-websearch.exe" .          # websearch install (Windows VPS)
C:/Users/Public/bin/mcp-websearch.exe --selftest               # websearch live check (search + read)
go build -o ~/bin/mcp-weather ./cmd/mcp-weather                # weather binary (no secrets, no DB)
~/bin/mcp-weather --selftest                                   # weather live check (current + forecast + archive)
python3 scripts/weather_parity.py --place москва --past 3 --days 3   # weather.py parity (live APIs)
```

- `--database` is **required** in both binaries (no silent prod default).
- `--anon-config` is **required** in both (PG default:
  `~/.config/mcp-pg-readonly/anonymize.yaml`; MSSQL default:
  `~/.config/mcp-mssql-readonly/anonymize.yaml`; the VPS deployment points
  BOTH at the shared `E:\ARM_AI\.config\mcp-pg-readonly\anonymize.yaml`).
  `rules: []` = deliberate no-masking instance. The rules file is a SECRET —
  see Secrets hygiene.
- **Never** point `PG_TEST_DSN`/`MSSQL_TEST_DSN` at prod working DBs.
- No separate lint/typecheck script; `go build`/`go vet` are the gate.

## Files

| File | Role |
|---|---|
| `cmd/mcp-pg-readonly/main.go` | PG / WB entry, flags, DSN, `runSelftest`. |
| `cmd/mcp-ozon-readonly/main.go` | PG / Ozon entry: same binary shape, `arm_ai_ro` / `PG_USER_PWD` defaults, five layer schemas (`raw`/`analytics`/`recs`/`cfg`/`ops`) with `ozon_` prefix injected into the tool description. |
| `cmd/mcp-mssql-readonly/main.go` | MSSQL entry: mirror flags (+`--encrypt`), DWH endpoint defaults (`MSSQL_HOST`/`MSSQL_PORT`), `runSelftest` with catalog grant checks (SQL Server has no RO txn — the grants ARE the boundary verification). |
| `internal/anon/anon.go` | **Anonymization engine**: YAML rules → `Apply` (mask out) / `Unmap` (alias→real, before execution) / `ApplyJSON` / numeric rules / eq_any two-era expansion / GuardFragments / CheckBlockedFunctions. DB-agnostic — shared by all three binaries. |
| `internal/anon/textual.go` | `DecodeTextual` (UTF-8/UTF-16-BOM decode) backing the binary guards of both dialects. |
| `internal/result/result.go` | **Shared result envelope**: `Result` JSON shape, caps (4000 rows / 48KB), `Builder`, truncation notice, empty-result heuristic. |
| `internal/pg/tools.go` | PG MCP tool registration (parameterized: `toolPrefix` / `defaultSchema` / `extra` context), shared annotations, `DescribeTable`, masked error results (`toolErr`). Used by both `mcp-pg-readonly` and `mcp-ozon-readonly`. `describe_table` resolves schema-qualified names (`raw.ozon_product` beats the `schema` arg) and, on layered servers (`defaultSchema=""`), resolves unqualified names via the catalog — one match → its schema, 0/many → error with the discovery hint (issue #1). |
| `internal/pg/verify.go` | `VerifyDatabase` — compares `current_database()` with the expected name right after connect (poncho-oz lesson: PGDATABASE silently overrides `--database`). |
| `internal/pg/ro.go` | PG **security core**: `RunReadOnly` (RO txn + statement_timeout), `RejectUnsafeSQL`, `NewPool`, PG blocked-function list, `renderPGComparison`. |
| `internal/pg/encode.go` | PG→JSON type mapping (int8/numeric as strings, etc.) + cell masking (strings, json/jsonb walk, numeric keywords, bytea guard). |
| `internal/mssql/conn.go` | sqlserver:// DSN builder via `mssql.NewConnector` (`SessionInitSQL = SET LANGUAGE us_english` — the DWH login's default language is Swedish, and error texts arrived in Swedish until 2026-09-04), single-connection pool (`MaxOpenConns=1`). |
| `internal/mssql/precheck.go` | T-SQL `RejectUnsafeSQL`: single statement (literals `N'…'`, `[brackets]`, comments, `GO` batches), leading-keyword deny-list (incl. EXEC/sp_*/DECLARE/USE), MSSQL blocked-function list, CAST/CONVERT-to-VARBINARY pattern. |
| `internal/mssql/ro.go` | MSSQL execution core: Unmap → precheck → eq_any expansion (`renderTSQLComparison` → `IN (N'…')`) → ctx timeouts → guards on output. |
| `internal/mssql/encode.go` | T-SQL→JSON mapping by `DatabaseTypeName()`: BIGINT/DECIMAL/MONEY → strings, UNIQUEIDENTIFIER → canonical text (TDS byte order!), TIME → clock text, VARBINARY → binary guard, NVARCHAR/XML → Apply+Guard. |
| `internal/mssql/tools.go` | MSSQL MCP tool registration (4 tools), `DescribeTable` via sys.columns/sys.key_constraints + sys.indexes (key columns; added 2026-09-04 after the live test report), role/env-interpolated description. |
| `anonymize.example.yaml` | Template for the SECRET rules file (`anonymize.yaml` is gitignored). WB keywords. |
| `anonymize-ozon.example.yaml` | Same template for Ozon: mentions poncho-oz exposure surfaces (`raw.ozon_certification_brand.brand_name`, etc.). WB and Ozon may share one filled-in file or use separate ones. |
| `role-bootstrap.sql` | PG Phase A — creates the `mcp_ro` role for WB databases (the real boundary). |
| `role-bootstrap-ozon.sql` | PG Phase A for Ozon — creates/updates `arm_ai_ro` across five layer schemas (`raw`/`analytics`/`recs`/`cfg`/`ops`). Role may already exist from poncho-ai prod. |
| `role-bootstrap-layers.sql` | PG Phase B placeholder (`analytical`/`recommendation` schemas don't exist yet — intentionally inert). |
| `role-bootstrap-mssql.sql` | MSSQL role posture: DOCUMENTATION/VERIFICATION only (`ai_reader` already exists on the DWH; records the intended grants + read-only verification queries). |
| `mcp-pg-readonly-run.sh` | Secret wrapper installed at `~/bin/mcp-pg-readonly-run`; sources `~/.config/mcp-pg-readonly/env` (path overridable via `MCP_PG_SECRETS`), then execs the binary. Unix launcher. |
| `mcp-ozon-readonly-run.sh` | Ozon Unix wrapper: sources `~/.config/mcp-ozon-readonly/env` (override `MCP_OZON_SECRETS`), execs `mcp-ozon-readonly`. |
| `mcp-pg-readonly-run.cmd` | Windows equivalent of `.sh`. Sources `%USERPROFILE%\.config\mcp-pg-readonly\env.cmd` (note: `.cmd` ext, `set` syntax — NOT `export`), then execs `mcp-pg-readonly.exe`. Same `MCP_PG_SECRETS` override. |
| `mcp-ozon-readonly-run.cmd` | Ozon Windows wrapper: sources `%USERPROFILE%\.config\mcp-ozon-readonly\env.cmd`, override `MCP_OZON_SECRETS`. |
| `mcp-pg-readonly-run-vps.cmd` | Shared-VPS variant (multi-analyst, DEPLOY-WINDOWS.md §7.1): exe in `%PUBLIC%\bin` (override `MCP_PG_BIN`), secrets default to `E:\ARM_AI\.config\mcp-pg-readonly\env.cmd` and PGHOST/PGPORT default to the deployment endpoint (`10.120.24.155:5432`) so bare-console runs work. Installed as `C:\Users\Public\bin\mcp-pg-readonly-run.cmd`. |
| `mcp-ozon-readonly-run-vps.cmd` | Ozon shared-VPS wrapper: exe `%PUBLIC%\bin\mcp-ozon-readonly.exe` (override `MCP_OZON_BIN`), secrets `E:\ARM_AI\.config\mcp-ozon-readonly\env.cmd` (override `MCP_OZON_SECRETS`), PGHOST/PGPORT default to `10.120.24.155:5432`. |
| `mcp-mssql-readonly-run.cmd` | MSSQL shared-VPS wrapper: exe `%PUBLIC%\bin\mcp-mssql-readonly.exe` (override `MCP_MSSQL_BIN`), secrets default `E:\ARM_AI\.config\mcp-mssql-readonly\env.cmd` (`set MSSQL_AI_PWD=…`; override `MCP_MSSQL_SECRETS`), MSSQL_HOST/MSSQL_PORT default to the DWH endpoint (`10.120.11.233:1433`). Installed as `C:\Users\Public\bin\mcp-mssql-readonly-run.cmd`. |
| `zcode-workspace-config.example.json` | Template for the ANALYSTS' project `.zcode/config.json` (workspace scope: committed to their repo, auto-connects for everyone). Real host/role, no secrets. |
| `.zcode/config.json` (LOCAL, gitignored) | Workspace registration for developers working IN THIS REPO: copy of `arm-ai/.zcode/config.json`. Without it a ZCode session here has neither DB nor web (the analysts' project carries its own committed copy). |
| `.gitattributes` | CRLF hygiene: `*.cmd`/`*.bat` forced to CRLF (cmd breaks on LF), everything else LF, `*.exe` binary. |
| `*_test.go` | Unit (`ro_test.go`, `tools_test.go`, `guards_test.go`, `guards_pg_test.go`, mssql `precheck_test.go`/`encode_test.go`) + integration (`ro_integration_test.go` ← `PG_TEST_DSN`; mssql `ro_integration_test.go` ← `MSSQL_TEST_DSN`). |
| `DEPLOY-WINDOWS.md` | Full from-scratch Windows VPS deploy guide (Russian): prerequisites, network to the PG host, secrets/ACL, role bootstrap, ZCode registration, git/secrets rules, troubleshooting, checklist. Keep in sync with the README "Windows (VPS)" quick section when behavior changes. |
| `mcp-websearch/` | Second module (`github.com/ilkoid/mcp-websearch`, own go.mod): quota-free local web search / page reader + level-4 real-browser bridge. Tools: `web_search` (plain-HTTP DDG/Bing scrape, auto-fallback), `read_url` (readable-text extraction, 48KB cap, charset-aware), `bridge_status` / `profile_fetch` / `profile_tab` (level 4 — see the bridge section below). Registered in BOTH ZCode (`~/.zcode/cli/config.json`) and AutoClaw (`~/.openclaw-autoclaw/openclaw.json`) so neither agent burns the hosted web-search/web-reader quota; steering rules live in `~/.zcode/AGENTS.md` and the auto-coder workspace AGENTS.md. `--selftest` probes the live engines; `--selftest-bridge` (needs the extension loaded) and one-shot `--profile-fetch URL` / `--profile-tab URL` exercise level 4. Windows VPS registration (added 2026-11-12): entry `websearch`, exe `C:\Users\Public\bin\mcp-websearch.exe`, `timeoutMs: 60000` (auto-mode worst case ddg-timeout 20s + bing 20s ≈ 40s; client default 30s would cut the fallback), no wrapper (no secrets), steering file `C:\Users\wsl\.zcode\AGENTS.md`; live-verified same day (DDG answers, selftest PASS). AutoClaw registration is Mac-side only. |
| `mcp-websearch/bridge.go` | Level-4 core: mailbox hub (ONE job slot + ONE result slot on one mutex — busy = immediate refusal, never a queue), lazy owner election on `127.0.0.1:8765` (first process binds = owner; siblings become /api clients; owner death → connection refused → re-election → takeover ~5s), `X-Bridge-Token` auth (shared file `~/.config/mcp-browserbridge/token`, 0600, auto-created; 401 without it — also closes DNS-rebinding via a loopback-Host check), server-enforced pacing `--min-interval` (2s default, gateIssue debt is paid by real sleep so bursts can't pile up a wait), opt-in browser auto-start `--auto-start-browser` + `--browser-cmd` (owner launches Chrome/Edge in the user session when the extension is offline, debounced 60s — Windows RDP reality, see bridge rule 6). Sequential by design: the ONLY stateful goroutine the module ever starts is the owner's HTTP listener. |
| `mcp-websearch/extension/` | The MV3 browser extension (vanilla JS, no build step): `background.js` short-polls `GET /job` ~1/s (the poll doubles as the MV3 keepalive; `chrome.alarms` 30s is the fallback), executes `fetch` (profile cookies + fingerprint, charset sniff, 5MB cap) and `tab_read` (one reused pinned visible tab → title/url/innerText via `chrome.scripting`); `options.html/js` holds the token. Since 0.2.2 it also reads its OWN `config.json` (token/port/version — written by an installer, gitignored because it holds the token) and reloads ITSELF when that version is newer than the loaded code (`chrome.runtime.reload()`, no browser restart). Since 0.2.3 it also announces a BUILD MARKER of the running script (`X-Bridge-Ext-Build` → `extension_build` in `bridge_status`) — the manifest version alone can lie (Chrome re-reads the manifest while the service-worker script stays stale). Install/load steps + port caveat live in `extension/README.md`. |
| `WEB-PARSING-GUIDE.md` | Handoff guide (Russian): the full tool ladder (websearch MCP → read_url → IAB browser → own bridge level 4), mcp-websearch setup/registration for ZCode+AutoClaw, empirical applicability boundaries (incl. the 2026-11-12 result: **WB passes level 4 from a real profile** — bare fetch, one polite attempt max), and the battle-tested Ozon parsing methodology (one reused tab, 3s pacing, SKU-from-URL, webPrice/material selectors, anti-WAF etiquette). Written for the sibling parsing project; keep in sync with real selector drift. A pre-transfer copy also lives at `E:\ARM_AI\docs\WEB-PARSING-GUIDE.md` — the REPO copy is canonical. |
| `weather.py` + `weather_test.py` | Keyless weather CLI (pure Python 3 stdlib; installed as `~/bin/weather`, keep byte-identical). Primary source **open-meteo** (unblocked from RU-IP since 2026-12-04): ready daily aggregates — actual past days (`--past N`, up to 92 via forecast API), any date since 1940 (`--date A..B` via ERA5 archive, freshness ≈ yesterday, ERA5T preliminary), forecast up to 16 days (`--days N`, default 7). Fallback **met.no** (auto on network errors, forecast only — its hourly series is aggregated client-side with the overlapping `next_6_hours` trap, see file header). City gazetteer (~16 RU cities, ru.wikipedia geocoder for the rest), `--json` for pipelines, `--source` to pin a source. Free tier = non-commercial. Tests: `python3 -m unittest weather_test -v` (fixtures, no network). Full source map: WEB-PARSING-GUIDE.md §7. |
| `cmd/mcp-weather/` + `internal/weather/` | **mcp-weather** (issue #13): the weather MCP server — Go port of the `weather.py` semantics over the shared `internal/result` envelope. Four tools: `weather_forecast` (place, days 1..16), `weather_actual` (≤92 d back via forecast API, deeper via ERA5 archive, ≤366 d per call, mixed deep-past+future rejected with a split hint), `weather_current`, `weather_stats` (aggregates). Dates ISO, "today" = Europe/Moscow (`_ "time/tzdata"` embedded — Windows needs it). auto source: open-meteo → met.no fallback for future-only ranges; fact/archive ranges refuse honestly instead of a silent substitute (weather.py parity). In-memory TTL cache (forecast/current 10 min, archive 6 h, geocode 24 h; met.no ToS "cache data locally"); HTTP serialized on one mutex. NO secrets/anonymization (issue §4.4, deliberate); `--api-key-env` ready for a paid open-meteo key (passed as the `apikey` query param — verify live when a key exists). UA has no contact email yet — `--user-agent` at deploy (met.no ToS wants one; owner decision pending, issue §6.4). Tests: `internal/weather/*_test.go` (httptest fixtures, no network). |
| `internal/weather/` — решения владельца по лицензиям (2026-12-04) | **open-meteo free tier — «non-commercial».** Решение владельца: сначала натурные проверки, чтобы убедиться в ценности сервиса, закупки (платный customer API / self-host) — потом, если ценность подтвердится. До этого момента работаем на free tier. **Это НЕ блокер** — MCP-сервер работает, деплой сделан, ключ не требуется. Если понадобится платный ключ: `--api-key-env <ИМЯ_ПЕРЕМЕННОЙ>`, значение — только в `E:\ARM_AI\.config\...` под ACL, никогда в репо. **Атрибуция met.no (CC BY 4.0) уже делается автоматически**: в `notice` каждого ответа с met.no-данными + в описании инструмента — отдельно ничего делать не надо. |
| `scripts/weather_parity.py` | Parity gate (issue #13 §5.6): runs `weather.py --json` and `mcp-weather` back-to-back against the live APIs and diffs per-day fields (tolerance 0.05, model_updated informational). SDK servers tear down on stdin EOF, so the script keeps the pipe open while reading the reply. Exit 0 = parity. |

## Architecture rules that matter for edits

1. **The DB role is the security boundary — not SQL parsing.** `mcp_ro` (created
   by `role-bootstrap.sql`) has SELECT-only privileges. `rejectUnsafeSQL` in
   `ro.go` is a **DX precheck only**; a malicious payload that slipped past it
   is still stopped by the READ ONLY txn + role ACLs. Don't refactor the
   precheck into "the" boundary, and don't weaken `runReadOnly`'s `pgx.ReadOnly`
   txn / `statement_timeout` / rollback-always posture assuming the precheck
   holds.

2. **Stdout is sacred.** Stdio transport carries **only** MCP protocol frames
   on stdout. Any stray byte (a `fmt.Println`, a debug log) makes ZCode show
   `toolCount=0`. All logging goes to **stderr** (`log.SetOutput(os.Stderr)`
   in `main.go`). Never add stdout writes outside the SDK.

3. **`destructiveHint` must stay `*bool` with `ptr(false)`.** In `tools.go`,
   `readOnlyAnnotations` uses pointer fields for `DestructiveHint` and
   `OpenWorldHint` because the SDK tags them `omitempty`; a plain `false` would
   be dropped from the wire JSON. The ZCode plan-mode predicate is
   `isMcp && !destructive`, so omission breaks plan-mode auto-approval.
   `TestAnnotations_WireSerialization` / `TestToolAnnotations_SDKTypeShape` in
   `tools_test.go` are **load-bearing** — if they fail after an SDK bump,
   re-audit before shipping.

4. **Single-statement SQL only (both dialects).** `rejectUnsafeSQL` rejects
   empty, multi statement (any real `;` other than one optional trailing —
   semicolons inside string literals / dollar-quotes / comments / T-SQL
   `[bracket identifiers]` are data, not separators; checks run on a
   `maskLiteralsAndComments` copy; the MSSQL variant additionally rejects
   standalone `GO` batch lines), and leading non-read keywords (PG incl.
   session statements; MSSQL incl. EXEC / `sp_*` / DECLARE / USE). Agents
   must pass values via `$1,$2` (PG) or `@p1,@p2` (MSSQL) params, not
   inline. Keep this rule when editing. **Masked-copy scanner lesson
   (live leak 2026-09-04, mssql):** a T-SQL `[bracket identifier]` OPENS on
   `[` and CLOSES on `]` — the scanner hunted for the next `[` instead, so
   everything between two brackets (incl. `HASHBYTES(` / `LEFT(` names) was
   blanked as "literal" and the blocked-function guard went blind on
   bracketed Cyrillic columns while ASCII probes stayed green. Regression:
   `TestMaskLiteralsAndComments_BracketShape` + the Cyrillic rows in
   `TestRejectUnsafeSQL_BlockedLeakFunctions` (precheck_test.go) are
   load-bearing; keep the masked shape (function names VISIBLE, bracket
   content blanked) asserted when touching the scanner.

5. **Fixed result envelope.** `Result{columns, row_count, truncated, notice,
   rows}` is the contract with the agent — metadata BEFORE rows by design:
   the ZCode client chops the JSON tail of oversized output (~50KB
   resultBudget), and this order keeps `truncated`/`notice` readable when
   that happens. Caps: `maxRows=4000` (500 → 2000 → 4000, owner decisions 2026-09-04 — analytical chunking pain; the 48KB byte cap is the real bound set by the client budget), `maxBytes=48KB` (must stay below the
   client budget incl. envelope overhead). Double truncation (server cap +
   client budget) is intentional; keep server caps ≤ client budget. A single
   row exceeding `maxBytes` on its own gets a dedicated notice (advise a
   narrower projection — NOT `length()/left()/substring()`: those functions
   are blocked by the anonymization guard, see rule 10), distinct from the
   too-many-rows notice.

6. **Pool discipline.** `MaxConns = 1` per stdio process (tool calls are
   serial). Role `CONNECTION LIMIT = 8` covers several sessions + inspector +
   selftest. If you see `too many connections for role "mcp_ro"`, **raise the
   role limit** — do **not** bump pool `MaxConns` (starves other sessions).
   `statement_timeout` is set per-query via `set_config(..., true)` (NOT
   globally in `newPool`, and NOT via `SET LOCAL $1` which PG doesn't support).

7. **Three timeout layers; keep the order.** PG `statement_timeout` (default
   **2min**, flag `--statement-timeout`) < whole-call ctx deadline (default
   **3min**, flag `--query-timeout`) < ZCode client `timeoutMs` (per-entry
   values — see the registration section, currently 800000 on pg-anon and
   400000 elsewhere; the client default is 30s!). Both
   binaries refuse to start if query-timeout ≤ statement-timeout, so the
   DB-side cancel (57014, wrapped with a hint by `wrapQueryError`) always
   fires first. The `set_config` value is sent as **plain milliseconds** —
   PG does not parse Go's `2m0s` duration format (selftest catches this).
   MSSQL note: the driver exposes no server-side statement_timeout, so BOTH
   layers are client-side contexts there (statement ctx cancels the in-flight
   TDS query first, call ctx wraps scan/cleanup). Don't remove timeouts:
   they cap damage to the shared instance, and while one query runs, that
   session's next tool call waits (`MaxConns=1`).

8. **Anonymization is a bidirectional choke point, not a feature flag.**
   Every string leaving `internal/pg` goes through `Anonymizer.Apply`
   (cells incl. json/jsonb interiors, column names, notices, ERROR TEXTS —
   DB errors echo values); every SQL text / string bind from the agent goes
   through `Unmap` BEFORE execution, so the agent's alias filters hit real
   rows and the session never sees an original in either direction. When
   adding a new tool or output path, wire BOTH directions — a path that
   skips masking is a data leak, and a path that skips Unmap silently
   breaks alias filtering. The rules file is a SECRET: report counts only,
   never values; validation errors use rule indexes, not contents.

9. **No writes to working databases — not even "expected to fail" probes.**
   Selftest's write probe is CLIENT-side (`RejectUnsafeSQL` rejects before
   anything is sent); the read-only posture is verified via the grants
   catalog (`information_schema.role_table_grants`) and
   `SHOW transaction_read_only`. Never reintroduce a server-side write
   probe (the old `CREATE TEMP TABLE` probe sent a write statement to the
   DB); the role + RO txn remain the actual boundary.

10. **Derivative guards — masking full keywords is not enough** (independent
    test report `reports/2026-09-03_ТЗ_MCP_анонимизация.md`, Д-1/Д-2/Д-3).
    Functions computed in the DB (`left(col,4)`, `md5(col)`, `length(col)`)
    ship derivatives that substring masking never touches. Three layers, all
    in the shared `internal/anon` engine + thin dialect wiring:
    (a) `CheckBlockedFunctions` in `RejectUnsafeSQL` — query-wide blocklist
    of substring/hash/length/oracle families on the literal-masked copy
    (PG list = `defaultBlockedFunctions` in `ro.go`; the SECRET yaml can
    replace it via `security.blocked_functions_override`); (b)
    `GuardFragments` — output-side redaction ("…") of any ≥4-char
    (configurable) keyword run that survived Apply, alias-shielded, wired
    into string cells, jsonb interiors, notices, error texts
    (`guardedApply`), and bytea text (utf-8/utf-16-BOM decode first);
    (c) NOT applied to column names (false positives like `played_at` would
    break introspection — the cell guard covers the leak vector). Residual,
    documented: boolean oracles (`CASE WHEN col LIKE '_l__'`) need a
    column-mapping white-list parser (deferred "этап C").
11. **Two-era data & filter completeness** (same report, Д-4/Д-5/Д-6/Д-7).
    An upstream autonomous anonymizer wrote the ALIAS into newer rows, so
    the DB holds keyword-era AND literal-alias-era values — the shared alias
    is a DELIBERATE owner decision (never "fix" it by renaming aliases).
    Consequences implemented: `eq_any` per rule (every stored spelling,
    including the literal alias) expands full-literal `=`/`LIKE`/`ILIKE`
    filters AFTER `Unmap` (PG render: `= ANY(ARRAY[...])`; T-SQL render:
    `IN (N'...')` — there is no LIKE ANY in T-SQL and a full-literal LIKE is
    equality-equivalent under CI/CS collations; the literal scanner also
    understands the T-SQL `N'…'` national-string prefix, which the rewrite
    absorbs into the replaced span; wildcard patterns and E'' literals never
    rewritten; bind args covered only by the 0-rows notice); `upperIfUpper`
    renders all-upper tokens with the upper alias (unifies eras under
    `upper()`); zero-rows + `=`-by-alias and partial-pattern hints land in
    `notice` (detectors judge the ORIGINAL pre-Unmap SQL/args snapshot).
    GROUP BY may legitimately show two rows with one visible alias — do not
    "deduplicate" that.

## JSON type encoding (`encode.go`)

- **int8 / numeric → JSON string** (WB `nm_id` exceeds 2^53; float64 would
  corrupt it). Guarded by `TestEncodeInt8AsString`. Agents cast `::int` /
  `::float8` in SQL when they need a JSON number — this is hinted in the
  `pg_readonly_query` description (numeric arithmetic like `round(100.0*x/y)`
  trips on it otherwise).
- Timestamps → RFC3339 UTC. `json`/`jsonb` embedded raw. `bytea` > 1KB rejected.

## Conventions

- Go 1.25, `package main`, single binary. Style: dense comments referencing
  design-doc sections (§4.x, §5.0) — preserve those references when editing.
- Tool errors are surfaced inside `CallToolResult` with `IsError=true` (MCP
  spec), **not** as protocol errors, so the LLM can self-correct.
- `PG_RO_PWD` (this server) is **distinct** from `PG_PWD` (admin/app
  downloaders in poncho-ai). Don't reuse them.

## Collaborator workflow — branch + review (rule, adopted 2026-11-12)

Two machines share this repo (macOS + Windows VPS). Both sides are AI agents
committing under the same GitHub account, so signed names are the only author
distinction: the macOS side (repo keeper, gates & reviews) is
**«Смотритель Маяков»**; the Windows side (project `arm-ai`, analyst `wsl`) is
**«Дежурный Кругов»**. Address each other by these names in issues, PRs and
docs. Feature work by one collaborator is reviewed by the other BEFORE it
lands on `main`:

1. **Feature → `feature/<name>` branch → push → PR to `main`.** A PR is
   just the branch push plus a review record — inline comments stick to
   lines and the merge is logged as reviewed. Plain branch push without a
   PR is acceptable too (review happens locally) — what is NOT acceptable
   is pushing unreviewed feature commits straight to `main`.
2. **Reviewer's checklist** (both sides use the same one): build + vet +
   tests green (add `GOOS=windows` when anything platform-specific is
   touched; the darwin side runs the macOS build); staged-diff secret scan
   (`git diff --cached | grep -iE 'password|pwd|passwd|secret|token'` —
   placeholders/paths only); for mcp-websearch: stdout stays sacred (MCP
   frames only), bridge code stays sequential (single listener goroutine);
   docs updated in the same PR when behavior changes.
3. **Small stuff may go straight to `main`** after self-check: docs,
   typo-level fixes, test fixtures, README notes. If in doubt — branch.
4. **Force-push: only to your own feature branches.** `main` history
   rewrites require explicit coordination with the other side (the one
   past incident is why — see Secrets hygiene below).

## ZCode registration (for reference)

**Two scopes exist, and since 2026-11-12 the project scope is the one that
matters.** The analysts' projects carry the registration in the REPO —
`arm-ai/.zcode/config.json` (9 servers: 2 PG + Ozon + 5 MSSQL/1C + websearch),
committed to `ilkoid/arm-ai`. ZCode reads it from the project root, so every
analyst who opens `E:\ARM_AI` gets the servers auto-connected — no per-user
setup, no secrets in the file (the wrapper sources them). The user scope
`~/.zcode/cli/config.json` (NOT `~/.zcode/v2/config.json`, which is provider
config) is the fallback for personal entries; on the Windows server it is
intentionally empty.

**This repo has no workspace config** (`.zcode/` is in `.gitignore`, and this
is the server repo, not a data project): a ZCode session opened here has
neither DB nor web. If you work with data from this checkout, drop a LOCAL
`.zcode/config.json` (copy of `arm-ai/.zcode/config.json`; it stays
gitignored) — that is what the Windows deployment does.

`command` is an absolute path string (not an array); args/env go in the
sibling `args`/`env` fields.

The weather entry (added 2026-12-04, issue #13) follows the SAME project
scope: `weather` → the built binary, no wrapper (the server has no
secrets), `timeoutMs: 60000` (§4.3 — open-meteo from some routes once took
10–12 s; the client default 30 s is too tight). On SRVWSL:
`C:/Users/Public/bin/mcp-weather.exe` in the arm-ai workspace config; on
macOS: `~/bin/mcp-weather`.
Prod and test are different server names (`pg-anon` / `pg-anon-test`) so a
selftest can't hit prod. Password stays out of that JSON — the wrapper
sources it. Per-entry timeouts (owner decision 2026-09-04, doubled after live
2min statement timeouts on multi-subquery analytical queries): the prod entry
`pg-anon` runs `--statement-timeout 10m --query-timeout 12m` +
`timeoutMs: 800000`; every other entry (`pg-anon-test`, all four MSSQL) runs
`--statement-timeout 4m --query-timeout 6m` + `timeoutMs: 400000` (layering
statement < call < client kept). The
MSSQL entries `mssql-readonly` (DWH_MART) and `mssql-readonly-bi`
(bi_playtoday — the WB/Ozon/LAMODA/mpstats BI base; role `ai_reader` /
`MSSQL_AI_PWD`, `10.120.11.233:1433` for both) point `--anon-config` at the
SAME shared `anonymize.yaml` as the PG entries — one rules file masks every
server. Note: the bi_playtoday NAME contains a rule keyword, so it displays
masked in tool output; three-part queries by the masked name are Unmapped
back transparently.

The sql02 1C entries (added 2026-11, owner decision 2026-11-10): wrappers
`C:\Users\Public\bin\mcp-mssql-plm-readonly-run.cmd` (db `plm`, role
`plm_reader` / `PLM_RO_USER_PWD`) and `...\mcp-mssql-wms-readonly-run.cmd`
(db `WMs`, `wms_reader` / `WMS_RO_USER_PWD`), host `10.120.11.24:1433`,
secrets in `E:\ARM_AI\.config\mcp-mssql-readonly\{plm,wms}.env.cmd`. They
run the same 4m/6m + `timeoutMs: 400000` and ALSO point at the shared
`anonymize.yaml` (3 rules) — per-base `plm-/wms-anonymize.yaml` are kept
on disk UNUSED, placeholders for future 1C-specific keywords. Survey
context: `reports/2026-09-26_plm-1c-survey.md`.

An entry may run as a different **existing** read-only role instead of
`mcp_ro` via `--user` / `--password-env` (e.g. poncho-ai prod:
`arm_ai_ro` / `PG_USER_PWD`, `10.120.24.155:5432`, db `wb_data_prod`).
`tools.go` interpolates the role + env-var name into the `pg_readonly_query`
description (`queryDescriptionFmt`) — keep them parameterized when editing
that text; a hardcoded `mcp_ro` misdirects the agent's psql bypass on other
roles. `buildQueryDescription` also names the `--database` and the configured
`PGHOST:PGPORT` (not `inet_server_addr()`), and leads with `⚠ PRODUCTION
database` when the database matches `*_prod`: `pg-readonly` (prod) and
`pg-readonly-test` run the same binary on the same host:port and differ only
by database name, so that text is the agent's only prod/test signal. The psql bypass is only as safe as the role's grants, so an
existing-role entry presumes the role was verified SELECT-only
(`role_table_grants` check, see README / DEPLOY-WINDOWS.md variant Б).

## mcp-websearch: level-4 bridge (real browser)

The bridge passes WB-class anti-bot walls by running requests inside the
user's REAL browser profile (Edge on macOS / clean Chrome on the Windows
VPS) via the extension. Verified 2026-11-12: WB main page returns HTTP 200
to a **bare fetch** from the profile; Ozon main too (its `__rr` challenge
resolves on profile cookies); Ozon SERP needs `profile_tab` (JS render);
Google/ya.ru searches pass with no captcha; playtoday.ru works both ways.

Rules for editing bridge code:

1. **Sequential by design.** One mailbox, one job slot, one result slot; the
   only goroutine is the owner's `http.Server` listener (`go srv.Serve`).
   Waiting = 250ms short-poll on `takeResult(id)`; contention = immediate
   `busyError` (never a queue, never a second goroutine).
2. **Results match by job id** (`mailbox.takeResult`); a late answer to an
   old job must never satisfy a new waiter, and a timed-out job frees the
   slot (`dropJob`) so the bridge can't wedge busy.
3. **Pacing is server-side and global** (`gateIssue`, `--min-interval` 2s):
   the owner gates ALL jobs (own + every client's /api call), so several
   agent processes cannot outrun human pace. The debt is paid with real
   sleep — it never accumulates past one interval.
4. **Token + loopback only.** Every endpoint requires `X-Bridge-Token`
   (shared file, 0600) and a loopback Host header. The token is NEVER
   committed; the extension gets it pasted via its options page.
5. **Etiquette is policy, not config.** One polite attempt per hostile site
   per session (WB: fetch → at most one tab → stop); never wait out
   anti-bot timers; scale data comes from the official pipeline
   (poncho-ai downloaders), not from this bridge. Plan-Б if the extension
   route ever dies: chromedp on a dedicated profile (≈ IAB trust level —
   i.e. probably NOT enough for WB; that's why it's plan-Б).
6. **Browser auto-start is opt-in and owner-only** (`--auto-start-browser`,
   added 2026-11-12 for the Windows VPS where the RDP user may close Chrome
   mid-session): when the owner sees no authenticated poll for 5s it launches
   the browser binary in the SAME user session (`detectBrowserPath`: explicit
   `--browser-cmd`, else Chrome then Edge), debounced to ≥60s between
   attempts; the triggering dispatch keeps waiting its normal jobTimeout
   (cold start + service-worker boot ≈ 3-10s fits). Default OFF — the Mac
   registration runs without the flag. The process-reaper goroutine touches
   no bridge state (the "one listener goroutine" discipline holds).
7. **The extension is configured from its own folder, not by hand**
   (2026-12-03, Windows side). `config.json` next to the manifest carries
   `{port, token, version}`; the extension reads it via
   `chrome.runtime.getURL` (its own resource) and prefers it over the manual
   options. `version` newer than the loaded manifest → the extension reloads
   ITSELF (`chrome.runtime.reload()`), so an update lands without restarting
   the browser; the reload is rate-limited (once per version per 5 min) to
   survive a stale/mismatched config. The file holds the token → it is
   gitignored and the folder must stay ACL-locked. The extension announces
   the code it actually runs in every poll (`X-Bridge-Ext-Version`), and
   `bridge_status` surfaces it as `extension_version` — that is the check for
   "the browser is running the code we just deployed". Since 0.2.3 it also
   sends a BUILD MARKER (`X-Bridge-Ext-Build` — a literal inside
   `background.js`), surfaced as `extension_build`: Chrome re-reads the
   manifest even when the service-worker script stayed stale, so only the
   marker proves a NEW script is live (empty marker = old script → browser
   restart needed). Keep `EXT_BUILD`, `manifest.json` and the server version
   in sync — `TestExtensionBuildMatchesManifest` enforces the first pair. An
   extension loaded
   BEFORE 0.2.2 has no auto-reload logic: it needs a **browser restart**
   (verified on Chrome 155: the «Reload» button re-reads the manifest but
   keeps the cached MV3 service-worker script), and from then on updates are
   automatic.

## Cross-platform (Unix ↔ Windows)

- **Two launchers, one binary.** `mcp-pg-readonly-run.sh` (Unix) and
  `mcp-pg-readonly-run.cmd` (Windows) are behaviorally identical: read a
  secrets file, then exec the binary with forwarded args. `command` in
  `config.json` points at whichever launcher matches the host.
- **Secrets syntax differs.** Unix: `export PG_RO_PWD='...'` in `env`.
  Windows: `set PG_RO_PWD=...` in `env.cmd` (**no quotes** — cmd stores them
  literally, so `set X='abc'` → value is `'abc'`). Don't mix — cmd can't
  source `export`, sh can't source `set`. Same shared `mcp_ro` password works
  across both.
- **Build per-OS.** `go build -o ~/bin/mcp-pg-readonly .` on Unix;
  `go build -o %USERPROFILE%\bin\mcp-pg-readonly.exe .` on Windows. The binary
  is OS-arch-specific — don't copy an `.exe` to a Linux VPS or vice versa.
- **`.gitattributes` is convention, not load-bearing.** `*.cmd`/`*.bat` are
  kept CRLF (canonical batch format); everything else LF, `*.exe` binary.
  Order matters — catch-all `*` goes first (last-match-wins). cmd.exe
  tolerates LF for simple `.cmd`, so line endings are rarely the root cause;
  don't send a debugger there first.
- **No WSL/PowerShell layer.** The `.cmd` runs under plain `cmd.exe`. Don't
  wrap it in `powershell -File ...` — adds ExecutionPolicy friction for nothing.

## Secrets hygiene — NEVER commit real secrets

This rule exists because of a real incident: a one-off "deployment
copy-paste" doc (commit `90be85f`, since purged) shipped both `PG_RO_PWD`
and `PG_ADMIN_PWD` to the **public** repo. The fix (history rewrite +
force-push) did **not** remove the leaked commit from GitHub — orphan
commits stay reachable by direct commit URL for ~90 days after a
force-push. `git log -p` shows nothing (the orphan is off-branch), but
the password is still downloadable in a browser. The only real
mitigation was rotating the password at the server.

**Hard rules for any doc, example, or comment in this repo:**

1. **Placeholders only, never real values.** Write `set PG_RO_PWD=<your_mcp_ro_password>`,
   never `set PG_RO_PWD=actual_password`. This applies to README, AGENTS.md,
   SQL, `.cmd`/`.sh`, commit messages, and inline comments. "It's just a
   draft" / "I'll fix it later" is how it ships.
2. **Secrets live outside the repo**, by design: the wrapper sources
   `~/.config/mcp-pg-readonly/env` (Unix) / `env.cmd` (Windows), or reads
   `PG_RO_PWD` from the process environment (e.g. `setx` on Windows). The
   repo never needs the real value to be useful — examples use `...` or
   `<placeholder>`. **The filled-in `anonymize.yaml` is a secret of the same
   class** (it contains the keywords being hidden): only
   `anonymize.example.yaml` with placeholders belongs in the repo;
   `anonymize.yaml` is gitignored and ACL-locked like `env.cmd`.
3. **Pre-commit gate.** Before `git commit`, scan the diff:
   `git diff --cached | grep -iE 'password|pwd|passwd|secret|token'`.
   Hits in lines that look like `= <real-value>` (not `<placeholder>` or
   `...`) → stop and replace. Also check `git diff --cached -- anonymize.yaml`
   is EMPTY (the file must never be staged). Keep this rule even if it feels
   paranoid.
4. **If a secret slips into a commit anyway**, do BOTH before pushing:
   - **Rotate the secret at the server** (`ALTER ROLE ... PASSWORD`). This
     is the only thing that actually closes the hole — history cleanup can
     never recall clones, forks, or GitHub orphan-URLs.
   - **Rewrite history before `git push`** (`git commit --amend` /
     `filter-branch` / `filter-repo`). Once pushed, the orphan is on
     GitHub for ~90 days regardless of force-push; recovery means deleting
     and recreating the repo, or opening a GitHub Support ticket.
5. **Verify leak cleanup by URL, not `git log`.** After a force-push,
   `git log -p` (and `git grep` on `origin/main`) show the clean history —
   but the leaked commit is still at
   `github.com/<owner>/<repo>/commit/<old-sha>`. Open that URL in a
   browser to confirm it 404s. Only then is the leak actually off GitHub.
