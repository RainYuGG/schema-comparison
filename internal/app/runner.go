package app

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/RainYuGG/schema-comparison/internal/config"
	"github.com/RainYuGG/schema-comparison/internal/diff"
	"github.com/RainYuGG/schema-comparison/internal/model"
	"github.com/RainYuGG/schema-comparison/internal/normalize"
	"github.com/RainYuGG/schema-comparison/internal/oracle"
	"github.com/RainYuGG/schema-comparison/internal/store"
)

const (
	ExitOK      = 0
	ExitFailed  = 1
	ExitPartial = 2
)

// RecompareOptions configures offline re-comparison from retained MariaDB snapshots.
type RecompareOptions struct {
	RunID          string // "latest", "all", or numeric run_id
	Baseline       string // "majority" or specific DB name
	PromotePrimary bool
}

// TestConnReport summarizes pre-flight connectivity across MariaDB and all enabled Oracle 19c DBs.
type TestConnReport struct {
	MariaDBErr error
	OracleDBs  []*oracle.ConnCheckResult
}

// AllOK returns true when MariaDB is reachable and every enabled Oracle DB is reachable
// with zero missing DBA_* views.
func (r *TestConnReport) AllOK() bool {
	if r.MariaDBErr != nil {
		return false
	}
	for _, o := range r.OracleDBs {
		if !o.Reachable || o.Err != nil || len(o.MissingViews) > 0 {
			return false
		}
	}
	return true
}

// Runner orchestrates end-to-end collection, normalization, N-way diffing, persistence, and recompare.
type Runner struct {
	cfg     *config.Config
	matcher *config.Matcher
	ext     oracle.Extractor
	store   store.Store
	logger  *slog.Logger
}

// NewRunner constructs a Runner with compiled schema/grantee/ignore rules.
func NewRunner(cfg *config.Config, ext oracle.Extractor, st store.Store, logger *slog.Logger) (*Runner, error) {
	matcher, err := config.NewMatcher(cfg.SchemaRules, cfg.GranteeRules, cfg.IgnoreRules)
	if err != nil {
		return nil, err
	}
	return &Runner{
		cfg:     cfg,
		matcher: matcher,
		ext:     ext,
		store:   st,
		logger:  logger,
	}, nil
}

// Run executes a full scheduled collection + diff + retention cycle.
func (r *Runner) Run(ctx context.Context) (int64, int, error) {
	enabledDBs := r.cfg.EnabledDBs()
	startedAt := time.Now().UTC()

	runID, err := r.store.CreateSnapshotRun(ctx, r.cfg.GroupName, len(enabledDBs), startedAt)
	if err != nil {
		return 0, ExitFailed, err
	}

	poolResults := oracle.ExtractAll(ctx, r.ext, enabledDBs, r.matcher, r.cfg.OracleDefaults.MaxConcurrentDBs)

	var healthyDBs []string
	var failedDBs []string
	var allObjects []model.NormalizedObject
	dbLogicalToActual := make(map[string]map[string]string, len(poolResults))

	for _, pr := range poolResults {
		if pr.Run.Status != model.RunSuccess || pr.Snapshot == nil {
			failedDBs = append(failedDBs, pr.DBName)
			if err := r.store.SaveDBSnapshot(ctx, runID, r.cfg.GroupName, pr.Run, nil, nil); err != nil {
				return runID, ExitFailed, err
			}
			continue
		}

		objs, normErr := normalize.NormalizeSnapshot(pr.Snapshot, r.cfg.Comparison, r.matcher)
		if normErr != nil {
			pr.Run.Status = model.RunFailed
			pr.Run.ErrorMessage = "normalize: " + normErr.Error()
			failedDBs = append(failedDBs, pr.DBName)
			if err := r.store.SaveDBSnapshot(ctx, runID, r.cfg.GroupName, pr.Run, nil, nil); err != nil {
				return runID, ExitFailed, err
			}
			continue
		}

		pr.Run.ObjectCount = len(objs)
		if err := r.store.SaveDBSnapshot(ctx, runID, r.cfg.GroupName, pr.Run, pr.Snapshot.Owners, objs); err != nil {
			return runID, ExitFailed, err
		}

		healthyDBs = append(healthyDBs, pr.DBName)
		l2a := make(map[string]string, len(pr.Snapshot.Owners))
		for actual, logical := range pr.Snapshot.Owners {
			l2a[logical] = actual
		}
		dbLogicalToActual[pr.DBName] = l2a
		allObjects = append(allObjects, objs...)
	}

	successCount := len(healthyDBs)
	failedCount := len(failedDBs)
	successRatio := 0.0
	if len(enabledDBs) > 0 {
		successRatio = float64(successCount) / float64(len(enabledDBs))
	}

	finishedAt := time.Now().UTC()
	var finalStatus model.RunStatus
	var exitCode int
	var notes string

	switch {
	case failedCount == 0 && successCount >= 2:
		finalStatus = model.RunSuccess
		exitCode = ExitOK
	case successCount >= 2 && successRatio >= r.cfg.OracleDefaults.MinSuccessRatio:
		finalStatus = model.RunPartial
		exitCode = ExitPartial
		notes = fmt.Sprintf("partial run (%d/%d succeeded); failed DBs excluded from diff: %s",
			successCount, len(enabledDBs), strings.Join(failedDBs, ","))
	default:
		finalStatus = model.RunFailed
		exitCode = ExitFailed
		notes = fmt.Sprintf("failed threshold (%d/%d succeeded, min_ratio=%.2f); failed DBs: %s",
			successCount, len(enabledDBs), r.cfg.OracleDefaults.MinSuccessRatio, strings.Join(failedDBs, ","))
	}

	if finalStatus == model.RunFailed {
		if err := r.store.FinalizeSnapshotRun(ctx, runID, model.RunFailed, successCount, failedCount, finishedAt, notes); err != nil {
			return runID, ExitFailed, err
		}
		r.logger.Error("snapshot run below min_success_ratio; skipping diff",
			"run_id", runID, "success_dbs", successCount, "total_dbs", len(enabledDBs), "failed", failedDBs)
		return runID, ExitFailed, nil
	}

	compRes, err := diff.Compare(healthyDBs, allObjects, diff.Options{
		BaselineMode:        r.cfg.Comparison.BaselineMode,
		BaselineDB:          r.cfg.Comparison.BaselineDB,
		MatrixInlineLimit:   r.cfg.Comparison.MatrixInlineLimit,
		MaxUnifiedDiffBytes: r.cfg.Comparison.MaxUnifiedDiffBytes,
		DBLogicalToActual:   dbLogicalToActual,
	})
	if err != nil {
		failNote := fmt.Sprintf("diff failed: %v", err)
		_ = r.store.FinalizeSnapshotRun(ctx, runID, model.RunFailed, successCount, failedCount, time.Now().UTC(), failNote)
		return runID, ExitFailed, fmt.Errorf("diff compare run %d: %w", runID, err)
	}

	if _, err := r.store.SaveComparison(ctx, runID, r.cfg.GroupName, finalStatus, startedAt, compRes, true, notes); err != nil {
		failNote := fmt.Sprintf("save comparison failed: %v", err)
		_ = r.store.FinalizeSnapshotRun(ctx, runID, model.RunFailed, successCount, failedCount, time.Now().UTC(), failNote)
		return runID, ExitFailed, err
	}

	if err := r.store.FinalizeSnapshotRun(ctx, runID, finalStatus, successCount, failedCount, time.Now().UTC(), notes); err != nil {
		return runID, ExitFailed, err
	}

	if stats, err := r.store.CleanupRetention(ctx, r.cfg.GroupName, r.cfg.Retention.KeepRuns); err != nil {
		r.logger.Warn("retention cleanup failed", "err", err)
	} else if stats.PrunedRunCount > 0 {
		r.logger.Info("retention cleanup complete",
			"pruned_runs", stats.PrunedRunCount, "pruned_snapshots", stats.PrunedSnapshotRows, "pruned_defs", stats.PrunedOrphanDefs)
	}

	return runID, exitCode, nil
}

// Recompare recalculates diffs purely from retained MariaDB snapshots (zero Oracle queries),
// re-applying the current config's ignore_rules.
func (r *Runner) Recompare(ctx context.Context, opts RecompareOptions) ([]int64, error) {
	mode := model.BaselineMajority
	baselineDB := ""
	b := strings.TrimSpace(opts.Baseline)
	if b != "" && !strings.EqualFold(b, "majority") {
		mode = model.BaselineFixedDB
		baselineDB = b
	}

	var targetRunIDs []int64
	switch strings.ToLower(strings.TrimSpace(opts.RunID)) {
	case "", "latest":
		targetRunIDs = []int64{0}
	case "all":
		ids, err := r.store.ListRetainedSnapshotRunIDs(ctx, r.cfg.GroupName)
		if err != nil {
			return nil, fmt.Errorf("list retained snapshot runs: %w", err)
		}
		if len(ids) == 0 {
			return nil, fmt.Errorf("no retained snapshot runs found for group %q", r.cfg.GroupName)
		}
		targetRunIDs = ids
	default:
		id, err := strconv.ParseInt(opts.RunID, 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("invalid --run-id %q (expected latest, all, or positive integer)", opts.RunID)
		}
		targetRunIDs = []int64{id}
	}

	type pendingComp struct {
		runID      int64
		runStatus  model.RunStatus
		capturedAt time.Time
		res        *model.ComparisonResult
	}
	pending := make([]pendingComp, 0, len(targetRunIDs))
	for _, reqID := range targetRunIDs {
		runID, runStatus, capturedAt, healthyDBs, l2a, objs, err := r.store.LoadSnapshotForRecompare(ctx, r.cfg.GroupName, reqID)
		if err != nil {
			return nil, err
		}
		// Re-apply current ignore_rules to all loaded objects.
		for i := range objs {
			objs[i].Ignored = r.matcher.IsIgnored(objs[i].Key)
		}

		res, err := diff.Compare(healthyDBs, objs, diff.Options{
			BaselineMode:        mode,
			BaselineDB:          baselineDB,
			MatrixInlineLimit:   r.cfg.Comparison.MatrixInlineLimit,
			MaxUnifiedDiffBytes: r.cfg.Comparison.MaxUnifiedDiffBytes,
			DBLogicalToActual:   l2a,
		})
		if err != nil {
			return nil, fmt.Errorf("recompare run %d: %w", runID, err)
		}
		pending = append(pending, pendingComp{runID: runID, runStatus: runStatus, capturedAt: capturedAt, res: res})
	}

	note := fmt.Sprintf("recompare baseline=%s promote=%v", opts.Baseline, opts.PromotePrimary)
	compIDs := make([]int64, 0, len(pending))
	for _, p := range pending {
		compID, err := r.store.SaveComparison(ctx, p.runID, r.cfg.GroupName, p.runStatus, p.capturedAt, p.res, opts.PromotePrimary, note)
		if err != nil {
			return compIDs, err
		}
		compIDs = append(compIDs, compID)
	}
	return compIDs, nil
}

// TestConn checks MariaDB connectivity and verifies all enabled Oracle DBs + 21 DBA_* views.
func (r *Runner) TestConn(ctx context.Context) (*TestConnReport, error) {
	rep := &TestConnReport{
		MariaDBErr: r.store.TestConn(ctx),
	}
	for _, dbCfg := range r.cfg.EnabledDBs() {
		chk, err := r.ext.TestConn(ctx, dbCfg, r.matcher)
		if err != nil {
			chk = &oracle.ConnCheckResult{DBName: dbCfg.Name, Err: err}
		}
		rep.OracleDBs = append(rep.OracleDBs, chk)
	}
	return rep, nil
}
