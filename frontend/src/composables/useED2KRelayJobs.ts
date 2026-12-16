import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { listRelayJobs, retryRelayJob } from '../lib/ed2k-relay-api'
import type { ED2KRelayJob, RelaySource } from '../types/ed2kRelay'

export function canRetryRelay(job: ED2KRelayJob) {
  return job.status === 'failed' || job.status === 'attention' || job.cleanupState === 'attention'
}

export function useED2KRelayJobs(token: string) {
  const source = ref<RelaySource | ''>('cloud_download')
  const page = ref(1), hasMore = ref(false)
  const jobs = ref<ED2KRelayJob[]>([])
  const loading = ref(false), loadError = ref(''), retrying = ref('')
  const retryErrors = reactive(new Map<string, { name: string; message: string }>())
  const pollDelay = computed(() => {
    if (jobs.value.some(j => j.status === 'queued' || j.status === 'running' || j.cleanupState === 'pending')) return 4000
    return jobs.value.some(j => j.cleanupState === 'attention') ? 30000 : 0
  })
  const lifecycle = new AbortController()
  let read: AbortController | undefined
  let refreshAfterRetry = false
  let timer: ReturnType<typeof setTimeout> | undefined

  function schedule() {
    clearTimeout(timer)
    if (pollDelay.value && !document.hidden && !loading.value && !retrying.value && !lifecycle.signal.aborted) {
      timer = setTimeout(refresh, pollDelay.value)
    }
  }

  async function refresh() {
    // 表单提交与任务核对可以同时发生，等核对结束后再读取最新列表。
    if (retrying.value) {
      refreshAfterRetry = true
      return
    }
    clearTimeout(timer)
    read?.abort()
    const controller = new AbortController()
    read = controller
    loading.value = true
    try {
      const result = await listRelayJobs(token, source.value, page.value, controller.signal)
      if (controller.signal.aborted) return
      if (!Array.isArray(result.jobs)) throw new Error('中转任务列表格式异常')
      jobs.value = result.jobs
      // 翻页、切换来源或刷新首屏不代表此前的重试错误已解决。
      for (const job of result.jobs) if (!canRetryRelay(job)) retryErrors.delete(job.id)
      hasMore.value = result.hasMore
      loadError.value = ''
    } catch (error) {
      if (!controller.signal.aborted) loadError.value = error instanceof Error ? error.message : '读取中转任务失败'
    } finally {
      if (!controller.signal.aborted) {
        loading.value = false
        schedule()
      }
    }
  }

  function show(nextSource: RelaySource | '', nextPage = 1) {
    if (source.value !== nextSource || page.value !== nextPage) {
      jobs.value = []
      hasMore.value = false
      source.value = nextSource
      page.value = nextPage
    }
    loadError.value = ''
    void refresh()
  }

  async function retry({ id, name }: ED2KRelayJob) {
    if (retrying.value) return
    retrying.value = id
    retryErrors.delete(id)
    // 写入前取消旧轮询，避免迟到的列表回包覆盖重试回执。
    clearTimeout(timer)
    read?.abort()
    loading.value = false
    try {
      const { job } = await retryRelayJob(token, id, lifecycle.signal)
      if (lifecycle.signal.aborted) return
      if (job?.id !== id) throw new Error('核对回执与原任务不符')
      jobs.value = jobs.value.map(item => item.id === id ? job : item)
    } catch (error) {
      if (!lifecycle.signal.aborted) retryErrors.set(id, { name, message: error instanceof Error ? error.message : '重新核对失败' })
    } finally {
      retrying.value = ''
      if (refreshAfterRetry && !lifecycle.signal.aborted) {
        refreshAfterRetry = false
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

  return { source, page, hasMore, jobs, loading, loadError, retryErrors, retrying, show, retry }
}
