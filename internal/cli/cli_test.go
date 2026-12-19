package cli

import (
	"context"
	"strings"
	"testing"
)

func TestCommands(t *testing.T) {
	t.Setenv("MARIADB_DSN", "")
	for _, args := range [][]string{nil, {"typo"}, {"run", "--group", "unknown", "--config", "../../config.example.yaml"}, {"cleanup", "extra"}, {"validate", "--config", "../../config.example.yaml"}} {
		if err := Execute(context.Background(), args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestRejectSameDatabase(t *testing.T) {
	const secret = "oracle://LOG:do-not-leak@example.invalid:1521/test"
	t.Setenv("ORACLE_DB01_DSN", secret)
	t.Setenv("ORACLE_DB02_DSN", secret)
	t.Setenv("MARIADB_DSN", "")
	for _, cmd := range []string{"validate", "run"} {
		err := Execute(context.Background(), []string{cmd, "--config", "../../config.example.yaml"})
		if err == nil || !strings.Contains(err.Error(), "duplicate Oracle DSN") || strings.Contains(err.Error(), "do-not-leak") {
			t.Fatal(cmd, err)
		}
	}
}

func TestServeRequiresSeparateReader(t *testing.T) {
	t.Setenv("EXPLORER_DSN", "")
	err := Execute(context.Background(), []string{"serve", "--config", "../../config.example.yaml"})
	if err == nil || !strings.Contains(err.Error(), "EXPLORER_DSN") {
		t.Fatal(err)
	}
}
