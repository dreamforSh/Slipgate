<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { useI18n } from "vue-i18n";
import {
  errorPassthroughOutcome,
  errorPassthroughSnapshotRules,
  matchErrorPassthroughRule,
  type ErrorPassthroughRule,
  type ErrorPassthroughRuleListResponse,
} from "@slipgate/contracts";
import ConfirmButton from "../../ui/ConfirmButton.vue";
import EmptyState from "../../ui/EmptyState.vue";
import PlatformIcon from "../../ui/PlatformIcon.vue";
import UiBadge from "../../ui/UiBadge.vue";
import UiCard from "../../ui/UiCard.vue";
import UiIcon from "../../ui/UiIcon.vue";
import UiSelect from "../../ui/UiSelect.vue";
import UiSwitch from "../../ui/UiSwitch.vue";
import { apiJson, errorText } from "../../../lib/api";
import { PROVIDER_OPTIONS } from "../../../lib/format";
import { useToastStore } from "../../../stores/toast";
import ErrorPassthroughRuleModal from "./ErrorPassthroughRuleModal.vue";

/**
 * Ops → error passthrough rules (sub2api parity): how upstream errors that reach callers are
 * answered. Rules are evaluated in priority order on the final upstream error (after failover),
 * can replace its status and message, and can keep it out of the request error center.
 */
const { t } = useI18n();
const toast = useToastStore();

const rules = ref<ErrorPassthroughRule[]>([]);
const max = ref(200);
const loading = ref(false);
const loadError = ref<string | null>(null);
const busyId = ref<string | null>(null);

const editorOpen = ref(false);
const editing = ref<ErrorPassthroughRule | null>(null);

const enabledCount = computed(() => rules.value.filter((r) => r.enabled).length);
const platformLabel = (p: string) => PROVIDER_OPTIONS.find((o) => o.value === p)?.label ?? p;

async function load() {
  loading.value = true;
  loadError.value = null;
  try {
    const res = await apiJson<ErrorPassthroughRuleListResponse>("/api/v1/admin/error-passthrough-rules", {
      fallbackError: t("security.ops.passthrough.loadError"),
    });
    rules.value = res.items;
    max.value = res.max;
  } catch (err) {
    loadError.value = errorText(err, t("security.ops.passthrough.loadError"));
  } finally {
    loading.value = false;
  }
}

function openCreate() {
  editing.value = null;
  editorOpen.value = true;
}

function openEdit(rule: ErrorPassthroughRule) {
  editing.value = rule;
  editorOpen.value = true;
}

async function toggle(rule: ErrorPassthroughRule, enabled: boolean) {
  busyId.value = rule.id;
  try {
    const res = await apiJson<{ rule: ErrorPassthroughRule }>(`/api/v1/admin/error-passthrough-rules/${encodeURIComponent(rule.id)}`, {
      method: "PATCH",
      body: { enabled },
      fallbackError: t("security.ops.passthrough.toggleError"),
    });
    rules.value = rules.value.map((r) => (r.id === rule.id ? res.rule : r));
  } catch (err) {
    toast.error(errorText(err, t("security.ops.passthrough.toggleError")));
  } finally {
    busyId.value = null;
  }
}

async function remove(rule: ErrorPassthroughRule) {
  busyId.value = rule.id;
  try {
    await apiJson(`/api/v1/admin/error-passthrough-rules/${encodeURIComponent(rule.id)}`, {
      method: "DELETE",
      fallbackError: t("security.ops.passthrough.deleteError"),
    });
    rules.value = rules.value.filter((r) => r.id !== rule.id);
    toast.success(t("security.ops.passthrough.deleted"));
  } catch (err) {
    toast.error(errorText(err, t("security.ops.passthrough.deleteError")));
  } finally {
    busyId.value = null;
  }
}

/* ---------------- Try an upstream error ---------------- */

const probe = ref({ platform: "anthropic", status: "529", body: '{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}' });
const probeResult = computed(() => {
  const status = Number(probe.value.status);
  if (!Number.isInteger(status) || status < 400 || status > 599) return null;
  const snap = errorPassthroughSnapshotRules(rules.value);
  const hit = matchErrorPassthroughRule(snap, probe.value.platform, status, probe.value.body);
  const outcome = errorPassthroughOutcome(hit, status, "");
  return { hit, status: outcome.status, customMessage: hit && !hit.passthroughBody ? hit.customMessage : null, recorded: outcome.recorded };
});

onMounted(() => void load());
</script>

<template>
  <div class="space-y-6">
    <UiCard icon="shield" :title="t('security.ops.passthrough.title')">
      <template #actions>
        <UiBadge v-if="rules.length" tone="accent" dot>{{ t("security.ops.passthrough.badge", { enabled: enabledCount, total: rules.length }) }}</UiBadge>
        <button type="button" class="btn btn-ghost btn-sm" :disabled="loading" @click="load">
          <UiIcon name="refresh" :size="13" :spin="loading" />
          {{ t("security.ops.passthrough.refresh") }}
        </button>
        <button type="button" class="btn btn-primary btn-sm" :disabled="rules.length >= max" @click="openCreate">
          <UiIcon name="plus" :size="13" />
          {{ t("security.ops.passthrough.create") }}
        </button>
      </template>

      <p class="mb-4 text-xs leading-relaxed text-fg-subtle">{{ t("security.ops.passthrough.help") }}</p>

      <p v-if="loadError" class="text-xs text-danger">{{ loadError }}</p>
      <p v-else-if="loading && rules.length === 0" class="py-6 text-center text-xs text-fg-subtle">{{ t("common.loading") }}</p>
      <EmptyState v-else-if="rules.length === 0" icon="shield" compact :title="t('security.ops.passthrough.emptyTitle')">
        <p class="w-full max-w-md text-xs leading-relaxed text-fg-subtle">{{ t("security.ops.passthrough.emptyBody") }}</p>
        <button type="button" class="btn btn-primary btn-sm" @click="openCreate">
          <UiIcon name="plus" :size="13" />
          {{ t("security.ops.passthrough.create") }}
        </button>
      </EmptyState>

      <ul v-else class="divide-y divide-line/70">
        <li v-for="rule in rules" :key="rule.id" class="flex flex-col gap-3 py-3.5 first:pt-0 last:pb-0 sm:flex-row sm:items-start">
          <div class="flex shrink-0 items-center gap-3 sm:w-24 sm:flex-col sm:items-start sm:gap-1.5">
            <span class="code-chip" :title="t('security.ops.passthrough.priority')">#{{ rule.priority }}</span>
            <UiSwitch
              :model-value="rule.enabled"
              :disabled="busyId === rule.id"
              :label="rule.enabled ? t('security.ops.passthrough.on') : t('security.ops.passthrough.off')"
              @update:model-value="toggle(rule, $event)"
            />
          </div>

          <div class="min-w-0 flex-1 space-y-1.5" :class="rule.enabled ? '' : 'opacity-60'">
            <p class="flex flex-wrap items-center gap-2">
              <span class="font-medium text-fg">{{ rule.name }}</span>
              <UiBadge v-if="rule.skipMonitoring" tone="neutral">{{ t("security.ops.passthrough.skipMonitoring") }}</UiBadge>
            </p>
            <p v-if="rule.description" class="text-xs text-fg-subtle">{{ rule.description }}</p>
            <div class="flex flex-wrap items-center gap-1.5 text-2xs text-fg-muted">
              <span class="text-fg-subtle">{{ t("security.ops.passthrough.when") }}</span>
              <span v-for="code in rule.errorCodes" :key="`c${code}`" class="code-chip">{{ code }}</span>
              <span v-if="rule.errorCodes.length && rule.keywords.length" class="rounded bg-surface-2 px-1.5 py-0.5 font-medium uppercase">
                {{ t(`security.ops.passthrough.matchMode.${rule.matchMode}`) }}
              </span>
              <span v-for="kw in rule.keywords" :key="`k${kw}`" class="rounded border border-line px-1.5 py-0.5 font-mono">“{{ kw }}”</span>
            </div>
            <div class="flex flex-wrap items-center gap-1.5 text-2xs text-fg-muted">
              <span class="text-fg-subtle">{{ t("security.ops.passthrough.platforms") }}</span>
              <span v-if="rule.platforms.length === 0">{{ t("security.ops.passthrough.allPlatforms") }}</span>
              <span v-for="p in rule.platforms" :key="p" class="inline-flex items-center gap-1 rounded border border-line px-1.5 py-0.5">
                <PlatformIcon :platform="p" :size="10" />
                {{ platformLabel(p) }}
              </span>
            </div>
            <p class="flex flex-wrap items-center gap-x-3 gap-y-1 text-2xs">
              <span class="inline-flex items-center gap-1 text-fg-muted">
                <UiIcon name="arrow-right" :size="11" />
                {{ rule.passthroughCode ? t("security.ops.passthrough.keepStatus") : t("security.ops.passthrough.replaceStatus", { code: rule.responseCode }) }}
              </span>
              <span class="min-w-0 text-fg-muted">
                {{ rule.passthroughBody ? t("security.ops.passthrough.keepMessage") : t("security.ops.passthrough.replaceMessage") }}
                <span v-if="!rule.passthroughBody" class="break-all text-fg">“{{ rule.customMessage }}”</span>
              </span>
            </p>
          </div>

          <div class="flex shrink-0 gap-1.5 sm:justify-end">
            <button type="button" class="btn btn-secondary btn-sm" :disabled="busyId === rule.id" @click="openEdit(rule)">
              <UiIcon name="pencil" :size="12" />
              {{ t("common.edit") }}
            </button>
            <ConfirmButton size="sm" :disabled="busyId === rule.id" @confirm="remove(rule)" />
          </div>
        </li>
      </ul>
    </UiCard>

    <UiCard icon="search" :title="t('security.ops.passthrough.probe.title')">
      <div class="grid gap-4 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
        <div class="space-y-3">
          <div class="grid grid-cols-[minmax(0,1fr)_7rem] gap-3">
            <div>
              <label class="text-xs font-medium text-fg-muted" for="epr-probe-platform">{{ t("security.ops.passthrough.probe.platform") }}</label>
              <UiSelect id="epr-probe-platform" v-model="probe.platform" class="select mt-1">
                <option v-for="p in PROVIDER_OPTIONS" :key="p.value" :value="p.value">{{ p.label }}</option>
              </UiSelect>
            </div>
            <div>
              <label class="text-xs font-medium text-fg-muted" for="epr-probe-status">{{ t("security.ops.passthrough.probe.status") }}</label>
              <input id="epr-probe-status" v-model="probe.status" type="number" min="400" max="599" class="input mt-1 font-mono" />
            </div>
          </div>
          <div>
            <label class="text-xs font-medium text-fg-muted" for="epr-probe-body">{{ t("security.ops.passthrough.probe.body") }}</label>
            <textarea id="epr-probe-body" v-model="probe.body" rows="4" spellcheck="false" class="input mt-1 resize-y font-mono text-xs" />
          </div>
        </div>
        <div class="rounded-xl border border-line bg-surface-2/30 p-4 text-xs" aria-live="polite">
          <template v-if="!probeResult">
            <p class="text-fg-subtle">{{ t("security.ops.passthrough.probe.invalidStatus") }}</p>
          </template>
          <template v-else-if="probeResult.hit">
            <p class="flex items-center gap-1.5 font-medium text-fg">
              <UiIcon name="check-circle" :size="13" class="text-success" />
              {{ t("security.ops.passthrough.probe.matched", { name: probeResult.hit.name }) }}
            </p>
            <dl class="mt-3 space-y-1.5">
              <div class="flex gap-2">
                <dt class="w-20 shrink-0 text-fg-subtle">{{ t("security.ops.passthrough.probe.answerStatus") }}</dt>
                <dd class="font-mono text-fg">{{ probeResult.status }}</dd>
              </div>
              <div class="flex gap-2">
                <dt class="w-20 shrink-0 text-fg-subtle">{{ t("security.ops.passthrough.probe.answerMessage") }}</dt>
                <dd class="min-w-0 break-all text-fg">{{ probeResult.customMessage ?? t("security.ops.passthrough.probe.upstreamMessage") }}</dd>
              </div>
              <div class="flex gap-2">
                <dt class="w-20 shrink-0 text-fg-subtle">{{ t("security.ops.passthrough.probe.recorded") }}</dt>
                <dd class="text-fg">{{ probeResult.recorded ? t("security.ops.passthrough.probe.yes") : t("security.ops.passthrough.probe.no") }}</dd>
              </div>
            </dl>
          </template>
          <template v-else>
            <p class="flex items-center gap-1.5 font-medium text-fg">
              <UiIcon name="info" :size="13" class="text-fg-subtle" />
              {{ t("security.ops.passthrough.probe.noMatch") }}
            </p>
            <p class="mt-2 text-fg-subtle">{{ t("security.ops.passthrough.probe.noMatchHelp") }}</p>
          </template>
          <p class="mt-4 border-t border-line/70 pt-3 text-2xs text-fg-subtle">{{ t("security.ops.passthrough.probe.note") }}</p>
        </div>
      </div>
    </UiCard>

    <ErrorPassthroughRuleModal v-model:open="editorOpen" :rule="editing" @saved="load" />
  </div>
</template>
