<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import type { ClashExitNode } from "@slipgate/contracts";
import CountryFlag from "../../ui/CountryFlag.vue";
import UiBadge from "../../ui/UiBadge.vue";
import UiIcon from "../../ui/UiIcon.vue";
import UiSwitch from "../../ui/UiSwitch.vue";
import { countryName } from "../../../lib/countries";
import { formatBytes, formatRelative, healthLabel, healthTone } from "../../../lib/format";
import PlatformBadges from "./PlatformBadges.vue";
import { nodeBindState, nodeCapLabel } from "./nodeFilters";

/**
 * One exit node as a card (after the linksyncx node cards): country flag, health, exit IP, AI
 * platform availability, account occupancy against its capacity, bindings and actions.
 */
const props = defineProps<{
  node: ClashExitNode;
  subscriptionName: string;
  accountNames: string[];
  busy: boolean;
  /** A platform check of this node is running. */
  checking?: boolean;
  now: number;
}>();
const emit = defineEmits<{
  (e: "toggle" | "probe" | "accept-exit" | "toggle-hidden" | "edit-capacity" | "check-platforms" | "show-traffic"): void;
}>();

const trafficToday = computed(() => (props.node.traffic ? props.node.traffic.today.uploadBytes + props.node.traffic.today.downloadBytes : 0));
const traffic30d = computed(() => (props.node.traffic ? props.node.traffic.last30d.uploadBytes + props.node.traffic.last30d.downloadBytes : 0));

const { t } = useI18n();

const enabled = computed(() => props.node.enabled !== false);
const healthDot = computed(() => {
  const tone = healthTone(props.node.healthStatus);
  return tone === "success" ? "bg-success" : tone === "danger" ? "bg-danger" : tone === "warning" ? "bg-warning" : "bg-fg-subtle";
});
const endpoint = computed(() =>
  props.node.server ? `${props.node.server}:${props.node.serverPort ?? "-"}` : "-",
);
const full = computed(() => nodeBindState(props.node) === "full");
const capacityTitle = computed(() => {
  const n = props.node;
  const mode = n.capacityMode ?? "default";
  const lines = [t(`clash.capacity.summary.${mode}`, { n: n.maxAccounts })];
  if (n.exitAccounts !== undefined && n.exitAccounts !== n.boundAccounts) lines.push(t("clash.capacity.exitAccounts", { n: n.exitAccounts }));
  if (n.reservedBy) lines.push(t("clash.capacity.reservedBy", { id: n.reservedBy }));
  lines.push(t("clash.capacity.clickToEdit"));
  return lines.join("\n");
});
</script>

<template>
  <article
    class="card card-hover flex min-w-0 flex-col"
    :class="[enabled ? '' : 'opacity-70', node.hidden ? 'border-dashed' : '']"
  >
    <header class="flex items-start gap-2.5 px-4 pt-4">
      <div class="min-w-0 flex-1">
        <div class="flex min-w-0 items-center gap-1.5">
          <CountryFlag :code="node.countryCode" :source="node.countrySource" :size="13" />
          <h3 class="truncate text-sm font-semibold text-fg" :title="node.name">{{ node.name }}</h3>
          <UiBadge v-if="node.proxyType" mono class="shrink-0">{{ node.proxyType }}</UiBadge>
        </div>
        <p class="mt-0.5 truncate text-xs text-fg-muted" :title="`${subscriptionName} · ${endpoint}`">
          {{ subscriptionName }} · {{ t("clash.nodes.card.listener", { port: node.listenerPort }) }}
        </p>
      </div>
      <div class="flex shrink-0 flex-col items-end gap-1">
        <UiBadge v-if="!enabled" tone="neutral">{{ t("clash.nodes.card.disabled") }}</UiBadge>
        <UiBadge v-else :tone="healthTone(node.healthStatus)" dot>{{ healthLabel(node.healthStatus) }}</UiBadge>
        <UiBadge v-if="node.hidden" tone="neutral" :title="t('clash.hidden.hint')">
          <UiIcon name="eye-off" :size="11" />
          {{ t("clash.hidden.badge") }}
        </UiBadge>
        <UiBadge v-if="node.reservedBy" tone="violet" :title="t('clash.capacity.reservedBy', { id: node.reservedBy })">
          <UiIcon name="lock" :size="11" />
          {{ t("clash.capacity.vmReserved") }}
        </UiBadge>
      </div>
    </header>

    <p v-if="node.lastError" class="mx-4 mt-2 line-clamp-2 break-words text-xs text-danger" :title="node.lastError">
      {{ node.lastError }}
    </p>

    <!-- Key figures -->
    <div class="mx-4 mt-3 grid grid-cols-3 divide-x divide-line rounded-lg bg-surface-2/60 py-2 text-center">
      <div class="min-w-0 px-1.5">
        <p class="text-2xs text-fg-subtle">{{ t("clash.nodes.card.latency") }}</p>
        <p class="mt-0.5 flex items-center justify-center gap-1 text-sm">
          <span class="h-2 w-2 shrink-0 rounded-full" :class="healthDot" aria-hidden="true" />
          <span class="font-mono tabular-nums text-fg">{{ node.latencyMs ? `${node.latencyMs}ms` : "-" }}</span>
        </p>
      </div>
      <button
        type="button"
        class="group min-w-0 cursor-pointer rounded-md px-1.5 transition-colors hover:bg-accent/[0.06] disabled:cursor-not-allowed"
        :title="capacityTitle"
        :disabled="busy"
        @click="emit('edit-capacity')"
      >
        <p class="flex items-center justify-center gap-1 text-2xs text-fg-subtle">
          {{ t("clash.nodes.card.bound") }}
          <UiIcon name="pencil" :size="9" class="opacity-0 transition-opacity group-hover:opacity-100" />
        </p>
        <p class="mt-0.5 font-mono text-sm tabular-nums" :class="full ? 'text-warning' : 'text-fg'">
          {{ node.boundAccounts }}/{{ nodeCapLabel(node) }}
        </p>
      </button>
      <div class="min-w-0 px-1.5" :title="endpoint">
        <p class="text-2xs text-fg-subtle">{{ t("clash.nodes.card.server") }}</p>
        <p class="mt-0.5 truncate font-mono text-xs leading-5 text-fg-muted">{{ endpoint }}</p>
      </div>
    </div>

    <!-- Exit IP + country -->
    <div class="mx-4 mt-3 text-xs">
      <div class="flex items-center gap-1.5">
        <UiIcon name="globe" :size="13" class="shrink-0 text-fg-subtle" />
        <span v-if="node.exitIp" class="font-mono text-fg">{{ node.exitIp }}</span>
        <span v-else class="italic text-fg-subtle">{{ t("clash.nodes.unprobed") }}</span>
        <span v-if="node.countryCode" class="truncate text-fg-muted">· {{ countryName(node.countryCode) }}</span>
        <span class="ml-auto shrink-0 text-2xs text-fg-subtle" :title="node.lastProbedAtIso">
          {{ node.lastProbedAtIso ? formatRelative(node.lastProbedAtIso, now) : t("clash.nodes.card.neverProbed") }}
        </span>
      </div>
      <div
        v-if="node.driftUnconfirmed"
        class="mt-1.5 flex flex-wrap items-center gap-x-1.5 gap-y-1 rounded-md bg-warning/10 px-2 py-1 text-warning"
      >
        <UiIcon name="alert" :size="12" class="shrink-0" />
        <span>{{ t("clash.nodes.exitChanged") }}</span>
        <button
          type="button"
          class="ml-auto cursor-pointer font-semibold underline decoration-dotted underline-offset-2 disabled:opacity-50"
          :disabled="busy"
          @click="emit('accept-exit')"
        >
          {{ t("clash.actions.acceptExit") }}
        </button>
      </div>
    </div>

    <!-- Listener traffic (sampled, UTC days) -->
    <button
      v-if="node.traffic"
      type="button"
      class="mx-4 mt-2 flex min-w-0 items-center gap-1.5 rounded-md px-1 py-0.5 text-left text-2xs text-fg-muted transition-colors hover:bg-accent/[0.06] hover:text-fg"
      :title="t('clash.traffic.open')"
      @click="emit('show-traffic')"
    >
      <UiIcon name="chart" :size="12" class="shrink-0 text-fg-subtle" />
      <span class="truncate font-mono tabular-nums">
        {{ t("clash.traffic.summary", { today: formatBytes(trafficToday), month: formatBytes(traffic30d) }) }}
      </span>
    </button>

    <!-- AI platforms through this exit -->
    <div class="mx-4 mb-3 mt-2.5 flex min-h-[1.25rem] items-center gap-1.5">
      <PlatformBadges :node="node" :now="now" />
      <button
        type="button"
        class="ml-auto shrink-0 rounded-md p-1 text-fg-subtle transition-colors hover:bg-surface-2 hover:text-accent disabled:opacity-50"
        :disabled="busy || checking || !enabled"
        :title="t('clash.platforms.check')"
        :aria-label="t('clash.platforms.check')"
        @click="emit('check-platforms')"
      >
        <UiIcon :name="checking ? 'loader' : 'sparkles'" :size="13" :spin="checking" />
      </button>
    </div>

    <!-- Bindings + actions -->
    <footer class="mt-auto flex items-center gap-2 border-t border-line/70 px-4 py-2.5">
      <div class="flex min-w-0 flex-1 items-center gap-1 text-xs" :title="accountNames.join('\n') || undefined">
        <UiIcon name="link" :size="12" class="shrink-0 text-fg-subtle" />
        <template v-if="accountNames.length">
          <span class="truncate rounded bg-surface-2 px-1.5 py-0.5 text-fg-muted">{{ accountNames[0] }}</span>
          <span v-if="accountNames.length > 1" class="shrink-0 text-fg-subtle">+{{ accountNames.length - 1 }}</span>
        </template>
        <span v-else class="text-success">{{ t("clash.nodes.card.idle") }}</span>
      </div>
      <button
        type="button"
        class="btn btn-ghost btn-icon btn-xs"
        :disabled="busy"
        :title="node.hidden ? t('clash.hidden.show') : t('clash.hidden.hide')"
        :aria-label="node.hidden ? t('clash.hidden.show') : t('clash.hidden.hide')"
        @click="emit('toggle-hidden')"
      >
        <UiIcon :name="node.hidden ? 'eye' : 'eye-off'" :size="14" />
      </button>
      <button
        type="button"
        class="btn btn-ghost btn-icon btn-xs"
        :disabled="busy"
        :title="t('clash.actions.check')"
        :aria-label="t('clash.actions.check')"
        @click="emit('probe')"
      >
        <UiIcon name="radar" :size="14" />
      </button>
      <UiSwitch
        :model-value="enabled"
        :disabled="busy"
        :label="enabled ? t('clash.nodes.disableNode') : t('clash.nodes.enableNode')"
        hide-label
        @update:model-value="emit('toggle')"
      />
    </footer>
  </article>
</template>
