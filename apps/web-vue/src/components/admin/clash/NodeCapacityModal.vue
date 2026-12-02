<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { MAX_NODE_ACCOUNTS, type ClashExitNode } from "@slipgate/contracts";
import UiAlert from "../../ui/UiAlert.vue";
import UiIcon from "../../ui/UiIcon.vue";
import UiModal from "../../ui/UiModal.vue";

/**
 * Account capacity of one or more exit nodes: follow the pool default, unlimited, or a custom
 * cap. Emits `save` with the API value (null = default, 0 = unlimited, N = cap).
 */
const props = defineProps<{
  open: boolean;
  nodes: ClashExitNode[];
  /** The pool default cap (policy.maxAccountsPerExitIp). */
  defaultCap: number;
  busy: boolean;
}>();
const emit = defineEmits<{
  (e: "update:open", value: boolean): void;
  (e: "save", maxAccounts: number | null): void;
}>();

const { t } = useI18n();

type Mode = "default" | "unlimited" | "limit";
const mode = ref<Mode>("default");
const limit = ref(2);

watch(
  () => (props.open ? props.nodes.map((n) => n.nodeId).join(",") : null),
  (key) => {
    if (key === null) return;
    const only = props.nodes.length === 1 ? props.nodes[0] : undefined;
    mode.value = only?.capacityMode ?? "default";
    limit.value = only && only.capacityMode === "limit" && only.maxAccounts > 0 ? only.maxAccounts : Math.max(2, props.defaultCap);
  },
  { immediate: true },
);

/** Primary accounts already on the busiest selected exit (what a cap cannot go below). */
const occupied = computed(() => Math.max(0, ...props.nodes.map((n) => n.exitAccounts ?? n.boundAccounts)));
const reserved = computed(() => props.nodes.filter((n) => n.reservedBy).length);
const limitValid = computed(() => Number.isInteger(limit.value) && limit.value >= 1 && limit.value <= MAX_NODE_ACCOUNTS);
const effective = computed(() => (mode.value === "default" ? props.defaultCap : mode.value === "limit" ? limit.value : 0));
const belowOccupancy = computed(() => effective.value > 0 && effective.value < occupied.value);
const canSave = computed(() => !props.busy && props.nodes.length > 0 && (mode.value !== "limit" || limitValid.value));

function save() {
  if (!canSave.value) return;
  emit("save", mode.value === "default" ? null : mode.value === "unlimited" ? 0 : limit.value);
}

const OPTIONS: Mode[] = ["default", "unlimited", "limit"];
</script>

<template>
  <UiModal :open="open" :title="t('clash.capacity.title')" width="md" @update:open="emit('update:open', $event)">
    <template #icon>
      <span class="icon-chip icon-chip-accent h-8 w-8"><UiIcon name="users" :size="15" /></span>
    </template>

    <div class="space-y-4">
      <p class="text-xs text-fg-muted">
        {{ nodes.length === 1 ? t("clash.capacity.forNode", { name: nodes[0]?.name ?? "" }) : t("clash.capacity.forNodes", { n: nodes.length }) }}
      </p>

      <div class="space-y-2" role="radiogroup" :aria-label="t('clash.capacity.title')">
        <label
          v-for="opt in OPTIONS"
          :key="opt"
          class="flex cursor-pointer items-start gap-2.5 rounded-lg border px-3 py-2.5 transition-colors"
          :class="mode === opt ? 'border-accent/40 bg-accent/[0.05]' : 'border-line hover:bg-surface-2/60'"
        >
          <input v-model="mode" type="radio" name="node-capacity-mode" class="mt-0.5" :value="opt" />
          <span class="min-w-0 flex-1">
            <span class="block text-sm font-medium text-fg">{{ t(`clash.capacity.modes.${opt}`, { n: defaultCap }) }}</span>
            <span class="mt-0.5 block text-2xs text-fg-subtle">{{ t(`clash.capacity.hints.${opt}`, { n: defaultCap }) }}</span>
            <span v-if="opt === 'limit' && mode === 'limit'" class="mt-2 flex items-center gap-2">
              <input
                v-model.number="limit"
                type="number"
                min="1"
                :max="MAX_NODE_ACCOUNTS"
                step="1"
                class="input input-sm w-28 font-mono"
                :aria-label="t('clash.capacity.limitLabel')"
                @keydown.enter.prevent="save"
              />
              <span class="text-xs text-fg-muted">{{ t("clash.capacity.accounts") }}</span>
            </span>
          </span>
        </label>
      </div>

      <p class="text-2xs text-fg-subtle">{{ t("clash.capacity.sharedIpNote") }}</p>
      <UiAlert v-if="mode === 'limit' && !limitValid" tone="danger">{{ t("clash.capacity.invalid", { max: MAX_NODE_ACCOUNTS }) }}</UiAlert>
      <UiAlert v-else-if="belowOccupancy" tone="warning">{{ t("clash.capacity.belowOccupancy", { n: occupied }) }}</UiAlert>
      <UiAlert v-if="reserved > 0" tone="info">{{ t("clash.capacity.reservedNote", { n: reserved }) }}</UiAlert>
    </div>

    <template #footer>
      <button type="button" class="btn btn-secondary" @click="emit('update:open', false)">{{ t("common.cancel") }}</button>
      <button type="button" class="btn btn-primary" :disabled="!canSave" @click="save">
        <UiIcon :name="busy ? 'loader' : 'check'" :size="14" :spin="busy" />
        {{ t("common.save") }}
      </button>
    </template>
  </UiModal>
</template>
