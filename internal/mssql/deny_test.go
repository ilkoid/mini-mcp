package mssql

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func withDenied(t *testing.T, tables ...string) {
	t.Helper()
	prev := DeniedTables
	DeniedTables = tables
	t.Cleanup(func() { DeniedTables = prev })
}

func TestLoadDeniedTables(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "deny.txt")
	content := "# comment\n\n_AccumRg39697\n  _Document39575_VT39640  \n# trailing comment\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, err := LoadDeniedTables(path)
	if err != nil {
		t.Fatalf("LoadDeniedTables: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d entries (%v), want 2", len(got), got)
	}
	if got[0] != "_AccumRg39697" || got[1] != "_Document39575_VT39640" {
		t.Fatalf("unexpected entries: %v", got)
	}
}

func TestLoadDeniedTablesMissingFile(t *testing.T) {
	if _, err := LoadDeniedTables(filepath.Join(t.TempDir(), "nope.txt")); err == nil {
		t.Fatal("expected an error for a missing deny-list file")
	}
}

func TestCheckDeniedTables(t *testing.T) {
	withDenied(t, "_AccumRg39697", "_Document39575_VT39640")

	cases := []struct {
		name    string
		sql     string
		args    []any
		wantErr bool
	}{
		{"clean select", "SELECT COUNT(*) FROM dbo._Document39575", nil, false},
		{"direct hit", "SELECT * FROM _AccumRg39697", nil, true},
		{"case-insensitive", "select * from _accumrg39697", nil, true},
		{"three-part name", "SELECT * FROM [UT11].[dbo].[_AccumRg39697]", nil, true},
		{"subquery", "SELECT * FROM (SELECT * FROM _AccumRg39697) t", nil, true},
		{"join", "SELECT * FROM dbo._Document39573 a JOIN _AccumRg39697 b ON 1=1", nil, true},
		{"arg hit", "SELECT * FROM sys.objects WHERE name = @p1", []any{"_AccumRg39697"}, true},
		{"schema-qualified arg hit", "SELECT * FROM sys.objects WHERE name = @p1", []any{"dbo._Document39575_VT39640"}, true},
		{"clean arg", "SELECT * FROM sys.objects WHERE name = @p1", []any{"_Document39574"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckDeniedTables(tc.sql, tc.args)
			if tc.wantErr && err == nil {
				t.Fatalf("expected a denial for %q", tc.sql)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected denial for %q: %v", tc.sql, err)
			}
		})
	}
}

func TestCheckDeniedTablesEmptyList(t *testing.T) {
	withDenied(t)
	if err := CheckDeniedTables("SELECT * FROM _AccumRg39697", nil); err != nil {
		t.Fatalf("empty deny-list must not deny: %v", err)
	}
}

func TestFilterDeniedRows(t *testing.T) {
	withDenied(t, "_AccumRg39697")
	rows := [][]any{
		{"dbo", "_AccumRg39697", "BASE TABLE"},
		{"dbo", "_Document39573", "BASE TABLE"},
	}
	got := FilterDeniedRows(rows, 1)
	if len(got) != 1 || got[0][1] != "_Document39573" {
		t.Fatalf("unexpected filtered rows: %v", got)
	}
}

func TestIsDeniedTable(t *testing.T) {
	withDenied(t, "_AccumRg39697")
	if !IsDeniedTable("_accumrg39697") {
		t.Fatal("expected a case-insensitive match")
	}
	if IsDeniedTable("_Document39573") {
		t.Fatal("unexpected match")
	}
}

func TestReloadDenyListIfChanged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "deny.txt")
	if err := os.WriteFile(path, []byte("_OldTable\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	prevPath := DenyListPath
	prevTables := DeniedTables
	DenyListPath = path
	t.Cleanup(func() {
		DenyListPath = prevPath
		DeniedTables = prevTables
		denyMu.Lock()
		denyLoadOnce = false
		denyMu.Unlock()
	})

	ReloadDenyListIfChanged()
	if !IsDeniedTable("_OldTable") {
		t.Fatal("expected the initial list to be loaded")
	}
	if err := CheckDeniedTables("SELECT * FROM _OldTable", nil); err == nil {
		t.Fatal("expected the initial list to deny the table")
	}

	// The policy changes on disk: the NEXT check must see it, without a restart.
	if err := os.WriteFile(path, []byte("_OldTable\n_NewTable\n"), 0o600); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	// ModTime granularity can hide a fast rewrite - force a distinct stamp.
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	if err := CheckDeniedTables("SELECT * FROM _NewTable", nil); err == nil {
		t.Fatal("expected the reloaded list to deny the new table")
	}
	if err := CheckDeniedTables("SELECT * FROM _OldTable", nil); err == nil {
		t.Fatal("expected the reloaded list to keep denying the old table")
	}
}
