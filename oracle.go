package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"
	"unicode/utf8"

	_ "github.com/sijms/go-ora/v2"
)

// Table identifies the parent for suppressing cascading differences.
// Name and Qualifier are separate to avoid concatenating quoted identifiers.
type Key struct {
	Owner, Table, Kind, Name, Qualifier string
	Generated                           bool
}
type Attributes map[string]string
type Object struct {
	Key
	Attrs Attributes
}

func collect(ctx context.Context, db *sql.DB, owners []string, timeout time.Duration, emit func(Object) error) error {
	db.SetMaxOpenConns(1)
	dial, cancel := context.WithTimeout(ctx, timeout)
	conn, err := db.Conn(dial)
	cancel()
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer conn.Close()
	// go-ora rejects sql.TxOptions.ReadOnly. BeginTx disables autocommit,
	// then Oracle establishes the read-only snapshot before the first SELECT.
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	start, stop := context.WithTimeout(ctx, timeout)
	_, err = tx.ExecContext(start, "SET TRANSACTION READ ONLY")
	stop()
	if err != nil {
		return fmt.Errorf("read-only transaction: %w", err)
	}
	for _, owner := range owners {
		tables := map[string]bool{}
		for _, q := range dictionary {
			query, cancel := context.WithTimeout(ctx, timeout)
			err := readObjects(query, tx, q, owner, func(o Object) error {
				if o.Kind == "TABLE" {
					tables[o.Name] = true
				}
				if o.Table != "" && !tables[o.Table] {
					return nil
				}
				return emit(o)
			})
			cancel()
			if err != nil {
				return fmt.Errorf("%s/%s: %w", owner, q.kind, err)
			}
		}
	}
	return tx.Rollback()
}

func readObjects(ctx context.Context, tx *sql.Tx, q dictionaryQuery, owner string, emit func(Object) error) error {
	args := []any{owner}
	if q.kind == "SYNONYM" {
		args = append(args, owner)
	}
	rows, err := tx.QueryContext(ctx, q.query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return err
	}
	vals := make([]sql.NullString, len(columns))
	dest := make([]any, len(columns))
	for i := range vals {
		dest[i] = &vals[i]
	}
	var pending Object
	// Generated definitions can repeat, including identical unnamed checks.
	// The queries order mutable flags before Oracle names within each table,
	// giving copies a deterministic position even when the names change.
	var generatedTable string
	copies := make(map[string]int)
	flush := func() error {
		if pending.Kind == "" {
			return nil
		}
		if pending.Generated {
			// Oracle assigns different names to identical keys on separate systems.
			// Match on definition, excluding mutable enforcement/visibility flags.
			structural := maps.Clone(pending.Attrs)
			for _, n := range []string{"STATUS", "VALIDATED", "RELY", "VISIBILITY", "DEFERRED", "DEFERRABLE"} {
				delete(structural, n)
			}
			body, _ := json.Marshal(structural)
			if generatedTable != pending.Table {
				clear(copies)
				generatedTable = pending.Table
			}
			name := fmt.Sprintf("generated-%x", sha256.Sum256(body))
			copies[name]++
			pending.Name = fmt.Sprintf("%s-%d", name, copies[name])
		}
		return emit(pending)
	}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		a := make(Attributes, len(columns))
		for i, v := range vals {
			if v.Valid {
				if !utf8.ValidString(v.String) {
					return fmt.Errorf("invalid UTF-8 in %s", columns[i])
				}
				a[columns[i]] = v.String
			}
		}
		obj := normalize(owner, q.kind, a)
		if obj.Name == "" {
			return errors.New("dictionary returned an empty name")
		}
		if pending.Key == obj.Key && (q.kind == "INDEX" || q.kind == "CONSTRAINT") {
			maps.Copy(pending.Attrs, obj.Attrs)
			continue
		}
		if err := flush(); err != nil {
			return err
		}
		pending = obj
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if q.kind == "OWNER" && pending.Kind == "" {
		// An empty owner query is different from a failed query. Stage an
		// explicit absence so even a typo missing on every peer is visible.
		return emit(Object{Key: Key{Owner: owner, Kind: "OWNER", Name: owner}})
	}
	return flush()
}

func normalize(owner, kind string, a Attributes) Object {
	take := func(field string) string { v := a[field]; delete(a, field); return v }
	key := Key{Owner: owner, Kind: kind, Name: take("OBJ_NAME"), Table: take("PARENT_NAME")}
	if s := take("OBJ_OWNER"); s != "" {
		key.Owner = s
	}
	generated := take("IS_GENERATED")
	key.Generated = generated == "Y" || generated == "GENERATED NAME"
	switch kind {
	case "TABLE":
		key.Table = key.Name
	case "COLUMN":
		if a["IDENTITY_COLUMN"] == "YES" {
			delete(a, "DEFAULT")
		}
	case "CONSTRAINT":
		// Check expressions can reference several columns without a position.
		if a["CONSTRAINT_TYPE"] == "C" {
			delete(a, "COLUMN")
		}
	case "INDEX":
		if a["INDEX_OWNER"] != owner {
			key.Qualifier = a["INDEX_OWNER"]
		}
		if a["EXPRESSION"] != "" {
			delete(a, "COLUMN")
		}
	case "GRANT":
		if a["OBJECT_TYPE"] == "TABLE" {
			key.Table = key.Name
		}
		parts, _ := json.Marshal([]string{a["OBJECT_TYPE"], a["GRANTOR"], a["GRANTEE"], a["PRIVILEGE"]})
		key.Qualifier = string(parts)
	}
	for _, n := range []string{"DEFAULT", "CONDITION", "EXPRESSION"} {
		if v, ok := a[n]; ok {
			a[n] = strings.TrimSpace(v)
		}
	}
	if pos := take("POS"); pos != "" {
		for _, field := range []string{"COLUMN", "REFERENCED_COLUMN", "DESCEND", "EXPRESSION"} {
			if val, ok := a[field]; ok {
				delete(a, field)
				a[field+"_"+pos] = val
			}
		}
	}
	return Object{key, a}
}
