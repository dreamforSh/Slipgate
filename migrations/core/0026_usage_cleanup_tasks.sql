-- Usage cleanup tasks (sub2api parity). Idempotent DDL; the BFF applies the same statements at
-- startup (services/bff-ts/src/store/postgres_usage_cleanup.ts).
-- An administrator queues a filtered delete of core.usage_logs rows; the BFF worker runs it in
-- batches (progress in deleted_rows, liveness in heartbeat_at so a dead worker's task is resumed),
-- honours cancellation between batches, then recomputes the unsealed rollups of the range.

CREATE SCHEMA IF NOT EXISTS core;

CREATE TABLE IF NOT EXISTS core.usage_cleanup_tasks (
    id            TEXT PRIMARY KEY,
    status        TEXT NOT NULL CHECK (status IN ('pending', 'running', 'succeeded', 'failed', 'canceled')),
    filters       JSONB NOT NULL,
    created_by    TEXT NOT NULL,
    deleted_rows  BIGINT NOT NULL DEFAULT 0,
    error_message TEXT,
    canceled_by   TEXT,
    canceled_at   TIMESTAMPTZ,
    started_at    TIMESTAMPTZ,
    finished_at   TIMESTAMPTZ,
    heartbeat_at  TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_core_usage_cleanup_tasks_status_created
    ON core.usage_cleanup_tasks (status, created_at);
CREATE INDEX IF NOT EXISTS idx_core_usage_cleanup_tasks_created
    ON core.usage_cleanup_tasks (created_at DESC);
