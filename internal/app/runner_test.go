package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/RainYuGG/schema-comparison/internal/config"
	"github.com/RainYuGG/schema-comparison/internal/model"
	"github.com/RainYuGG/schema-comparison/internal/oracle"
	"github.com/RainYuGG/schema-comparison/internal/store"
)

type fakeExtractor struct {
	failDBs map[string]error
	panicOn bool
}

func (f *fakeExtractor) Extract(_ context.Context, dbCfg config.DBConfig, _ *config.Matcher) (*model.RawDBSnapshot, error) {
	if f.panicOn {
		panic("Oracle extractor must not be called during recompare!")
	}
	if err, ok := f.failDBs[dbCfg.Name]; ok {
		return nil, err
	}
	return &model.RawDBSnapshot{
		DBName: dbCfg.Name,
		Owners: map[string]string{dbCfg.Name + "SAR": "SAR", "CIM": "CIM"},
		Sequences: []model.RawSequence{
			{Owner: dbCfg.Name + "SAR", SequenceName: "SEQ_A", MinValue: "1", MaxValue: "999", IncrementBy: "1", CycleFlag: "N", OrderFlag: "N", CacheSize: "20"},
			{Owner: dbCfg.Name + "SAR", SequenceName: "SEQ_IGN", MinValue: "1", MaxValue: "999", IncrementBy: "1", CycleFlag: "N", OrderFlag: "N", CacheSize: "20"},
		},
	}, nil
}

func (f *fakeExtractor) TestConn(_ context.Context, dbCfg config.DBConfig, _ *config.Matcher) (*oracle.ConnCheckResult, error) {
	if err, ok := f.failDBs[dbCfg.Name]; ok {
		return &oracle.ConnCheckResult{DBName: dbCfg.Name, Reachable: false, Err: err}, nil
	}
	return &oracle.ConnCheckResult{DBName: dbCfg.Name, Reachable: true, ResolvedOwners: map[string]string{"CIM": "CIM"}}, nil
}

type fakeStore struct {
	nextRunID       int64
	nextCompID      int64
	finalStatus     model.RunStatus
	savedDBRuns     map[string]model.DBRunResult
	savedObjects    map[int64][]model.NormalizedObject
	savedHealthy    map[int64][]string
	savedL2A        map[int64]map[string]map[string]string
	savedComps      []*model.ComparisonResult
	savedPromotes   []bool
	cleanupCalled   bool
	testConnErr     error
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		savedDBRuns:  make(map[string]model.DBRunResult),
		savedObjects: make(map[int64][]model.NormalizedObject),
		savedHealthy: make(map[int64][]string),
		savedL2A:     make(map[int64]map[string]map[string]string),
	}
}

func (s *fakeStore) Migrate(context.Context) error  { return nil }
func (s *fakeStore) TestConn(context.Context) error { return s.testConnErr }
func (s *fakeStore) Close() error                   { return nil }

func (s *fakeStore) CreateSnapshotRun(_ context.Context, _ string, _ int, _ time.Time) (int64, error) {
	s.nextRunID++
	return s.nextRunID, nil
}

func (s *fakeStore) SaveDBSnapshot(_ context.Context, runID int64, _ string, dbRun model.DBRunResult, actualToLogical map[string]string, objects []model.NormalizedObject) error {
	s.savedDBRuns[dbRun.DBName] = dbRun
	if dbRun.Status == model.RunSuccess {
		s.savedHealthy[runID] = append(s.savedHealthy[runID], dbRun.DBName)
		if s.savedL2A[runID] == nil {
			s.savedL2A[runID] = make(map[string]map[string]string)
		}
		l2a := make(map[string]string, len(actualToLogical))
		for actual, logical := range actualToLogical {
			l2a[logical] = actual
		}
		s.savedL2A[runID][dbRun.DBName] = l2a
		s.savedObjects[runID] = append(s.savedObjects[runID], objects...)
	}
	return nil
}

func (s *fakeStore) FinalizeSnapshotRun(_ context.Context, _ int64, status model.RunStatus, _, _ int, _ time.Time, _ string) error {
	s.finalStatus = status
	return nil
}

func (s *fakeStore) SaveComparison(_ context.Context, _ int64, _ string, _ model.RunStatus, _ time.Time, result *model.ComparisonResult, promotePrimary bool, _ string) (int64, error) {
	s.nextCompID++
	s.savedComps = append(s.savedComps, result)
	s.savedPromotes = append(s.savedPromotes, promotePrimary)
	return s.nextCompID, nil
}

func (s *fakeStore) LoadSnapshotForRecompare(_ context.Context, _ string, runID int64) (int64, model.RunStatus, time.Time, []string, map[string]map[string]string, []model.NormalizedObject, error) {
	if runID == 0 {
		runID = s.nextRunID
	}
	return runID, model.RunSuccess, time.Now().UTC(), s.savedHealthy[runID], s.savedL2A[runID], s.savedObjects[runID], nil
}

func (s *fakeStore) ListRetainedSnapshotRunIDs(_ context.Context, _ string) ([]int64, error) {
	ids := make([]int64, 0, len(s.savedObjects))
	for id := range s.savedObjects {
		ids = append(ids, id)
	}
	return ids, nil
}

func (s *fakeStore) CleanupRetention(_ context.Context, _ string, _ int) (store.RetentionStats, error) {
	s.cleanupCalled = true
	return store.RetentionStats{}, nil
}

func makeRunnerConfig(dbCount int, minRatio float64, ignores []config.IgnoreRule) *config.Config {
	dbs := make([]config.DBConfig, dbCount)
	for i := 0; i < dbCount; i++ {
		dbs[i] = config.DBConfig{Name: fmt.Sprintf("DB%02d", i+1), Host: "127.0.0.1", ServiceName: "ORCL"}
	}
	return &config.Config{
		GroupName: "default",
		OracleDefaults: config.OracleDefaults{
			MaxConcurrentDBs: 4,
			MinSuccessRatio:  minRatio,
		},
		Comparison: config.ComparisonConfig{
			BaselineMode:           model.BaselineMajority,
			NormalizeOwnerInSource: true,
			MatrixInlineLimit:      6,
			MaxUnifiedDiffBytes:    16384,
		},
		Retention:   config.RetentionConfig{KeepRuns: 30},
		IgnoreRules: ignores,
		DBs:         dbs,
	}
}

func TestRunnerFullSuccessRun(t *testing.T) {
	cfg := makeRunnerConfig(3, 0.90, nil)
	st := newFakeStore()
	r, err := NewRunner(cfg, &fakeExtractor{}, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	runID, code, err := r.Run(context.Background())
	if err != nil || code != ExitOK || runID != 1 {
		t.Fatalf("Run = (runID=%d, code=%d, err=%v), want (1, 0, nil)", runID, code, err)
	}
	if st.finalStatus != model.RunSuccess || len(st.savedComps) != 1 || !st.savedPromotes[0] || !st.cleanupCalled {
		t.Fatalf("post-run state mismatch: status=%s comps=%d cleanup=%v", st.finalStatus, len(st.savedComps), st.cleanupCalled)
	}
}

func TestRunnerPartialFleetExcludesFailedDBFromDiff(t *testing.T) {
	cfg := makeRunnerConfig(10, 0.90, nil)
	st := newFakeStore()
	ext := &fakeExtractor{failDBs: map[string]error{"DB10": errors.New("ORA-12541: down")}}
	r, err := NewRunner(cfg, ext, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	_, code, err := r.Run(context.Background())
	if err != nil || code != ExitPartial {
		t.Fatalf("Run = (code=%d, err=%v), want ExitPartial (2)", code, err)
	}
	if st.finalStatus != model.RunPartial {
		t.Fatalf("finalStatus = %s, want PARTIAL", st.finalStatus)
	}
	if st.savedDBRuns["DB10"].Status != model.RunFailed || st.savedDBRuns["DB10"].ErrorMessage == "" {
		t.Fatalf("DB10 failure not saved in snapshot_db_runs: %+v", st.savedDBRuns["DB10"])
	}
	if len(st.savedComps) != 1 {
		t.Fatalf("expected 1 saved comparison for healthy 9 DBs")
	}
	// DB10 must NOT appear in diff_object_variants or diff_summary
	for _, v := range st.savedComps[0].Variants {
		if v.DBName == "DB10" {
			t.Fatalf("failed DB10 leaked into diff_object_variants: %+v", v)
		}
	}
	for _, s := range st.savedComps[0].Summaries {
		if s.DBName == "DB10" {
			t.Fatalf("failed DB10 leaked into diff_summary: %+v", s)
		}
	}
}

func TestRunnerBelowMinSuccessRatioMarksFailedAndSkipsDiff(t *testing.T) {
	cfg := makeRunnerConfig(10, 0.90, nil)
	st := newFakeStore()
	ext := &fakeExtractor{failDBs: map[string]error{
		"DB08": errors.New("down"),
		"DB09": errors.New("down"),
		"DB10": errors.New("down"),
	}}
	r, err := NewRunner(cfg, ext, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	_, code, err := r.Run(context.Background())
	if err != nil || code != ExitFailed {
		t.Fatalf("Run = (code=%d, err=%v), want ExitFailed (1)", code, err)
	}
	if st.finalStatus != model.RunFailed {
		t.Fatalf("finalStatus = %s, want FAILED", st.finalStatus)
	}
	if len(st.savedComps) != 0 {
		t.Fatalf("SaveComparison must NOT be called when below min_success_ratio")
	}
}

func TestRunnerRecompareLatestAndAllReappliesIgnoreRulesWithoutOracle(t *testing.T) {
	// First run with no ignore rules -> populates fakeStore with 2 sequences (SEQ_A, SEQ_IGN)
	cfg1 := makeRunnerConfig(3, 0.90, nil)
	st := newFakeStore()
	r1, _ := NewRunner(cfg1, &fakeExtractor{}, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, code, err := r1.Run(context.Background()); err != nil || code != ExitOK {
		t.Fatalf("seed run failed: code=%d err=%v", code, err)
	}

	// Second runner with panicking Oracle extractor and NEW ignore rule for SEQ_IGN
	cfg2 := makeRunnerConfig(3, 0.90, []config.IgnoreRule{
		{ObjectType: "SEQUENCE", LogicalOwner: "SAR", NameGlob: "SEQ_IGN"},
	})
	r2, err := NewRunner(cfg2, &fakeExtractor{panicOn: true}, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewRunner(2): %v", err)
	}

	ids, err := r2.Recompare(context.Background(), RecompareOptions{RunID: "latest", Baseline: "DB01", PromotePrimary: false})
	if err != nil || len(ids) != 1 {
		t.Fatalf("Recompare(latest) = (%v, %v)", ids, err)
	}
	lastComp := st.savedComps[len(st.savedComps)-1]
	if lastComp.BaselineMode != model.BaselineFixedDB || lastComp.BaselineDB != "DB01" || st.savedPromotes[len(st.savedPromotes)-1] {
		t.Fatalf("unexpected recompare metadata: mode=%s db=%s promoted=%v", lastComp.BaselineMode, lastComp.BaselineDB, st.savedPromotes[len(st.savedPromotes)-1])
	}
	// Verify updated ignore rule silenced SEQ_IGN (only SEQ_A remains in diff_objects)
	if len(lastComp.Objects) != 1 || lastComp.Objects[0].Key.Name != "SEQ_A" {
		t.Fatalf("updated ignore rule not re-applied: objects=%+v", lastComp.Objects)
	}

	// Recompare --run-id all --promote-primary
	idsAll, err := r2.Recompare(context.Background(), RecompareOptions{RunID: "all", Baseline: "majority", PromotePrimary: true})
	if err != nil || len(idsAll) != 1 || !st.savedPromotes[len(st.savedPromotes)-1] {
		t.Fatalf("Recompare(all, promote) = (%v, %v)", idsAll, err)
	}
}

func TestRunnerFixedBaselineFailedMarksSnapshotRunFailed(t *testing.T) {
	cfg := makeRunnerConfig(10, 0.90, nil)
	cfg.Comparison.BaselineMode = model.BaselineFixedDB
	cfg.Comparison.BaselineDB = "DB01"
	st := newFakeStore()
	// Only DB01 (the fixed baseline!) fails -> 9/10 >= 0.90, but FIXED_DB diff cannot run!
	ext := &fakeExtractor{failDBs: map[string]error{"DB01": errors.New("baseline down")}}
	r, err := NewRunner(cfg, ext, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	_, code, _ := r.Run(context.Background())
	if code != ExitFailed {
		t.Fatalf("expected ExitFailed when fixed baseline_db fails, got %d", code)
	}
	if st.finalStatus != model.RunFailed {
		t.Fatalf("snapshot_runs must be finalized as FAILED (not PARTIAL with 0 comparisons), got %s", st.finalStatus)
	}
}

func TestRunnerRecompareAllValidatesBaselineBeforePromoting(t *testing.T) {
	cfg := makeRunnerConfig(3, 0.50, nil)
	st := newFakeStore()
	// Run 1: DB01 failed (only DB02, DB03 healthy)
	r1, _ := NewRunner(cfg, &fakeExtractor{failDBs: map[string]error{"DB01": errors.New("down")}}, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, _, err := r1.Run(context.Background()); err != nil {
		t.Fatalf("run 1: %v", err)
	}
	// Run 2: all 3 healthy
	r2, _ := NewRunner(cfg, &fakeExtractor{}, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, _, err := r2.Run(context.Background()); err != nil {
		t.Fatalf("run 2: %v", err)
	}
	compsBefore := len(st.savedComps)

	// Recompare --run-id all --baseline DB01 --promote-primary must fail BEFORE promoting run 2!
	_, err := r2.Recompare(context.Background(), RecompareOptions{RunID: "all", Baseline: "DB01", PromotePrimary: true})
	if err == nil {
		t.Fatalf("expected error when run 1 lacks baseline DB01")
	}
	if len(st.savedComps) != compsBefore {
		t.Fatalf("Recompare --all --promote-primary partially promoted %d runs before failing!", len(st.savedComps)-compsBefore)
	}
}
