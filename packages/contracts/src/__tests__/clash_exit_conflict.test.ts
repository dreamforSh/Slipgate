import { describe, expect, it } from "bun:test";
import { ClashExitConflictSchema } from "../index.ts";

describe("ClashExitConflictSchema", () => {
  it("parses the exit-conflict refusal slipgate-net sends when accepting a drifted exit", () => {
    const reserved = ClashExitConflictSchema.parse({
      error: "exit_conflict",
      reason: "exit_reserved",
      nodeId: "b",
      exitIp: "203.0.113.40",
      accountIds: ["acc-b"],
      holderAccountId: "acc-vm",
      message: "clashpool: exit is reserved by a VM slot (1-slot-1-egress): ...",
    });
    expect(reserved.holderAccountId).toBe("acc-vm");
    expect(reserved.limit).toBeUndefined();

    const capacity = ClashExitConflictSchema.parse({
      error: "exit_conflict",
      reason: "exit_capacity_exceeded",
      nodeId: "b",
      exitIp: "203.0.113.60",
      accountIds: ["acc-a", "acc-b"],
      occupied: 2,
      limit: 1,
      limitNodeId: "a",
      message: "clashpool: exit IP account capacity reached: ...",
    });
    expect(capacity).toMatchObject({ occupied: 2, limit: 1, limitNodeId: "a" });
  });

  it("does not match other clash errors or unknown reasons", () => {
    expect(ClashExitConflictSchema.safeParse({ error: "clash_operation_failed", message: "boom" }).success).toBe(false);
    expect(
      ClashExitConflictSchema.safeParse({
        error: "exit_conflict",
        reason: "exit_full",
        nodeId: "b",
        exitIp: "203.0.113.60",
        accountIds: [],
        message: "boom",
      }).success,
    ).toBe(false);
  });
});
