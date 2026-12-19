package model

import "time"

// ObjectType identifies one of the 9 Oracle 19c object categories compared in v1.
type ObjectType string

const (
	ObjTable          ObjectType = "TABLE"
	ObjTablePartition ObjectType = "TABLE_PARTITION"
	ObjIndex          ObjectType = "INDEX"
	ObjSynonym        ObjectType = "SYNONYM"
	ObjTabPriv        ObjectType = "TAB_PRIV"
	ObjView           ObjectType = "VIEW"
	ObjSequence       ObjectType = "SEQUENCE"
	ObjTrigger        ObjectType = "TRIGGER"
	ObjPLSQL          ObjectType = "PLSQL"
)

// AllObjectTypes lists every supported ObjectType in stable display order.
var AllObjectTypes = []ObjectType{
	ObjTable,
	ObjTablePartition,
	ObjIndex,
	ObjSynonym,
	ObjTabPriv,
	ObjView,
	ObjSequence,
	ObjTrigger,
	ObjPLSQL,
}

// ObjectKey uniquely identifies a logical schema object across all compared databases.
type ObjectKey struct {
	Type         ObjectType `json:"type"`
	LogicalOwner string     `json:"logical_owner"`
	Name         string     `json:"name"`
}

// DiffStatus classifies an object's N-way comparison state.
type DiffStatus string

const (
	StatusMatch          DiffStatus = "MATCH"
	StatusMissing        DiffStatus = "MISSING"
	StatusExtra          DiffStatus = "EXTRA"
	StatusDiff           DiffStatus = "DIFF"
	StatusMissingAndDiff DiffStatus = "MISSING_AND_DIFF"
)

// DiffAction classifies a granular attribute or item discrepancy.
type DiffAction string

const (
	ActionMissing  DiffAction = "MISSING"
	ActionExtra    DiffAction = "EXTRA"
	ActionMismatch DiffAction = "MISMATCH"
)

// RunStatus represents the execution state of a snapshot run or per-DB extraction.
type RunStatus string

const (
	RunRunning RunStatus = "RUNNING"
	RunSuccess RunStatus = "SUCCESS"
	RunPartial RunStatus = "PARTIAL"
	RunFailed  RunStatus = "FAILED"
)

// BaselineMode controls how the reference variant is selected during comparison.
type BaselineMode string

const (
	BaselineMajority BaselineMode = "MAJORITY"
	BaselineFixedDB  BaselineMode = "FIXED_DB"
)

// RawDBSnapshot holds raw Oracle 19c dictionary rows extracted from a single DB.
type RawDBSnapshot struct {
	DBName          string
	Owners          map[string]string // actual_owner -> logical_owner
	Tables          []RawTable
	TablePartitions []RawTablePartitions
	Indexes         []RawIndex
	Synonyms        []RawSynonym
	TabPrivs        []RawTabPriv
	Views           []RawView
	Sequences       []RawSequence
	Triggers        []RawTrigger
	PLSQLs          []RawPLSQL
}

// RawTable holds DBA_TABLES + DBA_TAB_COLS + DBA_CONSTRAINTS + DBA_PART_TABLES metadata.
type RawTable struct {
	Owner           string
	TableName       string
	TablespaceName  string
	Temporary       string
	Duration        string
	Partitioned     string
	IOTType         string
	ReadOnly        string
	Columns         []RawTableColumn
	Constraints     []RawConstraint
	PartitionPolicy *RawPartitionPolicy
}

// RawTableColumn holds Oracle 19c DBA_TAB_COLS attributes.
type RawTableColumn struct {
	ColumnName     string
	ColumnID       int
	DataType       string
	DataTypeOwner  string
	CharUsed       string
	CharLength     int
	DataLength     int
	DataPrecision  *int
	DataScale      *int
	Nullable       string
	DataDefault    string
	VirtualColumn  string
	IdentityColumn string
	DefaultOnNull  string
}

// RawConstraint holds Oracle 19c DBA_CONSTRAINTS + DBA_CONS_COLUMNS attributes.
type RawConstraint struct {
	ConstraintName  string
	ConstraintType  string // P, U, R, C
	Generated       string // USER NAME, GENERATED NAME
	Status          string // ENABLED, DISABLED
	DeleteRule      string
	ROwner          string
	RConstraintName string
	RTableName      string
	RColumns        []string
	SearchCondition string
	Columns         []string // ordered by POSITION
}

// RawPartitionPolicy holds DBA_PART_TABLES/DBA_PART_INDEXES strategy + key columns.
type RawPartitionPolicy struct {
	PartitioningType    string
	SubpartitioningType string
	Interval            string
	Autolist            string
	Locality            string // INDEX only: LOCAL / GLOBAL
	Alignment           string // INDEX only: PREFIXED / NON_PREFIXED
	PartKeyColumns      []string
	SubpartKeyColumns   []string
}

// RawTablePartitions holds all DBA_TAB_PARTITIONS and DBA_TAB_SUBPARTITIONS for one table.
type RawTablePartitions struct {
	Owner            string
	TableName        string
	PartitioningType string
	Partitions       []RawPartition
}

// RawPartition holds a single partition and its optional subpartitions.
type RawPartition struct {
	PartitionName     string
	HighValue         string
	PartitionPosition int
	SubpartitionCount int
	Subpartitions     []RawSubpartition
}

// RawSubpartition holds a single subpartition entry.
type RawSubpartition struct {
	SubpartitionName     string
	HighValue            string
	SubpartitionPosition int
}

// RawIndex holds DBA_INDEXES + DBA_IND_COLUMNS + DBA_IND_EXPRESSIONS + DBA_PART_INDEXES metadata.
type RawIndex struct {
	Owner           string
	IndexName       string
	TableOwner      string
	TableName       string
	TablespaceName  string
	IndexType       string
	Uniqueness      string
	Compression     string
	PrefixLength    *int
	Partitioned     string
	Visibility      string
	Status          string
	Generated       string // Y / N
	Columns         []RawIndexColumn
	PartitionPolicy *RawPartitionPolicy
}

// RawIndexColumn holds an ordered index column or resolved expression.
type RawIndexColumn struct {
	Position   int
	ColumnName string
	Descend    string
	Expression string // populated from DBA_IND_EXPRESSIONS for SYS_NC* / function-based indexes
}

// RawSynonym holds DBA_SYNONYMS metadata.
type RawSynonym struct {
	Owner       string
	SynonymName string
	TableOwner  string
	TableName   string
	DBLink      string
}

// RawTabPriv holds a single DBA_TAB_PRIVS grant row (Oracle 19c includes Type).
type RawTabPriv struct {
	Owner      string
	TableName  string
	ObjectType string // DBA_TAB_PRIVS.TYPE (19c)
	Grantee    string
	Privilege  string
	Grantable  string
	Hierarchy  string
	Common     string
}

// RawView holds DBA_VIEWS + DBA_OBJECTS.STATUS metadata.
type RawView struct {
	Owner    string
	ViewName string
	ReadOnly string
	Status   string
	Text     string
}

// RawSequence holds Oracle 19c DBA_SEQUENCES structural metadata (excluding LAST_NUMBER).
type RawSequence struct {
	Owner        string
	SequenceName string
	MinValue     string
	MaxValue     string
	IncrementBy  string
	CycleFlag    string
	OrderFlag    string
	CacheSize    string
	ScaleFlag    string
	ExtendFlag   string
	SessionFlag  string
	KeepValue    string
}

// RawTrigger holds DBA_TRIGGERS metadata.
type RawTrigger struct {
	Owner            string
	TriggerName      string
	TriggerType      string
	TriggeringEvent  string
	TableOwner       string
	BaseObjectType   string
	TableName        string
	ColumnName       string
	ReferencingNames string
	WhenClause       string
	Status           string
	Description      string
	TriggerBody      string
}

// RawPLSQL holds DBA_OBJECTS + ordered DBA_SOURCE lines for one PL/SQL unit.
type RawPLSQL struct {
	Owner      string
	ObjectType string // PROCEDURE, FUNCTION, PACKAGE, PACKAGE BODY, TYPE, TYPE BODY
	ObjectName string
	Status     string
	Source     string
}

// NormalizedObject represents a single canonicalized, fingerprinted schema object.
type NormalizedObject struct {
	DBName        string
	Key           ObjectKey
	ActualOwner   string
	Fingerprint   string
	CanonicalJSON []byte
	Parsed        any
	Ignored       bool
}

// DBRunResult tracks per-DB extraction health and timing.
type DBRunResult struct {
	DBName       string
	Status       RunStatus
	StartedAt    time.Time
	FinishedAt   time.Time
	DurationMs   int64
	ObjectCount  int
	ErrorMessage string
}

// DiffSummaryRow holds convergence counters for either db_name="ALL" or a single DB.
type DiffSummaryRow struct {
	ObjectType            ObjectType
	DBName                string
	TotalObjects          int
	MatchedObjects        int
	MissingObjects        int
	ExtraObjects          int
	DiffObjects           int
	MissingAndDiffObjects int
	DivergentObjects      int
	IgnoredObjects        int
}

// DiffObjectRow holds the N-way panoramic summary for one logical object.
type DiffObjectRow struct {
	Key            ObjectKey
	Status         DiffStatus
	VariantCount   int
	PresentDBCount int
	MissingDBCount int
	RefLabel       string
	MatrixSummary  string
	DiffBrief      string
}

// DiffObjectVariantRow records one DB's variant assignment for one logical object.
type DiffObjectVariantRow struct {
	Key          ObjectKey
	DBName       string
	ActualOwner  string
	VariantLabel string
	Fingerprint  string
	IsDivergent  bool
}

// DiffDetailRow records one actionable field-level or unified-diff discrepancy.
type DiffDetailRow struct {
	Key             ObjectKey
	DetailKind      string
	ItemName        string
	DiffAction      DiffAction
	RefLabel        string
	RefValue        string
	OtherLabel      string
	OtherValue      string
	AffectedDBCount int
	AffectedDBs     string // comma-separated without spaces for MariaDB FIND_IN_SET
}

// ComparisonResult bundles the full precomputed output of an N-way comparison.
type ComparisonResult struct {
	BaselineMode BaselineMode
	BaselineDB   string
	Summaries    []DiffSummaryRow
	Objects      []DiffObjectRow
	Variants     []DiffObjectVariantRow
	Details      []DiffDetailRow
}
