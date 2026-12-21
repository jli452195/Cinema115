<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import {
  IconAlertTriangle,
  IconChevronDown,
  IconGripVertical,
  IconPlus,
  IconTrash,
} from '@tabler/icons-vue'
import SegmentedControl from '../SegmentedControl.vue'
import SelectMenu from '../SelectMenu.vue'
import SettingSwitch from '../SettingSwitch.vue'
import SortableList from '../SortableList.vue'
import {
  MEDIA_QUALITY_PRESERVE_OPTIONS,
  MEDIA_QUALITY_SLOT_CAPACITY_MAX,
  MEDIA_QUALITY_SLOT_CAPACITY_MIN,
  MEDIA_QUALITY_SLOT_META,
  MEDIA_QUALITY_SLOT_ORDER,
  RETENTION_MATCH_KEYS,
  RETENTION_MATCH_LABELS,
  cloneRetentionPolicy,
  countRetentionMatchConditions,
  createRetentionRule,
  formatRetentionRuleSummary,
  getRetentionMatchOptions,
} from '../../utils/mediaQuality'
import type {
  MediaQualityDynamicRange,
  MediaQualityGroupDefinition,
  MediaQualityPreserveTrait,
  MediaQualityRetentionMatch,
  MediaQualityRetentionMode,
  MediaQualityRetentionPolicy,
  MediaQualityRetentionRule,
  MediaQualityValidationIssue,
} from '../../types/mediaQuality'

const props = defineProps<{
  modelValue: MediaQualityRetentionPolicy
  catalog: readonly MediaQualityGroupDefinition[]
  disabled?: boolean
  showRanges: boolean
  issues: readonly MediaQualityValidationIssue[]
}>()

const emit = defineEmits<{
  'update:modelValue': [value: MediaQualityRetentionPolicy]
}>()

const expandedRuleId = ref<string>('')

const modeOptions = [
  { value: 'priority' as const, label: '按顺位只留一份' },
  { value: 'slots' as const, label: '按槽保留多份' },
]

const capacityOptions = Array.from(
  { length: MEDIA_QUALITY_SLOT_CAPACITY_MAX - MEDIA_QUALITY_SLOT_CAPACITY_MIN + 1 },
  (_, index) => {
    const value = MEDIA_QUALITY_SLOT_CAPACITY_MIN + index
    return { value, label: `保留 ${value} 份` }
  },
)

const minResolutionOptions = computed(() => {
  const resItems = getRetentionMatchOptions('resolutions', props.catalog)
  return [{ value: '', label: '不限分辨率' }, ...resItems.map(item => ({ value: item.id, label: item.label }))]
})

const activeMode = computed(() => props.modelValue.mode)
const activeRuleKey = computed(() => activeMode.value === 'priority' ? 'priorities' : 'slots')
const activeRules = computed({
  get: () => props.modelValue[activeRuleKey.value],
  set: rules => {
    if (props.disabled) return
    emit('update:modelValue', { ...props.modelValue, [activeRuleKey.value]: rules })
  },
})

const ruleErrorMap = computed(() => {
  const map = new Map<string, string>()
  for (const issue of props.issues) {
    if (issue.scope === 'retention' && issue.mode === activeMode.value && issue.ruleId && !map.has(issue.ruleId)) {
      map.set(issue.ruleId, issue.message)
    }
  }
  return map
})

function updateRetention(updater: (next: MediaQualityRetentionPolicy) => void) {
  const next = cloneRetentionPolicy(props.modelValue)
  updater(next)
  emit('update:modelValue', next)
}

function setMode(mode: MediaQualityRetentionMode) {
  if (mode === props.modelValue.mode) return
  expandedRuleId.value = ''
  updateRetention(next => {
    next.mode = mode
  })
}

function addRule() {
  const rule = createRetentionRule(activeMode.value, activeRules.value.map(item => item.id))
  activeRules.value = [...activeRules.value, rule]
  expandedRuleId.value = rule.id
}

function removeRule(ruleId: string) {
  activeRules.value = activeRules.value.filter(rule => rule.id !== ruleId)
  if (expandedRuleId.value === ruleId) expandedRuleId.value = ''
}

async function moveRule(index: number, delta: number, event: KeyboardEvent) {
  const target = index + delta
  if (props.disabled || target < 0 || target >= activeRules.value.length) return
  const handle = event.currentTarget as HTMLButtonElement
  const ordered = [...activeRules.value]
  const [moved] = ordered.splice(index, 1)
  ordered.splice(target, 0, moved)
  activeRules.value = ordered
  await nextTick()
  handle.focus()
}

function renameRule(ruleId: string, value: string) {
  updateRetention(next => {
    const rule = next[activeRuleKey.value].find(item => item.id === ruleId)
    if (rule) rule.label = value
  })
}

function toggleRuleEnabled(ruleId: string, enabled: boolean) {
  updateRetention(next => {
    const rule = next[activeRuleKey.value].find(item => item.id === ruleId)
    if (rule) rule.enabled = enabled
  })
}

function updateRuleCapacity(ruleId: string, capacity: number) {
  updateRetention(next => {
    const rule = next[activeRuleKey.value].find(item => item.id === ruleId)
    if (rule) rule.capacity = next.mode === 'priority' ? 1 : capacity
  })
}

function toggleMatchOption(ruleId: string, key: keyof MediaQualityRetentionMatch, optionId: string) {
  updateRetention(next => {
    const rule = next[activeRuleKey.value].find(item => item.id === ruleId)
    if (!rule) return
    const list = [...(rule.match[key] ?? [])]
    const index = list.indexOf(optionId)
    if (index >= 0) list.splice(index, 1)
    else list.push(optionId)
    if (list.length) rule.match[key] = list
    else delete rule.match[key]
  })
}

function isMatchSelected(rule: MediaQualityRetentionRule, key: keyof MediaQualityRetentionMatch, optionId: string): boolean {
  return Boolean(rule.match?.[key]?.includes(optionId))
}

function toggleExpand(ruleId: string) {
  expandedRuleId.value = expandedRuleId.value === ruleId ? '' : ruleId
}

function toggleAllowedRange(range: MediaQualityDynamicRange) {
  updateRetention(next => {
    const list = [...(next.allowedRanges ?? [])]
    const index = list.indexOf(range)
    if (index >= 0) list.splice(index, 1)
    else list.push(range)
    if (list.length) next.allowedRanges = list
    else delete next.allowedRanges
  })
}

function updateMinResolution(value: string) {
  updateRetention(next => {
    if (value) next.minResolution = value
    else delete next.minResolution
  })
}

function togglePreserveTrait(trait: MediaQualityPreserveTrait) {
  updateRetention(next => {
    const list = [...(next.preserve ?? [])]
    const index = list.indexOf(trait)
    if (index >= 0) list.splice(index, 1)
    else list.push(trait)
    if (list.length) next.preserve = list
    else delete next.preserve
  })
}

function updateFallbackEnabled(enabled: boolean) {
  updateRetention(next => {
    next.fallbackEnabled = enabled
  })
}

const availableDimensions = computed(() => RETENTION_MATCH_KEYS.flatMap(key => {
  const options = getRetentionMatchOptions(key, props.catalog)
  return options.length ? [{ key, label: RETENTION_MATCH_LABELS[key], options }] : []
}))
</script>

<template>
  <div class="mq-panel">
    <header class="mq-head">
      <SegmentedControl :model-value="activeMode" label="保留策略模式" density="compact" appearance="subtle"
        :options="modeOptions" :disabled="disabled" @update:model-value="setMode" />
      <button type="button" class="add-rule" :disabled="disabled" @click="addRule">
        <IconPlus :size="16" aria-hidden="true" />新增规则
      </button>
    </header>
    <p v-if="!activeRules.length" class="empty">当前模式还没有规则，点击“新增规则”添加条件。</p>
    <SortableList v-else :key="activeMode" v-model="activeRules" :item-key="rule => rule.id"
      direction="vertical" class="rule-list" role="list" :aria-label="activeMode === 'priority' ? '顺位规则列表' : '槽位规则列表'"
      :disabled="disabled" :sort="activeRules.length > 1">
      <template #item="{ item: rule, index }">
        <div class="rule" role="listitem" :class="{ muted: !rule.enabled }">
          <div class="rule-row">
            <button type="button" class="icon-btn" data-drag-handle :disabled="disabled || activeRules.length < 2"
              :aria-label="`调整 ${rule.label || rule.id} 顺序（第 ${index + 1} 条）`"
              aria-keyshortcuts="ArrowUp ArrowDown" title="拖动调整顺序，或使用上、下方向键"
              @keydown.up.prevent="moveRule(index, -1, $event)" @keydown.down.prevent="moveRule(index, 1, $event)">
              <IconGripVertical :size="16" aria-hidden="true" />
            </button>
            <span class="index">{{ String(index + 1).padStart(2, '0') }}</span>
            <button type="button" class="name" :aria-expanded="expandedRuleId === rule.id" :disabled="disabled"
              @click="toggleExpand(rule.id)">{{ rule.label || '未命名规则' }}</button>
            <button type="button" class="summary" :aria-expanded="expandedRuleId === rule.id" :disabled="disabled"
              @click="toggleExpand(rule.id)"><span>{{ formatRetentionRuleSummary(rule, catalog) }}</span></button>
            <SelectMenu v-if="activeMode === 'slots'" class="capacity" density="compact" :model-value="rule.capacity"
              :options="capacityOptions" :label="`${rule.label || rule.id} 保留名额`" :disabled="disabled"
              @update:model-value="value => updateRuleCapacity(rule.id, Number(value))" />
            <span v-else class="capacity fixed-count">留 1 份</span>
            <SettingSwitch class="rule-switch" hide-label trailing :model-value="rule.enabled" :label="`启用 ${rule.label || rule.id}`"
              :disabled="disabled" @update:model-value="toggleRuleEnabled(rule.id, $event)" />
            <button type="button" class="icon-btn toggle" :aria-expanded="expandedRuleId === rule.id"
              :aria-label="`编辑 ${rule.label || rule.id} 规格条件`" :disabled="disabled" @click="toggleExpand(rule.id)">
              <IconChevronDown :size="16" aria-hidden="true" />
            </button>
            <button type="button" class="icon-btn remove" :disabled="disabled" :aria-label="`删除 ${rule.label || rule.id}`" @click="removeRule(rule.id)">
              <IconTrash :size="16" aria-hidden="true" />
            </button>
          </div>
          <p v-if="ruleErrorMap.has(rule.id)" class="rule-error" role="alert">
            <IconAlertTriangle :size="15" aria-hidden="true" />{{ ruleErrorMap.get(rule.id) }}
          </p>
          <Transition name="mq-slide">
            <div v-if="expandedRuleId === rule.id" class="mq-expand">
              <div>
                <div class="edit-rule">
                  <label class="condition">
                    规则名称
                    <input type="text" :value="rule.label" :disabled="disabled" :aria-label="`第 ${index + 1} 条规则名称`"
                      :aria-invalid="!rule.label.trim()" placeholder="输入规则名称"
                      @input="renameRule(rule.id, ($event.target as HTMLInputElement).value)" />
                  </label>
                  <p>同一维度满足任一项即可，不同维度需同时满足。{{ rule.enabled && !countRetentionMatchConditions(rule.match) ? '启用规则至少需选 1 项条件。' : '' }}</p>
                  <div v-for="dim in availableDimensions" :key="dim.key" class="condition">
                    <span>{{ dim.label }}</span>
                    <div class="chips" role="group" :aria-label="`${rule.label || rule.id} ${dim.label}条件`">
                      <button v-for="opt in dim.options" :key="opt.id" type="button" :disabled="disabled"
                        :aria-pressed="isMatchSelected(rule, dim.key, opt.id)" @click="toggleMatchOption(rule.id, dim.key, opt.id)">
                        {{ opt.label }}
                      </button>
                    </div>
                  </div>
                </div>
              </div>
            </div>
          </Transition>
        </div>
      </template>
    </SortableList>

    <h3>门槛与防降级保护</h3>
    <div class="guard">
      <div>最低分辨率<p>低于该分辨率的候选不参与保留</p></div>
      <SelectMenu class="resolution" density="compact" :model-value="modelValue.minResolution ?? ''"
        :options="minResolutionOptions" label="最低分辨率门槛" :disabled="disabled"
        @update:model-value="value => updateMinResolution(String(value))" />
    </div>
    <div v-if="showRanges" class="guard">
      <div>{{ modelValue.allowedRanges?.length ? '已限定动态范围' : '不限动态范围' }}<p>取消所有选项即可解除限定</p></div>
      <div class="chips" role="group" aria-label="允许动态范围">
        <button v-for="range in MEDIA_QUALITY_SLOT_ORDER" :key="range" type="button"
          :aria-pressed="!!modelValue.allowedRanges?.includes(range)" :disabled="disabled" @click="toggleAllowedRange(range)">
          {{ MEDIA_QUALITY_SLOT_META[range].label }}
        </button>
      </div>
    </div>
    <div class="guard">
      <div>必保已有特征<p>在库版本已具备的特征，不会被缺少该项的新版洗掉</p></div>
      <div class="chips" role="group" aria-label="保护已有版本特征">
        <button v-for="trait in MEDIA_QUALITY_PRESERVE_OPTIONS" :key="trait.value" type="button"
          :aria-pressed="!!modelValue.preserve?.includes(trait.value)" :disabled="disabled" @click="togglePreserveTrait(trait.value)">
          {{ trait.label }}
        </button>
      </div>
    </div>
    <div class="guard">
      <div>兜底保留<p>{{ activeMode === 'slots' ? '所有规则未命中且 Emby 暂无在库版本时，临时保留最高分 1 份' : '所有顺位规则未命中时，保留符合门槛的最高分 1 份' }}</p></div>
      <SettingSwitch hide-label trailing label="兜底保留" :model-value="modelValue.fallbackEnabled"
        :disabled="disabled" @update:model-value="updateFallbackEnabled" />
    </div>
  </div>
</template>

<style scoped>
.add-rule, .icon-btn, .rule-error { display: inline-flex; align-items: center; gap: 4px; }
.add-rule { color: rgb(var(--action-link)); min-height: 36px; font-size: 13px; white-space: nowrap; }
.empty { padding: 18px; font-size: 13px; color: var(--mq-muted); text-align: center; }
.mq-panel .rule-list { display: grid; grid-template-columns: minmax(0, 1fr); gap: 0; }
.rule-list :deep(.drag-list-item) { min-width: 0; border-radius: 0; }
.rule { min-width: 0; width: 100%; border-top: 1px solid var(--mq-line); }
.rule-row {
  display: grid;
  grid-template-columns: 24px 24px fit-content(28%) minmax(0, 1fr) 108px 40px 30px 30px;
  align-items: center;
  gap: 6px;
  padding: 7px calc(var(--mq-inset) - 6px);
}
.index, .icon-btn { color: var(--mq-muted); }
.index { font-size: 12px; font-variant-numeric: tabular-nums; }
.icon-btn { min-height: 36px; justify-content: center; }
.name, .summary { min-width: 0; text-align: left; min-height: 36px; overflow-wrap: anywhere; }
.name { font-weight: 600; }
.muted .name, .fixed-count { color: var(--mq-muted); }
.summary { padding-inline: 8px; font-size: 12px; color: rgb(var(--color-slate-600)); }
.summary span { display: inline-block; padding: 2px 8px; border-radius: 4px; background: rgb(var(--color-slate-100)); }
.dark .summary span { background: rgb(var(--color-slate-800)); color: rgb(var(--color-slate-300)); }
.capacity { width: 106px; }
.fixed-count { text-align: center; font-size: 13px; }
.toggle[aria-expanded=true] svg { transform: rotate(180deg); }
.icon-btn:hover, .toggle[aria-expanded=true], .name:hover { color: rgb(var(--action-link)); }
.remove:hover, .rule-error { color: rgb(var(--status-danger)); }
.rule-error { padding: 0 var(--mq-inset) 10px; font-size: 12px; overflow-wrap: anywhere; }
.edit-rule {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 12px;
  border-left: 2px solid rgb(var(--action-primary));
  background: var(--mq-soft);
  padding: 16px var(--mq-inset);
  font-size: 13px;
}
.condition { display: grid; grid-template-columns: 76px minmax(0,1fr); align-items: baseline; gap: 8px; }
.condition input { width: 100%; min-width: 0; padding: 7px 10px; border-radius: 7px; background: rgb(var(--surface-card)); border: 1px solid rgb(var(--line-control)); }
.condition input:focus { outline: 1px solid rgb(var(--focus)); }
.condition input[aria-invalid=true] { border-color: rgb(var(--status-danger)); }
.chips { display: flex; flex-wrap: wrap; gap: 6px; }
.chips button {
  border-radius: 6px;
  padding: 5px 9px;
  min-height: 32px;
  border: 1px solid rgb(var(--line-default));
  background: rgb(var(--surface-card));
  color: var(--mq-muted);
  font-size: 12px;
  font-weight: 400;
}
.chips button[aria-pressed=true] {
  color: rgb(var(--action-link));
  background: rgb(var(--action-primary) / .09);
  border-color: rgb(var(--action-primary) / .35);
}
.chips button:hover:not(:disabled) { border-color: rgb(var(--action-link)); }
button:disabled { opacity: .55; cursor: default; }
h3 { padding: 11px var(--mq-inset); font-size: 12px; font-weight: 500; background: var(--mq-soft); border-top: 1px solid var(--mq-line); color: var(--mq-muted); }
.guard { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 14px var(--mq-inset); border-top: 1px solid var(--mq-line); font-weight: 500; font-size: 13px; }
.guard p, .edit-rule p { color: var(--mq-muted); font-size: 12px; line-height: 1.7; font-weight: 400; }
.guard p { margin-top: 3px; text-wrap: pretty; }
.guard .chips { flex-shrink: 0; }
.resolution { width: 142px; flex-shrink: 0; }
@container editor (max-width: 619px) {
  .guard, .condition { display: flex; flex-direction: column; align-items: start; gap: 7px; }
  .guard .chips { max-width: 100%; }
  .condition input { font-size: 16px; }
  .rule-row {
    grid-template-columns: 26px 19px minmax(0,1fr) 44px 38px 38px;
    gap: 0 4px;
    padding: 5px 9px;
  }
  .rule-switch { grid-area: 1 / 4; }
  .toggle { grid-area: 1 / 5; }
  .remove { grid-area: 1 / 6; }
  .summary { grid-row: 2; grid-column: 2 / 4; padding: 0; }
  .capacity { width: 128px; grid-row: 2; grid-column: 4 / -1; justify-self: end; }
  .fixed-count { text-align: right; padding-right: 10px; }
  .icon-btn, .name, .add-rule { min-height: 42px; }
  .chips button { min-height: 38px; }
  .resolution { width: 100%; }
}
@media (prefers-reduced-motion: no-preference) {
  .toggle svg { transition: transform .2s ease; }
}
</style>
