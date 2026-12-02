import { describe, expect, it } from "bun:test";
import type { ClashExitNode, ClashNodeTrafficHistory, ClashSubscription } from "@slipgate/contracts";
import { createBffApp } from "../app.ts";

const JSON_HEADERS = { "Content-Type": "application/json" };

async function adminApp() {
  const app = createBffApp({
    jwtSecret: "clash-traffic-jwt-secret-32-bytes-min",
    vaultSecret: "clash-traffic-vault-secret-32-bytes-min",
  });
  const initRes = await app.request("/api/v1/setup/initialize", {
    method: "POST",
    headers: JSON_HEADERS,
    body: JSON.stringify({ siteName: "Clash Traffic", adminEmail: "admin@traffic.test", adminPassword: "AdminPassword123!" }),
  });
  expect(initRes.status).toBe(201);
  const { accessToken } = (await initRes.json()) as { accessToken: string };
  const headers = { ...JSON_HEADERS, Authorization: `Bearer ${accessToken}` };
  const get = async <T>(path: string) => {
    const res = await app.request(path, { headers });
    return { status: res.status, body: (await res.json()) as T };
  };
  return { get };
}

function withNetEnv<T>(url: string | undefined, token: string | undefined, run: () => Promise<T>): Promise<T> {
  const saved = [process.env.SLIPGATE_NET_INTERNAL_URL, process.env.SLIPGATE_INTERNAL_TOKEN] as const;
  const set = (k: string, v: string | undefined) => (v === undefined ? delete process.env[k] : (process.env[k] = v));
  set("SLIPGATE_NET_INTERNAL_URL", url);
  set("SLIPGATE_INTERNAL_TOKEN", token);
  return run().finally(() => {
    set("SLIPGATE_NET_INTERNAL_URL", saved[0]);
    set("SLIPGATE_INTERNAL_TOKEN", saved[1]);
  });
}

describe("Clash subscription usage and node traffic", () => {
  it("serves sample usage, node totals and daily history in standalone mode", async () => {
    await withNetEnv(undefined, undefined, async () => {
      const { get } = await adminApp();
      const ov = await get<{ subscriptions: ClashSubscription[]; nodes: ClashExitNode[] }>("/api/v1/admin/clash/overview");
      expect(ov.status).toBe(200);
      const usage = ov.body.subscriptions[0]?.usage;
      expect(usage?.source).toBe("header");
      expect(usage?.totalBytes).toBe(1024 ** 4);
      expect(Date.parse(usage?.expireAt ?? "")).toBeGreaterThan(Date.now());
      const tokyo = ov.body.nodes.find((n) => n.nodeId === "node-tokyo-01");
      expect(tokyo?.traffic?.last30d.downloadBytes).toBeGreaterThan(tokyo?.traffic?.last7d.downloadBytes ?? 0);

      const history = await get<ClashNodeTrafficHistory>("/api/v1/admin/clash/nodes/node-tokyo-01/traffic?days=7");
      expect(history.status).toBe(200);
      expect(history.body.days).toHaveLength(7);
      expect(history.body.days.at(-1)?.downloadBytes).toBe(tokyo?.traffic?.today.downloadBytes ?? -1);
      expect((await get("/api/v1/admin/clash/nodes/node-tokyo-01/traffic")).body).toMatchObject({ nodeId: "node-tokyo-01" });
      expect((await get<{ days: unknown[] }>("/api/v1/admin/clash/nodes/node-tokyo-01/traffic")).body.days).toHaveLength(30);
      for (const bad of ["0", "91", "abc", "1.5"]) {
        expect((await get(`/api/v1/admin/clash/nodes/node-tokyo-01/traffic?days=${bad}`)).status).toBe(400);
      }
      expect((await get("/api/v1/admin/clash/nodes/node-missing/traffic")).status).toBe(404);
    });
  });

  it("forwards traffic history requests to slipgate-net", async () => {
    const seen: string[] = [];
    const netServer = Bun.serve({
      port: 0,
      fetch(req) {
        const url = new URL(req.url);
        if (!url.pathname.startsWith("/internal/net/clash")) return Response.json({ ok: true });
        seen.push(`${url.pathname}${url.search} ${req.headers.get("X-Slipgate-Internal-Token")}`);
        if (url.pathname.endsWith("/node-gone/traffic")) {
          return Response.json({ error: "clash_operation_failed", message: "clashpool: exit node not found" }, { status: 404 });
        }
        return Response.json({ nodeId: "node a", days: [{ date: "2026-12-02", uploadBytes: 1, downloadBytes: 2 }], totals: {} });
      },
    });
    try {
      await withNetEnv(`http://127.0.0.1:${netServer.port}`, "clash-traffic-token", async () => {
        const { get } = await adminApp();
        const ok = await get<{ days: unknown[] }>("/api/v1/admin/clash/nodes/node%20a/traffic?days=14");
        expect(ok.status).toBe(200);
        expect(ok.body.days).toHaveLength(1);
        expect(seen.at(-1)).toBe("/internal/net/clash/nodes/node%20a/traffic?days=14 clash-traffic-token");
        expect((await get("/api/v1/admin/clash/nodes/node-gone/traffic")).status).toBe(404);
        expect(seen.at(-1)).toBe("/internal/net/clash/nodes/node-gone/traffic?days=30 clash-traffic-token");
      });
    } finally {
      netServer.stop(true);
    }
  });
});
