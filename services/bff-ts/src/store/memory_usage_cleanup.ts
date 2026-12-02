import type { UsageCleanupFilters, UsageCleanupTask, UsageCleanupTaskListResponse, UsageLogItem } from "@slipgate/contracts";
import { normalizeCleanupFilters, usageRowMatchesCleanup, type UsageCleanupStore } from "./usage_cleanup_types.ts";

export interface MemoryUsageCleanupDeps {
  /** The ControlStore's usage log array (shared with the ops and rollup stores; edited in place). */
  usageLogs: UsageLogItem[];
  userEmail: (userId: string) => string | null;
}

interface TaskRecord extends Omit<UsageCleanupTask, "createdByEmail"> {
  heartbeatMs: number;
}

/** In-memory twin of PostgresUsageCleanupStore (tests, no DATABASE_URL). */
export class MemoryUsageCleanupStore implements UsageCleanupStore {
  private readonly tasks = new Map<string, TaskRecord>();
  private lastCreatedMs = 0;

  constructor(private readonly deps: MemoryUsageCleanupDeps) {}

  private view(t: TaskRecord): UsageCleanupTask {
    const { heartbeatMs: _h, ...rest } = t;
    return structuredClone({ ...rest, createdByEmail: this.deps.userEmail(t.createdBy) });
  }

  async createTask(filters: UsageCleanupFilters, createdBy: string): Promise<UsageCleanupTask> {
    const nowMs = Math.max(Date.now(), this.lastCreatedMs + 1);
    this.lastCreatedMs = nowMs;
    const now = new Date(nowMs).toISOString();
    const task: TaskRecord = {
      id: `uct_${crypto.randomUUID()}`,
      status: "pending",
      filters: normalizeCleanupFilters(filters),
      createdBy,
      deletedRows: 0,
      errorMessage: null,
      canceledBy: null,
      canceledAtIso: null,
      startedAtIso: null,
      finishedAtIso: null,
      createdAtIso: now,
      updatedAtIso: now,
      heartbeatMs: 0,
    };
    this.tasks.set(task.id, task);
    return this.view(task);
  }

  async listTasks(page: number, pageSize: number): Promise<UsageCleanupTaskListResponse> {
    const all = [...this.tasks.values()].sort((a, b) => b.createdAtIso.localeCompare(a.createdAtIso) || b.id.localeCompare(a.id));
    const start = (page - 1) * pageSize;
    return { items: all.slice(start, start + pageSize).map((t) => this.view(t)), total: all.length };
  }

  async getTask(id: string): Promise<UsageCleanupTask | null> {
    const t = this.tasks.get(id);
    return t ? this.view(t) : null;
  }

  async countOpenTasks(): Promise<number> {
    let n = 0;
    for (const t of this.tasks.values()) if (t.status === "pending" || t.status === "running") n++;
    return n;
  }

  async claimNextTask(staleAfterMs: number): Promise<UsageCleanupTask | null> {
    const nowMs = Date.now();
    const candidates = [...this.tasks.values()]
      .filter((t) => t.status === "pending" || (t.status === "running" && nowMs - t.heartbeatMs > staleAfterMs))
      .sort((a, b) => a.createdAtIso.localeCompare(b.createdAtIso));
    const task = candidates[0];
    if (!task) return null;
    const now = new Date(nowMs).toISOString();
    task.status = "running";
    task.startedAtIso ??= now;
    task.heartbeatMs = nowMs;
    task.updatedAtIso = now;
    return this.view(task);
  }

  async updateProgress(id: string, deletedRows: number): Promise<void> {
    const t = this.tasks.get(id);
    if (!t || t.status !== "running") return;
    t.deletedRows = deletedRows;
    t.heartbeatMs = Date.now();
    t.updatedAtIso = new Date().toISOString();
  }

  private finish(id: string, status: "succeeded" | "failed", deletedRows: number, message: string | null): void {
    const t = this.tasks.get(id);
    if (!t || t.status !== "running") return;
    const now = new Date().toISOString();
    t.status = status;
    t.deletedRows = deletedRows;
    t.errorMessage = message;
    t.finishedAtIso = now;
    t.updatedAtIso = now;
  }

  async markSucceeded(id: string, deletedRows: number): Promise<void> {
    this.finish(id, "succeeded", deletedRows, null);
  }

  async markFailed(id: string, deletedRows: number, message: string): Promise<void> {
    this.finish(id, "failed", deletedRows, message.slice(0, 500));
  }

  async cancelTask(id: string, canceledBy: string): Promise<"canceled" | "already" | "conflict" | "not_found"> {
    const t = this.tasks.get(id);
    if (!t) return "not_found";
    if (t.status === "canceled") return "already";
    if (t.status !== "pending" && t.status !== "running") return "conflict";
    const now = new Date().toISOString();
    t.status = "canceled";
    t.canceledBy = canceledBy;
    t.canceledAtIso = now;
    t.finishedAtIso = now;
    t.updatedAtIso = now;
    return "canceled";
  }

  async countMatching(filters: UsageCleanupFilters): Promise<number> {
    let n = 0;
    for (const log of this.deps.usageLogs) if (usageRowMatchesCleanup(log, filters)) n++;
    return n;
  }

  async deleteBatch(filters: UsageCleanupFilters, limit: number): Promise<number> {
    const logs = this.deps.usageLogs;
    let removed = 0;
    let write = 0;
    for (let read = 0; read < logs.length; read++) {
      const log = logs[read]!;
      if (removed < limit && usageRowMatchesCleanup(log, filters)) {
        removed++;
        continue;
      }
      logs[write++] = log;
    }
    logs.length = write;
    return removed;
  }
}
