-- role-bootstrap-ozon.sql — create / update the arm_ai_ro read-only role
-- for the Ozon PostgreSQL databases (ozon_data_test / ozon_data_prod).
--
-- The Ozon database uses FIVE layer schemas (poncho-oz db-layers.md canon):
--   raw        — source data from Ozon API (ozon_* tables)
--   analytics  — derived analytics
--   recs       — recommendations
--   cfg        — configuration / dictionaries
--   ops        — operational
-- All tables use schema-qualified names with an ozon_ prefix; search_path is
-- never set by loaders (enforced by poncho-oz archtest).
--
-- Security model: read-only is enforced at the DB layer (this role). The MCP
-- server adds a READ ONLY transaction + statement_timeout + caps.
--
-- The role arm_ai_ro may ALREADY EXIST on the ARM_AI server (created for
-- poncho-ai prod access to wb_data_prod). This script handles both cases:
--   - New DB: creates the role + grants.
--   - Existing role, new DB: only grants — the role is already login-capable.
-- Safe to re-run; all commands are idempotent.
--
-- Prerequisites:
--   - PG admin/superuser to CREATE ROLE and GRANT.
--   - Know the REAL table owners for ALTER DEFAULT PRIVILEGES (see §4 below).
--
-- Usage:
--   set -a; source ~/.config/mcp-ozon-readonly/env  # provides PG_USER_PWD
--   set +a
--   PGPASSWORD="$PG_ADMIN_PWD" psql -h localhost -p 5432 -U postgres \
--     -d ozon_data_test -v pwd="$PG_USER_PWD" \
--     -f ~/dev/mini-mcp/role-bootstrap-ozon.sql
--   # prod — only after smoke on test:
--   # PGPASSWORD="$PG_ADMIN_PWD" psql ... -d ozon_data_prod \
--   #   -v pwd="$PG_USER_PWD" -f ~/dev/mini-mcp/role-bootstrap-ozon.sql
--
-- NOTE: substitution of :'pwd' does NOT happen inside DO $$ ... $$ blocks.
-- We use \gexec instead — 'pwd' is interpolated in a regular SELECT and
-- quoted safely via format(%L). Add -v ON_ERROR_STOP=1 for safety.

-- 1. Idempotent role creation via \gexec. The CREATE ROLE is generated only
--    when the role does not yet exist. CONNECTION LIMIT 8 covers a few
--    concurrent ZCode sessions + inspector + selftest.
SELECT format(
  'CREATE ROLE arm_ai_ro LOGIN PASSWORD %L NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION CONNECTION LIMIT 8',
  :'pwd'
)
WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'arm_ai_ro')
\gexec

-- 2. (Re)apply attributes + password idempotently. Safe to re-run even if the
--    role already exists (e.g. created for wb_data_prod earlier).
ALTER ROLE arm_ai_ro
  NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION
  CONNECTION LIMIT 8;
ALTER ROLE arm_ai_ro PASSWORD :'pwd';

-- 3. Database-level CONNECT on the current database.
SELECT format('GRANT CONNECT ON DATABASE %I TO arm_ai_ro', current_database())
\gexec

-- 4. Layer schemas: USAGE + SELECT on all current tables. Five schemas
--    (raw is the primary one with data; analytics/recs/cfg/ops are reserved
--    for future layers). Run for each schema.
--
--    Table owners: poncho-oz loaders write as the connecting role (arm_ai_ro
--    on prod, mcp_ro locally). Run the owner-discovery query at the bottom to
--    fill in the ALTER DEFAULT PRIVILEGES blocks correctly.
--
--    Schema 'raw': primary data layer — all ozon_* download tables.
GRANT USAGE ON SCHEMA raw TO arm_ai_ro;
GRANT SELECT ON ALL TABLES IN SCHEMA raw TO arm_ai_ro;
REVOKE INSERT, UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER
  ON ALL TABLES IN SCHEMA raw FROM arm_ai_ro;

--    Schema 'analytics': derived analytics (reserved, may be empty).
GRANT USAGE ON SCHEMA analytics TO arm_ai_ro;
GRANT SELECT ON ALL TABLES IN SCHEMA analytics TO arm_ai_ro;
REVOKE INSERT, UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER
  ON ALL TABLES IN SCHEMA analytics FROM arm_ai_ro;

--    Schema 'recs': recommendations (reserved, may be empty).
GRANT USAGE ON SCHEMA recs TO arm_ai_ro;
GRANT SELECT ON ALL TABLES IN SCHEMA recs TO arm_ai_ro;
REVOKE INSERT, UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER
  ON ALL TABLES IN SCHEMA recs FROM arm_ai_ro;

--    Schema 'cfg': configuration / dictionaries.
GRANT USAGE ON SCHEMA cfg TO arm_ai_ro;
GRANT SELECT ON ALL TABLES IN SCHEMA cfg TO arm_ai_ro;
REVOKE INSERT, UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER
  ON ALL TABLES IN SCHEMA cfg FROM arm_ai_ro;

--    Schema 'ops': operational (reserved, may be empty).
GRANT USAGE ON SCHEMA ops TO arm_ai_ro;
GRANT SELECT ON ALL TABLES IN SCHEMA ops TO arm_ai_ro;
REVOKE INSERT, UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER
  ON ALL TABLES IN SCHEMA ops FROM arm_ai_ro;

-- 5. Future tables: grant SELECT automatically via ALTER DEFAULT PRIVILEGES.
--    IMPORTANT: ALTER DEFAULT PRIVILEGES records the grant for the role that
--    CREATES tables. poncho-oz downloaders connect as some role (arm_ai_ro on
--    prod, or a dedicated loader role). Run the owner-discovery query below to
--    find the real owners, then fill in the blocks.
--
--    Example for arm_ai_ro as owner (repeat per schema and per owner):
--      ALTER DEFAULT PRIVILEGES FOR ROLE arm_ai_ro IN SCHEMA raw
--        GRANT SELECT ON TABLES TO arm_ai_ro;
--    If loaders run as a different role (e.g. poncho_oz_dl), also add:
--      ALTER DEFAULT PRIVILEGES FOR ROLE poncho_oz_dl IN SCHEMA raw
--        GRANT SELECT ON TABLES TO arm_ai_ro;

-- 6. Residual risk: SECURITY DEFINER functions callable by PUBLIC could still
--    write. We do NOT blanket-REVOKE EXECUTE — audit writers individually.

-- Owner-discovery query (run before filling in §5):
--   SELECT schemaname, tableowner, count(*) AS tables
--   FROM pg_tables
--   WHERE schemaname IN ('raw', 'analytics', 'recs', 'cfg', 'ops')
--   GROUP BY 1, 2
--   ORDER BY 1, 2;

-- Verification (run after):
--   SELECT rolname, rolconnlimit FROM pg_roles WHERE rolname='arm_ai_ro';
--   \dp raw.*