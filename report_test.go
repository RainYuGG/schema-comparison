package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

func TestPeerDifferences(t *testing.T) {
	peers := []string{"a", "b", "c"}
	attrs := []Attributes{{"PRECISION": "10", "DEFAULT": "'Aa'"}, {"PRECISION": "10", "DEFAULT": "'Aa'"}, {"PRECISION": "12", "DEFAULT": "'aa'"}}
	v := map[string]definition{}
	for i, p := range peers {
		v[p] = define(attrs[i])
	}
	d := compare(peers, v)
	if d.Status != "DIFFERENT" || len(d.Variants) != 2 || !reflect.DeepEqual(d.Changed, []string{"DEFAULT", "PRECISION"}) {
		t.Fatal(d)
	}
	delete(v, "c")
	d = compare(peers, v)
	if d.Status != "MISSING" || !reflect.DeepEqual(d.Missing, []string{"c"}) {
		t.Fatal(d)
	}
	if compare(peers[:2], v).Status != "MATCHED" {
		t.Fatal("equal objects flagged")
	}
	if compare(peers, nil).Status != "MISSING" {
		t.Fatal("expected owner absent everywhere")
	}
}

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
	for _, file := range []string{"migrations/001_report.sql", "migrations/002_explorer.sql"} {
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
	lock, err := acquire(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.release()
	if _, err := acquire(ctx, db); err == nil {
		t.Fatal("allowed overlapping job")
	}
	g := Group{Name: "pilot", Databases: []Target{{Name: "A"}, {Name: "B"}, {Name: "C"}}}
	start := func() int64 {
		id, err := startRun(ctx, db, g)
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
		b := newSnapshot(db, id, p.Name)
		if p.Name != "C" {
			for _, o := range []Object{
				{Key: Key{Owner: "APP", Table: "T", Kind: "TABLE", Name: "T"}, Attrs: Attributes{"TEMPORARY": "N"}},
				{Key: Key{Owner: "APP", Table: "T", Kind: "COLUMN", Name: "iD"}, Attrs: Attributes{"VALUE": "same"}},
				{Key: Key{Owner: "APP", Table: "T", Kind: "COLUMN", Name: "Id"}, Attrs: Attributes{"VALUE": p.Name}},
			} {
				if err := b.add(ctx, o); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := b.flush(ctx); err != nil {
			t.Fatal(err)
		}
		if err := finishPeer(ctx, db, id, p.Name, 3, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := buildReport(ctx, db, id, g); err != nil {
		t.Fatal(err)
	}
	if err := lock.publish(ctx, id, g.Name); err != nil {
		t.Fatal(err)
	}
	count(1, "SELECT COUNT(*) FROM report_details WHERE run_id=? AND diff_status='MISSING' AND is_missing=1 AND peer='C'", id)
	count(2, "SELECT COUNT(*) FROM report_details WHERE run_id=? AND diff_status='DIFFERENT' AND object_name='Id'", id)
	count(1, "SELECT SUM(matched) FROM report_summary WHERE run_id=? AND peer=''", id)
	count(1, "SELECT SUM(missing_count) FROM report_summary WHERE run_id=? AND peer='C'", id)
	next := start()
	if err := finishPeer(ctx, db, next, "B", 0, "ORA-01031"); err != nil {
		t.Fatal(err)
	}
	if err := lock.publish(ctx, next, g.Name); err == nil {
		t.Fatal("published incomplete group")
	}
	if err := failRun(ctx, db, next, "collection failed"); err != nil {
		t.Fatal(err)
	}
	count(1, "SELECT COUNT(*) FROM report_status WHERE group_name=? AND published_run=? AND latest_status='FAILED' AND stale=1", g.Name, id)
	if _, err := db.Exec("UPDATE collection_runs SET started_at=? WHERE run_id IN (?,?)", time.Now().AddDate(0, 0, -100), id, next); err != nil {
		t.Fatal(err)
	}
	if err := cleanup(ctx, db, 90); err != nil {
		t.Fatal(err)
	}
	count(0, "SELECT COUNT(*) FROM collection_runs WHERE run_id=?", next)
	count(1, "SELECT COUNT(*) FROM collection_runs WHERE run_id=?", id)
	count(0, "SELECT COUNT(*) FROM snapshot_objects WHERE run_id=?", id)
}

func TestBatchReplacement(t *testing.T) {
	db := testReport(t)
	ctx := context.Background()
	lock, err := acquire(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.release()
	group := Group{Name: "batch", Databases: []Target{{Name: "one"}, {Name: "two"}}}
	var original int64
	for run := 0; run < 2; run++ {
		id, err := startRun(ctx, db, group)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range group.Databases {
			b := newSnapshot(db, id, p.Name)
			value := "base"
			if run == 0 {
				value = p.Name
			}
			for i := 0; i < 3000; i++ {
				obj := Object{Key: Key{Owner: "A", Kind: "SYNONYM", Name: fmt.Sprint(i)}, Attrs: Attributes{"TABLE_NAME": value}}
				if err := b.add(ctx, obj); err != nil {
					t.Fatal(err)
				}
			}
			if err := b.flush(ctx); err != nil {
				t.Fatal(err)
			}
			if err := finishPeer(ctx, db, id, p.Name, 3000, ""); err != nil {
				t.Fatal(err)
			}
		}
		if err := buildReport(ctx, db, id, group); err != nil {
			t.Fatal(err)
		}
		if err := lock.publish(ctx, id, group.Name); err != nil {
			t.Fatal(err)
		}
		if err := cleanup(ctx, db, 90); err != nil {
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
