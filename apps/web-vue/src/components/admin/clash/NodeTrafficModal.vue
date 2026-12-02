<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import type { ClashExitNode, ClashNodeTrafficHistory } from "@slipgate/contracts";
import TrendChart from "../../charts/TrendChart.vue";
import CountryFlag from "../../ui/CountryFlag.vue";
import SegmentedControl from "../../ui/SegmentedControl.vue";
import UiAlert from "../../ui/UiAlert.vue";
import UiIcon from "../../ui/UiIcon.vue";
import UiModal from "../../ui/UiModal.vue";
import { formatBytes } from "../../../lib/format";
import { useAuthStore } from "../../../stores/auth";

/**
 * Traffic of one exit node: today / 7-day / 30-day totals and a daily download / upload chart over
 * 7, 30 or 90 UTC days, from GET /api/v1/admin/clash/nodes/:id/traffic.
 */
const props = defineProps<{ open: boolean; node: ClashExitNode | null }>();
const emit = defineEmits<{ (e: "update:open", value: boolean): void }>();

const { t } = useI18n();
const auth = useAuthStore();

type Range = "7" | "30" | "90";
const range = ref<Range>("30");
const rangeOptions = computed(() => (["7", "30", "90"] as Range[]).map((d) => ({ value: d, label: t("clash.traffic.days", { n: Number(d) }) })));
const loading = ref(false);
const error = ref<string | null>(null);
const history = ref<ClashNodeTrafficHistory | null>(null);

async function load() {
  const node = props.node;
  if (!props.open || !node) return;
  loading.value = true;
  error.value = null;
  try {
    const res = await auth.apiFetch(`/api/v1/admin/clash/nodes/${encodeURIComponent(node.nodeId)}/traffic?days=${range.value}`);
    const data = (await res.json().catch(() => ({}))) as ClashNodeTrafficHistory & { message?: string; error?: string };
    if (!res.ok) {
      error.value = data.message ?? data.error ?? t("clash.traffic.loadFailed");
      history.value = null;
      return;
    }
    if (props.node?.nodeId === node.nodeId) history.value = data;
  } catch (err) {
    error.value = err instanceof Error ? err.message : t("clash.traffic.loadFailed");
  } finally {
    loading.value = false;
  }
}

watch(() => [props.open, props.node?.nodeId, range.value] as const, load, { immediate: true });

const totals = computed(() => history.value?.totals ?? props.node?.traffic ?? null);
const tiles = computed(() =>
  totals.value
    ? [
        { key: "today", label: t("clash.traffic.today"), value: totals.value.today },
        { key: "last7d", label: t("clash.traffic.last7d"), value: totals.value.last7d },
        { key: "last30d", label: t("clash.traffic.last30d"), value: totals.value.last30d },
      ]
    : [],
);
const days = computed(() => history.value?.days ?? []);
const hasTraffic = computed(() => days.value.some((d) => d.uploadBytes > 0 || d.downloadBytes > 0));
const labels = computed(() => days.value.map((d) => d.date.slice(5)));
const series = computed(() => [
  { key: "download", label: t("clash.traffic.download"), color: "rgb(var(--viz-1))", values: days.value.map((d) => d.downloadBytes) },
  { key: "upload", label: t("clash.traffic.upload"), color: "rgb(var(--viz-2))", values: days.value.map((d) => d.uploadBytes) },
]);
</script>

<template>
  <UiModal :open="open" :title="t('clash.traffic.title')" width="lg" @update:open="emit('update:open', $event)">
    <template #icon>
      <span class="icon-chip icon-chip-accent h-8 w-8"><UiIcon name="chart" :size="15" /></span>
    </template>

    <div v-if="node" class="space-y-4">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <p class="flex min-w-0 items-center gap-1.5 text-sm text-fg">
          <CountryFlag :code="node.countryCode" :source="node.countrySource" :size="13" />
          <span class="truncate font-medium">{{ node.name }}</span>
          <span class="shrink-0 font-mono text-2xs text-fg-subtle">{{ node.exitIp || node.nodeId }}</span>
        </p>
        <SegmentedControl v-model="range" :options="rangeOptions" />
      </div>

      <div v-if="tiles.length" class="grid grid-cols-3 divide-x divide-line rounded-lg bg-surface-2/60 py-2.5 text-center">
        <div v-for="tile in tiles" :key="tile.key" class="min-w-0 px-2">
          <p class="text-2xs text-fg-subtle">{{ tile.label }}</p>
          <p class="mt-0.5 font-mono text-sm tabular-nums text-fg">
            {{ formatBytes(tile.value.uploadBytes + tile.value.downloadBytes) }}
          </p>
          <p class="mt-0.5 font-mono text-2xs tabular-nums text-fg-subtle">
            ↓ {{ formatBytes(tile.value.downloadBytes) }} · ↑ {{ formatBytes(tile.value.uploadBytes) }}
          </p>
        </div>
      </div>

      <UiAlert v-if="error" tone="danger">{{ error }}</UiAlert>
      <div v-else-if="loading && !history" class="flex h-60 items-center justify-center text-fg-subtle">
        <UiIcon name="loader" :size="18" spin />
      </div>
      <div v-else-if="!hasTraffic" class="flex h-40 items-center justify-center text-xs text-fg-subtle">
        {{ t("clash.traffic.empty") }}
      </div>
      <TrendChart
        v-else
        :labels="labels"
        :titles="days.map((d) => d.date)"
        :series="series"
        :format="(v: number) => formatBytes(v)"
        :axis-format="(v: number) => formatBytes(v)"
        :height="240"
        :chart-label="t('clash.traffic.title')"
      />
      <p class="text-2xs text-fg-subtle">{{ t("clash.traffic.note") }}</p>
    </div>

    <template #footer>
      <button type="button" class="btn btn-secondary" @click="emit('update:open', false)">{{ t("common.close") }}</button>
    </template>
  </UiModal>
</template>
