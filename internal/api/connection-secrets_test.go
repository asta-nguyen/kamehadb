package api

import (
	"context"
	"errors"
	"path/filepath"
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

	newHost, typed, empty, typedConn := "db2.local", "typed-password", "", "mongodb://typed@h/db"
	cases := []struct {
		name string
		id   string
		in   store.ProfileInput
		want func(engines.ConnProfile) bool
	}{
		{
			"omitted password uses saved", sqlProfile.ID,
			store.ProfileInput{Kind: &kind, Host: &newHost, Username: &user},
			func(cp engines.ConnProfile) bool {
				return cp.Password == password && cp.HasPassword && cp.Host == newHost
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
