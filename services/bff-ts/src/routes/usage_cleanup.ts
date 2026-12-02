import type { Context, Hono } from "hono";
import type { z } from "zod";
import {
  CreateUsageCleanupTaskRequestSchema,
  USAGE_CLEANUP_MAX_OPEN_TASKS,
  UsageCleanupPreviewRequestSchema,
  UsageCleanupTaskListQuerySchema,
  usageCleanupTouchesQuotaHorizon,
  type UsageCleanupPreviewResponse,
} from "@slipgate/contracts";
import type { AuthEnv } from "../middleware/auth.ts";
import { StoreError, type ControlStore } from "../store/types.ts";
import type { UsageCleanupService } from "../usage_cleanup/service.ts";

/**
 * Admin usage cleanup tasks (sub2api parity): preview how many usage rows a filter matches, queue
 * a filtered delete, follow its progress and cancel it. The deletes run in the background
 * (usage_cleanup/service.ts). Mounted under /api/v1/admin/*, so only administrators get here.
 */
export interface UsageCleanupRouteContext {
  store: ControlStore;
  service: UsageCleanupService;
}

const BASE = "/api/v1/admin/usage/cleanup-tasks";

async function jsonBody<T extends z.ZodTypeAny>(c: Context, schema: T): Promise<z.output<T>> {
  let raw: unknown;
  try {
    raw = await c.req.json();
  } catch {
    throw new StoreError("bad_request", "Malformed JSON request body");
  }
  const parsed = schema.safeParse(raw);
  if (!parsed.success) {
    const message = parsed.error.issues
      .slice(0, 3)
      .map((i) => (i.path.length ? `${i.path.join(".")}: ${i.message}` : i.message))
      .join("; ");
    throw new StoreError("bad_request", message || "Invalid request");
  }
  return parsed.data;
}

export function registerUsageCleanupRoutes(app: Hono<AuthEnv>, ctx: UsageCleanupRouteContext): void {
  const tasks = ctx.store.usageCleanup;

  app.get(BASE, async (c) => {
    const q = UsageCleanupTaskListQuerySchema.parse(c.req.query());
    return c.json(await tasks.listTasks(q.page, q.pageSize));
  });

  app.post(`${BASE}/preview`, async (c) => {
    const filters = await jsonBody(c, UsageCleanupPreviewRequestSchema);
    const res: UsageCleanupPreviewResponse = {
      matched: await tasks.countMatching(filters),
      touchesQuotaHorizon: usageCleanupTouchesQuotaHorizon(filters.endIso),
    };
    return c.json(res);
  });

  app.post(BASE, async (c) => {
    const { allowRecent: _ack, ...filters } = await jsonBody(c, CreateUsageCleanupTaskRequestSchema);
    if ((await tasks.countOpenTasks()) >= USAGE_CLEANUP_MAX_OPEN_TASKS) {
      throw new StoreError("conflict", `At most ${USAGE_CLEANUP_MAX_OPEN_TASKS} cleanup tasks may be pending or running`);
    }
    const task = await tasks.createTask(filters, c.get("authUser").sub);
    ctx.service.kick();
    return c.json({ task }, 201);
  });

  app.post(`${BASE}/:id/cancel`, async (c) => {
    const id = c.req.param("id");
    const outcome = await tasks.cancelTask(id, c.get("authUser").sub);
    if (outcome === "not_found") throw new StoreError("not_found", "Cleanup task not found");
    if (outcome === "conflict") throw new StoreError("conflict", "The cleanup task already finished");
    return c.json({ task: await tasks.getTask(id) });
  });
}
