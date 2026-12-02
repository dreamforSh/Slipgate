import type { ClashExitNode } from "@slipgate/contracts";
import { countryName, normalizeCountry } from "../../../lib/countries";
import { platformState } from "./platforms";

/**
 * Filtering and sorting of exit nodes (Clash nodes and static IPs), shared by the proxy pages and
 * the account exit picker.
 */

/** One status per node, most actionable first: disabled > drift > unprobed > health. */
export type NodeStatus = "disabled" | "drift" | "unprobed" | "healthy" | "degraded" | "unhealthy";
export const NODE_STATUSES: NodeStatus[] = ["healthy", "degraded", "unhealthy", "unprobed", "drift", "disabled"];

export function nodeStatus(n: ClashExitNode): NodeStatus {
  if (n.enabled === false) return "disabled";
  if (n.driftUnconfirmed) return "drift";
  if (!n.exitIp) return "unprobed";
  if (n.healthStatus === "healthy") return "healthy";
  if (n.healthStatus === "degraded") return "degraded";
  return "unhealthy";
}

/* ---------------- Capacity ---------------- */

/** The node's cap for display: "3", or "∞" when unlimited (maxAccounts 0). */
export function nodeCapLabel(n: ClashExitNode): string {
  return n.maxAccounts > 0 ? String(n.maxAccounts) : "∞";
}

/**
 * Primary accounts the node can still take (Infinity = unlimited). slipgate-net's freeSlots also
 * counts accounts on other nodes with the same exit IP and VM slot reservations; older versions
 * only report bound / max.
 */
export function nodeFreeSlots(n: ClashExitNode): number {
  if (typeof n.freeSlots === "number") return n.freeSlots < 0 ? Number.POSITIVE_INFINITY : n.freeSlots;
  if (n.maxAccounts <= 0) return Number.POSITIVE_INFINITY;
  return Math.max(0, n.maxAccounts - n.boundAccounts);
}

/** Occupancy: no account, some (room left), or no room left (cap reached, shared IP full, VM slot). */
export type NodeBindState = "free" | "partial" | "full";
export type NodeBindFilter = "all" | "bound" | "free" | "full";
export const NODE_BIND_FILTERS: NodeBindFilter[] = ["all", "bound", "free", "full"];

export function nodeBindState(n: ClashExitNode): NodeBindState {
  if (nodeFreeSlots(n) <= 0) return "full";
  return n.boundAccounts > 0 ? "partial" : "free";
}

/* ---------------- Filter ---------------- */

/** visible: hidden nodes left out (default); all: both; hidden: only hidden ones. */
export type NodeVisibility = "visible" | "all" | "hidden";

export interface NodeFilter {
  query: string;
  status: "all" | NodeStatus;
  bind: NodeBindFilter;
  /** Proxy type (vmess, trojan, socks5…) or "all". */
  type: string;
  /** Subscription id or "all". */
  subscriptionId: string;
  /** ISO 3166-1 alpha-2 exit country, "unknown" (none known) or "all". */
  country: string;
  /** "<platform>:<state>" such as "anthropic:available", or "all". */
  platform: string;
  visibility: NodeVisibility;
}

export const EMPTY_NODE_FILTER: NodeFilter = {
  query: "",
  status: "all",
  bind: "all",
  type: "all",
  subscriptionId: "all",
  country: "all",
  platform: "all",
  visibility: "visible",
};

export function nodeFilterActive(f: NodeFilter): boolean {
  return (
    !!f.query.trim() ||
    f.status !== "all" ||
    f.bind !== "all" ||
    f.type !== "all" ||
    f.subscriptionId !== "all" ||
    f.country !== "all" ||
    f.platform !== "all" ||
    f.visibility !== "visible"
  );
}

/**
 * `extraText` adds searchable text per node (e.g. subscription and bound account names).
 */
export function matchesNode(n: ClashExitNode, f: NodeFilter, extraText = ""): boolean {
  if (f.visibility === "visible" && n.hidden) return false;
  if (f.visibility === "hidden" && !n.hidden) return false;
  if (f.status !== "all" && nodeStatus(n) !== f.status) return false;
  if (f.bind !== "all") {
    const state = nodeBindState(n);
    if (f.bind === "bound" && n.boundAccounts <= 0) return false;
    if (f.bind === "free" && state !== "free") return false;
    if (f.bind === "full" && state !== "full") return false;
  }
  if (f.type !== "all" && (n.proxyType ?? "").toLowerCase() !== f.type) return false;
  if (f.subscriptionId !== "all" && n.subscriptionId !== f.subscriptionId) return false;
  if (f.country !== "all") {
    const cc = normalizeCountry(n.countryCode);
    if (f.country === "unknown" ? cc !== "" : cc !== f.country) return false;
  }
  if (f.platform !== "all") {
    const [platform = "", state = ""] = f.platform.split(":");
    if (platformState(n, platform) !== state) return false;
  }
  const q = f.query.trim().toLowerCase();
  if (!q) return true;
  const cc = normalizeCountry(n.countryCode);
  const hay = [n.name, n.nodeId, n.server ?? "", n.exitIp, n.proxyType ?? "", String(n.listenerPort), cc, cc ? countryName(cc) : "", extraText]
    .join("\n")
    .toLowerCase();
  return hay.includes(q);
}

/** Distinct proxy types present, lower-cased and sorted. */
export function nodeTypes(nodes: ClashExitNode[]): string[] {
  return [...new Set(nodes.map((n) => (n.proxyType ?? "").toLowerCase()).filter(Boolean))].sort();
}

/** Exit countries present with their node counts, most common first; "unknown" (no country) last. */
export function nodeCountries(nodes: ClashExitNode[]): { code: string; count: number }[] {
  const counts = new Map<string, number>();
  for (const n of nodes) {
    const cc = normalizeCountry(n.countryCode) || "unknown";
    counts.set(cc, (counts.get(cc) ?? 0) + 1);
  }
  return [...counts.entries()]
    .map(([code, count]) => ({ code, count }))
    .sort((a, b) => {
      if ((a.code === "unknown") !== (b.code === "unknown")) return a.code === "unknown" ? 1 : -1;
      return b.count - a.count || a.code.localeCompare(b.code);
    });
}

/* ---------------- Sort ---------------- */

export type NodeSortKey = "recommended" | "latency" | "name" | "country" | "bound" | "traffic" | "probed";
export const NODE_SORT_KEYS: NodeSortKey[] = ["recommended", "latency", "name", "country", "bound", "traffic", "probed"];

/** Bytes a node carried over the last 30 UTC days (0 when unknown). */
export function nodeTraffic30d(n: ClashExitNode): number {
  return n.traffic ? n.traffic.last30d.uploadBytes + n.traffic.last30d.downloadBytes : 0;
}

const STATUS_RANK: Record<NodeStatus, number> = { healthy: 0, degraded: 1, unprobed: 2, unhealthy: 3, drift: 4, disabled: 5 };

/** Latency 0 means "not measured": sorts after every measured node. */
function latencyKey(n: ClashExitNode): number {
  return n.latencyMs > 0 ? n.latencyMs : Number.MAX_SAFE_INTEGER;
}

export function compareNodes(a: ClashExitNode, b: ClashExitNode, key: NodeSortKey, dir: "asc" | "desc" = "asc"): number {
  const sign = dir === "asc" ? 1 : -1;
  const byName = a.name.localeCompare(b.name, undefined, { numeric: true });
  switch (key) {
    case "recommended": {
      // Shown before hidden, usable first (status), then free capacity, then speed.
      if (!!a.hidden !== !!b.hidden) return a.hidden ? 1 : -1;
      const rank = STATUS_RANK[nodeStatus(a)] - STATUS_RANK[nodeStatus(b)];
      if (rank) return rank;
      const roomA = nodeFreeSlots(a);
      const roomB = nodeFreeSlots(b);
      if (roomA !== roomB) return roomB > roomA ? 1 : -1;
      return latencyKey(a) - latencyKey(b) || byName;
    }
    case "latency":
      return sign * (latencyKey(a) - latencyKey(b)) || byName;
    case "country": {
      // Unknown countries last in either direction.
      const ca = normalizeCountry(a.countryCode);
      const cb = normalizeCountry(b.countryCode);
      if (!ca !== !cb) return ca ? -1 : 1;
      return sign * countryName(ca).localeCompare(countryName(cb)) || byName;
    }
    case "bound":
      return sign * (a.boundAccounts - b.boundAccounts) || byName;
    case "traffic":
      // Busiest first in the default direction.
      return sign * (nodeTraffic30d(b) - nodeTraffic30d(a)) || byName;
    case "probed": {
      const at = (n: ClashExitNode) => (n.lastProbedAtIso ? Date.parse(n.lastProbedAtIso) : 0);
      return sign * (at(b) - at(a)) || byName;
    }
    default:
      return sign * byName;
  }
}
