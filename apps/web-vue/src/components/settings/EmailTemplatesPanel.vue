<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import {
  EMAIL_TEMPLATE_EVENTS,
  EMAIL_TEMPLATE_LOCALES,
  emailTemplateIssues,
  type EmailTemplate,
  type EmailTemplateEvent,
  type EmailTemplateListItem,
  type EmailTemplateListResponse,
  type EmailTemplateLocale,
  type PreviewEmailTemplateResponse,
} from "@slipgate/contracts";
import ConfirmButton from "../ui/ConfirmButton.vue";
import UiBadge from "../ui/UiBadge.vue";
import UiCard from "../ui/UiCard.vue";
import UiIcon from "../ui/UiIcon.vue";
import UiSelect from "../ui/UiSelect.vue";
import { apiJson, errorText } from "../../lib/api";
import { formatRelative } from "../../lib/format";
import { useToastStore } from "../../stores/toast";

/**
 * Settings → Email → templates (sub2api parity): the subject and HTML of each portal mail per
 * language, with {{placeholders}}; preview renders with sample values inside a script-less
 * sandboxed frame, restore brings the built-in template back.
 */
const { t, locale: uiLocale } = useI18n();
const toast = useToastStore();

const list = ref<EmailTemplateListItem[]>([]);
const event = ref<EmailTemplateEvent>("verify_code");
const locale = ref<EmailTemplateLocale>(uiLocale.value.toLowerCase().startsWith("zh") ? "zh" : "en");
const current = ref<EmailTemplate | null>(null);
const subject = ref("");
const html = ref("");
const loading = ref(false);
const loadError = ref<string | null>(null);
const saving = ref(false);
const restoring = ref(false);
const previewing = ref(false);
const preview = ref<PreviewEmailTemplateResponse | null>(null);
const htmlArea = ref<HTMLTextAreaElement | null>(null);

const dirty = computed(() => current.value !== null && (subject.value !== current.value.subject || html.value !== current.value.html));
const issues = computed(() => emailTemplateIssues(event.value, subject.value, html.value));
const canSave = computed(
  () => dirty.value && !saving.value && subject.value.trim() !== "" && html.value.trim() !== "" && issues.value.missing.length === 0 && issues.value.unknown.length === 0,
);
const customizedCount = computed(() => list.value.filter((i) => i.customized).length);
/** `{{name}}` as written in a template (built here: braces can't appear in template text). */
const token = (name: string) => "{" + "{" + name + "}" + "}";
const missingText = computed(() => issues.value.missing.map(token).join(", "));
const unknownText = computed(() => issues.value.unknown.map(token).join(", "));
const isCustomized = (ev: EmailTemplateEvent, loc: EmailTemplateLocale) => list.value.some((i) => i.event === ev && i.locale === loc && i.customized);

async function loadList() {
  try {
    list.value = (await apiJson<EmailTemplateListResponse>("/api/v1/admin/email/templates")).items;
  } catch {
    // The editor still works; badges just stay off.
  }
}

async function loadTemplate() {
  loading.value = true;
  loadError.value = null;
  preview.value = null;
  try {
    const res = await apiJson<EmailTemplate>(`/api/v1/admin/email/templates/${event.value}/${locale.value}`, {
      fallbackError: t("settings.emailTemplates.loadError"),
    });
    current.value = res;
    subject.value = res.subject;
    html.value = res.html;
  } catch (err) {
    loadError.value = errorText(err, t("settings.emailTemplates.loadError"));
  } finally {
    loading.value = false;
  }
}

/** Switching event or language with unsaved edits asks first (the edits would be lost). */
let reverting = false;
watch([event, locale], ([ev, loc], [prevEv, prevLoc]) => {
  if (reverting) {
    reverting = false;
    return;
  }
  if (dirty.value && !window.confirm(t("settings.emailTemplates.discardConfirm"))) {
    reverting = true;
    event.value = prevEv;
    locale.value = prevLoc;
    return;
  }
  void ev;
  void loc;
  void loadTemplate();
});

function insertPlaceholder(name: string) {
  const text = token(name);
  const el = htmlArea.value;
  if (!el) {
    html.value += text;
    return;
  }
  const start = el.selectionStart ?? html.value.length;
  const end = el.selectionEnd ?? start;
  html.value = html.value.slice(0, start) + text + html.value.slice(end);
  requestAnimationFrame(() => {
    el.focus();
    el.setSelectionRange(start + text.length, start + text.length);
  });
}

async function runPreview() {
  previewing.value = true;
  try {
    preview.value = await apiJson<PreviewEmailTemplateResponse>("/api/v1/admin/email/templates/preview", {
      method: "POST",
      body: { event: event.value, locale: locale.value, subject: subject.value, html: html.value },
      fallbackError: t("settings.emailTemplates.previewError"),
    });
  } catch (err) {
    toast.error(errorText(err, t("settings.emailTemplates.previewError")));
  } finally {
    previewing.value = false;
  }
}

async function save() {
  if (!canSave.value) return;
  saving.value = true;
  try {
    const res = await apiJson<EmailTemplate>(`/api/v1/admin/email/templates/${event.value}/${locale.value}`, {
      method: "PUT",
      body: { subject: subject.value, html: html.value },
      fallbackError: t("settings.emailTemplates.saveError"),
    });
    current.value = res;
    subject.value = res.subject;
    html.value = res.html;
    toast.success(t("settings.emailTemplates.saved"));
    void loadList();
  } catch (err) {
    toast.error(errorText(err, t("settings.emailTemplates.saveError")));
  } finally {
    saving.value = false;
  }
}

async function restore() {
  restoring.value = true;
  try {
    const res = await apiJson<EmailTemplate>(`/api/v1/admin/email/templates/${event.value}/${locale.value}`, {
      method: "DELETE",
      fallbackError: t("settings.emailTemplates.restoreError"),
    });
    current.value = res;
    subject.value = res.subject;
    html.value = res.html;
    preview.value = null;
    toast.success(t("settings.emailTemplates.restored"));
    void loadList();
  } catch (err) {
    toast.error(errorText(err, t("settings.emailTemplates.restoreError")));
  } finally {
    restoring.value = false;
  }
}

function revertEdits() {
  if (!current.value) return;
  subject.value = current.value.subject;
  html.value = current.value.html;
}

onMounted(() => {
  void loadList();
  void loadTemplate();
});
</script>

<template>
  <UiCard icon="mail" :title="t('settings.emailTemplates.title')">
    <template #actions>
      <UiBadge :tone="customizedCount ? 'accent' : 'neutral'" dot>
        {{ customizedCount ? t("settings.emailTemplates.badgeCustom", { n: customizedCount }) : t("settings.emailTemplates.badgeOfficial") }}
      </UiBadge>
    </template>

    <p class="mb-4 text-xs leading-relaxed text-fg-subtle">{{ t("settings.emailTemplates.help") }}</p>

    <div class="mb-4 grid gap-3 sm:grid-cols-2">
      <div>
        <label for="tmpl-event" class="text-xs font-medium text-fg-muted">{{ t("settings.emailTemplates.event") }}</label>
        <UiSelect id="tmpl-event" v-model="event" class="select mt-1">
          <option v-for="ev in EMAIL_TEMPLATE_EVENTS" :key="ev" :value="ev">
            {{ t(`settings.emailTemplates.events.${ev}`) }}{{ isCustomized(ev, locale) ? ` · ${t("settings.emailTemplates.customTag")}` : "" }}
          </option>
        </UiSelect>
      </div>
      <div>
        <label for="tmpl-locale" class="text-xs font-medium text-fg-muted">{{ t("settings.emailTemplates.locale") }}</label>
        <UiSelect id="tmpl-locale" v-model="locale" class="select mt-1">
          <option v-for="loc in EMAIL_TEMPLATE_LOCALES" :key="loc" :value="loc">
            {{ t(`settings.emailTemplates.locales.${loc}`) }}{{ isCustomized(event, loc) ? ` · ${t("settings.emailTemplates.customTag")}` : "" }}
          </option>
        </UiSelect>
      </div>
    </div>

    <p v-if="loadError" class="text-xs text-danger">{{ loadError }}</p>
    <p v-else-if="loading && !current" class="py-6 text-center text-xs text-fg-subtle">{{ t("common.loading") }}</p>

    <div v-else-if="current" class="grid gap-5 xl:grid-cols-2">
      <div class="min-w-0 space-y-3">
        <div class="flex flex-wrap items-center gap-2 text-2xs">
          <UiBadge :tone="current.customized ? 'accent' : 'neutral'">
            {{ current.customized ? t("settings.emailTemplates.customized") : t("settings.emailTemplates.official") }}
          </UiBadge>
          <span v-if="current.updatedAtIso" class="text-fg-subtle">{{ t("settings.emailTemplates.updatedAt", { time: formatRelative(current.updatedAtIso) }) }}</span>
          <UiBadge v-if="dirty" tone="warning">{{ t("settings.emailTemplates.unsaved") }}</UiBadge>
        </div>
        <div>
          <label for="tmpl-subject" class="text-xs font-medium text-fg-muted">{{ t("settings.emailTemplates.subject") }}</label>
          <input id="tmpl-subject" v-model="subject" maxlength="300" class="input mt-1" />
        </div>
        <div>
          <label for="tmpl-html" class="text-xs font-medium text-fg-muted">{{ t("settings.emailTemplates.html") }}</label>
          <textarea
            id="tmpl-html"
            ref="htmlArea"
            v-model="html"
            rows="14"
            spellcheck="false"
            class="input mt-1 min-h-[16rem] resize-y font-mono text-2xs leading-relaxed"
          />
        </div>
        <div>
          <p class="text-xs font-medium text-fg-muted">{{ t("settings.emailTemplates.placeholders") }}</p>
          <div class="mt-1.5 flex flex-wrap gap-1.5">
            <button
              v-for="name in current.placeholders"
              :key="name"
              type="button"
              class="rounded-md border px-1.5 py-0.5 font-mono text-2xs transition-colors hover:border-accent/50 hover:text-fg"
              :class="current.required.includes(name) ? 'border-accent/40 text-fg' : 'border-line text-fg-muted'"
              :title="t(`settings.emailTemplates.vars.${name}`)"
              @click="insertPlaceholder(name)"
            >
              {{ token(name) }}
            </button>
          </div>
          <p class="mt-1.5 text-2xs text-fg-subtle">{{ t("settings.emailTemplates.placeholdersHelp") }}</p>
        </div>
        <p v-if="issues.missing.length" class="flex items-start gap-1.5 text-xs text-danger" role="alert">
          <UiIcon name="x-circle" :size="13" class="mt-px shrink-0" />
          {{ t("settings.emailTemplates.missing", { list: missingText }) }}
        </p>
        <p v-if="issues.unknown.length" class="flex items-start gap-1.5 text-xs text-danger" role="alert">
          <UiIcon name="x-circle" :size="13" class="mt-px shrink-0" />
          {{ t("settings.emailTemplates.unknown", { list: unknownText }) }}
        </p>

        <div class="flex flex-wrap items-center gap-2 border-t border-line/70 pt-3">
          <button type="button" class="btn btn-primary btn-sm" :disabled="!canSave" @click="save">
            <UiIcon :name="saving ? 'loader' : 'check'" :size="13" :spin="saving" />
            {{ t("common.save") }}
          </button>
          <button type="button" class="btn btn-secondary btn-sm" :disabled="previewing || !html.trim()" @click="runPreview">
            <UiIcon :name="previewing ? 'loader' : 'eye'" :size="13" :spin="previewing" />
            {{ t("settings.emailTemplates.preview") }}
          </button>
          <button v-if="dirty" type="button" class="btn btn-ghost btn-sm" @click="revertEdits">
            <UiIcon name="rotate-ccw" :size="13" />
            {{ t("settings.emailTemplates.revert") }}
          </button>
          <ConfirmButton
            v-if="current.customized"
            class="ml-auto"
            size="sm"
            icon="rotate-ccw"
            :label="t('settings.emailTemplates.restore')"
            :confirm-label="t('settings.emailTemplates.restoreConfirm')"
            :disabled="restoring"
            @confirm="restore"
          />
        </div>
      </div>

      <div class="min-w-0 space-y-2">
        <p class="text-xs font-medium text-fg-muted">{{ t("settings.emailTemplates.previewTitle") }}</p>
        <div v-if="preview" class="overflow-hidden rounded-xl border border-line">
          <p class="border-b border-line bg-surface-2/50 px-3 py-2 text-xs">
            <span class="text-fg-subtle">{{ t("settings.emailTemplates.subject") }}：</span>
            <span class="break-all text-fg">{{ preview.subject }}</span>
          </p>
          <iframe
            :srcdoc="preview.html"
            sandbox=""
            referrerpolicy="no-referrer"
            class="h-[26rem] w-full bg-white"
            :title="t('settings.emailTemplates.previewTitle')"
          />
        </div>
        <p v-else class="rounded-xl border border-dashed border-line px-4 py-10 text-center text-xs text-fg-subtle">
          {{ t("settings.emailTemplates.previewEmpty") }}
        </p>
        <p class="text-2xs text-fg-subtle">{{ t("settings.emailTemplates.previewNote") }}</p>
      </div>
    </div>
  </UiCard>
</template>
