<script setup lang="ts">
import { computed, reactive, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import type { ErrorPassthroughMatchMode, ErrorPassthroughRule, UpsertErrorPassthroughRuleRequest } from "@slipgate/contracts";
import PlatformIcon from "../../ui/PlatformIcon.vue";
import SegmentedControl from "../../ui/SegmentedControl.vue";
import UiIcon from "../../ui/UiIcon.vue";
import UiModal from "../../ui/UiModal.vue";
import UiSwitch from "../../ui/UiSwitch.vue";
import { apiJson, errorText } from "../../../lib/api";
import { PROVIDER_OPTIONS } from "../../../lib/format";
import { useToastStore } from "../../../stores/toast";

/**
 * Create / edit one global error passthrough rule: when it matches (status codes, body keywords,
 * any / all, platforms) and what the caller then gets (status, message, whether the error is
 * recorded). Saving publishes it to the data plane with the next snapshot.
 */
const open = defineModel<boolean>("open", { required: true });
const props = defineProps<{ rule: ErrorPassthroughRule | null }>();
const emit = defineEmits<{ (e: "saved", rule: ErrorPassthroughRule): void }>();

const { t } = useI18n();
const toast = useToastStore();

const form = reactive({
  name: "",
  description: "",
  priority: "100",
  enabled: true,
  codesText: "",
  keywordsText: "",
  matchMode: "any" as ErrorPassthroughMatchMode,
  platforms: [] as string[],
  passthroughCode: true,
  responseCode: "503",
  passthroughBody: true,
  customMessage: "",
  skipMonitoring: false,
});
const saving = ref(false);
const serverError = ref<string | null>(null);
const touched = ref(false);

watch(
  () => [open.value, props.rule] as const,
  ([isOpen, rule]) => {
    if (!isOpen) return;
    touched.value = false;
    serverError.value = null;
    form.name = rule?.name ?? "";
    form.description = rule?.description ?? "";
    form.priority = String(rule?.priority ?? 100);
    form.enabled = rule?.enabled ?? true;
    form.codesText = (rule?.errorCodes ?? []).join(", ");
    form.keywordsText = (rule?.keywords ?? []).join("\n");
    form.matchMode = rule?.matchMode ?? "any";
    form.platforms = [...(rule?.platforms ?? [])];
    form.passthroughCode = rule?.passthroughCode ?? true;
    form.responseCode = String(rule?.responseCode ?? 503);
    form.passthroughBody = rule?.passthroughBody ?? true;
    form.customMessage = rule?.customMessage ?? "";
    form.skipMonitoring = rule?.skipMonitoring ?? false;
  },
  { immediate: true },
);

const codes = computed(() => {
  const parts = form.codesText.split(/[\s,，;；]+/u).filter(Boolean);
  const valid: number[] = [];
  const invalid: string[] = [];
  for (const p of parts) {
    const n = Number(p);
    if (/^\d{3}$/.test(p) && n >= 400 && n <= 599) {
      if (!valid.includes(n)) valid.push(n);
    } else invalid.push(p);
  }
  return { valid, invalid };
});
const keywords = computed(() => [...new Set(form.keywordsText.split(/\r?\n/).map((k) => k.trim()).filter(Boolean))]);

const errors = computed(() => {
  const e: Record<string, string> = {};
  if (!form.name.trim()) e.name = t("security.ops.passthrough.form.errors.name");
  const priority = Number(form.priority);
  if (!Number.isInteger(priority) || priority < 0 || priority > 10000) e.priority = t("security.ops.passthrough.form.errors.priority");
  if (codes.value.invalid.length) e.codes = t("security.ops.passthrough.form.errors.codes", { list: codes.value.invalid.slice(0, 5).join(", ") });
  else if (codes.value.valid.length === 0 && keywords.value.length === 0) e.codes = t("security.ops.passthrough.form.errors.condition");
  if (keywords.value.some((k) => k.length > 200)) e.keywords = t("security.ops.passthrough.form.errors.keywordLength");
  const rc = Number(form.responseCode);
  if (!form.passthroughCode && !(Number.isInteger(rc) && rc >= 400 && rc <= 599)) e.responseCode = t("security.ops.passthrough.form.errors.responseCode");
  if (!form.passthroughBody && !form.customMessage.trim()) e.customMessage = t("security.ops.passthrough.form.errors.customMessage");
  return e;
});
const showError = (key: string) => (touched.value ? errors.value[key] : undefined);

const matchModeOptions = computed(() => [
  { value: "any" as ErrorPassthroughMatchMode, label: t("security.ops.passthrough.matchMode.any") },
  { value: "all" as ErrorPassthroughMatchMode, label: t("security.ops.passthrough.matchMode.all") },
]);

function togglePlatform(p: string) {
  const i = form.platforms.indexOf(p);
  if (i >= 0) form.platforms.splice(i, 1);
  else form.platforms.push(p);
}

async function save() {
  touched.value = true;
  if (Object.keys(errors.value).length > 0 || saving.value) return;
  saving.value = true;
  serverError.value = null;
  const body: UpsertErrorPassthroughRuleRequest = {
    name: form.name.trim(),
    description: form.description.trim(),
    priority: Number(form.priority),
    enabled: form.enabled,
    errorCodes: codes.value.valid,
    keywords: keywords.value,
    matchMode: form.matchMode,
    platforms: form.platforms,
    passthroughCode: form.passthroughCode,
    responseCode: form.passthroughCode ? null : Number(form.responseCode),
    passthroughBody: form.passthroughBody,
    customMessage: form.passthroughBody ? null : form.customMessage.trim(),
    skipMonitoring: form.skipMonitoring,
  };
  try {
    const path = props.rule ? `/api/v1/admin/error-passthrough-rules/${encodeURIComponent(props.rule.id)}` : "/api/v1/admin/error-passthrough-rules";
    const res = await apiJson<{ rule: ErrorPassthroughRule }>(path, {
      method: props.rule ? "PUT" : "POST",
      body,
      fallbackError: t("security.ops.passthrough.form.saveError"),
    });
    toast.success(props.rule ? t("security.ops.passthrough.form.updated") : t("security.ops.passthrough.form.created"));
    emit("saved", res.rule);
    open.value = false;
  } catch (err) {
    serverError.value = errorText(err, t("security.ops.passthrough.form.saveError"));
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <UiModal
    v-model:open="open"
    width="lg"
    :title="rule ? t('security.ops.passthrough.form.editTitle') : t('security.ops.passthrough.form.createTitle')"
  >
    <form class="space-y-5" novalidate @submit.prevent="save">
      <div class="grid gap-4 sm:grid-cols-[1fr_8rem]">
        <div>
          <label for="epr-name" class="text-xs font-medium text-fg-muted">{{ t("security.ops.passthrough.form.name") }}</label>
          <input id="epr-name" v-model="form.name" maxlength="100" class="input mt-1" :placeholder="t('security.ops.passthrough.form.namePlaceholder')" />
          <p v-if="showError('name')" class="mt-1 text-2xs text-danger">{{ showError("name") }}</p>
        </div>
        <div>
          <label for="epr-priority" class="text-xs font-medium text-fg-muted">{{ t("security.ops.passthrough.form.priority") }}</label>
          <input id="epr-priority" v-model="form.priority" type="number" min="0" max="10000" step="1" class="input mt-1 font-mono" />
          <p v-if="showError('priority')" class="mt-1 text-2xs text-danger">{{ showError("priority") }}</p>
        </div>
      </div>
      <p class="-mt-3 text-2xs text-fg-subtle">{{ t("security.ops.passthrough.form.priorityHelp") }}</p>

      <!-- When it matches -->
      <fieldset class="space-y-3 rounded-xl border border-line p-4">
        <legend class="px-1 text-xs font-semibold text-fg">{{ t("security.ops.passthrough.form.when") }}</legend>
        <div class="grid gap-4 sm:grid-cols-2">
          <div>
            <label for="epr-codes" class="text-xs font-medium text-fg-muted">{{ t("security.ops.passthrough.form.codes") }}</label>
            <input id="epr-codes" v-model="form.codesText" class="input mt-1 font-mono" placeholder="400, 402, 529" />
            <p v-if="showError('codes')" class="mt-1 text-2xs text-danger">{{ showError("codes") }}</p>
            <p v-else class="mt-1 text-2xs text-fg-subtle">{{ t("security.ops.passthrough.form.codesHelp") }}</p>
          </div>
          <div>
            <label for="epr-keywords" class="text-xs font-medium text-fg-muted">{{ t("security.ops.passthrough.form.keywords") }}</label>
            <textarea
              id="epr-keywords"
              v-model="form.keywordsText"
              rows="3"
              spellcheck="false"
              class="input mt-1 resize-y font-mono text-xs"
              :placeholder="t('security.ops.passthrough.form.keywordsPlaceholder')"
            />
            <p v-if="showError('keywords')" class="mt-1 text-2xs text-danger">{{ showError("keywords") }}</p>
            <p v-else class="mt-1 text-2xs text-fg-subtle">{{ t("security.ops.passthrough.form.keywordsHelp") }}</p>
          </div>
        </div>
        <div class="flex flex-wrap items-center gap-3">
          <span class="text-xs font-medium text-fg-muted">{{ t("security.ops.passthrough.form.matchMode") }}</span>
          <SegmentedControl v-model="form.matchMode" :options="matchModeOptions" />
          <span class="text-2xs text-fg-subtle">{{ t(`security.ops.passthrough.matchModeHelp.${form.matchMode}`) }}</span>
        </div>
        <div>
          <p class="text-xs font-medium text-fg-muted">
            {{ t("security.ops.passthrough.form.platforms") }}
            <span class="font-normal text-fg-subtle">· {{ form.platforms.length ? t("security.ops.passthrough.form.platformsSome", { n: form.platforms.length }) : t("security.ops.passthrough.allPlatforms") }}</span>
          </p>
          <div class="mt-2 flex flex-wrap gap-1.5">
            <button
              v-for="p in PROVIDER_OPTIONS"
              :key="p.value"
              type="button"
              class="inline-flex items-center gap-1.5 rounded-lg border px-2 py-1 text-2xs transition-colors"
              :class="form.platforms.includes(p.value) ? 'border-accent/50 bg-accent/10 text-fg' : 'border-line text-fg-subtle hover:border-line-strong hover:text-fg'"
              :aria-pressed="form.platforms.includes(p.value)"
              @click="togglePlatform(p.value)"
            >
              <PlatformIcon :platform="p.value" :size="11" />
              {{ p.label }}
            </button>
          </div>
        </div>
      </fieldset>

      <!-- What the caller gets -->
      <fieldset class="space-y-4 rounded-xl border border-line p-4">
        <legend class="px-1 text-xs font-semibold text-fg">{{ t("security.ops.passthrough.form.then") }}</legend>
        <div class="flex flex-wrap items-start gap-x-6 gap-y-3">
          <UiSwitch v-model="form.passthroughCode" :label="t('security.ops.passthrough.form.passthroughCode')" />
          <div v-if="!form.passthroughCode" class="w-40">
            <label for="epr-response-code" class="sr-only">{{ t("security.ops.passthrough.form.responseCode") }}</label>
            <input id="epr-response-code" v-model="form.responseCode" type="number" min="400" max="599" class="input font-mono" :placeholder="t('security.ops.passthrough.form.responseCode')" />
            <p v-if="showError('responseCode')" class="mt-1 text-2xs text-danger">{{ showError("responseCode") }}</p>
          </div>
        </div>
        <div class="space-y-2">
          <UiSwitch v-model="form.passthroughBody" :label="t('security.ops.passthrough.form.passthroughBody')" />
          <div v-if="!form.passthroughBody">
            <label for="epr-message" class="sr-only">{{ t("security.ops.passthrough.form.customMessage") }}</label>
            <textarea
              id="epr-message"
              v-model="form.customMessage"
              rows="2"
              maxlength="1000"
              class="input resize-y text-sm"
              :placeholder="t('security.ops.passthrough.form.customMessagePlaceholder')"
            />
            <p v-if="showError('customMessage')" class="mt-1 text-2xs text-danger">{{ showError("customMessage") }}</p>
            <p v-else class="mt-1 text-2xs text-fg-subtle">{{ t("security.ops.passthrough.form.customMessageHelp") }}</p>
          </div>
        </div>
        <div class="border-t border-line/70 pt-3">
          <UiSwitch v-model="form.skipMonitoring" :label="t('security.ops.passthrough.form.skipMonitoring')" />
          <p class="mt-1 pl-10 text-2xs text-fg-subtle">{{ t("security.ops.passthrough.form.skipMonitoringHelp") }}</p>
        </div>
      </fieldset>

      <div>
        <label for="epr-description" class="text-xs font-medium text-fg-muted">{{ t("security.ops.passthrough.form.description") }}</label>
        <input id="epr-description" v-model="form.description" maxlength="500" class="input mt-1" />
      </div>

      <p v-if="serverError" class="flex items-start gap-1.5 text-xs text-danger" role="alert">
        <UiIcon name="x-circle" :size="13" class="mt-px shrink-0" />
        {{ serverError }}
      </p>

      <div class="flex flex-wrap items-center justify-between gap-3 border-t border-line/70 pt-4">
        <UiSwitch v-model="form.enabled" :label="t('security.ops.passthrough.form.enabled')" />
        <div class="flex gap-2">
          <button type="button" class="btn btn-ghost btn-sm" @click="open = false">{{ t("common.cancel") }}</button>
          <button type="submit" class="btn btn-primary btn-sm" :disabled="saving">
            <UiIcon :name="saving ? 'loader' : 'check'" :size="13" :spin="saving" />
            {{ t("common.save") }}
          </button>
        </div>
      </div>
    </form>
  </UiModal>
</template>
