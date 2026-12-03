import { computed, reactive, ref, shallowRef } from 'vue'
import {
  createED2KShareTask, getED2KShareErrorCode, getED2KShareErrorMessage,
  getED2KShareErrorStatus, isED2KShareUnknownOutcomeError,
} from '../lib/ed2k-share-api'
import { ed2kRequestID, sameED2KSharePayload } from '../utils/ed2kShare'
import type { ED2KShareBatchDetail, ED2KShareCreateTaskPayload } from '../types/ed2kShare'
import type { TelegramFile } from '../utils/telegramFiles'
import type { TelegramFileActionStatus } from './useTelegramFileActions'
import { clearPortalSession } from './usePortalAuth'
import { useToast } from './useToast'

const MAX_BATCH_LINKS = 100

interface Submission {
  payload: ED2KShareCreateTaskPayload
  fileIDs: string[]
}

export interface TelegramED2KShareFooterStatus {
  tone: 'success' | 'warning'
  message: string
  taskLinkLabel: string
  canRetryBatch?: boolean
  dismissible?: boolean
}

export function useTelegramED2KShare(
  token: string,
  lifecycle: AbortSignal,
  isExternalBusy: () => boolean,
  onOpenTasks?: () => void,
) {
  const toast = useToast()
  const submitting = ref(false)
  const submittingBatch = ref(false)
  const rows = reactive<Record<string, TelegramFileActionStatus>>({})
  const pendingRows = reactive<Record<string, Submission>>({})
  const pendingBatch = shallowRef<Submission>()
  const lastAcceptedBatch = shallowRef<ReadonlySet<string>>()
  const footerFeedback = shallowRef<TelegramED2KShareFooterStatus>()
  const unavailable = () => submitting.value || lifecycle.aborted || isExternalBusy()

  // 固定底栏常驻状态：优先展示待核对原批次（清空勾选或变更筛选后仍可核实），其次展示最近一次批量结果/配置入口。
  const footerStatus = computed<TelegramED2KShareFooterStatus | undefined>(() => {
    if (pendingBatch.value) {
      return {
        tone: 'warning',
        message: `分享批次结果待核对（共 ${pendingBatch.value.payload.links.length} 条）`,
        taskLinkLabel: '查看分享任务',
        canRetryBatch: true,
      }
    }
    return footerFeedback.value
  })

  function taskAction(label: string) {
    return onOpenTasks ? { label, onClick: onOpenTasks } : undefined
  }

  // 单条和批量共用提交锁与错误分类；结果不明时保留原 requestId 与完整 payload 供核实。
  async function submit(
    submission: Submission,
    retry: boolean,
    isBatch: boolean,
    received: (task: ED2KShareBatchDetail) => void,
    failed: (message: string, unknown: boolean, needsConfig: boolean) => void,
  ) {
    submitting.value = true
    submittingBatch.value = isBatch
    try {
      const signal = AbortSignal.any([lifecycle, AbortSignal.timeout(20000)])
      const { task } = await createED2KShareTask(token, submission.payload, signal)
      if (lifecycle.aborted) return
      if (!task?.id || !Number.isSafeInteger(task.revision)) throw new Error('未收到完整的分享任务回执')
      received(task)
      const message = retry
        ? `已核实原批次（共 ${task.total} 条），未重复新建。`
        : `已入队（共 ${task.total} 条），正在后台创建 115 分享并生成 STRM。`
      toast.success(message, { title: '分享 STRM 已入队', action: taskAction('查看分享任务') })
    } catch (err) {
      if (lifecycle.aborted) return
      const status = getED2KShareErrorStatus(err)
      const unknown = isED2KShareUnknownOutcomeError(err) || (retry && (status === 401 || status === 403))
      const needsConfig = getED2KShareErrorCode(err) === 'setup_not_ready'
      const message = unknown && status !== 401 && status !== 403
        ? '提交结果待核对，已保留原请求编号，请点击「核实原批次」确认。'
        : getED2KShareErrorMessage(err, '提交分享 STRM 失败')
      failed(message, unknown, needsConfig)
      if (needsConfig) {
        toast.warning(message, { title: '需要完成配置', action: taskAction('前往配置') })
      } else if (unknown) {
        toast.warning(message, { title: '提交结果待核对' })
      } else {
        toast.error(message, { title: '分享 STRM 失败' })
      }
      if (status === 401) clearPortalSession(token)
    } finally {
      submitting.value = false
      submittingBatch.value = false
    }
  }

  function submitSingle(file: TelegramFile) {
    if (unavailable() || rows[file.id]?.success) return
    if (pendingBatch.value?.fileIDs.includes(file.id)) {
      toast.warning('此文件属于待核对的分享批次，请从底栏点击「核实原批次」。', { title: '存在待核对批次' })
      return
    }

    const original = pendingRows[file.id]
    const submission: Submission = original ?? {
      payload: { requestId: ed2kRequestID(), links: [file.url] },
      fileIDs: [file.id],
    }
    rows[file.id] = { busy: true }
    void submit(submission, !!original, false, () => {
      rows[file.id] = { success: true }
      delete pendingRows[file.id]
    }, (message, unknown, needsConfig) => {
      rows[file.id] = { message, uncertain: unknown, needsConfig }
      if (unknown) pendingRows[file.id] = submission
      else delete pendingRows[file.id]
    })
  }

  function submitBatch(files: TelegramFile[]) {
    if (unavailable() || !canShareBatch(files)) return

    const original = pendingBatch.value
    const links = files.map(file => file.url)
    if (original) {
      // 当前勾选与挂起批次一致时直接复用原 requestId 核实；否则拒绝新建以免重复建批。
      if (sameED2KSharePayload(original.payload, { links })) {
        retryPendingBatch()
      } else {
        toast.warning(
          `上一批（共 ${original.payload.links.length} 条）结果待核对，请先点击底栏「核实原批次」，避免重复建批。`,
          { title: '存在待核对批次' },
        )
      }
      return
    }

    if (links.length > MAX_BATCH_LINKS) {
      toast.error(
        `已选 ${links.length} 条，超过单批上限 ${MAX_BATCH_LINKS} 条；系统不会截断，请减少至少 ${links.length - MAX_BATCH_LINKS} 条后再提交。`,
        { title: '超出单批上限' },
      )
      return
    }

    if (files.some(file => !!pendingRows[file.id])) {
      toast.warning('已选文件包含待核对的单条提交，请先核实对应文件。', { title: '存在待核对条目' })
      return
    }

    // 省略 outputDir，沿用后端「115 分享 STRM」默认输出目录，多文件暂存配置由服务端核验。
    const submission: Submission = {
      payload: { requestId: ed2kRequestID(), links },
      fileIDs: files.map(file => file.id),
    }
    footerFeedback.value = undefined
    runBatchSubmission(submission, false)
  }

  function canShareBatch(files: readonly TelegramFile[]) {
    const accepted = lastAcceptedBatch.value
    return files.length > 0 && (!accepted || accepted.size !== files.length || files.some(file => !accepted.has(file.id)))
  }

  function retryPendingBatch() {
    const original = pendingBatch.value
    if (!original || unavailable()) return
    footerFeedback.value = undefined
    runBatchSubmission(original, true)
  }

  function runBatchSubmission(submission: Submission, retry: boolean) {
    void submit(submission, retry, true, task => {
      for (const id of submission.fileIDs) rows[id] = { success: true }
      lastAcceptedBatch.value = new Set(submission.fileIDs)
      pendingBatch.value = undefined
      footerFeedback.value = {
        tone: 'success',
        message: retry ? `已核实原批次（共 ${task.total} 条）` : `已入队（共 ${task.total} 条）`,
        taskLinkLabel: '查看分享任务',
        dismissible: true,
      }
    }, (message, unknown, needsConfig) => {
      pendingBatch.value = unknown ? submission : undefined
      footerFeedback.value = !unknown && needsConfig
        ? { tone: 'warning', message, taskLinkLabel: '前往配置', dismissible: true }
        : undefined
    })
  }

  return {
    submitting,
    submittingBatch,
    busy: submitting,
    footerStatus,
    dismissFooterStatus: () => { footerFeedback.value = undefined },
    hasPendingSingle: (fileId: string) => !!pendingRows[fileId],
    rowStatus: (file: TelegramFile): TelegramFileActionStatus | undefined => rows[file.id],
    rowDisabled: (file: TelegramFile) => unavailable() || !!(rows[file.id]?.success || rows[file.id]?.uncertain),
    submitSingle,
    retrySingle: submitSingle,
    canShareBatch,
    submitBatch,
    retryPendingBatch,
  }
}

export type TelegramED2KShareController = ReturnType<typeof useTelegramED2KShare>
