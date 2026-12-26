<script setup lang="ts">
import { computed } from 'vue'
import { RouterLink } from 'vue-router'
import { IconExternalLink, IconLoader2, IconRefresh, IconX } from '@tabler/icons-vue'
import type { EpisodeFillJob, EpisodeFillSource } from '../types/episodeFill'
import {
  episodeFillDeliveryLabel,
  episodeFillDeliveryLinkLabel,
  episodeFillDeliveryRoute,
  episodeFillStageLabel,
  episodeFillStatusTone,
  isEpisodeFillJobActive,
} from '../utils/episodeFill'

const props = defineProps<{
  job: EpisodeFillJob
  dismissing?: boolean
  source?: EpisodeFillSource
}>()

const emit = defineEmits<{
  refresh: []
  dismiss: []
  navigate: []
}>()

const resolvedSource = computed<EpisodeFillSource>(() => props.source || props.job.source || 'ed2k')
const tone = computed(() => episodeFillStatusTone(props.job.status, props.job.stage, props.job.failedCount))
const stage = computed(() => episodeFillStageLabel(props.job.stage, props.job.status, props.job.delivery))
const delivery = computed(() => episodeFillDeliveryLabel(props.job.delivery))
const route = computed(() => episodeFillDeliveryRoute(props.job.delivery, resolvedSource.value))
const linkLabel = computed(() => episodeFillDeliveryLinkLabel(props.job.delivery, resolvedSource.value))
const running = computed(() => isEpisodeFillJobActive(props.job))
const dismissLabel = computed(() => running.value ? '收起补缺进度条' : '关闭此条补缺提示')
</script>

<template>
  <div role="status" class="ef-job-banner" :class="`is-${tone}`">
    <div class="ef-job-main">
      <span class="ef-job-badge">
        <IconLoader2 v-if="running" :size="13" class="ef-job-spin" aria-hidden="true" />
        <span>{{ stage }}</span>
      </span>
      <span class="ef-job-text">
        补缺 {{ delivery }}（共 {{ job.total }} 集，已处理 {{ job.writtenCount }} 集，已入库 {{ job.inLibraryCount }} 集<template v-if="job.excludedCount">，已排除 {{ job.excludedCount }} 集</template><template v-if="job.failedCount">，失败 {{ job.failedCount }} 集</template>）
        <template v-if="job.message">{{ job.message }}</template>
      </span>
      <p v-if="job.cleanupWarning" class="ef-job-warning">临时目录清理提示：{{ job.cleanupWarning }}</p>
    </div>
    <div class="ef-job-actions">
      <button type="button" class="ef-job-btn" aria-label="刷新补缺进度" :disabled="dismissing" @click="emit('refresh')">
        <IconRefresh :size="14" aria-hidden="true" />
      </button>
      <RouterLink :to="route" class="ef-job-link" @click="emit('navigate')">
        <span>{{ linkLabel }}</span>
        <IconExternalLink :size="12" aria-hidden="true" />
      </RouterLink>
      <button type="button" class="ef-job-btn" :aria-label="dismissLabel" :title="dismissLabel" :disabled="dismissing" :aria-busy="dismissing" @click="emit('dismiss')">
        <IconLoader2 v-if="dismissing" :size="14" class="ef-job-spin" aria-hidden="true" />
        <IconX v-else :size="14" aria-hidden="true" />
      </button>
    </div>
  </div>
</template>

<style scoped>
.ef-job-banner {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 6px 12px;
  margin-bottom: 8px;
  padding: 8px 10px;
  border-radius: 10px;
  background: var(--search-dialog-tonal);
  font-size: 12px;
  line-height: 1.5;
}
.ef-job-banner.is-success { background: #e6f2e9; color: #246044; }
.dark .ef-job-banner.is-success { background: #223d31; color: #a5d8b8; }
.ef-job-banner.is-warning { background: rgb(217 119 6 / 12%); color: #92400e; }
.dark .ef-job-banner.is-warning { background: rgb(217 119 6 / 18%); color: #fcd34d; }
.ef-job-banner.is-error { background: rgb(239 68 68 / 10%); color: #b91c1c; }
.dark .ef-job-banner.is-error { background: rgb(239 68 68 / 18%); color: #fca5a5; }
.ef-job-main { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; min-width: 0; flex: 1; }
.ef-job-badge {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 1px 8px;
  border-radius: 999px;
  background: rgb(255 255 255 / 55%);
  font-size: 11px;
  font-weight: 600;
  white-space: nowrap;
}
.dark .ef-job-badge { background: rgb(255 255 255 / 12%); }
.ef-job-text { min-width: 0; overflow-wrap: anywhere; font-variant-numeric: tabular-nums; }
.ef-job-warning { width: 100%; font-size: 11px; color: rgb(var(--status-warning)); }
.ef-job-actions { display: flex; align-items: center; gap: 6px; margin-left: auto; }
.ef-job-link {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 30px;
  color: var(--search-dialog-primary);
  font-weight: 600;
  text-decoration: underline;
  text-underline-offset: 2px;
  white-space: nowrap;
}
.ef-job-btn {
  display: grid;
  place-items: center;
  width: 28px;
  height: 28px;
  border-radius: 999px;
  color: inherit;
  opacity: .78;
}
.ef-job-spin { animation: ef-job-spin 1s linear infinite; }
@keyframes ef-job-spin { to { transform: rotate(360deg); } }
@media (max-width: 639px) {
  .ef-job-btn { width: 40px; height: 40px; }
}
@media (prefers-reduced-motion: reduce) {
  .ef-job-spin { animation: none; }
}
</style>
