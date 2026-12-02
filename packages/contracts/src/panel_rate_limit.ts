import { z } from "zod";

/**
 * Console (panel) API rate limit (sub2api parity): requests per minute to the BFF's /api/v1/*
 * endpoints, counted per signed-in user (admin API keys per key), with a stricter budget for heavy
 * aggregate endpoints (usage, dashboards, exports) charged on top, and a per-address budget for
 * the public and sign-in endpoints (only publicly routable client addresses are counted, so a
 * reverse proxy's internal address never throttles everyone). 0 = no limit for that budget. The
 * data plane (/v1/*) is never affected.
 */

export const PANEL_RATE_LIMIT_RPM_MAX = 100_000;
/** A non-zero budget below this would make the console itself unusable. */
export const PANEL_RATE_LIMIT_RPM_MIN = 10;

const RpmSchema = z
  .number()
  .int()
  .min(0)
  .max(PANEL_RATE_LIMIT_RPM_MAX)
  .refine((v) => v === 0 || v >= PANEL_RATE_LIMIT_RPM_MIN, { message: `Use 0 (no limit) or at least ${PANEL_RATE_LIMIT_RPM_MIN}` });

export const PanelRateLimitSettingsSchema = z.object({
  enabled: z.boolean(),
  /** Every signed-in console request, per user. */
  userRpm: RpmSchema,
  /** Heavy aggregate endpoints, per user, charged in addition to userRpm. */
  heavyRpm: RpmSchema,
  /** Public and sign-in endpoints, per client address. */
  publicIpRpm: RpmSchema,
  /** Administrators signed in to the console are not counted (admin API keys always are). */
  exemptAdmin: z.boolean(),
});
export type PanelRateLimitSettings = z.infer<typeof PanelRateLimitSettingsSchema>;

export const DEFAULT_PANEL_RATE_LIMIT_SETTINGS: PanelRateLimitSettings = {
  enabled: true,
  userRpm: 240,
  heavyRpm: 60,
  publicIpRpm: 300,
  exemptAdmin: true,
};

export const UpdatePanelRateLimitSettingsRequestSchema = PanelRateLimitSettingsSchema.partial();
export type UpdatePanelRateLimitSettingsRequest = z.infer<typeof UpdatePanelRateLimitSettingsRequestSchema>;

/** A stored document read leniently: unknown or invalid fields fall back to the defaults. */
export function normalizePanelRateLimitSettings(raw: unknown): PanelRateLimitSettings {
  const src = raw && typeof raw === "object" ? (raw as Record<string, unknown>) : {};
  const out: PanelRateLimitSettings = { ...DEFAULT_PANEL_RATE_LIMIT_SETTINGS };
  if (typeof src.enabled === "boolean") out.enabled = src.enabled;
  if (typeof src.exemptAdmin === "boolean") out.exemptAdmin = src.exemptAdmin;
  for (const key of ["userRpm", "heavyRpm", "publicIpRpm"] as const) {
    const parsed = RpmSchema.safeParse(src[key]);
    if (parsed.success) out[key] = parsed.data;
  }
  return out;
}

/** Aggregate endpoints that cost a heavy-budget request on top of the per-user one. */
const HEAVY_PATHS: RegExp[] = [
  /^\/api\/v1\/user\/usage(\/(query|export))?$/,
  /^\/api\/v1\/user\/dashboard$/,
  /^\/api\/v1\/admin\/usage(\/(query|stats|export))?$/,
  /^\/api\/v1\/admin\/dashboard\/stats$/,
  /^\/api\/v1\/admin\/user-stats\/(usage|live)$/,
  /^\/api\/v1\/admin\/ops\/overview$/,
  /^\/api\/v1\/admin\/ops\/request-errors\/summary$/,
  /^\/api\/v1\/admin\/usage-rollups\/series$/,
  /^\/api\/v1\/admin\/(redeem-codes|backup)\/export$/,
  /^\/api\/v1\/admin\/accounts\/export$/,
];

export function isHeavyPanelPath(path: string): boolean {
  return HEAVY_PATHS.some((re) => re.test(path));
}
