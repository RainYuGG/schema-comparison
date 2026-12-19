package oracle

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

	"github.com/RainYuGG/schema-comparison/internal/config"
	"github.com/RainYuGG/schema-comparison/internal/dbconn"
	"github.com/RainYuGG/schema-comparison/internal/schema"
)

type logicalOwners map[string]string

func aliasesFor(p config.Target) logicalOwners {
	aliases := make(logicalOwners, len(p.OwnerMap))
	for logical, physical := range p.OwnerMap {
		aliases[physical] = logical
	}
	return aliases
}

// Translate only dictionary fields that identify local owners. Never rewrite
// expression text, object names, or a synonym's remote target.
func (aliases logicalOwners) translate(kind string, a schema.Attributes) {
	if len(aliases) == 0 {
		return
	}
	for _, field := range []string{"OBJ_OWNER", "INDEX_OWNER", "ITYP_OWNER", "DATA_TYPE_OWNER", "REFERENCED_OWNER", "TABLE_OWNER", "GRANTOR", "GRANTEE"} {
		if field == "TABLE_OWNER" && a["DB_LINK"] != "" {
			continue
		}
		if name, ok := aliases[a[field]]; ok {
			a[field] = name
		}
	}
	if kind == "OWNER" {
		if name, ok := aliases[a["OBJ_NAME"]]; ok {
			a["OBJ_NAME"] = name
		}
	}
}

func Collect(ctx context.Context, db *sql.DB, owners []string, target config.Target, timeout time.Duration, emit func(schema.Object) error) error {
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
	aliases := aliasesFor(target)
	for _, owner := range owners {
		tables := map[string]bool{}
		for _, q := range dictionary {
			query, cancel := context.WithTimeout(ctx, timeout)
			err := readObjects(query, tx, q, owner, target.PhysicalOwner(owner), aliases, func(o schema.Object) error {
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
				return &queryError{owner, q.kind, err}
			}
		}
	}
	return tx.Rollback()
}

func readObjects(ctx context.Context, tx *sql.Tx, q dictionaryQuery, owner, physical string, aliases logicalOwners, emit func(schema.Object) error) error {
	args := []any{physical}
	if q.kind == "SYNONYM" {
		args = append(args, physical)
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
	var pending schema.Object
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
		a := make(schema.Attributes, len(columns))
		for i, v := range vals {
			if v.Valid {
				if !utf8.ValidString(v.String) {
					return fmt.Errorf("invalid UTF-8 in %s", columns[i])
				}
				a[columns[i]] = v.String
			}
		}
		aliases.translate(q.kind, a)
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
		return emit(schema.Object{Key: schema.Key{Owner: owner, Kind: "OWNER", Name: owner}})
	}
	return flush()
}

func normalize(owner, kind string, a schema.Attributes) schema.Object {
	take := func(field string) string { v := a[field]; delete(a, field); return v }
	key := schema.Key{Owner: owner, Kind: kind, Name: take("OBJ_NAME"), Table: take("PARENT_NAME")}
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
	return schema.Object{Key: key, Attrs: a}
}

type queryError struct {
	owner, kind string
	cause       error
}

func (e *queryError) Error() string { return fmt.Sprintf("%s/%s: %v", e.owner, e.kind, e.cause) }
func (e *queryError) Unwrap() error { return e.cause }
func CollectionMessage(err error) string {
	var q *queryError
	if errors.As(err, &q) {
		return fmt.Sprintf("%s/%s: %s", q.owner, q.kind, dbconn.SafeError(err))
	}
	return dbconn.SafeError(err)
}
