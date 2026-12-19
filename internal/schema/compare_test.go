package schema

import (
	"reflect"
	"strings"
	"testing"
)

func TestPeerDifferences(t *testing.T) {
	peers := []string{"a", "b", "c"}
	attrs := []Attributes{{"PRECISION": "10", "DEFAULT": "'Aa'"}, {"PRECISION": "10", "DEFAULT": "'Aa'"}, {"PRECISION": "12", "DEFAULT": "'aa'"}}
	v := map[string]Definition{}
	for i, p := range peers {
		v[p] = Define(attrs[i])
	}
	d := Compare(peers, v)
	if d.Status != "DIFFERENT" || len(d.Variants) != 2 || !reflect.DeepEqual(d.Changed, []string{"DEFAULT", "PRECISION"}) {
		t.Fatal(d)
	}
	delete(v, "c")
	d = Compare(peers, v)
	if d.Status != "MISSING" || !reflect.DeepEqual(d.Missing, []string{"c"}) {
		t.Fatal(d)
	}
	if Compare(peers[:2], v).Status != "MATCHED" {
		t.Fatal("equal objects flagged")
	}
	if Compare(peers, nil).Status != "MISSING" {
		t.Fatal("expected owner absent everywhere")
	}
}

func TestStableObjectIDs(t *testing.T) {
	a := Key{Owner: "A.B", Table: "C", Kind: "COLUMN", Name: "Mixed"}
	b := Key{Owner: "A", Table: "B.C", Kind: "COLUMN", Name: "Mixed"}
	if NodeID(a) == NodeID(b) || strings.Contains(NodeID(a), "Mixed") {
		t.Fatal("unsafe identity")
	}
}
