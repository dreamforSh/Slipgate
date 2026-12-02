import type {
  UpdateUsageRollupConfigRequest,
  UsageRollupBackfillResponse,
  UsageRollupCleanupRequest,
  UsageRollupCleanupResponse,
  UsageRollupSeriesQuery,
  UsageRollupSeriesResponse,
  UsageRollupStatus,
} from "@slipgate/contracts";

export interface UsageRollupBackfillInput {
  days?: number;
  sinceIso?: string;
  untilIso?: string;
  granularity: "hourly" | "daily" | "both";
}

export interface UsageRollupsStore {
  getStatus(): Promise<UsageRollupStatus>;
  updateConfig(req: UpdateUsageRollupConfigRequest): Promise<UsageRollupStatus>;
  backfill(req: UsageRollupBackfillInput): Promise<UsageRollupBackfillResponse>;
  cleanupUsageLogs(req: UsageRollupCleanupRequest): Promise<UsageRollupCleanupResponse>;
  /**
   * Rebuilds the unsealed hourly and daily buckets touching [sinceIso, untilIso) from the usage
   * logs left (drops them first, so a bucket whose rows are all gone disappears). Sealed buckets
   * are history and stay. Used after a usage cleanup task deleted rows in the range.
   */
  recomputeRange(sinceIso: string, untilIso: string): Promise<void>;
  querySeries(query: UsageRollupSeriesQuery): Promise<UsageRollupSeriesResponse>;
}

export interface MutableRollupBucket {
  bucketIso: string;
  userId: string;
  groupId: string;
  platform: string;
  publicModel: string;
  accountId: string;
  requests: number;
  errors: number;
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
  costNanoUsd: bigint;
  durationSumMs: number;
  durationCount: number;
  ttftSumMs: number;
  ttftCount: number;
}

export function roundOneDecimal(value: number): number {
  return Math.round(value * 10) / 10;
}

export function utcHourIso(ms: number): string {
  const d = new Date(ms);
  d.setUTCMinutes(0, 0, 0);
  return d.toISOString();
}

export function utcDayDateStr(ms: number): string {
  return new Date(ms).toISOString().slice(0, 10);
}

export function floorUtcHourDate(date: Date): Date {
  const d = new Date(date.getTime());
  d.setUTCMinutes(0, 0, 0);
  return d;
}

export function ceilUtcHourDate(date: Date): Date {
  const floor = floorUtcHourDate(date);
  return floor.getTime() < date.getTime() ? new Date(floor.getTime() + 3_600_000) : floor;
}

export function floorUtcDayDate(date: Date): Date {
  const d = new Date(date.getTime());
  d.setUTCHours(0, 0, 0, 0);
  return d;
}

const DAY_MS = 86_400_000;

/**
 * Retention cutoff of a cleanup: the UTC day boundary at or before `nowMs - retentionDays`, so a
 * cleanup only ever deletes whole UTC days and no hourly or daily bucket is left half-deleted.
 */
export function retentionCutoffDate(nowMs: number, retentionDays: number): Date {
  return floorUtcDayDate(new Date(nowMs - retentionDays * DAY_MS));
}

/**
 * Start of a backfill's aggregation range, never before the sealed horizon: buckets before it were
 * summarised from complete detail rows that a cleanup has since deleted (wholly or, when its time
 * budget ran out, partly), so recomputing them from what is left would shrink history.
 */
export function clampToSealed(aggSinceMs: number, sealedBeforeMs: number | null): number {
  return sealedBeforeMs !== null && sealedBeforeMs > aggSinceMs ? sealedBeforeMs : aggSinceMs;
}

export function ceilUtcDayDate(date: Date): Date {
  const floor = floorUtcDayDate(date);
  return floor.getTime() < date.getTime() ? new Date(floor.getTime() + 86_400_000) : floor;
}
