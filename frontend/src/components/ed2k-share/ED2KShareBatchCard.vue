<script setup lang="ts">
import { computed, onBeforeUnmount, ref, useId, watch } from 'vue'
import { IconCheck, IconChevronDown, IconCopy, IconExternalLink, IconLoader2, IconRefresh, IconTrash } from '@tabler/icons-vue'
import { copyText } from '../../utils/clipboard'
import { ed2kDate, ed2kShareBatchStatusLabel, ed2kShareBatchStatusTone, ed2kShareOutputDirectoryLabel } from '../../utils/ed2kShare'
import type {
  ED2KShareBatchDetail,
  ED2KShareBatchSummary,
  ED2KShareCleanup,
  ED2KShareTaskBusyAction,
} from '../../types/ed2kShare'
import P115SidePanel from '../P115SidePanel.vue'
import ED2KShareFileList from './ED2KShareFileList.vue'

const props = defineProps<{
  batch: ED2KShareBatchSummary
  expanded: boolean
  detail?: ED2KShareBatchDetail
  detailLoading: boolean
  detailError: string
  busyAction?: ED2KShareTaskBusyAction
}>()

const emit = defineEmits<{
  (e: 'toggle-expand', taskId: string): void
  (e: 'reload-detail', taskId: string): void
  (e: 'retry', batch: ED2KShareBatchSummary): void
  (e: 'cleanup', request: ED2KShareCleanup): void
  (e: 'publish-ready', batch: ED2KShareBatchSummary): void
}>()

const previewLimit = 4
const detailID = useId()
const allFilesOpen = ref(false)
// 确认后回到批次卡片，避免文件侧栏挡住重试结果。取消确认则保留原位置。
watch(() => props.busyAction, action => {
  if (action === 'unlock') allFilesOpen.value = false
})
const copyResult = ref<'success' | 'error'>()
let copyTimer: ReturnType<typeof setTimeout> | undefined

const statusDotClass = computed(() => {
  if (props.batch.status === 'queued') return 'bg-content-secondary'
  const tones = {
    info: 'bg-action-link',
    warning: 'bg-status-warning',
    success: 'bg-status-success',
  }
  return tones[ed2kShareBatchStatusTone(props.batch.status)]
})

const previewItems = computed(() => {
  const items = props.detail?.items ?? []
  if (items.length <= previewLimit) return items

  // 预览优先展示阻塞项，再展示异常与排除项，完整列表保留原始顺序。
  const priority = (item: typeof items[number]) =>
    item.blocker ? 0 : ['attention', 'failed', 'excluded'].includes(item.status) ? 1 : 2
  return [...items].sort((a, b) => priority(a) - priority(b)).slice(0, previewLimit)
})

async function copyShareUrl() {
  if (!props.batch.shareUrl) return
  copyResult.value = await copyText(props.batch.shareUrl).then(() => 'success', () => 'error')
  clearTimeout(copyTimer)
  if (copyResult.value === 'success') {
    copyTimer = setTimeout(() => { copyResult.value = undefined }, 2000)
  }
}

onBeforeUnmount(() => clearTimeout(copyTimer))
</script>

<template>
  <article class="min-w-0 px-4 py-3.5 sm:px-5">
    <header class="flex flex-wrap items-start justify-between gap-x-4 gap-y-2">
      <div class="min-w-0">
        <h3 class="text-sm font-semibold text-content-primary">{{ batch.total }} 个文件</h3>
        <div class="mt-0.5 flex flex-wrap items-baseline gap-x-2 text-xs leading-5 text-content-secondary">
          <time :datetime="batch.createdAt">{{ ed2kDate(batch.createdAt) }}</time>
          <span class="font-mono" :title="batch.id">#{{ batch.id.slice(0, 8) }}</span>
        </div>
      </div>
      <div class="flex flex-wrap items-center gap-x-2">
        <span
          class="inline-flex items-center gap-1.5 whitespace-nowrap text-xs font-medium"
          :class="batch.status === 'attention' ? 'text-status-warning' : 'text-content-primary'"
        >
          <span class="h-1.5 w-1.5 shrink-0 rounded-full" :class="statusDotClass" aria-hidden="true"></span>
          {{ ed2kShareBatchStatusLabel(batch.status) }}
        </span>
        <button
          type="button"
          class="batch-action -mr-2"
          :aria-expanded="expanded"
          :aria-controls="expanded ? detailID : undefined"
          @click="emit('toggle-expand', batch.id)"
        >
          {{ expanded ? '收起明细' : '查看明细' }}
          <IconChevronDown :size="14" aria-hidden="true" :class="{ 'rotate-180': expanded }" />
        </button>
      </div>
    </header>

    <div class="mt-1 flex flex-wrap items-center gap-x-3 gap-y-0.5 text-xs leading-5 text-content-secondary">
      <span v-if="batch.status !== 'completed'">文件就绪 {{ batch.readyCount }} / {{ batch.total }}</span>
      <span v-if="batch.written > 0 || batch.status === 'completed'">已写入 {{ batch.written }} 个 STRM</span>
      <span v-if="batch.failedCount > 0" class="font-medium text-status-danger">失败 {{ batch.failedCount }}</span>
      <span v-if="batch.excludedCount > 0">已排除 {{ batch.excludedCount }}</span>
    </div>

    <p
      v-if="batch.message && batch.status !== 'completed'"
      class="mt-1 break-words text-xs leading-5"
      :class="batch.status === 'attention' ? 'text-status-warning' : 'text-content-secondary'"
    >
      {{ batch.message }}
    </p>

    <div v-if="batch.shareUrl" class="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-0.5">
      <span class="shrink-0 text-xs font-medium text-content-primary">115 分享</span>
      <span
        class="min-w-0 select-text text-xs text-content-secondary"
        :class="copyResult === 'error' ? 'basis-full break-all' : 'max-w-[18rem] truncate'"
        :title="batch.shareUrl"
      >
        {{ batch.shareUrl }}
      </span>
      <div class="flex shrink-0 items-center gap-0.5">
        <a :href="batch.shareUrl" target="_blank" rel="noopener noreferrer" class="batch-action">
          <IconExternalLink :size="14" aria-hidden="true" />
          打开
        </a>
        <button
          type="button"
          class="batch-action"
          :class="{
            'text-status-success': copyResult === 'success',
            'text-status-danger': copyResult === 'error',
          }"
          @click="copyShareUrl"
        >
          <IconCheck v-if="copyResult === 'success'" :size="14" aria-hidden="true" />
          <IconCopy v-else :size="14" aria-hidden="true" />
          <span>{{ copyResult === 'success' ? '已复制' : copyResult === 'error' ? '复制失败' : '复制链接' }}</span>
        </button>
        <span class="sr-only" role="status">
          {{ copyResult === 'success' ? '已复制分享链接' : copyResult === 'error' ? '复制失败，可手动选择分享链接' : '' }}
        </span>
      </div>
    </div>

    <div v-if="batch.canRetry || batch.canPublishReady || batch.canDelete" class="mt-2 flex flex-wrap items-center gap-2">
      <button
        v-if="batch.canRetry"
        type="button"
        class="batch-action border border-line-default"
        :disabled="Boolean(busyAction)"
        :title="batch.shareUrl ? '重试将复用已有分享链接' : '重试当前批次'"
        @click="emit('retry', batch)"
      >
        <IconRefresh :size="14" aria-hidden="true" :class="{ 'motion-safe:animate-spin': busyAction === 'retry' }" />
        {{ busyAction === 'retry' ? '重试中…' : '重试' }}
      </button>
      <button
        v-if="batch.canPublishReady"
        type="button"
        class="batch-action batch-action-warning"
        :disabled="Boolean(busyAction)"
        @click="emit('publish-ready', batch)"
      >
        {{ busyAction === 'publish-ready' ? '提交中…' : '只分享已就绪 ' + batch.readyCount + ' 条' }}
      </button>
      <button v-if="batch.canDelete" type="button" class="batch-action border border-line-default text-status-danger"
        :disabled="Boolean(busyAction)" aria-haspopup="dialog" @click="emit('cleanup', { task: batch })">
        <IconTrash :size="14" aria-hidden="true" />
        {{ batch.status === 'attention' ? '放弃并清理' : '删除记录' }}
      </button>
    </div>

    <div v-if="expanded" :id="detailID" class="mt-3 border-t border-line-default pt-2.5" :aria-busy="detailLoading">
      <div v-if="detailLoading && !detail" role="status" class="flex items-center gap-2 py-1 text-xs text-content-secondary">
        <IconLoader2 :size="14" class="motion-safe:animate-spin" aria-hidden="true" />
        正在加载条目详情…
      </div>
      <div v-if="detailError" class="flex flex-wrap items-center gap-x-2 text-xs">
        <p role="alert" class="min-w-0 [overflow-wrap:anywhere] text-status-danger">{{ detailError }}</p>
        <button type="button" class="batch-action" :disabled="detailLoading" @click="emit('reload-detail', batch.id)">
          重试加载
        </button>
      </div>

      <template v-if="detail">
        <ED2KShareFileList v-if="previewItems.length" :items="previewItems" :busy="Boolean(busyAction) || detailLoading"
          @unlock="emit('cleanup', { task: batch, blocker: $event })" />
        <p v-else class="py-1 text-xs text-content-secondary">当前批次暂无文件条目记录。</p>
        <button
          v-if="detail.items.length > previewLimit"
          type="button"
          class="batch-action -ml-2 mt-0.5"
          aria-haspopup="dialog"
          @click="allFilesOpen = true"
        >
          查看全部 {{ detail.items.length }} 项
        </button>
      </template>

      <dl class="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-xs leading-5 text-content-secondary">
        <div class="flex min-w-0 flex-wrap items-baseline gap-x-1.5">
          <dt>批次号</dt>
          <dd class="select-text break-all font-mono">{{ batch.id }}</dd>
        </div>
        <div class="flex min-w-0 flex-wrap items-baseline gap-x-1.5">
          <dt>STRM 输出目录</dt>
          <dd class="break-all">{{ ed2kShareOutputDirectoryLabel(batch.outputDir) }}</dd>
        </div>
        <div class="flex items-baseline gap-x-1.5">
          <dt>更新于</dt>
          <dd><time :datetime="batch.updatedAt">{{ ed2kDate(batch.updatedAt) }}</time></dd>
        </div>
      </dl>
      <p v-if="batch.message && batch.status === 'completed'" class="mt-1 break-words text-xs leading-5 text-content-secondary">
        {{ batch.message }}
      </p>
    </div>

    <P115SidePanel
      v-if="allFilesOpen && detail"
      title="批次文件明细"
      :description="detail.items.length + ' 个文件 · #' + batch.id.slice(0, 8)"
      @close="allFilesOpen = false"
    >
      <div v-if="detailError" class="mb-2 flex flex-wrap items-center gap-x-2 text-xs">
        <p role="alert" class="min-w-0 [overflow-wrap:anywhere] text-status-danger">{{ detailError }}</p>
        <button type="button" class="batch-action" :disabled="detailLoading" @click="emit('reload-detail', batch.id)">
          重试加载
        </button>
      </div>
      <ED2KShareFileList :items="detail.items" :busy="Boolean(busyAction) || detailLoading"
        @unlock="emit('cleanup', { task: batch, blocker: $event })" />
    </P115SidePanel>
  </article>
</template>

<style scoped>
.batch-action {
  display: inline-flex;
  min-height: 32px;
  align-items: center;
  gap: 4px;
  border-radius: 6px;
  padding: 4px 8px;
  font-size: 12px;
  font-weight: 500;
  line-height: 20px;
}
.batch-action:hover:not(:disabled) { background: rgb(var(--surface-hover)); }
.batch-action:focus-visible { outline: 2px solid rgb(var(--focus)); outline-offset: 2px; }
.batch-action:disabled { cursor: wait; opacity: .5; }
.batch-action-warning { background: rgb(var(--status-warning-surface)); color: rgb(var(--status-warning)); }
.batch-action-warning:hover:not(:disabled) { background: rgb(var(--status-warning) / .12); }
@media (pointer: coarse) {
  .batch-action { min-height: 44px; }
}
</style>
