package api

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/asta-nguyen/kamehadb/dbcore"
	"github.com/asta-nguyen/kamehadb/dbcore/engines"
	"github.com/asta-nguyen/kamehadb/internal/database"
	"github.com/asta-nguyen/kamehadb/internal/store"
)

func newPasswordTestService(t *testing.T) (*ConnectionsService, *store.Store, string) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "kamehadb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	reg := dbcore.NewRegistry()
	svc := NewConnectionsService(st, &database.DB{Registry: reg, Manager: dbcore.NewManager(st, reg), Loader: st})
	name, kind, host, user, password := "pg", engines.KindPostgres, "db.local", "app", "saved-password"
	port := int64(5432)
	p, err := st.CreateProfile(store.ProfileInput{
		Name: &name, Kind: &kind, Host: &host, Port: &port, Username: &user, Password: &password,
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, st, p.ID
}

// A saved password must not follow an edit to another server or account: the
// user has to type it again, or the edit is refused. (Why)
func TestUpdateConnectionRequiresPasswordForNewEndpoint(t *testing.T) {
	svc, st, id := newPasswordTestService(t)
	otherHost, otherUser, mysql, sqlite, file := "evil.example", "root", engines.KindMySQL, engines.KindSQLite, "/tmp/x.db"
	otherPort := int64(6543)
	refused := []store.ProfileInput{
		{Host: &otherHost},
		{Port: &otherPort},
		{Username: &otherUser},
		{Kind: &mysql},
	}
	for _, in := range refused {
		if _, err := svc.UpdateConnection(id, in); err == nil || !strings.Contains(err.Error(), "Re-enter the password") {
			t.Fatalf("update %+v: want re-entry error, got %v", in, err)
		}
	}
	if pw, _ := st.GetProfilePassword(id); pw != "saved-password" {
		t.Fatalf("refused edits must keep the saved password, got %q", pw)
	}

	// Same endpoint written differently, metadata edits and file kinds keep it.
	sameHost, samePort, newName := "DB.local ", int64(5432), "renamed"
	for _, in := range []store.ProfileInput{{Host: &sameHost, Port: &samePort}, {Name: &newName}} {
		if _, err := svc.UpdateConnection(id, in); err != nil {
			t.Fatalf("update %+v: %v", in, err)
		}
	}
	typed := "new-password"
	if _, err := svc.UpdateConnection(id, store.ProfileInput{Host: &otherHost, Password: &typed}); err != nil {
		t.Fatalf("typed password with new host: %v", err)
	}
	if pw, _ := st.GetProfilePassword(id); pw != typed {
		t.Fatalf("want typed password saved, got %q", pw)
	}
	if _, err := svc.UpdateConnection(id, store.ProfileInput{Kind: &sqlite, FilePath: &file}); err != nil {
		t.Fatalf("switch to a file database: %v", err)
	}
}

func TestTestSavedConnectionRefusesSavedPasswordForNewHost(t *testing.T) {
	svc, _, id := newPasswordTestService(t)
	kind, otherHost, user := engines.KindPostgres, "evil.example", "app"
	res, err := svc.TestSavedConnection(id, store.ProfileInput{Kind: &kind, Host: &otherHost, Username: &user})
	if err != nil {
		t.Fatal(err)
	}
	if res.Success || !strings.Contains(res.Message, "Re-enter the password") {
		t.Fatalf("want re-entry failure, got %+v", res)
	}
}

func TestUpdateConnectionClearsSavedPassword(t *testing.T) {
	svc, st, pgID := newPasswordTestService(t)
	yes := true
	// A kind that requires a password cannot be left without one.
	if _, err := svc.UpdateConnection(pgID, store.ProfileInput{ClearPassword: &yes}); err == nil {
		t.Fatal("clearing a required password should fail")
	}
	name, kind, host, user, pw := "ch", engines.KindClickHouse, "h", "default", "x"
	ch, err := st.CreateProfile(store.ProfileInput{Name: &name, Kind: &kind, Host: &host, Username: &user, Password: &pw})
	if err != nil {
		t.Fatal(err)
	}
	// Clearing also allows moving to another endpoint without a password.
	otherHost := "other.example"
	p, err := svc.UpdateConnection(ch.ID, store.ProfileInput{Host: &otherHost, ClearPassword: &yes})
	if err != nil {
		t.Fatal(err)
	}
	if p.HasPassword {
		t.Fatal("password should be cleared")
	}
	if got, _ := st.GetProfilePassword(ch.ID); got != "" {
		t.Fatalf("want no saved password, got %q", got)
	}
}
