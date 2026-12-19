package main

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
)

// Use the real staging and publication paths to exercise both reporting clients.
func fleetFixture(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	lock, err := acquire(ctx, db)
	must(err)
	defer lock.release()
	g := Group{Name: "FAB", Owners: []string{"CIM", "SAR"}}
	for i := 1; i <= 40; i++ {
		name := fmt.Sprintf("F%02d", i)
		p := Target{Name: name}
		if i != 3 {
			p.OwnerMap = map[string]string{"SAR": name + "SAR"}
		}
		g.Databases = append(g.Databases, p)
	}
	id, err := startRun(ctx, db, g)
	must(err)
	for _, p := range g.Databases {
		s := newSnapshot(db, id, p.Name)
		n := 0
		add := func(owner, table, kind, name string, a Attributes) {
			n++
			must(s.add(ctx, Object{Key: Key{Owner: owner, Table: table, Kind: kind, Name: name}, Attrs: a}))
		}
		for _, owner := range g.Owners {
			add(owner, "", "OWNER", owner, Attributes{"PRESENT": "YES"})
		}
		for _, table := range []string{"PRODUCT", "LOT", "EQUIPMENT"} {
			add("CIM", table, "TABLE", table, Attributes{"TEMPORARY": "N"})
		}
		for _, table := range []string{"ORDERS", "CUSTOMER", "SHIPPING"} {
			add("SAR", table, "TABLE", table, Attributes{"TEMPORARY": "N"})
		}
		for i := 0; i < 31; i++ {
			name := fmt.Sprintf("ATTR_%02d", i)
			if i == 0 {
				name = "ID"
			}
			add("SAR", "ORDERS", "COLUMN", name, Attributes{"DATA_TYPE": "NUMBER", "PRECISION": "10"})
		}
		length := "20"
		if p.Name == "F17" {
			length = "30"
		}
		add("SAR", "ORDERS", "COLUMN", "ORDER_NO", Attributes{"DATA_TYPE": "VARCHAR2", "LENGTH": length, "CHAR_USED": "C", "NULLABLE": "N"})
		if p.Name != "F18" {
			add("SAR", "ORDERS", "INDEX", "IDX_ORDER_DATE", Attributes{"COLUMN_1": "ORDER_DATE", "DESCEND_1": "ASC"})
		}
		add("SAR", "ORDERS", "CONSTRAINT", "PK_ORDERS", Attributes{"CONSTRAINT_TYPE": "P", "COLUMN_1": "ID"})
		add("SAR", "ORDERS", "GRANT", "ORDERS", Attributes{"PRIVILEGE": "SELECT", "GRANTEE": "CIM"})
		add("SAR", "", "SYNONYM", "S_ORDER", Attributes{"TABLE_NAME": "ORDERS"})
		must(s.flush(ctx))
		must(finishPeer(ctx, db, id, p.Name, n, ""))
	}
	must(buildReport(ctx, db, id, g))
	must(lock.publish(ctx, id, g.Name))
	must(cleanup(ctx, db, 90))
	return id
}

func TestCompleteSnapshot(t *testing.T) {
	db := testReport(t)
	id := fleetFixture(t, db)
	for q, want := range map[string]int{
		"SELECT COUNT(*) FROM report_details WHERE run_id=?":                                                                                           80,
		"SELECT COUNT(*) FROM explorer_definitions WHERE run_id=? AND object_name='ID'":                                                                1,
		"SELECT COUNT(*) FROM explorer_definitions WHERE run_id=? AND object_name='ORDER_NO'":                                                          2,
		"SELECT COUNT(*) FROM explorer_members WHERE run_id=?":                                                                                         80,
		"SELECT COUNT(*) FROM explorer_peers WHERE run_id=? AND peer='F17' AND physical_owner='F17SAR'":                                                1,
		"SELECT COUNT(*) FROM explorer_nodes WHERE run_id=? AND kind='TABLE' AND label='ORDERS' AND changed=2 AND self_missing=0 AND self_different=0": 1,
	} {
		var n int
		if err := db.QueryRow(q, id).Scan(&n); err != nil || n != want {
			t.Errorf("%s: got %d want %d %v", q, n, want, err)
		}
	}
}

func TestStableObjectIDs(t *testing.T) {
	a := Key{Owner: "A.B", Table: "C", Kind: "COLUMN", Name: "Mixed"}
	b := Key{Owner: "A", Table: "B.C", Kind: "COLUMN", Name: "Mixed"}
	if nodeID(a) == nodeID(b) || strings.Contains(nodeID(a), "Mixed") {
		t.Fatal("unsafe identity")
	}
}
