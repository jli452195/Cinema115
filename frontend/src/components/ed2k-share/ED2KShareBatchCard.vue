<script setup lang="ts">
import { onBeforeUnmount, ref } from 'vue'
import { copyText } from '../../utils/clipboard'
import {
  ed2kDate,
  ed2kShareBatchStatusLabel,
  ed2kShareBatchStatusTone,
  ed2kShareItemStatusLabel,
  ed2kShareItemStatusTone,
  ed2kSize,
  isED2KShareBatchActive,
} from '../../utils/ed2kShare'
import type {
  ED2KShareBatchDetail,
  ED2KShareBatchSummary,
  ED2KShareTaskBusyAction,
} from '../../types/ed2kShare'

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
  (e: 'publish-ready', batch: ED2KShareBatchSummary): void
}>()

const copied = ref(false)
const copyFailed = ref(false)
let copyTimer: ReturnType<typeof setTimeout> | null = null

async function copyShareUrl() {
  if (!props.batch.shareUrl) return
  const ok = await copyText(props.batch.shareUrl).then(() => true, () => false)
  copied.value = ok
  copyFailed.value = !ok
  if (copyTimer) clearTimeout(copyTimer)
  copyTimer = setTimeout(() => {
    copied.value = false
    copyFailed.value = false
    copyTimer = null
  }, 2000)
}

onBeforeUnmount(() => {
  if (copyTimer) clearTimeout(copyTimer)
})

function batchBadgeClass(status: ED2KShareBatchSummary['status']): string {
  const tone = ed2kShareBatchStatusTone(status)
  if (tone === 'success') {
    return 'bg-emerald-50 text-emerald-700 ring-emerald-200 dark:bg-emerald-950/50 dark:text-emerald-300 dark:ring-emerald-800/80'
  }
  if (tone === 'warning') {
    return 'bg-amber-50 text-amber-700 ring-amber-200 dark:bg-amber-950/50 dark:text-amber-300 dark:ring-amber-800/80'
  }
  return 'bg-blue-50 text-blue-700 ring-blue-200 dark:bg-blue-950/50 dark:text-blue-300 dark:ring-blue-800/80'
}

function itemBadgeClass(status: ED2KShareBatchDetail['items'][number]['status']): string {
  const tone = ed2kShareItemStatusTone(status)
  switch (tone) {
    case 'success':
      return 'bg-emerald-50 text-emerald-700 dark:bg-emerald-950/50 dark:text-emerald-300'
    case 'danger':
      return 'bg-red-50 text-red-700 dark:bg-red-950/50 dark:text-red-300'
    case 'muted':
      return 'bg-slate-100 text-slate-500 dark:bg-slate-800 dark:text-slate-400'
    case 'info':
      return 'bg-blue-50 text-blue-700 dark:bg-blue-950/50 dark:text-blue-300'
    default:
      return 'bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-300'
  }
}
</script>

<template>
  <article
    class="rounded-xl border border-slate-200 bg-white transition hover:border-slate-300 dark:border-slate-700/90 dark:bg-slate-900 dark:hover:border-slate-600"
  >
    <div class="p-3.5 sm:p-4">
      <!-- 顶部：状态、批次标识、核心计数与操作按钮 -->
      <div class="flex flex-wrap items-start justify-between gap-2.5">
        <div class="min-w-0 flex-1 space-y-1.5">
          <div class="flex flex-wrap items-center gap-2">
            <span
              class="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-xs font-medium ring-1 ring-inset"
              :class="batchBadgeClass(batch.status)"
            >
              <!-- 活跃状态展示旋转加载图标 -->
              <svg
                v-if="isED2KShareBatchActive(batch.status)"
                class="h-3 w-3 animate-spin"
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
              <span>{{ ed2kShareBatchStatusLabel(batch.status) }}</span>
            </span>

            <span class="font-mono text-xs text-slate-500 dark:text-slate-400" :title="batch.id">
              #{{ batch.id }}
            </span>

          </div>

          <!-- 紧凑统计指标行 -->
          <div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-slate-600 dark:text-slate-300">
            <span>
              就绪/总数：<strong class="font-semibold text-slate-900 dark:text-slate-100">{{ batch.readyCount }} / {{ batch.total }}</strong>
            </span>
            <span
              :class="batch.failedCount > 0 ? 'text-red-600 dark:text-red-400' : 'text-slate-500 dark:text-slate-400'"
            >
              失败：<strong>{{ batch.failedCount }}</strong>
            </span>
            <span class="text-slate-500 dark:text-slate-400">
              排除：<strong>{{ batch.excludedCount }}</strong>
            </span>
            <span
              :class="batch.written > 0 ? 'text-emerald-700 dark:text-emerald-400' : 'text-slate-500 dark:text-slate-400'"
            >
              已写入：<strong>{{ batch.written }}</strong>
            </span>
          </div>

          <!-- 目录与时间元数据 -->
          <div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-slate-500 dark:text-slate-400">
            <span class="inline-flex min-w-0 items-center gap-1" :title="batch.outputDir">
              <!-- Tabler: folder -->
              <svg
                class="h-3.5 w-3.5 shrink-0"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="1.8"
                stroke-linecap="round"
                stroke-linejoin="round"
                aria-hidden="true"
              >
                <path d="M5 4h4l3 3h7a2 2 0 0 1 2 2v8a2 2 0 0 1 -2 2h-14a2 2 0 0 1 -2 -2v-11a2 2 0 0 1 2 -2" />
              </svg>
              <span class="truncate">{{ batch.outputDir || '默认目录' }}</span>
            </span>
            <span>创建：{{ ed2kDate(batch.createdAt) }}</span>
            <span>更新：{{ ed2kDate(batch.updatedAt) }}</span>
          </div>
        </div>

        <!-- 批次动作区：严格由 canRetry / canPublishReady 控制 -->
        <div class="flex max-w-full shrink-0 flex-wrap items-center gap-1.5">
          <button
            v-if="batch.canRetry"
            type="button"
            class="inline-flex items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 py-1.5 text-xs font-medium text-slate-700 transition hover:bg-slate-50 disabled:cursor-not-allowed disabled:opacity-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200 dark:hover:bg-slate-700"
            :disabled="Boolean(busyAction)"
            :title="batch.shareUrl ? '重试将复用已有分享链接' : '重试当前批次'"
            @click="emit('retry', batch)"
          >
            <!-- Tabler: refresh -->
            <svg
              class="h-3.5 w-3.5"
              :class="{ 'animate-spin': busyAction === 'retry' }"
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
            <span>{{ busyAction === 'retry' ? '重试中…' : '重试' }}</span>
          </button>

          <button
            v-if="batch.canPublishReady"
            type="button"
            class="inline-flex items-center gap-1 rounded-lg bg-amber-600 px-2.5 py-1.5 text-xs font-medium text-white transition hover:bg-amber-700 disabled:cursor-not-allowed disabled:opacity-50 dark:bg-amber-500 dark:text-slate-950 dark:hover:bg-amber-400"
            :disabled="Boolean(busyAction)"
            @click="emit('publish-ready', batch)"
          >
            <!-- Tabler: share -->
            <svg
              class="h-3.5 w-3.5"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="1.8"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
            >
              <path d="M6 12m-3 0a3 3 0 1 0 6 0a3 3 0 1 0 -6 0" />
              <path d="M18 6m-3 0a3 3 0 1 0 6 0a3 3 0 1 0 -6 0" />
              <path d="M18 18m-3 0a3 3 0 1 0 6 0a3 3 0 1 0 -6 0" />
              <path d="M8.7 10.7l6.6 -3.4" />
              <path d="M8.7 13.3l6.6 3.4" />
            </svg>
            <span>
              {{ busyAction === 'publish-ready' ? '提交中…' : `只分享已就绪 ${batch.readyCount} 条` }}
            </span>
          </button>

          <button
            type="button"
            class="inline-flex items-center gap-1 rounded-lg border border-slate-200 bg-slate-50 px-2.5 py-1.5 text-xs font-medium text-slate-700 transition hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800/80 dark:text-slate-300 dark:hover:bg-slate-800"
            :aria-expanded="expanded"
            @click="emit('toggle-expand', batch.id)"
          >
            <span>{{ expanded ? '收起明细' : '展开明细' }}</span>
            <!-- Tabler: chevron-down -->
            <svg
              class="h-3.5 w-3.5 transition-transform"
              :class="{ 'rotate-180': expanded }"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="1.8"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
            >
              <path d="M6 9l6 6l6 -6" />
            </svg>
          </button>
        </div>
      </div>

      <!-- 后端状态消息 -->
      <p
        v-if="batch.message"
        class="mt-2.5 rounded-lg bg-slate-50 px-2.5 py-1.5 text-xs leading-5 text-slate-700 dark:bg-slate-800/70 dark:text-slate-300"
      >
        {{ batch.message }}
      </p>

      <!-- 115 分享链接栏：支持新标签页打开与一键复制 -->
      <div
        v-if="batch.shareUrl"
        class="mt-2.5 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-slate-200 bg-slate-50 px-2.5 py-1.5 text-xs dark:border-slate-700 dark:bg-slate-800/70"
      >
        <div class="flex min-w-0 flex-1 items-center gap-1.5">
          <!-- Tabler: external-link -->
          <svg
            class="h-3.5 w-3.5 shrink-0 text-slate-500 dark:text-slate-400"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="1.8"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
          >
            <path d="M12 6h-6a2 2 0 0 0 -2 2v10a2 2 0 0 0 2 2h10a2 2 0 0 0 2 -2v-6" />
            <path d="M11 13l9 -9" />
            <path d="M15 4h5v5" />
          </svg>
          <span class="min-w-0 truncate font-mono" :title="batch.shareUrl">
            {{ batch.shareUrl }}
          </span>
        </div>

        <div class="flex shrink-0 items-center gap-1.5">
          <a
            :href="batch.shareUrl"
            target="_blank"
            rel="noopener noreferrer"
            class="rounded-md px-2 py-1 text-[11px] font-medium text-blue-700 transition hover:bg-blue-100 dark:text-blue-300 dark:hover:bg-blue-900/50"
          >
            打开
          </a>
          <button
            type="button"
            class="inline-flex items-center gap-1 rounded-md border border-emerald-200 bg-white px-2 py-1 text-[11px] font-medium text-emerald-700 transition hover:bg-emerald-50 dark:border-emerald-800 dark:bg-slate-900 dark:text-emerald-300 dark:hover:bg-emerald-950/60"
            @click="copyShareUrl"
          >
            <!-- Tabler: check / copy -->
            <svg
              v-if="copied"
              class="h-3 w-3"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="2"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
            >
              <path d="M5 12l5 5l10 -10" />
            </svg>
            <svg
              v-else
              class="h-3 w-3"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="1.8"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
            >
              <path d="M7 7m0 2.667a2.667 2.667 0 0 1 2.667 -2.667h8.666a2.667 2.667 0 0 1 2.667 2.667v8.666a2.667 2.667 0 0 1 -2.667 2.667h-8.666a2.667 2.667 0 0 1 -2.667 -2.667z" />
              <path d="M4.012 16.737a2.005 2.005 0 0 1 -1.012 -1.737v-10c0 -1.1 .9 -2 2 -2h10c.75 0 1.158 .385 1.5 1" />
            </svg>
            <span>{{ copied ? '已复制' : copyFailed ? '复制失败' : '复制链接' }}</span>
          </button>
        </div>
      </div>
    </div>

    <!-- 展开的条目详情区域：按需懒加载 -->
    <div
      v-if="expanded"
      class="border-t border-slate-200 bg-slate-50/70 px-3.5 py-3 dark:border-slate-800 dark:bg-slate-950/40 sm:px-4"
    >
      <div v-if="detailLoading && !detail" class="flex items-center gap-2 py-2 text-xs text-slate-500 dark:text-slate-400">
        <svg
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
        <span>正在加载条目详情…</span>
      </div>

      <div
        v-else-if="detailError && !detail"
        role="alert"
        class="flex flex-wrap items-center justify-between gap-2 text-xs text-red-600 dark:text-red-400"
      >
        <span>{{ detailError }}</span>
        <button
          type="button"
          class="rounded-md border border-red-200 px-2 py-1 text-[11px] font-medium hover:bg-red-50 dark:border-red-800 dark:hover:bg-red-950/50"
          @click="emit('reload-detail', batch.id)"
        >
          重试加载
        </button>
      </div>

      <template v-else-if="detail">
        <div class="mb-2 flex items-center justify-between gap-2">
          <span class="text-[11px] font-medium text-slate-500 dark:text-slate-400">
            文件条目（{{ detail.items.length }}）
          </span>
          <button
            type="button"
            class="text-[11px] text-slate-500 transition hover:text-slate-700 disabled:opacity-50 dark:text-slate-400 dark:hover:text-slate-200"
            :disabled="detailLoading"
            @click="emit('reload-detail', batch.id)"
          >
            {{ detailLoading ? '刷新中…' : '刷新明细' }}
          </button>
        </div>

        <p v-if="detailError" role="alert" class="mb-2 text-xs text-red-600 dark:text-red-400">
          {{ detailError }}
        </p>

        <p v-if="!detail.items.length" class="py-2 text-xs text-slate-500 dark:text-slate-400">
          当前批次暂无文件条目记录。
        </p>

        <ul v-else class="divide-y divide-slate-200/80 dark:divide-slate-800">
          <li
            v-for="item in detail.items"
            :key="item.id"
            class="flex flex-wrap items-start justify-between gap-x-3 gap-y-1 py-2 text-xs first:pt-0 last:pb-0"
          >
            <div class="min-w-0 flex-1">
              <p class="break-all font-medium text-slate-800 dark:text-slate-200">
                {{ item.name }}
              </p>
              <p v-if="item.message" class="mt-0.5 text-[11px] text-slate-500 dark:text-slate-400">
                {{ item.message }}
              </p>
            </div>
            <div class="flex shrink-0 items-center gap-2">
              <span class="font-mono text-[11px] text-slate-500 dark:text-slate-400">
                {{ ed2kSize(item.size) }}
              </span>
              <span
                class="inline-flex rounded-full px-2 py-0.5 text-[11px] font-medium"
                :class="itemBadgeClass(item.status)"
              >
                {{ ed2kShareItemStatusLabel(item.status) }}
              </span>
            </div>
          </li>
        </ul>
      </template>
    </div>
  </article>
</template>
