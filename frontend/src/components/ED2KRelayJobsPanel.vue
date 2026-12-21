<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { IconAlertTriangle, IconChevronLeft, IconChevronRight, IconClock, IconFolder, IconRefresh, IconRepeat, IconTransfer, IconX } from '@tabler/icons-vue'
import { canRetryRelay, useED2KRelayJobs } from '../composables/useED2KRelayJobs'
import type { ED2KRelayJob, RelayStatus } from '../types/ed2kRelay'
import { ed2kSize } from '../utils/ed2kSTRM'

const props = defineProps<{ token: string; latestId?: string; pendingCheckCount: number }>()
const emit = defineEmits<{ restoreFocus: []; checked: [] }>()
const { page, hasMore, jobs, loading, loadError, actionErrors, busyJobId, activeAction, show, runAction } = useED2KRelayJobs(props.token)
const latestOnPage = computed(() => jobs.value.some(job => job.id === props.latestId))
const visible = computed(() => page.value > 1 || jobs.value.length > 0 || loading.value || !!loadError.value || !!props.latestId || props.pendingCheckCount > 0)
const panel = ref<HTMLElement>()
watch(visible, shown => {
  if (!shown && panel.value?.contains(document.activeElement)) emit('restoreFocus')
})
const panelHeading = ref<HTMLHeadingElement>()
const refreshButton = ref<HTMLButtonElement>()
const previousButton = ref<HTMLButtonElement>()
const nextButton = ref<HTMLButtonElement>()
const controlsBusy = computed(() => loading.value || !!busyJobId.value)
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
const statusLabels: Record<RelayStatus, string> = {
  queued: '排队中', running: '处理中', completed: '已转存', attention: '需处理', failed: '失败', cancelled: '已取消',
}
function markChecked() {
  // 按钮即将移除，面板收起时由原有逻辑继续移交到输入框。
  panelHeading.value?.focus({ preventScroll: true })
  emit('checked')
}
async function runRowAction(job: ED2KRelayJob, event: MouseEvent, action: 'retry' | 'dismiss') {
  if (busyJobId.value) return
  const button = event.currentTarget as HTMLButtonElement
  const heading = button.closest('li')?.querySelector('h3')
  const focused = document.activeElement === button
  await runAction(job, action)
  await nextTick()
  // 仅在操作按钮消失且用户未主动移走焦点时恢复。
  if (focused && !button.isConnected && document.activeElement === document.body) {
    const target = heading?.isConnected ? heading : controlsBusy.value ? panelHeading.value : refreshButton.value
    target?.focus({ preventScroll: true })
  }
}
defineExpose({ refreshLatest: () => show() })
</script>

<template>
  <section v-if="visible" ref="panel" aria-label="近期转存记录" class="relay-panel rounded-xl border px-4 py-4 sm:px-6 sm:py-5">
    <header class="flex flex-wrap items-center justify-between gap-3">
      <h2 ref="panelHeading" tabindex="-1" class="flex items-center gap-2 text-base font-semibold"><IconTransfer :size="19" aria-hidden="true" />近期转存记录</h2>
      <button ref="refreshButton" type="button" :disabled="controlsBusy" @click="show(page)">
        <IconRefresh :size="16" aria-hidden="true" :class="{ 'motion-safe:animate-spin': loading }" />刷新
      </button>
    </header>
    <div v-if="pendingCheckCount > 0" class="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-sm">
      <p role="status" class="warning">{{ pendingCheckCount }} 条提交结果待核对，请同时查看 115 云下载。</p>
      <button type="button" @click="markChecked">已核对</button>
    </div>
    <p v-if="latestId && !loading && !latestOnPage" role="status" class="secondary mt-3 text-sm">
      本次提交未显示在当前页，可翻页或刷新核对。
    </p>
    <p v-if="loadError" role="alert" class="mt-3 text-sm">{{ loadError }}</p>
    <p v-for="[id, issue] in actionErrors" :key="id" role="alert" class="mt-3 text-sm">
      {{ issue.name }} {{ issue.label }}失败，<span>{{ issue.message }}</span>
    </p>
    <ul v-if="jobs.length" class="mt-2" :aria-busy="loading">
      <li v-for="job in jobs" :key="job.id" :aria-current="latestId === job.id ? 'true' : undefined" class="relay-job grid items-center gap-2 py-2.5 text-sm">
        <div class="min-w-0">
          <div class="flex flex-wrap items-baseline gap-x-3 gap-y-1">
            <span class="badge shrink-0 text-xs" :data-status="job.status">{{ statusLabels[job.status] || '状态未知' }}</span>
            <h3 tabindex="-1" class="font-medium">{{ job.name }}</h3>
            <span v-if="latestId === job.id" class="latest-label text-xs">本次提交</span>
            <span class="secondary text-xs tabular-nums">{{ ed2kSize(job.size) }}</span>
          </div>
          <p class="secondary mt-1 flex items-start gap-1.5 text-xs leading-5">
            <IconFolder class="mt-0.5 shrink-0" :size="15" aria-hidden="true" /><span><span class="sr-only">主账号目标目录</span>{{ job.primaryTargetPath || '目录未记录' }}</span>
          </p>
          <p v-if="job.status === 'failed' || job.status === 'attention' || (job.status === 'queued' && job.message)" :data-status="job.status" class="mt-1 text-xs leading-5">
            {{ job.message || '请核对原任务后再重试。' }}
          </p>
          <p v-if="job.status === 'completed' && job.cleanupState === 'pending'" class="secondary mt-1 flex items-start gap-1.5 text-xs leading-5">
            <IconClock class="mt-0.5 shrink-0" :size="15" aria-hidden="true" /><span>{{ job.cleanupMessage || '等待清理小号临时文件' }}</span>
          </p>
          <p v-else-if="job.cleanupState === 'attention'" class="warning mt-1 flex items-start gap-1 text-xs leading-5">
            <IconAlertTriangle class="mt-0.5 shrink-0" :size="15" aria-hidden="true" /><span>临时目录清理需核对{{ job.cleanupMessage ? '，' + job.cleanupMessage : '' }}</span>
          </p>
        </div>
        <div v-if="canRetryRelay(job)" class="flex flex-wrap items-center justify-end gap-2 justify-self-end">
          <button type="button" :aria-disabled="!!busyJobId" :aria-busy="busyJobId === job.id && activeAction === 'retry'" @click="runRowAction(job, $event, 'retry')">
            <IconRepeat :size="16" aria-hidden="true" />{{ busyJobId === job.id && activeAction === 'retry' ? '核对中…' : '重试 / 核对' }}
          </button>
          <button v-if="job.status === 'attention'" type="button" :aria-disabled="!!busyJobId" :aria-busy="busyJobId === job.id && activeAction === 'dismiss'" @click="runRowAction(job, $event, 'dismiss')">
            <IconX :size="16" aria-hidden="true" />{{ busyJobId === job.id && activeAction === 'dismiss' ? '忽略中…' : '忽略' }}
          </button>
        </div>
      </li>
    </ul>
    <p v-else-if="loading" role="status" class="secondary mt-3 text-sm">正在读取转存记录…</p>
    <p v-else-if="page > 1 && !loadError && !latestId" class="secondary mt-3 text-sm">本页暂无记录。</p>
    <footer v-if="page > 1 || hasMore" class="mt-4 flex flex-wrap items-center justify-end gap-2 text-xs">
      <button ref="previousButton" type="button" :disabled="previousDisabled" @click="show(page - 1)"><IconChevronLeft :size="15" aria-hidden="true" />上一页</button>
      <span class="secondary">第 {{ page }} 页</span>
      <button ref="nextButton" type="button" :disabled="nextDisabled" @click="show(page + 1)">下一页<IconChevronRight :size="15" aria-hidden="true" /></button>
    </footer>
  </section>
</template>

<style scoped>
.relay-panel { container: relay / inline-size; background: rgb(var(--surface-card)); border-color: rgb(var(--line-default)); color: rgb(var(--content-primary)); overflow-wrap: anywhere; }
.relay-panel button { display: inline-flex; min-height: 36px; align-items: center; justify-content: center; gap: 5px; padding: 6px 10px; border-radius: 8px; border: 1px solid rgb(var(--line-default)); font-weight: 500; font-size: 13px; }
.relay-panel button:hover:enabled { background: rgb(var(--surface-hover)); }
.relay-panel button:is(:disabled, [aria-disabled=true]) { cursor: not-allowed; opacity: .5; }
h2 svg { color: rgb(var(--action-link)); }
.secondary { color: rgb(var(--content-secondary)); }
.relay-job { border-top: 1px solid rgb(var(--line-default)); }
.relay-job[aria-current=true] { border-inline-start: 3px solid rgb(var(--action-primary)); padding-inline-start: 12px; background: rgb(var(--selection-surface) / .5); }
.latest-label { color: rgb(var(--action-link)); }
.relay-panel :is(h2, h3):focus-visible { outline: 2px solid rgb(var(--focus)); outline-offset: 2px; }
.badge { padding: 3px 8px; border-radius: 6px; font-weight: 500; color: rgb(var(--content-secondary)); background: rgb(var(--surface-hover)); }
[data-status=running] { color: rgb(var(--selection-content)); background: rgb(var(--selection-surface)); }
[data-status=completed] { color: rgb(var(--status-success)); background: rgb(var(--status-success-surface)); }
.badge[data-status=attention] { background: rgb(var(--status-warning-surface)); }
[data-status=attention], .warning { color: rgb(var(--status-warning)); }
.badge[data-status=failed] { background: rgb(var(--status-danger-surface)); }
[data-status=failed], [role=alert] { color: rgb(var(--status-danger)); }
@container relay (min-width: 590px) {
  .relay-job { grid-template-columns: minmax(0, 1fr) auto; gap: 16px; }
}
@container relay (max-width: 589px) {
  .relay-panel button { min-height: 42px; }
}
</style>
