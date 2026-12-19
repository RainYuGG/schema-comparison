package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

type definition struct {
	hash, body []byte
}

func define(a Attributes) definition {
	body, _ := json.Marshal(a) // encoding/json sorts string map keys
	hash := sha256.Sum256(body)
	return definition{hash[:], body}
}

type difference struct {
	Status           string
	Missing, Changed []string
	Variants         []definition
	Members          map[string]int
}

func compare(peers []string, values map[string]definition) difference {
	d := difference{Status: "MATCHED", Members: map[string]int{}}
	numbers := map[string]int{}
	for _, peer := range peers {
		v, ok := values[peer]
		if !ok {
			d.Missing = append(d.Missing, peer)
			d.Members[peer] = 0
			continue
		}
		n := numbers[string(v.hash)]
		if n == 0 {
			d.Variants = append(d.Variants, v)
			n = len(d.Variants)
			numbers[string(v.hash)] = n
		}
		d.Members[peer] = n
	}
	if len(d.Variants) > 1 {
		d.Status = "DIFFERENT"
		changed := map[string]bool{}
		var first Attributes
		json.Unmarshal(d.Variants[0].body, &first)
		for _, v := range d.Variants[1:] {
			var a Attributes
			json.Unmarshal(v.body, &a)
			for k, value := range a {
				if x, ok := first[k]; !ok || x != value {
					changed[k] = true
				}
			}
			for k := range first {
				if _, ok := a[k]; !ok {
					changed[k] = true
				}
			}
		}
		d.Changed = slices.Sorted(maps.Keys(changed))
	}
	// A partial object can still have multiple definitions among present peers.
	if len(d.Missing) > 0 {
		d.Status = "MISSING"
	}
	return d
}

type summaryKey struct{ peer, owner, kind string }
type counts struct{ matched, missing, different int }
type totals map[summaryKey]counts

func (s totals) record(k Key, d difference) {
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

func buildReport(ctx context.Context, db *sql.DB, id int64, g Group) error {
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
	err := streamObjects(ctx, db, id, func(k Key, values map[string]definition) error {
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
		d := compare(peers, values)
		summary.record(k, d)
		item++
		if err := inventory.record(ctx, item, k, d); err != nil {
			return err
		}
		for i, v := range d.Variants {
			if err := variants.add(ctx, id, item, i+1, v.hash, v.body); err != nil {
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
		if err := b.flush(ctx); err != nil {
			return err
		}
	}
	return inventory.finish(ctx, g)
}

// The staging primary key places tables immediately before their children.
// Hold only one identity and its peer definitions while reading the result.
func streamObjects(ctx context.Context, db *sql.DB, id int64, emit func(Key, map[string]definition) error) error {
	rows, err := db.QueryContext(ctx, `SELECT identity_json, peer, fingerprint, definition FROM snapshot_objects
 WHERE run_id=? ORDER BY owner_name,parent_name,priority,identity_hash,peer`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	var key Key
	var current string
	values := map[string]definition{}
	for rows.Next() {
		var identity, peer string
		var v definition
		if err := rows.Scan(&identity, &peer, &v.hash, &v.body); err != nil {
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
		if string(v.body) != "null" {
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
