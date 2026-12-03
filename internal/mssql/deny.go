// deny.go — table-level deny-list: tables that agents must never read.
//
// Purpose (2026-12-03, arm-ai): some source tables carry payroll / HR data
// (1C UT11, extension "pt_"). The contour owner decided that NO agent reads
// them — not the contour owner, not the finance accounts: a human reads salary
// in 1C reports, agents do not.
//
// Enforcement points:
//   - every statement is checked BEFORE it reaches the server (RunReadOnly);
//   - string bind arguments are checked too (describe_table passes the table
//     name as a parameter, not as SQL text);
//   - list_tables filters denied names out of the result set.
//
// Matching is a case-insensitive substring test of the table identifier in the
// statement text. That is deliberately coarse but strict: it catches
// "[UT11].[dbo].[_AccumRg39697]", aliases and subqueries alike, and the
// precheck already forbids dynamic SQL (EXEC/DECLARE) that could hide a name.
// The identifier list is short and numeric-suffixed, so false positives are
// not a practical concern.
package mssql

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// DeniedTables is the process-wide list of denied table identifiers.
// nil or empty = no deny-list configured (unit tests default).
var DeniedTables []string

// LoadDeniedTables reads a deny-list file: one table identifier per line,
// blank lines and lines starting with '#' are ignored. An empty file is a
// valid (but useless) deny-list — callers that require the policy use
// DenyListRequired to decide.
func LoadDeniedTables(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read deny-list: %w", err)
	}
	defer f.Close()

	var denied []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		denied = append(denied, line)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read deny-list: %w", err)
	}
	return denied, nil
}

// IsDeniedTable reports whether the table identifier is on the deny-list
// (case-insensitive, exact match of the identifier itself).
func IsDeniedTable(name string) bool {
	for _, t := range DeniedTables {
		if strings.EqualFold(t, name) {
			return true
		}
	}
	return false
}

// CheckDeniedTables refuses a statement that mentions a denied table, either
// in the SQL text or in a string bind argument. It runs BEFORE the statement
// is sent to the server, so the rows never leave the database.
func CheckDeniedTables(sql string, args []any) error {
	if len(DeniedTables) == 0 {
		return nil
	}
	lowerSQL := strings.ToLower(sql)
	for _, t := range DeniedTables {
		if strings.Contains(lowerSQL, strings.ToLower(t)) {
			return deniedTableError(t)
		}
	}
	for _, a := range args {
		s, ok := a.(string)
		if !ok {
			continue
		}
		lowerArg := strings.ToLower(s)
		for _, t := range DeniedTables {
			// Containment, not equality: describe_table passes a
			// schema-qualified name ("dbo._AccumRg39697") as a bind arg.
			if strings.Contains(lowerArg, strings.ToLower(t)) {
				return deniedTableError(t)
			}
		}
	}
	return nil
}

// FilterDeniedRows removes rows whose value in the given column matches a
// denied table identifier (used by list_tables to hide the metadata itself).
func FilterDeniedRows(rows [][]any, column int) [][]any {
	if len(DeniedTables) == 0 || column < 0 {
		return rows
	}
	out := make([][]any, 0, len(rows))
	for _, row := range rows {
		denied := false
		if column < len(row) {
			if s, ok := row[column].(string); ok && IsDeniedTable(s) {
				denied = true
			}
		}
		if !denied {
			out = append(out, row)
		}
	}
	return out
}

func deniedTableError(table string) error {
	return fmt.Errorf("table %q is blocked by the access policy of this server: payroll and HR tables are closed to agents (the contour owner reads salary in 1C reports). Ask the contour owner for a sanitized extract instead of querying the base table", table)
}
