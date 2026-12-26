import { computed, onBeforeUnmount, ref, shallowRef } from 'vue'
import {
  applyEpisodeFill,
  dismissEpisodeFillJob,
  fetchEpisodeFillJob,
  fetchTVEpisodeFillJobs,
  getEpisodeFillErrorCode,
  getEpisodeFillErrorMessage,
  getEpisodeFillErrorStatus,
  isEpisodeFillAbortError,
  isEpisodeFillConflictError,
  isEpisodeFillUnknownOutcomeError,
  planEpisodeFill,
  probeEpisodeFill,
} from '../lib/episode-fill-api'
import type {
  EpisodeCoordinate,
  EpisodeFillApplyRequest,
  EpisodeFillCloudTarget,
  EpisodeFillDelivery,
  EpisodeFillJob,
  EpisodeFillPlan,
  EpisodeFillPlanRequest,
  EpisodeFillShareTransferTarget,
  EpisodeFillSource,
  EpisodeFillStrategy,
} from '../types/episodeFill'
import {
  buildED2KEpisodeFillCandidates,
  buildShare115EpisodeFillCandidates,
  episodeFillDeliveryLabel,
  episodeFillDeliveryLinkLabel,
  episodeFillDeliveryRoute,
  episodeFillRequestID,
  episodeKey,
  isEpisodeFillJobActive,
} from '../utils/episodeFill'
import type { TelegramFile } from '../utils/telegramFiles'
import type { TelegramShareCard } from '../utils/telegramShares'
import { clearPortalSession } from './usePortalAuth'
import { useToast } from './useToast'

export interface UseEpisodeFillOptions {
  token: string
  signal: AbortSignal
  kind?: 'movie' | 'tv'
  tmdbId?: string
  source?: EpisodeFillSource
  isExternalBusy?: () => boolean
  onNavigate?: (route: string) => void
}

export interface EpisodeFillSubmitTargets {
  ed2kStrmTargetId?: string
  cloudDownloadTarget?: EpisodeFillCloudTarget
  shareTransferTarget?: EpisodeFillShareTransferTarget
}

const POLL_INTERVAL_MS = 3500

export function useEpisodeFill(options: UseEpisodeFillOptions) {
  const toast = useToast()
  const source: EpisodeFillSource = options.source || 'ed2k'
  const enabled = computed(() => options.kind === 'tv' && /^\d+$/.test((options.tmdbId || '').trim()))
  const strategy = ref<EpisodeFillStrategy>('season_consistency')
  const previewOpen = ref(false)
  const planning = ref(false)
  const probing = ref(false)
  const probingID = ref('')
  const applying = ref(false)
  const applyingDelivery = ref<EpisodeFillDelivery | ''>('')
  const plan = shallowRef<EpisodeFillPlan>()
  const planError = ref('')
  const applyError = ref('')
  const applyNeedsReplan = ref(false)
  const selectedKeys = ref(new Set<string>())
  const pendingApply = shallowRef<EpisodeFillApplyRequest>()
  const activeJob = shallowRef<EpisodeFillJob>()
  const jobDismissed = ref(false)
  const dismissingJob = ref(false)
  const loadingJobs = ref(false)

  let planRevision = 0
  let planAbort: AbortController | undefined
  let pollTimer: ReturnType<typeof setTimeout> | undefined
  let pollAbort: AbortController | undefined
  let lastED2KFiles: readonly TelegramFile[] = []
  let lastShareCards: readonly TelegramShareCard[] = []
  let lastSearchIncomplete = false

  const busy = computed(() => planning.value || probing.value || applying.value || Boolean(options.isExternalBusy?.()))
  const selectedEpisodes = computed(() =>
    (plan.value?.episodes || []).filter(item => selectedKeys.value.has(episodeKey(item.season, item.episode))),
  )
  const canSubmitShareForSelection = computed(() => {
    const current = plan.value
    const count = selectedEpisodes.value.length
    if (!current || count === 0) return false
    if (current.readiness.ready) return true
    if (source !== 'ed2k') return false
    // ED2K 单集子集提交时不强制要求整理暂存目录，前端同步放行。
    return count === 1
      && current.readiness.issues.length > 0
      && current.readiness.issues.every(issue => issue.code === 'staging_required')
  })
  const canSubmitTransferForSelection = computed(() => {
    if (source !== 'share115') return false
    if (!selectedEpisodes.value.length) return false
    return selectedEpisodes.value.every(item => item.transferSupported !== false)
  })
  const visibleJob = computed(() => (jobDismissed.value || activeJob.value?.dismissed ? undefined : activeJob.value))

  function buildPlanPayload(searchIncomplete: boolean, autoProbe = false): EpisodeFillPlanRequest {
    if (source === 'share115') {
      return {
        source: 'share115',
        strategy: strategy.value,
        searchIncomplete,
        autoProbe,
        shareCandidates: buildShare115EpisodeFillCandidates(lastShareCards),
      }
    }
    return {
      source: 'ed2k',
      strategy: strategy.value,
      searchIncomplete,
      candidates: buildED2KEpisodeFillCandidates(lastED2KFiles),
    }
  }

  function stopPolling() {
    if (pollTimer !== undefined) {
      clearTimeout(pollTimer)
      pollTimer = undefined
    }
    pollAbort?.abort()
    pollAbort = undefined
  }

  function schedulePoll(jobId: string) {
    stopPolling()
    if (options.signal.aborted) return
    pollTimer = setTimeout(() => {
      void pollJob(jobId)
    }, POLL_INTERVAL_MS)
  }

  async function pollJob(jobId: string) {
    if (options.signal.aborted) return
    pollAbort?.abort()
    pollAbort = new AbortController()
    const signal = AbortSignal.any([options.signal, pollAbort.signal])
    try {
      const { job } = await fetchEpisodeFillJob(options.token, jobId, signal)
      if (signal.aborted) return
      activeJob.value = job
      if (isEpisodeFillJobActive(job)) {
        schedulePoll(job.id)
      }
    } catch (error) {
      if (signal.aborted || isEpisodeFillAbortError(error)) return
      if (getEpisodeFillErrorStatus(error) === 401) {
        clearPortalSession(options.token)
        return
      }
      if (activeJob.value?.id === jobId && isEpisodeFillJobActive(activeJob.value)) {
        schedulePoll(jobId)
      }
    }
  }

  async function loadRecentJobs() {
    if (!enabled.value || loadingJobs.value || options.signal.aborted) return
    loadingJobs.value = true
    try {
      const { jobs } = await fetchTVEpisodeFillJobs(options.token, options.tmdbId!, {
        limit: 10,
        signal: options.signal,
      })
      if (options.signal.aborted) return
      if (activeJob.value) return
      const matching = jobs.filter(job => !job.dismissed && (job.source || 'ed2k') === source)
      const running = matching.find(job => isEpisodeFillJobActive(job))
      const latest = running || matching[0]
      if (latest && (running || latest.status === 'attention' || latest.status === 'partial')) {
        activeJob.value = latest
        jobDismissed.value = false
        if (running) schedulePoll(latest.id)
      }
    } catch (error) {
      if (options.signal.aborted || isEpisodeFillAbortError(error)) return
      if (getEpisodeFillErrorStatus(error) === 401) clearPortalSession(options.token)
    } finally {
      loadingJobs.value = false
    }
  }

  async function runPlan(searchIncomplete: boolean, autoProbe = source === 'share115') {
    if (!enabled.value || applying.value || probing.value || options.signal.aborted) return
    lastSearchIncomplete = searchIncomplete
    planAbort?.abort()
    planAbort = new AbortController()
    const revision = ++planRevision
    const signal = AbortSignal.any([options.signal, planAbort.signal])
    planning.value = true
    planError.value = ''
    applyError.value = ''
    applyNeedsReplan.value = false
    pendingApply.value = undefined
    try {
      const { plan: nextPlan } = await planEpisodeFill(
        options.token,
        options.tmdbId!,
        buildPlanPayload(searchIncomplete, autoProbe),
        signal,
      )
      if (signal.aborted || revision !== planRevision) return
      plan.value = nextPlan
      selectedKeys.value = new Set(nextPlan.episodes.map(item => episodeKey(item.season, item.episode)))
    } catch (error) {
      if (signal.aborted || revision !== planRevision || isEpisodeFillAbortError(error)) return
      if (getEpisodeFillErrorStatus(error) === 401) clearPortalSession(options.token)
      planError.value = getEpisodeFillErrorMessage(error, '生成补缺预览失败，请稍后重试')
    } finally {
      if (revision === planRevision) planning.value = false
    }
  }

  async function probePending(probeIds?: string[]) {
    if (source !== 'share115' || !enabled.value || busy.value || options.signal.aborted) return
    planAbort?.abort()
    planAbort = new AbortController()
    const revision = ++planRevision
    const signal = AbortSignal.any([options.signal, planAbort.signal])
    probing.value = true
    probingID.value = probeIds?.length === 1 ? probeIds[0]! : ''
    applyError.value = ''
    applyNeedsReplan.value = false
    pendingApply.value = undefined
    try {
      const base = buildPlanPayload(lastSearchIncomplete)
      const { plan: nextPlan } = await probeEpisodeFill(
        options.token,
        options.tmdbId!,
        {
          ...base,
          ...(probeIds?.length ? { probeIds } : {}),
          maxLinks: probeIds?.length ? Math.min(probeIds.length, 3) : 3,
          maxRequests: 6,
        },
        signal,
      )
      if (signal.aborted || revision !== planRevision) return
      plan.value = nextPlan
      selectedKeys.value = new Set(nextPlan.episodes.map(item => episodeKey(item.season, item.episode)))
      const used = nextPlan.summary.probeRequestsUsed || 0
      const covered = nextPlan.summary.selectedCount
      const notice = (nextPlan.probeNotice || '').trim()
      // 后端仅在存在限流、超时、跳过、超层或需续查等提醒时返回 probeNotice，统一走 warning 避免误报成功。
      if (notice) {
        toast.warning(notice, { title: '115 分享核对提醒' })
      } else {
        toast.success(
          `已核对完成（消耗 ${used} 次 115 请求），当前可补 ${covered} / ${nextPlan.summary.missingTotal} 集。`,
          { title: '115 分享核对完成' },
        )
      }
    } catch (error) {
      if (signal.aborted || revision !== planRevision || isEpisodeFillAbortError(error)) return
      if (getEpisodeFillErrorStatus(error) === 401) clearPortalSession(options.token)
      const message = getEpisodeFillErrorMessage(error, '检查 115 分享失败，请稍后重试')
      applyError.value = message
      toast.warning(message, { title: '检查未完成' })
    } finally {
      if (revision === planRevision) {
        probing.value = false
        probingID.value = ''
      }
    }
  }

  function openPreview(items: readonly TelegramFile[] | readonly TelegramShareCard[], searchIncomplete: boolean) {
    if (!enabled.value) return
    if (source === 'share115') lastShareCards = items as readonly TelegramShareCard[]
    else lastED2KFiles = items as readonly TelegramFile[]
    previewOpen.value = true
    void runPlan(searchIncomplete)
  }

  function refreshPlan(items: readonly TelegramFile[] | readonly TelegramShareCard[], searchIncomplete: boolean) {
    if (source === 'share115') lastShareCards = items as readonly TelegramShareCard[]
    else lastED2KFiles = items as readonly TelegramFile[]
    return runPlan(searchIncomplete)
  }

  function closePreview() {
    if (applying.value || probing.value) return
    planAbort?.abort()
    previewOpen.value = false
    planError.value = ''
    applyError.value = ''
    applyNeedsReplan.value = false
    pendingApply.value = undefined
    lastED2KFiles = []
    lastShareCards = []
  }

  function setStrategy(next: EpisodeFillStrategy) {
    if (strategy.value === next || applying.value || probing.value) return
    strategy.value = next
    if (previewOpen.value) {
      // 切换策略时直接复用已缓存的分享快照，不再重复自动请求 115。
      void runPlan(lastSearchIncomplete, false)
    }
  }

  function toggleEpisode(season: number, episode: number) {
    if (applying.value || probing.value || pendingApply.value) return
    const key = episodeKey(season, episode)
    const next = new Set(selectedKeys.value)
    if (next.has(key)) next.delete(key)
    else next.add(key)
    selectedKeys.value = next
    applyError.value = ''
  }

  function toggleSeason(season: number) {
    if (applying.value || probing.value || pendingApply.value || !plan.value) return
    const seasonItems = plan.value.episodes.filter(item => item.season === season)
    if (!seasonItems.length) return
    const allSelected = seasonItems.every(item => selectedKeys.value.has(episodeKey(item.season, item.episode)))
    const next = new Set(selectedKeys.value)
    for (const item of seasonItems) {
      const key = episodeKey(item.season, item.episode)
      if (allSelected) next.delete(key)
      else next.add(key)
    }
    selectedKeys.value = next
    applyError.value = ''
  }

  function clearSelectedEpisodes() {
    if (applying.value || probing.value || pendingApply.value) return
    selectedKeys.value = new Set()
    applyError.value = ''
  }

  async function executeApply(payload: EpisodeFillApplyRequest, retry: boolean) {
    if (!enabled.value || applying.value || options.signal.aborted) return
    const delivery: EpisodeFillDelivery = payload.delivery || 'share_strm'
    applying.value = true
    applyingDelivery.value = delivery
    applyError.value = ''
    applyNeedsReplan.value = false
    try {
      const signal = AbortSignal.any([options.signal, AbortSignal.timeout(45000)])
      const { job } = await applyEpisodeFill(options.token, options.tmdbId!, payload, signal)
      if (options.signal.aborted) return
      pendingApply.value = undefined
      stopPolling()
      activeJob.value = job
      jobDismissed.value = false
      previewOpen.value = false
      if (isEpisodeFillJobActive(job)) schedulePoll(job.id)
      const jobDelivery = job.delivery || delivery
      const jobSource = job.source || source
      const route = episodeFillDeliveryRoute(jobDelivery, jobSource)
      const label = episodeFillDeliveryLabel(jobDelivery)
      const action = options.onNavigate
        ? { label: episodeFillDeliveryLinkLabel(jobDelivery, jobSource), onClick: () => options.onNavigate!(route) }
        : undefined
      toast.success(
        retry
          ? `已核实原补缺任务（${label}，共 ${job.total} 集），未重复提交。`
          : `已受理补缺任务（${label}，共 ${job.total} 集），正在后台执行。`,
        { title: `一键补缺 · ${label}`, action },
      )
    } catch (error) {
      if (options.signal.aborted) return
      const status = getEpisodeFillErrorStatus(error)
      const code = getEpisodeFillErrorCode(error)
      const unknown = isEpisodeFillUnknownOutcomeError(error) || (retry && (status === 401 || status === 403))
      const conflict = isEpisodeFillConflictError(error)
        || ['plan_expired', 'config_changed', 'missing_changed', 'numbering_changed', 'already_in_flight'].includes(code || '')
      if (unknown) {
        pendingApply.value = payload
        applyError.value = '提交结果尚未确认，已保留原请求编号，请点击「核实原提交」确认。'
        toast.warning(applyError.value, { title: '提交结果待核对' })
      } else {
        pendingApply.value = undefined
        applyNeedsReplan.value = conflict
        applyError.value = getEpisodeFillErrorMessage(error, `提交${episodeFillDeliveryLabel(delivery)}失败`)
        if (conflict) {
          toast.warning(applyError.value, { title: '需要重新预览' })
        } else {
          toast.error(applyError.value, { title: '提交补缺集失败' })
        }
      }
      if (status === 401) clearPortalSession(options.token)
    } finally {
      applying.value = false
      applyingDelivery.value = ''
    }
  }

  function submitSelected(delivery: EpisodeFillDelivery, targets: EpisodeFillSubmitTargets = {}) {
    if (!plan.value || busy.value) return
    if (pendingApply.value) {
      toast.warning('上一次补缺提交结果待核对，请先点击底栏「核实原提交」，避免重复建批。', { title: '存在待核对提交' })
      return
    }
    if (!selectedEpisodes.value.length) return
    if (delivery === 'share_strm' && !canSubmitShareForSelection.value) {
      applyError.value = plan.value.readiness.setupMessage || '分享 STRM 前置配置未就绪'
      return
    }
    if (delivery === 'ed2k_strm' && !targets.ed2kStrmTargetId) {
      applyError.value = '请先在上方选择 ED2K STRM 输出目录'
      return
    }
    if (delivery === 'cloud_download' && !targets.cloudDownloadTarget) {
      applyError.value = '请先在上方选择云下载目标目录'
      return
    }
    if (delivery === 'share_transfer') {
      if (!targets.shareTransferTarget) {
        applyError.value = '请先在上方选择 115 转存目录'
        return
      }
      if (!canSubmitTransferForSelection.value) {
        applyError.value = '所选剧集中包含分享子目录内的单集，暂不支持精准转存，请取消勾选或改用分享 STRM'
        return
      }
    }
    const picked: EpisodeCoordinate[] = selectedEpisodes.value.map(item => ({
      season: item.season,
      episode: item.episode,
    }))
    const payload: EpisodeFillApplyRequest = {
      planId: plan.value.planId,
      requestId: episodeFillRequestID(),
      delivery,
      selectedEpisodes: picked,
      ...(delivery === 'ed2k_strm' ? { ed2kStrmTargetId: targets.ed2kStrmTargetId } : {}),
      ...(delivery === 'cloud_download' ? { cloudDownloadTarget: targets.cloudDownloadTarget } : {}),
      ...(delivery === 'share_transfer' ? { shareTransferTarget: targets.shareTransferTarget } : {}),
    }
    void executeApply(payload, false)
  }

  function retryPendingApply() {
    if (!pendingApply.value || busy.value) return
    void executeApply(pendingApply.value, true)
  }

  async function dismissJob() {
    const current = visibleJob.value
    if (!current || dismissingJob.value || options.signal.aborted) return
    if (isEpisodeFillJobActive(current)) {
      jobDismissed.value = true
      return
    }
    dismissingJob.value = true
    stopPolling()
    try {
      const signal = AbortSignal.any([options.signal, AbortSignal.timeout(15000)])
      const { job } = await dismissEpisodeFillJob(options.token, current.id, signal)
      if (options.signal.aborted || activeJob.value?.id !== current.id) return
      if (job?.id !== current.id) throw new Error('关闭回执与原任务不符')
      activeJob.value = job
      jobDismissed.value = true
    } catch (error) {
      if (options.signal.aborted || isEpisodeFillAbortError(error)) return
      if (getEpisodeFillErrorStatus(error) === 401) clearPortalSession(options.token)
      toast.error(getEpisodeFillErrorMessage(error), { title: '关闭补缺提示失败' })
    } finally {
      dismissingJob.value = false
    }
  }

  function refreshActiveJob() {
    if (!dismissingJob.value && activeJob.value?.id) void pollJob(activeJob.value.id)
  }

  onBeforeUnmount(() => {
    planAbort?.abort()
    stopPolling()
    lastED2KFiles = []
    lastShareCards = []
  })

  return {
    source,
    enabled,
    strategy,
    previewOpen,
    planning,
    probing,
    probingID,
    applying,
    applyingDelivery,
    busy,
    plan,
    planError,
    applyError,
    applyNeedsReplan,
    selectedKeys,
    selectedEpisodes,
    canSubmitShareForSelection,
    canSubmitTransferForSelection,
    pendingApply,
    activeJob,
    visibleJob,
    dismissingJob,
    loadRecentJobs,
    openPreview,
    refreshPlan,
    probePending,
    closePreview,
    setStrategy,
    toggleEpisode,
    toggleSeason,
    clearSelectedEpisodes,
    submitSelected,
    retryPendingApply,
    dismissJob,
    refreshActiveJob,
  }
}

export type EpisodeFillController = ReturnType<typeof useEpisodeFill>
