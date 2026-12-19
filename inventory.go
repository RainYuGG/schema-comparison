package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
)

func nodeID(k Key) string {
	body, _ := json.Marshal(k)
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:16])
}

func ancestors(k Key) []Key {
	if k.Kind == "OWNER" {
		return nil
	}
	path := []Key{{Owner: k.Owner, Kind: "OWNER", Name: k.Owner}}
	if k.Kind == "TABLE" {
		return path
	}
	if k.Table != "" {
		path = append(path, Key{Owner: k.Owner, Table: k.Table, Kind: "TABLE", Name: k.Table})
	}
	if k.Kind != "CATEGORY" {
		path = append(path, Key{Owner: k.Owner, Table: k.Table, Kind: "CATEGORY", Name: k.Kind})
	}
	return path
}

type stats struct {
	Total     int `json:"total"`
	Changed   int `json:"changed"`
	Missing   int `json:"missing"`
	Different int `json:"different"`
}

func (s *stats) count(missing, different bool, delta int) {
	s.Total += delta
	if missing || different {
		s.Changed += delta
	}
	if missing {
		s.Missing += delta
	}
	if different {
		s.Different += delta
	}
}

type entry struct {
	Key
	stats
	item                       int
	selfMissing, selfDifferent bool
}

// Staging order keeps each table and all its children contiguous. Only
// accumulate the current table, its categories and the enclosing schema.
type inventoryWriter struct {
	id       int64
	nodes    batch
	branches map[Key]*entry
}

func newInventory(db *sql.DB, id int64) *inventoryWriter {
	return &inventoryWriter{id: id, branches: map[Key]*entry{}, nodes: batch{db: db, insert: `INSERT INTO explorer_inventory
 (run_id,node_id,parent_id,item,owner_name,table_name,kind,label,qualifier,self_missing,self_different,total,changed,missing,different) VALUES `}}
}
func (w *inventoryWriter) write(ctx context.Context, e *entry) error {
	parent := ""
	if path := ancestors(e.Key); len(path) > 0 {
		parent = nodeID(path[len(path)-1])
	}
	var item any
	if e.item != 0 {
		item = e.item
	}
	return w.nodes.add(ctx, w.id, nodeID(e.Key), parent, item, e.Owner, e.Table, e.Kind, e.Name, e.Qualifier, e.selfMissing, e.selfDifferent, e.Total, e.Changed, e.Missing, e.Different)
}
func (w *inventoryWriter) record(ctx context.Context, item int, k Key, d difference) error {
	for key, e := range w.branches {
		if key.Owner != k.Owner || key.Kind != "OWNER" && key.Table != k.Table {
			if err := w.write(ctx, e); err != nil {
				return err
			}
			delete(w.branches, key)
		}
	}
	missing, different := len(d.Missing) > 0, len(d.Variants) > 1
	for _, key := range ancestors(k) {
		if w.branches[key] == nil {
			w.branches[key] = &entry{Key: key}
		}
		w.branches[key].count(missing, different, 1)
	}
	e := w.branches[k]
	if e == nil {
		e = &entry{Key: k}
	}
	e.item, e.selfMissing, e.selfDifferent = item, missing, different
	e.count(missing, different, 1)
	if k.Kind == "TABLE" || k.Kind == "OWNER" {
		w.branches[k] = e
		return nil
	}
	return w.write(ctx, e)
}
func (w *inventoryWriter) finish(ctx context.Context, g Group) error {
	for _, e := range w.branches {
		if err := w.write(ctx, e); err != nil {
			return err
		}
	}
	if err := w.nodes.flush(ctx); err != nil {
		return err
	}
	mappings := batch{db: w.nodes.db, insert: "INSERT INTO explorer_mapping (run_id,peer,logical_owner,physical_owner) VALUES "}
	for _, p := range g.Databases {
		for _, owner := range g.Owners {
			if err := mappings.add(ctx, w.id, p.Name, owner, p.physicalOwner(owner)); err != nil {
				return err
			}
		}
	}
	if err := mappings.flush(ctx); err != nil {
		return err
	}
	_, err := w.nodes.db.ExecContext(ctx, "INSERT INTO explorer_ready (run_id) VALUES (?)", w.id)
	return err
}
