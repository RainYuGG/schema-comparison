# Oracle peer comparison implementation plan

> **For agentic workers:** Use executing-plans for these tasks.

**Goal:** Identify structural drift across peer Oracle databases.
**Architecture:** A scheduled collector stages metadata, compares peers and publishes results through reporting views.
**Tech Stack:** Go, go-ora, MariaDB, Grafana
**Spec:** docs/superpowers/specs/2026-12-19-schema-comparison-design.md

## Global Constraints

Oracle 19c+, pure Go, two concurrent targets by default, nightly and manual execution, 90 days of totals and health. No Oracle writes or application data access.

## Review Focus

- Mixed case and ordered keys retain their meaning.
- Generated names and identity sequences do not cause noise.
- Large expressions reach the report intact.
- Partial runs cannot replace the latest complete details.
- Report readers can only query authorized views.

---

### Task 1: Read Oracle metadata

- [ ] In config_test.go and oracle_test.go test invalid groups, ordered columns, generated names, identity and long expressions. Run go test ./... expecting missing implementations.
- [ ] Implement loadConfig(path string) (Config,error) in config.go, collect(ctx context.Context, db *sql.DB, owners []string, timeout time.Duration, emit func(Object) error) error in oracle.go and queries in dictionary.go. Object carries identity and string attributes.
- [ ] Run go test ./... and a two-target pilot where available. Commit verified collector.

### Task 2: Compare peers and publish

- [ ] In report_test.go test missing parents, equal and changed variants, concurrent runs, retention and failed publication. Run go test ./... expecting missing functions.
- [ ] Create migrations/001_report.sql, report.go and compare.go. Stage batched Object rows and stream by identity. Publish latest via a transactional pointer and restricted views.
- [ ] Run go test ./... with MariaDB and commit the reporting layer.

### Task 3: Wire CLI and dashboards

- [ ] Test command selection, errors, view-backed dashboard queries and end-to-end results in main_test.go. Run go test ./... expecting missing entry points.
- [ ] Implement execute(ctx context.Context, args []string) error in main.go, scheduling in run.go, dashboards in grafana/ and setup and rollout instructions in README.md.
- [ ] Run go test ./..., go vet ./..., CGO_ENABLED=0 go build . and integration checks. Commit operations assets.
