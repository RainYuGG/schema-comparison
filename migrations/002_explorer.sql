-- Keep 001's difference-only views. Matching items have a single variant
-- but no comparison_diffs row or per-peer comparison_members rows.
CREATE TABLE IF NOT EXISTS explorer_ready (
  run_id BIGINT PRIMARY KEY
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS explorer_mapping (
  run_id BIGINT NOT NULL,
  peer VARCHAR(64) NOT NULL,
  logical_owner VARCHAR(128) NOT NULL,
  physical_owner VARCHAR(128) NOT NULL,
  PRIMARY KEY (run_id,peer,logical_owner)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS explorer_inventory (
  run_id BIGINT NOT NULL,
  node_id CHAR(32) CHARACTER SET ascii NOT NULL,
  parent_id CHAR(32) CHARACTER SET ascii NOT NULL,
  item BIGINT,
  owner_name VARCHAR(128) NOT NULL,
  table_name VARCHAR(128) NOT NULL,
  kind VARCHAR(24) NOT NULL,
  label VARCHAR(128) NOT NULL,
  qualifier TEXT NOT NULL,
  self_missing BOOLEAN NOT NULL,
  self_different BOOLEAN NOT NULL,
  total INT NOT NULL,
  changed INT NOT NULL,
  missing INT NOT NULL,
  different INT NOT NULL,
  PRIMARY KEY (run_id,node_id),
  UNIQUE (run_id,item),
  KEY children (run_id,parent_id,label),
  KEY branch (run_id,owner_name,table_name,kind,label),
  KEY search_names (run_id,kind,label)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE OR REPLACE SQL SECURITY DEFINER VIEW explorer_groups AS
SELECT s.group_name,s.latest_status,s.published_run,s.published_at,s.stale,
       IF(r.run_id IS NULL,0,1) ready
FROM report_status s LEFT JOIN explorer_ready r ON r.run_id=s.published_run;

CREATE OR REPLACE SQL SECURITY DEFINER VIEW explorer_peers AS
SELECT m.* FROM published_runs p JOIN explorer_ready r USING(run_id)
JOIN explorer_mapping m USING(run_id);

CREATE OR REPLACE SQL SECURITY DEFINER VIEW explorer_nodes AS
SELECT n.* FROM published_runs p JOIN explorer_ready r USING(run_id)
JOIN explorer_inventory n USING(run_id);

CREATE OR REPLACE SQL SECURITY DEFINER VIEW explorer_members AS
SELECT m.* FROM published_runs p JOIN explorer_ready r USING(run_id)
JOIN comparison_members m USING(run_id);

CREATE OR REPLACE SQL SECURITY DEFINER VIEW explorer_definitions AS
SELECT n.run_id,n.node_id,n.label object_name,v.variant,v.definition
FROM explorer_nodes n JOIN comparison_variants v ON v.run_id=n.run_id AND v.item=n.item;
