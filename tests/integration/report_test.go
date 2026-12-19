package integration_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/RainYuGG/schema-comparison/internal/config"
	"github.com/RainYuGG/schema-comparison/internal/report"
	"github.com/RainYuGG/schema-comparison/internal/schema"
)

// Requires an empty, disposable schema. Never run migrations against a non-test report.
func testReport(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("TEST_MARIADB")
	if dsn == "" {
		t.Skip("set TEST_MARIADB for MariaDB integration tests")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || !strings.HasSuffix(cfg.DBName, "_test") {
		t.Fatal("TEST_MARIADB must reference a database ending in _test")
	}
	cfg.MultiStatements = true
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, file := range []string{"../../migrations/001_report.sql", "../../migrations/002_explorer.sql"} {
		ddl, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(string(ddl)); err != nil {
			t.Fatal(err)
		}
	}
	return db
}
func TestPublication(t *testing.T) {
	ctx := context.Background()
	db := testReport(t)
	lock, err := report.Acquire(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	if _, err := report.Acquire(ctx, db); err == nil {
		t.Fatal("allowed overlapping job")
	}
	g := config.Group{Name: "pilot", Databases: []config.Target{{Name: "A"}, {Name: "B"}, {Name: "C"}}}
	start := func() int64 {
		id, err := report.StartRun(ctx, db, g)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	count := func(want int, q string, args ...any) {
		var got int
		if err := db.QueryRow(q, args...).Scan(&got); err != nil || got != want {
			t.Fatalf("%s got %d want %d err %v", q, got, want, err)
		}
	}
	id := start()
	for _, p := range g.Databases {
		b := report.NewSnapshot(db, id, p.Name)
		if p.Name != "C" {
			for _, o := range []schema.Object{
				{Key: schema.Key{Owner: "APP", Table: "T", Kind: "TABLE", Name: "T"}, Attrs: schema.Attributes{"TEMPORARY": "N"}},
				{Key: schema.Key{Owner: "APP", Table: "T", Kind: "COLUMN", Name: "iD"}, Attrs: schema.Attributes{"VALUE": "same"}},
				{Key: schema.Key{Owner: "APP", Table: "T", Kind: "COLUMN", Name: "Id"}, Attrs: schema.Attributes{"VALUE": p.Name}},
			} {
				if err := b.Add(ctx, o); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := b.Flush(ctx); err != nil {
			t.Fatal(err)
		}
		if err := report.FinishPeer(ctx, db, id, p.Name, 3, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := report.Build(ctx, db, id, g); err != nil {
		t.Fatal(err)
	}
	if err := lock.Publish(ctx, id, g.Name); err != nil {
		t.Fatal(err)
	}
	count(1, "SELECT COUNT(*) FROM report_details WHERE run_id=? AND diff_status='MISSING' AND is_missing=1 AND peer='C'", id)
	count(2, "SELECT COUNT(*) FROM report_details WHERE run_id=? AND diff_status='DIFFERENT' AND object_name='Id'", id)
	count(1, "SELECT SUM(matched) FROM report_summary WHERE run_id=? AND peer=''", id)
	count(1, "SELECT SUM(missing_count) FROM report_summary WHERE run_id=? AND peer='C'", id)
	next := start()
	if err := report.FinishPeer(ctx, db, next, "B", 0, "ORA-01031"); err != nil {
		t.Fatal(err)
	}
	if err := lock.Publish(ctx, next, g.Name); err == nil {
		t.Fatal("published incomplete group")
	}
	if err := report.FailRun(ctx, db, next, "collection failed"); err != nil {
		t.Fatal(err)
	}
	count(1, "SELECT COUNT(*) FROM report_status WHERE group_name=? AND published_run=? AND latest_status='FAILED' AND stale=1", g.Name, id)
	if _, err := db.Exec("UPDATE collection_runs SET started_at=? WHERE run_id IN (?,?)", time.Now().AddDate(0, 0, -100), id, next); err != nil {
		t.Fatal(err)
	}
	if err := lock.Cleanup(ctx, 90); err != nil {
		t.Fatal(err)
	}
	count(0, "SELECT COUNT(*) FROM collection_runs WHERE run_id=?", next)
	count(1, "SELECT COUNT(*) FROM collection_runs WHERE run_id=?", id)
	count(0, "SELECT COUNT(*) FROM snapshot_objects WHERE run_id=?", id)
}

func TestBatchReplacement(t *testing.T) {
	db := testReport(t)
	ctx := context.Background()
	lock, err := report.Acquire(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	group := config.Group{Name: "batch", Databases: []config.Target{{Name: "one"}, {Name: "two"}}}
	var original int64
	for run := 0; run < 2; run++ {
		id, err := report.StartRun(ctx, db, group)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range group.Databases {
			b := report.NewSnapshot(db, id, p.Name)
			value := "base"
			if run == 0 {
				value = p.Name
			}
			for i := 0; i < 3000; i++ {
				obj := schema.Object{Key: schema.Key{Owner: "A", Kind: "SYNONYM", Name: fmt.Sprint(i)}, Attrs: schema.Attributes{"TABLE_NAME": value}}
				if err := b.Add(ctx, obj); err != nil {
					t.Fatal(err)
				}
			}
			if err := b.Flush(ctx); err != nil {
				t.Fatal(err)
			}
			if err := report.FinishPeer(ctx, db, id, p.Name, 3000, ""); err != nil {
				t.Fatal(err)
			}
		}
		if err := report.Build(ctx, db, id, group); err != nil {
			t.Fatal(err)
		}
		if err := lock.Publish(ctx, id, group.Name); err != nil {
			t.Fatal(err)
		}
		if err := lock.Cleanup(ctx, 90); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM report_details WHERE group_name='batch'").Scan(&n); err != nil || n != 6000*(1-run) {
			t.Fatal(n, err)
		}
		if run == 0 {
			original = id
		}
	}
	var old, history int
	if err := db.QueryRow("SELECT COUNT(*) FROM comparison_variants WHERE run_id=?", original).Scan(&old); err != nil || old != 0 {
		t.Fatal(old, err)
	}
	if err := db.QueryRow("SELECT SUM(different_count) FROM report_summary WHERE run_id=? AND peer=''", original).Scan(&history); err != nil || history != 3000 {
		t.Fatal(history, err)
	}
}
