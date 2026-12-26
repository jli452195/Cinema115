<script setup lang="ts">
import { IconLoader2, IconRefresh } from '@tabler/icons-vue'
import ED2KShareBatchCard from './ED2KShareBatchCard.vue'
import type {
  ED2KShareBatchDetail,
  ED2KShareBatchSummary,
  ED2KShareCleanup,
  ED2KShareTaskBusyAction,
} from '../../types/ed2kShare'

defineProps<{
  tasks: ED2KShareBatchSummary[]
  hasMore: boolean
  hasActiveTasks: boolean
  refreshing: boolean
  loadingMore: boolean
  expandedIds: Record<string, boolean>
  detailsById: Record<string, ED2KShareBatchDetail>
  detailLoadingById: Record<string, boolean>
  detailErrorById: Record<string, string>
  taskBusyById: Record<string, ED2KShareTaskBusyAction | undefined>
}>()

const emit = defineEmits<{
  (e: 'refresh'): void
  (e: 'load-more'): void
  (e: 'toggle-expand', taskId: string): void
  (e: 'reload-detail', taskId: string): void
  (e: 'retry', batch: ED2KShareBatchSummary): void
  (e: 'cleanup', request: ED2KShareCleanup): void
  (e: 'publish-ready', batch: ED2KShareBatchSummary): void
}>()
</script>

<template>
  <section
    class="share-history min-w-0 rounded-2xl"
    aria-labelledby="ed2k-share-history-heading"
  >
    <header class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 px-4 py-3 sm:px-5">
      <div class="flex flex-wrap items-baseline gap-x-3 gap-y-1">
        <h2 id="ed2k-share-history-heading" class="text-base font-semibold">批次历史</h2>
        <p v-if="tasks.length" class="share-history-meta text-xs">已显示 {{ tasks.length }} 批</p>
        <p v-if="hasActiveTasks" class="share-history-meta text-xs">每 5 秒自动更新</p>
      </div>

      <button
        type="button"
        class="share-history-action inline-flex min-h-9 items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium"
        :disabled="refreshing"
        @click="emit('refresh')"
      >
        <IconRefresh :size="15" :class="{ 'animate-spin': refreshing }" aria-hidden="true" />
        <span>{{ refreshing ? '刷新中…' : '刷新列表' }}</span>
      </button>
    </header>

    <p
      v-if="!tasks.length"
      class="share-history-meta share-history-divider px-4 py-8 text-center text-sm"
    >
      暂无分享批次
    </p>

    <div v-else class="share-history-list share-history-divider">
      <ED2KShareBatchCard
        v-for="batch in tasks"
        :key="batch.id"
        :batch="batch"
        :expanded="Boolean(expandedIds[batch.id])"
        :detail="detailsById[batch.id]"
        :detail-loading="Boolean(detailLoadingById[batch.id])"
        :detail-error="detailErrorById[batch.id] ?? ''"
        :busy-action="taskBusyById[batch.id]"
        @toggle-expand="emit('toggle-expand', $event)"
        @reload-detail="emit('reload-detail', $event)"
        @retry="emit('retry', $event)"
        @cleanup="emit('cleanup', $event)"
        @publish-ready="emit('publish-ready', $event)"
      />
    </div>

    <div v-if="hasMore && tasks.length" class="share-history-divider flex items-center justify-center p-3">
      <button
        type="button"
        class="share-history-action inline-flex min-h-9 items-center gap-1.5 rounded-lg px-4 py-2 text-xs font-medium"
        :disabled="loadingMore"
        @click="emit('load-more')"
      >
        <IconLoader2 v-if="loadingMore" :size="15" class="animate-spin" aria-hidden="true" />
        <span>{{ loadingMore ? '加载中…' : '加载更多批次' }}</span>
      </button>
    </div>
  </section>
</template>

<style scoped>
.share-history {
  background: rgb(var(--surface-card));
  border: 1px solid rgb(var(--line-default));
  color: rgb(var(--content-primary));
}

.share-history-meta {
  color: rgb(var(--content-secondary));
}

.share-history-divider,
.share-history-list > :deep(article + article) {
  border-top: 1px solid rgb(var(--line-default));
}

.share-history-action {
  background: rgb(var(--surface-page));
  color: rgb(var(--content-secondary));
  transition: background-color 150ms, color 150ms;
}

.share-history-action:hover:not(:disabled) {
  background: rgb(var(--surface-hover));
  color: rgb(var(--content-primary));
}

.share-history-action:focus-visible {
  outline: 2px solid rgb(var(--focus));
  outline-offset: 2px;
}

.share-history-action:disabled {
  cursor: not-allowed;
  opacity: .55;
}
</style>
