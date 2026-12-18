package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestCommands(t *testing.T) {
	t.Setenv("MARIADB_DSN", "")
	for _, args := range [][]string{nil, {"typo"}, {"run", "--group", "unknown", "--config", "config.example.yaml"}, {"cleanup", "extra"}, {"validate", "--config", "config.example.yaml"}} {
		if err := execute(context.Background(), args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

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
		args := []string{command, "--config", "config.example.yaml"}
		if command != "cleanup" {
			args = append(args, "--group", "production")
		}
		return execute(ctx, args)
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

func TestDashboardQueries(t *testing.T) {
	files, err := filepath.Glob("grafana/*.json")
	if err != nil || len(files) != 3 {
		t.Fatal("expected three dashboards", files, err)
	}
	for _, file := range files {
		var dashboard struct {
			UID        string
			Panels     []struct{ Targets []struct{ RawSQL string } }
			Templating struct {
				List []struct{ Type, Query string }
			}
		}
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(body, &dashboard); err != nil {
			t.Fatal(err)
		}
		if dashboard.UID == "" || len(dashboard.Panels) < 2 {
			t.Fatal(file)
		}
		var queries []string
		for _, p := range dashboard.Panels {
			for _, q := range p.Targets {
				queries = append(queries, q.RawSQL)
			}
		}
		for _, v := range dashboard.Templating.List {
			if v.Type == "query" {
				queries = append(queries, v.Query)
			}
		}
		for _, q := range queries {
			if !strings.Contains(q, "report_") {
				t.Errorf("expected view: %s", q)
			}
		}
		t.Run(file, func(t *testing.T) {
			db := testReport(t)
			variables := regexp.MustCompile(`\$\{\w+:sqlstring\}`)
			for _, q := range queries {
				q = variables.ReplaceAllString(q, "'production'")
				q = strings.ReplaceAll(q, "$__timeFilter(started_at)", "1=1")
				q = strings.ReplaceAll(q, "$__timeFilter(run_started)", "1=1")
				rows, err := db.Query(q)
				if err != nil {
					t.Fatalf("%s: %v", q, err)
				}
				if err = rows.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
