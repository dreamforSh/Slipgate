<script setup lang="ts">
import { computed, onMounted, reactive, ref } from "vue";
import { useI18n } from "vue-i18n";
import { PANEL_RATE_LIMIT_RPM_MAX, PANEL_RATE_LIMIT_RPM_MIN, type PanelRateLimitSettings } from "@slipgate/contracts";
import UiBadge from "../ui/UiBadge.vue";
import UiCard from "../ui/UiCard.vue";
import UiIcon from "../ui/UiIcon.vue";
import UiSwitch from "../ui/UiSwitch.vue";
import { apiJson, errorText } from "../../lib/api";
import { useToastStore } from "../../stores/toast";

/**
 * Settings → Security → console API rate limit (sub2api parity): requests per minute per user,
 * an extra budget for heavy aggregate endpoints, and per address on public / sign-in endpoints.
 * Saved on its own; the data plane is never affected.
 */
const { t } = useI18n();
const toast = useToastStore();

const saved = ref<PanelRateLimitSettings | null>(null);
const form = reactive({ enabled: true, exemptAdmin: true, userRpm: "240", heavyRpm: "60", publicIpRpm: "300" });
const loading = ref(false);
const loadError = ref<string | null>(null);
const saving = ref(false);

const FIELDS = ["userRpm", "heavyRpm", "publicIpRpm"] as const;
type Field = (typeof FIELDS)[number];

function fill(s: PanelRateLimitSettings) {
  saved.value = s;
  form.enabled = s.enabled;
  form.exemptAdmin = s.exemptAdmin;
  for (const f of FIELDS) form[f] = String(s[f]);
}

const errors = computed(() => {
  const e: Partial<Record<Field, string>> = {};
  for (const f of FIELDS) {
    const n = Number(form[f]);
    if (!Number.isInteger(n) || n < 0 || n > PANEL_RATE_LIMIT_RPM_MAX || (n > 0 && n < PANEL_RATE_LIMIT_RPM_MIN)) {
      e[f] = t("settings.panelRateLimit.invalid", { min: PANEL_RATE_LIMIT_RPM_MIN, max: PANEL_RATE_LIMIT_RPM_MAX });
    }
  }
  return e;
});
const dirty = computed(() => {
  const s = saved.value;
  if (!s) return false;
  return s.enabled !== form.enabled || s.exemptAdmin !== form.exemptAdmin || FIELDS.some((f) => String(s[f]) !== form[f].trim());
});
const canSave = computed(() => dirty.value && !saving.value && Object.keys(errors.value).length === 0);

async function load() {
  loading.value = true;
  loadError.value = null;
  try {
    fill(await apiJson<PanelRateLimitSettings>("/api/v1/admin/panel-rate-limit", { fallbackError: t("settings.panelRateLimit.loadError") }));
  } catch (err) {
    loadError.value = errorText(err, t("settings.panelRateLimit.loadError"));
  } finally {
    loading.value = false;
  }
}

async function save() {
  if (!canSave.value) return;
  saving.value = true;
  try {
    const body: PanelRateLimitSettings = {
      enabled: form.enabled,
      exemptAdmin: form.exemptAdmin,
      userRpm: Number(form.userRpm),
      heavyRpm: Number(form.heavyRpm),
      publicIpRpm: Number(form.publicIpRpm),
    };
    fill(await apiJson<PanelRateLimitSettings>("/api/v1/admin/panel-rate-limit", { method: "PUT", body, fallbackError: t("settings.panelRateLimit.saveError") }));
    toast.success(t("settings.panelRateLimit.saved"));
  } catch (err) {
    toast.error(errorText(err, t("settings.panelRateLimit.saveError")));
  } finally {
    saving.value = false;
  }
}

onMounted(() => void load());
</script>

<template>
  <UiCard icon="gauge" :title="t('settings.panelRateLimit.title')">
    <template #actions>
      <UiBadge v-if="saved" :tone="saved.enabled ? 'success' : 'neutral'" dot>
        {{ saved.enabled ? t("settings.panelRateLimit.on") : t("settings.panelRateLimit.off") }}
      </UiBadge>
    </template>

    <p class="mb-4 text-xs leading-relaxed text-fg-subtle">{{ t("settings.panelRateLimit.help") }}</p>

    <p v-if="loadError" class="text-xs text-danger">{{ loadError }}</p>
    <p v-else-if="loading && !saved" class="py-4 text-center text-xs text-fg-subtle">{{ t("common.loading") }}</p>
    <div v-else class="space-y-4">
      <div class="flex flex-wrap gap-x-8 gap-y-3">
        <UiSwitch v-model="form.enabled" :label="t('settings.panelRateLimit.enabled')" />
        <UiSwitch v-model="form.exemptAdmin" :disabled="!form.enabled" :label="t('settings.panelRateLimit.exemptAdmin')" />
      </div>
      <div class="grid gap-4 sm:grid-cols-3" :class="form.enabled ? '' : 'opacity-60'">
        <div v-for="f in FIELDS" :key="f">
          <label :for="`prl-${f}`" class="text-xs font-medium text-fg-muted">{{ t(`settings.panelRateLimit.fields.${f}`) }}</label>
          <div class="relative mt-1">
            <input
              :id="`prl-${f}`"
              v-model="form[f]"
              type="number"
              min="0"
              :max="PANEL_RATE_LIMIT_RPM_MAX"
              step="1"
              class="input pr-14 font-mono"
              :disabled="!form.enabled"
            />
            <span class="pointer-events-none absolute right-3 top-1/2 -translate-y-1/2 text-2xs text-fg-subtle">/ min</span>
          </div>
          <p v-if="errors[f]" class="mt-1 text-2xs text-danger">{{ errors[f] }}</p>
          <p v-else class="mt-1 text-2xs text-fg-subtle">{{ t(`settings.panelRateLimit.hints.${f}`) }}</p>
        </div>
      </div>
      <p class="flex items-start gap-1.5 text-2xs text-fg-subtle">
        <UiIcon name="info" :size="12" class="mt-px shrink-0" />
        {{ t("settings.panelRateLimit.note") }}
      </p>
      <div class="flex justify-end border-t border-line/70 pt-3">
        <button type="button" class="btn btn-primary btn-sm" :disabled="!canSave" @click="save">
          <UiIcon :name="saving ? 'loader' : 'check'" :size="13" :spin="saving" />
          {{ t("common.save") }}
        </button>
      </div>
    </div>
  </UiCard>
</template>
