import type { UsageCleanupFilters, UsageCleanupTask, UsageCleanupTaskListResponse } from "@slipgate/contracts";

/**
 * Usage cleanup tasks (contracts/usage_cleanup.ts): the task queue and the batched deletes the
 * background worker (usage_cleanup/service.ts) runs. Implemented by MemoryUsageCleanupStore and
 * PostgresUsageCleanupStore (core.usage_cleanup_tasks, deletes from core.usage_logs).
 */
export interface UsageCleanupStore {
  createTask(filters: UsageCleanupFilters, createdBy: string): Promise<UsageCleanupTask>;
  /** Newest first. */
  listTasks(page: number, pageSize: number): Promise<UsageCleanupTaskListResponse>;
  getTask(id: string): Promise<UsageCleanupTask | null>;
  /** Pending plus running tasks. */
  countOpenTasks(): Promise<number>;
  /**
   * Marks the oldest pending task running and returns it; a running task whose heartbeat is older
   * than `staleAfterMs` (its worker died) is taken over and resumed. Null when there is nothing to do.
   */
  claimNextTask(staleAfterMs: number): Promise<UsageCleanupTask | null>;
  /** Records progress and bumps the heartbeat (only while the task is running). */
  updateProgress(id: string, deletedRows: number): Promise<void>;
  markSucceeded(id: string, deletedRows: number): Promise<void>;
  markFailed(id: string, deletedRows: number, message: string): Promise<void>;
  /** canceled: done now · already: it was canceled before · conflict: it already finished. */
  cancelTask(id: string, canceledBy: string): Promise<"canceled" | "already" | "conflict" | "not_found">;
  /** Rows the filters match right now. */
  countMatching(filters: UsageCleanupFilters): Promise<number>;
  /** Deletes at most `limit` matching rows; returns how many went. */
  deleteBatch(filters: UsageCleanupFilters, limit: number): Promise<number>;
}

/** The usage row fields a cleanup filter looks at. */
export interface CleanupMatchable {
  userId: string;
  apiKeyId: string;
  accountId: string;
  groupId: string;
  platform: string;
  publicModel: string;
  statusCode: number;
  createdAtIso: string;
}

/** The memory store's (and the tests') reading of a filter. */
export function usageRowMatchesCleanup(row: CleanupMatchable, f: UsageCleanupFilters): boolean {
  const at = Date.parse(row.createdAtIso);
  if (!(at >= Date.parse(f.startIso) && at < Date.parse(f.endIso))) return false;
  if (f.userId && row.userId !== f.userId) return false;
  if (f.apiKeyId && row.apiKeyId !== f.apiKeyId) return false;
  if (f.accountId && row.accountId !== f.accountId) return false;
  if (f.groupId && row.groupId !== f.groupId) return false;
  if (f.platform && row.platform !== f.platform) return false;
  if (f.model && row.publicModel !== f.model) return false;
  if (f.outcome === "success" && row.statusCode >= 400) return false;
  if (f.outcome === "error" && row.statusCode < 400) return false;
  return true;
}

/** Only the known filter keys, blanks dropped (what is stored with a task). */
export function normalizeCleanupFilters(f: UsageCleanupFilters): UsageCleanupFilters {
  const out: UsageCleanupFilters = { startIso: new Date(f.startIso).toISOString(), endIso: new Date(f.endIso).toISOString() };
  for (const key of ["userId", "apiKeyId", "accountId", "groupId", "model", "platform"] as const) {
    const v = f[key]?.trim();
    if (v) out[key] = v;
  }
  if (f.outcome) out.outcome = f.outcome;
  return out;
}
