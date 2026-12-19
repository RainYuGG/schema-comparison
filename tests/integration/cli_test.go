package integration_test

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"

	"github.com/RainYuGG/schema-comparison/internal/cli"
	"github.com/RainYuGG/schema-comparison/internal/report"
)

func TestEndToEnd(t *testing.T) {
	db := testReport(t)
	if os.Getenv("TEST_ORACLE_1") == "" {
		t.Skip("requires two pilot databases")
	}
	for key, value := range map[string]string{"MARIADB_DSN": "TEST_MARIADB", "ORACLE_DB01_DSN": "TEST_ORACLE_1", "ORACLE_DB02_DSN": "TEST_ORACLE_2"} {
		t.Setenv(key, os.Getenv(value))
	}
	ctx := context.Background()
	run := func(command string) error {
		args := []string{command, "--config", "../../config.example.yaml"}
		if command != "cleanup" {
			args = append(args, "--group", "production")
		}
		return cli.Execute(ctx, args)
	}
	for _, cmd := range []string{"validate", "run", "cleanup"} {
		if err := run(cmd); err != nil {
			t.Fatalf("%s: %v", cmd, err)
		}
	}
	var id int64
	if err := db.QueryRow("SELECT published_run FROM report_status WHERE group_name='production' AND stale=0").Scan(&id); err != nil {
		t.Fatal(err)
	}
	var precision string
	if err := db.QueryRow(`SELECT JSON_UNQUOTE(JSON_EXTRACT(definition,'$.PRECISION')) FROM report_details WHERE run_id=? AND peer='DB01' AND object_name='ID' AND changed_attributes='PRECISION'`, id).Scan(&precision); err != nil || precision != "10" {
		t.Fatal(precision, err)
	}
	var missing int
	if err := db.QueryRow(`SELECT COUNT(*) FROM report_details WHERE run_id=? AND peer='DB02' AND object_type='GRANT' AND is_missing=1`, id).Scan(&missing); err != nil || missing != 1 {
		t.Fatal(missing, err)
	}
	t.Setenv("ORACLE_DB02_DSN", "oracle://x:do-not-print@127.0.0.1:1/missing")
	if err := run("run"); err == nil || strings.Contains(err.Error(), "do-not-print") {
		t.Fatalf("unexpected failure response: %v", err)
	}
	var previous int64
	if err := db.QueryRow("SELECT published_run FROM report_status WHERE group_name='production' AND stale=1 AND latest_status='FAILED'").Scan(&previous); err != nil || previous != id {
		t.Fatal("lost prior results", previous, err)
	}
}

func TestReportViewer(t *testing.T) {
	dsn := os.Getenv("TEST_VIEWER_DSN")
	if dsn == "" || os.Getenv("TEST_ORACLE_1") == "" {
		t.Skip("requires the optional restricted user and pilot databases")
	}
	db := testReport(t)
	t.Setenv("MARIADB_DSN", os.Getenv("TEST_MARIADB"))
	t.Setenv("ORACLE_DB01_DSN", os.Getenv("TEST_ORACLE_1"))
	t.Setenv("ORACLE_DB02_DSN", os.Getenv("TEST_ORACLE_2"))
	if err := cli.Execute(context.Background(), []string{"run", "--config", "../../config.example.yaml"}); err != nil {
		t.Fatal(err)
	}
	viewer, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer viewer.Close()
	rows, err := viewer.Query("SELECT * FROM snapshot_objects LIMIT 0")
	if err == nil {
		rows.Close()
		t.Fatal("viewer could read staging")
	}
	if err := report.Validate(context.Background(), viewer); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := db.QueryRow("SELECT published_run FROM report_status WHERE group_name='production'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"DB01", "DB02"} {
		var condition string
		err = viewer.QueryRow(`SELECT JSON_UNQUOTE(JSON_EXTRACT(definition,'$.CONDITION')) FROM report_details WHERE run_id=? AND peer=? AND object_name='CK_LONG'`, id, p).Scan(&condition)
		suffix := map[string]string{"DB01": "FINISH10", "DB02": "FINISH12"}[p]
		if err != nil || len(condition) < 4000 || !strings.Contains(condition, suffix) {
			t.Fatalf("incomplete check on %s length=%d err=%v", p, len(condition), err)
		}
	}
}
