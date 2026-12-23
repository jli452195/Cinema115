<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { changeMemberBinding, isSecondaryBinding, type MemberPlayback, type MemberBindingResult } from '../types/memberPlayback'
import { bindingServers, secondaryEmby, type SecondaryEmbyView, type SecondaryEmbyUser } from '../types/embySecondary'
import { librarySummary } from '../lib/member-directory'
import SegmentedControl from './SegmentedControl.vue'

const props = defineProps<{ token: string; member: MemberPlayback; members: MemberPlayback[]; secondaries: SecondaryEmbyView[]; disabled: boolean }>()
const emit = defineEmits<{ busy: [value: boolean]; added: [result: MemberBindingResult, serverId: string, embyUserId: string] }>()
const lifecycle = new AbortController()
const selectedId = ref(''), note = ref(''), confirmed = ref(false), override = ref(false)
const saving = ref(false), error = ref(''), needsConfirmation = ref(false)
const personal = computed(() => Boolean(needsConfirmation.value || props.member.hasPersonalDrive || props.member.source === 'personal' || props.member.personalDrive?.connected || props.member.pendingAccountId))
const serverId = ref(''), users = ref<SecondaryEmbyUser[]>([]), reading = ref(false), readError = ref('')
const servers = computed(() => bindingServers(props.secondaries))
const server = computed(() => props.secondaries.find(s => s.serverId === serverId.value))
let userRequest: AbortController | undefined

async function loadUsers() {
  userRequest?.abort()
  selectedId.value = ''; error.value = ''
  users.value = []; readError.value = ''; reading.value = false
  const current = server.value
  if (!current) return
  const controller = userRequest = new AbortController()
  reading.value = true
  try {
    const result = await secondaryEmby(props.token, controller.signal).users(current.id)
    if (controller.signal.aborted) return
    if (result.serverId !== current.serverId) throw new Error('副 Emby 服务身份已变更，请刷新页面。')
    users.value = result.users ?? []
  } catch (e) {
    if (!controller.signal.aborted) readError.value = e instanceof Error ? e.message : '读取副 Emby 用户失败。'
  } finally {
    if (!controller.signal.aborted) reading.value = false
  }
}
watch(serverId, loadUsers)
watch(server, (current, previous) => {
  if (previous && serverId.value === previous.serverId && current?.id !== previous.id) serverId.value = ''
})

const local = computed(() => {
  const main = props.member
  const parents = new Set(props.members.map(m => m.ownerUserId).filter(Boolean))
  const attached = new Set(main.bindings?.filter(b => !isSecondaryBinding(b)).map(b => b.embyUserId))
  const hasEligibility = props.members.some(m => m.bindableAsSecondary !== undefined)
  function reason(m: MemberPlayback) {
    if (m.bindBlockReason) return m.bindBlockReason
    if (m.embyState !== 'active' || m.disabled || m.provisioned === false) return '账号未启用或待核实'
    if (m.playbackOnly || m.ownerUserId || m.childRevoked || m.childDisabled || m.childPaused) return '播放子账号'
    if (m.boundToMemberId || m.bindings?.length) return '已有账号关联'
    if (m.childUsed || parents.has(m.userId)) return '已有播放子账号'
    if (m.hasPersonalDrive || m.personalDrive?.connected || m.personalDrive?.uid || m.pendingAccountId) return '已绑定个人 115 网盘'
    if (m.administrator && !main.administrator) return '普通成员不可关联管理员'
    if (m.proxyPlaybackDisabled || m.suspended) return '已有独立播放限制'
    if (m.source && m.source !== 'primary' && !(m.source === 'assigned' && m.requiresSourceOverride)) return '已有独立播放来源'
    if (hasEligibility && !m.bindableAsSecondary) return '未通过关联资格核验'
    return ''
  }
  return props.members.filter(m => m.userId !== main.userId && m.embyId && m.embyId !== main.embyId &&
    !attached.has(m.embyId) && (main.serverId && m.serverId ? main.serverId === m.serverId : main.embyUrl === m.embyUrl))
    .map(m => ({ id: m.embyId, name: m.embyName, access: m.libraryAccess, requiresOverride: !!m.requiresSourceOverride, reason: reason(m) }))
})
const blocked = computed(() => local.value.filter(m => m.reason))
const options = computed(() => {
  if (!serverId.value) return local.value.filter(m => !m.reason)
  const attached = new Set(props.member.bindings?.filter(b => b.serverId === serverId.value).map(b => b.embyUserId))
  return users.value.filter(u => u.bindableAsSecondary && !u.disabled && !u.boundToMemberId && !attached.has(u.embyUserId) &&
    (!u.administrator || props.member.administrator))
    .map(u => ({ id: u.embyUserId, name: u.embyName, access: u.libraryAccess, requiresOverride: false }))
})
const selected = computed(() => options.value.find(o => o.id === selectedId.value))
watch(selectedId, () => { confirmed.value = false; override.value = false; note.value = ''; error.value = '' })
watch(personal, () => { confirmed.value = false })
const canAdd = computed(() => !!selected.value && (!personal.value || confirmed.value) && (!selected.value.requiresOverride || override.value))
const dirty = computed(() => !!note.value.trim() || confirmed.value || override.value)

async function submit() {
  const candidate = selected.value
  if (props.disabled || saving.value || !candidate || !canAdd.value) return
  saving.value = true
  emit('busy', true)
  error.value = ''
  try {
    const result = await changeMemberBinding(props.token, lifecycle.signal, props.member.userId, {
      method: 'POST', serverId: serverId.value || undefined, embyUserId: candidate.id, note: note.value.trim() || undefined,
      confirmPersonalShare: personal.value || undefined, confirmOverrideSource: candidate.requiresOverride || undefined,
    })
    if (!lifecycle.signal.aborted) emit('added', result, serverId.value, candidate.id)
  } catch (e) {
    if (!lifecycle.signal.aborted) {
      error.value = e instanceof Error ? e.message : '关联失败，请重试。'
      // 隐藏的待绑定网盘也可能触发后端二次确认，必须等待用户手动重试。
      if (/共享给其他 Emby 账号需显式确认|个人.*网盘.*确认/.test(error.value)) needsConfirmation.value = true
    }
  } finally {
    saving.value = false
    emit('busy', false)
  }
}
defineExpose({ canAdd, submit, dirty })
onBeforeUnmount(() => { lifecycle.abort(); userRequest?.abort() })
</script>

<template>
  <section aria-label="关联 Emby 账号" class="member-focus">
    <SegmentedControl v-if="secondaries.length" v-model="serverId" label="选择 Emby 服务" :options="servers" :disabled="disabled" density="compact" appearance="soft" />
    <p v-if="serverId" class="hint">副 Emby 账号仅用于跨服播放，不可登录个人中心。</p>
    <p v-else class="hint">{{ member.administrator ? '管理员主成员的关联账号仅共享 115 播放来源，不可登录个人中心。' : '同服账号的登录权限由普通主成员本人在个人中心自行开启。' }}</p>
    <p v-if="reading" role="status">正在读取副 Emby 用户…</p>
    <p v-else-if="readError" role="alert">
      {{ readError }} <button type="button" class="underline" :disabled="disabled" @click="loadUsers">重试读取</button>
    </p>
    <p v-else-if="!options.length" class="hint">{{ serverId ? '此副 Emby 暂无可关联账号。' : '暂无可关联的同服账号。' }}</p>
    <div v-else class="candidate-list">
      <label v-for="option in options" :key="option.id" class="candidate" :class="{ selected: selectedId === option.id }">
        <input v-model="selectedId" type="radio" :value="option.id" name="binding" :aria-label="option.name" :disabled="disabled" />
        <span>
          <strong :title="option.id">{{ option.name }}</strong>
          <small v-if="option.requiresOverride">当前独立共享池</small>
          <small v-else-if="!serverId" class="hint">默认主网盘</small>
          <span class="block">媒体库：{{ librarySummary(option.access) }}</span>
        </span>
      </label>
    </div>
    <template v-if="selected">
      <label class="hint">本地备注（选填，如：限制级、客厅）
        <input v-model="note" class="note-input" maxlength="40" placeholder="选填备注" :disabled="disabled" />
      </label>
      <label v-if="selected.requiresOverride" class="warning">
        <input v-model="override" type="checkbox" :disabled="disabled" />
        我已知晓：该账号将放弃独立动态共享池配置，改随主成员统一使用 115 播放来源。
      </label>
      <label v-if="personal" class="warning">
        <input v-model="confirmed" type="checkbox" :disabled="disabled" />
        我已知晓：该账号将共享此成员的个人 115 网盘用于播放。
      </label>
    </template>
    <details v-if="!serverId && blocked.length" class="hint">
      <summary>查看不可关联的账号及原因（{{ blocked.length }}）</summary>
      <p v-for="item in blocked" :key="item.id"><strong>{{ item.name }}</strong>　{{ item.reason }}</p>
    </details>
    <p v-if="error" role="alert">{{ error }}</p>
  </section>
</template>

<style scoped>
.hint { color: var(--member-muted); font-size: 12px; }
.candidate-list { display: grid; gap: 8px; max-height: min(280px, 32dvh); overflow-y: auto; }
.candidate, .warning { display: flex; align-items: start; gap: 10px; padding: 11px 13px; border-radius: 12px; cursor: pointer; }
.candidate { background: var(--member-bg); border: 1.5px solid transparent; font-size: 12.5px; transition: border-color 140ms, background-color 140ms; }
.candidate:hover { border-color: var(--member-outline); }
.candidate.selected { border-color: var(--member-blue); background: var(--member-blue-soft); }
.candidate strong { font-size: 13.5px; }
small { display: inline-block; margin-left: 8px; color: var(--member-warning); font-size: 12px; }
.warning { background: var(--member-warning-bg); color: var(--member-warning); font-size: 12px; }
input { flex: none; accent-color: var(--member-blue); margin-top: 3px; }
.note-input { display: block; width: 100%; height: 36px; padding: 0 12px; border-radius: 10px; border: 1px solid var(--member-outline); background: var(--member-bg); font-size: 13px; color: var(--member-text); }
summary { cursor: pointer; font-weight: 600; }
details p { margin-top: 6px; }
[role=alert] { color: var(--member-error); }
</style>
