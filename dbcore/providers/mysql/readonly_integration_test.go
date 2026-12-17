package mysql

import (
	"context"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"

	mysqlDriver "github.com/go-sql-driver/mysql"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
)

// On a read-only connection the server itself must refuse writes to real
// tables, including ones hidden in a function call or a statement chain.
// MySQL's READ ONLY transactions still allow TEMPORARY tables, so the fixture
// uses a real table in the private schema and drops it afterwards.
func TestMySQLReadOnlyPathsRefuseWrites(t *testing.T) {
	dsn := os.Getenv("KAMEHADB_TEST_MYSQL_PREVIEW")
	if dsn == "" {
		t.Skip("set a private synthetic MySQL/MariaDB DSN")
	}
	config, err := mysqlDriver.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if config.Net != "tcp" || !strings.HasPrefix(config.DBName, "kamehadb_test_") {
		t.Fatal("fixture requires TCP and a private kamehadb_test_ schema")
	}
	host, portString, err := net.SplitHostPort(config.Addr)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseInt(portString, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(context.Background(), nativePreviewTimeout)
	defer stop()
	a, err := New(engines.ConnProfile{Kind: engines.KindMySQL, Host: host, Port: port, Database: config.DBName, Username: config.User, Password: config.Passwd})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.db.ExecContext(ctx, "CREATE TABLE ro_guard (id INT)"); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = a.db.ExecContext(context.Background(), "DROP TABLE IF EXISTS ro_guard") }()
	if _, err := a.db.ExecContext(ctx, "INSERT INTO ro_guard VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	writes := []string{
		"DELETE FROM ro_guard",
		"SELECT 1; COMMIT; DELETE FROM ro_guard",
		"UPDATE ro_guard SET id = 2",
	}
	for _, q := range writes {
		if _, err := a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: q}); err == nil {
			t.Errorf("RunQueryReadOnly accepted %q", q)
		}
		if _, err := a.RunQueryBounded(ctx, engines.BoundedQueryInput{Query: q, MaxRows: 10}); err == nil {
			t.Errorf("RunQueryBounded accepted %q", q)
		}
	}
	var n int
	if err := a.db.QueryRowContext(ctx, "SELECT count(*) FROM ro_guard WHERE id = 1").Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows changed: %d %v", n, err)
	}
	res, err := a.RunQueryReadOnly(ctx, engines.RunQueryInput{Query: "SELECT id FROM ro_guard"})
	if err != nil || res.RowCount != 1 {
		t.Fatalf("read failed: %v %+v", err, res)
	}
}
