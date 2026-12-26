<script setup lang="ts">
import BottomSheetDialog from './BottomSheetDialog.vue'
import SelectMenu from './SelectMenu.vue'
import SegmentedControl from './SegmentedControl.vue'
import ShareTransferDirectory from './ShareTransferDirectory.vue'
import { IconCheck, IconCopy, IconDownload, IconFolder, IconLink, IconLoader2, IconLock, IconLockOpen, IconPlayerPlay, IconRefresh, IconSearch, IconX } from '@tabler/icons-vue'
import { useTgtoDriveResources, type DriveAction } from '../composables/useTgtoDriveResources'
import type { RE0Provider } from '../types/tgtoDrive'
import { useToast } from '../composables/useToast'
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { RouterLink } from 'vue-router'
import { nanShareRequest, type RE0Resource, type RE0SearchResult, type RE0ShareOptions, type RE0Submission, type RE0Transfer, type RE0TransferOptions } from '../types/nanshare'
import re0Logo from '../assets/re0/logo-re0-square.webp'

const props = defineProps<{ providers: RE0Provider[]; token: string; kind: 'movie' | 'tv'; tmdbId: string; title: string; originalTitle?: string; year?: string; themeColors?: Record<string, string> }>()
const emit = defineEmits<{ close: [] }>()
const sheetDialog = ref<InstanceType<typeof BottomSheetDialog>>()
const dialog = computed(() => sheetDialog.value?.dialog)
const lifecycle = new AbortController()
const toast = useToast()
const result = ref<RE0SearchResult>()
const providerKey = 'cinema115.re0-provider'
const provider = ref<RE0Provider>(props.providers[0]!)
if (props.providers.length > 1) {
  try { if (localStorage.getItem(providerKey) === 'TgtoDrive') provider.value = 'TgtoDrive' } catch { /* 禁用存储时沿用默认来源。 */ }
}
const isDrive = computed(() => provider.value === 'TgtoDrive')
const drive = useTgtoDriveResources(props.token, props, lifecycle.signal)
const { result: driveResult, transfer: driveTransfer, transferStatuses, strm } = drive
const { statuses: strmStatuses, pending: strmPending } = strm
const current = computed(() => isDrive.value ? driveResult.value : result.value)
const confirmation = ref<{ slug: string; action: DriveAction }>()
const activeDrive = ref<{ slug: string; action: DriveAction }>()
const purposes = { copy: '仅复制链接', transfer: '转存到 115', share: '生成 STRM' }
let searching: AbortController | undefined
const error = ref('')
const errorSlug = ref('')
const phase = ref<'' | 'search' | 'options' | 'submit' | 'transfer-options' | 'transfer' | 'drive'>('')
const transferSelected = ref<RE0Resource>()
const transferOptions = ref<RE0TransferOptions>()
const transferFolder = ref('')
type TransferInput = { requestId: string; searchId: string; slug: string; accountId: string; folderId: string }
const transferPending = ref<Record<string, TransferInput>>({})
const writing = computed(() => phase.value === 'submit' || phase.value === 'transfer' || phase.value === 'drive')
const selected = ref<RE0Resource>()
const options = ref<RE0ShareOptions>()
const mode = ref('')
const folderIndex = ref('')
const query = ref('')
const refreshNotice = ref('')
const retryConfirmed = ref(false)
type SubmitInput = { requestId: string; searchId: string; slug: string; version: string; accountId: string; mode: string; folderIndex: number }
const pendingRequests = ref<Record<string, SubmitInput>>({})
const needsRetryConfirmation = computed(() => !!selected.value && result.value?.submissions[selected.value.slug]?.state === 'unknown')
const filtered = computed(() => (current.value?.items || []).filter(item =>
  [item.name, item.remark, item.title, item.video_resolution?.join(' '), item.resource_sources?.join(' '), subtitles(item), item.publisher, points(item), item.validate_status === 'invalid' ? '失效' : '']
    .join(' ').toLowerCase().includes(query.value.trim().toLowerCase())))
const canSubmit = computed(() => !!selected.value && !!options.value?.accountId && !!mode.value && folderIndex.value !== '' && !phase.value && (!needsRetryConfirmation.value || retryConfirmed.value))
const needsSelection = computed(() => !!options.value && (options.value.modes.length > 1 || options.value.folders.length > 1))
function name(item: RE0Resource) { return item.remark || item.name || item.title || '未命名资源' }
function points(item: RE0Resource) { return item.is_unlocked ? '已解锁' : item.unlock_points == null ? '积分未知' : item.unlock_points > 0 ? `${item.unlock_points} 积分` : '免费' }
function subtitles(item: RE0Resource) { return [...(item.subtitle_language || []), ...(item.subtitle_type || [])].join(' / ') }
function confirmSummary(item: RE0Resource, action: DriveAction) {
  const target = action === 'transfer' && driveTransfer.target.value?.targetPath
    ? `转存到 ${driveTransfer.target.value.targetPath}`
    : purposes[action]
  if (drive.unknownPrice(item)) return `所需 RE0 积分未知 · ${target}`
  return `预计消耗 ${item.unlock_points} RE0 积分 · ${target}`
}
function copyActionLabel(item: RE0Resource) {
  if (activeDrive.value?.slug === item.slug && activeDrive.value.action === 'copy') return '获取中…'
  return drive.link(item) ? '复制 115 链接' : '获取 115 链接'
}
async function revealSelectionPanel() {
  await nextTick()
  const panel = dialog.value?.querySelector<HTMLElement>('.re0-selection')
  panel?.scrollIntoView({ block: 'nearest', behavior: window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth' })
  panel?.querySelector<HTMLElement>('[role="combobox"], input, button')?.focus({ preventScroll: true })
}
async function focusConfirmButton(slug: string) {
  await nextTick()
  const resource = Array.from(dialog.value?.querySelectorAll<HTMLElement>('[data-resource-slug]') || []).find(element => element.dataset.resourceSlug === slug)
  resource?.querySelector<HTMLButtonElement>('[data-re0-confirm]')?.focus({ preventScroll: true })
}
function cancelConfirm(slug: string, action: DriveAction) {
  confirmation.value = undefined
  void focusResourceAction(slug, action)
}
async function focusResourceAction(slug: string, action: DriveAction) {
  await nextTick()
  const resource = Array.from(dialog.value?.querySelectorAll<HTMLElement>('[data-resource-slug]') || []).find(element => element.dataset.resourceSlug === slug)
  const button = resource?.querySelector<HTMLButtonElement>(`[data-re0-action="${action}"]`)
  const target = button && !button.disabled ? button : resource || dialog.value?.querySelector<HTMLElement>('input[type="search"]')
  target?.focus({ preventScroll: true })
}
function cancelSelection(slug: string, action: 'transfer' | 'share') {
  if (phase.value) return
  if (action === 'transfer') transferSelected.value = undefined
  else selected.value = undefined
  void focusResourceAction(slug, action)
}
function clearQuery() {
  query.value = ''
  dialog.value?.querySelector<HTMLInputElement>('input[type="search"]')?.focus({ preventScroll: true })
}
function label(item: RE0Resource) {
  const state = result.value?.submissions[item.slug]?.state
  if (selected.value?.slug === item.slug && phase.value === 'options') return '读取配置…'
  if (selected.value?.slug === item.slug && phase.value === 'submit') return '提交中…'
  if (pendingRequests.value[item.slug]) return '重试获取提交结果'
  return state === 'accepted' ? '再次生成 STRM' : state === 'submitting' ? '提交中…' : state === 'unknown' ? '核对后重新提交' : state === 'failed' ? '重新提交' : '分享 STRM'
}
async function driveAction(item: RE0Resource, action: DriveAction, confirmPaid = false) {
  if (phase.value || !isDrive.value) return
  if (confirmPaid && (confirmation.value?.slug !== item.slug || confirmation.value.action !== action)) return
  error.value = ''; errorSlug.value = ''
  if ((drive.requiresPoints(item) || drive.unknownPrice(item)) && !confirmPaid) {
    confirmation.value = { slug: item.slug, action }
    await focusConfirmButton(item.slug)
    return
  }
  confirmation.value = undefined
  phase.value = 'drive'
  activeDrive.value = { slug: item.slug, action }
  try { await drive.execute(item, action, confirmPaid) }
  catch (reason) {
    if (!lifecycle.signal.aborted) {
      toast.error(reason instanceof Error ? reason.message : '获取分享链接失败', { title: '操作失败', key: 're0-drive-err:' + item.slug })
    }
  }
  finally { phase.value = ''; activeDrive.value = undefined; void focusResourceAction(item.slug, action) }
}
function changeProvider(next: RE0Provider) {
  if (provider.value === next || (phase.value && !searching)) return
  searching?.abort()
  searching = undefined
  phase.value = ''
  confirmation.value = undefined
  error.value = ''
  errorSlug.value = ''
  refreshNotice.value = ''
  provider.value = next
  try { localStorage.setItem(providerKey, next) } catch { /* 仅保留本次选择。 */ }
  query.value = ''
  // 当前弹窗内已加载过的来源直接复用结果，避免切换来源时重复请求导致闪烁。
  if (!current.value) void search()
}
async function search(refresh = false) {
  if (phase.value) return
  confirmation.value = undefined
  phase.value = 'search'; error.value = ''; errorSlug.value = ''; refreshNotice.value = ''; selected.value = undefined; options.value = undefined; transferSelected.value = undefined
  searching = new AbortController()
  const signal = AbortSignal.any([lifecycle.signal, searching.signal])
  try {
    if (isDrive.value) return await drive.search(refresh, signal)
    const next = await nanShareRequest<RE0SearchResult>(props.token, 'search', signal, 'POST', { kind: props.kind, tmdbId: Number(props.tmdbId), refresh })
    if (!signal.aborted) result.value = next
  } catch (reason) { if (!signal.aborted) error.value = reason instanceof Error ? reason.message : 'RE0 搜索失败' }
  finally { if (!signal.aborted) { phase.value = ''; searching = undefined } }
}
async function prepare(item: RE0Resource) {
  if (phase.value || !result.value || result.value.submissions[item.slug]?.state === 'submitting') return
  transferSelected.value = undefined
  const pending = pendingRequests.value[item.slug]
  if (pending) { selected.value = item; await send(pending); return }
  retryConfirmed.value = false
  selected.value = item; options.value = undefined; mode.value = ''; folderIndex.value = ''; error.value = ''; errorSlug.value = item.slug; phase.value = 'options'
  try {
    const next = await nanShareRequest<RE0ShareOptions>(props.token, `share-options/${encodeURIComponent(result.value.id)}`, lifecycle.signal)
    if (lifecycle.signal.aborted) return
    if (!next.accountId || !next.modes.length || !next.folders.length) throw new Error('请先在 NanShare 配置分享 STRM 的账号、生成模式和输出目录')
    options.value = next
    // Match NanShare: reuse the feature's saved account binding and skip the
    // dialog when exactly one mode and one destination are available.
    mode.value = next.modes[0]!
    folderIndex.value = String(next.folders[0]!.index)
  } catch (reason) {
    selected.value = undefined
    if (!lifecycle.signal.aborted) error.value = reason instanceof Error ? reason.message : '读取分享 STRM 配置失败'
  }
  finally { phase.value = '' }
  if (lifecycle.signal.aborted || !options.value) return
  if (!needsSelection.value && !needsRetryConfirmation.value) { await submit(); return }
  await revealSelectionPanel()
}
async function submit() {
  if (!canSubmit.value || !result.value || !selected.value || !options.value) return
  const bytes = crypto.getRandomValues(new Uint8Array(16))
  const requestId = Array.from(bytes, value => value.toString(16).padStart(2, '0')).join('')
  await send({ requestId, searchId: result.value.id, slug: selected.value.slug, version: options.value.version, accountId: options.value.accountId, mode: mode.value, folderIndex: Number(folderIndex.value) })
}
async function send(input: SubmitInput) {
  if (!result.value || phase.value) return
  const slug = input.slug
  pendingRequests.value[slug] = input
  phase.value = 'submit'; error.value = ''; errorSlug.value = slug; refreshNotice.value = ''
  try {
    const receipt = await nanShareRequest<RE0Submission>(props.token, 'submit', lifecycle.signal, 'POST', input)
    if (lifecycle.signal.aborted) return
    result.value.submissions[slug] = receipt; selected.value = undefined; delete pendingRequests.value[slug]
    if (receipt.state === 'accepted') {
      toast.success('任务已提交给 NanShare，生成进度请在 NanShare 查看。', { title: 'STRM 任务已提交' })
      phase.value = 'search'
      try {
        const updated = await nanShareRequest<RE0SearchResult>(props.token, 'search', lifecycle.signal, 'POST', { kind: props.kind, tmdbId: Number(props.tmdbId), refresh: true })
        if (!lifecycle.signal.aborted) result.value = updated
      } catch {
        if (!lifecycle.signal.aborted) refreshNotice.value = '任务已提交，解锁状态暂未刷新，请稍后点击“刷新搜索”。'
      }
    }
  } catch (reason) {
    if (!lifecycle.signal.aborted) {
      error.value = reason instanceof Error ? reason.message : '提交失败'
      // Restore the server receipt before allowing another submission after a disconnect.
      try {
        result.value = await nanShareRequest<RE0SearchResult>(props.token, 'search', lifecycle.signal, 'POST', { kind: props.kind, tmdbId: Number(props.tmdbId) })
        const recovered = result.value.submissions[slug]
        const status = reason instanceof Error && 'status' in reason ? Number(reason.status) : 0
        if (recovered?.requestId === input.requestId || (status >= 400 && status < 500)) delete pendingRequests.value[slug]
      }
      catch { error.value += '；请先在 NanShare 核对任务，再重新打开搜索' }
      selected.value = undefined
    }
  } finally { phase.value = ''; void focusResourceAction(slug, 'share') }
}
function transferLabel(item: RE0Resource) {
  if (transferSelected.value?.slug === item.slug && phase.value === 'transfer-options') return '读取配置…'
  if (transferSelected.value?.slug === item.slug && phase.value === 'transfer') return '转存中…'
  if (transferPending.value[item.slug]) return '获取转存结果'
  const state = result.value?.transfers?.[item.slug]?.state
  return ({ accepted: '已转存', already_saved: '已转存过', unknown: '结果待核查', partial: '部分完成', submitting: '转存中…' } as Record<string, string>)[state || ''] || '一键转存'
}
function transferBlocked(item: RE0Resource) { return !!phase.value || ['accepted', 'already_saved', 'unknown', 'partial', 'submitting'].includes(result.value?.transfers?.[item.slug]?.state || '') }
async function prepareTransfer(item: RE0Resource) {
  if (transferBlocked(item) || !result.value) return
  selected.value = undefined; transferSelected.value = item; error.value = ''; errorSlug.value = item.slug; transferOptions.value = undefined; transferFolder.value = ''
  const pending = transferPending.value[item.slug]
  if (pending) { await sendTransfer(pending); return }
  phase.value = 'transfer-options'
  try {
    const options = await nanShareRequest<RE0TransferOptions>(props.token, `transfer-options/${encodeURIComponent(result.value.id)}`, lifecycle.signal)
    if (!options.accountId || !options.folders.length) throw new Error('请先在 NanShare 配置 115 转存助手的账号和目录')
    transferOptions.value = options
    if (options.folders.length === 1) transferFolder.value = options.folders[0]!.id
  } catch (reason) {
    transferSelected.value = undefined
    if (!lifecycle.signal.aborted) error.value = reason instanceof Error ? reason.message : '读取转存配置失败'
  } finally { phase.value = '' }
  if (lifecycle.signal.aborted || !transferOptions.value) return
  if (transferOptions.value.folders.length === 1) await submitTransfer()
  else await revealSelectionPanel()
}
async function submitTransfer() {
  if (phase.value || !result.value || !transferSelected.value || !transferOptions.value || !transferFolder.value) return
  const requestId = Array.from(crypto.getRandomValues(new Uint8Array(16)), value => value.toString(16).padStart(2, '0')).join('')
  await sendTransfer({ requestId, searchId: result.value.id, slug: transferSelected.value.slug, accountId: transferOptions.value.accountId, folderId: transferFolder.value })
}
async function sendTransfer(input: TransferInput) {
  if (phase.value || !result.value) return
  transferPending.value[input.slug] = input
  phase.value = 'transfer'; error.value = ''; errorSlug.value = input.slug
  try {
    const receipt = await nanShareRequest<RE0Transfer>(props.token, 'transfer', lifecycle.signal, 'POST', input)
    if (!lifecycle.signal.aborted) {
      result.value.transfers = { ...result.value.transfers, [input.slug]: receipt }
      delete transferPending.value[input.slug]
      if (receipt.state === 'accepted' || receipt.state === 'already_saved') toast.success(receipt.message, { title: receipt.state === 'already_saved' ? '已转存过' : '转存完成' })
    }
  } catch (reason) {
    if (!lifecycle.signal.aborted) {
      error.value = reason instanceof Error ? reason.message : '转存请求失败'
      const status = reason instanceof Error && 'status' in reason ? Number(reason.status) : 0
      if (status >= 400 && status < 500) delete transferPending.value[input.slug]
      else error.value += '；可点击“获取转存结果”查询原请求，请勿重复提交。'
    }
  } finally { phase.value = ''; transferSelected.value = undefined; void focusResourceAction(input.slug, 'transfer') }
}
onMounted(() => {
  void search()
})
onBeforeUnmount(() => {
  lifecycle.abort()
})
</script>

<template>
  <Teleport to="body">
    <BottomSheetDialog ref="sheetDialog" :style="themeColors" aria-labelledby="re0-title" aria-describedby="re0-work-title" class="re0-dialog media-search-dialog" :close-disabled="writing" @close="emit('close')" v-slot="{ close }">
      <div class="re0-layout">
        <header class="re0-header" data-sheet-drag>
          <div class="re0-brand"><img :src="re0Logo" alt="" width="34" height="34" /></div>
          <div class="re0-heading">
            <h2 id="re0-title">RE0 资源搜索</h2>
            <p id="re0-work-title" :title="title">{{ title }}</p>
          </div>
          <button type="button" aria-label="刷新搜索" title="刷新搜索" :disabled="!!phase" class="re0-refresh-button" @click="search(true)">
            <IconRefresh :size="18" stroke="1.8" aria-hidden="true" :class="{ 're0-spinning': phase === 'search' }" />
            <span class="re0-refresh-label">刷新搜索</span>
          </button>
          <button autofocus type="button" aria-label="关闭 RE0 搜索" :disabled="writing" class="re0-icon-button" @click="close()">
            <IconX :size="18" stroke="1.8" aria-hidden="true" />
          </button>
        </header>

        <div class="re0-body" data-auto-scrollbar :aria-busy="phase === 'search'">
          <div class="re0-controls">
            <div class="re0-tabs">
              <SegmentedControl v-if="providers.length > 1" label="RE0 资源来源" appearance="underline" density="compact" :model-value="provider"
                :options="[{ value: 'TgtoDrive', label: 'TgtoDrive' }, { value: 'NanShare', label: 'NanShare' }]"
                :disabled="!!phase && phase !== 'search'" @update:model-value="changeProvider" />
              <span v-else class="re0-badge re0-info">{{ provider }}</span>
              <span v-if="isDrive && driveResult?.re0Points != null" class="re0-points-pill tabular-nums" title="搜索时积分快照">RE0 积分 {{ driveResult.re0Points }}</span>
            </div>
            <label class="re0-search-field">
              <IconSearch :size="16" stroke="1.8" aria-hidden="true" />
              <span class="sr-only">筛选当前结果</span>
              <input v-model="query" type="search" placeholder="筛选版本、清晰度或发布者" :disabled="!current?.items.length || writing" @input="confirmation = undefined" />
            </label>
          </div>
          <div class="re0-results-heading">
            <div class="re0-results-summary">
              <h3>115 资源</h3>
              <span v-if="phase === 'search'" role="status">{{ current ? '正在刷新…' : '正在搜索…' }}</span>
              <span v-else-if="current" role="status">{{ query.trim() ? '显示 ' + filtered.length + ' / ' + current.items.length + ' 个版本' : current.items.length + ' 个版本' }}</span>
            </div>
            <ShareTransferDirectory v-if="isDrive && current?.items.length" :transfer="driveTransfer" class="re0-results-directory" :inert="writing" @settings="close()" />
          </div>
          <p v-if="error && !filtered.some(item => item.slug === errorSlug)" role="alert" class="re0-notice re0-error">{{ error }}</p>
          <p v-if="refreshNotice" role="status" class="re0-notice re0-warning">{{ refreshNotice }}</p>
          <div v-if="phase === 'search' && !current" aria-hidden="true" class="re0-skeleton">
            <div v-for="index in 2" :key="index"><span /><span /><span /></div>
          </div>
          <div v-if="current && !current.items.length && phase !== 'search'" role="status" class="re0-empty">
            <IconFolder :size="32" stroke="1.5" aria-hidden="true" />
            <p>RE0 暂未收录该影视的 115 资源</p>
            <span>可以稍后刷新搜索</span>
          </div>
          <div v-else-if="current?.items.length && !filtered.length" role="status" class="re0-empty">
            <IconSearch :size="32" stroke="1.5" aria-hidden="true" />
            <p>没有符合筛选条件的资源</p>
            <button type="button" class="re0-text-button" @click="clearQuery">清除筛选</button>
          </div>

          <ul v-if="filtered.length" aria-label="RE0 资源列表" class="re0-resource-list">
            <li v-for="item in filtered" :key="provider + ':' + item.slug" :data-resource-slug="item.slug" tabindex="-1" class="re0-resource" :class="{ 're0-resource-active': selected?.slug === item.slug || transferSelected?.slug === item.slug || confirmation?.slug === item.slug }">
              <div class="re0-resource-main">
                <div class="re0-resource-info">
                  <div class="re0-version-heading">
                    <h3>{{ name(item) }}</h3>
                    <span data-unlock-status class="re0-badge" :class="item.is_unlocked ? 're0-info' : item.unlock_points === 0 ? 're0-success' : 're0-warning'">
                      <IconCheck v-if="item.is_unlocked" :size="13" stroke="2.2" aria-hidden="true" />
                      <IconLockOpen v-else-if="item.unlock_points === 0" :size="13" stroke="1.9" aria-hidden="true" />
                      <IconLock v-else :size="13" stroke="1.9" aria-hidden="true" />
                      {{ points(item) }}
                    </span>
                    <span v-if="item.is_official" class="re0-badge re0-info">官组</span>
                    <span v-if="item.validate_status === 'invalid'" class="re0-badge re0-error">链接可能失效</span>
                  </div>
                  <dl v-if="item.video_resolution?.length || item.share_size || item.resource_sources?.length || subtitles(item)" class="re0-metrics">
                    <div v-if="item.video_resolution?.length"><dt>清晰度</dt><dd>{{ item.video_resolution.join(' / ') }}</dd></div>
                    <div v-if="item.share_size"><dt>大小</dt><dd class="tabular-nums">{{ item.share_size }}</dd></div>
                    <div v-if="item.resource_sources?.length"><dt>来源</dt><dd>{{ item.resource_sources.join(' / ') }}</dd></div>
                    <div v-if="subtitles(item)"><dt>字幕</dt><dd>{{ subtitles(item) }}</dd></div>
                  </dl>
                  <div v-if="item.publisher || item.publish_time || item.unlocked_users_count" class="re0-resource-meta">
                    <span v-if="item.publisher">发布者 {{ item.publisher }}</span>
                    <time v-if="item.publish_time" class="tabular-nums">{{ item.publish_time }}</time>
                    <span v-if="item.unlocked_users_count" class="tabular-nums">{{ item.unlocked_users_count }} 人解锁</span>
                  </div>
                </div>
                <div v-if="isDrive && confirmation?.slug === item.slug" class="re0-confirm-box" role="group" aria-label="确认解锁">
                  <span class="re0-confirm-hint" role="status">{{ confirmSummary(item, confirmation.action) }}</span>
                  <div class="re0-actions re0-confirm-actions">
                    <button type="button" data-re0-confirm class="re0-button re0-confirm-button" :disabled="!!phase" @click="driveAction(item, confirmation.action, true)">确认解锁</button>
                    <button type="button" class="re0-button re0-outlined-button" :disabled="!!phase" @click="cancelConfirm(item.slug, confirmation.action)">取消</button>
                  </div>
                </div>
                <div v-else-if="isDrive" class="re0-actions drive-actions">
                  <button type="button" data-re0-action="copy" class="re0-button re0-outlined-button re0-icon-action"
                    :aria-label="copyActionLabel(item)" :title="copyActionLabel(item)" :disabled="!!phase" @click="driveAction(item, 'copy')">
                    <IconLoader2 v-if="activeDrive?.slug === item.slug && activeDrive.action === 'copy'" aria-hidden="true" class="re0-spinning" />
                    <IconCopy v-else-if="drive.link(item)" aria-hidden="true" />
                    <IconLink v-else aria-hidden="true" />
                  </button>
                  <button type="button" data-re0-action="transfer" class="re0-button"
                    :class="transferStatuses[item.slug]?.state === 'success' ? 're0-done-button' : drive.canTransfer(item) ? 're0-primary-button' : 're0-outlined-button'"
                    :disabled="!!phase || !drive.canTransfer(item)" @click="driveAction(item, 'transfer')">
                    <IconLoader2 v-if="transferStatuses[item.slug]?.state === 'pending' || (activeDrive?.slug === item.slug && activeDrive.action === 'transfer')" aria-hidden="true" class="re0-spinning" />
                    <IconCheck v-else-if="transferStatuses[item.slug]?.state === 'success'" aria-hidden="true" />
                    <IconDownload v-else aria-hidden="true" />
                    {{ drive.transferLabel(item) }}
                  </button>
                  <button type="button" data-re0-action="share" class="re0-button"
                    :class="strmStatuses[item.slug]?.success ? 're0-done-button' : !drive.canTransfer(item) ? 're0-primary-button' : 're0-outlined-button'"
                    :disabled="!!phase || strmPending[item.slug] || strmStatuses[item.slug]?.success" @click="driveAction(item, 'share')">
                    <IconLoader2 v-if="strmPending[item.slug] || (activeDrive?.slug === item.slug && activeDrive.action === 'share')" aria-hidden="true" class="re0-spinning" />
                    <IconCheck v-else-if="strmStatuses[item.slug]?.success" aria-hidden="true" />
                    <IconPlayerPlay v-else aria-hidden="true" />
                    {{ strmPending[item.slug] || (activeDrive?.slug === item.slug && activeDrive.action === 'share') ? '生成中…' : strmStatuses[item.slug]?.success ? '已生成 STRM' : '生成 STRM' }}
                  </button>
                </div>
                <div v-else class="re0-actions">
                  <button type="button" data-re0-action="transfer" :disabled="transferBlocked(item)" class="re0-button"
                    :class="['accepted', 'already_saved'].includes(result?.transfers?.[item.slug]?.state || '') ? 're0-done-button' : 're0-primary-button'"
                    @click="prepareTransfer(item)">
                    <IconCheck v-if="['accepted', 'already_saved'].includes(result?.transfers?.[item.slug]?.state || '')" aria-hidden="true" />
                    <IconDownload v-else aria-hidden="true" />
                    {{ transferLabel(item) }}
                  </button>
                  <button type="button" data-re0-action="share" :disabled="!!phase || result?.submissions[item.slug]?.state === 'submitting'" class="re0-button re0-outlined-button" @click="prepare(item)">
                    <IconPlayerPlay aria-hidden="true" />
                    {{ label(item) }}
                  </button>
                </div>
              </div>
              <p v-if="!isDrive && error && errorSlug === item.slug" role="alert" class="re0-notice re0-error">{{ error }}</p>
              <p v-if="!isDrive && result?.submissions[item.slug] && result.submissions[item.slug]?.state !== 'accepted'" role="status" class="re0-notice" :class="result.submissions[item.slug]?.state === 'failed' ? 're0-error' : 're0-warning'">{{ result.submissions[item.slug]?.message }}</p>
              <p v-if="!isDrive && result?.transfers?.[item.slug] && !['accepted', 'already_saved'].includes(result.transfers[item.slug]!.state)" role="status" class="re0-notice" :class="result.transfers[item.slug]?.state === 'failed' ? 're0-error' : 're0-warning'">{{ result.transfers[item.slug]?.message }}</p>

              <section v-if="transferSelected?.slug === item.slug && transferOptions && transferOptions.folders.length > 1 && !writing" aria-label="一键转存目录" class="re0-selection">
                <h4>选择转存目录</h4>
                <p>使用 NanShare 的 115 转存助手配置，积分限制由 NanShare 校验。</p>
                <form @submit.prevent="submitTransfer">
                  <label class="re0-field">转存目录
                    <SelectMenu v-model="transferFolder" required :disabled="!!phase" label="转存目录" class="w-full" :options="[{ value: '', label: '请选择转存目录', disabled: true }, ...transferOptions.folders.map(folder => ({ value: folder.id, label: (folder.name || folder.path || folder.id) }))]" />
                  </label>
                  <div class="re0-form-actions">
                    <button type="submit" :disabled="!transferFolder || !!phase" class="re0-button re0-primary-button">开始转存</button>
                    <button type="button" :disabled="!!phase" class="re0-text-button" @click="cancelSelection(item.slug, 'transfer')">取消</button>
                  </div>
                </form>
              </section>

              <section v-if="selected?.slug === item.slug && options && (needsSelection || needsRetryConfirmation) && phase !== 'submit'" aria-label="分享 STRM 配置" class="re0-selection">
                <h4>分享 STRM 配置</h4>
                <p>{{ points(item) }}{{ !item.is_unlocked && (item.unlock_points === null || item.unlock_points > 0) ? '，提交后由 NanShare 按 RE0 规则解锁。' : '。' }}文件生成到 NanShare 的输出目录。</p>
                <label v-if="needsRetryConfirmation" class="re0-retry-confirmation"><input v-model="retryConfirmed" type="checkbox" :disabled="!!phase" />我已核对 NanShare 任务，仍需重新提交</label>
                <form v-if="options" @submit.prevent="submit">
                  <fieldset :disabled="!!phase">
                    <label class="re0-field">生成模式
                      <SelectMenu v-model="mode" required label="生成模式" class="w-full" :options="[{ value: '', label: '请选择模式', disabled: true }, ...options.modes.map(value => ({ value: value, label: (value === 'reshare' ? '转存再分享' : '普通分享') }))]" />
                    </label>
                    <label class="re0-field">输出目录
                      <SelectMenu v-model="folderIndex" required label="输出目录" class="w-full" :options="[{ value: '', label: '请选择输出目录', disabled: true }, ...options.folders.map(folder => ({ value: String(folder.index), label: (folder.name || '输出目录') + ' · ' + (folder.path) }))]" />
                    </label>
                    <div class="re0-form-actions">
                      <button type="submit" :disabled="!canSubmit" class="re0-button re0-primary-button">提交分享 STRM</button>
                      <button type="button" class="re0-text-button" @click="cancelSelection(item.slug, 'share')">取消</button>
                    </div>
                  </fieldset>
                </form>
              </section>
            </li>
          </ul>
          <div class="re0-list-footer">
            <template v-if="!writing">
              <RouterLink to="/nanshare" @click="close()">登录配置</RouterLink>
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
.re0-dialog {
  --re0-max-height: 90dvh;
  --re0-surface: var(--search-dialog-surface);
  --re0-container: var(--search-dialog-container);
  --re0-card: var(--search-dialog-card);
  --re0-text: var(--search-dialog-text);
  --re0-muted: var(--search-dialog-muted);
  --re0-outline: var(--search-dialog-outline);
  --re0-primary: var(--search-dialog-primary);
  --re0-link: var(--search-dialog-link);
  --re0-tonal: var(--search-dialog-tonal);
  --re0-on-tonal: var(--search-dialog-on-tonal);
  --re0-success: var(--search-badge-ok-fg);
  --re0-success-bg: var(--search-badge-ok-bg);
  --re0-warning: var(--search-badge-warn-fg);
  --re0-warning-bg: var(--search-badge-warn-bg);
  --re0-error: var(--search-badge-err-fg);
  --re0-error-bg: var(--search-badge-err-bg);
  margin: auto;
  padding: 0;
  width: min(960px, calc(100% - 48px));
  max-width: none;
  max-height: var(--re0-max-height);
  border-radius: 28px;
  color: var(--re0-text);
  color-scheme: light;
  overflow: hidden;
}
.dark .re0-dialog {
  color-scheme: dark;
}
.re0-layout { display: flex; flex-direction: column; height: 100%; max-height: var(--re0-max-height); }
@media (min-width: 640px) {
  /* 桌面端固定弹窗舞台高度，切换来源与刷新时外框不再上下跳动。 */
  .re0-dialog { height: min(820px, var(--re0-max-height)); }
  .re0-body { flex: 1; }
}
.re0-header { display: flex; flex-shrink: 0; align-items: center; gap: 10px; padding: 14px 24px 10px; }
.re0-brand { display: grid; place-items: center; flex-shrink: 0; width: 38px; height: 38px; border-radius: 12px; background: var(--re0-tonal); box-shadow: var(--search-dialog-card-shadow); }
.re0-brand img { border-radius: 9px; }
.re0-heading { flex: 1; min-width: 0; }
.re0-heading h2 { margin: 0; font-size: 17px; line-height: 22px; font-weight: 650; }
.re0-heading p { margin: 2px 0 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--re0-muted); font-size: 12px; line-height: 17px; }
.re0-refresh-button { display: inline-flex; align-items: center; justify-content: center; flex-shrink: 0; gap: 6px; min-height: 36px; padding: 0 13px; border: 0; border-radius: 999px; background: var(--search-dialog-secondary-background); color: var(--re0-text); font-size: 12px; font-weight: 550; white-space: nowrap; transition: background-color .15s ease; }
.re0-refresh-button svg { flex-shrink: 0; }
.re0-icon-button { display: grid; place-items: center; flex-shrink: 0; width: 36px; height: 36px; border: 0; border-radius: 50%; background: var(--search-dialog-secondary-background); color: var(--re0-muted); transition: background-color .15s ease, color .15s ease; }
.re0-body { min-height: 0; padding: 0 24px 18px; overflow-y: auto; overscroll-behavior: contain; scrollbar-gutter: stable; }
.re0-controls { display: grid; gap: 10px; padding: 0 0 10px; }
/* 底线分段栏与 TG 频道搜索保持统一，右侧自然承接积分快照。 */
.re0-tabs { display: flex; align-items: center; justify-content: space-between; gap: 10px; min-height: 38px; border-bottom: 1px solid var(--search-dialog-card-border); }
.re0-tabs > :deep(.segmented-control) { margin-bottom: -1px; }
.re0-points-pill { display: inline-flex; align-items: center; padding: 3px 9px; border-radius: 999px; background: var(--re0-tonal); color: var(--re0-on-tonal); font-size: 11.5px; font-weight: 600; line-height: 18px; white-space: nowrap; }
.re0-search-field { display: flex; align-items: center; width: 100%; min-width: 0; gap: 8px; min-height: 40px; padding: 0 13px; border: 0; border-radius: 13px; background: var(--re0-card); color: var(--re0-muted); transition: box-shadow .15s ease, background-color .15s ease; }
.re0-search-field svg { flex-shrink: 0; }
.re0-search-field input { width: 100%; min-width: 0; height: 38px; border: 0; padding: 0; outline: none; background: transparent; color: var(--re0-text); font-size: 13px; }
.re0-search-field input::placeholder { color: var(--re0-muted); opacity: .82; }
.re0-results-heading { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 6px 12px; min-height: 32px; margin: 0 0 10px; }
.re0-results-summary { display: flex; flex-wrap: wrap; align-items: baseline; gap: 6px 10px; min-width: 0; }
.re0-results-summary h3 { margin: 0; font-size: 13px; line-height: 20px; font-weight: 600; }
.re0-results-summary span { color: var(--re0-muted); font-size: 12px; }
.re0-results-directory { margin-left: auto; min-width: 0; }
.re0-list-footer { display: flex; align-items: center; justify-content: center; gap: 20px; padding: 14px 4px 4px; color: var(--re0-muted); font-size: 11.5px; line-height: 18px; }
.re0-list-footer a { display: inline-flex; align-items: center; min-height: 32px; color: var(--re0-muted); text-decoration: none; transition: color .15s ease; }
.re0-list-footer a:hover { color: var(--re0-link); text-decoration: underline; }
.re0-resource-list { display: grid; gap: 12px; margin: 0; padding: 0; list-style: none; }
.re0-resource { min-width: 0; padding: 20px; border: 1px solid var(--search-dialog-card-border); border-radius: 20px; background: var(--re0-card); box-shadow: var(--search-dialog-card-shadow); transition: box-shadow .16s ease, border-color .16s ease; }
.re0-resource-active { border-color: color-mix(in srgb, var(--re0-primary) 42%, transparent); }
.re0-resource-main { display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: center; gap: 16px 20px; }
.re0-resource-info { min-width: 0; }
.re0-version-heading { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.re0-version-heading h3 { margin: 0; font-size: 15px; line-height: 24px; font-weight: 650; overflow-wrap: anywhere; }
.re0-badge { display: inline-flex; flex-shrink: 0; align-items: center; gap: 4px; padding: 3px 9px; border: 0; border-radius: 8px; font-size: var(--search-dialog-font-meta, 11px); line-height: 18px; font-weight: 600; }
.re0-badge svg { width: 13.5px; height: 13.5px; flex-shrink: 0; }
.re0-metrics { display: flex; flex-wrap: wrap; gap: 12px 24px; margin: 14px 0 0; }
.re0-metrics div { min-width: 0; }
.re0-metrics dt { color: var(--re0-muted); font-size: var(--search-dialog-font-meta, 11px); line-height: 16px; }
.re0-metrics dd { margin: 3px 0 0; font-size: 12.5px; line-height: 20px; font-weight: 600; overflow-wrap: anywhere; }
.re0-resource-meta { display: flex; flex-wrap: wrap; gap: 4px 18px; margin-top: 16px; color: var(--re0-muted); font-size: var(--search-dialog-font-meta, 11px); line-height: 18px; overflow-wrap: anywhere; }
/* 扣分确认原地替换操作区，保持原版卡片高度完全不变。 */
.re0-confirm-box { display: flex; flex-direction: column; align-items: flex-end; gap: 4px; flex-shrink: 0; }
.re0-actions { display: flex; align-items: center; flex-wrap: wrap; justify-content: flex-end; gap: 8px; }
.re0-icon-action { width: 38px; padding-inline: 0; }
.re0-confirm-hint { display: inline-flex; align-items: center; padding: 2px 10px; border-radius: 999px; background: var(--re0-warning-bg); color: var(--re0-warning); font-size: 11.5px; line-height: 20px; font-weight: 600; white-space: nowrap; }
.re0-info { color: var(--re0-on-tonal); background: var(--re0-tonal); }
.re0-notice.re0-info { border: 0; background: var(--re0-card); color: var(--re0-text); box-shadow: var(--search-dialog-card-shadow); }
.re0-success { color: var(--re0-success); background: var(--re0-success-bg); }
.re0-warning { color: var(--re0-warning); background: var(--re0-warning-bg); }
.re0-error { color: var(--re0-error); background: var(--re0-error-bg); }
.re0-notice { margin: 12px 0; padding: 12px 14px; border-radius: 14px; font-size: 12px; line-height: 22px; overflow-wrap: anywhere; }
.re0-resource .re0-notice:last-child { margin-bottom: 0; }
.re0-selection { margin-top: 18px; padding-top: 18px; border-top: 1px solid color-mix(in srgb, var(--re0-outline) 50%, transparent); }
.re0-selection h4 { margin: 0; font-size: 14px; line-height: 22px; font-weight: 600; }
.re0-selection p { margin: 6px 0 0; color: var(--re0-muted); font-size: 12px; line-height: 22px; overflow-wrap: anywhere; }
.re0-selection form { margin-top: 16px; }
.re0-selection fieldset { display: grid; gap: 16px; min-width: 0; margin: 0; padding: 0; border: 0; }
.re0-field { display: flex; flex-direction: column; gap: 8px; min-width: 0; color: var(--re0-muted); font-size: 12px; }
.re0-form-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; margin-top: 16px; }
.re0-selection fieldset .re0-form-actions { margin-top: 0; }
.re0-text-button { min-height: 48px; padding: 10px 16px; border: 0; border-radius: 24px; background: transparent; color: var(--re0-link); font-size: 12px; line-height: 20px; font-weight: 600; }
.re0-retry-confirmation { display: flex; align-items: center; gap: 10px; min-height: 48px; margin-top: 12px; padding: 10px 12px; border-radius: 12px; background: var(--re0-warning-bg); color: var(--re0-warning); font-size: 12px; line-height: 20px; }
.re0-retry-confirmation input { flex-shrink: 0; width: 18px; height: 18px; accent-color: var(--re0-primary); }
.re0-empty { display: flex; flex-direction: column; align-items: center; gap: 8px; padding: 48px 16px; color: var(--re0-muted); text-align: center; }
.re0-empty svg { width: 36px; height: 36px; margin-bottom: 8px; }
.re0-empty p { margin: 0; font-size: 14px; }
.re0-empty span { font-size: 12px; }
.re0-skeleton { display: grid; gap: 12px; }
.re0-skeleton div { display: grid; gap: 14px; padding: 24px; border-radius: 20px; background: var(--re0-card); box-shadow: var(--search-dialog-card-shadow); }
.re0-skeleton span { height: 12px; width: 60%; border-radius: 6px; background: color-mix(in srgb, var(--re0-outline) 35%, transparent); }
.re0-skeleton span:first-child { height: 18px; width: 35%; }
.re0-skeleton span:last-child { width: 45%; }
.re0-dialog button { cursor: pointer; }
.re0-dialog button:disabled { cursor: default; opacity: .45; }
.re0-dialog button.re0-done-button:disabled { opacity: 1; }
.re0-dialog input:disabled { opacity: .6; }
.re0-dialog button:focus-visible, .re0-dialog a:focus-visible, .re0-dialog input[type="checkbox"]:focus-visible, .re0-resource:focus-visible { outline: 2px solid var(--re0-primary); outline-offset: 3px; }
.re0-spinning { animation: re0-spin 1s linear infinite; }
@keyframes re0-spin { to { transform: rotate(360deg); } }
@media (hover: hover) {
  .re0-resource:hover { box-shadow: var(--search-dialog-card-shadow-hover); }
  .re0-refresh-button:hover:not(:disabled), .re0-icon-button:hover:not(:disabled) { background: var(--search-dialog-secondary-hover); color: var(--re0-text); }
  .re0-text-button:hover:not(:disabled) { background: color-mix(in srgb, var(--re0-primary) 10%, transparent); }
}
@media (max-width: 799px) {
  .re0-resource-main { grid-template-columns: minmax(0, 1fr); gap: 14px; }
  .re0-confirm-box { align-items: stretch; gap: 6px; }
  .re0-confirm-hint { white-space: normal; }
  .re0-actions { justify-content: flex-start; }
}
@media (max-width: 639px) {
  .re0-layout { flex: 1; min-height: 0; max-height: none; }
  .re0-header { gap: 8px; padding: 10px var(--sheet-content-inset) 8px; }
  .re0-brand { width: 32px; height: 32px; border-radius: 10px; }
  .re0-brand img { width: 24px; height: 24px; border-radius: 7px; }
  .re0-heading h2 { font-size: 15px; line-height: 20px; }
  .re0-heading p { font-size: 11.5px; line-height: 16px; }
  .re0-refresh-button, .re0-icon-button { width: 36px; height: 36px; min-height: 36px; padding: 0; border-radius: 50%; background: var(--search-dialog-secondary-background); color: var(--re0-muted); }
  .re0-refresh-label { display: none; }
  .re0-body { padding: 0 var(--sheet-content-inset) var(--sheet-content-inset); font-size: var(--sheet-font-body); line-height: var(--sheet-line-body); scrollbar-gutter: auto; }
  .re0-controls { gap: 8px; padding: 0 0 8px; }
  .re0-search-field { min-height: 40px; padding-inline: 12px; border-radius: 12px; }
  .re0-search-field input { height: 38px; font-size: var(--sheet-font-input); }
  .re0-results-heading { margin-bottom: 8px; }
  .re0-results-directory { margin-left: 0; }
  .re0-results-summary h3, .re0-version-heading h3, .re0-notice, .re0-selection h4, .re0-selection p, .re0-field, .re0-retry-confirmation { font-size: var(--sheet-font-body); line-height: var(--sheet-line-body); }
  .re0-resource, .re0-skeleton div { padding: 16px var(--sheet-content-inset); border-radius: 16px; }
  .re0-resource-main { gap: 12px; }
  .re0-metrics { gap: 10px 20px; margin-top: 12px; }
  .re0-resource-meta { margin-top: 12px; }
  .re0-notice { padding: var(--sheet-content-inset); }
  .re0-selection { margin-top: 12px; padding-top: 12px; }
  .re0-retry-confirmation { min-height: var(--sheet-touch-size); }
  .re0-text-button { min-height: var(--sheet-touch-size); font-size: var(--sheet-font-body); line-height: var(--sheet-line-body); }
  .re0-actions { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .re0-actions.drive-actions { grid-template-columns: 44px minmax(0, 1fr) minmax(0, 1fr); }
  .re0-actions.re0-confirm-actions { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .re0-icon-action { width: 44px; }
  .re0-confirm-hint { width: 100%; justify-content: center; padding: 5px 10px; border-radius: 10px; text-align: center; }
}
@media (max-width: 359px) {
  .re0-actions { grid-template-columns: minmax(0, 1fr); }
}
@media (prefers-reduced-motion: reduce) {
  .re0-spinning { animation: none; }
}
</style>
