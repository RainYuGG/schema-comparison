package dbconn

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/RainYuGG/schema-comparison/internal/config"
)

func OpenReport(ctx context.Context, c config.Config) (*sql.DB, error) {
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
		return nil, fmt.Errorf("MariaDB unavailable: %s", SafeError(err))
	}
	return db, nil
}
