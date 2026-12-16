<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { IconAlertTriangle, IconChevronLeft, IconChevronRight, IconFolder, IconRefresh, IconRepeat, IconTransfer } from '@tabler/icons-vue'
import SegmentedControl from './SegmentedControl.vue'
import { canRetryRelay, useED2KRelayJobs } from '../composables/useED2KRelayJobs'
import { relayExecutorLabels } from '../lib/cloud-download'
import type { ED2KRelayJob, RelaySource, RelayStatus } from '../types/ed2kRelay'
import { ed2kSize } from '../utils/ed2kSTRM'

const props = defineProps<{ token: string }>()
const { source, page, hasMore, jobs, loading, loadError, retryErrors, retrying, show, retry } = useED2KRelayJobs(props.token)
const latestID = ref<string>()
const latestOnPage = computed(() => jobs.value.some(job => job.id === latestID.value))
const panelHeading = ref<HTMLHeadingElement>()
const refreshButton = ref<HTMLButtonElement>()
const previousButton = ref<HTMLButtonElement>()
const nextButton = ref<HTMLButtonElement>()
const controlsBusy = computed(() => loading.value || !!retrying.value)
const previousDisabled = computed(() => controlsBusy.value || page.value === 1)
const nextDisabled = computed(() => controlsBusy.value || !hasMore.value)
// 更新前判断焦点归属，避免浏览器将禁用按钮的焦点重置到页面开头。
watch([controlsBusy, previousDisabled, nextDisabled], ([busy, previous, next]) => {
  const focused = document.activeElement
  if ((busy && focused === refreshButton.value) || (previous && focused === previousButton.value) || (next && focused === nextButton.value)) {
    const target = busy ? panelHeading.value : refreshButton.value
    target?.focus({ preventScroll: true })
  }
})
const sources = [
  { value: '', label: '全部' },
  { value: 'cloud_download', label: '云转存' },
  { value: 'ed2k_share', label: 'ED2K 分享' },
  { value: 'ed2k_strm', label: 'ED2K STRM' },
] as const
const statusLabels: Record<RelayStatus, string> = {
  queued: '排队中', running: '中转中', completed: '已交付', attention: '需处理', failed: '失败', cancelled: '已取消',
}
function sourceLabel(value: RelaySource) { return sources.find(s => s.value === value)?.label }
function showLatest(id?: string) {
  latestID.value = id
  show(source.value === '' ? '' : 'cloud_download')
}
async function retryJob(job: ED2KRelayJob, event: MouseEvent) {
  if (retrying.value) return
  const button = event.currentTarget as HTMLButtonElement
  const heading = button.closest('li')?.querySelector('h3')
  const focused = document.activeElement === button
  await retry(job)
  await nextTick()
  // 仅在操作按钮消失且用户未主动移走焦点时恢复。
  if (focused && !button.isConnected && document.activeElement === document.body) {
    const target = heading?.isConnected ? heading : controlsBusy.value ? panelHeading.value : refreshButton.value
    target?.focus({ preventScroll: true })
  }
}
defineExpose({ showLatest })
</script>

<template>
  <section aria-label="ED2K 中转进度" class="relay-panel rounded-xl border px-4 py-4 sm:px-6 sm:py-5">
    <header class="flex flex-wrap items-center justify-between gap-3">
      <h2 ref="panelHeading" tabindex="-1" class="flex items-center gap-2 text-base font-semibold"><IconTransfer :size="19" aria-hidden="true" />ED2K 中转进度</h2>
      <SegmentedControl :model-value="source" :options="sources" label="中转来源" density="compact" fade-end
        class="order-last max-sm:w-full md:order-none md:ml-auto" :disabled="!!retrying" @change="show($event)" />
      <button ref="refreshButton" type="button" :disabled="controlsBusy" @click="show(source, page)">
        <IconRefresh :size="16" aria-hidden="true" :class="{ 'motion-safe:animate-spin': loading }" />刷新
      </button>
    </header>
    <p v-if="latestID && !loading && !latestOnPage" role="status" class="secondary mt-3 text-sm">
      本次提交的任务号 {{ latestID }} 未显示在当前页，可切换来源或翻页核对。
    </p>
    <p v-if="loadError" role="alert" class="mt-3 text-sm">{{ loadError }}</p>
    <p v-for="[id, issue] in retryErrors" :key="id" role="alert" class="mt-3 text-sm">
      {{ issue.name }}（任务 {{ id }}）核对失败：<span>{{ issue.message }}</span>
    </p>
    <ul v-if="jobs.length" class="mt-4" :aria-busy="loading">
      <li v-for="job in jobs" :key="job.id" :aria-current="latestID === job.id ? 'true' : undefined" class="relay-job grid items-start gap-2 pt-4 text-sm">
        <div class="min-w-0">
          <div class="flex flex-wrap items-baseline gap-x-3 gap-y-1">
            <h3 tabindex="-1" class="font-medium">{{ job.name }}</h3>
            <span v-if="latestID === job.id" class="latest-label text-xs">本次提交</span>
            <span class="secondary text-xs tabular-nums">{{ ed2kSize(job.size) }}</span>
          </div>
          <p class="secondary mt-1 text-xs">任务号 {{ job.id }}</p>
          <p class="secondary mt-1 flex items-start gap-1.5 text-xs leading-5">
            <IconFolder class="mt-0.5 shrink-0" :size="15" aria-hidden="true" /><span><span class="sr-only">主账号目标目录</span>{{ job.primaryTargetPath || '目录未记录' }}</span>
          </p>
        </div>
        <div class="min-w-0">
          <div class="flex flex-wrap items-center gap-2 text-xs">
            <span class="badge" :data-status="job.status">{{ statusLabels[job.status] || '状态未知' }}</span>
            <span v-if="!source" class="secondary">{{ sourceLabel(job.sourceModule) }}</span>
            <span v-if="job.executorKind" class="secondary">{{ relayExecutorLabels[job.executorKind] }}<template v-if="job.executorKind === 'pool' && job.executorAccountName"> · {{ job.executorAccountName }}</template></span>
          </div>
          <p v-if="job.message" class="secondary mt-1 text-xs leading-5">{{ job.message }}</p>
          <p v-if="job.cleanupState === 'pending'" class="secondary mt-1 text-xs">清理临时目录中</p>
          <p v-else-if="job.cleanupState === 'attention'" class="warning mt-1 flex items-start gap-1 text-xs leading-5">
            <IconAlertTriangle class="mt-0.5 shrink-0" :size="15" aria-hidden="true" /><span>临时目录清理需核对{{ job.cleanupMessage ? '：' + job.cleanupMessage : '' }}</span>
          </p>
        </div>
        <button v-if="canRetryRelay(job)" class="justify-self-end" type="button"
          :aria-disabled="!!retrying" :aria-busy="retrying === job.id" @click="retryJob(job, $event)">
          <IconRepeat :size="16" aria-hidden="true" />{{ retrying === job.id ? '核对中…' : '重试 / 核对' }}
        </button>
      </li>
    </ul>
    <p v-else-if="loading" role="status" class="secondary mt-3 text-sm">正在读取中转记录…</p>
    <p v-else-if="!loadError" class="secondary mt-3 text-sm leading-6">
      暂无{{ source ? sourceLabel(source) : '' }}中转记录。<template v-if="page === 1">可前往 <RouterLink to="/helper115#pool">115 助手的小号池</RouterLink> 开启 ED2K 中转。</template>
    </p>
    <footer v-if="page > 1 || hasMore" class="mt-4 flex flex-wrap items-center justify-end gap-2 text-xs">
      <button ref="previousButton" type="button" :disabled="previousDisabled" @click="show(source, page - 1)"><IconChevronLeft :size="15" aria-hidden="true" />上一页</button>
      <span class="secondary">第 {{ page }} 页</span>
      <button ref="nextButton" type="button" :disabled="nextDisabled" @click="show(source, page + 1)">下一页<IconChevronRight :size="15" aria-hidden="true" /></button>
    </footer>
  </section>
</template>

<style scoped>
.relay-panel { container: relay / inline-size; background: rgb(var(--surface-card)); border-color: rgb(var(--line-default)); color: rgb(var(--content-primary)); overflow-wrap: anywhere; }
.relay-panel button { display: inline-flex; min-height: 36px; align-items: center; justify-content: center; gap: 5px; padding: 6px 10px; border-radius: 8px; border: 1px solid rgb(var(--line-default)); font-weight: 500; font-size: 13px; }
.relay-panel button:hover:enabled { background: rgb(var(--surface-hover)); }
.relay-panel button:is(:disabled, [aria-disabled=true]) { cursor: not-allowed; opacity: .5; }
.relay-panel a, h2 svg { color: rgb(var(--action-link)); }
.relay-panel a:hover { text-decoration: underline; }
.secondary { color: rgb(var(--content-secondary)); }
.relay-job { border-top: 1px solid rgb(var(--line-default)); }
.relay-job[aria-current=true] { border-inline-start: 3px solid rgb(var(--action-primary)); padding-inline-start: 12px; background: rgb(var(--selection-surface) / .5); }
.latest-label { color: rgb(var(--action-link)); }
.relay-panel :is(h2, h3):focus-visible { outline: 2px solid rgb(var(--focus)); outline-offset: 2px; }
.relay-job + .relay-job { margin-top: 16px; }
.badge { padding: 3px 8px; border-radius: 6px; font-weight: 500; color: rgb(var(--content-secondary)); background: rgb(var(--surface-hover)); }
[data-status=running] { color: rgb(var(--selection-content)); background: rgb(var(--selection-surface)); }
[data-status=completed] { color: rgb(var(--status-success)); background: rgb(var(--status-success-surface)); }
[data-status=attention] { background: rgb(var(--status-warning-surface)); }
[data-status=attention], .warning { color: rgb(var(--status-warning)); }
[data-status=failed] { background: rgb(var(--status-danger-surface)); }
[data-status=failed], [role=alert] { color: rgb(var(--status-danger)); }
@container relay (min-width: 590px) {
  .relay-job { grid-template-columns: minmax(0, 1.2fr) minmax(0, 1fr) 114px; gap: 16px; }
}
@container relay (max-width: 589px) {
  .relay-panel button { min-height: 42px; }
}
</style>
