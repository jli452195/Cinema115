<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { bindingPath, changeMemberBinding, isSecondaryBinding, type BindingChange, type MemberPlayback, type MemberBindingResult } from '../types/memberPlayback'
import { bindingServers, secondaryEmby, type SecondaryEmbyView, type SecondaryEmbyUser } from '../types/embySecondary'
import EmbyBindingRow from './EmbyBindingRow.vue'
import SelectMenu from './SelectMenu.vue'

const props = defineProps<{ token: string; member: MemberPlayback; members: MemberPlayback[]; secondaries: SecondaryEmbyView[]; disabled: boolean; changed: boolean }>()
const emit = defineEmits<{ busy: [value: boolean]; updated: [result: MemberBindingResult] }>()
const lifecycle = new AbortController()
const selectedId = ref(''), confirmed = ref(false)
const serverId = ref(''), users = ref<SecondaryEmbyUser[]>([]), reading = ref(false), readError = ref('')
const servers = computed(() => bindingServers(props.secondaries))
const server = computed(() => props.secondaries.find(s => s.serverId === serverId.value))
let userRequest: AbortController | undefined

async function loadUsers() {
  userRequest?.abort()
  selectedId.value = ''; confirmed.value = false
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
watch(serverId, () => {
  error.value = ''; notice.value = ''
  void loadUsers()
})
watch(server, (current, previous) => {
  // 用户目录刷新时，已删除或替换的服务不能继续使用原候选和共享确认。
  if (previous && serverId.value === previous.serverId && current?.id !== previous.id) serverId.value = ''
})
const saving = ref(false), error = ref(''), notice = ref('')
const locked = computed(() => props.disabled || saving.value || props.changed)
const owner = computed(() => props.members.find(m => m.userId === props.member.boundToMemberId))
const ownBinding = computed(() => owner.value?.bindings?.find(b => b.embyUserId === props.member.embyId &&
  (!props.member.serverId || b.serverId === props.member.serverId)))
const needsConfirmation = ref(false)
const personal = computed(() => Boolean(needsConfirmation.value || props.member.hasPersonalDrive || props.member.source === 'personal' || props.member.personalDrive?.connected || props.member.pendingAccountId))
const options = computed(() => {
  const main = props.member
  // 不同服务器的用户 ID 可能相同，筛选与操作始终按完整身份匹配。
  const attached = new Set(main.bindings?.filter(b => serverId.value ? b.serverId === serverId.value : !isSecondaryBinding(b)).map(b => b.embyUserId))
  if (serverId.value) return users.value.filter(u => u.bindableAsSecondary === true && !u.disabled &&
    !u.boundToMemberId && !attached.has(u.embyUserId) && (!u.administrator || main.administrator))
    .map(u => ({ label: `${u.embyName} (ID ${u.embyUserId.slice(0, 8)})`, value: u.embyUserId }))
  const parents = new Set(props.members.map(m => m.ownerUserId).filter(Boolean))
  // 新版目录可能省略值为 false 的布尔字段。仅整份目录没有资格标记时沿用旧版筛选。
  const hasEligibility = props.members.some(m => m.bindableAsSecondary !== undefined)
  return props.members.filter(m => m.userId !== main.userId && m.embyId && m.embyId !== main.embyId &&
    m.embyState === 'active' && !m.disabled && !attached.has(m.embyId) &&
    (main.serverId && m.serverId ? main.serverId === m.serverId : main.embyUrl === m.embyUrl) &&
    !m.playbackOnly && !m.childRevoked && !m.childDisabled && !m.childPaused && !m.ownerUserId &&
    (!hasEligibility || m.bindableAsSecondary === true) && !m.hasPersonalDrive &&
    !m.boundToMemberId && !m.bindings?.length && !m.childUsed && !parents.has(m.userId) && !m.personalDrive?.connected &&
    !m.personalDrive?.uid && !m.pendingAccountId && !m.proxyPlaybackDisabled && !m.suspended &&
    (!m.source || m.source === 'primary') && (!m.administrator || main.administrator) && m.provisioned !== false)
    .map(m => ({ label: `${m.embyName} (ID ${m.embyId.slice(0, 8)})`, value: m.embyId }))
})
const selected = computed(() => options.value.some(option => option.value === selectedId.value))
watch([selectedId, personal, () => props.changed], () => { confirmed.value = false })

async function update(change?: BindingChange) {
  if (locked.value) return
  const main = props.member
  if (main.boundToMemberId && (!change || change.binding !== ownBinding.value)) return
  if (!change && (!selected.value || (personal.value && !confirmed.value))) return
  if (change?.method === 'PATCH' && (change.loginAllowed || !change.binding.loginAllowed)) return
  saving.value = true
  emit('busy', true)
  error.value = ''; notice.value = ''
  try {
    const result = await changeMemberBinding(props.token, lifecycle.signal, main.boundToMemberId || main.userId, change ?? {
      method: 'POST', serverId: serverId.value || undefined, embyUserId: selectedId.value,
      confirmPersonalShare: personal.value && confirmed.value,
    })
    if (lifecycle.signal.aborted) return
    selectedId.value = ''
    emit('updated', result)
    if (serverId.value && (!change || change.binding.serverId === serverId.value)) void loadUsers()
    notice.value = change?.method === 'DELETE' ? '已解除本地关联。' : change ? '已更新登录权限。' : '已关联 Emby 账号。'
  } catch (e) {
    if (!lifecycle.signal.aborted) {
      error.value = e instanceof Error ? e.message : '更新关联失败'
      // 管理视图隐藏待绑定的网盘标识，服务端要求确认时展示相同的共享提醒，等待手动重试。
      if (!change && error.value.includes('共享给其他 Emby 账号需显式确认')) needsConfirmation.value = true
    }
  } finally {
    saving.value = false
    emit('busy', false)
  }
}
onBeforeUnmount(() => { lifecycle.abort(); userRequest?.abort() })
</script>

<template>
  <section aria-label="关联 Emby 账号" class="mb-5 min-w-0 space-y-3 text-xs leading-5 text-slate-600 dark:text-slate-300">
    <h3 class="break-all text-sm font-semibold text-slate-900 dark:text-slate-100">{{ member.boundToMemberId ? '已关联至 ' + (member.boundToMemberName || member.boundToMemberId) : '关联 Emby 账号' }}</h3>
    <p>{{ secondaries.length ? '关联' : '同服' }}账号共享主成员的 115 播放来源和反代开关。各账号的媒体库、分级与播放权限仍由 Emby 独立控制。</p>
    <template v-if="member.boundToMemberId">
      <EmbyBindingRow v-if="ownBinding" :binding="ownBinding" revoke-only :disabled="locked" @change="update" />
      <p v-else>未读取到主成员的关联明细，请刷新用户列表。</p>
    </template>
    <template v-else>
      <p v-if="changed" role="status" class="text-amber-800 dark:text-amber-200">请先保存或取消播放来源和子账号名额修改，再管理关联。</p>
      <p v-if="member.administrator">管理员主成员的关联账号仅共享 115 播放来源，不可登录个人中心。</p>
      <p v-else>关联账号默认仅用于 302 播放，{{ secondaries.length ? '同服账号的登录权限' : '是否允许登录个人中心' }}由普通主成员本人在个人中心自行开启。</p>
      <EmbyBindingRow v-for="binding in member.bindings" :key="bindingPath(binding)" :binding="binding"
        revoke-only :disabled="locked" @change="update" />
      <div v-if="options.length || secondaries.length" class="min-w-0 space-y-3 rounded-xl bg-slate-50 p-3 dark:bg-slate-800">
        <div v-if="secondaries.length" class="space-y-1">
          <p>选择 Emby 服务</p>
          <SelectMenu v-model="serverId" label="选择 Emby 服务" :options="servers" :disabled="locked" class="w-full" />
          <p v-if="serverId">副 Emby 账号仅用于跨服播放，不可登录个人中心。</p>
        </div>
        <p v-if="reading" role="status">正在读取副 Emby 用户…</p>
        <p v-else-if="readError" role="alert" class="break-all text-red-700 dark:text-red-300">
          {{ readError }} <button type="button" class="min-h-11 underline" :disabled="locked" @click="loadUsers">重试读取</button>
        </p>
        <p v-else-if="!options.length">{{ serverId ? '此副 Emby 暂无可关联账号。' : '暂无可关联的同服账号。' }}</p>
        <SelectMenu v-else v-model="selectedId" :label="serverId ? '选择副 Emby 账号' : '选择同服 Emby 账号'" :placeholder="serverId ? '选择副 Emby 账号' : '选择同服 Emby 账号'" :options="options" :disabled="locked" class="w-full" />
        <label v-if="personal && options.length" class="flex items-start gap-2 rounded-lg bg-amber-50 p-3 text-amber-800 dark:bg-amber-400/10 dark:text-amber-200">
          <input v-model="confirmed" type="checkbox" class="mt-0.5 h-4 w-4 shrink-0" :disabled="locked || !selected" />我已知晓：该关联账号将共享此成员的个人 115 网盘用于播放
        </label>
        <button v-if="options.length" type="button" class="min-h-11 rounded-lg bg-blue-600 px-4 text-sm text-white disabled:opacity-50" :disabled="locked || !selected || (personal && !confirmed)" @click="update()">添加关联账号</button>
      </div>
      <p v-else>暂无可关联的同服账号。请选择使用默认主网盘、未关联且没有子账号或独立限制的账号。</p>
    </template>
    <p v-if="error" role="alert" class="break-all text-red-700 dark:text-red-300">{{ error }}</p>
    <p v-else-if="notice" role="status" class="text-emerald-700 dark:text-emerald-300">{{ notice }}</p>
  </section>
</template>
