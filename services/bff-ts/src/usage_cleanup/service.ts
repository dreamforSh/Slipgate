import type { UsageCleanupTask } from "@slipgate/contracts";
import { logger } from "../logging/logger.ts";
import type { ControlStore } from "../store/types.ts";

/**
 * Background worker of the usage cleanup tasks (contracts/usage_cleanup.ts). One task runs at a
 * time: claimed from the queue, its rows deleted in batches with the progress and a heartbeat
 * written after each batch, cancellation checked between batches, then marked succeeded and the
 * unsealed rollups of its range recomputed. A task whose worker died mid-way (no heartbeat for
 * STALE_AFTER_MS) is picked up again and resumed: the deletes are idempotent.
 */

const activeServices = new Set<UsageCleanupService>();

export function stopUsageCleanupServices(): void {
  for (const svc of activeServices) svc.stop();
}

export interface UsageCleanupServiceOptions {
  store: ControlStore;
  /** Rows per DELETE batch (default 5000). */
  batchSize?: number;
  /** Queue poll interval (default 10s); creating a task also wakes the worker at once. */
  intervalMs?: number;
  /** A running task without a heartbeat for this long is taken over (default 10 minutes). */
  staleAfterMs?: number;
}

export class UsageCleanupService {
  private readonly store: ControlStore;
  private readonly batchSize: number;
  private readonly intervalMs: number;
  private readonly staleAfterMs: number;
  private timer: ReturnType<typeof setInterval> | null = null;
  private running: Promise<UsageCleanupTask | null> | null = null;
  private stopped = false;

  constructor(opts: UsageCleanupServiceOptions) {
    this.store = opts.store;
    this.batchSize = Math.max(1, opts.batchSize ?? 5_000);
    this.intervalMs = opts.intervalMs ?? 10_000;
    this.staleAfterMs = opts.staleAfterMs ?? 10 * 60_000;
    activeServices.add(this);
  }

  start(): void {
    if (this.timer) return;
    this.stopped = false;
    this.timer = setInterval(() => this.kick(), this.intervalMs);
    (this.timer as { unref?: () => void }).unref?.();
    this.kick();
  }

  stop(): void {
    this.stopped = true;
    if (this.timer) {
      clearInterval(this.timer);
      this.timer = null;
    }
    activeServices.delete(this);
  }

  /** Wakes the worker (no-op while a task is being worked on). */
  kick(): void {
    void this.runOnce().catch((err) => logger.warn("usage_cleanup", "cleanup run failed", { error: err }));
  }

  /**
   * Claims and runs the next task to completion, returning it as it ended (null when the queue
   * was empty). Concurrent calls share the run in progress.
   */
  runOnce(): Promise<UsageCleanupTask | null> {
    if (this.running) return this.running;
    const run = this.claimAndRun().finally(() => {
      if (this.running === run) this.running = null;
    });
    this.running = run;
    return run;
  }

  /** Runs every queued task (tests, and draining after a burst of creates). */
  async drain(): Promise<void> {
    while (!this.stopped && (await this.runOnce()) !== null) {
      // keep going until the queue is empty
    }
  }

  private async claimAndRun(): Promise<UsageCleanupTask | null> {
    const cleanup = this.store.usageCleanup;
    const task = await cleanup.claimNextTask(this.staleAfterMs);
    if (!task) return null;
    let deleted = task.deletedRows;
    logger.info("usage_cleanup", "cleanup task started", { taskId: task.id, filters: task.filters, resumedFrom: deleted });
    try {
      for (;;) {
        if (this.stopped) {
          // Left running: the heartbeat goes stale and the next worker resumes it.
          return cleanup.getTask(task.id);
        }
        const current = await cleanup.getTask(task.id);
        if (!current || current.status !== "running") {
          logger.info("usage_cleanup", "cleanup task stopped", { taskId: task.id, status: current?.status ?? "missing", deleted });
          break;
        }
        const n = await cleanup.deleteBatch(task.filters, this.batchSize);
        deleted += n;
        if (n > 0) await cleanup.updateProgress(task.id, deleted);
        if (n < this.batchSize) {
          await cleanup.markSucceeded(task.id, deleted);
          logger.info("usage_cleanup", "cleanup task succeeded", { taskId: task.id, deleted });
          break;
        }
      }
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      await cleanup.markFailed(task.id, deleted, message).catch(() => undefined);
      logger.warn("usage_cleanup", "cleanup task failed", { taskId: task.id, deleted, error: err });
    }
    if (deleted > task.deletedRows || task.deletedRows > 0) {
      // Rows went (now or before a restart): charts of the range must not keep counting them.
      await this.store.usageRollups
        .recomputeRange(task.filters.startIso, task.filters.endIso)
        .catch((err) => logger.warn("usage_cleanup", "rollup recompute after cleanup failed", { taskId: task.id, error: err }));
    }
    return cleanup.getTask(task.id);
  }
}
