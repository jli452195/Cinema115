<script setup lang="ts">
import { computed } from 'vue'
import { IconAlertTriangle, IconChevronRight } from '@tabler/icons-vue'
import {
  formatDecimalBitrate,
  formatDecimalBytes,
  formatDurationSeconds,
  formatSignedScore,
  resolveEvidenceSourceLabel,
  resolveGroupLabel,
  resolveItemLabel,
  resolveSlotStateLabel,
  resolveUnknownFieldLabel,
} from '../../utils/mediaQuality'
import type { MediaQualityCandidateResult, MediaQualityGroupDefinition } from '../../types/mediaQuality'

const props = defineProps<{
  candidate: MediaQualityCandidateResult
  catalog: readonly MediaQualityGroupDefinition[]
  reference?: boolean
}>()

const duration = computed(() => formatDurationSeconds(props.candidate.durationSeconds))
</script>

<template>
  <details class="mq-cand-details">
    <summary>
      <IconChevronRight class="mq-chevron" :size="13" aria-hidden="true" />
      <span>
        {{ reference ? '查看得分明细' : '得分明细' }}（{{ candidate.breakdown.length }} 项）
        <template v-if="candidate.inferredFields?.length"> · 推定 {{ candidate.inferredFields.length }}</template>
        <template v-if="candidate.unknown.length"> · 未知 {{ candidate.unknown.length }}</template>
        <template v-if="candidate.conflicts.length"> · 冲突 {{ candidate.conflicts.length }}</template>
      </span>
    </summary>
    <div class="mq-detail-body">
      <p v-if="candidate.slotState || candidate.slotSource" class="mq-detail-line">
        分槽依据：
        <span v-if="candidate.slotSource">{{ resolveEvidenceSourceLabel(candidate.slotSource) }}</span>
        <span v-if="candidate.slotState">{{ candidate.slotSource ? ' · ' : '' }}{{ resolveSlotStateLabel(candidate.slotState, candidate.status) }}</span>
      </p>

      <p class="mq-detail-line">
        体积与码率：
        <span>{{ formatDecimalBytes(candidate.sizeBytes) || '原文件大小缺失' }}<template v-if="candidate.sizeBytes && candidate.sizeSource">（{{ resolveEvidenceSourceLabel(candidate.sizeSource) }}）</template></span>
        ·
        <span>{{ formatDecimalBitrate(candidate.videoBitrateBps) || '视频码率缺失' }}<template v-if="candidate.videoBitrateBps && candidate.videoBitrateSource">（{{ resolveEvidenceSourceLabel(candidate.videoBitrateSource) }}）</template></span>
        <template v-if="duration"> · 时长 {{ duration }}</template>
      </p>

      <ul v-if="candidate.breakdown.length" class="mq-breakdown-list">
        <li v-for="(entry, entryIndex) in candidate.breakdown" :key="`${entry.groupId}-${entry.itemId}-${entryIndex}`">
          <span class="mq-bd-label">
            {{ resolveGroupLabel(entry.groupId, catalog) }} · {{ resolveItemLabel(entry.groupId, entry.itemId, catalog) }}
            <em v-if="entry.source" class="mq-bd-source">{{ resolveEvidenceSourceLabel(entry.source) }}</em>
          </span>
          <span class="mq-bd-math">{{ entry.weight }} × {{ entry.points }} = <strong>{{ formatSignedScore(entry.score) }}</strong></span>
        </li>
      </ul>

      <p v-if="candidate.inferredFields?.length" class="mq-detail-unknown">
        推定属性：{{ candidate.inferredFields.map(id => resolveUnknownFieldLabel(id, catalog)).join('、') }}
      </p>

      <p v-if="candidate.unknown.length" class="mq-detail-unknown">
        未识别属性：{{ candidate.unknown.map(id => resolveUnknownFieldLabel(id, catalog)).join('、') }}
      </p>

      <div v-if="candidate.conflicts.length" class="mq-detail-conflicts">
        <IconAlertTriangle :size="13" aria-hidden="true" />
        <div>
          <strong>属性冲突说明</strong>
          <ul>
            <li v-for="(item, conflictIndex) in candidate.conflicts" :key="conflictIndex">{{ resolveUnknownFieldLabel(item, catalog) }}</li>
          </ul>
        </div>
      </div>
    </div>
  </details>
</template>

<style scoped>
.mq-cand-details summary:focus-visible {
  outline: 2px solid rgb(var(--focus));
  outline-offset: 2px;
  border-radius: 6px;
}

.mq-chevron { flex-shrink: 0; transition: transform 150ms ease; }
.mq-cand-details[open] > summary .mq-chevron { transform: rotate(90deg); }

.mq-cand-details { font-size: 11px; color: rgb(var(--color-slate-500)); }
.mq-cand-details summary {
  display: flex;
  align-items: center;
  gap: 4px;
  min-height: 26px;
  cursor: pointer;
  list-style: none;
}
.mq-cand-details summary::-webkit-details-marker { display: none; }
.mq-detail-body {
  display: grid;
  gap: 7px;
  margin-top: 6px;
  padding-top: 7px;
  border-top: 1px dashed rgb(var(--color-slate-200));
}
.mq-detail-line { color: rgb(var(--color-slate-600)); }
.mq-breakdown-list { display: grid; gap: 4px; }
.mq-breakdown-list li {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  gap: 8px;
  flex-wrap: wrap;
}
.mq-bd-label { color: rgb(var(--color-slate-700)); }
.mq-bd-source {
  margin-left: 5px;
  padding: 0 4px;
  border-radius: 4px;
  background: rgb(var(--color-slate-200) / .6);
  color: rgb(var(--color-slate-600));
  font-style: normal;
  font-size: 10px;
}
.mq-bd-math { font-variant-numeric: tabular-nums; color: rgb(var(--color-slate-500)); }
.mq-bd-math strong { color: rgb(var(--color-slate-800)); }
.mq-detail-unknown { color: rgb(var(--color-slate-500)); line-height: 1.6; }
.mq-detail-conflicts {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  padding: 7px 8px;
  border-radius: 6px;
  background: rgb(245 158 11 / .1);
  color: #92400e;
  line-height: 1.6;
}
.mq-detail-conflicts svg { flex-shrink: 0; margin-top: 2px; }
.mq-detail-conflicts strong { display: block; font-weight: 600; }
.mq-detail-conflicts ul { display: grid; gap: 2px; margin-top: 2px; }

.dark .mq-bd-math strong { color: rgb(var(--color-slate-100)); }
.dark .mq-cand-details, .dark .mq-bd-math, .dark .mq-detail-unknown { color: rgb(var(--color-slate-400)); }
.dark .mq-bd-label, .dark .mq-detail-line { color: rgb(var(--color-slate-200)); }
.dark .mq-detail-body { border-color: rgb(var(--color-slate-700) / .65); }
.dark .mq-bd-source { background: rgb(var(--color-slate-800)); color: rgb(var(--color-slate-300)); }
.dark .mq-detail-conflicts { color: #fcd34d; }

@media (max-width: 639px) {
  .mq-cand-details summary { min-height: 34px; }
}
@media (prefers-reduced-motion: reduce) {
  .mq-chevron { transition: none; }
}
</style>
