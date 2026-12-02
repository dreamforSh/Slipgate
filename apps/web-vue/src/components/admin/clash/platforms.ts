import { EXIT_PLATFORMS, type ClashExitNode, type ExitPlatform, type ExitPlatformCheck } from "@slipgate/contracts";

/**
 * AI platform availability through an exit, as slipgate-net checks it (OpenAI, Anthropic,
 * Gemini, xAI): display metadata and per-node lookups shared by badges, filters and pickers.
 */

export const PLATFORMS: readonly ExitPlatform[] = EXIT_PLATFORMS;

/** Display name and PlatformIcon key per platform. */
export const PLATFORM_META: Record<ExitPlatform, { label: string; icon: string }> = {
  openai: { label: "OpenAI", icon: "openai" },
  anthropic: { label: "Claude", icon: "anthropic" },
  gemini: { label: "Gemini", icon: "gemini" },
  xai: { label: "Grok", icon: "grok" },
};

/** A check's status, or `unchecked` when the node was never checked for that platform. */
export type PlatformState = "available" | "restricted" | "unknown" | "unchecked";
export const PLATFORM_STATES: PlatformState[] = ["available", "restricted", "unknown", "unchecked"];

export function platformCheckOf(node: ClashExitNode, platform: string): ExitPlatformCheck | undefined {
  return node.platformChecks?.find((c) => c.platform === platform);
}

export function platformState(node: ClashExitNode, platform: string): PlatformState {
  return platformCheckOf(node, platform)?.status ?? "unchecked";
}

/** The check ran against another exit IP than the node has now (drift since). */
export function isStaleCheck(node: ClashExitNode, check: ExitPlatformCheck): boolean {
  return !!check.exitIp && !!node.exitIp && check.exitIp !== node.exitIp;
}

/** Splits "code:detail" reason codes ("country_list:HK", "network: timeout"). */
export function splitReason(reason: string | undefined): { code: string; detail: string } {
  const raw = (reason ?? "").trim();
  const at = raw.indexOf(":");
  if (at < 0) return { code: raw, detail: "" };
  return { code: raw.slice(0, at).trim(), detail: raw.slice(at + 1).trim() };
}
