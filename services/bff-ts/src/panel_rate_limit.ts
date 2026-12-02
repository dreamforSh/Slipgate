import type { Context, Hono, MiddlewareHandler } from "hono";
import {
  isHeavyPanelPath,
  normalizePanelRateLimitSettings,
  UpdatePanelRateLimitSettingsRequestSchema,
  type PanelRateLimitSettings,
} from "@slipgate/contracts";
import type { AuthEnv } from "./middleware/auth.ts";
import { clientAddress, rateLimitBucket } from "./security/client_ip.ts";
import { isBlockedIpAddress } from "./security/ssrf.ts";
import { StoreError, type ControlStore } from "./store/types.ts";

/**
 * Console API rate limit (contracts/panel_rate_limit.ts): fixed one-minute windows kept in this
 * process, per user (admin API keys per key) for signed-in requests, plus a heavy budget for
 * aggregate endpoints, and per publicly routable client address for public and sign-in endpoints.
 * Settings are read through a short cache; a failed read keeps the last known settings (or the
 * defaults): the limit protects the console, it must never take it down.
 */

const BLOB_KEY = "panel_rate_limit";
const WINDOW_MS = 60_000;
const SETTINGS_TTL_MS = 30_000;
const MAX_KEYS = 100_000;
/** The settings endpoints stay reachable whatever the budgets are, so a bad value can be undone. */
const SETTINGS_PATH = "/api/v1/admin/panel-rate-limit";

export class PanelRateLimiter {
  private readonly windows = new Map<string, { count: number; resetAt: number }>();
  private cache: { at: number; value: Promise<PanelRateLimitSettings> } | null = null;
  private lastKnown: PanelRateLimitSettings | null = null;

  constructor(
    private readonly store: ControlStore,
    private readonly now: () => number = Date.now,
  ) {}

  settings(): Promise<PanelRateLimitSettings> {
    const nowMs = this.now();
    if (this.cache && nowMs - this.cache.at < SETTINGS_TTL_MS) return this.cache.value;
    const value = this.store.ops
      .getBlob(BLOB_KEY)
      .then((blob) => {
        const s = normalizePanelRateLimitSettings(blob);
        this.lastKnown = s;
        return s;
      })
      .catch(() => this.lastKnown ?? normalizePanelRateLimitSettings(null));
    this.cache = { at: nowMs, value };
    return value;
  }

  async update(patch: unknown): Promise<PanelRateLimitSettings> {
    const parsed = UpdatePanelRateLimitSettingsRequestSchema.safeParse(patch);
    if (!parsed.success) {
      const issue = parsed.error.issues[0];
      throw new StoreError("bad_request", issue ? `${issue.path.join(".") || "body"}: ${issue.message}` : "Invalid request");
    }
    const saved = await this.store.ops.updateBlob(BLOB_KEY, (current) => ({ ...normalizePanelRateLimitSettings(current), ...parsed.data }));
    const settings = normalizePanelRateLimitSettings(saved);
    this.lastKnown = settings;
    this.cache = { at: this.now(), value: Promise.resolve(settings) };
    return settings;
  }

  /** Counts one request in `key`'s window; the retry delay in seconds when over `limit`. */
  private hit(key: string, limit: number): number | null {
    const nowMs = this.now();
    const entry = this.windows.get(key);
    if (entry && entry.resetAt > nowMs) {
      entry.count += 1;
      return entry.count > limit ? Math.max(1, Math.ceil((entry.resetAt - nowMs) / 1000)) : null;
    }
    if (entry) this.windows.delete(key);
    if (this.windows.size >= MAX_KEYS) {
      // Insertion order is window-start order: drop expired windows, then the oldest, until there's room.
      for (const [k, v] of this.windows) {
        if (v.resetAt > nowMs && this.windows.size < MAX_KEYS) break;
        this.windows.delete(k);
      }
    }
    this.windows.set(key, { count: 1, resetAt: nowMs + WINDOW_MS });
    return null;
  }

  private refuse(c: Context, retryAfter: number): Response {
    c.header("Retry-After", String(retryAfter));
    return c.json({ error: "rate_limited", message: "Too many requests, please slow down and try again later" }, 429);
  }

  /** After the auth middleware of /api/v1/user/* and /api/v1/admin/*. */
  authenticated(): MiddlewareHandler<AuthEnv> {
    return async (c, next) => {
      const claims = c.get("authUser");
      if (!claims || c.req.path === SETTINGS_PATH) return next();
      const s = await this.settings();
      if (!s.enabled) return next();
      const viaKey = claims.authKind === "admin_api_key";
      if (s.exemptAdmin && !viaKey && claims.role === "admin") return next();
      const identity = viaKey ? `admin-key:${claims.jti}` : `user:${claims.sub}`;
      if (s.userRpm > 0) {
        const retry = this.hit(`global:${identity}`, s.userRpm);
        if (retry !== null) return this.refuse(c, retry);
      }
      if (s.heavyRpm > 0 && isHeavyPanelPath(c.req.path)) {
        const retry = this.hit(`heavy:${identity}`, s.heavyRpm);
        if (retry !== null) return this.refuse(c, retry);
      }
      return next();
    };
  }

  /** Public and sign-in endpoints: per client address, publicly routable addresses only. */
  publicIp(): MiddlewareHandler<AuthEnv> {
    return async (c, next) => {
      const s = await this.settings();
      if (!s.enabled || s.publicIpRpm <= 0) return next();
      const address = clientAddress(c);
      if (!address || address === "unknown" || isBlockedIpAddress(address)) return next();
      const retry = this.hit(`public:${rateLimitBucket(address)}`, s.publicIpRpm);
      return retry === null ? next() : this.refuse(c, retry);
    };
  }
}

/** Admin settings routes (mounted under the /api/v1/admin/* admin guard). */
export function registerPanelRateLimitRoutes(app: Hono<AuthEnv>, limiter: PanelRateLimiter): void {
  app.get(SETTINGS_PATH, async (c) => c.json(await limiter.settings()));
  app.put(SETTINGS_PATH, async (c) => {
    let body: unknown;
    try {
      body = await c.req.json();
    } catch {
      throw new StoreError("bad_request", "Malformed JSON request body");
    }
    return c.json(await limiter.update(body));
  });
}
