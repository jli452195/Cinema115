import { computed, onBeforeUnmount, onMounted, reactive, ref, shallowRef, watch } from 'vue'
import { onBeforeRouteLeave, onBeforeRouteUpdate } from 'vue-router'
import { portalUser } from './usePortalAuth'
import {
  MediaQualityRequestError,
  fetchMediaQualitySettings,
  previewMediaQuality,
  saveMediaQualityPolicy,
} from '../lib/media-quality-api'
import {
  MEDIA_QUALITY_MAX_CANDIDATES,
  applySamplePreviewPreset,
  buildPreviewWork,
  mediaQualityPolicySignature,
  mediaQualityPreviewInputSignature,
  normalizePolicyForCatalog,
  parsePreviewCandidates,
  validateMediaQualityPolicy,
  type PreviewWorkDraft,
} from '../utils/mediaQuality'
import type {
  MediaQualityComparisonKind,
  MediaQualityPolicy,
  MediaQualityPreviewRequest,
  MediaQualityPreviewResponse,
  MediaQualitySettingsResponse,
  MediaQualityShareCandidateDraft,
} from '../types/mediaQuality'

type MediaQualityDialogKind = 'leave' | 'reload' | 'reset' | ''

function formatError(reason: unknown): string {
  return reason instanceof Error && reason.message ? reason.message : '操作失败，请重试'
}

export function useMediaQualitySettings(getToken: () => string) {
  const settings = shallowRef<MediaQualitySettingsResponse>()
  const draft = ref<MediaQualityPolicy>({ groups: [], slots: [] })
  const draftGeneration = ref(0)

  const loading = ref(true)
  const saving = ref(false)
  const conflict = ref(false)
  const error = ref('')
  const notice = ref('')
  const dialog = ref<MediaQualityDialogKind>('')

  const candidatesText = ref('')
  const shareCandidates = ref<MediaQualityShareCandidateDraft[]>([])
  const comparisonKind = ref<MediaQualityComparisonKind>('')
  const workDraft = reactive<PreviewWorkDraft>({
    enabled: false,
    kind: 'movie',
    tmdbId: '',
    season: '',
    episode: '',
  })
  const previewing = ref(false)
  const previewError = ref('')
  const previewResult = shallowRef<MediaQualityPreviewResponse>()
  const previewUsedDraft = ref(false)
  const lastPreviewSignature = ref('')

  let lifecycle = new AbortController()
  let previewController = new AbortController()
  let readSequence = 0
  let previewSequence = 0
  let leaveDecision: ((value: boolean) => void) | undefined

  const catalog = computed(() => settings.value?.catalog ?? [])
  const baselinePolicy = computed(() =>
    settings.value ? normalizePolicyForCatalog(settings.value.policy, settings.value.catalog) : undefined,
  )
  const dirty = computed(() =>
    Boolean(
      baselinePolicy.value
      && mediaQualityPolicySignature(draft.value) !== mediaQualityPolicySignature(baselinePolicy.value),
    ),
  )
  const validationIssues = computed(() =>
    settings.value ? validateMediaQualityPolicy(draft.value, settings.value.catalog) : [],
  )
  const isDraftValid = computed(() => validationIssues.value.length === 0)
  const locked = computed(() => loading.value || saving.value)

  const parsedCandidates = computed(() => parsePreviewCandidates(candidatesText.value, shareCandidates.value))
  const parsedWork = computed(() => buildPreviewWork(workDraft))
  const currentPreviewSignature = computed(() =>
    mediaQualityPreviewInputSignature(
      draft.value,
      parsedCandidates.value.candidates,
      parsedWork.value.work,
      comparisonKind.value,
    ),
  )
  const previewStale = computed(() =>
    Boolean(previewResult.value && lastPreviewSignature.value !== currentPreviewSignature.value),
  )
  const previewInputError = computed(() => {
    if (parsedCandidates.value.error) return parsedCandidates.value.error
    if (parsedWork.value.error) return parsedWork.value.error
    if (dirty.value && !isDraftValid.value) {
      return `当前草稿存在未修正的参数错误：${validationIssues.value[0]?.message ?? '请检查权重与档位分'}`
    }
    return ''
  })
  const canRunPreview = computed(() =>
    !loading.value
    && !previewing.value
    && !!settings.value
    && !previewInputError.value
    && (parsedCandidates.value.count > 0 || Boolean(parsedWork.value.work)),
  )

  const requestSignal = () => AbortSignal.any([lifecycle.signal, AbortSignal.timeout(15000)])

  function applySettings(response: MediaQualitySettingsResponse) {
    settings.value = response
    draft.value = normalizePolicyForCatalog(response.policy, response.catalog)
    draftGeneration.value++
    conflict.value = false
  }

  async function read() {
    const requestId = ++readSequence
    const session = lifecycle.signal
    loading.value = true
    error.value = ''
    notice.value = ''
    try {
      const value = await fetchMediaQualitySettings(getToken(), requestSignal())
      if (session.aborted || requestId !== readSequence) return
      applySettings(value)
    } catch (reason) {
      if (session.aborted || requestId !== readSequence) return
      error.value = formatError(reason)
    } finally {
      if (!session.aborted && requestId === readSequence) loading.value = false
    }
  }

  async function save() {
    if (locked.value || !settings.value || !dirty.value || !isDraftValid.value) return
    const session = lifecycle.signal
    saving.value = true
    error.value = ''
    notice.value = ''
    try {
      const normalized = normalizePolicyForCatalog(draft.value, settings.value.catalog)
      const value = await saveMediaQualityPolicy(
        getToken(),
        {
          expectedRevision: settings.value.revision,
          policy: normalized,
        },
        requestSignal(),
      )
      if (session.aborted) return
      applySettings(value)
      notice.value = '版本评分配置已保存'
    } catch (reason) {
      if (session.aborted) return
      if (reason instanceof MediaQualityRequestError && reason.status === 409) {
        conflict.value = true
        error.value = '服务端配置已被其他操作更新。当前草稿已保留，可重新读取最新配置后再调整并保存。'
      } else {
        error.value = `${formatError(reason)}。当前草稿已保留，可稍后重试保存。`
      }
    } finally {
      if (!session.aborted) saving.value = false
    }
  }

  function requestReload() {
    if (locked.value) return
    if (dirty.value) dialog.value = 'reload'
    else void read()
  }

  function requestReset() {
    if (locked.value || !settings.value) return
    dialog.value = 'reset'
  }

  function decide(confirmed: boolean) {
    const action = dialog.value
    dialog.value = ''
    if (action === 'leave') {
      leaveDecision?.(confirmed)
      leaveDecision = undefined
      return
    }
    if (!confirmed) return
    if (action === 'reload') {
      void read()
      return
    }
    if (action === 'reset' && settings.value) {
      draft.value = normalizePolicyForCatalog(settings.value.defaults, settings.value.catalog)
      draftGeneration.value++
      error.value = ''
      notice.value = '已恢复默认草稿，保存配置后才会生效'
    }
  }

  async function runPreview() {
    if (!canRunPreview.value || !settings.value) return
    const requestId = ++previewSequence
    previewController.abort()
    previewController = new AbortController()
    const signal = AbortSignal.any([lifecycle.signal, previewController.signal, AbortSignal.timeout(20000)])

    previewing.value = true
    previewError.value = ''

    const useDraftPolicy = dirty.value
    const normalizedPolicy = normalizePolicyForCatalog(draft.value, settings.value.catalog)
    // 记录本次请求发起时的输入快照，避免慢响应返回时误清掉中途编辑产生的过期提示。
    const evaluatedSignature = mediaQualityPreviewInputSignature(
      normalizedPolicy,
      parsedCandidates.value.candidates,
      parsedWork.value.work,
      comparisonKind.value,
    )
    const body: MediaQualityPreviewRequest = {
      candidates: parsedCandidates.value.candidates,
    }
    if (useDraftPolicy) {
      body.policy = normalizedPolicy
    }
    if (comparisonKind.value) {
      body.comparisonKind = comparisonKind.value
    }
    if (parsedWork.value.work) {
      body.work = parsedWork.value.work
    }

    try {
      const result = await previewMediaQuality(getToken(), body, signal)
      if (requestId !== previewSequence || lifecycle.signal.aborted) return
      previewResult.value = result
      previewUsedDraft.value = useDraftPolicy
      lastPreviewSignature.value = evaluatedSignature
    } catch (reason) {
      if (requestId !== previewSequence || lifecycle.signal.aborted) return
      previewError.value = formatError(reason)
    } finally {
      if (requestId === previewSequence && !lifecycle.signal.aborted) previewing.value = false
    }
  }

  function addShareCandidate(candidate: MediaQualityShareCandidateDraft): boolean {
    if (parsedCandidates.value.count >= MEDIA_QUALITY_MAX_CANDIDATES) return false
    if (shareCandidates.value.some(item => item.key === candidate.key)) return false
    shareCandidates.value = [...shareCandidates.value, candidate]
    previewError.value = ''
    return true
  }

  function removeShareCandidate(key: string) {
    shareCandidates.value = shareCandidates.value.filter(item => item.key !== key)
    previewError.value = ''
  }

  function fillSampleCandidates() {
    const preset = applySamplePreviewPreset(workDraft)
    candidatesText.value = preset.candidatesText
    comparisonKind.value = preset.comparisonKind
    previewError.value = ''
  }

  function clearPreviewInputs() {
    candidatesText.value = ''
    shareCandidates.value = []
    previewError.value = ''
  }

  function clearWorkFilter() {
    workDraft.enabled = false
    workDraft.tmdbId = ''
    workDraft.season = ''
    workDraft.episode = ''
  }

  function beforeUnload(event: BeforeUnloadEvent) {
    if (dirty.value || saving.value) {
      event.preventDefault()
      event.returnValue = ''
    }
  }

  onBeforeRouteUpdate(() => !saving.value)
  onBeforeRouteLeave(() => {
    leaveDecision?.(false)
    leaveDecision = undefined
    if (saving.value) {
      error.value = '正在保存配置，请稍后再离开'
      return false
    }
    if (!dirty.value) return true
    dialog.value = 'leave'
    return new Promise<boolean>(resolve => {
      leaveDecision = resolve
    })
  })

  watch([() => portalUser.value?.id, () => portalUser.value?.role], () => {
    lifecycle.abort()
    previewController.abort()
    readSequence++
    previewSequence++
    lifecycle = new AbortController()
    previewController = new AbortController()
    settings.value = undefined
    draft.value = { groups: [], slots: [] }
    draftGeneration.value++
    conflict.value = false
    saving.value = false
    previewing.value = false
    shareCandidates.value = []
    comparisonKind.value = ''
    previewResult.value = undefined
    lastPreviewSignature.value = ''
    previewError.value = ''
    error.value = ''
    notice.value = ''
    dialog.value = ''
    leaveDecision?.(false)
    leaveDecision = undefined
    if (portalUser.value?.role === 'admin') void read()
  })

  onMounted(() => {
    window.addEventListener('beforeunload', beforeUnload)
    void read()
  })

  onBeforeUnmount(() => {
    lifecycle.abort()
    previewController.abort()
    window.removeEventListener('beforeunload', beforeUnload)
    leaveDecision?.(false)
  })

  return {
    settings,
    draft,
    draftGeneration,
    catalog,
    loading,
    saving,
    conflict,
    error,
    notice,
    dialog,
    dirty,
    locked,
    validationIssues,
    isDraftValid,
    candidatesText,
    shareCandidates,
    comparisonKind,
    workDraft,
    parsedCandidates,
    previewInputError,
    canRunPreview,
    previewing,
    previewError,
    previewResult,
    previewUsedDraft,
    previewStale,
    save,
    requestReload,
    requestReset,
    decide,
    runPreview,
    addShareCandidate,
    removeShareCandidate,
    fillSampleCandidates,
    clearPreviewInputs,
    clearWorkFilter,
  }
}
