package grafana_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/RainYuGG/schema-comparison/internal/model"
	"github.com/RainYuGG/schema-comparison/internal/store"
)

type dashboardDoc struct {
	SchemaVersion int    `json:"schemaVersion"`
	Title         string `json:"title"`
	Templating    struct {
		List []struct {
			Name       string `json:"name"`
			Type       string `json:"type"`
			Query      any    `json:"query"`
			Datasource *struct {
				Type string `json:"type"`
				UID  string `json:"uid"`
			} `json:"datasource"`
		} `json:"list"`
	} `json:"templating"`
	Panels []struct {
		ID         int    `json:"id"`
		Title      string `json:"title"`
		Type       string `json:"type"`
		Datasource *struct {
			Type string `json:"type"`
			UID  string `json:"uid"`
		} `json:"datasource"`
		Targets []struct {
			RefID      string `json:"refId"`
			RawSQL     string `json:"rawSql"`
			RawQuery   bool   `json:"rawQuery"`
			Format     string `json:"format"`
			EditorMode string `json:"editorMode"`
		} `json:"targets"`
	} `json:"panels"`
}

func loadDashboard(t *testing.T) dashboardDoc {
	t.Helper()
	raw, err := os.ReadFile("oracle-schema-diff-dashboard.json")
	if err != nil {
		t.Fatalf("read dashboard json: %v", err)
	}
	var doc dashboardDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse dashboard json: %v", err)
	}
	return doc
}

func TestGrafanaDashboardJSONStructureAndVariables(t *testing.T) {
	doc := loadDashboard(t)
	if doc.SchemaVersion != 39 {
		t.Fatalf("schemaVersion = %d, want 39 (Grafana 10/11+)", doc.SchemaVersion)
	}

	requiredVars := []string{"datasource", "group_name", "comparison_id", "run_status", "owner", "object_type", "db_name", "status"}
	foundVars := make(map[string]bool)
	for _, v := range doc.Templating.List {
		foundVars[v.Name] = true
	}
	for _, req := range requiredVars {
		if !foundVars[req] {
			t.Fatalf("missing required template variable %q", req)
		}
	}

	dataPanelCount := 0
	for _, p := range doc.Panels {
		if p.Type == "row" {
			continue
		}
		dataPanelCount++
		if p.Datasource == nil || p.Datasource.UID != "${datasource}" {
			t.Fatalf("panel %q (%d) must bind datasource.uid=${datasource}, got %+v", p.Title, p.ID, p.Datasource)
		}
		if len(p.Targets) == 0 {
			t.Fatalf("panel %q (%d) has no targets", p.Title, p.ID)
		}
		for _, tgt := range p.Targets {
			if !tgt.RawQuery || strings.TrimSpace(tgt.RawSQL) == "" {
				t.Fatalf("panel %q target %q must have rawQuery=true and non-empty rawSql", p.Title, tgt.RefID)
			}
		}
	}
	if dataPanelCount < 8 {
		t.Fatalf("expected at least 8 data panels across 5 rows, got %d", dataPanelCount)
	}
	// Verify Panel 103 (Health) evaluates numeric failed_dbs (not string health) so PARTIAL alerts fire.
	raw, _ := os.ReadFile("oracle-schema-diff-dashboard.json")
	if strings.Contains(string(raw), `"/^health$/"`) {
		t.Fatalf("Panel 103 must bind numeric failed_dbs for PARTIAL warning thresholds, not string /^health$/")
	}
}

func substituteGrafanaVars(sqlStr string, compID int64) string {
	r := strings.NewReplacer(
		"'$group_name'", "'default'",
		"$group_name", "'default'",
		"${group_name}", "default",
		"$comparison_id", fmt.Sprintf("%d", compID),
		"${comparison_id}", fmt.Sprintf("%d", compID),
		"$run_status", "'SUCCESS','PARTIAL'",
		"${run_status:sqlstring}", "'SUCCESS','PARTIAL'",
		"$owner", "'SAR','CIM'",
		"${owner:sqlstring}", "'SAR','CIM'",
		"$object_type", "'TABLE','TABLE_PARTITION','INDEX','SYNONYM','TAB_PRIV','VIEW','SEQUENCE','TRIGGER','PLSQL'",
		"${object_type:sqlstring}", "'TABLE','TABLE_PARTITION','INDEX','SYNONYM','TAB_PRIV','VIEW','SEQUENCE','TRIGGER','PLSQL'",
		"$db_name", "'F12','F17','F18'",
		"${db_name:sqlstring}", "'F12','F17','F18'",
		"${db_name:csv}", "F12,F17,F18",
		"$status", "'MISSING','EXTRA','DIFF','MISSING_AND_DIFF'",
		"${status:sqlstring}", "'MISSING','EXTRA','DIFF','MISSING_AND_DIFF'",
		"$__timeFilter(captured_at)", "captured_at >= NOW() - INTERVAL 30 DAY",
		"$__timeFilter(ds.captured_at)", "ds.captured_at >= NOW() - INTERVAL 30 DAY",
	)
	return r.Replace(sqlStr)
}

func TestGrafanaDashboardSQLQueriesExecuteOnMariaDB(t *testing.T) {
	dsn := os.Getenv("SCHEMA_DIFF_TEST_MARIADB_DSN")
	if dsn == "" {
		t.Skip("SCHEMA_DIFF_TEST_MARIADB_DSN not set; skipping live MariaDB dashboard SQL verification")
	}

	doc := loadDashboard(t)
	st, err := store.NewMariaDBStore(dsn, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewMariaDBStore: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	// Seed a realistic 3-DB run + comparison
	now := time.Now().UTC().Truncate(time.Millisecond)
	runID, err := st.CreateSnapshotRun(ctx, "default", 3, now)
	if err != nil {
		t.Fatalf("CreateSnapshotRun: %v", err)
	}
	key := model.ObjectKey{Type: model.ObjTable, LogicalOwner: "SAR", Name: "LOT"}
	for _, dbName := range []string{"F12", "F17", "F18"} {
		_ = st.SaveDBSnapshot(ctx, runID, "default",
			model.DBRunResult{DBName: dbName, Status: model.RunSuccess, StartedAt: now, FinishedAt: now, DurationMs: 42, ObjectCount: 1},
			map[string]string{dbName + "SAR": "SAR"},
			[]model.NormalizedObject{{DBName: dbName, Key: key, ActualOwner: dbName + "SAR", Fingerprint: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", CanonicalJSON: []byte(`{}`)}},
		)
	}
	_ = st.FinalizeSnapshotRun(ctx, runID, model.RunSuccess, 3, 0, now, "")
	compID, err := st.SaveComparison(ctx, runID, "default", model.RunSuccess, now, &model.ComparisonResult{
		BaselineMode: model.BaselineMajority,
		Summaries: []model.DiffSummaryRow{
			{ObjectType: model.ObjTable, DBName: "ALL", TotalObjects: 1, DiffObjects: 1, DivergentObjects: 1},
			{ObjectType: model.ObjTable, DBName: "F18", TotalObjects: 1, DiffObjects: 1, DivergentObjects: 1},
		},
		Objects: []model.DiffObjectRow{{
			Key: key, Status: model.StatusDiff, VariantCount: 2, PresentDBCount: 3, RefLabel: "V1",
			MatrixSummary: "V1(2): F12, F17 | V2(1): F18", DiffBrief: "V2: COLUMN AMT (MISMATCH)",
		}},
		Variants: []model.DiffObjectVariantRow{{
			Key: key, DBName: "F18", ActualOwner: "F18SAR", VariantLabel: "V2",
			Fingerprint: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", IsDivergent: true,
		}},
		Details: []model.DiffDetailRow{{
			Key: key, DetailKind: "COLUMN", ItemName: "AMT", DiffAction: model.ActionMismatch,
			RefLabel: "V1", RefValue: "NUMBER(12,2)", OtherLabel: "V2", OtherValue: "NUMBER(10,2)",
			AffectedDBCount: 1, AffectedDBs: "F18",
		}},
	}, true, "seed")
	if err != nil {
		t.Fatalf("SaveComparison: %v", err)
	}

	// Execute every template variable SQL query
	for _, v := range doc.Templating.List {
		if v.Type != "query" {
			continue
		}
		qStr, ok := v.Query.(string)
		if !ok || strings.TrimSpace(qStr) == "" {
			t.Fatalf("variable %q has non-string or empty query: %#v", v.Name, v.Query)
		}
		execSQL := substituteGrafanaVars(qStr, compID)
		rows, err := st.DB().QueryContext(ctx, execSQL)
		if err != nil {
			t.Fatalf("variable %q SQL failed:\nSQL: %s\nERR: %v", v.Name, execSQL, err)
		}
		_ = rows.Close()
	}

	// Execute every panel target SQL query
	for _, p := range doc.Panels {
		if p.Type == "row" {
			continue
		}
		for _, tgt := range p.Targets {
			execSQL := substituteGrafanaVars(tgt.RawSQL, compID)
			rows, err := st.DB().QueryContext(ctx, execSQL)
			if err != nil {
				t.Fatalf("panel %q (%s) SQL failed:\nSQL: %s\nERR: %v", p.Title, tgt.RefID, execSQL, err)
			}
			_ = rows.Close()
		}
	}
}
