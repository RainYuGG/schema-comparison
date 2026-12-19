CREATE TABLE IF NOT EXISTS object_definitions (
    fingerprint CHAR(64) NOT NULL,
    object_type VARCHAR(32) NOT NULL,
    canonical_json LONGTEXT NOT NULL,
    byte_size INT NOT NULL,
    first_seen_at DATETIME(3) NOT NULL,
    PRIMARY KEY (fingerprint)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS snapshot_runs (
    run_id BIGINT NOT NULL AUTO_INCREMENT,
    group_name VARCHAR(64) NOT NULL DEFAULT 'default',
    started_at DATETIME(3) NOT NULL,
    finished_at DATETIME(3) NULL,
    status VARCHAR(16) NOT NULL,
    total_dbs INT NOT NULL,
    success_dbs INT NOT NULL DEFAULT 0,
    failed_dbs INT NOT NULL DEFAULT 0,
    notes TEXT NULL,
    PRIMARY KEY (run_id),
    INDEX idx_runs_group_status (group_name, status, run_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS snapshot_db_runs (
    run_id BIGINT NOT NULL,
    db_name VARCHAR(128) NOT NULL,
    status VARCHAR(16) NOT NULL,
    started_at DATETIME(3) NOT NULL,
    finished_at DATETIME(3) NOT NULL,
    duration_ms BIGINT NOT NULL DEFAULT 0,
    object_count INT NOT NULL DEFAULT 0,
    error_message TEXT NULL,
    PRIMARY KEY (run_id, db_name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS snapshot_db_owners (
    run_id BIGINT NOT NULL,
    db_name VARCHAR(128) NOT NULL,
    logical_owner VARCHAR(128) NOT NULL,
    actual_owner VARCHAR(128) NOT NULL,
    PRIMARY KEY (run_id, db_name, logical_owner, actual_owner)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS snapshot_objects (
    run_id BIGINT NOT NULL,
    group_name VARCHAR(64) NOT NULL DEFAULT 'default',
    db_name VARCHAR(128) NOT NULL,
    object_type VARCHAR(32) NOT NULL,
    logical_owner VARCHAR(128) NOT NULL,
    actual_owner VARCHAR(128) NOT NULL,
    object_name VARCHAR(256) NOT NULL,
    fingerprint CHAR(64) NOT NULL,
    PRIMARY KEY (run_id, db_name, object_type, logical_owner, object_name),
    INDEX idx_snap_fp (fingerprint),
    INDEX idx_snap_group_run (group_name, run_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS comparison_runs (
    comparison_id BIGINT NOT NULL AUTO_INCREMENT,
    run_id BIGINT NOT NULL,
    group_name VARCHAR(64) NOT NULL DEFAULT 'default',
    run_status VARCHAR(16) NOT NULL,
    baseline_mode VARCHAR(16) NOT NULL,
    baseline_db VARCHAR(128) NOT NULL DEFAULT '',
    is_primary TINYINT(1) NOT NULL DEFAULT 0,
    created_at DATETIME(3) NOT NULL,
    notes TEXT NULL,
    PRIMARY KEY (comparison_id),
    INDEX idx_comp_group_primary (group_name, is_primary, run_id),
    INDEX idx_comp_run (run_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS diff_summary (
    comparison_id BIGINT NOT NULL,
    run_id BIGINT NOT NULL,
    group_name VARCHAR(64) NOT NULL DEFAULT 'default',
    captured_at DATETIME(3) NOT NULL,
    run_status VARCHAR(16) NOT NULL,
    object_type VARCHAR(32) NOT NULL,
    db_name VARCHAR(128) NOT NULL,
    total_objects INT NOT NULL DEFAULT 0,
    matched_objects INT NOT NULL DEFAULT 0,
    missing_objects INT NOT NULL DEFAULT 0,
    extra_objects INT NOT NULL DEFAULT 0,
    diff_objects INT NOT NULL DEFAULT 0,
    missing_and_diff_objects INT NOT NULL DEFAULT 0,
    divergent_objects INT NOT NULL DEFAULT 0,
    ignored_objects INT NOT NULL DEFAULT 0,
    PRIMARY KEY (comparison_id, object_type, db_name),
    INDEX idx_summary_trend (group_name, db_name, object_type, captured_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS diff_objects (
    comparison_id BIGINT NOT NULL,
    object_type VARCHAR(32) NOT NULL,
    logical_owner VARCHAR(128) NOT NULL,
    object_name VARCHAR(256) NOT NULL,
    status VARCHAR(24) NOT NULL,
    variant_count INT NOT NULL DEFAULT 0,
    present_db_count INT NOT NULL DEFAULT 0,
    missing_db_count INT NOT NULL DEFAULT 0,
    ref_label VARCHAR(32) NOT NULL,
    matrix_summary TEXT NOT NULL,
    diff_brief TEXT NOT NULL,
    PRIMARY KEY (comparison_id, object_type, logical_owner, object_name),
    INDEX idx_diff_obj_status (comparison_id, status, object_type)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS diff_object_variants (
    comparison_id BIGINT NOT NULL,
    object_type VARCHAR(32) NOT NULL,
    logical_owner VARCHAR(128) NOT NULL,
    object_name VARCHAR(256) NOT NULL,
    db_name VARCHAR(128) NOT NULL,
    actual_owner VARCHAR(128) NOT NULL,
    variant_label VARCHAR(32) NOT NULL,
    fingerprint CHAR(64) NOT NULL DEFAULT '',
    is_divergent TINYINT(1) NOT NULL DEFAULT 0,
    PRIMARY KEY (comparison_id, object_type, logical_owner, object_name, db_name),
    INDEX idx_var_db_div (comparison_id, db_name, is_divergent),
    INDEX idx_var_fp (fingerprint)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS diff_details (
    id BIGINT NOT NULL AUTO_INCREMENT,
    comparison_id BIGINT NOT NULL,
    object_type VARCHAR(32) NOT NULL,
    logical_owner VARCHAR(128) NOT NULL,
    object_name VARCHAR(256) NOT NULL,
    detail_kind VARCHAR(32) NOT NULL,
    item_name VARCHAR(256) NOT NULL,
    diff_action VARCHAR(16) NOT NULL,
    ref_label VARCHAR(32) NOT NULL,
    ref_value MEDIUMTEXT NOT NULL,
    other_label VARCHAR(32) NOT NULL,
    other_value MEDIUMTEXT NOT NULL,
    affected_db_count INT NOT NULL DEFAULT 0,
    affected_dbs TEXT NOT NULL,
    PRIMARY KEY (id),
    INDEX idx_detail_lookup (comparison_id, object_type, logical_owner, object_name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE OR REPLACE VIEW v_latest_comparison AS
SELECT c.comparison_id, c.run_id, c.group_name, c.run_status, c.baseline_mode, c.baseline_db, c.created_at
FROM comparison_runs c
INNER JOIN (
    SELECT group_name, MAX(run_id) AS max_run_id
    FROM comparison_runs
    WHERE is_primary = 1
    GROUP BY group_name
) latest ON latest.group_name = c.group_name AND latest.max_run_id = c.run_id
WHERE c.is_primary = 1;

CREATE OR REPLACE VIEW v_latest_diff_objects AS
SELECT lc.group_name, lc.run_id, lc.run_status, o.*
FROM diff_objects o
INNER JOIN v_latest_comparison lc ON lc.comparison_id = o.comparison_id;

CREATE OR REPLACE VIEW v_latest_diff_details AS
SELECT lc.group_name, lc.run_id, lc.run_status, d.*
FROM diff_details d
INNER JOIN v_latest_comparison lc ON lc.comparison_id = d.comparison_id;

CREATE OR REPLACE VIEW v_latest_db_worklist AS
SELECT
    lc.group_name,
    lc.run_id,
    lc.run_status,
    v.comparison_id,
    v.db_name,
    v.object_type,
    v.logical_owner,
    v.actual_owner,
    v.object_name,
    v.variant_label,
    o.status,
    o.ref_label,
    o.diff_brief,
    o.matrix_summary
FROM diff_object_variants v
INNER JOIN v_latest_comparison lc ON lc.comparison_id = v.comparison_id
INNER JOIN diff_objects o
    ON o.comparison_id = v.comparison_id
   AND o.object_type = v.object_type
   AND o.logical_owner = v.logical_owner
   AND o.object_name = v.object_name
WHERE v.is_divergent = 1;
