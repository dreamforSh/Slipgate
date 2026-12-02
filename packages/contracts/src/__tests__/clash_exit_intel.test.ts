import { describe, expect, it } from "bun:test";
import {
  ClashExitNodeSchema,
  ClashPlatformCheckOutcomeSchema,
  ClashPlatformCheckRequestSchema,
  EXIT_PLATFORMS,
  UpdateClashNodeRequestSchema,
} from "../index.ts";

const baseNode = {
  nodeId: "node-1",
  subscriptionId: "sub-1",
  name: "🇯🇵 Tokyo 01",
  proxySlotId: "slot-20001",
  listenerPort: 20001,
  exitIp: "203.0.113.10",
  latencyMs: 40,
  healthStatus: "healthy",
  driftUnconfirmed: false,
  boundAccounts: 2,
  maxAccounts: 3,
};

describe("ClashExitNodeSchema", () => {
  it("accepts unlimited capacity, hiding, country and platform checks", () => {
    const node = ClashExitNodeSchema.parse({
      ...baseNode,
      maxAccounts: 0,
      capacityMode: "unlimited",
      exitAccounts: 2,
      freeSlots: -1,
      hidden: true,
      countryCode: "JP",
      countrySource: "exit",
      platformChecks: [
        { platform: "openai", status: "available", reason: "api_reachable", httpStatus: 401, checkedAt: "2026-12-01T09:00:00Z" },
        { platform: "anthropic", status: "restricted", reason: "request_not_allowed", checkedAt: "2026-12-01T09:00:00Z" },
      ],
    });
    expect(node.maxAccounts).toBe(0);
    expect(node.platformChecks?.map((c) => c.status)).toEqual(["available", "restricted"]);
  });

  it("still reads nodes from an older slipgate-net", () => {
    const node = ClashExitNodeSchema.parse(baseNode);
    expect(node.capacityMode).toBeUndefined();
    expect(node.platformChecks).toBeUndefined();
  });

  it("rejects impossible values", () => {
    expect(ClashExitNodeSchema.safeParse({ ...baseNode, maxAccounts: -1 }).success).toBe(false);
    expect(ClashExitNodeSchema.safeParse({ ...baseNode, freeSlots: -2 }).success).toBe(false);
    expect(ClashExitNodeSchema.safeParse({ ...baseNode, countrySource: "guess" }).success).toBe(false);
    expect(
      ClashExitNodeSchema.safeParse({ ...baseNode, platformChecks: [{ platform: "openai", status: "maybe", checkedAt: "x" }] }).success,
    ).toBe(false);
  });
});

describe("UpdateClashNodeRequestSchema", () => {
  it("takes any subset of enabled / hidden / maxAccounts", () => {
    expect(UpdateClashNodeRequestSchema.parse({ enabled: false })).toEqual({ enabled: false });
    expect(UpdateClashNodeRequestSchema.parse({ hidden: true, maxAccounts: 5 })).toEqual({ hidden: true, maxAccounts: 5 });
    // null resets to the pool default, 0 lifts the cap.
    expect(UpdateClashNodeRequestSchema.parse({ maxAccounts: null })).toEqual({ maxAccounts: null });
    expect(UpdateClashNodeRequestSchema.parse({ maxAccounts: 0 })).toEqual({ maxAccounts: 0 });
  });

  it("rejects empty, unknown and out-of-range bodies", () => {
    expect(UpdateClashNodeRequestSchema.safeParse({}).success).toBe(false);
    expect(UpdateClashNodeRequestSchema.safeParse({ maxAccounts: -1 }).success).toBe(false);
    expect(UpdateClashNodeRequestSchema.safeParse({ maxAccounts: 1.5 }).success).toBe(false);
    expect(UpdateClashNodeRequestSchema.safeParse({ maxAccounts: 100_001 }).success).toBe(false);
    expect(UpdateClashNodeRequestSchema.safeParse({ hidden: true, weight: 3 }).success).toBe(false);
  });
});

describe("platform checks", () => {
  it("lists the four platforms and defaults to every enabled node", () => {
    expect([...EXIT_PLATFORMS]).toEqual(["openai", "anthropic", "gemini", "xai"]);
    expect(ClashPlatformCheckRequestSchema.parse({})).toEqual({ nodeIds: [] });
    expect(ClashPlatformCheckRequestSchema.safeParse({ nodeIds: Array.from({ length: 201 }, (_, i) => `n${i}`) }).success).toBe(false);
  });

  it("reads skipped outcomes", () => {
    const outcome = ClashPlatformCheckOutcomeSchema.parse({ nodeId: "n1", name: "A", checks: [], skipped: "node_disabled" });
    expect(outcome.skipped).toBe("node_disabled");
  });
});
