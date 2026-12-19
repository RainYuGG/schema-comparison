package patch

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/RainYuGG/schema-comparison/internal/model"
	"github.com/RainYuGG/schema-comparison/internal/normalize"
	"github.com/RainYuGG/schema-comparison/internal/store"
)

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return b
}

func intP(v int) *int { return &v }

func TestClassifySeverityAndPatternClustering(t *testing.T) {
	if got := ClassifySeverity(model.ObjTable, "COLUMN", model.ActionMissing, model.StatusDiff); got != SevP0 {
		t.Fatalf("missing column severity = %s, want P0", got)
	}
	if got := ClassifySeverity(model.ObjTrigger, "TRIGGER_ATTR", model.ActionMismatch, model.StatusDiff); got != SevP2 {
		t.Fatalf("trigger attr severity = %s, want P2", got)
	}
	if got := ClassifySeverity(model.ObjIndex, "INDEX_COL", model.ActionMismatch, model.StatusDiff); got != SevP1 {
		t.Fatalf("index col severity = %s, want P1", got)
	}
	if got := ClassifySeverity(model.ObjTable, "OBJECT", model.ActionExtra, model.StatusExtra); got != SevP3 {
		t.Fatalf("extra table severity = %s, want P3", got)
	}

	// Pattern clustering: 3 tables missing the exact same INSERT privilege on F18 -> 1 cluster with ObjectCount == 3
	data := &store.ComparisonTreeData{
		Details: []model.DiffDetailRow{
			{Key: model.ObjectKey{Type: model.ObjTabPriv, LogicalOwner: "CIM", Name: "T1|TABLE|SAR_RO"}, DetailKind: "PRIV", ItemName: "INSERT", DiffAction: model.ActionMissing, RefLabel: "V1", RefValue: "INSERT GRANTABLE=NO", OtherLabel: "V2", OtherValue: "ABSENT", AffectedDBCount: 1, AffectedDBs: "F18"},
			{Key: model.ObjectKey{Type: model.ObjTabPriv, LogicalOwner: "CIM", Name: "T2|TABLE|SAR_RO"}, DetailKind: "PRIV", ItemName: "INSERT", DiffAction: model.ActionMissing, RefLabel: "V1", RefValue: "INSERT GRANTABLE=NO", OtherLabel: "V2", OtherValue: "ABSENT", AffectedDBCount: 1, AffectedDBs: "F18"},
			{Key: model.ObjectKey{Type: model.ObjTabPriv, LogicalOwner: "CIM", Name: "T3|TABLE|SAR_RO"}, DetailKind: "PRIV", ItemName: "INSERT", DiffAction: model.ActionMissing, RefLabel: "V1", RefValue: "INSERT GRANTABLE=NO", OtherLabel: "V2", OtherValue: "ABSENT", AffectedDBCount: 1, AffectedDBs: "F18"},
			{Key: model.ObjectKey{Type: model.ObjTable, LogicalOwner: "SAR", Name: "LOT"}, DetailKind: "COLUMN", ItemName: "NOTE", DiffAction: model.ActionMissing, RefLabel: "V1", RefValue: "VARCHAR2(50 CHAR) NULL", OtherLabel: "V2", OtherValue: "ABSENT", AffectedDBCount: 1, AffectedDBs: "F18"},
		},
	}

	patterns := BuildPatterns(data, PatternFilter{})
	if len(patterns) != 2 {
		t.Fatalf("len(patterns) = %d, want 2", len(patterns))
	}
	// P0 sorts ahead of P2 even when P2 has more objects
	if patterns[0].Severity != SevP0 || patterns[0].ObjectCount != 1 {
		t.Fatalf("patterns[0] = %+v, want P0 count=1", patterns[0])
	}
	if patterns[1].Severity != SevP2 || patterns[1].ObjectCount != 3 {
		t.Fatalf("patterns[1] = %+v, want P2 count=3", patterns[1])
	}
}

func TestGenerateDBPatchSQLSafeAndDestructiveStatements(t *testing.T) {
	tblKey := model.ObjectKey{Type: model.ObjTable, LogicalOwner: "SAR", Name: "LOT_HIST"}
	idxKey := model.ObjectKey{Type: model.ObjIndex, LogicalOwner: "SAR", Name: "IDX_LOT_DT"}
	privKey := model.ObjectKey{Type: model.ObjTabPriv, LogicalOwner: "CIM", Name: "STEP|TABLE|SAR_RO"}
	synKey := model.ObjectKey{Type: model.ObjSynonym, LogicalOwner: "PUBLIC", Name: "SYN_LOT"}
	extraKey := model.ObjectKey{Type: model.ObjTable, LogicalOwner: "SAR", Name: "LOT_BAK"}
	viewKey := model.ObjectKey{Type: model.ObjView, LogicalOwner: "SAR", Name: "V_LOT"}

	data := &store.ComparisonTreeData{
		Meta: store.ComparisonMeta{ComparisonID: 18, RunID: 18, GroupName: "default"},
		Objects: []model.DiffObjectRow{
			{Key: tblKey, Status: model.StatusDiff, RefLabel: "V1"},
			{Key: idxKey, Status: model.StatusMissing, RefLabel: "V1"},
			{Key: privKey, Status: model.StatusDiff, RefLabel: "V1"},
			{Key: synKey, Status: model.StatusMissing, RefLabel: "V1"},
			{Key: extraKey, Status: model.StatusExtra, RefLabel: "ABSENT"},
			{Key: viewKey, Status: model.StatusDiff, RefLabel: "V1"},
		},
		Variants: []model.DiffObjectVariantRow{
			{Key: tblKey, DBName: "F12", ActualOwner: "F12SAR", VariantLabel: "V1", Fingerprint: "fp-tbl-ref", IsDivergent: false},
			{Key: tblKey, DBName: "F18", ActualOwner: "F18SAR", VariantLabel: "V2", Fingerprint: "fp-tbl-f18", IsDivergent: true},
			{Key: idxKey, DBName: "F12", ActualOwner: "F12SAR", VariantLabel: "V1", Fingerprint: "fp-idx-ref", IsDivergent: false},
			{Key: idxKey, DBName: "F18", ActualOwner: "F18SAR", VariantLabel: "MISSING", Fingerprint: "", IsDivergent: true},
			{Key: privKey, DBName: "F12", ActualOwner: "CIM", VariantLabel: "V1", Fingerprint: "fp-priv-ref", IsDivergent: false},
			{Key: privKey, DBName: "F18", ActualOwner: "CIM", VariantLabel: "V2", Fingerprint: "fp-priv-f18", IsDivergent: true},
			{Key: synKey, DBName: "F12", ActualOwner: "PUBLIC", VariantLabel: "V1", Fingerprint: "fp-syn-ref", IsDivergent: false},
			{Key: synKey, DBName: "F18", ActualOwner: "PUBLIC", VariantLabel: "MISSING", Fingerprint: "", IsDivergent: true},
			{Key: extraKey, DBName: "F18", ActualOwner: "F18SAR", VariantLabel: "EXTRA", Fingerprint: "fp-extra", IsDivergent: true},
			{Key: viewKey, DBName: "F12", ActualOwner: "F12SAR", VariantLabel: "V1", Fingerprint: "fp-view-ref", IsDivergent: false},
			{Key: viewKey, DBName: "F18", ActualOwner: "F18SAR", VariantLabel: "V2", Fingerprint: "fp-view-f18", IsDivergent: true},
		},
		Details: []model.DiffDetailRow{
			{Key: tblKey, DetailKind: "COLUMN", ItemName: "NOTE", DiffAction: model.ActionMissing, RefLabel: "V1", RefValue: "VARCHAR2(200 CHAR) NULL", OtherLabel: "V2", OtherValue: "ABSENT", AffectedDBCount: 1, AffectedDBs: "F18"},
			{Key: tblKey, DetailKind: "COLUMN", ItemName: "AMOUNT", DiffAction: model.ActionMismatch, RefLabel: "V1", RefValue: "NUMBER(12,2) NOT NULL", OtherLabel: "V2", OtherValue: "NUMBER(10,2) NULL", AffectedDBCount: 1, AffectedDBs: "F18"},
			{Key: idxKey, DetailKind: "OBJECT", ItemName: "IDX_LOT_DT", DiffAction: model.ActionMissing, RefLabel: "V1", RefValue: "PRESENT", OtherLabel: "MISSING", OtherValue: "ABSENT", AffectedDBCount: 1, AffectedDBs: "F18"},
			{Key: privKey, DetailKind: "PRIV", ItemName: "INSERT", DiffAction: model.ActionMissing, RefLabel: "V1", RefValue: "INSERT GRANTABLE=NO", OtherLabel: "V2", OtherValue: "ABSENT", AffectedDBCount: 1, AffectedDBs: "F18"},
			{Key: synKey, DetailKind: "OBJECT", ItemName: "SYN_LOT", DiffAction: model.ActionMissing, RefLabel: "V1", RefValue: "PRESENT", OtherLabel: "MISSING", OtherValue: "ABSENT", AffectedDBCount: 1, AffectedDBs: "F18"},
			{Key: extraKey, DetailKind: "OBJECT", ItemName: "LOT_BAK", DiffAction: model.ActionExtra, RefLabel: "ABSENT", RefValue: "ABSENT", OtherLabel: "EXTRA", OtherValue: "exists on 1 DB(s)", AffectedDBCount: 1, AffectedDBs: "F18"},
			{Key: viewKey, DetailKind: "SOURCE_DIFF", ItemName: "VIEW_SQL", DiffAction: model.ActionMismatch, RefLabel: "V1", RefValue: "30 chars", OtherLabel: "V2", OtherValue: "-old\n+new", AffectedDBCount: 1, AffectedDBs: "F18"},
		},
		Definitions: map[string][]byte{
			"fp-tbl-ref": mustJSON(t, normalize.CanonicalTable{
				Columns: []normalize.CanonicalTableColumn{
					{Name: "NOTE", DataType: "VARCHAR2", CharUsed: "C", CharLength: 200, Nullable: "Y"},
					{Name: "AMOUNT", DataType: "NUMBER", DataPrecision: intP(12), DataScale: intP(2), Nullable: "N"},
				},
			}),
			"fp-idx-ref": mustJSON(t, normalize.CanonicalIndex{
				TableOwner: "SAR", TableName: "LOT_HIST", IndexType: "NORMAL", Uniqueness: "UNIQUE",
				Columns: []normalize.CanonicalIndexColumn{
					{Position: 1, ColumnExpr: "CREATED_AT", Descend: "ASC"},
					{Position: 2, ColumnExpr: "ID", Descend: "DESC"},
				},
			}),
			"fp-priv-ref": mustJSON(t, normalize.CanonicalTabPriv{
				TableName: "STEP", ObjectType: "TABLE", Grantee: "SAR_RO",
				Privileges: []normalize.CanonicalPrivItem{{Privilege: "INSERT", Grantable: "NO"}},
			}),
			"fp-syn-ref": mustJSON(t, normalize.CanonicalSynonym{
				TableOwner: "SAR", TableName: "LOT_HIST",
			}),
			"fp-view-ref": mustJSON(t, normalize.CanonicalView{
				Text: "SELECT ID FROM {{OWNER:SAR}}.LOT_HIST",
			}),
		},
	}

	script, err := GenerateDBPatchSQL(data, SQLGenOptions{DBName: "F18"})
	if err != nil {
		t.Fatalf("GenerateDBPatchSQL: %v", err)
	}
	sqlText := script.SQL

	mustContain := []string{
		`ALTER TABLE F18SAR.LOT_HIST ADD (NOTE VARCHAR2(200 CHAR));`,
		`ALTER TABLE F18SAR.LOT_HIST MODIFY (AMOUNT NUMBER(12,2) NOT NULL);`,
		`CREATE UNIQUE INDEX F18SAR.IDX_LOT_DT ON F18SAR.LOT_HIST (CREATED_AT ASC, ID DESC);`,
		`GRANT INSERT ON CIM.STEP TO SAR_RO;`,
		`CREATE OR REPLACE PUBLIC SYNONYM SYN_LOT FOR F18SAR.LOT_HIST;`,
		`-- [REVIEW BEFORE RUN] DROP TABLE F18SAR.LOT_BAK;`,
		`CREATE OR REPLACE VIEW F18SAR.V_LOT AS`,
		`SELECT ID FROM F18SAR.LOT_HIST;`,
	}
	for _, want := range mustContain {
		if !strings.Contains(sqlText, want) {
			t.Fatalf("generated SQL missing expected statement:\nWANT: %s\nGOT:\n%s", want, sqlText)
		}
	}
}
