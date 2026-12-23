<script setup lang="ts">
import { createDialogLifecycle } from '../lib/dialog-lifecycle'
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from 'vue'
import type { SecondaryEmbyView } from '../types/embySecondary'
import MemberAccounts from './MemberAccounts.vue'
import InlineNoteEditor from './InlineNoteEditor.vue'
import SegmentedControl from './SegmentedControl.vue'
import { accountSummary } from '../lib/member-directory'
import EmbyUserAvatar from './EmbyUserAvatar.vue'
import MemberDriveSourceIcon from './MemberDriveSourceIcon.vue'
import MemberProxyPlaybackSwitch from './MemberProxyPlaybackSwitch.vue'
import { vAmbientVisibility } from '../directives/ambientVisibility'
import { saveMemberNote, type EmbyAccountLibraries, memberRequest, memberStage, memberEmbyLabel, type MemberBindingResult, type MemberProxyPlaybackState, type MemberPlayback } from '../types/memberPlayback'
import type { PlaybackActivity, PlaybackCardSummary } from '../types/userPlayback'

const props = defineProps<{ token: string; secondaries: SecondaryEmbyView[]; members: MemberPlayback[]; member: MemberPlayback; disabled: boolean; deleteDisabled?: boolean; playback?: PlaybackCardSummary; playbackStale?: boolean; playbackActivity?: PlaybackActivity }>()
const activity = computed(() => props.playbackActivity || 'idle')
const activityPhase = computed(() => {
 let hash = 0
 for (const char of props.member.userId) hash = (Math.imul(hash, 31) + char.charCodeAt(0)) >>> 0
 return { '--playback-delay-a': `-${hash % 7000}ms`, '--playback-delay-b': `-${(Math.imul(hash, 17) >>> 0) % 11000}ms` }
})
const emit = defineEmits<{ librariesUpdated: [data: EmbyAccountLibraries]; snapshot: [result: MemberBindingResult]; proxyPlayback: [state: MemberProxyPlaybackState]; driveChecked: [member: MemberPlayback]; busy: [value: boolean]; dirty: [value: boolean, leave: () => Promise<boolean>]; children: [owner: string]; delete: [id: string]; refresh: []; sessions: [userId: string, event: MouseEvent] }>()
interface Values { source: string; accountId: string; childLimit: number }
function values(m: MemberPlayback): Values { return { source: m.source || 'primary', accountId: '', childLimit: m.childLimit || 0 } }
const initial = ref(values(props.member)), source = ref(props.member.source || 'primary')
const childLimit = ref(props.member.childLimit || 0), action = ref(''), error = ref(''), notice = ref('')
const lifecycle = new AbortController()
const accountBusy = ref(false)
function markAccountBusy(value: boolean) { accountBusy.value = value; emit('busy', value) }
const locked = computed(() => !!action.value || accountBusy.value || props.disabled)
const draft = computed<Values>(() => ({ source: source.value, accountId: '', childLimit: Number(childLimit.value) }))
const settingsChanged = computed(() => JSON.stringify(draft.value) !== JSON.stringify(initial.value))
const state = computed(() => props.member.childRevoked ? '共享已撤销' : props.member.childDisabled ? '所有者已停用登录' : props.member.childPaused ? '所有者已暂停播放' : props.member.driveStatus?.message || memberStage(props.member))
const identity = computed(() => props.member.playbackOnly ? '播放子账号' : props.member.administrator ? '管理员' : props.member.createdByCinema ? '邀请注册用户' : 'Emby 原有账号')
const available = computed(() => !props.member.boundToMemberId && (props.member.embyState === 'active' || props.member.embyState === 'disabled'))
const editable = computed(() => available.value && !props.member.playbackOnly && !props.member.ownerUserId && !props.member.childRevoked)
const canEditNote = computed(() => editable.value && props.member.provisioned !== false && !!props.member.userId && !!props.member.embyId)
const summary = computed(() => accountSummary(props.member))
const accountCount = computed(() => (props.member.bindings?.length || 0) + 1)
const subtitle = computed(() => {
 const m = props.member
 if (m.playbackOnly) return `${identity.value} · 所有者 ${m.ownerName || m.ownerUserId || '待核实'}`
 return identity.value + (accountCount.value > 1 ? ` · ${accountCount.value} 个 Emby 账号` : '')
})
function bindingBusy(value: boolean) {
 action.value = value ? 'binding' : ''
 if (value) { error.value = ''; notice.value = '' }
 emit('busy', value)
}
const canToggleProxy = computed(() => editable.value && !props.member.administrator && props.member.provisioned !== false)
const embyDisabled = computed(() => props.member.embyState === 'disabled' || props.member.disabled)
const accountLabel = computed(() => ({ active: '账号正常', disabled: '已停用', deleted: '已删除', missing: '待核实', other_server: '其他服务', unknown: '待核实' })[props.member.embyState || 'unknown'])
const accountHint = computed(() => {
 if (props.member.boundToMemberId) return `未找到主成员 ${props.member.boundToMemberName || props.member.boundToMemberId}，请重新核实关联。`
 switch (props.member.embyState) {
  case 'deleted': return 'Emby 用户已删除，本地关联待清理。'
  case 'missing': return '用户列表中未找到原用户 ID，尚未确认删除，请重新核实。'
  case 'other_server': return '此记录属于其他 Emby 服务，请切回原服务核实。'
  default: return '暂时无法核实 Emby 状态，原业务配置仍保留。'
 }
})
const savedSource = computed(() => props.member.playbackOnly ? 'personal_shared' : props.member.source || 'primary')
const sourceLabel = computed(() => ({ primary: '主网盘', assigned: '动态共享池', personal: '个人网盘', personal_shared: '所有者个人网盘' })[savedSource.value] || '待核实来源')
const poolScheduled = computed(() => savedSource.value === 'assigned' && props.member.driveStatus?.state === 'ready' && !props.member.driveStatus.checkedAt && !props.member.childRevoked && !props.member.childDisabled && !props.member.childPaused)
const statusText = computed(() => poolScheduled.value ? '播放时自动分配' : state.value)
const statusTone = computed(() => {
 if (props.member.childRevoked || props.member.childDisabled || props.member.childPaused) return 'warning'
 if (poolScheduled.value) return 'scheduled'
 if (props.member.driveStatus?.state === 'ready' && props.member.driveStatus.checkedAt) return 'success'
 if (['error', 'invalid_login', 'invalid_directory', 'unavailable'].includes(props.member.driveStatus?.state || '')) return 'error'
 return 'muted'
})
const usage = computed(() => props.member.childUsed === undefined ? '未读取' : String(props.member.childUsed))
const checkedTime = computed(() => {
 const value = props.member.driveStatus?.checkedAt
 if (!value) return ''
 const date = new Date(value)
 return Number.isNaN(date.getTime()) ? '' : date.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
})
const sourceOptions = computed(() => [
 { value: 'primary', label: '主网盘', description: '使用管理员配置的主网盘' },
 { value: 'assigned', label: '动态共享池', description: '优先沿用原账号，新增名额不足或确认故障时切换' },
 ...(!props.member.administrator ? [{ value: 'personal', label: '个人网盘', description: '由本人在个人中心扫码绑定' }] : []),
])
const dialog = ref<HTMLDialogElement>(), trigger = ref<HTMLButtonElement>(), closeButton = ref<HTMLButtonElement>(), continueButton = ref<HTMLButtonElement>()
const opened = ref(false), dialogID = useId()
const tab = ref('accounts')
const tabs = computed(() => [
 { label: 'Emby 账号与媒体库', count: accountCount.value, value: 'accounts' },
 { label: '115 与设置', value: 'settings' },
])
const accounts = ref<InstanceType<typeof MemberAccounts>>()
const note = ref<InstanceType<typeof InlineNoteEditor>>()
const body = ref<HTMLElement>()
const changed = computed(() => opened.value && !!(settingsChanged.value || accounts.value?.dirty || note.value?.dirty))
const pending = ref<(() => void) | null>(null)
let resolveLeave: ((allow: boolean) => void) | undefined
const showingAccounts = computed(() => editable.value && tab.value === 'accounts')
const hint = computed(() => {
 if (changed.value) return '有未保存的修改'
 if (showingAccounts.value) return accounts.value?.hint
 return editable.value ? '修改播放来源将同步生效于名下所有关联账号' : available.value ? '共享状态由所有者管理' : '仅查看保留的业务关联'
})
const dialogLifecycle = createDialogLifecycle()
let backdropStarted = false
let lastField: HTMLElement | null = null

watch(changed, value => emit('dirty', value, requestLeave), { flush: 'sync' })
watch(() => props.member, member => { if (!settingsChanged.value) reset(member) })
function reset(member: MemberPlayback) {
 initial.value = values(member); source.value = member.source || 'primary'; childLimit.value = member.childLimit || 0
}
function cancel() { reset(props.member); error.value = ''; notice.value = '' }
async function openDialog() {
 if (locked.value || opened.value) return
 cancel(); tab.value = 'accounts'; pending.value = null; lastField = null; dialogLifecycle.acquire(trigger.value)
 opened.value = true
 await nextTick()
 if (lifecycle.signal.aborted) return
 dialog.value?.showModal(); closeButton.value?.focus({ preventScroll: true })
}
function closeDialog() {
 resolveLeave?.(true); resolveLeave = undefined
 dialog.value?.close(); opened.value = false; pending.value = null
 dialogLifecycle.release()
 if (!trigger.value?.getClientRects().length) document.querySelector<HTMLInputElement>('.users-search input')?.focus({ preventScroll: true })
}
function guard(go: () => void) {
 if (locked.value || pending.value) return
 if (!changed.value) { go(); return }
 pending.value = go
 void nextTick(() => continueButton.value?.focus({ preventScroll: true }))
}
// 浏览器回退也使用当前浮层底部的确认区，避免原生确认框叠在上方。
function requestLeave() {
 if (locked.value || pending.value) return Promise.resolve(false)
 if (!changed.value) return Promise.resolve(true)
 return new Promise<boolean>(resolve => {
  resolveLeave = resolve
  guard(closeDialog)
 })
}
function requestClose() {
 if (pending.value) continueEditing()
 else guard(closeDialog)
}
function changeTab(value: string) {
 if (tab.value === value) return
 guard(() => {
  tab.value = value
  error.value = ''; notice.value = ''
  if (body.value) body.value.scrollTop = 0
 })
}
function discard() {
 const go = pending.value
 if (locked.value || !go) return
 pending.value = null
 cancel()
 if (go !== closeDialog) {
  if (note.value?.dirty) note.value.cancel()
  if (accounts.value?.dirty) accounts.value.discard()
 }
 go()
}
function rememberField(event: FocusEvent) { if (event.target instanceof HTMLInputElement) lastField = event.target }
function continueEditing() {
 resolveLeave?.(false); resolveLeave = undefined
 pending.value = null
 void nextTick(() => {
  const target = lastField?.getClientRects().length ? lastField : closeButton.value
  target?.focus({ preventScroll: true })
 })
}
function rowClick(event: MouseEvent) {
 if (event.target instanceof Element && !event.target.closest('button, a, input, label')) void openDialog()
}
async function updateNote(value: string) {
 if (!canEditNote.value || locked.value) return false
 action.value = 'note'; emit('busy', true); error.value = ''; notice.value = ''
 try {
  const result = await saveMemberNote(props.token, lifecycle.signal, props.member.userId, value)
  if (lifecycle.signal.aborted) return false
  emit('snapshot', result)
  notice.value = '本地备注已保存。'
  return true
 } catch (e) {
  if (!lifecycle.signal.aborted) error.value = e instanceof Error ? e.message : '保存备注失败，请重试。'
  return false
 } finally { action.value = ''; emit('busy', false) }
}
function outsideDialog(event: MouseEvent) {
 if (event.target !== dialog.value || !dialog.value) return false
 const bounds = dialog.value.getBoundingClientRect()
 return event.clientX < bounds.left || event.clientX > bounds.right || event.clientY < bounds.top || event.clientY > bounds.bottom
}
function backdropClick(event: MouseEvent) { if (backdropStarted && outsideDialog(event)) void requestClose(); backdropStarted = false }
async function showChildren() {
 if (locked.value || changed.value) return
 closeDialog(); await nextTick(); emit('children', props.member.userId)
}
async function inspectDeletion() {
 if (locked.value || changed.value || props.deleteDisabled) return
 closeDialog(); await nextTick(); emit('delete', props.member.userId)
}
async function refreshAccount() {
 if (locked.value || changed.value) return
 if (opened.value) { closeDialog(); await nextTick() }
 emit('refresh')
}
async function mutate(suffix: string, body: object, save = false) {
 if (locked.value) return
 action.value = save ? 'save' : 'check'; emit('busy', true); error.value = ''; notice.value = ''
 try {
  const data = await memberRequest(props.token, lifecycle.signal, `/${encodeURIComponent(props.member.userId)}${suffix}`, body)
  if (lifecycle.signal.aborted) return
  const updated = (data.members as MemberPlayback[]).find(m => m.userId === props.member.userId)
  if (!updated) throw new Error('状态未返回，请刷新核查；请勿重复提交')
  // 检查只回填网盘状态，保存则用新快照替换本地业务字段。
  if (save) {
   reset(updated)
   emit('snapshot', data)
  } else emit('driveChecked', updated)
  notice.value = save ? '设置已保存。' : '已更新网盘检查结果。'
 } catch (e) { if (!lifecycle.signal.aborted) {
  error.value = e instanceof Error ? e.message : '操作失败，请重试'
 } }
 finally { action.value = ''; emit('busy', false) }
}
function save() {
 if (locked.value || pending.value || !editable.value) return
 if (showingAccounts.value) accounts.value?.submit()
 else if (settingsChanged.value) void mutate('/settings', { ...draft.value, expected: initial.value }, true)
}
onBeforeUnmount(() => {
 lifecycle.abort()
 if (opened.value) dialog.value?.close()
 dialogLifecycle.release(false)
 resolveLeave?.(false)
 emit('dirty', false, requestLeave); emit('busy', false)
})
</script>

<template>
 <article v-ambient-visibility @click="rowClick" class="user-card member-ui ambient-glow" :data-playback-activity="activity" :aria-label="member.embyName">
  <Transition name="member-activity">
   <span v-if="activity !== 'idle'" class="member-activity-light ambient-glow ambient-glow--playback" :class="{ 'is-playing': activity === 'playing' }" :style="activityPhase" aria-hidden="true" />
  </Transition>
  <header class="member-card-heading">
   <EmbyUserAvatar class="member-avatar" :token="token" :user-id="member.embyId" :name="member.embyName" :image-tag="available ? member.imageTag : undefined" />
   <div class="member-name">
    <div class="member-name-line">
     <h2 :title="member.note || member.embyName">{{ member.note || member.embyName }}</h2>
     <span v-if="member.note" class="member-muted truncate" :title="member.embyName">{{ member.embyName }}</span>
    </div>
    <p class="member-muted member-card-identity" :title="subtitle">
     <span>{{ subtitle }}</span><span v-if="embyDisabled" class="member-emby-disabled" title="需要在 Emby 中恢复账号">Emby 已停用</span>
    </p>
   </div>
  </header>
  <section v-if="available" class="member-drive-summary" aria-label="网盘摘要">
   <span class="member-source-icon" :class="`source-${savedSource}`"><MemberDriveSourceIcon :source="savedSource" /></span>
   <div class="member-source-copy">
    <p class="member-source-name" :title="sourceLabel">{{ sourceLabel }}</p>
    <p v-if="!playback" class="member-drive-state truncate" :title="statusText" :class="`tone-${statusTone}`"><span>{{ statusText }}</span><time v-if="checkedTime" class="member-checked-time member-muted" :datetime="member.driveStatus?.checkedAt"><span class="sr-only">最近检查时间：</span>{{ checkedTime }}</time></p>
    <button v-else :title="statusText" type="button" class="member-playback-link" :class="{ 'is-stale': playbackStale }" :aria-label="`${member.embyName}，${playbackStale ? '取链状态待核实' : playback.detail}，查看播放会话`" aria-haspopup="dialog" @click="emit('sessions', member.userId, $event)">
     <template v-if="!playbackStale"><span class="member-playback-label">{{ playback.label }}</span><span v-if="playback.name" class="member-playback-name" :title="playback.name">{{ playback.name }}</span><span v-if="playback.suffix" class="member-playback-suffix">{{ playback.suffix }}</span></template>
     <span v-else class="member-playback-label">取链状态待核实</span>
     <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><path d="m9 5 7 7-7 7" stroke-linecap="round" stroke-linejoin="round" /></svg>
    </button>
   </div>
  </section>
  <section v-else class="member-summary-warning truncate"><p class="truncate" :title="accountHint">{{ accountHint }}</p></section>
  <section class="member-emby" aria-label="Emby 账号摘要">
   <p class="truncate" :title="summary.title">{{ summary.title }}</p>
   <p class="member-muted truncate">{{ summary.detail }}</p>
  </section>
  <footer class="member-card-footer">
   <MemberProxyPlaybackSwitch v-if="canToggleProxy" :token="token" :user-id="member.userId" :name="member.embyName" :enabled="!member.proxyPlaybackDisabled" :revision="member.proxyPlaybackRevision || 0" :emby-disabled="embyDisabled" :disabled="disabled || !!action || opened || changed" @updated="emit('proxyPlayback', $event)" @busy="markAccountBusy" />
   <span v-else-if="available && member.embyState === 'active'" class="member-account-ok" role="img" aria-label="账号已启用" :title="memberEmbyLabel(member.embyState)"><svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7"><circle cx="12" cy="12" r="9" /><path d="m8 12 2.5 2.5 5-5" stroke-linecap="round" stroke-linejoin="round" /></svg></span>
   <span v-else class="member-account-badge" :class="member.embyState === 'disabled' ? 'is-disabled' : 'is-unverified'" :title="memberEmbyLabel(member.embyState)">{{ member.boundToMemberId ? '待核实' : accountLabel }}</span>
   <button ref="trigger" type="button" class="member-button member-button-secondary member-manage-button" :disabled="locked" :aria-label="`${available ? '管理用户' : '查看记录'} ${member.embyName}`" aria-haspopup="dialog" :aria-expanded="opened" :aria-controls="opened ? dialogID : undefined" @click.stop="openDialog">{{ available ? '管理用户' : '查看记录' }}</button>
  </footer>
 </article>

 <Teleport to="body">
  <dialog v-if="opened" :id="dialogID" ref="dialog" class="member-dialog member-ui" :aria-label="available ? '管理用户' : '查看记录'" @cancel.prevent="requestClose" @pointerdown="backdropStarted = outsideDialog($event)" @click="backdropClick">
   <form class="member-dialog-form" @submit.prevent="save" @focusin="rememberField">
    <header class="member-dialog-heading" :inert="!!pending">
     <div class="member-person">
      <EmbyUserAvatar class="member-avatar" :token="token" :user-id="member.embyId" :name="member.embyName" :image-tag="available ? member.imageTag : undefined" />
      <div class="member-name">
       <div class="member-name-line">
        <InlineNoteEditor v-if="canEditNote" ref="note" label="编辑本地备注" :note="member.note" :disabled="locked" :save="updateNote">
         <h2 :title="member.note || member.embyName">{{ member.note || member.embyName }}</h2>
         <span v-if="member.note" class="member-muted truncate" :title="member.embyName">{{ member.embyName }}</span>
        </InlineNoteEditor>
        <h2 v-else :title="member.embyName">{{ member.embyName }}</h2>
       </div>
       <p class="member-muted">{{ identity }} · {{ available ? sourceLabel : '待核实' }}<template v-if="canToggleProxy"> · {{ member.proxyPlaybackDisabled ? '反代已暂停' : '反代已开启' }}</template></p>
      </div>
     <button ref="closeButton" type="button" :disabled="!!action" class="member-button member-icon-button" aria-label="关闭用户管理" @click="requestClose"><svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="m6 6 12 12M6 18 18 6" /></svg></button>
     </div>
     <SegmentedControl v-if="editable" :options="tabs" label="用户管理分区" appearance="soft" density="compact" :model-value="tab" :disabled="locked" @update:model-value="changeTab" />
    </header>
    <div ref="body" class="member-dialog-body" :inert="!!pending">
     <MemberAccounts v-if="editable" v-show="showingAccounts" ref="accounts" :token="token" :member="member" :members="members" :secondaries="secondaries" :disabled="locked" :guard="guard"
       @busy="bindingBusy" @updated="emit('snapshot', $event)" @libraries-updated="emit('librariesUpdated', $event)" />
     <template v-if="!showingAccounts">
     <section v-if="!available" class="member-message member-message-warning"><p>{{ accountHint }}</p><p v-if="member.embyCheckedAt" class="member-caption">最近核查：{{ new Date(member.embyCheckedAt).toLocaleString('zh-CN') }}</p><button type="button" :disabled="locked" class="member-button member-button-text" @click="refreshAccount">重新核实</button></section>
     <fieldset v-if="editable" class="member-section" :disabled="locked || embyDisabled">
      <legend>115 播放来源<span class="member-muted">（名下全部 {{ accountCount }} 个 Emby 账号共享）</span></legend>
      <div class="member-source-options">
       <label v-for="option in sourceOptions" :key="option.value" class="member-source-option" :class="{ 'is-selected': source === option.value, 'is-locked': locked || embyDisabled }">
        <input v-model="source" type="radio" :name="`${dialogID}-source`" :value="option.value" :aria-label="option.label" />
        <span class="member-source-icon" :class="`source-${option.value}`"><MemberDriveSourceIcon :source="option.value" /></span>
        <span class="member-option-copy"><strong>{{ option.label }}</strong><span class="member-muted">{{ option.description }}</span></span>
        <svg class="member-radio-mark" aria-hidden="true" viewBox="0 0 24 24" fill="none"><circle cx="12" cy="12" r="9" stroke="currentColor" stroke-width="1.7" /><circle v-if="source === option.value" cx="12" cy="12" r="5" fill="currentColor" /></svg>
       </label>
      </div>
      <p v-if="source === 'assigned'" class="member-hint">全池不可用时暂停新取链，不会回退到主网盘。</p>
      <p v-if="source === 'personal'" class="member-hint">{{ member.personalDrive?.connected ? '个人网盘已连接，由本人管理。' : '待用户在个人中心扫码并选择目录。' }}</p>
      <p v-if="embyDisabled" class="member-hint tone-warning">Emby 已停用，恢复后可修改播放来源。</p>
     </fieldset>
     <section v-else-if="available && member.playbackOnly" class="member-section"><h3>播放来源</h3><div class="member-readonly-source"><span class="member-source-icon source-personal_shared"><MemberDriveSourceIcon source="personal_shared" /></span><div><strong>所有者个人网盘</strong><p class="member-muted member-caption">所有者：{{ member.ownerName || member.ownerUserId || '待核实' }}</p></div></div><p class="member-hint">仅允许 Emby 播放，不允许网站登录；共享状态由所有者管理。</p></section>
     <section v-if="editable && !member.administrator" class="member-section member-quota">
      <div class="member-section-heading"><label :for="`${dialogID}-limit`">播放子账号名额</label><button v-if="member.childUsed" type="button" :disabled="locked || changed" class="member-button member-button-text" @click="showChildren">查看子账号</button></div>
      <div class="member-quota-row"><input :id="`${dialogID}-limit`" v-model.number="childLimit" aria-label="子账号名额" type="number" required min="0" max="20" step="1" :disabled="locked" /><p class="member-muted member-caption">已使用 <strong>{{ usage }}</strong> 个，不包含本人与关联账号</p></div>
      <p class="member-hint">可设 0–20 个。填 0 停止新建，已有子账号保留。</p>
      <p v-if="member.childUsed && childLimit < member.childUsed" class="member-caption tone-warning">设置少于已使用数量，保存后暂时不能新建。</p>
     </section>
     <section v-if="available && !member.boundToMemberId" class="member-section member-health" aria-label="网盘检查">
      <div class="member-section-heading"><h3>网盘检查</h3><button type="button" :disabled="locked" class="member-button member-button-secondary" @click="mutate('/sync', {})">{{ action === 'check' ? '检查中…' : '检查网盘' }}</button></div>
      <p :class="`tone-${statusTone}`">{{ statusText }}</p>
      <p class="member-hint">{{ poolScheduled ? '共享池在播放时实时核验，不记录统一检查时间。' : checkedTime ? `最近检查：${checkedTime}` : '尚无网盘检查记录。' }}</p>
      <p v-if="changed" class="member-hint">检查使用已保存配置，保留当前未保存的修改。</p>
     </section>
     <details class="member-more"><summary>更多信息与操作</summary><p class="member-id member-muted">Emby ID：{{ member.embyId }}</p><p class="member-hint">分级、设备及下载权限在 Emby 中管理。</p><button v-if="!member.boundToMemberId && !member.administrator && (available || member.embyState === 'deleted' || member.embyState === 'missing')" type="button" :disabled="locked || changed || deleteDisabled" class="member-button member-button-danger" @click="inspectDeletion">{{ member.embyState === 'deleted' || member.embyState === 'missing' ? '预览清理影响' : '预览删除影响' }}</button><p v-if="changed" class="member-hint">查看子账号或删除影响前，请先保存或取消修改。</p></details>
     </template>
     <p v-if="error" role="alert" class="member-message member-message-error">{{ error }}</p><p v-if="notice" role="status" class="member-message member-message-success">{{ notice }}</p>
    </div>
    <footer class="member-dialog-footer">
     <template v-if="pending">
      <p role="status" class="member-caption tone-warning">有未保存的修改，是否放弃？</p>
      <div class="member-dialog-actions">
       <button ref="continueButton" type="button" class="member-button member-button-secondary" @click="continueEditing">继续编辑</button>
       <button type="button" class="member-button member-button-danger" @click="discard">{{ pending === closeDialog ? '放弃并关闭' : '放弃并切换' }}</button>
      </div>
     </template>
     <template v-else>
      <p class="member-caption member-muted" role="status">{{ hint }}</p>
      <div class="member-dialog-actions">
       <button type="button" :disabled="!!action" class="member-button member-button-secondary" @click="requestClose">关闭</button>
       <button v-if="showingAccounts && accounts?.saveText" type="submit" class="member-button member-button-primary" :disabled="locked || !accounts.canSave">{{ accounts.saveText }}</button>
       <button v-else-if="editable && !showingAccounts" type="submit" :disabled="locked || !settingsChanged" class="member-button member-button-primary">{{ action === 'save' ? '保存中…' : '保存更改' }}</button>
      </div>
     </template>
    </footer>
   </form>
  </dialog>
 </Teleport>
</template>

<style scoped>
.member-ui { --member-bg: #fff; --member-soft: #f5f7fb; --member-text: #192b47; --member-muted: #61718a; --member-outline: #e5eaf2; --member-blue: #2563eb; --member-blue-hover: #1d4ed8; --member-blue-soft: #eef4ff; --member-blue-text: #245bc7; --member-success: #14714e; --member-success-bg: #eaf8f0; --member-warning: #96601d; --member-warning-bg: #fff6e5; --member-error: #be3446; --member-error-bg: #fff0f2; color: var(--member-text); }
.dark .member-ui { --member-bg: rgb(var(--color-slate-900)); --member-soft: rgb(var(--color-slate-800)); --member-text: rgb(var(--color-slate-100)); --member-muted: rgb(var(--color-slate-400)); --member-outline: rgb(var(--color-slate-700)); --member-blue: #3769b5; --member-blue-hover: #3b70bd; --member-blue-soft: color-mix(in srgb, var(--member-soft) 90%, #8daee8); --member-blue-text: #8daee8; --member-success: #62c499; --member-success-bg: #142921; --member-warning: #dcb068; --member-warning-bg: #2d2516; --member-error: #e8788a; --member-error-bg: #301a20; color-scheme: dark; }
.user-card {
 --member-card-wash: rgb(37 99 235 / 2.8%);
 display: grid; grid-template-columns: minmax(0, 1.1fr) minmax(0, .9fr) minmax(0, 1.4fr) 158px;
 align-items: center; gap: 14px 18px; min-width: 0; padding: 15px 18px;
 border: 1px solid color-mix(in srgb, var(--member-outline) 58%, transparent); border-radius: 16px;
 background: radial-gradient(ellipse at 100% 0%, var(--member-card-wash), transparent 58%), var(--member-bg);
 box-shadow: 0 1px 3px rgb(15 23 42 / 4%); cursor: pointer; transition: box-shadow 180ms, border-color 180ms;
}
.dark .user-card { --member-card-wash: rgb(147 197 253 / 4%); box-shadow: 0 1px 3px rgb(0 0 0 / 18%); }
.user-card > * { min-width: 0; }
.member-name-line { display: flex; align-items: baseline; gap: 6px; min-width: 0; font-size: 12.5px; }
.member-name-line > .member-muted { max-width: 48%; }
.member-emby { font-size: 13px; color: #445570; }
.dark .member-emby { color: rgb(var(--color-slate-300)); }
.member-emby .member-muted { font-size: 12px; margin-top: 2px; }
.member-avatar { width: 38px; height: 38px; font-size: 14px; background: var(--member-blue-soft); color: var(--member-blue-text); }
.member-person .member-avatar { width: 42px; height: 42px; font-size: 15px; }
.user-card:has(> .member-activity-light)::before, .user-card:has(> .member-activity-light)::after { animation: none; opacity: 0; }
.user-card > .member-activity-light { position: absolute; inset: 0; z-index: 0; border-radius: inherit; pointer-events: none; opacity: .55; transition: opacity 600ms ease; }
.user-card > .member-activity-light.is-playing { opacity: 1; }
.member-activity-enter-active, .member-activity-leave-active { transition: opacity 700ms ease; }
.user-card > .member-activity-light.member-activity-enter-from, .user-card > .member-activity-light.member-activity-leave-to { opacity: 0; }
.member-card-heading { display: flex; align-items: center; gap: 10px; }
.member-name { flex: 1; min-width: 0; }
.member-name h2 { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 15px; font-weight: 650; }
.member-name > p { margin-top: 2px; font-size: 12px; }
.member-card-identity { display: flex; align-items: center; gap: 6px; min-width: 0; }
.member-card-identity > span:first-child { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.member-emby-disabled { flex-shrink: 0; font-size: 11px; color: var(--member-warning); }
.member-muted { color: var(--member-muted); }
.member-caption { font-size: 12px; line-height: 1.6; }
.member-account-badge { flex-shrink: 0; border-radius: 7px; font-size: 11px; line-height: 1.4; color: var(--member-muted); }
.member-account-badge.is-active { color: var(--member-success); }
.member-account-ok { display: flex; flex: 0 0 52px; align-items: center; justify-content: center; min-height: 44px; color: var(--member-blue-text); }.member-account-ok svg { width: 16px; height: 16px; }
.member-account-badge.is-disabled, .member-account-badge.is-unverified { padding: 4px 7px; color: var(--member-warning); background: var(--member-warning-bg); }
.member-drive-summary { display: grid; grid-template-columns: 30px minmax(0, 1fr); align-items: center; column-gap: 10px; }
.member-source-copy { display: grid; grid-template-columns: minmax(0, 1fr); min-width: 0; }
.member-source-icon { display: flex; flex: 0 0 30px; align-items: center; justify-content: center; width: 30px; height: 30px; border-radius: 9px; color: #7555c9; background: #ede8fb; }
.source-assigned { color: #2868d9; background: #e0ecff; }
.source-personal, .source-personal_shared { color: #137d80; background: #ddf4ef; }
.dark .member-source-icon { color: #c2b1f4; background: #352f50; }
.dark .source-assigned { color: #a5c6ff; background: #273f65; }
.dark .source-personal, .dark .source-personal_shared { color: #8cddd2; background: #203e40; }
.member-source-name { font-size: 13.5px; font-weight: 600; line-height: 20px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.member-playback-link { display: flex; align-items: center; gap: 4px; width: fit-content; max-width: calc(100% + 12px); min-height: 44px; margin: -12px -6px; padding-inline: 6px; color: var(--member-muted); text-align: left; font-size: 12px; line-height: 20px; cursor: pointer; border-radius: 7px; transition: background-color 160ms ease; }
.member-playback-label, .member-playback-suffix { flex-shrink: 0; }
.member-playback-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--member-text); font-weight: 600; }
.member-playback-link > svg { flex: 0 0 13px; width: 13px; height: 13px; color: var(--member-muted); transition: color 160ms ease, transform 160ms ease; }
.member-playback-link:focus-visible { outline: 2px solid #6095ff; outline-offset: 2px; }
@media (hover: hover) { .member-playback-link:hover { background: var(--member-blue-soft); } .member-playback-link:hover > svg { color: var(--member-blue-text); } }
@media (hover: hover) and (pointer: fine) and (prefers-reduced-motion: no-preference) { .member-playback-link:hover > svg { transform: translateX(2px); } }
.member-drive-state { font-size: 12px; line-height: 20px; }
.member-checked-time { margin-left: 6px; }
.tone-muted { color: var(--member-muted); }
.tone-success { color: var(--member-success); }
.tone-scheduled { color: var(--member-blue-text); }
.tone-warning { color: var(--member-warning); }
.tone-error { color: var(--member-error); }
.member-card-footer { display: flex; align-items: center; justify-content: flex-end; gap: 12px; }
.member-card-footer .member-button { min-height: 34px; padding: 0 14px; font-size: 12.5px; }
.member-button { display: inline-flex; flex-shrink: 0; align-items: center; justify-content: center; gap: 7px; min-height: 40px; padding: 0 13px; border-radius: 10px; font-size: 13px; font-weight: 600; line-height: 1.4; transition: background 150ms ease, transform 150ms ease; cursor: pointer; }
.member-button svg { width: 16px; height: 16px; }
.member-button-primary { color: #fff; background: var(--member-blue); box-shadow: 0 2px 4px #1d4ed818; }
.member-button-secondary { color: var(--member-text); background: var(--member-soft); }
.member-manage-button { --member-action-bg: var(--member-blue-soft); color: var(--member-blue-text); background: var(--member-action-bg); }
.dark .member-manage-button { --member-action-bg: color-mix(in srgb, var(--member-bg) 78%, #3b82f6); }
.member-button-text { color: var(--member-blue-text); background: transparent; }
.member-button-danger { color: var(--member-error); background: var(--member-error-bg); }
.member-icon-button { width: 40px; padding: 0; color: var(--member-muted); }
.member-icon-button svg { width: 20px; height: 20px; }
.member-button:disabled { cursor: default; opacity: .45; box-shadow: none; }
.dark .member-ui .member-button:disabled { opacity: 1; background: var(--member-soft); color: var(--member-muted); }
.member-button:not(:disabled):active { transform: scale(.97); }
.member-ui button:focus-visible, .member-ui input:focus-visible, .member-ui summary:focus-visible { outline: 2px solid #6095ff; outline-offset: 3px; }
.member-message { padding: 12px 14px; border-radius: 12px; font-size: 13px; line-height: 1.7; overflow-wrap: anywhere; }
.member-message-warning { background: var(--member-warning-bg); color: var(--member-warning); }
.member-message-error { background: var(--member-error-bg); color: var(--member-error); }
.member-message-success { background: var(--member-success-bg); color: var(--member-success); }
.member-summary-warning { min-width: 0; color: var(--member-warning); font-size: 12px; line-height: 1.7; overflow-wrap: anywhere; }
.member-dialog {
 width: min(630px, calc(100% - 24px)); max-width: none; max-height: 92dvh;
 margin: auto; padding: 0; border: 1px solid color-mix(in srgb, var(--member-outline) 58%, transparent); border-radius: 22px;
 overflow: hidden; background: var(--member-bg); box-shadow: 0 24px 64px rgb(15 23 42 / 18%), 0 2px 8px rgb(15 23 42 / 6%);
}
.dark .member-dialog { box-shadow: 0 28px 72px rgb(0 0 0 / 55%); }
.member-dialog::backdrop { background: rgb(15 23 42 / 34%); backdrop-filter: blur(4px); }
.member-dialog[open] { animation: member-dialog-enter 160ms cubic-bezier(.16,1,.3,1); }
.member-dialog-form { display: flex; flex-direction: column; max-height: inherit; }
.member-dialog-heading { flex: none; padding: 20px 22px 14px; border-bottom: 1px solid var(--member-outline); }
.member-dialog-heading nav { margin-top: 16px; }
.member-person { display: flex; align-items: center; gap: 12px; }
.member-person .member-name-line { align-items: center; }
.member-person h2 { font-size: 17px; }
.member-dialog-body { min-height: 0; flex: 1; padding: 18px 22px 20px; overflow-y: auto; overscroll-behavior: contain; }
.member-dialog-body > .member-message { margin-top: 12px; }
.member-section { min-width: 0; margin: 0 0 16px; padding: 0; border: 0; font-size: 13px; }
.member-section legend, .member-section h3, .member-section-heading > label { margin-bottom: 10px; font-size: 13px; font-weight: 650; }
.member-source-options { display: flex; flex-direction: column; gap: 7px; }
.member-source-option { position: relative; display: flex; align-items: center; gap: 12px; padding: 12px; border: 1px solid transparent; border-radius: 12px; background: var(--member-soft); cursor: pointer; transition: background 150ms ease, box-shadow 150ms ease; }
.member-source-option.is-selected { background: var(--member-blue-soft); border-color: var(--member-blue); }
.member-source-option.is-locked { cursor: default; }
.member-source-option.is-locked:not(.is-selected) { opacity: .65; }
.member-source-option:has(input:focus-visible) { outline: 2px solid #6095ff; outline-offset: 2px; }
.member-source-option input { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
.member-source-option .member-source-icon { flex-basis: 36px; width: 36px; height: 36px; }
.member-option-copy { display: flex; flex: 1; min-width: 0; flex-direction: column; gap: 3px; }
.member-option-copy strong { font-weight: 600; }
.member-option-copy > span { font-size: 12px; line-height: 1.5; }
.member-radio-mark { width: 22px; height: 22px; flex-shrink: 0; color: var(--member-muted); }
.is-selected .member-radio-mark { color: var(--member-blue-text); }
.member-hint { margin-top: 8px; color: var(--member-muted); font-size: 12px; line-height: 1.7; overflow-wrap: anywhere; }
.member-hint.tone-warning { color: var(--member-warning); }
.member-section-heading { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-bottom: 10px; }
.member-section-heading h3, .member-section-heading > label { margin: 0; }
.member-quota { position: relative; padding: 13px 14px; background: var(--member-soft); border-radius: 13px; }
.member-quota .member-section-heading { justify-content: flex-start; flex-wrap: wrap; gap: 4px 12px; margin: 0 90px 3px 0; min-height: 24px; }
.member-quota .member-button { min-height: 24px; font-size: 12px; padding: 0; }
.member-quota-row { margin-right: 90px; display: flex; align-items: center; gap: 12px; }
.member-quota-row input { position: absolute; top: 16px; right: 14px; width: 72px; height: 36px; padding: 0 10px; border: 1px solid var(--member-outline); border-radius: 9px; background: var(--member-bg); color: var(--member-text); font-size: 14px; font-weight: 600; text-align: center; }
.member-readonly-source { display: flex; align-items: center; gap: 12px; padding: 12px; border-radius: 12px; background: var(--member-soft); overflow-wrap: anywhere; }
.member-readonly-source > div { min-width: 0; }
.member-health { padding: 14px; border-radius: 14px; background: var(--member-soft); }
.member-health > p { overflow-wrap: anywhere; }
.member-health .member-button-secondary { background: var(--member-bg); }
.member-more { margin-top: 18px; font-size: 12px; }
.member-more summary { width: fit-content; padding-block: 6px; color: var(--member-muted); cursor: pointer; }
.member-more .member-button { margin-top: 12px; }
.member-id { margin-top: 10px; font-family: monospace; overflow-wrap: anywhere; user-select: text; }
.member-dialog-footer { display: flex; align-items: center; flex-shrink: 0; flex-wrap: wrap; justify-content: space-between; gap: 10px; padding: 14px 22px max(14px, env(safe-area-inset-bottom)); border-top: 1px solid var(--member-outline); background: var(--member-bg); }
.member-dialog-actions { display: flex; gap: 8px; margin-left: auto; }
.member-dialog-actions .member-button { min-height: 36px; padding-inline: 15px; }
@media (hover: hover) { .user-card:hover { box-shadow: 0 4px 14px rgb(25 60 116 / 7%); border-color: color-mix(in srgb, var(--member-blue) 22%, var(--member-outline)); } .dark .user-card:hover { box-shadow: 0 6px 18px rgb(0 0 0 / 26%); } }
@media (hover: hover) { .member-button-primary:not(:disabled):hover { background: var(--member-blue-hover); } .member-button-secondary:not(:disabled):hover, .member-button-text:not(:disabled):hover, .member-icon-button:not(:disabled):hover { background: var(--member-blue-soft); } .member-manage-button:not(:disabled):hover { background: color-mix(in srgb, var(--member-action-bg) 88%, var(--member-blue-text)); } .member-source-option:not(.is-locked):not(.is-selected):hover { background: var(--member-blue-soft); } }
@container (max-width: 830px) {
 .user-card { grid-template-columns: minmax(0,1fr) minmax(0,1fr); }
 .member-card-footer { grid-area: 1 / 2; }
 .member-drive-summary, .member-summary-warning { grid-area: 2 / 1; }
 .member-emby { grid-area: 2 / 2; }
}
@container (max-width: 535px) {
 .user-card { grid-template-columns: minmax(0,1fr) auto; padding: 14px; gap: 10px; }
 .member-drive-summary, .member-summary-warning { grid-column: 1 / -1; }
 .member-card-heading { grid-area: 1 / 1 / 2 / 3; padding-right: 56px; }
 .member-emby { grid-area: 3 / 1; }
 .member-card-footer { display: contents; }
 .member-card-footer > :deep(button), .member-card-footer > span { grid-area: 1 / 2; justify-self: end; z-index: 2; }
 .member-card-footer > .member-manage-button { grid-area: 3 / 2; }
 .member-card-footer .member-button { min-height: 44px; padding-inline: 12px; }
}
@media (max-width: 639px) { .member-dialog-actions .member-button { min-height: 44px; } .member-button { min-height: 44px; } .member-dialog { max-height: calc(100dvh - 24px - env(safe-area-inset-top) - env(safe-area-inset-bottom)); border-radius: 20px; } .member-dialog-heading { padding: 18px 12px 14px 18px; } .member-dialog-body { padding: 14px; scrollbar-gutter: auto; } .member-dialog-footer { padding: 14px 18px max(14px, env(safe-area-inset-bottom)); } .member-dialog-footer > p { flex-basis: 100%; } .member-dialog-actions { width: 100%; } .member-dialog-actions > button { flex: 1; } .member-source-option { gap: 10px; padding: 11px; } }
@keyframes member-dialog-enter { from { opacity: 0; transform: translateY(8px) scale(.985); } to { opacity: 1; transform: translateY(0) scale(1); } }
@media (prefers-reduced-motion: reduce) { .user-card, .member-button, .member-source-option, .member-playback-link, .member-playback-link > svg, .user-card > .member-activity-light { transition: none; } .member-dialog[open] { animation: none; } .user-card:hover, .member-button:not(:disabled):active { transform: none; } }
@media (hover: hover) { .member-button-danger:not(:disabled):hover { background: color-mix(in srgb, var(--member-error) 12%, var(--member-error-bg)); } }
</style>
