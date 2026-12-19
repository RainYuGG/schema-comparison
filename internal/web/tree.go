package web

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/RainYuGG/schema-comparison/internal/model"
	"github.com/RainYuGG/schema-comparison/internal/normalize"
	"github.com/RainYuGG/schema-comparison/internal/patch"
	"github.com/RainYuGG/schema-comparison/internal/store"
)

// TreeResponse is the JSON payload returned by GET /api/tree (server-side filtered & paginated).
type TreeResponse struct {
	Meta           store.ComparisonMeta `json:"meta"`
	Owners         []string             `json:"owners"`
	DBs            []string             `json:"dbs"`
	TotalTables    int                  `json:"total_tables"`
	FilteredTables int                  `json:"filtered_tables"`
	Page           int                  `json:"page"`
	PageSize       int                  `json:"page_size"`
	TotalPages     int                  `json:"total_pages"`
	Tables         []TableNode          `json:"tables"`
	Standalone     []StandaloneNode     `json:"standalone"`
}

// TreeFilter specifies server-side filtering and pagination for 10,000+ table fleets.
type TreeFilter struct {
	OnlyDiff bool
	Owner    string
	DB       string
	Query    string
	Severity patch.Severity
	Page     int
	PageSize int
}

// DetailItem represents one actionable discrepancy leaf inside a tree branch.
type DetailItem struct {
	DetailKind      string           `json:"detail_kind"`
	ItemName        string           `json:"item_name"`
	DiffAction      model.DiffAction `json:"diff_action"`
	RefLabel        string           `json:"ref_label"`
	RefValue        string           `json:"ref_value"`
	OtherLabel      string           `json:"other_label"`
	OtherValue      string           `json:"other_value"`
	AffectedDBCount int              `json:"affected_db_count"`
	AffectedDBs     []string         `json:"affected_dbs"`
}

// ChildObjectNode represents one child Oracle object (Index, Partition, Trigger, Synonym, TabPriv)
// or one table-internal item (Column, Constraint) attached to a TableNode branch.
type ChildObjectNode struct {
	ObjectType    model.ObjectType `json:"object_type,omitempty"`
	Name          string           `json:"name"`
	Status        model.DiffStatus `json:"status"`
	MatrixSummary string           `json:"matrix_summary,omitempty"`
	DiffBrief     string           `json:"diff_brief,omitempty"`
	AffectedDBs   []string         `json:"affected_dbs,omitempty"`
	Details       []DetailItem     `json:"details,omitempty"`
}

// BranchNode groups matched (collapsible) and divergent (expanded) children under one category.
type BranchNode struct {
	MatchedCount   int               `json:"matched_count"`
	DivergentCount int               `json:"divergent_count"`
	MatchedNames   []string          `json:"matched_names,omitempty"`
	DivergentItems []ChildObjectNode `json:"divergent_items,omitempty"`
}

// TableNode is a top-level Table-centric collapsible tree node.
type TableNode struct {
	LogicalOwner     string            `json:"logical_owner"`
	TableName        string            `json:"table_name"`
	Status           model.DiffStatus  `json:"status"`
	Severity         patch.Severity    `json:"severity,omitempty"`
	MatrixSummary    string            `json:"matrix_summary,omitempty"`
	TotalDivergent   int               `json:"total_divergent"`
	AffectedDBs      []string          `json:"affected_dbs,omitempty"`
	PerDBOwners      map[string]string `json:"per_db_owners,omitempty"` // db_name -> actual_owner (e.g. F12 -> F12SAR)
	TableAttrs       []DetailItem      `json:"table_attrs,omitempty"`
	Columns          BranchNode        `json:"columns"`
	Constraints      BranchNode        `json:"constraints"`
	Partitions       BranchNode        `json:"partitions"`
	Indexes          BranchNode        `json:"indexes"`
	Triggers         BranchNode        `json:"triggers"`
	SynonymsAndPrivs BranchNode        `json:"synonyms_and_privs"`
}

// StandaloneNode represents non-table objects (VIEW, SEQUENCE, PLSQL, or unattached SYNONYM/TAB_PRIV/TRIGGER).
type StandaloneNode struct {
	Key           model.ObjectKey   `json:"key"`
	Status        model.DiffStatus  `json:"status"`
	MatrixSummary string            `json:"matrix_summary"`
	DiffBrief     string            `json:"diff_brief,omitempty"`
	AffectedDBs   []string          `json:"affected_dbs,omitempty"`
	PerDBOwners   map[string]string `json:"per_db_owners,omitempty"`
	Details       []DetailItem      `json:"details,omitempty"`
}

type tableID struct {
	owner string
	name  string
}

// BuildTree aggregates flat MariaDB comparison rows into a Table-centric collapsible tree.
func BuildTree(data *store.ComparisonTreeData) TreeResponse {
	resp := TreeResponse{Meta: data.Meta}

	// Index variants and details by ObjectKey.
	variantsByKey := make(map[model.ObjectKey][]model.DiffObjectVariantRow)
	dbSet := make(map[string]struct{})
	ownerSet := make(map[string]struct{})
	for _, v := range data.Variants {
		variantsByKey[v.Key] = append(variantsByKey[v.Key], v)
		dbSet[v.DBName] = struct{}{}
	}
	detailsByKey := make(map[model.ObjectKey][]DetailItem)
	for _, d := range data.Details {
		var dbs []string
		if d.AffectedDBs != "" {
			dbs = strings.Split(d.AffectedDBs, ",")
		}
		detailsByKey[d.Key] = append(detailsByKey[d.Key], DetailItem{
			DetailKind:      d.DetailKind,
			ItemName:        d.ItemName,
			DiffAction:      d.DiffAction,
			RefLabel:        d.RefLabel,
			RefValue:        d.RefValue,
			OtherLabel:      d.OtherLabel,
			OtherValue:      d.OtherValue,
			AffectedDBCount: d.AffectedDBCount,
			AffectedDBs:     dbs,
		})
	}

	// Helper to fetch a sample canonical JSON for an ObjectKey (preferring V1 / first non-empty fingerprint).
	sampleJSON := func(key model.ObjectKey) []byte {
		vars := variantsByKey[key]
		for _, v := range vars {
			if v.VariantLabel == "V1" && v.Fingerprint != "" {
				if b := data.Definitions[v.Fingerprint]; len(b) > 0 {
					return b
				}
			}
		}
		for _, v := range vars {
			if v.Fingerprint != "" {
				if b := data.Definitions[v.Fingerprint]; len(b) > 0 {
					return b
				}
			}
		}
		return nil
	}

	divergentDBsFor := func(key model.ObjectKey) []string {
		var out []string
		for _, v := range variantsByKey[key] {
			if v.IsDivergent {
				out = append(out, v.DBName)
			}
		}
		sort.Strings(out)
		return out
	}

	perDBOwnersFor := func(key model.ObjectKey) map[string]string {
		vars := variantsByKey[key]
		if len(vars) == 0 {
			return nil
		}
		m := make(map[string]string, len(vars))
		for _, v := range vars {
			if v.ActualOwner != "" {
				m[v.DBName] = v.ActualOwner
			}
		}
		return m
	}

	tablesMap := make(map[tableID]*TableNode)
	tableAffected := make(map[tableID]map[string]struct{})
	ensureTable := func(owner, name string) *TableNode {
		id := tableID{owner: owner, name: name}
		tn := tablesMap[id]
		if tn == nil {
			tn = &TableNode{
				LogicalOwner: owner,
				TableName:    name,
				Status:       model.StatusMatch,
				PerDBOwners:  make(map[string]string),
			}
			tablesMap[id] = tn
			tableAffected[id] = make(map[string]struct{})
			ownerSet[owner] = struct{}{}
		}
		return tn
	}
	addAffected := func(id tableID, dbs []string) {
		for _, d := range dbs {
			tableAffected[id][d] = struct{}{}
		}
	}

	// Pass 1: Register all TABLE objects first so child objects know which tables exist.
	for _, o := range data.Objects {
		if o.Key.Type != model.ObjTable {
			continue
		}
		id := tableID{owner: o.Key.LogicalOwner, name: o.Key.Name}
		tn := ensureTable(id.owner, id.name)
		tn.Status = o.Status
		tn.MatrixSummary = o.MatrixSummary
		for db, actual := range perDBOwnersFor(o.Key) {
			tn.PerDBOwners[db] = actual
		}
		divDBs := divergentDBsFor(o.Key)
		addAffected(id, divDBs)

		// Split TABLE details into TableAttrs, Columns, Constraints, PartitionPolicy.
		colDetails := make(map[string][]DetailItem)
		consDetails := make(map[string][]DetailItem)
		for _, d := range detailsByKey[o.Key] {
			switch d.DetailKind {
			case "COLUMN":
				colDetails[d.ItemName] = append(colDetails[d.ItemName], d)
			case "CONSTRAINT":
				consDetails[d.ItemName] = append(consDetails[d.ItemName], d)
			case "PARTITION_POLICY":
				tn.Partitions.DivergentCount++
				tn.Partitions.DivergentItems = append(tn.Partitions.DivergentItems, ChildObjectNode{
					Name:        "PARTITION_POLICY",
					Status:      model.StatusDiff,
					AffectedDBs: d.AffectedDBs,
					Details:     []DetailItem{d},
				})
			default:
				tn.TableAttrs = append(tn.TableAttrs, d)
			}
		}

		// Decode sample CanonicalTable to count matched vs divergent columns and constraints.
		if raw := sampleJSON(o.Key); len(raw) > 0 {
			var ct normalize.CanonicalTable
			if json.Unmarshal(raw, &ct) == nil {
				seenCol := make(map[string]bool)
				for _, c := range ct.Columns {
					seenCol[c.Name] = true
					if dets, bad := colDetails[c.Name]; bad {
						tn.Columns.DivergentCount++
						tn.Columns.DivergentItems = append(tn.Columns.DivergentItems, ChildObjectNode{
							Name: c.Name, Status: model.StatusDiff, AffectedDBs: unionAffected(dets), Details: dets,
						})
					} else {
						tn.Columns.MatchedCount++
						tn.Columns.MatchedNames = append(tn.Columns.MatchedNames, c.Name)
					}
				}
				// Extra columns only present on non-ref DBs
				for name, dets := range colDetails {
					if !seenCol[name] {
						tn.Columns.DivergentCount++
						tn.Columns.DivergentItems = append(tn.Columns.DivergentItems, ChildObjectNode{
							Name: name, Status: model.StatusExtra, AffectedDBs: unionAffected(dets), Details: dets,
						})
					}
				}

				seenCons := make(map[string]bool)
				for _, c := range ct.Constraints {
					seenCons[c.LogicalKey] = true
					if dets, bad := consDetails[c.LogicalKey]; bad {
						tn.Constraints.DivergentCount++
						tn.Constraints.DivergentItems = append(tn.Constraints.DivergentItems, ChildObjectNode{
							Name: c.LogicalKey, Status: model.StatusDiff, AffectedDBs: unionAffected(dets), Details: dets,
						})
					} else {
						tn.Constraints.MatchedCount++
						tn.Constraints.MatchedNames = append(tn.Constraints.MatchedNames, c.LogicalKey)
					}
				}
				for name, dets := range consDetails {
					if !seenCons[name] {
						tn.Constraints.DivergentCount++
						tn.Constraints.DivergentItems = append(tn.Constraints.DivergentItems, ChildObjectNode{
							Name: name, Status: model.StatusExtra, AffectedDBs: unionAffected(dets), Details: dets,
						})
					}
				}
			}
		}
		sortChildNodes(tn.Columns.DivergentItems)
		sortChildNodes(tn.Constraints.DivergentItems)
	}

	// Pass 2: Attach TABLE_PARTITION, INDEX, TRIGGER, SYNONYM, TAB_PRIV to parent tables; others to Standalone.
	for _, o := range data.Objects {
		if o.Key.Type == model.ObjTable {
			continue
		}
		ownerSet[o.Key.LogicalOwner] = struct{}{}
		divDBs := divergentDBsFor(o.Key)
		dets := detailsByKey[o.Key]

		attachChild := func(branch *BranchNode, id tableID, displayName string) {
			addAffected(id, divDBs)
			if o.Status == model.StatusMatch {
				branch.MatchedCount++
				branch.MatchedNames = append(branch.MatchedNames, displayName)
			} else {
				branch.DivergentCount++
				branch.DivergentItems = append(branch.DivergentItems, ChildObjectNode{
					ObjectType:    o.Key.Type,
					Name:          displayName,
					Status:        o.Status,
					MatrixSummary: o.MatrixSummary,
					DiffBrief:     o.DiffBrief,
					AffectedDBs:   divDBs,
					Details:       dets,
				})
			}
		}

		attached := false
		switch o.Key.Type {
		case model.ObjTablePartition:
			id := tableID{owner: o.Key.LogicalOwner, name: o.Key.Name}
			tn := ensureTable(id.owner, id.name)
			for db, actual := range perDBOwnersFor(o.Key) {
				if _, ok := tn.PerDBOwners[db]; !ok {
					tn.PerDBOwners[db] = actual
				}
			}
			attachChild(&tn.Partitions, id, o.Key.Name+" (Partitions)")
			attached = true

		case model.ObjIndex:
			if raw := sampleJSON(o.Key); len(raw) > 0 {
				var cix normalize.CanonicalIndex
				if json.Unmarshal(raw, &cix) == nil && cix.TableOwner != "" && cix.TableName != "" {
					id := tableID{owner: cix.TableOwner, name: cix.TableName}
					tn := ensureTable(id.owner, id.name)
					attachChild(&tn.Indexes, id, o.Key.Name)
					attached = true
				}
			}

		case model.ObjTrigger:
			if raw := sampleJSON(o.Key); len(raw) > 0 {
				var ctr normalize.CanonicalTrigger
				if json.Unmarshal(raw, &ctr) == nil && ctr.TableOwner != "" && ctr.TableName != "" {
					id := tableID{owner: ctr.TableOwner, name: ctr.TableName}
					if _, exists := tablesMap[id]; exists || ctr.BaseObjectType == "TABLE" {
						tn := ensureTable(id.owner, id.name)
						attachChild(&tn.Triggers, id, o.Key.Name)
						attached = true
					}
				}
			}

		case model.ObjSynonym:
			if raw := sampleJSON(o.Key); len(raw) > 0 {
				var cs normalize.CanonicalSynonym
				if json.Unmarshal(raw, &cs) == nil && cs.TableOwner != "" && cs.TableName != "" {
					id := tableID{owner: cs.TableOwner, name: cs.TableName}
					if _, exists := tablesMap[id]; exists {
						tn := tablesMap[id]
						attachChild(&tn.SynonymsAndPrivs, id, "SYNONYM "+o.Key.LogicalOwner+"."+o.Key.Name)
						attached = true
					}
				}
			}

		case model.ObjTabPriv:
			if raw := sampleJSON(o.Key); len(raw) > 0 {
				var cp normalize.CanonicalTabPriv
				if json.Unmarshal(raw, &cp) == nil && cp.TableName != "" {
					id := tableID{owner: o.Key.LogicalOwner, name: cp.TableName}
					if _, exists := tablesMap[id]; exists || cp.ObjectType == "TABLE" {
						tn := ensureTable(id.owner, id.name)
						attachChild(&tn.SynonymsAndPrivs, id, "PRIV -> "+cp.Grantee)
						attached = true
					}
				}
			}
		}

		if !attached {
			resp.Standalone = append(resp.Standalone, StandaloneNode{
				Key:           o.Key,
				Status:        o.Status,
				MatrixSummary: o.MatrixSummary,
				DiffBrief:     o.DiffBrief,
				AffectedDBs:   divDBs,
				PerDBOwners:   perDBOwnersFor(o.Key),
				Details:       dets,
			})
		}
	}

	// Finalize Tables slice sorted by (divergent desc, owner, table_name).
	for id, tn := range tablesMap {
		tn.TotalDivergent = len(tn.TableAttrs) +
			tn.Columns.DivergentCount +
			tn.Constraints.DivergentCount +
			tn.Partitions.DivergentCount +
			tn.Indexes.DivergentCount +
			tn.Triggers.DivergentCount +
			tn.SynonymsAndPrivs.DivergentCount
		if tn.Status != model.StatusMatch && tn.TotalDivergent == 0 {
			tn.TotalDivergent = 1
		}
		tn.Severity = computeTableSeverity(tn)
		for d := range tableAffected[id] {
			tn.AffectedDBs = append(tn.AffectedDBs, d)
		}
		sort.Strings(tn.AffectedDBs)
		resp.Tables = append(resp.Tables, *tn)
	}
	resp.TotalTables = len(resp.Tables)
	resp.FilteredTables = len(resp.Tables)
	resp.Page = 1
	resp.PageSize = len(resp.Tables)
	resp.TotalPages = 1
	sort.Slice(resp.Tables, func(i, j int) bool {
		a, b := resp.Tables[i], resp.Tables[j]
		if (a.TotalDivergent > 0) != (b.TotalDivergent > 0) {
			return a.TotalDivergent > 0
		}
		if a.TotalDivergent > 0 && patch.SeverityRank(a.Severity) != patch.SeverityRank(b.Severity) {
			return patch.SeverityRank(a.Severity) < patch.SeverityRank(b.Severity)
		}
		if a.LogicalOwner != b.LogicalOwner {
			return a.LogicalOwner < b.LogicalOwner
		}
		return a.TableName < b.TableName
	})

	sort.Slice(resp.Standalone, func(i, j int) bool {
		a, b := resp.Standalone[i], resp.Standalone[j]
		if (a.Status != model.StatusMatch) != (b.Status != model.StatusMatch) {
			return a.Status != model.StatusMatch
		}
		if a.Key.Type != b.Key.Type {
			return a.Key.Type < b.Key.Type
		}
		if a.Key.LogicalOwner != b.Key.LogicalOwner {
			return a.Key.LogicalOwner < b.Key.LogicalOwner
		}
		return a.Key.Name < b.Key.Name
	})

	for o := range ownerSet {
		resp.Owners = append(resp.Owners, o)
	}
	sort.Strings(resp.Owners)
	for d := range dbSet {
		resp.DBs = append(resp.DBs, d)
	}
	sort.Strings(resp.DBs)
	return resp
}

func unionAffected(dets []DetailItem) []string {
	set := make(map[string]struct{})
	for _, d := range dets {
		for _, db := range d.AffectedDBs {
			set[db] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for db := range set {
		out = append(out, db)
	}
	sort.Strings(out)
	return out
}

func sortChildNodes(items []ChildObjectNode) {
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
}

func computeTableSeverity(tn *TableNode) patch.Severity {
	if tn.TotalDivergent == 0 {
		return ""
	}
	best := patch.SevP3
	consider := func(s patch.Severity) {
		if patch.SeverityRank(s) < patch.SeverityRank(best) {
			best = s
		}
	}
	if tn.Status == model.StatusMissing || tn.Columns.DivergentCount > 0 || tn.Constraints.DivergentCount > 0 {
		consider(patch.SevP0)
	}
	if tn.Indexes.DivergentCount > 0 || tn.Partitions.DivergentCount > 0 {
		consider(patch.SevP1)
	}
	if tn.Triggers.DivergentCount > 0 || tn.SynonymsAndPrivs.DivergentCount > 0 {
		consider(patch.SevP2)
	}
	return best
}

// ApplyFilterAndPagination filters tables/standalone server-side and slices Tables by page/page_size
// so 10,000+ table fleets stay fast in the browser.
func ApplyFilterAndPagination(resp TreeResponse, f TreeFilter) TreeResponse {
	if f.Page < 1 {
		f.Page = 1
	}
	if f.PageSize < 1 {
		f.PageSize = 50
	}
	if f.PageSize > 200 {
		f.PageSize = 200
	}
	upperOwner := strings.ToUpper(strings.TrimSpace(f.Owner))
	upperDB := strings.ToUpper(strings.TrimSpace(f.DB))
	upperQ := strings.ToUpper(strings.TrimSpace(f.Query))

	filteredTables := make([]TableNode, 0, len(resp.Tables))
	for _, t := range resp.Tables {
		if f.OnlyDiff && t.TotalDivergent == 0 {
			continue
		}
		if upperOwner != "" && strings.ToUpper(t.LogicalOwner) != upperOwner {
			continue
		}
		if f.Severity != "" && t.Severity != f.Severity {
			continue
		}
		if upperDB != "" && !containsFold(t.AffectedDBs, upperDB) && f.OnlyDiff {
			continue
		}
		if upperQ != "" && !strings.Contains(strings.ToUpper(t.LogicalOwner+"."+t.TableName), upperQ) {
			continue
		}
		filteredTables = append(filteredTables, t)
	}

	filteredStandalone := make([]StandaloneNode, 0, len(resp.Standalone))
	for _, s := range resp.Standalone {
		if f.OnlyDiff && s.Status == model.StatusMatch {
			continue
		}
		if upperOwner != "" && strings.ToUpper(s.Key.LogicalOwner) != upperOwner {
			continue
		}
		if upperDB != "" && !containsFold(s.AffectedDBs, upperDB) && f.OnlyDiff {
			continue
		}
		if upperQ != "" && !strings.Contains(strings.ToUpper(string(s.Key.Type)+" "+s.Key.LogicalOwner+"."+s.Key.Name), upperQ) {
			continue
		}
		filteredStandalone = append(filteredStandalone, s)
	}

	totalFiltered := len(filteredTables)
	totalPages := (totalFiltered + f.PageSize - 1) / f.PageSize
	if totalPages < 1 {
		totalPages = 1
	}
	if f.Page > totalPages {
		f.Page = totalPages
	}
	start := (f.Page - 1) * f.PageSize
	end := start + f.PageSize
	if start > totalFiltered {
		start = totalFiltered
	}
	if end > totalFiltered {
		end = totalFiltered
	}

	resp.FilteredTables = totalFiltered
	resp.Page = f.Page
	resp.PageSize = f.PageSize
	resp.TotalPages = totalPages
	resp.Tables = filteredTables[start:end]
	if len(filteredStandalone) > 100 {
		resp.Standalone = filteredStandalone[:100]
	} else {
		resp.Standalone = filteredStandalone
	}
	return resp
}

func containsFold(slice []string, target string) bool {
	for _, s := range slice {
		if strings.EqualFold(s, target) {
			return true
		}
	}
	return false
}
