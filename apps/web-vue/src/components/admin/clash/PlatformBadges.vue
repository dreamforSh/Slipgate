<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import type { ClashExitNode } from "@slipgate/contracts";
import PlatformIcon from "../../ui/PlatformIcon.vue";
import UiIcon from "../../ui/UiIcon.vue";
import { formatRelative } from "../../../lib/format";
import { PLATFORMS, PLATFORM_META, isStaleCheck, platformCheckOf, splitReason, type PlatformState } from "./platforms";

/**
 * One badge per AI platform for an exit node: available (green), restricted (red), unknown
 * (amber) or never checked (grey); the tooltip carries the reason, the check time and whether the
 * result predates the node's current exit IP.
 */
const props = withDefaults(
  defineProps<{
    node: ClashExitNode;
    /** Icon-only squares (pickers, dense tables). */
    compact?: boolean;
    now?: number;
  }>(),
  { compact: false, now: () => Date.now() },
);

const { t, te } = useI18n();

const STATE_CLASS: Record<PlatformState, string> = {
  available: "bg-success/10 text-success ring-success/25",
  restricted: "bg-danger/10 text-danger ring-danger/25",
  unknown: "bg-warning/10 text-warning ring-warning/30",
  unchecked: "bg-surface-2 text-fg-subtle ring-line",
};

function reasonText(reason: string | undefined): string {
  const { code, detail } = splitReason(reason);
  if (!code) return "";
  const key = `clash.platforms.reasons.${code}`;
  return te(key) ? t(key, { detail }) : reason ?? "";
}

const badges = computed(() =>
  PLATFORMS.map((platform) => {
    const meta = PLATFORM_META[platform];
    const check = platformCheckOf(props.node, platform);
    const state: PlatformState = check?.status ?? "unchecked";
    const stale = !!check && isStaleCheck(props.node, check);
    const lines = [`${meta.label} · ${t(`clash.platforms.states.${state}`)}`];
    if (check) {
      const why = reasonText(check.reason);
      if (why) lines.push(why);
      lines.push(t("clash.platforms.checkedAt", { time: formatRelative(check.checkedAt, props.now) }));
      if (stale) lines.push(t("clash.platforms.stale", { ip: check.exitIp ?? "" }));
    }
    return { platform, meta, state, stale, title: lines.join("\n") };
  }),
);
</script>

<template>
  <span class="inline-flex flex-wrap items-center gap-1" :aria-label="t('clash.platforms.title')">
    <span
      v-for="b in badges"
      :key="b.platform"
      class="inline-flex items-center rounded ring-1 ring-inset"
      :class="[STATE_CLASS[b.state], compact ? 'h-[1.125rem] w-[1.125rem] justify-center' : 'h-5 gap-1 px-1.5 text-[0.6875rem] font-medium', b.stale ? 'opacity-50' : '']"
      :title="b.title"
      role="img"
      :aria-label="b.title"
    >
      <PlatformIcon :platform="b.meta.icon" :size="compact ? 10 : 11" />
      <template v-if="!compact">
        <span>{{ b.meta.label }}</span>
        <!-- Shape as well as colour: check / cross / question mark. -->
        <UiIcon v-if="b.state === 'available'" name="check" :size="10" :stroke-width="2.5" />
        <UiIcon v-else-if="b.state === 'restricted'" name="x" :size="10" :stroke-width="2.5" />
        <span v-else-if="b.state === 'unknown'" class="text-[0.625rem] font-bold leading-none">?</span>
      </template>
    </span>
  </span>
</template>
