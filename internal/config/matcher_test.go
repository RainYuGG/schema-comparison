package config

import (
	"reflect"
	"testing"

	"github.com/RainYuGG/schema-comparison/internal/model"
)

func TestMatcherResolveOwnersFabPatternsAndOverrides(t *testing.T) {
	rules := []SchemaRule{
		{Pattern: `^CIM$`, LogicalOwner: "CIM"},
		{Pattern: `^F\d+(SAR)$`, LogicalOwner: "$1"},
		{Pattern: `^SAR$`, LogicalOwner: "SAR"},
	}
	m, err := NewMatcher(rules, nil, nil)
	if err != nil {
		t.Fatalf("NewMatcher: %v", err)
	}

	dbF12 := DBConfig{Name: "F12"}
	got := m.ResolveOwners(dbF12, []string{"SYS", "SYSTEM", "CIM", "F12SAR", "OTHER"})
	want := map[string]string{"CIM": "CIM", "F12SAR": "SAR"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ResolveOwners(F12) = %v, want %v", got, want)
	}

	// Per-DB owner_map override takes precedence over regex rules
	dbCustom := DBConfig{
		Name: "F99",
		OwnerMap: map[string]string{
			"CUSTOM_SAR": "SAR",
			"F99SAR":     "LEGACY_SAR",
		},
	}
	gotCustom := m.ResolveOwners(dbCustom, []string{"CIM", "CUSTOM_SAR", "F99SAR", "OTHER"})
	wantCustom := map[string]string{
		"CIM":        "CIM",
		"CUSTOM_SAR": "SAR",
		"F99SAR":     "LEGACY_SAR",
	}
	if !reflect.DeepEqual(gotCustom, wantCustom) {
		t.Fatalf("ResolveOwners(F99) = %v, want %v", gotCustom, wantCustom)
	}

	// Explicit db.Owners restricts scope to listed owners (still applying mapping)
	dbExplicit := DBConfig{
		Name:   "F17",
		Owners: []string{"F17SAR"},
	}
	gotExplicit := m.ResolveOwners(dbExplicit, []string{"CIM", "F17SAR"})
	wantExplicit := map[string]string{"F17SAR": "SAR"}
	if !reflect.DeepEqual(gotExplicit, wantExplicit) {
		t.Fatalf("ResolveOwners(explicit) = %v, want %v", gotExplicit, wantExplicit)
	}
}

func TestMatcherResolveGranteeAndIgnoreGlobs(t *testing.T) {
	granteeRules := []SchemaRule{
		{Pattern: `^F\d+(SAR_.*)$`, LogicalOwner: "$1"},
	}
	ignoreRules := []IgnoreRule{
		{ObjectType: "TABLE", LogicalOwner: "SAR", NameGlob: "TMP_*"},
		{ObjectType: "*", LogicalOwner: "CIM", NameGlob: "DBG_*"},
	}
	m, err := NewMatcher(nil, granteeRules, ignoreRules)
	if err != nil {
		t.Fatalf("NewMatcher: %v", err)
	}

	ownerMap := map[string]string{"F12SAR": "SAR", "CIM": "CIM"}

	if got := m.ResolveGrantee("F12SAR", ownerMap); got != "SAR" {
		t.Fatalf("ResolveGrantee(F12SAR) = %q, want SAR", got)
	}
	if got := m.ResolveGrantee("F12SAR_RO", ownerMap); got != "SAR_RO" {
		t.Fatalf("ResolveGrantee(F12SAR_RO) = %q, want SAR_RO", got)
	}
	if got := m.ResolveGrantee("PUBLIC", ownerMap); got != "PUBLIC" {
		t.Fatalf("ResolveGrantee(PUBLIC) = %q, want PUBLIC", got)
	}

	if !m.IsIgnored(model.ObjectKey{Type: model.ObjTable, LogicalOwner: "SAR", Name: "TMP_LOAD"}) {
		t.Fatalf("expected SAR.TMP_LOAD TABLE to be ignored")
	}
	if m.IsIgnored(model.ObjectKey{Type: model.ObjTable, LogicalOwner: "SAR", Name: "LOT"}) {
		t.Fatalf("expected SAR.LOT TABLE not to be ignored")
	}
	if m.IsIgnored(model.ObjectKey{Type: model.ObjIndex, LogicalOwner: "SAR", Name: "TMP_LOAD"}) {
		t.Fatalf("expected SAR.TMP_LOAD INDEX not to be ignored (rule scoped to TABLE)")
	}
	if !m.IsIgnored(model.ObjectKey{Type: model.ObjView, LogicalOwner: "CIM", Name: "DBG_VIEW"}) {
		t.Fatalf("expected wildcard object_type rule to ignore CIM.DBG_VIEW")
	}
}
