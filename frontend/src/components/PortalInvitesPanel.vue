<script setup lang="ts">
import SegmentedControl from './SegmentedControl.vue'
import FloatingDialog from './FloatingDialog.vue'
import { IconPlus, IconRefresh } from '@tabler/icons-vue'
import { inviteOrigin, isLocalInviteOrigin } from '../utils/inviteLinks'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'

const props = defineProps<{ token: string; registrationPaused?: boolean; registrationError?: string }>()
const emit = defineEmits<{ editLibraries: [] }>()
interface Invite { id: string; note: string; createdBy: string; createdAt: number; expiresAt: number; revokedAt: number; usedAt: number; usedBy: string; username: string; playbackSource: string }
interface Generated extends Invite { code: string }
type CopyKind = 'code' | 'link' | 'all'
const invites = ref<Invite[]>([]), generated = ref<Generated[]>([])
const count = ref(1), days = ref(7), note = ref('')
const playbackSource = ref('personal')
function savedAddress() {
  try { return localStorage.getItem('invite_site_url') || location.origin }
  catch { return location.origin }
}
const baseURL = ref(savedAddress())
function rememberAddress(value: string) {
  try { localStorage.setItem('invite_site_url', value) } catch { /* 禁用本地存储时仅保留本次设置。 */ }
}
function useCurrentAddress() {
  baseURL.value = location.origin
  rememberAddress(location.origin)
  addressEditing.value = false
}
const addressEditing = ref(false)
const generatorOpen = ref(false)
const confirmAction = ref<'close' | 'again'>()
const continueButton = ref<HTMLButtonElement>()
const countInput = ref<HTMLInputElement>()
const validity = [1, 7, 30].map(value => ({ value, label: `${value} 天` }))
const offset = ref(0), hasMore = ref(false), generating = ref(false), loading = ref(false)
const revokingId = ref(''), confirmRevoke = ref('')
const formError = ref(''), recordError = ref(''), recordNotice = ref('')
const copying = ref(false)
const copyResult = ref<{ id: string; kind: CopyKind; success: boolean; value: string }>()
const manualCopy = ref<HTMLTextAreaElement>()
const resultSection = ref<HTMLElement>()
const lifecycle = new AbortController()
let listController: AbortController | undefined
const busy = computed(() => generating.value || !!revokingId.value)
const origin = computed(() => inviteOrigin(baseURL.value))
const differentLocalAddress = computed(() => !!origin.value && origin.value !== location.origin && isLocalInviteOrigin(origin.value))
watch(origin, () => { copyResult.value = undefined })
const filters = [
  { value: 'all', label: '全部' }, { value: 'pending', label: '未使用' },
  { value: 'used', label: '已使用' }, { value: 'inactive', label: '已失效' },
] as const
const filter = ref<(typeof filters)[number]['value']>('all')
const now = ref(Date.now() / 1000)
let clock: number
function state(invite: Invite) {
  if (invite.usedAt) return 'used'
  return invite.revokedAt || invite.expiresAt <= now.value ? 'inactive' : 'pending'
}
const visibleRecords = computed(() => invites.value.filter(item => filter.value === 'all' || state(item) === filter.value))
const usableGenerated = computed(() => generated.value.filter(invite => state(invite) === 'pending'))
const allLinks = computed(() => usableGenerated.value.map(invite => link(invite.code)).join('\n'))
function link(code: string) { return origin.value ? `${origin.value}/register#invite=${encodeURIComponent(code)}` : '' }
function status(invite: Invite) {
  switch (state(invite)) {
    case 'used': return '已使用'
    case 'inactive': return invite.revokedAt ? '已撤销' : '已过期'
    default: return '未使用'
  }
}
function statusClass(invite: Invite) { return 'is-' + state(invite) }
function abbreviatedID(id: string) {
  return id.length > 16 ? `Emby ID · ${id.slice(0, 6)}…${id.slice(-4)}` : id
}
function date(value: number) { return new Date(value * 1000).toLocaleString() }
function recordMeta(invite: Invite) {
  return `编号 ${invite.id.slice(0, 8)} · ${date(invite.createdAt)} · 创建人 ${invite.createdBy}`
}
async function request(path: string, body?: object, signal?: AbortSignal) {
  const response = await fetch(`/api/admin/invites${path}`, {
    method: body ? 'POST' : 'GET',
    headers: { Authorization: `Bearer ${props.token}`, 'Content-Type': 'application/json' },
    body: body ? JSON.stringify(body) : undefined,
    signal: AbortSignal.any([lifecycle.signal, ...(signal ? [signal] : []), AbortSignal.timeout(15000)]),
  })
  const data = await response.json().catch(() => null)
  if (!response.ok) throw new Error(data?.error || '邀请操作失败')
  return data
}
async function load(next = offset.value) {
  listController?.abort()
  const controller = new AbortController()
  listController = controller
  loading.value = true; recordError.value = ''
  try {
    const data = await request(`?offset=${next}`, undefined, controller.signal)
    if (controller.signal.aborted || lifecycle.signal.aborted) return
    invites.value = data.invites; hasMore.value = data.hasMore; offset.value = next
    // 邀请码仅在本页保留，并随服务端最新记录更新使用状态。
    now.value = Date.now() / 1000
    generated.value = generated.value.map(item => {
      const current = invites.value.find(invite => invite.id === item.id)
      return current ? { ...item, ...current, code: item.code } : item
    })
    confirmRevoke.value = ''
  } catch (reason) {
    if (!lifecycle.signal.aborted && !controller.signal.aborted) recordError.value = reason instanceof Error ? reason.message : '邀请列表读取失败'
  } finally { if (listController === controller) loading.value = false }
}
async function generate() {
  if (busy.value || !origin.value || generated.value.length) return
  if (!Number.isInteger(count.value) || count.value < 1 || count.value > 20) { formError.value = '数量须为 1–20 的整数'; return }
  generating.value = true; formError.value = ''
  try {
    const data = await request('', { count: count.value, days: days.value, note: note.value, playbackSource: playbackSource.value })
    if (lifecycle.signal.aborted) return
    generated.value = data.invites
    recordNotice.value = ''
    copyResult.value = undefined
    rememberAddress(origin.value)
    filter.value = 'all'
    await nextTick()
    resultSection.value?.focus({ preventScroll: true })
    resultSection.value?.scrollIntoView({ block: 'start', behavior: 'instant' })
    void load(0)
  } catch (reason) {
    if (!lifecycle.signal.aborted) formError.value = reason instanceof Error ? reason.message : '生成邀请失败'
  } finally { generating.value = false }
}
async function revoke(invite: Invite) {
  if (busy.value || confirmRevoke.value !== invite.id || state(invite) !== 'pending') return
  revokingId.value = invite.id; recordError.value = ''; recordNotice.value = ''
  try {
    await request(`/${encodeURIComponent(invite.id)}/revoke`, {})
    if (lifecycle.signal.aborted) return
    recordNotice.value = '邀请已撤销'
    confirmRevoke.value = ''
    await load()
  } catch (reason) {
    if (!lifecycle.signal.aborted) recordError.value = reason instanceof Error ? reason.message : '撤销邀请失败'
  } finally { revokingId.value = '' }
}
function openGenerator() {
  if (generatorOpen.value || busy.value) return
  generatorOpen.value = true
  confirmRevoke.value = ''
  addressEditing.value = !origin.value
  formError.value = ''
}
function finishResults(again = false) {
  if (generating.value || copying.value) return
  generated.value = []
  copyResult.value = undefined
  confirmAction.value = undefined
  generatorOpen.value = again
  if (again) void nextTick(() => countInput.value?.focus())
}
function confirmResults(action: 'again' | 'close') {
  confirmAction.value = action
  void nextTick(() => continueButton.value?.focus({ preventScroll: true }))
}
function keepResults() {
  confirmAction.value = undefined
  resultSection.value?.focus({ preventScroll: true })
}
function beforeDismiss() {
  if (generating.value || copying.value) return 'blocked'
  if (!generated.value.length) return 'dismiss'
  if (confirmAction.value) keepResults()
  else confirmResults('close')
  return 'blocked'
}
async function editLibraries() {
  if (generating.value) return
  generatorOpen.value = false
  await nextTick()
  emit('editLibraries')
}
defineExpose({ openGenerator })
function legacyCopy(value: string) {
  const previous = document.activeElement
  const box = document.createElement('textarea')
  box.value = value; box.readOnly = true
  box.style.cssText = 'position:fixed;left:0;top:0;opacity:0;font-size:16px;pointer-events:none'
  // 模态窗口打开期间，窗口外的节点无法获得焦点。
  if (!resultSection.value) return false
  resultSection.value.appendChild(box)
  try {
    box.focus({ preventScroll: true }); box.select(); box.setSelectionRange(0, value.length)
    return document.execCommand('copy')
  } finally {
    box.remove()
    if (previous instanceof HTMLElement) previous.focus({ preventScroll: true })
  }
}
async function copy(value: string, id: string, kind: CopyKind) {
  if (!value || copying.value) return
  copying.value = true; copyResult.value = undefined
  let success = false
  try {
    if (window.isSecureContext && navigator.clipboard?.writeText) {
      try { await navigator.clipboard.writeText(value); success = true } catch { /* 尝试兼容 HTTP 环境的复制方式。 */ }
    }
    if (!success) success = legacyCopy(value)
  } catch { /* 两种方式均失败时提供手动选择。 */ }
  finally { copying.value = false }
  if (lifecycle.signal.aborted || !generated.value.length || (kind !== 'all' && !generated.value.some(invite => invite.id === id))) return
  copyResult.value = { id, kind, success, value }
  if (!success) {
    await nextTick()
    manualCopy.value?.focus({ preventScroll: true }); manualCopy.value?.select()
    manualCopy.value?.scrollIntoView({ block: 'nearest', behavior: 'instant' })
  }
}
function copied(id: string, kind: CopyKind) { return copyResult.value?.id === id && copyResult.value.kind === kind && copyResult.value.success }
onMounted(() => {
  void load()
  clock = window.setInterval(() => { now.value = Date.now() / 1000 }, 30_000)
})
onBeforeUnmount(() => { window.clearInterval(clock); lifecycle.abort(); listController?.abort() })
</script>

<template>
  <div class="invite-workspace invite-theme">
    <slot name="settings" />
    <section class="invite-card invite-records" aria-labelledby="invite-records-heading" :aria-busy="loading">
      <div class="invite-section-heading invite-record-heading"><div><h2 id="invite-records-heading" class="invite-title-with-icon"><svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M3 10a9 9 0 1 1 2 8M3 5v5h5M12 7v5l3 2"/></svg>邀请记录</h2><p v-if="offset || hasMore" class="invite-muted invite-caption">状态筛选仅作用于当前页。</p></div>
        <SegmentedControl v-model="filter" :options="filters" label="邀请状态" density="compact" appearance="mobile-line" :disabled="busy" @change="confirmRevoke = ''" />
        <button type="button" :disabled="busy || loading" class="invite-button invite-button-text" :aria-label="loading ? '刷新中' : '刷新'" @click="load()"><IconRefresh aria-hidden="true" /><span>{{ loading ? '刷新中' : '刷新' }}</span></button></div>
      <p v-if="recordError" role="alert" class="invite-message invite-message-error">{{ recordError }}</p>
      <p v-if="recordNotice" role="status" class="invite-message invite-message-success">{{ recordNotice }}</p>
      <div v-if="!invites.length" class="invite-empty"><p>{{ loading ? '正在读取邀请记录' : recordError ? '记录读取失败，请重试' : '暂无邀请记录' }}</p><button v-if="!loading && !recordError && !offset" type="button" aria-haspopup="dialog" class="invite-button invite-button-primary" @click="openGenerator"><IconPlus aria-hidden="true" />生成邀请</button></div>
      <p v-else-if="!visibleRecords.length" role="status" class="invite-empty">当前页没有匹配的邀请。</p>
      <div v-else class="invite-record-list">
        <div class="invite-record-columns" aria-hidden="true"><span>邀请 / 状态</span><span>播放方式</span><span>使用 / 到期</span><span>操作</span></div>
        <article v-for="invite in visibleRecords" :key="invite.id" class="invite-record">
          <div class="invite-record-primary"><div class="invite-record-title"><h3 :title="invite.note">{{ invite.note || '注册邀请' }}</h3><span class="invite-status" :class="statusClass(invite)">{{ status(invite) }}</span></div><p class="invite-muted invite-caption invite-record-meta" :title="recordMeta(invite)">{{ recordMeta(invite) }}</p></div>
          <p class="invite-record-source">{{ invite.playbackSource === 'assigned' ? '管理员共享小号池' : '自行绑定 115' }}</p>
          <div class="invite-record-time">
            <p v-if="invite.usedAt && !invite.username && invite.usedBy" class="invite-used-id" :title="invite.usedBy">{{ abbreviatedID(invite.usedBy) }}</p>
            <p v-else>{{ invite.usedAt ? invite.username || '已使用' : '到期时间' }}</p>
            <p class="invite-muted invite-caption">{{ date(invite.usedAt || invite.expiresAt) }}</p></div>
          <div class="invite-record-action">
            <span v-if="state(invite) !== 'pending'" class="invite-muted invite-caption">无需操作</span>
            <div v-else-if="confirmRevoke === invite.id" class="invite-revoke-confirm">
              <span class="invite-caption invite-danger-text">撤销后立即失效</span>
              <div>
                <button type="button" :disabled="busy" class="invite-button invite-button-secondary" @click="confirmRevoke = ''">取消</button>
                <button type="button" :disabled="busy" class="invite-button invite-button-danger" @click="revoke(invite)">{{ revokingId === invite.id ? '撤销中' : '确认撤销' }}</button>
              </div>
            </div>
            <button v-else type="button" :disabled="busy" class="invite-button invite-button-text invite-danger-text" @click="confirmRevoke = invite.id">撤销</button>
          </div>
        </article>
      </div>
      <div v-if="offset || hasMore" class="invite-pagination"><span class="invite-muted invite-caption">第 {{ offset / 50 + 1 }} 页</span><div><button type="button" :disabled="!offset || loading || busy" class="invite-button invite-button-secondary" @click="load(offset - 50)">上一页</button><button type="button" :disabled="!hasMore || loading || busy" class="invite-button invite-button-secondary" @click="load(offset + 50)">下一页</button></div></div>
    </section>
  </div>
  <FloatingDialog v-if="generatorOpen" class="invite-generator invite-theme" mobile-presentation="dialog" :title="generated.length ? '请保存新生成的邀请' : '生成注册邀请'"
    close-label="关闭邀请窗口" :before-dismiss="beforeDismiss" :close-disabled="generating || copying" @close="finishResults()">
    <form v-if="!generated.length" id="invite-generator-form" class="invite-generate-form" @submit.prevent="generate">
      <p v-if="registrationPaused" class="invite-message invite-message-warning">尚未选择默认媒体库，受邀人暂时无法注册。<button type="button" class="invite-button invite-button-text" :disabled="busy" @click="editLibraries">设置媒体库</button></p>
      <p v-else-if="registrationError" class="invite-message invite-message-warning">默认媒体库设置暂未确认，请检查后再分享邀请。<button type="button" class="invite-button invite-button-text" :disabled="busy" @click="editLibraries">检查设置</button></p>
      <fieldset class="invite-source-fieldset" :disabled="busy">
        <legend class="invite-field-label">播放开通方式</legend>
        <div class="invite-source-options">
          <label class="invite-source-choice" :class="{ 'is-selected': playbackSource === 'personal' }"><input v-model="playbackSource" type="radio" name="invite-playback-source" value="personal" class="invite-sr-only" /><span class="invite-source-title"><span>自行绑定 115</span><svg class="invite-radio-indicator" aria-hidden="true" viewBox="0 0 20 20"><circle cx="10" cy="10" r="8" fill="none" stroke="currentColor" stroke-width="1.6"/><circle class="invite-radio-dot" cx="10" cy="10" r="4.5" fill="currentColor"/></svg></span><span class="invite-source-caption">受邀人使用自己的网盘</span></label>
          <label class="invite-source-choice" :class="{ 'is-selected': playbackSource === 'assigned' }"><input v-model="playbackSource" type="radio" name="invite-playback-source" value="assigned" class="invite-sr-only" /><span class="invite-source-title"><span>管理员共享小号池</span><svg class="invite-radio-indicator" aria-hidden="true" viewBox="0 0 20 20"><circle cx="10" cy="10" r="8" fill="none" stroke="currentColor" stroke-width="1.6"/><circle class="invite-radio-dot" cx="10" cy="10" r="4.5" fill="currentColor"/></svg></span><span class="invite-source-caption">由共享池提供播放网盘</span></label>
        </div>
        <p class="invite-source-description invite-muted invite-caption">{{ playbackSource === 'assigned' ? '注册后使用共享池，无需绑定小号；池不可用时停止新取链，不回退主网盘。' : '受邀人可先注册并浏览媒体库，绑定自己的 115 后才能播放。' }}</p>
      </fieldset>
      <div class="invite-form-grid">
        <label class="invite-field-label">数量<input ref="countInput" v-model.number="count" type="number" inputmode="numeric" required min="1" max="20" step="1" :disabled="busy" class="invite-input" /></label>
        <div class="invite-field-label invite-validity">有效期<SegmentedControl v-model="days" :options="validity" label="有效期" density="compact" :disabled="busy" /></div>
        <label class="invite-field-label invite-field-wide">备注<span class="invite-muted invite-optional">选填</span><input v-model="note" maxlength="200" placeholder="例如：给朋友小王" :disabled="busy" class="invite-input" /></label>
      </div>
      <div class="invite-address">
        <div class="invite-address-summary"><div><span class="invite-muted invite-caption">分享地址</span><p>{{ origin || baseURL || '尚未填写' }}</p></div><button type="button" class="invite-button invite-button-text" :disabled="busy" :aria-expanded="addressEditing" aria-controls="invite-address-field" @click="addressEditing = !addressEditing">{{ addressEditing ? '收起' : '修改' }}</button></div>
        <div v-if="addressEditing || !origin" id="invite-address-field" class="invite-address-editor"><label class="invite-field-label">邀请链接的站点地址<input v-model="baseURL" type="url" required :disabled="busy" class="invite-input" placeholder="https://cinema.example.com" /></label></div>
        <div v-if="differentLocalAddress" class="invite-address-warning invite-caption" role="status">
          <span>分享地址指向其他内网地址，外网用户可能无法访问。</span>
          <button type="button" class="invite-button invite-button-text" :disabled="busy" @click="useCurrentAddress">使用当前访问地址</button>
        </div>
        <p v-else-if="origin" class="invite-muted invite-caption">外网分享请填写对方能访问的域名和端口。</p>
        <p v-if="!origin" role="alert" class="invite-message invite-message-error">请输入 HTTP(S) 站点地址，不含路径、参数或账号信息。</p>
      </div>
      <p v-if="formError" role="alert" class="invite-message invite-message-error">{{ formError }}</p>
    </form>
    <section v-else ref="resultSection" class="invite-results" tabindex="-1" aria-label="新生成的邀请">
      <div v-if="generated.length > 1" class="invite-batch-action">
        <span>本次新生成 {{ generated.length }} 个，可分享 {{ usableGenerated.length }} 个</span>
        <button type="button" :disabled="!origin || copying || !usableGenerated.length" class="invite-button invite-button-primary" @click="copy(allLinks, 'batch', 'all')">{{ copied('batch', 'all') ? '已复制全部链接' : '复制全部链接' }}</button>
      </div>
      <article v-for="invite in generated" :key="invite.id" class="invite-generated-row">
        <div class="invite-generated-meta">
          <p :title="invite.note">{{ invite.note || '注册邀请' }}</p>
          <span v-if="state(invite) !== 'pending'" class="invite-status" :class="statusClass(invite)">{{ status(invite) }}</span>
          <span class="invite-status invite-source-tag">{{ invite.playbackSource === 'assigned' ? '管理员共享小号池' : '自行绑定 115' }}</span>
          <span class="invite-muted invite-caption">{{ date(invite.expiresAt) }} 到期</span>
        </div>
        <div class="invite-generated-actions">
          <input :value="link(invite.code)" readonly aria-label="邀请链接" class="invite-input invite-link-value" @focus="($event.target as HTMLInputElement).select()" @click="($event.target as HTMLInputElement).select()" />
          <button type="button" :disabled="!origin || copying || state(invite) !== 'pending'" class="invite-button invite-button-secondary" @click="copy(link(invite.code), invite.id, 'link')">{{ copied(invite.id, 'link') ? '已复制' : '复制链接' }}</button>
          <button type="button" :disabled="copying || state(invite) !== 'pending'" class="invite-button invite-button-text" @click="copy(invite.code, invite.id, 'code')">{{ copied(invite.id, 'code') ? '已复制' : '复制码' }}</button>
        </div>
        <div class="invite-code-value"><span class="invite-muted invite-caption">邀请码</span><code>{{ invite.code }}</code></div>
      </article>
      <div v-if="copyResult" class="invite-copy-feedback"><p role="status" class="invite-caption" :class="copyResult.success ? 'invite-success-text' : 'invite-warning-text'">{{ copyResult.success ? (copyResult.kind === 'all' ? '全部可分享链接已复制' : copyResult.kind === 'code' ? '邀请码已复制' : '邀请链接已复制') : '自动复制失败，已选中下方内容，请按 Ctrl+C 或长按复制。' }}</p><textarea v-if="!copyResult.success" ref="manualCopy" :value="copyResult.value" readonly aria-label="手动复制内容" rows="3" class="invite-input invite-link-value" @focus="($event.target as HTMLTextAreaElement).select()"></textarea></div>
    </section>
    <template #footer>
      <footer class="invite-dialog-footer">
        <template v-if="!generated.length">
          <span class="invite-muted invite-caption">完整邀请码仅本次生成后显示</span>
          <div class="invite-dialog-actions">
            <button type="button" :disabled="busy" class="invite-button invite-button-secondary" @click="finishResults()">取消</button>
            <button type="submit" form="invite-generator-form" :disabled="busy || !origin" class="invite-button invite-button-primary">{{ generating ? '生成中' : '生成邀请' }}</button>
          </div>
        </template>
        <template v-else-if="confirmAction">
          <p role="status" class="invite-caption">确认已保存？{{ confirmAction === 'again' ? '继续生成' : '关闭' }}后无法重新查看完整邀请码。</p>
          <div class="invite-dialog-actions">
            <button ref="continueButton" type="button" class="invite-button invite-button-secondary" @click="keepResults">继续查看</button>
            <button type="button" class="invite-button invite-button-danger" :disabled="copying || generating" @click="finishResults(confirmAction === 'again')">{{ confirmAction === 'again' ? '确认继续生成' : '确认关闭' }}</button>
          </div>
        </template>
        <template v-else>
          <button type="button" :disabled="generating || copying" class="invite-button invite-button-secondary" @click="confirmResults('again')">继续生成</button>
          <button type="button" :disabled="generating || copying" class="invite-button invite-button-primary" @click="finishResults()">我已保存，关闭</button>
        </template>
      </footer>
    </template>
  </FloatingDialog>
</template>
