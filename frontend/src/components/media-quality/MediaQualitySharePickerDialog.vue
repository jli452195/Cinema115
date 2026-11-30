<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import {
  IconAlertTriangle,
  IconCheck,
  IconChevronLeft,
  IconChevronRight,
  IconFile,
  IconFolder,
  IconInfoCircle,
  IconMovie,
  IconPlus,
  IconRefresh,
  IconSearch,
} from '@tabler/icons-vue'
import P115ActionDialog from '../P115ActionDialog.vue'
import { listP115ShareFiles } from '../../lib/media-quality-api'
import {
  MEDIA_QUALITY_MAX_CANDIDATES,
  buildShare115CandidateDraft,
  formatDecimalBytes,
  getShare115NextOffset,
  isVideoFileName,
} from '../../utils/mediaQuality'
import type { MediaQualityShareCandidateDraft, Share115FileItem } from '../../types/mediaQuality'

interface BreadcrumbNode {
  cid: string
  label: string
}

interface CommittedShareView {
  url: string
  password: string
  breadcrumbs: BreadcrumbNode[]
  files: Share115FileItem[]
  count: number
  offset: number
  prevOffsets: number[]
}

interface PendingShareRequest {
  url: string
  password: string
  breadcrumbs: BreadcrumbNode[]
  offset: number
  prevOffsets: number[]
  clearBeforeLoad: boolean
}

const props = defineProps<{
  token: string
  addedKeys: ReadonlySet<string>
  totalCandidates: number
}>()

const emit = defineEmits<{
  close: []
  add: [candidate: MediaQualityShareCandidateDraft]
}>()

// 分享链接与提取码仅停留在当前只读选文件弹窗内存态，不写入评分请求或持久配置。
const shareUrl = ref('')
const sharePassword = ref('')

// 仅在请求成功后原子更新，保证面包屑、分页与文件列表始终同属一次有效响应。
const committedView = ref<CommittedShareView>()
const lastFailedRequest = ref<PendingShareRequest>()
const loading = ref(false)
const error = ref('')

let controller = new AbortController()
let sequence = 0

const remainingSlots = computed(() => Math.max(0, MEDIA_QUALITY_MAX_CANDIDATES - props.totalCandidates))
const currentCid = computed(() => {
  const crumbs = committedView.value?.breadcrumbs
  return crumbs?.length ? crumbs[crumbs.length - 1].cid : ''
})
const nextOffset = computed(() => {
  const view = committedView.value
  return view ? getShare115NextOffset(view.offset, view.files.length, view.count) : undefined
})
const hasPrevPage = computed(() => Boolean(committedView.value?.prevOffsets.length))
const hasNextPage = computed(() => nextOffset.value !== undefined)
const pageRangeText = computed(() => {
  const view = committedView.value
  if (!view || !view.count || !view.files.length) return `共 ${view?.count ?? 0} 项`
  const start = view.offset + 1
  const end = view.offset + view.files.length
  return `第 ${start}–${end} 项 / 共 ${view.count} 项`
})

async function executeRequest(request: PendingShareRequest) {
  const url = request.url.trim()
  if (!url) {
    error.value = '请输入 115 分享链接'
    return
  }

  const requestId = ++sequence
  controller.abort()
  const requestController = new AbortController()
  controller = requestController
  const timeoutSignal = AbortSignal.timeout(20000)
  const signal = AbortSignal.any([requestController.signal, timeoutSignal])

  // 切换新分享链接时先清空旧分享视图，防止请求失败后仍展示或误选旧分享条目。
  if (request.clearBeforeLoad) {
    committedView.value = undefined
  }
  loading.value = true
  error.value = ''
  lastFailedRequest.value = undefined

  try {
    const targetCid = request.breadcrumbs[request.breadcrumbs.length - 1]?.cid ?? ''
    const body: { url: string; password?: string; cid?: string; offset?: number } = {
      url,
      offset: request.offset,
    }
    const pwd = request.password.trim()
    if (pwd) body.password = pwd
    if (targetCid) body.cid = targetCid

    const response = await listP115ShareFiles(props.token, body, signal)
    if (requestId !== sequence || requestController.signal.aborted) return

    const nextFiles = Array.isArray(response.files) ? response.files : []
    const resolvedOffset = typeof response.offset === 'number' && response.offset >= 0 ? response.offset : request.offset
    const resolvedCount = typeof response.count === 'number' && response.count >= 0 ? response.count : nextFiles.length

    committedView.value = {
      url,
      password: pwd,
      breadcrumbs: request.breadcrumbs.map(node => ({ ...node })),
      files: nextFiles,
      count: resolvedCount,
      offset: resolvedOffset,
      prevOffsets: [...request.prevOffsets],
    }
  } catch (reason) {
    if (requestId !== sequence || requestController.signal.aborted) return
    const timedOut = timeoutSignal.aborted || (reason instanceof Error && reason.name === 'TimeoutError')
    error.value = timedOut
      ? '读取分享目录超时，请重试'
      : (reason instanceof Error && reason.message ? reason.message : '读取 115 分享目录失败，请重试')
    lastFailedRequest.value = request
  } finally {
    if (requestId === sequence) loading.value = false
  }
}

function submitShareLookup() {
  const trimmedUrl = shareUrl.value.trim()
  if (!trimmedUrl) {
    error.value = '请输入 115 分享链接'
    return
  }
  const trimmedPwd = sharePassword.value.trim()
  const isSameShare = Boolean(
    committedView.value
    && committedView.value.url === trimmedUrl
    && committedView.value.password === trimmedPwd,
  )
  void executeRequest({
    url: trimmedUrl,
    password: trimmedPwd,
    breadcrumbs: [{ cid: '', label: '根目录' }],
    offset: 0,
    prevOffsets: [],
    clearBeforeLoad: !isSameShare,
  })
}

function openFolder(item: Share115FileItem) {
  const view = committedView.value
  if (!view || !item.directory || loading.value) return
  void executeRequest({
    url: view.url,
    password: view.password,
    breadcrumbs: [...view.breadcrumbs, { cid: item.id, label: item.name }],
    offset: 0,
    prevOffsets: [],
    clearBeforeLoad: false,
  })
}

function navigateBreadcrumb(index: number) {
  const view = committedView.value
  if (!view || loading.value || index === view.breadcrumbs.length - 1) return
  void executeRequest({
    url: view.url,
    password: view.password,
    breadcrumbs: view.breadcrumbs.slice(0, index + 1),
    offset: 0,
    prevOffsets: [],
    clearBeforeLoad: false,
  })
}

function goPrevPage() {
  const view = committedView.value
  if (!view || loading.value || !view.prevOffsets.length) return
  const targetOffset = view.prevOffsets[view.prevOffsets.length - 1]
  void executeRequest({
    url: view.url,
    password: view.password,
    breadcrumbs: view.breadcrumbs,
    offset: targetOffset,
    prevOffsets: view.prevOffsets.slice(0, -1),
    clearBeforeLoad: false,
  })
}

function goNextPage() {
  const view = committedView.value
  const targetOffset = nextOffset.value
  if (!view || loading.value || targetOffset === undefined) return
  void executeRequest({
    url: view.url,
    password: view.password,
    breadcrumbs: view.breadcrumbs,
    offset: targetOffset,
    prevOffsets: [...view.prevOffsets, view.offset],
    clearBeforeLoad: false,
  })
}

function retryLastFailed() {
  if (loading.value || !lastFailedRequest.value) return
  void executeRequest(lastFailedRequest.value)
}

function candidateDraftFor(item: Share115FileItem): MediaQualityShareCandidateDraft | undefined {
  return buildShare115CandidateDraft(item)
}

function isAdded(item: Share115FileItem): boolean {
  const draft = candidateDraftFor(item)
  return Boolean(draft && props.addedKeys.has(draft.key))
}

function formatFileSizeLabel(item: Share115FileItem): string {
  if (item.directory) return '文件夹'
  if (typeof item.size === 'number' && Number.isSafeInteger(item.size) && item.size > 0) {
    return formatDecimalBytes(String(item.size))
  }
  return '大小未知'
}

function addSingleFile(item: Share115FileItem) {
  if (loading.value || !committedView.value) return
  const draft = candidateDraftFor(item)
  if (!draft || remainingSlots.value <= 0 || props.addedKeys.has(draft.key)) return
  emit('add', draft)
}

function handleClose() {
  sequence++
  controller.abort()
  committedView.value = undefined
  lastFailedRequest.value = undefined
  emit('close')
}

onBeforeUnmount(() => {
  sequence++
  controller.abort()
})
</script>

<template>
  <P115ActionDialog title="从 115 分享选择单个视频" @close="handleClose">
    <div class="mq-share-picker">
      <p class="mq-share-notice">
        <IconInfoCircle :size="15" aria-hidden="true" />
        <span>仅只读浏览目录与单文件大小，不转存、不下载、不写入 STRM；分享链接与提取码不会随评分请求提交。</span>
      </p>

      <form class="mq-share-form" @submit.prevent="submitShareLookup">
        <div class="mq-share-inputs">
          <div class="mq-share-field mq-share-url-field">
            <label for="mq-share-url">115 分享链接</label>
            <input
              id="mq-share-url"
              v-model="shareUrl"
              type="text"
              autocomplete="off"
              spellcheck="false"
              placeholder="粘贴 115 分享链接"
              :disabled="loading"
            />
          </div>
          <div class="mq-share-field mq-share-pwd-field">
            <label for="mq-share-pwd">提取码（可选）</label>
            <input
              id="mq-share-pwd"
              v-model="sharePassword"
              type="text"
              autocomplete="off"
              spellcheck="false"
              placeholder="如 abcd"
              :disabled="loading"
            />
          </div>
        </div>
        <div class="mq-share-form-bar">
          <span class="mq-share-quota">
            当前候选 {{ totalCandidates }} / {{ MEDIA_QUALITY_MAX_CANDIDATES }}（还可添加 {{ remainingSlots }} 项）
          </span>
          <button type="submit" class="mq-share-btn mq-share-btn-primary" :disabled="loading || !shareUrl.trim()">
            <IconSearch :size="14" aria-hidden="true" />
            {{ loading ? '读取中…' : '读取目录' }}
          </button>
        </div>
      </form>

      <div v-if="error" class="mq-share-error" role="alert">
        <IconAlertTriangle :size="15" aria-hidden="true" />
        <div class="mq-share-error-body">
          <span>{{ error }}</span>
          <span v-if="committedView" class="mq-share-error-hint">下方仍显示上一次已确认的目录内容。</span>
        </div>
        <button v-if="lastFailedRequest" type="button" class="mq-share-btn" :disabled="loading" @click="retryLastFailed">
          <IconRefresh :size="13" aria-hidden="true" />
          重试
        </button>
      </div>

      <p v-if="loading && !committedView" class="mq-share-status" role="status">正在读取目录内容…</p>

      <template v-if="committedView">
        <nav class="mq-share-crumbs" aria-label="分享目录路径">
          <template v-for="(node, index) in committedView.breadcrumbs" :key="`${node.cid}-${index}`">
            <IconChevronRight v-if="index > 0" :size="13" class="mq-crumb-sep" aria-hidden="true" />
            <button
              type="button"
              class="mq-crumb-btn"
              :class="{ 'is-current': index === committedView.breadcrumbs.length - 1 }"
              :disabled="loading || index === committedView.breadcrumbs.length - 1"
              @click="navigateBreadcrumb(index)"
            >
              {{ node.label }}
            </button>
          </template>
        </nav>

        <div class="mq-share-list-wrap" :aria-busy="loading">
          <p v-if="loading" class="mq-share-status" role="status">正在读取目录内容…</p>
          <p v-else-if="!committedView.files.length" class="mq-share-status">当前目录下没有文件。</p>
          <ul v-else class="mq-share-list" aria-label="115 分享目录文件列表">
            <li v-for="item in committedView.files" :key="`${currentCid}:${item.id || item.name}`" class="mq-share-row" :class="{ 'is-non-video': !item.directory && !isVideoFileName(item.name) }">
              <div class="mq-share-row-main">
                <IconFolder v-if="item.directory" :size="16" class="mq-share-icon mq-icon-folder" aria-hidden="true" />
                <IconMovie v-else-if="isVideoFileName(item.name)" :size="16" class="mq-share-icon mq-icon-video" aria-hidden="true" />
                <IconFile v-else :size="16" class="mq-share-icon mq-icon-file" aria-hidden="true" />
                <div class="mq-share-row-text">
                  <span class="mq-share-name">{{ item.name }}</span>
                  <span class="mq-share-meta">
                    {{ formatFileSizeLabel(item) }}
                    <template v-if="!item.directory && !isVideoFileName(item.name)"> · 非视频文件</template>
                  </span>
                </div>
              </div>

              <button
                v-if="item.directory"
                type="button"
                class="mq-share-btn"
                :disabled="loading"
                @click="openFolder(item)"
              >
                进入
                <IconChevronRight :size="13" aria-hidden="true" />
              </button>
              <button
                v-else-if="isVideoFileName(item.name)"
                type="button"
                class="mq-share-btn"
                :class="{ 'mq-share-btn-added': isAdded(item) }"
                :disabled="loading || isAdded(item) || remainingSlots <= 0"
                @click="addSingleFile(item)"
              >
                <IconCheck v-if="isAdded(item)" :size="13" aria-hidden="true" />
                <IconPlus v-else :size="13" aria-hidden="true" />
                {{ isAdded(item) ? '已加入' : remainingSlots <= 0 ? '已达上限' : '加入对比' }}
              </button>
              <span v-else class="mq-share-skip">不可选</span>
            </li>
          </ul>
        </div>

        <div class="mq-share-pager">
          <span>{{ pageRangeText }}</span>
          <div class="mq-share-pager-actions">
            <button type="button" class="mq-share-btn" :disabled="loading || !hasPrevPage" @click="goPrevPage">
              <IconChevronLeft :size="14" aria-hidden="true" />
              上一页
            </button>
            <button type="button" class="mq-share-btn" :disabled="loading || !hasNextPage" @click="goNextPage">
              下一页
              <IconChevronRight :size="14" aria-hidden="true" />
            </button>
          </div>
        </div>
      </template>
    </div>

    <template #footer>
      <button type="button" class="mq-share-btn" @click="handleClose">完成</button>
    </template>
  </P115ActionDialog>
</template>

<style scoped>
.mq-share-picker { display: grid; gap: 12px; min-width: 0; }
.mq-share-notice {
  display: flex;
  align-items: flex-start;
  gap: 7px;
  padding: 9px 10px;
  border-radius: 8px;
  background: rgb(37 99 235 / .06);
  color: #1d4ed8;
  font-size: 11px;
  line-height: 1.6;
}
.mq-share-notice svg { flex-shrink: 0; margin-top: 2px; }

.mq-share-form { display: grid; gap: 9px; }
.mq-share-inputs { display: grid; grid-template-columns: minmax(0, 1fr) 118px; gap: 8px; }
.mq-share-field { display: grid; gap: 4px; min-width: 0; }
.mq-share-field label { font-size: 11px; color: rgb(var(--color-slate-500)); }
.mq-share-field input {
  width: 100%;
  min-height: 36px;
  padding: 6px 9px;
  border: 1px solid rgb(var(--color-slate-200));
  border-radius: 8px;
  background: rgb(var(--surface-card));
  color: rgb(var(--color-slate-800));
  font-size: 12px;
}
.mq-share-field input:focus { outline: 1px solid #2563eb; border-color: #2563eb; }
.mq-share-form-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
}
.mq-share-quota { font-size: 11px; color: rgb(var(--color-slate-500)); font-variant-numeric: tabular-nums; }

.mq-share-error {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 8px 10px;
  border: 1px solid rgb(220 38 38 / .2);
  border-radius: 8px;
  background: rgb(220 38 38 / .05);
  color: #b91c1c;
  font-size: 12px;
  line-height: 1.6;
  overflow-wrap: anywhere;
}
.mq-share-error svg { flex-shrink: 0; margin-top: 2px; }
.mq-share-error-body { display: grid; gap: 2px; flex: 1 1 auto; min-width: 0; }
.mq-share-error-hint { font-size: 11px; opacity: .85; }

.mq-share-crumbs {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px;
  font-size: 11px;
  color: rgb(var(--color-slate-500));
}
.mq-crumb-sep { flex-shrink: 0; opacity: .6; }
.mq-crumb-btn {
  padding: 2px 6px;
  border-radius: 5px;
  color: #2563eb;
  cursor: pointer;
}
.mq-crumb-btn.is-current { color: rgb(var(--color-slate-700)); font-weight: 600; cursor: default; }
.mq-crumb-btn:focus-visible, .mq-share-btn:focus-visible { outline: 2px solid rgb(var(--focus)); outline-offset: 2px; }

.mq-share-list-wrap {
  max-height: 290px;
  overflow: auto;
  border: 1px solid rgb(var(--color-slate-200) / .85);
  border-radius: 9px;
  background: rgb(var(--color-slate-50) / .4);
}
.mq-share-status { padding: 18px 12px; text-align: center; font-size: 12px; color: rgb(var(--color-slate-500)); }
.mq-share-list { display: grid; }
.mq-share-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 8px 10px;
  border-bottom: 1px solid rgb(var(--color-slate-200) / .65);
}
.mq-share-row:last-child { border-bottom: 0; }
.mq-share-row.is-non-video { opacity: .62; }
.mq-share-row-main { display: flex; align-items: flex-start; gap: 8px; min-width: 0; flex: 1 1 auto; }
.mq-share-icon { flex-shrink: 0; margin-top: 2px; }
.mq-icon-folder { color: #d97706; }
.mq-icon-video { color: #2563eb; }
.mq-icon-file { color: rgb(var(--color-slate-400)); }
.mq-share-row-text { display: grid; gap: 2px; min-width: 0; }
.mq-share-name {
  font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  font-size: 11px;
  line-height: 1.5;
  color: rgb(var(--color-slate-800));
  overflow-wrap: anywhere;
}
.mq-share-meta { font-size: 11px; color: rgb(var(--color-slate-500)); font-variant-numeric: tabular-nums; }
.mq-share-skip { font-size: 11px; color: rgb(var(--color-slate-400)); white-space: nowrap; }

.mq-share-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  min-height: 32px;
  padding: 5px 10px;
  border: 1px solid rgb(var(--color-slate-200));
  border-radius: 7px;
  background: rgb(var(--surface-card));
  color: rgb(var(--color-slate-700));
  font-size: 11px;
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
}
.mq-share-btn-primary { border-color: #2563eb; background: #2563eb; color: #fff; }
.mq-share-btn-added { border-color: rgb(16 185 129 / .35); background: rgb(16 185 129 / .1); color: #047857; }
.mq-share-btn:disabled { opacity: .5; cursor: default; }

.mq-share-pager {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  font-size: 11px;
  color: rgb(var(--color-slate-500));
  font-variant-numeric: tabular-nums;
}
.mq-share-pager-actions { display: flex; gap: 6px; }

.dark .mq-share-notice { background: rgb(37 99 235 / .14); color: #93c5fd; }
.dark .mq-share-field label, .dark .mq-share-quota, .dark .mq-share-crumbs, .dark .mq-share-meta, .dark .mq-share-status, .dark .mq-share-pager { color: rgb(var(--color-slate-400)); }
.dark .mq-share-field input { border-color: rgb(var(--color-slate-700)); background: rgb(var(--color-slate-950) / .45); color: rgb(var(--color-slate-100)); }
.dark .mq-share-error { border-color: rgb(220 38 38 / .3); background: rgb(220 38 38 / .12); color: #fca5a5; }
.dark .mq-crumb-btn { color: #93c5fd; }
.dark .mq-crumb-btn.is-current, .dark .mq-share-name { color: rgb(var(--color-slate-200)); }
.dark .mq-share-list-wrap { border-color: rgb(var(--color-slate-700)); background: rgb(var(--color-slate-950) / .3); }
.dark .mq-share-row { border-color: rgb(var(--color-slate-700) / .65); }
.dark .mq-icon-folder { color: #fbbf24; }
.dark .mq-icon-video { color: #93c5fd; }
.dark .mq-share-btn { border-color: rgb(var(--color-slate-700)); background: rgb(var(--color-slate-800) / .75); color: rgb(var(--color-slate-200)); }
.dark .mq-share-btn-primary { border-color: #2563eb; background: #2563eb; color: #fff; }
.dark .mq-share-btn-added { border-color: rgb(16 185 129 / .35); background: rgb(16 185 129 / .16); color: #6ee7b7; }

@media (max-width: 639px) {
  .mq-share-inputs { grid-template-columns: minmax(0, 1fr); }
  .mq-share-field input { font-size: 16px; min-height: 42px; }
  .mq-share-btn { min-height: 38px; padding-inline: 11px; }
}
</style>
