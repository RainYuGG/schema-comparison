# Oracle 19c Multi-DB Schema Comparison (`schema-diff`)

A pure-Go (`CGO_ENABLED=0`, zero Oracle Instant Client) scheduled collector that extracts metadata from **40+ live Oracle 19c databases** via read-only `LOG` accounts, normalizes cross-fab schema aliases (e.g. `F12SAR`, `F17SAR`, `F18SAR`, `SAR` → `SAR`; `CIM` → `CIM`), precomputes N-way diffs into a deduplicated **MariaDB** report store, and ships both a ready-to-import **Grafana 10/11+** convergence dashboard and an embedded **Table-centric Tree Diff Web UI**.

## GUI Previews

### Grafana 10/11+ Convergence Dashboard (`grafana/oracle-schema-diff-dashboard.json`)

Tracks overall & per-DB burndown convergence curves across scheduled runs, 9-type KPI breakdown, N-way panoramic diff matrix, per-DB repair worklist (with real `actual_owner`), and 40+ DB collector health:

![Grafana 10/11+ Convergence Dashboard](docs/images/grafana-dashboard.jpg)

### Interactive Table-Centric Tree Diff UI (`schema-diff serve`)

Embedded read-only Web UI reading MariaDB (linked directly from Grafana tables via Data Links). Groups each table's Columns, Constraints, Partitions, Indexes, Triggers, Synonyms, and Privileges into a collapsible tree—identical items are collapsed by default while divergent items and PL/SQL unified diffs expand automatically:

![Oracle 19c Schema Diff Tree UI](docs/images/tree-diff-ui.jpg)

### Diff Pattern Clustering & Draft Patch SQL (`10,000+` Tables Triage)

Collapses thousands of repetitive diffs into prioritized **P0–P3** systemic pattern groups and provides 1-click per-DB Oracle 19c Draft Patch SQL download (with real `actual_owner` substitution and `-- [REVIEW BEFORE RUN]` guards on destructive statements):

![Oracle 19c Diff Pattern Clustering and Draft SQL](docs/images/patterns-triage-ui.jpg)

## Supported Oracle 19c Object Categories (9 Types)

1. `TABLE` (table attributes, columns, constraints, partition strategy & keys)
2. `TABLE_PARTITION` (all actual partitions & subpartitions with `SYS_P*`/`SYS_SUBP*` aligned by `HIGH_VALUE`)
3. `INDEX` (index attributes, ordered columns, resolved `SYS_NC*` expressions, local/global partition policy)
4. `SYNONYM` (private synonyms + `PUBLIC` synonyms targeting matched schemas)
5. `TAB_PRIV` (grouped by `(owner, table_name, 19c type, logical_grantee)`)
6. `VIEW` (read-only flag + normalized SQL text with unified diff)
7. `SEQUENCE` (structural parameters; explicitly excludes volatile `LAST_NUMBER`)
8. `TRIGGER` (attributes, `STATUS`, normalized header & body with unified diff)
9. `PLSQL` (`PROCEDURE`, `FUNCTION`, `PACKAGE`, `PACKAGE BODY`, `TYPE`, `TYPE BODY` with unified diff)

## Build (Single Static Binary)

```bash
CGO_ENABLED=0 go build -o schema-diff ./cmd/schema-diff
```

## Oracle 19c `LOG` Account Minimum Grants

Grant either `SELECT_CATALOG_ROLE` or explicit read-only `SELECT` on the 21 `DBA_*` dictionary views used by `schema-diff`:

```sql
GRANT CREATE SESSION TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_USERS               TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_TABLES              TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_TAB_COLS            TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_CONSTRAINTS         TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_CONS_COLUMNS        TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_PART_TABLES         TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_PART_KEY_COLUMNS    TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_SUBPART_KEY_COLUMNS TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_TAB_PARTITIONS      TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_TAB_SUBPARTITIONS   TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_INDEXES             TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_IND_COLUMNS         TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_IND_EXPRESSIONS     TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_PART_INDEXES        TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_SYNONYMS            TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_TAB_PRIVS           TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_VIEWS               TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_SEQUENCES           TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_TRIGGERS            TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_OBJECTS             TO LOG_READONLY;
GRANT SELECT ON SYS.DBA_SOURCE              TO LOG_READONLY;
```

## Quickstart

1. **Prepare MariaDB database**:
   ```sql
   CREATE DATABASE IF NOT EXISTS schema_diff CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
   ```
2. **Create config & env vars**:
   ```bash
   cp configs/config.example.yaml config.yaml
   export SCHEMA_DIFF_MARIADB_DSN="schema_diff:secret@tcp(127.0.0.1:3306)/schema_diff?parseTime=true&charset=utf8mb4"
   export SCHEMA_DIFF_ORACLE_PASS="readonly_pass"
   ```
3. **Initialize MariaDB schema**:
   ```bash
   ./schema-diff migrate -c config.yaml
   ```
4. **Verify all Oracle DBs, 21 `DBA_*` views, and fab schema mappings**:
   ```bash
   ./schema-diff test-conn -c config.yaml
   ```
5. **Run collection + N-way diff**:
   ```bash
   ./schema-diff run -c config.yaml
   ```
6. **Import Grafana 10/11+ Dashboard**:
   - Import `grafana/oracle-schema-diff-dashboard.json` in Grafana and select your MariaDB/MySQL datasource.

## Offline Re-Comparison (`recompare`)

Re-evaluate diffs against a chosen golden baseline DB (or re-apply updated `ignore_rules`) purely from MariaDB snapshots **without touching live Oracle DBs**:

```bash
# Ad-hoc what-if check against F12 (does not affect Grafana primary burndown)
./schema-diff recompare -c config.yaml --run-id latest --baseline F12

# Officially adopt F12 as primary baseline across all retained snapshot runs
./schema-diff recompare -c config.yaml --run-id all --baseline F12 --promote-primary
```

## Interactive Table-Centric Tree Diff UI (`serve`) & Draft SQL Generator (`gen-sql`)

Because Grafana tables are flat—and fleets with **10,000+ tables** need pattern-level triage rather than scrolling table-by-table—`schema-diff` includes:

1. **Server-side filtered & paginated Tree UI + Diff Pattern Clustering (`serve`)**:
   ```bash
   ./schema-diff serve -c config.yaml --addr :8080
   ```
   - **Patterns tab (`📊 差異模式聚類`)**: Collapses systemic drift (e.g., 3,000 tables missing the same `GRANT INSERT`) into 1 prioritized row sorted by severity (**P0** structural/data risk → **P1** index/partition → **P2** privs/synonyms/code → **P3** stray `EXTRA` cleanup).
   - **Tree tab (`🌲 Table 樹狀檢視`)**: Server-side `only_diff=1` + 50-table pagination keeps 10,000+ table fleets responsive; identical items stay collapsed while divergent items auto-expand with **1-click "📋 複製修補 SQL"** and **"⬇ 下載此 DB 修補 SQL"** buttons.
   - Set **Tree UI URL** (`$tree_ui_url`) in Grafana to jump straight from any Grafana table row into its expanded diff tree.

2. **Batch Draft Patch SQL CLI (`gen-sql`)** — generates reviewable Oracle 19c SQL with each DB's real `actual_owner` (e.g., `F18SAR`); destructive `DROP`/`REVOKE` statements are always commented out with `-- [REVIEW BEFORE RUN]`:
   ```bash
   ./schema-diff gen-sql -c config.yaml --db F18 --severity P0,P1 --out patches/F18_batch1.sql
   ./schema-diff gen-sql -c config.yaml --db F18 --type TAB_PRIV --out patches/F18_privs.sql
   ```
   *(Tip for 10,000+ tables per DB: increase `oracle_defaults.query_timeout` from `60s` to `180s` and test on 1–2 DBs first.)*

## Cron Deployment

See `deploy/crontab.example` for a production-ready `flock`-guarded off-peak cron entry with exit-code `2` (`PARTIAL`) handling.
