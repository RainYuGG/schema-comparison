package diff

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/RainYuGG/schema-comparison/internal/model"
	"github.com/RainYuGG/schema-comparison/internal/normalize"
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

func TestBuildDetailsStructuredAndUnifiedDiff(t *testing.T) {
	// 1. TABLE
	refTbl := mustJSON(t, normalize.CanonicalTable{
		Partitioned: "YES",
		Columns: []normalize.CanonicalTableColumn{
			{Name: "AMT", DataType: "NUMBER", DataPrecision: intP(12), DataScale: intP(2), Nullable: "N"},
			{Name: "NOTE", DataType: "VARCHAR2", CharUsed: "C", CharLength: 100, Nullable: "Y"},
		},
		PartitionPolicy: &normalize.CanonicalPartitionPolicy{
			PartitioningType: "RANGE", Interval: "NUMTOYMINTERVAL(1,'MONTH')", PartKeyColumns: []string{"DT"},
		},
	})
	otherTbl := mustJSON(t, normalize.CanonicalTable{
		Partitioned: "YES",
		Columns: []normalize.CanonicalTableColumn{
			{Name: "AMT", DataType: "NUMBER", DataPrecision: intP(10), DataScale: intP(2), Nullable: "Y"},
		},
		Constraints: []normalize.CanonicalConstraint{
			{LogicalKey: "UK_EXTRA", Name: "UK_EXTRA", Type: "U", Columns: []string{"AMT"}},
		},
		PartitionPolicy: &normalize.CanonicalPartitionPolicy{
			PartitioningType: "RANGE", Interval: "NUMTODSINTERVAL(1,'DAY')", PartKeyColumns: []string{"DT"},
		},
	})
	tblDetails, brief, err := BuildDetails(model.ObjTable, "V1", refTbl, "V2", otherTbl, []string{"F17", "F18"}, 16384)
	if err != nil || len(tblDetails) < 4 || brief == "" {
		t.Fatalf("TABLE BuildDetails = (%d details, brief=%q, err=%v)", len(tblDetails), brief, err)
	}
	if tblDetails[0].AffectedDBs != "F17,F18" || tblDetails[0].AffectedDBCount != 2 {
		t.Fatalf("affected_dbs format mismatch: %+v", tblDetails[0])
	}

	// 2. TABLE_PARTITION
	refTP := mustJSON(t, normalize.CanonicalTablePartitions{
		PartitioningType: "RANGE",
		Partitions: []normalize.CanonicalPartition{
			{LogicalKey: "P202612", Name: "P202612", HighValue: "TIMESTAMP' 2027-01-01 00:00:00'"},
			{LogicalKey: "P202701", Name: "P202701", HighValue: "TIMESTAMP' 2027-02-01 00:00:00'"},
		},
	})
	otherTP := mustJSON(t, normalize.CanonicalTablePartitions{
		PartitioningType: "RANGE",
		Partitions: []normalize.CanonicalPartition{
			{LogicalKey: "P202612", Name: "P202612", HighValue: "MAXVALUE"},
		},
	})
	tpDetails, _, err := BuildDetails(model.ObjTablePartition, "V1", refTP, "V2", otherTP, []string{"F12"}, 16384)
	if err != nil || len(tpDetails) != 2 {
		t.Fatalf("TABLE_PARTITION BuildDetails = (%+v, err=%v), want 2 diffs", tpDetails, err)
	}

	// 3. INDEX
	refIdx := mustJSON(t, normalize.CanonicalIndex{
		TableOwner: "SAR", TableName: "LOT", IndexType: "NORMAL", Uniqueness: "UNIQUE",
		Columns: []normalize.CanonicalIndexColumn{{Position: 1, ColumnExpr: "A", Descend: "ASC"}, {Position: 2, ColumnExpr: "B", Descend: "ASC"}},
	})
	otherIdx := mustJSON(t, normalize.CanonicalIndex{
		TableOwner: "SAR", TableName: "LOT", IndexType: "NORMAL", Uniqueness: "NONUNIQUE",
		Columns: []normalize.CanonicalIndexColumn{{Position: 1, ColumnExpr: "B", Descend: "ASC"}, {Position: 2, ColumnExpr: "A", Descend: "ASC"}},
	})
	idxDetails, _, err := BuildDetails(model.ObjIndex, "V1", refIdx, "V2", otherIdx, []string{"F12"}, 16384)
	if err != nil || len(idxDetails) < 2 {
		t.Fatalf("INDEX BuildDetails = (%+v, err=%v)", idxDetails, err)
	}

	// 4. SYNONYM
	refSyn := mustJSON(t, normalize.CanonicalSynonym{TableOwner: "SAR", TableName: "LOT"})
	otherSyn := mustJSON(t, normalize.CanonicalSynonym{TableOwner: "SAR", TableName: "LOT_OLD", DBLink: "REMOTE_DB"})
	synDetails, _, err := BuildDetails(model.ObjSynonym, "V1", refSyn, "V2", otherSyn, []string{"F12"}, 16384)
	if err != nil || len(synDetails) < 2 {
		t.Fatalf("SYNONYM BuildDetails = (%+v, err=%v)", synDetails, err)
	}

	// 5. TAB_PRIV
	refPriv := mustJSON(t, normalize.CanonicalTabPriv{
		TableName: "LOT", ObjectType: "TABLE", Grantee: "SAR_RO",
		Privileges: []normalize.CanonicalPrivItem{{Privilege: "DELETE", Grantable: "NO"}, {Privilege: "INSERT", Grantable: "NO"}, {Privilege: "SELECT", Grantable: "NO"}},
	})
	otherPriv := mustJSON(t, normalize.CanonicalTabPriv{
		TableName: "LOT", ObjectType: "TABLE", Grantee: "SAR_RO",
		Privileges: []normalize.CanonicalPrivItem{{Privilege: "SELECT", Grantable: "NO"}},
	})
	privDetails, _, err := BuildDetails(model.ObjTabPriv, "V1", refPriv, "V2", otherPriv, []string{"F12"}, 16384)
	if err != nil || len(privDetails) != 2 {
		t.Fatalf("TAB_PRIV BuildDetails = (%+v, err=%v), want 2 missing privs", privDetails, err)
	}

	// 6. SEQUENCE
	refSeq := mustJSON(t, normalize.CanonicalSequence{MinValue: "1", MaxValue: "999", IncrementBy: "1", CacheSize: "20"})
	otherSeq := mustJSON(t, normalize.CanonicalSequence{MinValue: "1", MaxValue: "999", IncrementBy: "10", CacheSize: "100"})
	seqDetails, _, err := BuildDetails(model.ObjSequence, "V1", refSeq, "V2", otherSeq, []string{"F12"}, 16384)
	if err != nil || len(seqDetails) != 2 {
		t.Fatalf("SEQUENCE BuildDetails = (%+v, err=%v), want 2 diffs", seqDetails, err)
	}

	// 7. VIEW / TRIGGER / PLSQL unified diff + truncation
	longA := strings.Repeat("  x := 1;\n", 40)
	longB := strings.Repeat("  x := 2;\n", 40)
	refPL := mustJSON(t, normalize.CanonicalPLSQL{SubType: "PACKAGE_BODY", Source: longA})
	otherPL := mustJSON(t, normalize.CanonicalPLSQL{SubType: "PACKAGE_BODY", Source: longB})
	plDetails, _, err := BuildDetails(model.ObjPLSQL, "V1", refPL, "V2", otherPL, []string{"F12"}, 200)
	if err != nil || len(plDetails) != 1 {
		t.Fatalf("PLSQL BuildDetails = (%+v, err=%v)", plDetails, err)
	}
	if plDetails[0].DetailKind != "SOURCE_DIFF" || !strings.Contains(plDetails[0].OtherValue, "truncated") {
		t.Fatalf("expected truncated SOURCE_DIFF, got %+v", plDetails[0])
	}
}

func TestBuildDetailsUTF8SafeTruncationAndItemNameCapAndHashPartitions(t *testing.T) {
	// 1. Multi-byte UTF-8 truncation must always produce valid UTF-8
	zhA := strings.Repeat("-- 這是中文註解測試行\n", 30)
	zhB := strings.Repeat("-- 這是另一個中文註解\n", 30)
	refPL := mustJSON(t, normalize.CanonicalPLSQL{SubType: "PACKAGE_BODY", Source: zhA})
	otherPL := mustJSON(t, normalize.CanonicalPLSQL{SubType: "PACKAGE_BODY", Source: zhB})
	for maxB := 50; maxB < 75; maxB++ {
		dets, _, err := BuildDetails(model.ObjPLSQL, "V1", refPL, "V2", otherPL, []string{"F12"}, maxB)
		if err != nil || len(dets) != 1 {
			t.Fatalf("maxB=%d err=%v", maxB, err)
		}
		if !utf8.ValidString(dets[0].OtherValue) {
			t.Fatalf("maxB=%d produced invalid UTF-8 string!", maxB)
		}
	}

	// 2. Wide constraint logical key > 256 runes capped safely in diff_details.ItemName
	wideKey := "~GEN:C:" + strings.Repeat("STATUS IN ('A','B','C') AND ", 20)
	refTbl := mustJSON(t, normalize.CanonicalTable{
		Columns: []normalize.CanonicalTableColumn{
			{Name: "OBJ_COL", DataType: "MY_TYPE", DataTypeOwner: "SAR", Nullable: "Y"},
		},
		Constraints: []normalize.CanonicalConstraint{
			{LogicalKey: wideKey, Type: "C", SearchCondition: wideKey},
		},
	})
	otherTbl := mustJSON(t, normalize.CanonicalTable{
		Columns: []normalize.CanonicalTableColumn{
			{Name: "OBJ_COL", DataType: "MY_TYPE", DataTypeOwner: "CIM", Nullable: "Y"},
		},
	})
	tDets, _, err := BuildDetails(model.ObjTable, "V1", refTbl, "V2", otherTbl, []string{"F12"}, 16384)
	if err != nil || len(tDets) != 2 {
		t.Fatalf("expected 2 TABLE details (DataTypeOwner + wide constraint), got %+v (err=%v)", tDets, err)
	}
	for _, d := range tDets {
		if len([]rune(d.ItemName)) > 256 {
			t.Fatalf("ItemName len = %d exceeds 256: %q", len([]rune(d.ItemName)), d.ItemName)
		}
	}

	// 3. HASH partition count difference (4 vs 2 SYS_P* partitions with empty HIGH_VALUE) must produce detail
	refHash := mustJSON(t, normalize.CanonicalTablePartitions{
		PartitioningType: "HASH",
		Partitions: []normalize.CanonicalPartition{
			{LogicalKey: "~AUTO:"}, {LogicalKey: "~AUTO:"}, {LogicalKey: "~AUTO:"}, {LogicalKey: "~AUTO:"},
		},
	})
	otherHash := mustJSON(t, normalize.CanonicalTablePartitions{
		PartitioningType: "HASH",
		Partitions: []normalize.CanonicalPartition{
			{LogicalKey: "~AUTO:"}, {LogicalKey: "~AUTO:"},
		},
	})
	hDets, _, err := BuildDetails(model.ObjTablePartition, "V1", refHash, "V2", otherHash, []string{"F12"}, 16384)
	if err != nil || len(hDets) == 0 {
		t.Fatalf("HASH partition count mismatch 4 vs 2 must produce detail rows, got %+v (err=%v)", hDets, err)
	}

	// 4. INDEX PREFIX_LENGTH and TRIGGER BaseObjectType/ColumnName/ReferencingNames must produce details
	refIdx := mustJSON(t, normalize.CanonicalIndex{TableOwner: "SAR", TableName: "LOT", IndexType: "NORMAL", Uniqueness: "NONUNIQUE", PrefixLength: intP(1)})
	otherIdx := mustJSON(t, normalize.CanonicalIndex{TableOwner: "SAR", TableName: "LOT", IndexType: "NORMAL", Uniqueness: "NONUNIQUE", PrefixLength: intP(2)})
	ixDets, _, _ := BuildDetails(model.ObjIndex, "V1", refIdx, "V2", otherIdx, []string{"F12"}, 16384)
	if len(ixDets) == 0 {
		t.Fatalf("INDEX PREFIX_LENGTH mismatch must produce detail row")
	}

	refTrg := mustJSON(t, normalize.CanonicalTrigger{BaseObjectType: "TABLE", ColumnName: "A", ReferencingNames: "NEW AS N"})
	otherTrg := mustJSON(t, normalize.CanonicalTrigger{BaseObjectType: "VIEW", ColumnName: "B", ReferencingNames: "NEW AS NEW"})
	trgDets, _, _ := BuildDetails(model.ObjTrigger, "V1", refTrg, "V2", otherTrg, []string{"F12"}, 16384)
	if len(trgDets) != 3 {
		t.Fatalf("TRIGGER BaseObjectType/ColumnName/ReferencingNames expected 3 details, got %+v", trgDets)
	}
}
