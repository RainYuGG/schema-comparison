package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RainYuGG/schema-comparison/internal/model"
)

func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}
	return path
}

func TestLoadConfigDefaultsAndValidation(t *testing.T) {
	t.Setenv("MARIADB_DSN", "user:pass@tcp(127.0.0.1:3306)/schema_diff")
	t.Setenv("ORACLE_LOG_PASS", "default-secret")
	t.Setenv("ORACLE_F18_PASS", "f18-secret")

	validYAML := `
mariadb:
  dsn_env: MARIADB_DSN
oracle_defaults:
  user: LOG_USER
  password_env: ORACLE_LOG_PASS
schema_rules:
  - pattern: '^CIM$'
    logical_owner: CIM
  - pattern: '^F\d+(SAR)$'
    logical_owner: '$1'
dbs:
  - name: F12
    host: 10.0.0.12
    service_name: F12DB
  - name: F18
    host: 10.0.0.18
    port: 1522
    service_name: F18DB
    user: F18_LOG
    password_env: ORACLE_F18_PASS
  - name: F99_OFFLINE
    host: 10.0.0.99
    service_name: F99DB
    enabled: false
`
	cfg, err := Load(writeTempConfig(t, validYAML))
	if err != nil {
		t.Fatalf("expected valid config, got error: %v", err)
	}

	// Verify defaults
	if cfg.GroupName != "default" {
		t.Fatalf("GroupName = %q, want %q", cfg.GroupName, "default")
	}
	if cfg.OracleDefaults.Port != 1521 {
		t.Fatalf("Port = %d, want 1521", cfg.OracleDefaults.Port)
	}
	if cfg.OracleDefaults.MaxConcurrentDBs != 6 {
		t.Fatalf("MaxConcurrentDBs = %d, want 6", cfg.OracleDefaults.MaxConcurrentDBs)
	}
	if cfg.OracleDefaults.QueryTimeout != 60*time.Second {
		t.Fatalf("QueryTimeout = %v, want 60s", cfg.OracleDefaults.QueryTimeout)
	}
	if cfg.OracleDefaults.MinSuccessRatio != 0.90 {
		t.Fatalf("MinSuccessRatio = %v, want 0.90", cfg.OracleDefaults.MinSuccessRatio)
	}
	if cfg.Retention.KeepRuns != 30 {
		t.Fatalf("KeepRuns = %d, want 30", cfg.Retention.KeepRuns)
	}
	if cfg.Comparison.BaselineMode != model.BaselineMajority {
		t.Fatalf("BaselineMode = %q, want %q", cfg.Comparison.BaselineMode, model.BaselineMajority)
	}
	if !cfg.Comparison.NormalizeOwnerInSource {
		t.Fatalf("NormalizeOwnerInSource = false, want true")
	}
	if cfg.Comparison.StrictColumnOrder {
		t.Fatalf("StrictColumnOrder = true, want false")
	}

	// Verify enabled DB helper & credential fallback/override
	enabled := cfg.EnabledDBs()
	if len(enabled) != 2 {
		t.Fatalf("len(EnabledDBs) = %d, want 2", len(enabled))
	}
	if cfg.ResolveDBUser(enabled[0]) != "LOG_USER" {
		t.Fatalf("F12 user = %q, want LOG_USER", cfg.ResolveDBUser(enabled[0]))
	}
	if cfg.ResolveDBPort(enabled[0]) != 1521 {
		t.Fatalf("F12 port = %d, want 1521", cfg.ResolveDBPort(enabled[0]))
	}
	if cfg.ResolveDBUser(enabled[1]) != "F18_LOG" || cfg.ResolveDBPort(enabled[1]) != 1522 {
		t.Fatalf("F18 override mismatch: user=%q port=%d", cfg.ResolveDBUser(enabled[1]), cfg.ResolveDBPort(enabled[1]))
	}

	pass0, err := cfg.ResolveDBPassword(enabled[0])
	if err != nil || pass0 != "default-secret" {
		t.Fatalf("ResolveDBPassword(F12) = (%q, %v), want (default-secret, nil)", pass0, err)
	}
	pass1, err := cfg.ResolveDBPassword(enabled[1])
	if err != nil || pass1 != "f18-secret" {
		t.Fatalf("ResolveDBPassword(F18) = (%q, %v), want (f18-secret, nil)", pass1, err)
	}
	dsn, err := cfg.ResolveMariaDBDSN()
	if err != nil || dsn != "user:pass@tcp(127.0.0.1:3306)/schema_diff" {
		t.Fatalf("ResolveMariaDBDSN = (%q, %v)", dsn, err)
	}

	// Invalid cases
	cases := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			name: "fewer than 2 enabled DBs",
			yaml: `
mariadb: { dsn_env: MARIADB_DSN }
oracle_defaults: { user: U, password_env: ORACLE_LOG_PASS }
dbs:
  - { name: F12, host: h1, service_name: s1 }
  - { name: F18, host: h2, service_name: s2, enabled: false }
`,
			wantErr: "at least 2 enabled",
		},
		{
			name: "duplicate db name",
			yaml: `
mariadb: { dsn_env: MARIADB_DSN }
oracle_defaults: { user: U, password_env: ORACLE_LOG_PASS }
dbs:
  - { name: F12, host: h1, service_name: s1 }
  - { name: F12, host: h2, service_name: s2 }
`,
			wantErr: "duplicate",
		},
		{
			name: "invalid regex in schema_rules",
			yaml: `
mariadb: { dsn_env: MARIADB_DSN }
oracle_defaults: { user: U, password_env: ORACLE_LOG_PASS }
schema_rules:
  - { pattern: '[unclosed', logical_owner: SAR }
dbs:
  - { name: F12, host: h1, service_name: s1 }
  - { name: F18, host: h2, service_name: s2 }
`,
			wantErr: "schema_rules",
		},
		{
			name: "FIXED_DB without baseline_db",
			yaml: `
mariadb: { dsn_env: MARIADB_DSN }
oracle_defaults: { user: U, password_env: ORACLE_LOG_PASS }
comparison: { baseline_mode: FIXED_DB }
dbs:
  - { name: F12, host: h1, service_name: s1 }
  - { name: F18, host: h2, service_name: s2 }
`,
			wantErr: "baseline_db",
		},
		{
			name: "missing password_env field",
			yaml: `
mariadb: { dsn_env: MARIADB_DSN }
oracle_defaults: { user: U }
dbs:
  - { name: F12, host: h1, service_name: s1 }
  - { name: F18, host: h2, service_name: s2 }
`,
			wantErr: "password_env",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTempConfig(t, tc.yaml))
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantErr)) {
				t.Fatalf("Load() error = %v, want substring %q", err, tc.wantErr)
			}
		})
	}

	// Missing env var value at resolution time
	cfg.DBs[0].PasswordEnv = "NON_EXISTENT_PASS_ENV_VAR_XYZ"
	if _, err := cfg.ResolveDBPassword(cfg.DBs[0]); err == nil {
		t.Fatalf("expected error for unset password env var")
	}
}
