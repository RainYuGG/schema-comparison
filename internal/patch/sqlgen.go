package patch

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/RainYuGG/schema-comparison/internal/model"
	"github.com/RainYuGG/schema-comparison/internal/normalize"
	"github.com/RainYuGG/schema-comparison/internal/store"
)

// SQLGenOptions controls draft Oracle 19c remediation SQL generation for one target DB.
type SQLGenOptions struct {
	DBName      string
	Severities  []Severity
	ObjectTypes []model.ObjectType
	Owner       string // logical owner filter
	Table       string // exact or prefix table/object name filter
}

// PatchScript contains the generated Oracle 19c SQL draft and summary counters.
type PatchScript struct {
	DBName         string `json:"db_name"`
	ComparisonID   int64  `json:"comparison_id"`
	StatementCount int    `json:"statement_count"`
	SQL            string `json:"sql"`
}

// GenerateDBPatchSQL produces reviewable Oracle 19c draft SQL statements for one target DB,
// substituting real actual_owner names (e.g. F18SAR) and commenting out destructive statements.
func GenerateDBPatchSQL(data *store.ComparisonTreeData, opts SQLGenOptions) (*PatchScript, error) {
	dbName := strings.TrimSpace(opts.DBName)
	if dbName == "" {
		return nil, fmt.Errorf("db_name is required to generate per-DB remediation SQL")
	}

	sevSet := make(map[Severity]bool, len(opts.Severities))
	for _, s := range opts.Severities {
		sevSet[s] = true
	}
	typeSet := make(map[model.ObjectType]bool, len(opts.ObjectTypes))
	for _, t := range opts.ObjectTypes {
		typeSet[t] = true
	}
	upperOwner := strings.ToUpper(strings.TrimSpace(opts.Owner))
	upperTable := strings.ToUpper(strings.TrimSpace(opts.Table))

	// Build logical_owner -> actual_owner map for this DB from all variants.
	logicalToActual := make(map[string]string)
	refFPByKey := make(map[model.ObjectKey]string)
	objStatusByKey := make(map[model.ObjectKey]model.DiffStatus)
	for _, o := range data.Objects {
		objStatusByKey[o.Key] = o.Status
	}
	for _, v := range data.Variants {
		if strings.EqualFold(v.DBName, dbName) && v.ActualOwner != "" {
			logicalToActual[v.Key.LogicalOwner] = v.ActualOwner
		}
		if v.VariantLabel == "V1" && v.Fingerprint != "" {
			refFPByKey[v.Key] = v.Fingerprint
		}
	}

	resolveOwner := func(logical string) string {
		if strings.EqualFold(logical, "PUBLIC") {
			return "PUBLIC"
		}
		if actual, ok := logicalToActual[logical]; ok && actual != "" {
			return actual
		}
		return logical
	}

	restoreSourceOwners := func(src string) string {
		out := src
		for logical, actual := range logicalToActual {
			out = strings.ReplaceAll(out, "{{OWNER:"+logical+"}}", actual)
		}
		return out
	}

	type genBlock struct {
		sev  Severity
		sort string
		text string
	}
	var blocks []genBlock

	for _, d := range data.Details {
		if !dbInList(dbName, d.AffectedDBs) {
			continue
		}
		if upperOwner != "" && !strings.EqualFold(d.Key.LogicalOwner, upperOwner) {
			continue
		}
		if len(typeSet) > 0 && !typeSet[d.Key.Type] {
			continue
		}
		if upperTable != "" && !strings.Contains(strings.ToUpper(d.Key.Name), upperTable) {
			continue
		}
		sev := ClassifyDetailRow(d, objStatusByKey[d.Key])
		if len(sevSet) > 0 && !sevSet[sev] {
			continue
		}

		actualOwner := resolveOwner(d.Key.LogicalOwner)
		refJSON := data.Definitions[refFPByKey[d.Key]]
		stmt := buildSQLStatement(d, actualOwner, refJSON, resolveOwner, restoreSourceOwners)
		if stmt == "" {
			continue
		}
		header := fmt.Sprintf("-- [%s] %s %s.%s | %s %s (%s)",
			sev, d.Key.Type, actualOwner, d.Key.Name, d.DetailKind, d.ItemName, d.DiffAction)
		blocks = append(blocks, genBlock{
			sev:  sev,
			sort: fmt.Sprintf("%d|%s|%s|%s|%s", SeverityRank(sev), d.Key.Type, actualOwner, d.Key.Name, d.ItemName),
			text: header + "\n" + stmt + "\n",
		})
	}

	sort.Slice(blocks, func(i, j int) bool { return blocks[i].sort < blocks[j].sort })

	var b strings.Builder
	fmt.Fprintf(&b, "-- =====================================================================\n")
	fmt.Fprintf(&b, "-- Oracle 19c Draft Remediation SQL for DB: %s (Comparison #%d, Run #%d)\n", dbName, data.Meta.ComparisonID, data.Meta.RunID)
	fmt.Fprintf(&b, "-- IMPORTANT: Review every statement before executing on production DBs.\n")
	fmt.Fprintf(&b, "-- Destructive statements (DROP / REVOKE) are commented out by default.\n")
	fmt.Fprintf(&b, "-- Total statements: %d\n", len(blocks))
	fmt.Fprintf(&b, "-- =====================================================================\n\n")
	for _, blk := range blocks {
		b.WriteString(blk.text)
		b.WriteByte('\n')
	}

	return &PatchScript{
		DBName:         dbName,
		ComparisonID:   data.Meta.ComparisonID,
		StatementCount: len(blocks),
		SQL:            b.String(),
	}, nil
}

func dbInList(dbName, csv string) bool {
	if csv == "" {
		return false
	}
	for _, part := range strings.Split(csv, ",") {
		if strings.EqualFold(strings.TrimSpace(part), dbName) {
			return true
		}
	}
	return false
}

func buildSQLStatement(
	d model.DiffDetailRow,
	actualOwner string,
	refJSON []byte,
	resolveOwner func(string) string,
	restoreSource func(string) string,
) string {
	// Destructive EXTRA objects are always commented out for safety.
	if d.DiffAction == model.ActionExtra && d.DetailKind == "OBJECT" {
		switch d.Key.Type {
		case model.ObjTable:
			return fmt.Sprintf("-- [REVIEW BEFORE RUN] DROP TABLE %s.%s;", actualOwner, d.Key.Name)
		case model.ObjIndex:
			return fmt.Sprintf("-- [REVIEW BEFORE RUN] DROP INDEX %s.%s;", actualOwner, d.Key.Name)
		case model.ObjSynonym:
			if actualOwner == "PUBLIC" {
				return fmt.Sprintf("-- [REVIEW BEFORE RUN] DROP PUBLIC SYNONYM %s;", d.Key.Name)
			}
			return fmt.Sprintf("-- [REVIEW BEFORE RUN] DROP SYNONYM %s.%s;", actualOwner, d.Key.Name)
		case model.ObjView:
			return fmt.Sprintf("-- [REVIEW BEFORE RUN] DROP VIEW %s.%s;", actualOwner, d.Key.Name)
		case model.ObjSequence:
			return fmt.Sprintf("-- [REVIEW BEFORE RUN] DROP SEQUENCE %s.%s;", actualOwner, d.Key.Name)
		case model.ObjTrigger:
			return fmt.Sprintf("-- [REVIEW BEFORE RUN] DROP TRIGGER %s.%s;", actualOwner, d.Key.Name)
		default:
			return fmt.Sprintf("-- [REVIEW BEFORE RUN] EXTRA %s %s.%s", d.Key.Type, actualOwner, d.Key.Name)
		}
	}

	switch d.Key.Type {
	case model.ObjTable:
		var refTbl normalize.CanonicalTable
		_ = json.Unmarshal(refJSON, &refTbl)
		switch d.DetailKind {
		case "COLUMN":
			if d.DiffAction == model.ActionExtra {
				return fmt.Sprintf("-- [REVIEW BEFORE RUN] ALTER TABLE %s.%s DROP COLUMN %s;", actualOwner, d.Key.Name, d.ItemName)
			}
			colDDL := findColumnDDL(refTbl, d.ItemName)
			if colDDL == "" {
				colDDL = d.ItemName + " " + d.RefValue
			}
			if d.DiffAction == model.ActionMissing {
				return fmt.Sprintf("ALTER TABLE %s.%s ADD (%s);", actualOwner, d.Key.Name, colDDL)
			}
			return fmt.Sprintf("-- [REVIEW DATA COMPATIBILITY] Current: %s\nALTER TABLE %s.%s MODIFY (%s);", d.OtherValue, actualOwner, d.Key.Name, colDDL)
		case "CONSTRAINT":
			if d.DiffAction == model.ActionExtra {
				return fmt.Sprintf("-- [REVIEW BEFORE RUN] ALTER TABLE %s.%s DROP CONSTRAINT %s;", actualOwner, d.Key.Name, d.ItemName)
			}
			return fmt.Sprintf("-- [MANUAL REVIEW] Align constraint %s on %s.%s -> %s", d.ItemName, actualOwner, d.Key.Name, d.RefValue)
		case "OBJECT":
			if d.DiffAction == model.ActionMissing {
				return fmt.Sprintf("-- [MANUAL REVIEW] Missing TABLE %s.%s (%d columns in %s)", actualOwner, d.Key.Name, len(refTbl.Columns), d.RefLabel)
			}
		}

	case model.ObjTablePartition:
		var refTP normalize.CanonicalTablePartitions
		_ = json.Unmarshal(refJSON, &refTP)
		if d.DetailKind == "PARTITION" && d.DiffAction == model.ActionMissing && !strings.HasPrefix(d.ItemName, "~AUTO:") {
			for _, p := range refTP.Partitions {
				if p.Name == d.ItemName {
					if refTP.PartitioningType == "LIST" {
						return fmt.Sprintf("ALTER TABLE %s.%s ADD PARTITION %s VALUES (%s);", actualOwner, d.Key.Name, p.Name, p.HighValue)
					}
					return fmt.Sprintf("ALTER TABLE %s.%s ADD PARTITION %s VALUES LESS THAN (%s);", actualOwner, d.Key.Name, p.Name, p.HighValue)
				}
			}
		}
		return fmt.Sprintf("-- [MANUAL REVIEW] Partition %s on %s.%s: ref=%s | current=%s", d.ItemName, actualOwner, d.Key.Name, d.RefValue, d.OtherValue)

	case model.ObjIndex:
		var refIdx normalize.CanonicalIndex
		if json.Unmarshal(refJSON, &refIdx) == nil && refIdx.TableName != "" {
			if d.DetailKind == "OBJECT" && d.DiffAction == model.ActionMissing {
				uniq := ""
				if refIdx.Uniqueness == "UNIQUE" {
					uniq = "UNIQUE "
				} else if refIdx.IndexType == "BITMAP" {
					uniq = "BITMAP "
				}
				cols := make([]string, len(refIdx.Columns))
				for i, c := range refIdx.Columns {
					cols[i] = c.ColumnExpr + " " + c.Descend
				}
				tblOwner := resolveOwner(refIdx.TableOwner)
				return fmt.Sprintf("CREATE %sINDEX %s.%s ON %s.%s (%s);", uniq, actualOwner, d.Key.Name, tblOwner, refIdx.TableName, strings.Join(cols, ", "))
			}
		}
		return fmt.Sprintf("-- [MANUAL REVIEW] Index %s.%s (%s): ref=%s | current=%s", actualOwner, d.Key.Name, d.ItemName, d.RefValue, d.OtherValue)

	case model.ObjSynonym:
		var refSyn normalize.CanonicalSynonym
		if json.Unmarshal(refJSON, &refSyn) == nil && refSyn.TableName != "" {
			target := resolveOwner(refSyn.TableOwner) + "." + refSyn.TableName
			if refSyn.DBLink != "" {
				target += "@" + refSyn.DBLink
			}
			if actualOwner == "PUBLIC" {
				return fmt.Sprintf("CREATE OR REPLACE PUBLIC SYNONYM %s FOR %s;", d.Key.Name, target)
			}
			return fmt.Sprintf("CREATE OR REPLACE SYNONYM %s.%s FOR %s;", actualOwner, d.Key.Name, target)
		}

	case model.ObjTabPriv:
		var refPriv normalize.CanonicalTabPriv
		_ = json.Unmarshal(refJSON, &refPriv)
		tableName := refPriv.TableName
		grantee := refPriv.Grantee
		if parts := strings.Split(d.Key.Name, "|"); len(parts) == 3 {
			if tableName == "" {
				tableName = parts[0]
			}
			if grantee == "" {
				grantee = parts[2]
			}
		}
		if d.DetailKind == "PRIV" {
			if d.DiffAction == model.ActionExtra {
				return fmt.Sprintf("-- [REVIEW BEFORE RUN] REVOKE %s ON %s.%s FROM %s;", d.ItemName, actualOwner, tableName, grantee)
			}
			grantOpt := ""
			if strings.Contains(d.RefValue, "GRANTABLE=YES") {
				grantOpt = " WITH GRANT OPTION"
			}
			return fmt.Sprintf("GRANT %s ON %s.%s TO %s%s;", d.ItemName, actualOwner, tableName, grantee, grantOpt)
		}
		if d.DetailKind == "OBJECT" && d.DiffAction == model.ActionMissing && len(refPriv.Privileges) > 0 {
			var lines []string
			for _, p := range refPriv.Privileges {
				grantOpt := ""
				if p.Grantable == "YES" {
					grantOpt = " WITH GRANT OPTION"
				}
				lines = append(lines, fmt.Sprintf("GRANT %s ON %s.%s TO %s%s;", p.Privilege, actualOwner, tableName, grantee, grantOpt))
			}
			return strings.Join(lines, "\n")
		}

	case model.ObjView:
		var refView normalize.CanonicalView
		if json.Unmarshal(refJSON, &refView) == nil && refView.Text != "" {
			return fmt.Sprintf("CREATE OR REPLACE VIEW %s.%s AS\n%s;", actualOwner, d.Key.Name, restoreSource(refView.Text))
		}

	case model.ObjSequence:
		var refSeq normalize.CanonicalSequence
		if json.Unmarshal(refJSON, &refSeq) == nil && refSeq.IncrementBy != "" {
			if d.DetailKind == "OBJECT" && d.DiffAction == model.ActionMissing {
				return fmt.Sprintf("CREATE SEQUENCE %s.%s INCREMENT BY %s MINVALUE %s MAXVALUE %s CACHE %s;",
					actualOwner, d.Key.Name, refSeq.IncrementBy, refSeq.MinValue, refSeq.MaxValue, refSeq.CacheSize)
			}
			return fmt.Sprintf("ALTER SEQUENCE %s.%s INCREMENT BY %s CACHE %s;", actualOwner, d.Key.Name, refSeq.IncrementBy, refSeq.CacheSize)
		}

	case model.ObjTrigger:
		if d.DetailKind == "TRIGGER_ATTR" && d.ItemName == "STATUS" {
			if strings.EqualFold(d.RefValue, "ENABLED") {
				return fmt.Sprintf("ALTER TRIGGER %s.%s ENABLE;", actualOwner, d.Key.Name)
			}
			return fmt.Sprintf("ALTER TRIGGER %s.%s DISABLE;", actualOwner, d.Key.Name)
		}
		return fmt.Sprintf("-- [MANUAL REVIEW] Trigger %s.%s (%s): inspect diff in Tree UI", actualOwner, d.Key.Name, d.ItemName)

	case model.ObjPLSQL:
		var refPL normalize.CanonicalPLSQL
		if json.Unmarshal(refJSON, &refPL) == nil && refPL.Source != "" {
			return fmt.Sprintf("-- [MANUAL REVIEW] PL/SQL %s.%s\nCREATE OR REPLACE %s\n/", actualOwner, d.Key.Name, restoreSource(refPL.Source))
		}
	}

	return fmt.Sprintf("-- [MANUAL REVIEW] %s %s.%s | %s %s: ref=%s | current=%s",
		d.Key.Type, actualOwner, d.Key.Name, d.DetailKind, d.ItemName, d.RefValue, d.OtherValue)
}

func findColumnDDL(tbl normalize.CanonicalTable, colName string) string {
	for _, c := range tbl.Columns {
		if c.Name != colName {
			continue
		}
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
		} else if c.DataLength > 0 && dt != "DATE" && dt != "CLOB" && dt != "BLOB" && dt != "NUMBER" && !strings.HasPrefix(dt, "TIMESTAMP") {
			dt = fmt.Sprintf("%s(%d)", dt, c.DataLength)
		}
		parts := []string{c.Name, dt}
		if c.DataDefault != "" {
			parts = append(parts, "DEFAULT "+c.DataDefault)
		}
		if c.Nullable == "N" {
			parts = append(parts, "NOT NULL")
		}
		return strings.Join(parts, " ")
	}
	return ""
}
