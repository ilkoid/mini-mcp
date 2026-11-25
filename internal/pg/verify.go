// Package pg — database verification helpers.
//
// VerifyDatabase defends against silent misconfiguration: if PGDATABASE is set
// in the environment (or the DSN host:port resolves to a different instance),
// a forgotten --database flag would quietly connect to the wrong database.
// Comparing current_database() with the expected name right after connect
// catches this before any query runs. The pattern is borrowed from poncho-oz
// (VerifyDatabase precondition — see poncho-oz docs/development.md §2.3).
package pg

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// VerifyDatabase checks that the connected database matches expected.
// Must be called after NewPool and before any application query. Returns nil
// on match, or an error naming both the connected and expected databases.
func VerifyDatabase(ctx context.Context, pool *pgxpool.Pool, expected string) error {
	res, err := RunReadOnly(ctx, pool, "SELECT current_database() AS db", nil)
	if err != nil {
		return fmt.Errorf("verify database: %w", err)
	}
	if res.RowCount != 1 || len(res.Rows) != 1 || len(res.Rows[0]) != 1 {
		return fmt.Errorf("verify database: unexpected result from current_database()")
	}
	actual, ok := res.Rows[0][0].(string)
	if !ok {
		return fmt.Errorf("verify database: current_database() did not return a string")
	}
	if actual != expected {
		return fmt.Errorf("verify database: connected to %q, expected %q — check --database, PGDATABASE env, and host:port", actual, expected)
	}
	return nil
}