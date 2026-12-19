package report

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/RainYuGG/schema-comparison/internal/schema"
)

type batch struct {
	db          *sql.DB
	insert      string
	args        []any
	rows, bytes int
}

func (b *batch) add(ctx context.Context, args ...any) error {
	for _, v := range args {
		switch s := v.(type) {
		case string:
			b.bytes += len(s)
		case []byte:
			b.bytes += len(s)
		}
	}
	b.args = append(b.args, args...)
	b.rows++
	if b.rows >= 250 || b.bytes >= 1<<20 {
		return b.Flush(ctx)
	}
	return nil
}
func (b *batch) Flush(ctx context.Context) error {
	if b.rows == 0 {
		return nil
	}
	row := "(" + strings.Repeat("?,", len(b.args)/b.rows-1) + "?)"
	_, err := b.db.ExecContext(ctx, b.insert+strings.Repeat(row+",", b.rows-1)+row, b.args...)
	clear(b.args)
	b.rows, b.bytes, b.args = 0, 0, b.args[:0]
	return err
}

type Snapshot struct {
	batch
	id   int64
	peer string
}

func NewSnapshot(db *sql.DB, id int64, peer string) *Snapshot {
	return &Snapshot{batch{db: db, insert: `INSERT INTO snapshot_objects (run_id,owner_name,parent_name,priority,identity_hash,peer,identity_json,fingerprint,definition) VALUES `}, id, peer}
}
func (s *Snapshot) Add(ctx context.Context, o schema.Object) error {
	key, _ := json.Marshal(o.Key)
	hash := sha256.Sum256(key)
	d := schema.Define(o.Attrs)
	priority := 1
	if o.Kind == "TABLE" {
		priority = 0
	}
	return s.batch.add(ctx, s.id, o.Owner, o.Table, priority, hash[:], s.peer, key, d.Hash, d.Body)
}
