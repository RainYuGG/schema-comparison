package web

import (
	"encoding/json"
	"testing"

	"github.com/RainYuGG/schema-comparison/internal/model"
	"github.com/RainYuGG/schema-comparison/internal/normalize"
	"github.com/RainYuGG/schema-comparison/internal/store"
)

func mustJSONBytes(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return b
}

func TestBuildTreeGroupsTableChildrenAndSeparatesMatchedFromDivergent(t *testing.T) {
	tblKey := model.ObjectKey{Type: model.ObjTable, LogicalOwner: "SAR", Name: "LOT_HIST"}
	tpKey := model.ObjectKey{Type: model.ObjTablePartition, LogicalOwner: "SAR", Name: "LOT_HIST"}
	idxKey := model.ObjectKey{Type: model.ObjIndex, LogicalOwner: "SAR", Name: "IDX_LOT_DT"}
	trgKey := model.ObjectKey{Type: model.ObjTrigger, LogicalOwner: "SAR", Name: "TRG_LOT_BI"}
	synKey := model.ObjectKey{Type: model.ObjSynonym, LogicalOwner: "PUBLIC", Name: "SYN_LOT_HIST"}
	privKey := model.ObjectKey{Type: model.ObjTabPriv, LogicalOwner: "SAR", Name: "LOT_HIST|TABLE|SAR_RO"}
	viewKey := model.ObjectKey{Type: model.ObjView, LogicalOwner: "SAR", Name: "V_LOT_SUMMARY"}

	data := &store.ComparisonTreeData{
		Meta: store.ComparisonMeta{ComparisonID: 18, RunID: 18, GroupName: "default", RunStatus: model.RunSuccess, TotalDBs: 42, SuccessDBs: 42},
		Objects: []model.DiffObjectRow{
			{Key: tblKey, Status: model.StatusDiff, VariantCount: 2, PresentDBCount: 42, RefLabel: "V1", MatrixSummary: "V1(40 DBs) | V2(2): F17, F18"},
			{Key: tpKey, Status: model.StatusMissing, VariantCount: 1, PresentDBCount: 41, MissingDBCount: 1, RefLabel: "V1", MatrixSummary: "V1(41 DBs) | MISSING(1): F12"},
			{Key: idxKey, Status: model.StatusMatch, VariantCount: 1, PresentDBCount: 42, RefLabel: "V1", MatrixSummary: "V1(42 DBs)"},
			{Key: trgKey, Status: model.StatusMatch, VariantCount: 1, PresentDBCount: 42, RefLabel: "V1", MatrixSummary: "V1(42 DBs)"},
			{Key: synKey, Status: model.StatusMatch, VariantCount: 1, PresentDBCount: 42, RefLabel: "V1", MatrixSummary: "V1(42 DBs)"},
			{Key: privKey, Status: model.StatusDiff, VariantCount: 2, PresentDBCount: 42, RefLabel: "V1", MatrixSummary: "V1(41 DBs) | V2(1): F18"},
			{Key: viewKey, Status: model.StatusDiff, VariantCount: 2, PresentDBCount: 42, RefLabel: "V1", MatrixSummary: "V1(41 DBs) | V2(1): F12"},
		},
		Variants: []model.DiffObjectVariantRow{
			{Key: tblKey, DBName: "F12", ActualOwner: "F12SAR", VariantLabel: "V1", Fingerprint: "fp-tbl", IsDivergent: false},
			{Key: tblKey, DBName: "F17", ActualOwner: "F17SAR", VariantLabel: "V2", Fingerprint: "fp-tbl-v2", IsDivergent: true},
			{Key: tpKey, DBName: "F12", ActualOwner: "F12SAR", VariantLabel: "MISSING", Fingerprint: "", IsDivergent: true},
			{Key: tpKey, DBName: "F17", ActualOwner: "F17SAR", VariantLabel: "V1", Fingerprint: "fp-tp", IsDivergent: false},
			{Key: idxKey, DBName: "F12", ActualOwner: "F12SAR", VariantLabel: "V1", Fingerprint: "fp-idx", IsDivergent: false},
			{Key: trgKey, DBName: "F12", ActualOwner: "F12SAR", VariantLabel: "V1", Fingerprint: "fp-trg", IsDivergent: false},
			{Key: synKey, DBName: "F12", ActualOwner: "PUBLIC", VariantLabel: "V1", Fingerprint: "fp-syn", IsDivergent: false},
			{Key: privKey, DBName: "F18", ActualOwner: "F18SAR", VariantLabel: "V2", Fingerprint: "fp-priv", IsDivergent: true},
			{Key: viewKey, DBName: "F12", ActualOwner: "F12SAR", VariantLabel: "V2", Fingerprint: "fp-view", IsDivergent: true},
		},
		Details: []model.DiffDetailRow{
			{Key: tblKey, DetailKind: "COLUMN", ItemName: "AMOUNT", DiffAction: model.ActionMismatch, RefLabel: "V1", RefValue: "NUMBER(12,2)", OtherLabel: "V2", OtherValue: "NUMBER(10,2)", AffectedDBCount: 2, AffectedDBs: "F17,F18"},
			{Key: tpKey, DetailKind: "OBJECT", ItemName: "LOT_HIST", DiffAction: model.ActionMissing, RefLabel: "V1", RefValue: "PRESENT", OtherLabel: "MISSING", OtherValue: "ABSENT", AffectedDBCount: 1, AffectedDBs: "F12"},
			{Key: privKey, DetailKind: "PRIV", ItemName: "INSERT", DiffAction: model.ActionMissing, RefLabel: "V1", RefValue: "INSERT", OtherLabel: "V2", OtherValue: "ABSENT", AffectedDBCount: 1, AffectedDBs: "F18"},
			{Key: viewKey, DetailKind: "SOURCE_DIFF", ItemName: "VIEW_SQL", DiffAction: model.ActionMismatch, RefLabel: "V1", RefValue: "100 chars", OtherLabel: "V2", OtherValue: "--- V1\n+++ V2\n-a\n+b", AffectedDBCount: 1, AffectedDBs: "F12"},
		},
		Definitions: map[string][]byte{
			"fp-tbl": mustJSONBytes(t, normalize.CanonicalTable{
				Columns: []normalize.CanonicalTableColumn{
					{Name: "ID", DataType: "NUMBER", Nullable: "N"},
					{Name: "AMOUNT", DataType: "NUMBER", Nullable: "N"},
				},
				Constraints: []normalize.CanonicalConstraint{
					{LogicalKey: "PK_LOT", Name: "PK_LOT", Type: "P", Columns: []string{"ID"}},
				},
			}),
			"fp-tp": mustJSONBytes(t, normalize.CanonicalTablePartitions{
				PartitioningType: "RANGE",
				Partitions:       []normalize.CanonicalPartition{{LogicalKey: "P202612", Name: "P202612", HighValue: "100"}},
			}),
			"fp-idx":  mustJSONBytes(t, normalize.CanonicalIndex{TableOwner: "SAR", TableName: "LOT_HIST", IndexType: "NORMAL", Uniqueness: "NONUNIQUE"}),
			"fp-trg":  mustJSONBytes(t, normalize.CanonicalTrigger{TableOwner: "SAR", TableName: "LOT_HIST", Status: "ENABLED"}),
			"fp-syn":  mustJSONBytes(t, normalize.CanonicalSynonym{TableOwner: "SAR", TableName: "LOT_HIST"}),
			"fp-priv": mustJSONBytes(t, normalize.CanonicalTabPriv{TableName: "LOT_HIST", ObjectType: "TABLE", Grantee: "SAR_RO"}),
			"fp-view": mustJSONBytes(t, normalize.CanonicalView{Text: "SELECT 1 FROM DUAL"}),
		},
	}

	tree := BuildTree(data)
	if len(tree.Tables) != 1 {
		t.Fatalf("len(Tables) = %d, want 1", len(tree.Tables))
	}
	tbl := tree.Tables[0]
	if tbl.LogicalOwner != "SAR" || tbl.TableName != "LOT_HIST" {
		t.Fatalf("unexpected table node: %s.%s", tbl.LogicalOwner, tbl.TableName)
	}
	if tbl.PerDBOwners["F12"] != "F12SAR" {
		t.Fatalf("PerDBOwners[F12] = %q, want F12SAR", tbl.PerDBOwners["F12"])
	}
	// Columns branch: 2 total (ID matched, AMOUNT divergent) -> matchedCount=1, divergentCount=1
	if tbl.Columns.MatchedCount != 1 || tbl.Columns.DivergentCount != 1 {
		t.Fatalf("Columns branch = %+v, want matched=1 divergent=1", tbl.Columns)
	}
	// Constraints branch: 1 matched, 0 divergent (collapsible!)
	if tbl.Constraints.MatchedCount != 1 || tbl.Constraints.DivergentCount != 0 {
		t.Fatalf("Constraints branch = %+v, want matched=1 divergent=0", tbl.Constraints)
	}
	// Indexes & Triggers matched -> collapsible!
	if tbl.Indexes.MatchedCount != 1 || tbl.Indexes.DivergentCount != 0 {
		t.Fatalf("Indexes branch = %+v, want matched=1 divergent=0", tbl.Indexes)
	}
	if tbl.Triggers.MatchedCount != 1 || tbl.Triggers.DivergentCount != 0 {
		t.Fatalf("Triggers branch = %+v, want matched=1 divergent=0", tbl.Triggers)
	}
	// Partitions & Privs/Synonyms have divergent items attached to LOT_HIST
	if tbl.Partitions.DivergentCount != 1 {
		t.Fatalf("Partitions branch = %+v, want divergent=1", tbl.Partitions)
	}
	if tbl.SynonymsAndPrivs.MatchedCount != 1 || tbl.SynonymsAndPrivs.DivergentCount != 1 {
		t.Fatalf("SynonymsAndPrivs branch = %+v, want matched=1 divergent=1", tbl.SynonymsAndPrivs)
	}
	// Standalone VIEW preserved in Standalone list
	if len(tree.Standalone) != 1 || tree.Standalone[0].Key.Name != "V_LOT_SUMMARY" {
		t.Fatalf("Standalone = %+v, want V_LOT_SUMMARY", tree.Standalone)
	}
}
