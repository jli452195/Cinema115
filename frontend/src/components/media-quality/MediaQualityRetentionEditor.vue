<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import {
  IconAdjustments,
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
  <section class="mq-panel" aria-label="保留策略配置">
    <header class="mq-panel-header mq-ret-header">
      <div>
        <h2>保留策略</h2>
        <p v-if="activeMode === 'priority'">
          按规则顺序从上到下查找，命中第一条有可用版本的规则即停止并只留最高分 1 份；同分时在库旧版优先。
        </p>
        <p v-else>
          按规则顺序从上到下择优保留各自名额，已选文件不会再次占后槽名额；同槽同分时在库旧版优先。
        </p>
      </div>
      <SegmentedControl
        :model-value="activeMode"
        label="保留策略模式"
        density="compact"
        :options="modeOptions"
        :disabled="disabled"
        @update:model-value="setMode"
      />
    </header>

    <div class="mq-ret-body">
      <div class="mq-ret-rules-head">
        <span>
          {{ activeMode === 'priority' ? '顺位规则列表（自上而下优先）' : '多槽规则列表（各自独立保留）' }}
          · 共 {{ activeRules.length }} 条
        </span>
        <button type="button" class="mq-ret-add-btn" :disabled="disabled" @click="addRule">
          <IconPlus :size="14" aria-hidden="true" />
          新增规则
        </button>
      </div>

      <p v-if="!activeRules.length" class="mq-ret-empty">
        当前模式尚未配置规则，请点击“新增规则”添加{{ activeMode === 'priority' ? '顺位' : '槽位' }}条件。
      </p>

      <SortableList
        v-else
        :key="activeMode"
        v-model="activeRules"
        :item-key="rule => rule.id"
        direction="vertical"
        class="mq-rule-list"
        role="list"
        :aria-label="activeMode === 'priority' ? '顺位规则列表' : '槽位规则列表'"
        :disabled="disabled"
        :sort="activeRules.length > 1"
      >
        <template #item="{ item: rule, index }">
          <div
            class="mq-rule-card"
            role="listitem"
            :class="{
              'is-disabled': !rule.enabled,
              'is-invalid': ruleErrorMap.has(rule.id),
            }"
          >
            <div class="mq-rule-top">
              <button
                type="button"
                class="mq-icon-btn"
                data-drag-handle
                :disabled="disabled || activeRules.length < 2"
                :aria-label="`调整 ${rule.label || rule.id} 顺序（第 ${index + 1} 条）`"
                aria-keyshortcuts="ArrowUp ArrowDown"
                title="拖动调整顺序，或使用上、下方向键"
                @keydown.up.prevent="moveRule(index, -1, $event)"
                @keydown.down.prevent="moveRule(index, 1, $event)"
              >
                <IconGripVertical :size="15" aria-hidden="true" />
              </button>
              <span class="mq-rule-index">#{{ index + 1 }}</span>
              <input
                type="text"
                class="mq-rule-name-input"
                :value="rule.label"
                :disabled="disabled"
                :aria-label="`第 ${index + 1} 条规则名称`"
                placeholder="输入规则名称"
                @input="renameRule(rule.id, ($event.target as HTMLInputElement).value)"
              />

              <SelectMenu
                v-if="activeMode === 'slots'"
                class="mq-rule-cap"
                density="compact"
                :model-value="rule.capacity"
                :options="capacityOptions"
                :label="`${rule.label || rule.id} 保留名额`"
                :disabled="disabled"
                @update:model-value="value => updateRuleCapacity(rule.id, Number(value))"
              />
              <span v-else class="mq-rule-cap-fixed">留 1 份</span>

              <div class="mq-rule-controls">
                <button
                  type="button"
                  class="mq-icon-btn"
                  :class="{ 'is-active': expandedRuleId === rule.id }"
                  :aria-expanded="expandedRuleId === rule.id"
                  :aria-label="`编辑 ${rule.label || rule.id} 规格条件`"
                  :disabled="disabled"
                  @click="toggleExpand(rule.id)"
                >
                  <IconAdjustments :size="14" aria-hidden="true" />
                  <IconChevronDown :size="12" class="mq-rule-chevron" :class="{ 'is-open': expandedRuleId === rule.id }" aria-hidden="true" />
                </button>
                <button
                  type="button"
                  class="mq-icon-btn mq-icon-danger"
                  :disabled="disabled"
                  :aria-label="`删除 ${rule.label || rule.id}`"
                  @click="removeRule(rule.id)"
                >
                  <IconTrash :size="14" aria-hidden="true" />
                </button>
              </div>
            </div>

            <div class="mq-rule-meta">
              <label class="mq-rule-toggle">
                <input
                  type="checkbox"
                  :checked="rule.enabled"
                  :disabled="disabled"
                  @change="toggleRuleEnabled(rule.id, ($event.target as HTMLInputElement).checked)"
                />
                <span>{{ rule.enabled ? '已启用' : '已停用（保留原条件）' }}</span>
              </label>
              <button
                type="button"
                class="mq-rule-summary-btn"
                :disabled="disabled"
                @click="toggleExpand(rule.id)"
              >
                {{ formatRetentionRuleSummary(rule, catalog) }}
              </button>
            </div>

            <p v-if="ruleErrorMap.has(rule.id)" class="mq-rule-error" role="alert">
              <IconAlertTriangle :size="13" aria-hidden="true" />
              <span>{{ ruleErrorMap.get(rule.id) }}</span>
            </p>

            <div v-if="expandedRuleId === rule.id" class="mq-rule-match-editor">
              <p class="mq-match-hint">
                同一维度多选为“满足任一”，跨维度需“同时满足”{{ rule.enabled && !countRetentionMatchConditions(rule.match) ? '；启用规则至少需选 1 项条件。' : '。' }}
              </p>
              <div v-for="dim in availableDimensions" :key="dim.key" class="mq-match-group">
                <span class="mq-match-group-label">{{ dim.label }}</span>
                <div class="mq-chip-group" role="group" :aria-label="`${rule.label || rule.id} ${dim.label}条件`">
                  <button
                    v-for="opt in dim.options"
                    :key="opt.id"
                    type="button"
                    class="mq-chip"
                    :class="{ 'is-selected': isMatchSelected(rule, dim.key, opt.id) }"
                    :aria-pressed="isMatchSelected(rule, dim.key, opt.id)"
                    :disabled="disabled"
                    @click="toggleMatchOption(rule.id, dim.key, opt.id)"
                  >
                    {{ opt.label }}
                  </button>
                </div>
              </div>
            </div>
          </div>
        </template>
      </SortableList>

      <div class="mq-ret-guards">
        <div class="mq-guard-block">
          <SettingSwitch
            :model-value="modelValue.fallbackEnabled"
            label="启用兜底末档"
            :description="activeMode === 'priority'
              ? '上方顺位规则均未命中时，回退保留其他可接受的最高分版本（1 份）。'
              : '仅在没有正式推荐且 Emby 确认无在库版本时，为新候选临时保留 1 份；已有在库未归槽版本时优先保留在库版，查询未读全时不会判为空。'"
            :disabled="disabled"
            @update:model-value="updateFallbackEnabled"
          />
        </div>

        <div class="mq-guard-grid">
          <div class="mq-guard-field">
            <span class="mq-guard-label">允许动态范围</span>
            <div class="mq-chip-group" role="group" aria-label="允许动态范围">
              <button
                v-for="range in MEDIA_QUALITY_SLOT_ORDER"
                :key="range"
                type="button"
                class="mq-chip"
                :class="{ 'is-selected': modelValue.allowedRanges?.includes(range) }"
                :aria-pressed="Boolean(modelValue.allowedRanges?.includes(range))"
                :disabled="disabled"
                @click="toggleAllowedRange(range)"
              >
                {{ MEDIA_QUALITY_SLOT_META[range].label }}
              </button>
            </div>
            <p class="mq-guard-hint">未选表示不限；限定后，范围外版本直接排除。</p>
          </div>

          <div class="mq-guard-field">
            <span class="mq-guard-label">最低分辨率</span>
            <SelectMenu
              density="compact"
              :model-value="modelValue.minResolution ?? ''"
              :options="minResolutionOptions"
              label="最低分辨率门槛"
              :disabled="disabled"
              @update:model-value="value => updateMinResolution(String(value))"
            />
            <p class="mq-guard-hint">低于该分辨率的候选不参与保留。</p>
          </div>
        </div>

        <div class="mq-guard-field">
          <span class="mq-guard-label">必保已有特征</span>
          <div class="mq-chip-group" role="group" aria-label="保护已有版本特征">
            <button
              v-for="trait in MEDIA_QUALITY_PRESERVE_OPTIONS"
              :key="trait.value"
              type="button"
              class="mq-chip"
              :class="{ 'is-selected': modelValue.preserve?.includes(trait.value) }"
              :aria-pressed="Boolean(modelValue.preserve?.includes(trait.value))"
              :disabled="disabled"
              @click="togglePreserveTrait(trait.value)"
            >
              {{ trait.label }}
            </button>
          </div>
          <p class="mq-guard-hint">在库版本已具备所选特征时受保护，不被缺少该特征的新版本替换。</p>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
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
  flex-wrap: wrap;
  gap: 10px;
  padding: 12px 14px;
  border-bottom: 1px solid rgb(var(--color-slate-200) / .8);
  background: rgb(var(--color-slate-50) / .55);
}
.mq-panel-header h2 { font-size: 13px; font-weight: 600; color: rgb(var(--color-slate-800)); }
.mq-panel-header p { margin-top: 3px; font-size: 11px; line-height: 1.6; color: rgb(var(--color-slate-500)); }

.mq-ret-body { display: grid; gap: 12px; padding: 12px 14px; }
.mq-ret-rules-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  font-size: 11px;
  color: rgb(var(--color-slate-500));
}
.mq-ret-add-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 30px;
  padding: 4px 10px;
  border: 1px solid rgb(37 99 235 / .3);
  border-radius: 7px;
  background: rgb(37 99 235 / .06);
  color: #1d4ed8;
  font-size: 11px;
  font-weight: 500;
  cursor: pointer;
}
.mq-ret-add-btn:disabled { opacity: .45; cursor: default; }
.mq-ret-empty {
  padding: 14px;
  border: 1px dashed rgb(var(--color-slate-200));
  border-radius: 9px;
  font-size: 12px;
  color: rgb(var(--color-slate-500));
  text-align: center;
}

.mq-ret-body > .mq-rule-list { display: grid; grid-template-columns: minmax(0, 1fr); gap: 8px; }
.mq-rule-card {
  display: grid;
  width: 100%;
  min-width: 0;
  gap: 7px;
  padding: 10px;
  border: 1px solid rgb(var(--color-slate-200) / .85);
  border-radius: 10px;
  background: rgb(var(--color-slate-50) / .45);
}
.mq-rule-card.is-disabled { opacity: .72; background: rgb(var(--color-slate-100) / .5); }
.mq-rule-card.is-invalid { border-color: rgb(220 38 38 / .45); }

.mq-rule-top {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}
.mq-rule-index {
  font-size: 11px;
  font-weight: 700;
  color: rgb(var(--color-slate-500));
  font-variant-numeric: tabular-nums;
  min-width: 20px;
}
.mq-rule-name-input {
  flex: 1 1 130px;
  min-width: 0;
  min-height: 32px;
  padding: 4px 8px;
  border: 1px solid rgb(var(--color-slate-200));
  border-radius: 7px;
  background: rgb(var(--surface-card));
  color: rgb(var(--color-slate-800));
  font-size: 12px;
  font-weight: 500;
}
.mq-rule-name-input:focus { outline: 1px solid #2563eb; border-color: #2563eb; }
.mq-rule-cap { width: 106px; flex-shrink: 0; }
.mq-rule-cap-fixed {
  padding: 2px 7px;
  border-radius: 6px;
  background: rgb(var(--color-slate-200) / .65);
  color: rgb(var(--color-slate-600));
  font-size: 11px;
  white-space: nowrap;
}
.mq-rule-controls { display: inline-flex; align-items: center; gap: 4px; margin-left: auto; }
.mq-icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 2px;
  min-width: 28px;
  height: 28px;
  padding: 0 5px;
  border: 1px solid rgb(var(--color-slate-200));
  border-radius: 7px;
  background: rgb(var(--surface-card));
  color: rgb(var(--color-slate-600));
  cursor: pointer;
}
.mq-icon-btn.is-active { border-color: rgb(37 99 235 / .4); color: #1d4ed8; background: rgb(37 99 235 / .08); }
.mq-icon-danger:not(:disabled):hover { color: #b91c1c; border-color: rgb(220 38 38 / .35); }
.mq-icon-btn:disabled { opacity: .35; cursor: default; }
.mq-rule-chevron { transition: transform 150ms ease; }
.mq-rule-chevron.is-open { transform: rotate(180deg); }

.mq-rule-meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 6px 10px;
  font-size: 11px;
}
.mq-rule-toggle {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  color: rgb(var(--color-slate-600));
  cursor: pointer;
  white-space: nowrap;
}
.mq-rule-summary-btn {
  text-align: left;
  font-size: 11px;
  color: rgb(var(--color-slate-500));
  overflow-wrap: anywhere;
  cursor: pointer;
}
.mq-rule-summary-btn:hover:not(:disabled) { color: #2563eb; }
.mq-rule-error {
  display: flex;
  align-items: center;
  gap: 5px;
  font-size: 11px;
  color: #b91c1c;
}

.mq-rule-match-editor {
  display: grid;
  gap: 9px;
  padding-top: 8px;
  border-top: 1px dashed rgb(var(--color-slate-200));
}
.mq-match-hint { font-size: 11px; color: rgb(var(--color-slate-500)); line-height: 1.5; }
.mq-match-group { display: grid; gap: 5px; }
.mq-match-group-label { font-size: 11px; font-weight: 500; color: rgb(var(--color-slate-600)); }

.mq-chip-group { display: flex; flex-wrap: wrap; gap: 6px; }
.mq-chip {
  display: inline-flex;
  align-items: center;
  min-height: 28px;
  padding: 3px 9px;
  border: 1px solid rgb(var(--color-slate-200));
  border-radius: 999px;
  background: rgb(var(--surface-card));
  color: rgb(var(--color-slate-600));
  font-size: 11px;
  cursor: pointer;
  transition: background-color 140ms ease, border-color 140ms ease, color 140ms ease;
}
.mq-chip.is-selected {
  border-color: #2563eb;
  background: rgb(37 99 235 / .12);
  color: #1d4ed8;
  font-weight: 600;
}
.mq-chip:disabled { opacity: .45; cursor: default; }
.mq-chip:focus-visible, .mq-icon-btn:focus-visible, .mq-ret-add-btn:focus-visible, .mq-rule-summary-btn:focus-visible {
  outline: 2px solid rgb(var(--focus));
  outline-offset: 2px;
}

.mq-ret-guards {
  display: grid;
  gap: 12px;
  padding-top: 12px;
  border-top: 1px solid rgb(var(--color-slate-200) / .75);
}
.mq-guard-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}
.mq-guard-field { display: grid; gap: 6px; align-content: start; min-width: 0; }
.mq-guard-label { font-size: 12px; font-weight: 500; color: rgb(var(--color-slate-700)); }
.mq-guard-hint { font-size: 11px; line-height: 1.5; color: rgb(var(--color-slate-500)); }

.dark .mq-panel { border-color: rgb(var(--color-slate-700) / .7); background: rgb(var(--color-slate-900) / .62); }
.dark .mq-panel-header { border-color: rgb(var(--color-slate-700) / .7); background: rgb(var(--color-slate-950) / .3); }
.dark .mq-panel-header h2, .dark .mq-guard-label { color: rgb(var(--color-slate-100)); }
.dark .mq-panel-header p, .dark .mq-ret-rules-head, .dark .mq-ret-empty, .dark .mq-rule-index, .dark .mq-rule-summary-btn, .dark .mq-match-hint, .dark .mq-guard-hint { color: rgb(var(--color-slate-400)); }
.dark .mq-ret-add-btn { border-color: rgb(96 165 250 / .35); background: rgb(37 99 235 / .14); color: #93c5fd; }
.dark .mq-rule-card { border-color: rgb(var(--color-slate-700) / .7); background: rgb(var(--color-slate-950) / .28); }
.dark .mq-rule-card.is-disabled { background: rgb(var(--color-slate-900) / .45); }
.dark .mq-rule-name-input, .dark .mq-icon-btn, .dark .mq-chip { border-color: rgb(var(--color-slate-700)); background: rgb(var(--color-slate-900) / .8); color: rgb(var(--color-slate-200)); }
.dark .mq-rule-cap-fixed { background: rgb(var(--color-slate-800)); color: rgb(var(--color-slate-300)); }
.dark .mq-rule-toggle, .dark .mq-match-group-label { color: rgb(var(--color-slate-300)); }
.dark .mq-rule-match-editor, .dark .mq-ret-guards { border-color: rgb(var(--color-slate-700) / .65); }
.dark .mq-chip.is-selected, .dark .mq-icon-btn.is-active { border-color: #60a5fa; background: rgb(59 130 246 / .18); color: #93c5fd; }
.dark .mq-rule-error { color: #fca5a5; }

@media (max-width: 639px) {
  .mq-panel-header, .mq-ret-body { padding-inline: 11px; }
  .mq-guard-grid { grid-template-columns: minmax(0, 1fr); }
  .mq-rule-name-input { font-size: 16px; min-height: 40px; }
  .mq-icon-btn { min-width: 36px; height: 36px; }
  .mq-chip { min-height: 36px; padding-inline: 11px; }
  .mq-ret-add-btn { min-height: 38px; padding-inline: 12px; }
}
@media (prefers-reduced-motion: reduce) {
  .mq-rule-chevron, .mq-chip { transition: none; }
}
</style>
