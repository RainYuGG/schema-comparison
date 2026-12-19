package report

import (
	"context"
	"database/sql"

	"github.com/RainYuGG/schema-comparison/internal/config"
	"github.com/RainYuGG/schema-comparison/internal/schema"
)

type entry struct {
	schema.Key
	schema.Stats
	item                       int
	selfMissing, selfDifferent bool
}

// Staging order keeps each table and all its children contiguous. Only
// accumulate the current table, its categories and the enclosing schema.
type inventoryWriter struct {
	id       int64
	nodes    batch
	branches map[schema.Key]*entry
}

func newInventory(db *sql.DB, id int64) *inventoryWriter {
	return &inventoryWriter{id: id, branches: map[schema.Key]*entry{}, nodes: batch{db: db, insert: `INSERT INTO explorer_inventory
 (run_id,node_id,parent_id,item,owner_name,table_name,kind,label,qualifier,self_missing,self_different,total,changed,missing,different) VALUES `}}
}
func (w *inventoryWriter) write(ctx context.Context, e *entry) error {
	parent := ""
	if path := schema.Ancestors(e.Key); len(path) > 0 {
		parent = schema.NodeID(path[len(path)-1])
	}
	var item any
	if e.item != 0 {
		item = e.item
	}
	return w.nodes.add(ctx, w.id, schema.NodeID(e.Key), parent, item, e.Owner, e.Table, e.Kind, e.Name, e.Qualifier, e.selfMissing, e.selfDifferent, e.Total, e.Changed, e.Missing, e.Different)
}
func (w *inventoryWriter) record(ctx context.Context, item int, k schema.Key, d schema.Difference) error {
	for key, e := range w.branches {
		if key.Owner != k.Owner || key.Kind != "OWNER" && key.Table != k.Table {
			if err := w.write(ctx, e); err != nil {
				return err
			}
			delete(w.branches, key)
		}
	}
	missing, different := len(d.Missing) > 0, len(d.Variants) > 1
	for _, key := range schema.Ancestors(k) {
		if w.branches[key] == nil {
			w.branches[key] = &entry{Key: key}
		}
		w.branches[key].Record(missing, different, 1)
	}
	e := w.branches[k]
	if e == nil {
		e = &entry{Key: k}
	}
	e.item, e.selfMissing, e.selfDifferent = item, missing, different
	e.Record(missing, different, 1)
	if k.Kind == "TABLE" || k.Kind == "OWNER" {
		w.branches[k] = e
		return nil
	}
	return w.write(ctx, e)
}
func (w *inventoryWriter) finish(ctx context.Context, g config.Group) error {
	for _, e := range w.branches {
		if err := w.write(ctx, e); err != nil {
			return err
		}
	}
	if err := w.nodes.Flush(ctx); err != nil {
		return err
	}
	mappings := batch{db: w.nodes.db, insert: "INSERT INTO explorer_mapping (run_id,peer,logical_owner,physical_owner) VALUES "}
	for _, p := range g.Databases {
		for _, owner := range g.Owners {
			if err := mappings.add(ctx, w.id, p.Name, owner, p.PhysicalOwner(owner)); err != nil {
				return err
			}
		}
	}
	if err := mappings.Flush(ctx); err != nil {
		return err
	}
	_, err := w.nodes.db.ExecContext(ctx, "INSERT INTO explorer_ready (run_id) VALUES (?)", w.id)
	return err
}
