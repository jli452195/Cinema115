<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import P115StatusFilters from './P115StatusFilters.vue'
import { poolCapacity, poolGroup } from '../utils/p115Overview'
import { memberRequest } from '../types/memberPlayback'
import type { P115Account } from '../types/p115Accounts'
import type { DynamicPoolSettings, DynamicPoolSnapshot } from '../types/dynamicPool'
import { poolHealthLabel } from '../types/dynamicPool'
import P115ManagedAccountCard from './P115ManagedAccountCard.vue'
import DynamicPoolSettingsDrawer from './DynamicPoolSettingsDrawer.vue'
import P115Icon from './P115Icon.vue'

const props = defineProps<{ token: string; adding: boolean; loginAccountId: string }>()
const emit = defineEmits<{ add: []; loginStarted: []; accountsChanged: [accounts: P115Account[]] }>()
const snapshot = ref<DynamicPoolSnapshot>(), refreshing = ref(false), refreshError = ref('')
const settingsOpen = ref(false)
const pendingAccount = ref(''), accountError = ref<{ id: string; message: string }>(), accountNotice = ref<{ id: string; message: string }>(), notice = ref('')
const accounts = computed(() => snapshot.value?.accounts || [])
const query = ref(''), onlyIssues = ref(false)
const capacity = computed(() => poolCapacity(accounts.value, snapshot.value?.settings.maxSessions ?? 0))
const visibleAccounts = computed(() => {
  const term = query.value.trim().toLowerCase()
  return accounts.value.filter(a => (!onlyIssues.value || poolGroup(a) === 'issue') &&
    (!term || a.name.toLowerCase().includes(term) || a.uid?.includes(term)))
})
function resetFilters() { query.value = ''; onlyIssues.value = false }
function addAccount() { resetFilters(); emit('add') }
const summary = computed(() => {
  const { ready, available, pending } = capacity.value
  if (!ready) return pending ? '等待账号检查' : '暂无可分配账号'
  return available ? `还可分配 ${available} 个名额` : '播放名额已满'
})
const lifecycle = new AbortController()
const interactingAccounts = new Set<string>()
let loadController: AbortController | undefined, sequence = 0, timer: ReturnType<typeof setInterval> | undefined, noticeTimer: ReturnType<typeof setTimeout> | undefined
function notify(message: string, id?: string) {
  clearTimeout(noticeTimer)
  if (id) accountNotice.value = { id, message }
  else notice.value = message
  noticeTimer = setTimeout(() => {
    if (id && accountNotice.value?.id === id && accountNotice.value.message === message) accountNotice.value = undefined
    else notice.value = ''
  }, 5000)
}
function invalidateRead() { sequence++; loadController?.abort(); refreshing.value = false }
async function load(force = false) {
  if (pendingAccount.value || (refreshing.value && !force)) return
  invalidateRead()
  const current = sequence, controller = new AbortController()
  loadController = controller; refreshing.value = true
  try {
    const data = await memberRequest(props.token, AbortSignal.any([lifecycle.signal, controller.signal, AbortSignal.timeout(15000)]), '/pool') as DynamicPoolSnapshot
    if (lifecycle.signal.aborted || current !== sequence) return
    // 被动刷新不能打断扫码、目录选择或待确认操作。
    if (!force && interactingAccounts.size) data.accounts = data.accounts.map(a => interactingAccounts.has(a.id) ? accounts.value.find(old => old.id === a.id) || a : a)
    for (const feedback of [accountError, accountNotice]) {
      if (!feedback.value) continue
      const previous = accounts.value.find(a => a.id === feedback.value?.id), latest = data.accounts.find(a => a.id === feedback.value?.id)
      if (!latest || latest.revision !== previous?.revision || latest.pool?.state !== previous?.pool?.state || latest.pool?.mode !== previous?.pool?.mode) feedback.value = undefined
    }
    snapshot.value = data; refreshError.value = ''; emit('accountsChanged', data.accounts)
  } catch (e) { if (!lifecycle.signal.aborted && current === sequence && !controller.signal.aborted) refreshError.value = e instanceof Error ? e.message : '读取共享池失败' }
  finally { if (current === sequence) refreshing.value = false }
}
const poolPaths = { check: '/check', mode: '', relay: '/ed2k-relay', cleanup: '/ed2k-relay/retry-cleanup' }
type PoolChange = { action: 'check' } | { action: 'cleanup' } | { action: 'mode'; mode: string } | { action: 'relay'; enabled: boolean }
async function updateAccount(account: P115Account, change: PoolChange, revision = account.revision) {
  if (pendingAccount.value || !snapshot.value) return
  if (accounts.value.find(a => a.id === account.id)?.revision !== revision) {
    accountError.value = { id: account.id, message: '账号配置已变化，请重新发起操作' }; return
  }
  if (change.action === 'mode' || change.action === 'check') onlyIssues.value = false
  notice.value = ''
  invalidateRead(); pendingAccount.value = account.id; accountError.value = undefined; accountNotice.value = undefined
  try {
    const path = `/pool/${encodeURIComponent(account.id)}${poolPaths[change.action]}`
    const body = change.action === 'mode' ? { mode: change.mode }
      : change.action === 'relay' ? { enabled: change.enabled, revision }
        : change.action === 'cleanup' ? { revision } : {}
    const data = await memberRequest(props.token, lifecycle.signal, path, body) as { accounts: P115Account[]; retried?: number; skipped?: number }
    if (lifecycle.signal.aborted) return
    snapshot.value = { ...snapshot.value, accounts: data.accounts }; emit('accountsChanged', data.accounts)
    if (change.action === 'cleanup') {
      const { retried, skipped } = data
      if (!retried && skipped) notify(`有 ${skipped} 项清理状态已变化，暂未重排，已刷新最新状态。`, account.id)
      else if (!retried) notify('暂无可重排的清理任务，已刷新最新状态。', account.id)
      else if (skipped) notify(`已重新安排 ${retried} 项清理，另有 ${skipped} 项状态已变化未重排。`, account.id)
      else notify(`已重新安排 ${retried} 项中转目录清理，后台正在处理。`, account.id)
      return
    }
    if (change.action === 'relay') {
      notify(change.enabled ? '已开启 ED2K 离线中转' : '已关闭 ED2K 离线中转', account.id)
      return
    }
    const latest = data.accounts.find(a => a.id === account.id)
    // HTTP 成功不代表健康检查通过。
    const message = change.action === 'check'
      ? latest?.revision !== account.revision ? '账号配置已变化，已刷新最新状态，请重新检查' : `检查结果：${poolHealthLabel(latest?.pool?.state)}`
      : change.mode === 'draining' ? '已暂停新分配，已有播放不受影响。'
        : change.mode === 'disabled' ? '已禁用账号。' : '已恢复分配。'
    if (change.action === 'check' && (latest?.revision !== account.revision || ['invalid_credentials', 'invalid_directory', 'cooldown', 'throttled'].includes(latest?.pool?.state || ''))) accountError.value = { id: account.id, message }
    else accountNotice.value = { id: account.id, message }
  } catch (e) { if (!lifecycle.signal.aborted) accountError.value = { id: account.id, message: e instanceof Error ? e.message : '操作失败，请重试' } }
  finally { pendingAccount.value = ''; if (!lifecycle.signal.aborted) void load(true) }
}
function saved(settings: DynamicPoolSettings) {
  invalidateRead()
  accountNotice.value = undefined
  if (snapshot.value) snapshot.value = { ...snapshot.value, settings }
  settingsOpen.value = false; notify('池设置已保存'); void load(true)
}
defineExpose({ refresh: () => load(true), refreshing })
onMounted(() => {
  void load()
  timer = setInterval(() => { if (!document.hidden) void load() }, 10000)
})
onBeforeUnmount(() => {
  lifecycle.abort(); invalidateRead(); clearInterval(timer); clearTimeout(noticeTimer)
})
</script>
<template>
  <section id="pool" class="drive-stack" aria-label="共享小号池">
    <header v-if="!snapshot || accounts.length" class="drive-line pool-header">
      <div class="pool-title">
        <h2 :class="{ 'hidden sm:block':accounts.length > 1 || (capacity.ready && !capacity.available) }">共享小号</h2>
        <span v-if="accounts.length > 1" class="pool-summary" :class="{ 'drive-caution': !capacity.available && !capacity.pending }">{{ summary }}</span>
        <span v-else-if="capacity.ready && !capacity.available" class="drive-caution text-sm">播放名额已满</span>
      </div>
      <div class="flex gap-2">
        <button :disabled="!snapshot || !!pendingAccount" class="drive-btn" aria-label="调度设置" @click="settingsOpen = true"><P115Icon name="settings" /><span class="hidden sm:inline">调度设置</span><span class="sm:hidden">设置</span></button>
        <button :disabled="adding || !snapshot || !!pendingAccount" aria-label="添加共享小号" class="drive-btn primary-button-accent" @click="addAccount"><P115Icon name="plus" />{{ adding ? '添加中…' : '添加小号' }}</button>
      </div>
    </header>
    <p v-if="refreshError" role="alert" class="drive-alert text-sm">{{ snapshot ? '状态刷新失败，显示上次成功更新的数据。' : '读取共享池失败。' }}{{ refreshError }} <button :disabled="refreshing || !!pendingAccount" class="drive-btn" @click="load(true)">重试</button></p>
    <p v-if="!snapshot && !refreshError" role="status" class="drive-note">正在读取共享池…</p>
    <template v-if="snapshot && accounts.length">
      <p v-if="snapshot.settings.ed2kRelayMode === 'primary_only'" class="drive-note">当前调度策略为仅使用主账号，小号 ED2K 中转已暂停。</p>
      <P115StatusFilters v-if="accounts.length >= 6 || query || onlyIssues" v-model:only-issues="onlyIssues" v-model:query="query" placeholder="搜索名称或 UID" :issues="capacity.issues" :search="accounts.length >= 6" />
      <div v-if="visibleAccounts.length" class="pool-accounts drive-panel">
        <div class="account-line pool-head" aria-hidden="true"><span>账号</span><span>状态</span><span>剩余空间</span><span>播放名额</span><span>ED2K 中转</span><span class="text-right">操作</span></div>
        <P115ManagedAccountCard v-for="account in visibleAccounts" :key="account.id" :account="account" :token="token"
          :max-sessions="snapshot.settings.maxSessions" :shared-configs="capacity.uids.get(account.uid)?.count"
          :pool-busy="!!pendingAccount" :pool-working="pendingAccount === account.id"
          :pool-error="accountError?.id === account.id ? accountError.message : ''"
          :pool-notice="accountNotice?.id === account.id ? accountNotice.message : ''"
          :start-login="loginAccountId === account.id" @login-started="emit('loginStarted')"
          @interaction="editing => editing ? interactingAccounts.add(account.id) : interactingAccounts.delete(account.id)"
          @changed="load(true)" @pool-mode="(mode, revision) => updateAccount(account, { action: 'mode', mode }, revision)"
          @pool-cleanup-retry="updateAccount(account, { action: 'cleanup' })"
          @pool-relay="enabled => updateAccount(account, { action: 'relay', enabled })"
          @pool-check="updateAccount(account, { action: 'check' })" />
      </div>
      <div v-else class="drive-panel text-center text-sm">没有匹配的小号 <button class="drive-link ml-2" @click="resetFilters">清除筛选</button></div>
    </template>
    <div v-else-if="snapshot" class="drive-panel text-center">
      <h3 class="font-semibold">共享池还没有小号</h3><p class="drive-note my-3">登录并设置秒传目录后，小号就能分配给用户播放。</p>
      <p v-if="snapshot.settings.ed2kRelayMode === 'pool_only'" class="drive-caution mb-3 text-sm">当前 ED2K 中转仅使用小号池。请添加并授权小号或修改调度策略，任务不会回退主账号。</p>
      <div class="flex flex-wrap justify-center gap-2">
        <button :disabled="!!pendingAccount" class="drive-btn" @click="settingsOpen = true"><P115Icon name="settings" />调度设置</button>
        <button :disabled="adding" aria-label="添加共享小号" class="drive-btn primary-button-accent" @click="addAccount">添加第一个小号</button>
      </div>
    </div>
    <p v-if="notice" role="status" class="drive-note">{{ notice }}</p>
  </section>
  <DynamicPoolSettingsDrawer v-if="settingsOpen && snapshot" :token="token" :settings="snapshot.settings" @close="settingsOpen = false" @saved="saved" />
</template>

<style scoped>
.pool-title { display:flex; flex-wrap:wrap; align-items:baseline; gap:6px 14px; }
h2 { font-size:17px; font-weight:600; }
.pool-summary { font-size:14px; color:rgb(var(--content-secondary)); }
.pool-accounts.drive-panel { container:drive / inline-size; padding-block:0; }
.pool-head { padding:13px 0; border-bottom:1px solid rgb(var(--line-default)); font-size:13px; color:rgb(var(--content-secondary)); }
@container drive (max-width:760px){ .pool-head.account-line { display:none; } }
@media(max-width:639px){
  .pool-header { gap:6px; }
  .pool-title h2,.pool-summary:not(.drive-caution) { font-size:14px; font-weight:600; color:rgb(var(--content-primary)); }
  .pool-header .drive-btn { font-size:13px; padding:6px 9px; gap:4px; }
}
@media(max-width:365px){ .pool-header .drive-btn svg { display:none; } }
</style>
