package diff

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/RainYuGG/schema-comparison/internal/model"
	"github.com/RainYuGG/schema-comparison/internal/normalize"
)

func makeSeqObj(db, owner, name, fp, cache string, ignored bool) model.NormalizedObject {
	b, _ := json.Marshal(normalize.CanonicalSequence{
		MinValue: "1", MaxValue: "999", IncrementBy: "1", CycleFlag: "N", OrderFlag: "N", CacheSize: cache,
	})
	return model.NormalizedObject{
		DBName:        db,
		Key:           model.ObjectKey{Type: model.ObjSequence, LogicalOwner: owner, Name: name},
		ActualOwner:   db + owner,
		Fingerprint:   fp,
		CanonicalJSON: b,
		Ignored:       ignored,
	}
}

func findSummary(t *testing.T, res *model.ComparisonResult, objType model.ObjectType, dbName string) model.DiffSummaryRow {
	t.Helper()
	for _, s := range res.Summaries {
		if s.ObjectType == objType && s.DBName == dbName {
			return s
		}
	}
	t.Fatalf("summary (%s, %s) not found", objType, dbName)
	return model.DiffSummaryRow{}
}

func TestEngineAbsentMajorityMarksExtraNotMissing(t *testing.T) {
	dbs := make([]string, 40)
	for i := 0; i < 40; i++ {
		dbs[i] = fmt.Sprintf("DB%02d", i+1)
	}
	objs := []model.NormalizedObject{
		makeSeqObj("DB12", "SAR", "ORDERS_BAK", "fp-bak", "20", false),
	}

	res, err := Compare(dbs, objs, Options{BaselineMode: model.BaselineMajority})
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if len(res.Objects) != 1 {
		t.Fatalf("len(Objects) = %d, want 1", len(res.Objects))
	}
	obj := res.Objects[0]
	if obj.Status != model.StatusExtra || obj.RefLabel != "ABSENT" {
		t.Fatalf("got status=%s ref=%s, want EXTRA / ABSENT", obj.Status, obj.RefLabel)
	}
	wantMatrix := "ABSENT(39 DBs) | EXTRA(1): DB12"
	if obj.MatrixSummary != wantMatrix {
		t.Fatalf("MatrixSummary = %q, want %q", obj.MatrixSummary, wantMatrix)
	}

	for _, v := range res.Variants {
		if v.DBName == "DB12" {
			if v.VariantLabel != "EXTRA" || !v.IsDivergent {
				t.Fatalf("DB12 variant = %+v, want EXTRA & divergent", v)
			}
		} else {
			if v.VariantLabel != "ABSENT" || v.IsDivergent {
				t.Fatalf("%s variant = %+v, want ABSENT & non-divergent", v.DBName, v)
			}
		}
	}

	s12 := findSummary(t, res, model.ObjSequence, "DB12")
	if s12.ExtraObjects != 1 || s12.DivergentObjects != 1 || s12.MatchedObjects != 0 {
		t.Fatalf("DB12 summary = %+v", s12)
	}
	s01 := findSummary(t, res, model.ObjSequence, "DB01")
	if s01.MatchedObjects != 1 || s01.DivergentObjects != 0 || s01.MissingObjects != 0 {
		t.Fatalf("DB01 summary = %+v", s01)
	}
}

func TestEngineMajorityTiePrefersPresentAndMatrixFoldsOverSixDBs(t *testing.T) {
	// 4 DBs: 2 present (V1), 2 absent -> tie prefers present V1, status MISSING
	dbs4 := []string{"DB01", "DB02", "DB03", "DB04"}
	objs4 := []model.NormalizedObject{
		makeSeqObj("DB01", "SAR", "SEQ_TIE", "fp1", "20", false),
		makeSeqObj("DB02", "SAR", "SEQ_TIE", "fp1", "20", false),
	}
	l2a := map[string]map[string]string{
		"DB03": {"SAR": "F03SAR"},
		"DB04": {"SAR": "F04SAR"},
	}
	res4, err := Compare(dbs4, objs4, Options{BaselineMode: model.BaselineMajority, DBLogicalToActual: l2a})
	if err != nil {
		t.Fatalf("Compare(4): %v", err)
	}
	if res4.Objects[0].Status != model.StatusMissing || res4.Objects[0].RefLabel != "V1" {
		t.Fatalf("tie got status=%s ref=%s, want MISSING/V1", res4.Objects[0].Status, res4.Objects[0].RefLabel)
	}
	// Verify MISSING row on DB03 carries actual_owner="F03SAR" from DBLogicalToActual
	for _, v := range res4.Variants {
		if v.DBName == "DB03" && v.ActualOwner != "F03SAR" {
			t.Fatalf("DB03 missing variant ActualOwner = %q, want F03SAR", v.ActualOwner)
		}
	}

	// 10 DBs: 8 on V1, 2 on V2 (DB09, DB10)
	dbs10 := make([]string, 10)
	var objs10 []model.NormalizedObject
	for i := 0; i < 10; i++ {
		db := fmt.Sprintf("DB%02d", i+1)
		dbs10[i] = db
		if i < 8 {
			objs10 = append(objs10, makeSeqObj(db, "CIM", "SEQ_A", "fp-v1", "20", false))
		} else {
			objs10 = append(objs10, makeSeqObj(db, "CIM", "SEQ_A", "fp-v2", "100", false))
		}
	}
	res10, err := Compare(dbs10, objs10, Options{BaselineMode: model.BaselineMajority})
	if err != nil {
		t.Fatalf("Compare(10): %v", err)
	}
	want := "V1(8 DBs) | V2(2): DB09, DB10"
	if res10.Objects[0].MatrixSummary != want {
		t.Fatalf("MatrixSummary = %q, want %q", res10.Objects[0].MatrixSummary, want)
	}
	// Verify diff_details has no-space comma-separated affected_dbs for FIND_IN_SET
	if len(res10.Details) == 0 || res10.Details[0].AffectedDBs != "DB09,DB10" || res10.Details[0].AffectedDBCount != 2 {
		t.Fatalf("unexpected details: %+v", res10.Details)
	}
}

func TestEngineFixedBaselineMode(t *testing.T) {
	dbs := make([]string, 10)
	var objs []model.NormalizedObject
	for i := 0; i < 10; i++ {
		db := fmt.Sprintf("DB%02d", i+1)
		dbs[i] = db
		if db == "DB01" {
			objs = append(objs, makeSeqObj(db, "CIM", "SEQ_A", "fp-gold", "50", false))
		} else {
			objs = append(objs, makeSeqObj(db, "CIM", "SEQ_A", "fp-other", "20", false))
		}
		if i >= 5 {
			objs = append(objs, makeSeqObj(db, "CIM", "SEQ_EXTRA", "fp-ex", "20", false))
		}
	}

	res, err := Compare(dbs, objs, Options{BaselineMode: model.BaselineFixedDB, BaselineDB: "DB01"})
	if err != nil {
		t.Fatalf("Compare(FIXED_DB): %v", err)
	}

	for _, o := range res.Objects {
		if o.Key.Name == "SEQ_A" {
			if o.Status != model.StatusDiff || o.RefLabel != "V1" {
				t.Fatalf("SEQ_A got status=%s ref=%s", o.Status, o.RefLabel)
			}
		}
		if o.Key.Name == "SEQ_EXTRA" {
			if o.Status != model.StatusExtra || o.RefLabel != "ABSENT" {
				t.Fatalf("SEQ_EXTRA got status=%s ref=%s, want EXTRA/ABSENT", o.Status, o.RefLabel)
			}
		}
	}

	s01 := findSummary(t, res, model.ObjSequence, "DB01")
	if s01.DivergentObjects != 0 || s01.MatchedObjects != 2 {
		t.Fatalf("baseline DB01 must have 0 divergent objects, got %+v", s01)
	}

	// Error if BaselineDB is not in healthyDBs
	if _, err := Compare(dbs, objs, Options{BaselineMode: model.BaselineFixedDB, BaselineDB: "DB99"}); err == nil {
		t.Fatalf("expected error when BaselineDB is not in healthyDBs")
	}
}

func TestEngineIgnoredObjectsExcludedFromDivergentAndCountedInSummary(t *testing.T) {
	dbs := []string{"DB01", "DB02", "DB03"}
	objs := []model.NormalizedObject{
		makeSeqObj("DB01", "SAR", "SEQ_IGN", "fp1", "20", true),
	}
	res, err := Compare(dbs, objs, Options{BaselineMode: model.BaselineMajority})
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if len(res.Objects) != 0 {
		t.Fatalf("ignored object should not appear in diff_objects, got %d", len(res.Objects))
	}
	all := findSummary(t, res, model.ObjSequence, "ALL")
	if all.IgnoredObjects != 1 || all.DivergentObjects != 0 {
		t.Fatalf("ALL summary = %+v, want ignored=1 divergent=0", all)
	}
}
