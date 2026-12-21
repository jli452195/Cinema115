<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  IconAdjustmentsHorizontal, IconAlertTriangle, IconChevronRight, IconCpu, IconDeviceDesktop,
  IconDisc, IconGauge, IconInfoCircle, IconServer, IconStack2, IconSubtitles, IconWaveSine,
} from '@tabler/icons-vue'
import SegmentedControl from '../SegmentedControl.vue'
import {
  MEDIA_QUALITY_POINTS_MAX, MEDIA_QUALITY_POINTS_MIN, MEDIA_QUALITY_WEIGHT_MAX, MEDIA_QUALITY_WEIGHT_MIN,
  applyScoringPreset, buildScoringPresets, expandedItemScore, formatSignedScore, identifyScoringPreset,
  isIntegerInRange, type ScoringPreset,
} from '../../utils/mediaQuality'
import type { MediaQualityGroupDefinition, MediaQualityPolicy, MediaQualityValidationIssue } from '../../types/mediaQuality'

const props = defineProps<{
  modelValue: MediaQualityPolicy
  defaults: MediaQualityPolicy
  catalog: readonly MediaQualityGroupDefinition[]
  generation: number
  disabled?: boolean
  issues: readonly MediaQualityValidationIssue[]
}>()
const emit = defineEmits<{ 'update:modelValue': [value: MediaQualityPolicy] }>()
const icons: Record<string, typeof IconDeviceDesktop> = {
  resolution: IconDeviceDesktop, source: IconDisc, videoCodec: IconCpu, bitDepth: IconStack2,
  audio: IconWaveSine, subtitles: IconSubtitles, fileSize: IconServer, videoBitrate: IconGauge,
}
const presets = computed(() => buildScoringPresets(props.defaults, props.catalog))
const currentPreset = computed(() => identifyScoringPreset(props.modelValue, presets.value))
const presetOptions = computed(() => [
  { value: 'quality', label: '画质优先' },
  { value: 'balanced', label: '均衡实用' },
  { value: 'chinese', label: '国语中字优先' },
  { value: 'custom', label: '自定义', disabled: currentPreset.value !== 'custom', title: '手动调整权重或档位分后自动识别' },
] as const)
const active = ref('')
const rawPoints = ref<Record<string, string>>({})
watch(() => props.generation, () => { rawPoints.value = {} })
const errors = computed(() => new Set(props.issues.map(issue => issue.groupId)))
// 草稿按目录顺序规范化，显示名称始终取自服务端目录。
const rows = computed(() => props.modelValue.groups.map((group, index) => ({
  ...group, label: props.catalog[index].label,
  items: group.items.map((item, i) => ({
    ...item, label: props.catalog[index].items[i].label,
    valid: isIntegerInRange(item.points, MEDIA_QUALITY_POINTS_MIN, MEDIA_QUALITY_POINTS_MAX),
  })),
})))

function changePreset(preset: ScoringPreset | 'custom') {
  if (preset === 'custom') return
  rawPoints.value = {}
  emit('update:modelValue', applyScoringPreset(props.modelValue, presets.value, preset))
}

function toggleGroup(id: string) {
  active.value = active.value === id ? '' : id
}

function setWeight(id: string, event: Event) {
  const weight = (event.target as HTMLInputElement).valueAsNumber
  const groups = props.modelValue.groups.map(group => group.id === id ? { ...group, weight } : group)
  emit('update:modelValue', { ...props.modelValue, groups })
}

function setPoints(groupId: string, itemId: string, event: Event) {
  const raw = (event.target as HTMLInputElement).value
  // 保留负号等输入中间态，非法值交给草稿校验阻止保存。
  rawPoints.value[groupId + ':' + itemId] = raw
  const points = /^-?\d+$/.test(raw.trim()) ? Number(raw) : Number.NaN
  const groups = props.modelValue.groups.map(group => group.id !== groupId ? group : {
    ...group, items: group.items.map(item => item.id === itemId ? { ...item, points } : item),
  })
  emit('update:modelValue', { ...props.modelValue, groups })
}
</script>

<template>
  <div class="mq-panel">
    <header class="mq-head">
      <span>场景预设</span>
      <SegmentedControl appearance="subtle" density="compact" label="场景预设" :options="presetOptions"
        :model-value="currentPreset" :disabled="disabled" @update:model-value="changePreset" />
    </header>
    <div v-for="group in rows" :key="group.id" class="dimension" :class="{ expanded: active === group.id, muted: !group.weight }">
      <div class="weight-row">
        <button type="button" class="dimension-name" :aria-expanded="active === group.id" :disabled="disabled" @click="toggleGroup(group.id)">
          <span class="icon-tile"><component :is="icons[group.id] ?? IconAdjustmentsHorizontal" :size="16" stroke="1.7" aria-hidden="true" /></span>
          {{ group.label }}
        </button>
        <input class="weight-slider" type="range" :min="MEDIA_QUALITY_WEIGHT_MIN" :max="MEDIA_QUALITY_WEIGHT_MAX" step="1"
          :aria-label="group.label + '权重'" :aria-valuetext="group.weight ? String(group.weight) : '不计分'"
          :style="{ '--progress': group.weight * 10 + '%' }" :value="group.weight" :disabled="disabled" @input="setWeight(group.id, $event)" />
        <span class="weight-number">{{ group.weight || '不计分' }}</span>
        <button type="button" class="fine-tune" :class="{ invalid: errors.has(group.id) }"
          :aria-expanded="active === group.id" :aria-label="(active === group.id ? '收起' : '细调') + group.label"
          :disabled="disabled" @click="toggleGroup(group.id)">
          <IconAlertTriangle v-if="errors.has(group.id)" :size="14" aria-label="档位分无效" />
          {{ active === group.id ? '收起' : '细调' }}<IconChevronRight :size="13" class="arrow" aria-hidden="true" />
        </button>
      </div>
      <Transition name="mq-slide">
        <div v-if="active === group.id" class="mq-expand">
          <div>
            <div class="tiers">
              <div class="tier-grid">
                <div v-for="n in 2" :key="n" class="tier heading" aria-hidden="true">
                  <span>档位</span><span>基础分</span><span>展开分</span>
                </div>
                <label v-for="item in group.items" :key="item.id" class="tier">
                  <span>{{ item.label }}</span>
                  <input type="text" inputmode="text" autocomplete="off" spellcheck="false"
                    :value="rawPoints[group.id + ':' + item.id] ?? item.points" :disabled="disabled"
                    :aria-label="group.label + ' ' + item.label + ' 基础分'" :aria-invalid="!item.valid"
                    @input="setPoints(group.id, item.id, $event)" />
                  <span>{{ item.valid ? formatSignedScore(expandedItemScore(group.weight, item.points)) : '无效' }}</span>
                </label>
              </div>
              <p v-if="errors.has(group.id)" class="invalid">基础分需为 {{ MEDIA_QUALITY_POINTS_MIN }} 到 {{ MEDIA_QUALITY_POINTS_MAX }} 的整数。</p>
              <p v-if="group.id === 'fileSize' || group.id === 'videoBitrate'" class="metric-info">
                <IconInfoCircle :size="15" aria-hidden="true" />
                同一槽位只用一种指标。启用码率且所有候选资料充分时优先按视频码率计分，否则按可比的原始文件大小计分。有时长时按时长归一，同作品同档也可直接比较大小。资料缺失或不可比时两项均不计分，入库及 SDR 分槽不依赖探测。分值可跨片源反超，同分优先保留在库旧版。
              </p>
            </div>
          </div>
        </div>
      </Transition>
    </div>
  </div>
</template>

<style scoped>
.dimension { border-top: 1px solid var(--mq-line); }
.dimension:last-child .tiers { border-radius: 0 0 12px 12px; }
.weight-row {
  display: grid;
  grid-template-columns: minmax(120px, 1fr) minmax(110px, 2fr) 48px 76px;
  align-items: center;
  gap: 14px;
  padding: 3px var(--mq-inset);
}
.dimension-name, .fine-tune { display: flex; align-items: center; gap: 12px; min-height: 40px; font-weight: 500; }
.icon-tile { display: grid; place-items: center; width: 28px; height: 28px; flex-shrink: 0; border-radius: 8px; background: rgb(var(--color-slate-100)); color: rgb(var(--color-slate-600)); }
.dark .icon-tile { background: rgb(var(--color-slate-800)); color: rgb(var(--color-slate-300)); }
.expanded:not(.muted) .icon-tile { background: rgb(var(--action-primary) / .09); color: rgb(var(--action-link)); }
.weight-number { min-width: 48px; text-align: right; white-space: nowrap; font-size: 15px; font-weight: 600; font-variant-numeric: tabular-nums; }
.fine-tune { justify-content: flex-end; gap: 3px; font-size: 13px; font-weight: 400; color: var(--mq-muted); }
.expanded .fine-tune, .fine-tune:hover, .dimension-name:hover { color: rgb(var(--action-link)); }
.expanded .arrow { transform: rotate(90deg); }
.muted .weight-row { color: var(--mq-muted); }
.muted .icon-tile { opacity: .65; }
.muted .weight-number { font-size: 13px; font-weight: 400; }
.dimension .invalid, .tier:has([aria-invalid=true]) span:last-child { color: rgb(var(--status-danger)); }
.weight-slider {
  appearance: none;
  width: 100%;
  min-width: 0;
  height: 40px;
  cursor: pointer;
  touch-action: pan-y;
  --track: linear-gradient(to right, rgb(var(--action-primary)) var(--progress), rgb(var(--line-default)) var(--progress));
  --ticks: repeating-linear-gradient(to right, transparent 0 calc(10% - 1px), rgb(var(--surface-card) / .36) calc(10% - 1px) 10%);
  --slider-fill: var(--ticks) center / calc(100% - 16px) 4px no-repeat, var(--track);
  background: transparent;
}
.weight-slider::-webkit-slider-runnable-track { height: 4px; background: var(--slider-fill); border-radius: 4px; }
.weight-slider::-moz-range-track { height: 4px; background: var(--slider-fill); border-radius: 4px; }
.weight-slider:focus-visible { outline: 2px solid rgb(var(--focus)); }
.weight-slider:disabled { opacity: .55; cursor: default; }
.weight-slider::-webkit-slider-thumb {
  appearance: none; width: 16px; height: 16px; margin-top: -6px; border-radius: 50%; background: white;
  border: 1px solid rgb(148 163 184 / .45); box-shadow: 0 1px 3px rgb(15 23 42 / .23);
}
.weight-slider::-moz-range-thumb {
  box-sizing: border-box; width: 16px; height: 16px; border-radius: 50%; background: white;
  border: 1px solid rgb(148 163 184 / .45); box-shadow: 0 1px 3px rgb(15 23 42 / .23);
}
.tiers { background: var(--mq-soft); border-left: 2px solid rgb(var(--action-primary)); padding: 14px var(--mq-inset) 16px calc(var(--mq-inset) + 38px); color: var(--mq-muted); font-size: 13px; }
.tier-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px 32px; }
.tier { display: grid; grid-template-columns: minmax(0,1fr) 56px 46px; align-items: center; gap: 8px; overflow-wrap: anywhere; }
.heading { font-size: 12px; }
.heading span:nth-child(2) { text-align: center; }
.tier span:last-child { text-align: right; font-variant-numeric: tabular-nums; }
.tier input { width: 56px; height: 32px; text-align: center; border: 1px solid rgb(var(--color-slate-300)); background: rgb(var(--surface-card)); color: rgb(var(--content-primary)); border-radius: 6px; }
.dark .tier input { border-color: rgb(var(--color-slate-600)); }
.tier input:focus { outline: 1px solid rgb(var(--focus)); }
.tier input[aria-invalid=true], .dark .tier input[aria-invalid=true] { border-color: rgb(var(--status-danger)); outline-color: rgb(var(--status-danger)); }
.tiers p { margin-top: 12px; font-size: 12px; line-height: 1.75; }
.metric-info { display: flex; gap: 6px; }
.metric-info svg { flex-shrink: 0; margin-top: 3px; }
@container editor (max-width: 599px) {
  .tier-grid { grid-template-columns: minmax(0, 1fr); }
  .heading:nth-child(2) { display: none; }
  .tiers { padding-inline: var(--mq-inset); }
  .weight-row { grid-template-columns: minmax(0, 1fr) 48px 66px; gap: 0 8px; padding-block: 8px 2px; }
  .weight-slider { grid-row: 2; grid-column: 1 / -1; height: 44px; }
  .tier input { font-size: 16px; height: 38px; }
}
@media (max-width: 639px) {
  .mq-head .segmented-control { justify-content: space-between; width: 100%; }
}
@media (prefers-reduced-motion: no-preference) {
  .arrow { transition: transform .18s ease; }
}
</style>
