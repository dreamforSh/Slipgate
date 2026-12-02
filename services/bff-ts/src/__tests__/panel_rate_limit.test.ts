import { describe, expect, it } from "bun:test";
import {
  DEFAULT_PANEL_RATE_LIMIT_SETTINGS,
  isHeavyPanelPath,
  normalizePanelRateLimitSettings,
  type PanelRateLimitSettings,
} from "@slipgate/contracts";
import { createBffApp } from "../app.ts";
import { MemoryControlStore } from "../store/memory_store.ts";

/**
 * Console API rate limit: per-user and heavy budgets after sign-in, the admin exemption (not for
 * admin API keys), per-address budgets on public endpoints (public addresses only), and the
 * settings endpoint staying reachable.
 */

const JSON_HEADERS = { "Content-Type": "application/json" };
const fromPeer = (address: string) => ({ requestIP: () => ({ address, family: address.includes(":") ? "IPv6" : "IPv4", port: 40000 }) });

async function bootstrap() {
  const store = new MemoryControlStore();
  const app = createBffApp({ store, jwtSecret: "panel-rate-limit-jwt-secret-32-bytes", vaultSecret: "panel-rate-limit-vault-secret-32-bytes" });
  const call = async <T = Record<string, unknown>>(
    method: string,
    path: string,
    init: { token?: string; body?: unknown; peer?: string; headers?: Record<string, string> } = {},
  ) => {
    const headers: Record<string, string> = { ...JSON_HEADERS, ...(init.headers ?? {}) };
    if (init.token) headers.Authorization = `Bearer ${init.token}`;
    const res = await app.request(
      `http://panel.test${path}`,
      { method, headers, body: init.body === undefined ? undefined : JSON.stringify(init.body) },
      init.peer ? fromPeer(init.peer) : undefined,
    );
    const text = await res.text();
    return { status: res.status, body: (text ? JSON.parse(text) : {}) as T, headers: res.headers };
  };
  const init = await call<{ accessToken: string }>("POST", "/api/v1/setup/initialize", {
    body: { siteName: "Panel", adminEmail: "admin@panel.test", adminPassword: "AdminPassword123!", allowRegistration: true },
  });
  expect(init.status).toBe(201);
  const member = await call<{ accessToken: string }>("POST", "/api/v1/auth/register", {
    body: { email: "member@panel.test", password: "MemberPassword123!" },
  });
  expect(member.status).toBe(201);
  const setLimits = (patch: Partial<PanelRateLimitSettings>) => call<PanelRateLimitSettings>("PUT", "/api/v1/admin/panel-rate-limit", { token: init.body.accessToken, body: patch });
  return { store, call, admin: init.body.accessToken, member: member.body.accessToken, setLimits };
}

describe("panel rate limit contracts", () => {
  it("reads stored settings leniently and knows the heavy endpoints", () => {
    expect(normalizePanelRateLimitSettings(null)).toEqual(DEFAULT_PANEL_RATE_LIMIT_SETTINGS);
    expect(normalizePanelRateLimitSettings({ enabled: false, userRpm: 5, heavyRpm: 0, publicIpRpm: "x" })).toEqual({
      ...DEFAULT_PANEL_RATE_LIMIT_SETTINGS,
      enabled: false,
      heavyRpm: 0,
    });
    expect(isHeavyPanelPath("/api/v1/admin/usage/stats")).toBe(true);
    expect(isHeavyPanelPath("/api/v1/user/usage/export")).toBe(true);
    expect(isHeavyPanelPath("/api/v1/user/api-keys")).toBe(false);
    expect(isHeavyPanelPath("/api/v1/admin/usage/cleanup-tasks")).toBe(false);
  });
});

describe("panel rate limit", () => {
  it("throttles signed-in users per minute, charges heavy endpoints twice and spares administrators", async () => {
    const t = await bootstrap();
    const defaults = await t.call<PanelRateLimitSettings>("GET", "/api/v1/admin/panel-rate-limit", { token: t.admin });
    expect(defaults.body).toEqual(DEFAULT_PANEL_RATE_LIMIT_SETTINGS);
    expect((await t.call("GET", "/api/v1/admin/panel-rate-limit", { token: t.member })).status).toBe(403);
    expect((await t.setLimits({ userRpm: 3 })).status).toBe(400);

    const saved = await t.setLimits({ userRpm: 12, heavyRpm: 10 });
    expect(saved.status).toBe(200);
    expect(saved.body).toMatchObject({ enabled: true, userRpm: 12, heavyRpm: 10, publicIpRpm: 300 });

    // Heavy endpoint: 10 allowed, the 11th refused with a retry hint.
    for (let i = 0; i < 10; i++) expect((await t.call("GET", "/api/v1/user/usage", { token: t.member })).status).toBe(200);
    const heavy = await t.call<{ error: string }>("GET", "/api/v1/user/usage", { token: t.member });
    expect(heavy.status).toBe(429);
    expect(heavy.body.error).toBe("rate_limited");
    expect(Number(heavy.headers.get("retry-after"))).toBeGreaterThan(0);
    // The per-user budget (12) counted those 11 too: one light request left, then refused.
    expect((await t.call("GET", "/api/v1/user/api-keys", { token: t.member })).status).toBe(200);
    expect((await t.call("GET", "/api/v1/user/api-keys", { token: t.member })).status).toBe(429);

    // Administrators in the console are exempt by default.
    for (let i = 0; i < 15; i++) expect((await t.call("GET", "/api/v1/admin/users", { token: t.admin })).status).toBe(200);
    // Without the exemption they are counted too, but the settings endpoint always answers.
    expect((await t.setLimits({ exemptAdmin: false, userRpm: 10 })).status).toBe(200);
    let refused = false;
    for (let i = 0; i < 12; i++) if ((await t.call("GET", "/api/v1/admin/users", { token: t.admin })).status === 429) refused = true;
    expect(refused).toBe(true);
    const rescue = await t.setLimits({ enabled: false });
    expect(rescue.status).toBe(200);
    expect((await t.call("GET", "/api/v1/user/api-keys", { token: t.member })).status).toBe(200);
  });

  it("limits public endpoints per public client address only", async () => {
    const t = await bootstrap();
    expect((await t.setLimits({ publicIpRpm: 10 })).status).toBe(200);
    for (let i = 0; i < 10; i++) expect((await t.call("GET", "/api/v1/public/settings", { peer: "8.8.4.4" })).status).toBe(200);
    expect((await t.call("GET", "/api/v1/public/settings", { peer: "8.8.4.4" })).status).toBe(429);
    // Another address has its own budget; private / loopback peers (a reverse proxy) are never counted.
    expect((await t.call("GET", "/api/v1/public/settings", { peer: "1.1.1.1" })).status).toBe(200);
    for (let i = 0; i < 15; i++) expect((await t.call("GET", "/api/v1/public/settings", { peer: "10.0.0.5" })).status).toBe(200);
    for (let i = 0; i < 15; i++) expect((await t.call("GET", "/api/v1/public/settings", { peer: "127.0.0.1" })).status).toBe(200);
    // 0 switches the public budget off.
    expect((await t.setLimits({ publicIpRpm: 0 })).status).toBe(200);
    expect((await t.call("GET", "/api/v1/public/settings", { peer: "8.8.4.4" })).status).toBe(200);
  });
});
