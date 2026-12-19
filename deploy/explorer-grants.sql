-- Replace schema_report and the existing reader's host with your deployment values.
GRANT SELECT ON schema_report.explorer_groups TO 'explorer'@'web.example';
GRANT SELECT ON schema_report.explorer_peers TO 'explorer'@'web.example';
GRANT SELECT ON schema_report.explorer_nodes TO 'explorer'@'web.example';
GRANT SELECT ON schema_report.explorer_members TO 'explorer'@'web.example';
GRANT SELECT ON schema_report.explorer_definitions TO 'explorer'@'web.example';
GRANT SELECT ON schema_report.report_summary TO 'explorer'@'web.example';
GRANT SELECT ON schema_report.report_health TO 'explorer'@'web.example';
