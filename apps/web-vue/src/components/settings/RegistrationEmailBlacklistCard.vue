<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { useI18n } from "vue-i18n";
import {
  isRegistrationEmailBlacklisted,
  normalizeEmailForAliasDedup,
  parseRegistrationEmailBlacklist,
  REGISTRATION_EMAIL_BLACKLIST_MAX,
  registrationEmailBlacklistIdentities,
  splitEmailForPolicy,
  splitRegistrationEmailBlacklistText,
  type RegistrationEmailBlacklist,
  type RegistrationEmailBlacklistMatch,
  type RegistrationEmailBlacklistMatchesResponse,
  type UpdateRegistrationEmailBlacklistResponse,
} from "@slipgate/contracts";
import UiBadge from "../ui/UiBadge.vue";
import UiCard from "../ui/UiCard.vue";
import UiIcon from "../ui/UiIcon.vue";
import UiModal from "../ui/UiModal.vue";
import { apiJson, errorText } from "../../lib/api";
import { formatDateShort, formatRelative } from "../../lib/format";
import { useToastStore } from "../../stores/toast";

/**
 * Settings → Registration: exact addresses that may not sign up, matched by inbox (so +tags,
 * Gmail dots and googlemail.com don't get around an entry). Saved on its own, apart from the
 * settings save bar; after a save, accounts that already use a newly listed inbox are looked up
 * and can be suspended in one go.
 */
const { t } = useI18n();
const toast = useToastStore();

/** /api/v1/admin/users/batch-status takes at most this many ids per call. */
const SUSPEND_CHUNK = 500;
/** Invalid entries named under the editor (the rest are counted). */
const INVALID_SHOWN = 5;

const saved = ref<RegistrationEmailBlacklist | null>(null);
const text = ref("");
const loading = ref(false);
const loadError = ref<string | null>(null);
const saving = ref(false);

const parsed = computed(() => parseRegistrationEmailBlacklist(splitRegistrationEmailBlacklistText(text.value)));
const savedEmails = computed(() => saved.value?.emails ?? []);
const dirty = computed(() => {
  const next = parsed.value.emails;
  const prev = savedEmails.value;
  return next.length !== prev.length || next.some((e, i) => e !== prev[i]);
});
const tooMany = computed(() => parsed.value.emails.length > REGISTRATION_EMAIL_BLACKLIST_MAX);
const canSave = computed(() => Boolean(saved.value) && dirty.value && !saving.value && parsed.value.invalid.length === 0 && !tooMany.value);

const summary = computed(() =>
  savedEmails.value.length === 0
    ? { tone: "neutral" as const, text: t("authGuards.settings.emailBlacklist.badgeEmpty") }
    : { tone: "danger" as const, text: t("authGuards.settings.emailBlacklist.badgeCount", { n: savedEmails.value.length }) },
);

async function load() {
  loading.value = true;
  loadError.value = null;
  try {
    const res = await apiJson<RegistrationEmailBlacklist>("/api/v1/admin/registration-email-blacklist", {
      fallbackError: t("authGuards.settings.emailBlacklist.loadError"),
    });
    saved.value = res;
    text.value = res.emails.join("\n");
  } catch (err) {
    loadError.value = errorText(err, t("authGuards.settings.emailBlacklist.loadError"));
  } finally {
    loading.value = false;
  }
}

/** Rewrites the editor in stored form (lower-cased, de-duplicated, one per line). */
function tidy() {
  text.value = [...parsed.value.emails, ...parsed.value.invalid].join("\n");
}

function reset() {
  text.value = savedEmails.value.join("\n");
}

async function save() {
  if (!canSave.value) return;
  saving.value = true;
  try {
    const res = await apiJson<UpdateRegistrationEmailBlacklistResponse>("/api/v1/admin/registration-email-blacklist", {
      method: "PUT",
      body: { emails: parsed.value.emails },
      fallbackError: t("authGuards.settings.emailBlacklist.saveError"),
    });
    saved.value = { emails: res.emails, max: res.max, updatedAtIso: res.updatedAtIso };
    text.value = res.emails.join("\n");
    toast.success(t("authGuards.settings.emailBlacklist.savedDiff", { added: res.added.length, removed: res.removedCount }));
    // Newly listed inboxes may already have accounts: offer to suspend them right away.
    if (res.added.length > 0) await findMatches(res.added, true);
  } catch (err) {
    toast.error(errorText(err, t("authGuards.settings.emailBlacklist.saveError")));
  } finally {
    saving.value = false;
  }
}

/* ---------------- Try an address ---------------- */

const probe = ref("");
const identities = computed(() => registrationEmailBlacklistIdentities(parsed.value.emails));
const probeVerdict = computed<{ tone: "danger" | "success" | "neutral"; text: string } | null>(() => {
  const raw = probe.value.trim();
  if (!raw) return null;
  const parts = splitEmailForPolicy(raw);
  if (!parts || !parts.domain.includes(".")) return { tone: "neutral", text: t("authGuards.settings.emailBlacklist.probe.malformed") };
  if (isRegistrationEmailBlacklisted(raw, identities.value)) {
    const entry = identities.value.get(normalizeEmailForAliasDedup(raw)) ?? raw;
    return { tone: "danger", text: t("authGuards.settings.emailBlacklist.probe.blocked", { entry }) };
  }
  return { tone: "success", text: t("authGuards.settings.emailBlacklist.probe.allowed") };
});

const verdictClass: Record<string, string> = {
  success: "border-success/25 bg-success/[0.06] text-success",
  danger: "border-danger/25 bg-danger/[0.06] text-danger",
  neutral: "border-line bg-surface-2/50 text-fg-subtle",
};

/* ---------------- Existing accounts of listed inboxes ---------------- */

const matchesOpen = ref(false);
const matchesLoading = ref(false);
const matchesOnlyAdded = ref(false);
const matches = ref<RegistrationEmailBlacklistMatch[]>([]);
const matchesChecked = ref(0);
const matchesTruncated = ref(false);
const suspending = ref(false);

/**
 * Looks up active, non-admin accounts of the given inboxes (default: the saved list). With
 * `quiet`, the dialog only opens when something was found (the follow-up of a save).
 */
async function findMatches(emails?: string[], quiet = false) {
  matchesLoading.value = true;
  matchesOnlyAdded.value = Boolean(emails);
  if (!quiet) matchesOpen.value = true;
  try {
    const res = await apiJson<RegistrationEmailBlacklistMatchesResponse>("/api/v1/admin/registration-email-blacklist/matches", {
      method: "POST",
      body: emails ? { emails } : {},
      fallbackError: t("authGuards.settings.emailBlacklist.matches.loadError"),
    });
    matches.value = res.items;
    matchesChecked.value = res.checked;
    matchesTruncated.value = res.truncated;
    if (quiet && res.items.length > 0) matchesOpen.value = true;
  } catch (err) {
    toast.error(errorText(err, t("authGuards.settings.emailBlacklist.matches.loadError")));
    if (quiet) matchesOpen.value = false;
  } finally {
    matchesLoading.value = false;
  }
}

async function suspendAll() {
  const ids = matches.value.map((m) => m.userId);
  if (ids.length === 0 || suspending.value) return;
  suspending.value = true;
  let changed = 0;
  try {
    for (let i = 0; i < ids.length; i += SUSPEND_CHUNK) {
      const res = await apiJson<{ changed: number }>("/api/v1/admin/users/batch-status", {
        method: "POST",
        body: { userIds: ids.slice(i, i + SUSPEND_CHUNK), status: "suspended" },
        fallbackError: t("authGuards.settings.emailBlacklist.matches.suspendError"),
      });
      changed += res.changed;
    }
    toast.success(t("authGuards.settings.emailBlacklist.matches.suspended", { n: changed }));
    matches.value = [];
  } catch (err) {
    toast.error(errorText(err, t("authGuards.settings.emailBlacklist.matches.suspendError")));
  } finally {
    suspending.value = false;
  }
}

const suspendArmed = ref(false);
let armTimer: number | undefined;
function onSuspendClick() {
  if (!suspendArmed.value) {
    suspendArmed.value = true;
    window.clearTimeout(armTimer);
    armTimer = window.setTimeout(() => (suspendArmed.value = false), 4000);
    return;
  }
  window.clearTimeout(armTimer);
  suspendArmed.value = false;
  void suspendAll();
}

onMounted(() => void load());
</script>

<template>
  <UiCard icon="shield-alert" :title="t('authGuards.settings.emailBlacklist.title')">
    <template #actions>
      <UiBadge v-if="saved" :tone="summary.tone" dot>{{ summary.text }}</UiBadge>
    </template>

    <p v-if="loadError" class="flex flex-wrap items-center gap-2 text-xs text-danger">
      <UiIcon name="x-circle" :size="13" />
      {{ loadError }}
      <button type="button" class="btn btn-secondary btn-sm" @click="load">
        <UiIcon name="refresh" :size="13" />
        {{ t("authGuards.settings.emailBlacklist.retry") }}
      </button>
    </p>
    <p v-else-if="loading && !saved" class="py-6 text-center text-xs text-fg-subtle">{{ t("common.loading") }}</p>

    <div v-else class="grid gap-6 lg:grid-cols-5">
      <div class="min-w-0 space-y-3 lg:col-span-3">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <label for="set-email-blacklist" class="text-xs font-medium text-fg-muted">
            {{ t("authGuards.settings.emailBlacklist.label") }}
          </label>
          <span class="flex items-center gap-2 text-2xs text-fg-subtle">
            <UiBadge v-if="dirty" tone="warning">{{ t("authGuards.settings.emailBlacklist.unsaved") }}</UiBadge>
            <span class="font-mono tabular-nums" :class="tooMany ? 'text-danger' : ''">
              {{ t("authGuards.settings.emailBlacklist.stats", { n: parsed.emails.length, max: REGISTRATION_EMAIL_BLACKLIST_MAX }) }}
            </span>
          </span>
        </div>
        <textarea
          id="set-email-blacklist"
          v-model="text"
          rows="9"
          spellcheck="false"
          autocomplete="off"
          class="input min-h-[10rem] resize-y font-mono text-xs leading-relaxed"
          :class="parsed.invalid.length || tooMany ? 'border-danger/60 focus:border-danger' : ''"
          :placeholder="t('authGuards.settings.emailBlacklist.placeholder')"
          @blur="parsed.invalid.length === 0 && dirty && tidy()"
        />
        <p v-if="parsed.invalid.length" class="flex items-start gap-1.5 text-xs text-danger" role="alert">
          <UiIcon name="x-circle" :size="13" class="mt-px shrink-0" />
          <span class="min-w-0 break-all">
            {{
              t("authGuards.settings.emailBlacklist.invalid", {
                n: parsed.invalid.length,
                list: parsed.invalid.slice(0, INVALID_SHOWN).join(t("authGuards.listSeparator")),
              })
            }}
          </span>
        </p>
        <p v-else-if="tooMany" class="flex items-center gap-1.5 text-xs text-danger" role="alert">
          <UiIcon name="x-circle" :size="13" />
          {{ t("authGuards.settings.emailBlacklist.tooMany", { max: REGISTRATION_EMAIL_BLACKLIST_MAX }) }}
        </p>
        <p v-else class="text-xs leading-relaxed text-fg-subtle">{{ t("authGuards.settings.emailBlacklist.help") }}</p>

        <div class="flex flex-wrap items-center gap-2 pt-1">
          <button type="button" class="btn btn-primary btn-sm" :disabled="!canSave" @click="save">
            <UiIcon :name="saving ? 'loader' : 'check'" :size="13" :spin="saving" />
            {{ t("authGuards.settings.emailBlacklist.save") }}
          </button>
          <button v-if="dirty" type="button" class="btn btn-ghost btn-sm" :disabled="saving" @click="reset">
            <UiIcon name="rotate-ccw" :size="13" />
            {{ t("authGuards.settings.emailBlacklist.reset") }}
          </button>
          <span v-if="saved?.updatedAtIso" class="ml-auto text-2xs text-fg-subtle">
            {{ t("authGuards.settings.emailBlacklist.updatedAt", { time: formatRelative(saved.updatedAtIso) }) }}
          </span>
        </div>
      </div>

      <div class="min-w-0 space-y-4 lg:col-span-2">
        <div class="rounded-xl border border-line bg-surface-2/30 p-4">
          <label for="set-email-blacklist-probe" class="text-xs font-medium text-fg-muted">
            {{ t("authGuards.settings.emailBlacklist.probe.label") }}
          </label>
          <div class="relative mt-1.5">
            <UiIcon name="search" :size="14" class="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-fg-subtle" />
            <input
              id="set-email-blacklist-probe"
              v-model="probe"
              type="email"
              autocomplete="off"
              spellcheck="false"
              class="input pl-8 font-mono"
              placeholder="j.o.h.n+promo@googlemail.com"
            />
          </div>
          <div
            v-if="probeVerdict"
            class="mt-3 rounded-lg border px-3 py-2.5 text-xs font-medium"
            :class="verdictClass[probeVerdict.tone]"
            aria-live="polite"
          >
            <span class="break-all text-fg">{{ probeVerdict.text }}</span>
          </div>
          <p v-else class="mt-3 text-xs text-fg-subtle">{{ t("authGuards.settings.emailBlacklist.probe.hint") }}</p>
        </div>

        <ul class="space-y-2 text-xs leading-relaxed text-fg-subtle">
          <li class="flex items-start gap-2">
            <UiIcon name="shield" :size="13" class="mt-0.5 shrink-0 text-danger" />
            <span class="min-w-0">{{ t("authGuards.settings.emailBlacklist.scopeNote") }}</span>
          </li>
          <li class="flex items-start gap-2">
            <UiIcon name="users" :size="13" class="mt-0.5 shrink-0 text-fg-subtle" />
            <span class="min-w-0">{{ t("authGuards.settings.emailBlacklist.existingNote") }}</span>
          </li>
        </ul>

        <button type="button" class="btn btn-secondary btn-sm w-full justify-center" :disabled="savedEmails.length === 0" @click="findMatches()">
          <UiIcon name="search" :size="13" />
          {{ t("authGuards.settings.emailBlacklist.check") }}
        </button>
      </div>
    </div>

    <UiModal
      v-model:open="matchesOpen"
      width="lg"
      :title="matchesOnlyAdded ? t('authGuards.settings.emailBlacklist.matches.titleAdded') : t('authGuards.settings.emailBlacklist.matches.title')"
    >
      <div v-if="matchesLoading" class="py-8 text-center text-xs text-fg-subtle">
        <UiIcon name="loader" :size="16" spin class="mx-auto mb-2" />
        {{ t("common.loading") }}
      </div>
      <template v-else>
        <p class="text-xs text-fg-subtle">
          {{ t("authGuards.settings.emailBlacklist.matches.summary", { n: matchesChecked, m: matches.length }) }}
          <span v-if="matchesTruncated" class="text-warning">{{ t("authGuards.settings.emailBlacklist.matches.truncated", { n: matches.length }) }}</span>
        </p>
        <p
          v-if="matches.length === 0"
          class="mt-4 rounded-lg border border-dashed border-line px-4 py-6 text-center text-xs text-fg-subtle"
        >
          {{ t("authGuards.settings.emailBlacklist.matches.empty") }}
        </p>
        <div v-else class="mt-3 max-h-[50vh] overflow-auto rounded-lg border border-line">
          <table class="w-full min-w-[32rem] text-left text-xs">
            <thead class="sticky top-0 bg-surface-2 text-2xs uppercase tracking-wide text-fg-subtle">
              <tr>
                <th class="px-3 py-2 font-medium">{{ t("authGuards.settings.emailBlacklist.matches.email") }}</th>
                <th class="px-3 py-2 font-medium">{{ t("authGuards.settings.emailBlacklist.matches.matched") }}</th>
                <th class="px-3 py-2 font-medium">{{ t("authGuards.settings.emailBlacklist.matches.created") }}</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-line/70">
              <tr v-for="m in matches" :key="m.userId">
                <td class="px-3 py-2">
                  <p class="break-all font-mono text-fg">{{ m.email }}</p>
                  <p v-if="m.username" class="text-2xs text-fg-subtle">{{ m.username }}</p>
                </td>
                <td class="break-all px-3 py-2 font-mono text-fg-muted">{{ m.matchedEntry }}</td>
                <td class="whitespace-nowrap px-3 py-2 text-fg-subtle">{{ formatDateShort(m.createdAtIso) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <p v-if="matches.length" class="mt-3 flex items-start gap-1.5 text-xs text-fg-subtle">
          <UiIcon name="info" :size="13" class="mt-px shrink-0" />
          {{ t("authGuards.settings.emailBlacklist.matches.note") }}
        </p>
        <div class="mt-4 flex flex-wrap justify-end gap-2">
          <button type="button" class="btn btn-ghost btn-sm" @click="matchesOpen = false">{{ t("common.close") }}</button>
          <button
            v-if="matches.length"
            type="button"
            class="btn btn-sm"
            :class="suspendArmed ? 'btn-danger-solid' : 'btn-danger'"
            :disabled="suspending"
            @click="onSuspendClick"
          >
            <UiIcon :name="suspending ? 'loader' : 'lock'" :size="13" :spin="suspending" />
            {{
              suspendArmed
                ? t("authGuards.settings.emailBlacklist.matches.suspendConfirm", { n: matches.length })
                : t("authGuards.settings.emailBlacklist.matches.suspendAll", { n: matches.length })
            }}
          </button>
        </div>
      </template>
    </UiModal>
  </UiCard>
</template>
