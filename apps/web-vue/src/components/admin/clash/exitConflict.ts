import { ClashExitConflictSchema, type ClashExitConflict } from "@slipgate/contracts";

type Translate = (key: string, params?: Record<string, unknown>) => string;

/** Accounts named in a conflict message before it collapses into "… and N more". */
const SHOWN_ACCOUNTS = 3;

/** The exit-conflict refusal of slipgate-net (409 when accepting a drifted exit), or null. */
export function parseExitConflict(data: unknown): ClashExitConflict | null {
  const parsed = ClashExitConflictSchema.safeParse(data);
  return parsed.success ? parsed.data : null;
}

/**
 * Explains an exit conflict in the console's language: which accounts keep the node off its new
 * exit and what to change first. `accountName` turns account IDs into names when the page has them.
 */
export function exitConflictText(
  conflict: ClashExitConflict,
  t: Translate,
  locale: string,
  accountName?: (id: string) => string | undefined,
): string {
  const label = (id: string) => accountName?.(id) || id;
  const names = conflict.accountIds.map(label);
  let accounts = formatList(names.slice(0, SHOWN_ACCOUNTS), locale);
  if (names.length > SHOWN_ACCOUNTS) {
    accounts = t("clash.exitConflict.more", { list: accounts, count: names.length, rest: names.length - SHOWN_ACCOUNTS });
  }
  const params = {
    ip: conflict.exitIp,
    accounts,
    holder: conflict.holderAccountId ? label(conflict.holderAccountId) : "",
    occupied: conflict.occupied ?? 0,
    limit: conflict.limit ?? 0,
  };
  switch (conflict.reason) {
    case "exit_shared":
      return t("clash.exitConflict.shared", params);
    case "exit_capacity_exceeded":
      return t("clash.exitConflict.capacity", params);
    default:
      return t("clash.exitConflict.reserved", params);
  }
}

function formatList(items: string[], locale: string): string {
  try {
    return new Intl.ListFormat(locale, { style: "short", type: "conjunction" }).format(items);
  } catch {
    return items.join(", ");
  }
}
