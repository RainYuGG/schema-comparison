package oracle

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/RainYuGG/schema-comparison/internal/config"
)

func testConfig(t *testing.T) (*config.Config, *config.Matcher) {
	t.Helper()
	t.Setenv("ORACLE_PASS", "secret")
	cfg := &config.Config{
		GroupName: "default",
		OracleDefaults: config.OracleDefaults{
			User:           "LOG_USER",
			PasswordEnv:    "ORACLE_PASS",
			Port:           1521,
			QueryTimeout:   5 * time.Second,
			ConnectTimeout: 5 * time.Second,
		},
		SchemaRules: []config.SchemaRule{
			{Pattern: `^CIM$`, LogicalOwner: "CIM"},
			{Pattern: `^F\d+(SAR)$`, LogicalOwner: "$1"},
		},
		DBs: []config.DBConfig{
			{Name: "F12", Host: "10.0.0.12", ServiceName: "F12PROD"},
		},
	}
	m, err := config.NewMatcher(cfg.SchemaRules, nil, nil)
	if err != nil {
		t.Fatalf("NewMatcher: %v", err)
	}
	return cfg, m
}

func TestOracleExtractorAllNineObjectTypes(t *testing.T) {
	cfg, matcher := testConfig(t)
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	// 1. DBA_USERS
	mock.ExpectQuery(`SELECT USERNAME FROM DBA_USERS`).
		WillReturnRows(sqlmock.NewRows([]string{"USERNAME"}).
			AddRow("SYS").AddRow("CIM").AddRow("F12SAR"))

	// Sorted owners will be ["CIM", "F12SAR"] -> positional binds :1, :2
	// 2. DBA_TABLES
	mock.ExpectQuery(`FROM DBA_TABLES WHERE OWNER IN \(:1, :2\)`).
		WithArgs("CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"OWNER", "TABLE_NAME", "TABLESPACE_NAME", "TEMPORARY", "DURATION", "PARTITIONED", "IOT_TYPE", "READ_ONLY",
		}).AddRow("F12SAR", "LOT", "USERS", "N", nil, "YES", nil, "NO").
			AddRow("CIM", "STEP", "USERS", "N", nil, "NO", nil, "NO"))

	// 3. DBA_TAB_COLS
	mock.ExpectQuery(`FROM DBA_TAB_COLS WHERE OWNER IN \(:1, :2\)`).
		WithArgs("CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"OWNER", "TABLE_NAME", "COLUMN_NAME", "COLUMN_ID", "DATA_TYPE", "DATA_TYPE_OWNER",
			"CHAR_USED", "CHAR_LENGTH", "DATA_LENGTH", "DATA_PRECISION", "DATA_SCALE",
			"NULLABLE", "DATA_DEFAULT", "VIRTUAL_COLUMN", "IDENTITY_COLUMN", "DEFAULT_ON_NULL",
		}).AddRow("F12SAR", "LOT", "ID", 1, "NUMBER", nil, nil, 0, 22, 18, 0, "N", nil, "NO", "YES", "YES").
			AddRow("F12SAR", "LOT", "STEP_ID", 2, "VARCHAR2", nil, "C", 32, 128, nil, nil, "N", "'INIT' ", "NO", "NO", "NO").
			AddRow("CIM", "STEP", "STEP_ID", 1, "VARCHAR2", nil, "C", 32, 128, nil, nil, "N", nil, "NO", "NO", "NO"))

	// 4. DBA_CONSTRAINTS
	mock.ExpectQuery(`FROM DBA_CONSTRAINTS WHERE OWNER IN \(:1, :2\)`).
		WithArgs("CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"OWNER", "TABLE_NAME", "CONSTRAINT_NAME", "CONSTRAINT_TYPE", "GENERATED",
			"STATUS", "DELETE_RULE", "R_OWNER", "R_CONSTRAINT_NAME", "SEARCH_CONDITION_VC",
		}).AddRow("CIM", "STEP", "PK_STEP", "P", "USER NAME", "ENABLED", nil, nil, nil, nil).
			AddRow("F12SAR", "LOT", "FK_LOT_STEP", "R", "USER NAME", "ENABLED", "NO ACTION", "CIM", "PK_STEP", nil))

	// 5. DBA_CONS_COLUMNS
	mock.ExpectQuery(`FROM DBA_CONS_COLUMNS WHERE OWNER IN \(:1, :2\)`).
		WithArgs("CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"OWNER", "TABLE_NAME", "CONSTRAINT_NAME", "COLUMN_NAME", "POSITION",
		}).AddRow("CIM", "STEP", "PK_STEP", "STEP_ID", 1).
			AddRow("F12SAR", "LOT", "FK_LOT_STEP", "STEP_ID", 1))

	// 6. DBA_PART_TABLES
	mock.ExpectQuery(`FROM DBA_PART_TABLES WHERE OWNER IN \(:1, :2\)`).
		WithArgs("CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"OWNER", "TABLE_NAME", "PARTITIONING_TYPE", "SUBPARTITIONING_TYPE", "INTERVAL", "AUTOLIST",
		}).AddRow("F12SAR", "LOT", "RANGE", "LIST", "NUMTOYMINTERVAL(1,'MONTH')", "NO"))

	// 7. DBA_PART_KEY_COLUMNS
	mock.ExpectQuery(`FROM DBA_PART_KEY_COLUMNS WHERE OWNER IN \(:1, :2\)`).
		WithArgs("CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"OWNER", "NAME", "OBJECT_TYPE", "COLUMN_NAME", "COLUMN_POSITION",
		}).AddRow("F12SAR", "LOT", "TABLE", "CREATED_AT", 1).
			AddRow("F12SAR", "IDX_LOT_DT", "INDEX", "CREATED_AT", 1))

	// 8. DBA_SUBPART_KEY_COLUMNS
	mock.ExpectQuery(`FROM DBA_SUBPART_KEY_COLUMNS WHERE OWNER IN \(:1, :2\)`).
		WithArgs("CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"OWNER", "NAME", "OBJECT_TYPE", "COLUMN_NAME", "COLUMN_POSITION",
		}).AddRow("F12SAR", "LOT", "TABLE", "FAB_CODE", 1))

	// 9. DBA_TAB_PARTITIONS
	mock.ExpectQuery(`FROM DBA_TAB_PARTITIONS WHERE TABLE_OWNER IN \(:1, :2\)`).
		WithArgs("CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"TABLE_OWNER", "TABLE_NAME", "PARTITION_NAME", "HIGH_VALUE", "PARTITION_POSITION", "SUBPARTITION_COUNT",
		}).AddRow("F12SAR", "LOT", "SYS_P104821", "TIMESTAMP' 2026-01-01 00:00:00'", 1, 1))

	// 10. DBA_TAB_SUBPARTITIONS
	mock.ExpectQuery(`FROM DBA_TAB_SUBPARTITIONS WHERE TABLE_OWNER IN \(:1, :2\)`).
		WithArgs("CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"TABLE_OWNER", "TABLE_NAME", "PARTITION_NAME", "SUBPARTITION_NAME", "HIGH_VALUE", "SUBPARTITION_POSITION",
		}).AddRow("F12SAR", "LOT", "SYS_P104821", "SYS_SUBP1", "'F12'", 1))

	// 11. DBA_INDEXES
	mock.ExpectQuery(`FROM DBA_INDEXES WHERE OWNER IN \(:1, :2\)`).
		WithArgs("CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"OWNER", "INDEX_NAME", "TABLE_OWNER", "TABLE_NAME", "TABLESPACE_NAME",
			"INDEX_TYPE", "UNIQUENESS", "COMPRESSION", "PREFIX_LENGTH", "PARTITIONED",
			"VISIBILITY", "STATUS", "GENERATED",
		}).AddRow("F12SAR", "IDX_LOT_DT", "F12SAR", "LOT", "INDX", "FUNCTION-BASED NORMAL", "NONUNIQUE", "DISABLED", nil, "YES", "VISIBLE", "VALID", "N"))

	// 12. DBA_IND_COLUMNS
	mock.ExpectQuery(`FROM DBA_IND_COLUMNS WHERE INDEX_OWNER IN \(:1, :2\)`).
		WithArgs("CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"INDEX_OWNER", "INDEX_NAME", "COLUMN_POSITION", "COLUMN_NAME", "DESCEND",
		}).AddRow("F12SAR", "IDX_LOT_DT", 1, "SYS_NC00003$", "ASC"))

	// 13. DBA_IND_EXPRESSIONS
	mock.ExpectQuery(`FROM DBA_IND_EXPRESSIONS WHERE INDEX_OWNER IN \(:1, :2\)`).
		WithArgs("CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"INDEX_OWNER", "INDEX_NAME", "COLUMN_POSITION", "COLUMN_EXPRESSION",
		}).AddRow("F12SAR", "IDX_LOT_DT", 1, `UPPER("STEP_ID")`))

	// 14. DBA_PART_INDEXES
	mock.ExpectQuery(`FROM DBA_PART_INDEXES WHERE OWNER IN \(:1, :2\)`).
		WithArgs("CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"OWNER", "INDEX_NAME", "PARTITIONING_TYPE", "SUBPARTITIONING_TYPE", "LOCALITY", "ALIGNMENT", "INTERVAL",
		}).AddRow("F12SAR", "IDX_LOT_DT", "RANGE", "NONE", "LOCAL", "PREFIXED", nil))

	// 15. DBA_SYNONYMS (private + PUBLIC targeting owners)
	mock.ExpectQuery(`FROM DBA_SYNONYMS WHERE OWNER IN \(:1, :2\) OR \(OWNER = 'PUBLIC' AND TABLE_OWNER IN \(:3, :4\)\)`).
		WithArgs("CIM", "F12SAR", "CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"OWNER", "SYNONYM_NAME", "TABLE_OWNER", "TABLE_NAME", "DB_LINK",
		}).AddRow("PUBLIC", "LOT_SYN", "F12SAR", "LOT", nil))

	// 16. DBA_TAB_PRIVS (19c TYPE included)
	mock.ExpectQuery(`FROM DBA_TAB_PRIVS WHERE OWNER IN \(:1, :2\)`).
		WithArgs("CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"OWNER", "TABLE_NAME", "TYPE", "GRANTEE", "PRIVILEGE", "GRANTABLE", "HIERARCHY", "COMMON",
		}).AddRow("CIM", "STEP", "TABLE", "F12SAR", "SELECT", "NO", "NO", "NO"))

	// 17. DBA_VIEWS
	mock.ExpectQuery(`FROM DBA_VIEWS v`).
		WithArgs("CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"OWNER", "VIEW_NAME", "READ_ONLY", "STATUS", "TEXT",
		}).AddRow("F12SAR", "V_LOT", "N", "VALID", "SELECT ID FROM F12SAR.LOT"))

	// 18. DBA_SEQUENCES (must NOT select LAST_NUMBER)
	mock.ExpectQuery(`FROM DBA_SEQUENCES WHERE SEQUENCE_OWNER IN \(:1, :2\)`).
		WithArgs("CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"SEQUENCE_OWNER", "SEQUENCE_NAME", "MIN_VALUE", "MAX_VALUE", "INCREMENT_BY",
			"CYCLE_FLAG", "ORDER_FLAG", "CACHE_SIZE", "SCALE_FLAG", "EXTEND_FLAG", "SESSION_FLAG", "KEEP_VALUE",
		}).AddRow("F12SAR", "SEQ_LOT", "1", "999999999", "1", "N", "N", "20", "N", "N", "N", "N"))

	// 19. DBA_TRIGGERS
	mock.ExpectQuery(`FROM DBA_TRIGGERS WHERE OWNER IN \(:1, :2\)`).
		WithArgs("CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"OWNER", "TRIGGER_NAME", "TRIGGER_TYPE", "TRIGGERING_EVENT", "TABLE_OWNER",
			"BASE_OBJECT_TYPE", "TABLE_NAME", "COLUMN_NAME", "REFERENCING_NAMES",
			"WHEN_CLAUSE", "STATUS", "DESCRIPTION", "TRIGGER_BODY",
		}).AddRow("F12SAR", "TRG_LOT_BI", "BEFORE EACH ROW", "INSERT", "F12SAR", "TABLE", "LOT", nil,
			"REFERENCING NEW AS NEW OLD AS OLD", nil, "ENABLED", `"F12SAR"."TRG_LOT_BI" BEFORE INSERT ON "F12SAR"."LOT"`, "BEGIN NULL; END;"))

	// 20. DBA_OBJECTS (PLSQL units)
	mock.ExpectQuery(`FROM DBA_OBJECTS WHERE OWNER IN \(:1, :2\)`).
		WithArgs("CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"OWNER", "OBJECT_TYPE", "OBJECT_NAME", "STATUS",
		}).AddRow("F12SAR", "PACKAGE BODY", "PKG_LOT", "VALID"))

	// 21. DBA_SOURCE
	mock.ExpectQuery(`FROM DBA_SOURCE WHERE OWNER IN \(:1, :2\)`).
		WithArgs("CIM", "F12SAR").
		WillReturnRows(sqlmock.NewRows([]string{
			"OWNER", "TYPE", "NAME", "LINE", "TEXT",
		}).AddRow("F12SAR", "PACKAGE BODY", "PKG_LOT", 1, "PACKAGE BODY PKG_LOT AS\n").
			AddRow("F12SAR", "PACKAGE BODY", "PKG_LOT", 2, "END PKG_LOT;\n"))

	// Ensure DBA_SEQUENCES query never references LAST_NUMBER
	if strings.Contains(strings.ToUpper(querySequencesSQL(2)), "LAST_NUMBER") {
		t.Fatalf("DBA_SEQUENCES query must not select volatile LAST_NUMBER")
	}

	ext := NewOracleExtractorWithOpener(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)),
		func(_ config.DBConfig, _ string) (*sql.DB, error) { return db, nil })

	snap, err := ext.Extract(context.Background(), cfg.DBs[0], matcher)
	if err != nil {
		t.Fatalf("Extract() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet sqlmock expectations: %v", err)
	}

	if !reflect.DeepEqual(snap.Owners, map[string]string{"CIM": "CIM", "F12SAR": "SAR"}) {
		t.Fatalf("snap.Owners = %v", snap.Owners)
	}
	if len(snap.Tables) != 2 || len(snap.TablePartitions) != 1 || len(snap.Indexes) != 1 ||
		len(snap.Synonyms) != 1 || len(snap.TabPrivs) != 1 || len(snap.Views) != 1 ||
		len(snap.Sequences) != 1 || len(snap.Triggers) != 1 || len(snap.PLSQLs) != 1 {
		t.Fatalf("unexpected object counts: T=%d TP=%d I=%d S=%d P=%d V=%d SEQ=%d TRG=%d PLSQL=%d",
			len(snap.Tables), len(snap.TablePartitions), len(snap.Indexes), len(snap.Synonyms),
			len(snap.TabPrivs), len(snap.Views), len(snap.Sequences), len(snap.Triggers), len(snap.PLSQLs))
	}

	// Verify FK R_TABLE_NAME and R_COLUMNS resolved cleanly from fetched constraints
	var lotTableFound bool
	for _, tbl := range snap.Tables {
		if tbl.TableName == "LOT" {
			lotTableFound = true
			if len(tbl.Constraints) != 1 || tbl.Constraints[0].RTableName != "STEP" ||
				!reflect.DeepEqual(tbl.Constraints[0].RColumns, []string{"STEP_ID"}) {
				t.Fatalf("LOT FK not resolved properly: %+v", tbl.Constraints)
			}
			if tbl.PartitionPolicy == nil || !reflect.DeepEqual(tbl.PartitionPolicy.PartKeyColumns, []string{"CREATED_AT"}) ||
				!reflect.DeepEqual(tbl.PartitionPolicy.SubpartKeyColumns, []string{"FAB_CODE"}) {
				t.Fatalf("LOT PartitionPolicy mismatch: %+v", tbl.PartitionPolicy)
			}
		}
	}
	if !lotTableFound {
		t.Fatalf("LOT table missing")
	}

	// Verify TABLE_PARTITION includes subpartitions
	if len(snap.TablePartitions[0].Partitions) != 1 || len(snap.TablePartitions[0].Partitions[0].Subpartitions) != 1 {
		t.Fatalf("TablePartitions subpartitions missing: %+v", snap.TablePartitions[0])
	}

	// Verify INDEX expression resolved onto column position 1
	if snap.Indexes[0].Columns[0].Expression != `UPPER("STEP_ID")` || snap.Indexes[0].PartitionPolicy == nil || snap.Indexes[0].PartitionPolicy.Locality != "LOCAL" {
		t.Fatalf("Index expression/partition mismatch: %+v", snap.Indexes[0])
	}

	// Verify PLSQL source concatenated in line order
	if snap.PLSQLs[0].Source != "PACKAGE BODY PKG_LOT AS\nEND PKG_LOT;\n" {
		t.Fatalf("PLSQL source = %q", snap.PLSQLs[0].Source)
	}
}

func TestOracleExtractorTestConnReportsMissingViews(t *testing.T) {
	cfg, matcher := testConfig(t)
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	if len(RequiredDBAViews) != 21 {
		t.Fatalf("len(RequiredDBAViews) = %d, want 21", len(RequiredDBAViews))
	}

	for _, view := range RequiredDBAViews {
		q := mock.ExpectQuery(`SELECT 1 FROM ` + view + ` WHERE ROWNUM = 1`)
		if view == "DBA_TAB_SUBPARTITIONS" {
			q.WillReturnError(errors.New("ORA-00942: table or view does not exist"))
		} else {
			q.WillReturnRows(sqlmock.NewRows([]string{"1"}).AddRow(1))
		}
	}
	mock.ExpectQuery(`SELECT USERNAME FROM DBA_USERS`).
		WillReturnRows(sqlmock.NewRows([]string{"USERNAME"}).AddRow("CIM").AddRow("F12SAR"))

	ext := NewOracleExtractorWithOpener(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)),
		func(_ config.DBConfig, _ string) (*sql.DB, error) { return db, nil })

	res, err := ext.TestConn(context.Background(), cfg.DBs[0], matcher)
	if err != nil {
		t.Fatalf("TestConn() unexpected error: %v", err)
	}
	if !res.Reachable {
		t.Fatalf("expected Reachable=true")
	}
	if !reflect.DeepEqual(res.MissingViews, []string{"DBA_TAB_SUBPARTITIONS"}) {
		t.Fatalf("MissingViews = %v, want [DBA_TAB_SUBPARTITIONS]", res.MissingViews)
	}
	if !reflect.DeepEqual(res.ResolvedOwners, map[string]string{"CIM": "CIM", "F12SAR": "SAR"}) {
		t.Fatalf("ResolvedOwners = %v", res.ResolvedOwners)
	}
}

func TestOracleExtractorEnforcesSingleConnectionAndTimeout(t *testing.T) {
	cfg, matcher := testConfig(t)
	cfg.OracleDefaults.QueryTimeout = 50 * time.Millisecond

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	var openedDB *sql.DB
	mock.ExpectQuery(`SELECT USERNAME FROM DBA_USERS`).
		WillDelayFor(300 * time.Millisecond).
		WillReturnRows(sqlmock.NewRows([]string{"USERNAME"}).AddRow("CIM"))

	ext := NewOracleExtractorWithOpener(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)),
		func(_ config.DBConfig, _ string) (*sql.DB, error) {
			openedDB = db
			return db, nil
		})

	_, err = ext.Extract(context.Background(), cfg.DBs[0], matcher)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got: %v", err)
	}
	if openedDB == nil {
		t.Fatalf("opener was not called")
	}
	if stats := openedDB.Stats(); stats.MaxOpenConnections != 1 {
		t.Fatalf("MaxOpenConnections = %d, want 1", stats.MaxOpenConnections)
	}
}

func TestBuildGoOraURLTimeouts(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.OracleDefaults.ConnectTimeout = 15 * time.Second
	cfg.OracleDefaults.QueryTimeout = 60 * time.Second
	ext := NewOracleExtractor(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))

	opts := ext.buildGoOraURLOptions(cfg.DBs[0])
	if opts["CONNECT TIMEOUT"] != "15" {
		t.Fatalf("CONNECT TIMEOUT = %q, want 15", opts["CONNECT TIMEOUT"])
	}
	if opts["TIMEOUT"] != "60" {
		t.Fatalf("TIMEOUT = %q, want 60", opts["TIMEOUT"])
	}

	// Sub-second non-zero durations clamp to "1" instead of "0" (which disables timeouts)
	cfg.OracleDefaults.ConnectTimeout = 500 * time.Millisecond
	cfg.OracleDefaults.QueryTimeout = 500 * time.Millisecond
	optsSmall := ext.buildGoOraURLOptions(cfg.DBs[0])
	if optsSmall["CONNECT TIMEOUT"] != "1" || optsSmall["TIMEOUT"] != "1" {
		t.Fatalf("sub-second clamp failed: %v", optsSmall)
	}
}

func TestQueriesExcludeRecycleBinTriggersAndSysPLSQL(t *testing.T) {
	trgSQL := strings.ToUpper(queryTriggersSQL(2))
	if !strings.Contains(trgSQL, "TABLE_NAME NOT LIKE 'BIN$") || !strings.Contains(trgSQL, "TRIGGER_NAME NOT LIKE 'BIN$") {
		t.Fatalf("queryTriggersSQL must exclude BIN$ recyclebin triggers: %s", trgSQL)
	}
	objSQL := strings.ToUpper(queryPLSQLObjectsSQL(2))
	srcSQL := strings.ToUpper(queryPLSQLSourceSQL(2))
	if !strings.Contains(objSQL, "SYS_PLSQL") || !strings.Contains(srcSQL, "SYS_PLSQL") {
		t.Fatalf("PLSQL queries must exclude SYS_PLSQL_* generated types")
	}
}
