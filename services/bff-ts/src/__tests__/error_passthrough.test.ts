import { describe, expect, it } from "bun:test";
import {
  errorPassthroughOutcome,
  errorPassthroughSnapshotRules,
  matchErrorPassthroughRule,
  UpsertErrorPassthroughRuleRequestSchema,
  type DataPlaneSyncSnapshot,
  type ErrorPassthroughRule,
  type ErrorPassthroughRuleListResponse,
} from "@slipgate/contracts";
import { createBffApp } from "../app.ts";
import { MemoryControlStore } from "../store/memory_store.ts";
import type { ControlStore } from "../store/types.ts";

/**
 * Global error passthrough rules: request validation, admin CRUD, snapshot publication in
 * evaluation order, and the shared matcher slipgate-net mirrors. Runs on Postgres too when a
 * preload installs a store factory.
 */

const JSON_HEADERS = { "Content-Type": "application/json" };
const INTERNAL = "error-passthrough-internal-token";

type StoreFactory = () => Promise<ControlStore>;

async function bootstrap() {
  const factory = (globalThis as { __slipgateTestStoreFactory?: StoreFactory }).__slipgateTestStoreFactory;
  const store = factory ? await factory() : new MemoryControlStore();
  const app = createBffApp({
    store,
    jwtSecret: "error-passthrough-jwt-secret-32-bytes",
    vaultSecret: "error-passthrough-vault-secret-32-bytes",
    internalToken: INTERNAL,
  });
  const call = async <T = Record<string, unknown>>(method: string, path: string, token?: string, body?: unknown) => {
    const headers: Record<string, string> = { ...JSON_HEADERS };
    if (token) headers.Authorization = `Bearer ${token}`;
    const res = await app.request(path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
    const text = await res.text();
    return { status: res.status, body: (text ? JSON.parse(text) : {}) as T };
  };
  const init = await call<{ accessToken: string }>("POST", "/api/v1/setup/initialize", undefined, {
    siteName: "Passthrough",
    adminEmail: "admin@passthrough.test",
    adminPassword: "AdminPassword123!",
    allowRegistration: true,
  });
  expect(init.status).toBe(201);
  const member = await call<{ accessToken: string }>("POST", "/api/v1/auth/register", undefined, {
    email: "member@passthrough.test",
    password: "MemberPassword123!",
  });
  expect(member.status).toBe(201);
  const snapshot = async () => {
    const res = await app.request("/api/v1/internal/dataplane/snapshot", { headers: { "X-Slipgate-Internal-Token": INTERNAL } });
    expect(res.status).toBe(200);
    return (await res.json()) as DataPlaneSyncSnapshot;
  };
  return { store, call, admin: init.body.accessToken, member: member.body.accessToken, snapshot };
}

describe("error passthrough rule contracts", () => {
  it("validates conditions and replacements and normalises lists", () => {
    const parsed = UpsertErrorPassthroughRuleRequestSchema.safeParse({
      name: "  Mask billing  ",
      errorCodes: [402, 402, 400],
      keywords: ["credit balance", "credit balance"],
      platforms: ["OpenAI", "openai", "Anthropic"],
      passthroughCode: false,
      responseCode: 503,
      passthroughBody: true,
      customMessage: "ignored while the body passes through",
    });
    expect(parsed.success).toBe(true);
    if (!parsed.success) return;
    expect(parsed.data.name).toBe("Mask billing");
    expect(parsed.data.errorCodes).toEqual([402, 400]);
    expect(parsed.data.keywords).toEqual(["credit balance"]);
    expect(parsed.data.platforms).toEqual(["openai", "anthropic"]);
    expect(parsed.data.responseCode).toBe(503);
    expect(parsed.data.customMessage).toBeNull();

    const issues = (input: Record<string, unknown>) => {
      const res = UpsertErrorPassthroughRuleRequestSchema.safeParse({ name: "x", ...input });
      return res.success ? [] : res.error.issues.map((i) => i.path.join("."));
    };
    expect(issues({})).toContain("errorCodes");
    expect(issues({ errorCodes: [399] })).toContain("errorCodes.0");
    expect(issues({ errorCodes: [500], passthroughCode: false })).toContain("responseCode");
    expect(issues({ keywords: ["x"], passthroughBody: false, customMessage: "" })).toContain("customMessage");
    expect(issues({ keywords: ["x"], passthroughCode: false, responseCode: 503, passthroughBody: false, customMessage: "busy" })).toEqual([]);
  });

  it("orders enabled rules for the snapshot and matches like slipgate-net", () => {
    const base = {
      keywords: [],
      matchMode: "any" as const,
      platforms: [],
      passthroughCode: true,
      responseCode: null,
      passthroughBody: true,
      customMessage: null,
      skipMonitoring: false,
      description: "",
      updatedAtIso: "2026-01-01T00:00:00.000Z",
    };
    const rules: ErrorPassthroughRule[] = [
      { ...base, id: "late", name: "late", enabled: true, priority: 10, errorCodes: [500], createdAtIso: "2026-01-02T00:00:00.000Z" },
      { ...base, id: "off", name: "off", enabled: false, priority: 0, errorCodes: [500], createdAtIso: "2026-01-01T00:00:00.000Z" },
      {
        ...base,
        id: "early",
        name: "early",
        enabled: true,
        priority: 10,
        errorCodes: [],
        keywords: ["Overloaded"],
        matchMode: "all",
        platforms: ["Anthropic"],
        passthroughCode: false,
        responseCode: 503,
        passthroughBody: false,
        customMessage: "busy",
        skipMonitoring: true,
        createdAtIso: "2026-01-01T00:00:00.000Z",
      },
    ];
    const snap = errorPassthroughSnapshotRules(rules);
    expect(snap.map((r) => r.id)).toEqual(["early", "late"]);
    expect(snap[0]).toMatchObject({ keywords: ["overloaded"], platforms: ["anthropic"], responseCode: 503, customMessage: "busy" });
    expect(snap[1]).toMatchObject({ responseCode: 0, customMessage: "" });

    expect(matchErrorPassthroughRule(snap, "anthropic", 529, '{"type":"OVERLOADED_error"}')?.id).toBe("early");
    expect(matchErrorPassthroughRule(snap, "openai", 529, "overloaded")).toBeNull();
    expect(matchErrorPassthroughRule(snap, "openai", 500, "boom")?.id).toBe("late");
    expect(matchErrorPassthroughRule(snap, "anthropic", 500, "x".repeat(9000) + "overloaded")?.id).toBe("late");

    expect(errorPassthroughOutcome(snap[0]!, 529, "upstream")).toEqual({ status: 503, message: "busy", recorded: false });
    expect(errorPassthroughOutcome(snap[1]!, 500, "upstream")).toEqual({ status: 500, message: "upstream", recorded: true });
    expect(errorPassthroughOutcome(null, 418, "teapot")).toEqual({ status: 418, message: "teapot", recorded: true });
  });
});

describe("error passthrough rule routes", () => {
  it("lets administrators manage rules and publishes enabled ones in the data-plane snapshot", async () => {
    const t = await bootstrap();
    try {
      const path = "/api/v1/admin/error-passthrough-rules";
      expect((await t.call("GET", path, t.member)).status).toBe(403);
      const empty = await t.call<ErrorPassthroughRuleListResponse>("GET", path, t.admin);
      expect(empty.body).toEqual({ items: [], max: 200 });
      expect((await t.snapshot()).errorPassthroughRules).toEqual([]);

      const bad = await t.call<{ message: string }>("POST", path, t.admin, { name: "no conditions" });
      expect(bad.status).toBe(400);
      expect(bad.body.message).toContain("errorCodes");

      const created = await t.call<{ rule: ErrorPassthroughRule }>("POST", path, t.admin, {
        name: "Mask billing",
        priority: 20,
        keywords: ["Credit Balance"],
        platforms: ["OpenAI"],
        passthroughCode: false,
        responseCode: 503,
        passthroughBody: false,
        customMessage: "服务暂时不可用",
        skipMonitoring: true,
        description: "Hide upstream billing errors",
      });
      expect(created.status).toBe(201);
      const billing = created.body.rule;
      expect(billing).toMatchObject({ enabled: true, platforms: ["openai"], responseCode: 503, customMessage: "服务暂时不可用" });

      const second = await t.call<{ rule: ErrorPassthroughRule }>("POST", path, t.admin, { name: "Keep 429", priority: 5, errorCodes: [429] });
      expect(second.status).toBe(201);

      let snap = await t.snapshot();
      expect(snap.errorPassthroughRules?.map((r) => r.name)).toEqual(["Keep 429", "Mask billing"]);
      expect(snap.errorPassthroughRules?.[1]).toMatchObject({ keywords: ["credit balance"], skipMonitoring: true, responseCode: 503 });

      // Switching off drops it from the snapshot; a full replace can switch it back and rename it.
      const off = await t.call<{ rule: ErrorPassthroughRule }>("PATCH", `${path}/${billing.id}`, t.admin, { enabled: false });
      expect(off.body.rule.enabled).toBe(false);
      snap = await t.snapshot();
      expect(snap.errorPassthroughRules?.map((r) => r.name)).toEqual(["Keep 429"]);
      const replaced = await t.call<{ rule: ErrorPassthroughRule }>("PUT", `${path}/${billing.id}`, t.admin, {
        name: "Mask billing (all)",
        priority: 1,
        errorCodes: [400, 402],
        keywords: ["credit"],
        matchMode: "all",
      });
      expect(replaced.status).toBe(200);
      expect(replaced.body.rule).toMatchObject({ enabled: true, passthroughCode: true, responseCode: null, customMessage: null, description: "" });
      snap = await t.snapshot();
      expect(snap.errorPassthroughRules?.map((r) => r.name)).toEqual(["Mask billing (all)", "Keep 429"]);

      expect((await t.call("PUT", `${path}/epr_missing`, t.admin, { name: "x", errorCodes: [500] })).status).toBe(404);
      expect((await t.call("PATCH", `${path}/epr_missing`, t.admin, { enabled: true })).status).toBe(404);
      expect((await t.call("DELETE", `${path}/${second.body.rule.id}`, t.admin)).status).toBe(200);
      expect((await t.call("DELETE", `${path}/${second.body.rule.id}`, t.admin)).status).toBe(404);
      const list = await t.call<ErrorPassthroughRuleListResponse>("GET", path, t.admin);
      expect(list.body.items.map((r) => r.id)).toEqual([billing.id]);
    } finally {
      await t.store.close();
    }
  });
});
