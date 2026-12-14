<script setup lang="ts">
import { computed } from 'vue'
import { RouterLink } from 'vue-router'
import {
  IconAlertTriangle,
  IconArrowLeft,
  IconExternalLink,
  IconInfoCircle,
  IconLoader2,
  IconRefresh,
  IconSearch,
} from '@tabler/icons-vue'
import SegmentedControl from './SegmentedControl.vue'
import type { EpisodeFillController } from '../composables/useEpisodeFill'
import type { EpisodeFillPlannedEpisode, EpisodeFillStrategy } from '../types/episodeFill'
import {
  episodeKey,
  formatByteSize,
  formatEpisodeCode,
  groupPlannedEpisodesBySeason,
  groupUncoveredEpisodesBySeason,
} from '../utils/episodeFill'

const props = defineProps<{
  controller: EpisodeFillController
}>()

const emit = defineEmits<{
  refresh: []
  settings: []
}>()

const strategyOptions = [
  { value: 'season_consistency' as const, label: '同季一致', title: '优先凑齐同季同一版本组，再用质量策略决胜' },
  { value: 'quality_first' as const, label: '质量优先', title: '每集优先选择质量策略得分最高的版本' },
]

const plan = computed(() => props.controller.plan.value)
const seasonGroups = computed(() =>
  groupPlannedEpisodesBySeason(plan.value?.episodes || []).map(group => {
    const reasons = [...new Set(group.episodes.map(item => item.reason).filter(Boolean))]
    // 整季共用同一条入选理由时提炼到季表头，避免每行机械重复同一段文案。
    return {
      ...group,
      sharedReason: reasons.length === 1 ? reasons[0]! : '',
    }
  }),
)
const uncoveredGroups = computed(() => groupUncoveredEpisodesBySeason(plan.value?.uncovered || []))
const probeCandidates = computed(() => plan.value?.probeCandidates || [])
const selectedCount = computed(() => props.controller.selectedEpisodes.value.length)
const totalPlannedCount = computed(() => plan.value?.episodes.length || 0)
const isShareSource = computed(() => props.controller.source === 'share115')

function isEpisodeSelected(season: number, episode: number) {
  return props.controller.selectedKeys.value.has(episodeKey(season, episode))
}

function seasonSelectedCount(season: number) {
  const group = seasonGroups.value.find(item => item.season === season)
  if (!group) return 0
  return group.episodes.reduce((sum, item) => sum + Number(isEpisodeSelected(item.season, item.episode)), 0)
}

function isSeasonChecked(season: number) {
  const group = seasonGroups.value.find(item => item.season === season)
  return !!group && group.episodes.length > 0 && seasonSelectedCount(season) === group.episodes.length
}

function isSeasonPartial(season: number) {
  const group = seasonGroups.value.find(item => item.season === season)
  if (!group) return false
  const count = seasonSelectedCount(season)
  return count > 0 && count < group.episodes.length
}

function handleStrategyChange(value: string) {
  props.controller.setStrategy(value as EpisodeFillStrategy)
}

function onRowClick(event: MouseEvent, item: EpisodeFillPlannedEpisode) {
  if (props.controller.applying.value || props.controller.pendingApply.value) return
  if ((event.target as Element).closest('input, label, button, a')) return
  props.controller.toggleEpisode(item.season, item.episode)
}
</script>

<template>
  <section class="ef-view" aria-label="一键补缺集视图">
    <header class="ef-toolbar">
      <div class="ef-nav">
        <button
          type="button"
          class="ef-back-btn"
          :disabled="controller.applying.value || controller.probing.value"
          @click="controller.closePreview()"
        >
          <IconArrowLeft :size="15" aria-hidden="true" />
          <span>{{ isShareSource ? '返回分享列表' : '返回全部文件' }}</span>
        </button>
        <div v-if="plan" class="ef-summary-inline">
          <span>可补 <strong>{{ selectedCount }}</strong> / {{ plan.summary.missingTotal }} 集</span>
          <span v-if="isShareSource && plan.shareMode === 'reshare'">
            · {{ plan.summary.batchCount <= 1 ? '聚合为 1 个长期分享' : `聚合再分享（${plan.summary.batchCount} 批）` }}
          </span>
          <span v-else-if="plan.summary.batchCount > 1">· 分 {{ plan.summary.batchCount }} 批</span>
          <span v-if="plan.summary.inFlightCount">· {{ plan.summary.inFlightCount }} 集补缺中</span>
          <span v-if="plan.summary.probeRequestsUsed">· 本次探测 {{ plan.summary.probeRequestsUsed }} 次 115</span>
        </div>
      </div>

      <div class="ef-controls">
        <SegmentedControl
          :model-value="controller.strategy.value"
          :options="strategyOptions"
          label="补缺选片策略"
          density="compact"
          appearance="subtle"
          :disabled="controller.applying.value || controller.probing.value"
          @update:model-value="handleStrategyChange"
        />
        <button
          type="button"
          class="ef-refresh-btn"
          aria-label="重新试算补缺方案"
          title="重新试算"
          :disabled="controller.planning.value || controller.probing.value || controller.applying.value"
          @click="emit('refresh')"
        >
          <IconRefresh :size="15" :class="{ 'ef-spin': controller.planning.value }" aria-hidden="true" />
        </button>
      </div>
    </header>

    <slot name="targets" />

    <div v-if="controller.planning.value && !plan" role="status" class="ef-loading">
      <IconLoader2 :size="16" class="ef-spin" aria-hidden="true" />
      <span>正在核对剧集缺口并按质量策略匹配唯一版本…</span>
    </div>

    <div v-else-if="controller.planError.value" role="alert" class="ef-banner is-error">
      <IconAlertTriangle :size="15" aria-hidden="true" />
      <span>{{ controller.planError.value }}</span>
      <button type="button" class="ef-inline-action" :disabled="controller.planning.value" @click="emit('refresh')">重试</button>
    </div>

    <template v-else-if="plan">
      <p v-if="plan.searchIncomplete" role="status" class="ef-hint">
        <IconInfoCircle :size="14" aria-hidden="true" />
        <span>当前仅基于已加载的{{ isShareSource ? ' 115 分享' : ' ED2K 文件' }}试算，可返回继续加载更多频道或清单。</span>
      </p>

      <p v-if="plan.probeNotice" role="status" class="ef-hint">
        <IconInfoCircle :size="14" aria-hidden="true" />
        <span>{{ plan.probeNotice }}</span>
      </p>

      <div v-if="isShareSource && probeCandidates.length" class="ef-probe-card" :class="{ 'is-recommended': !!plan.probeRecommendation }">
        <div class="ef-probe-head">
          <div class="ef-probe-copy">
            <strong>{{ plan.probeRecommendation ? '建议先探测疑似整季合集以减少 115 请求' : `发现 ${probeCandidates.length} 条未标集数 / 疑似合集分享` }}</strong>
            <span>{{ plan.probeRecommendation || '默认未请求 115；点击可按预算串行探测最多 3 条（同分享探过一次即在内存复用）' }}</span>
          </div>
          <button
            type="button"
            class="ef-probe-btn"
            :disabled="controller.busy.value"
            @click="controller.probePending()"
          >
            <IconLoader2 v-if="controller.probing.value && !controller.probingID.value" :size="14" class="ef-spin" aria-hidden="true" />
            <IconSearch v-else :size="14" aria-hidden="true" />
            <span>{{ controller.probing.value && !controller.probingID.value ? '探测中…' : `探测疑似合集（最多 ${Math.min(probeCandidates.length, 3)} 条）` }}</span>
          </button>
        </div>
        <details class="ef-probe-details">
          <summary>查看待探测列表（{{ probeCandidates.length }}）</summary>
          <ul class="ef-probe-list">
            <li v-for="item in probeCandidates" :key="item.id">
              <div class="ef-probe-item-main">
                <span class="ef-probe-item-title" :title="item.title">{{ item.title || item.shareUrl }}</span>
                <span class="ef-probe-item-meta">
                  <template v-if="item.specs?.length">{{ item.specs.join(' · ') }}</template>
                  <template v-if="item.size">{{ item.specs?.length ? ' · ' : '' }}{{ item.size }}</template>
                  <template v-if="item.reason"> · {{ item.reason }}</template>
                </span>
              </div>
              <button
                type="button"
                class="ef-probe-single-btn"
                :disabled="controller.busy.value"
                @click="controller.probePending([item.id])"
              >
                <IconLoader2 v-if="controller.probing.value && controller.probingID.value === item.id" :size="13" class="ef-spin" aria-hidden="true" />
                <span>{{ controller.probing.value && controller.probingID.value === item.id ? '探测中' : '仅探此条' }}</span>
              </button>
            </li>
          </ul>
        </details>
      </div>

      <div v-if="!plan.readiness.ready" role="status" class="ef-banner is-warning">
        <IconAlertTriangle :size="15" aria-hidden="true" />
        <div class="ef-readiness-body">
          <p v-if="controller.canSubmitShareForSelection.value">
            <strong>单集可直接生成分享 STRM：</strong>{{ plan.readiness.setupMessage }}（多集批量转分享需先完成配置）
          </p>
          <p v-else>
            <strong>分享 STRM 暂未就绪：</strong>{{ plan.readiness.setupMessage || '请先完成前置配置' }}（仍可使用底栏{{ isShareSource ? ' 115 转存' : '云下载或 ED2K STRM' }}）
          </p>
          <div v-if="plan.readiness.issues.length" class="ef-issue-links">
            <RouterLink
              v-for="issue in plan.readiness.issues.filter(item => item.settingsRoute)"
              :key="`${issue.code}-${issue.field}`"
              :to="issue.settingsRoute"
              class="ef-settings-link"
              @click="emit('settings')"
            >
              <span>{{ issue.message }}</span>
              <IconExternalLink :size="12" aria-hidden="true" />
            </RouterLink>
          </div>
        </div>
      </div>

      <div v-if="controller.applyError.value" role="alert" class="ef-banner" :class="controller.pendingApply.value ? 'is-warning' : 'is-error'">
        <IconAlertTriangle :size="15" aria-hidden="true" />
        <span>{{ controller.applyError.value }}</span>
        <button
          v-if="controller.applyNeedsReplan.value"
          type="button"
          class="ef-inline-action"
          :disabled="controller.planning.value"
          @click="emit('refresh')"
        >
          重新试算
        </button>
      </div>

      <div v-if="!totalPlannedCount" class="ef-empty">
        <p v-if="!plan.summary.missingTotal">当前剧集已无待补的已播正季缺集。</p>
        <p v-else-if="isShareSource && probeCandidates.length">尚未通过标题直接命中缺集，可点击上方「探测疑似合集」按预算查看未标集数分享。</p>
        <p v-else>已加载的{{ isShareSource ? ' 115 分享' : ' ED2K 文件' }}中没有可直接匹配缺集的明确单集，可返回继续读取清单或调整筛选后重试。</p>
      </div>

      <div v-else class="ef-seasons">
        <div v-for="group in seasonGroups" :key="group.season" class="ef-season-card">
          <div class="ef-season-head">
            <label class="ef-season-check">
              <span class="ef-check-box">
                <input
                  type="checkbox"
                  :checked="isSeasonChecked(group.season)"
                  :indeterminate.prop="isSeasonPartial(group.season)"
                  :disabled="controller.applying.value || !!controller.pendingApply.value"
                  :aria-label="`选择第 ${group.season} 季补缺集`"
                  @change="controller.toggleSeason(group.season)"
                />
              </span>
              <strong>第 {{ group.season }} 季</strong>
              <span class="ef-season-range">第 {{ group.rangeLabel }} 集</span>
            </label>
            <div class="ef-season-meta">
              <span v-if="group.sharedReason" class="ef-season-reason">{{ group.sharedReason }}</span>
              <span class="ef-season-count">已选 {{ seasonSelectedCount(group.season) }} / {{ group.episodes.length }}</span>
            </div>
          </div>
          <ul class="ef-episode-list">
            <li
              v-for="item in group.episodes"
              :key="`${item.season}:${item.episode}`"
              class="ef-episode-row"
              :class="{ 'is-unchecked': !isEpisodeSelected(item.season, item.episode), 'is-disabled': controller.applying.value || !!controller.pendingApply.value }"
              @click="onRowClick($event, item)"
            >
              <label class="ef-row-check" @click.stop>
                <input
                  type="checkbox"
                  :checked="isEpisodeSelected(item.season, item.episode)"
                  :disabled="controller.applying.value || !!controller.pendingApply.value"
                  :aria-label="`勾选 ${formatEpisodeCode(item.season, item.episode)}`"
                  @change="controller.toggleEpisode(item.season, item.episode)"
                />
              </label>
              <div class="ef-ep-main" :title="item.fileName">
                <div class="ef-ep-headline">
                  <strong class="ef-ep-code">{{ formatEpisodeCode(item.season, item.episode) }}</strong>
                  <span v-if="item.qualityLabel || item.version" class="ef-ep-specs">{{ item.qualityLabel || item.version }}</span>
                  <span v-if="item.evidence === 'declared'" class="ef-evidence-tag">提交时核验</span>
                  <span v-else-if="item.evidence === 'snapshot'" class="ef-evidence-tag is-verified">已核验</span>
                  <span v-if="item.ownership === 'own'" class="ef-evidence-tag is-verified">自有直出</span>
                </div>
                <p class="ef-ep-secondary">
                  <span class="ef-ep-filename">{{ item.fileName }}</span>
                  <span v-if="isShareSource && item.transferSupported === false" class="ef-ep-note">子目录单集，仅支持分享 STRM</span>
                  <span v-if="item.reason && item.reason !== group.sharedReason" class="ef-ep-reason">{{ item.reason }}</span>
                </p>
              </div>
              <span v-if="item.size" class="ef-ep-size">{{ formatByteSize(item.size) }}</span>
            </li>
          </ul>
        </div>
      </div>

      <div v-if="plan.skipped.length || uncoveredGroups.length" class="ef-details-stack">
        <details v-if="plan.skipped.length" class="ef-details">
          <summary>以下 {{ plan.skipped.length }} 项缺集候选已跳过（冲突 / 重名 / 在途）</summary>
          <ul class="ef-skip-list">
            <li v-for="(item, idx) in plan.skipped" :key="`${item.candidateId}-${item.code}-${idx}`">
              <span v-if="item.season > 0 && item.episode > 0" class="ef-skip-code">{{ formatEpisodeCode(item.season, item.episode) }}</span>
              <span class="ef-skip-name" :title="item.fileName">{{ item.fileName || item.candidateId }}</span>
              <span class="ef-skip-reason">{{ item.reason }}</span>
            </li>
          </ul>
        </details>

        <details v-if="uncoveredGroups.length" class="ef-details">
          <summary>暂未找到资源的缺集（{{ plan.uncovered.length }} 集）</summary>
          <ul class="ef-uncovered-list">
            <li v-for="group in uncoveredGroups" :key="group.season">
              <strong>第 {{ group.season }} 季</strong>
              <span>第 {{ group.rangeLabel }} 集</span>
            </li>
          </ul>
        </details>
      </div>
    </template>
  </section>
</template>

<style scoped>
.ef-view {
  --ef-seg-indicator: var(--ed-seg-indicator, rgb(255 255 255 / 92%));
  --ef-seg-shadow: var(--ed-seg-shadow, 0 1px 3px rgb(15 23 42 / 10%), 0 0 0 1px rgb(15 23 42 / 4%));
  display: grid;
  gap: 8px;
  min-width: 0;
  color: var(--search-dialog-text);
  font-size: 12px;
}
.dark .ef-view {
  --ef-seg-indicator: var(--ed-seg-indicator, rgb(255 255 255 / 14%));
  --ef-seg-shadow: var(--ed-seg-shadow, inset 0 0 0 1px rgb(255 255 255 / 12%));
}
.ef-toolbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 6px 10px;
}
.ef-nav {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px 10px;
  min-width: 0;
}
.ef-back-btn {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-height: 36px;
  padding: 6px 13px;
  border-radius: 999px;
  background: var(--search-dialog-secondary-background);
  color: var(--search-dialog-text);
  font-size: 12px;
  font-weight: 500;
  white-space: nowrap;
  transition: background-color .15s ease;
}
.ef-back-btn:disabled { opacity: .45; cursor: default; }
.ef-summary-inline {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 4px 6px;
  color: var(--search-dialog-muted);
  font-variant-numeric: tabular-nums;
}
.ef-summary-inline strong { color: var(--search-dialog-text); font-weight: 600; }
.ef-controls {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  margin-left: auto;
}
/* 对齐 ED2KFileList 工具栏分段器：内外统一圆胶囊，消除圆底槽套方滑块。 */
.ef-controls > :deep(.segmented-control) {
  padding: 3px;
  border-radius: 999px;
  background: var(--search-dialog-secondary-background);
  box-shadow: none;
}
.ef-view .ef-controls > :deep(.segmented-control-subtle .segmented-control-indicator) {
  border-radius: 999px;
  background: var(--ef-seg-indicator);
  box-shadow: var(--ef-seg-shadow);
}
.ef-view .ef-controls > :deep(.segmented-control-subtle .segmented-control-option) {
  min-height: 30px;
  border-radius: 999px;
  padding: 4px 12px;
}
.ef-view .ef-controls > :deep(.segmented-control-subtle .segmented-control-option[aria-pressed="true"]) {
  color: var(--search-dialog-text);
}
.ef-refresh-btn {
  display: grid;
  place-items: center;
  width: 36px;
  height: 36px;
  border-radius: 999px;
  background: var(--search-dialog-secondary-background);
  color: var(--search-dialog-muted);
  transition: background-color .15s ease;
}
.ef-refresh-btn:disabled { opacity: .45; cursor: default; }
.ef-loading {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 18px 8px;
  color: var(--search-dialog-muted);
}
.ef-hint {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 0 2px;
  font-size: 11px;
  line-height: 1.5;
  color: var(--search-dialog-muted);
}
.ef-hint > svg { flex: none; opacity: .85; }
.ef-probe-card {
  display: grid;
  gap: 8px;
  padding: 10px 12px;
  border: 1px solid var(--search-dialog-card-border);
  border-radius: 12px;
  background: var(--search-dialog-card);
}
.ef-probe-card.is-recommended {
  border-color: color-mix(in srgb, var(--search-dialog-primary) 34%, var(--search-dialog-card-border));
}
.ef-probe-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px 12px;
}
.ef-probe-copy { display: grid; gap: 2px; min-width: 0; flex: 1; }
.ef-probe-copy strong { font-size: 12px; font-weight: 600; color: var(--search-dialog-text); }
.ef-probe-copy span { font-size: 11px; color: var(--search-dialog-muted); }
.ef-probe-btn {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-height: 32px;
  padding: 5px 12px;
  border-radius: 999px;
  background: var(--search-dialog-action-background);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--search-dialog-primary) 24%, transparent);
  color: var(--search-dialog-primary);
  font-size: 12px;
  font-weight: 600;
  white-space: nowrap;
  transition: background-color .15s ease;
}
.ef-probe-btn:disabled { opacity: .45; cursor: default; }
.ef-probe-details { font-size: 11px; }
.ef-probe-details summary { cursor: pointer; color: var(--search-dialog-muted); font-weight: 500; }
.ef-probe-list { display: grid; gap: 6px; margin-top: 8px; }
.ef-probe-list li {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding-top: 6px;
  border-top: 1px solid var(--search-dialog-card-border);
}
.ef-probe-item-main { display: grid; gap: 2px; min-width: 0; flex: 1; }
.ef-probe-item-title { color: var(--search-dialog-text); font-weight: 500; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ef-probe-item-meta { color: var(--search-dialog-muted); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ef-probe-single-btn {
  display: inline-flex;
  flex: none;
  align-items: center;
  gap: 4px;
  min-height: 28px;
  padding: 3px 10px;
  border-radius: 999px;
  background: var(--search-dialog-secondary-background);
  color: var(--search-dialog-text);
  font-size: 11px;
  font-weight: 500;
  white-space: nowrap;
}
.ef-probe-single-btn:disabled { opacity: .45; cursor: default; }
.ef-evidence-tag {
  flex: none;
  padding: 1px 7px;
  border-radius: 999px;
  background: var(--search-dialog-secondary-background);
  color: var(--search-dialog-muted);
  font-size: 10px;
  font-weight: 600;
  white-space: nowrap;
}
.ef-evidence-tag.is-verified {
  background: var(--search-dialog-action-background);
  color: var(--search-dialog-primary);
}
.ef-ep-note {
  flex: none;
  color: #b45309;
  white-space: nowrap;
}
.dark .ef-ep-note { color: #fcd34d; }
.ef-banner {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 8px 10px;
  border-radius: 10px;
  line-height: 1.5;
}
.ef-banner > svg { flex: none; margin-top: 2px; }
.ef-banner.is-warning {
  background: rgb(217 119 6 / 12%);
  color: #92400e;
}
.dark .ef-banner.is-warning {
  background: rgb(217 119 6 / 18%);
  color: #fcd34d;
}
.ef-banner.is-error {
  background: rgb(239 68 68 / 10%);
  color: #b91c1c;
}
.dark .ef-banner.is-error {
  background: rgb(239 68 68 / 18%);
  color: #fca5a5;
}
.ef-readiness-body { display: grid; gap: 4px; min-width: 0; flex: 1; }
.ef-issue-links { display: flex; flex-wrap: wrap; gap: 4px 12px; }
.ef-settings-link, .ef-inline-action {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  font-weight: 600;
  color: inherit;
  text-decoration: underline;
  text-underline-offset: 2px;
  white-space: nowrap;
}
.ef-inline-action { margin-left: auto; }
.ef-empty {
  padding: 24px 12px;
  border: 1px solid var(--search-dialog-card-border);
  border-radius: 12px;
  background: var(--search-dialog-card);
  text-align: center;
  color: var(--search-dialog-muted);
}
.ef-seasons {
  display: grid;
  gap: 10px;
}
.ef-season-card {
  border: 1px solid var(--search-dialog-card-border);
  border-radius: 12px;
  background: var(--search-dialog-card);
  overflow: clip;
}
.ef-season-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 6px 12px;
  min-height: 44px;
  padding: 6px 12px;
  border-bottom: 1px solid var(--search-dialog-card-border);
}
.ef-season-check {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  cursor: pointer;
}
.ef-check-box {
  display: grid;
  flex: none;
  place-items: center;
  width: 24px;
  height: 24px;
}
.ef-season-check strong { font-size: 13px; font-weight: 600; }
.ef-season-check input, .ef-row-check input {
  width: 15px;
  height: 15px;
  accent-color: var(--search-dialog-primary);
  cursor: inherit;
}
.ef-season-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 10px;
  font-size: 11px;
  color: var(--search-dialog-muted);
  font-variant-numeric: tabular-nums;
}
.ef-season-range {
  font-size: 11px;
  color: var(--search-dialog-muted);
  font-variant-numeric: tabular-nums;
}
.ef-season-reason {
  color: var(--search-dialog-primary);
}
.ef-episode-list { display: grid; }
/* 对齐 ED2KFileRow 网格：复选框与体积垂直居中，集号与次行文件名严格左对齐。 */
.ef-episode-row {
  display: grid;
  grid-template-columns: 24px minmax(0, 1fr) auto;
  align-items: center;
  column-gap: 8px;
  min-width: 0;
  min-height: 58px;
  padding: 8px 12px;
  border-bottom: 1px solid var(--search-dialog-card-border);
  cursor: pointer;
  transition: background-color .12s ease, opacity .12s ease;
}
.ef-episode-row:last-child { border-bottom: 0; }
.ef-episode-row.is-disabled { cursor: default; }
.ef-episode-row.is-unchecked { opacity: .48; }
.ef-row-check {
  display: grid;
  place-items: center;
  min-height: 36px;
  cursor: pointer;
}
.ef-ep-main { display: grid; gap: 3px; min-width: 0; text-align: left; }
.ef-ep-headline {
  display: flex;
  align-items: center;
  gap: 9px;
  min-width: 0;
}
.ef-ep-code {
  flex: none;
  font-size: 13px;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
  color: rgb(var(--status-warning));
}
.ef-ep-specs {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 12px;
  color: var(--search-dialog-text);
}
.ef-ep-secondary {
  display: flex;
  align-items: baseline;
  gap: 8px;
  min-width: 0;
  font-size: 11px;
  line-height: 16px;
  color: var(--search-dialog-muted);
}
.ef-ep-filename {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ef-ep-reason {
  flex: none;
  color: var(--search-dialog-primary);
  white-space: nowrap;
}
.ef-ep-size {
  text-align: right;
  font-size: 12px;
  font-variant-numeric: tabular-nums;
  color: var(--search-dialog-muted);
  white-space: nowrap;
}
.ef-details-stack { display: grid; gap: 6px; }
.ef-details {
  padding: 8px 12px;
  border: 1px solid var(--search-dialog-card-border);
  border-radius: 10px;
  background: var(--search-dialog-card);
}
.ef-details summary {
  cursor: pointer;
  color: var(--search-dialog-muted);
  font-weight: 500;
}
.ef-skip-list, .ef-uncovered-list {
  display: grid;
  gap: 5px;
  margin-top: 8px;
  font-size: 11px;
}
.ef-skip-list li, .ef-uncovered-list li {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 4px 8px;
}
.ef-skip-code { font-weight: 600; color: var(--search-dialog-text); font-variant-numeric: tabular-nums; }
.ef-skip-name { color: var(--search-dialog-text); overflow-wrap: anywhere; }
.ef-skip-reason { color: var(--search-dialog-muted); }
.ef-spin { animation: ef-spin 1s linear infinite; }
@keyframes ef-spin { to { transform: rotate(360deg); } }

@media (hover: hover) {
  .ef-back-btn:hover:not(:disabled), .ef-refresh-btn:hover:not(:disabled), .ef-probe-single-btn:hover:not(:disabled) {
    background: var(--search-dialog-secondary-hover);
  }
  .ef-probe-btn:hover:not(:disabled) {
    background: var(--search-dialog-action-hover);
  }
  .ef-episode-row:not(.is-disabled):hover {
    background: var(--search-dialog-tonal);
  }
}
@media (max-width: 639px) {
  .ef-back-btn { min-height: 44px; padding-inline: 12px; }
  .ef-refresh-btn { width: 44px; height: 44px; }
  .ef-view .ef-controls > :deep(.segmented-control-subtle.segmented-control-compact .segmented-control-option) { min-height: 36px; }
  .ef-episode-row { padding: 10px; }
  .ef-season-reason { display: none; }
}
@media (prefers-reduced-motion: reduce) {
  .ef-back-btn, .ef-refresh-btn, .ef-episode-row { transition: none; }
  .ef-spin { animation: none; }
}
</style>
