package patch

import (
	"sort"
	"strings"

	"github.com/RainYuGG/schema-comparison/internal/model"
	"github.com/RainYuGG/schema-comparison/internal/store"
)

// PatternFilter filters clustered diff patterns.
type PatternFilter struct {
	Owner    string
	DB       string
	Severity Severity
	Query    string
}

// PatternGroup collapses identical discrepancies repeating across hundreds or thousands of objects.
type PatternGroup struct {
	Severity        Severity         `json:"severity"`
	ObjectType      model.ObjectType `json:"object_type"`
	LogicalOwner    string           `json:"logical_owner"`
	DetailKind      string           `json:"detail_kind"`
	ItemName        string           `json:"item_name"`
	DiffAction      model.DiffAction `json:"diff_action"`
	RefLabel        string           `json:"ref_label"`
	RefValue        string           `json:"ref_value"`
	OtherLabel      string           `json:"other_label"`
	OtherValue      string           `json:"other_value"`
	AffectedDBCount int              `json:"affected_db_count"`
	AffectedDBs     []string         `json:"affected_dbs"`
	ObjectCount     int              `json:"object_count"`
	SampleObjects   []string         `json:"sample_objects"` // up to 25 object names for UI display
}

type patternKey struct {
	objType     model.ObjectType
	owner       string
	detailKind  string
	itemName    string
	action      model.DiffAction
	refValue    string
	otherValue  string
	affectedDBs string
}

// BuildPatterns clusters repetitive diff_details rows into systemic PatternGroups sorted by
// (Severity P0->P3, ObjectCount DESC) so operators can resolve thousands of diffs in bulk.
func BuildPatterns(data *store.ComparisonTreeData, filter PatternFilter) []PatternGroup {
	statusByKey := make(map[model.ObjectKey]model.DiffStatus, len(data.Objects))
	for _, o := range data.Objects {
		statusByKey[o.Key] = o.Status
	}

	upperOwner := strings.ToUpper(strings.TrimSpace(filter.Owner))
	upperDB := strings.ToUpper(strings.TrimSpace(filter.DB))
	upperQ := strings.ToUpper(strings.TrimSpace(filter.Query))

	type acc struct {
		group   PatternGroup
		objSet  map[string]struct{}
		objects []string
	}
	groups := make(map[patternKey]*acc)

	for _, d := range data.Details {
		if upperOwner != "" && strings.ToUpper(d.Key.LogicalOwner) != upperOwner {
			continue
		}
		var dbs []string
		if d.AffectedDBs != "" {
			dbs = strings.Split(d.AffectedDBs, ",")
		}
		if upperDB != "" {
			found := false
			for _, db := range dbs {
				if strings.EqualFold(db, upperDB) {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}

		sev := ClassifyDetailRow(d, statusByKey[d.Key])
		if filter.Severity != "" && sev != filter.Severity {
			continue
		}

		// For OBJECT-level diffs, normalize item_name to "*" when clustering so 1,000 missing objects
		// on the exact same DB(s) still cluster if desired; for COLUMN/PRIV/PARTITION/INDEX keep exact item_name!
		clusterItem := d.ItemName
		if d.DetailKind == "OBJECT" {
			clusterItem = string(d.Key.Type)
		}
		// Keep source diffs per-object (don't collapse unrelated PL/SQL bodies unless exact same diff).
		otherVal := d.OtherValue
		if d.DetailKind == "SOURCE_DIFF" {
			clusterItem = d.Key.Name + ":" + d.ItemName
		}

		if upperQ != "" {
			hay := strings.ToUpper(string(d.Key.Type) + " " + d.Key.LogicalOwner + "." + d.Key.Name + " " + d.DetailKind + " " + d.ItemName + " " + d.RefValue + " " + d.OtherValue)
			if !strings.Contains(hay, upperQ) {
				continue
			}
		}

		pk := patternKey{
			objType:     d.Key.Type,
			owner:       d.Key.LogicalOwner,
			detailKind:  d.DetailKind,
			itemName:    clusterItem,
			action:      d.DiffAction,
			refValue:    d.RefValue,
			otherValue:  otherVal,
			affectedDBs: d.AffectedDBs,
		}
		entry := groups[pk]
		if entry == nil {
			entry = &acc{
				group: PatternGroup{
					Severity:        sev,
					ObjectType:      d.Key.Type,
					LogicalOwner:    d.Key.LogicalOwner,
					DetailKind:      d.DetailKind,
					ItemName:        clusterItem,
					DiffAction:      d.DiffAction,
					RefLabel:        d.RefLabel,
					RefValue:        d.RefValue,
					OtherLabel:      d.OtherLabel,
					OtherValue:      otherVal,
					AffectedDBCount: d.AffectedDBCount,
					AffectedDBs:     dbs,
				},
				objSet: make(map[string]struct{}),
			}
			groups[pk] = entry
		}
		if _, dup := entry.objSet[d.Key.Name]; !dup {
			entry.objSet[d.Key.Name] = struct{}{}
			entry.objects = append(entry.objects, d.Key.Name)
		}
	}

	out := make([]PatternGroup, 0, len(groups))
	for _, entry := range groups {
		sort.Strings(entry.objects)
		entry.group.ObjectCount = len(entry.objects)
		limit := len(entry.objects)
		if limit > 25 {
			limit = 25
		}
		entry.group.SampleObjects = entry.objects[:limit]
		out = append(out, entry.group)
	}

	sort.Slice(out, func(i, j int) bool {
		ri, rj := SeverityRank(out[i].Severity), SeverityRank(out[j].Severity)
		if ri != rj {
			return ri < rj
		}
		if out[i].ObjectCount != out[j].ObjectCount {
			return out[i].ObjectCount > out[j].ObjectCount
		}
		if out[i].ObjectType != out[j].ObjectType {
			return out[i].ObjectType < out[j].ObjectType
		}
		return out[i].ItemName < out[j].ItemName
	})
	return out
}
