package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/RainYuGG/schema-comparison/internal/app"
	"github.com/RainYuGG/schema-comparison/internal/config"
	"github.com/RainYuGG/schema-comparison/internal/model"
	"github.com/RainYuGG/schema-comparison/internal/oracle"
	"github.com/RainYuGG/schema-comparison/internal/patch"
	"github.com/RainYuGG/schema-comparison/internal/store"
	"github.com/RainYuGG/schema-comparison/internal/web"
)

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}

func runCLI(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return app.ExitFailed
	}

	sub := args[0]
	rest := args[1:]

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	switch sub {
	case "migrate":
		return cmdMigrate(ctx, rest, stdout, stderr)
	case "test-conn":
		return cmdTestConn(ctx, rest, stdout, stderr)
	case "run":
		return cmdRun(ctx, rest, stdout, stderr)
	case "recompare":
		return cmdRecompare(ctx, rest, stdout, stderr)
	case "serve":
		return cmdServe(ctx, rest, stdout, stderr)
	case "gen-sql":
		return cmdGenSQL(ctx, rest, stdout, stderr)
	case "-h", "--help", "help":
		printUsage(stdout)
		return app.ExitOK
	default:
		fmt.Fprintf(stderr, "unknown subcommand %q\n\n", sub)
		printUsage(stderr)
		return app.ExitFailed
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: schema-diff <command> [flags]

Commands:
  migrate    -c <config.yaml>
      Idempotently apply MariaDB schema tables and v_latest_* views.
  test-conn  -c <config.yaml>
      Verify MariaDB connectivity, all Oracle 19c DBs, 21 DBA_* views, and owner mapping.
  run        -c <config.yaml> [--log-format text|json]
      Extract from Oracle 19c fleet, normalize, compute N-way diff, save to MariaDB, prune retention.
      Exit codes: 0=SUCCESS, 2=PARTIAL (healthy DBs compared; check failed DBs), 1=FAILED.
  recompare  -c <config.yaml> --run-id <latest|id|all> --baseline <majority|db_name> [--promote-primary]
      Re-run diff purely from MariaDB snapshots (zero Oracle queries) with current ignore_rules.
  serve      -c <config.yaml> [--addr :8080] [--log-format text|json]
      Start lightweight read-only Table-centric Tree Diff Web UI reading MariaDB (supports Grafana Data Links).
  gen-sql    -c <config.yaml> --db <db_name> [--comparison-id latest|id] [--severity P0,P1] [--type TABLE,INDEX,TAB_PRIV] [--owner SAR] [--out patch.sql]
      Generate reviewable Oracle 19c draft remediation SQL for one DB (destructive statements commented out).`)
}

func newLogger(w io.Writer, format string) *slog.Logger {
	if strings.EqualFold(format, "json") {
		return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo}))
	}
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo}))
}

func openStoreFromConfig(cfg *config.Config, logger *slog.Logger) (*store.MariaDBStore, error) {
	dsn, err := cfg.ResolveMariaDBDSN()
	if err != nil {
		return nil, err
	}
	return store.NewMariaDBStore(dsn, logger)
}

func cmdMigrate(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cfgPath, logFormat string
	fs.StringVar(&cfgPath, "c", "", "path to config.yaml")
	fs.StringVar(&logFormat, "log-format", "text", "log format: text or json")
	if err := fs.Parse(args); err != nil {
		return app.ExitFailed
	}
	if cfgPath == "" {
		fmt.Fprintln(stderr, "error: -c <config.yaml> is required")
		return app.ExitFailed
	}

	logger := newLogger(stderr, logFormat)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "config error: %v\n", err)
		return app.ExitFailed
	}
	st, err := openStoreFromConfig(cfg, logger)
	if err != nil {
		fmt.Fprintf(stderr, "mariadb error: %v\n", err)
		return app.ExitFailed
	}
	defer st.Close()

	if err := st.Migrate(ctx); err != nil {
		fmt.Fprintf(stderr, "migrate failed: %v\n", err)
		return app.ExitFailed
	}
	fmt.Fprintln(stdout, "MariaDB schema migration completed successfully.")
	return app.ExitOK
}

func cmdTestConn(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("test-conn", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cfgPath, logFormat string
	fs.StringVar(&cfgPath, "c", "", "path to config.yaml")
	fs.StringVar(&logFormat, "log-format", "text", "log format: text or json")
	if err := fs.Parse(args); err != nil {
		return app.ExitFailed
	}
	if cfgPath == "" {
		fmt.Fprintln(stderr, "error: -c <config.yaml> is required")
		return app.ExitFailed
	}

	logger := newLogger(stderr, logFormat)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "config error: %v\n", err)
		return app.ExitFailed
	}
	st, err := openStoreFromConfig(cfg, logger)
	if err != nil {
		fmt.Fprintf(stderr, "mariadb error: %v\n", err)
		return app.ExitFailed
	}
	defer st.Close()

	ext := oracle.NewOracleExtractor(cfg, logger)
	runner, err := app.NewRunner(cfg, ext, st, logger)
	if err != nil {
		fmt.Fprintf(stderr, "init runner: %v\n", err)
		return app.ExitFailed
	}

	rep, err := runner.TestConn(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "test-conn error: %v\n", err)
		return app.ExitFailed
	}

	if rep.MariaDBErr != nil {
		fmt.Fprintf(stdout, "MariaDB: FAIL (%v)\n\n", rep.MariaDBErr)
	} else {
		fmt.Fprintln(stdout, "MariaDB: OK")
	}

	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "DB\tSTATUS\tDURATION\tRESOLVED_OWNERS\tMISSING_VIEWS\tERROR")
	for _, o := range rep.OracleDBs {
		status := "OK"
		if !o.Reachable || o.Err != nil || len(o.MissingViews) > 0 {
			status = "FAIL"
		}
		owners := formatOwnerMap(o.ResolvedOwners)
		missing := strings.Join(o.MissingViews, ",")
		errMsg := ""
		if o.Err != nil {
			errMsg = o.Err.Error()
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", o.DBName, status, o.Duration.Round(1e6), owners, missing, errMsg)
	}
	_ = tw.Flush()

	if !rep.AllOK() {
		return app.ExitFailed
	}
	return app.ExitOK
}

func cmdRun(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cfgPath, logFormat string
	fs.StringVar(&cfgPath, "c", "", "path to config.yaml")
	fs.StringVar(&logFormat, "log-format", "text", "log format: text or json")
	if err := fs.Parse(args); err != nil {
		return app.ExitFailed
	}
	if cfgPath == "" {
		fmt.Fprintln(stderr, "error: -c <config.yaml> is required")
		return app.ExitFailed
	}

	logger := newLogger(stderr, logFormat)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "config error: %v\n", err)
		return app.ExitFailed
	}
	st, err := openStoreFromConfig(cfg, logger)
	if err != nil {
		fmt.Fprintf(stderr, "mariadb error: %v\n", err)
		return app.ExitFailed
	}
	defer st.Close()

	ext := oracle.NewOracleExtractor(cfg, logger)
	runner, err := app.NewRunner(cfg, ext, st, logger)
	if err != nil {
		fmt.Fprintf(stderr, "init runner: %v\n", err)
		return app.ExitFailed
	}

	runID, code, err := runner.Run(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "run failed (run_id=%d): %v\n", runID, err)
		return app.ExitFailed
	}
	fmt.Fprintf(stdout, "run_id=%d exit_code=%d\n", runID, code)
	return code
}

type recompareFlagValues struct {
	configPath     string
	logFormat      string
	runID          string
	baseline       string
	promotePrimary bool
}

func parseRecompareFlags(args []string) (recompareFlagValues, error) {
	var v recompareFlagValues
	fs := flag.NewFlagSet("recompare", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&v.configPath, "c", "", "path to config.yaml")
	fs.StringVar(&v.logFormat, "log-format", "text", "log format: text or json")
	fs.StringVar(&v.runID, "run-id", "latest", "target run_id: latest, all, or numeric ID")
	fs.StringVar(&v.baseline, "baseline", "majority", "baseline: majority or DB name")
	fs.BoolVar(&v.promotePrimary, "promote-primary", false, "atomically promote new comparison as primary for Grafana")
	if err := fs.Parse(args); err != nil {
		return v, err
	}
	if v.configPath == "" {
		return v, fmt.Errorf("-c <config.yaml> is required")
	}
	return v, nil
}

func cmdRecompare(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	v, err := parseRecompareFlags(args)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return app.ExitFailed
	}

	logger := newLogger(stderr, v.logFormat)
	cfg, err := config.Load(v.configPath)
	if err != nil {
		fmt.Fprintf(stderr, "config error: %v\n", err)
		return app.ExitFailed
	}
	st, err := openStoreFromConfig(cfg, logger)
	if err != nil {
		fmt.Fprintf(stderr, "mariadb error: %v\n", err)
		return app.ExitFailed
	}
	defer st.Close()

	runner, err := app.NewRunner(cfg, nil, st, logger)
	if err != nil {
		fmt.Fprintf(stderr, "init runner: %v\n", err)
		return app.ExitFailed
	}

	compIDs, err := runner.Recompare(ctx, app.RecompareOptions{
		RunID:          v.runID,
		Baseline:       v.baseline,
		PromotePrimary: v.promotePrimary,
	})
	if err != nil {
		fmt.Fprintf(stderr, "recompare failed: %v\n", err)
		return app.ExitFailed
	}
	fmt.Fprintf(stdout, "recompare completed: comparison_ids=%v promote_primary=%v\n", compIDs, v.promotePrimary)
	return app.ExitOK
}

type serveFlagValues struct {
	configPath string
	addr       string
	logFormat  string
}

func parseServeFlags(args []string) (serveFlagValues, error) {
	var v serveFlagValues
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&v.configPath, "c", "", "path to config.yaml")
	fs.StringVar(&v.addr, "addr", ":8080", "HTTP listen address")
	fs.StringVar(&v.logFormat, "log-format", "text", "log format: text or json")
	if err := fs.Parse(args); err != nil {
		return v, err
	}
	if v.configPath == "" {
		return v, fmt.Errorf("-c <config.yaml> is required")
	}
	return v, nil
}

func cmdServe(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	v, err := parseServeFlags(args)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return app.ExitFailed
	}

	logger := newLogger(stderr, v.logFormat)
	cfg, err := config.Load(v.configPath)
	if err != nil {
		fmt.Fprintf(stderr, "config error: %v\n", err)
		return app.ExitFailed
	}
	st, err := openStoreFromConfig(cfg, logger)
	if err != nil {
		fmt.Fprintf(stderr, "mariadb error: %v\n", err)
		return app.ExitFailed
	}
	defer st.Close()

	srv := &http.Server{
		Addr:              v.addr,
		Handler:           web.NewHandler(st, cfg.GroupName),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		fmt.Fprintf(stdout, "schema-diff tree UI listening on %s (group=%s)\n", v.addr, cfg.GroupName)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return app.ExitOK
	case err := <-errCh:
		if err != nil {
			fmt.Fprintf(stderr, "server error: %v\n", err)
			return app.ExitFailed
		}
		return app.ExitOK
	}
}

type genSQLFlagValues struct {
	configPath   string
	logFormat    string
	dbName       string
	comparisonID string
	severity     string
	types        string
	owner        string
	table        string
	outPath      string
}

func parseGenSQLFlags(args []string) (genSQLFlagValues, error) {
	var v genSQLFlagValues
	fs := flag.NewFlagSet("gen-sql", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&v.configPath, "c", "", "path to config.yaml")
	fs.StringVar(&v.logFormat, "log-format", "text", "log format: text or json")
	fs.StringVar(&v.dbName, "db", "", "target Oracle DB name (required)")
	fs.StringVar(&v.comparisonID, "comparison-id", "latest", "comparison_id or 'latest'")
	fs.StringVar(&v.severity, "severity", "", "comma-separated severities: P0,P1,P2,P3")
	fs.StringVar(&v.types, "type", "", "comma-separated object types: TABLE,INDEX,TAB_PRIV,...")
	fs.StringVar(&v.owner, "owner", "", "logical owner filter")
	fs.StringVar(&v.table, "table", "", "table/object name filter")
	fs.StringVar(&v.outPath, "out", "", "output .sql file path (defaults to stdout)")
	if err := fs.Parse(args); err != nil {
		return v, err
	}
	if v.configPath == "" {
		return v, fmt.Errorf("-c <config.yaml> is required")
	}
	if strings.TrimSpace(v.dbName) == "" {
		return v, fmt.Errorf("--db <db_name> is required")
	}
	return v, nil
}

func cmdGenSQL(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	v, err := parseGenSQLFlags(args)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return app.ExitFailed
	}

	logger := newLogger(stderr, v.logFormat)
	cfg, err := config.Load(v.configPath)
	if err != nil {
		fmt.Fprintf(stderr, "config error: %v\n", err)
		return app.ExitFailed
	}
	st, err := openStoreFromConfig(cfg, logger)
	if err != nil {
		fmt.Fprintf(stderr, "mariadb error: %v\n", err)
		return app.ExitFailed
	}
	defer st.Close()

	var compID int64
	if raw := strings.TrimSpace(v.comparisonID); raw != "" && !strings.EqualFold(raw, "latest") {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			fmt.Fprintf(stderr, "invalid --comparison-id %q\n", v.comparisonID)
			return app.ExitFailed
		}
		compID = id
	}

	data, err := st.LoadComparisonTreeData(ctx, cfg.GroupName, compID)
	if err != nil {
		fmt.Fprintf(stderr, "load comparison failed: %v\n", err)
		return app.ExitFailed
	}

	var sevs []patch.Severity
	if strings.TrimSpace(v.severity) != "" {
		for _, p := range strings.Split(v.severity, ",") {
			if s := strings.ToUpper(strings.TrimSpace(p)); s != "" {
				sevs = append(sevs, patch.Severity(s))
			}
		}
	}
	var types []model.ObjectType
	if strings.TrimSpace(v.types) != "" {
		for _, p := range strings.Split(v.types, ",") {
			if t := strings.ToUpper(strings.TrimSpace(p)); t != "" {
				types = append(types, model.ObjectType(t))
			}
		}
	}

	script, err := patch.GenerateDBPatchSQL(data, patch.SQLGenOptions{
		DBName:      v.dbName,
		Severities:  sevs,
		ObjectTypes: types,
		Owner:       v.owner,
		Table:       v.table,
	})
	if err != nil {
		fmt.Fprintf(stderr, "gen-sql failed: %v\n", err)
		return app.ExitFailed
	}

	if v.outPath != "" {
		if err := os.WriteFile(v.outPath, []byte(script.SQL), 0o644); err != nil {
			fmt.Fprintf(stderr, "write %q: %v\n", v.outPath, err)
			return app.ExitFailed
		}
		fmt.Fprintf(stdout, "wrote %d draft SQL statement(s) to %s\n", script.StatementCount, v.outPath)
		return app.ExitOK
	}

	_, _ = io.WriteString(stdout, script.SQL)
	return app.ExitOK
}

func formatOwnerMap(m map[string]string) string {
	if len(m) == 0 {
		return "(none)"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"->"+m[k])
	}
	return strings.Join(parts, ",")
}
