package api

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asta-nguyen/kamehadb/dbcore"
	"github.com/asta-nguyen/kamehadb/dbcore/engines"
	"github.com/asta-nguyen/kamehadb/internal/database"
	"github.com/asta-nguyen/kamehadb/internal/maintenance"
	"github.com/asta-nguyen/kamehadb/internal/store"
)

func openMaintenanceTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "kamehadb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// A restore rewrites the whole database, so a read-only profile refuses it
// before any tool runs or any file is touched. (Why)
func TestPostgresRestoreRefusedForReadOnlyProfile(t *testing.T) {
	st := openMaintenanceTestStore(t)
	name, kind, host, db, user, password := "pg", engines.KindPostgres, "db.local", "app", "app", "pw"
	readOnly := true
	p, err := st.CreateProfile(store.ProfileInput{
		Name: &name, Kind: &kind, Host: &host, Database: &db, Username: &user, Password: &password, ReadOnly: &readOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewMaintenanceService(st, nil)
	_, err = svc.StartPostgresRestore(maintenance.StartRestoreRequest{ConnectionID: p.ID, InputPath: "/tmp/backup.dump"})
	if !errors.Is(err, maintenance.ErrReadOnlyRestore) {
		t.Fatalf("got %v, want ErrReadOnlyRestore", err)
	}
}

func TestFileRestoreRefusedForReadOnlyProfile(t *testing.T) {
	st := openMaintenanceTestStore(t)
	dir := t.TempDir()
	target := filepath.Join(dir, "app.db")
	backup := filepath.Join(dir, "backup.db")
	if err := os.WriteFile(target, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backup, []byte("backup"), 0o600); err != nil {
		t.Fatal(err)
	}
	name, kind := "lite", engines.KindSQLite
	readOnly := true
	p, err := st.CreateProfile(store.ProfileInput{Name: &name, Kind: &kind, FilePath: &target, ReadOnly: &readOnly})
	if err != nil {
		t.Fatal(err)
	}
	reg := dbcore.NewRegistry()
	svc := NewConnectionsService(st, &database.DB{Registry: reg, Manager: dbcore.NewManager(st, reg), Loader: st})
	if _, err := svc.RestoreFileDatabase(p.ID, backup); !errors.Is(err, maintenance.ErrReadOnlyRestore) {
		t.Fatalf("got %v, want ErrReadOnlyRestore", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "original" {
		t.Fatalf("database file changed to %q", got)
	}
}

func TestPsqlTerminalEnvIsReadOnlyForReadOnlyProfile(t *testing.T) {
	ro := (&maintenance.PostgresProfile{ReadOnly: true}).TerminalEnv()
	if !containsPrefix(ro, "PGOPTIONS=") || !strings.Contains(strings.Join(ro, " "), "default_transaction_read_only=on") {
		t.Fatalf("read-only env %v lacks read-only PGOPTIONS", ro)
	}
	if rw := (&maintenance.PostgresProfile{}).TerminalEnv(); containsPrefix(rw, "PGOPTIONS=") {
		t.Fatalf("writable env %v sets PGOPTIONS", rw)
	}
}

func containsPrefix(env []string, prefix string) bool {
	for _, v := range env {
		if strings.HasPrefix(v, prefix) {
			return true
		}
	}
	return false
}
