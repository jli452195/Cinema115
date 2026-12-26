import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { deleteRelayJob, listRelayJobs, runRelayJobAction } from '../lib/ed2k-relay-api'
import type { ED2KRelayJob, RelayAction, RelayFilter, RelaySourceModule } from '../types/ed2kRelay'
import { canDeleteRelay, canRetryRelay, matchesDismissibleBlocker } from '../utils/ed2kRelay'
import { clearPortalSession } from './usePortalAuth'

export function useED2KRelayJobs(token: string, defaultSourceModule: RelaySourceModule = '') {
  const filter = ref<RelayFilter>(defaultSourceModule)
  const page = ref(1), hasMore = ref(false)
  const jobs = ref<ED2KRelayJob[]>([])
  const loading = ref(false), loadError = ref(''), busyJobId = ref('')
  const notice = ref('')
  const activeAction = ref<RelayAction>()
  const actionErrors = reactive(new Map<string, { name: string; action: RelayAction; message: string }>())
  const pollDelay = computed(() => {
    if (jobs.value.some(j => j.status === 'queued' || j.status === 'running' || j.cleanupState === 'pending')) return 4000
    return jobs.value.some(j => j.cleanupState === 'attention') ? 30000 : 0
  })
  const lifecycle = new AbortController()
  let read: AbortController | undefined
  let refreshAfterAction = false
  let timer: ReturnType<typeof setTimeout> | undefined

  function stop() {
    document.removeEventListener('visibilitychange', visibilityChanged)
    clearTimeout(timer)
    refreshAfterAction = false
    lifecycle.abort()
    read?.abort()
    loading.value = false
  }

  function handleUnauthorized(error: unknown) {
    if (!error || typeof error !== 'object' || !('status' in error) || error.status !== 401) return false
    stop()
    jobs.value = []
    hasMore.value = false
    notice.value = ''
    actionErrors.clear()
    loadError.value = '管理员登录已过期，请重新登录。'
    clearPortalSession(token)
    return true
  }

  function schedule() {
    clearTimeout(timer)
    if (pollDelay.value && !document.hidden && !loading.value && !busyJobId.value && !lifecycle.signal.aborted) {
      timer = setTimeout(refresh, pollDelay.value)
    }
  }

  async function refresh() {
    if (lifecycle.signal.aborted) return
    // 表单提交与任务核对可以同时发生，等核对结束后再读取最新列表。
    if (busyJobId.value) {
      refreshAfterAction = true
      return
    }
    clearTimeout(timer)
    read?.abort()
    const controller = new AbortController()
    read = controller
    loading.value = true
    try {
      let result = await listRelayJobs(token, page.value, filter.value, controller.signal)
      if (controller.signal.aborted) return
      if (!result.jobs.length && page.value > 1) {
        page.value--
        jobs.value = []
        hasMore.value = false
        result = await listRelayJobs(token, page.value, filter.value, controller.signal)
        if (controller.signal.aborted) return
      }
      jobs.value = result.jobs
      // 翻页或刷新首屏不代表此前的操作错误已解决。
      for (const job of result.jobs) {
        const action = actionErrors.get(job.id)?.action
        if (!action || action === 'delete') continue
        if (action === 'unlock' && job.blocker) continue
        if (action === 'cleanup' && job.canRetryCleanup) continue
        if ((action === 'retry' || action === 'dismiss') && canRetryRelay(job)) continue
        actionErrors.delete(job.id)
      }
      hasMore.value = result.hasMore
      loadError.value = ''
    } catch (error) {
      if (controller.signal.aborted || handleUnauthorized(error)) return
      loadError.value = error instanceof Error ? error.message : '读取转存记录失败'
    } finally {
      if (!controller.signal.aborted) {
        loading.value = false
        schedule()
      }
    }
  }

  function show(nextPage = 1, nextFilter = filter.value) {
    if (lifecycle.signal.aborted) return
    notice.value = ''
    if (page.value !== nextPage || filter.value !== nextFilter) {
      filter.value = nextFilter
      jobs.value = []
      hasMore.value = false
      page.value = nextPage
    }
    loadError.value = ''
    void refresh()
  }

  async function runAction(target: ED2KRelayJob, action: RelayAction) {
    if (lifecycle.signal.aborted || busyJobId.value || loading.value) return
    const { id, name, sourceModule } = target
    const current = jobs.value.find(job => job.id === id && job.sourceModule === sourceModule)
    const blocker = target.blocker
    notice.value = ''
    if (!current || (action === 'delete' && (current.canRetryCleanup || !canDeleteRelay(current)))
      || (action === 'cleanup' && (!target.canRetryCleanup || !current.canRetryCleanup))
      || (action === 'dismiss' && current.status !== 'attention')
      || (action === 'retry' && !canRetryRelay(current))) return
    busyJobId.value = id
    activeAction.value = action
    actionErrors.delete(id)
    // 写入前取消旧轮询，避免迟到的列表回包覆盖操作回执。
    clearTimeout(timer)
    read?.abort()
    loading.value = false
    try {
      if (action === 'unlock') {
        if (!blocker || !matchesDismissibleBlocker(blocker, current.blocker, id)) {
          loadError.value = '旧阻塞已变化，请核对当前记录后再操作。'
          return
        }
        await runRelayJobAction(token, blocker.jobId, blocker.sourceModule, 'dismiss', lifecycle.signal)
        if (lifecycle.signal.aborted) return
        // 回执属于旧任务，不能覆盖当前排队任务；同一个旧任务也可能阻塞多行。
        for (const item of jobs.value) {
          if (item.blocker?.jobId === blocker.jobId) delete item.blocker
        }
        actionErrors.delete(blocker.jobId)
        notice.value = `已放弃旧任务「${blocker.name}」并安排清理，当前任务的旧阻塞已解除。`
        refreshAfterAction = true
      } else if (action === 'delete') {
        await deleteRelayJob(token, id, lifecycle.signal)
        if (lifecycle.signal.aborted) return
        jobs.value = jobs.value.filter(item => item.id !== id)
        refreshAfterAction = true
      } else {
        // 补清理和普通核对共用接口，但补清理只能从已确认的独立入口发起。
        const job = await runRelayJobAction(token, id, sourceModule, action === 'cleanup' ? 'retry' : action, lifecycle.signal)
        if (lifecycle.signal.aborted) return
        if (action === 'cleanup') notice.value = `已提交「${name}」的临时残留清理请求。`
        if (filter.value === 'attention' && job.status !== 'attention') {
          jobs.value = jobs.value.filter(item => item.id !== id)
          refreshAfterAction = true
        } else {
          jobs.value = jobs.value.map(item => item.id === id ? job : item)
        }
      }
      return true
    } catch (error) {
      if (lifecycle.signal.aborted || handleUnauthorized(error)) return
      actionErrors.set(id, { name, action, message: error instanceof Error ? error.message : '请求失败' })
      if (action === 'delete' || action === 'unlock') refreshAfterAction = true
    } finally {
      busyJobId.value = ''
      activeAction.value = undefined
      if (refreshAfterAction && !lifecycle.signal.aborted) {
        refreshAfterAction = false
        void refresh()
      } else schedule()
    }
  }

  function visibilityChanged() {
    if (document.visibilityState === 'visible' && !document.hidden && pollDelay.value && !loading.value) void refresh()
    else schedule()
  }
  onMounted(() => {
    document.addEventListener('visibilitychange', visibilityChanged)
    void refresh()
  })
  onBeforeUnmount(stop)

  return { filter, page, hasMore, jobs, loading, loadError, notice, actionErrors, busyJobId, activeAction, show, runAction, refresh }
}
