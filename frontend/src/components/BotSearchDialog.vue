<script setup lang="ts">
import BottomSheetDialog from './BottomSheetDialog.vue'
import BottomSheetExpandButton from './BottomSheetExpandButton.vue'
import ShareTransferDirectory from './ShareTransferDirectory.vue'
import ShareTransferButton from './ShareTransferButton.vue'
import { useShareTransfer } from '../composables/useShareTransfer'
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { RouterLink } from 'vue-router'
import { useShareSTRMRun, type ShareSTRMResource } from '../composables/useShareSTRMRun'
import { is115Share, normalize115Share } from '../utils/shareLink'
import { telegramUserRequest, telegramUserSearchStream, TelegramSearchError, type TelegramUserStatus, type BotSearchResult, type BotSearchProgress } from '../types/telegramUser'
import telegramLogo from '../assets/telegram/telegram.svg'
const props = defineProps<{ token: string; kind: 'movie' | 'tv'; tmdbId: string; title: string; themeColors?: Record<string, string> }>()
const emit = defineEmits<{ close: [] }>()
const sheetDialog = ref<InstanceType<typeof BottomSheetDialog>>()
const dialog = computed(() => sheetDialog.value?.dialog)
const query = ref('')
const lockedResourceOrder = ref<string[]>([])
const state = ref<TelegramUserStatus>()
const result = ref<BotSearchResult>()
const searchBusy = ref(false)
const loadingMore = ref(false)
const checking = ref(true)
const error = ref('')
const searchStage = ref<BotSearchProgress['stage']>('waiting')
const queuePosition = ref(0)
const retryAt = ref(0)
const clockNow = ref(Date.now())
const retrySeconds = computed(() => Math.max(0, Math.ceil((retryAt.value - clockNow.value) / 1000)))
let countdown: ReturnType<typeof setInterval> | undefined
function showError(e: unknown): string {
  if (e instanceof TelegramSearchError && e.retryAt) {
    const deadline = Date.parse(e.retryAt)
    if (Number.isFinite(deadline)) { retryAt.value = deadline; clockNow.value = Date.now() }
  }
  return e instanceof Error ? e.message : '搜索失败'
}
const lifecycle = new AbortController()
const transfers = useShareTransfer(props.token, lifecycle.signal)
let searchFinished: Promise<void> = Promise.resolve()
const shareRuns = useShareSTRMRun(props.token, lifecycle.signal, { scope: `bot/${props.kind}/${props.tmdbId}`, beforeLoad: () => searchFinished })
const generationStatus = shareRuns.statuses
const activeRunID = shareRuns.activeRunID
const stopping = shareRuns.stopping
const linkPending = ref<Record<string, boolean>>({})
const resolvedLinks = ref<Record<string, string[]>>({})
const linkErrors = ref<Record<string, string>>({})
const linkRequests = new Map<string, Promise<string[]>>()
let linkQueue: Promise<unknown> = Promise.resolve()
const busy = computed(() => searchBusy.value || shareRuns.preparing.value > 0 || Object.values(linkPending.value).some(Boolean))
const resources = computed(() => {
  const items = result.value?.items.filter(item => item.kind === 'resource') || []
  if (items.length) return items.map(item => ({ ...item, direct: '' }))
  return (result.value?.links.filter(is115Share) || []).map((link, index) => ({ id: `link:${index}:${link}`, title: `${props.title} · 资源 ${index + 1}`, kind: 'resource' as const, tmdbId: '', size: '', direct: link }))
})
const orderedResources = computed(() => {
  const positions = new Map(lockedResourceOrder.value.map((id, index) => [id, index]))
  return [...resources.value].sort((a, b) => {
    const position = (positions.get(a.id) ?? Infinity) - (positions.get(b.id) ?? Infinity)
    return position || Number(matchesCurrent(b)) - Number(matchesCurrent(a))
  })
})
function lockResourceOrder() {
  // Append later batches once the user interacts, keeping actions in place.
  if (searchBusy.value && !lockedResourceOrder.value.length) lockedResourceOrder.value = orderedResources.value.map(item => item.id)
}
const filteredResources = computed(() => {
  const filter = query.value.trim().toLowerCase()
  return orderedResources.value.filter(item => `${item.title} ${item.size || ''} ${item.tmdbId || ''}`.toLowerCase().includes(filter))
})
function matchesCurrent(item: (typeof resources.value)[number]) {
  return item.tmdbId === props.tmdbId
}
function clearQuery() {
  query.value = ''
  dialog.value?.querySelector<HTMLInputElement>('input[type="search"]')?.focus({ preventScroll: true })
}
async function revealLinks(id: string) {
  await nextTick()
  const resource = Array.from(dialog.value?.querySelectorAll<HTMLElement>('[data-resource-id]') || []).find(element => element.dataset.resourceId === id)
  const links = resource?.querySelector<HTMLElement>('.bot-share-links')
  const body = dialog.value?.querySelector<HTMLElement>('.bot-body')
  if (links && body) {
    const target = links.getBoundingClientRect()
    const viewport = body.getBoundingClientRect()
    const top = target.top < viewport.top ? target.top - viewport.top : Math.max(0, Math.min(target.bottom - viewport.bottom, target.top - viewport.top))
    body.scrollBy({ top, behavior: window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth' })
  }
  links?.querySelector<HTMLAnchorElement>('a')?.focus({ preventScroll: true })
}
// 打开分享与 STRM 生成共用取链队列，避免同时点击导致 Bot 回复错配。
function loadResourceLinks(item: (typeof resources.value)[number]): Promise<string[]> {
  const cached = resolvedLinks.value[item.id]
  if (cached) return Promise.resolve(cached)
  const pending = linkRequests.get(item.id)
  if (pending) return pending
  linkPending.value[item.id] = true
  const task = linkQueue.then(async () => {
    await searchFinished
    lifecycle.signal.throwIfAborted()
    const selection = item.direct ? { links: [item.direct] } : await telegramUserRequest<BotSearchResult>(props.token, 'select', lifecycle.signal, { id: item.id })
    lifecycle.signal.throwIfAborted()
    const links = [...new Set(selection.links.map(normalize115Share).filter(Boolean))]
    if (!links.length) throw new Error('该资源没有返回可打开的 115 分享链接')
    resolvedLinks.value[item.id] = links
    return links
  }).catch(e => { if (!lifecycle.signal.aborted) showError(e); throw e }).finally(() => { delete linkPending.value[item.id]; linkRequests.delete(item.id) })
  linkRequests.set(item.id, task)
  linkQueue = task.catch(() => {})
  return task
}
async function openResource(item: (typeof resources.value)[number]) {
  if (linkPending.value[item.id]) return
  if ((resolvedLinks.value[item.id]?.length || 0) > 1) { await revealLinks(item.id); return }
  const trigger = document.activeElement as HTMLElement | null
  const returnFocus = trigger?.dataset.botAction === 'open'
  linkErrors.value[item.id] = ''
  // 在点击事件中预开窗口，避免异步取链完成后被浏览器拦截。
  const tab = window.open('about:blank', '_blank')
  if (tab) { tab.opener = null; tab.document.title = '正在获取 115 分享链接…' }
  try {
    const links = await loadResourceLinks(item)
    if (links.length === 1 && tab && !tab.closed) tab.location.replace(links[0]!)
    else {
      tab?.close()
      if (links.length > 1) await revealLinks(item.id)
      else linkErrors.value[item.id] = '浏览器未打开新窗口，请再次点击“打开分享”。'
    }
  } catch (e) {
    tab?.close()
    if (!lifecycle.signal.aborted) linkErrors.value[item.id] = showError(e)
  } finally {
    await nextTick()
    if (returnFocus && dialog.value?.open && (document.activeElement === document.body || document.activeElement === dialog.value)) {
      const resource = Array.from(dialog.value.querySelectorAll<HTMLElement>('[data-resource-id]')).find(element => element.dataset.resourceId === item.id)
      resource?.querySelector<HTMLElement>('[data-bot-action="open"]')?.focus({ preventScroll: true })
    }
  }
}
function shareResource(item: (typeof resources.value)[number]): ShareSTRMResource {
  const identity = item.direct ? `bot/${props.kind}/${props.tmdbId}/direct/${normalize115Share(item.direct)}` : `bot/${props.kind}/${props.tmdbId}/item/${item.id}`
  return {
    id: item.id,
    identity,
    description: ['Bot', item.title || props.title, item.size && !item.title.includes(item.size) ? item.size : ''].filter(Boolean).join(' · '),
    load: async () => {
      return (await loadResourceLinks(item)).map(url => ({ url }))
    },
  }
}
const nextPage = computed(() => result.value?.items.find(item => item.kind === 'page' && item.title.includes('下一页')))
async function request(id?: string, refresh = false) {
  if (busy.value || retrySeconds.value > 0) return
  lockedResourceOrder.value = []
  if (refresh) { resolvedLinks.value = {}; linkErrors.value = {} }
  let finishSearch!: () => void
  searchFinished = new Promise<void>(resolve => { finishSearch = resolve })
  searchBusy.value = true; loadingMore.value = !!id; error.value = ''; searchStage.value = 'waiting'; queuePosition.value = 0; retryAt.value = 0
  try {
    if (id) {
      const data = await telegramUserRequest<BotSearchResult>(props.token, 'select', lifecycle.signal, { id })
      if (!lifecycle.signal.aborted) result.value = data
    } else {
      await telegramUserSearchStream(props.token, lifecycle.signal, { kind: props.kind, tmdbId: props.tmdbId, ...(refresh ? { refresh: true } : {}) }, event => {
        if (lifecycle.signal.aborted) return
        result.value = event.result
        if (!event.complete) searchStage.value = 'collecting'
      }, progress => { if (!lifecycle.signal.aborted) { searchStage.value = progress.stage; queuePosition.value = progress.position || 0 } })
    }
  } catch (e) { if (!lifecycle.signal.aborted) error.value = showError(e) }
  finally { searchBusy.value = false; loadingMore.value = false; searchStage.value = 'waiting'; finishSearch() }
  if (!lifecycle.signal.aborted) await shareRuns.restore(resources.value.map(shareResource))
}
function stopRun() { void shareRuns.stop() }
function shareSTRM(item: (typeof resources.value)[number]) { void shareRuns.submit(shareResource(item)) }
onMounted(async () => {
  countdown = setInterval(() => { clockNow.value = Date.now() }, 1000)
  try { state.value = await telegramUserRequest<TelegramUserStatus>(props.token, 'config', lifecycle.signal) }
  catch (e) { if (!lifecycle.signal.aborted) error.value = e instanceof Error ? e.message : '配置读取失败' }
  finally { checking.value = false }
  if (!lifecycle.signal.aborted && state.value?.botConfigured && state.value.hasSession) await request()
})
onBeforeUnmount(() => {
  clearInterval(countdown); lifecycle.abort()
})
</script>
<template>
  <Teleport to="body">
    <BottomSheetDialog ref="sheetDialog" :style="themeColors" aria-labelledby="bot-search-title" aria-describedby="bot-work-title" class="bot-dialog media-search-dialog" @close="emit('close')" v-slot="{ close, expanded, toggleExpanded }">
      <div class="bot-layout">
        <header class="bot-header" data-sheet-drag>
          <div class="bot-brand"><img :src="telegramLogo" alt="" width="36" height="36" /></div>
          <div class="bot-heading">
            <h2 id="bot-search-title">Telegram 资源搜索</h2>
            <p id="bot-work-title" :title="title">{{ title }}<span v-if="state?.bot" class="bot-identity">@{{ state.bot }}</span></p>
          </div>
          <BottomSheetExpandButton :expanded="expanded" @click="toggleExpanded" />
          <button autofocus type="button" aria-label="关闭资源搜索" class="bot-icon-button" @click="close()">
            <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="m6 6 12 12M18 6 6 18" /></svg>
          </button>
        </header>

        <div class="bot-toolbar">
          <label class="bot-search-field">
            <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><circle cx="10.5" cy="10.5" r="6.5" /><path d="m16 16 4 4" /></svg>
            <span class="sr-only">筛选当前结果</span>
            <input v-model="query" type="search" placeholder="筛选资源名称、大小或 TMDB ID" :disabled="!resources.length" />
          </label>
          <div class="bot-tools">
            <button v-if="resources.length" type="button" class="bot-tool-button" :disabled="!activeRunID || stopping" title="停止本窗口已提交的 STRM 批次" @click="stopRun">{{ stopping ? '停止中…' : '停止批次' }}</button>
            <button type="button" :disabled="!state?.botConfigured || !state.hasSession || busy || checking || retrySeconds > 0" class="bot-tool-button" @click="request(undefined, true)">
              <svg aria-hidden="true" :class="{ 'bot-spinning': searchBusy }" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M20 7v5h-5M4 17v-5h5M6.2 6.2A8 8 0 0 1 20 12M4 12a8 8 0 0 0 13.8 5.8" /></svg>
              刷新搜索
            </button>
            <RouterLink to="/resources/telegram" class="bot-tool-button" @click="close()">
              <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M4 7h16M4 17h16" /><circle cx="9" cy="7" r="3" fill="var(--bot-container)" /><circle cx="15" cy="17" r="3" fill="var(--bot-container)" /></svg>
              搜索配置
            </RouterLink>
          </div>
        </div>

        <div class="bot-body" data-auto-scrollbar>
          <p v-if="checking" role="status" class="bot-notice bot-info">读取 Telegram 登录状态…</p>
          <div v-else-if="!state?.botConfigured || !state.hasSession" class="bot-setup">
            <h3>{{ state?.hasSession ? '先配置资源 Bot' : '登录 Telegram 后搜索资源' }}</h3>
            <p>{{ state?.hasSession ? '选择已获得使用权限的资源 Bot。' : '请使用已获资源 Bot 认证的 Telegram 用户账号。' }}</p>
            <RouterLink :to="state?.hasSession ? '/resources/telegram' : '/telegram/user'" class="bot-button bot-primary-button" @click="close()">{{ state?.hasSession ? '配置资源 Bot' : '配置并登录 Telegram' }}</RouterLink>
          </div>

          <div v-if="searchBusy" role="status" class="bot-notice bot-info">
            <template v-if="loadingMore"><strong>正在加载更多资源…</strong><span>已展示的结果仍可查看，等待 Bot 返回后续资源。</span></template>
            <template v-else-if="searchStage === 'queued'"><strong>搜索排队中<span v-if="queuePosition">，第 {{ queuePosition }} 位</span></strong><span>尚未发送查询，关闭窗口可取消排队。</span></template>
            <template v-else-if="searchStage === 'collecting'"><strong>已收到首批结果，继续收集回复…</strong><span>关闭窗口后继续收尾并缓存，重新打开可查看。</span></template>
            <template v-else><strong>正在等待 Bot 回复…</strong><span>单次查询最多等待 45 秒，已开始的查询会在后台收尾。</span></template>
          </div>
          <p v-if="error" role="alert" class="bot-notice bot-error">{{ error }}</p>
          <p v-if="retryAt" role="status" class="bot-notice bot-warning">{{ retrySeconds > 0 ? '正在隔离迟到回复，' + retrySeconds + ' 秒后可重试。' : '等待时间已结束，可以重新搜索。' }}</p>

          <template v-if="result">
            <p v-if="result.partial" role="status" class="bot-notice bot-warning">{{ result.warning || '当前为部分结果，稍后可刷新补充。' }}</p>
            <div class="bot-results-heading">
              <div class="bot-results-title">
                <h3>115 资源</h3>
                <span role="status">{{ query.trim() ? '显示 ' + filteredResources.length + ' / ' + resources.length + ' 个资源' : resources.length + ' 个资源' }}</span>
              </div>
              <div v-if="resources.length" class="bot-results-directory">
                <ShareTransferDirectory :transfer="transfers" @settings="close()" />
              </div>
            </div>
            <div v-if="result.remaining !== undefined || (result.cached && !searchBusy)" class="bot-search-meta">
              <span v-if="result.remaining !== undefined">本月剩余 {{ result.remaining }} 次{{ result.cached ? '（查询时）' : '' }}</span>
              <span v-if="result.cached && !searchBusy" class="bot-cache-status">
                <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M20 7v5h-5M4 17v-5h5M6.2 6.2A8 8 0 0 1 20 12M4 12a8 8 0 0 0 13.8 5.8" /></svg>
                已复用缓存，未发送 Bot 查询
              </span>
            </div>
            <div v-if="!resources.length && result.empty && !searchBusy" role="status" class="bot-empty">
              <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"><circle cx="10.5" cy="10.5" r="6.5" /><path d="m16 16 4 4M8 10.5h5" /></svg>
              <p>Bot 暂未找到该影视的资源</p>
              <span>可以稍后刷新搜索</span>
            </div>
            <div v-else-if="resources.length && !filteredResources.length" role="status" class="bot-empty">
              <p>没有符合筛选条件的资源</p>
              <button type="button" class="bot-text-button" @click="clearQuery">清除筛选</button>
            </div>

            <ul v-if="filteredResources.length" aria-label="Bot 资源列表" class="bot-resource-list" @pointerenter="lockResourceOrder" @focusin="lockResourceOrder">
              <li v-for="item in filteredResources" :key="item.id" :data-resource-id="item.id" class="bot-resource">
                <div class="bot-resource-main">
                  <div class="bot-resource-info">
                    <h3>{{ item.title }}</h3>
                    <div class="bot-resource-meta">
                      <span v-if="matchesCurrent(item)" class="bot-badge bot-info" data-current-match>
                        <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="m5 12 4 4L19 6" /></svg>
                        匹配当前条目
                      </span>
                      <span v-else-if="item.tmdbId" class="bot-badge bot-neutral">相关资源</span>
                      <span v-else class="bot-badge bot-neutral">未标注 TMDB</span>
                      <span v-if="item.size">大小 {{ item.size }}</span>
                      <span v-if="item.tmdbId">TMDB {{ item.tmdbId }}</span>
                      <a v-if="(resolvedLinks[item.id]?.length || 0) === 1 || item.direct" :href="resolvedLinks[item.id]?.[0] || normalize115Share(item.direct)" target="_blank" rel="noopener noreferrer" data-bot-action="open" class="bot-open-link">打开分享<svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><path d="M14 4h6v6M20 4 10 14M10 4H4v16h16v-6" /></svg></a>
                      <button v-else type="button" data-bot-action="open" :disabled="!!linkPending[item.id] || retrySeconds > 0" class="bot-open-link" @click="openResource(item)">{{ linkPending[item.id] ? '获取链接…' : (resolvedLinks[item.id]?.length || 0) > 1 ? '选择分享' : '打开分享' }}<svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><path d="M14 4h6v6M20 4 10 14M10 4H4v16h16v-6" /></svg></button>
                    </div>
                  </div>
                  <div class="bot-actions">
                    <ShareTransferButton :transfer="transfers" :resource="{ load: shareResource(item).load }" :disabled="retrySeconds > 0" />
                    <button type="button" data-bot-action="strm" :disabled="shareRuns.pending.value[item.id] || generationStatus[item.id]?.success || retrySeconds > 0" :aria-busy="!!shareRuns.pending.value[item.id]" :title="generationStatus[item.id]?.message" class="bot-button bot-primary-button" @click="shareSTRM(item)">
                      <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M14 3H6a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9Zm0 0v6h6" /><path d="m10 12 5 3-5 3Z" /></svg>
                      <span class="resource-strm-label">{{ shareRuns.pending.value[item.id] ? '处理中…' : generationStatus[item.id]?.success ? '已生成' : '分享 STRM' }}</span>
                    </button>
                  </div>
                </div>
                <p v-if="linkErrors[item.id]" role="status" class="bot-notice bot-warning">{{ linkErrors[item.id] }}</p>
                <div v-if="(resolvedLinks[item.id]?.length || 0) > 1" class="bot-share-links">
                  <p>该资源包含 {{ resolvedLinks[item.id]?.length }} 个分享，请选择打开。</p>
                  <div>
                    <a v-for="(link, index) in resolvedLinks[item.id]" :key="link" :href="link" target="_blank" rel="noopener noreferrer" class="bot-button bot-outlined-button">
                      <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M14 4h6v6M20 4 10 14M10 4H4v16h16v-6" /></svg>
                      打开分享 {{ index + 1 }}
                    </a>
                  </div>
                </div>
              </li>
            </ul>

            <div v-if="nextPage" class="bot-list-end">
              <button type="button" :disabled="busy || retrySeconds > 0" class="bot-button bot-outlined-button" @click="request(nextPage.id)">{{ loadingMore ? '正在加载更多…' : '加载更多资源' }}</button>
            </div>
            <p v-else-if="result.allLoaded && resources.length && !searchBusy" role="status" class="bot-all-loaded">已加载全部资源</p>
            <details v-if="result.text" :open="!resources.length" class="bot-raw-reply">
              <summary><svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="m9 5 7 7-7 7" /></svg>Bot 原始回复</summary>
              <p>{{ result.text }}</p>
            </details>
          </template>
        </div>
        <footer class="search-log-footer"><span v-if="state?.botConfigured && state.hasSession">结果缓存 24 小时；刷新会重新查询 Bot 并追加结果。</span><RouterLink :to="{ path: '/logs', query: { module: '搜索', level: 'ALL' } }" @click="close()">查看日志</RouterLink></footer>
      </div>
    </BottomSheetDialog>
  </Teleport>
</template>

<style scoped>
.bot-open-link { display: inline-flex; align-items: center; gap: 4px; min-height: 28px; color: var(--bot-muted); font-size: var(--search-dialog-font-meta, 11px); }.bot-open-link svg { width: 13px; height: 13px; }.bot-open-link:hover { color: var(--bot-primary); text-decoration: underline; }.bot-open-link:disabled { opacity: .45; }.bot-open-link:focus-visible { outline: 2px solid var(--bot-primary); outline-offset: 2px; }
.bot-dialog {
  --bot-max-height: 90dvh;
  --bot-container: var(--search-dialog-container);
  --bot-card: var(--search-dialog-card);
  --bot-text: var(--search-dialog-text);
  --bot-muted: var(--search-dialog-muted);
  --bot-outline: var(--search-dialog-outline);
  --bot-primary: var(--search-dialog-primary);
  --bot-tonal: var(--search-dialog-tonal);
  --bot-on-tonal: var(--search-dialog-on-tonal);
  --bot-warning: #765500;
  --bot-warning-bg: #fff1cd;
  --bot-error: #a12b2b;
  --bot-error-bg: #ffe9e7;
  margin: auto;
  padding: 0;
  width: min(960px, calc(100% - 48px));
  max-width: none;
  max-height: var(--bot-max-height);
  border-radius: 24px;
  color: var(--bot-text);
  color-scheme: light;
  overflow: hidden;
}
.dark .bot-dialog {
  --bot-container: var(--search-dialog-container);
  --bot-card: var(--search-dialog-card);
  --bot-text: var(--search-dialog-text);
  --bot-muted: var(--search-dialog-muted);
  --bot-outline: var(--search-dialog-outline);
  --bot-primary: var(--search-dialog-primary);
  --bot-tonal: var(--search-dialog-tonal);
  --bot-on-tonal: var(--search-dialog-on-tonal);
  --bot-warning: #eed085;
  --bot-warning-bg: #42371e;
  --bot-error: #ffb4ab;
  --bot-error-bg: #502c2b;
  color-scheme: dark;
}
.bot-layout { display: flex; flex-direction: column; max-height: var(--bot-max-height); }
/* 对齐 TG 频道搜索的紧凑头部、轻胶囊搜索输入与同高工具按钮。 */
.bot-header { display: flex; flex-shrink: 0; align-items: center; gap: 12px; padding: 16px 24px 10px; }
.bot-brand { display: grid; place-items: center; flex-shrink: 0; width: 40px; height: 40px; border-radius: 12px; background: var(--bot-card); }
.bot-brand img { width: 26px; height: 26px; object-fit: contain; }
.bot-heading { flex: 1; min-width: 0; }
.bot-heading h2 { margin: 0; font-size: 18px; line-height: 24px; font-weight: 650; }
.bot-heading p { margin: 2px 0 0; color: var(--bot-muted); font-size: 12px; line-height: 18px; overflow-wrap: anywhere; }
.bot-identity { display: inline-block; margin-left: 8px; font-size: 12px; }
.bot-icon-button { display: grid; place-items: center; flex-shrink: 0; width: 36px; height: 36px; border: 0; border-radius: 50%; background: transparent; color: var(--bot-muted); }
.bot-icon-button svg { width: 20px; height: 20px; }
.bot-toolbar { display: flex; flex-shrink: 0; align-items: center; gap: 8px; padding: 0 24px 12px; }
.bot-search-field { display: flex; align-items: center; flex: 1; min-width: 0; gap: 8px; min-height: 38px; padding: 0 14px; border: 0; border-radius: 999px; color: var(--bot-muted); transition: background-color .15s ease; }
.bot-search-field:focus-within { outline: 2px solid var(--bot-primary); outline-offset: 1px; }
.bot-search-field svg { width: 15px; height: 15px; flex-shrink: 0; }
.bot-search-field input { width: 100%; min-width: 0; padding: 8px 0; border: 0; outline: none; background: transparent; color: var(--bot-text); font-size: 13px; line-height: 20px; }
.bot-search-field input::placeholder { color: var(--bot-muted); opacity: 1; }
.bot-tools { display: flex; align-items: center; gap: 6px; flex-shrink: 0; }
.bot-tool-button { display: inline-flex; align-items: center; justify-content: center; gap: 6px; min-height: 38px; padding: 0 13px; border: 0; border-radius: 999px; background: var(--search-dialog-secondary-background); color: var(--bot-text); font-size: 12px; font-weight: 500; text-decoration: none; white-space: nowrap; transition: background-color .15s ease; }
.bot-tool-button svg { width: 15px; height: 15px; }
.bot-body { min-height: 0; padding: 0 24px 20px; overflow-y: auto; overscroll-behavior: contain; scrollbar-gutter: stable; }
.bot-results-heading { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 12px; margin-bottom: 6px; }
.bot-results-title { display: flex; flex-wrap: wrap; align-items: baseline; gap: 4px 10px; min-width: 0; }
.bot-results-heading h3 { margin: 0; font-size: 13px; line-height: 20px; font-weight: 600; }
.bot-results-title span { color: var(--bot-muted); font-size: 12px; }
.bot-results-directory { margin-left: auto; min-width: 0; }
.bot-search-meta { display: flex; flex-wrap: wrap; gap: 6px 16px; margin-bottom: 10px; color: var(--bot-muted); font-size: var(--search-dialog-font-meta, 11px); line-height: 18px; }
.bot-cache-status { display: inline-flex; align-items: center; gap: 5px; }
.bot-cache-status svg { width: 14px; height: 14px; }
.bot-resource-list { display: grid; gap: 10px; margin: 0; padding: 0; list-style: none; }
.bot-resource { min-width: 0; padding: 15px 18px; border: 1px solid var(--search-dialog-card-border); border-radius: 16px; background: var(--bot-card); box-shadow: var(--search-dialog-card-shadow); transition: box-shadow .16s ease; }
@media (hover: hover) { .bot-resource:hover { box-shadow: var(--search-dialog-card-shadow-hover); } }
.bot-resource-main { display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: center; gap: 16px; }
.bot-resource-info { min-width: 0; }
.bot-resource-info h3 { margin: 0; font-size: 14px; line-height: 22px; font-weight: 600; overflow-wrap: anywhere; }
.bot-resource-meta { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 12px; margin-top: 8px; color: var(--bot-muted); font-size: var(--search-dialog-font-meta, 11px); line-height: 18px; overflow-wrap: anywhere; }
.bot-badge { display: inline-flex; align-items: center; gap: 4px; padding: 2px 8px; border: 0; border-radius: 7px; font-size: var(--search-dialog-font-meta, 11px); line-height: 18px; font-weight: 600; }
.bot-badge svg { width: 13px; height: 13px; flex-shrink: 0; }
.bot-neutral { background: var(--search-badge-neu-bg); color: var(--search-badge-neu-fg); }
.bot-actions { display: flex; align-items: center; gap: 8px; }
.bot-info { color: var(--search-badge-res-fg); background: var(--search-badge-res-bg); }
.bot-warning { color: var(--search-badge-warn-fg); background: var(--search-badge-warn-bg); }
.bot-error { color: var(--search-badge-err-fg); background: var(--search-badge-err-bg); }
.bot-notice { margin: 0 0 14px; padding: 12px 14px; border-radius: 12px; font-size: 12px; line-height: 22px; overflow-wrap: anywhere; }
.bot-notice.bot-info { border: 1px solid color-mix(in srgb, var(--bot-outline) 45%, transparent); background: var(--bot-card); color: var(--bot-text); }
.bot-notice strong { font-weight: 600; }
.bot-notice > span { display: block; font-size: var(--search-dialog-font-meta, 11px); }
.bot-resource .bot-notice { margin: 12px 0 0; }
.bot-text-button { min-height: 48px; padding: 10px 12px; border: 0; border-radius: 24px; background: transparent; color: var(--bot-primary); font-size: 12px; line-height: 20px; font-weight: 600; }
.bot-share-links { margin-top: 14px; padding-top: 14px; border-top: 1px solid var(--bot-outline); }
.bot-share-links p { margin: 0 0 8px; color: var(--bot-muted); font-size: 12px; line-height: 20px; }
.bot-share-links > div { display: flex; flex-wrap: wrap; gap: 8px; }
.bot-list-end { display: flex; justify-content: center; margin-top: 16px; }
.bot-all-loaded { margin: 18px 0 0; color: var(--bot-muted); text-align: center; font-size: var(--search-dialog-font-meta, 11px); line-height: 18px; }
.bot-raw-reply { margin-top: 16px; border-radius: 14px; background: color-mix(in srgb, var(--bot-card) 65%, transparent); color: var(--bot-muted); font-size: 12px; }
.bot-raw-reply summary { display: flex; align-items: center; gap: 8px; min-height: 48px; padding: 12px 14px; border-radius: inherit; list-style: none; cursor: pointer; }
.bot-raw-reply summary::-webkit-details-marker { display: none; }
.bot-raw-reply summary svg { width: 14px; height: 14px; flex-shrink: 0; }
.bot-raw-reply[open] summary svg { transform: rotate(90deg); }
.bot-raw-reply p { margin: 0; padding: 0 14px 14px; white-space: pre-wrap; overflow-wrap: anywhere; line-height: 22px; }
.bot-empty { display: flex; flex-direction: column; align-items: center; gap: 8px; padding: 32px 16px; color: var(--bot-muted); text-align: center; }
.bot-empty svg { width: 36px; height: 36px; margin-bottom: 8px; }
.bot-empty p { margin: 0; font-size: 14px; line-height: 22px; }
.bot-empty span { font-size: 12px; }
.bot-setup { padding: 20px; border-radius: 14px; background: var(--bot-card); }
.bot-setup h3 { margin: 0; font-size: 15px; font-weight: 600; }
.bot-setup p { margin: 10px 0 16px; color: var(--bot-muted); font-size: 13px; line-height: 22px; }
.bot-dialog button { cursor: pointer; }
.bot-dialog button:disabled { cursor: default; opacity: .45; }
.bot-dialog input:disabled { opacity: .6; }
.bot-dialog button:focus-visible, .bot-dialog a:focus-visible, .bot-dialog summary:focus-visible { outline: 2px solid var(--bot-primary); outline-offset: 3px; }
.bot-spinning { animation: bot-spin 1s linear infinite; }
@keyframes bot-spin { to { transform: rotate(360deg); } }
@media (hover: hover) {
  .bot-icon-button:hover, .bot-tool-button:hover:not(:disabled), .bot-text-button:hover:not(:disabled) { background: var(--search-dialog-secondary-hover); }
}
@media (max-width: 799px) {
  .bot-resource-main { grid-template-columns: minmax(0, 1fr); gap: 16px; }
}
@media (max-width: 639px) {
  .bot-layout { flex: 1; min-height: 0; max-height: none; }
  .bot-header { gap: 10px; padding: 4px var(--sheet-content-inset) 8px; }
  .bot-heading h2 { font-size: var(--sheet-font-title); line-height: 24px; }
  .bot-heading p { display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; overflow: hidden; }
  .bot-icon-button { width: var(--sheet-touch-size); height: var(--sheet-touch-size); }
  .bot-toolbar { flex-wrap: wrap; gap: 6px; padding: 0 var(--sheet-content-inset) 10px; }
  .bot-search-field { flex-basis: 100%; min-height: var(--sheet-touch-size); }
  .bot-search-field input { padding: 10px 0; font-size: var(--sheet-font-input); }
  .bot-tools { justify-content: flex-end; flex-wrap: wrap; width: 100%; gap: 4px; }
  .bot-tool-button { padding-inline: 10px; }
  .bot-tool-button, .bot-text-button, .bot-open-link, .bot-raw-reply summary { min-height: var(--sheet-touch-size); font-size: var(--sheet-font-body); line-height: var(--sheet-line-body); }
  .bot-body { padding: 0 var(--sheet-content-inset) var(--sheet-content-inset); font-size: var(--sheet-font-body); line-height: var(--sheet-line-body); scrollbar-gutter: auto; }
  .bot-results-heading h3, .bot-resource-info h3, .bot-notice, .bot-raw-reply, .bot-setup h3, .bot-setup p, .search-log-footer a { font-size: var(--sheet-font-body); line-height: var(--sheet-line-body); }
  .bot-results-directory { display: flex; justify-content: flex-end; width: 100%; margin-left: 0; }
  .bot-results-heading :deep(.transfer-directory > :is(button, a)) { display: inline-flex; align-items: center; min-height: var(--sheet-touch-size); font-size: var(--sheet-font-body); line-height: var(--sheet-line-body); }
  .bot-resource, .bot-setup { padding: var(--sheet-content-inset); }
  .bot-resource-main { gap: 12px; }
  .bot-notice { padding: var(--sheet-content-inset); }
  .bot-share-links { margin-top: 12px; padding-top: 12px; }
  .bot-raw-reply { border-radius: 12px; }
  .bot-raw-reply summary { padding: 12px var(--sheet-content-inset); }
  .bot-raw-reply p { padding: 0 var(--sheet-content-inset) 12px; }
  .bot-actions { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
@media (max-width: 359px) {
  .bot-actions { grid-template-columns: minmax(0, 1fr); }
}
@media (prefers-reduced-motion: reduce) {
  .bot-search-field, .bot-tool-button { transition: none; }
  .bot-spinning { animation: none; }
}
</style>
