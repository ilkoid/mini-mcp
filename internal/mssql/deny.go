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
	"sync"
	"time"
)

// DeniedTables is the process-wide list of denied table identifiers.
// nil or empty = no deny-list configured (unit tests default).
var DeniedTables []string

// DenyListPath is the policy file the server reloads from disk. The policy is
// re-read whenever the file changes, so an updated deny-list takes effect for
// ALREADY RUNNING sessions instead of only after a restart (the file is the
// policy; a stale in-memory copy would silently keep serving tables that the
// owner has just closed).
var DenyListPath string

var (
	denyMu       sync.RWMutex
	denyModTime  time.Time
	denyModSize  int64
	denyLoadOnce bool
)

// ReloadDenyListIfChanged re-reads the policy file when it changed on disk and
// swaps the in-memory list. Best effort: a failed read keeps the previous
// list (fail-secure: the process does not silently drop the protection).
func ReloadDenyListIfChanged() {
	if DenyListPath == "" {
		return
	}
	info, err := os.Stat(DenyListPath)
	if err != nil {
		return
	}
	denyMu.RLock()
	unchanged := denyLoadOnce && info.ModTime().Equal(denyModTime) && info.Size() == denyModSize
	denyMu.RUnlock()
	if unchanged {
		return
	}
	tables, err := LoadDeniedTables(DenyListPath)
	if err != nil {
		return
	}
	denyMu.Lock()
	DeniedTables = tables
	denyModTime = info.ModTime()
	denyModSize = info.Size()
	denyLoadOnce = true
	denyMu.Unlock()
}

// snapshot returns the current deny-list under the lock.
func snapshot() []string {
	denyMu.RLock()
	defer denyMu.RUnlock()
	out := make([]string, len(DeniedTables))
	copy(out, DeniedTables)
	return out
}

// DeniedCount returns the size of the current deny-list.
func DeniedCount() int {
	denyMu.RLock()
	defer denyMu.RUnlock()
	return len(DeniedTables)
}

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
	for _, t := range snapshot() {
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
	ReloadDenyListIfChanged()
	tables := snapshot()
	if len(tables) == 0 {
		return nil
	}
	lowerSQL := strings.ToLower(sql)
	for _, t := range tables {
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
		for _, t := range tables {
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
	tables := snapshot()
	if len(tables) == 0 || column < 0 {
		return rows
	}
	out := make([][]any, 0, len(rows))
	for _, row := range rows {
		denied := false
		if column < len(row) {
			if s, ok := row[column].(string); ok {
				for _, t := range tables {
					if strings.EqualFold(s, t) {
						denied = true
						break
					}
				}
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
