package diff

import (
	"fmt"
	"sort"
	"strings"

	"github.com/RainYuGG/schema-comparison/internal/model"
)

// Options configures N-way comparison behavior.
type Options struct {
	BaselineMode        model.BaselineMode
	BaselineDB          string
	MatrixInlineLimit   int
	MaxUnifiedDiffBytes int
	DBLogicalToActual   map[string]map[string]string
}

type variantGroup struct {
	fingerprint string
	sampleJSON  []byte
	dbs         []string
	label       string
}

// Compare runs an N-way comparison across healthyDBs for all provided NormalizedObjects.
func Compare(healthyDBs []string, objects []model.NormalizedObject, opts Options) (*model.ComparisonResult, error) {
	if opts.BaselineMode == "" {
		opts.BaselineMode = model.BaselineMajority
	}
	if opts.MatrixInlineLimit <= 0 {
		opts.MatrixInlineLimit = 6
	}
	if opts.MaxUnifiedDiffBytes <= 0 {
		opts.MaxUnifiedDiffBytes = 16384
	}

	// Deduplicate and sort healthyDBs.
	dbSet := make(map[string]struct{}, len(healthyDBs))
	dbs := make([]string, 0, len(healthyDBs))
	for _, d := range healthyDBs {
		if _, ok := dbSet[d]; !ok {
			dbSet[d] = struct{}{}
			dbs = append(dbs, d)
		}
	}
	sort.Strings(dbs)
	if len(dbs) < 2 {
		return nil, fmt.Errorf("compare requires at least 2 healthy DBs, got %d", len(dbs))
	}
	if opts.BaselineMode == model.BaselineFixedDB {
		if _, ok := dbSet[opts.BaselineDB]; !ok {
			return nil, fmt.Errorf("baseline_db %q is not among healthy DBs", opts.BaselineDB)
		}
	}

	// Index objects by ObjectKey -> dbName -> NormalizedObject.
	byKey := make(map[model.ObjectKey]map[string]model.NormalizedObject)
	ignoredKeys := make(map[model.ObjectKey]bool)
	for _, o := range objects {
		if _, ok := dbSet[o.DBName]; !ok {
			continue
		}
		if o.Ignored {
			ignoredKeys[o.Key] = true
			continue
		}
		if byKey[o.Key] == nil {
			byKey[o.Key] = make(map[string]model.NormalizedObject)
		}
		byKey[o.Key][o.DBName] = o
	}

	// Remove any key marked ignored on any DB from active diffing.
	for k := range ignoredKeys {
		delete(byKey, k)
	}

	// Prepare summary accumulators for ALL + every healthy DB across all 9 ObjectTypes.
	type sumKey struct {
		typ model.ObjectType
		db  string
	}
	summaries := make(map[sumKey]*model.DiffSummaryRow)
	getSum := func(typ model.ObjectType, db string) *model.DiffSummaryRow {
		k := sumKey{typ: typ, db: db}
		row := summaries[k]
		if row == nil {
			row = &model.DiffSummaryRow{ObjectType: typ, DBName: db}
			summaries[k] = row
		}
		return row
	}
	for _, typ := range model.AllObjectTypes {
		getSum(typ, "ALL")
		for _, db := range dbs {
			getSum(typ, db)
		}
	}
	for k := range ignoredKeys {
		getSum(k.Type, "ALL").IgnoredObjects++
		for _, db := range dbs {
			getSum(k.Type, db).IgnoredObjects++
		}
	}

	keys := make([]model.ObjectKey, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Type != keys[j].Type {
			return keys[i].Type < keys[j].Type
		}
		if keys[i].LogicalOwner != keys[j].LogicalOwner {
			return keys[i].LogicalOwner < keys[j].LogicalOwner
		}
		return keys[i].Name < keys[j].Name
	})

	res := &model.ComparisonResult{
		BaselineMode: opts.BaselineMode,
		BaselineDB:   opts.BaselineDB,
	}

	resolveActualOwner := func(db string, key model.ObjectKey, present map[string]model.NormalizedObject) string {
		if obj, ok := present[db]; ok && obj.ActualOwner != "" {
			return obj.ActualOwner
		}
		if key.LogicalOwner == "PUBLIC" {
			return "PUBLIC"
		}
		if opts.DBLogicalToActual != nil {
			if m := opts.DBLogicalToActual[db]; m != nil {
				if actual, ok := m[key.LogicalOwner]; ok && actual != "" {
					return actual
				}
			}
		}
		return key.LogicalOwner
	}

	for _, key := range keys {
		presentMap := byKey[key]

		// Group present DBs by fingerprint.
		fpGroups := make(map[string]*variantGroup)
		var absentDBs []string
		for _, db := range dbs {
			obj, ok := presentMap[db]
			if !ok {
				absentDBs = append(absentDBs, db)
				continue
			}
			g := fpGroups[obj.Fingerprint]
			if g == nil {
				g = &variantGroup{fingerprint: obj.Fingerprint, sampleJSON: obj.CanonicalJSON}
				fpGroups[obj.Fingerprint] = g
			}
			g.dbs = append(g.dbs, db)
		}

		groups := make([]*variantGroup, 0, len(fpGroups))
		for _, g := range fpGroups {
			sort.Strings(g.dbs)
			groups = append(groups, g)
		}
		sort.Slice(groups, func(i, j int) bool {
			if len(groups[i].dbs) != len(groups[j].dbs) {
				return len(groups[i].dbs) > len(groups[j].dbs)
			}
			return groups[i].dbs[0] < groups[j].dbs[0]
		})

		absentCount := len(absentDBs)
		presentCount := len(dbs) - absentCount
		variantCount := len(groups)

		refIsAbsent := false
		if opts.BaselineMode == model.BaselineFixedDB {
			baseObj, baseHas := presentMap[opts.BaselineDB]
			if !baseHas {
				refIsAbsent = true
			} else {
				// Move baseline's group to index 0 so it becomes V1.
				for i, g := range groups {
					if g.fingerprint == baseObj.Fingerprint {
						if i != 0 {
							groups[0], groups[i] = groups[i], groups[0]
						}
						break
					}
				}
			}
		} else {
			// MAJORITY mode: absence participates in majority vote.
			// Strictly greater than max present variant -> ABSENT is the reference (EXTRA objects).
			if absentCount > len(groups[0].dbs) {
				refIsAbsent = true
			}
		}

		var status model.DiffStatus
		refLabel := "V1"
		if refIsAbsent {
			refLabel = "ABSENT"
			status = model.StatusExtra
			if variantCount == 1 {
				groups[0].label = "EXTRA"
			} else {
				for i, g := range groups {
					g.label = fmt.Sprintf("EXTRA_V%d", i+1)
				}
			}
		} else {
			for i, g := range groups {
				g.label = fmt.Sprintf("V%d", i+1)
			}
			switch {
			case variantCount == 1 && absentCount == 0:
				status = model.StatusMatch
			case variantCount == 1 && absentCount > 0:
				status = model.StatusMissing
			case variantCount > 1 && absentCount == 0:
				status = model.StatusDiff
			default:
				status = model.StatusMissingAndDiff
			}
		}

		// Build matrix_summary (folding groups with > MatrixInlineLimit DBs).
		var matrixParts []string
		if refIsAbsent {
			matrixParts = append(matrixParts, formatGroupSummary("ABSENT", absentDBs, opts.MatrixInlineLimit))
			for _, g := range groups {
				matrixParts = append(matrixParts, formatGroupSummary(g.label, g.dbs, opts.MatrixInlineLimit))
			}
		} else {
			for _, g := range groups {
				matrixParts = append(matrixParts, formatGroupSummary(g.label, g.dbs, opts.MatrixInlineLimit))
			}
			if absentCount > 0 {
				matrixParts = append(matrixParts, formatGroupSummary("MISSING", absentDBs, opts.MatrixInlineLimit))
			}
		}
		matrixSummary := strings.Join(matrixParts, " | ")

		// Build granular diff_details & diff_brief for non-MATCH objects.
		var briefParts []string
		if status != model.StatusMatch {
			if refIsAbsent {
				allExtra := make([]string, 0, presentCount)
				for _, g := range groups {
					allExtra = append(allExtra, g.dbs...)
				}
				sort.Strings(allExtra)
				res.Details = append(res.Details, model.DiffDetailRow{
					Key:             key,
					DetailKind:      "OBJECT",
					ItemName:        key.Name,
					DiffAction:      model.ActionExtra,
					RefLabel:        "ABSENT",
					RefValue:        "ABSENT",
					OtherLabel:      "EXTRA",
					OtherValue:      fmt.Sprintf("exists on %d DB(s)", len(allExtra)),
					AffectedDBCount: len(allExtra),
					AffectedDBs:     strings.Join(allExtra, ","),
				})
				briefParts = append(briefParts, fmt.Sprintf("extra on %d DB(s)", len(allExtra)))
			} else {
				refGroup := groups[0]
				for _, g := range groups[1:] {
					dets, brief, err := BuildDetails(key.Type, refGroup.label, refGroup.sampleJSON, g.label, g.sampleJSON, g.dbs, opts.MaxUnifiedDiffBytes)
					if err != nil {
						return nil, fmt.Errorf("build details for %s %s.%s: %w", key.Type, key.LogicalOwner, key.Name, err)
					}
					for i := range dets {
						dets[i].Key = key
					}
					res.Details = append(res.Details, dets...)
					if brief != "" {
						briefParts = append(briefParts, fmt.Sprintf("%s: %s", g.label, brief))
					}
				}
				if absentCount > 0 {
					res.Details = append(res.Details, model.DiffDetailRow{
						Key:             key,
						DetailKind:      "OBJECT",
						ItemName:        key.Name,
						DiffAction:      model.ActionMissing,
						RefLabel:        refGroup.label,
						RefValue:        "PRESENT",
						OtherLabel:      "MISSING",
						OtherValue:      "ABSENT",
						AffectedDBCount: absentCount,
						AffectedDBs:     strings.Join(absentDBs, ","),
					})
					briefParts = append(briefParts, fmt.Sprintf("missing on %d DB(s)", absentCount))
				}
			}
		}

		res.Objects = append(res.Objects, model.DiffObjectRow{
			Key:            key,
			Status:         status,
			VariantCount:   variantCount,
			PresentDBCount: presentCount,
			MissingDBCount: absentCount,
			RefLabel:       refLabel,
			MatrixSummary:  matrixSummary,
			DiffBrief:      strings.Join(briefParts, "; "),
		})

		// Emit per-DB variant rows and update ALL + per-DB summaries.
		allSum := getSum(key.Type, "ALL")
		allSum.TotalObjects++
		switch status {
		case model.StatusMatch:
			allSum.MatchedObjects++
		case model.StatusMissing:
			allSum.MissingObjects++
			allSum.DivergentObjects++
		case model.StatusExtra:
			allSum.ExtraObjects++
			allSum.DivergentObjects++
		case model.StatusDiff:
			allSum.DiffObjects++
			allSum.DivergentObjects++
		case model.StatusMissingAndDiff:
			allSum.MissingAndDiffObjects++
			allSum.DivergentObjects++
		}

		dbVariantLabel := make(map[string]string, len(dbs))
		dbFP := make(map[string]string, len(dbs))
		for _, g := range groups {
			for _, db := range g.dbs {
				dbVariantLabel[db] = g.label
				dbFP[db] = g.fingerprint
			}
		}
		for _, db := range absentDBs {
			if refIsAbsent {
				dbVariantLabel[db] = "ABSENT"
			} else {
				dbVariantLabel[db] = "MISSING"
			}
		}

		for _, db := range dbs {
			label := dbVariantLabel[db]
			fp := dbFP[db]
			divergent := false
			dbSum := getSum(key.Type, db)
			dbSum.TotalObjects++

			if refIsAbsent {
				if label == "ABSENT" {
					dbSum.MatchedObjects++
				} else {
					divergent = true
					dbSum.ExtraObjects++
					dbSum.DivergentObjects++
				}
			} else {
				switch label {
				case "V1":
					dbSum.MatchedObjects++
				case "MISSING":
					divergent = true
					dbSum.MissingObjects++
					dbSum.DivergentObjects++
				default:
					divergent = true
					dbSum.DiffObjects++
					dbSum.DivergentObjects++
				}
			}

			res.Variants = append(res.Variants, model.DiffObjectVariantRow{
				Key:          key,
				DBName:       db,
				ActualOwner:  resolveActualOwner(db, key, presentMap),
				VariantLabel: label,
				Fingerprint:  fp,
				IsDivergent:  divergent,
			})
		}
	}

	// Flatten summaries in deterministic order.
	res.Summaries = make([]model.DiffSummaryRow, 0, len(summaries))
	for _, typ := range model.AllObjectTypes {
		res.Summaries = append(res.Summaries, *getSum(typ, "ALL"))
		for _, db := range dbs {
			res.Summaries = append(res.Summaries, *getSum(typ, db))
		}
	}

	return res, nil
}

func formatGroupSummary(label string, dbs []string, inlineLimit int) string {
	n := len(dbs)
	if n > inlineLimit {
		return fmt.Sprintf("%s(%d DBs)", label, n)
	}
	return fmt.Sprintf("%s(%d): %s", label, n, strings.Join(dbs, ", "))
}
