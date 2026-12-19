package report

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/RainYuGG/schema-comparison/internal/config"
)

// Named locks belong to a MariaDB connection. Use the same session for
// publication so a disconnected worker cannot replace a newer report.
type Job struct{ conn *sql.Conn }

func Acquire(ctx context.Context, db *sql.DB) (*Job, error) {
	c, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	var ok int
	if err = c.QueryRowContext(ctx, "SELECT GET_LOCK(CONCAT('sc:', LEFT(SHA2(DATABASE(),256),48)),0)").Scan(&ok); err != nil || ok != 1 {
		c.Close()
		if err != nil {
			return nil, err
		}
		return nil, errors.New("another schema comparison job is active")
	}
	return &Job{c}, nil
}
func (l *Job) Release() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	defer l.conn.Close()
	l.conn.ExecContext(ctx, "SELECT RELEASE_LOCK(CONCAT('sc:', LEFT(SHA2(DATABASE(),256),48)))")
}

func StartRun(ctx context.Context, db *sql.DB, g config.Group) (int64, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "INSERT INTO collection_runs (group_name) VALUES (?)", g.Name)
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	for _, p := range g.Databases {
		if _, err := tx.ExecContext(ctx, "INSERT INTO database_runs (run_id,peer) VALUES (?,?)", id, p.Name); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

func FinishPeer(ctx context.Context, db *sql.DB, id int64, peer string, n int, msg string) error {
	status := "SUCCESS"
	if msg != "" {
		status = "FAILED"
	}
	_, err := db.ExecContext(ctx, `UPDATE database_runs SET status=?,finished_at=UTC_TIMESTAMP(6),object_count=?,error_message=NULLIF(?,'') WHERE run_id=? AND peer=?`, status, n, msg, id, peer)
	return err
}

func FailRun(ctx context.Context, db *sql.DB, id int64, msg string) error {
	_, err := db.ExecContext(ctx, `UPDATE collection_runs SET status='FAILED',finished_at=UTC_TIMESTAMP(6),error_message=? WHERE run_id=? AND status='RUNNING'`, msg, id)
	return err
}

func (l *Job) Publish(ctx context.Context, id int64, group string) error {
	tx, err := l.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE collection_runs SET status='SUCCESS',finished_at=UTC_TIMESTAMP(6)
 WHERE run_id=? AND group_name=? AND status='RUNNING'
 AND EXISTS (SELECT 1 FROM explorer_ready e WHERE e.run_id=collection_runs.run_id)
 AND NOT EXISTS (SELECT 1 FROM database_runs WHERE run_id=? AND status<>'SUCCESS')`, id, group, id)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.New("cannot publish incomplete run")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO published_runs (group_name,run_id) VALUES (?,?) ON DUPLICATE KEY UPDATE run_id=VALUES(run_id)`, group, id); err != nil {
		return err
	}
	return tx.Commit()
}

// Called only with the job lock held, before a job or after all workers exit.
// Bound individual deletes so removing large snapshots doesn't lock a whole run.
func (l *Job) Cleanup(ctx context.Context, days int) error {
	db := l.conn
	for _, query := range []string{
		`UPDATE collection_runs SET status='FAILED',finished_at=UTC_TIMESTAMP(6),error_message='job interrupted' WHERE status='RUNNING'`,
		`UPDATE database_runs SET status='FAILED',finished_at=UTC_TIMESTAMP(6),error_message='job interrupted' WHERE status IN ('RUNNING','PENDING')`,
	} {
		if _, err := db.ExecContext(ctx, query); err != nil {
			return err
		}
	}
	for _, table := range []string{"snapshot_objects", "explorer_ready", "explorer_mapping", "explorer_inventory", "comparison_members", "comparison_variants", "comparison_diffs", "comparison_summary", "collection_runs"} {
		where := "1=1"
		var args []any
		switch table {
		case "snapshot_objects":
		case "collection_runs":
			where = "started_at < UTC_TIMESTAMP() - INTERVAL ? DAY AND run_id NOT IN (SELECT run_id FROM published_runs)"
			args = []any{days}
		case "comparison_summary":
			where = "run_id IN (SELECT run_id FROM collection_runs WHERE status='FAILED')"
		default:
			where = "run_id NOT IN (SELECT run_id FROM published_runs)"
		}
		for {
			res, err := db.ExecContext(ctx, "DELETE FROM "+table+" WHERE "+where+" LIMIT 5000", args...)
			if err != nil {
				return fmt.Errorf("clean %s: %w", table, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n < 5000 {
				break
			}
		}
	}
	return nil
}

func StartPeer(ctx context.Context, db *sql.DB, id int64, peer string) error {
	_, err := db.ExecContext(ctx, `UPDATE database_runs SET status='RUNNING',started_at=UTC_TIMESTAMP(6) WHERE run_id=? AND peer=?`, id, peer)
	return err
}
func Validate(ctx context.Context, db *sql.DB) error {
	for _, view := range []string{"report_status", "report_health", "report_summary", "report_details"} {
		rows, err := db.QueryContext(ctx, "SELECT * FROM "+view+" LIMIT 0")
		if err != nil {
			return fmt.Errorf("%s unavailable: %w", view, err)
		}
		rows.Close()
	}
	return nil
}
