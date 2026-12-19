package oracle

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"time"

	_ "github.com/sijms/go-ora/v2"

	"github.com/RainYuGG/schema-comparison/internal/config"
	"github.com/RainYuGG/schema-comparison/internal/dbconn"
)

func Open(p config.Target) (*sql.DB, error) {
	dsn := os.Getenv(p.DSNEnv)
	if dsn == "" {
		return nil, fmt.Errorf("missing %s", p.DSNEnv)
	}
	db, err := sql.Open("oracle", dsn)
	if err != nil {
		return nil, fmt.Errorf("invalid Oracle DSN in %s", p.DSNEnv)
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// Parse the same projections as collection, with no dictionary rows returned.
func ValidateTarget(ctx context.Context, p config.Target, timeout time.Duration) error {
	db, err := Open(p)
	if err != nil {
		return err
	}
	defer db.Close()
	for _, q := range dictionary {
		query, cancel := context.WithTimeout(ctx, timeout)
		sqlText := "SELECT * FROM (" + q.query + ") WHERE 1=0"
		args := []any{"NOBODY"}
		if q.kind == "SYNONYM" {
			args = append(args, "NOBODY")
		}
		rows, err := db.QueryContext(query, sqlText, args...)
		if err == nil {
			err = rows.Close()
		}
		cancel()
		if err != nil {
			return fmt.Errorf("%s: %s", q.kind, dbconn.SafeError(err))
		}
	}
	return nil
}
