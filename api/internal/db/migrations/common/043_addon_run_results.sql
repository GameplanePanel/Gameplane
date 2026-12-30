-- Runs of the add-on installer (spec 058) whose result is in the audit log.
-- The installer keeps only the last run of each add-on; this table keeps the
-- API from recording one twice after a restart.
CREATE TABLE addon_run_results (
    run_id TEXT PRIMARY KEY,
    recorded_at BIGINT NOT NULL
);
