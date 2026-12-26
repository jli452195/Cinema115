import { computed, onBeforeUnmount, onMounted, ref, type Ref } from 'vue'
import { runRelayJobAction } from '../lib/ed2k-relay-api'
import { matchesDismissibleBlocker } from '../utils/ed2kRelay'
import {
  createED2KShareTask,
  deleteED2KShareTask,
  fetchED2KShareState,
  fetchED2KShareTask,
  getED2KShareErrorMessage,
  isED2KShareAbortError,
  isED2KShareConflictError,
  isED2KShareUnauthorizedError,
  isED2KShareUnknownOutcomeError,
  publishReadyED2KShareTask,
  retryED2KShareTask,
} from '../lib/ed2k-share-api'
import {
  ED2K_SHARE_PAGE_SIZE,
  ED2K_SHARE_POLL_INTERVAL_MS,
  ed2kLinks,
  ed2kRequestID,
  hasActiveED2KShareBatches,
  isED2KShareBatchActive,
  normalizeED2KShareOutputDir,
  sameED2KSharePayload,
} from '../utils/ed2kShare'
import type {
  ED2KShareBatchDetail,
  ED2KShareBatchSummary,
  ED2KShareCleanup,
  ED2KShareCreateTaskPayload,
  ED2KSharePendingSubmission,
  ED2KShareStateResponse,
  ED2KShareTaskBusyAction,
} from '../types/ed2kShare'

function toSummary(detail: ED2KShareBatchDetail): ED2KShareBatchSummary {
  const { items: _items, ...summary } = detail
  return summary
}

/**
 * 合并顶部最新页与已加载的历史分页，避免刷新或轮询丢失用户已展开加载的旧批次。
 */
function mergeFirstPageTasks(
  freshTasks: ED2KShareBatchSummary[],
  existingTasks: ED2KShareBatchSummary[],
  preserveTail: boolean,
): ED2KShareBatchSummary[] {
  if (!preserveTail || existingTasks.length <= ED2K_SHARE_PAGE_SIZE) {
    return freshTasks
  }
  const freshIds = new Set(freshTasks.map(item => item.id))
  const tail = existingTasks.filter(item => !freshIds.has(item.id))
  return [...freshTasks, ...tail]
}

export function useED2KShare(token: Ref<string>, onLogout: () => void, onRelayChange?: () => void) {
  // 页面基础加载与反馈状态
  const loading = ref(true)
  const refreshing = ref(false)
  const loadingMore = ref(false)
  const submitting = ref(false)
  const initialized = ref(false)
  const error = ref('')
  const notice = ref('')

  // 后端配置与批次摘要列表
  const ready = ref(false)
  const setupMessage = ref('')
  const defaultOutputDir = ref('')
  const maxLinks = ref(0)
  const tasks = ref<ED2KShareBatchSummary[]>([])
  const hasMore = ref(false)

  // 草稿状态：刷新与轮询严禁覆盖用户正在编辑的内容
  const linksText = ref('')
  const outputDirDraft = ref('')
  const pendingSubmission = ref<ED2KSharePendingSubmission | null>(null)

  // 批次展开与明细状态
  const expandedIds = ref<Record<string, boolean>>({})
  const detailsById = ref<Record<string, ED2KShareBatchDetail>>({})
  const detailLoadingById = ref<Record<string, boolean>>({})
  const detailErrorById = ref<Record<string, string>>({})
  const taskBusyById = ref<Record<string, ED2KShareTaskBusyAction | undefined>>({})
  const publishDialogTask = ref<ED2KShareBatchSummary | null>(null)
  const cleanupDialog = ref<ED2KShareCleanup>()
  const cleanupBusy = computed(() => !!cleanupDialog.value && !!taskBusyById.value[cleanupDialog.value.task.id])
  const lifecycle = new AbortController()

  const parsedLinks = computed(() => ed2kLinks(linksText.value))
  const normalizedDraftOutputDir = computed(() => normalizeED2KShareOutputDir(outputDirDraft.value))
  const exceedsMaxLinks = computed(
    () => maxLinks.value > 0 && parsedLinks.value.length > maxLinks.value,
  )
  const hasActiveTasks = computed(() => hasActiveED2KShareBatches(tasks.value))
  const draftMatchesPending = computed(() => {
    if (!pendingSubmission.value) return false
    return sameED2KSharePayload(pendingSubmission.value, {
      links: parsedLinks.value,
      outputDir: normalizedDraftOutputDir.value,
    })
  })

  // 非重叠轮询与卸载清理控制
  let unmounted = false
  let pollTimer: ReturnType<typeof setTimeout> | null = null
  let pollInFlight = false
  let pollController: AbortController | null = null
  let listController: AbortController | null = null
  let listEpoch = 0
  const detailControllers = new Map<string, AbortController>()

  function clearPollTimer() {
    if (pollTimer !== null) {
      clearTimeout(pollTimer)
      pollTimer = null
    }
  }

  function schedulePoll() {
    clearPollTimer()
    if (unmounted || !hasActiveTasks.value) return
    pollTimer = setTimeout(() => {
      pollTimer = null
      void runPollTick()
    }, ED2K_SHARE_POLL_INTERVAL_MS)
  }

  function applyStateResponse(
    data: ED2KShareStateResponse,
    mode: 'replace' | 'merge-first-page' | 'append',
  ) {
    ready.value = data.ready
    setupMessage.value = data.setupMessage ?? ''
    defaultOutputDir.value = data.defaultOutputDir
    maxLinks.value = data.maxLinks
    initialized.value = true
    const current = new Map(tasks.value.map(task => [task.id, task]))
    const latest = data.tasks.map(task => {
      const existing = current.get(task.id)
      return existing && existing.revision > task.revision ? existing : task
    })

    if (mode === 'replace') {
      tasks.value = latest
      hasMore.value = data.hasMore
    } else if (mode === 'merge-first-page') {
      const keepTail = tasks.value.length > ED2K_SHARE_PAGE_SIZE
      tasks.value = mergeFirstPageTasks(latest, tasks.value, keepTail)
      if (!keepTail) {
        hasMore.value = data.hasMore
      }
    } else {
      const existingIds = new Set(tasks.value.map(item => item.id))
      const appended = latest.filter(item => !existingIds.has(item.id))
      tasks.value = [...tasks.value, ...appended]
      hasMore.value = data.hasMore
    }

    schedulePoll()
  }

  function upsertTaskDetail(detail: ED2KShareBatchDetail, options: { prepend?: boolean } = {}) {
    const index = tasks.value.findIndex(item => item.id === detail.id)
    const summaryRevision = tasks.value[index]?.revision ?? 0
    if (detail.revision < Math.max(summaryRevision, detailsById.value[detail.id]?.revision ?? 0)) return
    detailsById.value = { ...detailsById.value, [detail.id]: detail }
    detailErrorById.value = { ...detailErrorById.value, [detail.id]: '' }
    const summary = toSummary(detail)
    if (index >= 0) {
      const next = [...tasks.value]
      next[index] = summary
      tasks.value = next
    } else if (index < 0 && options.prepend) {
      tasks.value = [summary, ...tasks.value]
    }
    schedulePoll()
  }

  async function refreshTaskDetail(taskId: string, options: { silent?: boolean } = {}) {
    detailControllers.get(taskId)?.abort()
    const controller = new AbortController()
    detailControllers.set(taskId, controller)

    if (!options.silent) {
      detailLoadingById.value = { ...detailLoadingById.value, [taskId]: true }
      detailErrorById.value = { ...detailErrorById.value, [taskId]: '' }
    }

    try {
      const { task } = await fetchED2KShareTask(token.value, taskId, controller.signal)
      if (unmounted || controller.signal.aborted) return null
      upsertTaskDetail(task)
      return task
    } catch (err) {
      if (unmounted || controller.signal.aborted || isED2KShareAbortError(err)) return null
      if (isED2KShareUnauthorizedError(err)) {
        onLogout()
      }
      detailErrorById.value = {
        ...detailErrorById.value,
        [taskId]: getED2KShareErrorMessage(err, '加载批次详情失败'),
      }
      return null
    } finally {
      if (detailControllers.get(taskId) === controller) {
        detailControllers.delete(taskId)
        if (detailLoadingById.value[taskId]) detailLoadingById.value[taskId] = false
      }
    }
  }

  async function syncExpandedDetails(previousById: Map<string, ED2KShareBatchSummary>, refreshAllExpanded = false) {
    const idsToRefresh = tasks.value
      .filter((task, index) => {
        if (index >= ED2K_SHARE_PAGE_SIZE && isED2KShareBatchActive(task.status)) return true
        if (!expandedIds.value[task.id]) return false
        if (refreshAllExpanded) return true
        const prev = previousById.get(task.id)
        const cached = detailsById.value[task.id]
        if (!cached) return true
        if (isED2KShareBatchActive(task.status)) return true
        return (
          !prev ||
          prev.revision !== task.revision ||
          prev.updatedAt !== task.updatedAt ||
          prev.status !== task.status
        )
      })
      .map(task => task.id)

    if (!idsToRefresh.length) return
    await Promise.all(idsToRefresh.map(id => refreshTaskDetail(id, { silent: true })))
  }

  async function loadInitial() {
    listController?.abort()
    listController = new AbortController()
    loading.value = true
    error.value = ''
    const epoch = listEpoch

    try {
      const data = await fetchED2KShareState(token.value, {
        limit: ED2K_SHARE_PAGE_SIZE,
        offset: 0,
        signal: listController.signal,
      })
      if (unmounted || epoch !== listEpoch) return
      applyStateResponse(data, 'replace')
    } catch (err) {
      if (unmounted || isED2KShareAbortError(err)) return
      if (isED2KShareUnauthorizedError(err)) onLogout()
      error.value = getED2KShareErrorMessage(err, '读取 ED2K 转 115 分享状态失败')
    } finally {
      if (!unmounted) loading.value = false
    }
  }

  async function refresh(force = false) {
    if (!force && (refreshing.value || loadingMore.value)) return
    if (force) listEpoch++
    pollController?.abort()
    listController?.abort()
    const controller = new AbortController()
    listController = controller
    refreshing.value = true
    error.value = ''
    const epoch = listEpoch

    const previousById = new Map(tasks.value.map(item => [item.id, item]))
    try {
      const data = await fetchED2KShareState(token.value, {
        limit: ED2K_SHARE_PAGE_SIZE,
        offset: 0,
        signal: listController.signal,
      })
      if (unmounted || epoch !== listEpoch) return
      applyStateResponse(data, 'merge-first-page')
      await syncExpandedDetails(previousById, true)
    } catch (err) {
      if (unmounted || isED2KShareAbortError(err)) return
      if (isED2KShareUnauthorizedError(err)) onLogout()
      error.value = getED2KShareErrorMessage(err, '刷新状态失败')
    } finally {
      if (!unmounted && listController === controller) refreshing.value = false
    }
  }

  async function loadMore() {
    if (loadingMore.value || refreshing.value || !hasMore.value) return
    pollController?.abort()
    listController = new AbortController()
    loadingMore.value = true
    error.value = ''
    const epoch = listEpoch

    try {
      const data = await fetchED2KShareState(token.value, {
        limit: ED2K_SHARE_PAGE_SIZE,
        offset: tasks.value.length,
        signal: listController.signal,
      })
      if (unmounted || epoch !== listEpoch) return
      applyStateResponse(data, 'append')
    } catch (err) {
      if (unmounted || isED2KShareAbortError(err)) return
      if (isED2KShareUnauthorizedError(err)) onLogout()
      error.value = getED2KShareErrorMessage(err, '加载更多批次失败')
    } finally {
      if (!unmounted) loadingMore.value = false
    }
  }

  async function runPollTick() {
    if (unmounted || pollInFlight || !hasActiveTasks.value) return
    if (loading.value || refreshing.value || loadingMore.value) {
      schedulePoll()
      return
    }
    pollInFlight = true
    pollController?.abort()
    pollController = new AbortController()
    const epoch = listEpoch

    const previousById = new Map(tasks.value.map(item => [item.id, item]))
    try {
      const data = await fetchED2KShareState(token.value, {
        limit: ED2K_SHARE_PAGE_SIZE,
        offset: 0,
        signal: pollController.signal,
      })
      if (unmounted || epoch !== listEpoch) return
      applyStateResponse(data, 'merge-first-page')
      await syncExpandedDetails(previousById)
    } catch (err) {
      if (unmounted || isED2KShareAbortError(err)) return
      if (isED2KShareUnauthorizedError(err)) {
        onLogout()
        return
      }
      // 轮询偶发失败不清空草稿，也不覆盖已展示的批次列表
    } finally {
      pollInFlight = false
      if (!unmounted && hasActiveTasks.value) {
        schedulePoll()
      }
    }
  }

  async function toggleExpand(taskId: string) {
    const nextOpen = !expandedIds.value[taskId]
    expandedIds.value = { ...expandedIds.value, [taskId]: nextOpen }
    const detail = detailsById.value[taskId]
    const revision = tasks.value.find(task => task.id === taskId)?.revision ?? 0
    if (nextOpen && (!detail || detail.revision < revision) && !detailLoadingById.value[taskId]) {
      await refreshTaskDetail(taskId)
    }
  }

  async function executeSubmission(
    payload: ED2KShareCreateTaskPayload,
    options: { isPendingRetry: boolean },
  ) {
    submitting.value = true
    error.value = ''
    notice.value = ''

    try {
      const { task } = await createED2KShareTask(token.value, payload)
      if (unmounted) return
      if (!task?.id || !Number.isSafeInteger(task.revision)) {
        throw new Error('未收到完整的批次回执')
      }
      listEpoch++
      pollController?.abort()
      listController?.abort()

      const shouldClearDraft =
        !options.isPendingRetry ||
        sameED2KSharePayload(payload, {
          links: parsedLinks.value,
          outputDir: normalizedDraftOutputDir.value,
        })

      pendingSubmission.value = null
      if (shouldClearDraft) {
        linksText.value = ''
      }

      upsertTaskDetail(task, { prepend: true })
      expandedIds.value = { ...expandedIds.value, [task.id]: true }
      notice.value = options.isPendingRetry
        ? '已核实原批次提交结果，未重复新建批次。'
        : `已创建批次（共 ${task.total} 条链接），正在后台处理。`
    } catch (err) {
      if (unmounted || isED2KShareAbortError(err)) return
      if (isED2KShareUnauthorizedError(err)) {
        onLogout()
        error.value = getED2KShareErrorMessage(err)
        return
      }

      if (isED2KShareUnknownOutcomeError(err)) {
        const message = getED2KShareErrorMessage(err, '网络或网关异常，提交结果未知')
        pendingSubmission.value = {
          requestId: payload.requestId,
          links: [...payload.links],
          outputDir: payload.outputDir,
          errorMessage: message,
        }
        error.value =
          '提交结果未知（网络或代理中断）。已保留原请求编号与内容，请点击「重试确认原批次」核实，避免重复创建批次。'
        return
      }

      if (isED2KShareConflictError(err)) {
        pendingSubmission.value = null
        error.value = getED2KShareErrorMessage(
          err,
          '原请求编号对应内容已冲突（HTTP 409），已清除待确认状态，请先核对批次历史。',
        )
        void refresh()
        return
      }

      // 明确业务失败（如 400 路径校验失败）时不再保留旧 requestId
      if (options.isPendingRetry) {
        pendingSubmission.value = null
      }
      error.value = getED2KShareErrorMessage(err, '提交批次失败')
    } finally {
      if (!unmounted) submitting.value = false
    }
  }

  async function submitDraft() {
    if (!ready.value || submitting.value || pendingSubmission.value) return
    const links = parsedLinks.value
    if (!links.length) {
      error.value = '请粘贴至少一条完整的 ED2K 链接（ed2k://|file|...|/）。'
      return
    }
    if (exceedsMaxLinks.value) {
      error.value = `本次共识别到 ${links.length} 条 ED2K 链接，超过单次上限 ${maxLinks.value} 条；系统不会截断，请减少后整批提交。`
      return
    }

    const outputDir = normalizedDraftOutputDir.value
    const payload: ED2KShareCreateTaskPayload = {
      requestId: ed2kRequestID(),
      links,
      ...(outputDir ? { outputDir } : {}),
    }
    await executeSubmission(payload, { isPendingRetry: false })
  }

  async function retryPendingSubmission() {
    const snapshot = pendingSubmission.value
    if (!snapshot || submitting.value) return
    const payload: ED2KShareCreateTaskPayload = {
      requestId: snapshot.requestId,
      links: [...snapshot.links],
      ...(snapshot.outputDir ? { outputDir: snapshot.outputDir } : {}),
    }
    await executeSubmission(payload, { isPendingRetry: true })
  }

  function discardPendingSubmission() {
    if (submitting.value) return
    pendingSubmission.value = null
    error.value = ''
  }

  async function retryTask(task: ED2KShareBatchSummary) {
    if (!task.canRetry || taskBusyById.value[task.id]) return
    taskBusyById.value = { ...taskBusyById.value, [task.id]: 'retry' }
    error.value = ''
    notice.value = ''

    try {
      const { task: updated } = await retryED2KShareTask(token.value, task.id, {
        revision: task.revision,
      })
      if (unmounted) return
      upsertTaskDetail(updated)
      notice.value = updated.shareUrl
        ? '已触发批次重试，发布后将继续复用原分享链接。'
        : '已触发批次重试，正在重新处理。'
    } catch (err) {
      if (unmounted || isED2KShareAbortError(err)) return
      if (isED2KShareUnauthorizedError(err)) {
        onLogout()
        error.value = getED2KShareErrorMessage(err)
        return
      }
      if (isED2KShareConflictError(err)) {
        await refreshTaskDetail(task.id)
        error.value = getED2KShareErrorMessage(
          err,
          '批次状态已更新（HTTP 409），已刷新该批次最新信息，请核对后再操作。',
        )
        return
      }
      error.value = getED2KShareErrorMessage(err, '重试批次失败')
    } finally {
      if (!unmounted) {
        taskBusyById.value = { ...taskBusyById.value, [task.id]: undefined }
      }
    }
  }

  function openCleanupDialog({ task, blocker }: ED2KShareCleanup) {
    if (taskBusyById.value[task.id] || cleanupDialog.value) return
    if (blocker ? !blocker.canDismiss || !blocker.jobId : !task.canDelete) return
    cleanupDialog.value = { task: { ...task }, blocker: blocker && { ...blocker } }
  }

  function removeTask(id: string) {
    // 取消删除前发出的读取，避免旧列表或条目详情在操作完成后重新出现。
    listEpoch++
    pollController?.abort()
    listController?.abort()
    detailControllers.get(id)?.abort()
    detailControllers.delete(id)
    tasks.value = tasks.value.filter(item => item.id !== id)
    delete expandedIds.value[id]
    delete detailsById.value[id]
    delete detailLoadingById.value[id]
    delete detailErrorById.value[id]
    schedulePoll()
    if (!tasks.value.length && hasMore.value) void refresh(true)
  }

  async function confirmCleanup() {
    if (!cleanupDialog.value || cleanupBusy.value) return
    const { task, blocker } = cleanupDialog.value
    const { id, revision } = task
    const session = token.value
    taskBusyById.value[id] = blocker ? 'unlock' : 'delete'
    error.value = ''
    notice.value = ''
    let unlocked = false
    try {
      if (blocker) {
        const items = detailsById.value[id]?.items
        if (!items?.some(item => matchesDismissibleBlocker(blocker, item.blocker, item.relayJobId))) {
          error.value = '旧阻塞已变化，请核对当前批次明细后再操作。'
          return
        }
        await runRelayJobAction(session, blocker.jobId, blocker.sourceModule, 'dismiss', lifecycle.signal)
        if (unmounted || token.value !== session) return
        unlocked = true
        // 即使后续重试或刷新失败，也不再提供已解除阻塞的操作入口。
        for (const item of detailsById.value[id]?.items ?? []) {
          if (item.blocker?.jobId === blocker.jobId) delete item.blocker
        }
        onRelayChange?.()
        // 解锁与重试分别提交，重试仍使用确认时的版本，不自动重放冲突请求。
        if (task.canRetry) {
          const { task: updated } = await retryED2KShareTask(session, id, { revision })
          if (unmounted) return
          upsertTaskDetail(updated)
          notice.value = '已解除旧阻塞并安排清理，当前批次已提交重试。'
        } else {
          const latest = await refreshTaskDetail(id)
          notice.value = latest
            ? '已解除旧阻塞并安排清理，已刷新批次明细。'
            : '已解除旧阻塞并安排清理，请重新加载批次明细。'
        }
      } else {
        const signal = AbortSignal.any([lifecycle.signal, AbortSignal.timeout(30000)])
        await deleteED2KShareTask(session, id, revision, signal)
        if (unmounted) return
        removeTask(id)
        notice.value = task.status === 'attention'
          ? '已放弃并删除本地批次，关联中转阻塞已解除，小号残留已安排清理。'
          : '已删除本地批次记录，115 分享链接和本地 STRM 文件已保留。'
        if (task.status === 'attention') onRelayChange?.()
      }
    } catch (err) {
      if (unmounted || isED2KShareAbortError(err)) return
      if (isED2KShareUnauthorizedError(err)) {
        onLogout()
        return
      }
      const conflict = isED2KShareConflictError(err)
      if (conflict) {
        await refresh(true)
        // 首屏之外的已折叠批次不会随列表刷新，需另外核对当前版本。
        if (!unmounted && !expandedIds.value[id] && tasks.value.findIndex(item => item.id === id) >= ED2K_SHARE_PAGE_SIZE) {
          await refreshTaskDetail(id)
        }
      } else if (unlocked) {
        await refreshTaskDetail(id)
      }
      const prefix = unlocked ? '旧阻塞已解除，批次重试失败。' : blocker ? '解除旧阻塞失败。' : '未能删除批次。'
      error.value = prefix + getED2KShareErrorMessage(err) + (conflict ? ' 请核对最新列表。' : '')
    } finally {
      delete taskBusyById.value[id]
      cleanupDialog.value = undefined
    }
  }

  function openPublishReadyDialog(task: ED2KShareBatchSummary) {
    if (!task.canPublishReady || taskBusyById.value[task.id]) return
    publishDialogTask.value = { ...task }
  }

  function closePublishReadyDialog() {
    if (publishDialogTask.value && taskBusyById.value[publishDialogTask.value.id]) return
    publishDialogTask.value = null
  }

  async function confirmPublishReady() {
    const task = publishDialogTask.value
    if (!task?.canPublishReady || taskBusyById.value[task.id]) return
    taskBusyById.value = { ...taskBusyById.value, [task.id]: 'publish-ready' }
    error.value = ''
    notice.value = ''

    try {
      const { task: updated } = await publishReadyED2KShareTask(token.value, task.id, {
        revision: task.revision,
      })
      if (unmounted) return
      publishDialogTask.value = null
      upsertTaskDetail(updated)
      notice.value = `已提交「只分享已就绪 ${task.readyCount} 条」，其余未就绪条目已排除。`
    } catch (err) {
      if (unmounted || isED2KShareAbortError(err)) return
      // 发生 409 或其他错误时一律关闭确认窗，严禁自动重新确认
      publishDialogTask.value = null
      if (isED2KShareUnauthorizedError(err)) {
        onLogout()
        error.value = getED2KShareErrorMessage(err)
        return
      }
      if (isED2KShareConflictError(err)) {
        await refreshTaskDetail(task.id)
        error.value = getED2KShareErrorMessage(
          err,
          '批次状态已变化（HTTP 409），已刷新原批次最新状态且未自动继续确认，请核对后重新发起。',
        )
        return
      }
      error.value = getED2KShareErrorMessage(err, '部分提交分享失败')
    } finally {
      if (!unmounted) {
        taskBusyById.value = { ...taskBusyById.value, [task.id]: undefined }
      }
    }
  }

  onMounted(() => {
    void loadInitial()
  })

  onBeforeUnmount(() => {
    unmounted = true
    lifecycle.abort()
    clearPollTimer()
    pollController?.abort()
    listController?.abort()
    for (const controller of detailControllers.values()) {
      controller.abort()
    }
    detailControllers.clear()
  })

  return {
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
  }
}
