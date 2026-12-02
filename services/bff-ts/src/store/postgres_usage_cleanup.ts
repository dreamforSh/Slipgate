import type postgres from "postgres";
import type { UsageCleanupFilters, UsageCleanupStatus, UsageCleanupTask, UsageCleanupTaskListResponse } from "@slipgate/contracts";
import { normalizeCleanupFilters, type UsageCleanupStore } from "./usage_cleanup_types.ts";

type Sql = ReturnType<typeof postgres>;
type Fragment = ReturnType<Sql>;

/**
 * Idempotent DDL for the usage cleanup task queue, mirrored by
 * migrations/core/0026_usage_cleanup_tasks.sql. Applied at startup by PostgresControlStore.init().
 */
export const PG_USAGE_CLEANUP_SCHEMA_SQL = `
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
`;

type TaskRow = {
  id: string;
  status: UsageCleanupStatus;
  filters: unknown;
  created_by: string;
  created_by_email?: string | null;
  deleted_rows: string | number;
  error_message: string | null;
  canceled_by: string | null;
  canceled_at: Date | string | null;
  started_at: Date | string | null;
  finished_at: Date | string | null;
  created_at: Date | string;
  updated_at: Date | string;
};

const isoOrNull = (v: Date | string | null | undefined): string | null => (v ? new Date(v).toISOString() : null);

function toTask(r: TaskRow): UsageCleanupTask {
  const raw = typeof r.filters === "string" ? (JSON.parse(r.filters) as UsageCleanupFilters) : (r.filters as UsageCleanupFilters);
  return {
    id: r.id,
    status: r.status,
    filters: normalizeCleanupFilters(raw),
    createdBy: r.created_by,
    createdByEmail: r.created_by_email ?? null,
    deletedRows: Number(r.deleted_rows),
    errorMessage: r.error_message,
    canceledBy: r.canceled_by,
    canceledAtIso: isoOrNull(r.canceled_at),
    startedAtIso: isoOrNull(r.started_at),
    finishedAtIso: isoOrNull(r.finished_at),
    createdAtIso: new Date(r.created_at).toISOString(),
    updatedAtIso: new Date(r.updated_at).toISOString(),
  };
}

export class PostgresUsageCleanupStore implements UsageCleanupStore {
  constructor(private readonly sql: Sql) {}

  /** WHERE conditions of a filter over core.usage_logs (range first, for partition pruning). */
  private where(f: UsageCleanupFilters): Fragment {
    const sql = this.sql;
    const parts: Fragment[] = [sql`created_at >= ${new Date(f.startIso)}`, sql`created_at < ${new Date(f.endIso)}`];
    if (f.userId) parts.push(sql`user_id = ${f.userId}`);
    if (f.apiKeyId) parts.push(sql`api_key_id = ${f.apiKeyId}`);
    if (f.accountId) parts.push(sql`account_id = ${f.accountId}`);
    if (f.groupId) parts.push(sql`group_id = ${f.groupId}`);
    if (f.platform) parts.push(sql`platform = ${f.platform}`);
    if (f.model) parts.push(sql`public_model = ${f.model}`);
    if (f.outcome === "success") parts.push(sql`status_code < 400`);
    if (f.outcome === "error") parts.push(sql`status_code >= 400`);
    return parts.reduce((acc, p) => sql`${acc} AND ${p}`);
  }

  async createTask(filters: UsageCleanupFilters, createdBy: string): Promise<UsageCleanupTask> {
    const id = `uct_${crypto.randomUUID()}`;
    const rows = await this.sql<TaskRow[]>`
      INSERT INTO core.usage_cleanup_tasks (id, status, filters, created_by)
      VALUES (${id}, 'pending', ${this.sql.json(normalizeCleanupFilters(filters) as postgres.JSONValue)}, ${createdBy})
      RETURNING *
    `;
    return (await this.getTask(rows[0]!.id))!;
  }

  private select(where: Fragment): Fragment {
    return this.sql`
      SELECT t.*, u.email AS created_by_email
        FROM core.usage_cleanup_tasks t
        LEFT JOIN commerce.users u ON u.id = t.created_by
       WHERE ${where}
    `;
  }

  async listTasks(page: number, pageSize: number): Promise<UsageCleanupTaskListResponse> {
    const [rows, count] = await Promise.all([
      this.sql<TaskRow[]>`${this.select(this.sql`TRUE`)} ORDER BY t.created_at DESC, t.id DESC LIMIT ${pageSize} OFFSET ${(page - 1) * pageSize}`,
      this.sql<{ n: number }[]>`SELECT COUNT(*)::int AS n FROM core.usage_cleanup_tasks`,
    ]);
    return { items: rows.map(toTask), total: count[0]?.n ?? 0 };
  }

  async getTask(id: string): Promise<UsageCleanupTask | null> {
    const rows = await this.sql<TaskRow[]>`${this.select(this.sql`t.id = ${id}`)}`;
    return rows[0] ? toTask(rows[0]) : null;
  }

  async countOpenTasks(): Promise<number> {
    const rows = await this.sql<{ n: number }[]>`
      SELECT COUNT(*)::int AS n FROM core.usage_cleanup_tasks WHERE status IN ('pending', 'running')
    `;
    return rows[0]?.n ?? 0;
  }

  async claimNextTask(staleAfterMs: number): Promise<UsageCleanupTask | null> {
    const staleBefore = new Date(Date.now() - staleAfterMs);
    const rows = await this.sql<{ id: string }[]>`
      UPDATE core.usage_cleanup_tasks
         SET status = 'running', started_at = COALESCE(started_at, NOW()), heartbeat_at = NOW(), updated_at = NOW()
       WHERE id = (
         SELECT id FROM core.usage_cleanup_tasks
          WHERE status = 'pending' OR (status = 'running' AND (heartbeat_at IS NULL OR heartbeat_at < ${staleBefore}))
          ORDER BY created_at ASC, id ASC
          LIMIT 1
          FOR UPDATE SKIP LOCKED
       )
       RETURNING id
    `;
    return rows[0] ? this.getTask(rows[0].id) : null;
  }

  async updateProgress(id: string, deletedRows: number): Promise<void> {
    await this.sql`
      UPDATE core.usage_cleanup_tasks
         SET deleted_rows = ${deletedRows}, heartbeat_at = NOW(), updated_at = NOW()
       WHERE id = ${id} AND status = 'running'
    `;
  }

  async markSucceeded(id: string, deletedRows: number): Promise<void> {
    await this.sql`
      UPDATE core.usage_cleanup_tasks
         SET status = 'succeeded', deleted_rows = ${deletedRows}, error_message = NULL, finished_at = NOW(), updated_at = NOW()
       WHERE id = ${id} AND status = 'running'
    `;
  }

  async markFailed(id: string, deletedRows: number, message: string): Promise<void> {
    await this.sql`
      UPDATE core.usage_cleanup_tasks
         SET status = 'failed', deleted_rows = ${deletedRows}, error_message = ${message.slice(0, 500)}, finished_at = NOW(), updated_at = NOW()
       WHERE id = ${id} AND status = 'running'
    `;
  }

  async cancelTask(id: string, canceledBy: string): Promise<"canceled" | "already" | "conflict" | "not_found"> {
    const updated = await this.sql<{ id: string }[]>`
      UPDATE core.usage_cleanup_tasks
         SET status = 'canceled', canceled_by = ${canceledBy}, canceled_at = NOW(), finished_at = NOW(), updated_at = NOW()
       WHERE id = ${id} AND status IN ('pending', 'running')
       RETURNING id
    `;
    if (updated.length > 0) return "canceled";
    const rows = await this.sql<{ status: UsageCleanupStatus }[]>`SELECT status FROM core.usage_cleanup_tasks WHERE id = ${id}`;
    if (!rows[0]) return "not_found";
    return rows[0].status === "canceled" ? "already" : "conflict";
  }

  async countMatching(filters: UsageCleanupFilters): Promise<number> {
    const rows = await this.sql<{ n: string }[]>`SELECT COUNT(*)::text AS n FROM core.usage_logs WHERE ${this.where(filters)}`;
    return Number(rows[0]?.n ?? 0);
  }

  async deleteBatch(filters: UsageCleanupFilters, limit: number): Promise<number> {
    const rows = await this.sql<{ id: string }[]>`
      WITH batch AS (
        SELECT id, created_at FROM core.usage_logs WHERE ${this.where(filters)} LIMIT ${limit}
      )
      DELETE FROM core.usage_logs u
       USING batch
       WHERE u.id = batch.id AND u.created_at = batch.created_at
      RETURNING u.id
    `;
    return rows.length;
  }
}
