<script setup lang="ts">
import ED2KShareBatchCard from './ED2KShareBatchCard.vue'
import type {
  ED2KShareBatchDetail,
  ED2KShareBatchSummary,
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
  (e: 'publish-ready', batch: ED2KShareBatchSummary): void
}>()
</script>

<template>
  <section
    class="rounded-2xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-700 dark:bg-slate-900 sm:p-5"
    aria-label="批次历史"
  >
    <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
      <div class="flex flex-wrap items-center gap-2">
        <h2 class="flex items-center gap-2 text-sm font-semibold text-slate-900 dark:text-slate-100">
          <!-- Tabler: history -->
          <svg
            class="h-4 w-4 shrink-0 text-slate-500 dark:text-slate-400"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="1.8"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
          >
            <path d="M12 8l0 4l2 2" />
            <path d="M3.05 11a9 9 0 1 1 .5 4m-.5 5v-5h5" />
          </svg>
          <span>批次历史</span>
          <span class="rounded-full bg-slate-100 px-2 py-0.5 text-[11px] font-medium text-slate-600 dark:bg-slate-800 dark:text-slate-300">
            {{ tasks.length }}
          </span>
        </h2>

        <span
          v-if="hasActiveTasks"
          class="inline-flex items-center gap-1 rounded-full bg-blue-50 px-2 py-0.5 text-[11px] text-blue-700 dark:bg-blue-950/50 dark:text-blue-300"
        >
          <span class="h-1.5 w-1.5 rounded-full bg-blue-500 animate-pulse" aria-hidden="true" />
          <span>每 5 秒自动更新</span>
        </span>
      </div>

      <button
        type="button"
        class="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-2.5 py-1.5 text-xs font-medium text-slate-700 transition hover:bg-slate-50 disabled:cursor-not-allowed disabled:opacity-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200 dark:hover:bg-slate-700"
        :disabled="refreshing"
        @click="emit('refresh')"
      >
        <!-- Tabler: refresh -->
        <svg
          class="h-3.5 w-3.5"
          :class="{ 'animate-spin': refreshing }"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          stroke-width="1.8"
          stroke-linecap="round"
          stroke-linejoin="round"
          aria-hidden="true"
        >
          <path d="M20 11a8.1 8.1 0 0 0 -15.5 -2m-.5 -4v4h4" />
          <path d="M4 13a8.1 8.1 0 0 0 15.5 2m.5 4v-4h-4" />
        </svg>
        <span>{{ refreshing ? '刷新中…' : '刷新列表' }}</span>
      </button>
    </div>

    <p
      v-if="!tasks.length"
      class="rounded-xl border border-dashed border-slate-200 py-8 text-center text-xs text-slate-500 dark:border-slate-700 dark:text-slate-400"
    >
      暂无 ED2K 转 115 分享批次记录。
    </p>

    <div v-else class="space-y-3">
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
        @publish-ready="emit('publish-ready', $event)"
      />
    </div>

    <div v-if="tasks.length" class="mt-4 flex items-center justify-center">
      <button
        v-if="hasMore"
        type="button"
        class="inline-flex items-center gap-1.5 rounded-xl border border-slate-200 bg-slate-50 px-4 py-2 text-xs font-medium text-slate-700 transition hover:bg-slate-100 disabled:cursor-not-allowed disabled:opacity-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200 dark:hover:bg-slate-700"
        :disabled="loadingMore"
        @click="emit('load-more')"
      >
        <svg
          v-if="loadingMore"
          class="h-3.5 w-3.5 animate-spin"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          stroke-width="2"
          stroke-linecap="round"
          stroke-linejoin="round"
          aria-hidden="true"
        >
          <path d="M12 3a9 9 0 1 0 9 9" />
        </svg>
        <span>{{ loadingMore ? '加载中…' : '加载更多批次' }}</span>
      </button>
      <span v-else class="text-[11px] text-slate-400 dark:text-slate-500">
        已显示全部历史批次
      </span>
    </div>
  </section>
</template>
