<script setup lang="ts">
import { computed, ref, toRef } from 'vue'
import { RouterLink } from 'vue-router'
import ManagementLayout from '../components/ManagementLayout.vue'
import P115ActionDialog from '../components/P115ActionDialog.vue'
import ED2KCleanupDialog from '../components/ED2KCleanupDialog.vue'
import ED2KRelayJobsPanel from '../components/ED2KRelayJobsPanel.vue'
import ED2KShareHistorySection from '../components/ed2k-share/ED2KShareHistorySection.vue'
import ED2KShareSubmitCard from '../components/ed2k-share/ED2KShareSubmitCard.vue'
import { useED2KShare } from '../composables/useED2KShare'
import { relaySourceLabel } from '../utils/ed2kRelay'
import { ed2kShareExcludedOnPublishReady, ed2kShareOutputDirectoryLabel } from '../utils/ed2kShare'

const props = defineProps<{
  token: string
}>()

const emit = defineEmits<{
  (e: 'logout'): void
}>()

const relayPanel = ref<InstanceType<typeof ED2KRelayJobsPanel>>()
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
  cleanupDialog,
  cleanupBusy,
  openCleanupDialog,
  confirmCleanup,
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
} = useED2KShare(toRef(props, 'token'), () => emit('logout'), () => relayPanel.value?.refresh())

const cleanupAction = computed(() => {
  if (cleanupDialog.value?.blocker) return '清理旧阻塞并重试'
  return cleanupDialog.value?.task.status === 'attention' ? '放弃并清理' : '删除记录'
})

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
    description="每批创建一个 115 分享，并为每个有效文件生成 STRM。"
    :parent="{ label: '115 网盘', to: '/115' }"
    @logout="emit('logout')"
  >
    <div class="space-y-5">
      <!-- 全局错误提示 -->
      <div
        v-if="error"
        role="alert"
        class="share-page-error flex flex-wrap items-center justify-between gap-2 rounded-xl px-4 py-3 text-sm"
      >
        <span>{{ error }}</span>
        <button
          v-if="!initialized"
          type="button"
          class="share-page-feedback-action rounded-lg px-3 py-1.5 text-xs font-medium"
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
        class="share-page-notice rounded-xl px-4 py-3 text-sm"
      >
        {{ notice }}
      </p>

      <!-- 前置设置缺失提醒与快捷入口 -->
      <div
        v-if="initialized && !ready"
        role="region"
        aria-label="配置未就绪提醒"
        class="share-page-setup rounded-xl p-4 text-sm"
      >
        <div class="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
          <div class="flex min-w-0 flex-1 items-start gap-2">
            <svg
              class="mt-0.5 h-4 w-4 shrink-0"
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
              <p class="font-medium">分享配置未就绪</p>
              <p>
                {{ setupMessage || '请在 115 助手登录主账号，并完成 115 分享 STRM 设置。' }}
              </p>
            </div>
          </div>

          <div class="flex shrink-0 flex-wrap items-center gap-2">
            <RouterLink
              to="/115/share"
              class="share-page-feedback-action rounded-lg px-3 py-1.5 text-xs font-medium"
            >
              前往 115 分享 STRM
            </RouterLink>
            <RouterLink
              to="/helper115"
              class="share-page-feedback-action rounded-lg px-3 py-1.5 text-xs font-medium"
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
        class="share-page-loading rounded-2xl py-10 text-center text-sm"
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
          @cleanup="openCleanupDialog"
          @publish-ready="openPublishReadyDialog"
        />
      </template>
      <ED2KRelayJobsPanel ref="relayPanel" :token="token" @changed="refresh" />
    </div>

    <ED2KCleanupDialog v-if="cleanupDialog" :action="cleanupAction" :busy="cleanupBusy"
      @close="cleanupDialog = undefined" @confirm="confirmCleanup">
      <template v-if="cleanupDialog.blocker">
        <p class="font-medium">{{ relaySourceLabel(cleanupDialog.blocker.sourceModule) }}，{{ cleanupDialog.blocker.name }}</p>
        <p class="text-xs text-content-secondary">目标目录：{{ cleanupDialog.blocker.primaryTargetPath || '未记录' }}</p>
        <p>将放弃阻塞当前文件的旧中转任务，自动清理小号里本系统自建的残留临时目录与离线记录，不会删除主账号文件。</p>
        <p>{{ cleanupDialog.task.canRetry ? '解除阻塞后会自动重试当前分享批次。' : '当前批次暂不可重试，解除阻塞后会刷新批次明细。' }}</p>
      </template>
      <template v-else>
        <p class="font-medium">批次 {{ cleanupDialog.task.id.slice(0, 8) }}，共 {{ cleanupDialog.task.total }} 个文件</p>
        <p v-if="cleanupDialog.task.status === 'attention'">将删除本地批次记录，解除关联中转阻塞，并自动清理小号里本系统自建的残留临时目录与离线记录。不会删除主账号文件、已生成的 115 分享或本地 STRM。</p>
        <p v-else>仅删除本条本地历史记录，不会删除已生成的 115 分享链接或本地 STRM 文件。</p>
      </template>
    </ED2KCleanupDialog>

    <!-- 部分提交确认弹窗：复用现有 P115ActionDialog（title / @close / 默认与 footer 插槽） -->
    <P115ActionDialog
      v-if="publishDialogTask"
      :title="`确认只分享已就绪 ${publishDialogTask.readyCount} 条`"
      @close="closePublishReadyDialog"
    >
      <div class="space-y-2.5 text-xs leading-5 text-slate-600 dark:text-slate-300">
        <p>
          当前批次共 <strong class="text-content-primary">{{ publishDialogTask.total }}</strong> 个文件，只为已就绪的
          <strong class="text-status-success">{{ publishDialogTask.readyCount }}</strong> 个文件创建一个 115 分享，并为每个文件生成 STRM。
          发布成功并写入 STRM 后，系统会按原规则将主账号下本批次创建的分享工作目录移入回收站。
        </p>
        <p class="rounded-lg border border-amber-200 bg-amber-50/80 px-3 py-2 text-amber-900 dark:border-amber-800/70 dark:bg-amber-950/40 dark:text-amber-200">
          其余 <strong>{{ publishDialogExcludedCount }}</strong> 个文件将被排除。系统会自动取消被排除项的未完成中转任务，并清理小号里本系统自建的临时目录与离线记录。清理小号临时残留不会影响主账号的其他文件。
        </p>
        <p class="break-all text-[11px] text-slate-500 dark:text-slate-400">
          输出目录：{{ ed2kShareOutputDirectoryLabel(publishDialogTask.outputDir) }}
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

<style scoped>
.share-page-error {
  background: rgb(var(--status-danger-surface));
  color: rgb(var(--status-danger));
}

.share-page-notice {
  background: rgb(var(--status-success-surface));
  color: rgb(var(--status-success));
}

.share-page-setup {
  background: rgb(var(--status-warning-surface));
  color: rgb(var(--status-warning));
}

.share-page-feedback-action {
  color: inherit;
  background: rgb(var(--surface-card));
}

.share-page-feedback-action:hover:not(:disabled) {
  background: rgb(var(--surface-hover));
}

.share-page-feedback-action:focus-visible {
  outline: 2px solid rgb(var(--focus));
  outline-offset: 2px;
}

.share-page-loading {
  color: rgb(var(--content-secondary));
  background: rgb(var(--surface-card));
}
</style>
