package store

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/RainYuGG/schema-comparison/internal/model"
)

func TestSplitSQLStatementsUnit(t *testing.T) {
	stmts := splitSQLStatements(initMigrationSQL)
	if len(stmts) != 14 { // 10 tables + 4 views
		t.Fatalf("expected 14 DDL statements in 001_init.sql (10 tables + 4 views), got %d", len(stmts))
	}
}

func TestStoreSaveComparisonUnitTxDemotesPrimary(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	st := NewMariaDBStoreWithDB(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE comparison_runs SET is_primary = 0 WHERE group_name = \? AND run_id = \? AND is_primary = 1`).
		WithArgs("default", int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO comparison_runs`).
		WillReturnResult(sqlmock.NewResult(42, 1))
	mock.ExpectCommit()

	compID, err := st.SaveComparison(
		context.Background(), 10, "default", model.RunSuccess, time.Now().UTC(),
		&model.ComparisonResult{BaselineMode: model.BaselineMajority}, true, "test",
	)
	if err != nil {
		t.Fatalf("SaveComparison: %v", err)
	}
	if compID != 42 {
		t.Fatalf("compID = %d, want 42", compID)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func openIntegrationStore(t *testing.T) (*MariaDBStore, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("SCHEMA_DIFF_TEST_MARIADB_DSN")
	if dsn == "" {
		t.Skip("SCHEMA_DIFF_TEST_MARIADB_DSN not set; skipping live MariaDB integration test")
	}
	st, err := NewMariaDBStore(dsn, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewMariaDBStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	// Clean tables for isolated test run
	for _, tbl := range []string{
		"diff_details", "diff_object_variants", "diff_objects", "diff_summary",
		"comparison_runs", "snapshot_objects", "snapshot_db_owners", "snapshot_db_runs",
		"snapshot_runs", "object_definitions",
	} {
		if _, err := st.DB().Exec("DELETE FROM " + tbl); err != nil {
			t.Fatalf("truncate %s: %v", tbl, err)
		}
	}
	return st, st.DB()
}

func TestStoreMigrateIdempotentAndFullRoundTrip(t *testing.T) {
	st, db := openIntegrationStore(t)
	ctx := context.Background()

	// Idempotent second Migrate call must succeed cleanly.
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate failed: %v", err)
	}
	if err := st.TestConn(ctx); err != nil {
		t.Fatalf("TestConn failed: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	runID, err := st.CreateSnapshotRun(ctx, "default", 3, now)
	if err != nil {
		t.Fatalf("CreateSnapshotRun: %v", err)
	}

	// Save 3 DBs sharing duplicate fingerprints in object_definitions
	key := model.ObjectKey{Type: model.ObjTable, LogicalOwner: "SAR", Name: "LOT"}
	for _, tc := range []struct {
		dbName      string
		actualOwner string
		fp          string
		jsonBody    string
	}{
		{"F12", "F12SAR", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", `{"temporary":"N"}`},
		{"F17", "F17SAR", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", `{"temporary":"N"}`},
		{"F18", "F18SAR", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", `{"temporary":"Y"}`},
	} {
		err := st.SaveDBSnapshot(ctx, runID, "default",
			model.DBRunResult{DBName: tc.dbName, Status: model.RunSuccess, StartedAt: now, FinishedAt: now, DurationMs: 50, ObjectCount: 1},
			map[string]string{tc.actualOwner: "SAR", "CIM": "CIM"},
			[]model.NormalizedObject{{
				DBName: tc.dbName, Key: key, ActualOwner: tc.actualOwner,
				Fingerprint: tc.fp, CanonicalJSON: []byte(tc.jsonBody),
			}},
		)
		if err != nil {
			t.Fatalf("SaveDBSnapshot(%s): %v", tc.dbName, err)
		}
	}
	if err := st.FinalizeSnapshotRun(ctx, runID, model.RunSuccess, 3, 0, now, ""); err != nil {
		t.Fatalf("FinalizeSnapshotRun: %v", err)
	}

	// Verify deduplication: 3 snapshot_objects rows but only 2 object_definitions rows!
	var defCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM object_definitions").Scan(&defCount); err != nil {
		t.Fatalf("count object_definitions: %v", err)
	}
	if defCount != 2 {
		t.Fatalf("object_definitions count = %d, want 2 (deduplicated)", defCount)
	}

	compRes := &model.ComparisonResult{
		BaselineMode: model.BaselineMajority,
		Summaries: []model.DiffSummaryRow{
			{ObjectType: model.ObjTable, DBName: "ALL", TotalObjects: 1, DiffObjects: 1, DivergentObjects: 1},
			{ObjectType: model.ObjTable, DBName: "F18", TotalObjects: 1, DiffObjects: 1, DivergentObjects: 1},
		},
		Objects: []model.DiffObjectRow{{
			Key: key, Status: model.StatusDiff, VariantCount: 2, PresentDBCount: 3, RefLabel: "V1",
			MatrixSummary: "V1(2): F12, F17 | V2(1): F18", DiffBrief: "V2: TABLE_ATTR TEMPORARY (MISMATCH)",
		}},
		Variants: []model.DiffObjectVariantRow{
			{Key: key, DBName: "F12", ActualOwner: "F12SAR", VariantLabel: "V1", Fingerprint: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", IsDivergent: false},
			{Key: key, DBName: "F18", ActualOwner: "F18SAR", VariantLabel: "V2", Fingerprint: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", IsDivergent: true},
		},
		Details: []model.DiffDetailRow{{
			Key: key, DetailKind: "TABLE_ATTR", ItemName: "TEMPORARY", DiffAction: model.ActionMismatch,
			RefLabel: "V1", RefValue: "N", OtherLabel: "V2", OtherValue: "Y", AffectedDBCount: 1, AffectedDBs: "F18",
		}},
	}
	if _, err := st.SaveComparison(ctx, runID, "default", model.RunSuccess, now, compRes, true, "scheduled"); err != nil {
		t.Fatalf("SaveComparison: %v", err)
	}

	// Verify v_latest_db_worklist returns F18 with actual_owner="F18SAR"
	var gotDB, gotActualOwner string
	if err := db.QueryRow("SELECT db_name, actual_owner FROM v_latest_db_worklist WHERE group_name='default'").Scan(&gotDB, &gotActualOwner); err != nil {
		t.Fatalf("query v_latest_db_worklist: %v", err)
	}
	if gotDB != "F18" || gotActualOwner != "F18SAR" {
		t.Fatalf("worklist got (%q, %q), want (F18, F18SAR)", gotDB, gotActualOwner)
	}

	// Verify LoadSnapshotForRecompare reloads healthyDBs, dbLogicalToActual, and canonical JSON
	rID, rStatus, _, healthy, l2a, loadedObjs, err := st.LoadSnapshotForRecompare(ctx, "default", 0)
	if err != nil {
		t.Fatalf("LoadSnapshotForRecompare: %v", err)
	}
	if rID != runID || rStatus != model.RunSuccess || len(healthy) != 3 || len(loadedObjs) != 3 || l2a["F12"]["SAR"] != "F12SAR" {
		t.Fatalf("recompare load mismatch: rID=%d status=%s healthy=%v objs=%d l2a=%v", rID, rStatus, healthy, len(loadedObjs), l2a)
	}
}

func TestStoreSaveAndPromotePrimaryAtomicity(t *testing.T) {
	st, db := openIntegrationStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)

	runID, err := st.CreateSnapshotRun(ctx, "default", 2, now)
	if err != nil {
		t.Fatalf("CreateSnapshotRun: %v", err)
	}
	_ = st.FinalizeSnapshotRun(ctx, runID, model.RunSuccess, 2, 0, now, "")

	c1, err := st.SaveComparison(ctx, runID, "default", model.RunSuccess, now, &model.ComparisonResult{BaselineMode: model.BaselineMajority}, true, "initial")
	if err != nil {
		t.Fatalf("SaveComparison #1: %v", err)
	}
	// Non-primary ad-hoc recompare must NOT replace c1 as primary.
	_, err = st.SaveComparison(ctx, runID, "default", model.RunSuccess, now, &model.ComparisonResult{BaselineMode: model.BaselineFixedDB, BaselineDB: "F12"}, false, "what-if")
	if err != nil {
		t.Fatalf("SaveComparison #2: %v", err)
	}
	var latestID int64
	if err := db.QueryRow("SELECT comparison_id FROM v_latest_comparison WHERE group_name='default'").Scan(&latestID); err != nil {
		t.Fatalf("query v_latest_comparison: %v", err)
	}
	if latestID != c1 {
		t.Fatalf("latest primary = %d, want %d (non-primary must not hijack v_latest_comparison)", latestID, c1)
	}

	// Promote new primary atomically.
	c3, err := st.SaveComparison(ctx, runID, "default", model.RunSuccess, now, &model.ComparisonResult{BaselineMode: model.BaselineFixedDB, BaselineDB: "F12"}, true, "promoted")
	if err != nil {
		t.Fatalf("SaveComparison #3: %v", err)
	}
	var primaryCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM comparison_runs WHERE run_id = ? AND is_primary = 1", runID).Scan(&primaryCount); err != nil {
		t.Fatalf("count primaries: %v", err)
	}
	if primaryCount != 1 {
		t.Fatalf("primaryCount = %d, want exactly 1", primaryCount)
	}
	if err := db.QueryRow("SELECT comparison_id FROM v_latest_comparison WHERE group_name='default'").Scan(&latestID); err != nil {
		t.Fatalf("query v_latest_comparison after promote: %v", err)
	}
	if latestID != c3 {
		t.Fatalf("latest primary after promote = %d, want %d", latestID, c3)
	}
}

func TestStoreCleanupRetentionPrunesOldSnapshotsAndOrphanDefinitions(t *testing.T) {
	st, db := openIntegrationStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)

	for i := 1; i <= 4; i++ {
		runID, err := st.CreateSnapshotRun(ctx, "default", 2, now.Add(time.Duration(i)*time.Minute))
		if err != nil {
			t.Fatalf("CreateSnapshotRun %d: %v", i, err)
		}
		fp := fmt.Sprintf("%064d", i)
		key := model.ObjectKey{Type: model.ObjTable, LogicalOwner: "CIM", Name: "T1"}
		if err := st.SaveDBSnapshot(ctx, runID, "default",
			model.DBRunResult{DBName: "F12", Status: model.RunSuccess, StartedAt: now, FinishedAt: now, ObjectCount: 1},
			map[string]string{"CIM": "CIM"},
			[]model.NormalizedObject{{DBName: "F12", Key: key, ActualOwner: "CIM", Fingerprint: fp, CanonicalJSON: []byte(`{"v":` + fmt.Sprint(i) + `}`)}},
		); err != nil {
			t.Fatalf("SaveDBSnapshot %d: %v", i, err)
		}
		_ = st.FinalizeSnapshotRun(ctx, runID, model.RunSuccess, 2, 0, now, "")
		_, err = st.SaveComparison(ctx, runID, "default", model.RunSuccess, now, &model.ComparisonResult{
			BaselineMode: model.BaselineMajority,
			Summaries:    []model.DiffSummaryRow{{ObjectType: model.ObjTable, DBName: "ALL", TotalObjects: 1, MatchedObjects: 1}},
			Objects:      []model.DiffObjectRow{{Key: key, Status: model.StatusMatch, VariantCount: 1, PresentDBCount: 1, RefLabel: "V1", MatrixSummary: "V1(1): F12"}},
			Variants:     []model.DiffObjectVariantRow{{Key: key, DBName: "F12", ActualOwner: "CIM", VariantLabel: "V1", Fingerprint: fp, IsDivergent: false}},
			Details:      []model.DiffDetailRow{{Key: key, DetailKind: "TABLE_ATTR", ItemName: "X", DiffAction: model.ActionMismatch, RefLabel: "V1", RefValue: "A", OtherLabel: "V2", OtherValue: "B", AffectedDBCount: 1, AffectedDBs: "F12"}},
		}, true, "")
		if err != nil {
			t.Fatalf("SaveComparison %d: %v", i, err)
		}
	}

	stats, err := st.CleanupRetention(ctx, "default", 2)
	if err != nil {
		t.Fatalf("CleanupRetention: %v", err)
	}
	if stats.PrunedSnapshotRows != 2 || stats.PrunedOrphanDefs != 2 {
		t.Fatalf("unexpected retention stats: %+v", stats)
	}
	var sumCount, snapCount, defCount, varCount int
	_ = db.QueryRow("SELECT COUNT(*) FROM diff_summary").Scan(&sumCount)
	_ = db.QueryRow("SELECT COUNT(*) FROM snapshot_objects").Scan(&snapCount)
	_ = db.QueryRow("SELECT COUNT(*) FROM object_definitions").Scan(&defCount)
	_ = db.QueryRow("SELECT COUNT(*) FROM diff_object_variants").Scan(&varCount)
	if sumCount != 4 || snapCount != 2 || defCount != 2 || varCount != 2 {
		t.Fatalf("post-retention counts: summary=%d snap=%d defs=%d variants=%d (want 4, 2, 2, 2)", sumCount, snapCount, defCount, varCount)
	}

	// Explicit runID > 0 for a pruned run must return an error (preventing fake 0-object recompare!)
	var prunedRunID int64
	_ = db.QueryRow("SELECT MIN(run_id) FROM snapshot_runs").Scan(&prunedRunID)
	if _, _, _, _, _, _, err := st.LoadSnapshotForRecompare(ctx, "default", prunedRunID); err == nil {
		t.Fatalf("LoadSnapshotForRecompare on pruned run %d must return error", prunedRunID)
	}
}
