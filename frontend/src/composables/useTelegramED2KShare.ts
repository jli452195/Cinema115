import { computed, reactive, ref, shallowRef } from 'vue'
import {
  createED2KShareTask, fetchED2KShareState, getED2KShareErrorCode,
  getED2KShareErrorMessage, getED2KShareErrorStatus, isED2KShareUnknownOutcomeError,
} from '../lib/ed2k-share-api'
import { ed2kRequestID, ed2kSize, normalizeED2KShareOutputDir, sameED2KSharePayload } from '../utils/ed2kShare'
import type { ED2KShareBatchDetail, ED2KShareCreateTaskPayload, ED2KShareStateResponse } from '../types/ed2kShare'
import type { TelegramFile } from '../utils/telegramFiles'
import type { TelegramFileActionStatus } from './useTelegramFileActions'
import { clearPortalSession } from './usePortalAuth'

interface BatchSnapshot {
  files: { id: string; name: string; sizeText: string }[]
  links: string[]
  distinctCount: number
  hiddenCount: number
  outputDir: string
}

interface Submission {
  payload: ED2KShareCreateTaskPayload
  fileIDs: string[]
}

interface Notice {
  tone: 'success' | 'warning' | 'error'
  message: string
  showTaskLink?: boolean
  retryFileId?: string
}

export function useTelegramED2KShare(token: string, lifecycle: AbortSignal, isExternalBusy: () => boolean) {
  const settings = shallowRef<ED2KShareStateResponse>()
  const stateLoading = ref(false), stateError = ref('')
  const ready = computed(() => !!settings.value?.ready)
  const maxLinks = computed(() => settings.value?.maxLinks || 100)
  const submitting = ref(false)
  const notice = shallowRef<Notice>()
  const rows = reactive<Record<string, TelegramFileActionStatus>>({})
  const pendingRows = new Map<string, Submission>()
  const pendingBatch = shallowRef<Submission>()
  const batchOpen = ref(false)
  const batchSnapshot = shallowRef<BatchSnapshot>()
  const batchError = ref(''), batchNeedsConfig = ref(false)
  const batchResult = shallowRef<{ total: number; outputDir: string; verifiedPending: boolean }>()
  const batchPending = computed(() => pendingBatch.value?.payload)
  const batchExceedsMaxLinks = computed(() => (batchSnapshot.value?.links.length ?? 0) > maxLinks.value)
  const hasOtherBatchPending = computed(() => {
    const snapshot = batchSnapshot.value
    const pending = batchPending.value
    return !!pending && !!snapshot && !sameED2KSharePayload(pending, snapshot)
  })
  const unavailable = () => submitting.value || lifecycle.aborted || isExternalBusy()

  async function ensureState(force = false) {
    if (stateLoading.value || lifecycle.aborted || (!force && settings.value)) return
    stateLoading.value = true
    stateError.value = ''
    try {
      const signal = AbortSignal.any([lifecycle, AbortSignal.timeout(10000)])
      const data = await fetchED2KShareState(token, { limit: 1, signal })
      if (lifecycle.aborted) return
      settings.value = data
      const snapshot = batchSnapshot.value
      if (snapshot && !snapshot.outputDir) {
        batchSnapshot.value = { ...snapshot, outputDir: data.defaultOutputDir }
      }
    } catch (err) {
      if (lifecycle.aborted) return
      stateError.value = getED2KShareErrorMessage(err, '读取分享配置失败')
      if (getED2KShareErrorStatus(err) === 401) clearPortalSession(token)
    } finally {
      stateLoading.value = false
    }
  }

  // 单条和批量共用提交锁。结果不明时保留请求原文供用户核实。
  async function submit(
    submission: Submission,
    retry: boolean,
    received: (task: ED2KShareBatchDetail) => void,
    failed: (message: string, unknown: boolean, needsConfig: boolean) => void,
  ) {
    submitting.value = true
    try {
      const signal = AbortSignal.any([lifecycle, AbortSignal.timeout(20000)])
      const { task } = await createED2KShareTask(token, submission.payload, signal)
      if (lifecycle.aborted) return
      if (!task?.id || !Number.isSafeInteger(task.revision)) throw new Error('未收到完整的分享任务回执')
      received(task)
      notice.value = {
        tone: 'success',
        message: retry ? `已核实原批次（共 ${task.total} 条）` : `已入队（共 ${task.total} 条）`,
        showTaskLink: true,
      }
    } catch (err) {
      if (lifecycle.aborted) return
      const status = getED2KShareErrorStatus(err)
      const unknown = isED2KShareUnknownOutcomeError(err) || retry && (status === 401 || status === 403)
      const needsConfig = getED2KShareErrorCode(err) === 'setup_not_ready'
      const message = unknown && status !== 401 && status !== 403
        ? '提交结果待核对，请使用原批次重新核实。'
        : getED2KShareErrorMessage(err, '提交分享 STRM 失败')
      failed(message, unknown, needsConfig)
      if (status === 401) clearPortalSession(token)
    } finally {
      submitting.value = false
    }
  }

  function submitSingle(file: TelegramFile) {
    if (unavailable() || rows[file.id]?.success) return
    if (pendingBatch.value?.fileIDs.includes(file.id)) {
      notice.value = { tone: 'warning', message: '此文件属于待核对的分享批次，请从批量操作核实原批次。' }
      return
    }

    const original = pendingRows.get(file.id)
    const submission = original ?? { payload: { requestId: ed2kRequestID(), links: [file.url] }, fileIDs: [file.id] }
    rows[file.id] = { busy: true }
    notice.value = undefined
    void submit(submission, !!original, () => {
      rows[file.id] = { success: true }
      pendingRows.delete(file.id)
    }, (message, unknown, needsConfig) => {
      rows[file.id] = { message, uncertain: unknown, needsConfig }
      if (unknown) pendingRows.set(file.id, submission)
      else pendingRows.delete(file.id)
      notice.value = {
        tone: unknown ? 'warning' : 'error',
        message,
        showTaskLink: unknown || needsConfig,
        retryFileId: unknown ? file.id : undefined,
      }
    })
  }

  function openBatchConfirm(files: TelegramFile[], hiddenCount: number) {
    if (unavailable() || !files.length) return
    batchSnapshot.value = {
      files: files.map(file => ({ id: file.id, name: file.name, sizeText: file.metadata.size || ed2kSize(Number(file.sizeBytes)) })),
      links: files.map(file => file.url),
      distinctCount: new Set(files.map(file => file.hash)).size,
      hiddenCount,
      outputDir: settings.value?.defaultOutputDir ?? '',
    }
    batchResult.value = undefined
    batchNeedsConfig.value = false
    batchError.value = ''
    batchOpen.value = true
    void ensureState()
  }

  function closeBatchConfirm() {
    if (!submitting.value) batchOpen.value = false
  }

  function submitBatch() {
    const snapshot = batchSnapshot.value
    if (!snapshot || unavailable() || batchResult.value) return
    const original = pendingBatch.value
    if (!original && (!ready.value || stateLoading.value || batchExceedsMaxLinks.value)) return
    if (!original && snapshot.files.some(file => pendingRows.has(file.id))) {
      batchError.value = '本批包含待核对的单条提交，请返回列表先核实该文件。'
      return
    }

    // 批量使用确认页展示的相对路径。重试沿用原链接与路径，即使当前筛选已变。
    const submission = original ?? {
      payload: {
        requestId: ed2kRequestID(),
        links: snapshot.links,
        outputDir: normalizeED2KShareOutputDir(snapshot.outputDir),
      },
      fileIDs: snapshot.files.map(file => file.id),
    }
    batchError.value = ''
    batchNeedsConfig.value = false
    void submit(submission, !!original, task => {
      for (const id of submission.fileIDs) rows[id] = { success: true }
      pendingBatch.value = undefined
      batchResult.value = {
        total: task.total,
        outputDir: task.outputDir,
        verifiedPending: !!original,
      }
    }, (message, unknown, needsConfig) => {
      pendingBatch.value = unknown ? submission : undefined
      batchError.value = message
      batchNeedsConfig.value = needsConfig
    })
  }

  return {
    stateLoaded: computed(() => !!settings.value),
    stateLoading, stateError, ready,
    setupMessage: computed(() => settings.value?.setupMessage ?? ''),
    maxLinks, submitting, busy: submitting, notice, ensureState,
    rowStatus: (file: TelegramFile): TelegramFileActionStatus | undefined => rows[file.id],
    rowDisabled: (file: TelegramFile) => unavailable() || !!(rows[file.id]?.success || rows[file.id]?.uncertain),
    submitSingle, retrySingle: submitSingle,
    batchOpen, batchSnapshot, batchPending, batchError, batchNeedsConfig, batchResult,
    batchExceedsMaxLinks, hasOtherBatchPending, openBatchConfirm, closeBatchConfirm,
    submitBatch, retryPendingBatch: submitBatch,
  }
}

export type TelegramED2KShareController = ReturnType<typeof useTelegramED2KShare>
