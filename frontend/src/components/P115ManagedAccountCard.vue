<script setup lang="ts">
import P115PrimarySection from './P115PrimarySection.vue'
import { spaceText, checkTime, recycleCleanIssue } from '../utils/p115Overview'
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from 'vue'
import { copyText } from '../utils/clipboard'
import type { P115Account } from '../types/p115Accounts'
import { loginClientLabel } from '../lib/p115-login-clients'
import { p115Request } from '../lib/p115-api'
import P115QRDialog from './P115QRDialog.vue'
import P115DirectoryDialog from './P115DirectoryDialog.vue'
import P115ActionDialog from './P115ActionDialog.vue'
import P115RecycleCleanDialog from './P115RecycleCleanDialog.vue'
import P115Icon from './P115Icon.vue'
import SettingSwitch from './SettingSwitch.vue'
import { poolHealthLabel } from '../types/dynamicPool'

const props = defineProps<{ account: P115Account; token: string; startLogin?: boolean; maxSessions?: number; sharedConfigs?: number; poolBusy?: boolean; poolWorking?: boolean; poolError?: string; poolNotice?: string }>()
const emit = defineEmits<{ changed: []; loginStarted: []; interaction: [editing: boolean]; poolMode: [mode: string, revision: number]; poolCheck: []; poolCleanupRetry: []; poolRelay: [enabled: boolean] }>()
const accountName = computed(() => props.account.primary ? '主账号' : props.account.name)
const needsDirectory = computed(() => !props.account.primary && !props.account.playbackParentCid)
const primaryCheck = ref<{ state: 'checking' | 'ready' | 'invalid' | 'unavailable'; at?: Date }>()
const mode = computed(() => props.account.pool?.mode || 'enabled')
const needsLogin = computed(() => !props.account.configured || props.account.pool?.state === 'invalid_credentials')
const recycleOpen = ref(false)
const recycleIssue = computed(() => recycleCleanIssue(props.account.recycleClean))
const recycleLoggedIn = computed(() => !needsLogin.value && (primaryCheck.value?.state ?? props.account.summary?.loginState) !== 'invalid')
const directoryIssue = computed(() => !needsLogin.value && (needsDirectory.value || props.account.pool?.state === 'invalid_directory'))
const poolHealth = computed(() => {
  const a = props.account
  if (mode.value === 'disabled') return { state: 'stopped', label: '已禁用' }
  if (mode.value === 'draining') return { state: 'stopped', label: '已暂停新分配' }
  if (!a.configured) return { state: 'invalid', label: '未登录' }
  if (!needsLogin.value && needsDirectory.value) return { state: 'invalid', label: '待设置目录' }
  return { state: a.pool?.state, label: poolHealthLabel(a.pool?.state) }
})
const space = computed(() => props.account.configured && props.account.summary?.spaceKnown ? spaceText(props.account.summary.remainingBytes) : '')
const disabled = computed(() => busy.value || props.poolBusy)
const quota = computed(() => props.account.ed2kRelayQuota)
const quotaHint = '中转后自动扣减，检测账号可手动校准'
const relayHintID = useId()
const cooling = computed(() => (quota.value?.coolingUntil || 0) > Date.now())
const overCapacity = computed(() => props.maxSessions !== undefined && (props.account.pool?.sessions || 0) > props.maxSessions)
const poolDisable = ref<number>()
const confirmation = ref<'' | 'clear' | 'delete'>('')
const mutationSnapshot = ref<{ id: string; revision: number }>()
const rename = ref<string>()
const menu = ref<HTMLElement>(), menuTrigger = ref<HTMLButtonElement>()
const menuID = useId(), uidCopied = ref(false)
const login = ref(false), selecting = ref(false), busy = ref(false)
const cleanupButton = ref<HTMLButtonElement>()
const cleanupCount = computed(() => props.account.ed2kRelayCleanupAttention || 0)
// 提交时按钮会立即禁用，轮询也可能直接移除警告。
watch([disabled, cleanupCount], ([locked, count]) => {
  if ((locked || count <= 0) && cleanupButton.value === document.activeElement) menuTrigger.value?.focus({ preventScroll: true })
})
const relayControl = ref<HTMLElement>()
const relayDisabled = computed(() => busy.value || (!props.account.ed2kRelayEligible && !props.account.ed2kRelayEnabled))
// 关闭失效账号的授权后，原生开关即将禁用。仅在焦点仍在本行开关上时移交。
watch(relayDisabled, locked => {
  if (locked && relayControl.value?.contains(document.activeElement)) menuTrigger.value?.focus({ preventScroll: true })
})
const error = ref(''), notice = ref(''), noticeWarning = ref(false)
const directorySnapshot = ref<{ id: string; revision: number }>()
const lifecycle = new AbortController()
let noticeTimer: ReturnType<typeof setTimeout> | undefined
let copyTimer: ReturnType<typeof setTimeout> | undefined
let loginRevision = 0
let directoryAfterLogin = false
function notify(value: string, warning = false) {
  notice.value = value
  noticeWarning.value = warning
  clearTimeout(noticeTimer)
  noticeTimer = setTimeout(() => { notice.value = '' }, 3500)
}
function request<T>(suffix: string, method = 'GET', body?: object) {
  return p115Request<T>(props.token, 'accounts/' + props.account.id + suffix, { method, body: body ? JSON.stringify(body) : undefined, signal: AbortSignal.any([lifecycle.signal, AbortSignal.timeout(35000)]) })
}
async function work(action: () => Promise<void>) {
  if (busy.value) return
  busy.value = true; error.value = ''
  try { await action() } catch (reason) {
    if (lifecycle.signal.aborted) return
    error.value = reason instanceof Error ? reason.message : '操作失败，请重试'
    if ([404, 409].includes((reason as { status?: number })?.status || 0)) emit('changed')
  } finally { busy.value = false }
}
function check() {
  if (!props.account.primary) { emit('poolCheck'); return }
  void work(async () => {
    clearTimeout(noticeTimer); notice.value = ''
    primaryCheck.value = { state: 'checking' }
    const revision = props.account.revision
    try {
      const data = await request<{ connected: boolean; clientMessage?: string }>('/status')
      if (lifecycle.signal.aborted || revision !== props.account.revision) return
      primaryCheck.value = { state: data.connected ? 'ready' : 'invalid', at: new Date() }
      if (data.connected && data.clientMessage) notify(data.clientMessage)
      emit('changed')
    } catch (reason) {
      if (lifecycle.signal.aborted || revision !== props.account.revision) return
      primaryCheck.value = { state: 'unavailable', at: new Date() }
      if (![404, 409].includes((reason as { status?: number })?.status || 0)) emit('changed')
      throw reason
    }
  })
}
function changeMode(value: string) {
  if (disabled.value || value === (props.account.pool?.mode || 'enabled')) return
  if (value === 'disabled') poolDisable.value = props.account.revision
  else emit('poolMode', value, props.account.revision)
}
function confirmDisable() {
  if (poolDisable.value !== undefined) emit('poolMode', 'disabled', poolDisable.value)
  poolDisable.value = undefined
}
function saveName(name: string) {
  void work(async () => { await request('', 'PUT', { name, revision: props.account.revision }); rename.value = undefined; emit('changed'); notify('名称已保存') })
}
function closeMenu() {
  if (!menu.value?.matches(':popover-open')) return
  menu.value.hidePopover()
  menuTrigger.value?.focus({ preventScroll: true })
}
function placeMenu() {
  const panel = menu.value, trigger = menuTrigger.value
  if (!panel || !trigger || !panel.matches(':popover-open')) return
  const rect = trigger.getBoundingClientRect()
  const top = rect.bottom + 4 + panel.offsetHeight <= innerHeight - 12 ? rect.bottom + 4 : rect.top - panel.offsetHeight - 4
  panel.style.left = Math.max(12, rect.right - panel.offsetWidth) + 'px'
  panel.style.top = Math.max(12, Math.min(top, innerHeight - 12 - panel.offsetHeight)) + 'px'
}
function menuChanged() {
  if (!menu.value?.matches(':popover-open')) { stopTracking(); return }
  placeMenu()
  menu.value.querySelector<HTMLButtonElement>('button:not(:disabled)')?.focus({ preventScroll:true })
  window.addEventListener('resize', placeMenu)
  window.addEventListener('scroll', placeMenu, true)
}
function stopTracking() {
  window.removeEventListener('resize', placeMenu)
  window.removeEventListener('scroll', placeMenu, true)
}
async function copyUID() {
  try {
    await copyText(props.account.uid)
    if (lifecycle.signal.aborted) return
    uidCopied.value = true
    clearTimeout(copyTimer); copyTimer = setTimeout(() => { uidCopied.value = false }, 2500)
  } catch { error.value = '复制失败，请手动复制 UID' }
}
function selectDirectory() { error.value = ''; directorySnapshot.value = { id: props.account.id, revision: props.account.revision }; selecting.value = true }
function saveDirectory(value: { id: string }) {
  const snapshot = directorySnapshot.value
  if (!snapshot) return
  void work(async () => {
    await p115Request(props.token, 'accounts/' + snapshot.id + '/playback-directory', { method: 'PUT', body: JSON.stringify({ revision: snapshot.revision, parentCid: value.id }), signal: AbortSignal.any([lifecycle.signal, AbortSignal.timeout(35000)]) })
    selecting.value = false
    emit('changed'); notify(needsDirectory.value ? '秒传目录已保存，小号配置完成' : '秒传目录已保存')
  })
}
function confirmMutation(action: 'clear' | 'delete') {
  error.value = ''
  mutationSnapshot.value = { id: props.account.id, revision: props.account.revision }; confirmation.value = action
}
function applyMutation() {
  const snapshot = mutationSnapshot.value, action = confirmation.value
  if (!snapshot || !action) return
  void work(async () => {
    await p115Request(props.token, 'accounts/' + encodeURIComponent(snapshot.id) + (action === 'clear' ? '/login' : ''), { method: 'DELETE', body: JSON.stringify({ revision: snapshot.revision }), signal: AbortSignal.any([lifecycle.signal, AbortSignal.timeout(35000)]) })
    confirmation.value = ''; primaryCheck.value = undefined; emit('changed')
  })
}
function openLogin() { error.value = ''; login.value = true }
function finishRecycle(message?: string) {
  recycleOpen.value = false
  notify(message || '回收站定时清理设置已保存', !!message)
  emit('changed')
}
function loggedIn() {
  login.value = false; loginRevision = props.account.revision + 1
  directoryAfterLogin = needsDirectory.value
  primaryCheck.value = undefined; emit('changed')
  notify(needsDirectory.value ? '登录成功，请设置秒传目录' : '登录信息已保存')
}
watch([selecting, rename, confirmation], () => {
  if (!selecting.value && rename.value === undefined && !confirmation.value) error.value = ''
})
watch([login, selecting, rename, confirmation, poolDisable, recycleOpen], () => {
  emit('interaction', login.value || selecting.value || rename.value !== undefined || !!confirmation.value || poolDisable.value !== undefined || recycleOpen.value)
}, { flush: 'sync' })
watch(() => props.startLogin, (start) => {
  if (start) { openLogin(); emit('loginStarted') }
}, { immediate: true })
watch(() => props.account, async (next, previous) => {
  if (next.summary?.loginCheckedAt && next.summary.loginCheckedAt !== previous.summary?.loginCheckedAt && primaryCheck.value?.at) primaryCheck.value = undefined
  if (next.revision !== previous.revision) {
    recycleOpen.value = false
    error.value = ''; uidCopied.value = false
    login.value = false; selecting.value = false; confirmation.value = ''; rename.value = undefined; poolDisable.value = undefined; primaryCheck.value = undefined
    const continueSetup = directoryAfterLogin && next.revision === loginRevision && next.configured && !next.playbackParentCid
    directoryAfterLogin = false
    // 等待登录弹窗恢复焦点和滚动后，再打开目录选择器。
    closeMenu()
    await nextTick()
    if (continueSetup && !lifecycle.signal.aborted && props.account.revision === next.revision) selectDirectory()
  }
})
onBeforeUnmount(() => {
  emit('interaction', false); lifecycle.abort(); clearTimeout(noticeTimer); clearTimeout(copyTimer); stopTracking()
})
</script>

<template>
  <article v-if="account.primary">
    <P115PrimarySection :account="account" :disabled="!!disabled" :check="primaryCheck" :copied="uidCopied" @login="openLogin()" @detect="check" @copy="copyUID">
      <template #menu>
        <button ref="menuTrigger" type="button" class="drive-more" aria-label="主账号更多操作" :popovertarget="menuID"><P115Icon name="more" /></button>
      </template>
      <p v-if="notice" role="status" class="drive-note" :class="{ 'drive-caution': noticeWarning }">{{ notice }}</p>
      <p v-if="error && !confirmation" role="alert" class="drive-alert">{{ error }}</p>
      <p v-else-if="account.summary?.loginState === 'unavailable' && !primaryCheck" class="drive-note">请稍后重试，当前显示上次保存的资料。</p>
    </P115PrimarySection>
  </article>
  <article v-else class="pool-row" :aria-label="accountName">
    <div class="account-line">
      <div class="min-w-0">
        <h3 class="truncate font-semibold" :title="accountName">{{ accountName }}</h3>
        <div class="drive-note account-info">
          <span v-if="account.uid">UID {{ account.uid }}</span>
          <span v-if="space" class="mobile-space">剩余 {{ space }}</span>
        </div>
      </div>
      <div class="account-health">
        <span class="drive-health" :data-state="poolHealth.state" :title="account.pool?.checkedAt ? '上次检查：' + checkTime(account.pool.checkedAt) : ''">{{ poolWorking ? '处理中…' : poolHealth.label }}</span>
        <p v-if="(poolHealth.state === 'cooldown' || poolHealth.state === 'throttled') && account.pool?.retryAt" class="drive-note">{{ checkTime(account.pool.retryAt) }} 后重试</p>
      </div>
      <div class="desktop-space" :title="account.summary?.checkedAt ? '资料更新于 ' + checkTime(account.summary.checkedAt) : ''">{{ space || '—' }}</div>
      <div class="slots" title="已占用名额 / 每个账号的上限，含准备中和暂时保留的名额">
        <span v-if="(sharedConfigs || 0) > 1" class="drive-note mr-1" :title="`同一 UID 的 ${sharedConfigs} 份配置共用播放名额`">共享名额</span>
        <span v-else class="mobile-label drive-note">名额</span>
        <template v-if="account.uid && account.pool"><b :class="{ 'drive-alert':overCapacity }">{{ account.pool.sessions }}</b> / {{ maxSessions }}</template>
        <span v-else>—</span>
      </div>
      <div ref="relayControl" class="account-relay">
        <span class="mobile-label drive-note">ED2K 中转</span>
        <SettingSwitch class="relay-control" hide-label trailing deferred :label="`允许「${accountName}」参与 ED2K 离线中转`"
          :model-value="!!account.ed2kRelayEnabled" :disabled="relayDisabled"
          :busy="poolBusy" :described-by="account.ed2kRelayEligible ? undefined : relayHintID"
          @update:model-value="emit('poolRelay', $event)" />
        <span v-if="quota?.known" class="drive-note tabular-nums" :class="{ 'drive-caution': cooling || (quota.surplus ?? 0) <= 0 }"
          :title="quota.checkedAt ? `配额校准于 ${checkTime(quota.checkedAt)}（${quotaHint}）` : quotaHint">
          {{ cooling ? '冷却中' : `余量 ${(quota.surplus ?? 0).toLocaleString('zh-CN')}` }}
        </span>
        <span v-if="!account.ed2kRelayEligible" :id="relayHintID" class="drive-note relay-hint">{{ account.ed2kRelayHint || '暂不可用' }}</span>
      </div>
      <div class="account-tools">
        <template v-if="mode === 'enabled'">
          <button v-if="needsLogin" :disabled="disabled" class="drive-link" @click="openLogin()">{{ account.configured ? '重新登录' : '扫码登录' }}</button>
          <button v-else-if="directoryIssue" :disabled="disabled" class="drive-link" @click="selectDirectory">{{ needsDirectory ? '设置目录' : '修改目录' }}</button>
        </template>
        <button ref="menuTrigger" type="button" class="drive-more" aria-label="更多操作" :popovertarget="menuID"><P115Icon name="more" /></button>
      </div>
    </div>
    <div v-if="account.recycleClean?.enabled && recycleIssue" class="cleanup-warning">
      <span class="flex min-w-0 items-start gap-1.5"><P115Icon name="warning" />回收站清理：{{ recycleIssue }}</span>
      <button type="button" class="drive-link" :disabled="disabled" @click="recycleOpen = true">查看设置</button>
    </div>
    <div v-if="cleanupCount > 0" class="cleanup-warning">
      <span class="flex min-w-0 items-start gap-1.5"><P115Icon name="warning" />有 {{ cleanupCount }} 个中转临时目录待清理</span>
      <button ref="cleanupButton" type="button" class="drive-link" :disabled="disabled" @click="emit('poolCleanupRetry')">重试清理</button>
    </div>
    <p v-if="overCapacity" class="drive-alert mt-2">超过当前上限，已有会话保留</p>
    <p v-if="notice || poolNotice" role="status" class="drive-note mt-2" :class="{ 'drive-caution': notice && noticeWarning }">{{ notice || poolNotice }}</p>
    <p v-if="(error && !confirmation && rename === undefined && !selecting) || poolError" role="alert" class="drive-alert mt-2">{{ poolError || error }}</p>
  </article>
  <div :id="menuID" ref="menu" popover="auto" role="group" aria-label="账号操作" class="account-menu" @toggle="menuChanged" @keydown.esc.prevent="closeMenu" @click.capture="e => { if ((e.target as HTMLElement).closest('button')) closeMenu() }">
    <template v-if="!account.primary">
      <div v-if="account.configured || account.recycleClean?.enabled" class="drive-note px-3 py-2">
        <p v-if="account.configured">{{ [account.summary?.vip === 'vip' ? 'VIP' : account.summary?.vip === 'normal' ? '普通用户' : '', loginClientLabel(account.loginClient || '')].filter(Boolean).join(' · ') }}</p>
        <p v-if="account.playbackParentCid">秒传目录：{{ account.playbackParentCid === '0' ? '根目录' : `CID ${account.playbackParentCid}` }}</p>
        <p v-if="account.recycleClean?.enabled">回收站清理：{{ account.recycleClean.cron }} <span v-if="recycleIssue" class="drive-caution">{{ recycleIssue }}</span></p>
      </div>
      <button v-if="account.configured && !needsDirectory" :disabled="disabled" @click="check">检测账号</button>
      <button v-if="!needsLogin || mode !== 'enabled'" :disabled="disabled" @click="openLogin">{{ account.configured ? '重新登录' : '扫码登录' }}</button>
      <button :disabled="disabled" @click="error = ''; rename = account.name">修改名称</button>
      <button v-if="!needsLogin && (!directoryIssue || mode !== 'enabled')" :disabled="disabled" @click="selectDirectory">{{ needsDirectory ? '设置秒传目录' : '修改秒传目录' }}</button>
      <button :disabled="disabled" @click="recycleOpen = true">回收站定时清理</button>
      <hr />
      <button v-if="mode === 'enabled'" :disabled="disabled" @click="changeMode('draining')">暂停新分配</button>
      <button v-else :disabled="disabled" @click="changeMode('enabled')">{{ mode === 'disabled' ? '启用账号' : '恢复分配' }}</button>
      <button v-if="mode !== 'disabled'" :disabled="disabled" @click="changeMode('disabled')">禁用账号</button>
    </template>
    <button v-else :disabled="disabled" @click="recycleOpen = true">回收站定时清理</button>
    <hr />
    <button v-if="account.configured" :disabled="disabled" class="drive-alert" @click="confirmMutation('clear')">清除登录信息</button>
    <button :disabled="disabled" class="drive-alert" @click="confirmMutation('delete')">{{ account.primary ? '删除主账号配置' : '删除账号' }}</button>
  </div>
  <P115RecycleCleanDialog v-if="recycleOpen" :token="token" :account="account" :account-name="accountName" :logged-in="recycleLoggedIn"
    @close="recycleOpen = false" @changed="emit('changed')" @saved="finishRecycle()" @stale="finishRecycle" />
  <P115ActionDialog v-if="rename !== undefined" title="修改名称" :busy="busy" @close="rename = undefined">
    <form class="space-y-4" @submit.prevent="rename?.trim() && saveName(rename.trim())">
      <label class="block">名称<input v-model="rename" autofocus required maxlength="50" :disabled="busy" class="mt-2 block w-full rounded-lg border border-slate-200 bg-transparent px-3 py-2 dark:border-slate-700" /></label>
      <p v-if="error" role="alert" class="text-red-600 dark:text-red-400">{{ error }}</p>
      <div class="flex justify-end gap-3"><button type="button" :disabled="busy" @click="rename = undefined">取消</button><button :disabled="busy || !rename?.trim()" class="rounded-lg bg-blue-600 px-4 py-2 text-white disabled:opacity-40">保存名称</button></div>
    </form>
  </P115ActionDialog>
  <P115ActionDialog v-if="poolDisable !== undefined" :title="'禁用 ' + account.name + '？'" @close="poolDisable = undefined">
    <p>禁用后拒绝使用此配置的后续取链。已签发的直链无法立即撤回。</p><p class="text-slate-500">网盘文件不会删除。</p><template #footer><button class="px-3 py-2 text-sm" @click="poolDisable = undefined">取消</button><button :disabled="disabled" class="rounded-lg bg-red-600 px-4 py-2 text-sm text-white disabled:opacity-40" @click="confirmDisable">确认禁用</button></template>
  </P115ActionDialog>
  <P115QRDialog v-if="login" :token="token" :account-id="account.id" :account-name="accountName" :primary="account.primary" :needs-directory="needsDirectory" :revision="account.revision" @connected="loggedIn" @close="login = false; emit('changed')" @changed="emit('changed')" />
  <P115ActionDialog v-if="confirmation" :title="confirmation === 'clear' ? '清除登录信息' : '删除账号配置'" :busy="busy" @close="confirmation = ''">
    <p v-if="account.primary">{{ confirmation === 'clear' ? '清除主账号凭据后，资源管理与使用主网盘的新播放请求将暂停，重新登录后恢复。' : '删除主账号后，资源管理与使用主网盘的新播放请求将暂停；需要重新创建主账号并配置各功能目录。' }}</p>
    <p v-else>{{ confirmation === 'clear' ? '清除“' + account.name + '”的登录凭据后，新取链将尝试池内其他可用账号。' : '删除“' + account.name + '”配置后，新取链将尝试池内其他可用账号。' }}</p>
    <p class="text-slate-500">不会删除网盘文件。</p>
    <p v-if="error" role="alert" class="text-red-600">{{ error }}</p>
    <template #footer><button :disabled="busy" class="px-4 py-2 text-sm" @click="confirmation = ''">取消</button><button :disabled="busy" class="rounded-lg bg-red-600 px-4 py-2 text-sm text-white disabled:opacity-40" @click="applyMutation">{{ busy ? '处理中…' : confirmation === 'clear' ? '确认清除' : '确认删除' }}</button></template>
  </P115ActionDialog>
  <P115DirectoryDialog v-if="selecting" :token="token" :account-id="account.id" :endpoint="'accounts/' + account.id + '/paths'" :title="(needsDirectory ? '设置 ' : '修改 ') + account.name + ' 的秒传目录'" :description="(needsDirectory ? '设置秒传目录后才能参与调度。' : '') + '秒传文件直接保存到所选目录，不创建子目录，文件由你手动清理。可明确选择根目录。'" :saving="busy" :save-error="error" :confirm-label="needsDirectory ? '保存目录并完成配置' : '保存目录'" @close="selecting = false" @select="saveDirectory" />
</template>

<style scoped>
.cleanup-warning { display:flex; align-items:center; flex-wrap:wrap; gap:4px 12px; margin-top:8px; padding:4px 10px; border-radius:8px; font-size:13px; color:rgb(var(--status-warning)); background:rgb(var(--status-warning-surface)); }
.pool-row { padding:16px 0; font-size:14px; }
.pool-row ~ .pool-row { border-top:1px solid rgb(var(--line-default)); }
.account-info,.account-tools { display:flex; align-items:center; gap:10px; flex-wrap:wrap; }
.account-info { overflow-wrap:anywhere; row-gap:0; }
.account-info span,.mobile-label { font-variant-numeric:tabular-nums; }
.account-tools { justify-content:flex-end; gap:6px; margin-right:-7px; }
.mobile-space,.mobile-label { display:none; }
.slots { color:rgb(var(--content-secondary)); font-variant-numeric:tabular-nums; }
.slots b:not(.drive-alert) { color:rgb(var(--content-primary)); font-weight:600; }
.account-menu { position:fixed; inset:auto; margin:0; width:min(204px,calc(100vw - 24px)); max-height:calc(100dvh - 24px); overflow:auto; padding:6px; border:1px solid rgb(var(--line-default)); border-radius:12px; background:rgb(var(--surface-card)); color:rgb(var(--content-primary)); box-shadow:0 10px 36px rgb(15 23 42 / .16); font-size:14px; overflow-wrap:anywhere; }
.account-menu button { display:block; width:100%; padding:9px 12px; text-align:left; border-radius:7px; }
.account-menu button:hover:not(:disabled),.account-menu button:focus-visible { background:rgb(var(--surface-hover)); }
.account-menu button:disabled { opacity:.45; }
.account-menu hr { margin:5px; border-color:rgb(var(--line-default)); }
.account-relay { display:flex; flex-wrap:wrap; align-items:center; gap:3px 9px; overflow-wrap:anywhere; }
.relay-hint { flex:1 1 78px; }
@container drive (max-width:760px){
  .account-relay { grid-column:1/-1; }
  .account-relay .relay-control { order:1; }
  .account-relay .relay-hint { order:2; flex-basis:100%; }
  .account-relay .mobile-label { margin-right:auto; }
  .desktop-space { display:none; }
  .mobile-space,.mobile-label { display:inline; }
  .account-tools { grid-area:1/2; align-self:start; }
  .account-health { grid-area:2/1; }
  .slots { grid-area:2/2; text-align:right; }
  .mobile-label { margin-right:6px; }
}
</style>
