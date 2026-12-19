package explorer

import (
	"context"
	"database/sql"
	"net/url"
)

type historyRun struct {
	ID        int64  `json:"id"`
	Time      string `json:"time"`
	Status    string `json:"status"`
	Matched   int64  `json:"matched"`
	Missing   int64  `json:"missing"`
	Different int64  `json:"different"`
}

type peerHealth struct {
	Peer    string   `json:"peer"`
	Status  string   `json:"status"`
	Seconds *float64 `json:"seconds"`
	Objects int64    `json:"objects"`
	Error   string   `json:"error"`
}

type history struct {
	Runs  []historyRun `json:"runs"`
	Peers []peerHealth `json:"peers"`
}

func loadHistory(ctx context.Context, tx *sql.Tx, q url.Values) (history, error) {
	h := history{Runs: []historyRun{}, Peers: []peerHealth{}}
	group, days := q.Get("group"), q.Get("days")
	switch days {
	case "":
		days = "30"
	case "7", "30", "90":
	default:
		return h, badQuery
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM explorer_groups WHERE group_name=?)", group).Scan(&exists); err != nil {
		return h, err
	}
	if !exists {
		return h, badQuery
	}
	// Collapse peer rows before joining totals so each object is counted once.
	rows, err := tx.QueryContext(ctx, `SELECT a.run_id,DATE_FORMAT(a.run_started,'%Y-%m-%dT%H:%i:%sZ'),a.run_status,
 COALESCE(SUM(s.matched),0),COALESCE(SUM(s.missing_count),0),COALESCE(SUM(s.different_count),0)
 FROM (SELECT DISTINCT run_id,run_started,run_status FROM report_health
 WHERE group_name=? AND run_started >= UTC_TIMESTAMP() - INTERVAL ? DAY) a
 LEFT JOIN report_summary s ON s.run_id=a.run_id AND s.peer=''
 GROUP BY a.run_id,a.run_started,a.run_status ORDER BY a.run_id DESC`, group, days)
	if err != nil {
		return h, err
	}
	defer rows.Close()
	for rows.Next() {
		var r historyRun
		if err := rows.Scan(&r.ID, &r.Time, &r.Status, &r.Matched, &r.Missing, &r.Different); err != nil {
			return h, err
		}
		h.Runs = append(h.Runs, r)
	}
	if err := rows.Err(); err != nil || len(h.Runs) == 0 {
		return h, err
	}
	peers, err := tx.QueryContext(ctx, `SELECT peer,status,duration_seconds,object_count,COALESCE(error_message,'')
 FROM report_health WHERE group_name=? AND run_id=? ORDER BY status='FAILED' DESC,peer`, group, h.Runs[0].ID)
	if err != nil {
		return h, err
	}
	defer peers.Close()
	for peers.Next() {
		var p peerHealth
		if err := peers.Scan(&p.Peer, &p.Status, &p.Seconds, &p.Objects, &p.Error); err != nil {
			return h, err
		}
		h.Peers = append(h.Peers, p)
	}
	return h, peers.Err()
}
