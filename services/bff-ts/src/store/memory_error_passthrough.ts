import type { ErrorPassthroughRule, ErrorPassthroughRuleInput } from "@slipgate/contracts";
import { compareErrorPassthroughRules, type ErrorPassthroughStore } from "./error_passthrough_types.ts";
import { StoreError } from "./types.ts";

/** In-memory twin of PostgresErrorPassthroughStore (tests, no DATABASE_URL). */
export class MemoryErrorPassthroughStore implements ErrorPassthroughStore {
  private readonly rules = new Map<string, ErrorPassthroughRule>();
  /** Keeps creation order strict even when two rules are created within one millisecond. */
  private lastCreatedMs = 0;

  async listRules(): Promise<ErrorPassthroughRule[]> {
    return [...this.rules.values()].sort(compareErrorPassthroughRules).map((r) => structuredClone(r));
  }

  async getRule(id: string): Promise<ErrorPassthroughRule | null> {
    const rule = this.rules.get(id);
    return rule ? structuredClone(rule) : null;
  }

  async countRules(): Promise<number> {
    return this.rules.size;
  }

  async createRule(input: ErrorPassthroughRuleInput): Promise<ErrorPassthroughRule> {
    const nowMs = Math.max(Date.now(), this.lastCreatedMs + 1);
    this.lastCreatedMs = nowMs;
    const now = new Date(nowMs).toISOString();
    const rule: ErrorPassthroughRule = { id: `epr_${crypto.randomUUID()}`, ...structuredClone(input), createdAtIso: now, updatedAtIso: now };
    this.rules.set(rule.id, rule);
    return structuredClone(rule);
  }

  async updateRule(id: string, input: ErrorPassthroughRuleInput): Promise<ErrorPassthroughRule> {
    const current = this.rules.get(id);
    if (!current) throw new StoreError("not_found", `Error passthrough rule ${id} not found`);
    const next: ErrorPassthroughRule = { ...current, ...structuredClone(input), updatedAtIso: new Date().toISOString() };
    this.rules.set(id, next);
    return structuredClone(next);
  }

  async setRuleEnabled(id: string, enabled: boolean): Promise<ErrorPassthroughRule> {
    const current = this.rules.get(id);
    if (!current) throw new StoreError("not_found", `Error passthrough rule ${id} not found`);
    const next = { ...current, enabled, updatedAtIso: new Date().toISOString() };
    this.rules.set(id, next);
    return structuredClone(next);
  }

  async deleteRule(id: string): Promise<boolean> {
    return this.rules.delete(id);
  }
}
