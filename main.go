package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-sql-driver/mysql"
)

const usage = "schema-comparison {validate|run|cleanup|serve} [--config config.yaml] [--group NAME] [--listen 127.0.0.1:8080]"

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := execute(ctx, os.Args[1:]); err != nil {
		slog.Error("job failed", "error", err)
		os.Exit(1)
	}
}

func execute(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	cmd := args[0]
	switch cmd {
	case "validate", "run", "cleanup", "serve":
	case "--help", "-h", "help":
		fmt.Println(usage)
		return nil
	default:
		return errors.New(usage)
	}
	f := flag.NewFlagSet(cmd, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	file := f.String("config", "config.yaml", "configuration file")
	group := f.String("group", "", "only this peer group")
	listen := "127.0.0.1:8080"
	if cmd == "serve" {
		f.StringVar(&listen, "listen", listen, "Explorer HTTP address")
	}
	if err := f.Parse(args[1:]); err != nil || f.NArg() != 0 || ((cmd == "cleanup" || cmd == "serve") && *group != "") {
		return errors.New(usage)
	}
	cfg, err := loadConfig(*file)
	if err != nil {
		return err
	}
	if cmd == "serve" {
		return serve(ctx, cfg, listen)
	}
	if *group != "" {
		found := false
		for _, g := range cfg.Groups {
			if g.Name == *group {
				cfg.Groups = []Group{g}
				found = true
				break
			}
		}
		if !found {
			return errors.New("unknown peer group")
		}
	}
	if cmd != "cleanup" {
		for _, g := range cfg.Groups {
			seen := make(map[string]string)
			for _, p := range g.Databases {
				dsn := os.Getenv(p.DSNEnv)
				if dsn == "" {
					continue
				} // Record missing credentials as a failed peer on run.
				if prior, ok := seen[dsn]; ok {
					return fmt.Errorf("duplicate Oracle DSN in %s for %s and %s", g.Name, prior, p.Name)
				}
				seen[dsn] = p.Name
			}
		}
	}
	db, err := openReport(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	if cmd == "validate" {
		if err := validateReport(ctx, db); err != nil {
			return err
		}
		for _, g := range cfg.Groups {
			for _, p := range g.Databases {
				if err := checkTarget(ctx, p, cfg.Collector.QueryTimeout); err != nil {
					return fmt.Errorf("%s/%s: %w", g.Name, p.Name, err)
				}
				slog.Info("validated dictionary access", "group", g.Name, "peer", p.Name)
			}
		}
		return nil
	}
	lock, err := acquire(ctx, db)
	if err != nil {
		return err
	}
	defer lock.release()
	clean := func() error { return cleanup(ctx, lock.conn, cfg.Collector.RetentionDays) }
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

func openReport(ctx context.Context, c Config) (*sql.DB, error) {
	dsn := os.Getenv(c.Report.DSNEnv)
	if dsn == "" {
		return nil, fmt.Errorf("missing %s", c.Report.DSNEnv)
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.DBName == "" {
		return nil, errors.New("invalid report DSN or missing database")
	}
	cfg.MultiStatements = false
	cfg.Timeout = 10 * time.Second
	if cfg.ReadTimeout == 0 {
		cfg.ReadTimeout = c.Collector.QueryTimeout
	}
	if cfg.WriteTimeout == 0 {
		cfg.WriteTimeout = c.Collector.QueryTimeout
	}
	if cfg.Params == nil {
		cfg.Params = make(map[string]string)
	}
	cfg.Params["time_zone"] = "'+00:00'"
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, errors.New("invalid MariaDB configuration")
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(c.Collector.MaxConcurrency + 3)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("MariaDB unavailable: %s", safeError(err))
	}
	return db, nil
}

func validateReport(ctx context.Context, db *sql.DB) error {
	for _, view := range []string{"report_status", "report_health", "report_summary", "report_details"} {
		rows, err := db.QueryContext(ctx, "SELECT * FROM "+view+" LIMIT 0")
		if err != nil {
			return fmt.Errorf("%s unavailable: %w", view, err)
		}
		rows.Close()
	}
	return nil
}
