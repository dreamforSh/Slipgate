import { z } from "zod";

/**
 * Global error passthrough rules (sub2api parity): how an upstream error that reaches the caller
 * is answered. They apply to the final upstream response only, after failover gave up or for an
 * error that never fails over, and never change which errors fail over or cool an account down.
 *
 * A rule matches on upstream HTTP status codes and/or case-insensitive keywords in the error body
 * (first 8 KiB): with matchMode "any" either kind of condition is enough, with "all" every kind
 * the rule configures must hold (a keyword list is still "any keyword"). An empty platform list
 * means every platform. The enabled rule with the lowest priority wins (ties: older first). A hit
 * keeps the upstream status or replaces it (responseCode), keeps the upstream message or replaces
 * it (customMessage), and can keep the error out of the request error center (skipMonitoring).
 * An error matching no rule is relayed exactly as before (upstream status and message).
 *
 * Pure ESM/Zod leaf module, shared by the BFF (storage, snapshot) and the console (editor and the
 * "try an error" box); slipgate-net mirrors matchErrorPassthroughRule in error_passthrough.go.
 */

/** Most rules the console keeps (they are evaluated in order on every upstream error). */
export const ERROR_PASSTHROUGH_MAX_RULES = 200;
/** Only the start of an error body is searched for keywords (errors don't hide past it). */
export const ERROR_PASSTHROUGH_BODY_MATCH_BYTES = 8 * 1024;

export const ErrorPassthroughMatchModeSchema = z.enum(["any", "all"]);
export type ErrorPassthroughMatchMode = z.infer<typeof ErrorPassthroughMatchModeSchema>;

const StatusCodeSchema = z.number().int().min(400).max(599);

export const ErrorPassthroughRuleSchema = z.object({
  id: z.string().min(1),
  name: z.string().min(1).max(100),
  enabled: z.boolean(),
  /** Lower runs first. */
  priority: z.number().int().min(0).max(10000),
  errorCodes: z.array(StatusCodeSchema),
  keywords: z.array(z.string()),
  matchMode: ErrorPassthroughMatchModeSchema,
  /** Provider ids (lower-case); empty = every platform. */
  platforms: z.array(z.string()),
  /** Keep the upstream status; when false `responseCode` is sent instead. */
  passthroughCode: z.boolean(),
  responseCode: StatusCodeSchema.nullable(),
  /** Keep the upstream message; when false `customMessage` is sent instead. */
  passthroughBody: z.boolean(),
  customMessage: z.string().nullable(),
  /** Matching errors are not recorded in the request error center. */
  skipMonitoring: z.boolean(),
  description: z.string(),
  createdAtIso: z.string(),
  updatedAtIso: z.string(),
});
export type ErrorPassthroughRule = z.infer<typeof ErrorPassthroughRuleSchema>;

function dedupe<T>(items: readonly T[]): T[] {
  return [...new Set(items)];
}

/** Create / replace body. Lists are trimmed, de-duplicated and platforms lower-cased. */
export const UpsertErrorPassthroughRuleRequestSchema = z
  .object({
    name: z.string().trim().min(1).max(100),
    enabled: z.boolean().default(true),
    priority: z.number().int().min(0).max(10000).default(100),
    errorCodes: z.array(StatusCodeSchema).max(50).default([]),
    keywords: z.array(z.string().trim().min(1).max(200)).max(50).default([]),
    matchMode: ErrorPassthroughMatchModeSchema.default("any"),
    platforms: z.array(z.string().trim().min(1).max(64)).max(40).default([]),
    passthroughCode: z.boolean().default(true),
    responseCode: StatusCodeSchema.nullable().default(null),
    passthroughBody: z.boolean().default(true),
    customMessage: z.string().trim().max(1000).nullable().default(null),
    skipMonitoring: z.boolean().default(false),
    description: z.string().trim().max(500).default(""),
  })
  .superRefine((val, ctx) => {
    if (val.errorCodes.length === 0 && val.keywords.length === 0) {
      ctx.addIssue({ code: z.ZodIssueCode.custom, path: ["errorCodes"], message: "Add at least one status code or keyword" });
    }
    if (!val.passthroughCode && val.responseCode === null) {
      ctx.addIssue({ code: z.ZodIssueCode.custom, path: ["responseCode"], message: "Choose the status code to answer with" });
    }
    if (!val.passthroughBody && !val.customMessage) {
      ctx.addIssue({ code: z.ZodIssueCode.custom, path: ["customMessage"], message: "Write the message to answer with" });
    }
  })
  .transform((val) => ({
    ...val,
    errorCodes: dedupe(val.errorCodes),
    keywords: dedupe(val.keywords),
    platforms: dedupe(val.platforms.map((p) => p.toLowerCase())),
    // A replacement is only kept while it is used.
    responseCode: val.passthroughCode ? null : val.responseCode,
    customMessage: val.passthroughBody ? null : val.customMessage || null,
  }));
export type UpsertErrorPassthroughRuleRequest = z.input<typeof UpsertErrorPassthroughRuleRequestSchema>;
export type ErrorPassthroughRuleInput = z.output<typeof UpsertErrorPassthroughRuleRequestSchema>;

/** PATCH body: switch a rule on or off without resending it. */
export const ToggleErrorPassthroughRuleRequestSchema = z.object({ enabled: z.boolean() });

export const ErrorPassthroughRuleListResponseSchema = z.object({
  items: z.array(ErrorPassthroughRuleSchema),
  max: z.number().int().positive(),
});
export type ErrorPassthroughRuleListResponse = z.infer<typeof ErrorPassthroughRuleListResponseSchema>;

/** An enabled rule as slipgate-net receives it in the data-plane snapshot (in evaluation order). */
export const DataPlaneSyncErrorPassthroughRuleSchema = z.object({
  id: z.string(),
  name: z.string(),
  errorCodes: z.array(z.number().int()),
  /** Lower-cased. */
  keywords: z.array(z.string()),
  matchMode: ErrorPassthroughMatchModeSchema,
  platforms: z.array(z.string()),
  passthroughCode: z.boolean(),
  /** 0 when the upstream status is kept. */
  responseCode: z.number().int(),
  passthroughBody: z.boolean(),
  /** "" when the upstream message is kept. */
  customMessage: z.string(),
  skipMonitoring: z.boolean(),
});
export type DataPlaneSyncErrorPassthroughRule = z.infer<typeof DataPlaneSyncErrorPassthroughRuleSchema>;

/** Enabled rules in evaluation order (priority, then creation), shaped for the snapshot. */
export function errorPassthroughSnapshotRules(rules: readonly ErrorPassthroughRule[]): DataPlaneSyncErrorPassthroughRule[] {
  return [...rules]
    .filter((r) => r.enabled)
    .sort((a, b) => a.priority - b.priority || a.createdAtIso.localeCompare(b.createdAtIso) || a.id.localeCompare(b.id))
    .map((r) => ({
      id: r.id,
      name: r.name,
      errorCodes: [...r.errorCodes],
      keywords: r.keywords.map((k) => k.toLowerCase()).filter(Boolean),
      matchMode: r.matchMode,
      platforms: r.platforms.map((p) => p.toLowerCase()),
      passthroughCode: r.passthroughCode,
      responseCode: r.passthroughCode ? 0 : (r.responseCode ?? 0),
      passthroughBody: r.passthroughBody,
      customMessage: r.passthroughBody ? "" : (r.customMessage ?? ""),
      skipMonitoring: r.skipMonitoring,
    }));
}

/**
 * The first snapshot rule matching an upstream error, or null; `rules` must already be in
 * evaluation order (errorPassthroughSnapshotRules). Mirrors slipgate-net's matcher.
 */
export function matchErrorPassthroughRule(
  rules: readonly DataPlaneSyncErrorPassthroughRule[],
  platform: string,
  status: number,
  body: string,
): DataPlaneSyncErrorPassthroughRule | null {
  const lowerPlatform = platform.trim().toLowerCase();
  let lowerBody: string | null = null;
  const bodyHas = (keywords: readonly string[]) => {
    lowerBody ??= body.slice(0, ERROR_PASSTHROUGH_BODY_MATCH_BYTES).toLowerCase();
    return keywords.some((k) => k !== "" && lowerBody!.includes(k));
  };
  for (const rule of rules) {
    if (rule.platforms.length > 0 && !rule.platforms.includes(lowerPlatform)) continue;
    const hasCodes = rule.errorCodes.length > 0;
    const hasKeywords = rule.keywords.length > 0;
    if (!hasCodes && !hasKeywords) continue;
    const codeHit = hasCodes && rule.errorCodes.includes(status);
    let hit: boolean;
    if (rule.matchMode === "all") {
      hit = (!hasCodes || codeHit) && (!hasKeywords || bodyHas(rule.keywords));
    } else {
      hit = codeHit || (hasKeywords && bodyHas(rule.keywords));
    }
    if (hit) return rule;
  }
  return null;
}

/** What the caller gets for an upstream error under a matched rule (null rule = relayed as is). */
export function errorPassthroughOutcome(
  rule: DataPlaneSyncErrorPassthroughRule | null,
  upstreamStatus: number,
  upstreamMessage: string,
): { status: number; message: string; recorded: boolean } {
  if (!rule) return { status: upstreamStatus, message: upstreamMessage, recorded: true };
  return {
    status: rule.passthroughCode || rule.responseCode <= 0 ? upstreamStatus : rule.responseCode,
    message: rule.passthroughBody || !rule.customMessage ? upstreamMessage : rule.customMessage,
    recorded: !rule.skipMonitoring,
  };
}
