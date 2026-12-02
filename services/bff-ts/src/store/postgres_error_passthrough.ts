import type postgres from "postgres";
import type { ErrorPassthroughMatchMode, ErrorPassthroughRule, ErrorPassthroughRuleInput } from "@slipgate/contracts";
import type { ErrorPassthroughStore } from "./error_passthrough_types.ts";
import { StoreError } from "./types.ts";

type SqlExecutor = ReturnType<typeof postgres>;

/**
 * Idempotent DDL for the global error passthrough rules, mirrored by
 * migrations/core/0025_error_passthrough_rules.sql. Applied at startup by PostgresControlStore.init().
 */
export const PG_ERROR_PASSTHROUGH_SCHEMA_SQL = `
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
`;

type RuleRow = {
  id: string;
  name: string;
  enabled: boolean;
  priority: number;
  error_codes: number[] | null;
  keywords: string[] | null;
  match_mode: ErrorPassthroughMatchMode;
  platforms: string[] | null;
  passthrough_code: boolean;
  response_code: number | null;
  passthrough_body: boolean;
  custom_message: string | null;
  skip_monitoring: boolean;
  description: string;
  created_at: Date | string;
  updated_at: Date | string;
};

const COLUMNS = `id, name, enabled, priority, error_codes, keywords, match_mode, platforms, passthrough_code,
  response_code, passthrough_body, custom_message, skip_monitoring, description, created_at, updated_at`;

function toIso(v: Date | string): string {
  return v instanceof Date ? v.toISOString() : new Date(v).toISOString();
}

function toRule(r: RuleRow): ErrorPassthroughRule {
  return {
    id: r.id,
    name: r.name,
    enabled: r.enabled,
    priority: r.priority,
    errorCodes: (r.error_codes ?? []).map(Number),
    keywords: r.keywords ?? [],
    matchMode: r.match_mode,
    platforms: r.platforms ?? [],
    passthroughCode: r.passthrough_code,
    responseCode: r.response_code,
    passthroughBody: r.passthrough_body,
    customMessage: r.custom_message,
    skipMonitoring: r.skip_monitoring,
    description: r.description,
    createdAtIso: toIso(r.created_at),
    updatedAtIso: toIso(r.updated_at),
  };
}

export class PostgresErrorPassthroughStore implements ErrorPassthroughStore {
  constructor(private readonly sql: SqlExecutor) {}

  async listRules(): Promise<ErrorPassthroughRule[]> {
    const rows = await this.sql.unsafe<RuleRow[]>(
      `SELECT ${COLUMNS} FROM core.error_passthrough_rules ORDER BY priority ASC, created_at ASC, id ASC`,
    );
    return rows.map(toRule);
  }

  async getRule(id: string): Promise<ErrorPassthroughRule | null> {
    const rows = await this.sql.unsafe<RuleRow[]>(`SELECT ${COLUMNS} FROM core.error_passthrough_rules WHERE id = $1`, [id]);
    return rows[0] ? toRule(rows[0]) : null;
  }

  async countRules(): Promise<number> {
    const rows = await this.sql<{ n: number }[]>`SELECT COUNT(*)::int AS n FROM core.error_passthrough_rules`;
    return rows[0]?.n ?? 0;
  }

  async createRule(input: ErrorPassthroughRuleInput): Promise<ErrorPassthroughRule> {
    const id = `epr_${crypto.randomUUID()}`;
    const rows = await this.sql<RuleRow[]>`
      INSERT INTO core.error_passthrough_rules (
        id, name, enabled, priority, error_codes, keywords, match_mode, platforms,
        passthrough_code, response_code, passthrough_body, custom_message, skip_monitoring, description
      ) VALUES (
        ${id}, ${input.name}, ${input.enabled}, ${input.priority}, ${input.errorCodes}::int[], ${input.keywords}::text[],
        ${input.matchMode}, ${input.platforms}::text[], ${input.passthroughCode}, ${input.responseCode},
        ${input.passthroughBody}, ${input.customMessage}, ${input.skipMonitoring}, ${input.description}
      )
      RETURNING *
    `;
    return toRule(rows[0]!);
  }

  async updateRule(id: string, input: ErrorPassthroughRuleInput): Promise<ErrorPassthroughRule> {
    const rows = await this.sql<RuleRow[]>`
      UPDATE core.error_passthrough_rules
         SET name = ${input.name},
             enabled = ${input.enabled},
             priority = ${input.priority},
             error_codes = ${input.errorCodes}::int[],
             keywords = ${input.keywords}::text[],
             match_mode = ${input.matchMode},
             platforms = ${input.platforms}::text[],
             passthrough_code = ${input.passthroughCode},
             response_code = ${input.responseCode},
             passthrough_body = ${input.passthroughBody},
             custom_message = ${input.customMessage},
             skip_monitoring = ${input.skipMonitoring},
             description = ${input.description},
             updated_at = NOW()
       WHERE id = ${id}
       RETURNING *
    `;
    if (!rows[0]) throw new StoreError("not_found", `Error passthrough rule ${id} not found`);
    return toRule(rows[0]);
  }

  async setRuleEnabled(id: string, enabled: boolean): Promise<ErrorPassthroughRule> {
    const rows = await this.sql<RuleRow[]>`
      UPDATE core.error_passthrough_rules SET enabled = ${enabled}, updated_at = NOW() WHERE id = ${id} RETURNING *
    `;
    if (!rows[0]) throw new StoreError("not_found", `Error passthrough rule ${id} not found`);
    return toRule(rows[0]);
  }

  async deleteRule(id: string): Promise<boolean> {
    const rows = await this.sql<{ id: string }[]>`DELETE FROM core.error_passthrough_rules WHERE id = ${id} RETURNING id`;
    return rows.length > 0;
  }
}
