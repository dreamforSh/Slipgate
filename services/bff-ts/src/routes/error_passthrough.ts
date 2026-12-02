import type { Context, Hono } from "hono";
import type { z } from "zod";
import {
  ERROR_PASSTHROUGH_MAX_RULES,
  ToggleErrorPassthroughRuleRequestSchema,
  UpsertErrorPassthroughRuleRequestSchema,
  type ErrorPassthroughRuleListResponse,
} from "@slipgate/contracts";
import type { AuthEnv } from "../middleware/auth.ts";
import { StoreError, type ControlStore } from "../store/types.ts";

/**
 * Admin CRUD for the global error passthrough rules (sub2api parity). Every change is pushed to
 * slipgate-net in the next data-plane snapshot, where the enabled rules decide how an upstream
 * error reaching the caller is answered (contracts/error_passthrough.ts has the semantics).
 * Mounted under /api/v1/admin/*, so only administrators get here.
 */
export interface ErrorPassthroughRouteContext {
  store: ControlStore;
  /** Pushes a fresh snapshot to the data plane; never throws. */
  syncDataPlane: () => Promise<void>;
}

const BASE = "/api/v1/admin/error-passthrough-rules";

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

export function registerErrorPassthroughRoutes(app: Hono<AuthEnv>, ctx: ErrorPassthroughRouteContext): void {
  const rules = ctx.store.errorPassthrough;

  app.get(BASE, async (c) => {
    const res: ErrorPassthroughRuleListResponse = { items: await rules.listRules(), max: ERROR_PASSTHROUGH_MAX_RULES };
    return c.json(res);
  });

  app.post(BASE, async (c) => {
    const input = await jsonBody(c, UpsertErrorPassthroughRuleRequestSchema);
    if ((await rules.countRules()) >= ERROR_PASSTHROUGH_MAX_RULES) {
      throw new StoreError("conflict", `At most ${ERROR_PASSTHROUGH_MAX_RULES} error passthrough rules`);
    }
    const rule = await rules.createRule(input);
    await ctx.syncDataPlane();
    return c.json({ rule }, 201);
  });

  app.put(`${BASE}/:id`, async (c) => {
    const input = await jsonBody(c, UpsertErrorPassthroughRuleRequestSchema);
    const rule = await rules.updateRule(c.req.param("id"), input);
    await ctx.syncDataPlane();
    return c.json({ rule });
  });

  app.patch(`${BASE}/:id`, async (c) => {
    const { enabled } = await jsonBody(c, ToggleErrorPassthroughRuleRequestSchema);
    const rule = await rules.setRuleEnabled(c.req.param("id"), enabled);
    await ctx.syncDataPlane();
    return c.json({ rule });
  });

  app.delete(`${BASE}/:id`, async (c) => {
    if (!(await rules.deleteRule(c.req.param("id")))) throw new StoreError("not_found", "Error passthrough rule not found");
    await ctx.syncDataPlane();
    return c.json({ deleted: true });
  });
}
