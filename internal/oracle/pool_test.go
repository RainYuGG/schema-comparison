package oracle

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RainYuGG/schema-comparison/internal/config"
	"github.com/RainYuGG/schema-comparison/internal/model"
)

type fakePoolExtractor struct {
	failDB   string
	delay    time.Duration
	inFlight atomic.Int32
	peak     atomic.Int32
}

func (f *fakePoolExtractor) Extract(ctx context.Context, dbCfg config.DBConfig, _ *config.Matcher) (*model.RawDBSnapshot, error) {
	cur := f.inFlight.Add(1)
	for {
		prev := f.peak.Load()
		if cur <= prev || f.peak.CompareAndSwap(prev, cur) {
			break
		}
	}
	defer f.inFlight.Add(-1)

	select {
	case <-time.After(f.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	if dbCfg.Name == f.failDB {
		return nil, errors.New("ORA-12541: TNS:no listener")
	}
	return &model.RawDBSnapshot{
		DBName: dbCfg.Name,
		Owners: map[string]string{"CIM": "CIM"},
	}, nil
}

func (f *fakePoolExtractor) TestConn(_ context.Context, dbCfg config.DBConfig, _ *config.Matcher) (*ConnCheckResult, error) {
	return &ConnCheckResult{DBName: dbCfg.Name, Reachable: true}, nil
}

func TestExtractAllRespectsConcurrencyLimitAndIsolatesFailures(t *testing.T) {
	disabled := false
	dbs := make([]config.DBConfig, 0, 11)
	for i := 1; i <= 10; i++ {
		dbs = append(dbs, config.DBConfig{Name: fmt.Sprintf("DB%02d", i)})
	}
	dbs = append(dbs, config.DBConfig{Name: "DB_DISABLED", Enabled: &disabled})

	ext := &fakePoolExtractor{failDB: "DB04", delay: 15 * time.Millisecond}
	results := ExtractAll(context.Background(), ext, dbs, nil, 3)

	if len(results) != 10 {
		t.Fatalf("len(results) = %d, want 10 (disabled DB skipped)", len(results))
	}
	if peak := ext.peak.Load(); peak > 3 || peak < 2 {
		t.Fatalf("peak concurrency = %d, want in [2, 3]", peak)
	}

	for i, res := range results {
		wantName := fmt.Sprintf("DB%02d", i+1)
		if res.DBName != wantName || res.Run.DBName != wantName {
			t.Fatalf("results[%d] name = (%q, %q), want %q", i, res.DBName, res.Run.DBName, wantName)
		}
		if res.Run.StartedAt.IsZero() || res.Run.FinishedAt.IsZero() {
			t.Fatalf("results[%d] missing timestamps", i)
		}
		if wantName == "DB04" {
			if res.Run.Status != model.RunFailed || res.Run.ErrorMessage == "" || res.Snapshot != nil {
				t.Fatalf("DB04 expected RunFailed with error and nil snapshot, got %+v", res)
			}
		} else {
			if res.Run.Status != model.RunSuccess || res.Snapshot == nil || res.Run.ErrorMessage != "" {
				t.Fatalf("%s expected RunSuccess with snapshot, got %+v", wantName, res)
			}
		}
	}
}
