package store

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"log/slog"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"

	"github.com/RainYuGG/schema-comparison/internal/model"
)

//go:embed migrations/001_init.sql
var initMigrationSQL string

const (
	bulkBatchSize      = 500
	bulkMaxPayloadByte = 4 * 1024 * 1024 // 4MB safety cap under MariaDB default 16MB max_allowed_packet
)

// RetentionStats summarizes rows pruned during CleanupRetention.
type RetentionStats struct {
	PrunedRunCount     int
	PrunedSnapshotRows int64
	PrunedOrphanDefs   int64
}

// Store defines the persistence contract for snapshot collection, N-way diffs, and recompare.
type Store interface {
	Migrate(ctx context.Context) error
	TestConn(ctx context.Context) error
	CreateSnapshotRun(ctx context.Context, groupName string, totalDBs int, startedAt time.Time) (int64, error)
	SaveDBSnapshot(ctx context.Context, runID int64, groupName string, dbRun model.DBRunResult, actualToLogical map[string]string, objects []model.NormalizedObject) error
	FinalizeSnapshotRun(ctx context.Context, runID int64, status model.RunStatus, successDBs, failedDBs int, finishedAt time.Time, notes string) error
	SaveComparison(ctx context.Context, runID int64, groupName string, runStatus model.RunStatus, capturedAt time.Time, result *model.ComparisonResult, promotePrimary bool, notes string) (int64, error)
	LoadSnapshotForRecompare(ctx context.Context, groupName string, runID int64) (resolvedRunID int64, runStatus model.RunStatus, capturedAt time.Time, healthyDBs []string, dbLogicalToActual map[string]map[string]string, objects []model.NormalizedObject, err error)
	ListRetainedSnapshotRunIDs(ctx context.Context, groupName string) ([]int64, error)
	CleanupRetention(ctx context.Context, groupName string, keepRuns int) (RetentionStats, error)
	Close() error
}

// MariaDBStore implements Store backed by MariaDB/MySQL.
type MariaDBStore struct {
	db     *sql.DB
	logger *slog.Logger
}

// NewMariaDBStore opens a MariaDB connection pool.
func NewMariaDBStore(dsn string, logger *slog.Logger) (*MariaDBStore, error) {
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, fmt.Errorf("open mariadb: %w", err)
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(4)
	db.SetConnMaxLifetime(5 * time.Minute)
	return &MariaDBStore{db: db, logger: logger}, nil
}

// NewMariaDBStoreWithDB wraps an existing *sql.DB (used by unit tests).
func NewMariaDBStoreWithDB(db *sql.DB, logger *slog.Logger) *MariaDBStore {
	return &MariaDBStore{db: db, logger: logger}
}

// DB exposes the underlying *sql.DB for integration test verification.
func (s *MariaDBStore) DB() *sql.DB { return s.db }

func (s *MariaDBStore) Close() error {
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *MariaDBStore) TestConn(ctx context.Context) error {
	if err := s.db.PingContext(ctx); err != nil {
		return fmt.Errorf("mariadb ping: %w", err)
	}
	var one int
	if err := s.db.QueryRowContext(ctx, "SELECT 1").Scan(&one); err != nil {
		return fmt.Errorf("mariadb select 1: %w", err)
	}
	return nil
}

// Migrate executes the embedded idempotent DDL statements one by one.
func (s *MariaDBStore) Migrate(ctx context.Context) error {
	for i, stmt := range splitSQLStatements(initMigrationSQL) {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate statement #%d failed: %w", i+1, err)
		}
	}
	return nil
}

func splitSQLStatements(raw string) []string {
	parts := strings.Split(raw, ";")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func (s *MariaDBStore) CreateSnapshotRun(ctx context.Context, groupName string, totalDBs int, startedAt time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO snapshot_runs (group_name, started_at, status, total_dbs) VALUES (?, ?, ?, ?)`,
		groupName, startedAt.UTC(), string(model.RunRunning), totalDBs,
	)
	if err != nil {
		return 0, fmt.Errorf("create snapshot_run: %w", err)
	}
	return res.LastInsertId()
}

// SaveDBSnapshot writes one DB's run telemetry, owner mappings, deduplicated object_definitions,
// and ALL normalized snapshot_objects (including ignored objects so recompare can re-evaluate rules).
func (s *MariaDBStore) SaveDBSnapshot(
	ctx context.Context,
	runID int64,
	groupName string,
	dbRun model.DBRunResult,
	actualToLogical map[string]string,
	objects []model.NormalizedObject,
) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin SaveDBSnapshot tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO snapshot_db_runs (run_id, db_name, status, started_at, finished_at, duration_ms, object_count, error_message)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		runID, dbRun.DBName, string(dbRun.Status),
		dbRun.StartedAt.UTC(), dbRun.FinishedAt.UTC(), dbRun.DurationMs, dbRun.ObjectCount, dbRun.ErrorMessage,
	); err != nil {
		return fmt.Errorf("insert snapshot_db_runs(%s): %w", dbRun.DBName, err)
	}

	if len(actualToLogical) > 0 {
		var placeholders []string
		args := make([]any, 0, len(actualToLogical)*4)
		for actual, logical := range actualToLogical {
			placeholders = append(placeholders, "(?, ?, ?, ?)")
			args = append(args, runID, dbRun.DBName, logical, actual)
		}
		q := `INSERT IGNORE INTO snapshot_db_owners (run_id, db_name, logical_owner, actual_owner) VALUES ` + strings.Join(placeholders, ",")
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return fmt.Errorf("insert snapshot_db_owners(%s): %w", dbRun.DBName, err)
		}
	}

	if len(objects) > 0 {
		now := time.Now().UTC()
		// Deduplicate definitions within this DB batch before INSERT IGNORE.
		seenFP := make(map[string]struct{}, len(objects))
		uniqueDefs := make([]model.NormalizedObject, 0, len(objects))
		for _, o := range objects {
			if _, ok := seenFP[o.Fingerprint]; !ok {
				seenFP[o.Fingerprint] = struct{}{}
				uniqueDefs = append(uniqueDefs, o)
			}
		}

		// Byte-budget + row-count batching with ON DUPLICATE KEY UPDATE (never silently suppresses strict-mode errors).
		for start := 0; start < len(uniqueDefs); {
			var ph []string
			var args []any
			bytesAcc := 0
			for start < len(uniqueDefs) && len(ph) < bulkBatchSize {
				o := uniqueDefs[start]
				rowBytes := len(o.CanonicalJSON) + 128
				if len(ph) > 0 && bytesAcc+rowBytes > bulkMaxPayloadByte {
					break
				}
				ph = append(ph, "(?, ?, ?, ?, ?)")
				args = append(args, o.Fingerprint, string(o.Key.Type), string(o.CanonicalJSON), len(o.CanonicalJSON), now)
				bytesAcc += rowBytes
				start++
			}
			q := `INSERT INTO object_definitions (fingerprint, object_type, canonical_json, byte_size, first_seen_at) VALUES ` +
				strings.Join(ph, ",") + ` ON DUPLICATE KEY UPDATE fingerprint = fingerprint`
			if _, err := tx.ExecContext(ctx, q, args...); err != nil {
				return fmt.Errorf("insert object_definitions(%s): %w", dbRun.DBName, err)
			}
		}

		for start := 0; start < len(objects); start += bulkBatchSize {
			end := min(start+bulkBatchSize, len(objects))
			batch := objects[start:end]
			ph := make([]string, len(batch))
			args := make([]any, 0, len(batch)*8)
			for i, o := range batch {
				ph[i] = "(?, ?, ?, ?, ?, ?, ?, ?)"
				args = append(args, runID, groupName, o.DBName, string(o.Key.Type), o.Key.LogicalOwner, o.ActualOwner, o.Key.Name, o.Fingerprint)
			}
			q := `INSERT INTO snapshot_objects (run_id, group_name, db_name, object_type, logical_owner, actual_owner, object_name, fingerprint) VALUES ` + strings.Join(ph, ",")
			if _, err := tx.ExecContext(ctx, q, args...); err != nil {
				return fmt.Errorf("insert snapshot_objects(%s): %w", dbRun.DBName, err)
			}
		}
	}

	return tx.Commit()
}

func (s *MariaDBStore) FinalizeSnapshotRun(ctx context.Context, runID int64, status model.RunStatus, successDBs, failedDBs int, finishedAt time.Time, notes string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE snapshot_runs SET status = ?, success_dbs = ?, failed_dbs = ?, finished_at = ?, notes = ? WHERE run_id = ?`,
		string(status), successDBs, failedDBs, finishedAt.UTC(), notes, runID,
	)
	if err != nil {
		return fmt.Errorf("finalize snapshot_run %d: %w", runID, err)
	}
	return nil
}

// SaveComparison atomically inserts comparison_runs (demoting any prior primary for the same
// group_name + run_id when promotePrimary=true) and bulk-inserts all diff_* tables.
func (s *MariaDBStore) SaveComparison(
	ctx context.Context,
	runID int64,
	groupName string,
	runStatus model.RunStatus,
	capturedAt time.Time,
	result *model.ComparisonResult,
	promotePrimary bool,
	notes string,
) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin SaveComparison tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	isPrimary := 0
	if promotePrimary {
		isPrimary = 1
		if _, err := tx.ExecContext(ctx,
			`UPDATE comparison_runs SET is_primary = 0 WHERE group_name = ? AND run_id = ? AND is_primary = 1`,
			groupName, runID,
		); err != nil {
			return 0, fmt.Errorf("demote prior primary comparison: %w", err)
		}
	}

	now := time.Now().UTC()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO comparison_runs (run_id, group_name, run_status, baseline_mode, baseline_db, is_primary, created_at, notes)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		runID, groupName, string(runStatus), string(result.BaselineMode), result.BaselineDB, isPrimary, now, notes,
	)
	if err != nil {
		return 0, fmt.Errorf("insert comparison_runs: %w", err)
	}
	compID, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}

	// diff_summary
	for start := 0; start < len(result.Summaries); start += bulkBatchSize {
		end := min(start+bulkBatchSize, len(result.Summaries))
		batch := result.Summaries[start:end]
		ph := make([]string, len(batch))
		args := make([]any, 0, len(batch)*15)
		for i, r := range batch {
			ph[i] = "(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"
			args = append(args,
				compID, runID, groupName, capturedAt.UTC(), string(runStatus),
				string(r.ObjectType), r.DBName,
				r.TotalObjects, r.MatchedObjects, r.MissingObjects, r.ExtraObjects,
				r.DiffObjects, r.MissingAndDiffObjects, r.DivergentObjects, r.IgnoredObjects,
			)
		}
		q := `INSERT INTO diff_summary (comparison_id, run_id, group_name, captured_at, run_status, object_type, db_name, total_objects, matched_objects, missing_objects, extra_objects, diff_objects, missing_and_diff_objects, divergent_objects, ignored_objects) VALUES ` + strings.Join(ph, ",")
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return 0, fmt.Errorf("insert diff_summary: %w", err)
		}
	}

	// diff_objects
	for start := 0; start < len(result.Objects); start += bulkBatchSize {
		end := min(start+bulkBatchSize, len(result.Objects))
		batch := result.Objects[start:end]
		ph := make([]string, len(batch))
		args := make([]any, 0, len(batch)*11)
		for i, r := range batch {
			ph[i] = "(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"
			args = append(args,
				compID, string(r.Key.Type), r.Key.LogicalOwner, r.Key.Name,
				string(r.Status), r.VariantCount, r.PresentDBCount, r.MissingDBCount,
				r.RefLabel, r.MatrixSummary, r.DiffBrief,
			)
		}
		q := `INSERT INTO diff_objects (comparison_id, object_type, logical_owner, object_name, status, variant_count, present_db_count, missing_db_count, ref_label, matrix_summary, diff_brief) VALUES ` + strings.Join(ph, ",")
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return 0, fmt.Errorf("insert diff_objects: %w", err)
		}
	}

	// diff_object_variants
	for start := 0; start < len(result.Variants); start += bulkBatchSize {
		end := min(start+bulkBatchSize, len(result.Variants))
		batch := result.Variants[start:end]
		ph := make([]string, len(batch))
		args := make([]any, 0, len(batch)*9)
		for i, r := range batch {
			div := 0
			if r.IsDivergent {
				div = 1
			}
			ph[i] = "(?, ?, ?, ?, ?, ?, ?, ?, ?)"
			args = append(args,
				compID, string(r.Key.Type), r.Key.LogicalOwner, r.Key.Name,
				r.DBName, r.ActualOwner, r.VariantLabel, r.Fingerprint, div,
			)
		}
		q := `INSERT INTO diff_object_variants (comparison_id, object_type, logical_owner, object_name, db_name, actual_owner, variant_label, fingerprint, is_divergent) VALUES ` + strings.Join(ph, ",")
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return 0, fmt.Errorf("insert diff_object_variants: %w", err)
		}
	}

	// diff_details (byte-budget + row-count batching for large unified diffs)
	for start := 0; start < len(result.Details); {
		var ph []string
		var args []any
		bytesAcc := 0
		for start < len(result.Details) && len(ph) < bulkBatchSize {
			r := result.Details[start]
			rowBytes := len(r.RefValue) + len(r.OtherValue) + len(r.AffectedDBs) + 256
			if len(ph) > 0 && bytesAcc+rowBytes > bulkMaxPayloadByte {
				break
			}
			ph = append(ph, "(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)")
			args = append(args,
				compID, string(r.Key.Type), r.Key.LogicalOwner, r.Key.Name,
				r.DetailKind, r.ItemName, string(r.DiffAction),
				r.RefLabel, r.RefValue, r.OtherLabel, r.OtherValue,
				r.AffectedDBCount, r.AffectedDBs,
			)
			bytesAcc += rowBytes
			start++
		}
		q := `INSERT INTO diff_details (comparison_id, object_type, logical_owner, object_name, detail_kind, item_name, diff_action, ref_label, ref_value, other_label, other_value, affected_db_count, affected_dbs) VALUES ` + strings.Join(ph, ",")
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return 0, fmt.Errorf("insert diff_details: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit SaveComparison: %w", err)
	}
	return compID, nil
}

// LoadSnapshotForRecompare reloads healthy DBs, owner mappings, and normalized objects+canonical JSON.
func (s *MariaDBStore) LoadSnapshotForRecompare(
	ctx context.Context,
	groupName string,
	runID int64,
) (int64, model.RunStatus, time.Time, []string, map[string]map[string]string, []model.NormalizedObject, error) {
	var resolvedID int64
	var statusStr string
	var startedAt time.Time

	if runID == 0 {
		err := s.db.QueryRowContext(ctx,
			`SELECT r.run_id, r.status, r.started_at
			 FROM snapshot_runs r
			 WHERE r.group_name = ? AND r.status IN ('SUCCESS', 'PARTIAL')
			   AND EXISTS (SELECT 1 FROM snapshot_objects so WHERE so.run_id = r.run_id)
			 ORDER BY r.run_id DESC LIMIT 1`,
			groupName,
		).Scan(&resolvedID, &statusStr, &startedAt)
		if err != nil {
			return 0, "", time.Time{}, nil, nil, nil, fmt.Errorf("find latest retained snapshot run: %w", err)
		}
	} else {
		err := s.db.QueryRowContext(ctx,
			`SELECT r.run_id, r.status, r.started_at
			 FROM snapshot_runs r
			 WHERE r.group_name = ? AND r.run_id = ? AND r.status IN ('SUCCESS', 'PARTIAL')
			   AND EXISTS (SELECT 1 FROM snapshot_objects so WHERE so.run_id = r.run_id)`,
			groupName, runID,
		).Scan(&resolvedID, &statusStr, &startedAt)
		if err != nil {
			return 0, "", time.Time{}, nil, nil, nil, fmt.Errorf("load retained valid snapshot_run %d: %w", runID, err)
		}
	}

	// Healthy DBs from snapshot_db_runs
	var healthyDBs []string
	rows, err := s.db.QueryContext(ctx,
		`SELECT db_name FROM snapshot_db_runs WHERE run_id = ? AND status = 'SUCCESS' ORDER BY db_name`,
		resolvedID,
	)
	if err != nil {
		return 0, "", time.Time{}, nil, nil, nil, fmt.Errorf("load healthy dbs: %w", err)
	}
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			rows.Close()
			return 0, "", time.Time{}, nil, nil, nil, err
		}
		healthyDBs = append(healthyDBs, d)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, "", time.Time{}, nil, nil, nil, err
	}
	rows.Close()

	// Owner mappings
	dbLogicalToActual := make(map[string]map[string]string)
	oRows, err := s.db.QueryContext(ctx,
		`SELECT db_name, logical_owner, actual_owner FROM snapshot_db_owners WHERE run_id = ?`,
		resolvedID,
	)
	if err != nil {
		return 0, "", time.Time{}, nil, nil, nil, fmt.Errorf("load snapshot_db_owners: %w", err)
	}
	for oRows.Next() {
		var dbName, logical, actual string
		if err := oRows.Scan(&dbName, &logical, &actual); err != nil {
			oRows.Close()
			return 0, "", time.Time{}, nil, nil, nil, err
		}
		if dbLogicalToActual[dbName] == nil {
			dbLogicalToActual[dbName] = make(map[string]string)
		}
		dbLogicalToActual[dbName][logical] = actual
	}
	if err := oRows.Err(); err != nil {
		oRows.Close()
		return 0, "", time.Time{}, nil, nil, nil, err
	}
	oRows.Close()

	// Load distinct object_definitions ONCE for this run so 40+ DBs share immutable []byte slices in Go heap.
	defMap := make(map[string][]byte)
	defRows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT od.fingerprint, od.canonical_json
		 FROM snapshot_objects so
		 INNER JOIN object_definitions od ON od.fingerprint = so.fingerprint
		 WHERE so.run_id = ?`,
		resolvedID,
	)
	if err != nil {
		return 0, "", time.Time{}, nil, nil, nil, fmt.Errorf("load object_definitions for run %d: %w", resolvedID, err)
	}
	for defRows.Next() {
		var fp, jsonStr string
		if err := defRows.Scan(&fp, &jsonStr); err != nil {
			defRows.Close()
			return 0, "", time.Time{}, nil, nil, nil, err
		}
		defMap[fp] = []byte(jsonStr)
	}
	if err := defRows.Err(); err != nil {
		defRows.Close()
		return 0, "", time.Time{}, nil, nil, nil, err
	}
	defRows.Close()

	// Snapshot objects (lightweight scan, attaching shared []byte from defMap)
	objRows, err := s.db.QueryContext(ctx,
		`SELECT db_name, object_type, logical_owner, actual_owner, object_name, fingerprint
		 FROM snapshot_objects
		 WHERE run_id = ?`,
		resolvedID,
	)
	if err != nil {
		return 0, "", time.Time{}, nil, nil, nil, fmt.Errorf("load snapshot_objects: %w", err)
	}
	defer objRows.Close()

	var objects []model.NormalizedObject
	for objRows.Next() {
		var o model.NormalizedObject
		var typ string
		if err := objRows.Scan(&o.DBName, &typ, &o.Key.LogicalOwner, &o.ActualOwner, &o.Key.Name, &o.Fingerprint); err != nil {
			return 0, "", time.Time{}, nil, nil, nil, err
		}
		o.Key.Type = model.ObjectType(typ)
		o.CanonicalJSON = defMap[o.Fingerprint]
		objects = append(objects, o)
	}
	if err := objRows.Err(); err != nil {
		return 0, "", time.Time{}, nil, nil, nil, err
	}

	return resolvedID, model.RunStatus(statusStr), startedAt, healthyDBs, dbLogicalToActual, objects, nil
}

// ListRetainedSnapshotRunIDs returns run_ids (newest first) that still have snapshot_objects stored.
func (s *MariaDBStore) ListRetainedSnapshotRunIDs(ctx context.Context, groupName string) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT r.run_id
		 FROM snapshot_runs r
		 INNER JOIN snapshot_objects so ON so.run_id = r.run_id
		 WHERE r.group_name = ? AND r.status IN ('SUCCESS', 'PARTIAL')
		 ORDER BY r.run_id DESC`,
		groupName,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// CleanupRetention prunes snapshot_objects beyond the latest keepRuns runs and deletes
// unreferenced orphan fingerprints from object_definitions, while preserving diff_summary history.
func (s *MariaDBStore) CleanupRetention(ctx context.Context, groupName string, keepRuns int) (RetentionStats, error) {
	var stats RetentionStats
	if keepRuns < 1 {
		return stats, nil
	}

	ids, err := s.ListRetainedSnapshotRunIDs(ctx, groupName)
	if err != nil {
		return stats, fmt.Errorf("list retained runs: %w", err)
	}
	if len(ids) <= keepRuns {
		return stats, nil
	}

	pruneIDs := ids[keepRuns:]
	stats.PrunedRunCount = len(pruneIDs)
	ph := make([]string, len(pruneIDs))
	args := make([]any, len(pruneIDs))
	for i, id := range pruneIDs {
		ph[i] = "?"
		args[i] = id
	}
	inClause := strings.Join(ph, ",")

	res, err := s.db.ExecContext(ctx, `DELETE FROM snapshot_objects WHERE run_id IN (`+inClause+`)`, args...)
	if err != nil {
		return stats, fmt.Errorf("prune snapshot_objects: %w", err)
	}
	stats.PrunedSnapshotRows, _ = res.RowsAffected()

	if _, err := s.db.ExecContext(ctx, `DELETE FROM snapshot_db_owners WHERE run_id IN (`+inClause+`)`, args...); err != nil {
		return stats, fmt.Errorf("prune snapshot_db_owners: %w", err)
	}

	// Prune heavy diff_details / diff_object_variants / diff_objects for pruned runs (keeping diff_summary permanently)
	// so orphan fingerprints in object_definitions can actually be reclaimed.
	for _, tbl := range []string{"diff_details", "diff_object_variants", "diff_objects"} {
		q := `DELETE t FROM ` + tbl + ` t INNER JOIN comparison_runs cr ON cr.comparison_id = t.comparison_id WHERE cr.run_id IN (` + inClause + `)`
		if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
			return stats, fmt.Errorf("prune %s: %w", tbl, err)
		}
	}

	// Delete orphan definitions no longer referenced by any snapshot_objects or diff_object_variants.
	orphanRes, err := s.db.ExecContext(ctx,
		`DELETE od FROM object_definitions od
		 LEFT JOIN snapshot_objects so ON so.fingerprint = od.fingerprint
		 LEFT JOIN diff_object_variants dv ON dv.fingerprint = od.fingerprint
		 WHERE so.fingerprint IS NULL AND dv.fingerprint IS NULL`,
	)
	if err != nil {
		return stats, fmt.Errorf("prune orphan object_definitions: %w", err)
	}
	stats.PrunedOrphanDefs, _ = orphanRes.RowsAffected()

	return stats, nil
}
