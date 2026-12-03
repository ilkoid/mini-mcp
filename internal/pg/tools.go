// Package pg — MCP tool definitions for mcp-pg-readonly.
//
// Three read-only tools (design §5), each carrying the mandatory annotation
// set {readOnlyHint:true, destructiveHint:false, idempotentHint:true}. The
// destructiveHint is a *bool specifically so an explicit "false" survives
// JSON marshalling (a plain bool:false with omitempty would be dropped) — this
// matters because the ZCode plan-mode predicate is `isMcp && !destructive`.
package pg

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ptr returns a pointer to v — used so destructiveHint/OpenWorldHint (*bool
// fields with omitempty) serialize their explicit value on the wire.
func ptr[T any](v T) *T { return &v }

// readOnlyAnnotations is the shared annotation block for every tool. See §5.0.
var readOnlyAnnotations = &mcp.ToolAnnotations{
	ReadOnlyHint:    true,
	DestructiveHint: ptr(false), // explicit false on the wire (plan-mode !destructive)
	IdempotentHint:  true,
	OpenWorldHint:   ptr(false), // closed world: just our PG database
}

// queryInput is the input for pg_readonly_query (inputSchema is inferred).
type queryInput struct {
	SQL  string        `json:"sql" jsonschema:"the SQL statement to execute. Prefer $1,$2 placeholders for values."`
	Args []interface{} `json:"args,omitempty" jsonschema:"bind values for $1,$2,... placeholders"`
}

// listTablesInput is the input for pg_list_tables.
type listTablesInput struct {
	Schema  string `json:"schema,omitempty" jsonschema:"schema name (default: public)"`
	Pattern string `json:"pattern,omitempty" jsonschema:"LIKE pattern for table names (default: %)"`
}

// describeTableInput is the input for pg_describe_table.
type describeTableInput struct {
	Schema string `json:"schema,omitempty" jsonschema:"optional schema; a schema-qualified table name (schema.table) takes precedence"`
	Table  string `json:"table" jsonschema:"table name to describe; may be schema-qualified (e.g. raw.ozon_product)"`
}

// prodDatabaseSuffix is what marks a database name as production
// (*_prod, case-insensitive).
const prodDatabaseSuffix = "_prod"

// isProdDatabase reports whether a database name looks like production. Two
// MCP entries on this host run the SAME binary against the SAME host:port and
// differ ONLY by database name (`pg-anon` → wb_data_prod,
// `pg-anon-test` → wb_data_test), so the name is the only signal the agent
// has. Anything that is not *_prod (e.g. *_test) is treated as non-prod.
func isProdDatabase(database string) bool {
	return strings.HasSuffix(toLowerASCII(database), prodDatabaseSuffix)
}

// queryDescriptionFmt is the _readonly_query description. Substitutions, in
// order: the production-warning prefix ("" or the PRODUCTION marker), the
// database name, host, port, role, role, extra context ("" or a DB-specific
// sentence about schemas/layers/conventions, always empty for the plain PG
// server), password-env name. Render it via buildQueryDescription rather than
// calling fmt.Sprintf by hand — the arg list is positional.
//
// The role and the password-env name are interpolated from --user /
// --password-env so the psql-bypass hint always matches the role this entry
// actually runs as (mcp_ro locally, e.g. arm_ai_ro on the ARM_AI prod
// instance). Never hardcode a role/env name here — a wrong hint sends the
// agent after credentials that don't exist on that host.
const queryDescriptionFmt = "%sRead-only SQL against PostgreSQL database %s on %s:%s (role %s, READ ONLY transaction).%s Returns JSON {columns, row_count, truncated, notice, rows}. Caps: 4000 rows / 48KB; for full result sets paginate with LIMIT/OFFSET and repeat. int8/numeric values (count(*), sum/avg/round results) arrive as JSON STRINGS to preserve precision — cast ::int or ::float8 in SQL when you need a JSON number (never cast IDs like nm_id to float). Prefer aggregates (GROUP BY / windows) over raw dumps of large fact tables (e.g. sales). Use $1,$2 placeholders for values. Output is ANONYMIZED: sensitive keywords are replaced with aliases by the server (this is not configurable from your side); when filtering (WHERE/JOIN), use the ALIAS values you saw in previous results — they are translated back transparently; for text equality on anonymized values prefer ILIKE over '=' (the restored keyword spelling may differ in case from the stored value, and PostgreSQL '=' is case-sensitive and would silently return 0 rows). String-extraction, hash and length functions (left/right/substring/split_part/md5/sha*/encode/length/strpos/…) are BLOCKED by the anonymization guard — they can leak derivatives of sensitive values; select the column itself or use aggregates instead. Partial LIKE/ILIKE patterns (like '%%frag%%') are NOT translated and may behave unexpectedly — prefer full-value filters (a pattern containing the whole alias works). The same visible alias may legitimately appear as two GROUP BY rows (two data eras of stored values), and full-literal equality/pattern filters on an alias are auto-expanded to all stored spellings when configured. For heavier read-only analytics (beyond these caps or near the timeout), run psql directly with the SAME read-only role (%s, PGPASSWORD=$%s — NEVER the admin password) and set your own statement_timeout there; the role is SELECT-only, so this stays safe."

// prodMarker leads the description of a production database. It is deliberately
// the first thing in the text: the agent must be able to tell prod from test at
// a glance, before it reads anything else.
const prodMarker = "⚠ PRODUCTION database — "

// buildQueryDescription renders queryDescriptionFmt for one server entry.
// database comes from --database (or PGDATABASE), host/port from PGHOST/PGPORT
// — the CONFIGURED address, deliberately not inet_server_addr(), which behind
// the docker/NAT boundary reports the container's internal IP (172.17.0.2) and
// is useless to an agent that wants to run psql itself. extra is a DB-specific
// sentence (schemas, layers, naming conventions) injected after the role; empty
// for the plain PG server.
func buildQueryDescription(role, pwdEnv, database, host, port, extra string) string {
	prod := ""
	if isProdDatabase(database) {
		prod = prodMarker
	}
	if extra != "" && !strings.HasPrefix(extra, " ") {
		extra = " " + extra
	}
	return fmt.Sprintf(queryDescriptionFmt, prod, database, host, port, role, extra, role, pwdEnv)
}

// toolErr builds the standard error result. Error text is masked: DB error
// messages happily echo values (duplicate-key details, conversion errors) and
// must not leak keywords into the session.
func toolErr(err error) (*mcp.CallToolResult, any, error) {
	var r mcp.CallToolResult
	r.SetError(Anonymizer.ApplyErr(err))
	return &r, nil, nil
}

// RegisterTools wires the three read-only tools onto the server.
// role/pwdEnv/database/host/port feed the _readonly_query description (see
// buildQueryDescription) so the agent sees WHICH database its tools hit.
// toolPrefix names the tools (e.g. "pg" → pg_readonly_query; "ozon" →
// ozon_readonly_query). defaultSchema is the schema default for list_tables
// ("" = all schemas). extra is injected into the query tool description as
// DB-specific context (schema/layer conventions — empty for the plain PG
// server).
func RegisterTools(s *mcp.Server, pool *pgxpool.Pool, role, pwdEnv, database, host, port, toolPrefix, defaultSchema, extra string) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        toolPrefix + "_readonly_query",
		Title:       "Read-only SQL query",
		Description: buildQueryDescription(role, pwdEnv, database, host, port, extra),
		Annotations: readOnlyAnnotations,
	}, func(ctx context.Context, req *mcp.CallToolRequest, in queryInput) (*mcp.CallToolResult, any, error) {
		args := make([]any, len(in.Args))
		for i, a := range in.Args {
			args[i] = a
		}
		res, err := RunReadOnly(ctx, pool, in.SQL, args)
		if err != nil {
			// Surface tool errors inside Content with IsError=true (MCP spec),
			// not as a protocol error — so the LLM can self-correct.
			return toolErr(err)
		}
		return resultJSON(res)
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        toolPrefix + "_list_tables",
		Title:       "List tables",
		Description: "List tables in a PostgreSQL schema (defaults to public). Returns {columns, rows, row_count, truncated, notice} with one row per table: schema, name, type (BASE TABLE / VIEW / ...).",
		Annotations: readOnlyAnnotations,
	}, func(ctx context.Context, req *mcp.CallToolRequest, in listTablesInput) (*mcp.CallToolResult, any, error) {
		schema := in.Schema
		if schema == "" {
			schema = defaultSchema
		}
		pattern := in.Pattern
		if pattern == "" {
			pattern = "%"
		}
		// When defaultSchema is "", list all schemas (schema-qualified DB
		// like poncho-oz with layered schemas). Schema names are masked.
		var sql string
		var args []any
		if schema != "" {
			sql = `SELECT table_schema AS schema, table_name AS name, table_type AS type
			       FROM information_schema.tables
			       WHERE table_schema = $1 AND table_name LIKE $2
			       ORDER BY table_name`
			args = []any{schema, pattern}
		} else {
			sql = `SELECT table_schema AS schema, table_name AS name, table_type AS type
			       FROM information_schema.tables
			       WHERE table_schema NOT IN ('pg_catalog', 'information_schema')
			         AND table_name LIKE $1
			       ORDER BY table_schema, table_name`
			args = []any{pattern}
		}
		res, err := RunReadOnly(ctx, pool, sql, args)
		if err != nil {
			return toolErr(err)
		}
		return resultJSON(res)
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        toolPrefix + "_describe_table",
		Title:       "Describe table",
		Description: "Describe a PostgreSQL table: columns (name, type, nullable, default), primary/unique constraints, and indexes. Returns an object {schema, table, columns, constraints, indexes}.",
		Annotations: readOnlyAnnotations,
	}, func(ctx context.Context, req *mcp.CallToolRequest, in describeTableInput) (*mcp.CallToolResult, any, error) {
		if in.Table == "" {
			return toolErr(fmt.Errorf("table is required"))
		}
		schema, table := resolveDescribeTarget(in.Schema, in.Table, defaultSchema)
		if schema == "" {
			// Layered servers pass defaultSchema="" (all schemas): resolve an
			// unqualified name through the catalog so the agent can pass the
			// exact table name ozon_list_tables just showed it.
			var lerr error
			schema, lerr = lookupTableSchema(ctx, pool, table)
			if lerr != nil {
				return toolErr(fmt.Errorf("%v (use %s_list_tables to discover tables)", lerr, toolPrefix))
			}
		}
		out, err := DescribeTable(ctx, pool, schema, table)
		if err != nil {
			// DescribeTable doesn't know the tool prefix; rewrap so the
			// discovery hint names the right tool for this server.
			return toolErr(fmt.Errorf("%v (use %s_list_tables to discover tables)", err, toolPrefix))
		}
		b, err := json.Marshal(out)
		if err != nil {
			return toolErr(err)
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: string(b)}},
		}, nil, nil
	})
}

// resultJSON marshals a *Result into a CallToolResult with a single text
// content block carrying the JSON envelope.
func resultJSON(res *Result) (*mcp.CallToolResult, any, error) {
	b, err := json.Marshal(res)
	if err != nil {
		var r mcp.CallToolResult
		r.SetError(err)
		return &r, nil, nil
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(b)}},
	}, nil, nil
}

// describeOutput is the structured shape of pg_describe_table's JSON.
type describeOutput struct {
	Schema      string        `json:"schema"`
	Table       string        `json:"table"`
	Columns     []tableColumn `json:"columns"`
	Constraints []tableConstr `json:"constraints,omitempty"`
	Indexes     []tableIndex  `json:"indexes,omitempty"`
}

type tableColumn struct {
	Name          string `json:"name"`
	DataType      string `json:"data_type"`
	IsNullable    bool   `json:"is_nullable"`
	ColumnDefault string `json:"column_default,omitempty"`
}

type tableConstr struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"` // PRIMARY KEY, UNIQUE, ...
	Columns []string `json:"columns"`
}

type tableIndex struct {
	Name   string `json:"name"`
	Unique bool   `json:"unique"`
	Def    string `json:"definition"`
}

// resolveDescribeTarget applies describe_table's schema policy (issue #1):
// a schema-qualified table name (schema.table) wins over the schema
// argument, an explicit schema argument wins over the server default, and
// the default comes from RegisterTools's defaultSchema ("public" for the
// flat WB server, "" = all schemas for layered servers like Ozon). An empty
// result schema tells the caller to resolve the name via lookupTableSchema.
func resolveDescribeTarget(schemaArg, tableArg, defaultSchema string) (schema, table string) {
	if before, after, ok := strings.Cut(tableArg, "."); ok && before != "" && after != "" {
		return before, after
	}
	if schemaArg != "" {
		return schemaArg, tableArg
	}
	return defaultSchema, tableArg
}

// lookupTableSchema resolves an unqualified table name across non-system
// schemas: exactly one match → its schema; zero → a not-found error; more
// than one → an ambiguity error listing the candidates (the caller then
// qualifies the name). Only schemas the role can see are returned — the
// catalog is permission-aware, so this doubles as an existence check.
func lookupTableSchema(ctx context.Context, pool *pgxpool.Pool, table string) (string, error) {
	res, err := RunReadOnly(ctx, pool, `
		SELECT table_schema FROM information_schema.tables
		WHERE table_name = $1
		  AND table_schema NOT IN ('pg_catalog', 'information_schema')
		ORDER BY 1`, []any{table})
	if err != nil {
		return "", fmt.Errorf("schema lookup: %w", err)
	}
	var schemas []string
	for _, row := range res.Rows {
		if len(row) > 0 {
			if s, ok := row[0].(string); ok {
				schemas = append(schemas, s)
			}
		}
	}
	switch len(schemas) {
	case 1:
		return schemas[0], nil
	case 0:
		return "", fmt.Errorf("table %q not found in any schema", table)
	default:
		return "", fmt.Errorf("table name %q is ambiguous: exists in schemas %s — qualify it as schema.table", table, strings.Join(schemas, ", "))
	}
}

// DescribeTable runs the three small catalog queries that back
// pg_describe_table. Each runs in its own read-only transaction (they're
// independent), so a failure in one still leaves the others readable.
func DescribeTable(ctx context.Context, pool *pgxpool.Pool, schema, table string) (*describeOutput, error) {
	out := &describeOutput{Schema: Anonymizer.Apply(schema), Table: Anonymizer.Apply(table)}

	colRes, err := RunReadOnly(ctx, pool, `
		SELECT column_name, data_type,
		       (is_nullable = 'YES'),
		       column_default::text
		FROM information_schema.columns
		WHERE table_schema = $1 AND table_name = $2
		ORDER BY ordinal_position`, []any{schema, table})
	if err != nil {
		return nil, fmt.Errorf("columns: %w", err)
	}
	if colRes.RowCount == 0 {
		// PG tables always have ≥1 column; zero rows here means the table
		// doesn't exist (or isn't visible to the role). The discovery hint is
		// appended by the caller, which knows the tool prefix.
		return nil, fmt.Errorf("table %q not found in schema %q", table, schema)
	}
	for _, row := range colRes.Rows {
		c := tableColumn{}
		if len(row) > 0 {
			if s, ok := row[0].(string); ok {
				c.Name = s
			} else if rm, ok := row[0].(json.RawMessage); ok {
				_ = json.Unmarshal(rm, &c.Name)
			}
		}
		if len(row) > 1 {
			if s, ok := row[1].(string); ok {
				c.DataType = s
			} else if rm, ok := row[1].(json.RawMessage); ok {
				_ = json.Unmarshal(rm, &c.DataType)
			}
		}
		if len(row) > 2 {
			if b, ok := row[2].(bool); ok {
				c.IsNullable = b
			}
		}
		if len(row) > 3 {
			if s, ok := row[3].(string); ok {
				c.ColumnDefault = s
			} else if rm, ok := row[3].(json.RawMessage); ok {
				_ = json.Unmarshal(rm, &c.ColumnDefault)
			}
		}
		out.Columns = append(out.Columns, c)
	}

	conRes, err := RunReadOnly(ctx, pool, `
		SELECT tc.constraint_name, tc.constraint_type,
		       string_agg(kcu.column_name, ',' ORDER BY kcu.ordinal_position)
		FROM information_schema.table_constraints tc
		JOIN information_schema.key_column_usage kcu
		  ON tc.constraint_name = kcu.constraint_name
		 AND tc.table_schema = kcu.table_schema
		WHERE tc.table_schema = $1 AND tc.table_name = $2
		  AND tc.constraint_type IN ('PRIMARY KEY', 'UNIQUE')
		GROUP BY tc.constraint_name, tc.constraint_type`, []any{schema, table})
	if err != nil {
		return nil, fmt.Errorf("constraints: %w", err)
	}
	for _, row := range conRes.Rows {
		var c tableConstr
		if len(row) > 0 {
			if s, ok := row[0].(string); ok {
				c.Name = s
			} else if rm, ok := row[0].(json.RawMessage); ok {
				_ = json.Unmarshal(rm, &c.Name)
			}
		}
		if len(row) > 1 {
			if s, ok := row[1].(string); ok {
				c.Type = s
			} else if rm, ok := row[1].(json.RawMessage); ok {
				_ = json.Unmarshal(rm, &c.Type)
			}
		}
		if len(row) > 2 {
			if s, ok := row[2].(string); ok {
				c.Columns = splitCSV(s)
			} else if rm, ok := row[2].(json.RawMessage); ok {
				var s string
				_ = json.Unmarshal(rm, &s)
				c.Columns = splitCSV(s)
			}
		}
		out.Constraints = append(out.Constraints, c)
	}

	idxRes, err := RunReadOnly(ctx, pool, `
		SELECT indexname, indexdef
		FROM pg_indexes
		WHERE schemaname = $1 AND tablename = $2
		ORDER BY indexname`, []any{schema, table})
	if err != nil {
		return nil, fmt.Errorf("indexes: %w", err)
	}
	for _, row := range idxRes.Rows {
		var idx tableIndex
		if len(row) > 0 {
			if s, ok := row[0].(string); ok {
				idx.Name = s
			} else if rm, ok := row[0].(json.RawMessage); ok {
				_ = json.Unmarshal(rm, &idx.Name)
			}
		}
		if len(row) > 1 {
			if s, ok := row[1].(string); ok {
				idx.Def = s
				idx.Unique = containsCI(s, "UNIQUE")
			} else if rm, ok := row[1].(json.RawMessage); ok {
				var s string
				_ = json.Unmarshal(rm, &s)
				idx.Def = s
				idx.Unique = containsCI(s, "UNIQUE")
			}
		}
		out.Indexes = append(out.Indexes, idx)
	}

	return out, nil
}

func splitCSV(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	for _, p := range splitOnComma(s) {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func splitOnComma(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == ',' {
			out = append(out, cur)
			cur = ""
			continue
		}
		cur += string(r)
	}
	out = append(out, cur)
	return out
}

func containsCI(s, sub string) bool {
	return indexOfCI(s, sub) >= 0
}

func indexOfCI(s, sub string) int {
	if len(sub) == 0 {
		return 0
	}
	ls := toLowerASCII(s)
	lsub := toLowerASCII(sub)
	for i := 0; i+len(lsub) <= len(ls); i++ {
		if ls[i:i+len(lsub)] == lsub {
			return i
		}
	}
	return -1
}

func toLowerASCII(s string) string {
	b := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b[i] = c
	}
	return string(b)
}
