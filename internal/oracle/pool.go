package oracle

import (
	"context"
	"sync"
	"time"

	"github.com/RainYuGG/schema-comparison/internal/config"
	"github.com/RainYuGG/schema-comparison/internal/model"
)

// PoolResult pairs a single DB's extracted snapshot with its execution telemetry.
type PoolResult struct {
	DBName   string
	Snapshot *model.RawDBSnapshot
	Run      model.DBRunResult
}

// ExtractAll runs Extractor.Extract across all enabled DBs with bounded concurrency,
// returning results in the same order as the enabled DBs in input.
func ExtractAll(ctx context.Context, ext Extractor, dbs []config.DBConfig, matcher *config.Matcher, maxConcurrent int) []PoolResult {
	if maxConcurrent < 1 {
		maxConcurrent = 1
	}

	enabled := make([]config.DBConfig, 0, len(dbs))
	for _, db := range dbs {
		if db.IsEnabled() {
			enabled = append(enabled, db)
		}
	}

	results := make([]PoolResult, len(enabled))
	sem := make(chan struct{}, maxConcurrent)
	var wg sync.WaitGroup

	for i, dbCfg := range enabled {
		wg.Add(1)
		go func(idx int, cfg config.DBConfig) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			started := time.Now().UTC()
			snap, err := ext.Extract(ctx, cfg, matcher)
			finished := time.Now().UTC()

			run := model.DBRunResult{
				DBName:     cfg.Name,
				StartedAt:  started,
				FinishedAt: finished,
				DurationMs: finished.Sub(started).Milliseconds(),
			}
			if err != nil {
				run.Status = model.RunFailed
				run.ErrorMessage = err.Error()
			} else {
				run.Status = model.RunSuccess
			}

			results[idx] = PoolResult{
				DBName:   cfg.Name,
				Snapshot: snap,
				Run:      run,
			}
		}(i, dbCfg)
	}

	wg.Wait()
	return results
}
