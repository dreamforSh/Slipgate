<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import UiIcon from "./UiIcon.vue";
import { countryName, normalizeCountry } from "../../lib/countries";
import { cachedFlag, loadFlag } from "../../lib/flags";

/**
 * Country flag (3:2 SVG from assets/flags, MIT country-flag-icons) for an ISO 3166-1 alpha-2
 * code; a globe when the code is unknown or has no flag. Each flag is its own lazy chunk, fetched
 * the first time any component shows it and cached for the session. The SVGs are trusted static
 * files without ids or scripts, so several inline copies never clash.
 */
const props = withDefaults(
  defineProps<{
    code?: string | null;
    /** Height in px (the flag is 1.5x as wide). */
    size?: number;
    /** Where the code came from, for the tooltip: looked up through the exit, or guessed from the name. */
    source?: "exit" | "name" | string | null;
    /** Overrides the tooltip. */
    title?: string;
  }>(),
  { code: null, size: 12, source: null, title: undefined },
);

const { t } = useI18n();
const cc = computed(() => normalizeCountry(props.code));
const svg = ref<string | null>(cachedFlag(cc.value) ?? null);

watch(
  cc,
  async (code) => {
    svg.value = cachedFlag(code) ?? null;
    if (svg.value || !code) return;
    try {
      const markup = await loadFlag(code);
      if (cc.value === code) svg.value = markup;
    } catch {
      // Chunk failed to load (offline, stale deploy): keep the globe.
    }
  },
  { immediate: true },
);

const label = computed(() => {
  if (props.title) return props.title;
  if (!cc.value) return t("clash.country.unknown");
  const name = `${countryName(cc.value)} (${cc.value})`;
  if (props.source === "name") return t("clash.country.fromName", { name });
  if (props.source === "exit") return t("clash.country.fromExit", { name });
  return name;
});
</script>

<template>
  <span
    v-if="svg"
    class="inline-block shrink-0 overflow-hidden rounded-[2px] outline outline-1 -outline-offset-1 outline-black/15 dark:outline-white/20 [&>svg]:block [&>svg]:h-full [&>svg]:w-full"
    :class="source === 'name' ? 'opacity-80' : ''"
    :style="{ width: `${size * 1.5}px`, height: `${size}px` }"
    role="img"
    :title="label"
    :aria-label="label"
    v-html="svg"
  />
  <span
    v-else
    class="inline-flex shrink-0 items-center justify-center text-fg-subtle"
    :style="{ width: `${size * 1.5}px`, height: `${size}px` }"
    role="img"
    :title="label"
    :aria-label="label"
  >
    <UiIcon name="globe" :size="Math.round(size * 1.05)" />
  </span>
</template>
