-- Global error passthrough rules (sub2api parity). Idempotent DDL; the BFF applies the same
-- statements at startup (services/bff-ts/src/store/postgres_error_passthrough.ts).
-- How an upstream error that reaches the caller is answered: keep or replace the status code and
-- message, and optionally keep it out of the request error center. Enabled rules travel to
-- slipgate-net in the data-plane snapshot (lowest priority first).

CREATE SCHEMA IF NOT EXISTS core;

CREATE TABLE IF NOT EXISTS core.error_passthrough_rules (
    id               TEXT PRIMARY KEY,
    name             TEXT NOT NULL,
    enabled          BOOLEAN NOT NULL DEFAULT TRUE,
    priority         INTEGER NOT NULL DEFAULT 100,
    error_codes      INTEGER[] NOT NULL DEFAULT '{}',
    keywords         TEXT[] NOT NULL DEFAULT '{}',
    match_mode       TEXT NOT NULL DEFAULT 'any' CHECK (match_mode IN ('any', 'all')),
    platforms        TEXT[] NOT NULL DEFAULT '{}',
    passthrough_code BOOLEAN NOT NULL DEFAULT TRUE,
    response_code    INTEGER CHECK (response_code IS NULL OR response_code BETWEEN 400 AND 599),
    passthrough_body BOOLEAN NOT NULL DEFAULT TRUE,
    custom_message   TEXT,
    skip_monitoring  BOOLEAN NOT NULL DEFAULT FALSE,
    description      TEXT NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_core_error_passthrough_rules_order
    ON core.error_passthrough_rules (priority, created_at);
