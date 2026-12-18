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

const statsFixtureRows = 10000

// GetTableStats must report the information_schema estimate without
// scanning the table, read live InnoDB statistics rather than the day-long
// information_schema cache, and hand its connection back with the default
// cache setting.
func TestMySQLTableStatsUseLiveEstimate(t *testing.T) {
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
	// One connection, so the session check below reads the connection the
	// stats call used.
	a.db.SetMaxOpenConns(1)
	if _, err := a.db.ExecContext(ctx, "CREATE TABLE stats_guard (id INT PRIMARY KEY AUTO_INCREMENT, payload VARCHAR(200))"); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = a.db.ExecContext(context.Background(), "DROP TABLE IF EXISTS stats_guard") }()
	// Reading the cached statistics now stores the empty table's figures in
	// the information_schema cache, which a stale read would return below.
	if _, err := a.db.ExecContext(ctx, "SELECT table_rows FROM information_schema.TABLES WHERE table_schema = DATABASE() AND table_name = 'stats_guard'"); err != nil {
		t.Fatal(err)
	}
	// Four cross-joined digit tables give statsFixtureRows rows on MySQL and
	// MariaDB alike, without either's recursion limit.
	digits := "(SELECT 0 AS d UNION ALL SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4 UNION ALL SELECT 5 UNION ALL SELECT 6 UNION ALL SELECT 7 UNION ALL SELECT 8 UNION ALL SELECT 9)"
	load := "INSERT INTO stats_guard (payload) SELECT REPEAT('x', 200) FROM " + digits + " a, " + digits + " b, " + digits + " c, " + digits + " d"
	// No ANALYZE TABLE: it would refresh the cache too and hide a stale read.
	if _, err := a.db.ExecContext(ctx, load); err != nil {
		t.Fatal(err)
	}
	stats, err := a.GetTableStats(ctx, "stats_guard")
	if err != nil {
		t.Fatal(err)
	}
	// InnoDB's estimate samples pages, so allow it to be off by half.
	if stats.RowEstimate < statsFixtureRows/2 || stats.RowEstimate > statsFixtureRows*3/2 || stats.TotalBytes == 0 {
		t.Fatalf("stats = %+v, want about %d rows and a non-zero size", stats, statsFixtureRows)
	}
	if !a.isMariaDB {
		var session, global int64
		if err := a.db.QueryRowContext(ctx, "SELECT @@SESSION.information_schema_stats_expiry, @@GLOBAL.information_schema_stats_expiry").Scan(&session, &global); err != nil || session != global {
			t.Fatalf("stats connection kept expiry %d (global %d): %v", session, global, err)
		}
	}
}
