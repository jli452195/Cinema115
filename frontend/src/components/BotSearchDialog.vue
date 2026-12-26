<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { RouterLink, useRouter } from 'vue-router'
import { IconCheck, IconChevronRight, IconCopy, IconDownload, IconExternalLink, IconFile, IconLoader2, IconRefresh, IconSearch, IconSettings, IconX } from '@tabler/icons-vue'
import BottomSheetDialog from './BottomSheetDialog.vue'
import SegmentedControl from './SegmentedControl.vue'
import ShareTransferDirectory from './ShareTransferDirectory.vue'
import ShareTransferButton from './ShareTransferButton.vue'
import ED2KFileList from './ED2KFileList.vue'
import ED2KBatchFooter from './ED2KBatchFooter.vue'
import { useBotShares } from '../composables/useBotShares'
import { useShareTransfer } from '../composables/useShareTransfer'
import { useTelegramED2KShare } from '../composables/useTelegramED2KShare'
import { useToast } from '../composables/useToast'
import type { MissingEpisodes } from '../types/seasonLibrary'
import {
  telegramUserRequest, telegramUserSearchStream, TelegramSearchError,
  type TelegramUserStatus, type BotSearchResult, type BotSearchProgress, type BotCallbackAction, type BotResolveResult,
} from '../types/telegramUser'
import { botActionComplete, botED2KFilesToTelegramRecords, botED2KIncomplete, botVersionsFromResult, mergeBotFiles, mergeBotPage, orderBotVersions } from '../utils/botSearch'
import telegramLogo from '../assets/telegram/telegram.svg'

const props = defineProps<{
  token: string; kind: 'movie' | 'tv'; tmdbId: string; title: string; themeColors?: Record<string, string>
  missingEpisodes?: MissingEpisodes; customNumbering?: boolean
}>()
const emit = defineEmits<{ close: [] }>()
const lifecycle = new AbortController()
const router = useRouter()
const toast = useToast()
const state = ref<TelegramUserStatus>()
const result = shallowRef<BotSearchResult>()
const checking = ref(true), searchBusy = ref(false), loadingMore = ref(false)
const error = ref(''), queuePosition = ref(0)
const searchStage = ref<BotSearchProgress['stage']>('waiting')
const retryAt = ref(0), clockNow = ref(Date.now())
const retrySeconds = computed(() => Math.max(0, Math.ceil((retryAt.value - clockNow.value) / 1000)))
let countdown: ReturnType<typeof setInterval> | undefined
let searchFinished: Promise<void> = Promise.resolve()
function showError(e: unknown) {
  if (e instanceof TelegramSearchError && e.retryAt) {
    const deadline = Date.parse(e.retryAt)
    if (Number.isFinite(deadline)) { retryAt.value = deadline; clockNow.value = Date.now() }
  }
  return e instanceof Error ? e.message : '请求失败，请稍后重试'
}
function navigateTo(route: string) {
  emit('close')
  void router.push(route)
}

const queries = ref({ '115': '', ed2k: '' })
const lockedOrder = ref<string[]>([])
const versions = computed(() => result.value ? botVersionsFromResult(result.value, props.title) : [])
const resources = computed(() => orderBotVersions(versions.value, props.tmdbId, lockedOrder.value))
function lockOrder() {
  if (searchBusy.value) lockedOrder.value = resources.value.map(version => version.id)
}
const transfers = useShareTransfer(props.token, lifecycle.signal)
const shares = useBotShares({
  token: props.token, scope: 'bot/' + props.kind + '/' + props.tmdbId, signal: lifecycle.signal,
  versions: resources, query: () => queries.value['115'], beforeLoad: () => searchFinished, showError,
})
const { cards: visibleCards, selected, pending, runs } = shares
const { statuses, pending: generating, activeRunID, stopping } = runs
const nextPage = computed(() => result.value?.items?.find(item => item.kind === 'page' && item.title.includes('下一页')))

const ed2kList = ref<InstanceType<typeof ED2KFileList>>()
const batch = computed(() => ed2kList.value?.batchBar)
const ed2kShare = useTelegramED2KShare(props.token, lifecycle.signal, () => !!batch.value?.actionsBusy, () => navigateTo('/115/ed2k-share'))
const exporting = ref('')
const obtained = ref(new Set<string>())
const exportAction = computed(() => result.value?.ed2kExport)
const actions = computed(() => result.value?.ed2kActions || [])
const expired = computed(() => exportAction.value?.expired || actions.value.some(action => action.expired))
const files = computed(() => botED2KFilesToTelegramRecords(result.value?.ed2kFiles || [], props.title))
const hasED2K = computed(() => !!(exportAction.value || actions.value.length || files.value.length))
const tabChoice = ref<'115' | 'ed2k'>()
const tab = computed(() => !hasED2K.value ? '115' : tabChoice.value || (resources.value.length ? '115' : 'ed2k'))
const tabs = computed(() => [
  { value: '115' as const, label: '115 资源', count: resources.value.length },
  { value: 'ed2k' as const, label: 'ED2K', count: Math.max(files.value.length, exportAction.value?.count || 0, actions.value.length) },
])
// 自定义剧集组没有可靠映射，明确标注为其他作品的文件也不能用于当前剧集补缺。
const canFill = computed(() => props.kind === 'tv' && !props.customNumbering && /^[1-9]\d*$/.test(props.tmdbId)
  && !result.value?.ed2kFiles?.some(file => file.tmdbId && file.tmdbId !== props.tmdbId))
const searchIncomplete = computed(() => !!result.value && botED2KIncomplete(result.value, obtained.value))
const closeDisabled = computed(() => ed2kShare.submitting.value || !!batch.value?.episodeFillApplying)
const busy = computed(() => searchBusy.value || shares.busy.value || !!exporting.value || !!batch.value?.busy)
const canRequest = computed(() => !busy.value && !retrySeconds.value)
async function resolveED2K(action: BotCallbackAction) {
  const current = result.value
  if (!current || !canRequest.value || action.expired || obtained.value.has(action.id)) return
  exporting.value = action.id
  try {
    const data = await telegramUserRequest<BotResolveResult>(props.token, 'resolve', lifecycle.signal, { id: action.id, kind: action.kind })
    if (lifecycle.signal.aborted) return
    result.value = { ...current, ed2kFiles: mergeBotFiles(current.ed2kFiles, data.files, data.ed2kFiles) }
    if (!botActionComplete(action, data)) {
      toast.warning(data.warning || (action.kind === 'ed2k_export'
        ? 'ED2K 导出不完整，可按需补取或重试导出'
        : '未获取完整的 ED2K 文件，可稍后重试'))
      return
    }
    obtained.value.add(action.id)
    toast.success('已获取 ED2K 文件，当前共 ' + files.value.length + ' 个文件')
    if (data.warning) toast.warning(data.warning)
  } catch (e) {
    if (lifecycle.signal.aborted) return
    if (e instanceof TelegramSearchError && e.code === 'expired') {
      const expiredAction = { ...action, expired: true }
      result.value = action.kind === 'ed2k_export' ? { ...current, ed2kExport: expiredAction }
        : { ...current, ed2kActions: actions.value.map(item => item.id === action.id ? expiredAction : item) }
    }
    toast.error(showError(e))
  } finally { exporting.value = '' }
}

async function request(id?: string, refresh = false) {
  if (!canRequest.value) return
  if (id) lockedOrder.value = resources.value.map(version => version.id)
  else {
    lockedOrder.value = []
    if (refresh) {
      shares.reset()
      obtained.value.clear()
      tabChoice.value = undefined
    }
  }
  let finishSearch!: () => void
  searchFinished = new Promise<void>(resolve => { finishSearch = resolve })
  searchBusy.value = true
  loadingMore.value = !!id
  error.value = ''
  searchStage.value = 'waiting'
  queuePosition.value = 0
  try {
    if (id && result.value) {
      const data = await telegramUserRequest<BotSearchResult>(props.token, 'select', lifecycle.signal, { id })
      if (!lifecycle.signal.aborted) result.value = mergeBotPage(result.value, data)
    } else {
      await telegramUserSearchStream(props.token, lifecycle.signal, { kind: props.kind, tmdbId: props.tmdbId, ...(refresh ? { refresh: true } : {}) }, event => {
        if (lifecycle.signal.aborted) return
        result.value = event.result
        if (!event.complete) searchStage.value = 'collecting'
      }, progress => { searchStage.value = progress.stage; queuePosition.value = progress.position || 0 })
    }
  } catch (e) {
    if (!lifecycle.signal.aborted) error.value = showError(e)
  } finally {
    searchBusy.value = false
    loadingMore.value = false
    finishSearch()
  }
  if (!lifecycle.signal.aborted) await shares.restore()
}

onMounted(async () => {
  countdown = setInterval(() => { clockNow.value = Date.now() }, 1000)
  try { state.value = await telegramUserRequest<TelegramUserStatus>(props.token, 'config', lifecycle.signal) }
  catch (e) { if (!lifecycle.signal.aborted) error.value = showError(e) }
  finally { checking.value = false }
  if (!lifecycle.signal.aborted && state.value?.botConfigured && state.value.hasSession) await request()
})
onBeforeUnmount(() => { clearInterval(countdown); lifecycle.abort() })
</script>

<template>
  <Teleport to="body">
    <BottomSheetDialog :style="themeColors" aria-labelledby="bot-search-title" aria-describedby="bot-work-title"
      class="bot-dialog media-search-dialog" :close-disabled="closeDisabled" @close="emit('close')" v-slot="{ close }">
      <div class="bot-layout">
        <header class="bot-header" data-sheet-drag>
          <img :src="telegramLogo" alt="" width="30" height="30" />
          <div class="bot-heading">
            <h2 id="bot-search-title">Telegram 资源搜索</h2>
            <p id="bot-work-title"><span :title="title">{{ title }}</span><span v-if="state?.bot">@{{ state.bot.replace(/^@/, '') }}</span></p>
          </div>
          <button type="button" class="bot-icon" aria-label="刷新搜索" title="刷新搜索" :disabled="!state?.botConfigured || !state.hasSession || !canRequest" @click="request(undefined, true)">
            <IconRefresh :size="19" :class="{ spinning: searchBusy }" aria-hidden="true" />
          </button>
          <button autofocus type="button" aria-label="关闭资源搜索" class="bot-icon" :disabled="closeDisabled" @click="close()"><IconX :size="21" aria-hidden="true" /></button>
        </header>
        <div class="bot-body" data-auto-scrollbar>
          <p v-if="checking" role="status" class="notice">读取 Telegram 登录状态…</p>
          <div v-else-if="state && (!state.botConfigured || !state.hasSession)" class="empty">
            <p>{{ state.hasSession ? '先配置资源 Bot' : '登录 Telegram 后搜索资源' }}</p>
            <RouterLink :to="state.hasSession ? '/resources/telegram' : '/telegram/user'" class="bot-button bot-primary-button" @click="close()">{{ state.hasSession ? '配置资源 Bot' : '配置并登录 Telegram' }}</RouterLink>
          </div>
          <p v-if="searchBusy && !loadingMore" role="status" class="notice">
            <template v-if="searchStage === 'queued'">搜索排队中<span v-if="queuePosition">，第 {{ queuePosition }} 位</span></template>
            <template v-else-if="searchStage === 'collecting'">正在收集后续回复，关闭窗口后仍会缓存结果</template>
            <template v-else>正在等待 Bot 回复…</template>
          </p>
          <p v-if="error" role="alert" class="notice error">{{ error }}</p>
          <p v-if="retrySeconds" role="status" class="notice warning">正在隔离迟到回复，{{ retrySeconds }} 秒后可重试。</p>
          <template v-if="result">
            <p v-if="result.partial" role="status" class="notice warning">{{ result.warning || '当前为部分结果，稍后可刷新补充。' }}</p>
            <div v-if="hasED2K" class="bot-tabs">
              <SegmentedControl :model-value="tab" :options="tabs" label="资源类型" appearance="underline" density="compact" @update:model-value="tabChoice = $event" />
            </div>
            <label v-if="tab === '115' ? resources.length : files.length" class="bot-search-field">
              <IconSearch :size="17" aria-hidden="true" />
              <input v-model="queries[tab]" type="search" aria-label="筛选当前结果" :placeholder="tab === '115' ? '作品、规格、画质、大小或 TMDB ID' : '筛选文件名、季集或规格'" />
            </label>

            <section v-show="tab === '115'" aria-label="115 资源">
              <div v-if="resources.length" class="bot-tools">
                <span role="status">{{ queries['115'].trim() ? visibleCards.length + ' / ' : '' }}{{ resources.length }} 个版本</span>
                <button v-if="activeRunID" type="button" title="停止本窗口已提交的 STRM 批次" :disabled="stopping" @click="runs.stop()">{{ stopping ? '停止中…' : '停止批次' }}</button>
                <ShareTransferDirectory :transfer="transfers" @settings="close()" />
              </div>
              <div v-if="!visibleCards.length && !searchBusy" role="status" class="empty">
                <p>{{ resources.length ? '没有符合筛选条件的资源' : '暂未找到 115 资源' }}</p>
                <button v-if="resources.length" type="button" @click="queries['115'] = ''">清除筛选</button>
              </div>
              <ul v-if="visibleCards.length" aria-label="Bot 资源列表" class="bot-resource-list" @pointerenter="lockOrder" @focusin="lockOrder" @pointerdown="lockOrder">
                <li v-for="{ version, choices, active, single, all, heading, quality, details, size } in visibleCards" :key="version.id" :data-resource-id="version.id" class="bot-resource">
                  <div class="bot-info">
                    <div class="bot-title">
                      <h3>{{ heading }}</h3>
                      <span v-if="version.tmdbId === tmdbId" data-current-match class="match" :title="'TMDB ' + tmdbId"><IconCheck :size="13" aria-hidden="true" />当前影视</span>
                      <span v-else-if="version.tmdbId">TMDB {{ version.tmdbId }}</span>
                    </div>
                    <div v-if="quality || details.length || size" class="bot-meta">
                      <strong v-if="quality">{{ quality }}</strong>
                      <span v-for="detail in details" :key="detail">{{ detail }}</span>
                      <span v-if="size" class="bot-size">{{ size }}</span>
                    </div>
                  </div>
                  <div v-if="all" class="bot-choices">
                    <SegmentedControl :model-value="active.id" :options="choices" label="选择分享链接" appearance="choices" @update:model-value="selected.set(version.id, $event)" />
                    <button type="button" class="all-links" :disabled="generating[all.id] || statuses[all.id]?.success || !!exporting || retrySeconds > 0" :title="statuses[all.id]?.message" @click="runs.submit(all)">
                      <IconLoader2 v-if="generating[all.id]" class="spinning" :size="15" aria-hidden="true" />
                      {{ generating[all.id] ? '处理中…' : statuses[all.id]?.success ? '全部已生成' : '全部 ' + choices.length + ' 个链接生成 STRM' }}
                    </button>
                  </div>
                  <div class="bot-actions">
                    <button type="button" class="bot-icon" title="复制 115 分享链接" aria-label="复制 115 分享链接" :disabled="!active.url && (pending.has(active.id) || !!exporting || retrySeconds > 0)" @click="shares.copy(active)">
                      <IconCopy :size="17" aria-hidden="true" />
                    </button>
                    <a v-if="active.url" :href="active.url" class="bot-icon" target="_blank" rel="noopener noreferrer" title="打开 115 分享" aria-label="打开 115 分享"><IconExternalLink :size="17" aria-hidden="true" /></a>
                    <button v-else type="button" class="bot-icon" title="打开 115 分享" aria-label="打开 115 分享" :disabled="pending.has(active.id) || !!exporting || retrySeconds > 0" @click="shares.open(active)">
                      <IconLoader2 v-if="pending.has(active.id)" class="spinning" :size="17" aria-hidden="true" />
                      <IconExternalLink v-else :size="17" aria-hidden="true" />
                    </button>
                    <ShareTransferButton :key="single.id" :transfer="transfers" :resource="single" :disabled="!active.url && (!!exporting || retrySeconds > 0)" />
                    <button type="button" class="bot-button bot-primary-button" data-bot-action="strm" :class="{ 'is-done': statuses[single.id]?.success }"
                      :disabled="generating[single.id] || statuses[single.id]?.success || (!active.url && (!!exporting || retrySeconds > 0))" :title="statuses[single.id]?.message" @click="runs.submit(single)">
                      <component :is="generating[single.id] ? IconLoader2 : statuses[single.id]?.success ? IconCheck : IconFile" :class="{ spinning: generating[single.id] }" aria-hidden="true" />
                      {{ generating[single.id] ? '处理中…' : statuses[single.id]?.success ? '已生成' : '分享 STRM' }}
                    </button>
                  </div>
                </li>
              </ul>
            </section>

            <section v-if="hasED2K" v-show="tab === 'ed2k'" aria-label="ED2K 资源">
              <div class="bot-export">
                <button v-if="exportAction" type="button" class="bot-button bot-primary-button" :disabled="!canRequest || exportAction.expired || obtained.has(exportAction.id)" :aria-busy="exporting === exportAction.id" @click="resolveED2K(exportAction)">
                  <component :is="exporting === exportAction.id ? IconLoader2 : obtained.has(exportAction.id) ? IconCheck : IconDownload" :class="{ spinning: exporting === exportAction.id }" aria-hidden="true" />
                  {{ obtained.has(exportAction.id) ? '已导出全部 ED2K' : '导出全部 ED2K' }}{{ exportAction.count ? '（' + exportAction.count + ' 项）' : '' }}
                </button>
                <details v-if="actions.length" :open="!exportAction">
                  <summary><IconChevronRight :size="15" aria-hidden="true" />按需获取（{{ actions.length }} 项）</summary>
                  <div class="bot-items">
                    <button v-for="(item, index) in actions" :key="item.id" type="button" class="bot-button bot-outlined-button" :disabled="!canRequest || item.expired || obtained.has(item.id)" @click="resolveED2K(item)">
                      <IconLoader2 v-if="exporting === item.id" class="spinning" aria-hidden="true" />
                      <IconCheck v-else-if="obtained.has(item.id)" aria-hidden="true" />
                      {{ index + 1 }}. {{ item.label }}
                    </button>
                  </div>
                </details>
              </div>
              <p v-if="expired" role="status" class="notice warning">翻页后旧页按钮已失效，可刷新或使用已获取文件</p>
              <ED2KFileList v-if="files.length" :key="String(canFill)" ref="ed2kList" :files="files" :missing-episodes="canFill ? missingEpisodes : undefined"
                :query="queries.ed2k" :token="token" :signal="lifecycle.signal" :share="ed2kShare" :kind="canFill ? kind : undefined"
                :tmdb-id="tmdbId" :search-incomplete="searchIncomplete" @settings="close()" @navigate="navigateTo" />
            </section>
            <div v-if="nextPage" class="list-end">
              <button type="button" class="bot-button bot-outlined-button" :disabled="!canRequest" @click="request(nextPage.id)">{{ loadingMore ? '正在加载…' : '下一页' }}</button>
            </div>
            <details v-if="result.text" class="bot-raw-reply" :open="!resources.length && !hasED2K && !result.empty">
              <summary><IconChevronRight :size="15" aria-hidden="true" />Bot 原始回复</summary>
              <p>{{ result.text }}</p>
            </details>
          </template>
          <footer class="bot-footer">
            <span v-if="result?.remaining !== undefined">本月剩余 {{ result.remaining }} 次{{ result.cached ? '（查询时）' : '' }}</span>
            <span v-if="result?.cached && !searchBusy">已复用缓存</span>
            <RouterLink to="/resources/telegram" @click="close()"><IconSettings :size="15" aria-hidden="true" />搜索配置</RouterLink>
            <RouterLink :to="{ path: '/logs', query: { module: '搜索', level: 'ALL' } }" @click="close()">查看日志<IconExternalLink :size="14" aria-hidden="true" /></RouterLink>
          </footer>
        </div>
        <div v-if="tab === 'ed2k' && (batch?.visible || ed2kShare.footerStatus.value)" class="bot-batch">
          <ED2KBatchFooter :ed2k-batch="batch" :ed2k-share="ed2kShare" @close="emit('close')" />
        </div>
      </div>
    </BottomSheetDialog>
  </Teleport>
</template>

<style scoped>
.bot-dialog { --muted: var(--search-dialog-muted); --link: var(--search-dialog-link); color: var(--search-dialog-text); }
@media (min-width: 640px) {
  .bot-dialog { margin: auto; padding: 0; width: min(960px, calc(100vw - 48px)); max-width: none; height: min(820px, 90dvh); max-height: 90dvh; border-radius: 24px; overflow: hidden; }
}
.bot-layout { display: flex; flex-direction: column; height: 100%; min-height: 0; }
.bot-header, .bot-heading p, .bot-tools, .bot-title, .bot-meta, .bot-actions, .bot-choices, .bot-export, .bot-items, .bot-footer { display: flex; align-items: center; gap: 8px; }
.bot-header { flex: none; padding: 14px 24px 10px; }
.bot-heading { flex: 1; min-width: 0; }
.bot-heading h2 { font-size: 17px; line-height: 22px; font-weight: 650; }
.bot-heading p { margin-top: 2px; font-size: 12px; line-height: 17px; color: var(--muted); }
.bot-heading span { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.bot-heading span + span { flex: none; max-width: 50%; }
.bot-icon { flex: none; display: grid; place-items: center; width: 36px; height: 36px; border-radius: 50%; color: var(--muted); }
.bot-body { flex: 1; min-height: 0; padding: 0 24px 18px; overflow-y: auto; overscroll-behavior: contain; scrollbar-gutter: stable; }
.bot-tabs { margin-bottom: 12px; border-bottom: 1px solid var(--search-dialog-card-border); }
.bot-tabs :deep(.segmented-control) { margin-bottom: -1px; }
.bot-search-field { display: flex; align-items: center; gap: 8px; min-height: 40px; margin: 2px 0 10px; padding: 0 13px; border-radius: 13px; color: var(--muted); }
.bot-search-field input { flex: 1; min-width: 0; height: 38px; background: transparent; border: 0; outline: none; color: var(--search-dialog-text); font-size: 13px; }
.bot-search-field input::placeholder { color: var(--muted); opacity: .85; }
.bot-tools, .bot-footer { flex-wrap: wrap; gap: 4px 12px; min-height: 32px; margin-bottom: 8px; color: var(--muted); font-size: 12px; }
.bot-tools > :last-child, .bot-footer a:first-of-type { margin-left: auto; }
.bot-footer { margin: 8px 0 0; }
.bot-footer a, .all-links, .match, summary { display: inline-flex; align-items: center; gap: 4px; }
.bot-footer a, .bot-tools button, .all-links, .empty button { color: var(--link); min-height: 32px; }
.bot-resource-list { display: grid; grid-template-columns: minmax(0, 1fr); gap: 10px; }
.bot-resource { display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: center; gap: 10px 16px; padding: 14px 16px; border-radius: 16px; background: var(--search-dialog-card); border: 1px solid var(--search-dialog-card-border); box-shadow: var(--search-dialog-card-shadow); }
.bot-info { overflow-wrap: anywhere; }
.bot-title, .bot-meta { flex-wrap: wrap; gap: 5px 10px; color: var(--muted); font-size: 12px; line-height: 18px; }
.bot-title h3 { color: var(--search-dialog-text); font-size: 14px; line-height: 22px; font-weight: 600; }
.match { color: var(--link); font-weight: 500; }
.bot-meta { margin-top: 6px; }
.bot-meta strong { padding: 2px 7px; border-radius: 6px; background: var(--search-badge-res-bg); color: var(--search-badge-res-fg); font-weight: 600; }
.bot-size { font-variant-numeric: tabular-nums; white-space: nowrap; }
.bot-actions { grid-column: 2; grid-row: 1; gap: 5px; }
.bot-actions .bot-button { width: 112px; white-space: nowrap; }
.bot-choices { grid-column: 1 / -1; flex-wrap: wrap; gap: 4px 12px; }
.all-links { margin-left: auto; font-size: 12px; font-weight: 600; }
.bot-export { flex-wrap: wrap; margin-bottom: 8px; }
.bot-export details[open] { flex: 1 0 100%; }
.bot-items { flex-wrap: wrap; gap: 2px 6px; max-height: 200px; overflow-y: auto; }
.list-end { margin: 14px auto; text-align: center; }
summary { cursor: pointer; list-style: none; min-height: 40px; color: var(--muted); font-size: 12px; }
summary::-webkit-details-marker { display: none; }
details[open] > summary svg { transform: rotate(90deg); }
.bot-raw-reply { margin-top: 12px; }
.bot-raw-reply p, .notice, .empty { color: var(--muted); font-size: 13px; line-height: 1.65; overflow-wrap: anywhere; }
.bot-raw-reply p { white-space: pre-wrap; }
.empty { text-align: center; padding: 40px 8px; }
.notice { margin: 8px 0; }
.warning { color: var(--search-badge-warn-fg); }
.error { color: var(--search-badge-err-fg); }
.bot-batch { display: grid; gap: 8px; flex: none; padding: 10px 24px; border-top: 1px solid var(--search-dialog-card-border); background: var(--search-dialog-container); }
button:disabled { opacity: .5; cursor: default; }
.bot-button.is-done:disabled { opacity: 1; color: var(--search-badge-ok-fg); --search-dialog-button-background: var(--search-badge-ok-bg); }
:is(button, a, summary):focus-visible { outline: 2px solid var(--search-dialog-primary); outline-offset: 2px; }
.spinning { animation: bot-spin 1s linear infinite; }
@keyframes bot-spin { to { transform: rotate(360deg); } }
@media (prefers-reduced-motion: reduce) { .spinning { animation: none; } }
@media (hover: hover) {
  .bot-icon:hover:not(:disabled) { background: var(--search-dialog-secondary-hover); color: var(--link); }
  .bot-resource:hover { box-shadow: var(--search-dialog-card-shadow-hover); }
  .all-links:hover:not(:disabled), .bot-footer a:hover { text-decoration: underline; }
}
@media (max-width: 799px) {
  .bot-resource { grid-template-columns: minmax(0, 1fr); }
  .bot-actions { grid-column: 1; grid-row: auto; }
  .bot-actions .bot-button, .bot-actions :deep(.transfer-action) { flex: 1; max-width: none; min-width: 0; }
  .bot-actions :deep(.resource-action-button), .bot-actions .bot-button { padding-inline: 5px; font-size: 13px; }
}
@media (max-width: 639px) {
  .bot-dialog.bottom-sheet-dialog[open] { width: 100%; }
  .bot-layout { flex: 1; height: auto; }
  .bot-header { gap: 5px; padding: 4px var(--sheet-content-inset) 8px; }
  .bot-header img { width: 26px; }
  .bot-heading h2 { font-size: 15px; line-height: 20px; }
  .bot-heading p { font-size: 11.5px; line-height: 16px; }
  .bot-body { padding: 0 var(--sheet-content-inset) var(--sheet-content-inset); scrollbar-gutter: auto; }
  .bot-search-field input { font-size: var(--sheet-font-input); }
  .bot-icon { width: 44px; height: 44px; }
  .bot-resource { padding: 12px; gap: 8px; }
  .bot-footer a, summary, .all-links { min-height: 44px; }
  .bot-batch { padding: 8px var(--sheet-content-inset); }
}
@media (max-width: 359px) {
  .bot-actions { gap: 2px; }
  .bot-actions .bot-icon { width: 36px; }
  .bot-actions :deep(.resource-action-button), .bot-actions .bot-button { gap: 2px; font-size: 12px; }
}
</style>
