package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/asta-nguyen/kamehadb/dbcore/engines"
)

// statsFixtureRows is above sqliteExactCountLimit so the estimate, not the
// bounded count, answers for the large tables.
const statsFixtureRows = sqliteExactCountLimit * 3 / 2

// Stats must count small tables exactly and estimate large ones from their
// rowids without walking them, staying close for dense, sparse and holed
// rowids, and fall back to ANALYZE (or a lower bound) without rowids.
func TestRowEstimate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stats.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	fill := func(table, id string, rows int64) string {
		return fmt.Sprintf("WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c LIMIT %d) INSERT INTO %s SELECT %s, 'v' FROM c", rows, table, id)
	}
	for _, q := range []string{
		"CREATE TABLE small (id INTEGER PRIMARY KEY, v TEXT)",
		"INSERT INTO small VALUES (1, 'a'), (2, 'b'), (3, 'c')",
		"CREATE TABLE dense (id INTEGER PRIMARY KEY, v TEXT)", fill("dense", "x", statsFixtureRows),
		"CREATE TABLE sparse (id INTEGER PRIMARY KEY, v TEXT)", fill("sparse", "x * 7919", statsFixtureRows),
		"CREATE TABLE holed (id INTEGER PRIMARY KEY, v TEXT)", fill("holed", "x", statsFixtureRows*2), "DELETE FROM holed WHERE id % 2 = 0",
		"CREATE TABLE keyed (k INTEGER PRIMARY KEY, v TEXT) WITHOUT ROWID", fill("keyed", "x", statsFixtureRows),
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()
	a, err := New(engines.ConnProfile{Kind: engines.KindSQLite, FilePath: path})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()
	within := func(got, want int64) bool { return got >= want*95/100 && got <= want*105/100 }
	for table, want := range map[string]int64{"small": 3, "dense": statsFixtureRows, "sparse": statsFixtureRows, "holed": statsFixtureRows} {
		stats, err := a.GetTableStats(ctx, table)
		if err != nil || !within(stats.RowEstimate, want) || stats.NLiveTup != stats.RowEstimate {
			t.Errorf("%s: stats = %+v, %v; want about %d rows", table, stats, err, want)
		}
	}
	if got, err := a.rowEstimate(ctx, "small"); err != nil || got != 3 {
		t.Errorf("small table not exact: %d %v", got, err)
	}
	// Without rowids and statistics only the bounded count is known.
	if got, err := a.rowEstimate(ctx, "keyed"); err != nil || got != sqliteExactCountLimit+1 {
		t.Errorf("WITHOUT ROWID before ANALYZE = %d, %v; want the lower bound %d", got, err, sqliteExactCountLimit+1)
	}
	if _, err := a.RunQuery(ctx, engines.RunQueryInput{Query: "ANALYZE"}); err != nil {
		t.Fatal(err)
	}
	if got, err := a.rowEstimate(ctx, "keyed"); err != nil || got != statsFixtureRows {
		t.Errorf("WITHOUT ROWID after ANALYZE = %d, %v; want %d", got, err, statsFixtureRows)
	}
	sizes, err := a.GetDatabaseSizes(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range sizes {
		if size.Table == "dense" && !within(size.RowEstimate, statsFixtureRows) {
			t.Errorf("database sizes: dense = %+v", size)
		}
	}
}
