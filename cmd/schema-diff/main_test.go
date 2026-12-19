package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/RainYuGG/schema-comparison/internal/app"
)

func TestCLISubcommandRoutingAndExitCodes(t *testing.T) {
	// 1. No args -> ExitFailed + usage
	var out, errBuf bytes.Buffer
	if code := runCLI(nil, &out, &errBuf); code != app.ExitFailed {
		t.Fatalf("no args exit code = %d, want %d", code, app.ExitFailed)
	}
	if !strings.Contains(errBuf.String(), "migrate") || !strings.Contains(errBuf.String(), "recompare") {
		t.Fatalf("usage missing subcommands: %s", errBuf.String())
	}

	// 2. Unknown subcommand -> ExitFailed
	out.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"bogus"}, &out, &errBuf); code != app.ExitFailed {
		t.Fatalf("unknown subcommand exit code = %d, want %d", code, app.ExitFailed)
	}

	// 3. Missing -c config flag -> ExitFailed
	for _, cmd := range []string{"migrate", "test-conn", "run", "recompare", "serve", "gen-sql"} {
		out.Reset()
		errBuf.Reset()
		if code := runCLI([]string{cmd}, &out, &errBuf); code != app.ExitFailed {
			t.Fatalf("%s without -c exit code = %d, want %d", cmd, code, app.ExitFailed)
		}
		if !strings.Contains(errBuf.String(), "-c") {
			t.Fatalf("%s missing -c error message: %s", cmd, errBuf.String())
		}
	}

	// 4. Valid flag parsing for recompare (--run-id, --baseline, --promote-primary)
	opts, err := parseRecompareFlags([]string{"-c", "cfg.yaml", "--run-id", "all", "--baseline", "F12", "--promote-primary"})
	if err != nil {
		t.Fatalf("parseRecompareFlags: %v", err)
	}
	if opts.configPath != "cfg.yaml" || opts.runID != "all" || opts.baseline != "F12" || !opts.promotePrimary {
		t.Fatalf("unexpected parsed recompare flags: %+v", opts)
	}

	// 5. Valid flag parsing for serve (--addr)
	sOpts, err := parseServeFlags([]string{"-c", "cfg.yaml", "--addr", "127.0.0.1:9090"})
	if err != nil {
		t.Fatalf("parseServeFlags: %v", err)
	}
	if sOpts.configPath != "cfg.yaml" || sOpts.addr != "127.0.0.1:9090" {
		t.Fatalf("unexpected parsed serve flags: %+v", sOpts)
	}

	// 6. Valid flag parsing for gen-sql (--db, --severity, --type, --out)
	gOpts, err := parseGenSQLFlags([]string{"-c", "cfg.yaml", "--db", "F18", "--severity", "P0,P1", "--type", "TABLE,INDEX", "--out", "f18.sql"})
	if err != nil {
		t.Fatalf("parseGenSQLFlags: %v", err)
	}
	if gOpts.dbName != "F18" || gOpts.severity != "P0,P1" || gOpts.types != "TABLE,INDEX" || gOpts.outPath != "f18.sql" {
		t.Fatalf("unexpected parsed gen-sql flags: %+v", gOpts)
	}
}
