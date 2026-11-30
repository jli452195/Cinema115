<script setup lang="ts">
import { computed, ref } from 'vue'
import {
  IconAlertTriangle,
  IconAward,
  IconChevronRight,
  IconDatabase,
  IconFileText,
  IconFolderOpen,
  IconInfoCircle,
  IconPlayerPlay,
  IconShieldCheck,
  IconX,
} from '@tabler/icons-vue'
import SegmentedControl from '../SegmentedControl.vue'
import MediaQualityCandidateDetails from './MediaQualityCandidateDetails.vue'
import MediaQualitySharePickerDialog from './MediaQualitySharePickerDialog.vue'
import {
  MEDIA_QUALITY_MAX_CANDIDATES,
  MEDIA_QUALITY_MAX_ED2K_BYTES,
  MEDIA_QUALITY_MAX_NAME_BYTES,
  canSuggestTvScopeForSlot,
  formatDecimalBitrate,
  formatDecimalBytes,
  formatDurationSeconds,
  formatSignedScore,
  isEmbyCandidate,
  isInferredSdrCandidate,
  isRankedInferredSdrCandidate,
  partitionPreviewResults,
  resolveCandidateRetentionStatus,
  resolveDynamicRangeBadge,
  resolveEvidenceSourceLabel,
  resolveFallbackStatusLabel,
  resolveRetentionSlotStatus,
  resolveSlotMetricSummary,
  resolveUnclassifiedReason,
  type ParsedPreviewCandidates,
  type PartitionedSlotSection,
  type PreviewWorkDraft,
} from '../../utils/mediaQuality'
import type {
  MediaQualityCandidateResult,
  MediaQualityComparisonKind,
  MediaQualityGroupDefinition,
  MediaQualityPolicy,
  MediaQualityPreviewResponse,
  MediaQualityShareCandidateDraft,
  MediaQualitySlotId,
} from '../../types/mediaQuality'

const props = defineProps<{
  token: string
  candidatesText: string
  shareCandidates: readonly MediaQualityShareCandidateDraft[]
  comparisonKind: MediaQualityComparisonKind
  workDraft: PreviewWorkDraft
  parsedCandidates: ParsedPreviewCandidates
  previewInputError: string
  canRunPreview: boolean
  previewing: boolean
  previewError: string
  previewResult?: MediaQualityPreviewResponse
  previewUsedDraft: boolean
  previewStale: boolean
  dirty: boolean
  policy: MediaQualityPolicy
  catalog: readonly MediaQualityGroupDefinition[]
  disabled?: boolean
}>()

const emit = defineEmits<{
  'update:candidatesText': [value: string]
  'update:comparisonKind': [value: MediaQualityComparisonKind]
  addShareCandidate: [candidate: MediaQualityShareCandidateDraft]
  removeShareCandidate: [key: string]
  run: []
  fillSample: []
  clearInputs: []
  clearWork: []
}>()

const sharePickerOpen = ref(false)

const workKindOptions = [
  { value: 'movie' as const, label: '电影' },
  { value: 'tv' as const, label: '剧集' },
]

const comparisonKindOptions = [
  { value: '' as const, label: '自动' },
  { value: 'movie' as const, label: '同部电影' },
  { value: 'tv' as const, label: '同一集' },
]

const shareAddedKeys = computed(() => new Set(props.shareCandidates.map(item => item.key)))

const partitioned = computed(() =>
  props.previewResult ? partitionPreviewResults(props.previewResult) : undefined,
)

const slotSections = computed(() => partitioned.value?.slots.map(slot => ({
  ...slot,
  displayStatus: resolveRetentionSlotStatus(slot),
  metricSummary: resolveSlotMetricSummary(slot.metric, slot.metricStatus, props.catalog, {
    metricReason: slot.metricReason,
    scopeSuggestion: slot.scopeSuggestion,
    metricTieBreak: slot.metricTieBreak,
  }),
})) ?? [])

const slotCapacities = computed(() => {
  const map = new Map<string, number>(props.policy.slots.map(slot => [slot.id, slot.capacity]))
  const retention = props.policy.retention
  if (retention) {
    for (const rule of retention.priorities) map.set(rule.id, 1)
    for (const rule of retention.slots) map.set(rule.id, rule.capacity)
  }
  return map
})

const modeSummaryLabel = computed(() => {
  const mode = partitioned.value?.mode
  if (mode === 'priority') return '按顺位只留一份'
  if (mode === 'slots') return '按槽保留多份'
  return ''
})

const fallbackStatusText = computed(() => resolveFallbackStatusLabel(partitioned.value?.fallbackStatus))

const workSummaryBadge = computed(() => {
  if (!props.workDraft.enabled || !props.workDraft.tmdbId.trim()) return ''
  const base = `${props.workDraft.kind === 'tv' ? '剧集' : '电影'} TMDB #${props.workDraft.tmdbId.trim()}`
  if (props.workDraft.kind !== 'tv') return base
  const parts: string[] = []
  if (props.workDraft.season.trim() !== '') parts.push(`S${props.workDraft.season.trim()}`)
  if (props.workDraft.episode.trim() !== '') parts.push(`E${props.workDraft.episode.trim()}`)
  return parts.length ? `${base} · ${parts.join('')}` : base
})

const libraryBanner = computed(() => {
  const status = props.previewResult?.libraryStatus
  if (!status) return undefined
  const detail = props.previewResult?.libraryMessage?.trim()
  switch (status) {
    case 'ready':
      return {
        tone: 'info',
        title: `已载入 Emby 在库版本${partitioned.value?.embyCount ? `（${partitioned.value.embyCount} 项）` : ''}`,
        detail: detail || '在库版本已标记为“在库”，同槽同分时旧版优先。',
      }
    case 'empty':
      return {
        tone: 'neutral',
        title: 'Emby 中暂无该作品的在库版本',
        detail: detail || '当前仅展示手工输入候选的评分与分槽结果。',
      }
    case 'unavailable':
      return {
        tone: 'warning',
        title: 'Emby 暂不可用，已返回手工候选评分',
        detail: detail || '未能读取在库版本，请稍后检查 Emby 连接。',
      }
    case 'incomplete':
      return {
        tone: 'warning',
        title: 'Emby 在库信息不完整',
        detail: detail || '部分在库媒体规格尚未就绪，评估结果仅供参考。',
      }
    default:
      return undefined
  }
})

function candidateFactsSummary(candidate: MediaQualityCandidateResult): string[] {
  const facts: string[] = []
  const sizeText = formatDecimalBytes(candidate.sizeBytes)
  if (sizeText) {
    const src = resolveEvidenceSourceLabel(candidate.sizeSource)
    facts.push(`大小 ${sizeText}${src ? `（${src}）` : ''}`)
  }
  const bitrateText = formatDecimalBitrate(candidate.videoBitrateBps)
  if (bitrateText) {
    const src = resolveEvidenceSourceLabel(candidate.videoBitrateSource)
    facts.push(`码率 ${bitrateText}${src ? `（${src}）` : ''}`)
  }
  const durationText = formatDurationSeconds(candidate.durationSeconds)
  if (durationText) {
    facts.push(`时长 ${durationText}`)
  }
  return facts
}

function hasDetails(candidate: MediaQualityCandidateResult): boolean {
  return Boolean(
    candidate.breakdown.length
    || candidate.unknown.length
    || candidate.conflicts.length
    || candidate.inferredFields?.length
    || candidate.sizeBytes
    || candidate.videoBitrateBps
    || candidate.durationSeconds
    || candidate.slotSource
    || candidate.slotState,
  )
}

function slotPillClass(slot: PartitionedSlotSection): string {
  if (slot.fallback) return 'mq-slot-fallback'
  if (slot.id === 'dv' || slot.id === 'hdr' || slot.id === 'sdr') return `mq-slot-${slot.id as MediaQualitySlotId}`
  return 'mq-slot-custom'
}

function resolvedSlotCapacity(slot: PartitionedSlotSection): number {
  return slot.capacity ?? slotCapacities.value.get(slot.id) ?? 1
}

function emptySlotMessage(slot: PartitionedSlotSection): string {
  const status = slot.status?.trim().toLowerCase()
  if (status === 'disabled') return '该规则已停用，未参与本次评估'
  if (status === 'skipped') return '前序顺位规则已命中，未继续检查此规则'
  if (status === 'unavailable') {
    return slot.fallback
      ? '作品范围不明确或 Emby 信息不足，暂未评估兜底规则'
      : '条件不足，暂未评估此规则'
  }
  if (slot.fallback && partitioned.value?.mode === 'slots') {
    return '未触发多槽兜底（仅无正式推荐且 Emby 确认无在库版本时为新候选临时保留 1 份；有在库未归槽版时优先保留在库版）'
  }
  return `暂无进入“${slot.label}”的候选`
}

function showConfirmSameEpisode(slot: PartitionedSlotSection): boolean {
  return canSuggestTvScopeForSlot(slot, {
    comparisonKind: props.comparisonKind,
    previewStale: props.previewStale,
    workEnabled: props.workDraft.enabled,
    previewing: props.previewing,
    disabled: props.disabled,
  })
}

function confirmSameEpisodeAndRerun() {
  if (props.disabled || props.previewing || props.previewStale || props.workDraft.enabled || props.comparisonKind !== '') return
  emit('update:comparisonKind', 'tv')
  emit('run')
}
</script>

<template>
  <section class="mq-preview" aria-label="版本对比与保留预览" :aria-busy="previewing">
    <header class="mq-preview-header">
      <div>
        <h2>版本对比与保留预览</h2>
        <p>{{ dirty ? '当前将使用未保存草稿评估，仅只读预览不修改媒体' : '当前随服务端已保存配置评估，仅只读预览不修改媒体' }}</p>
      </div>
      <button type="button" class="mq-link" :disabled="disabled" @click="emit('fillSample')">填入示例</button>
    </header>

    <div class="mq-input-block">
      <div class="mq-input-label-row">
        <label for="mq-candidates-input">候选文件名或完整 ED2K（每行一个）</label>
        <button
          type="button"
          class="mq-share-trigger"
          :disabled="disabled"
          @click="sharePickerOpen = true"
        >
          <IconFolderOpen :size="14" aria-hidden="true" />
          从 115 分享选文件
        </button>
      </div>
      <textarea
        id="mq-candidates-input"
        :value="candidatesText"
        rows="4"
        spellcheck="false"
        autocapitalize="off"
        placeholder="每行粘贴一个文件名或完整 ed2k://|file|...|/| 链接（原样提交给服务端解析）"
        :disabled="disabled"
        @input="emit('update:candidatesText', ($event.target as HTMLTextAreaElement).value)"
      />
      <div class="mq-input-meta">
        <span>
          {{ parsedCandidates.count }} / {{ MEDIA_QUALITY_MAX_CANDIDATES }} 项
          <template v-if="parsedCandidates.ed2kCount"> · {{ parsedCandidates.ed2kCount }} 条 ED2K</template>
          <template v-if="parsedCandidates.shareCount"> · {{ parsedCandidates.shareCount }} 个 115 分享</template>
          · 文件名 ≤{{ MEDIA_QUALITY_MAX_NAME_BYTES }}B / ED2K ≤{{ MEDIA_QUALITY_MAX_ED2K_BYTES }}B
        </span>
        <button
          type="button"
          class="mq-link"
          :disabled="(!candidatesText && !shareCandidates.length) || disabled"
          @click="emit('clearInputs')"
        >
          清空
        </button>
      </div>

      <div v-if="shareCandidates.length" class="mq-share-selected" aria-label="已选 115 分享单文件">
        <div class="mq-share-selected-head">
          <span>已添加的 115 分享单文件（{{ shareCandidates.length }}）</span>
        </div>
        <ul>
          <li v-for="item in shareCandidates" :key="item.key">
            <div class="mq-share-item-info">
              <span class="mq-badge mq-badge-share">115 分享</span>
              <span class="mq-share-item-name">{{ item.name }}</span>
              <span class="mq-share-item-size">{{ item.sizeBytes ? formatDecimalBytes(item.sizeBytes) : '大小未知' }}</span>
            </div>
            <button
              type="button"
              class="mq-share-remove"
              :disabled="disabled"
              :aria-label="`移除 ${item.name}`"
              @click="emit('removeShareCandidate', item.key)"
            >
              <IconX :size="13" aria-hidden="true" />
            </button>
          </li>
        </ul>
      </div>

      <div class="mq-compare-kind">
        <div class="mq-compare-kind-row">
          <span class="mq-field-label">同作品对比范围（可选）</span>
          <SegmentedControl
            :model-value="comparisonKind"
            label="同作品对比范围"
            density="compact"
            :options="comparisonKindOptions"
            :disabled="disabled"
            @update:model-value="value => emit('update:comparisonKind', value)"
          />
        </div>
        <p class="mq-emby-hint">仅在确认候选属于同一部电影或同一集（如同一集的中英文文件名对比）、且文件名缺少作品或季集证据时指定；整季或多集请保持“自动”。</p>
      </div>

      <details class="mq-emby-box" :open="workDraft.enabled">
        <summary>
          <IconChevronRight class="mq-chevron" :size="14" aria-hidden="true" />
          <IconDatabase :size="14" aria-hidden="true" />
          <span>对比 Emby 在库版本（可选）</span>
          <span v-if="workSummaryBadge" class="mq-emby-summary-pill">{{ workSummaryBadge }}</span>
        </summary>
        <div class="mq-emby-body">
          <div class="mq-emby-top">
            <label class="mq-checkbox">
              <input v-model="workDraft.enabled" type="checkbox" :disabled="disabled" />
              <span>查询指定 TMDB 作品的在库版本一并排名</span>
            </label>
            <button v-if="workDraft.enabled || workDraft.tmdbId" type="button" class="mq-link" :disabled="disabled" @click="emit('clearWork')">清除</button>
          </div>

          <div v-if="workDraft.enabled" class="mq-emby-fields">
            <div class="mq-field">
              <span class="mq-field-label">作品类型</span>
              <SegmentedControl
                v-model="workDraft.kind"
                label="Emby 对比作品类型"
                density="compact"
                :options="workKindOptions"
                :disabled="disabled"
              />
            </div>

            <div class="mq-field">
              <label for="mq-work-tmdb" class="mq-field-label">TMDB ID</label>
              <input
                id="mq-work-tmdb"
                v-model="workDraft.tmdbId"
                type="text"
                inputmode="numeric"
                placeholder="例如 693134"
                :disabled="disabled"
              />
            </div>

            <template v-if="workDraft.kind === 'tv'">
              <div class="mq-field-pair">
                <div class="mq-field">
                  <label for="mq-work-season" class="mq-field-label">季（必填，0–1000）</label>
                  <input
                    id="mq-work-season"
                    v-model="workDraft.season"
                    type="text"
                    inputmode="numeric"
                    placeholder="如 1 或 0"
                    :disabled="disabled"
                  />
                </div>
                <div class="mq-field">
                  <label for="mq-work-episode" class="mq-field-label">集（必填，0–10000）</label>
                  <input
                    id="mq-work-episode"
                    v-model="workDraft.episode"
                    type="text"
                    inputmode="numeric"
                    placeholder="如 1 或 0"
                    :disabled="disabled"
                  />
                </div>
              </div>
            </template>
            <p class="mq-emby-hint">提供有效 TMDB 信息时，手工候选可留空以单独查看在库版本评分。</p>
          </div>
        </div>
      </details>

      <p v-if="previewInputError" class="mq-input-error" role="alert">
        <IconAlertTriangle :size="14" aria-hidden="true" />
        <span>{{ previewInputError }}</span>
      </p>

      <div class="mq-run-row">
        <button type="button" class="mq-run-btn" :disabled="!canRunPreview" @click="emit('run')">
          <IconPlayerPlay :size="14" aria-hidden="true" />
          {{ previewing ? '评估中…' : '评估排名与保留结果' }}
        </button>
      </div>
    </div>

    <div class="mq-results" aria-live="polite">
      <div v-if="previewStale && previewResult" class="mq-result-alert mq-alert-warning mq-stale-banner" role="status">
        <IconInfoCircle :size="15" aria-hidden="true" />
        <span>输入已修改，重新评估后更新</span>
        <button v-if="canRunPreview" type="button" class="mq-link mq-stale-action" @click="emit('run')">重新评估</button>
      </div>

      <p v-if="previewing && !previewResult" class="mq-result-status" role="status">正在评估候选版本与保留策略…</p>

      <div v-else-if="previewError" class="mq-result-alert mq-alert-error" role="alert">
        <IconAlertTriangle :size="16" aria-hidden="true" />
        <p>{{ previewError }}</p>
      </div>

      <div v-if="!previewing && !previewError && (!previewResult || !partitioned)" class="mq-empty">
        <IconFileText :size="26" aria-hidden="true" />
        <p>粘贴待比较的文件名 / ED2K，从 115 分享选单文件，或指定 Emby 作品后点击评估</p>
        <span>将按当前保留策略展示查找轨迹、推荐保留项、必保拦截以及暂无法分槽的待确认项。</span>
      </div>

      <template v-else-if="previewResult && partitioned">
        <div class="mq-result-meta">
          <div class="mq-result-meta-left">
            <span :title="previewResult.revision ? `评估快照：${previewResult.revision}` : undefined">
              {{ previewUsedDraft ? '基于未保存草稿评估' : '基于服务端已保存配置评估' }}
            </span>
            <span v-if="modeSummaryLabel" class="mq-badge mq-badge-mode">{{ modeSummaryLabel }}</span>
            <span v-if="fallbackStatusText" class="mq-badge mq-badge-fallback">{{ fallbackStatusText }}</span>
          </div>
          <span>{{ previewing ? '正在更新评估…' : `共 ${partitioned.totalCandidates} 项候选` }}</span>
        </div>

        <div v-if="libraryBanner" class="mq-result-alert" :class="`mq-alert-${libraryBanner.tone}`" role="status">
          <IconAlertTriangle v-if="libraryBanner.tone === 'warning'" :size="15" aria-hidden="true" />
          <IconInfoCircle v-else :size="15" aria-hidden="true" />
          <div>
            <strong>{{ libraryBanner.title }}</strong>
            <p>{{ libraryBanner.detail }}</p>
          </div>
        </div>

        <div v-if="!partitioned.totalCandidates" class="mq-empty mq-empty-compact">
          <p>本次评估未返回任何候选版本。</p>
          <span>可补充手工发布名，或检查指定的 TMDB 作品是否存在在库文件。</span>
        </div>

        <template v-else>
          <section
            v-if="partitioned.mode === 'priority' && partitioned.primaryWinners.length"
            class="mq-winner-banner"
            aria-label="顺位单份胜出版本"
          >
            <header class="mq-winner-header">
              <IconAward :size="16" aria-hidden="true" />
              <h3>本轮胜出（单份保留）</h3>
              <span class="mq-badge" :class="partitioned.primaryWinners[0].fallback ? 'mq-badge-fallback' : 'mq-badge-rec'">
                {{ partitioned.primaryWinners[0].fallback ? '兜底保留' : `命中：${partitioned.primaryWinners[0].slotLabel}` }}
              </span>
              <strong class="mq-winner-score">{{ formatSignedScore(partitioned.primaryWinners[0].candidate.score) }}</strong>
            </header>
            <p class="mq-cand-name">{{ partitioned.primaryWinners[0].candidate.name }}</p>
            <div class="mq-cand-badges">
              <span
                v-if="resolveDynamicRangeBadge(partitioned.primaryWinners[0].candidate.dynamicRange)"
                class="mq-slot-pill"
                :class="`mq-slot-${resolveDynamicRangeBadge(partitioned.primaryWinners[0].candidate.dynamicRange)?.id}`"
              >
                {{ resolveDynamicRangeBadge(partitioned.primaryWinners[0].candidate.dynamicRange)?.label }}
              </span>
              <span v-if="isRankedInferredSdrCandidate(partitioned.primaryWinners[0].candidate)" class="mq-badge mq-badge-inferred-ranked">推定 SDR</span>
              <span v-if="isEmbyCandidate(partitioned.primaryWinners[0].candidate)" class="mq-badge mq-badge-emby">在库</span>
              <span v-if="partitioned.primaryWinners[0].candidate.retentionReason" class="mq-winner-reason">
                {{ partitioned.primaryWinners[0].candidate.retentionReason }}
              </span>
            </div>
          </section>

          <div class="mq-slot-sections">
            <section
              v-for="slot in slotSections"
              :key="slot.id"
              class="mq-slot-section"
              :class="{
                'is-slot-disabled': slot.status === 'disabled',
                'is-slot-skipped': slot.status === 'skipped',
                'is-slot-fallback': slot.fallback,
              }"
              :aria-label="`${slot.label} 规则结果`"
            >
              <header class="mq-slot-section-header">
                <div class="mq-slot-title">
                  <span class="mq-slot-pill" :class="slotPillClass(slot)">{{ slot.label }}</span>
                  <span v-if="slot.subtitle">{{ slot.subtitle }}</span>
                  <span v-if="slot.fallback" class="mq-badge mq-badge-fallback">兜底</span>
                  <span
                    v-if="slot.displayStatus"
                    class="mq-badge"
                    :class="`mq-slot-status-${slot.displayStatus.tone}`"
                  >
                    {{ slot.displayStatus.label }}
                  </span>
                </div>
                <span class="mq-slot-count">
                  推荐 {{ slot.recommendedCount }} / 上限 {{ resolvedSlotCapacity(slot) }} · 共 {{ slot.items.length }} 项
                </span>
              </header>

              <div
                v-if="slot.metricSummary"
                class="mq-slot-metric"
                :class="`mq-metric-${slot.metricSummary.tone}`"
              >
                <div class="mq-slot-metric-text">
                  <p>{{ slot.metricSummary.text }}</p>
                  <p v-if="slot.metricSummary.detail" class="mq-slot-metric-detail">{{ slot.metricSummary.detail }}</p>
                </div>
                <button
                  v-if="showConfirmSameEpisode(slot)"
                  type="button"
                  class="mq-slot-scope-btn"
                  @click="confirmSameEpisodeAndRerun"
                >
                  确认同一集并重新评估
                </button>
              </div>

              <p v-if="!slot.items.length" class="mq-slot-empty">{{ emptySlotMessage(slot) }}</p>

              <ol v-else class="mq-candidate-list">
                <li
                  v-for="(candidate, index) in slot.items"
                  :key="candidate.id"
                  class="mq-candidate-card"
                  :class="{ 'is-recommended': slot.recommendedIds.has(candidate.id) }"
                >
                  <div class="mq-cand-top">
                    <div class="mq-cand-badges">
                      <span class="mq-rank">#{{ index + 1 }}</span>
                      <span
                        v-if="resolveCandidateRetentionStatus(candidate.retentionStatus)"
                        class="mq-badge"
                        :class="`mq-ret-status-${resolveCandidateRetentionStatus(candidate.retentionStatus)?.tone}`"
                      >
                        {{ resolveCandidateRetentionStatus(candidate.retentionStatus)?.label }}
                      </span>
                      <span v-else-if="slot.recommendedIds.has(candidate.id)" class="mq-badge mq-badge-rec">推荐保留</span>
                      <span v-else class="mq-badge mq-badge-extra">超出保留位</span>
                      <span
                        v-if="resolveDynamicRangeBadge(candidate.dynamicRange)"
                        class="mq-slot-pill"
                        :class="`mq-slot-${resolveDynamicRangeBadge(candidate.dynamicRange)?.id}`"
                      >
                        {{ resolveDynamicRangeBadge(candidate.dynamicRange)?.label }}
                      </span>
                      <span v-if="isRankedInferredSdrCandidate(candidate)" class="mq-badge mq-badge-inferred-ranked">推定 SDR</span>
                      <span v-if="isEmbyCandidate(candidate)" class="mq-badge mq-badge-emby">在库</span>
                      <span v-if="candidate.slotSource" class="mq-badge mq-badge-source">{{ resolveEvidenceSourceLabel(candidate.slotSource) }}</span>
                      <span v-if="candidate.conflicts.length" class="mq-badge mq-badge-conflict">有冲突</span>
                    </div>
                    <strong class="mq-cand-score">{{ formatSignedScore(candidate.score) }}</strong>
                  </div>

                  <p class="mq-cand-name">{{ candidate.name }}</p>

                  <p v-if="candidate.retentionReason" class="mq-cand-reason">{{ candidate.retentionReason }}</p>

                  <p v-if="candidateFactsSummary(candidate).length" class="mq-cand-facts">
                    {{ candidateFactsSummary(candidate).join(' · ') }}
                  </p>

                  <MediaQualityCandidateDetails v-if="hasDetails(candidate)" :candidate="candidate" :catalog="catalog" />
                </li>
              </ol>
            </section>
          </div>

          <section v-if="partitioned.protectedCandidates.length" class="mq-protected-section" aria-label="必保拦截在库版本">
            <header class="mq-protected-header">
              <div class="mq-protected-title">
                <IconShieldCheck :size="15" aria-hidden="true" />
                <div>
                  <h3>必保拦截（受保护的在库版本）</h3>
                  <p>已具备受保护特征的在库版本不被缺少该特征的新版本替换。</p>
                </div>
              </div>
              <span class="mq-slot-count">{{ partitioned.protectedCandidates.length }} 项</span>
            </header>
            <ul class="mq-candidate-list">
              <li v-for="candidate in partitioned.protectedCandidates" :key="candidate.id" class="mq-candidate-card is-protected">
                <div class="mq-cand-top">
                  <div class="mq-cand-badges">
                    <span class="mq-badge mq-ret-status-protected">必保拦截</span>
                    <span
                      v-if="resolveDynamicRangeBadge(candidate.dynamicRange)"
                      class="mq-slot-pill"
                      :class="`mq-slot-${resolveDynamicRangeBadge(candidate.dynamicRange)?.id}`"
                    >
                      {{ resolveDynamicRangeBadge(candidate.dynamicRange)?.label }}
                    </span>
                    <span v-if="isEmbyCandidate(candidate)" class="mq-badge mq-badge-emby">在库</span>
                  </div>
                  <strong class="mq-cand-score">{{ formatSignedScore(candidate.score) }}</strong>
                </div>
                <p class="mq-cand-name">{{ candidate.name }}</p>
                <p v-if="candidate.retentionReason" class="mq-cand-reason">{{ candidate.retentionReason }}</p>
                <p v-if="candidateFactsSummary(candidate).length" class="mq-cand-facts">
                  {{ candidateFactsSummary(candidate).join(' · ') }}
                </p>
              </li>
            </ul>
          </section>

          <section v-if="partitioned.excludedCandidates.length" class="mq-excluded-section" aria-label="已排除候选区域">
            <header class="mq-excluded-header">
              <div>
                <h3>已排除（不满足全局范围或最低分辨率）</h3>
                <p>以下候选未通过允许动态范围或最低分辨率门槛，未参与保留。</p>
              </div>
              <span class="mq-slot-count">{{ partitioned.excludedCandidates.length }} 项</span>
            </header>
            <ul class="mq-candidate-list">
              <li v-for="candidate in partitioned.excludedCandidates" :key="candidate.id" class="mq-candidate-card">
                <div class="mq-cand-top">
                  <div class="mq-cand-badges">
                    <span class="mq-badge mq-ret-status-excluded">已排除</span>
                    <span
                      v-if="resolveDynamicRangeBadge(candidate.dynamicRange)"
                      class="mq-slot-pill"
                      :class="`mq-slot-${resolveDynamicRangeBadge(candidate.dynamicRange)?.id}`"
                    >
                      {{ resolveDynamicRangeBadge(candidate.dynamicRange)?.label }}
                    </span>
                    <span v-if="isEmbyCandidate(candidate)" class="mq-badge mq-badge-emby">在库</span>
                  </div>
                  <strong class="mq-cand-score">{{ formatSignedScore(candidate.score) }}</strong>
                </div>
                <p class="mq-cand-name">{{ candidate.name }}</p>
                <p v-if="candidate.retentionReason" class="mq-cand-reason">{{ candidate.retentionReason }}</p>
              </li>
            </ul>
          </section>

          <section v-if="partitioned.notSelectedCandidates.length" class="mq-excluded-section" aria-label="未入选候选区域">
            <header class="mq-excluded-header">
              <div>
                <h3>未入选（未命中任何启用规则）</h3>
                <p>以下候选已完成评分，但未命中当前启用规则或未超过胜出版本。</p>
              </div>
              <span class="mq-slot-count">{{ partitioned.notSelectedCandidates.length }} 项</span>
            </header>
            <ul class="mq-candidate-list">
              <li v-for="candidate in partitioned.notSelectedCandidates" :key="candidate.id" class="mq-candidate-card">
                <div class="mq-cand-top">
                  <div class="mq-cand-badges">
                    <span class="mq-badge mq-badge-extra">未入选</span>
                    <span
                      v-if="resolveDynamicRangeBadge(candidate.dynamicRange)"
                      class="mq-slot-pill"
                      :class="`mq-slot-${resolveDynamicRangeBadge(candidate.dynamicRange)?.id}`"
                    >
                      {{ resolveDynamicRangeBadge(candidate.dynamicRange)?.label }}
                    </span>
                    <span v-if="isEmbyCandidate(candidate)" class="mq-badge mq-badge-emby">在库</span>
                  </div>
                  <strong class="mq-cand-score">{{ formatSignedScore(candidate.score) }}</strong>
                </div>
                <p class="mq-cand-name">{{ candidate.name }}</p>
                <p v-if="candidate.retentionReason" class="mq-cand-reason">{{ candidate.retentionReason }}</p>
              </li>
            </ul>
          </section>

          <section v-if="partitioned.unclassified.length" class="mq-unclassified" aria-label="待确认候选区域">
            <header class="mq-unclassified-header">
              <div>
                <h3>待确认（暂无法自动分槽）</h3>
                <p>以下候选因当前证据不足或动态范围标记冲突暂未进入正式槽位，分数仅供参考。</p>
              </div>
              <span class="mq-slot-count">{{ partitioned.unclassified.length }} 项</span>
            </header>

            <ul class="mq-candidate-list">
              <li v-for="candidate in partitioned.unclassified" :key="candidate.id" class="mq-candidate-card is-unclassified">
                <div class="mq-cand-top">
                  <div class="mq-cand-badges">
                    <span v-if="isInferredSdrCandidate(candidate)" class="mq-badge mq-badge-inferred">推定 SDR · 待确认</span>
                    <span v-else class="mq-badge mq-badge-unclassified">未分槽 · 待确认</span>
                    <span v-if="isEmbyCandidate(candidate)" class="mq-badge mq-badge-emby">在库</span>
                    <span v-if="candidate.slotSource" class="mq-badge mq-badge-source">{{ resolveEvidenceSourceLabel(candidate.slotSource) }}</span>
                    <span v-if="candidate.conflicts.length" class="mq-badge mq-badge-conflict">有冲突</span>
                  </div>
                  <strong class="mq-cand-score">{{ formatSignedScore(candidate.score) }}<span class="mq-score-ref">参考</span></strong>
                </div>

                <p class="mq-cand-name">{{ candidate.name }}</p>
                <p v-if="candidateFactsSummary(candidate).length" class="mq-cand-facts">
                  {{ candidateFactsSummary(candidate).join(' · ') }}
                </p>
                <p class="mq-unclassified-reason">{{ resolveUnclassifiedReason(candidate) }}</p>

                <MediaQualityCandidateDetails v-if="hasDetails(candidate)" :candidate="candidate" :catalog="catalog" reference />
              </li>
            </ul>
          </section>
        </template>
      </template>
    </div>
  </section>

  <MediaQualitySharePickerDialog
    v-if="sharePickerOpen"
    :token="token"
    :added-keys="shareAddedKeys"
    :total-candidates="parsedCandidates.count"
    @close="sharePickerOpen = false"
    @add="candidate => emit('addShareCandidate', candidate)"
  />
</template>

<style scoped>
.mq-preview {
  min-width: 0;
  overflow: hidden;
  border: 1px solid rgb(var(--color-slate-200) / .85);
  border-radius: 12px;
  background: rgb(255 255 255 / .78);
}
.mq-preview-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 10px;
  padding: 12px 14px;
  border-bottom: 1px solid rgb(var(--color-slate-200) / .8);
  background: rgb(var(--color-slate-50) / .55);
}
.mq-preview-header h2 { font-size: 13px; font-weight: 600; color: rgb(var(--color-slate-800)); }
.mq-preview-header p { margin-top: 3px; font-size: 11px; color: rgb(var(--color-slate-500)); }

.mq-link {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 30px;
  font-size: 12px;
  color: #2563eb;
  cursor: pointer;
}
.mq-link:disabled { opacity: .45; cursor: default; }
.mq-link:focus-visible, .mq-run-btn:focus-visible, .mq-share-trigger:focus-visible, .mq-share-remove:focus-visible, .mq-emby-box summary:focus-visible {
  outline: 2px solid rgb(var(--focus));
  outline-offset: 2px;
  border-radius: 6px;
}

.mq-input-block {
  display: grid;
  gap: 10px;
  padding: 13px 14px;
  border-bottom: 1px solid rgb(var(--color-slate-200) / .8);
}
.mq-input-label-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
}
.mq-input-label-row > label { font-size: 12px; font-weight: 500; color: rgb(var(--color-slate-700)); }
.mq-share-trigger {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-height: 30px;
  padding: 4px 9px;
  border: 1px solid rgb(37 99 235 / .28);
  border-radius: 7px;
  background: rgb(37 99 235 / .06);
  color: #1d4ed8;
  font-size: 11px;
  font-weight: 500;
  cursor: pointer;
}
.mq-share-trigger:disabled { opacity: .45; cursor: default; }
.mq-input-block textarea {
  width: 100%;
  min-height: 116px;
  resize: vertical;
  border: 1px solid rgb(var(--color-slate-200));
  border-radius: 8px;
  padding: 9px 10px;
  background: rgb(var(--color-slate-50) / .45);
  color: rgb(var(--color-slate-800));
  font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  font-size: 12px;
  line-height: 1.75;
}
.mq-input-block textarea:focus { outline: 1px solid #2563eb; border-color: #2563eb; }
.mq-input-meta {
  display: flex;
  justify-content: space-between;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 8px;
  font-size: 11px;
  color: rgb(var(--color-slate-500));
  font-variant-numeric: tabular-nums;
}

.mq-share-selected {
  display: grid;
  gap: 6px;
  padding: 9px 10px;
  border: 1px solid rgb(var(--color-slate-200) / .85);
  border-radius: 9px;
  background: rgb(var(--color-slate-50) / .5);
}
.mq-share-selected-head { font-size: 11px; font-weight: 500; color: rgb(var(--color-slate-600)); }
.mq-share-selected ul { display: grid; gap: 6px; }
.mq-share-selected li {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 8px;
  border: 1px solid rgb(var(--color-slate-200) / .75);
  border-radius: 7px;
  background: rgb(var(--surface-card));
}
.mq-share-item-info { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; min-width: 0; flex: 1 1 auto; }
.mq-share-item-name {
  font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  font-size: 11px;
  color: rgb(var(--color-slate-700));
  overflow-wrap: anywhere;
}
.mq-share-item-size { font-size: 11px; color: rgb(var(--color-slate-500)); font-variant-numeric: tabular-nums; white-space: nowrap; }
.mq-share-remove {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 26px;
  height: 26px;
  flex-shrink: 0;
  border-radius: 6px;
  color: rgb(var(--color-slate-500));
  cursor: pointer;
}
.mq-share-remove:disabled { opacity: .4; cursor: default; }

.mq-compare-kind { display: grid; gap: 5px; }
.mq-compare-kind-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
}

.mq-emby-box {
  border: 1px solid rgb(var(--color-slate-200) / .85);
  border-radius: 9px;
  background: rgb(var(--color-slate-50) / .4);
}
.mq-emby-box summary {
  display: flex;
  align-items: center;
  gap: 6px;
  min-height: 38px;
  padding: 6px 10px;
  font-size: 12px;
  font-weight: 500;
  color: rgb(var(--color-slate-700));
  cursor: pointer;
  list-style: none;
}
.mq-emby-box summary::-webkit-details-marker { display: none; }
.mq-chevron { flex-shrink: 0; transition: transform 150ms ease; }
.mq-emby-box[open] > summary .mq-chevron { transform: rotate(90deg); }
.mq-emby-summary-pill {
  margin-left: auto;
  padding: 1px 7px;
  border-radius: 999px;
  background: rgb(37 99 235 / .1);
  color: #1d4ed8;
  font-size: 11px;
  font-weight: 500;
}
.mq-emby-body {
  display: grid;
  gap: 10px;
  padding: 8px 10px 11px;
  border-top: 1px solid rgb(var(--color-slate-200) / .7);
}
.mq-emby-top { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.mq-checkbox {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  font-size: 12px;
  color: rgb(var(--color-slate-700));
  cursor: pointer;
}
.mq-emby-fields { display: grid; gap: 10px; }
.mq-field { display: grid; gap: 5px; min-width: 0; }
.mq-field-label { font-size: 11px; color: rgb(var(--color-slate-500)); }
.mq-field input {
  width: 100%;
  min-height: 36px;
  padding: 6px 10px;
  border: 1px solid rgb(var(--color-slate-200));
  border-radius: 8px;
  background: rgb(var(--surface-card));
  color: rgb(var(--color-slate-800));
  font-size: 13px;
  font-variant-numeric: tabular-nums;
}
.mq-field input:focus { outline: 1px solid #2563eb; border-color: #2563eb; }
.mq-field-pair { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px; }
.mq-emby-hint { font-size: 11px; color: rgb(var(--color-slate-500)); line-height: 1.6; }

.mq-input-error {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  font-size: 12px;
  line-height: 1.6;
  color: #b91c1c;
}
.mq-input-error svg { flex-shrink: 0; margin-top: 2px; }

.mq-run-row { display: flex; justify-content: flex-end; }
.mq-run-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  min-height: 36px;
  padding: 7px 14px;
  border-radius: 8px;
  background: #2563eb;
  color: #fff;
  font-size: 12px;
  font-weight: 500;
  cursor: pointer;
}
.mq-run-btn:disabled { opacity: .45; cursor: default; }

.mq-results {
  display: grid;
  gap: 12px;
  padding: 13px 14px;
  align-content: start;
}
.mq-result-status { font-size: 12px; color: rgb(var(--color-slate-500)); padding: 14px 4px; }
.mq-result-meta {
  display: flex;
  justify-content: space-between;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  font-size: 11px;
  color: rgb(var(--color-slate-500));
}
.mq-result-meta-left { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; }
.mq-result-alert {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 10px 11px;
  border: 1px solid;
  border-radius: 9px;
  font-size: 12px;
  line-height: 1.65;
  overflow-wrap: anywhere;
}
.mq-stale-banner { align-items: center; }
.mq-stale-action { margin-left: auto; min-height: 24px; white-space: nowrap; }
.mq-result-alert svg { flex-shrink: 0; margin-top: 2px; }
.mq-stale-banner svg { margin-top: 0; }
.mq-result-alert strong { display: block; font-size: 12px; font-weight: 600; }
.mq-alert-info { color: #1d4ed8; background: rgb(37 99 235 / .05); border-color: rgb(37 99 235 / .2); }
.mq-alert-neutral { color: rgb(var(--color-slate-600)); background: rgb(var(--color-slate-100) / .7); border-color: rgb(var(--color-slate-200)); }
.mq-alert-warning { color: #92400e; background: rgb(245 158 11 / .08); border-color: rgb(245 158 11 / .28); }
.mq-alert-error { color: #b91c1c; background: rgb(220 38 38 / .05); border-color: rgb(220 38 38 / .2); }

.mq-winner-banner {
  display: grid;
  gap: 6px;
  padding: 11px 12px;
  border: 1px solid rgb(37 99 235 / .38);
  border-radius: 10px;
  background: rgb(37 99 235 / .05);
}
.mq-winner-header {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  color: #1d4ed8;
}
.mq-winner-header h3 { font-size: 12px; font-weight: 700; }
.mq-winner-score {
  margin-left: auto;
  font-size: 15px;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
}
.mq-winner-reason { font-size: 11px; color: rgb(var(--color-slate-600)); }

.mq-empty {
  min-height: 168px;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  text-align: center;
  padding: 16px;
  color: rgb(var(--color-slate-400));
  font-size: 12px;
  line-height: 1.7;
}
.mq-empty-compact { min-height: 112px; }
.mq-empty > span { font-size: 11px; }

.mq-slot-sections { display: grid; gap: 10px; }
.mq-slot-section {
  border: 1px solid rgb(var(--color-slate-200) / .8);
  border-radius: 10px;
  overflow: hidden;
  background: rgb(var(--color-slate-50) / .3);
}
.mq-slot-section.is-slot-disabled, .mq-slot-section.is-slot-skipped { opacity: .72; }
.mq-slot-section.is-slot-fallback { border-style: dashed; }
.mq-slot-section-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  padding: 8px 11px;
  border-bottom: 1px solid rgb(var(--color-slate-200) / .7);
  background: rgb(var(--color-slate-50) / .65);
}
.mq-slot-title { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; font-size: 12px; font-weight: 500; color: rgb(var(--color-slate-700)); }
.mq-slot-pill { padding: 1px 6px; border-radius: 5px; font-size: 11px; font-weight: 700; }
.mq-slot-dv { background: rgb(124 58 237 / .12); color: #6d28d9; }
.mq-slot-hdr { background: rgb(217 119 6 / .12); color: #b45309; }
.mq-slot-sdr { background: rgb(var(--color-slate-200) / .75); color: rgb(var(--color-slate-700)); }
.mq-slot-custom { background: rgb(37 99 235 / .12); color: #1d4ed8; }
.mq-slot-fallback { background: rgb(14 165 233 / .14); color: #0369a1; }
.mq-slot-count { font-size: 11px; color: rgb(var(--color-slate-500)); font-variant-numeric: tabular-nums; }
.mq-slot-metric {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  padding: 7px 11px;
  font-size: 11px;
  line-height: 1.55;
  border-bottom: 1px solid rgb(var(--color-slate-200) / .65);
}
.mq-slot-metric-text { display: grid; gap: 2px; min-width: 0; flex: 1 1 200px; }
.mq-slot-metric-detail { opacity: .88; }
.mq-slot-scope-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-height: 28px;
  padding: 4px 10px;
  border: 1px solid currentColor;
  border-radius: 7px;
  background: rgb(var(--surface-card) / .75);
  color: inherit;
  font-size: 11px;
  font-weight: 600;
  white-space: nowrap;
  cursor: pointer;
}
.mq-slot-scope-btn:focus-visible { outline: 2px solid rgb(var(--focus)); outline-offset: 2px; }
.mq-metric-applied { color: #1d4ed8; background: rgb(37 99 235 / .05); }
.mq-metric-muted { color: rgb(var(--color-slate-500)); background: rgb(var(--color-slate-100) / .5); }
.mq-metric-warning { color: #92400e; background: rgb(245 158 11 / .08); }
.mq-slot-empty { padding: 10px 11px; font-size: 11px; color: rgb(var(--color-slate-400)); }

.mq-candidate-list { display: grid; gap: 8px; padding: 9px; }
.mq-candidate-card {
  display: grid;
  gap: 6px;
  padding: 9px 10px;
  border: 1px solid rgb(var(--color-slate-200) / .8);
  border-radius: 8px;
  background: rgb(var(--surface-card));
}
.mq-candidate-card.is-recommended {
  border-color: rgb(37 99 235 / .35);
  background: rgb(37 99 235 / .03);
}
.mq-candidate-card.is-protected {
  border-color: rgb(16 185 129 / .38);
  background: rgb(16 185 129 / .04);
}
.mq-candidate-card.is-unclassified {
  border-color: rgb(245 158 11 / .35);
  background: rgb(245 158 11 / .04);
}
.mq-cand-top { display: flex; justify-content: space-between; align-items: center; gap: 8px; }
.mq-cand-badges { display: flex; align-items: center; flex-wrap: wrap; gap: 5px; min-width: 0; }
.mq-rank { font-size: 11px; font-weight: 700; color: rgb(var(--color-slate-600)); font-variant-numeric: tabular-nums; }
.mq-badge {
  display: inline-flex;
  align-items: center;
  padding: 1px 6px;
  border-radius: 5px;
  font-size: 10px;
  font-weight: 600;
  line-height: 1.5;
}
.mq-badge-rec, .mq-ret-status-selected, .mq-slot-status-selected { background: rgb(37 99 235 / .12); color: #1d4ed8; }
.mq-badge-mode { background: rgb(var(--color-slate-200) / .7); color: rgb(var(--color-slate-700)); }
.mq-badge-fallback, .mq-ret-status-fallback { background: rgb(14 165 233 / .14); color: #0369a1; }
.mq-badge-extra, .mq-ret-status-muted, .mq-slot-status-muted { background: rgb(var(--color-slate-200) / .65); color: rgb(var(--color-slate-600)); }
.mq-slot-status-disabled, .mq-slot-status-skipped { background: rgb(var(--color-slate-200) / .55); color: rgb(var(--color-slate-500)); }
.mq-badge-emby, .mq-ret-status-protected { background: rgb(16 185 129 / .14); color: #047857; }
.mq-badge-share { background: rgb(37 99 235 / .1); color: #1d4ed8; }
.mq-badge-source { background: rgb(var(--color-slate-200) / .55); color: rgb(var(--color-slate-600)); font-weight: 500; }
.mq-badge-conflict { background: rgb(245 158 11 / .16); color: #b45309; }
.mq-badge-inferred, .mq-ret-status-pending, .mq-slot-status-warning { background: rgb(245 158 11 / .16); color: #92400e; }
.mq-badge-inferred-ranked { background: rgb(14 165 233 / .14); color: #0369a1; }
.mq-badge-unclassified, .mq-ret-status-excluded { background: rgb(220 38 38 / .1); color: #b91c1c; }

.mq-cand-score { display: inline-flex; align-items: baseline; gap: 4px; font-size: 14px; font-weight: 700; color: rgb(var(--color-slate-800)); font-variant-numeric: tabular-nums; white-space: nowrap; }
.mq-score-ref { font-size: 10px; font-weight: 500; color: rgb(var(--color-slate-500)); }
.mq-cand-name {
  font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  font-size: 11px;
  line-height: 1.65;
  color: rgb(var(--color-slate-700));
  overflow-wrap: anywhere;
}
.mq-cand-reason {
  font-size: 11px;
  line-height: 1.55;
  color: rgb(var(--color-slate-600));
}
.mq-cand-facts {
  font-size: 11px;
  line-height: 1.5;
  color: rgb(var(--color-slate-500));
  font-variant-numeric: tabular-nums;
}

.mq-protected-section {
  border: 1px solid rgb(16 185 129 / .35);
  border-radius: 10px;
  overflow: hidden;
  background: rgb(16 185 129 / .04);
}
.mq-protected-header {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 8px;
  padding: 9px 11px;
  border-bottom: 1px solid rgb(16 185 129 / .22);
  background: rgb(16 185 129 / .08);
  color: #047857;
}
.mq-protected-title { display: flex; align-items: flex-start; gap: 7px; }
.mq-protected-title svg { flex-shrink: 0; margin-top: 2px; }
.mq-protected-header h3 { font-size: 12px; font-weight: 600; }
.mq-protected-header p { margin-top: 2px; font-size: 11px; opacity: .9; line-height: 1.5; }

.mq-excluded-section {
  border: 1px solid rgb(var(--color-slate-200) / .85);
  border-radius: 10px;
  overflow: hidden;
  background: rgb(var(--color-slate-50) / .35);
}
.mq-excluded-header {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 8px;
  padding: 9px 11px;
  border-bottom: 1px solid rgb(var(--color-slate-200) / .7);
  background: rgb(var(--color-slate-100) / .55);
}
.mq-excluded-header h3 { font-size: 12px; font-weight: 600; color: rgb(var(--color-slate-700)); }
.mq-excluded-header p { margin-top: 2px; font-size: 11px; color: rgb(var(--color-slate-500)); line-height: 1.5; }

.mq-unclassified {
  border: 1px solid rgb(245 158 11 / .35);
  border-radius: 10px;
  overflow: hidden;
  background: rgb(245 158 11 / .04);
}
.mq-unclassified-header {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 8px;
  padding: 9px 11px;
  border-bottom: 1px solid rgb(245 158 11 / .25);
  background: rgb(245 158 11 / .08);
}
.mq-unclassified-header h3 { font-size: 12px; font-weight: 600; color: #92400e; }
.mq-unclassified-header p { margin-top: 2px; font-size: 11px; color: #a16207; line-height: 1.5; }
.mq-unclassified-reason { font-size: 11px; color: #92400e; line-height: 1.55; }

.dark .mq-preview { border-color: rgb(var(--color-slate-700) / .7); background: rgb(var(--color-slate-900) / .62); }
.dark .mq-preview-header { border-color: rgb(var(--color-slate-700) / .7); background: rgb(var(--color-slate-950) / .3); }
.dark .mq-preview-header h2, .dark .mq-cand-score, .dark .mq-excluded-header h3 { color: rgb(var(--color-slate-100)); }
.dark .mq-preview-header p, .dark .mq-input-meta, .dark .mq-field-label, .dark .mq-emby-hint, .dark .mq-result-meta, .dark .mq-slot-count, .dark .mq-cand-facts, .dark .mq-share-item-size, .dark .mq-share-selected-head, .dark .mq-excluded-header p { color: rgb(var(--color-slate-400)); }
.dark .mq-input-block { border-color: rgb(var(--color-slate-700) / .7); }
.dark .mq-input-label-row > label, .dark .mq-emby-box summary, .dark .mq-checkbox, .dark .mq-slot-title, .dark .mq-cand-name, .dark .mq-share-item-name, .dark .mq-cand-reason, .dark .mq-winner-reason { color: rgb(var(--color-slate-200)); }
.dark .mq-input-block textarea, .dark .mq-field input { border-color: rgb(var(--color-slate-700)); background: rgb(var(--color-slate-950) / .35); color: rgb(var(--color-slate-100)); }
.dark .mq-share-trigger { border-color: rgb(96 165 250 / .35); background: rgb(37 99 235 / .14); color: #93c5fd; }
.dark .mq-share-selected, .dark .mq-emby-box, .dark .mq-slot-section, .dark .mq-excluded-section { border-color: rgb(var(--color-slate-700) / .7); background: rgb(var(--color-slate-950) / .25); }
.dark .mq-share-selected li { border-color: rgb(var(--color-slate-700) / .65); background: rgb(var(--color-slate-900) / .75); }
.dark .mq-share-remove { color: rgb(var(--color-slate-400)); }
.dark .mq-emby-body, .dark .mq-slot-section-header, .dark .mq-slot-metric, .dark .mq-excluded-header { border-color: rgb(var(--color-slate-700) / .65); }
.dark .mq-slot-section-header, .dark .mq-excluded-header { background: rgb(var(--color-slate-950) / .4); }
.dark .mq-winner-banner { border-color: rgb(96 165 250 / .45); background: rgb(37 99 235 / .12); }
.dark .mq-winner-header { color: #93c5fd; }
.dark .mq-metric-applied { color: #93c5fd; background: rgb(37 99 235 / .12); }
.dark .mq-metric-muted { color: rgb(var(--color-slate-400)); background: rgb(var(--color-slate-800) / .45); }
.dark .mq-metric-warning { color: #fcd34d; background: rgb(245 158 11 / .12); }
.dark .mq-slot-scope-btn { background: rgb(var(--color-slate-900) / .65); }
.dark .mq-candidate-card { border-color: rgb(var(--color-slate-700) / .7); background: rgb(var(--color-slate-900) / .75); }
.dark .mq-candidate-card.is-recommended { border-color: rgb(96 165 250 / .4); background: rgb(37 99 235 / .1); }
.dark .mq-candidate-card.is-protected { border-color: rgb(52 211 153 / .4); background: rgb(16 185 129 / .1); }
.dark .mq-protected-header { color: #6ee7b7; background: rgb(16 185 129 / .14); border-color: rgb(16 185 129 / .28); }
.dark .mq-link { color: #93c5fd; }
.dark .mq-emby-summary-pill, .dark .mq-badge-rec, .dark .mq-badge-share, .dark .mq-ret-status-selected, .dark .mq-slot-status-selected, .dark .mq-slot-custom { background: rgb(96 165 250 / .16); color: #93c5fd; }
.dark .mq-badge-extra, .dark .mq-badge-source, .dark .mq-badge-mode, .dark .mq-ret-status-muted, .dark .mq-slot-status-muted, .dark .mq-slot-status-disabled, .dark .mq-slot-status-skipped { background: rgb(var(--color-slate-800)); color: rgb(var(--color-slate-300)); }
.dark .mq-badge-emby, .dark .mq-ret-status-protected { background: rgb(16 185 129 / .18); color: #6ee7b7; }
.dark .mq-badge-inferred-ranked, .dark .mq-badge-fallback, .dark .mq-ret-status-fallback, .dark .mq-slot-fallback { background: rgb(56 189 248 / .16); color: #7dd3fc; }
.dark .mq-score-ref { color: rgb(var(--color-slate-400)); }
.dark .mq-slot-dv { background: rgb(167 139 250 / .16); color: #c4b5fd; }
.dark .mq-slot-hdr { background: rgb(251 191 36 / .16); color: #fcd34d; }
.dark .mq-slot-sdr { background: rgb(var(--color-slate-800)); color: rgb(var(--color-slate-300)); }
.dark .mq-alert-info { color: #93c5fd; background: rgb(37 99 235 / .12); border-color: rgb(59 130 246 / .3); }
.dark .mq-alert-neutral { color: rgb(var(--color-slate-300)); background: rgb(var(--color-slate-800) / .5); border-color: rgb(var(--color-slate-700)); }
.dark .mq-alert-warning, .dark .mq-unclassified-header h3, .dark .mq-unclassified-header p, .dark .mq-unclassified-reason, .dark .mq-badge-conflict, .dark .mq-badge-inferred, .dark .mq-ret-status-pending, .dark .mq-slot-status-warning { color: #fcd34d; }
.dark .mq-alert-error, .dark .mq-input-error, .dark .mq-badge-unclassified, .dark .mq-ret-status-excluded { color: #fca5a5; }
.dark .mq-rank { color: rgb(var(--color-slate-300)); }

@media (hover: hover) {
  .mq-share-remove:not(:disabled):hover { background: rgb(var(--surface-hover)); }
}

@media (max-width: 639px) {
  .mq-preview-header, .mq-input-block, .mq-results { padding-inline: 11px; }
  .mq-input-block textarea, .mq-field input { font-size: 16px; }
  .mq-run-btn { width: 100%; min-height: 42px; }
  .mq-link { min-height: 36px; }
  .mq-share-trigger { min-height: 38px; padding-inline: 11px; }
  .mq-share-remove { width: 34px; height: 34px; }
  .mq-emby-box summary { min-height: 44px; }
  .mq-slot-scope-btn { min-height: 36px; padding-inline: 12px; }
}
@media (prefers-reduced-motion: reduce) {
  .mq-chevron { transition: none; }
}
</style>
