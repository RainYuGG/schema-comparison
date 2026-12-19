package main

import (
	"context"
	"database/sql"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestOraclePilot(t *testing.T) {
	first := os.Getenv("TEST_ORACLE_1")
	if first == "" {
		t.Skip("set TEST_ORACLE_1 and TEST_ORACLE_2 for the pilot fixture")
	}
	read := func(dsn string) map[Key]Attributes {
		t.Helper()
		db, err := sql.Open("oracle", dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		result := map[Key]Attributes{}
		err = collect(context.Background(), db, []string{"APP", "GONE"}, Target{}, 2*time.Minute, func(o Object) error {
			if _, exists := result[o.Key]; exists {
				t.Errorf("duplicate generated identity %v", o.Key)
			}
			result[o.Key] = o.Attrs
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	a, b := read(first), read(os.Getenv("TEST_ORACLE_2"))
	var generated, checks int
	for k, v := range a {
		if k.Generated {
			generated++
			if !reflect.DeepEqual(v, b[k]) {
				t.Errorf("generated object differs: %v %v vs %v", k, v, b[k])
			}
		}
		if k.Kind == "CONSTRAINT" && k.Name == "CK_LONG" {
			checks++
			if len(v["CONDITION"]) < 4000 || !strings.Contains(v["CONDITION"], "FINISH") {
				t.Error("truncated condition")
			}
		}
	}
	if generated < 2 || checks != 1 {
		t.Errorf("generated=%d checks=%d", generated, checks)
	}
	get := func(table, kind, name string) Key { return Key{Owner: "APP", Table: table, Kind: kind, Name: name} }
	col := get("ORDERS", "COLUMN", "ID")
	if a[col]["PRECISION"] != "10" || b[col]["PRECISION"] != "12" {
		t.Errorf("wrong precision %v %v", a[col], b[col])
	}
	if a[get("ORDERS", "COLUMN", "Mixed")]["DEFAULT"] != "'a  B'" {
		t.Error("default lost")
	}
	if !reflect.DeepEqual(a[get("ORDERS", "COLUMN", "AUTO_ID")], b[get("ORDERS", "COLUMN", "AUTO_ID")]) {
		t.Error("identity name leaked")
	}
	if a[get("ORDERS", "INDEX", "IDX_ORDER")]["COLUMN_2"] != "ID" {
		t.Errorf("index order: %v", a[get("ORDERS", "INDEX", "IDX_ORDER")])
	}
	if !strings.Contains(a[get("ORDERS", "INDEX", "IDX_F")]["EXPRESSION_1"], "UPPER") {
		t.Error("expression missing")
	}
	if a[get("ORDERS", "CONSTRAINT", "FK_REF")]["REFERENCED_COLUMN_2"] != "B" {
		t.Error("fk unresolved")
	}
	if a[get("", "SYNONYM", "S")]["TABLE_NAME"] != "ORDERS" {
		t.Error("synonym missing")
	}
	if a[get("", "OWNER", "APP")] == nil || a[Key{Owner: "GONE", Kind: "OWNER", Name: "GONE"}] != nil {
		t.Error("owner detection")
	}
}

func TestNormalization(t *testing.T) {
	ck := normalize("A", "CONSTRAINT", Attributes{"OBJ_NAME": "check", "CONSTRAINT_TYPE": "C", "COLUMN": "arbitrary", "CONDITION": "x <> 'A  b'  "})
	if _, ok := ck.Attrs["COLUMN"]; ok || ck.Attrs["CONDITION"] != "x <> 'A  b'" {
		t.Fatal(ck)
	}
	col := normalize("A", "COLUMN", Attributes{"OBJ_NAME": "Mixed", "PARENT_NAME": "T", "IDENTITY_COLUMN": "YES", "DEFAULT": "SYS_1.nextval"})
	if _, ok := col.Attrs["DEFAULT"]; ok || col.Name != "Mixed" {
		t.Fatal(col)
	}
	ix := normalize("A", "INDEX", Attributes{"OBJ_NAME": "IDX", "COLUMN": "SYS_TEMP", "EXPRESSION": "upper(x)", "POS": "2"})
	if _, ok := ix.Attrs["COLUMN_2"]; ok || ix.Attrs["EXPRESSION_2"] != "upper(x)" {
		t.Fatal(ix)
	}
}

func TestOwnerReferences(t *testing.T) {
	m := Target{OwnerMap: map[string]string{"SAR": "F12SAR"}}.logicalOwners()
	for _, k := range []string{"REFERENCED_OWNER", "INDEX_OWNER", "ITYP_OWNER", "DATA_TYPE_OWNER", "TABLE_OWNER", "GRANTOR", "GRANTEE"} {
		attrs := Attributes{k: "F12SAR", "OBJ_NAME": "F12SAR", "DEFAULT": "'F12SAR'"}
		m.translate("SYNONYM", attrs)
		if attrs[k] != "SAR" || attrs["DEFAULT"] != "'F12SAR'" || attrs["OBJ_NAME"] != "F12SAR" {
			t.Fatal(attrs)
		}
	}
	remote := Attributes{"TABLE_OWNER": "F12SAR", "DB_LINK": "DB_REMOTE"}
	m.translate("SYNONYM", remote)
	if remote["TABLE_OWNER"] != "F12SAR" {
		t.Fatal(remote)
	}
}

func TestFleetOracle(t *testing.T) {
	dsn := os.Getenv("TEST_FLEET_ORACLE")
	if dsn == "" {
		t.Skip("requires testdata/fleet.sql")
	}
	db, err := sql.Open("oracle", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg, err := loadConfig("config.fleet.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	g := cfg.Groups[0]
	var first map[Key]Attributes
	for _, p := range g.Databases {
		objects := map[Key]Attributes{}
		err := collect(context.Background(), db, g.Owners, p, time.Minute, func(o Object) error {
			if o.Attrs == nil {
				t.Fatalf("missing %v", o.Key)
			}
			objects[o.Key] = o.Attrs
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if objects[Key{Owner: "SAR", Table: "T", Kind: "TABLE", Name: "T"}] == nil || objects[Key{Owner: "CIM", Table: "BASE", Kind: "TABLE", Name: "BASE"}] == nil {
			t.Fatal(objects)
		}
		if first == nil {
			first = objects
		}
		if !reflect.DeepEqual(first, objects) {
			t.Fatalf("%s differs: %v vs %v", p.Name, first, objects)
		}
	}
}
