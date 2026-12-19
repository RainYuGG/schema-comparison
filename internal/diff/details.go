package diff

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/pmezard/go-difflib/difflib"

	"github.com/RainYuGG/schema-comparison/internal/model"
	"github.com/RainYuGG/schema-comparison/internal/normalize"
)

// BuildDetails compares two canonical JSON payloads (ref vs other) and returns granular
// DiffDetailRows (with comma-separated no-space affected_dbs) plus a concise summary string.
func BuildDetails(
	objType model.ObjectType,
	refLabel string,
	refJSON []byte,
	otherLabel string,
	otherJSON []byte,
	affectedDBs []string,
	maxDiffBytes int,
) ([]model.DiffDetailRow, string, error) {
	if maxDiffBytes <= 0 {
		maxDiffBytes = 16384
	}
	sortedDBs := append([]string(nil), affectedDBs...)
	sort.Strings(sortedDBs)
	affectedStr := strings.Join(sortedDBs, ",")
	affectedCount := len(sortedDBs)

	var details []model.DiffDetailRow
	add := func(kind, item string, action model.DiffAction, refVal, otherVal string) {
		details = append(details, model.DiffDetailRow{
			DetailKind:      kind,
			ItemName:        capItemName(item, 256),
			DiffAction:      action,
			RefLabel:        refLabel,
			RefValue:        refVal,
			OtherLabel:      otherLabel,
			OtherValue:      otherVal,
			AffectedDBCount: affectedCount,
			AffectedDBs:     affectedStr,
		})
	}

	switch objType {
	case model.ObjTable:
		var a, b normalize.CanonicalTable
		if err := json.Unmarshal(refJSON, &a); err != nil {
			return nil, "", err
		}
		if err := json.Unmarshal(otherJSON, &b); err != nil {
			return nil, "", err
		}
		diffAttr := func(name, va, vb string) {
			if va != vb {
				add("TABLE_ATTR", name, model.ActionMismatch, va, vb)
			}
		}
		diffAttr("TEMPORARY", a.Temporary, b.Temporary)
		diffAttr("DURATION", a.Duration, b.Duration)
		diffAttr("PARTITIONED", a.Partitioned, b.Partitioned)
		diffAttr("IOT_TYPE", a.IOTType, b.IOTType)
		diffAttr("READ_ONLY", a.ReadOnly, b.ReadOnly)
		diffAttr("TABLESPACE", a.Tablespace, b.Tablespace)

		aCols := make(map[string]normalize.CanonicalTableColumn, len(a.Columns))
		for _, c := range a.Columns {
			aCols[c.Name] = c
		}
		bCols := make(map[string]normalize.CanonicalTableColumn, len(b.Columns))
		for _, c := range b.Columns {
			bCols[c.Name] = c
		}
		for _, name := range unionSortedKeys(aCols, bCols) {
			ca, okA := aCols[name]
			cb, okB := bCols[name]
			switch {
			case okA && !okB:
				add("COLUMN", name, model.ActionMissing, formatColumn(ca), "ABSENT")
			case !okA && okB:
				add("COLUMN", name, model.ActionExtra, "ABSENT", formatColumn(cb))
			default:
				fa, fb := formatColumn(ca), formatColumn(cb)
				if fa != fb {
					add("COLUMN", name, model.ActionMismatch, fa, fb)
				}
			}
		}

		aCons := make(map[string]normalize.CanonicalConstraint, len(a.Constraints))
		for _, c := range a.Constraints {
			aCons[c.LogicalKey] = c
		}
		bCons := make(map[string]normalize.CanonicalConstraint, len(b.Constraints))
		for _, c := range b.Constraints {
			bCons[c.LogicalKey] = c
		}
		for _, k := range unionSortedKeys(aCons, bCons) {
			ca, okA := aCons[k]
			cb, okB := bCons[k]
			switch {
			case okA && !okB:
				add("CONSTRAINT", k, model.ActionMissing, formatConstraint(ca), "ABSENT")
			case !okA && okB:
				add("CONSTRAINT", k, model.ActionExtra, "ABSENT", formatConstraint(cb))
			default:
				fa, fb := formatConstraint(ca), formatConstraint(cb)
				if fa != fb {
					add("CONSTRAINT", k, model.ActionMismatch, fa, fb)
				}
			}
		}

		fa, fb := formatPartitionPolicy(a.PartitionPolicy), formatPartitionPolicy(b.PartitionPolicy)
		if fa != fb {
			add("PARTITION_POLICY", "POLICY", model.ActionMismatch, fa, fb)
		}

	case model.ObjTablePartition:
		var a, b normalize.CanonicalTablePartitions
		if err := json.Unmarshal(refJSON, &a); err != nil {
			return nil, "", err
		}
		if err := json.Unmarshal(otherJSON, &b); err != nil {
			return nil, "", err
		}
		if a.PartitioningType != b.PartitioningType {
			add("PARTITION_ATTR", "PARTITIONING_TYPE", model.ActionMismatch, a.PartitioningType, b.PartitioningType)
		}
		// Group partitions by LogicalKey into slices so HASH partitions colliding on "~AUTO:" are diffed accurately.
		aParts := make(map[string][]normalize.CanonicalPartition)
		for _, p := range a.Partitions {
			aParts[p.LogicalKey] = append(aParts[p.LogicalKey], p)
		}
		bParts := make(map[string][]normalize.CanonicalPartition)
		for _, p := range b.Partitions {
			bParts[p.LogicalKey] = append(bParts[p.LogicalKey], p)
		}
		for _, k := range unionSortedKeys(aParts, bParts) {
			pa, okA := aParts[k]
			pb, okB := bParts[k]
			switch {
			case okA && !okB:
				add("PARTITION", k, model.ActionMissing, formatPartitionList(pa), "ABSENT")
			case !okA && okB:
				add("PARTITION", k, model.ActionExtra, "ABSENT", formatPartitionList(pb))
			default:
				fa, fb := formatPartitionList(pa), formatPartitionList(pb)
				if fa != fb {
					add("PARTITION", k, model.ActionMismatch, fa, fb)
				}
			}
		}

	case model.ObjIndex:
		var a, b normalize.CanonicalIndex
		if err := json.Unmarshal(refJSON, &a); err != nil {
			return nil, "", err
		}
		if err := json.Unmarshal(otherJSON, &b); err != nil {
			return nil, "", err
		}
		diffAttr := func(name, va, vb string) {
			if va != vb {
				add("INDEX_ATTR", name, model.ActionMismatch, va, vb)
			}
		}
		diffAttr("TABLE", a.TableOwner+"."+a.TableName, b.TableOwner+"."+b.TableName)
		diffAttr("INDEX_TYPE", a.IndexType, b.IndexType)
		diffAttr("UNIQUENESS", a.Uniqueness, b.Uniqueness)
		diffAttr("COMPRESSION", a.Compression, b.Compression)
		diffAttr("PREFIX_LENGTH", formatOptInt(a.PrefixLength), formatOptInt(b.PrefixLength))
		diffAttr("PARTITIONED", a.Partitioned, b.Partitioned)
		diffAttr("VISIBILITY", a.Visibility, b.Visibility)
		diffAttr("TABLESPACE", a.Tablespace, b.Tablespace)
		diffAttr("STATUS", a.Status, b.Status)

		fa, fb := formatIndexCols(a.Columns), formatIndexCols(b.Columns)
		if fa != fb {
			add("INDEX_COL", "COLUMNS", model.ActionMismatch, fa, fb)
		}
		ppa, ppb := formatPartitionPolicy(a.PartitionPolicy), formatPartitionPolicy(b.PartitionPolicy)
		if ppa != ppb {
			add("PARTITION_POLICY", "POLICY", model.ActionMismatch, ppa, ppb)
		}

	case model.ObjSynonym:
		var a, b normalize.CanonicalSynonym
		if err := json.Unmarshal(refJSON, &a); err != nil {
			return nil, "", err
		}
		if err := json.Unmarshal(otherJSON, &b); err != nil {
			return nil, "", err
		}
		ta, tb := a.TableOwner+"."+a.TableName, b.TableOwner+"."+b.TableName
		if ta != tb {
			add("SYNONYM_ATTR", "TARGET", model.ActionMismatch, ta, tb)
		}
		if a.DBLink != b.DBLink {
			add("SYNONYM_ATTR", "DB_LINK", model.ActionMismatch, a.DBLink, b.DBLink)
		}

	case model.ObjTabPriv:
		var a, b normalize.CanonicalTabPriv
		if err := json.Unmarshal(refJSON, &a); err != nil {
			return nil, "", err
		}
		if err := json.Unmarshal(otherJSON, &b); err != nil {
			return nil, "", err
		}
		aPrivs := make(map[string]normalize.CanonicalPrivItem, len(a.Privileges))
		for _, p := range a.Privileges {
			aPrivs[p.Privilege] = p
		}
		bPrivs := make(map[string]normalize.CanonicalPrivItem, len(b.Privileges))
		for _, p := range b.Privileges {
			bPrivs[p.Privilege] = p
		}
		for _, p := range unionSortedKeys(aPrivs, bPrivs) {
			pa, okA := aPrivs[p]
			pb, okB := bPrivs[p]
			switch {
			case okA && !okB:
				add("PRIV", p, model.ActionMissing, formatPriv(pa), "ABSENT")
			case !okA && okB:
				add("PRIV", p, model.ActionExtra, "ABSENT", formatPriv(pb))
			default:
				fa, fb := formatPriv(pa), formatPriv(pb)
				if fa != fb {
					add("PRIV", p, model.ActionMismatch, fa, fb)
				}
			}
		}

	case model.ObjSequence:
		var a, b normalize.CanonicalSequence
		if err := json.Unmarshal(refJSON, &a); err != nil {
			return nil, "", err
		}
		if err := json.Unmarshal(otherJSON, &b); err != nil {
			return nil, "", err
		}
		pairs := [][3]string{
			{"MIN_VALUE", a.MinValue, b.MinValue},
			{"MAX_VALUE", a.MaxValue, b.MaxValue},
			{"INCREMENT_BY", a.IncrementBy, b.IncrementBy},
			{"CYCLE_FLAG", a.CycleFlag, b.CycleFlag},
			{"ORDER_FLAG", a.OrderFlag, b.OrderFlag},
			{"CACHE_SIZE", a.CacheSize, b.CacheSize},
			{"SCALE_FLAG", a.ScaleFlag, b.ScaleFlag},
			{"EXTEND_FLAG", a.ExtendFlag, b.ExtendFlag},
			{"SESSION_FLAG", a.SessionFlag, b.SessionFlag},
			{"KEEP_VALUE", a.KeepValue, b.KeepValue},
		}
		for _, p := range pairs {
			if p[1] != p[2] {
				add("SEQUENCE_ATTR", p[0], model.ActionMismatch, p[1], p[2])
			}
		}

	case model.ObjView:
		var a, b normalize.CanonicalView
		if err := json.Unmarshal(refJSON, &a); err != nil {
			return nil, "", err
		}
		if err := json.Unmarshal(otherJSON, &b); err != nil {
			return nil, "", err
		}
		if a.ReadOnly != b.ReadOnly {
			add("VIEW_ATTR", "READ_ONLY", model.ActionMismatch, a.ReadOnly, b.ReadOnly)
		}
		if a.Text != b.Text {
			ud := buildUnifiedDiff(refLabel, a.Text, otherLabel, b.Text, maxDiffBytes)
			add("SOURCE_DIFF", "VIEW_SQL", model.ActionMismatch, fmt.Sprintf("%d chars", len(a.Text)), ud)
		}

	case model.ObjTrigger:
		var a, b normalize.CanonicalTrigger
		if err := json.Unmarshal(refJSON, &a); err != nil {
			return nil, "", err
		}
		if err := json.Unmarshal(otherJSON, &b); err != nil {
			return nil, "", err
		}
		pairs := [][3]string{
			{"TRIGGER_TYPE", a.TriggerType, b.TriggerType},
			{"TRIGGERING_EVENT", a.TriggeringEvent, b.TriggeringEvent},
			{"BASE_OBJECT_TYPE", a.BaseObjectType, b.BaseObjectType},
			{"TABLE", a.TableOwner + "." + a.TableName, b.TableOwner + "." + b.TableName},
			{"COLUMN_NAME", a.ColumnName, b.ColumnName},
			{"REFERENCING_NAMES", a.ReferencingNames, b.ReferencingNames},
			{"STATUS", a.Status, b.Status},
			{"WHEN_CLAUSE", a.WhenClause, b.WhenClause},
			{"DESCRIPTION", a.Description, b.Description},
		}
		for _, p := range pairs {
			if p[1] != p[2] {
				add("TRIGGER_ATTR", p[0], model.ActionMismatch, p[1], p[2])
			}
		}
		if a.TriggerBody != b.TriggerBody {
			ud := buildUnifiedDiff(refLabel, a.TriggerBody, otherLabel, b.TriggerBody, maxDiffBytes)
			add("SOURCE_DIFF", "TRIGGER_BODY", model.ActionMismatch, fmt.Sprintf("%d chars", len(a.TriggerBody)), ud)
		}

	case model.ObjPLSQL:
		var a, b normalize.CanonicalPLSQL
		if err := json.Unmarshal(refJSON, &a); err != nil {
			return nil, "", err
		}
		if err := json.Unmarshal(otherJSON, &b); err != nil {
			return nil, "", err
		}
		if a.Status != b.Status {
			add("PLSQL_ATTR", "STATUS", model.ActionMismatch, a.Status, b.Status)
		}
		if a.Source != b.Source {
			ud := buildUnifiedDiff(refLabel, a.Source, otherLabel, b.Source, maxDiffBytes)
			add("SOURCE_DIFF", a.SubType, model.ActionMismatch, fmt.Sprintf("%d chars", len(a.Source)), ud)
		}
	}

	return details, summarizeDetails(details), nil
}

func buildUnifiedDiff(refLabel, refText, otherLabel, otherText string, maxBytes int) string {
	ud := difflib.UnifiedDiff{
		A:        difflib.SplitLines(refText + "\n"),
		B:        difflib.SplitLines(otherText + "\n"),
		FromFile: refLabel,
		ToFile:   otherLabel,
		Context:  3,
	}
	text, err := difflib.GetUnifiedDiffString(ud)
	if err != nil {
		return fmt.Sprintf("(unified diff error: %v)", err)
	}
	if len(text) > maxBytes {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		for cut > 0 && !utf8.ValidString(text[:cut]) {
			cut--
		}
		return text[:cut] + "\n... (truncated; full canonical source stored in object_definitions)"
	}
	return strings.TrimRight(text, "\n")
}

func capItemName(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	sum := sha256.Sum256([]byte(s))
	suffix := "..." + hex.EncodeToString(sum[:4]) // 11 chars
	return string(runes[:maxRunes-len(suffix)]) + suffix
}

func formatOptInt(p *int) string {
	if p == nil {
		return ""
	}
	return fmt.Sprintf("%d", *p)
}

func summarizeDetails(details []model.DiffDetailRow) string {
	if len(details) == 0 {
		return ""
	}
	limit := len(details)
	if limit > 3 {
		limit = 3
	}
	parts := make([]string, 0, limit+1)
	for i := 0; i < limit; i++ {
		d := details[i]
		parts = append(parts, fmt.Sprintf("%s %s (%s)", d.DetailKind, d.ItemName, d.DiffAction))
	}
	if len(details) > limit {
		parts = append(parts, fmt.Sprintf("+%d more", len(details)-limit))
	}
	return strings.Join(parts, ", ")
}

func unionSortedKeys[V any](a, b map[string]V) []string {
	set := make(map[string]struct{}, len(a)+len(b))
	for k := range a {
		set[k] = struct{}{}
	}
	for k := range b {
		set[k] = struct{}{}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func formatColumn(c normalize.CanonicalTableColumn) string {
	dt := c.DataType
	if c.DataTypeOwner != "" {
		dt = c.DataTypeOwner + "." + dt
	}
	if c.DataPrecision != nil {
		if c.DataScale != nil {
			dt = fmt.Sprintf("%s(%d,%d)", dt, *c.DataPrecision, *c.DataScale)
		} else {
			dt = fmt.Sprintf("%s(%d)", dt, *c.DataPrecision)
		}
	} else if c.CharLength > 0 {
		unit := "BYTE"
		if c.CharUsed == "C" {
			unit = "CHAR"
		}
		dt = fmt.Sprintf("%s(%d %s)", dt, c.CharLength, unit)
	} else if c.DataLength > 0 {
		dt = fmt.Sprintf("%s(%d)", dt, c.DataLength)
	}
	parts := []string{dt}
	if c.Nullable == "N" {
		parts = append(parts, "NOT NULL")
	} else {
		parts = append(parts, "NULL")
	}
	if c.DataDefault != "" {
		parts = append(parts, "DEFAULT "+c.DataDefault)
	}
	if c.VirtualColumn != "" {
		parts = append(parts, "VIRTUAL")
	}
	if c.IdentityColumn != "" {
		parts = append(parts, "IDENTITY")
	}
	if c.DefaultOnNull != "" {
		parts = append(parts, "DEFAULT_ON_NULL")
	}
	if c.Position > 0 {
		parts = append(parts, fmt.Sprintf("POS=%d", c.Position))
	}
	return strings.Join(parts, " ")
}

func formatConstraint(c normalize.CanonicalConstraint) string {
	base := fmt.Sprintf("%s(%s) %s", c.Type, strings.Join(c.Columns, ","), c.Status)
	if c.Type == "R" {
		if c.RTableName == "" && c.RConstraintName != "" {
			base += fmt.Sprintf(" -> %s.%s %s", c.ROwner, c.RConstraintName, c.DeleteRule)
		} else {
			base += fmt.Sprintf(" -> %s.%s(%s) %s", c.ROwner, c.RTableName, strings.Join(c.RColumns, ","), c.DeleteRule)
		}
	}
	if c.SearchCondition != "" {
		base += " CHECK(" + c.SearchCondition + ")"
	}
	return strings.TrimSpace(base)
}

func formatPartitionPolicy(p *normalize.CanonicalPartitionPolicy) string {
	if p == nil {
		return "NONE"
	}
	b, _ := json.Marshal(p)
	return string(b)
}

func formatPartition(p normalize.CanonicalPartition) string {
	if len(p.Subpartitions) == 0 {
		return "HIGH_VALUE=" + p.HighValue
	}
	subs := make([]string, 0, len(p.Subpartitions))
	for _, sp := range p.Subpartitions {
		subs = append(subs, sp.LogicalKey+"="+sp.HighValue)
	}
	return fmt.Sprintf("HIGH_VALUE=%s SUBPARTITIONS=[%s]", p.HighValue, strings.Join(subs, ";"))
}

func formatPartitionList(ps []normalize.CanonicalPartition) string {
	if len(ps) == 1 {
		return formatPartition(ps[0])
	}
	parts := make([]string, len(ps))
	for i, p := range ps {
		parts[i] = formatPartition(p)
	}
	return fmt.Sprintf("COUNT=%d [%s]", len(ps), strings.Join(parts, "; "))
}

func formatIndexCols(cols []normalize.CanonicalIndexColumn) string {
	parts := make([]string, 0, len(cols))
	for _, c := range cols {
		parts = append(parts, c.ColumnExpr+" "+c.Descend)
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

func formatPriv(p normalize.CanonicalPrivItem) string {
	s := p.Privilege + " GRANTABLE=" + p.Grantable
	if p.Hierarchy != "" {
		s += " HIERARCHY=" + p.Hierarchy
	}
	if p.Common != "" {
		s += " COMMON=" + p.Common
	}
	return s
}
