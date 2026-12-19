package explorer

import (
	"database/sql"
	"errors"
	"strings"

	"github.com/RainYuGG/schema-comparison/internal/schema"
)

type crumb struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}
type Node struct {
	crumb
	schema.Stats
	Owner         string  `json:"owner"`
	Table         string  `json:"table"`
	Qualifier     string  `json:"qualifier,omitempty"`
	SelfMissing   bool    `json:"selfMissing"`
	SelfDifferent bool    `json:"selfDifferent"`
	HasObject     bool    `json:"hasObject"`
	Path          []crumb `json:"path"`
	item          int64
}

func (n Node) key() schema.Key {
	return schema.Key{Owner: n.Owner, Table: n.Table, Kind: n.Kind, Name: n.Name}
}
func (n Node) tableParent() string {
	if n.Kind == "TABLE" || n.Table == "" {
		return ""
	}
	return schema.NodeID(schema.Key{Kind: "TABLE", Owner: n.Owner, Table: n.Table, Name: n.Table})
}

const nodeFields = `node_id,owner_name,table_name,kind,label,qualifier,COALESCE(item,0),self_missing,self_different,total,changed,missing,different`

func scanNode(row interface{ Scan(...any) error }) (Node, error) {
	var n Node
	err := row.Scan(&n.ID, &n.Owner, &n.Table, &n.Kind, &n.Name, &n.Qualifier, &n.item, &n.SelfMissing, &n.SelfDifferent, &n.Total, &n.Changed, &n.Missing, &n.Different)
	n.HasObject = n.item != 0
	n.Path = []crumb{}
	for _, k := range schema.Ancestors(n.key()) {
		n.Path = append(n.Path, crumb{schema.NodeID(k), k.Name, k.Kind})
	}
	return n, err
}
func (s selection) one(id string) (Node, error) {
	n, err := scanNode(s.tx.QueryRowContext(s.ctx, "SELECT "+nodeFields+" FROM explorer_nodes WHERE run_id=? AND node_id=?", s.run, id))
	if errors.Is(err, sql.ErrNoRows) {
		return n, notFound
	}
	return n, err
}

type page struct {
	Nodes []Node `json:"nodes"`
	Next  int    `json:"next,omitempty"`
}

const pageSize = 100

func (s selection) list(parent, search, focus string, diff bool, cursor int) (page, error) {
	result := page{Nodes: []Node{}}
	where := "run_id=?"
	args := []any{s.run}
	var branch Node
	if search != "" {
		where += " AND kind IN ('TABLE','COLUMN','INDEX') AND LOCATE(LOWER(?),LOWER(label))>0"
		args = append(args, search)
	} else {
		if parent != "" {
			var err error
			branch, err = s.one(parent)
			if err != nil {
				return result, err
			}
			if branch.Kind != "OWNER" && branch.Kind != "TABLE" && branch.Kind != "CATEGORY" {
				return result, nil
			}
		}
		where += " AND parent_id=?"
		args = append(args, parent)
	}
	if focus != "" {
		where += " AND node_id=?"
		args = append(args, focus)
	}
	if diff {
		where += " AND changed>0"
	}
	query := "SELECT " + nodeFields + " FROM explorer_nodes WHERE " + where
	if s.subset {
		query, args = s.subsetQuery(branch, search, where, args)
		if diff {
			query += " HAVING selected_changes>0"
		}
	}
	if s.subset {
		query += " ORDER BY MAX(COALESCE(v.absent OR v.varied,0)) DESC,b.label,b.node_id"
	} else {
		query += " ORDER BY (changed>0) DESC,label,node_id"
	}
	query += " LIMIT 101 OFFSET ?"
	args = append(args, cursor)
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
		result.Nodes = append(result.Nodes, n)
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	if len(result.Nodes) > pageSize {
		result.Nodes = result.Nodes[:pageSize]
		result.Next = cursor + pageSize
	}
	return result, nil
}

// Only divergent objects have explicit membership. Compute their new flags
// using the selected sites, then roll up visible objects under each candidate.
// Grouping, ordering and pagination happen in MariaDB before returning rows.
func (s selection) subsetQuery(branch Node, search, where string, args []any) (string, []any) {
	scope := "m.run_id=? AND m.peer IN (?" + strings.Repeat(",?", len(s.peers)-1) + ")"
	args = append(args, s.run)
	for _, peer := range s.peers {
		args = append(args, peer)
	}
	if branch.Owner != "" {
		scope += " AND x.owner_name=?"
		args = append(args, branch.Owner)
	}
	if branch.Table != "" {
		scope += " AND x.table_name=?"
		args = append(args, branch.Table)
	}
	if search != "" {
		// Include tables for suppression, and children of matching table names.
		scope += " AND (x.kind='TABLE' OR LOCATE(LOWER(?),LOWER(x.label))>0 OR LOCATE(LOWER(?),LOWER(x.table_name))>0)"
		args = append(args, search, search)
	}
	// Match each candidate to the concrete objects contributing to its counts.
	relation := "x.owner_name=b.owner_name"
	switch {
	case search != "":
		relation += " AND x.table_name=b.table_name AND b.kind='TABLE'"
	case branch.Kind == "OWNER":
		relation += " AND x.table_name=b.table_name AND (b.kind='TABLE' OR x.kind=b.label)"
	case branch.Kind == "TABLE":
		relation += " AND x.table_name=b.table_name AND x.kind=b.label"
	case branch.Kind == "CATEGORY":
		relation = "x.item=b.item"
	}
	links := `SELECT b.node_id target,x.item,x.kind,x.owner_name,x.table_name,x.run_id
 FROM candidates b JOIN explorer_nodes x ON x.run_id=b.run_id AND x.item IS NOT NULL AND ` + relation
	if search != "" {
		// A matching column/index contributes only itself. Union its direct
		// identity to avoid joining every matching leaf to all its siblings.
		links += ` UNION ALL SELECT node_id,item,kind,owner_name,table_name,run_id FROM candidates WHERE kind<>'TABLE'`
	}
	query := `WITH candidates AS (SELECT * FROM explorer_nodes WHERE ` + where + `),
 votes AS (
  SELECT m.item, MIN(m.variant)=0 absent, COUNT(DISTINCT NULLIF(m.variant,0))>1 varied, MAX(m.variant)=0 hidden
  FROM explorer_members m JOIN explorer_nodes x ON x.run_id=m.run_id AND x.item=m.item
  WHERE ` + scope + ` GROUP BY m.item
 ), links AS (` + links + `)
 SELECT b.node_id,b.owner_name,b.table_name,b.kind,b.label,b.qualifier,COALESCE(b.item,0),
  MAX(IF(x.item=b.item,COALESCE(v.absent,0),0)),MAX(IF(x.item=b.item,COALESCE(v.varied,0),0)),
  COUNT(*) total, SUM(COALESCE(v.absent OR v.varied,0)) selected_changes,
  SUM(COALESCE(v.absent,0)),SUM(COALESCE(v.varied,0))
 FROM candidates b JOIN links x ON x.target=b.node_id
 LEFT JOIN votes v ON v.item=x.item
 LEFT JOIN explorer_nodes t ON t.run_id=x.run_id AND t.owner_name=x.owner_name AND t.table_name=x.table_name AND t.kind='TABLE'
 LEFT JOIN votes parent ON parent.item=t.item
 WHERE (x.kind='OWNER' OR COALESCE(v.hidden,0)=0) AND COALESCE(parent.hidden,0)=0
 GROUP BY b.node_id,b.owner_name,b.table_name,b.kind,b.label,b.qualifier,b.item`
	return query, args
}
