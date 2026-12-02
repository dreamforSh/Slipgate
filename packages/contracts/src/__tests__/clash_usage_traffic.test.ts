import { describe, expect, it } from "bun:test";
import {
  CLASH_TRAFFIC_MAX_DAYS,
  ClashExitNodeSchema,
  ClashNodeTrafficHistorySchema,
  ClashSubscriptionSchema,
} from "../index.ts";

const sub = {
  id: "sub-a",
  name: "Airport A",
  sourceKind: "url",
  userAgent: "clash.meta",
  excludeRegex: "",
  enabled: true,
  lastSyncAt: null,
  lastSyncStatus: "ok",
  lastNodeCount: 3,
  createdAt: "2026-12-01T00:00:00Z",
};
const counter = (up: number, down: number) => ({ uploadBytes: up, downloadBytes: down });

describe("Clash subscription usage", () => {
  it("reads header and info-node usage, and subscriptions without it", () => {
    const withHeader = ClashSubscriptionSchema.parse({
      ...sub,
      usage: {
        source: "header",
        uploadBytes: 1,
        downloadBytes: 2,
        totalBytes: 1_099_511_627_776,
        remainingBytes: 1_099_511_627_773,
        expireAt: "2027-03-01T00:00:00Z",
        updatedAt: "2026-12-02T08:00:00Z",
      },
    });
    expect(withHeader.usage?.totalBytes).toBe(1_099_511_627_776);
    const fromNames = ClashSubscriptionSchema.parse({
      ...sub,
      usage: { source: "node_name", uploadBytes: 0, downloadBytes: 0, totalBytes: 0, remainingBytes: -1, updatedAt: "2026-12-02T08:00:00Z" },
    });
    expect(fromNames.usage?.expireAt).toBeUndefined();
    expect(ClashSubscriptionSchema.parse(sub).usage).toBeUndefined();
  });

  it("rejects impossible usage", () => {
    const bad = { source: "header", uploadBytes: 0, downloadBytes: 0, totalBytes: 0, remainingBytes: -2, updatedAt: "x" };
    expect(ClashSubscriptionSchema.safeParse({ ...sub, usage: bad }).success).toBe(false);
    expect(ClashSubscriptionSchema.safeParse({ ...sub, usage: { ...bad, remainingBytes: 0, source: "guess" } }).success).toBe(false);
  });
});

describe("Clash node traffic", () => {
  const node = {
    nodeId: "node-1",
    subscriptionId: "sub-a",
    name: "Tokyo",
    proxySlotId: "slot-20001",
    listenerPort: 20001,
    exitIp: "203.0.113.10",
    latencyMs: 40,
    healthStatus: "healthy",
    driftUnconfirmed: false,
    boundAccounts: 1,
    maxAccounts: 1,
  };

  it("carries optional per-node totals", () => {
    const parsed = ClashExitNodeSchema.parse({
      ...node,
      traffic: { today: counter(1, 2), last7d: counter(3, 4), last30d: counter(5, 6) },
    });
    expect(parsed.traffic?.last30d.downloadBytes).toBe(6);
    expect(ClashExitNodeSchema.parse(node).traffic).toBeUndefined();
    expect(ClashExitNodeSchema.safeParse({ ...node, traffic: { today: counter(-1, 0), last7d: counter(0, 0), last30d: counter(0, 0) } }).success).toBe(false);
  });

  it("reads a daily history", () => {
    const history = ClashNodeTrafficHistorySchema.parse({
      nodeId: "node-1",
      days: [
        { date: "2026-12-01", ...counter(0, 0) },
        { date: "2026-12-02", ...counter(10, 20) },
      ],
      totals: { today: counter(10, 20), last7d: counter(10, 20), last30d: counter(10, 20) },
    });
    expect(history.days.map((d) => d.downloadBytes)).toEqual([0, 20]);
    expect(CLASH_TRAFFIC_MAX_DAYS).toBe(90);
  });
});
