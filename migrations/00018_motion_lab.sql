-- +goose Up
CREATE TABLE motion_analyses (
 id uuid PRIMARY KEY,
 owner_id bigint NOT NULL,
 workout_set_id bigint REFERENCES training_sets(id) ON DELETE SET NULL,
 fingerprint text NOT NULL,
 options jsonb NOT NULL,
 revision integer NOT NULL DEFAULT 1,
 status text NOT NULL DEFAULT 'queued',
 stages jsonb NOT NULL,
 files jsonb NOT NULL DEFAULT '{}',
 rep_count integer,
 clip_end_s double precision,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(owner_id,fingerprint)
);
CREATE INDEX motion_history_idx ON motion_analyses(owner_id,created_at DESC,id);
CREATE INDEX motion_set_idx ON motion_analyses(workout_set_id) WHERE workout_set_id IS NOT NULL;
CREATE TABLE motion_jobs (
 analysis_id uuid NOT NULL REFERENCES motion_analyses(id) ON DELETE CASCADE,
 revision integer NOT NULL,
 kind text NOT NULL CHECK(kind IN ('cv','report')),
 start_stage text NOT NULL,
 available_at timestamptz NOT NULL DEFAULT now(),
 attempt integer NOT NULL DEFAULT 0,
 token uuid,
 lease_until timestamptz,
 PRIMARY KEY(analysis_id, revision, kind)
);
CREATE INDEX motion_jobs_available_idx ON motion_jobs(kind,available_at);
CREATE TABLE motion_revisions (
 analysis_id uuid NOT NULL REFERENCES motion_analyses(id) ON DELETE CASCADE,
 revision integer NOT NULL,
 options jsonb NOT NULL,
 stages jsonb NOT NULL,
 files jsonb NOT NULL,
 recorded_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(analysis_id,revision)
);
CREATE TABLE motion_report_usage (
 owner_id bigint NOT NULL,
 usage_date date NOT NULL DEFAULT (now() AT TIME ZONE 'UTC')::date,
 attempts integer NOT NULL,
 PRIMARY KEY(owner_id,usage_date)
);
-- Deleted private files are collected after commit, including dashboard-wide erasure.
CREATE TABLE motion_file_cleanup(id uuid PRIMARY KEY);
-- +goose StatementBegin
CREATE FUNCTION motion_enqueue_file_cleanup() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 INSERT INTO motion_file_cleanup(id) VALUES(OLD.id) ON CONFLICT DO NOTHING;
 RETURN OLD;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER motion_deleted AFTER DELETE ON motion_analyses FOR EACH ROW EXECUTE FUNCTION motion_enqueue_file_cleanup();

-- +goose Down
DROP TRIGGER motion_deleted ON motion_analyses;
DROP FUNCTION motion_enqueue_file_cleanup();
DROP TABLE motion_file_cleanup;
DROP TABLE motion_report_usage;
DROP TABLE motion_revisions;
DROP TABLE motion_jobs;
DROP TABLE motion_analyses;
