package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/RainYuGG/schema-comparison/internal/model"
)

// ComparisonMeta describes one comparison run for the Web UI selector and header.
type ComparisonMeta struct {
	ComparisonID int64              `json:"comparison_id"`
	RunID        int64              `json:"run_id"`
	GroupName    string             `json:"group_name"`
	RunStatus    model.RunStatus    `json:"run_status"`
	BaselineMode model.BaselineMode `json:"baseline_mode"`
	BaselineDB   string             `json:"baseline_db"`
	IsPrimary    bool               `json:"is_primary"`
	TotalDBs     int                `json:"total_dbs"`
	SuccessDBs   int                `json:"success_dbs"`
	FailedDBs    int                `json:"failed_dbs"`
	CreatedAt    time.Time          `json:"created_at"`
	Notes        string             `json:"notes,omitempty"`
}

// ComparisonTreeData bundles all MariaDB rows required to build the table-centric diff tree.
type ComparisonTreeData struct {
	Meta        ComparisonMeta
	Objects     []model.DiffObjectRow
	Variants    []model.DiffObjectVariantRow
	Details     []model.DiffDetailRow
	Definitions map[string][]byte // fingerprint -> canonical_json
}

// ListComparisons returns recent comparisons for a group (newest primary first).
func (s *MariaDBStore) ListComparisons(ctx context.Context, groupName string, limit int) ([]ComparisonMeta, error) {
	if limit <= 0 {
		limit = 30
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT c.comparison_id, c.run_id, c.group_name, c.run_status, c.baseline_mode, c.baseline_db,
		        c.is_primary, sr.total_dbs, sr.success_dbs, sr.failed_dbs, c.created_at, COALESCE(c.notes, '')
		 FROM comparison_runs c
		 INNER JOIN snapshot_runs sr ON sr.run_id = c.run_id
		 WHERE c.group_name = ?
		 ORDER BY c.is_primary DESC, c.run_id DESC, c.comparison_id DESC
		 LIMIT ?`,
		groupName, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list comparisons: %w", err)
	}
	defer rows.Close()

	var out []ComparisonMeta
	for rows.Next() {
		var m ComparisonMeta
		var statusStr, modeStr string
		var isPrim int
		if err := rows.Scan(
			&m.ComparisonID, &m.RunID, &m.GroupName, &statusStr, &modeStr, &m.BaselineDB,
			&isPrim, &m.TotalDBs, &m.SuccessDBs, &m.FailedDBs, &m.CreatedAt, &m.Notes,
		); err != nil {
			return nil, err
		}
		m.RunStatus = model.RunStatus(statusStr)
		m.BaselineMode = model.BaselineMode(modeStr)
		m.IsPrimary = isPrim == 1
		out = append(out, m)
	}
	return out, rows.Err()
}

// LoadComparisonTreeData loads all objects, variants, details, and distinct canonical definitions
// for comparisonID (or the latest primary comparison for groupName when comparisonID == 0).
func (s *MariaDBStore) LoadComparisonTreeData(ctx context.Context, groupName string, comparisonID int64) (*ComparisonTreeData, error) {
	var meta ComparisonMeta
	var statusStr, modeStr string
	var isPrim int

	if comparisonID == 0 {
		err := s.db.QueryRowContext(ctx,
			`SELECT c.comparison_id, c.run_id, c.group_name, c.run_status, c.baseline_mode, c.baseline_db,
			        c.is_primary, sr.total_dbs, sr.success_dbs, sr.failed_dbs, c.created_at, COALESCE(c.notes, '')
			 FROM comparison_runs c
			 INNER JOIN v_latest_comparison lc ON lc.comparison_id = c.comparison_id
			 INNER JOIN snapshot_runs sr ON sr.run_id = c.run_id
			 WHERE lc.group_name = ?`,
			groupName,
		).Scan(
			&meta.ComparisonID, &meta.RunID, &meta.GroupName, &statusStr, &modeStr, &meta.BaselineDB,
			&isPrim, &meta.TotalDBs, &meta.SuccessDBs, &meta.FailedDBs, &meta.CreatedAt, &meta.Notes,
		)
		if err != nil {
			if err == sql.ErrNoRows {
				return nil, fmt.Errorf("no comparison runs found for group %q", groupName)
			}
			return nil, fmt.Errorf("load latest comparison meta: %w", err)
		}
	} else {
		err := s.db.QueryRowContext(ctx,
			`SELECT c.comparison_id, c.run_id, c.group_name, c.run_status, c.baseline_mode, c.baseline_db,
			        c.is_primary, sr.total_dbs, sr.success_dbs, sr.failed_dbs, c.created_at, COALESCE(c.notes, '')
			 FROM comparison_runs c
			 INNER JOIN snapshot_runs sr ON sr.run_id = c.run_id
			 WHERE c.comparison_id = ?`,
			comparisonID,
		).Scan(
			&meta.ComparisonID, &meta.RunID, &meta.GroupName, &statusStr, &modeStr, &meta.BaselineDB,
			&isPrim, &meta.TotalDBs, &meta.SuccessDBs, &meta.FailedDBs, &meta.CreatedAt, &meta.Notes,
		)
		if err != nil {
			return nil, fmt.Errorf("load comparison %d meta: %w", comparisonID, err)
		}
	}
	meta.RunStatus = model.RunStatus(statusStr)
	meta.BaselineMode = model.BaselineMode(modeStr)
	meta.IsPrimary = isPrim == 1

	data := &ComparisonTreeData{
		Meta:        meta,
		Definitions: make(map[string][]byte),
	}

	// 1. diff_objects
	oRows, err := s.db.QueryContext(ctx,
		`SELECT object_type, logical_owner, object_name, status, variant_count, present_db_count, missing_db_count,
		        ref_label, matrix_summary, diff_brief
		 FROM diff_objects
		 WHERE comparison_id = ?
		 ORDER BY object_type, logical_owner, object_name`,
		meta.ComparisonID,
	)
	if err != nil {
		return nil, fmt.Errorf("load diff_objects: %w", err)
	}
	for oRows.Next() {
		var r model.DiffObjectRow
		var typ, st string
		if err := oRows.Scan(
			&typ, &r.Key.LogicalOwner, &r.Key.Name, &st,
			&r.VariantCount, &r.PresentDBCount, &r.MissingDBCount,
			&r.RefLabel, &r.MatrixSummary, &r.DiffBrief,
		); err != nil {
			oRows.Close()
			return nil, err
		}
		r.Key.Type = model.ObjectType(typ)
		r.Status = model.DiffStatus(st)
		data.Objects = append(data.Objects, r)
	}
	if err := oRows.Err(); err != nil {
		oRows.Close()
		return nil, err
	}
	oRows.Close()

	// 2. diff_object_variants
	vRows, err := s.db.QueryContext(ctx,
		`SELECT object_type, logical_owner, object_name, db_name, actual_owner, variant_label, fingerprint, is_divergent
		 FROM diff_object_variants
		 WHERE comparison_id = ?
		 ORDER BY object_type, logical_owner, object_name, db_name`,
		meta.ComparisonID,
	)
	if err != nil {
		return nil, fmt.Errorf("load diff_object_variants: %w", err)
	}
	for vRows.Next() {
		var r model.DiffObjectVariantRow
		var typ string
		var div int
		if err := vRows.Scan(
			&typ, &r.Key.LogicalOwner, &r.Key.Name, &r.DBName, &r.ActualOwner,
			&r.VariantLabel, &r.Fingerprint, &div,
		); err != nil {
			vRows.Close()
			return nil, err
		}
		r.Key.Type = model.ObjectType(typ)
		r.IsDivergent = div == 1
		data.Variants = append(data.Variants, r)
	}
	if err := vRows.Err(); err != nil {
		vRows.Close()
		return nil, err
	}
	vRows.Close()

	// 3. diff_details
	dRows, err := s.db.QueryContext(ctx,
		`SELECT object_type, logical_owner, object_name, detail_kind, item_name, diff_action,
		        ref_label, ref_value, other_label, other_value, affected_db_count, affected_dbs
		 FROM diff_details
		 WHERE comparison_id = ?
		 ORDER BY id`,
		meta.ComparisonID,
	)
	if err != nil {
		return nil, fmt.Errorf("load diff_details: %w", err)
	}
	for dRows.Next() {
		var r model.DiffDetailRow
		var typ, act string
		if err := dRows.Scan(
			&typ, &r.Key.LogicalOwner, &r.Key.Name, &r.DetailKind, &r.ItemName, &act,
			&r.RefLabel, &r.RefValue, &r.OtherLabel, &r.OtherValue, &r.AffectedDBCount, &r.AffectedDBs,
		); err != nil {
			dRows.Close()
			return nil, err
		}
		r.Key.Type = model.ObjectType(typ)
		r.DiffAction = model.DiffAction(act)
		data.Details = append(data.Details, r)
	}
	if err := dRows.Err(); err != nil {
		dRows.Close()
		return nil, err
	}
	dRows.Close()

	// 4. Distinct object_definitions referenced by this comparison's variants
	defRows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT od.fingerprint, od.canonical_json
		 FROM diff_object_variants v
		 INNER JOIN object_definitions od ON od.fingerprint = v.fingerprint
		 WHERE v.comparison_id = ? AND v.fingerprint != ''`,
		meta.ComparisonID,
	)
	if err != nil {
		return nil, fmt.Errorf("load comparison definitions: %w", err)
	}
	defer defRows.Close()
	for defRows.Next() {
		var fp, body string
		if err := defRows.Scan(&fp, &body); err != nil {
			return nil, err
		}
		data.Definitions[fp] = []byte(body)
	}
	return data, defRows.Err()
}
