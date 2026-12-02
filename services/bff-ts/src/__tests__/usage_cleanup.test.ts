import { describe, expect, it } from "bun:test";
import {
  CreateUsageCleanupTaskRequestSchema,
  usageCleanupTouchesQuotaHorizon,
  type UsageCleanupPreviewResponse,
  type UsageCleanupTask,
  type UsageCleanupTaskListResponse,
  type UsageRollupSeriesResponse,
} from "@slipgate/contracts";
import { createBffApp } from "../app.ts";
import { MemoryControlStore } from "../store/memory_store.ts";
import type { ControlStore } from "../store/types.ts";
import { UsageCleanupService } from "../usage_cleanup/service.ts";

/**
 * Usage cleanup tasks: validation (range, quota-horizon acknowledgement), preview counts, the
 * batched background delete with progress, cancellation, the open-task cap, and the rollup
 * recompute afterwards. Runs on Postgres too when a preload installs a store factory.
 */

const JSON_HEADERS = { "Content-Type": "application/json" };
const DAY = 86_400_000;
const BASE = "/api/v1/admin/usage/cleanup-tasks";

/** A worker that only runs when the test says so (creating a task does not wake it). */
class ManualCleanupService extends UsageCleanupService {
  override kick(): void {}
}

type StoreFactory = () => Promise<ControlStore>;

async function bootstrap() {
  const factory = (globalThis as { __slipgateTestStoreFactory?: StoreFactory }).__slipgateTestStoreFactory;
  const store = factory ? await factory() : new MemoryControlStore();
  const worker = new ManualCleanupService({ store, batchSize: 2 });
  const app = createBffApp({
    store,
    jwtSecret: "usage-cleanup-test-jwt-secret-32-bytes",
    vaultSecret: "usage-cleanup-test-vault-secret-32-bytes",
    usageCleanupService: worker,
  });
  const call = async <T = Record<string, unknown>>(method: string, path: string, token?: string, body?: unknown) => {
    const headers: Record<string, string> = { ...JSON_HEADERS };
    if (token) headers.Authorization = `Bearer ${token}`;
    const res = await app.request(path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
    const text = await res.text();
    return { status: res.status, body: (text ? JSON.parse(text) : {}) as T };
  };
  const init = await call<{ accessToken: string; user: { id: string } }>("POST", "/api/v1/setup/initialize", undefined, {
    siteName: "Cleanup",
    adminEmail: "admin@cleanup.test",
    adminPassword: "AdminPassword123!",
    allowRegistration: true,
  });
  expect(init.status).toBe(201);
  const member = await call<{ accessToken: string; user: { id: string } }>("POST", "/api/v1/auth/register", undefined, {
    email: "member@cleanup.test",
    password: "MemberPassword123!",
  });
  expect(member.status).toBe(201);
  const admin = init.body.accessToken;
  const group = await call<{ group: { id: string } }>("POST", "/api/v1/admin/groups", admin, { name: "Cleanup Group", platform: "openai" });
  expect(group.status).toBe(201);
  const key = await call<{ item: { id: string } }>("POST", "/api/v1/user/api-keys", member.body.accessToken, { groupId: group.body.group.id, name: "k" });
  expect(key.status).toBe(201);

  let seq = 0;
  /** One settled turn, moved to `daysAgo`. */
  const seed = async (daysAgo: number, model: string, statusCode = 200, userId = member.body.user.id) => {
    const requestId = `req_cleanup_${++seq}`;
    await store.recordTurnSettlement({
      settlementId: `stl_cleanup_${seq}`,
      coreSettled: false,
      requestId,
      userId,
      apiKeyId: key.body.item.id,
      accountId: "acc_cleanup",
      groupId: group.body.group.id,
      platform: "openai",
      publicModel: model,
      upstreamModel: model,
      ingressCodec: "openai_chat",
      egressCodec: "openai_chat",
      inputTokens: 100,
      outputTokens: 10,
      cacheReadTokens: 0,
      cacheWriteTokens: 0,
      costNanoUsd: "1000",
      ttftMs: 50,
      durationMs: 100,
      window5hUsedBps: 0,
      window7dUsedBps: 0,
      statusCode,
    });
    const at = new Date(Date.now() - daysAgo * DAY);
    const sql = (store as unknown as { sql?: (...args: unknown[]) => Promise<unknown> }).sql;
    if (sql) {
      await sql`UPDATE core.usage_logs SET created_at = ${at} WHERE request_id = ${requestId}`;
    } else {
      const row = (store as unknown as { usageLogs: { requestId: string; createdAtIso: string }[] }).usageLogs.find((l) => l.requestId === requestId);
      row!.createdAtIso = at.toISOString();
    }
    return requestId;
  };
  const range = (fromDaysAgo: number, toDaysAgo: number) => ({
    startIso: new Date(Date.now() - fromDaysAgo * DAY).toISOString(),
    endIso: new Date(Date.now() - toDaysAgo * DAY).toISOString(),
  });
  return { store, worker, call, admin, member: member.body.accessToken, memberId: member.body.user.id, seed, range };
}

describe("usage cleanup contracts", () => {
  it("checks the range and asks for an acknowledgement inside the quota horizon", () => {
    const now = Date.now();
    const iso = (daysAgo: number) => new Date(now - daysAgo * DAY).toISOString();
    expect(usageCleanupTouchesQuotaHorizon(iso(31), now)).toBe(false);
    expect(usageCleanupTouchesQuotaHorizon(iso(29), now)).toBe(true);
    const issues = (input: Record<string, unknown>) => {
      const res = CreateUsageCleanupTaskRequestSchema.safeParse(input);
      return res.success ? [] : res.error.issues.map((i) => i.path.join("."));
    };
    expect(issues({ startIso: iso(40), endIso: iso(35) })).toEqual([]);
    expect(issues({ startIso: iso(35), endIso: iso(40) })).toContain("endIso");
    expect(issues({ startIso: iso(800), endIso: iso(40) })).toContain("endIso");
    expect(issues({ startIso: iso(10), endIso: iso(1) })).toContain("allowRecent");
    expect(issues({ startIso: iso(10), endIso: iso(1), allowRecent: true })).toEqual([]);
    const parsed = CreateUsageCleanupTaskRequestSchema.parse({ startIso: iso(40), endIso: iso(35), userId: "  ", model: " gpt-4o " });
    expect(parsed.userId).toBeUndefined();
    expect(parsed.model).toBe("gpt-4o");
  });
});

describe("usage cleanup tasks", () => {
  it("previews, deletes matching rows in batches and recomputes the range's rollups", async () => {
    const t = await bootstrap();
    try {
      // Members can't see or start cleanups.
      expect((await t.call("GET", BASE, t.member)).status).toBe(403);
      expect((await t.call("POST", BASE, t.member, t.range(40, 35))).status).toBe(403);

      await t.seed(39, "gpt-4o");
      await t.seed(38, "gpt-4o");
      await t.seed(37, "gpt-4o", 502);
      await t.seed(36, "gpt-4o-mini");
      const recent = await t.seed(2, "gpt-4o");
      expect(recent).toBeTruthy();

      // Rollups before the cleanup count every row.
      expect((await t.call("POST", "/api/v1/admin/usage-rollups/backfill", t.admin, { days: 60, granularity: "both" })).status).toBe(200);
      const seriesBefore = await t.call<UsageRollupSeriesResponse>("GET", "/api/v1/admin/usage-rollups/series?granularity=daily&days=60", t.admin);
      const totalBefore = seriesBefore.body.points.reduce((n, p) => n + p.requests, 0);
      expect(totalBefore).toBe(5);

      const filters = { ...t.range(40, 35), model: "gpt-4o" };
      const preview = await t.call<UsageCleanupPreviewResponse>("POST", `${BASE}/preview`, t.admin, filters);
      expect(preview.status).toBe(200);
      expect(preview.body).toEqual({ matched: 3, touchesQuotaHorizon: false });
      const errorsOnly = await t.call<UsageCleanupPreviewResponse>("POST", `${BASE}/preview`, t.admin, { ...filters, outcome: "error" });
      expect(errorsOnly.body.matched).toBe(1);

      // A range reaching into the last 30 days needs the acknowledgement.
      const recentRange = { ...t.range(5, 0), model: "gpt-4o" };
      const refused = await t.call<{ message: string }>("POST", BASE, t.admin, recentRange);
      expect(refused.status).toBe(400);
      expect(refused.body.message).toContain("allowRecent");
      expect((await t.call<UsageCleanupPreviewResponse>("POST", `${BASE}/preview`, t.admin, recentRange)).body.touchesQuotaHorizon).toBe(true);

      const created = await t.call<{ task: UsageCleanupTask }>("POST", BASE, t.admin, filters);
      expect(created.status).toBe(201);
      expect(created.body.task).toMatchObject({ status: "pending", deletedRows: 0, createdByEmail: "admin@cleanup.test" });
      expect(created.body.task.filters).toEqual({ startIso: filters.startIso, endIso: filters.endIso, model: "gpt-4o" });

      await t.worker.drain();
      const list = await t.call<UsageCleanupTaskListResponse>("GET", BASE, t.admin);
      expect(list.body.total).toBe(1);
      const done = list.body.items[0]!;
      expect(done.status).toBe("succeeded");
      expect(done.deletedRows).toBe(3);
      expect(done.startedAtIso).toBeTruthy();
      expect(done.finishedAtIso).toBeTruthy();

      // Only the matching rows went; the other model and the recent row stay.
      expect((await t.call<UsageCleanupPreviewResponse>("POST", `${BASE}/preview`, t.admin, filters)).body.matched).toBe(0);
      expect((await t.call<UsageCleanupPreviewResponse>("POST", `${BASE}/preview`, t.admin, t.range(40, 35))).body.matched).toBe(1);
      const seriesAfter = await t.call<UsageRollupSeriesResponse>("GET", "/api/v1/admin/usage-rollups/series?granularity=daily&days=60", t.admin);
      expect(seriesAfter.body.points.reduce((n, p) => n + p.requests, 0)).toBe(2);

      // A finished task can't be canceled; an unknown one is a 404.
      expect((await t.call("POST", `${BASE}/${done.id}/cancel`, t.admin)).status).toBe(409);
      expect((await t.call("POST", `${BASE}/uct_missing/cancel`, t.admin)).status).toBe(404);
    } finally {
      await t.store.close();
    }
  });

  it("cancels queued tasks and caps how many may be open", async () => {
    const t = await bootstrap();
    try {
      await t.seed(50, "gpt-4o");
      const filters = t.range(60, 40);
      const first = await t.call<{ task: UsageCleanupTask }>("POST", BASE, t.admin, filters);
      expect(first.status).toBe(201);
      const canceled = await t.call<{ task: UsageCleanupTask }>("POST", `${BASE}/${first.body.task.id}/cancel`, t.admin);
      expect(canceled.status).toBe(200);
      expect(canceled.body.task).toMatchObject({ status: "canceled", deletedRows: 0 });
      expect(canceled.body.task.canceledAtIso).toBeTruthy();
      // Idempotent.
      expect((await t.call("POST", `${BASE}/${first.body.task.id}/cancel`, t.admin)).status).toBe(200);
      // The worker skips it: nothing is deleted.
      await t.worker.drain();
      expect((await t.call<UsageCleanupPreviewResponse>("POST", `${BASE}/preview`, t.admin, filters)).body.matched).toBe(1);

      for (let i = 0; i < 5; i++) expect((await t.call("POST", BASE, t.admin, filters)).status).toBe(201);
      const capped = await t.call<{ message: string }>("POST", BASE, t.admin, filters);
      expect(capped.status).toBe(409);
      // Draining runs them one after another; the first does the work, the rest find nothing left.
      await t.worker.drain();
      const list = await t.call<UsageCleanupTaskListResponse>("GET", `${BASE}?pageSize=10`, t.admin);
      expect(list.body.total).toBe(6);
      expect(list.body.items.filter((x) => x.status === "succeeded").map((x) => x.deletedRows).sort()).toEqual([0, 0, 0, 0, 1]);
      expect((await t.call("POST", BASE, t.admin, filters)).status).toBe(201);
    } finally {
      await t.store.close();
    }
  });
});
