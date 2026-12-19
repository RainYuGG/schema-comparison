package main

import (
	"database/sql"
	"errors"
	"slices"
	"strings"
)

type crumb struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}
type node struct {
	crumb
	stats
	Owner         string  `json:"owner"`
	Table         string  `json:"table"`
	Qualifier     string  `json:"qualifier,omitempty"`
	SelfMissing   bool    `json:"selfMissing"`
	SelfDifferent bool    `json:"selfDifferent"`
	HasObject     bool    `json:"hasObject"`
	Path          []crumb `json:"path"`
	item          int64
}

func (n node) key() Key { return Key{Owner: n.Owner, Table: n.Table, Kind: n.Kind, Name: n.Name} }
func (n node) tableParent() string {
	if n.Kind == "TABLE" || n.Table == "" {
		return ""
	}
	return nodeID(Key{Kind: "TABLE", Owner: n.Owner, Table: n.Table, Name: n.Table})
}

const nodeFields = `node_id,owner_name,table_name,kind,label,qualifier,COALESCE(item,0),self_missing,self_different,total,changed,missing,different`

func scanNode(row interface{ Scan(...any) error }) (node, error) {
	var n node
	err := row.Scan(&n.ID, &n.Owner, &n.Table, &n.Kind, &n.Name, &n.Qualifier, &n.item, &n.SelfMissing, &n.SelfDifferent, &n.Total, &n.Changed, &n.Missing, &n.Different)
	n.HasObject = n.item != 0
	n.Path = []crumb{}
	for _, k := range ancestors(n.key()) {
		n.Path = append(n.Path, crumb{nodeID(k), k.Name, k.Kind})
	}
	return n, err
}
func (s selection) one(id string) (node, error) {
	n, err := scanNode(s.tx.QueryRowContext(s.ctx, "SELECT "+nodeFields+" FROM explorer_nodes WHERE run_id=? AND node_id=?", s.run, id))
	if errors.Is(err, sql.ErrNoRows) {
		return n, notFound
	}
	return n, err
}

type page struct {
	Nodes []node `json:"nodes"`
	Next  int    `json:"next,omitempty"`
}

const pageSize = 100

func (s selection) list(parent, search string, diff bool, cursor int) (page, error) {
	result := page{Nodes: []node{}}
	query := "SELECT " + nodeFields + " FROM explorer_nodes WHERE run_id=?"
	args := []any{s.run}
	var branch node
	if search != "" {
		query += " AND kind IN ('TABLE','COLUMN','INDEX') AND LOCATE(LOWER(?),LOWER(label))>0"
		args = append(args, search)
	} else {
		if parent != "" {
			var err error
			branch, err = s.one(parent)
			if err != nil {
				return result, err
			}
		}
		query += " AND parent_id=?"
		args = append(args, parent)
	}
	if diff {
		query += " AND changed>0"
	}
	var patches map[string]*correction
	if s.subset {
		var err error
		patches, err = s.adjustments(branch)
		if err != nil {
			return result, err
		}
	} else {
		query += " ORDER BY (changed>0) DESC,label,node_id LIMIT 101 OFFSET ?"
		args = append(args, cursor)
	}
	rows, err := s.tx.QueryContext(s.ctx, query, args...)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return result, err
		}
		if s.subset {
			if !applySelection(&n, patches) || diff && n.Changed == 0 {
				continue
			}
		}
		result.Nodes = append(result.Nodes, n)
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	if s.subset {
		slices.SortFunc(result.Nodes, func(a, b node) int {
			if (a.Changed > 0) != (b.Changed > 0) {
				if a.Changed > 0 {
					return -1
				}
				return 1
			}
			if a.Name != b.Name {
				return strings.Compare(a.Name, b.Name)
			}
			return strings.Compare(a.ID, b.ID)
		})
		result.Nodes = result.Nodes[min(cursor, len(result.Nodes)):]
	}
	if len(result.Nodes) > pageSize {
		result.Nodes = result.Nodes[:pageSize]
		result.Next = cursor + pageSize
	}
	return result, nil
}

// A matching object cannot become different when the selection shrinks.
// Recompute only memberships of divergent objects and adjust ancestor totals.
type correction struct {
	stats
	hidden, missing, different bool
}

func applySelection(n *node, updates map[string]*correction) bool {
	if table := updates[n.tableParent()]; table != nil && table.hidden {
		return false
	}
	if c := updates[n.ID]; c != nil {
		if c.hidden {
			return false
		}
		n.Total += c.Total
		n.Changed += c.Changed
		n.Different += c.Different
		n.Missing += c.Missing
		n.SelfMissing, n.SelfDifferent = c.missing, c.different
	}
	return n.Total > 0
}

func (s selection) adjustments(branch node) (map[string]*correction, error) {
	// Only differences have explicit membership. A table with no remaining
	// sites removes its whole subtree from the counts exactly once.
	query := `SELECT n.node_id,n.owner_name,n.table_name,n.kind,n.label,n.self_missing,n.self_different,
 n.total,n.changed,n.missing,n.different, MIN(m.variant)=0,COUNT(DISTINCT NULLIF(m.variant,0)),MAX(m.variant)=0
 FROM explorer_members m JOIN explorer_nodes n ON m.run_id=n.run_id AND m.item=n.item
 WHERE m.run_id=? AND m.peer IN (?` + strings.Repeat(",?", len(s.peers)-1) + ")"
	args := []any{s.run}
	for _, peer := range s.peers {
		args = append(args, peer)
	}
	if branch.Owner != "" {
		query += " AND n.owner_name=?"
		args = append(args, branch.Owner)
	}
	if branch.Table != "" {
		query += " AND n.table_name=?"
		args = append(args, branch.Table)
	}
	query += ` GROUP BY n.node_id,n.owner_name,n.table_name,n.kind,n.label,n.self_missing,n.self_different,n.total,n.changed,n.missing,n.different
 ORDER BY (n.kind='TABLE') DESC`
	rows, err := s.tx.QueryContext(s.ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	updates := map[string]*correction{}
	get := func(id string) *correction {
		if updates[id] == nil {
			updates[id] = &correction{}
		}
		return updates[id]
	}
	for rows.Next() {
		var n node
		var missing, empty bool
		var variants int
		if err := rows.Scan(&n.ID, &n.Owner, &n.Table, &n.Kind, &n.Name, &n.SelfMissing, &n.SelfDifferent, &n.Total, &n.Changed, &n.Missing, &n.Different, &missing, &variants, &empty); err != nil {
			return nil, err
		}
		if t := updates[n.tableParent()]; t != nil && t.hidden {
			continue
		}
		c := get(n.ID)
		c.hidden = empty && n.Kind != "OWNER"
		c.missing, c.different = missing, variants > 1
		adjust := func(a *correction) {
			if c.hidden {
				a.Total -= n.Total
				a.Changed -= n.Changed
				a.Missing -= n.Missing
				a.Different -= n.Different
			} else {
				a.count(n.SelfMissing, n.SelfDifferent, -1)
				a.count(missing, variants > 1, 1)
			}
		}
		adjust(c)
		for _, key := range ancestors(n.key()) {
			adjust(get(nodeID(key)))
		}
	}
	return updates, rows.Err()
}
