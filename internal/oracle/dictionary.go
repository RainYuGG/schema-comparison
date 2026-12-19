package oracle

// Each query reads one owner using bind variables. LONG expressions are
// selected verbatim, never converted to VARCHAR2. Rows for a multi-column
// object must be adjacent and ordered by position.
type dictionaryQuery struct {
	kind, query string
}

var dictionary = []dictionaryQuery{
	{"OWNER", `SELECT username obj_name, 'YES' present
 FROM sys.dba_users WHERE username=:1`},
	{"TABLE", `SELECT table_name obj_name, temporary, duration, iot_type, cluster_name,
 external, read_only
 FROM sys.dba_tables
 WHERE owner=:1 AND nested='NO' AND secondary='N' AND (dropped IS NULL OR dropped='NO')
 AND (iot_type IS NULL OR iot_type='IOT')`},
	{"COLUMN", `SELECT c.table_name parent_name, c.column_name obj_name, c.column_id column_position,
 c.data_type, c.data_type_owner, c.data_precision "PRECISION", c.data_scale "SCALE",
 CASE WHEN c.char_used='C' THEN c.char_length ELSE c.data_length END "LENGTH",
 c.char_used, c.nullable, c.hidden_column invisible, c.virtual_column, c.default_on_null,
 c.identity_column, i.generation_type, i.identity_options, c.data_default "DEFAULT"
 FROM sys.dba_tab_cols c LEFT JOIN sys.dba_tab_identity_cols i
 ON i.owner=c.owner AND i.table_name=c.table_name AND i.column_name=c.column_name
 WHERE c.owner=:1 AND c.user_generated='YES'`},
	{"CONSTRAINT", `SELECT c.table_name parent_name, c.constraint_name obj_name, c.generated is_generated,
 c.constraint_type, c.status, c.validated, c.deferrable, c.deferred, c.rely,
 r.owner referenced_owner, r.table_name referenced_table, c.delete_rule,
 cc.position pos, cc.column_name "COLUMN", rc.column_name referenced_column, c.search_condition "CONDITION"
 FROM sys.dba_constraints c
 LEFT JOIN sys.dba_cons_columns cc ON cc.owner=c.owner AND cc.constraint_name=c.constraint_name AND cc.table_name=c.table_name
 LEFT JOIN sys.dba_constraints r ON r.owner=c.r_owner AND r.constraint_name=c.r_constraint_name
 LEFT JOIN sys.dba_cons_columns rc ON rc.owner=r.owner AND rc.constraint_name=r.constraint_name AND rc.table_name=r.table_name AND rc.position=cc.position
 WHERE c.owner=:1 AND c.constraint_type IN ('P','U','R','C')
 ORDER BY c.table_name,c.status,c.validated,c.rely,c.deferred,c.deferrable,c.constraint_name,cc.position`},
	{"INDEX", `SELECT i.table_name parent_name, i.index_name obj_name, i.owner index_owner,
 i.generated is_generated, i.index_type, i.uniqueness, i.visibility, i.ityp_owner, i.ityp_name,
 c.column_position pos, c.column_name "COLUMN", c.descend, e.column_expression "EXPRESSION"
 FROM sys.dba_indexes i
 LEFT JOIN sys.dba_ind_columns c ON c.index_owner=i.owner AND c.index_name=i.index_name AND c.table_owner=i.table_owner AND c.table_name=i.table_name
 LEFT JOIN sys.dba_ind_expressions e ON e.index_owner=i.owner AND e.index_name=i.index_name AND e.column_position=c.column_position
 WHERE i.table_owner=:1 AND i.index_type NOT IN ('LOB','IOT - TOP') AND i.secondary='N'
 ORDER BY i.table_name,i.owner,i.visibility,i.index_name,c.column_position`},
	{"SYNONYM", `SELECT owner obj_owner, synonym_name obj_name, table_owner, table_name, db_link
 FROM sys.dba_synonyms WHERE owner=:1 OR (owner='PUBLIC' AND table_owner=:2)`},
	{"GRANT", `SELECT table_name obj_name, type object_type, grantor, grantee, privilege, grantable, hierarchy
 FROM sys.dba_tab_privs WHERE owner=:1`},
}
