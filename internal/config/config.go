package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/RainYuGG/schema-comparison/internal/model"
)

// Config represents the complete schema-diff YAML configuration.
type Config struct {
	GroupName      string           `yaml:"group_name"`
	MariaDB        MariaDBConfig    `yaml:"mariadb"`
	OracleDefaults OracleDefaults   `yaml:"oracle_defaults"`
	Comparison     ComparisonConfig `yaml:"comparison"`
	Retention      RetentionConfig  `yaml:"retention"`
	SchemaRules    []SchemaRule     `yaml:"schema_rules"`
	GranteeRules   []SchemaRule     `yaml:"grantee_rules"`
	IgnoreRules    []IgnoreRule     `yaml:"ignore_rules"`
	DBs            []DBConfig       `yaml:"dbs"`
}

// MariaDBConfig configures the report database connection via an env var.
type MariaDBConfig struct {
	DSNEnv string `yaml:"dsn_env"`
}

// OracleDefaults holds fleet-wide Oracle connection & throttling defaults.
type OracleDefaults struct {
	User             string        `yaml:"user"`
	PasswordEnv      string        `yaml:"password_env"`
	Port             int           `yaml:"port"`
	QueryTimeout     time.Duration `yaml:"query_timeout"`
	ConnectTimeout   time.Duration `yaml:"connect_timeout"`
	MaxConcurrentDBs int           `yaml:"max_concurrent_dbs"`
	MinSuccessRatio  float64       `yaml:"min_success_ratio"`
	TLS              bool          `yaml:"tls"`
}

// ComparisonConfig controls normalization and N-way diff behavior.
type ComparisonConfig struct {
	BaselineMode           model.BaselineMode `yaml:"baseline_mode"`
	BaselineDB             string             `yaml:"baseline_db"`
	StrictColumnOrder      bool               `yaml:"strict_column_order"`
	IncludeTablespace      bool               `yaml:"include_tablespace"`
	IncludeIndexStatus     bool               `yaml:"include_index_status"`
	IncludePLSQLStatus     bool               `yaml:"include_plsql_status"`
	IgnoreDBLink           bool               `yaml:"ignore_dblink"`
	DBLinkRules            []SchemaRule       `yaml:"dblink_rules"`
	NormalizeOwnerInSource bool               `yaml:"normalize_owner_in_source"`
	NormalizeSQLWhitespace bool               `yaml:"normalize_sql_whitespace"`
	ExcludeGrantees        []string           `yaml:"exclude_grantees"`
	ExcludeTablePrefixes   []string           `yaml:"exclude_table_prefixes"`
	MatrixInlineLimit      int                `yaml:"matrix_inline_limit"`
	MaxUnifiedDiffBytes    int                `yaml:"max_unified_diff_bytes"`
}

// RetentionConfig controls snapshot pruning in MariaDB.
type RetentionConfig struct {
	KeepRuns int `yaml:"keep_runs"`
}

// SchemaRule maps an Oracle identifier matching Pattern to a logical identifier using regex expansion.
type SchemaRule struct {
	Pattern      string `yaml:"pattern"`
	LogicalOwner string `yaml:"logical_owner"`
}

// IgnoreRule silences known intentional differences while keeping them counted in summaries.
type IgnoreRule struct {
	ObjectType   string `yaml:"object_type"`   // "*" or one of model.ObjectType
	LogicalOwner string `yaml:"logical_owner"` // "*" or exact logical owner
	NameGlob     string `yaml:"name_glob"`     // path.Match glob pattern
	Reason       string `yaml:"reason"`
}

// DBConfig defines one target Oracle 19c database.
type DBConfig struct {
	Name        string            `yaml:"name"`
	Host        string            `yaml:"host"`
	Port        int               `yaml:"port"`
	ServiceName string            `yaml:"service_name"`
	User        string            `yaml:"user"`
	PasswordEnv string            `yaml:"password_env"`
	TLS         *bool             `yaml:"tls"`
	Enabled     *bool             `yaml:"enabled"`
	Owners      []string          `yaml:"owners"`
	OwnerMap    map[string]string `yaml:"owner_map"`
}

// IsEnabled returns true when Enabled is omitted or explicitly true.
func (d DBConfig) IsEnabled() bool {
	return d.Enabled == nil || *d.Enabled
}

// Load reads, applies defaults to, and validates a YAML configuration file.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}

	// Set boolean defaults that default to true before unmarshaling so explicit false overrides them.
	cfg := &Config{
		Comparison: ComparisonConfig{
			NormalizeOwnerInSource: true,
		},
	}
	if err := yaml.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("parse config %q: %w", path, err)
	}

	cfg.applyDefaults()
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Config) applyDefaults() {
	if strings.TrimSpace(c.GroupName) == "" {
		c.GroupName = "default"
	}
	if c.OracleDefaults.Port == 0 {
		c.OracleDefaults.Port = 1521
	}
	if c.OracleDefaults.QueryTimeout == 0 {
		c.OracleDefaults.QueryTimeout = 60 * time.Second
	}
	if c.OracleDefaults.ConnectTimeout == 0 {
		c.OracleDefaults.ConnectTimeout = 15 * time.Second
	}
	if c.OracleDefaults.MaxConcurrentDBs == 0 {
		c.OracleDefaults.MaxConcurrentDBs = 6
	}
	if c.OracleDefaults.MinSuccessRatio == 0 {
		c.OracleDefaults.MinSuccessRatio = 0.90
	}
	if c.Retention.KeepRuns == 0 {
		c.Retention.KeepRuns = 30
	}
	if c.Comparison.BaselineMode == "" {
		c.Comparison.BaselineMode = model.BaselineMajority
	}
	if c.Comparison.MatrixInlineLimit == 0 {
		c.Comparison.MatrixInlineLimit = 6
	}
	if c.Comparison.MaxUnifiedDiffBytes == 0 {
		c.Comparison.MaxUnifiedDiffBytes = 16384
	}
	if len(c.Comparison.ExcludeTablePrefixes) == 0 {
		c.Comparison.ExcludeTablePrefixes = []string{"MLOG$_", "RUPD$_"}
	}
}

func (c *Config) validate() error {
	if strings.TrimSpace(c.MariaDB.DSNEnv) == "" {
		return fmt.Errorf("mariadb.dsn_env is required")
	}
	if c.OracleDefaults.MaxConcurrentDBs < 1 {
		return fmt.Errorf("oracle_defaults.max_concurrent_dbs must be >= 1")
	}
	if c.OracleDefaults.MinSuccessRatio <= 0 || c.OracleDefaults.MinSuccessRatio > 1.0 {
		return fmt.Errorf("oracle_defaults.min_success_ratio must be in (0, 1.0]")
	}
	if c.Retention.KeepRuns < 1 {
		return fmt.Errorf("retention.keep_runs must be >= 1")
	}
	switch c.Comparison.BaselineMode {
	case model.BaselineMajority:
	case model.BaselineFixedDB:
		if strings.TrimSpace(c.Comparison.BaselineDB) == "" {
			return fmt.Errorf("comparison.baseline_db is required when baseline_mode is FIXED_DB")
		}
	default:
		return fmt.Errorf("unsupported comparison.baseline_mode %q", c.Comparison.BaselineMode)
	}

	// Validate regexes and globs early.
	if _, err := NewMatcher(c.SchemaRules, c.GranteeRules, c.IgnoreRules); err != nil {
		return err
	}
	if _, err := compileSchemaRules("comparison.dblink_rules", c.Comparison.DBLinkRules); err != nil {
		return err
	}

	seen := make(map[string]struct{}, len(c.DBs))
	enabledCount := 0
	baselineFound := false
	for i, db := range c.DBs {
		name := strings.TrimSpace(db.Name)
		if name == "" {
			return fmt.Errorf("dbs[%d].name is required", i)
		}
		if _, dup := seen[name]; dup {
			return fmt.Errorf("duplicate db name %q", name)
		}
		seen[name] = struct{}{}
		if !db.IsEnabled() {
			continue
		}
		enabledCount++
		if name == c.Comparison.BaselineDB {
			baselineFound = true
		}
		if strings.TrimSpace(db.Host) == "" {
			return fmt.Errorf("db %q: host is required", name)
		}
		if strings.TrimSpace(db.ServiceName) == "" {
			return fmt.Errorf("db %q: service_name is required", name)
		}
		if strings.TrimSpace(c.ResolveDBUser(db)) == "" {
			return fmt.Errorf("db %q: user (or oracle_defaults.user) is required", name)
		}
		if strings.TrimSpace(c.resolveDBPasswordEnv(db)) == "" {
			return fmt.Errorf("db %q: password_env (or oracle_defaults.password_env) is required", name)
		}
	}
	if enabledCount < 2 {
		return fmt.Errorf("at least 2 enabled DBs are required for comparison, got %d", enabledCount)
	}
	if c.Comparison.BaselineMode == model.BaselineFixedDB && !baselineFound {
		return fmt.Errorf("comparison.baseline_db %q is not among enabled DBs", c.Comparison.BaselineDB)
	}
	return nil
}

// EnabledDBs returns all enabled DB configurations in declared order.
func (c *Config) EnabledDBs() []DBConfig {
	out := make([]DBConfig, 0, len(c.DBs))
	for _, db := range c.DBs {
		if db.IsEnabled() {
			out = append(out, db)
		}
	}
	return out
}

// ResolveDBUser returns the DB-specific user or falls back to OracleDefaults.User.
func (c *Config) ResolveDBUser(db DBConfig) string {
	if strings.TrimSpace(db.User) != "" {
		return db.User
	}
	return c.OracleDefaults.User
}

// ResolveDBPort returns the DB-specific port or falls back to OracleDefaults.Port.
func (c *Config) ResolveDBPort(db DBConfig) int {
	if db.Port > 0 {
		return db.Port
	}
	return c.OracleDefaults.Port
}

// ResolveDBTLS returns whether TLS is enabled for the given DB.
func (c *Config) ResolveDBTLS(db DBConfig) bool {
	if db.TLS != nil {
		return *db.TLS
	}
	return c.OracleDefaults.TLS
}

func (c *Config) resolveDBPasswordEnv(db DBConfig) string {
	if strings.TrimSpace(db.PasswordEnv) != "" {
		return db.PasswordEnv
	}
	return c.OracleDefaults.PasswordEnv
}

// ResolveDBPassword reads the Oracle password from the configured environment variable.
func (c *Config) ResolveDBPassword(db DBConfig) (string, error) {
	envName := c.resolveDBPasswordEnv(db)
	if envName == "" {
		return "", fmt.Errorf("db %q: password_env not configured", db.Name)
	}
	val, ok := os.LookupEnv(envName)
	if !ok || val == "" {
		return "", fmt.Errorf("db %q: environment variable %q is not set or empty", db.Name, envName)
	}
	return val, nil
}

// ResolveMariaDBDSN reads the MariaDB DSN from the configured environment variable.
func (c *Config) ResolveMariaDBDSN() (string, error) {
	val, ok := os.LookupEnv(c.MariaDB.DSNEnv)
	if !ok || val == "" {
		return "", fmt.Errorf("mariadb environment variable %q is not set or empty", c.MariaDB.DSNEnv)
	}
	return val, nil
}
