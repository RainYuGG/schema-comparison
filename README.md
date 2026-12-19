# Oracle schema comparison

Compare groups of Oracle 19c+ databases from a central job host. A single Go executable reads the Oracle dictionary as `LOG`, stages metadata in MariaDB and publishes a report only after every peer in the group succeeds. Grafana reads four MariaDB views. There are no dashboard connections to Oracle.

## Setup

Build with Go 1.25 or newer. No Oracle Client is needed.

```sh
CGO_ENABLED=0 go build -trimpath -o schema-comparison .
cp config.example.yaml config.yaml
```

1. **Oracle** — Use a dedicated account with CREATE SESSION and SELECT on the eleven views in [oracle-grants.sql](deploy/oracle-grants.sql). Review those grants with the DBA. Connect to each application PDB service directly. These dictionary privileges cover all owners even though the collector filters them. Keep this account separate from application users.
2. **MariaDB** — Create a dedicated database (tested on MariaDB 11.4). Apply [001_report.sql](migrations/001_report.sql) as its long-lived schema owner. That account remains the definer for the reporting views. The collector needs SELECT, INSERT, UPDATE and DELETE on the report database. The Grafana account only needs SELECT on the four views. Use distinct credentials and restrict access by host.
3. **Configuration** — Edit [config.yaml](config.example.yaml). Set one exact, case-sensitive owner list per group. Supply at least two distinct database services per group. Duplicate DSN values are rejected. Check separately that service aliases point to different databases. Use uppercase for ordinary Oracle identifiers. Group and peer labels can contain letters, digits, underscores, dots and hyphens. Each DSN is an environment variable reference.

Example grants for existing, host-restricted MariaDB accounts, after creating the schema and running the migration.

```sh
mariadb -h report.example -u schema_owner -p schema_report < migrations/001_report.sql
```

```sql
GRANT SELECT, INSERT, UPDATE, DELETE ON schema_report.* TO 'collector'@'job.example';
GRANT SELECT ON schema_report.report_status  TO 'grafana'@'grafana.example';
GRANT SELECT ON schema_report.report_health  TO 'grafana'@'grafana.example';
GRANT SELECT ON schema_report.report_summary TO 'grafana'@'grafana.example';
GRANT SELECT ON schema_report.report_details TO 'grafana'@'grafana.example';
```

Example format for a protected environment file. Replace the placeholders with secrets from your environment. URL-encode Oracle credentials. Configure verified TLS or approved Oracle network encryption according to your site's policy. The Oracle examples show TCP service addresses only.

```sh
MARIADB_DSN='collector:secret@tcp(report.example:3306)/schema_report?tls=true'
ORACLE_DB01_DSN='oracle://LOG:secret@db01.example:1521/APP_PDB'
ORACLE_DB02_DSN='oracle://LOG:secret@db02.example:1521/APP_PDB'
```

Export these assignments in the job environment. Never commit credentials. Full defaults and expressions may contain sensitive text. Restrict database access, protect MariaDB storage and backups and isolate the Grafana data source for authorized reviewers. Dashboard permissions alone do not prevent other data source users from querying the views.

## Shared and site-specific owners

Use [config.fleet.example.yaml](config.fleet.example.yaml) for a fleet with common schemas and a few site-specific names. List logical owners once in `owners`. Each peer can override individual entries in `owner_map` using the logical name as the key and its exact Oracle owner as the value. Unlisted owners use their logical name unchanged.

| Peer | CIM in Oracle | SAR in Oracle | Per-peer override |
| --- | --- | --- | --- |
| F12 | CIM | F12SAR | `owner_map: {SAR: F12SAR}` |
| F18 | CIM | F18SAR | `owner_map: {SAR: F18SAR}` |
| DB03 | CIM | SAR | None |
| F17 | CIM | F17SAR | `owner_map: {SAR: F17SAR}` |

The collector binds physical owners in Oracle and uses logical names in comparisons, including local foreign keys, index and type owners, synonym targets and grant principals. It leaves SQL expression text, object names and remote synonym targets unchanged. Review the map when both the logical name and the site-specific name exist as separate local schemas. Choose a distinct logical label in that case to avoid confusing references.

For 40+ databases, repeat the peer entries and start at two concurrent sessions across the fleet. Keep all peers in one group if every peer should be compared with every other one. A failed collection blocks publication for that entire group. If only some sites should have SAR, define a CIM group covering all sites and a separate SAR group covering the relevant sites. Reuse the same DSN references across groups. Each group collects independently.

## Run

```sh
./schema-comparison validate --config config.yaml
./schema-comparison run --group production
./schema-comparison run
./schema-comparison cleanup
```

- `validate` checks configuration, MariaDB views, Oracle connections and dictionary projections without fetching dictionary rows. Run a full pilot to check write grants, data and cost.
- `run` processes groups sequentially. It uses one read-only Oracle transaction per peer, two concurrent peers by default, and a 120-second timeout per query. A MariaDB named lock prevents overlapping scheduled and manual runs. Use a single MariaDB writer endpoint for all jobs.
- `cleanup` runs automatically at job start and after each group. It clears abandoned work and retains 90 days of counts and health by default. The current published run stays available even if older. Use manual cleanup after a crash. All commands accept `--config` and default to `config.yaml`. Only validate and run accept `--group`.
- Differences are successful results. Invalid configurations, overlap and failed runs return nonzero. Capture JSON stderr in the scheduler. Failed groups retain the last successful report. The dashboard flags failed attempts or reports older than 26 hours as stale.

**Rollout.** Pilot two representative services in a quiet window. Confirm the service names, owners, permission coverage, long expressions, generated names, collection times, source CPU/IO and report storage. Timeouts, insufficient undo and connection failures invalidate the affected group. There is no common timestamp across services. Avoid DDL deployments during collection and review per-peer times before interpreting drift. Increase group size only after measuring impact. Tune concurrency, query timeout and retention in YAML.

Install the binary and [nightly wrapper](deploy/compare-nightly) under `/opt/schema-comparison/` and keep `config.yaml` and trusted `collector.env` under `/etc/schema-comparison/` with mode 0600 for the job account. Add to that account's crontab on a host using Asia/Taipei time.

```cron
0 2 * * * /opt/schema-comparison/compare-nightly
```

## Grafana

### 差異報表怎麼看

下圖使用四台範例 DB 的模擬資料。先看上方的比對時間，如果標示「過期」，請到 Collection health 確認最近一次收集狀態。

![Grafana 差異報表範例](docs/grafana-differences.png)

- **定義不同**　同一個屬性依實際值分組。例如 `SAR.ORDERS.ID` 在 F17 的精度是 12，另外三台都是 10。台數只表示分布，正確值仍由使用者判斷。
- **缺少物件**　直接列出缺少該物件的 DB。例如 F17 缺少索引 `IDX_ORDERS_DATE`，DB03 缺少同義詞 `S_PRODUCT`。
- **篩選**　先選 Schema，再選物件名稱。保留資料庫「全部」可查看各站的值。選單一 DB 只會顯示該站在群組差異中的實際值與缺項，上方已比對資料庫數仍是整組台數。
- **進階明細**　展開最下方的區塊可查看完整 JSON。若名稱或資料庫清單太長，點選儲存格檢視完整內容。

### Setup


Add the built-in MySQL data source using the view-only account, the report database, and session timezone `+00:00`. Import the three JSON files from [grafana](grafana/) and select the data source in the dashboard. The differences dashboard shows Taipei time for the last publication and uses MariaDB 10.6+ for `JSON_TABLE`. The other dashboards use UTC. Tested with Grafana 11.4.

| Dashboard | What to look for |
| --- | --- |
| Overview | Published vs latest attempt, matched/missing/different counts, historical trends and totals by peer, owner and type |
| Oracle Schema 差異比對 | Filter by group, peer, owner, object and type. Compare actual values, see missing objects and expand full definitions. |
| Collection health | Peer failures, error codes, durations, object volume and failed runs |

Each differences table displays up to 2,000 rows. An object missing on some peers with different definitions on others can appear in both tables. Narrow the filters on large reports. Use the views directly for unbounded analysis.

## Comparison rules

There is no reference database. Each logical object has a case-sensitive identity and a SHA-256 fingerprint over its ordered JSON definition. The comparison streams staged metadata by identity. A missing peer gives the object status MISSING even if multiple present variants exist. Otherwise multiple variants give DIFFERENT. Peer counts show local absence and participation in differing definitions. The empty peer in `report_summary` stores group totals.

- Compare table presence and logical organization, user columns including invisible columns, type/length/precision/scale, order, nullability, defaults, virtual expressions and identity settings. Report a missing table once and compare children among the peers containing that table. Missing expected owners are visible even if absent everywhere.
- Compare primary, unique, foreign and check constraints, ordered references, enforcement, indexes, sort direction, visibility and function expressions. Oracle-generated constraints and indexes use structural identities. A changed generated structure can appear as two missing variants. User names remain significant.
- Compare private synonyms and public synonyms targeting selected owners, including link names. Compare direct object grants to users, roles and PUBLIC. A grant is identified by object, type, grantor, grantee and privilege. Grant options and hierarchy are attributes.
- Expression text retains literal case and whitespace apart from outer trimming. Semantically equivalent SQL written differently can show as drift. The collector never reads application rows or modifies Oracle. It excludes physical storage, partition layouts, optimizer statistics, generated internal columns, effective privileges, executable code, view SQL and sequence definitions.

## Tests

For the fleet mapping test, use a separate disposable Oracle Free database. Define `pw` and run `@testdata/fleet.sql` from the repository root in SQL*Plus as a local administrator. Set `TEST_FLEET_ORACLE` to its LOG DSN. The test collects each mapping against the same fixture and checks that all logical snapshots match.

`go test ./...` runs offline tests. Integration tests opt in through environment variables. Use **only disposable databases**. The tests create views, publish reports and prune data.

- Set `TEST_MARIADB` to a MariaDB DSN for a dedicated empty database ending in `_test`. The test user needs DDL and DML permissions.
- For the two-target tests, start two independent Oracle Free instances with FREEPDB1. In SQL*Plus as a local administrator define `pw` to a fresh test password and `digits` to 10 on the first and 12 on the second. Run [testdata/oracle.sql](testdata/oracle.sql) in each, then run `GRANT SELECT ON APP.ORDERS TO LOG;` on the first **fixture only**, to create the grant difference. Set `TEST_ORACLE_1` and `TEST_ORACLE_2` to their LOG DSNs.
- Optionally set `TEST_VIEWER_DSN` to a view-only test account in the same database to check base-table denial and long check expressions through the reporting view.
- Run `go test -race -count=1 ./...` and `go vet ./...`. The suite checks the Oracle driver, batch replacement, interrupted publication, cleanup, overlap, command behavior and dashboard SQL. The end-to-end test simulates a failed collection after a successful publication.
