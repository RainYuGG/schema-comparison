package store

import (
	"context"
	"testing"
	"time"

	"github.com/RainYuGG/schema-comparison/internal/model"
)

func TestStoreListComparisonsAndLoadTreeData(t *testing.T) {
	st, _ := openIntegrationStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)

	runID, err := st.CreateSnapshotRun(ctx, "default", 2, now)
	if err != nil {
		t.Fatalf("CreateSnapshotRun: %v", err)
	}
	fp := "1111111111111111111111111111111111111111111111111111111111111111"
	key := model.ObjectKey{Type: model.ObjTable, LogicalOwner: "SAR", Name: "LOT"}
	if err := st.SaveDBSnapshot(ctx, runID, "default",
		model.DBRunResult{DBName: "F12", Status: model.RunSuccess, StartedAt: now, FinishedAt: now, ObjectCount: 1},
		map[string]string{"F12SAR": "SAR"},
		[]model.NormalizedObject{{DBName: "F12", Key: key, ActualOwner: "F12SAR", Fingerprint: fp, CanonicalJSON: []byte(`{"columns":[{"name":"ID","data_type":"NUMBER","nullable":"N"}]}`)}},
	); err != nil {
		t.Fatalf("SaveDBSnapshot: %v", err)
	}
	_ = st.FinalizeSnapshotRun(ctx, runID, model.RunSuccess, 2, 0, now, "")
	compID, err := st.SaveComparison(ctx, runID, "default", model.RunSuccess, now, &model.ComparisonResult{
		BaselineMode: model.BaselineMajority,
		Objects: []model.DiffObjectRow{{
			Key: key, Status: model.StatusMatch, VariantCount: 1, PresentDBCount: 2, RefLabel: "V1", MatrixSummary: "V1(2): F12, F18",
		}},
		Variants: []model.DiffObjectVariantRow{
			{Key: key, DBName: "F12", ActualOwner: "F12SAR", VariantLabel: "V1", Fingerprint: fp, IsDivergent: false},
		},
	}, true, "ok")
	if err != nil {
		t.Fatalf("SaveComparison: %v", err)
	}

	list, err := st.ListComparisons(ctx, "default", 10)
	if err != nil || len(list) != 1 || list[0].ComparisonID != compID {
		t.Fatalf("ListComparisons = (%+v, %v)", list, err)
	}

	data, err := st.LoadComparisonTreeData(ctx, "default", 0)
	if err != nil {
		t.Fatalf("LoadComparisonTreeData: %v", err)
	}
	if data.Meta.ComparisonID != compID || len(data.Objects) != 1 || len(data.Variants) != 1 || len(data.Definitions[fp]) == 0 {
		t.Fatalf("unexpected tree data: meta=%+v objs=%d vars=%d defs=%d", data.Meta, len(data.Objects), len(data.Variants), len(data.Definitions))
	}
}
