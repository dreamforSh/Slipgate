import type { ErrorPassthroughRule, ErrorPassthroughRuleInput } from "@slipgate/contracts";

/**
 * Global error passthrough rules (contracts/error_passthrough.ts): admin CRUD here, enabled rules
 * travel to slipgate-net in the data-plane snapshot. Implemented by MemoryErrorPassthroughStore
 * and PostgresErrorPassthroughStore (core.error_passthrough_rules).
 */
export interface ErrorPassthroughStore {
  /** Evaluation order: priority, then creation. */
  listRules(): Promise<ErrorPassthroughRule[]>;
  getRule(id: string): Promise<ErrorPassthroughRule | null>;
  countRules(): Promise<number>;
  createRule(input: ErrorPassthroughRuleInput): Promise<ErrorPassthroughRule>;
  /** not_found when the rule does not exist. */
  updateRule(id: string, input: ErrorPassthroughRuleInput): Promise<ErrorPassthroughRule>;
  /** not_found when the rule does not exist. */
  setRuleEnabled(id: string, enabled: boolean): Promise<ErrorPassthroughRule>;
  deleteRule(id: string): Promise<boolean>;
}

/** Evaluation order shared by both stores (and errorPassthroughSnapshotRules). */
export function compareErrorPassthroughRules(a: ErrorPassthroughRule, b: ErrorPassthroughRule): number {
  return a.priority - b.priority || a.createdAtIso.localeCompare(b.createdAtIso) || a.id.localeCompare(b.id);
}
