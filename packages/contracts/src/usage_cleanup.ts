import { z } from "zod";
import { PageQuerySchema } from "./commerce.ts";

/**
 * Usage cleanup tasks (sub2api parity): an administrator deletes usage log rows matching a filter
 * (a required time range plus optional user / key / account / group / exact model / platform /
 * outcome) in the background, in batches, with progress and cancellation. Afterwards the hourly
 * and daily rollups of the range that are not sealed yet are recomputed, so charts match what is
 * left; sealed history (rolled up before the retention cleanup) stays as it was.
 *
 * Quota note: API key 5h / 1d / 7d windows, subscription and per-platform spend limits are summed
 * from the usage logs of the last USAGE_CLEANUP_QUOTA_HORIZON_DAYS days. Deleting rows in that
 * horizon lowers what those limits see, so a task reaching into it must say so (`allowRecent`).
 * Wallet balances and ledger entries are never touched.
 */

/** Longest range one task may cover. */
export const USAGE_CLEANUP_MAX_RANGE_DAYS = 366;
/** How far back usage-based limits look (API key windows, subscriptions, platform quotas). */
export const USAGE_CLEANUP_QUOTA_HORIZON_DAYS = 30;
/** Pending or running tasks allowed at once (they run one after another). */
export const USAGE_CLEANUP_MAX_OPEN_TASKS = 5;

const DAY_MS = 86_400_000;

export const UsageCleanupStatusSchema = z.enum(["pending", "running", "succeeded", "failed", "canceled"]);
export type UsageCleanupStatus = z.infer<typeof UsageCleanupStatusSchema>;

export const UsageCleanupOutcomeSchema = z.enum(["success", "error"]);
export type UsageCleanupOutcome = z.infer<typeof UsageCleanupOutcomeSchema>;

const IdFilterSchema = z
  .string()
  .trim()
  .max(128)
  .optional()
  .transform((v) => (v ? v : undefined));

/** What a task deletes: rows with startIso <= created_at < endIso matching every given filter. */
export const UsageCleanupFiltersSchema = z.object({
  startIso: z.string().datetime({ offset: true }),
  endIso: z.string().datetime({ offset: true }),
  userId: IdFilterSchema,
  apiKeyId: IdFilterSchema,
  accountId: IdFilterSchema,
  groupId: IdFilterSchema,
  /** Exact public model name (a cleanup never deletes by substring). */
  model: IdFilterSchema,
  platform: IdFilterSchema,
  /** success = status below 400, error = 400 and above. */
  outcome: UsageCleanupOutcomeSchema.optional(),
});
export type UsageCleanupFilters = z.infer<typeof UsageCleanupFiltersSchema>;

/** Whether a range ends inside the horizon usage-based limits are computed from. */
export function usageCleanupTouchesQuotaHorizon(endIso: string, nowMs: number = Date.now()): boolean {
  const end = Date.parse(endIso);
  return Number.isFinite(end) && end > nowMs - USAGE_CLEANUP_QUOTA_HORIZON_DAYS * DAY_MS;
}

function checkRange(val: { startIso: string; endIso: string }, ctx: z.RefinementCtx): void {
  const start = Date.parse(val.startIso);
  const end = Date.parse(val.endIso);
  if (!(end > start)) {
    ctx.addIssue({ code: z.ZodIssueCode.custom, path: ["endIso"], message: "The end must be after the start" });
    return;
  }
  if (end - start > USAGE_CLEANUP_MAX_RANGE_DAYS * DAY_MS) {
    ctx.addIssue({
      code: z.ZodIssueCode.custom,
      path: ["endIso"],
      message: `A cleanup covers at most ${USAGE_CLEANUP_MAX_RANGE_DAYS} days`,
    });
  }
}

/** POST …/cleanup-tasks/preview: how many rows the filters match now. */
export const UsageCleanupPreviewRequestSchema = UsageCleanupFiltersSchema.superRefine(checkRange);
export type UsageCleanupPreviewRequest = z.input<typeof UsageCleanupPreviewRequestSchema>;

export const UsageCleanupPreviewResponseSchema = z.object({
  matched: z.number().int().nonnegative(),
  touchesQuotaHorizon: z.boolean(),
});
export type UsageCleanupPreviewResponse = z.infer<typeof UsageCleanupPreviewResponseSchema>;

/** POST …/cleanup-tasks: the filters, plus the acknowledgement a range in the quota horizon needs. */
export const CreateUsageCleanupTaskRequestSchema = UsageCleanupFiltersSchema.extend({
  allowRecent: z.boolean().default(false),
}).superRefine((val, ctx) => {
  checkRange(val, ctx);
  if (!val.allowRecent && usageCleanupTouchesQuotaHorizon(val.endIso)) {
    ctx.addIssue({
      code: z.ZodIssueCode.custom,
      path: ["allowRecent"],
      message: `The range reaches into the last ${USAGE_CLEANUP_QUOTA_HORIZON_DAYS} days, which usage-based limits are computed from; confirm with allowRecent`,
    });
  }
});
export type CreateUsageCleanupTaskRequest = z.input<typeof CreateUsageCleanupTaskRequestSchema>;

export const UsageCleanupTaskSchema = z.object({
  id: z.string(),
  status: UsageCleanupStatusSchema,
  filters: UsageCleanupFiltersSchema,
  createdBy: z.string(),
  createdByEmail: z.string().nullable(),
  deletedRows: z.number().int().nonnegative(),
  errorMessage: z.string().nullable(),
  canceledBy: z.string().nullable(),
  canceledAtIso: z.string().nullable(),
  startedAtIso: z.string().nullable(),
  finishedAtIso: z.string().nullable(),
  createdAtIso: z.string(),
  updatedAtIso: z.string(),
});
export type UsageCleanupTask = z.infer<typeof UsageCleanupTaskSchema>;

export const UsageCleanupTaskListQuerySchema = PageQuerySchema;
export type UsageCleanupTaskListQuery = z.infer<typeof UsageCleanupTaskListQuerySchema>;

export const UsageCleanupTaskListResponseSchema = z.object({
  items: z.array(UsageCleanupTaskSchema),
  total: z.number().int().nonnegative(),
});
export type UsageCleanupTaskListResponse = z.infer<typeof UsageCleanupTaskListResponseSchema>;

/** Whether a task can still be canceled. */
export function usageCleanupTaskOpen(status: UsageCleanupStatus): boolean {
  return status === "pending" || status === "running";
}
