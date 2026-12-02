<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import type { ClashSubscriptionUsage } from "@slipgate/contracts";
import { formatBytes, formatDateShort, formatRelative } from "../../../lib/format";

/**
 * Provider-reported traffic and expiry of a Clash subscription: a used / total bar with what is
 * left, and the expiry date with the days remaining (amber within a week, red once expired).
 * `compact` drops the bar for table cells.
 */
const props = withDefaults(
  defineProps<{
    usage?: ClashSubscriptionUsage | null;
    now: number;
    compact?: boolean;
  }>(),
  { usage: null, compact: false },
);

const { t } = useI18n();
const DAY = 86_400_000;

const used = computed(() => (props.usage ? props.usage.uploadBytes + props.usage.downloadBytes : 0));
const total = computed(() => props.usage?.totalBytes ?? 0);
const remaining = computed(() => props.usage?.remainingBytes ?? -1);
const percent = computed(() => (total.value > 0 ? Math.min(100, Math.round((used.value / total.value) * 100)) : 0));
const barClass = computed(() => (percent.value >= 90 ? "bg-danger" : percent.value >= 75 ? "bg-warning" : "bg-accent"));

const trafficText = computed(() => {
  const u = props.usage;
  if (!u) return "";
  if (total.value > 0) return t("clash.usage.used", { used: formatBytes(used.value), total: formatBytes(total.value) });
  if (used.value > 0) return t("clash.usage.usedNoTotal", { used: formatBytes(used.value) });
  return "";
});

/** Local midnight of a timestamp: days left are counted in calendar days, as the date reads. */
function startOfDay(ms: number): number {
  const d = new Date(ms);
  d.setHours(0, 0, 0, 0);
  return d.getTime();
}

const expiry = computed(() => {
  const at = props.usage?.expireAt ? Date.parse(props.usage.expireAt) : Number.NaN;
  if (!Number.isFinite(at)) return null;
  const days = Math.round((startOfDay(at) - startOfDay(props.now)) / DAY);
  const date = formatDateShort(props.usage?.expireAt);
  if (at <= props.now) return { date, label: t("clash.usage.expired", { days: Math.max(1, -days) }), tone: "text-danger" };
  if (days <= 0) return { date, label: t("clash.usage.expiresToday"), tone: "text-danger" };
  return { date, label: t("clash.usage.expiresIn", { days }), tone: days <= 7 ? "text-warning" : "text-fg-subtle" };
});

const sourceTitle = computed(() => {
  const u = props.usage;
  if (!u) return t("clash.usage.noDataHint");
  const time = formatRelative(u.updatedAt, props.now);
  return u.source === "header" ? t("clash.usage.fromHeader", { time }) : t("clash.usage.fromNodes", { time });
});
</script>

<template>
  <div v-if="!usage" class="text-2xs italic text-fg-subtle" :title="sourceTitle">{{ t("clash.usage.noData") }}</div>
  <div v-else class="min-w-0 text-2xs" :title="sourceTitle">
    <div v-if="trafficText || remaining >= 0" class="flex items-center justify-between gap-2">
      <span class="truncate font-mono tabular-nums text-fg-muted">{{ trafficText }}</span>
      <span v-if="remaining >= 0" class="shrink-0 font-mono tabular-nums" :class="percent >= 90 ? 'text-danger' : 'text-fg-muted'">
        {{ t("clash.usage.remaining", { bytes: formatBytes(remaining) }) }}
      </span>
    </div>
    <div
      v-if="!compact && total > 0"
      class="mt-1 h-1.5 overflow-hidden rounded-full bg-surface-2"
      role="meter"
      :aria-valuenow="percent"
      aria-valuemin="0"
      aria-valuemax="100"
      :aria-label="t('clash.usage.title')"
    >
      <div class="h-full rounded-full transition-[width] duration-300" :class="barClass" :style="{ width: `${percent}%` }" />
    </div>
    <div class="flex items-center justify-between gap-2" :class="compact ? '' : 'mt-1.5'">
      <span v-if="expiry" class="truncate text-fg-muted">{{ t("clash.usage.expire", { date: expiry.date }) }}</span>
      <span v-else class="truncate text-fg-subtle">{{ t("clash.usage.noExpire") }}</span>
      <span v-if="expiry" class="shrink-0 font-medium" :class="expiry.tone">{{ expiry.label }}</span>
    </div>
  </div>
</template>
