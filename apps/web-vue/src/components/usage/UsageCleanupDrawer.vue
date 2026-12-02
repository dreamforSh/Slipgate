<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import {
  USAGE_CLEANUP_MAX_OPEN_TASKS,
  USAGE_CLEANUP_QUOTA_HORIZON_DAYS,
  usageCleanupTaskOpen,
  usageCleanupTouchesQuotaHorizon,
  type UsageCleanupFilters,
  type UsageCleanupPreviewResponse,
  type UsageCleanupStatus,
  type UsageCleanupTask,
  type UsageCleanupTaskListResponse,
} from "@slipgate/contracts";
import UiBadge from "../ui/UiBadge.vue";
import UiDrawer from "../ui/UiDrawer.vue";
import UiIcon from "../ui/UiIcon.vue";
import UiSelect from "../ui/UiSelect.vue";
import { apiJson, errorText } from "../../lib/api";
import { formatDateTime, formatNumber, formatRelative, PROVIDER_OPTIONS } from "../../lib/format";
import { useToastStore } from "../../stores/toast";
import { toDatetimeLocal } from "./useUsageLogs";

/**
 * Admin usage page → "Clean up records" (sub2api parity): queue a background delete of the usage
 * rows matching a filter, preview how many match, and follow / cancel the queued tasks. A range
 * reaching into the last 30 days needs an explicit confirmation: usage-based limits (API key
 * windows, subscriptions, platform quotas) are computed from those rows.
 */
const open = defineModel<boolean>("open", { required: true });
const props = defineProps<{
  groups: { id: string; name: string }[];
  /** Filters of the usage page to start from. */
  initial?: { userId?: string; groupId?: string };
}>();

const { t } = useI18n();
const toast = useToastStore();
const DAY = 86_400_000;
const BASE = "/api/v1/admin/usage/cleanup-tasks";

const form = reactive({
  start: "",
  end: "",
  userId: "",
  apiKeyId: "",
  accountId: "",
  groupId: "",
  model: "",
  platform: "",
  outcome: "" as "" | "success" | "error",
  allowRecent: false,
});

function resetForm() {
  const now = Date.now();
  form.start = toDatetimeLocal(now - 90 * DAY);
  form.end = toDatetimeLocal(now - (USAGE_CLEANUP_QUOTA_HORIZON_DAYS + 1) * DAY);
  form.userId = props.initial?.userId ?? "";
  form.apiKeyId = "";
  form.accountId = "";
  form.groupId = props.initial?.groupId ?? "";
  form.model = "";
  form.platform = "";
  form.outcome = "";
  form.allowRecent = false;
  preview.value = null;
}

const filters = computed<UsageCleanupFilters | null>(() => {
  const start = new Date(form.start).getTime();
  const end = new Date(form.end).getTime();
  if (!Number.isFinite(start) || !Number.isFinite(end) || end <= start) return null;
  const f: UsageCleanupFilters = { startIso: new Date(start).toISOString(), endIso: new Date(end).toISOString() };
  for (const key of ["userId", "apiKeyId", "accountId", "groupId", "model", "platform"] as const) {
    const v = form[key].trim();
    if (v) f[key] = v;
  }
  if (form.outcome) f.outcome = form.outcome;
  return f;
});
const touchesHorizon = computed(() => (filters.value ? usageCleanupTouchesQuotaHorizon(filters.value.endIso) : false));
const narrowed = computed(() => Boolean(filters.value && Object.keys(filters.value).length > 2));

/* ---------------- Preview & create ---------------- */

const preview = ref<{ key: string; matched: number } | null>(null);
const previewing = ref(false);
const creating = ref(false);
const filtersKey = computed(() => JSON.stringify(filters.value));
const previewFresh = computed(() => preview.value !== null && preview.value.key === filtersKey.value);

async function runPreview() {
  if (!filters.value || previewing.value) return;
  previewing.value = true;
  try {
    const key = filtersKey.value;
    const res = await apiJson<UsageCleanupPreviewResponse>(`${BASE}/preview`, {
      method: "POST",
      body: filters.value,
      fallbackError: t("usageLogs.cleanup.previewError"),
    });
    preview.value = { key, matched: res.matched };
  } catch (err) {
    toast.error(errorText(err, t("usageLogs.cleanup.previewError")));
  } finally {
    previewing.value = false;
  }
}

const canCreate = computed(
  () =>
    filters.value !== null &&
    previewFresh.value &&
    (preview.value?.matched ?? 0) > 0 &&
    (!touchesHorizon.value || form.allowRecent) &&
    !creating.value &&
    openCount.value < USAGE_CLEANUP_MAX_OPEN_TASKS,
);

async function createTask() {
  if (!canCreate.value || !filters.value) return;
  creating.value = true;
  try {
    await apiJson<{ task: UsageCleanupTask }>(BASE, {
      method: "POST",
      body: { ...filters.value, allowRecent: touchesHorizon.value && form.allowRecent },
      fallbackError: t("usageLogs.cleanup.createError"),
    });
    toast.success(t("usageLogs.cleanup.created"));
    preview.value = null;
    await loadTasks();
  } catch (err) {
    toast.error(errorText(err, t("usageLogs.cleanup.createError")));
  } finally {
    creating.value = false;
  }
}

/* ---------------- Tasks ---------------- */

const tasks = ref<UsageCleanupTask[]>([]);
const tasksLoading = ref(false);
const tasksError = ref<string | null>(null);
const cancelingId = ref<string | null>(null);
const openCount = computed(() => tasks.value.filter((x) => usageCleanupTaskOpen(x.status)).length);
let pollTimer: number | undefined;

async function loadTasks() {
  tasksLoading.value = true;
  try {
    const res = await apiJson<UsageCleanupTaskListResponse>(`${BASE}?pageSize=20`, {
      fallbackError: t("usageLogs.cleanup.tasksError"),
    });
    tasks.value = res.items;
    tasksError.value = null;
  } catch (err) {
    tasksError.value = errorText(err, t("usageLogs.cleanup.tasksError"));
  } finally {
    tasksLoading.value = false;
  }
  schedulePoll();
}

/** While a task is pending or running, its progress is refreshed every few seconds. */
function schedulePoll() {
  window.clearTimeout(pollTimer);
  if (open.value && openCount.value > 0) pollTimer = window.setTimeout(() => void loadTasks(), 3_000);
}

async function cancelTask(task: UsageCleanupTask) {
  cancelingId.value = task.id;
  try {
    await apiJson(`${BASE}/${encodeURIComponent(task.id)}/cancel`, { method: "POST", fallbackError: t("usageLogs.cleanup.cancelError") });
    toast.success(t("usageLogs.cleanup.canceled"));
    await loadTasks();
  } catch (err) {
    toast.error(errorText(err, t("usageLogs.cleanup.cancelError")));
  } finally {
    cancelingId.value = null;
  }
}

const statusTone: Record<UsageCleanupStatus, "neutral" | "info" | "success" | "danger" | "warning"> = {
  pending: "neutral",
  running: "info",
  succeeded: "success",
  failed: "danger",
  canceled: "warning",
};

function describe(f: UsageCleanupFilters): string[] {
  const parts: string[] = [];
  const groupName = (id: string) => props.groups.find((g) => g.id === id)?.name ?? id;
  if (f.userId) parts.push(t("usageLogs.cleanup.chips.user", { v: f.userId }));
  if (f.apiKeyId) parts.push(t("usageLogs.cleanup.chips.key", { v: f.apiKeyId }));
  if (f.accountId) parts.push(t("usageLogs.cleanup.chips.account", { v: f.accountId }));
  if (f.groupId) parts.push(t("usageLogs.cleanup.chips.group", { v: groupName(f.groupId) }));
  if (f.model) parts.push(t("usageLogs.cleanup.chips.model", { v: f.model }));
  if (f.platform) parts.push(t("usageLogs.cleanup.chips.platform", { v: f.platform }));
  if (f.outcome) parts.push(t(`usageLogs.cleanup.outcome.${f.outcome}`));
  return parts;
}

watch(
  open,
  (isOpen) => {
    if (isOpen) {
      resetForm();
      void loadTasks();
    } else {
      window.clearTimeout(pollTimer);
    }
  },
  { immediate: true },
);
onBeforeUnmount(() => window.clearTimeout(pollTimer));
</script>

<template>
  <UiDrawer v-model:open="open" width="xl" :title="t('usageLogs.cleanup.title')">
    <div class="space-y-6">
      <p class="text-xs leading-relaxed text-fg-subtle">{{ t("usageLogs.cleanup.help") }}</p>

      <section class="space-y-4 rounded-xl border border-line p-4">
        <h3 class="text-sm font-semibold text-fg">{{ t("usageLogs.cleanup.newTask") }}</h3>
        <div class="grid gap-3 sm:grid-cols-2">
          <div>
            <label for="cleanup-start" class="text-xs font-medium text-fg-muted">{{ t("usageLogs.cleanup.start") }}</label>
            <input id="cleanup-start" v-model="form.start" type="datetime-local" class="input mt-1" />
          </div>
          <div>
            <label for="cleanup-end" class="text-xs font-medium text-fg-muted">{{ t("usageLogs.cleanup.end") }}</label>
            <input id="cleanup-end" v-model="form.end" type="datetime-local" class="input mt-1" />
          </div>
        </div>
        <p v-if="!filters" class="text-2xs text-danger">{{ t("usageLogs.cleanup.rangeInvalid") }}</p>

        <div class="grid gap-3 sm:grid-cols-3">
          <div>
            <label for="cleanup-user" class="text-xs font-medium text-fg-muted">{{ t("usageLogs.cleanup.userId") }}</label>
            <input id="cleanup-user" v-model="form.userId" class="input mt-1 font-mono text-xs" placeholder="usr_…" />
          </div>
          <div>
            <label for="cleanup-key" class="text-xs font-medium text-fg-muted">{{ t("usageLogs.cleanup.apiKeyId") }}</label>
            <input id="cleanup-key" v-model="form.apiKeyId" class="input mt-1 font-mono text-xs" />
          </div>
          <div>
            <label for="cleanup-account" class="text-xs font-medium text-fg-muted">{{ t("usageLogs.cleanup.accountId") }}</label>
            <input id="cleanup-account" v-model="form.accountId" class="input mt-1 font-mono text-xs" />
          </div>
          <div>
            <label for="cleanup-group" class="text-xs font-medium text-fg-muted">{{ t("usageLogs.cleanup.group") }}</label>
            <UiSelect id="cleanup-group" v-model="form.groupId" class="select mt-1">
              <option value="">{{ t("usageLogs.cleanup.any") }}</option>
              <option v-for="g in groups" :key="g.id" :value="g.id">{{ g.name }}</option>
            </UiSelect>
          </div>
          <div>
            <label for="cleanup-platform" class="text-xs font-medium text-fg-muted">{{ t("usageLogs.cleanup.platform") }}</label>
            <UiSelect id="cleanup-platform" v-model="form.platform" class="select mt-1">
              <option value="">{{ t("usageLogs.cleanup.any") }}</option>
              <option v-for="p in PROVIDER_OPTIONS" :key="p.value" :value="p.value">{{ p.label }}</option>
            </UiSelect>
          </div>
          <div>
            <label for="cleanup-outcome" class="text-xs font-medium text-fg-muted">{{ t("usageLogs.cleanup.outcomeLabel") }}</label>
            <UiSelect id="cleanup-outcome" v-model="form.outcome" class="select mt-1">
              <option value="">{{ t("usageLogs.cleanup.any") }}</option>
              <option value="success">{{ t("usageLogs.cleanup.outcome.success") }}</option>
              <option value="error">{{ t("usageLogs.cleanup.outcome.error") }}</option>
            </UiSelect>
          </div>
          <div class="sm:col-span-3">
            <label for="cleanup-model" class="text-xs font-medium text-fg-muted">{{ t("usageLogs.cleanup.model") }}</label>
            <input id="cleanup-model" v-model="form.model" class="input mt-1 font-mono text-xs" :placeholder="t('usageLogs.cleanup.modelPlaceholder')" />
          </div>
        </div>

        <div
          v-if="touchesHorizon"
          class="rounded-lg border border-warning/30 bg-warning/[0.07] px-3 py-2.5 text-xs text-warning"
          role="alert"
        >
          <p class="flex items-start gap-1.5">
            <UiIcon name="alert" :size="13" class="mt-px shrink-0" />
            <span class="text-fg">{{ t("usageLogs.cleanup.horizonWarning", { days: USAGE_CLEANUP_QUOTA_HORIZON_DAYS }) }}</span>
          </p>
          <label class="mt-2 flex items-center gap-2 pl-[1.1rem] text-fg">
            <input v-model="form.allowRecent" type="checkbox" class="checkbox" />
            {{ t("usageLogs.cleanup.allowRecent") }}
          </label>
        </div>
        <p v-if="!narrowed && filters" class="flex items-start gap-1.5 text-2xs text-warning">
          <UiIcon name="info" :size="12" class="mt-px shrink-0" />
          {{ t("usageLogs.cleanup.wholeRange") }}
        </p>

        <div class="flex flex-wrap items-center gap-2 border-t border-line/70 pt-3">
          <button type="button" class="btn btn-secondary btn-sm" :disabled="!filters || previewing" @click="runPreview">
            <UiIcon :name="previewing ? 'loader' : 'search'" :size="13" :spin="previewing" />
            {{ t("usageLogs.cleanup.preview") }}
          </button>
          <span v-if="previewFresh" class="text-xs text-fg-muted" aria-live="polite">
            {{ t("usageLogs.cleanup.matched", { n: formatNumber(preview?.matched ?? 0) }) }}
          </span>
          <span v-else-if="preview" class="text-2xs text-fg-subtle">{{ t("usageLogs.cleanup.previewStale") }}</span>
          <button type="button" class="btn btn-danger btn-sm ml-auto" :disabled="!canCreate" @click="createTask">
            <UiIcon :name="creating ? 'loader' : 'trash'" :size="13" :spin="creating" />
            {{ t("usageLogs.cleanup.create") }}
          </button>
        </div>
        <p class="text-2xs text-fg-subtle">{{ t("usageLogs.cleanup.createHint") }}</p>
      </section>

      <section class="space-y-3">
        <div class="flex items-center justify-between gap-2">
          <h3 class="text-sm font-semibold text-fg">{{ t("usageLogs.cleanup.tasks") }}</h3>
          <button type="button" class="btn btn-ghost btn-sm" :disabled="tasksLoading" @click="loadTasks">
            <UiIcon name="refresh" :size="13" :spin="tasksLoading" />
            {{ t("common.refresh") }}
          </button>
        </div>
        <p v-if="tasksError" class="text-xs text-danger">{{ tasksError }}</p>
        <p v-else-if="tasks.length === 0" class="rounded-lg border border-dashed border-line px-4 py-6 text-center text-xs text-fg-subtle">
          {{ tasksLoading ? t("common.loading") : t("usageLogs.cleanup.noTasks") }}
        </p>
        <ul v-else class="divide-y divide-line/70 rounded-xl border border-line">
          <li v-for="task in tasks" :key="task.id" class="space-y-1.5 px-4 py-3">
            <div class="flex flex-wrap items-center gap-2">
              <UiBadge :tone="statusTone[task.status]" dot>{{ t(`usageLogs.cleanup.status.${task.status}`) }}</UiBadge>
              <span class="font-mono text-xs tabular-nums text-fg">{{ t("usageLogs.cleanup.deleted", { n: formatNumber(task.deletedRows) }) }}</span>
              <span class="ml-auto text-2xs text-fg-subtle" :title="formatDateTime(task.createdAtIso)">
                {{ task.createdByEmail ?? task.createdBy }} · {{ formatRelative(task.createdAtIso) }}
              </span>
            </div>
            <p class="text-2xs text-fg-muted">
              {{ formatDateTime(task.filters.startIso) }} → {{ formatDateTime(task.filters.endIso) }}
            </p>
            <div v-if="describe(task.filters).length" class="flex flex-wrap gap-1">
              <span v-for="chip in describe(task.filters)" :key="chip" class="rounded border border-line px-1.5 py-0.5 font-mono text-2xs text-fg-muted">{{ chip }}</span>
            </div>
            <p v-if="task.errorMessage" class="break-all text-2xs text-danger">{{ task.errorMessage }}</p>
            <div v-if="usageCleanupTaskOpen(task.status)" class="flex justify-end">
              <button type="button" class="btn btn-ghost btn-sm text-danger" :disabled="cancelingId === task.id" @click="cancelTask(task)">
                <UiIcon :name="cancelingId === task.id ? 'loader' : 'x'" :size="12" :spin="cancelingId === task.id" />
                {{ t("usageLogs.cleanup.cancel") }}
              </button>
            </div>
          </li>
        </ul>
      </section>
    </div>
  </UiDrawer>
</template>
