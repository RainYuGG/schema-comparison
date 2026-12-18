# Oracle peer comparison design

Operations staff need to see structural drift across groups of Oracle 19c+ services without letting report queries reach inline databases. A central nightly or manually invoked pure Go process reads the dictionary as LOG for the same configured owners on each peer. It collects tables, user columns and defaults, keys and checks, indexes, synonyms and direct object privileges. Preserve named definitions and quoted case. Ignore generated names, statistics and physical storage. Exclude application data, code, effective roles and repair DDL.

## Approaches

Standalone files cost less to operate for a one-off investigation. Adding exports to Grafana would create a second copy of sensitive expressions. For recurring checks the selected approach stages in MariaDB and publishes read-only views to restricted Grafana reviewers. They can see full differing expressions, membership, status, and collection times. No reference database is assumed.

## Operations

Use a single binary, cron, environment secrets, a database lock and bounded parallelism. Compare canonical definitions by SHA-256 and stream by object. Publish the latest complete details per group atomically. Failures leave the prior result visible with a warning. Retain totals and health for 90 days. Test two targets before scaling and measure source impact during rollout.
