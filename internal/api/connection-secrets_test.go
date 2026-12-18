package api

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asta-nguyen/kamehadb/dbcore"
	"github.com/asta-nguyen/kamehadb/dbcore/engines"
	"github.com/asta-nguyen/kamehadb/internal/database"
	"github.com/asta-nguyen/kamehadb/internal/store"
)

// The webview no longer receives saved secrets, so testing an edited saved
// profile must fill an omitted password or connection string from the store,
// while values typed in the dialog still win. (Why)
func TestTestSavedConnectionUsesStoredSecrets(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "kamehadb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var probed []engines.ConnProfile
	reg := dbcore.NewRegistry()
	capture := func(_ context.Context, cfg dbcore.Config) (dbcore.Provider, error) {
		probed = append(probed, cfg)
		return nil, errors.New("probe captured")
	}
	for _, kind := range []string{engines.KindSQLServer, engines.KindMongoDB} {
		if err := reg.Register(kind, capture); err != nil {
			t.Fatal(err)
		}
	}
	svc := NewConnectionsService(st, &database.DB{Registry: reg, Manager: dbcore.NewManager(st, reg), Loader: st})

	name, kind, host, user, password := "mssql", engines.KindSQLServer, "db.local", "sa", "saved-password"
	sqlProfile, err := st.CreateProfile(store.ProfileInput{
		Name: &name, Kind: &kind, Host: &host, Username: &user, Password: &password,
	})
	if err != nil {
		t.Fatal(err)
	}
	mongoName, mongoKind, conn := "mongo", engines.KindMongoDB, "mongodb://u:saved@h/db"
	mongoProfile, err := st.CreateProfile(store.ProfileInput{Name: &mongoName, Kind: &mongoKind, ConnectionString: &conn})
	if err != nil {
		t.Fatal(err)
	}

	typed, empty, typedConn := "typed-password", "", "mongodb://typed@h/db"
	cases := []struct {
		name string
		id   string
		in   store.ProfileInput
		want func(engines.ConnProfile) bool
	}{
		{
			"omitted password uses saved", sqlProfile.ID,
			store.ProfileInput{Kind: &kind, Host: &host, Username: &user},
			func(cp engines.ConnProfile) bool {
				return cp.Password == password && cp.HasPassword && cp.Host == host
			},
		},
		{
			"empty password uses saved", sqlProfile.ID,
			store.ProfileInput{Kind: &kind, Host: &host, Username: &user, Password: &empty},
			func(cp engines.ConnProfile) bool { return cp.Password == password },
		},
		{
			"typed password wins", sqlProfile.ID,
			store.ProfileInput{Kind: &kind, Host: &host, Username: &user, Password: &typed},
			func(cp engines.ConnProfile) bool { return cp.Password == typed },
		},
		{
			"empty connection string uses saved", mongoProfile.ID,
			store.ProfileInput{Kind: &mongoKind, ConnectionString: &empty},
			func(cp engines.ConnProfile) bool { return cp.ConnectionString == conn },
		},
		{
			"typed connection string wins", mongoProfile.ID,
			store.ProfileInput{Kind: &mongoKind, ConnectionString: &typedConn},
			func(cp engines.ConnProfile) bool { return cp.ConnectionString == typedConn },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			probed = nil
			res, err := svc.TestSavedConnection(tc.id, tc.in)
			if err != nil {
				t.Fatal(err)
			}
			if res == nil || res.Success {
				t.Fatalf("result = %+v, want the captured probe failure", res)
			}
			if len(probed) != 1 || !tc.want(probed[0]) {
				t.Fatalf("probe got %+v", probed)
			}
		})
	}

	if _, err := svc.TestSavedConnection("missing", store.ProfileInput{Kind: &kind}); err == nil {
		t.Fatal("unknown profile should fail")
	}
}

// Switching a saved password profile to a kind that never uses the password
// field must test the typed values without reading the saved password, so a
// locked vault cannot block it, and driver errors that echo a URI must not
// carry its password back to the webview. (Why)
func TestTestSavedConnectionSkipsUnusedPasswordAndRedacts(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "kamehadb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var probed []engines.ConnProfile
	reg := dbcore.NewRegistry()
	if err := reg.Register(engines.KindMongoDB, func(_ context.Context, cfg dbcore.Config) (dbcore.Provider, error) {
		probed = append(probed, cfg)
		return nil, errors.New("dial " + cfg.ConnectionString + " password=hunter2: refused")
	}); err != nil {
		t.Fatal(err)
	}
	svc := NewConnectionsService(st, &database.DB{Registry: reg, Manager: dbcore.NewManager(st, reg), Loader: st})

	name, kind, host, user, password := "mssql", engines.KindSQLServer, "db.local", "sa", "saved-password"
	profile, err := st.CreateProfile(store.ProfileInput{
		Name: &name, Kind: &kind, Host: &host, Username: &user, Password: &password,
	})
	if err != nil {
		t.Fatal(err)
	}
	mongoKind, uri := engines.KindMongoDB, "mongodb://u:typed-secret@h/db"
	res, err := svc.TestSavedConnection(profile.ID, store.ProfileInput{Kind: &mongoKind, ConnectionString: &uri})
	if err != nil {
		t.Fatalf("test of a typed MongoDB URI failed on the saved SQL password: %v", err)
	}
	if len(probed) != 1 || probed[0].ConnectionString != uri || probed[0].Password != "" {
		t.Fatalf("probe got %+v, want the typed URI and no saved password", probed)
	}
	if res.Success || strings.Contains(res.Message, "typed-secret") || strings.Contains(res.Message, "hunter2") {
		t.Fatalf("message = %q, want a failure with credentials redacted", res.Message)
	}
}

// The AI index is invalidated again once the cached adapter is closed, so a
// build that started in between, on the old adapter, is not marked current.
func TestInvalidateConnectionRetiresAdapterBeforeOnRetired(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "kamehadb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	name, kind, file := "file", engines.KindSQLite, filepath.Join(t.TempDir(), "data.db")
	profile, err := st.CreateProfile(store.ProfileInput{Name: &name, Kind: &kind, FilePath: &file})
	if err != nil {
		t.Fatal(err)
	}
	db := testDB(t, st)
	svc := NewConnectionsService(st, db)
	if _, err := db.Get(context.Background(), profile.ID); err != nil {
		t.Fatal(err)
	}
	var order []string
	svc.onCacheClear = func(string) { order = append(order, "clear") }
	svc.onRetired = func(id string) {
		if db.Has(id) {
			t.Error("onRetired ran while later Gets could still get the old adapter")
		}
		order = append(order, "retired")
	}
	renamed := "renamed"
	if _, err := svc.UpdateConnection(profile.ID, store.ProfileInput{Name: &renamed}); err != nil {
		t.Fatal(err)
	}
	if len(order) != 2 || order[0] != "clear" || order[1] != "retired" {
		t.Fatalf("hooks ran %v, want clear then retired", order)
	}
}
