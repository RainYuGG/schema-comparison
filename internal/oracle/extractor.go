package oracle

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	go_ora "github.com/sijms/go-ora/v2"

	"github.com/RainYuGG/schema-comparison/internal/config"
	"github.com/RainYuGG/schema-comparison/internal/model"
)

// Extractor abstracts single-DB Oracle metadata extraction and connectivity verification.
type Extractor interface {
	Extract(ctx context.Context, dbCfg config.DBConfig, matcher *config.Matcher) (*model.RawDBSnapshot, error)
	TestConn(ctx context.Context, dbCfg config.DBConfig, matcher *config.Matcher) (*ConnCheckResult, error)
}

// ConnCheckResult reports connectivity, view permissions, and schema matches for one Oracle DB.
type ConnCheckResult struct {
	DBName         string
	Reachable      bool
	ResolvedOwners map[string]string
	MissingViews   []string
	Duration       time.Duration
	Err            error
}

// OpenerFunc opens a *sql.DB connection to one Oracle target.
type OpenerFunc func(dbCfg config.DBConfig, password string) (*sql.DB, error)

// OracleExtractor implements Extractor using pure-Go go-ora/v2 with MaxOpenConns=1.
type OracleExtractor struct {
	cfg    *config.Config
	logger *slog.Logger
	opener OpenerFunc
}

// NewOracleExtractor constructs an Extractor backed by go-ora/v2.
func NewOracleExtractor(cfg *config.Config, logger *slog.Logger) *OracleExtractor {
	e := &OracleExtractor{cfg: cfg, logger: logger}
	e.opener = e.openGoOra
	return e
}

// NewOracleExtractorWithOpener constructs an Extractor with a custom opener (for unit tests).
func NewOracleExtractorWithOpener(cfg *config.Config, logger *slog.Logger, opener OpenerFunc) *OracleExtractor {
	return &OracleExtractor{cfg: cfg, logger: logger, opener: opener}
}

func clampSeconds(d time.Duration) string {
	secs := int(d.Seconds())
	if d > 0 && secs < 1 {
		secs = 1
	}
	return strconv.Itoa(secs)
}

func (e *OracleExtractor) buildGoOraURLOptions(dbCfg config.DBConfig) map[string]string {
	urlOpts := map[string]string{}
	if e.cfg.OracleDefaults.ConnectTimeout > 0 {
		urlOpts["CONNECT TIMEOUT"] = clampSeconds(e.cfg.OracleDefaults.ConnectTimeout)
	}
	if e.cfg.OracleDefaults.QueryTimeout > 0 {
		urlOpts["TIMEOUT"] = clampSeconds(e.cfg.OracleDefaults.QueryTimeout)
	}
	if e.cfg.ResolveDBTLS(dbCfg) {
		urlOpts["SSL"] = "enable"
	}
	return urlOpts
}

func (e *OracleExtractor) openGoOra(dbCfg config.DBConfig, password string) (*sql.DB, error) {
	urlOpts := e.buildGoOraURLOptions(dbCfg)
	dsn := go_ora.BuildUrl(
		dbCfg.Host,
		e.cfg.ResolveDBPort(dbCfg),
		dbCfg.ServiceName,
		e.cfg.ResolveDBUser(dbCfg),
		password,
		urlOpts,
	)
	return sql.Open("oracle", dsn)
}

func (e *OracleExtractor) openConn(dbCfg config.DBConfig) (*sql.DB, error) {
	pass, err := e.cfg.ResolveDBPassword(dbCfg)
	if err != nil {
		return nil, err
	}
	db, err := e.opener(dbCfg, pass)
	if err != nil {
		return nil, fmt.Errorf("open oracle %q: %w", dbCfg.Name, err)
	}
	// Strictly 1 connection per online Oracle DB to minimize production footprint.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(5 * time.Minute)
	return db, nil
}

func (e *OracleExtractor) queryCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := e.cfg.OracleDefaults.QueryTimeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	return context.WithTimeout(ctx, timeout)
}

// TestConn verifies connectivity, checks SELECT permission on all 21 RequiredDBAViews,
// and lists which actual owners match the configured schema rules.
func (e *OracleExtractor) TestConn(ctx context.Context, dbCfg config.DBConfig, matcher *config.Matcher) (*ConnCheckResult, error) {
	start := time.Now()
	res := &ConnCheckResult{DBName: dbCfg.Name}

	db, err := e.openConn(dbCfg)
	if err != nil {
		res.Err = err
		res.Duration = time.Since(start)
		return res, nil
	}
	defer db.Close()

	pingCtx, cancel := context.WithTimeout(ctx, e.cfg.OracleDefaults.ConnectTimeout)
	err = db.PingContext(pingCtx)
	cancel()
	if err != nil {
		res.Err = fmt.Errorf("ping %q: %w", dbCfg.Name, err)
		res.Duration = time.Since(start)
		return res, nil
	}
	res.Reachable = true

	var canReadUsers bool
	for _, view := range RequiredDBAViews {
		qCtx, qCancel := e.queryCtx(ctx)
		rows, qErr := db.QueryContext(qCtx, "SELECT 1 FROM "+view+" WHERE ROWNUM = 1")
		if qErr != nil {
			res.MissingViews = append(res.MissingViews, view)
		} else {
			_ = rows.Close()
			if view == "DBA_USERS" {
				canReadUsers = true
			}
		}
		qCancel()
	}

	if canReadUsers {
		users, uErr := e.fetchUsers(ctx, db)
		if uErr != nil {
			res.Err = uErr
		} else {
			res.ResolvedOwners = matcher.ResolveOwners(dbCfg, users)
		}
	}
	res.Duration = time.Since(start)
	return res, nil
}

// Extract retrieves all 9 Oracle 19c object categories for matched owners on one DB.
func (e *OracleExtractor) Extract(ctx context.Context, dbCfg config.DBConfig, matcher *config.Matcher) (*model.RawDBSnapshot, error) {
	db, err := e.openConn(dbCfg)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	users, err := e.fetchUsers(ctx, db)
	if err != nil {
		return nil, fmt.Errorf("db %q DBA_USERS: %w", dbCfg.Name, err)
	}
	ownerMap := matcher.ResolveOwners(dbCfg, users)
	owners := sortedMapKeys(ownerMap)
	snap := &model.RawDBSnapshot{
		DBName: dbCfg.Name,
		Owners: ownerMap,
	}
	if len(owners) == 0 {
		return snap, nil
	}

	args := ownersArgs(owners)
	n := len(owners)

	tables, err := e.fetchTables(ctx, db, n, args)
	if err != nil {
		return nil, fmt.Errorf("db %q tables: %w", dbCfg.Name, err)
	}
	partPolicies, tablePartTypes, err := e.fetchPartitionPolicies(ctx, db, n, args)
	if err != nil {
		return nil, fmt.Errorf("db %q partition policies: %w", dbCfg.Name, err)
	}
	for i := range tables {
		if pp, ok := partPolicies[partKey{objType: "TABLE", owner: tables[i].Owner, name: tables[i].TableName}]; ok {
			cp := pp
			tables[i].PartitionPolicy = &cp
		}
	}
	snap.Tables = tables

	snap.TablePartitions, err = e.fetchTablePartitions(ctx, db, n, args, tablePartTypes)
	if err != nil {
		return nil, fmt.Errorf("db %q table partitions: %w", dbCfg.Name, err)
	}

	snap.Indexes, err = e.fetchIndexes(ctx, db, n, args, partPolicies)
	if err != nil {
		return nil, fmt.Errorf("db %q indexes: %w", dbCfg.Name, err)
	}

	snap.Synonyms, err = e.fetchSynonyms(ctx, db, owners)
	if err != nil {
		return nil, fmt.Errorf("db %q synonyms: %w", dbCfg.Name, err)
	}

	snap.TabPrivs, err = e.fetchTabPrivs(ctx, db, n, args)
	if err != nil {
		return nil, fmt.Errorf("db %q tab_privs: %w", dbCfg.Name, err)
	}

	snap.Views, err = e.fetchViews(ctx, db, n, args)
	if err != nil {
		return nil, fmt.Errorf("db %q views: %w", dbCfg.Name, err)
	}

	snap.Sequences, err = e.fetchSequences(ctx, db, n, args)
	if err != nil {
		return nil, fmt.Errorf("db %q sequences: %w", dbCfg.Name, err)
	}

	snap.Triggers, err = e.fetchTriggers(ctx, db, n, args)
	if err != nil {
		return nil, fmt.Errorf("db %q triggers: %w", dbCfg.Name, err)
	}

	snap.PLSQLs, err = e.fetchPLSQLs(ctx, db, n, args)
	if err != nil {
		return nil, fmt.Errorf("db %q plsql: %w", dbCfg.Name, err)
	}

	return snap, nil
}

type ownerObjKey struct {
	owner string
	name  string
}

type partKey struct {
	objType string
	owner   string
	name    string
}

func wrapQueryErr(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("%w (%v)", ctxErr, err)
	}
	return err
}

func (e *OracleExtractor) fetchUsers(ctx context.Context, db *sql.DB) ([]string, error) {
	qCtx, cancel := e.queryCtx(ctx)
	defer cancel()
	rows, err := db.QueryContext(qCtx, queryUsersSQL)
	if err != nil {
		return nil, wrapQueryErr(qCtx, err)
	}
	defer rows.Close()
	var users []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, wrapQueryErr(qCtx, rows.Err())
}

func (e *OracleExtractor) fetchTables(ctx context.Context, db *sql.DB, n int, args []any) ([]model.RawTable, error) {
	tableMap := make(map[ownerObjKey]int)
	var tables []model.RawTable

	// DBA_TABLES
	{
		qCtx, cancel := e.queryCtx(ctx)
		rows, err := db.QueryContext(qCtx, queryTablesSQL(n), args...)
		if err != nil {
			cancel()
			return nil, err
		}
		for rows.Next() {
			var t model.RawTable
			var ts, dur, iot sql.NullString
			if err := rows.Scan(&t.Owner, &t.TableName, &ts, &t.Temporary, &dur, &t.Partitioned, &iot, &t.ReadOnly); err != nil {
				rows.Close()
				cancel()
				return nil, err
			}
			t.TablespaceName = ts.String
			t.Duration = dur.String
			t.IOTType = iot.String
			tableMap[ownerObjKey{owner: t.Owner, name: t.TableName}] = len(tables)
			tables = append(tables, t)
		}
		err = rows.Err()
		rows.Close()
		cancel()
		if err != nil {
			return nil, err
		}
	}

	// DBA_TAB_COLS
	{
		qCtx, cancel := e.queryCtx(ctx)
		rows, err := db.QueryContext(qCtx, queryTabColsSQL(n), args...)
		if err != nil {
			cancel()
			return nil, err
		}
		for rows.Next() {
			var owner, tbl string
			var col model.RawTableColumn
			var colID, charLen, dataLen, prec, scale sql.NullInt64
			var dtOwner, charUsed, dataDef, virt, ident, defNull sql.NullString
			if err := rows.Scan(
				&owner, &tbl, &col.ColumnName, &colID, &col.DataType, &dtOwner,
				&charUsed, &charLen, &dataLen, &prec, &scale,
				&col.Nullable, &dataDef, &virt, &ident, &defNull,
			); err != nil {
				rows.Close()
				cancel()
				return nil, err
			}
			idx, ok := tableMap[ownerObjKey{owner: owner, name: tbl}]
			if !ok {
				continue
			}
			col.ColumnID = int(colID.Int64)
			col.DataTypeOwner = dtOwner.String
			col.CharUsed = charUsed.String
			col.CharLength = int(charLen.Int64)
			col.DataLength = int(dataLen.Int64)
			if prec.Valid {
				v := int(prec.Int64)
				col.DataPrecision = &v
			}
			if scale.Valid {
				v := int(scale.Int64)
				col.DataScale = &v
			}
			col.DataDefault = dataDef.String
			col.VirtualColumn = virt.String
			col.IdentityColumn = ident.String
			col.DefaultOnNull = defNull.String
			tables[idx].Columns = append(tables[idx].Columns, col)
		}
		err = rows.Err()
		rows.Close()
		cancel()
		if err != nil {
			return nil, err
		}
	}

	// DBA_CONSTRAINTS + DBA_CONS_COLUMNS
	type consRef struct {
		tableIdx int
		consIdx  int
		table    string
	}
	consLookup := make(map[ownerObjKey]consRef)
	{
		qCtx, cancel := e.queryCtx(ctx)
		rows, err := db.QueryContext(qCtx, queryConstraintsSQL(n), args...)
		if err != nil {
			cancel()
			return nil, err
		}
		for rows.Next() {
			var owner, tbl string
			var c model.RawConstraint
			var delRule, rOwner, rCons, searchCond sql.NullString
			if err := rows.Scan(
				&owner, &tbl, &c.ConstraintName, &c.ConstraintType, &c.Generated,
				&c.Status, &delRule, &rOwner, &rCons, &searchCond,
			); err != nil {
				rows.Close()
				cancel()
				return nil, err
			}
			idx, ok := tableMap[ownerObjKey{owner: owner, name: tbl}]
			if !ok {
				continue
			}
			c.DeleteRule = delRule.String
			c.ROwner = rOwner.String
			c.RConstraintName = rCons.String
			c.SearchCondition = searchCond.String
			consIdx := len(tables[idx].Constraints)
			tables[idx].Constraints = append(tables[idx].Constraints, c)
			consLookup[ownerObjKey{owner: owner, name: c.ConstraintName}] = consRef{
				tableIdx: idx, consIdx: consIdx, table: tbl,
			}
		}
		err = rows.Err()
		rows.Close()
		cancel()
		if err != nil {
			return nil, err
		}
	}

	// DBA_CONS_COLUMNS
	{
		qCtx, cancel := e.queryCtx(ctx)
		rows, err := db.QueryContext(qCtx, queryConsColumnsSQL(n), args...)
		if err != nil {
			cancel()
			return nil, err
		}
		for rows.Next() {
			var owner, tbl, consName, colName string
			var pos sql.NullInt64
			if err := rows.Scan(&owner, &tbl, &consName, &colName, &pos); err != nil {
				rows.Close()
				cancel()
				return nil, err
			}
			if ref, ok := consLookup[ownerObjKey{owner: owner, name: consName}]; ok {
				tables[ref.tableIdx].Constraints[ref.consIdx].Columns = append(
					tables[ref.tableIdx].Constraints[ref.consIdx].Columns, colName,
				)
			}
		}
		err = rows.Err()
		rows.Close()
		cancel()
		if err != nil {
			return nil, err
		}
	}

	// Resolve in-scope FK R_TABLE_NAME and R_COLUMNS in memory.
	for i := range tables {
		for j := range tables[i].Constraints {
			c := &tables[i].Constraints[j]
			if c.ConstraintType != "R" || c.RConstraintName == "" {
				continue
			}
			if ref, ok := consLookup[ownerObjKey{owner: c.ROwner, name: c.RConstraintName}]; ok {
				c.RTableName = ref.table
				parentCols := tables[ref.tableIdx].Constraints[ref.consIdx].Columns
				c.RColumns = append([]string(nil), parentCols...)
			}
		}
	}

	return tables, nil
}

func (e *OracleExtractor) fetchPartitionPolicies(ctx context.Context, db *sql.DB, n int, args []any) (map[partKey]model.RawPartitionPolicy, map[ownerObjKey]string, error) {
	policies := make(map[partKey]model.RawPartitionPolicy)
	tablePartTypes := make(map[ownerObjKey]string)

	// DBA_PART_TABLES
	{
		qCtx, cancel := e.queryCtx(ctx)
		rows, err := db.QueryContext(qCtx, queryPartTablesSQL(n), args...)
		if err != nil {
			cancel()
			return nil, nil, err
		}
		for rows.Next() {
			var owner, name, pType, spType string
			var interval, autolist sql.NullString
			if err := rows.Scan(&owner, &name, &pType, &spType, &interval, &autolist); err != nil {
				rows.Close()
				cancel()
				return nil, nil, err
			}
			policies[partKey{objType: "TABLE", owner: owner, name: name}] = model.RawPartitionPolicy{
				PartitioningType:    pType,
				SubpartitioningType: spType,
				Interval:            interval.String,
				Autolist:            autolist.String,
			}
			tablePartTypes[ownerObjKey{owner: owner, name: name}] = pType
		}
		err = rows.Err()
		rows.Close()
		cancel()
		if err != nil {
			return nil, nil, err
		}
	}

	// DBA_PART_KEY_COLUMNS
	{
		qCtx, cancel := e.queryCtx(ctx)
		rows, err := db.QueryContext(qCtx, queryPartKeyColsSQL(n), args...)
		if err != nil {
			cancel()
			return nil, nil, err
		}
		for rows.Next() {
			var owner, name, objType, colName string
			var pos int
			if err := rows.Scan(&owner, &name, &objType, &colName, &pos); err != nil {
				rows.Close()
				cancel()
				return nil, nil, err
			}
			k := partKey{objType: strings.TrimSpace(objType), owner: owner, name: name}
			pp := policies[k]
			pp.PartKeyColumns = append(pp.PartKeyColumns, colName)
			policies[k] = pp
		}
		err = rows.Err()
		rows.Close()
		cancel()
		if err != nil {
			return nil, nil, err
		}
	}

	// DBA_SUBPART_KEY_COLUMNS
	{
		qCtx, cancel := e.queryCtx(ctx)
		rows, err := db.QueryContext(qCtx, querySubpartKeyColsSQL(n), args...)
		if err != nil {
			cancel()
			return nil, nil, err
		}
		for rows.Next() {
			var owner, name, objType, colName string
			var pos int
			if err := rows.Scan(&owner, &name, &objType, &colName, &pos); err != nil {
				rows.Close()
				cancel()
				return nil, nil, err
			}
			k := partKey{objType: strings.TrimSpace(objType), owner: owner, name: name}
			pp := policies[k]
			pp.SubpartKeyColumns = append(pp.SubpartKeyColumns, colName)
			policies[k] = pp
		}
		err = rows.Err()
		rows.Close()
		cancel()
		if err != nil {
			return nil, nil, err
		}
	}

	return policies, tablePartTypes, nil
}

func (e *OracleExtractor) fetchTablePartitions(ctx context.Context, db *sql.DB, n int, args []any, tablePartTypes map[ownerObjKey]string) ([]model.RawTablePartitions, error) {
	var result []model.RawTablePartitions
	tblIdx := make(map[ownerObjKey]int)
	type partLookupKey struct {
		owner string
		table string
		part  string
	}
	partIdx := make(map[partLookupKey][2]int)

	// DBA_TAB_PARTITIONS
	{
		qCtx, cancel := e.queryCtx(ctx)
		rows, err := db.QueryContext(qCtx, queryTabPartitionsSQL(n), args...)
		if err != nil {
			cancel()
			return nil, err
		}
		for rows.Next() {
			var owner, tbl, partName string
			var highVal sql.NullString
			var pos, subCount int
			if err := rows.Scan(&owner, &tbl, &partName, &highVal, &pos, &subCount); err != nil {
				rows.Close()
				cancel()
				return nil, err
			}
			tk := ownerObjKey{owner: owner, name: tbl}
			ti, ok := tblIdx[tk]
			if !ok {
				ti = len(result)
				tblIdx[tk] = ti
				result = append(result, model.RawTablePartitions{
					Owner:            owner,
					TableName:        tbl,
					PartitioningType: tablePartTypes[tk],
				})
			}
			pi := len(result[ti].Partitions)
			result[ti].Partitions = append(result[ti].Partitions, model.RawPartition{
				PartitionName:     partName,
				HighValue:         highVal.String,
				PartitionPosition: pos,
				SubpartitionCount: subCount,
			})
			partIdx[partLookupKey{owner: owner, table: tbl, part: partName}] = [2]int{ti, pi}
		}
		err = rows.Err()
		rows.Close()
		cancel()
		if err != nil {
			return nil, err
		}
	}

	// DBA_TAB_SUBPARTITIONS
	{
		qCtx, cancel := e.queryCtx(ctx)
		rows, err := db.QueryContext(qCtx, queryTabSubpartitionsSQL(n), args...)
		if err != nil {
			cancel()
			return nil, err
		}
		for rows.Next() {
			var owner, tbl, partName, subpartName string
			var highVal sql.NullString
			var pos int
			if err := rows.Scan(&owner, &tbl, &partName, &subpartName, &highVal, &pos); err != nil {
				rows.Close()
				cancel()
				return nil, err
			}
			loc, ok := partIdx[partLookupKey{owner: owner, table: tbl, part: partName}]
			if !ok {
				continue
			}
			result[loc[0]].Partitions[loc[1]].Subpartitions = append(
				result[loc[0]].Partitions[loc[1]].Subpartitions,
				model.RawSubpartition{
					SubpartitionName:     subpartName,
					HighValue:            highVal.String,
					SubpartitionPosition: pos,
				},
			)
		}
		err = rows.Err()
		rows.Close()
		cancel()
		if err != nil {
			return nil, err
		}
	}

	return result, nil
}

func (e *OracleExtractor) fetchIndexes(ctx context.Context, db *sql.DB, n int, args []any, partPolicies map[partKey]model.RawPartitionPolicy) ([]model.RawIndex, error) {
	var indexes []model.RawIndex
	idxMap := make(map[ownerObjKey]int)

	// DBA_INDEXES
	{
		qCtx, cancel := e.queryCtx(ctx)
		rows, err := db.QueryContext(qCtx, queryIndexesSQL(n), args...)
		if err != nil {
			cancel()
			return nil, err
		}
		for rows.Next() {
			var ix model.RawIndex
			var ts, comp, vis, status, gen sql.NullString
			var prefixLen sql.NullInt64
			if err := rows.Scan(
				&ix.Owner, &ix.IndexName, &ix.TableOwner, &ix.TableName, &ts,
				&ix.IndexType, &ix.Uniqueness, &comp, &prefixLen, &ix.Partitioned,
				&vis, &status, &gen,
			); err != nil {
				rows.Close()
				cancel()
				return nil, err
			}
			ix.TablespaceName = ts.String
			ix.Compression = comp.String
			if prefixLen.Valid {
				v := int(prefixLen.Int64)
				ix.PrefixLength = &v
			}
			ix.Visibility = vis.String
			ix.Status = status.String
			ix.Generated = gen.String
			idxMap[ownerObjKey{owner: ix.Owner, name: ix.IndexName}] = len(indexes)
			indexes = append(indexes, ix)
		}
		err = rows.Err()
		rows.Close()
		cancel()
		if err != nil {
			return nil, err
		}
	}

	// DBA_IND_COLUMNS
	{
		qCtx, cancel := e.queryCtx(ctx)
		rows, err := db.QueryContext(qCtx, queryIndColumnsSQL(n), args...)
		if err != nil {
			cancel()
			return nil, err
		}
		for rows.Next() {
			var owner, name string
			var c model.RawIndexColumn
			if err := rows.Scan(&owner, &name, &c.Position, &c.ColumnName, &c.Descend); err != nil {
				rows.Close()
				cancel()
				return nil, err
			}
			if i, ok := idxMap[ownerObjKey{owner: owner, name: name}]; ok {
				indexes[i].Columns = append(indexes[i].Columns, c)
			}
		}
		err = rows.Err()
		rows.Close()
		cancel()
		if err != nil {
			return nil, err
		}
	}

	// DBA_IND_EXPRESSIONS
	{
		qCtx, cancel := e.queryCtx(ctx)
		rows, err := db.QueryContext(qCtx, queryIndExpressionsSQL(n), args...)
		if err != nil {
			cancel()
			return nil, err
		}
		for rows.Next() {
			var owner, name string
			var pos int
			var expr sql.NullString
			if err := rows.Scan(&owner, &name, &pos, &expr); err != nil {
				rows.Close()
				cancel()
				return nil, err
			}
			if i, ok := idxMap[ownerObjKey{owner: owner, name: name}]; ok {
				for j := range indexes[i].Columns {
					if indexes[i].Columns[j].Position == pos {
						indexes[i].Columns[j].Expression = expr.String
					}
				}
			}
		}
		err = rows.Err()
		rows.Close()
		cancel()
		if err != nil {
			return nil, err
		}
	}

	// DBA_PART_INDEXES
	{
		qCtx, cancel := e.queryCtx(ctx)
		rows, err := db.QueryContext(qCtx, queryPartIndexesSQL(n), args...)
		if err != nil {
			cancel()
			return nil, err
		}
		for rows.Next() {
			var owner, name, pType, spType, locality, alignment string
			var interval sql.NullString
			if err := rows.Scan(&owner, &name, &pType, &spType, &locality, &alignment, &interval); err != nil {
				rows.Close()
				cancel()
				return nil, err
			}
			if i, ok := idxMap[ownerObjKey{owner: owner, name: name}]; ok {
				existing := partPolicies[partKey{objType: "INDEX", owner: owner, name: name}]
				pp := model.RawPartitionPolicy{
					PartitioningType:    pType,
					SubpartitioningType: spType,
					Locality:            locality,
					Alignment:           alignment,
					Interval:            interval.String,
					PartKeyColumns:      existing.PartKeyColumns,
					SubpartKeyColumns:   existing.SubpartKeyColumns,
				}
				indexes[i].PartitionPolicy = &pp
			}
		}
		err = rows.Err()
		rows.Close()
		cancel()
		if err != nil {
			return nil, err
		}
	}

	return indexes, nil
}

func (e *OracleExtractor) fetchSynonyms(ctx context.Context, db *sql.DB, owners []string) ([]model.RawSynonym, error) {
	qCtx, cancel := e.queryCtx(ctx)
	defer cancel()
	args := make([]any, 0, len(owners)*2)
	for _, o := range owners {
		args = append(args, o)
	}
	for _, o := range owners {
		args = append(args, o)
	}
	rows, err := db.QueryContext(qCtx, querySynonymsSQL(len(owners)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.RawSynonym
	for rows.Next() {
		var s model.RawSynonym
		var tblOwner, dbLink sql.NullString
		if err := rows.Scan(&s.Owner, &s.SynonymName, &tblOwner, &s.TableName, &dbLink); err != nil {
			return nil, err
		}
		s.TableOwner = tblOwner.String
		s.DBLink = dbLink.String
		out = append(out, s)
	}
	return out, rows.Err()
}

func (e *OracleExtractor) fetchTabPrivs(ctx context.Context, db *sql.DB, n int, args []any) ([]model.RawTabPriv, error) {
	qCtx, cancel := e.queryCtx(ctx)
	defer cancel()
	rows, err := db.QueryContext(qCtx, queryTabPrivsSQL(n), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.RawTabPriv
	for rows.Next() {
		var p model.RawTabPriv
		var objType, grantable, hierarchy, common sql.NullString
		if err := rows.Scan(&p.Owner, &p.TableName, &objType, &p.Grantee, &p.Privilege, &grantable, &hierarchy, &common); err != nil {
			return nil, err
		}
		p.ObjectType = objType.String
		p.Grantable = grantable.String
		p.Hierarchy = hierarchy.String
		p.Common = common.String
		out = append(out, p)
	}
	return out, rows.Err()
}

func (e *OracleExtractor) fetchViews(ctx context.Context, db *sql.DB, n int, args []any) ([]model.RawView, error) {
	qCtx, cancel := e.queryCtx(ctx)
	defer cancel()
	rows, err := db.QueryContext(qCtx, queryViewsSQL(n), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.RawView
	for rows.Next() {
		var v model.RawView
		var ro, status, text sql.NullString
		if err := rows.Scan(&v.Owner, &v.ViewName, &ro, &status, &text); err != nil {
			return nil, err
		}
		v.ReadOnly = ro.String
		v.Status = status.String
		v.Text = text.String
		out = append(out, v)
	}
	return out, rows.Err()
}

func (e *OracleExtractor) fetchSequences(ctx context.Context, db *sql.DB, n int, args []any) ([]model.RawSequence, error) {
	qCtx, cancel := e.queryCtx(ctx)
	defer cancel()
	rows, err := db.QueryContext(qCtx, querySequencesSQL(n), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.RawSequence
	for rows.Next() {
		var s model.RawSequence
		var minV, maxV, inc, cache, scale, ext, sess, keep sql.NullString
		if err := rows.Scan(
			&s.Owner, &s.SequenceName, &minV, &maxV, &inc,
			&s.CycleFlag, &s.OrderFlag, &cache, &scale, &ext, &sess, &keep,
		); err != nil {
			return nil, err
		}
		s.MinValue = minV.String
		s.MaxValue = maxV.String
		s.IncrementBy = inc.String
		s.CacheSize = cache.String
		s.ScaleFlag = scale.String
		s.ExtendFlag = ext.String
		s.SessionFlag = sess.String
		s.KeepValue = keep.String
		out = append(out, s)
	}
	return out, rows.Err()
}

func (e *OracleExtractor) fetchTriggers(ctx context.Context, db *sql.DB, n int, args []any) ([]model.RawTrigger, error) {
	qCtx, cancel := e.queryCtx(ctx)
	defer cancel()
	rows, err := db.QueryContext(qCtx, queryTriggersSQL(n), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.RawTrigger
	for rows.Next() {
		var tr model.RawTrigger
		var colName, refNames, whenClause, desc, body sql.NullString
		if err := rows.Scan(
			&tr.Owner, &tr.TriggerName, &tr.TriggerType, &tr.TriggeringEvent, &tr.TableOwner,
			&tr.BaseObjectType, &tr.TableName, &colName, &refNames,
			&whenClause, &tr.Status, &desc, &body,
		); err != nil {
			return nil, err
		}
		tr.ColumnName = colName.String
		tr.ReferencingNames = refNames.String
		tr.WhenClause = whenClause.String
		tr.Description = desc.String
		tr.TriggerBody = body.String
		out = append(out, tr)
	}
	return out, rows.Err()
}

func (e *OracleExtractor) fetchPLSQLs(ctx context.Context, db *sql.DB, n int, args []any) ([]model.RawPLSQL, error) {
	type plsqlKey struct {
		owner   string
		objType string
		name    string
	}
	var out []model.RawPLSQL
	idxMap := make(map[plsqlKey]int)

	// DBA_OBJECTS
	{
		qCtx, cancel := e.queryCtx(ctx)
		rows, err := db.QueryContext(qCtx, queryPLSQLObjectsSQL(n), args...)
		if err != nil {
			cancel()
			return nil, err
		}
		for rows.Next() {
			var p model.RawPLSQL
			if err := rows.Scan(&p.Owner, &p.ObjectType, &p.ObjectName, &p.Status); err != nil {
				rows.Close()
				cancel()
				return nil, err
			}
			idxMap[plsqlKey{owner: p.Owner, objType: p.ObjectType, name: p.ObjectName}] = len(out)
			out = append(out, p)
		}
		err = rows.Err()
		rows.Close()
		cancel()
		if err != nil {
			return nil, err
		}
	}

	// DBA_SOURCE
	builders := make(map[plsqlKey]*strings.Builder, len(out))
	{
		qCtx, cancel := e.queryCtx(ctx)
		rows, err := db.QueryContext(qCtx, queryPLSQLSourceSQL(n), args...)
		if err != nil {
			cancel()
			return nil, err
		}
		for rows.Next() {
			var owner, objType, name string
			var line int
			var text sql.NullString
			if err := rows.Scan(&owner, &objType, &name, &line, &text); err != nil {
				rows.Close()
				cancel()
				return nil, err
			}
			k := plsqlKey{owner: owner, objType: objType, name: name}
			if _, ok := idxMap[k]; !ok {
				continue
			}
			b := builders[k]
			if b == nil {
				b = &strings.Builder{}
				builders[k] = b
			}
			b.WriteString(text.String)
		}
		err = rows.Err()
		rows.Close()
		cancel()
		if err != nil {
			return nil, err
		}
	}

	for k, idx := range idxMap {
		if b := builders[k]; b != nil {
			out[idx].Source = b.String()
		}
	}
	return out, nil
}

func sortedMapKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
