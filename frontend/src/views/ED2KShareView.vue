<script setup lang="ts">
import { computed, toRef } from 'vue'
import { RouterLink } from 'vue-router'
import ManagementLayout from '../components/ManagementLayout.vue'
import P115ActionDialog from '../components/P115ActionDialog.vue'
import ED2KShareHistorySection from '../components/ed2k-share/ED2KShareHistorySection.vue'
import ED2KShareSubmitCard from '../components/ed2k-share/ED2KShareSubmitCard.vue'
import { useED2KShare } from '../composables/useED2KShare'
import { ed2kShareExcludedOnPublishReady } from '../utils/ed2kShare'

const props = defineProps<{
  token: string
}>()

const emit = defineEmits<{
  (e: 'logout'): void
}>()

const {
  loading,
  refreshing,
  loadingMore,
  submitting,
  initialized,
  error,
  notice,
  ready,
  setupMessage,
  defaultOutputDir,
  maxLinks,
  tasks,
  hasMore,
  hasActiveTasks,
  linksText,
  outputDirDraft,
  parsedLinks,
  exceedsMaxLinks,
  pendingSubmission,
  draftMatchesPending,
  expandedIds,
  detailsById,
  detailLoadingById,
  detailErrorById,
  taskBusyById,
  publishDialogTask,
  loadInitial,
  refresh,
  loadMore,
  toggleExpand,
  refreshTaskDetail,
  submitDraft,
  retryPendingSubmission,
  discardPendingSubmission,
  retryTask,
  openPublishReadyDialog,
  closePublishReadyDialog,
  confirmPublishReady,
} = useED2KShare(toRef(props, 'token'), () => emit('logout'))

const publishDialogExcludedCount = computed(() =>
  publishDialogTask.value ? ed2kShareExcludedOnPublishReady(publishDialogTask.value) : 0,
)

const publishDialogSubmitting = computed(() =>
  Boolean(publishDialogTask.value && taskBusyById.value[publishDialogTask.value.id] === 'publish-ready'),
)
</script>

<template>
  <ManagementLayout
    title="ED2K 转 115 分享"
    description="粘贴 ED2K 链接创建单个 115 分享，并为每个有效文件生成 .strm。"
    :parent="{ label: '115 网盘', to: '/115' }"
    @logout="emit('logout')"
  >
    <template #actions>
      <button
        type="button"
        class="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 py-1.5 text-xs font-medium text-slate-700 shadow-sm transition hover:bg-slate-50 disabled:cursor-not-allowed disabled:opacity-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200 dark:hover:bg-slate-700"
        :disabled="loading || refreshing"
        @click="initialized ? refresh() : loadInitial()"
      >
        <!-- Tabler: refresh -->
        <svg
          class="h-4 w-4"
          :class="{ 'animate-spin': loading || refreshing }"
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
        <span>{{ refreshing ? '刷新中…' : '刷新状态' }}</span>
      </button>
    </template>

    <div class="space-y-4">
      <!-- 全局错误提示 -->
      <div
        v-if="error"
        role="alert"
        class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-red-200 bg-red-50 px-3.5 py-2.5 text-xs text-red-700 dark:border-red-800/80 dark:bg-red-950/50 dark:text-red-300"
      >
        <span>{{ error }}</span>
        <button
          v-if="!initialized"
          type="button"
          class="rounded-md border border-red-200 bg-white/80 px-2.5 py-1 text-xs font-medium text-red-700 transition hover:bg-white dark:border-red-700 dark:bg-slate-900 dark:text-red-300"
          :disabled="loading"
          @click="loadInitial"
        >
          重新加载
        </button>
      </div>

      <!-- 操作反馈提示 -->
      <p
        v-if="notice"
        role="status"
        class="rounded-xl border border-emerald-200 bg-emerald-50 px-3.5 py-2.5 text-xs text-emerald-700 dark:border-emerald-800/80 dark:bg-emerald-950/40 dark:text-emerald-300"
      >
        {{ notice }}
      </p>

      <!-- 前置设置缺失提醒与快捷入口 -->
      <div
        v-if="initialized && !ready"
        role="region"
        aria-label="配置未就绪提醒"
        class="rounded-2xl border border-amber-200 bg-amber-50/90 p-4 text-xs text-amber-900 dark:border-amber-800/80 dark:bg-amber-950/40 dark:text-amber-200"
      >
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div class="flex min-w-0 flex-1 items-start gap-2">
            <!-- Tabler: alert-triangle -->
            <svg
              class="mt-0.5 h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="1.8"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
            >
              <path d="M12 9v4" />
              <path d="M10.363 3.591l-8.106 13.534a1.914 1.914 0 0 0 1.636 2.871h16.214a1.914 1.914 0 0 0 1.636 -2.87l-8.106 -13.536a1.914 1.914 0 0 0 -3.274 0z" />
              <path d="M12 16h.01" />
            </svg>
            <div class="min-w-0 space-y-1">
              <p class="font-medium">当前尚未完成 ED2K 转 115 分享前置配置</p>
              <p class="text-amber-800/90 dark:text-amber-200/90">
                {{ setupMessage || '请先在 115 助手登录账号，并在 115 分享 STRM 完成默认输出目录等相关设置。' }}
              </p>
            </div>
          </div>

          <div class="flex shrink-0 flex-wrap items-center gap-2">
            <RouterLink
              to="/115/share"
              class="inline-flex items-center gap-1 rounded-lg border border-amber-300 bg-white px-2.5 py-1.5 text-xs font-medium text-amber-900 transition hover:bg-amber-50 dark:border-amber-700 dark:bg-slate-900 dark:text-amber-200 dark:hover:bg-slate-800"
            >
              前往 115 分享 STRM
            </RouterLink>
            <RouterLink
              to="/helper115"
              class="inline-flex items-center gap-1 rounded-lg border border-amber-300 bg-white px-2.5 py-1.5 text-xs font-medium text-amber-900 transition hover:bg-amber-50 dark:border-amber-700 dark:bg-slate-900 dark:text-amber-200 dark:hover:bg-slate-800"
            >
              前往 115 助手
            </RouterLink>
          </div>
        </div>
      </div>

      <!-- 首次加载占位 -->
      <p
        v-if="loading && !initialized"
        role="status"
        class="rounded-2xl border border-slate-200 bg-white py-10 text-center text-xs text-slate-500 shadow-sm dark:border-slate-700 dark:bg-slate-900 dark:text-slate-400"
      >
        正在读取 ED2K 转 115 分享配置与历史批次…
      </p>

      <template v-else-if="initialized">
        <ED2KShareSubmitCard
          v-model:links-text="linksText"
          v-model:output-dir="outputDirDraft"
          :token="token"
          :default-output-dir="defaultOutputDir"
          :parsed-count="parsedLinks.length"
          :max-links="maxLinks"
          :exceeds-max-links="exceedsMaxLinks"
          :ready="ready"
          :submitting="submitting"
          :pending-submission="pendingSubmission"
          :draft-matches-pending="draftMatchesPending"
          @submit="submitDraft"
          @retry-pending="retryPendingSubmission"
          @discard-pending="discardPendingSubmission"
        />

        <ED2KShareHistorySection
          :tasks="tasks"
          :has-more="hasMore"
          :has-active-tasks="hasActiveTasks"
          :refreshing="refreshing"
          :loading-more="loadingMore"
          :expanded-ids="expandedIds"
          :details-by-id="detailsById"
          :detail-loading-by-id="detailLoadingById"
          :detail-error-by-id="detailErrorById"
          :task-busy-by-id="taskBusyById"
          @refresh="refresh"
          @load-more="loadMore"
          @toggle-expand="toggleExpand"
          @reload-detail="refreshTaskDetail($event)"
          @retry="retryTask"
          @publish-ready="openPublishReadyDialog"
        />
      </template>
    </div>

    <!-- 部分提交确认弹窗：复用现有 P115ActionDialog（title / @close / 默认与 footer 插槽） -->
    <P115ActionDialog
      v-if="publishDialogTask"
      :title="`确认只分享已就绪 ${publishDialogTask.readyCount} 条`"
      @close="closePublishReadyDialog"
    >
      <div class="space-y-2.5 text-xs leading-5 text-slate-600 dark:text-slate-300">
        <p>
          当前批次共 <strong class="text-slate-900 dark:text-slate-100">{{ publishDialogTask.total }}</strong> 条，将仅把已就绪的
          <strong class="text-emerald-700 dark:text-emerald-400">{{ publishDialogTask.readyCount }}</strong> 条合并发布为单个 115 分享并生成对应 <code>.strm</code>。
        </p>
        <p class="rounded-lg border border-amber-200 bg-amber-50/80 px-3 py-2 text-amber-900 dark:border-amber-800/70 dark:bg-amber-950/40 dark:text-amber-200">
          其余 <strong>{{ publishDialogExcludedCount }}</strong> 条未就绪条目将被排除。STRM 写入成功后回收分享目录；离线暂存目录会等剩余任务结束后回收。
        </p>
        <p class="break-all text-[11px] text-slate-500 dark:text-slate-400">
          输出目录：{{ publishDialogTask.outputDir || '默认目录' }}
        </p>
      </div>

      <template #footer>
        <button
          type="button"
          class="rounded-lg border border-slate-200 bg-white px-3 py-1.5 text-xs font-medium text-slate-700 transition hover:bg-slate-50 disabled:cursor-not-allowed disabled:opacity-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200 dark:hover:bg-slate-700"
          :disabled="publishDialogSubmitting"
          @click="closePublishReadyDialog"
        >
          取消
        </button>
        <button
          type="button"
          class="inline-flex items-center gap-1.5 rounded-lg bg-amber-600 px-3 py-1.5 text-xs font-medium text-white transition hover:bg-amber-700 disabled:cursor-not-allowed disabled:opacity-50 dark:bg-amber-500 dark:text-slate-950 dark:hover:bg-amber-400"
          :disabled="publishDialogSubmitting"
          @click="confirmPublishReady"
        >
          <svg
            v-if="publishDialogSubmitting"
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
          <span>{{ publishDialogSubmitting ? '提交中…' : `确认只分享已就绪 ${publishDialogTask.readyCount} 条` }}</span>
        </button>
      </template>
    </P115ActionDialog>
  </ManagementLayout>
</template>
