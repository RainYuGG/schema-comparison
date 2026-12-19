package normalize

import (
	"testing"

	"github.com/RainYuGG/schema-comparison/internal/config"
	"github.com/RainYuGG/schema-comparison/internal/model"
)

func intPtr(v int) *int { return &v }

func findObj(t *testing.T, objs []model.NormalizedObject, typ model.ObjectType, owner, name string) model.NormalizedObject {
	t.Helper()
	for _, o := range objs {
		if o.Key.Type == typ && o.Key.LogicalOwner == owner && o.Key.Name == name {
			return o
		}
	}
	t.Fatalf("object (%s, %s, %s) not found in %d objects", typ, owner, name, len(objs))
	return model.NormalizedObject{}
}

func TestNormalizeTableColumnDefaultAndConstraintWhitespace(t *testing.T) {
	cfg := config.ComparisonConfig{NormalizeOwnerInSource: true, StrictColumnOrder: false}
	matcher, _ := config.NewMatcher(nil, nil, nil)

	snap1 := &model.RawDBSnapshot{
		DBName: "DB1",
		Owners: map[string]string{"CIM": "CIM"},
		Tables: []model.RawTable{{
			Owner: "CIM", TableName: "ORDERS", TablespaceName: "TS_A", Temporary: "N", Partitioned: "NO", ReadOnly: "NO",
			Columns: []model.RawTableColumn{
				{ColumnName: "ID", ColumnID: 1, DataType: "NUMBER", DataPrecision: intPtr(18), DataScale: intPtr(0), Nullable: "N"},
				{ColumnName: "FLAG", ColumnID: 2, DataType: "VARCHAR2", CharUsed: "C", CharLength: 1, DataLength: 4, Nullable: "N", DataDefault: "'Y'   \n"},
			},
			Constraints: []model.RawConstraint{
				{ConstraintName: "SYS_C00123", ConstraintType: "C", Generated: "GENERATED NAME", Status: "ENABLED", SearchCondition: `"FLAG" IS NOT NULL`},
			},
		}},
	}
	snap2 := &model.RawDBSnapshot{
		DBName: "DB2",
		Owners: map[string]string{"CIM": "CIM"},
		Tables: []model.RawTable{{
			Owner: "CIM", TableName: "ORDERS", TablespaceName: "TS_B", Temporary: "N", Partitioned: "NO", ReadOnly: "NO",
			Columns: []model.RawTableColumn{
				{ColumnName: "FLAG", ColumnID: 1, DataType: "VARCHAR2", CharUsed: "C", CharLength: 1, DataLength: 4, Nullable: "N", DataDefault: "'Y'"},
				{ColumnName: "ID", ColumnID: 2, DataType: "NUMBER", DataPrecision: intPtr(18), DataScale: intPtr(0), Nullable: "N"},
			},
			Constraints: nil, // DB2 has no generated NOT NULL check row
		}},
	}

	objs1, err := NormalizeSnapshot(snap1, cfg, matcher)
	if err != nil {
		t.Fatalf("NormalizeSnapshot(DB1): %v", err)
	}
	objs2, err := NormalizeSnapshot(snap2, cfg, matcher)
	if err != nil {
		t.Fatalf("NormalizeSnapshot(DB2): %v", err)
	}

	o1 := findObj(t, objs1, model.ObjTable, "CIM", "ORDERS")
	o2 := findObj(t, objs2, model.ObjTable, "CIM", "ORDERS")
	if o1.Fingerprint != o2.Fingerprint {
		t.Fatalf("expected identical fingerprint:\nDB1=%s\nDB2=%s", o1.CanonicalJSON, o2.CanonicalJSON)
	}
}

func TestNormalizeSystemGeneratedNamesAndIntervalPartitions(t *testing.T) {
	cfg := config.ComparisonConfig{NormalizeOwnerInSource: true}
	matcher, _ := config.NewMatcher(nil, nil, nil)

	makeSnap := func(dbName, sysCons, sysIdx, sysPart, sysSub, highVal, namedPart string) *model.RawDBSnapshot {
		return &model.RawDBSnapshot{
			DBName: dbName,
			Owners: map[string]string{"CIM": "CIM"},
			Tables: []model.RawTable{{
				Owner: "CIM", TableName: "LOT", Partitioned: "YES", Temporary: "N", ReadOnly: "NO",
				Columns: []model.RawTableColumn{{ColumnName: "ID", ColumnID: 1, DataType: "NUMBER", Nullable: "N"}},
				Constraints: []model.RawConstraint{
					{ConstraintName: sysCons, ConstraintType: "P", Generated: "GENERATED NAME", Status: "ENABLED", Columns: []string{"ID"}},
				},
			}},
			Indexes: []model.RawIndex{{
				Owner: "CIM", IndexName: sysIdx, TableOwner: "CIM", TableName: "LOT",
				IndexType: "NORMAL", Uniqueness: "UNIQUE", Partitioned: "NO", Visibility: "VISIBLE", Generated: "Y",
				Columns: []model.RawIndexColumn{{Position: 1, ColumnName: "ID", Descend: "ASC"}},
			}},
			TablePartitions: []model.RawTablePartitions{{
				Owner: "CIM", TableName: "LOT", PartitioningType: "RANGE",
				Partitions: []model.RawPartition{
					{PartitionName: namedPart, HighValue: "TIMESTAMP' 2025-01-01 00:00:00'", PartitionPosition: 1},
					{
						PartitionName: sysPart, HighValue: highVal, PartitionPosition: 2, SubpartitionCount: 1,
						Subpartitions: []model.RawSubpartition{
							{SubpartitionName: sysSub, HighValue: "'A'", SubpartitionPosition: 1},
						},
					},
				},
			}},
		}
	}

	s1 := makeSnap("DB1", "SYS_C00111", "SYS_C00111", "SYS_P104821", "SYS_SUBP11", "TIMESTAMP' 2026-01-01 00:00:00'  ", "P_INIT")
	s2 := makeSnap("DB2", "SYS_C00999", "SYS_C00999", "SYS_P209114", "SYS_SUBP99", "TIMESTAMP' 2026-01-01 00:00:00'", "P_INIT")
	s3 := makeSnap("DB3", "SYS_C00888", "SYS_C00888", "SYS_P300001", "SYS_SUBP88", "TIMESTAMP' 2026-01-01 00:00:00'", "P_START")

	o1, err := NormalizeSnapshot(s1, cfg, matcher)
	if err != nil {
		t.Fatalf("NormalizeSnapshot(s1): %v", err)
	}
	o2, err := NormalizeSnapshot(s2, cfg, matcher)
	if err != nil {
		t.Fatalf("NormalizeSnapshot(s2): %v", err)
	}
	o3, err := NormalizeSnapshot(s3, cfg, matcher)
	if err != nil {
		t.Fatalf("NormalizeSnapshot(s3): %v", err)
	}

	// TABLE matches across SYS_C00111 vs SYS_C00999
	if findObj(t, o1, model.ObjTable, "CIM", "LOT").Fingerprint != findObj(t, o2, model.ObjTable, "CIM", "LOT").Fingerprint {
		t.Fatalf("TABLE with generated PK names should match")
	}
	// INDEX matches across GENERATED='Y' SYS_C00111 vs SYS_C00999
	idxKey := "~GEN:LOT:UNIQUE:ID ASC"
	if findObj(t, o1, model.ObjIndex, "CIM", idxKey).Fingerprint != findObj(t, o2, model.ObjIndex, "CIM", idxKey).Fingerprint {
		t.Fatalf("GENERATED='Y' INDEX should align by structural key %q", idxKey)
	}
	// TABLE_PARTITION matches across SYS_P* / SYS_SUBP*
	p1 := findObj(t, o1, model.ObjTablePartition, "CIM", "LOT")
	p2 := findObj(t, o2, model.ObjTablePartition, "CIM", "LOT")
	p3 := findObj(t, o3, model.ObjTablePartition, "CIM", "LOT")
	if p1.Fingerprint != p2.Fingerprint {
		t.Fatalf("TABLE_PARTITION with SYS_P*/SYS_SUBP* should match:\n1=%s\n2=%s", p1.CanonicalJSON, p2.CanonicalJSON)
	}
	if p1.Fingerprint == p3.Fingerprint {
		t.Fatalf("user-named partition P_INIT vs P_START must NOT match")
	}
}

func TestNormalizeAllNineTypesCrossFabOwnersAndIgnoreRules(t *testing.T) {
	cfg := config.ComparisonConfig{
		NormalizeOwnerInSource: true,
		ExcludeGrantees:        []string{"SYS"},
		ExcludeTablePrefixes:   []string{"MLOG$_"},
	}
	matcher, err := config.NewMatcher(
		[]config.SchemaRule{{Pattern: `^F\d+(SAR)$`, LogicalOwner: "$1"}, {Pattern: `^CIM$`, LogicalOwner: "CIM"}},
		[]config.SchemaRule{{Pattern: `^F\d+(SAR_.*)$`, LogicalOwner: "$1"}},
		[]config.IgnoreRule{{ObjectType: "TABLE", LogicalOwner: "SAR", NameGlob: "TMP_*"}},
	)
	if err != nil {
		t.Fatalf("NewMatcher: %v", err)
	}

	buildFab := func(dbName, sarOwner, sarRole string) *model.RawDBSnapshot {
		return &model.RawDBSnapshot{
			DBName: dbName,
			Owners: map[string]string{"CIM": "CIM", sarOwner: "SAR"},
			Tables: []model.RawTable{
				{
					Owner: sarOwner, TableName: "LOT", Temporary: "N", Partitioned: "YES", ReadOnly: "NO",
					Columns: []model.RawTableColumn{{ColumnName: "ID", ColumnID: 1, DataType: "NUMBER", Nullable: "N"}},
					Constraints: []model.RawConstraint{
						{ConstraintName: "FK_LOT", ConstraintType: "R", Generated: "USER NAME", Status: "ENABLED",
							DeleteRule: "NO ACTION", ROwner: sarOwner, RTableName: "PARENT", RColumns: []string{"ID"}, Columns: []string{"ID"}},
					},
					PartitionPolicy: &model.RawPartitionPolicy{PartitioningType: "RANGE", SubpartitioningType: "NONE", PartKeyColumns: []string{"ID"}},
				},
				{Owner: sarOwner, TableName: "TMP_STAGE", Temporary: "N", Partitioned: "NO", ReadOnly: "NO"},
				{Owner: sarOwner, TableName: "MLOG$_LOT", Temporary: "N", Partitioned: "NO", ReadOnly: "NO"},
			},
			TablePartitions: []model.RawTablePartitions{{
				Owner: sarOwner, TableName: "LOT", PartitioningType: "RANGE",
				Partitions: []model.RawPartition{{PartitionName: "P1", HighValue: "100", PartitionPosition: 1}},
			}},
			Indexes: []model.RawIndex{{
				Owner: sarOwner, IndexName: "IDX_LOT_EXPR", TableOwner: sarOwner, TableName: "LOT",
				IndexType: "FUNCTION-BASED NORMAL", Uniqueness: "NONUNIQUE", Partitioned: "NO", Visibility: "VISIBLE", Generated: "N",
				Columns: []model.RawIndexColumn{{Position: 1, ColumnName: "SYS_NC00001$", Descend: "ASC", Expression: `UPPER("ID")`}},
			}},
			Synonyms: []model.RawSynonym{
				{Owner: "PUBLIC", SynonymName: "SYN_LOT", TableOwner: sarOwner, TableName: "LOT"},
			},
			TabPrivs: []model.RawTabPriv{
				{Owner: "CIM", TableName: "STEP", ObjectType: "TABLE", Grantee: sarRole, Privilege: "SELECT", Grantable: "NO", Hierarchy: "NO", Common: "NO"},
				{Owner: "CIM", TableName: "STEP", ObjectType: "TABLE", Grantee: sarRole, Privilege: "INSERT", Grantable: "NO", Hierarchy: "NO", Common: "NO"},
				{Owner: "CIM", TableName: "STEP", ObjectType: "TABLE", Grantee: "SYS", Privilege: "SELECT", Grantable: "NO", Hierarchy: "NO", Common: "NO"},
			},
			Views: []model.RawView{
				{Owner: sarOwner, ViewName: "V_LOT", ReadOnly: "N", Status: "VALID", Text: "SELECT ID FROM " + sarOwner + ".LOT"},
			},
			Sequences: []model.RawSequence{
				{Owner: sarOwner, SequenceName: "SEQ_LOT", MinValue: "1", MaxValue: "999", IncrementBy: "1", CycleFlag: "N", OrderFlag: "N", CacheSize: "20"},
			},
			Triggers: []model.RawTrigger{
				{Owner: sarOwner, TriggerName: "TRG_LOT", TriggerType: "BEFORE EACH ROW", TriggeringEvent: "INSERT",
					TableOwner: sarOwner, BaseObjectType: "TABLE", TableName: "LOT", Status: "ENABLED",
					Description: `"` + sarOwner + `"."TRG_LOT" BEFORE INSERT ON "` + sarOwner + `"."LOT"`, TriggerBody: "BEGIN NULL; END;"},
			},
			PLSQLs: []model.RawPLSQL{
				{Owner: sarOwner, ObjectType: "PACKAGE BODY", ObjectName: "PKG_LOT", Status: "VALID",
					Source: "PACKAGE BODY PKG_LOT AS\n  -- uses " + sarOwner + ".LOT\nBEGIN\n  SELECT 1 FROM " + sarOwner + ".LOT;\nEND;"},
			},
		}
	}

	objs12, err := NormalizeSnapshot(buildFab("F12", "F12SAR", "F12SAR_RO"), cfg, matcher)
	if err != nil {
		t.Fatalf("F12 normalize: %v", err)
	}
	objs18, err := NormalizeSnapshot(buildFab("F18", "F18SAR", "F18SAR_RO"), cfg, matcher)
	if err != nil {
		t.Fatalf("F18 normalize: %v", err)
	}

	// MLOG$_LOT must be excluded completely
	for _, o := range objs12 {
		if o.Key.Name == "MLOG$_LOT" {
			t.Fatalf("MLOG$_LOT should have been excluded")
		}
	}
	// TMP_STAGE must be present with Ignored=true
	tmp := findObj(t, objs12, model.ObjTable, "SAR", "TMP_STAGE")
	if !tmp.Ignored || tmp.ActualOwner != "F12SAR" {
		t.Fatalf("TMP_STAGE expected Ignored=true and ActualOwner=F12SAR, got %+v", tmp)
	}

	// All 9 object types must have identical fingerprints between F12SAR and F18SAR
	keysToMatch := []model.ObjectKey{
		{Type: model.ObjTable, LogicalOwner: "SAR", Name: "LOT"},
		{Type: model.ObjTablePartition, LogicalOwner: "SAR", Name: "LOT"},
		{Type: model.ObjIndex, LogicalOwner: "SAR", Name: "IDX_LOT_EXPR"},
		{Type: model.ObjSynonym, LogicalOwner: "PUBLIC", Name: "SYN_LOT"},
		{Type: model.ObjTabPriv, LogicalOwner: "CIM", Name: "STEP|TABLE|SAR_RO"},
		{Type: model.ObjView, LogicalOwner: "SAR", Name: "V_LOT"},
		{Type: model.ObjSequence, LogicalOwner: "SAR", Name: "SEQ_LOT"},
		{Type: model.ObjTrigger, LogicalOwner: "SAR", Name: "TRG_LOT"},
		{Type: model.ObjPLSQL, LogicalOwner: "SAR", Name: "PACKAGE_BODY:PKG_LOT"},
	}
	for _, k := range keysToMatch {
		a := findObj(t, objs12, k.Type, k.LogicalOwner, k.Name)
		b := findObj(t, objs18, k.Type, k.LogicalOwner, k.Name)
		if a.Fingerprint != b.Fingerprint {
			t.Fatalf("cross-fab mismatch on %+v:\nF12=%s\nF18=%s", k, a.CanonicalJSON, b.CanonicalJSON)
		}
	}
}

func TestNormalizeDBLinkRulesAndOutOfScopeFKAndKeyCapping(t *testing.T) {
	cfg := config.ComparisonConfig{
		NormalizeOwnerInSource: true,
		DBLinkRules: []config.SchemaRule{
			{Pattern: `^ERP_F\d+_LINK$`, LogicalOwner: "ERP_LINK"},
		},
	}
	matcher, err := config.NewMatcher(nil, nil, nil)
	if err != nil {
		t.Fatalf("NewMatcher: %v", err)
	}

	longTbl := "TBL_" + string(make([]byte, 0)) + "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	longGrantee := "ROLE_BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"

	snap1 := &model.RawDBSnapshot{
		DBName: "F12",
		Owners: map[string]string{"CIM": "CIM"},
		Synonyms: []model.RawSynonym{
			{Owner: "CIM", SynonymName: "SYN_ERP", TableOwner: "ERP", TableName: "ITEM", DBLink: "ERP_F12_LINK"},
		},
		Tables: []model.RawTable{{
			Owner: "CIM", TableName: "CHILD", Temporary: "N", Partitioned: "NO", ReadOnly: "NO",
			Constraints: []model.RawConstraint{
				// Out-of-scope FK: RTableName empty, RConstraintName set
				{ConstraintName: "FK_EXT", ConstraintType: "R", Generated: "USER NAME", Status: "ENABLED",
					ROwner: "MASTER", RConstraintName: "PK_MASTER_A", Columns: []string{"MID"}},
			},
		}},
		TabPrivs: []model.RawTabPriv{
			{Owner: "CIM", TableName: longTbl, ObjectType: "TABLE", Grantee: longGrantee, Privilege: "SELECT", Grantable: "NO"},
		},
	}
	snap2 := &model.RawDBSnapshot{
		DBName: "F18",
		Owners: map[string]string{"CIM": "CIM"},
		Synonyms: []model.RawSynonym{
			{Owner: "CIM", SynonymName: "SYN_ERP", TableOwner: "ERP", TableName: "ITEM", DBLink: "ERP_F18_LINK"},
		},
		Tables: []model.RawTable{{
			Owner: "CIM", TableName: "CHILD", Temporary: "N", Partitioned: "NO", ReadOnly: "NO",
			Constraints: []model.RawConstraint{
				{ConstraintName: "FK_EXT", ConstraintType: "R", Generated: "USER NAME", Status: "ENABLED",
					ROwner: "MASTER", RConstraintName: "PK_MASTER_B", Columns: []string{"MID"}},
			},
		}},
	}

	o1, err := NormalizeSnapshot(snap1, cfg, matcher)
	if err != nil {
		t.Fatalf("NormalizeSnapshot(1): %v", err)
	}
	o2, err := NormalizeSnapshot(snap2, cfg, matcher)
	if err != nil {
		t.Fatalf("NormalizeSnapshot(2): %v", err)
	}

	// 1. DBLinkRules must normalize ERP_F12_LINK and ERP_F18_LINK to identical fingerprint
	if findObj(t, o1, model.ObjSynonym, "CIM", "SYN_ERP").Fingerprint != findObj(t, o2, model.ObjSynonym, "CIM", "SYN_ERP").Fingerprint {
		t.Fatalf("dblink_rules did not normalize SYNONYM DBLink")
	}
	// 2. Out-of-scope FK referencing PK_MASTER_A vs PK_MASTER_B must NOT produce identical fingerprint
	if findObj(t, o1, model.ObjTable, "CIM", "CHILD").Fingerprint == findObj(t, o2, model.ObjTable, "CIM", "CHILD").Fingerprint {
		t.Fatalf("out-of-scope FK with different RConstraintName must not match")
	}
	// 3. Synthetic TAB_PRIV object_name exceeding 255 chars must be deterministically capped <= 255
	var foundPriv bool
	for _, o := range o1 {
		if o.Key.Type == model.ObjTabPriv {
			foundPriv = true
			if len([]rune(o.Key.Name)) > 255 {
				t.Fatalf("TAB_PRIV key len = %d, exceeds 255 VARCHAR(256) limit: %q", len([]rune(o.Key.Name)), o.Key.Name)
			}
		}
	}
	if !foundPriv {
		t.Fatalf("TAB_PRIV object missing")
	}
}
