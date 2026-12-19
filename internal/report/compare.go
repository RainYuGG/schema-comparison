package report

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/RainYuGG/schema-comparison/internal/config"
	"github.com/RainYuGG/schema-comparison/internal/schema"
)

type summaryKey struct{ peer, owner, kind string }
type counts struct{ matched, missing, different int }
type totals map[summaryKey]counts

func (s totals) record(k schema.Key, d schema.Difference) {
	for peer, n := range d.Members {
		key := summaryKey{peer, k.Owner, k.Kind}
		c := s[key]
		switch {
		case n == 0:
			c.missing++
		case len(d.Variants) > 1:
			c.different++
		case d.Status == "MATCHED":
			c.matched++
		}
		s[key] = c
	}
	key := summaryKey{"", k.Owner, k.Kind}
	c := s[key]
	switch d.Status {
	case "MATCHED":
		c.matched++
	case "MISSING":
		c.missing++
	case "DIFFERENT":
		c.different++
	}
	s[key] = c
}

func Build(ctx context.Context, db *sql.DB, id int64, g config.Group) error {
	diffs := batch{db: db, insert: `INSERT INTO comparison_diffs (run_id,item,owner_name,table_name,object_type,object_name,qualifier,generated_name,diff_status,changed_attributes) VALUES `}
	variants := batch{db: db, insert: `INSERT INTO comparison_variants (run_id,item,variant,fingerprint,definition) VALUES `}
	members := batch{db: db, insert: `INSERT INTO comparison_members (run_id,item,peer,variant) VALUES `}
	summaries := batch{db: db, insert: `INSERT INTO comparison_summary (run_id,peer,owner_name,object_type,matched,missing_count,different_count) VALUES `}
	summary := totals{}
	inventory := newInventory(db, id)
	var all, parents []string
	for _, p := range g.Databases {
		all = append(all, p.Name)
	}
	item := 0
	err := streamObjects(ctx, db, id, func(k schema.Key, values map[string]schema.Definition) error {
		peers := all
		if k.Kind == "TABLE" {
			parents = parents[:0]
			for _, peer := range all {
				if _, ok := values[peer]; ok {
					parents = append(parents, peer)
				}
			}
		} else if k.Table != "" {
			peers = parents // compare children only between databases containing this table
		}
		d := schema.Compare(peers, values)
		summary.record(k, d)
		item++
		if err := inventory.record(ctx, item, k, d); err != nil {
			return err
		}
		for i, v := range d.Variants {
			if err := variants.add(ctx, id, item, i+1, v.Hash, v.Body); err != nil {
				return err
			}
		}
		if d.Status == "MATCHED" {
			return nil
		}
		if err := diffs.add(ctx, id, item, k.Owner, k.Table, k.Kind, k.Name, k.Qualifier, k.Generated, d.Status, strings.Join(d.Changed, ", ")); err != nil {
			return err
		}
		for peer, n := range d.Members {
			if err := members.add(ctx, id, item, peer, n); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for key, c := range summary {
		if err := summaries.add(ctx, id, key.peer, key.owner, key.kind, c.matched, c.missing, c.different); err != nil {
			return err
		}
	}
	for _, b := range []*batch{&diffs, &variants, &members, &summaries} {
		if err := b.Flush(ctx); err != nil {
			return err
		}
	}
	return inventory.finish(ctx, g)
}

// The staging primary key places tables immediately before their children.
// Hold only one identity and its peer definitions while reading the result.
func streamObjects(ctx context.Context, db *sql.DB, id int64, emit func(schema.Key, map[string]schema.Definition) error) error {
	rows, err := db.QueryContext(ctx, `SELECT identity_json, peer, fingerprint, definition FROM snapshot_objects
 WHERE run_id=? ORDER BY owner_name,parent_name,priority,identity_hash,peer`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	var key schema.Key
	var current string
	values := map[string]schema.Definition{}
	for rows.Next() {
		var identity, peer string
		var v schema.Definition
		if err := rows.Scan(&identity, &peer, &v.Hash, &v.Body); err != nil {
			return err
		}
		if current != identity {
			if current != "" {
				if err := emit(key, values); err != nil {
					return err
				}
				clear(values)
			}
			if err := json.Unmarshal([]byte(identity), &key); err != nil {
				return err
			}
			current = identity
		}
		if string(v.Body) != "null" {
			values[peer] = v
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if current != "" {
		return emit(key, values)
	}
	return nil
}
