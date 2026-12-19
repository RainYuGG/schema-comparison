package explorer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/RainYuGG/schema-comparison/internal/dbconn"
	"github.com/RainYuGG/schema-comparison/internal/schema"
)

type groupInfo struct {
	Name   string   `json:"name"`
	Run    int64    `json:"run"`
	Time   string   `json:"time"`
	Status string   `json:"status"`
	Stale  bool     `json:"stale"`
	Ready  bool     `json:"ready"`
	Peers  []string `json:"peers"`
}

type selection struct {
	ctx    context.Context
	tx     *sql.Tx
	run    int64
	peers  []string
	subset bool
}
type clientError struct {
	status int
	msg    string
}

func (e clientError) Error() string { return e.msg }

var badQuery = clientError{400, "請確認群組、版本與查詢條件"}
var notFound = clientError{404, "找不到指定的物件"}
var outdated = clientError{409, "報表已更新，請重新載入"}

func API(db *sql.DB) http.Handler {
	mux := http.NewServeMux()
	for _, route := range []string{"groups", "history", "tree", "search", "objects/{id}"} {
		mux.HandleFunc("GET /api/v1/"+route, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
			defer cancel()
			result, err := apiRead(ctx, db, r, route)
			if err != nil {
				var ce clientError
				if !errors.As(err, &ce) {
					slog.Error("report read failed", "operation", route, "code", dbconn.SafeError(err))
					ce = clientError{503, "無法讀取報表，請稍後再試"}
				}
				w.WriteHeader(ce.status)
				result = map[string]string{"error": ce.msg}
			}
			json.NewEncoder(w).Encode(result)
		})
	}
	return mux
}

func apiRead(ctx context.Context, db *sql.DB, r *http.Request, route string) (any, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if route == "groups" {
		return loadGroups(ctx, tx)
	}
	q := r.URL.Query()
	if route == "history" {
		return loadHistory(ctx, tx, q)
	}
	id, err := strconv.ParseInt(q.Get("run_id"), 10, 64)
	if err != nil || q.Get("group") == "" {
		return nil, badQuery
	}
	var current int64
	var ready bool
	err = tx.QueryRowContext(ctx, "SELECT COALESCE(published_run,0),ready FROM explorer_groups WHERE group_name=?", q.Get("group")).Scan(&current, &ready)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, badQuery
	}
	if err != nil {
		return nil, err
	}
	if !ready || current != id {
		return nil, outdated
	}
	rows, err := tx.QueryContext(ctx, "SELECT DISTINCT peer FROM explorer_peers WHERE run_id=? ORDER BY peer", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []string
	for rows.Next() {
		var peer string
		if err := rows.Scan(&peer); err != nil {
			return nil, err
		}
		all = append(all, peer)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	peers := q["peer"]
	if len(peers) == 0 {
		peers = all
	}
	slices.Sort(peers)
	peers = slices.Compact(peers)
	if len(peers) < 2 {
		return nil, clientError{400, "請至少選擇兩台資料庫"}
	}
	for _, p := range peers {
		if _, ok := slices.BinarySearch(all, p); !ok {
			return nil, badQuery
		}
	}
	s := selection{ctx, tx, id, peers, len(peers) != len(all)}
	if route == "objects/{id}" {
		return s.detail(r.PathValue("id"))
	}
	cursor := 0
	if q.Has("cursor") {
		cursor, err = strconv.Atoi(q.Get("cursor"))
		if err != nil || cursor < 0 || cursor > 1e9 {
			return nil, badQuery
		}
	}
	search := ""
	if route == "search" {
		search = strings.TrimSpace(q.Get("q"))
		if search == "" || len(search) > 128 {
			return nil, badQuery
		}
	}
	return s.list(q.Get("parent"), search, q.Get("focus"), q.Get("diff_only") == "true", cursor)
}

func loadGroups(ctx context.Context, tx *sql.Tx) ([]groupInfo, error) {
	rows, err := tx.QueryContext(ctx, `SELECT g.group_name, COALESCE(g.published_run,0), COALESCE(DATE_FORMAT(g.published_at,'%Y-%m-%dT%H:%i:%sZ'),''),g.latest_status,g.stale,g.ready,COALESCE(p.peer,'')
 FROM explorer_groups g LEFT JOIN (SELECT DISTINCT run_id,peer FROM explorer_peers) p ON p.run_id=g.published_run
 ORDER BY g.group_name,p.peer`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := []groupInfo{}
	for rows.Next() {
		g := groupInfo{Peers: []string{}}
		var peer string
		if err := rows.Scan(&g.Name, &g.Run, &g.Time, &g.Status, &g.Stale, &g.Ready, &peer); err != nil {
			return nil, err
		}
		if len(groups) == 0 || groups[len(groups)-1].Name != g.Name {
			groups = append(groups, g)
		}
		last := &groups[len(groups)-1]
		if peer != "" {
			last.Peers = append(last.Peers, peer)
		}
	}
	return groups, rows.Err()
}

type site struct {
	Peer  string `json:"peer"`
	Owner string `json:"owner"`
}
type version struct {
	Definition schema.Attributes `json:"definition"`
	Sites      []site            `json:"sites"`
}

func (s selection) detail(id string) (any, error) {
	n, err := s.one(id)
	if err != nil {
		return nil, err
	}
	if !n.HasObject {
		return nil, notFound
	}
	// Shared objects have no membership rows. A missing parent makes its
	// children inapplicable, even when a child's definition is shared.
	rows, err := s.tx.QueryContext(s.ctx, `SELECT p.peer,COALESCE(m.physical_owner,?),COALESCE(v.variant,1)
 FROM (SELECT DISTINCT peer FROM explorer_peers WHERE run_id=?) p
 LEFT JOIN explorer_peers m ON m.run_id=? AND m.peer=p.peer AND m.logical_owner=?
 LEFT JOIN explorer_members v ON v.run_id=? AND v.item=? AND v.peer=p.peer
 LEFT JOIN explorer_nodes t ON t.run_id=? AND t.node_id=?
 LEFT JOIN explorer_members parent ON parent.run_id=t.run_id AND parent.item=t.item AND parent.peer=p.peer
 WHERE COALESCE(parent.variant,1)<>0 ORDER BY p.peer`,
		n.Owner, s.run, s.run, n.Owner, s.run, n.item, s.run, n.tableParent())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	memberships := map[int][]site{}
	for rows.Next() {
		var p site
		var number int
		if err := rows.Scan(&p.Peer, &p.Owner, &number); err != nil {
			return nil, err
		}
		if _, ok := slices.BinarySearch(s.peers, p.Peer); ok {
			memberships[number] = append(memberships[number], p)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(memberships) == 0 {
		return nil, notFound
	}
	versions := []version{}
	defs, err := s.tx.QueryContext(s.ctx, "SELECT variant,definition FROM explorer_definitions WHERE run_id=? AND node_id=? ORDER BY variant", s.run, id)
	if err != nil {
		return nil, err
	}
	defer defs.Close()
	values := map[string]schema.Definition{}
	for defs.Next() {
		var number int
		var body []byte
		if err := defs.Scan(&number, &body); err != nil {
			return nil, err
		}
		if len(memberships[number]) == 0 {
			continue
		}
		var a schema.Attributes
		if err := json.Unmarshal(body, &a); err != nil {
			return nil, err
		}
		versions = append(versions, version{a, memberships[number]})
		d := schema.Define(a)
		for _, p := range memberships[number] {
			values[p.Peer] = d
		}
	}
	if err := defs.Err(); err != nil {
		return nil, err
	}
	if len(versions) == 0 && n.Kind != "OWNER" {
		return nil, notFound
	}
	changed := schema.Compare(s.peers, values).Changed
	return map[string]any{"versions": versions, "missing": append([]site{}, memberships[0]...), "changed": append([]string{}, changed...)}, nil
}
