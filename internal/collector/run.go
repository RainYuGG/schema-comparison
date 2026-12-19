package collector

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/RainYuGG/schema-comparison/internal/config"
	"github.com/RainYuGG/schema-comparison/internal/dbconn"
	"github.com/RainYuGG/schema-comparison/internal/oracle"
	"github.com/RainYuGG/schema-comparison/internal/report"
	"github.com/RainYuGG/schema-comparison/internal/schema"
)

func Run(ctx context.Context, cfg config.Config, cmd string) error {
	db, err := dbconn.OpenReport(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	if cmd == "validate" {
		if err := report.Validate(ctx, db); err != nil {
			return err
		}
		for _, g := range cfg.Groups {
			for _, p := range g.Databases {
				if err := oracle.ValidateTarget(ctx, p, cfg.Collector.QueryTimeout); err != nil {
					return fmt.Errorf("%s/%s: %w", g.Name, p.Name, err)
				}
				slog.Info("validated dictionary access", "group", g.Name, "peer", p.Name)
			}
		}
		return nil
	}
	lock, err := report.Acquire(ctx, db)
	if err != nil {
		return err
	}
	defer lock.Release()
	clean := func() error { return lock.Cleanup(ctx, cfg.Collector.RetentionDays) }
	if err := clean(); err != nil {
		return err
	}
	if cmd == "cleanup" {
		return nil
	}
	var failures []error
	for _, g := range cfg.Groups {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := runGroup(ctx, db, lock, cfg, g); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", g.Name, err))
		}
		if err := clean(); err != nil {
			return errors.Join(errors.Join(failures...), err)
		}
	}
	return errors.Join(failures...)
}

func runGroup(ctx context.Context, db *sql.DB, lock *report.Job, c config.Config, g config.Group) error {
	id, err := report.StartRun(ctx, db, g)
	if err != nil {
		return err
	}
	slog.Info("collecting group", "group", g.Name, "run", id)
	queue := make(chan config.Target, len(g.Databases))
	for _, p := range g.Databases {
		queue <- p
	}
	close(queue)
	failures := make(chan error, len(g.Databases))
	var workers sync.WaitGroup
	for range min(c.Collector.MaxConcurrency, len(g.Databases)) {
		workers.Go(func() {
			for peer := range queue {
				if err := collectPeer(ctx, db, id, peer, g.Owners, c.Collector.QueryTimeout); err != nil {
					failures <- err
				}
			}
		})
	}
	workers.Wait()
	close(failures)
	var problems []error
	for failure := range failures {
		problems = append(problems, failure)
	}
	err = errors.Join(problems...)
	stage := "peer collection failed"
	if err == nil {
		stage = "comparison failed"
		err = report.Build(ctx, db, id, g)
	}
	if err == nil {
		stage = "publication failed"
		err = lock.Publish(ctx, id, g.Name)
	}
	if err != nil {
		failCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return errors.Join(err, report.FailRun(failCtx, db, id, stage))
	}
	slog.Info("published report", "group", g.Name, "run", id)
	return nil
}

func collectPeer(ctx context.Context, db *sql.DB, id int64, p config.Target, owners []string, timeout time.Duration) error {
	err := report.StartPeer(ctx, db, id, p.Name)
	if err != nil {
		return err
	}
	stage := report.NewSnapshot(db, id, p.Name)
	n := 0
	msg := ""
	source, err := oracle.Open(p)
	if err != nil {
		msg = err.Error()
	} else {
		defer source.Close()
		err = oracle.Collect(ctx, source, owners, p, timeout, func(o schema.Object) error {
			if o.Attrs != nil {
				n++
			}
			return stage.Add(ctx, o)
		})
		if err == nil {
			err = stage.Flush(ctx)
		}
		if err != nil {
			msg = oracle.CollectionMessage(err)
		}
	}
	final, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := report.FinishPeer(final, db, id, p.Name, n, msg); err != nil {
		return err
	}
	if msg != "" {
		return fmt.Errorf("%s: %s", p.Name, msg)
	}
	slog.Info("collected peer", "run", id, "peer", p.Name, "objects", n)
	return nil
}
