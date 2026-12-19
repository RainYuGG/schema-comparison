package normalize

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/RainYuGG/schema-comparison/internal/config"
	"github.com/RainYuGG/schema-comparison/internal/model"
)

var (
	reNotNullCheck = regexp.MustCompile(`(?i)^\s*"?[A-Za-z0-9_$#]+"?\s+IS\s+NOT\s+NULL\s*$`)
	reSysPart      = regexp.MustCompile(`^SYS_P\d+$`)
	reSysSubpart   = regexp.MustCompile(`^SYS_SUBP\d+$`)
	reSysNCCol     = regexp.MustCompile(`^SYS_NC\d+\$$`)
)

// Canonical structs are exported so internal/diff can decode CanonicalJSON deterministically
// during both live runs and offline recompare.

type CanonicalPartitionPolicy struct {
	PartitioningType    string   `json:"partitioning_type"`
	SubpartitioningType string   `json:"subpartitioning_type,omitempty"`
	Interval            string   `json:"interval,omitempty"`
	Autolist            string   `json:"autolist,omitempty"`
	Locality            string   `json:"locality,omitempty"`
	Alignment           string   `json:"alignment,omitempty"`
	PartKeyColumns      []string `json:"part_key_columns,omitempty"`
	SubpartKeyColumns   []string `json:"subpart_key_columns,omitempty"`
}

type CanonicalTableColumn struct {
	Name           string `json:"name"`
	Position       int    `json:"position,omitempty"` // populated only when strict_column_order=true
	DataType       string `json:"data_type"`
	DataTypeOwner  string `json:"data_type_owner,omitempty"`
	CharUsed       string `json:"char_used,omitempty"`
	CharLength     int    `json:"char_length,omitempty"`
	DataLength     int    `json:"data_length,omitempty"`
	DataPrecision  *int   `json:"data_precision,omitempty"`
	DataScale      *int   `json:"data_scale,omitempty"`
	Nullable       string `json:"nullable"`
	DataDefault    string `json:"data_default,omitempty"`
	VirtualColumn  string `json:"virtual_column,omitempty"`
	IdentityColumn string `json:"identity_column,omitempty"`
	DefaultOnNull  string `json:"default_on_null,omitempty"`
}

type CanonicalConstraint struct {
	LogicalKey      string   `json:"logical_key"`
	Name            string   `json:"name,omitempty"` // empty when GENERATED NAME
	Type            string   `json:"type"`
	Generated       bool     `json:"generated,omitempty"`
	Status          string   `json:"status,omitempty"`
	DeleteRule      string   `json:"delete_rule,omitempty"`
	ROwner          string   `json:"r_owner,omitempty"`
	RConstraintName string   `json:"r_constraint_name,omitempty"` // preserved when RTableName is out-of-scope
	RTableName      string   `json:"r_table_name,omitempty"`
	RColumns        []string `json:"r_columns,omitempty"`
	SearchCondition string   `json:"search_condition,omitempty"`
	Columns         []string `json:"columns,omitempty"`
}

type CanonicalTable struct {
	Temporary       string                    `json:"temporary"`
	Duration        string                    `json:"duration,omitempty"`
	Partitioned     string                    `json:"partitioned"`
	IOTType         string                    `json:"iot_type,omitempty"`
	ReadOnly        string                    `json:"read_only"`
	Tablespace      string                    `json:"tablespace,omitempty"`
	Columns         []CanonicalTableColumn    `json:"columns"`
	Constraints     []CanonicalConstraint     `json:"constraints,omitempty"`
	PartitionPolicy *CanonicalPartitionPolicy `json:"partition_policy,omitempty"`
}

type CanonicalSubpartition struct {
	LogicalKey string `json:"logical_key"`
	Name       string `json:"name,omitempty"` // empty when SYS_SUBP*
	HighValue  string `json:"high_value"`
}

type CanonicalPartition struct {
	LogicalKey    string                  `json:"logical_key"`
	Name          string                  `json:"name,omitempty"` // empty when SYS_P*
	HighValue     string                  `json:"high_value"`
	Subpartitions []CanonicalSubpartition `json:"subpartitions,omitempty"`
}

type CanonicalTablePartitions struct {
	PartitioningType string               `json:"partitioning_type"`
	Partitions       []CanonicalPartition `json:"partitions"`
}

type CanonicalIndexColumn struct {
	Position   int    `json:"position"`
	ColumnExpr string `json:"column_expr"`
	Descend    string `json:"descend"`
}

type CanonicalIndex struct {
	TableOwner      string                    `json:"table_owner"`
	TableName       string                    `json:"table_name"`
	IndexType       string                    `json:"index_type"`
	Uniqueness      string                    `json:"uniqueness"`
	Compression     string                    `json:"compression,omitempty"`
	PrefixLength    *int                      `json:"prefix_length,omitempty"`
	Partitioned     string                    `json:"partitioned"`
	Visibility      string                    `json:"visibility,omitempty"`
	Tablespace      string                    `json:"tablespace,omitempty"`
	Status          string                    `json:"status,omitempty"`
	Generated       bool                      `json:"generated,omitempty"`
	Columns         []CanonicalIndexColumn    `json:"columns"`
	PartitionPolicy *CanonicalPartitionPolicy `json:"partition_policy,omitempty"`
}

type CanonicalSynonym struct {
	TableOwner string `json:"table_owner"`
	TableName  string `json:"table_name"`
	DBLink     string `json:"db_link,omitempty"`
}

type CanonicalPrivItem struct {
	Privilege string `json:"privilege"`
	Grantable string `json:"grantable"`
	Hierarchy string `json:"hierarchy,omitempty"`
	Common    string `json:"common,omitempty"`
}

type CanonicalTabPriv struct {
	TableName  string              `json:"table_name"`
	ObjectType string              `json:"object_type"`
	Grantee    string              `json:"grantee"`
	Privileges []CanonicalPrivItem `json:"privileges"`
}

type CanonicalView struct {
	ReadOnly string `json:"read_only"`
	Text     string `json:"text"`
}

type CanonicalSequence struct {
	MinValue    string `json:"min_value"`
	MaxValue    string `json:"max_value"`
	IncrementBy string `json:"increment_by"`
	CycleFlag   string `json:"cycle_flag"`
	OrderFlag   string `json:"order_flag"`
	CacheSize   string `json:"cache_size"`
	ScaleFlag   string `json:"scale_flag,omitempty"`
	ExtendFlag  string `json:"extend_flag,omitempty"`
	SessionFlag string `json:"session_flag,omitempty"`
	KeepValue   string `json:"keep_value,omitempty"`
}

type CanonicalTrigger struct {
	TriggerType      string `json:"trigger_type"`
	TriggeringEvent  string `json:"triggering_event"`
	TableOwner       string `json:"table_owner"`
	BaseObjectType   string `json:"base_object_type"`
	TableName        string `json:"table_name"`
	ColumnName       string `json:"column_name,omitempty"`
	ReferencingNames string `json:"referencing_names,omitempty"`
	WhenClause       string `json:"when_clause,omitempty"`
	Status           string `json:"status"`
	Description      string `json:"description"`
	TriggerBody      string `json:"trigger_body"`
}

type CanonicalPLSQL struct {
	SubType string `json:"sub_type"`
	Status  string `json:"status,omitempty"`
	Source  string `json:"source"`
}

// NormalizeSnapshot transforms a single DB's RawDBSnapshot into deterministic, fingerprinted NormalizedObjects.
func NormalizeSnapshot(snap *model.RawDBSnapshot, cfg config.ComparisonConfig, matcher *config.Matcher) ([]model.NormalizedObject, error) {
	if snap == nil {
		return nil, nil
	}
	ownerMap := make(map[string]string, len(snap.Owners))
	for k, v := range snap.Owners {
		ownerMap[strings.ToUpper(strings.TrimSpace(k))] = strings.ToUpper(strings.TrimSpace(v))
	}
	mapOwner := func(actual string) string {
		u := strings.ToUpper(strings.TrimSpace(actual))
		if logical, ok := ownerMap[u]; ok {
			return logical
		}
		return u
	}

	excludedGrantees := make(map[string]struct{}, len(cfg.ExcludeGrantees))
	for _, g := range cfg.ExcludeGrantees {
		excludedGrantees[strings.ToUpper(strings.TrimSpace(g))] = struct{}{}
	}

	isExcludedTable := func(name string) bool {
		upper := strings.ToUpper(name)
		for _, p := range cfg.ExcludeTablePrefixes {
			if p != "" && strings.HasPrefix(upper, strings.ToUpper(p)) {
				return true
			}
		}
		return false
	}

	var out []model.NormalizedObject
	emit := func(key model.ObjectKey, actualOwner string, canonical any) error {
		b, err := json.Marshal(canonical)
		if err != nil {
			return fmt.Errorf("marshal %s %s.%s: %w", key.Type, key.LogicalOwner, key.Name, err)
		}
		sum := sha256.Sum256(b)
		ignored := false
		if matcher != nil {
			ignored = matcher.IsIgnored(key)
		}
		out = append(out, model.NormalizedObject{
			DBName:        snap.DBName,
			Key:           key,
			ActualOwner:   strings.ToUpper(strings.TrimSpace(actualOwner)),
			Fingerprint:   hex.EncodeToString(sum[:]),
			CanonicalJSON: b,
			Parsed:        canonical,
			Ignored:       ignored,
		})
		return nil
	}

	// 1. TABLE
	for _, t := range snap.Tables {
		if isExcludedTable(t.TableName) {
			continue
		}
		ct := CanonicalTable{
			Temporary:   strings.TrimSpace(t.Temporary),
			Duration:    strings.TrimSpace(t.Duration),
			Partitioned: strings.TrimSpace(t.Partitioned),
			IOTType:     strings.TrimSpace(t.IOTType),
			ReadOnly:    strings.TrimSpace(t.ReadOnly),
		}
		if cfg.IncludeTablespace {
			ct.Tablespace = strings.TrimSpace(t.TablespaceName)
		}
		ct.Columns = make([]CanonicalTableColumn, 0, len(t.Columns))
		for _, c := range t.Columns {
			cc := CanonicalTableColumn{
				Name:           strings.ToUpper(strings.TrimSpace(c.ColumnName)),
				DataType:       strings.ToUpper(strings.TrimSpace(c.DataType)),
				DataTypeOwner:  mapOwner(c.DataTypeOwner),
				CharUsed:       strings.TrimSpace(c.CharUsed),
				Nullable:       strings.TrimSpace(c.Nullable),
				DataDefault:    strings.TrimSpace(c.DataDefault),
				VirtualColumn:  normalizeNoToEmpty(c.VirtualColumn),
				IdentityColumn: normalizeNoToEmpty(c.IdentityColumn),
				DefaultOnNull:  normalizeNoToEmpty(c.DefaultOnNull),
				DataPrecision:  c.DataPrecision,
				DataScale:      c.DataScale,
			}
			if isCharType(cc.DataType) {
				cc.CharLength = c.CharLength
			} else {
				cc.DataLength = c.DataLength
			}
			if cfg.StrictColumnOrder {
				cc.Position = c.ColumnID
			}
			ct.Columns = append(ct.Columns, cc)
		}
		if cfg.StrictColumnOrder {
			sort.Slice(ct.Columns, func(i, j int) bool {
				if ct.Columns[i].Position != ct.Columns[j].Position {
					return ct.Columns[i].Position < ct.Columns[j].Position
				}
				return ct.Columns[i].Name < ct.Columns[j].Name
			})
		} else {
			sort.Slice(ct.Columns, func(i, j int) bool { return ct.Columns[i].Name < ct.Columns[j].Name })
		}

		for _, c := range t.Constraints {
			isGen := strings.EqualFold(strings.TrimSpace(c.Generated), "GENERATED NAME")
			sc := strings.TrimSpace(c.SearchCondition)
			if isGen && c.ConstraintType == "C" && reNotNullCheck.MatchString(sc) {
				continue
			}
			rOwner := mapOwner(c.ROwner)
			rTable := strings.ToUpper(strings.TrimSpace(c.RTableName))
			rConsName := ""
			if c.ConstraintType == "R" && rTable == "" {
				rConsName = strings.ToUpper(strings.TrimSpace(c.RConstraintName))
			}
			cc := CanonicalConstraint{
				Type:            strings.TrimSpace(c.ConstraintType),
				Generated:       isGen,
				Status:          strings.TrimSpace(c.Status),
				DeleteRule:      strings.TrimSpace(c.DeleteRule),
				ROwner:          rOwner,
				RConstraintName: rConsName,
				RTableName:      rTable,
				RColumns:        append([]string(nil), c.RColumns...),
				SearchCondition: sc,
				Columns:         append([]string(nil), c.Columns...),
			}
			if isGen {
				cc.LogicalKey = generatedConstraintKey(cc)
			} else {
				cc.Name = strings.ToUpper(strings.TrimSpace(c.ConstraintName))
				cc.LogicalKey = cc.Name
			}
			ct.Constraints = append(ct.Constraints, cc)
		}
		sort.Slice(ct.Constraints, func(i, j int) bool {
			return ct.Constraints[i].LogicalKey < ct.Constraints[j].LogicalKey
		})

		if t.PartitionPolicy != nil {
			ct.PartitionPolicy = normalizePartitionPolicy(t.PartitionPolicy)
		}
		key := model.ObjectKey{
			Type:         model.ObjTable,
			LogicalOwner: mapOwner(t.Owner),
			Name:         strings.ToUpper(strings.TrimSpace(t.TableName)),
		}
		if err := emit(key, t.Owner, ct); err != nil {
			return nil, err
		}
	}

	// 2. TABLE_PARTITION
	for _, tp := range snap.TablePartitions {
		if isExcludedTable(tp.TableName) {
			continue
		}
		ctp := CanonicalTablePartitions{
			PartitioningType: strings.ToUpper(strings.TrimSpace(tp.PartitioningType)),
			Partitions:       make([]CanonicalPartition, 0, len(tp.Partitions)),
		}
		for _, p := range tp.Partitions {
			pName := strings.ToUpper(strings.TrimSpace(p.PartitionName))
			hv := strings.TrimSpace(p.HighValue)
			cp := CanonicalPartition{HighValue: hv}
			if reSysPart.MatchString(pName) {
				cp.LogicalKey = "~AUTO:" + hv
			} else {
				cp.Name = pName
				cp.LogicalKey = pName
			}
			for _, sp := range p.Subpartitions {
				spName := strings.ToUpper(strings.TrimSpace(sp.SubpartitionName))
				spHV := strings.TrimSpace(sp.HighValue)
				csp := CanonicalSubpartition{HighValue: spHV}
				if reSysSubpart.MatchString(spName) {
					csp.LogicalKey = "~AUTO:" + spHV
				} else {
					csp.Name = spName
					csp.LogicalKey = spName
				}
				cp.Subpartitions = append(cp.Subpartitions, csp)
			}
			sort.Slice(cp.Subpartitions, func(i, j int) bool {
				return cp.Subpartitions[i].LogicalKey < cp.Subpartitions[j].LogicalKey
			})
			ctp.Partitions = append(ctp.Partitions, cp)
		}
		sort.Slice(ctp.Partitions, func(i, j int) bool {
			return ctp.Partitions[i].LogicalKey < ctp.Partitions[j].LogicalKey
		})
		key := model.ObjectKey{
			Type:         model.ObjTablePartition,
			LogicalOwner: mapOwner(tp.Owner),
			Name:         strings.ToUpper(strings.TrimSpace(tp.TableName)),
		}
		if err := emit(key, tp.Owner, ctp); err != nil {
			return nil, err
		}
	}

	// 3. INDEX
	for _, ix := range snap.Indexes {
		if isExcludedTable(ix.TableName) {
			continue
		}
		cols := make([]CanonicalIndexColumn, 0, len(ix.Columns))
		rawCols := append([]model.RawIndexColumn(nil), ix.Columns...)
		sort.Slice(rawCols, func(i, j int) bool { return rawCols[i].Position < rawCols[j].Position })
		sigParts := make([]string, 0, len(rawCols))
		for _, c := range rawCols {
			expr := strings.TrimSpace(c.Expression)
			colExpr := strings.ToUpper(strings.TrimSpace(c.ColumnName))
			if expr != "" && (reSysNCCol.MatchString(colExpr) || expr != "") {
				colExpr = expr
			}
			desc := strings.ToUpper(strings.TrimSpace(c.Descend))
			if desc == "" {
				desc = "ASC"
			}
			cols = append(cols, CanonicalIndexColumn{
				Position:   c.Position,
				ColumnExpr: colExpr,
				Descend:    desc,
			})
			sigParts = append(sigParts, colExpr+" "+desc)
		}

		isGen := strings.EqualFold(strings.TrimSpace(ix.Generated), "Y")
		cix := CanonicalIndex{
			TableOwner:   mapOwner(ix.TableOwner),
			TableName:    strings.ToUpper(strings.TrimSpace(ix.TableName)),
			IndexType:    strings.ToUpper(strings.TrimSpace(ix.IndexType)),
			Uniqueness:   strings.ToUpper(strings.TrimSpace(ix.Uniqueness)),
			Compression:  normalizeDisabledToEmpty(ix.Compression),
			PrefixLength: ix.PrefixLength,
			Partitioned:  strings.TrimSpace(ix.Partitioned),
			Visibility:   strings.ToUpper(strings.TrimSpace(ix.Visibility)),
			Generated:    isGen,
			Columns:      cols,
		}
		if cfg.IncludeTablespace {
			cix.Tablespace = strings.TrimSpace(ix.TablespaceName)
		}
		if cfg.IncludeIndexStatus {
			cix.Status = strings.ToUpper(strings.TrimSpace(ix.Status))
		}
		if ix.PartitionPolicy != nil {
			cix.PartitionPolicy = normalizePartitionPolicy(ix.PartitionPolicy)
		}

		objName := strings.ToUpper(strings.TrimSpace(ix.IndexName))
		if isGen {
			objName = capObjectName(fmt.Sprintf("~GEN:%s:%s:%s", cix.TableName, cix.Uniqueness, strings.Join(sigParts, ",")))
		}
		key := model.ObjectKey{
			Type:         model.ObjIndex,
			LogicalOwner: mapOwner(ix.Owner),
			Name:         objName,
		}
		if err := emit(key, ix.Owner, cix); err != nil {
			return nil, err
		}
	}

	// 4. SYNONYM
	var dbLinkMatcher *config.Matcher
	if !cfg.IgnoreDBLink && len(cfg.DBLinkRules) > 0 {
		var err error
		dbLinkMatcher, err = config.NewMatcher(nil, cfg.DBLinkRules, nil)
		if err != nil {
			return nil, fmt.Errorf("compile dblink_rules: %w", err)
		}
	}
	for _, s := range snap.Synonyms {
		dbLink := ""
		if !cfg.IgnoreDBLink {
			dbLink = strings.ToUpper(strings.TrimSpace(s.DBLink))
			if dbLink != "" && dbLinkMatcher != nil {
				dbLink = dbLinkMatcher.ResolveGrantee(dbLink, nil)
			}
		}
		cs := CanonicalSynonym{
			TableOwner: mapOwner(s.TableOwner),
			TableName:  strings.ToUpper(strings.TrimSpace(s.TableName)),
			DBLink:     dbLink,
		}
		logicalOwner := mapOwner(s.Owner)
		if strings.EqualFold(strings.TrimSpace(s.Owner), "PUBLIC") {
			logicalOwner = "PUBLIC"
		}
		key := model.ObjectKey{
			Type:         model.ObjSynonym,
			LogicalOwner: logicalOwner,
			Name:         strings.ToUpper(strings.TrimSpace(s.SynonymName)),
		}
		if err := emit(key, s.Owner, cs); err != nil {
			return nil, err
		}
	}

	// 5. TAB_PRIV (grouped by logicalOwner, tableName, objectType, logicalGrantee)
	type privGroupKey struct {
		logicalOwner string
		actualOwner  string
		tableName    string
		objType      string
		grantee      string
	}
	privGroups := make(map[privGroupKey][]CanonicalPrivItem)
	for _, p := range snap.TabPrivs {
		rawGrantee := strings.ToUpper(strings.TrimSpace(p.Grantee))
		if _, skip := excludedGrantees[rawGrantee]; skip {
			continue
		}
		logicalGrantee := rawGrantee
		if matcher != nil {
			logicalGrantee = matcher.ResolveGrantee(rawGrantee, ownerMap)
		} else if mapped, ok := ownerMap[rawGrantee]; ok {
			logicalGrantee = mapped
		}
		gk := privGroupKey{
			logicalOwner: mapOwner(p.Owner),
			actualOwner:  strings.ToUpper(strings.TrimSpace(p.Owner)),
			tableName:    strings.ToUpper(strings.TrimSpace(p.TableName)),
			objType:      strings.ToUpper(strings.TrimSpace(p.ObjectType)),
			grantee:      logicalGrantee,
		}
		privGroups[gk] = append(privGroups[gk], CanonicalPrivItem{
			Privilege: strings.ToUpper(strings.TrimSpace(p.Privilege)),
			Grantable: strings.ToUpper(strings.TrimSpace(p.Grantable)),
			Hierarchy: normalizeNoToEmpty(p.Hierarchy),
			Common:    normalizeNoToEmpty(p.Common),
		})
	}
	privKeys := make([]privGroupKey, 0, len(privGroups))
	for k := range privGroups {
		privKeys = append(privKeys, k)
	}
	sort.Slice(privKeys, func(i, j int) bool {
		a, b := privKeys[i], privKeys[j]
		if a.logicalOwner != b.logicalOwner {
			return a.logicalOwner < b.logicalOwner
		}
		if a.tableName != b.tableName {
			return a.tableName < b.tableName
		}
		if a.objType != b.objType {
			return a.objType < b.objType
		}
		return a.grantee < b.grantee
	})
	for _, gk := range privKeys {
		items := privGroups[gk]
		sort.Slice(items, func(i, j int) bool {
			if items[i].Privilege != items[j].Privilege {
				return items[i].Privilege < items[j].Privilege
			}
			return items[i].Grantable < items[j].Grantable
		})
		cp := CanonicalTabPriv{
			TableName:  gk.tableName,
			ObjectType: gk.objType,
			Grantee:    gk.grantee,
			Privileges: items,
		}
		key := model.ObjectKey{
			Type:         model.ObjTabPriv,
			LogicalOwner: gk.logicalOwner,
			Name:         capObjectName(fmt.Sprintf("%s|%s|%s", gk.tableName, gk.objType, gk.grantee)),
		}
		if err := emit(key, gk.actualOwner, cp); err != nil {
			return nil, err
		}
	}

	// 6. VIEW
	for _, v := range snap.Views {
		cv := CanonicalView{
			ReadOnly: strings.TrimSpace(v.ReadOnly),
			Text:     NormalizeSourceText(v.Text, ownerMap, cfg.NormalizeOwnerInSource, cfg.NormalizeSQLWhitespace),
		}
		key := model.ObjectKey{
			Type:         model.ObjView,
			LogicalOwner: mapOwner(v.Owner),
			Name:         strings.ToUpper(strings.TrimSpace(v.ViewName)),
		}
		if err := emit(key, v.Owner, cv); err != nil {
			return nil, err
		}
	}

	// 7. SEQUENCE (LAST_NUMBER excluded at extraction & model level)
	for _, s := range snap.Sequences {
		cs := CanonicalSequence{
			MinValue:    strings.TrimSpace(s.MinValue),
			MaxValue:    strings.TrimSpace(s.MaxValue),
			IncrementBy: strings.TrimSpace(s.IncrementBy),
			CycleFlag:   strings.TrimSpace(s.CycleFlag),
			OrderFlag:   strings.TrimSpace(s.OrderFlag),
			CacheSize:   strings.TrimSpace(s.CacheSize),
			ScaleFlag:   strings.TrimSpace(s.ScaleFlag),
			ExtendFlag:  strings.TrimSpace(s.ExtendFlag),
			SessionFlag: strings.TrimSpace(s.SessionFlag),
			KeepValue:   strings.TrimSpace(s.KeepValue),
		}
		key := model.ObjectKey{
			Type:         model.ObjSequence,
			LogicalOwner: mapOwner(s.Owner),
			Name:         strings.ToUpper(strings.TrimSpace(s.SequenceName)),
		}
		if err := emit(key, s.Owner, cs); err != nil {
			return nil, err
		}
	}

	// 8. TRIGGER
	for _, tr := range snap.Triggers {
		ct := CanonicalTrigger{
			TriggerType:      strings.ToUpper(strings.TrimSpace(tr.TriggerType)),
			TriggeringEvent:  strings.ToUpper(strings.TrimSpace(tr.TriggeringEvent)),
			TableOwner:       mapOwner(tr.TableOwner),
			BaseObjectType:   strings.ToUpper(strings.TrimSpace(tr.BaseObjectType)),
			TableName:        strings.ToUpper(strings.TrimSpace(tr.TableName)),
			ColumnName:       strings.ToUpper(strings.TrimSpace(tr.ColumnName)),
			ReferencingNames: strings.TrimSpace(tr.ReferencingNames),
			WhenClause:       strings.TrimSpace(tr.WhenClause),
			Status:           strings.ToUpper(strings.TrimSpace(tr.Status)),
			Description:      NormalizeSourceText(tr.Description, ownerMap, cfg.NormalizeOwnerInSource, cfg.NormalizeSQLWhitespace),
			TriggerBody:      NormalizeSourceText(tr.TriggerBody, ownerMap, cfg.NormalizeOwnerInSource, cfg.NormalizeSQLWhitespace),
		}
		key := model.ObjectKey{
			Type:         model.ObjTrigger,
			LogicalOwner: mapOwner(tr.Owner),
			Name:         strings.ToUpper(strings.TrimSpace(tr.TriggerName)),
		}
		if err := emit(key, tr.Owner, ct); err != nil {
			return nil, err
		}
	}

	// 9. PLSQL
	for _, p := range snap.PLSQLs {
		subType := strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(p.ObjectType)), " ", "_")
		cp := CanonicalPLSQL{
			SubType: subType,
			Source:  NormalizeSourceText(p.Source, ownerMap, cfg.NormalizeOwnerInSource, cfg.NormalizeSQLWhitespace),
		}
		if cfg.IncludePLSQLStatus {
			cp.Status = strings.ToUpper(strings.TrimSpace(p.Status))
		}
		key := model.ObjectKey{
			Type:         model.ObjPLSQL,
			LogicalOwner: mapOwner(p.Owner),
			Name:         subType + ":" + strings.ToUpper(strings.TrimSpace(p.ObjectName)),
		}
		if err := emit(key, p.Owner, cp); err != nil {
			return nil, err
		}
	}

	return out, nil
}

func normalizePartitionPolicy(p *model.RawPartitionPolicy) *CanonicalPartitionPolicy {
	sp := strings.ToUpper(strings.TrimSpace(p.SubpartitioningType))
	if sp == "NONE" {
		sp = ""
	}
	return &CanonicalPartitionPolicy{
		PartitioningType:    strings.ToUpper(strings.TrimSpace(p.PartitioningType)),
		SubpartitioningType: sp,
		Interval:            strings.TrimSpace(p.Interval),
		Autolist:            normalizeNoToEmpty(p.Autolist),
		Locality:            strings.ToUpper(strings.TrimSpace(p.Locality)),
		Alignment:           strings.ToUpper(strings.TrimSpace(p.Alignment)),
		PartKeyColumns:      append([]string(nil), p.PartKeyColumns...),
		SubpartKeyColumns:   append([]string(nil), p.SubpartKeyColumns...),
	}
}

func generatedConstraintKey(c CanonicalConstraint) string {
	switch c.Type {
	case "R":
		if c.RTableName == "" && c.RConstraintName != "" {
			return fmt.Sprintf("~GEN:R:(%s)->%s.%s", strings.Join(c.Columns, ","), c.ROwner, c.RConstraintName)
		}
		return fmt.Sprintf("~GEN:R:(%s)->%s.%s(%s)",
			strings.Join(c.Columns, ","), c.ROwner, c.RTableName, strings.Join(c.RColumns, ","))
	case "C":
		return fmt.Sprintf("~GEN:C:%s", c.SearchCondition)
	default:
		return fmt.Sprintf("~GEN:%s:(%s)", c.Type, strings.Join(c.Columns, ","))
	}
}

const maxObjectNameRunes = 255

// capObjectName deterministically caps synthetic keys to fit MariaDB VARCHAR(256)
// without breaking UTF-8 or colliding on long prefixes.
func capObjectName(name string) string {
	runes := []rune(name)
	if len(runes) <= maxObjectNameRunes {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	hashSuffix := ":" + hex.EncodeToString(sum[:8]) // 17 chars
	return string(runes[:maxObjectNameRunes-len(hashSuffix)]) + hashSuffix
}

func isCharType(dt string) bool {
	switch dt {
	case "VARCHAR2", "CHAR", "NVARCHAR2", "NCHAR":
		return true
	default:
		return false
	}
}

func normalizeNoToEmpty(v string) string {
	u := strings.ToUpper(strings.TrimSpace(v))
	if u == "NO" || u == "N" {
		return ""
	}
	return u
}

func normalizeDisabledToEmpty(v string) string {
	u := strings.ToUpper(strings.TrimSpace(v))
	if u == "DISABLED" {
		return ""
	}
	return u
}
