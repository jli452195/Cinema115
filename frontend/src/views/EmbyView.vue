<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import ManagementLayout from '../components/ManagementLayout.vue'
import SegmentedControl from '../components/SegmentedControl.vue'
import LibraryPicker from '../components/LibraryPicker.vue'
import { missingLibraryIds, type MediaLibraryItem } from '../utils/mediaLibraries'
import SelectMenu from '../components/SelectMenu.vue'
import SettingSwitch from '../components/SettingSwitch.vue'
import { copyText } from '../utils/clipboard'
import { embyRequest, type EmbyConfig, type EmbyStatus, type EmbySyncSettings } from '../types/emby'
import { invalidateEmbyMissingCache, observeEmbyMissingSync } from '../composables/useEmbyMissingSession'
import '../styles/settingsHeader.css'
import '../styles/emby-library.css'

const props = defineProps<{ token: string }>()
const emit = defineEmits<{ logout: [] }>()
interface LibraryResult { libraries: MediaLibraryItem[]; server: { Id: string; ServerName: string; Version: string } }
const config = ref<EmbyConfig>()
const tabs = [{ value: 'sync', label: '同步与校准' }, { value: 'connection', label: '连接与 Webhook' }] as const
const tabBar = ref<HTMLElement>()
const tab = ref<(typeof tabs)[number]['value']>('sync')
const status = ref<EmbyStatus>()
const url = ref(''), apiKey = ref(''), selected = ref<string[]>([])
const libraries = ref<MediaLibraryItem[]>([]), libraryIdentity = ref('')
const libraryLoading = ref(false), loading = ref(true), busy = ref(''), refreshing = ref(false)
const loadError = ref(''), libraryError = ref(''), pollingError = ref('')
const connectionError = ref(''), connectionNotice = ref(''), syncError = ref(''), syncNotice = ref('')
const webhookError = ref(''), webhookNotice = ref(''), connectionOpen = ref(false), revealWebhook = ref(false)
const syncSettings = ref<EmbySyncSettings>({ enabled: true, intervalDays: 7, time: '03:00' })
const syncSettingsError = ref(''), syncSettingsNotice = ref('')
const syncSettingsForm = ref<HTMLFormElement>()
const syncIntervalOptions = [1, 3, 7, 14, 30].map(value => ({ value, label: value === 1 ? '每天' : `每 ${value} 天` }))
const syncAccepted = ref(false)
const connectionForm = ref<HTMLFormElement>(), webhookForm = ref<HTMLFormElement>()
const webhookDetails = ref<HTMLDetailsElement>()
const lifecycle = new AbortController()
let timer: number | undefined
let statusRequest: Promise<void> | undefined
const logsRoute = { path: '/logs', query: { module: 'Emby', level: 'ALL' } }
const webhookBase = ref(window.location.port === '5173' ? `${window.location.protocol}//${window.location.hostname}:3002` : window.location.origin)
function normalizeBase(value: string) { return value.trim().replace(/\/+$/, '') }
const identity = computed(() => `${normalizeBase(url.value)}\n${apiKey.value.trim()}`)
const urlChanged = computed(() => normalizeBase(url.value) !== config.value?.url)
const connectionDirty = computed(() => !!apiKey.value.trim() || urlChanged.value)
const scopeDirty = computed(() => [...selected.value].sort().join(',') !== [...(config.value?.libraryIds || [])].sort().join(','))
const dirty = computed(() => connectionDirty.value || scopeDirty.value)
const librariesCurrent = computed(() => !!libraryIdentity.value && libraryIdentity.value === identity.value)
const missingLibraries = computed(() => librariesCurrent.value ? missingLibraryIds(selected.value, libraries.value) : [])
const locked = computed(() => loading.value || !!busy.value || !config.value)
const connectionLocked = computed(() => locked.value || libraryLoading.value)
const canSave = computed(() => !connectionLocked.value && dirty.value && selected.value.length > 0 && !missingLibraries.value.length && (!urlChanged.value || librariesCurrent.value))
// 只复制已保存的地址，连接与 Webhook 的草稿独立。
const webhookURL = computed(() => config.value?.webhookBaseUrl && config.value.webhookPath ? `${config.value.webhookBaseUrl}${config.value.webhookPath}` : '')
const webhookInitial = webhookBase.value
const webhookDirty = computed(() => normalizeBase(webhookBase.value) !== (config.value?.webhookBaseUrl || webhookInitial))
const webhookCanSave = computed(() => !!webhookBase.value.trim() && (webhookDirty.value || !config.value?.webhookBaseUrl))
const syncSettingsDirty = computed(() => !!config.value && (
  syncSettings.value.enabled !== config.value.syncSettings.enabled ||
  syncSettings.value.intervalDays !== config.value.syncSettings.intervalDays ||
  syncSettings.value.time !== config.value.syncSettings.time
))
const webhookLoopback = computed(() => {
  try { return ['localhost', '127.0.0.1', '[::1]', '0.0.0.0', '[::]'].includes(new URL(webhookBase.value).hostname) }
  catch { return false }
})
const syncing = computed(() => syncAccepted.value || ['queued', 'running'].includes(status.value?.status || ''))
const metadataTotal = computed(() => (status.value?.metadataPending || 0) + (status.value?.metadataFailed || 0))
const notificationPending = computed(() => Math.max(0, (status.value?.pending || 0) - (status.value?.metadataPending || 0)))
const notificationFailed = computed(() => Math.max(0, (status.value?.failed || 0) - (status.value?.metadataFailed || 0)))
const stateLabel = computed(() => syncing.value ? '校准进行中' : !status.value ? '读取中' : status.value.status === 'failed' ? '校准失败' : status.value.syncedAt ? '完整索引已建立' : '等待首次全量同步')
const connectionLabel = computed(() => !config.value ? loadError.value ? '配置待重试' : '读取中' : !status.value ? '读取中' : pollingError.value ? '状态待刷新' : !config.value.configured ? '未配置' : status.value.connected ? '连接正常' : '连接异常')
const updatesLabel = computed(() => status.value ? ({ ready: '已就绪', building: '正在构建', failed: '构建失败', waiting: '等待全量同步' }[status.value.updatesStatus] || '状态待确认') : '读取中')
const syncDisabledReason = computed(() => !config.value?.configured ? '先连接 Emby 并保存同步范围。' : dirty.value ? '连接或同步范围有修改，请先保存。' : syncing.value ? '任务在后台运行，离开页面也会继续。' : '首次配置或范围变更后自动同步，也可随时手动校准。')
const nextSyncLabel = computed(() => {
  if (!config.value || !status.value) return '读取中'
  if (!config.value.configured) return '保存连接与范围后生效'
  if (!config.value.syncSettings.enabled) return '已关闭定时校准'
  if (syncing.value) return '本次完成后更新计划'
  return status.value.nextSyncAt ? beijingTime(status.value.nextSyncAt) : '等待后台安排'
})
async function goToTab(value: typeof tab.value) {
  tab.value = value
  await nextTick()
  tabBar.value?.querySelector<HTMLButtonElement>('button[aria-pressed="true"]')?.focus({ preventScroll: true })
  tabBar.value?.scrollIntoView({ block: 'nearest' })
}
watch(tab, () => {
  revealWebhook.value = false
  if (connectionDirty.value) connectionOpen.value = true
})
watch(connectionDirty, changed => { if (changed) connectionOpen.value = true })
watch(identity, () => { connectionNotice.value = ''; connectionError.value = ''; libraryError.value = '' }, { flush: 'sync' })
function message(reason: unknown, fallback: string) { return reason instanceof Error ? reason.message : fallback }
function time(value?: string) { return value ? new Date(value).toLocaleString() : '尚无记录' }
function beijingTime(value: string) { return new Date(value).toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai', hour12: false }) }
function request(path: string, body?: object) { return embyRequest(props.token, path, lifecycle.signal, body) }
async function refresh() {
  if (statusRequest) return statusRequest
  refreshing.value = true
  const requestAfterAcceptance = syncAccepted.value
  statusRequest = (async () => {
    try {
      const data: EmbyStatus = await request('status')
      if (!lifecycle.signal.aborted) {
        observeEmbyMissingSync(data.syncedAt || '')
        status.value = data; pollingError.value = ''
        if (requestAfterAcceptance) syncAccepted.value = false
      }
    }
    catch (reason) { if (!lifecycle.signal.aborted) pollingError.value = message(reason, '状态读取失败') }
    finally { refreshing.value = false; statusRequest = undefined }
  })()
  return statusRequest
}
function schedulePoll() {
  window.clearTimeout(timer)
  if (lifecycle.signal.aborted || document.hidden) return
  timer = window.setTimeout(async () => { await refresh(); schedulePoll() }, syncing.value ? 4000 : 15000)
}
function visibilityChanged() {
  window.clearTimeout(timer)
  if (!document.hidden && !lifecycle.signal.aborted) void refresh().then(schedulePoll)
}
async function refreshNow() { await refresh(); schedulePoll() }
async function retryInitialLoad() { await Promise.all([loadConfig(), refresh()]); schedulePoll() }
async function readLibraries(manual = false) {
  if (libraryLoading.value || !config.value || lifecycle.signal.aborted) return
  libraryLoading.value = true; libraryError.value = ''
  const requestedIdentity = identity.value
  try {
    const data: LibraryResult = await request('test', { url: url.value.trim(), apiKey: apiKey.value.trim() })
    if (lifecycle.signal.aborted || requestedIdentity !== identity.value) return
    libraries.value = data.libraries; libraryIdentity.value = requestedIdentity
    if (manual) connectionNotice.value = `连接成功：${data.server.ServerName}，已读取 ${data.libraries.length} 个媒体库。`
  } catch (reason) {
    if (!lifecycle.signal.aborted && requestedIdentity === identity.value) { libraryIdentity.value = ''; libraryError.value = message(reason, '媒体库读取失败') }
  } finally { libraryLoading.value = false }
}
async function loadConfig() {
  if (config.value || lifecycle.signal.aborted) return
  loading.value = true; loadError.value = ''
  try {
    const data: EmbyConfig = await request('config')
    if (lifecycle.signal.aborted) return
    tab.value = data.configured ? 'sync' : 'connection'
    config.value = data; url.value = data.url; selected.value = [...data.libraryIds]
    syncSettings.value = { ...data.syncSettings }
    webhookBase.value = data.webhookBaseUrl || webhookBase.value; connectionOpen.value = !data.configured
    if (data.configured) void readLibraries()
    await nextTick()
    if (!data.webhookBaseUrl && webhookDetails.value) webhookDetails.value.open = true
  } catch (reason) { if (!lifecycle.signal.aborted) loadError.value = message(reason, '配置加载失败') }
  finally { loading.value = false }
}
async function testConnection() {
  if (connectionLocked.value) return
  if (connectionDirty.value || !config.value?.configured) { connectionOpen.value = true; await nextTick() }
  if (!connectionForm.value?.reportValidity()) return
  busy.value = 'test'; connectionNotice.value = ''; connectionError.value = ''
  try { await readLibraries(true) } finally { busy.value = '' }
}
async function saveConnection() {
  if (!canSave.value) return
  // 跨页签保存时，先显示无效字段，再让浏览器定位并提示。
  if (connectionOpen.value && !connectionForm.value?.checkValidity()) {
    tab.value = 'connection'
    await nextTick()
    connectionForm.value?.reportValidity()
    return
  }
  busy.value = 'save'; connectionError.value = ''; connectionNotice.value = ''
  try {
    // 保存时由后端重新核验凭据与所有已选媒体库。
    const data: EmbyConfig = await request('config', { url: url.value.trim(), apiKey: apiKey.value.trim(), libraryIds: [...selected.value] })
    invalidateEmbyMissingCache()
    if (lifecycle.signal.aborted) return
    const retainLibraries = librariesCurrent.value
    config.value = data; url.value = data.url; apiKey.value = ''; selected.value = [...data.libraryIds]
    if (retainLibraries) libraryIdentity.value = identity.value
    connectionOpen.value = false
    connectionNotice.value = '连接与范围已保存。首次配置或范围变更后会自动在后台同步。'
    if (!retainLibraries) void readLibraries()
    await refreshNow()
  } catch (reason) { if (!lifecycle.signal.aborted) connectionError.value = message(reason, '配置保存失败') }
  finally { busy.value = '' }
}
async function resetConnection() {
  if (connectionLocked.value || !config.value) return
  url.value = config.value.url; apiKey.value = ''; selected.value = [...config.value.libraryIds]
  connectionError.value = ''; connectionNotice.value = ''; libraryError.value = ''
  if (config.value.configured && !librariesCurrent.value) await readLibraries()
}
async function startSync() {
  if (locked.value || !config.value?.configured || syncing.value || dirty.value) return
  busy.value = 'sync'; syncError.value = ''; syncNotice.value = ''
  try {
    await request('sync', {})
    invalidateEmbyMissingCache()
    if (lifecycle.signal.aborted) return
    syncAccepted.value = true
    // 等待提交前发出的轮询完成，避免旧状态覆盖新任务。
    if (statusRequest) await statusRequest
    if (lifecycle.signal.aborted) return
    if (status.value) status.value = { ...status.value, status: 'queued' }
    syncNotice.value = '已加入后台队列，离开页面也会继续。'
    await refreshNow()
  } catch (reason) { if (!lifecycle.signal.aborted) syncError.value = message(reason, '同步启动失败') }
  finally { busy.value = '' }
}
function resetSyncSettings() {
  if (locked.value || !config.value) return
  syncSettings.value = { ...config.value.syncSettings }
  syncSettingsError.value = ''; syncSettingsNotice.value = ''
}
async function saveSyncSettings() {
  if (locked.value || !syncSettingsDirty.value || !syncSettingsForm.value?.reportValidity()) return
  busy.value = 'save-sync-settings'; syncSettingsError.value = ''; syncSettingsNotice.value = ''
  try {
    const data: EmbyConfig = await request('sync-settings', { ...syncSettings.value })
    if (lifecycle.signal.aborted || !config.value) return
    // 仅更新已保存的校准设置，保留连接与 Webhook 的独立草稿。
    config.value = { ...config.value, syncSettings: { ...data.syncSettings } }
    syncSettings.value = { ...data.syncSettings }
    syncSettingsNotice.value = data.syncSettings.enabled ? '自动校准设置已保存。' : '已停止后续自动校准及失败重试，已排队或运行的任务会继续完成。'
    // 等待此前的状态请求结束，再读取新设置对应的后台计划。
    if (statusRequest) await statusRequest
    if (!lifecycle.signal.aborted) await refreshNow()
  } catch (reason) { if (!lifecycle.signal.aborted) syncSettingsError.value = message(reason, '自动校准设置保存失败') }
  finally { busy.value = '' }
}
async function saveWebhook() {
  if (locked.value || !webhookCanSave.value || !webhookForm.value?.reportValidity()) return
  busy.value = 'save-webhook'; webhookError.value = ''; webhookNotice.value = ''
  try {
    const data: EmbyConfig = await request('webhook-config', { baseUrl: webhookBase.value.trim() })
    if (lifecycle.signal.aborted || !config.value) return
    config.value = { ...config.value, webhookBaseUrl: data.webhookBaseUrl, webhookPath: data.webhookPath }
    webhookBase.value = data.webhookBaseUrl
    webhookNotice.value = '地址已保存。请复制完整地址，并更新 Emby 中的 Webhook 配置。'
  } catch (reason) { if (!lifecycle.signal.aborted) webhookError.value = message(reason, '地址保存失败') }
  finally { busy.value = '' }
}
async function copyWebhook() {
  if (!webhookURL.value) return
  webhookNotice.value = ''; webhookError.value = ''
  try { await copyText(webhookURL.value); if (!lifecycle.signal.aborted) webhookNotice.value = '已复制当前保存的 Webhook 地址。' }
  catch { if (!lifecycle.signal.aborted) webhookError.value = '复制失败，请显示地址后选中并手动复制。' }
}
onMounted(async () => { document.addEventListener('visibilitychange', visibilityChanged); await Promise.all([loadConfig(), refresh()]); schedulePoll() })
onBeforeUnmount(() => { lifecycle.abort(); window.clearTimeout(timer); document.removeEventListener('visibilitychange', visibilityChanged) })
</script>

<template>
  <ManagementLayout class="library-page settings-page" title="媒体库同步" description="管理 Emby 同步范围，查看索引与增量更新状态。" :parent="{ label: 'Emby', to: '/emby' }" @logout="emit('logout')">
    <template #actions><RouterLink :to="logsRoute" class="settings-header-link">查看日志</RouterLink></template>
    <div class="library-ui">
      <div v-if="loadError" role="alert" class="library-alert is-error library-load-error"><span>{{ loadError }}</span><button type="button" class="library-tool" :disabled="loading" @click="retryInitialLoad">重试读取</button></div>
      <section class="library-overview" aria-labelledby="library-overview-title" :aria-busy="refreshing">
        <div class="library-section-heading">
          <h2 id="library-overview-title">运行概况</h2>
          <div class="library-field-actions">
            <button type="button" class="library-icon-button" :disabled="refreshing" aria-label="刷新运行状态" @click="refreshNow"><svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M20 7v5h-5M4 17v-5h5"/><path d="M6.1 7A7 7 0 0 1 18 5l2 2M4 17l2 2a7 7 0 0 0 11.9-2"/></svg></button>
            <button type="button" class="library-button" :disabled="locked || !config?.configured || syncing || dirty" @click="startSync">{{ busy === 'sync' ? '正在提交' : syncing ? '校准进行中' : '立即全量校准' }}</button>
          </div>
        </div>
        <dl class="library-metrics">
          <div><dt>Emby 连接</dt><dd><span class="library-state" :class="{ 'is-success': config?.configured && status?.connected && !pollingError, 'is-error': status && config?.configured && !status.connected && !pollingError }">{{ connectionLabel }}</span></dd></div>
          <div><dt>索引条目</dt><dd class="library-metric-value">{{ status ? status.count.toLocaleString() : '读取中' }}</dd></div>
          <div><dt>已保存范围</dt><dd class="library-metric-value">{{ config ? `${config.libraryIds.length} 个媒体库` : '读取中' }}</dd></div>
          <div><dt>最近全量完成</dt><dd class="library-metric-time">{{ status ? time(status.syncedAt) : '读取中' }}</dd></div>
        </dl>
        <div class="library-overview-notes">
          <p v-if="syncing" role="status" class="library-help">{{ syncAccepted || status?.status === 'queued' ? '等待后台开始' : `已读取 ${(status?.scanned || 0).toLocaleString()} 条` }}</p>
          <p class="library-help">{{ syncDisabledReason }}</p>
          <p v-if="pollingError" role="alert" class="library-help library-error-text">状态刷新失败，当前显示上次结果：{{ pollingError }}</p>
          <p v-if="status?.connectionError" class="library-help library-error-text">{{ status.connectionError }}</p>
        </div>
        <p v-if="status?.lastError || syncError" role="alert" class="library-alert is-error">{{ syncError || status?.lastError }}</p>
        <p v-if="syncNotice" role="status" class="library-alert is-success">{{ syncNotice }}</p>
        <details v-if="metadataTotal || status?.eventError" class="library-details library-metadata">
          <summary class="library-warning-link"><span>{{ metadataTotal ? `${metadataTotal} 个条目元数据待补全` : '通知处理提示' }}</span><svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="m6 9 6 6 6-6"/></svg></summary>
          <div><strong v-if="metadataTotal">元数据补全说明</strong><p v-if="metadataTotal">请在 Emby 补全 TMDB ID、季号或集号。其他条目仍按当前索引显示入库结果。</p><p v-if="status?.metadataFailed">其中 {{ status.metadataFailed }} 个已达补查上限。补全后通过媒体更新通知或全量同步重新识别。</p><p v-if="status?.eventError">最近处理提示：{{ status.eventError }}</p><RouterLink :to="logsRoute" class="library-text-button">查看处理日志</RouterLink></div>
        </details>
      </section>
      <div v-if="config" ref="tabBar" class="library-tabs">
        <SegmentedControl v-model="tab" label="媒体库设置" :options="tabs" />
        <span v-if="tab === 'sync' && (connectionDirty || webhookDirty)" class="library-caption library-warning-text">连接与 Webhook 有未保存修改</span>
        <span v-if="tab === 'connection' && (scopeDirty || syncSettingsDirty)" class="library-caption library-warning-text">同步与校准有未保存修改</span>
      </div>
      <div v-if="config" v-show="tab === 'sync'" class="library-grid">
        <section class="library-card library-settings" aria-labelledby="library-settings-title">
          <div class="library-section-heading"><h2 id="library-settings-title">同步范围</h2><span class="library-caption">已选 {{ selected.length }} 个</span></div>
          <div v-if="config?.configured" class="library-connection-summary"><div><strong :title="config.serverName">{{ config?.serverName || 'Emby 服务器' }}</strong><p :title="config.url">{{ config.url }}</p></div><button type="button" class="library-text-button" @click="goToTab('connection')">管理连接</button></div>
          <form @submit.prevent="saveConnection">
            <p class="library-help">仅用于影视索引，不改变 Emby 用户权限。</p>
            <LibraryPicker v-if="libraryLoading || librariesCurrent" v-model="selected" :libraries="libraries"
              :loading="libraryLoading && !librariesCurrent" :refreshing="libraryLoading && librariesCurrent" :disabled="connectionLocked"
              class="library-scope-picker" option-class="library-option" max-height="320px" search-label="搜索同步媒体库"
              legend="选择参与同步的媒体库" refresh-label="刷新列表" :missing-ids="missingLibraries"
              :missing-message="`${missingLibraries.length} 个已选媒体库不在当前列表中，原选择已保留。请核对连接或明确移除后保存。`"
              @refresh="testConnection" />
            <div v-else-if="connectionDirty || !config.configured" class="library-empty">
              <p>{{ connectionDirty ? '连接参数已修改，请读取媒体库后确认同步范围。' : '先填写连接信息并读取媒体库，首次读取不会自动勾选。' }}</p>
              <button type="button" class="library-text-button" @click="goToTab('connection')">前往连接设置读取媒体库</button>
            </div>
            <div v-else-if="tab === 'sync' && libraryError" role="alert" class="library-alert is-error"><p>{{ libraryError }}</p><button type="button" class="library-text-button" :disabled="connectionLocked" @click="testConnection">重新读取</button></div>
            <div v-else class="library-empty">已保留上次保存的同步范围。<button type="button" class="library-text-button" :disabled="connectionLocked" @click="testConnection">读取媒体库</button></div>
            <p v-if="tab === 'sync' && connectionError" role="alert" class="library-alert is-error">{{ connectionError }}</p>
            <p v-if="tab === 'sync' && connectionNotice" role="status" class="library-alert is-success">{{ connectionNotice }}</p>
            <div class="library-save-row" :class="{ 'is-dirty': dirty && config }"><button type="submit" class="library-tool is-accent" :disabled="!canSave">{{ busy === 'save' ? '正在保存' : connectionDirty ? '验证并保存' : '保存同步范围' }}</button><button v-if="dirty && config" type="button" class="library-text-button" :disabled="connectionLocked" @click="resetConnection">撤销修改</button><span v-else class="library-caption">{{ loading ? '读取配置中' : config?.configured ? '当前配置已保存' : '至少选择一个媒体库' }}</span></div>
            <p v-if="urlChanged && !librariesCurrent && config?.configured" class="library-help library-save-help">更换服务器后，请先读取并确认同步范围。</p>
            <p v-else-if="!selected.length && librariesCurrent" class="library-help library-save-help">至少选择一个媒体库才能保存。</p>
          </form>
        </section>
        <section class="library-card library-sync" aria-label="自动全量校准">
          <div class="library-section-heading"><h2>媒体索引</h2><span class="library-state" :class="{ 'is-accent': syncing, 'is-error': status?.status === 'failed' }">{{ stateLabel }}</span></div>
          <form ref="syncSettingsForm" class="library-sync-settings" :aria-busy="busy === 'save-sync-settings'" @submit.prevent="saveSyncSettings">
            <SettingSwitch v-model="syncSettings.enabled" label="自动全量校准" :disabled="locked" />
            <p v-if="syncSettings.enabled" class="library-help">日常通过 Webhook 增量更新，定期校准遗漏的变化。</p>
            <fieldset v-if="syncSettings.enabled" class="library-sync-fields" :disabled="locked">
              <legend class="sr-only">自动全量校准周期与时间</legend>
              <div><label for="library-sync-interval">校准周期</label><SelectMenu id="library-sync-interval" v-model="syncSettings.intervalDays" :options="syncIntervalOptions" label="校准周期" :disabled="locked" class="library-sync-interval" /></div>
              <label for="library-sync-time">执行时间（北京时间）<input id="library-sync-time" v-model="syncSettings.time" type="time" required step="60" class="library-input" /></label>
            </fieldset>
            <p v-if="syncSettings.enabled" class="library-help">只读取 Emby 目录信息，不触发 Emby 扫描或刮削。</p>
            <p v-else class="library-help">{{ syncSettingsDirty ? '保存后将停止定时校准和重试，已提交的任务继续执行。' : '关闭期间仍可手动校准，范围变更后会自动同步。' }}</p>
            <div class="library-field-actions library-sync-save">
              <button type="submit" class="library-tool is-accent" :disabled="locked || !syncSettingsDirty">{{ busy === 'save-sync-settings' ? '正在保存' : '保存校准设置' }}</button>
              <button v-if="syncSettingsDirty" type="button" class="library-text-button" :disabled="locked" @click="resetSyncSettings">撤销修改</button>
              <span v-if="syncSettingsDirty" class="library-caption">有未保存修改</span>
            </div>
            <p v-if="syncSettingsError" role="alert" class="library-alert is-error">{{ syncSettingsError }}</p>
            <p v-else-if="syncSettingsNotice && !syncSettingsDirty" role="status" class="library-alert is-success">{{ syncSettingsNotice }}</p>
          </form>
          <div class="library-sync-plan" aria-live="polite">
            <p class="library-help">下次自动校准：{{ nextSyncLabel }}<span v-if="config?.configured && config.syncSettings.enabled && status?.nextSyncAt && !syncing">（北京时间）</span></p>
            <p v-if="config?.syncSettings.enabled && !syncing && status?.status === 'failed' && status.syncRetryAt" class="library-help library-warning-text">{{ status.syncRetryCount >= 3 ? '本轮重试已用完，下周期' : `已失败 ${status.syncRetryCount} 次，计划于` }} {{ beijingTime(status.syncRetryAt) }}（北京时间）{{ status.syncRetryCount >= 3 ? '再次校准。' : '重试。' }}</p>
          </div>
        </section>
      </div>

      <div v-if="config" v-show="tab === 'connection'" class="library-grid library-connection-grid">
        <section class="library-card library-connection" aria-labelledby="library-connection-title">
          <div class="library-section-heading"><h2 id="library-connection-title">Emby 服务器连接</h2><span class="library-caption">{{ connectionDirty ? '有未保存修改' : config.configured ? '已配置' : '首次配置' }}</span></div>
          <form ref="connectionForm" @submit.prevent="testConnection">
            <div v-if="config?.configured" class="library-connection-summary"><div><strong>{{ config?.serverName || 'Emby 服务器' }}</strong><p>{{ config.url }}</p></div><button type="button" class="library-text-button" :disabled="connectionLocked" :aria-expanded="connectionOpen" :aria-controls="connectionOpen ? 'library-connection-fields' : undefined" @click="connectionOpen = !connectionOpen">{{ connectionOpen ? '收起' : '编辑连接' }}</button></div>
            <fieldset v-if="connectionOpen" id="library-connection-fields" class="library-connection-fields" :disabled="connectionLocked">
              <legend class="sr-only">Emby 连接信息</legend>
              <label>服务器地址<input v-model="url" type="url" required class="library-input" placeholder="http://emby-host:8096" /></label>
              <label>API Key<input v-model="apiKey" type="password" :required="!config?.configured || urlChanged" autocomplete="new-password" class="library-input" :placeholder="config?.configured && !urlChanged ? '已保存，留空保留原密钥' : '填写此服务器的 API Key'" /></label>
            </fieldset>
            <p v-if="tab === 'connection' && connectionError" role="alert" class="library-alert is-error">{{ connectionError }}</p>
            <p v-if="tab === 'connection' && connectionNotice" role="status" class="library-alert is-success">{{ connectionNotice }}</p>
            <p v-if="tab === 'connection' && libraryError" role="alert" class="library-alert is-error">{{ libraryError }}</p>
            <div v-if="connectionOpen" class="library-field-actions library-connection-actions">
              <button type="submit" :disabled="connectionLocked" class="library-tool">{{ busy === 'test' ? '正在测试' : '测试并读取' }}</button>
              <button v-if="config.configured && !urlChanged && connectionDirty" type="button" class="library-tool is-accent" :disabled="!canSave" @click="saveConnection">验证并保存连接</button>
              <span v-if="scopeDirty && !urlChanged && connectionDirty" class="library-caption">会一并保存已选同步范围。</span>
              <button v-if="connectionDirty" type="button" class="library-text-button" :disabled="connectionLocked" @click="resetConnection">撤销修改</button>
            </div>
            <p v-if="connectionOpen" class="library-help">密钥加密保存，不回显。</p>
            <button v-if="(librariesCurrent && (urlChanged || !config.configured || !!connectionNotice || !!missingLibraries.length)) || scopeDirty" type="button" class="library-text-button" @click="goToTab('sync')">前往同步范围选择并保存</button>
          </form>
        </section>

        <section class="library-card library-webhook" aria-labelledby="library-webhook-title">
          <div class="library-section-heading"><h2 id="library-webhook-title">Webhook 增量更新</h2><span class="library-state" :class="{ 'is-warning': notificationFailed || status?.webhookError }">{{ !status ? '读取中' : notificationFailed || status.webhookError ? '需检查' : status.webhookAt ? '收到过通知' : '等待通知' }}</span></div>
          <dl class="library-webhook-metrics"><div><dt>待处理通知</dt><dd>{{ status ? notificationPending : '读取中' }}<span v-if="notificationFailed" class="library-error-text">失败 {{ notificationFailed }}</span></dd></div><div><dt>最近更新列表</dt><dd>{{ updatesLabel }}</dd></div></dl>
          <p class="library-help library-last-event">最近通知：{{ status ? time(status.webhookAt) : '读取中' }}<span v-if="status?.webhookEvent">{{ status.webhookEvent }}</span></p>
          <p v-if="status?.webhookError || notificationFailed || status?.updatesError" class="library-alert is-warning">{{ status?.webhookError || (notificationFailed ? '部分通知已达到重试上限，可执行全量同步重新核对索引。' : '') }}<span v-if="status?.updatesError">{{ status.updatesError }}</span></p>
          <template v-if="webhookURL"><label class="library-caption library-address-label" for="library-saved-webhook">已保存的 Webhook 地址</label><div class="library-address-row"><input id="library-saved-webhook" :value="webhookURL" :type="revealWebhook ? 'text' : 'password'" readonly aria-label="已保存的 Webhook 地址" class="library-input" @focus="($event.target as HTMLInputElement).select()" /><button type="button" class="library-icon-button" :aria-label="revealWebhook ? '隐藏 Webhook 地址' : '显示 Webhook 地址'" :aria-pressed="revealWebhook" @click="revealWebhook = !revealWebhook"><svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12Z"/><circle cx="12" cy="12" r="3"/><path v-if="revealWebhook" d="m3 3 18 18"/></svg></button><button type="button" class="library-tool" @click="copyWebhook">复制地址</button></div><p class="library-help library-address-help">地址包含密钥，仅用于 Emby 通知配置。</p></template>
          <p v-else class="library-empty">{{ config?.webhookPath ? '保存 Emby 能访问的基础地址后，即可复制完整地址。' : '保存连接配置后生成专用 Webhook 地址。' }}</p>
          <p v-if="webhookError" role="alert" class="library-alert is-error">{{ webhookError }}</p><p v-if="webhookNotice" role="status" class="library-alert is-success">{{ webhookNotice }}</p>
          <details ref="webhookDetails" class="library-details library-webhook-edit"><summary><span>地址设置<span v-if="webhookDirty" class="library-draft-dot">未保存</span></span><svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="m6 9 6 6 6-6"/></svg></summary><form ref="webhookForm" @submit.prevent="saveWebhook"><label>Emby 能访问的 Cinema115 基础地址<input v-model="webhookBase" type="url" required :disabled="locked" placeholder="http://cinema-host:3002" class="library-input" /></label><p v-if="webhookLoopback" class="library-help library-warning-text">Emby 在另一台设备时，请使用 Cinema115 的局域网地址或可访问的域名。</p><p v-if="webhookDirty && webhookURL" class="library-help">上方复制的仍是已保存地址，请先保存此处修改。</p><div class="library-field-actions"><button type="submit" class="library-tool is-accent" :disabled="locked || !config?.webhookPath || !webhookCanSave">{{ busy === 'save-webhook' ? '正在保存' : '保存地址' }}</button><button v-if="webhookDirty" type="button" class="library-text-button" :disabled="locked" @click="webhookBase = config.webhookBaseUrl || webhookInitial">撤销修改</button></div></form></details>
          <details class="library-details library-webhook-guide"><summary><span>如何在 Emby 配置通知</span><svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="m6 9 6 6 6-6"/></svg></summary><ol><li>在 Emby 通知中添加 Webhook，粘贴已保存的完整地址。</li><li>选择“已添加新媒体”和“媒体已移除”，关闭按剧集分组；支持媒体更新事件时也一并启用。</li><li>使用 POST 和 JSON 格式。测试通知只验证连通性，媒体变更会等待刮削后延迟处理。</li></ol></details>
        </section>
      </div>
    </div>
  </ManagementLayout>
</template>
