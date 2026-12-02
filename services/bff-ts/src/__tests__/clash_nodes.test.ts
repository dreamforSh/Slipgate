import { describe, expect, it } from "bun:test";
import type { ClashExitNode, ClashPlatformCheckOutcome } from "@slipgate/contracts";
import { createBffApp } from "../app.ts";

const JSON_HEADERS = { "Content-Type": "application/json" };

async function bootstrap(internalToken = "") {
  const app = createBffApp({
    jwtSecret: "clash-nodes-jwt-secret-32-bytes-min",
    vaultSecret: "clash-nodes-vault-secret-32-bytes-min",
    internalToken,
  });
  const initRes = await app.request("/api/v1/setup/initialize", {
    method: "POST",
    headers: JSON_HEADERS,
    body: JSON.stringify({
      siteName: "Clash Nodes Test",
      adminEmail: "admin@clash.test",
      adminPassword: "AdminPassword123!",
      allowRegistration: true,
    }),
  });
  expect(initRes.status).toBe(201);
  const { accessToken } = (await initRes.json()) as { accessToken: string };
  const admin = { ...JSON_HEADERS, Authorization: `Bearer ${accessToken}` };
  const regRes = await app.request("/api/v1/auth/register", {
    method: "POST",
    headers: JSON_HEADERS,
    body: JSON.stringify({ email: "user@clash.test", password: "UserPassword123!" }),
  });
  const user = { ...JSON_HEADERS, Authorization: `Bearer ${((await regRes.json()) as { accessToken: string }).accessToken}` };
  const call = async <T>(method: string, path: string, headers: Record<string, string>, body?: unknown) => {
    const res = await app.request(path, {
      method,
      headers,
      body: body === undefined ? undefined : typeof body === "string" ? body : JSON.stringify(body),
    });
    const text = await res.text();
    return { status: res.status, body: (text ? JSON.parse(text) : {}) as T };
  };
  return { admin, user, call };
}

describe("Clash node settings and platform checks", () => {
  it("serves enriched sample nodes and validates node patches in standalone mode", async () => {
    const savedUrl = process.env.SLIPGATE_NET_INTERNAL_URL;
    delete process.env.SLIPGATE_NET_INTERNAL_URL;
    try {
      const { admin, user, call } = await bootstrap();
      const ov = await call<{ nodes: ClashExitNode[] }>("GET", "/api/v1/admin/clash/overview", admin);
      expect(ov.status).toBe(200);
      const hk = ov.body.nodes.find((n) => n.nodeId === "node-hk-04");
      expect(hk?.hidden).toBe(true);
      expect(hk?.countryCode).toBe("HK");
      expect(hk?.platformChecks?.find((c) => c.platform === "openai")?.status).toBe("restricted");
      const us = ov.body.nodes.find((n) => n.nodeId === "node-us-03");
      expect(us?.capacityMode).toBe("unlimited");
      expect(us?.maxAccounts).toBe(0);
      expect(us?.freeSlots).toBe(-1);

      for (const bad of [{}, { maxAccounts: -1 }, { maxAccounts: 2.5 }, { hidden: "yes" }, { enabled: true, color: "red" }]) {
        const res = await call<{ error: string }>("PATCH", "/api/v1/admin/clash/nodes/node-hk-04", admin, bad);
        expect(res.status).toBe(400);
        expect(res.body.error).toBe("invalid_request");
      }
      const echoed = await call<Record<string, unknown>>("PATCH", "/api/v1/admin/clash/nodes/node-hk-04", admin, {
        hidden: false,
        maxAccounts: null,
      });
      expect(echoed.status).toBe(200);
      expect(echoed.body).toEqual({ nodeId: "node-hk-04", hidden: false, maxAccounts: null });

      const checked = await call<{ results: ClashPlatformCheckOutcome[] }>("POST", "/api/v1/admin/clash/nodes/platform-check", admin, {
        nodeIds: ["node-sg-02"],
      });
      expect(checked.status).toBe(200);
      expect(checked.body.results.map((r) => r.nodeId)).toEqual(["node-sg-02"]);
      expect(checked.body.results[0]?.checks.find((c) => c.platform === "anthropic")?.status).toBe("restricted");
      const all = await call<{ results: ClashPlatformCheckOutcome[] }>("POST", "/api/v1/admin/clash/nodes/platform-check", admin);
      expect(all.body.results.length).toBe(ov.body.nodes.length);
      expect((await call("POST", "/api/v1/admin/clash/nodes/platform-check", admin, "{not json")).status).toBe(400);
      expect((await call("POST", "/api/v1/admin/clash/nodes/platform-check", admin, { nodeIds: [""] })).status).toBe(400);

      // Users never reach these routes.
      expect((await call("PATCH", "/api/v1/admin/clash/nodes/node-hk-04", user, { hidden: true })).status).toBe(403);
      expect((await call("POST", "/api/v1/admin/clash/nodes/platform-check", user, {})).status).toBe(403);
    } finally {
      if (savedUrl === undefined) delete process.env.SLIPGATE_NET_INTERNAL_URL;
      else process.env.SLIPGATE_NET_INTERNAL_URL = savedUrl;
    }
  });

  it("forwards patches and platform checks to slipgate-net and relays its answer", async () => {
    const savedUrl = process.env.SLIPGATE_NET_INTERNAL_URL;
    // The Clash forwarder reads the token from the environment (as the supervisor sets it).
    const savedToken = process.env.SLIPGATE_INTERNAL_TOKEN;
    const seen: { method: string; path: string; body: string; token: string | null }[] = [];
    const netServer = Bun.serve({
      port: 0,
      async fetch(req) {
        const url = new URL(req.url);
        if (url.pathname === "/internal/net/dataplane/sync") return Response.json({ ok: true });
        seen.push({ method: req.method, path: url.pathname, body: await req.text(), token: req.headers.get("X-Slipgate-Internal-Token") });
        if (url.pathname === "/internal/net/clash/nodes/node-full") {
          return Response.json(
            { error: "clash_operation_failed", message: "clashpool: capacity below the accounts already on this exit" },
            { status: 409 },
          );
        }
        if (url.pathname === "/internal/net/clash/nodes/platform-check") {
          return Response.json({
            results: [{ nodeId: "node-a", name: "A", checks: [{ platform: "xai", status: "available", reason: "api_reachable", checkedAt: "2026-12-01T00:00:00Z" }] }],
          });
        }
        return Response.json({ nodeId: "node-a", hidden: true, node: { nodeId: "node-a", capacityMode: "default" } });
      },
    });
    try {
      delete process.env.SLIPGATE_NET_INTERNAL_URL;
      const { admin, call } = await bootstrap("clash-nodes-internal-token");
      process.env.SLIPGATE_NET_INTERNAL_URL = `http://127.0.0.1:${netServer.port}`;
      process.env.SLIPGATE_INTERNAL_TOKEN = "clash-nodes-internal-token";

      const patched = await call<{ node: { capacityMode: string } }>("PATCH", "/api/v1/admin/clash/nodes/node-a", admin, {
        hidden: true,
        maxAccounts: null,
      });
      expect(patched.status).toBe(200);
      expect(patched.body.node.capacityMode).toBe("default");
      expect(seen.at(-1)).toEqual({
        method: "PATCH",
        path: "/internal/net/clash/nodes/node-a",
        body: JSON.stringify({ hidden: true, maxAccounts: null }),
        token: "clash-nodes-internal-token",
      });

      const refused = await call<{ message: string }>("PATCH", "/api/v1/admin/clash/nodes/node-full", admin, { maxAccounts: 1 });
      expect(refused.status).toBe(409);
      expect(refused.body.message).toContain("capacity below");

      const checked = await call<{ results: ClashPlatformCheckOutcome[] }>("POST", "/api/v1/admin/clash/nodes/platform-check", admin, {
        nodeIds: ["node-a"],
      });
      expect(checked.status).toBe(200);
      expect(checked.body.results[0]?.checks[0]?.platform).toBe("xai");
      expect(seen.at(-1)?.body).toBe(JSON.stringify({ nodeIds: ["node-a"] }));
    } finally {
      netServer.stop(true);
      if (savedUrl === undefined) delete process.env.SLIPGATE_NET_INTERNAL_URL;
      else process.env.SLIPGATE_NET_INTERNAL_URL = savedUrl;
      if (savedToken === undefined) delete process.env.SLIPGATE_INTERNAL_TOKEN;
      else process.env.SLIPGATE_INTERNAL_TOKEN = savedToken;
    }
  });
});
