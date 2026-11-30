<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { IconAlertTriangle, IconInfoCircle, IconMinus, IconPlus } from '@tabler/icons-vue'
import SegmentedControl from '../SegmentedControl.vue'
import MediaQualityRetentionEditor from './MediaQualityRetentionEditor.vue'
import {
  MEDIA_QUALITY_POINTS_MAX,
  MEDIA_QUALITY_POINTS_MIN,
  MEDIA_QUALITY_SLOT_CAPACITY_MAX,
  MEDIA_QUALITY_SLOT_CAPACITY_MIN,
  MEDIA_QUALITY_WEIGHT_MAX,
  MEDIA_QUALITY_WEIGHT_MIN,
  buildDefaultRetentionFromSlots,
  cloneMediaQualityPolicy,
  cloneRetentionPolicy,
  expandedItemScore,
  formatSignedScore,
  isIntegerInRange,
} from '../../utils/mediaQuality'
import type {
  MediaQualityGroupDefinition,
  MediaQualityPolicy,
  MediaQualityRetentionPolicy,
  MediaQualityValidationIssue,
} from '../../types/mediaQuality'

const props = defineProps<{
  modelValue: MediaQualityPolicy
  catalog: readonly MediaQualityGroupDefinition[]
  generation: number
  disabled?: boolean
  issues: readonly MediaQualityValidationIssue[]
}>()

const emit = defineEmits<{
  'update:modelValue': [value: MediaQualityPolicy]
}>()

const activeGroupId = ref('')
const rawInputs = reactive<Record<string, string>>({})

const effectiveRetention = computed<MediaQualityRetentionPolicy>(() =>
  props.modelValue.retention ?? buildDefaultRetentionFromSlots(props.modelValue.slots),
)

function weightKey(groupId: string) {
  return `w:${groupId}`
}

function itemKey(groupId: string, itemId: string) {
  return `p:${groupId}:${itemId}`
}

function syncRawInputs() {
  for (const key of Object.keys(rawInputs)) delete rawInputs[key]
  for (const group of props.modelValue.groups) {
    rawInputs[weightKey(group.id)] = Number.isFinite(group.weight) ? String(group.weight) : ''
    for (const item of group.items) {
      rawInputs[itemKey(group.id, item.id)] = Number.isFinite(item.points) ? String(item.points) : ''
    }
  }
}

watch(
  () => props.catalog,
  list => {
    if (!list.length) {
      activeGroupId.value = ''
      return
    }
    if (!list.some(group => group.id === activeGroupId.value)) {
      activeGroupId.value = list[0].id
    }
  },
  { immediate: true },
)

watch(() => props.generation, syncRawInputs, { immediate: true })

const groupErrorIds = computed(() => {
  const ids = new Set<string>()
  for (const issue of props.issues) {
    if (issue.groupId) ids.add(issue.groupId)
  }
  return ids
})

const groupOptions = computed(() =>
  props.catalog.map(definition => {
    const group = props.modelValue.groups.find(entry => entry.id === definition.id)
    const weight = group?.weight
    const hasError = groupErrorIds.value.has(definition.id)
    return {
      value: definition.id,
      label: definition.label,
      count: hasError ? '!' : Number.isInteger(weight) ? `×${weight}` : '?',
      title: hasError ? `${definition.label}存在无效数值` : `${definition.label}（权重 ${weight ?? 0}）`,
    }
  }),
)

const activeDefinition = computed(() =>
  props.catalog.find(group => group.id === activeGroupId.value) ?? props.catalog[0],
)

const activeGroup = computed(() =>
  props.modelValue.groups.find(group => group.id === activeDefinition.value?.id),
)

const isSizeOrBitrateGroup = computed(() =>
  activeDefinition.value?.id === 'fileSize' || activeDefinition.value?.id === 'videoBitrate',
)

const activeWeightValid = computed(() =>
  activeGroup.value
    ? isIntegerInRange(activeGroup.value.weight, MEDIA_QUALITY_WEIGHT_MIN, MEDIA_QUALITY_WEIGHT_MAX)
    : true,
)

function emitUpdatedPolicy(updater: (policy: MediaQualityPolicy) => void) {
  const next = cloneMediaQualityPolicy(props.modelValue)
  updater(next)
  emit('update:modelValue', next)
}

function updateRetention(nextRetention: MediaQualityRetentionPolicy) {
  const retention = cloneRetentionPolicy(nextRetention)
  // 多槽中存在同名 dv/hdr/sdr 规则时，同步旧三槽的合法容量。
  const slots = props.modelValue.slots.map(slot => {
    const matched = retention.slots.find(rule => rule.id === slot.id)
    if (matched && isIntegerInRange(matched.capacity, MEDIA_QUALITY_SLOT_CAPACITY_MIN, MEDIA_QUALITY_SLOT_CAPACITY_MAX)) {
      return { ...slot, capacity: matched.capacity }
    }
    return slot
  })
  emit('update:modelValue', { ...props.modelValue, retention, slots })
}

function parseIntegerInput(raw: string): number {
  const trimmed = raw.trim()
  if (!/^-?\d+$/.test(trimmed)) return Number.NaN
  return Number(trimmed)
}

function onWeightInput(groupId: string, event: Event) {
  const value = (event.target as HTMLInputElement).value
  rawInputs[weightKey(groupId)] = value
  const parsed = parseIntegerInput(value)
  emitUpdatedPolicy(policy => {
    const group = policy.groups.find(entry => entry.id === groupId)
    if (group) group.weight = parsed
  })
}

function stepWeight(groupId: string, delta: number) {
  const current = props.modelValue.groups.find(entry => entry.id === groupId)?.weight
  const base = Number.isInteger(current) ? current! : 0
  const next = Math.max(MEDIA_QUALITY_WEIGHT_MIN, Math.min(MEDIA_QUALITY_WEIGHT_MAX, base + delta))
  rawInputs[weightKey(groupId)] = String(next)
  emitUpdatedPolicy(policy => {
    const group = policy.groups.find(entry => entry.id === groupId)
    if (group) group.weight = next
  })
}

function onItemPointsInput(groupId: string, itemId: string, event: Event) {
  const value = (event.target as HTMLInputElement).value
  rawInputs[itemKey(groupId, itemId)] = value
  const parsed = parseIntegerInput(value)
  emitUpdatedPolicy(policy => {
    const group = policy.groups.find(entry => entry.id === groupId)
    const item = group?.items.find(entry => entry.id === itemId)
    if (item) item.points = parsed
  })
}

function stepItemPoints(groupId: string, itemId: string, delta: number) {
  const group = props.modelValue.groups.find(entry => entry.id === groupId)
  const current = group?.items.find(entry => entry.id === itemId)?.points
  const base = Number.isInteger(current) ? current! : 0
  const next = Math.max(MEDIA_QUALITY_POINTS_MIN, Math.min(MEDIA_QUALITY_POINTS_MAX, base + delta))
  rawInputs[itemKey(groupId, itemId)] = String(next)
  emitUpdatedPolicy(policy => {
    const targetGroup = policy.groups.find(entry => entry.id === groupId)
    const targetItem = targetGroup?.items.find(entry => entry.id === itemId)
    if (targetItem) targetItem.points = next
  })
}

function itemPoints(groupId: string, itemId: string): number {
  return props.modelValue.groups.find(entry => entry.id === groupId)?.items.find(entry => entry.id === itemId)?.points ?? 0
}

function isItemValid(groupId: string, itemId: string): boolean {
  return isIntegerInRange(itemPoints(groupId, itemId), MEDIA_QUALITY_POINTS_MIN, MEDIA_QUALITY_POINTS_MAX)
}

function scoreTone(score: number): 'positive' | 'negative' | 'neutral' {
  if (score > 0) return 'positive'
  if (score < 0) return 'negative'
  return 'neutral'
}
</script>

<template>
  <div class="mq-editor">
    <MediaQualityRetentionEditor
      :model-value="effectiveRetention"
      :catalog="catalog"
      :disabled="disabled"
      :issues="issues"
      @update:model-value="updateRetention"
    />

    <section class="mq-panel" aria-label="属性组权重与档位分值">
      <header class="mq-panel-header">
        <div>
          <h2>属性组权重与档位分</h2>
          <p>展开分 = 组权重（0–10）× 档位分（-100–100）；权重为 0 时该组不计分</p>
        </div>
      </header>

      <div v-if="catalog.length" class="mq-group-bar">
        <SegmentedControl
          v-model="activeGroupId"
          label="评分属性组"
          density="compact"
          :fade-end="true"
          :options="groupOptions"
          :disabled="disabled"
        />
      </div>

      <div v-if="activeDefinition && activeGroup" class="mq-group-body">
        <div class="mq-weight-row">
          <div class="mq-weight-info">
            <h3>{{ activeDefinition.label }}</h3>
            <span v-if="activeGroup.weight === 0" class="mq-muted-pill">不计分</span>
            <span v-else-if="activeWeightValid" class="mq-weight-hint">当前权重 ×{{ activeGroup.weight }}</span>
          </div>
          <div class="mq-stepper" :class="{ 'is-invalid': !activeWeightValid }">
            <button
              type="button"
              class="mq-step-btn"
              :disabled="disabled || (activeWeightValid && activeGroup.weight <= MEDIA_QUALITY_WEIGHT_MIN)"
              :aria-label="`减少${activeDefinition.label}权重`"
              @click="stepWeight(activeDefinition.id, -1)"
            >
              <IconMinus :size="14" aria-hidden="true" />
            </button>
            <input
              :id="`mq-weight-${activeDefinition.id}`"
              type="text"
              inputmode="numeric"
              class="mq-num-input mq-weight-input"
              :value="rawInputs[weightKey(activeDefinition.id)] ?? String(activeGroup.weight)"
              :disabled="disabled"
              :aria-label="`${activeDefinition.label}组权重（0 到 10 的整数）`"
              :aria-invalid="!activeWeightValid || undefined"
              @input="onWeightInput(activeDefinition.id, $event)"
              @keydown.up.prevent="stepWeight(activeDefinition.id, 1)"
              @keydown.down.prevent="stepWeight(activeDefinition.id, -1)"
            />
            <button
              type="button"
              class="mq-step-btn"
              :disabled="disabled || (activeWeightValid && activeGroup.weight >= MEDIA_QUALITY_WEIGHT_MAX)"
              :aria-label="`增加${activeDefinition.label}权重`"
              @click="stepWeight(activeDefinition.id, 1)"
            >
              <IconPlus :size="14" aria-hidden="true" />
            </button>
          </div>
        </div>
        <p v-if="!activeWeightValid" class="mq-inline-error" role="alert">
          <IconAlertTriangle :size="14" aria-hidden="true" />
          权重需为 {{ MEDIA_QUALITY_WEIGHT_MIN }}–{{ MEDIA_QUALITY_WEIGHT_MAX }} 的整数
        </p>

        <div v-if="isSizeOrBitrateGroup" class="mq-metric-note">
          <IconInfoCircle :size="14" aria-hidden="true" />
          <p>
            同一槽位全部候选共用一种可比指标：已启用视频码率且都有足够事实时优先按码率计分，否则按可比原始文件大小计分（有时长会按时长归一，同作品同档亦可用原大小），同槽只采纳一种；资料缺失或不可比时这两组暂不进该槽总分，入库及 SDR 分槽不依赖探测。分值可跨片源反超，总分相同时保留在库旧版。
          </p>
        </div>

        <div class="mq-items-head" aria-hidden="true">
          <span>档位</span>
          <span>档位分（-100–100）</span>
          <span class="mq-align-right">展开分</span>
        </div>

        <ul class="mq-items-list" :aria-label="`${activeDefinition.label}档位分值列表`">
          <li v-for="item in activeDefinition.items" :key="item.id" class="mq-item-row">
            <div class="mq-item-label">
              <label :for="`mq-item-${activeDefinition.id}-${item.id}`">{{ item.label }}</label>
              <span v-if="!isItemValid(activeDefinition.id, item.id)" class="mq-item-error" role="alert">需为 -100–100 整数</span>
            </div>

            <div class="mq-stepper" :class="{ 'is-invalid': !isItemValid(activeDefinition.id, item.id) }">
              <button
                type="button"
                class="mq-step-btn"
                :disabled="disabled || (isItemValid(activeDefinition.id, item.id) && itemPoints(activeDefinition.id, item.id) <= MEDIA_QUALITY_POINTS_MIN)"
                :aria-label="`减少${item.label}档位分`"
                @click="stepItemPoints(activeDefinition.id, item.id, -1)"
              >
                <IconMinus :size="14" aria-hidden="true" />
              </button>
              <input
                :id="`mq-item-${activeDefinition.id}-${item.id}`"
                type="text"
                inputmode="numeric"
                class="mq-num-input"
                :value="rawInputs[itemKey(activeDefinition.id, item.id)] ?? String(itemPoints(activeDefinition.id, item.id))"
                :disabled="disabled"
                :aria-label="`${activeDefinition.label} ${item.label} 档位分`"
                :aria-invalid="!isItemValid(activeDefinition.id, item.id) || undefined"
                @input="onItemPointsInput(activeDefinition.id, item.id, $event)"
                @keydown.up.prevent="stepItemPoints(activeDefinition.id, item.id, 1)"
                @keydown.down.prevent="stepItemPoints(activeDefinition.id, item.id, -1)"
              />
              <button
                type="button"
                class="mq-step-btn"
                :disabled="disabled || (isItemValid(activeDefinition.id, item.id) && itemPoints(activeDefinition.id, item.id) >= MEDIA_QUALITY_POINTS_MAX)"
                :aria-label="`增加${item.label}档位分`"
                @click="stepItemPoints(activeDefinition.id, item.id, 1)"
              >
                <IconPlus :size="14" aria-hidden="true" />
              </button>
            </div>

            <div
              class="mq-expanded"
              :class="`mq-tone-${activeWeightValid && isItemValid(activeDefinition.id, item.id) ? scoreTone(expandedItemScore(activeGroup.weight, itemPoints(activeDefinition.id, item.id))) : 'neutral'}`"
              :aria-label="`展开分 ${activeWeightValid && isItemValid(activeDefinition.id, item.id) ? formatSignedScore(expandedItemScore(activeGroup.weight, itemPoints(activeDefinition.id, item.id))) : '无效'}`"
            >
              <template v-if="activeWeightValid && isItemValid(activeDefinition.id, item.id)">
                {{ formatSignedScore(expandedItemScore(activeGroup.weight, itemPoints(activeDefinition.id, item.id))) }}
              </template>
              <template v-else>—</template>
            </div>
          </li>
        </ul>
      </div>
      <p v-else class="mq-empty-catalog">服务端未返回可编辑的评分属性组。</p>
    </section>
  </div>
</template>

<style scoped>
.mq-editor { display: grid; gap: 16px; min-width: 0; }
.mq-panel {
  min-width: 0;
  overflow: hidden;
  border: 1px solid rgb(var(--color-slate-200) / .85);
  border-radius: 12px;
  background: rgb(255 255 255 / .78);
}
.mq-panel-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 10px;
  padding: 12px 14px;
  border-bottom: 1px solid rgb(var(--color-slate-200) / .8);
  background: rgb(var(--color-slate-50) / .55);
}
.mq-panel-header h2 { font-size: 13px; font-weight: 600; color: rgb(var(--color-slate-800)); }
.mq-panel-header p { margin-top: 3px; font-size: 11px; line-height: 1.6; color: rgb(var(--color-slate-500)); }

.mq-group-bar {
  padding: 10px 14px;
  border-bottom: 1px solid rgb(var(--color-slate-200) / .75);
}
.mq-group-body { display: grid; }
.mq-weight-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 12px 14px;
  border-bottom: 1px solid rgb(var(--color-slate-200) / .65);
  background: rgb(37 99 235 / .03);
}
.mq-weight-info { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; min-width: 0; }
.mq-weight-info h3 { font-size: 14px; font-weight: 600; color: rgb(var(--color-slate-800)); }
.mq-weight-hint { font-size: 12px; color: #2563eb; font-weight: 500; font-variant-numeric: tabular-nums; }
.mq-muted-pill {
  padding: 2px 7px;
  border-radius: 999px;
  background: rgb(var(--color-slate-200) / .7);
  color: rgb(var(--color-slate-600));
  font-size: 11px;
}

.mq-inline-error {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 8px 14px;
  font-size: 12px;
  color: #b91c1c;
  background: rgb(220 38 38 / .05);
  border-bottom: 1px solid rgb(220 38 38 / .18);
}

.mq-metric-note {
  display: flex;
  align-items: flex-start;
  gap: 7px;
  padding: 9px 14px;
  font-size: 11px;
  line-height: 1.65;
  color: rgb(var(--color-slate-600));
  background: rgb(var(--color-slate-50) / .65);
  border-bottom: 1px solid rgb(var(--color-slate-200) / .65);
}
.mq-metric-note svg { flex-shrink: 0; margin-top: 2px; color: #2563eb; }

.mq-items-head {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto 68px;
  align-items: center;
  gap: 10px;
  padding: 8px 14px;
  font-size: 11px;
  font-weight: 500;
  color: rgb(var(--color-slate-500));
  border-bottom: 1px solid rgb(var(--color-slate-200) / .65);
}
.mq-align-right { text-align: right; }

.mq-items-list { display: grid; }
.mq-item-row {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto 68px;
  align-items: center;
  gap: 10px;
  padding: 9px 14px;
  border-bottom: 1px solid rgb(var(--color-slate-200) / .55);
}
.mq-item-row:last-child { border-bottom: 0; }
.mq-item-label { display: grid; gap: 2px; min-width: 0; }
.mq-item-label label {
  font-size: 13px;
  color: rgb(var(--color-slate-700));
  overflow-wrap: anywhere;
  cursor: pointer;
}
.mq-item-error { font-size: 11px; color: #b91c1c; }

.mq-stepper {
  display: inline-flex;
  align-items: center;
  border: 1px solid rgb(var(--color-slate-200));
  border-radius: 8px;
  background: rgb(var(--surface-card));
  overflow: hidden;
}
.mq-stepper.is-invalid { border-color: #dc2626; box-shadow: 0 0 0 1px rgb(220 38 38 / .25); }
.mq-step-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  height: 32px;
  color: rgb(var(--color-slate-600));
  background: transparent;
  cursor: pointer;
}
.mq-step-btn:disabled { opacity: .35; cursor: default; }
.mq-step-btn:focus-visible, .mq-num-input:focus-visible { outline: 2px solid rgb(var(--focus)); outline-offset: -2px; }
.mq-num-input {
  width: 54px;
  height: 32px;
  border: 0;
  border-inline: 1px solid rgb(var(--color-slate-200) / .75);
  background: transparent;
  color: rgb(var(--color-slate-800));
  font-size: 13px;
  font-weight: 500;
  font-variant-numeric: tabular-nums;
  text-align: center;
}
.mq-weight-input { width: 46px; font-weight: 600; }

.mq-expanded {
  text-align: right;
  font-size: 13px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}
.mq-tone-positive { color: #1d4ed8; }
.mq-tone-negative { color: #b91c1c; }
.mq-tone-neutral { color: rgb(var(--color-slate-400)); font-weight: 500; }

.mq-empty-catalog { padding: 20px 14px; font-size: 12px; color: rgb(var(--color-slate-500)); }

.dark .mq-panel { border-color: rgb(var(--color-slate-700) / .7); background: rgb(var(--color-slate-900) / .62); }
.dark .mq-panel-header { border-color: rgb(var(--color-slate-700) / .7); background: rgb(var(--color-slate-950) / .3); }
.dark .mq-panel-header h2, .dark .mq-weight-info h3 { color: rgb(var(--color-slate-100)); }
.dark .mq-panel-header p, .dark .mq-items-head { color: rgb(var(--color-slate-400)); }
.dark .mq-group-bar, .dark .mq-weight-row, .dark .mq-metric-note, .dark .mq-items-head, .dark .mq-item-row { border-color: rgb(var(--color-slate-700) / .6); }
.dark .mq-weight-row { background: rgb(59 130 246 / .08); }
.dark .mq-metric-note { background: rgb(var(--color-slate-950) / .35); color: rgb(var(--color-slate-300)); }
.dark .mq-metric-note svg, .dark .mq-weight-hint, .dark .mq-tone-positive { color: #93c5fd; }
.dark .mq-muted-pill { background: rgb(var(--color-slate-800)); color: rgb(var(--color-slate-300)); }
.dark .mq-item-label label, .dark .mq-num-input { color: rgb(var(--color-slate-200)); }
.dark .mq-stepper { border-color: rgb(var(--color-slate-700)); background: rgb(var(--color-slate-950) / .45); }
.dark .mq-num-input { border-color: rgb(var(--color-slate-700) / .75); }
.dark .mq-step-btn { color: rgb(var(--color-slate-300)); }
.dark .mq-tone-negative, .dark .mq-inline-error, .dark .mq-item-error { color: #fca5a5; }
.dark .mq-inline-error { background: rgb(220 38 38 / .12); border-color: rgb(220 38 38 / .3); }

@media (hover: hover) {
  .mq-step-btn:not(:disabled):hover { background: rgb(var(--surface-hover)); }
}

@media (max-width: 639px) {
  .mq-panel-header, .mq-group-bar, .mq-weight-row, .mq-metric-note, .mq-items-head, .mq-item-row { padding-inline: 11px; }
  .mq-items-head, .mq-item-row { grid-template-columns: minmax(0, 1fr) auto 54px; gap: 8px; }
  .mq-step-btn { width: 38px; height: 42px; }
  .mq-num-input { width: 52px; height: 42px; font-size: 16px; }
  .mq-weight-input { width: 48px; }
}
</style>
