import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { listRelayJobs, runRelayJobAction } from '../lib/ed2k-relay-api'
import type { ED2KRelayJob } from '../types/ed2kRelay'

export function canRetryRelay(job: ED2KRelayJob) {
  return job.status === 'failed' || job.status === 'attention' || job.cleanupState === 'attention'
}

export function useED2KRelayJobs(token: string) {
  const page = ref(1), hasMore = ref(false)
  const jobs = ref<ED2KRelayJob[]>([])
  const loading = ref(false), loadError = ref(''), busyJobId = ref('')
  const activeAction = ref<'retry' | 'dismiss'>()
  const actionErrors = reactive(new Map<string, { name: string; label: string; message: string }>())
  const pollDelay = computed(() => {
    if (jobs.value.some(j => j.status === 'queued' || j.status === 'running' || j.cleanupState === 'pending')) return 4000
    return jobs.value.some(j => j.cleanupState === 'attention') ? 30000 : 0
  })
  const lifecycle = new AbortController()
  let read: AbortController | undefined
  let refreshAfterAction = false
  let timer: ReturnType<typeof setTimeout> | undefined

  function schedule() {
    clearTimeout(timer)
    if (pollDelay.value && !document.hidden && !loading.value && !busyJobId.value && !lifecycle.signal.aborted) {
      timer = setTimeout(refresh, pollDelay.value)
    }
  }

  async function refresh() {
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
      const result = await listRelayJobs(token, page.value, controller.signal)
      if (controller.signal.aborted) return
      jobs.value = result.jobs
      // 翻页或刷新首屏不代表此前的操作错误已解决。
      for (const job of result.jobs) if (!canRetryRelay(job)) actionErrors.delete(job.id)
      hasMore.value = result.hasMore
      loadError.value = ''
    } catch (error) {
      if (!controller.signal.aborted) loadError.value = error instanceof Error ? error.message : '读取转存记录失败'
    } finally {
      if (!controller.signal.aborted) {
        loading.value = false
        schedule()
      }
    }
  }

  function show(nextPage = 1) {
    if (page.value !== nextPage) {
      jobs.value = []
      hasMore.value = false
      page.value = nextPage
    }
    loadError.value = ''
    void refresh()
  }

  async function runAction({ id, name }: ED2KRelayJob, action: 'retry' | 'dismiss') {
    if (busyJobId.value) return
    busyJobId.value = id
    activeAction.value = action
    actionErrors.delete(id)
    // 写入前取消旧轮询，避免迟到的列表回包覆盖操作回执。
    clearTimeout(timer)
    read?.abort()
    loading.value = false
    try {
      const job = await runRelayJobAction(token, id, action, lifecycle.signal)
      if (lifecycle.signal.aborted) return
      jobs.value = jobs.value.map(item => item.id === id ? job : item)
    } catch (error) {
      if (!lifecycle.signal.aborted) actionErrors.set(id, { name, label: action === 'dismiss' ? '忽略' : '核对', message: error instanceof Error ? error.message : '请求失败' })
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
  onBeforeUnmount(() => {
    document.removeEventListener('visibilitychange', visibilityChanged)
    clearTimeout(timer)
    lifecycle.abort()
    read?.abort()
  })

  return { page, hasMore, jobs, loading, loadError, actionErrors, busyJobId, activeAction, show, runAction }
}
