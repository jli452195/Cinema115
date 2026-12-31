<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { RouterLink, useRouter } from 'vue-router'
import {
  IconCheck,
  IconCopy,
  IconDownload,
  IconExternalLink,
  IconFolder,
  IconKey,
  IconLoader2,
  IconLock,
  IconPlayerPlay,
  IconRefresh,
  IconSearch,
  IconX,
} from '@tabler/icons-vue'
import BottomSheetDialog from './BottomSheetDialog.vue'
import SegmentedControl from './SegmentedControl.vue'
import ShareTransferDirectory from './ShareTransferDirectory.vue'
import ShareTransferButton from './ShareTransferButton.vue'
import CloudDownloadDirectory from './CloudDownloadDirectory.vue'
import jyingLogo from '../assets/jying.svg'
import { useShareTransfer } from '../composables/useShareTransfer'
import { useShareSTRMRun, type ShareSTRMResource } from '../composables/useShareSTRMRun'
import { useCloudDownloadTarget } from '../composables/useCloudDownloadTarget'
import { useCloudDownloadAction, type CloudDownloadActionStatus } from '../composables/useCloudDownloadAction'
import { useToast } from '../composables/useToast'
import { copyText } from '../utils/clipboard'
import { normalize115Share } from '../utils/shareLink'
import { magnetKey } from '../lib/cloud-download-batch'
import {
  jyingRequest,
  JyingError,
  type JyingResource,
  type JyingSearchResult,
} from '../types/jying'
import {
  buildJyingPackageOptions,
  buildJyingSpecOptions,
  buildJyingTypeOptions,
  canJyingCloudDownload,
  canJyingShare115,
  formatJyingCopyPayload,
  jyingMatchedByLabel,
  jyingResourceMatchesSpecs,
  jyingResourceMetrics,
  jyingResourceSearchText,
  jyingResourceTitle,
} from '../utils/jyingResources'

const props = defineProps<{
  token: string
  kind: 'movie' | 'tv'
  tmdbId: string
  title: string
  themeColors?: Record<string, string>
}>()

const emit = defineEmits<{ close: [] }>()

const router = useRouter()
const toast = useToast()
const sheetDialog = ref<InstanceType<typeof BottomSheetDialog>>()
const lifecycle = new AbortController()
let activeSearchController: AbortController | undefined

const result = ref<JyingSearchResult>()
const phase = ref<'' | 'search'>('')
const error = ref('')
const errorCode = ref('')
const selectedType = ref('all')
const selectedPackage = ref('all')
const selectedSpecs = ref<string[]>([])
const query = ref('')
const copiedKey = ref('')
const copyFallback = ref<{ id: number; text: string } | null>(null)
let copyTimer: ReturnType<typeof setTimeout> | undefined

// 复用现有 115 转存、分享 STRM 与磁力/ED2K 云下载能力。
const transfers = useShareTransfer(props.token, lifecycle.signal)
const shareRuns = useShareSTRMRun(props.token, lifecycle.signal, {
  scope: `jying/${props.kind}/${props.tmdbId}`,
})
const cloudTarget = useCloudDownloadTarget(props.token, lifecycle.signal, {
  autoLoad: !!props.token,
})
const cloudStatuses = ref<Record<string, CloudDownloadActionStatus>>({})
const cloudDownloads = useCloudDownloadAction(props.token, lifecycle.signal, cloudStatuses, cloudTarget)

const writing = computed(() => shareRuns.preparing.value > 0 || cloudDownloads.busy.value)

const allResources = computed(() => result.value?.resources || [])
const typeOptions = computed(() => buildJyingTypeOptions(allResources.value))
const resourcesByType = computed(() => {
  if (selectedType.value === 'all') return allResources.value
  return allResources.value.filter(item => item.type === selectedType.value)
})
const packageOptions = computed(() => buildJyingPackageOptions(resourcesByType.value))
const resourcesByPackage = computed(() => {
  if (selectedPackage.value === 'all') return resourcesByType.value
  return resourcesByType.value.filter(item => item.packageKind === selectedPackage.value)
})
const specOptions = computed(() =>
  buildJyingSpecOptions(
    resourcesByPackage.value,
    selectedType.value === 'all' && selectedPackage.value === 'all' ? result.value?.availableSpecBadges : undefined,
  ),
)
const filteredResources = computed(() => {
  const keyword = query.value.trim().toLowerCase()
  return resourcesByPackage.value.filter(item => {
    if (!jyingResourceMatchesSpecs(item, selectedSpecs.value)) return false
    if (keyword && !jyingResourceSearchText(item).includes(keyword)) return false
    return true
  })
})

const hasVisible115 = computed(() => filteredResources.value.some(canJyingShare115))
const hasVisibleCloud = computed(() => filteredResources.value.some(canJyingCloudDownload))
const hasActiveFilters = computed(
  () =>
    selectedType.value !== 'all' ||
    selectedPackage.value !== 'all' ||
    selectedSpecs.value.length > 0 ||
    query.value.trim() !== '',
)

const candidateOptions = computed(() =>
  (result.value?.candidates || []).map(item => ({
    value: item.id,
    label: item.releaseYear ? `${item.title} (${item.releaseYear})` : item.title,
    count: item.resourceCount,
  })),
)

const activeMovieId = computed(() => result.value?.movie?.id ?? 0)
const matchedSummary = computed(() => {
  const data = result.value
  if (!data?.movie) return ''
  const parts = [jyingMatchedByLabel(data.matchedBy)]
  if (data.movie.releaseYear) parts.push(String(data.movie.releaseYear))
  if (data.movie.seasonCount) parts.push(`共 ${data.movie.seasonCount} 季`)
  if (data.cached) parts.push('缓存命中')
  return parts.filter(Boolean).join(' · ')
})

function shareResourceID(item: JyingResource): string {
  return `${item.id}\u0000${normalize115Share(item.url)}\u0000${item.password?.trim() || ''}`
}

function buildShareSTRMResource(item: JyingResource): ShareSTRMResource {
  const normalized = normalize115Share(item.url)
  const password = item.password?.trim() || ''
  return {
    id: shareResourceID(item),
    identity: `jying/${props.kind}/${props.tmdbId}/${result.value?.movie?.id || 0}/${item.id}/${normalized}/${password}`,
    description: ['聚影', props.title, jyingResourceTitle(item)].filter(Boolean).join(' · '),
    load: async () => [{ url: item.url, password }],
  }
}

function cloudResourceID(item: JyingResource): string {
  return magnetKey(item.url) || `jying:${item.id}:${item.url}`
}

function resetLocalFilters() {
  selectedType.value = 'all'
  selectedPackage.value = 'all'
  selectedSpecs.value = []
  query.value = ''
}

function selectType(value: string) {
  selectedType.value = value
  selectedPackage.value = 'all'
  // 切换网盘类型后，清理不再存在的已选规格气泡。
  const validCodes = new Set(buildJyingSpecOptions(resourcesByType.value).map(item => item.code))
  selectedSpecs.value = selectedSpecs.value.filter(code => validCodes.has(code))
}

function selectPackage(value: string) {
  selectedPackage.value = value
  const validCodes = new Set(buildJyingSpecOptions(resourcesByPackage.value).map(item => item.code))
  selectedSpecs.value = selectedSpecs.value.filter(code => validCodes.has(code))
}

function toggleSpec(code: string) {
  if (selectedSpecs.value.includes(code)) {
    selectedSpecs.value = selectedSpecs.value.filter(item => item !== code)
  } else {
    selectedSpecs.value = [...selectedSpecs.value, code]
  }
}

async function runSearch(options: { refresh?: boolean; movieId?: number } = {}) {
  activeSearchController?.abort()
  const controller = new AbortController()
  activeSearchController = controller
  const signal = AbortSignal.any([lifecycle.signal, controller.signal])

  phase.value = 'search'
  error.value = ''
  errorCode.value = ''
  copyFallback.value = null

  try {
    const data = await jyingRequest<JyingSearchResult>(
      props.token,
      'search',
      signal,
      'POST',
      {
        kind: props.kind,
        tmdbId: props.tmdbId,
        movieId: options.movieId || 0,
        refresh: Boolean(options.refresh),
      },
    )
    if (signal.aborted) return
    result.value = data
    if (!options.movieId || options.refresh) {
      resetLocalFilters()
    } else {
      selectedType.value = 'all'
      selectedPackage.value = 'all'
      selectedSpecs.value = []
    }
    const shareItems = data.resources.filter(canJyingShare115).map(buildShareSTRMResource)
    if (shareItems.length) {
      void shareRuns.restore(shareItems)
    }
  } catch (reason) {
    if (signal.aborted) return
    error.value = reason instanceof Error ? reason.message : '聚影搜索失败'
    errorCode.value = reason instanceof JyingError ? reason.code : ''
  } finally {
    if (activeSearchController === controller) {
      activeSearchController = undefined
      phase.value = ''
    }
  }
}

function switchCandidate(movieId: number) {
  if (!movieId || movieId === activeMovieId.value || phase.value === 'search') return
  void runSearch({ movieId })
}

async function copyResource(item: JyingResource, mode: 'link' | 'password' = 'link') {
  const payload = mode === 'password' ? (item.password?.trim() || '') : formatJyingCopyPayload(item)
  if (!payload) return
  copyFallback.value = null
  const key = `${mode}:${item.id}`
  try {
    await copyText(payload)
    copiedKey.value = key
    clearTimeout(copyTimer)
    copyTimer = setTimeout(() => {
      if (copiedKey.value === key) copiedKey.value = ''
    }, 2000)
    toast.success(mode === 'password' ? '提取码已复制' : item.password ? '链接与提取码已复制' : '链接已复制')
  } catch {
    copyFallback.value = { id: item.id, text: payload }
  }
}

function triggerShareSTRM(item: JyingResource) {
  if (!canJyingShare115(item) || phase.value !== '') return
  void shareRuns.submit(buildShareSTRMResource(item))
}

async function triggerCloudDownload(item: JyingResource) {
  if (!canJyingCloudDownload(item) || phase.value !== '') return
  const key = cloudResourceID(item)
  const status = await cloudDownloads.submit(item.url, key)
  if (!status || lifecycle.signal.aborted) return
  if (status.success) {
    toast.success(status.message || '已提交 1 条离线任务', {
      title: '已提交 115 云下载',
      key: `jying-cloud:${key}`,
      action: {
        label: '查看云下载',
        onClick: event => {
          if (writing.value) {
            event.preventDefault()
            return
          }
          void router.push('/115/cloud-download')
        },
      },
    })
  } else if (!status.uncertain && !status.needsConfig) {
    toast.error(status.message || '提交 115 云下载失败', { key: `jying-cloud:${key}` })
  }
}

onMounted(() => {
  void runSearch()
})

onBeforeUnmount(() => {
  clearTimeout(copyTimer)
  activeSearchController?.abort()
  lifecycle.abort()
})
</script>

<template>
  <Teleport to="body">
    <BottomSheetDialog
      ref="sheetDialog"
      :style="themeColors"
      aria-labelledby="jy-title"
      aria-describedby="jy-work-title"
      class="jy-dialog media-search-dialog"
      :close-disabled="writing"
      @close="emit('close')"
      v-slot="{ close }"
    >
      <div class="jy-layout">
        <header class="jy-header" data-sheet-drag>
          <div class="jy-brand">
            <img :src="jyingLogo" alt="" width="34" height="34" />
          </div>
          <div class="jy-heading">
            <h2 id="jy-title">聚影资源搜索</h2>
            <p id="jy-work-title" :title="title">
              {{ title }}<template v-if="matchedSummary"> · {{ matchedSummary }}</template>
            </p>
          </div>
          <button
            type="button"
            aria-label="刷新搜索"
            title="刷新搜索"
            :disabled="phase === 'search' || writing"
            class="jy-refresh-button"
            @click="runSearch({ refresh: true, movieId: activeMovieId || undefined })"
          >
            <IconRefresh :size="18" stroke="1.8" aria-hidden="true" :class="{ 'jy-spinning': phase === 'search' }" />
            <span class="jy-refresh-label">刷新搜索</span>
          </button>
          <button
            autofocus
            type="button"
            aria-label="关闭聚影搜索"
            :disabled="writing"
            class="jy-icon-button"
            @click="close()"
          >
            <IconX :size="18" stroke="1.8" aria-hidden="true" />
          </button>
        </header>

        <div class="jy-body" data-auto-scrollbar :aria-busy="phase === 'search'">
          <div v-if="candidateOptions.length > 1" class="jy-candidates">
            <span class="jy-candidates-label">匹配条目</span>
            <SegmentedControl
              label="选择聚影匹配条目"
              appearance="filter-row"
              density="compact"
              :model-value="activeMovieId"
              :options="candidateOptions"
              :disabled="phase === 'search' || writing"
              @update:model-value="switchCandidate"
            />
          </div>

          <div v-if="allResources.length" class="jy-controls">
            <div class="jy-tabs">
              <SegmentedControl
                label="资源类型筛选"
                appearance="underline"
                density="compact"
                fade-end
                :model-value="selectedType"
                :options="typeOptions"
                :disabled="writing"
                @update:model-value="selectType"
              />
            </div>

            <div v-if="packageOptions.length > 1" class="jy-sub-filter">
              <SegmentedControl
                label="剧集分包筛选"
                appearance="filter-row"
                density="compact"
                :model-value="selectedPackage"
                :options="packageOptions"
                :disabled="writing"
                @update:model-value="selectPackage"
              />
            </div>

            <div v-if="specOptions.length" class="jy-spec-strip" role="group" aria-label="规格脚标筛选">
              <button
                v-for="badge in specOptions"
                :key="badge.code"
                type="button"
                class="jy-spec-chip"
                :aria-pressed="selectedSpecs.includes(badge.code)"
                :disabled="writing"
                @click="toggleSpec(badge.code)"
              >
                <span>{{ badge.label }}</span>
                <span class="jy-spec-count tabular-nums">{{ badge.count }}</span>
              </button>
            </div>

            <label class="jy-search-field">
              <IconSearch :size="16" stroke="1.8" aria-hidden="true" />
              <span class="sr-only">筛选当前资源</span>
              <input
                v-model="query"
                type="search"
                placeholder="筛选网盘、清晰度、HDR、字幕或大小"
                :disabled="writing"
              />
            </label>
          </div>

          <div class="jy-results-heading">
            <div class="jy-results-summary">
              <h3>{{ selectedType === 'all' ? '可用资源' : typeOptions.find(item => item.value === selectedType)?.label || '可用资源' }}</h3>
              <span v-if="phase === 'search'" role="status">{{ result ? '正在刷新…' : '正在按 TMDB 精确搜索…' }}</span>
              <span v-else-if="result" role="status">
                {{ hasActiveFilters ? `显示 ${filteredResources.length} / ${allResources.length} 条` : `${allResources.length} 条资源` }}
              </span>
            </div>
            <div v-if="hasVisible115 || (token && hasVisibleCloud)" class="jy-directories">
              <CloudDownloadDirectory
                v-if="token && hasVisibleCloud"
                :controller="cloudTarget"
                :disabled="cloudDownloads.busy.value"
                @settings="close()"
              />
              <ShareTransferDirectory
                v-if="hasVisible115"
                :transfer="transfers"
                :inert="writing"
                @settings="close()"
              />
            </div>
          </div>

          <p v-if="error" role="alert" class="jy-notice jy-error">
            {{ error }}
            <RouterLink
              v-if="errorCode === 'NOT_CONFIGURED' || errorCode === 'UNAUTHORIZED' || errorCode === 'KEY_DISABLED'"
              to="/jying"
              class="jy-inline-link"
              @click="close()"
            >
              前往聚影配置
            </RouterLink>
          </p>

          <p v-if="result?.hasMore" role="status" class="jy-notice jy-info">
            当前展示前 {{ allResources.length }} 条有效资源，更多资源可前往聚影站内查看。
          </p>

          <div v-if="phase === 'search' && !result" aria-hidden="true" class="jy-skeleton">
            <div v-for="index in 3" :key="index"><span /><span /><span /></div>
          </div>

          <div v-else-if="result && !allResources.length && phase !== 'search'" role="status" class="jy-empty">
            <IconFolder :size="32" stroke="1.5" aria-hidden="true" />
            <p>{{ result.movie ? '聚影该条目暂无可用网盘或磁力资源' : '聚影暂未收录该影视' }}</p>
            <span>已优先按 TMDB 编号匹配，可以稍后刷新搜索</span>
          </div>

          <div v-else-if="allResources.length && !filteredResources.length" role="status" class="jy-empty">
            <IconSearch :size="32" stroke="1.5" aria-hidden="true" />
            <p>没有符合当前筛选条件的资源</p>
            <button type="button" class="jy-text-button" @click="resetLocalFilters">清除筛选</button>
          </div>

          <ul v-if="filteredResources.length" aria-label="聚影资源列表" class="jy-resource-list">
            <li v-for="item in filteredResources" :key="item.id" class="jy-resource">
              <div class="jy-resource-main">
                <div class="jy-resource-info">
                  <div class="jy-version-heading">
                    <span class="jy-badge jy-type-badge" :class="`jy-type-${item.type}`">
                      {{ item.typeLabel }}
                    </span>
                    <h3>{{ jyingResourceTitle(item) }}</h3>
                    <span v-if="!item.linkExposed" class="jy-badge jy-warning">
                      <IconLock :size="13" stroke="1.9" aria-hidden="true" />
                      链接受限
                    </span>
                  </div>

                  <dl v-if="jyingResourceMetrics(item).length" class="jy-metrics">
                    <div v-for="metric in jyingResourceMetrics(item)" :key="metric.label">
                      <dt>{{ metric.label }}</dt>
                      <dd :class="{ 'tabular-nums': metric.tabular }">{{ metric.value }}</dd>
                    </div>
                  </dl>

                  <div v-if="(!jyingResourceMetrics(item).length && item.specBadges?.length) || (item.linkExposed && item.password) || (!item.linkExposed && item.linkHiddenReason)" class="jy-meta-row">
                    <template v-if="!jyingResourceMetrics(item).length">
                      <span v-for="badge in (item.specBadges || []).slice(0, 6)" :key="badge" class="jy-mini-tag">
                        {{ badge }}
                      </span>
                    </template>
                    <span v-if="item.linkExposed && item.password" class="jy-password-pill">
                      提取码 {{ item.password }}
                    </span>
                    <span v-if="!item.linkExposed && item.linkHiddenReason" class="jy-hidden-reason">
                      {{ item.linkHiddenReason }}
                    </span>
                  </div>
                </div>

                <div
                  class="jy-actions"
                  :class="{
                    'jy-actions-115': canJyingShare115(item),
                    'jy-actions-cloud': !canJyingShare115(item) && canJyingCloudDownload(item),
                    'jy-actions-pan': item.linkExposed && !canJyingShare115(item) && !canJyingCloudDownload(item),
                  }"
                >
                  <template v-if="!item.linkExposed">
                    <a
                      v-if="result?.movie?.webUrl"
                      :href="result.movie.webUrl"
                      target="_blank"
                      rel="noopener noreferrer"
                      class="resource-action-button resource-secondary-button"
                    >
                      <IconExternalLink :size="16" stroke="1.8" aria-hidden="true" />
                      前往聚影查看
                    </a>
                  </template>

                  <template v-else-if="canJyingShare115(item)">
                    <button
                      type="button"
                      class="resource-action-button resource-secondary-button jy-icon-action"
                      :aria-label="copiedKey === `link:${item.id}` ? '已复制链接' : '复制 115 链接'"
                      :title="copiedKey === `link:${item.id}` ? '已复制' : '复制 115 链接'"
                      @click="copyResource(item, 'link')"
                    >
                      <IconCheck v-if="copiedKey === `link:${item.id}`" :size="16" stroke="2" aria-hidden="true" />
                      <IconCopy v-else :size="16" stroke="1.8" aria-hidden="true" />
                    </button>
                    <ShareTransferButton
                      :transfer="transfers"
                      :resource="{ load: async () => [{ url: item.url, password: item.password }] }"
                      :disabled="phase === 'search'"
                    />
                    <button
                      type="button"
                      class="resource-action-button"
                      :class="shareRuns.statuses.value[shareResourceID(item)]?.success ? 'is-complete' : 'resource-primary-button'"
                      :disabled="phase === 'search' || shareRuns.pending.value[shareResourceID(item)] || shareRuns.statuses.value[shareResourceID(item)]?.success"
                      :title="shareRuns.statuses.value[shareResourceID(item)]?.message"
                      @click="triggerShareSTRM(item)"
                    >
                      <IconLoader2 v-if="shareRuns.pending.value[shareResourceID(item)]" :size="16" stroke="1.9" aria-hidden="true" class="jy-spinning" />
                      <IconCheck v-else-if="shareRuns.statuses.value[shareResourceID(item)]?.success" :size="16" stroke="2" aria-hidden="true" />
                      <IconPlayerPlay v-else :size="16" stroke="1.8" aria-hidden="true" />
                      {{ shareRuns.pending.value[shareResourceID(item)] ? '生成中…' : shareRuns.statuses.value[shareResourceID(item)]?.success ? '已生成 STRM' : '生成 STRM' }}
                    </button>
                  </template>

                  <template v-else-if="canJyingCloudDownload(item)">
                    <button
                      type="button"
                      class="resource-action-button resource-secondary-button jy-icon-action"
                      :aria-label="copiedKey === `link:${item.id}` ? '已复制链接' : '复制下载链接'"
                      :title="copiedKey === `link:${item.id}` ? '已复制' : '复制链接'"
                      @click="copyResource(item, 'link')"
                    >
                      <IconCheck v-if="copiedKey === `link:${item.id}`" :size="16" stroke="2" aria-hidden="true" />
                      <IconCopy v-else :size="16" stroke="1.8" aria-hidden="true" />
                    </button>
                    <RouterLink
                      v-if="cloudStatuses[cloudResourceID(item)]?.success"
                      to="/115/cloud-download"
                      class="resource-action-button is-complete"
                      @click="close()"
                    >
                      <IconCheck :size="16" stroke="2" aria-hidden="true" />
                      已提交云下载
                    </RouterLink>
                    <button
                      v-else
                      type="button"
                      class="resource-action-button resource-primary-button"
                      :disabled="phase === 'search' || !cloudTarget.canSubmit.value || !!cloudDownloads.pending.value[cloudResourceID(item)] || !!cloudStatuses[cloudResourceID(item)]?.uncertain"
                      @click="triggerCloudDownload(item)"
                    >
                      <IconLoader2 v-if="cloudDownloads.pending.value[cloudResourceID(item)]" :size="16" stroke="1.9" aria-hidden="true" class="jy-spinning" />
                      <IconDownload v-else :size="16" stroke="1.8" aria-hidden="true" />
                      {{ cloudDownloads.pending.value[cloudResourceID(item)] ? '提交中…' : cloudStatuses[cloudResourceID(item)]?.uncertain ? '待核对' : '115 云下载' }}
                    </button>
                  </template>

                  <template v-else>
                    <button
                      type="button"
                      class="resource-action-button resource-secondary-button"
                      @click="copyResource(item, 'link')"
                    >
                      <IconCheck v-if="copiedKey === `link:${item.id}`" :size="16" stroke="2" aria-hidden="true" />
                      <IconCopy v-else :size="16" stroke="1.8" aria-hidden="true" />
                      {{ copiedKey === `link:${item.id}` ? '已复制' : '复制链接' }}
                    </button>
                    <button
                      v-if="item.password"
                      type="button"
                      class="resource-action-button resource-secondary-button"
                      @click="copyResource(item, 'password')"
                    >
                      <IconCheck v-if="copiedKey === `password:${item.id}`" :size="16" stroke="2" aria-hidden="true" />
                      <IconKey v-else :size="16" stroke="1.8" aria-hidden="true" />
                      {{ copiedKey === `password:${item.id}` ? '已复制' : '提取码' }}
                    </button>
                    <a
                      :href="item.url"
                      target="_blank"
                      rel="noopener noreferrer"
                      class="resource-action-button resource-primary-button"
                    >
                      <IconExternalLink :size="16" stroke="1.8" aria-hidden="true" />
                      打开
                    </a>
                  </template>
                </div>
              </div>

              <p
                v-if="cloudStatuses[cloudResourceID(item)]?.message && !cloudStatuses[cloudResourceID(item)]?.success"
                role="status"
                class="jy-notice"
                :class="cloudStatuses[cloudResourceID(item)]?.uncertain ? 'jy-warning' : 'jy-error'"
              >
                {{ cloudStatuses[cloudResourceID(item)]?.message }}
              </p>

              <p
                v-if="shareRuns.statuses.value[shareResourceID(item)]?.message && !shareRuns.statuses.value[shareResourceID(item)]?.success"
                role="status"
                class="jy-notice jy-info"
              >
                {{ shareRuns.statuses.value[shareResourceID(item)]?.message }}
              </p>

              <div v-if="copyFallback?.id === item.id" role="alert" class="jy-notice jy-warning">
                <p>浏览器未允许自动复制，请手动复制：</p>
                <code class="jy-copy-code">{{ copyFallback.text }}</code>
              </div>
            </li>
          </ul>

          <div class="jy-list-footer">
            <template v-if="!writing">
              <a
                v-if="result?.movie?.webUrl"
                :href="result.movie.webUrl"
                target="_blank"
                rel="noopener noreferrer"
              >
                聚影详情页
              </a>
              <RouterLink to="/jying" @click="close()">聚影配置</RouterLink>
              <RouterLink :to="{ path: '/logs', query: { module: '搜索', level: 'ALL' } }" @click="close()">查看日志</RouterLink>
            </template>
            <span v-else>正在提交任务，请等待结果。</span>
          </div>
        </div>
      </div>
    </BottomSheetDialog>
  </Teleport>
</template>

<style scoped>
.jy-dialog {
  --jy-max-height: 90dvh;
  --jy-surface: var(--search-dialog-surface);
  --jy-card: var(--search-dialog-card);
  --jy-text: var(--search-dialog-text);
  --jy-muted: var(--search-dialog-muted);
  --jy-outline: var(--search-dialog-outline);
  --jy-primary: var(--search-dialog-primary);
  --jy-link: var(--search-dialog-link);
  --jy-tonal: var(--search-dialog-tonal);
  --jy-on-tonal: var(--search-dialog-on-tonal);
  --jy-success: var(--search-badge-ok-fg);
  --jy-success-bg: var(--search-badge-ok-bg);
  --jy-warning: var(--search-badge-warn-fg);
  --jy-warning-bg: var(--search-badge-warn-bg);
  --jy-error: var(--search-badge-err-fg);
  --jy-error-bg: var(--search-badge-err-bg);
  margin: auto;
  padding: 0;
  width: min(960px, calc(100% - 48px));
  max-width: none;
  max-height: var(--jy-max-height);
  border-radius: 28px;
  color: var(--jy-text);
  color-scheme: light;
  overflow: hidden;
}
.dark .jy-dialog { color-scheme: dark; }
.jy-layout { display: flex; flex-direction: column; width: 100%; min-width: 0; height: 100%; max-height: var(--jy-max-height); }
@media (min-width: 640px) {
  .jy-dialog { height: min(820px, var(--jy-max-height)); }
  .jy-body { flex: 1; }
}
.jy-header { display: flex; flex-shrink: 0; align-items: center; gap: 10px; min-width: 0; padding: 14px 24px 10px; }
.jy-brand { display: grid; place-items: center; flex-shrink: 0; width: 38px; height: 38px; border-radius: 12px; background: var(--jy-tonal); box-shadow: var(--search-dialog-card-shadow); }
.jy-brand img { border-radius: 9px; }
.jy-heading { flex: 1; min-width: 0; }
.jy-heading h2 { margin: 0; font-size: 17px; line-height: 22px; font-weight: 650; }
.jy-heading p { margin: 2px 0 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--jy-muted); font-size: 12px; line-height: 17px; }
.jy-refresh-button { display: inline-flex; align-items: center; justify-content: center; flex-shrink: 0; gap: 6px; min-height: 36px; padding: 0 13px; border: 0; border-radius: 999px; background: var(--search-dialog-secondary-background); color: var(--jy-text); font-size: 12px; font-weight: 550; white-space: nowrap; transition: background-color .15s ease; }
.jy-icon-button { display: grid; place-items: center; flex-shrink: 0; width: 36px; height: 36px; border: 0; border-radius: 50%; background: var(--search-dialog-secondary-background); color: var(--jy-muted); transition: background-color .15s ease, color .15s ease; }
.jy-body { width: 100%; min-width: 0; min-height: 0; padding: 0 24px 18px; overflow-x: hidden; overflow-y: auto; overscroll-behavior: contain; scrollbar-gutter: stable; }
.jy-candidates { display: flex; align-items: center; gap: 10px; min-width: 0; max-width: 100%; padding-bottom: 10px; }
.jy-candidates > :deep(.segmented-control) { flex: 1; min-width: 0; max-width: 100%; }
.jy-candidates-label { flex-shrink: 0; color: var(--jy-muted); font-size: 12px; font-weight: 500; }
.jy-controls { display: grid; grid-template-columns: minmax(0, 1fr); gap: 10px; width: 100%; min-width: 0; padding: 0 0 12px; }
.jy-tabs { display: flex; align-items: center; width: 100%; min-width: 0; min-height: 38px; overflow: hidden; border-bottom: 1px solid var(--search-dialog-card-border); }
.jy-tabs > :deep(.segmented-control) { margin-bottom: -1px; min-width: 0; max-width: 100%; }
.jy-sub-filter { width: 100%; min-width: 0; overflow: hidden; }
.jy-sub-filter > :deep(.segmented-control) { min-width: 0; max-width: 100%; }
.jy-spec-strip { display: flex; flex-wrap: nowrap; align-items: center; gap: 6px; width: 100%; min-width: 0; padding: 1px 0; overflow-x: auto; overscroll-behavior-x: contain; -webkit-overflow-scrolling: touch; scrollbar-width: none; }
.jy-spec-strip::-webkit-scrollbar { display: none; }
.jy-spec-chip { display: inline-flex; flex-shrink: 0; align-items: center; gap: 5px; min-height: 30px; padding: 0 11px; border: 1px solid var(--search-dialog-card-border); border-radius: 999px; background: var(--jy-card); color: var(--jy-muted); font-size: 12px; font-weight: 550; white-space: nowrap; transition: background-color .15s ease, border-color .15s ease, color .15s ease; }
.jy-spec-chip[aria-pressed="true"] { border-color: color-mix(in srgb, var(--jy-primary) 45%, transparent); background: var(--jy-tonal); color: var(--jy-on-tonal); }
.jy-spec-count { opacity: .72; font-size: 11px; }
.jy-search-field { display: flex; align-items: center; width: 100%; min-width: 0; gap: 8px; min-height: 40px; padding: 0 13px; border: 0; border-radius: 13px; background: var(--search-dialog-input, var(--jy-card)); box-shadow: inset 0 0 0 1px var(--search-dialog-input-border, transparent); color: var(--jy-muted); transition: box-shadow .15s ease, background-color .15s ease; }
.jy-search-field:focus-within { background: var(--search-dialog-input-focus, var(--jy-card)); box-shadow: inset 0 0 0 1.5px var(--jy-primary), 0 0 0 3px color-mix(in srgb, var(--jy-primary) 14%, transparent); }
.jy-search-field svg { flex-shrink: 0; }
.jy-search-field input { width: 100%; min-width: 0; height: 38px; border: 0; padding: 0; outline: none; background: transparent; color: var(--jy-text); font-size: 13px; }
.jy-search-field input::placeholder { color: var(--jy-muted); opacity: .82; }
.jy-results-heading { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 8px 12px; min-width: 0; min-height: 32px; margin: 0 0 10px; }
.jy-results-summary { display: flex; flex-wrap: wrap; align-items: baseline; gap: 6px 10px; min-width: 0; }
.jy-results-summary h3 { margin: 0; font-size: 13px; line-height: 20px; font-weight: 600; }
.jy-results-summary span { color: var(--jy-muted); font-size: 12px; }
.jy-directories { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 14px; margin-left: auto; min-width: 0; }
.jy-resource-list { display: grid; grid-template-columns: minmax(0, 1fr); gap: 12px; width: 100%; min-width: 0; margin: 0; padding: 0; list-style: none; }
.jy-resource { min-width: 0; padding: 18px 20px; border: 1px solid var(--search-dialog-card-border); border-radius: 20px; background: var(--jy-card); box-shadow: var(--search-dialog-card-shadow); transition: box-shadow .16s ease, border-color .16s ease; }
.jy-resource-main { display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: center; gap: 14px 20px; }
.jy-resource-info { min-width: 0; }
.jy-version-heading { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.jy-version-heading h3 { margin: 0; font-size: 14.5px; line-height: 22px; font-weight: 650; overflow-wrap: anywhere; }
.jy-badge { display: inline-flex; flex-shrink: 0; align-items: center; gap: 4px; padding: 2px 9px; border-radius: 8px; font-size: 11px; line-height: 18px; font-weight: 600; }
.jy-type-badge { background: var(--jy-tonal); color: var(--jy-on-tonal); }
.jy-type-115 { background: color-mix(in srgb, var(--jy-primary) 16%, transparent); color: var(--jy-primary); }
.jy-metrics { display: flex; flex-wrap: wrap; gap: 10px 22px; margin: 12px 0 0; }
.jy-metrics div { min-width: 0; }
.jy-metrics dt { color: var(--jy-muted); font-size: 11px; line-height: 16px; }
.jy-metrics dd { margin: 2px 0 0; font-size: 12.5px; line-height: 19px; font-weight: 600; overflow-wrap: anywhere; }
.jy-meta-row { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; margin-top: 10px; }
.jy-mini-tag { display: inline-flex; align-items: center; padding: 2px 8px; border-radius: 6px; background: var(--search-dialog-secondary-background); color: var(--jy-muted); font-size: 11px; line-height: 16px; font-weight: 500; }
.jy-password-pill { display: inline-flex; align-items: center; padding: 2px 8px; border-radius: 6px; background: var(--jy-tonal); color: var(--jy-on-tonal); font-size: 11px; line-height: 16px; font-weight: 600; }
.jy-hidden-reason { color: var(--jy-warning); font-size: 12px; line-height: 18px; }
.jy-actions { display: flex; align-items: center; flex-wrap: wrap; justify-content: flex-end; gap: 8px; }
.jy-icon-action { width: 40px; padding-inline: 0; }
.jy-info { color: var(--jy-text); background: var(--jy-card); box-shadow: var(--search-dialog-card-shadow); }
.jy-warning { color: var(--jy-warning); background: var(--jy-warning-bg); }
.jy-error { color: var(--jy-error); background: var(--jy-error-bg); }
.jy-notice { margin: 10px 0 0; padding: 11px 14px; border-radius: 14px; font-size: 12px; line-height: 20px; overflow-wrap: anywhere; }
.jy-notice p { margin: 0 0 6px; }
.jy-inline-link { margin-left: 10px; color: inherit; font-weight: 600; text-decoration: underline; }
.jy-copy-code { display: block; padding: 8px 10px; border-radius: 8px; background: color-mix(in srgb, var(--jy-card) 85%, transparent); font-size: 12px; word-break: break-all; user-select: all; }
.jy-empty { display: flex; flex-direction: column; align-items: center; gap: 8px; padding: 48px 16px; color: var(--jy-muted); text-align: center; }
.jy-empty p { margin: 0; font-size: 14px; color: var(--jy-text); }
.jy-empty span { font-size: 12px; }
.jy-text-button { min-height: 40px; padding: 8px 16px; border: 0; border-radius: 999px; background: transparent; color: var(--jy-link); font-size: 12.5px; font-weight: 600; }
.jy-skeleton { display: grid; gap: 12px; }
.jy-skeleton div { display: grid; gap: 12px; padding: 20px; border-radius: 20px; background: var(--jy-card); box-shadow: var(--search-dialog-card-shadow); }
.jy-skeleton span { height: 12px; width: 62%; border-radius: 6px; background: color-mix(in srgb, var(--jy-outline) 35%, transparent); }
.jy-skeleton span:first-child { height: 18px; width: 38%; }
.jy-skeleton span:last-child { width: 46%; }
.jy-list-footer { display: flex; align-items: center; justify-content: center; gap: 20px; padding: 14px 4px 4px; color: var(--jy-muted); font-size: 11.5px; line-height: 18px; }
.jy-list-footer a { display: inline-flex; align-items: center; min-height: 32px; color: var(--jy-muted); text-decoration: none; transition: color .15s ease; }
.jy-list-footer a:hover { color: var(--jy-link); text-decoration: underline; }
.jy-dialog button { cursor: pointer; }
.jy-dialog button:disabled { cursor: default; opacity: .45; }
.jy-dialog button:focus-visible, .jy-dialog a:focus-visible { outline: 2px solid var(--jy-primary); outline-offset: 2px; }
.jy-spinning { animation: jy-spin 1s linear infinite; }
@keyframes jy-spin { to { transform: rotate(360deg); } }
@media (hover: hover) {
  .jy-resource:hover { box-shadow: var(--search-dialog-card-shadow-hover); }
  .jy-refresh-button:hover:not(:disabled), .jy-icon-button:hover:not(:disabled) { background: var(--search-dialog-secondary-hover); color: var(--jy-text); }
  .jy-spec-chip:hover:not(:disabled) { border-color: color-mix(in srgb, var(--jy-primary) 35%, transparent); color: var(--jy-text); }
}
@media (max-width: 799px) {
  .jy-resource-main { grid-template-columns: minmax(0, 1fr); gap: 14px; }
  .jy-actions { justify-content: flex-start; }
}
@media (max-width: 639px) {
  .jy-layout { flex: 1; min-height: 0; max-height: none; }
  .jy-header { gap: 8px; padding: 10px var(--sheet-content-inset) 8px; }
  .jy-brand { width: 32px; height: 32px; border-radius: 10px; }
  .jy-brand img { width: 24px; height: 24px; border-radius: 7px; }
  .jy-heading h2 { font-size: 15px; line-height: 20px; }
  .jy-heading p { font-size: 11.5px; line-height: 16px; }
  .jy-refresh-button, .jy-icon-button { width: 36px; height: 36px; min-height: 36px; padding: 0; border-radius: 50%; background: var(--search-dialog-secondary-background); color: var(--jy-muted); }
  .jy-refresh-label { display: none; }
  .jy-body { padding: 0 var(--sheet-content-inset) var(--sheet-content-inset); font-size: var(--sheet-font-body); line-height: var(--sheet-line-body); scrollbar-gutter: auto; }
  .jy-controls { gap: 8px; padding: 0 0 10px; }
  .jy-search-field { min-height: 40px; padding-inline: 12px; border-radius: 12px; }
  .jy-search-field input { height: 38px; font-size: var(--sheet-font-input); }
  .jy-results-heading { margin-bottom: 8px; }
  .jy-directories { margin-left: 0; }
  .jy-resource { padding: 16px var(--sheet-content-inset); border-radius: 16px; }
  .jy-resource-main { gap: 12px; }
  .jy-actions { display: grid; width: 100%; gap: 8px; }
  .jy-actions-115 { grid-template-columns: 44px minmax(0, 1fr) minmax(0, 1fr); }
  .jy-actions-cloud { grid-template-columns: 44px minmax(0, 1fr); }
  .jy-actions-pan { grid-template-columns: repeat(auto-fit, minmax(92px, 1fr)); }
  .jy-actions :deep(.transfer-action) { max-width: none; width: 100%; }
  .jy-actions :deep(.resource-action-button) { width: 100%; padding-inline: 10px; font-size: 13px; white-space: nowrap; }
  .jy-icon-action { width: 44px; padding-inline: 0; }
}
@media (max-width: 359px) {
  .jy-actions-115, .jy-actions-cloud, .jy-actions-pan { grid-template-columns: minmax(0, 1fr); }
  .jy-icon-action { width: 100%; }
}
@media (prefers-reduced-motion: reduce) {
  .jy-spinning { animation: none; }
}
</style>
