-- Apply using a dedicated schema owner. All timestamps are UTC.
CREATE TABLE IF NOT EXISTS collection_runs (
    run_id BIGINT PRIMARY KEY AUTO_INCREMENT,
    group_name VARCHAR(64) NOT NULL,
    status ENUM('RUNNING','SUCCESS','FAILED') NOT NULL DEFAULT 'RUNNING',
    started_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
    finished_at DATETIME(6),
    error_message VARCHAR(512),
    KEY (group_name, run_id), KEY (started_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS database_runs (
    run_id BIGINT NOT NULL,
    peer VARCHAR(64) NOT NULL,
    status ENUM('PENDING','RUNNING','SUCCESS','FAILED') NOT NULL DEFAULT 'PENDING',
    started_at DATETIME(6),
    finished_at DATETIME(6),
    object_count BIGINT NOT NULL DEFAULT 0,
    error_message VARCHAR(512),
    PRIMARY KEY (run_id,peer),
    FOREIGN KEY (run_id) REFERENCES collection_runs(run_id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS snapshot_objects (
    run_id BIGINT NOT NULL,
    owner_name VARBINARY(128) NOT NULL,
    parent_name VARBINARY(128) NOT NULL,
    priority TINYINT NOT NULL,
    identity_hash BINARY(32) NOT NULL,
    peer VARCHAR(64) NOT NULL,
    identity_json TEXT NOT NULL,
    fingerprint BINARY(32) NOT NULL,
    definition LONGTEXT NOT NULL,
    PRIMARY KEY (run_id,owner_name,parent_name,priority,identity_hash,peer)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS comparison_summary (
    run_id BIGINT NOT NULL,
    peer VARCHAR(64) NOT NULL,
    owner_name VARCHAR(128) NOT NULL,
    object_type VARCHAR(24) NOT NULL,
    matched BIGINT NOT NULL,
    missing_count BIGINT NOT NULL,
    different_count BIGINT NOT NULL,
    PRIMARY KEY (run_id,peer,owner_name,object_type),
    FOREIGN KEY (run_id) REFERENCES collection_runs(run_id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS comparison_diffs (
    run_id BIGINT NOT NULL,
    item BIGINT NOT NULL,
    owner_name VARCHAR(128) NOT NULL,
    table_name VARCHAR(128) NOT NULL,
    object_type VARCHAR(24) NOT NULL,
    object_name VARCHAR(128) NOT NULL,
    qualifier TEXT NOT NULL,
    generated_name BOOLEAN NOT NULL,
    diff_status ENUM('MISSING','DIFFERENT') NOT NULL,
    changed_attributes TEXT NOT NULL,
    PRIMARY KEY (run_id,item),
    KEY (run_id,owner_name,object_type,object_name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS comparison_variants (
    run_id BIGINT NOT NULL,
    item BIGINT NOT NULL,
    variant INT NOT NULL,
    fingerprint BINARY(32) NOT NULL,
    definition LONGTEXT NOT NULL,
    PRIMARY KEY (run_id,item,variant)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS comparison_members (
    run_id BIGINT NOT NULL,
    item BIGINT NOT NULL,
    peer VARCHAR(64) NOT NULL,
    variant INT NOT NULL COMMENT '0 means missing',
    PRIMARY KEY (run_id,item,peer),
    KEY (run_id,peer)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS published_runs (
    group_name VARCHAR(64) PRIMARY KEY,
    run_id BIGINT NOT NULL UNIQUE,
    FOREIGN KEY (run_id) REFERENCES collection_runs(run_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE OR REPLACE SQL SECURITY DEFINER VIEW report_status AS
SELECT r.group_name,r.run_id latest_run,r.status latest_status,r.started_at,r.finished_at,r.error_message,
       p.run_id published_run,s.finished_at published_at,
       IF(p.run_id IS NULL OR r.status='FAILED' OR s.finished_at < UTC_TIMESTAMP() - INTERVAL 26 HOUR,1,0) stale
FROM collection_runs r
JOIN (SELECT group_name,MAX(run_id) latest FROM collection_runs GROUP BY group_name) l ON r.run_id=l.latest
LEFT JOIN published_runs p ON p.group_name=r.group_name
LEFT JOIN collection_runs s ON s.run_id=p.run_id;

CREATE OR REPLACE SQL SECURITY DEFINER VIEW report_health AS
SELECT r.group_name,r.run_id,r.started_at run_started,r.status run_status,d.peer,d.status,d.started_at,d.finished_at,
       TIMESTAMPDIFF(MICROSECOND,d.started_at,d.finished_at)/1000000 duration_seconds,d.object_count,d.error_message
FROM collection_runs r JOIN database_runs d ON d.run_id=r.run_id;

CREATE OR REPLACE SQL SECURITY DEFINER VIEW report_summary AS
SELECT r.group_name,r.started_at,r.finished_at,s.*,IF(p.run_id IS NULL,0,1) is_current
FROM comparison_summary s JOIN collection_runs r ON r.run_id=s.run_id
LEFT JOIN published_runs p ON p.run_id=r.run_id WHERE r.status='SUCCESS';

CREATE OR REPLACE SQL SECURITY DEFINER VIEW report_details AS
SELECT p.group_name,d.*,m.peer,m.variant,IF(m.variant=0,1,0) is_missing,HEX(v.fingerprint) fingerprint,v.definition
FROM published_runs p
JOIN comparison_diffs d ON d.run_id=p.run_id
JOIN comparison_members m ON m.run_id=d.run_id AND m.item=d.item
LEFT JOIN comparison_variants v ON v.run_id=m.run_id AND v.item=m.item AND v.variant=m.variant;
