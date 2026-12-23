<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref } from 'vue'
import { IconPlus } from '@tabler/icons-vue'
import { bindingPath, changeMemberBinding, isSecondaryBinding, type AdminBindingChange, type EmbyAccountLibraries, type MemberBindingResult, type MemberEmbyBinding, type MemberPlayback } from '../types/memberPlayback'
import type { SecondaryEmbyView } from '../types/embySecondary'
import InlineNoteEditor from './InlineNoteEditor.vue'
import MemberEmbyBindings from './MemberEmbyBindings.vue'
import MemberAccountLibraries from './MemberAccountLibraries.vue'
import SegmentedControl from './SegmentedControl.vue'

const props = defineProps<{
  token: string; member: MemberPlayback; members: MemberPlayback[]; secondaries: SecondaryEmbyView[]
  disabled: boolean; guard: (go: () => void) => void
}>()
const emit = defineEmits<{
  busy: [value: boolean]; updated: [result: MemberBindingResult]; librariesUpdated: [data: EmbyAccountLibraries]
}>()
const lifecycle = new AbortController()
const selected = ref('main'), confirming = ref(false), error = ref(''), notice = ref('')
const libraries = ref<InstanceType<typeof MemberAccountLibraries>>()
const note = ref<InstanceType<typeof InlineNoteEditor>>()
const add = ref<InstanceType<typeof MemberEmbyBindings>>()
const cache = new Map<string, EmbyAccountLibraries>()
const bindings = computed(() => [...(props.member.bindings || [])].sort((a, b) => Number(isSecondaryBinding(a)) - Number(isSecondaryBinding(b))))
const binding = computed(() => bindings.value.find(b => bindingPath(b) === selected.value))
const secondary = computed(() => binding.value && isSecondaryBinding(binding.value))
const name = computed(() => binding.value?.embyName || props.member.embyName)
const serverTitle = (b: MemberEmbyBinding) => isSecondaryBinding(b) ? '副服 · ' + (b.serverName || b.serverId) : '主服'
const options = computed(() => [
  { label: props.member.embyName, value: 'main', description: '主号', title: props.member.embyName },
  ...bindings.value.map(b => ({ label: b.embyName, value: bindingPath(b), title: b.embyName + ' · ' + serverTitle(b),
    description: isSecondaryBinding(b) ? serverTitle(b) : b.note || '同服' })),
  { label: '关联账号', value: 'add', dashed: true },
])
const dirty = computed(() => !!(note.value?.dirty || libraries.value?.dirty || add.value?.dirty))
const saveText = computed(() => add.value ? '确认关联' : libraries.value?.editable ? '保存媒体库' : '')
const canSave = computed(() => !confirming.value && (add.value?.canAdd || libraries.value?.dirty))
const hint = computed(() => notice.value || (add.value ? '默认仅用于 302 播放，不修改 Emby 账号' : '选择上方账号可切换查看或调整媒体库'))
const panel = ref<HTMLElement>()

function select(key: string) {
  confirming.value = false
  error.value = ''; notice.value = ''
  selected.value = key
  void nextTick(() => {
    panel.value?.querySelector<HTMLElement>('button[aria-pressed=true]')?.focus({ preventScroll: true })
    panel.value?.scrollIntoView({ block: 'nearest' })
  })
}
function switchAccount(key: string) {
  if (!props.disabled && key !== selected.value) props.guard(() => select(key))
}
function added(result: MemberBindingResult, serverId: string, embyUserId: string) {
  const member = result.members.find(m => m.userId === props.member.userId)
  const target = member?.bindings?.find(b => b.embyUserId === embyUserId && (serverId ? b.serverId === serverId : !isSecondaryBinding(b)))
  emit('updated', result)
  select(target ? bindingPath(target) : 'main')
  notice.value = '已关联 Emby 账号。'
}
async function update(change: Exclude<AdminBindingChange, { method: 'POST' }>) {
  if (props.disabled) return false
  emit('busy', true)
  error.value = ''; notice.value = ''
  try {
    const result = await changeMemberBinding(props.token, lifecycle.signal, props.member.userId, change)
    if (lifecycle.signal.aborted) return false
    emit('updated', result)
    if (change.method === 'DELETE') {
      cache.delete(selected.value)
      select('main')
      notice.value = '已解除本地关联。'
    } else notice.value = change.note !== undefined ? '已保存关联备注。' : '已关闭关联登录。'
    return true
  } catch (e) {
    if (!lifecycle.signal.aborted) error.value = e instanceof Error ? e.message : '更新关联失败。'
    return false
  } finally { emit('busy', false) }
}
function saveNote(value: string) {
  return binding.value ? update({ method: 'PATCH', binding: binding.value, note: value }) : Promise.resolve(false)
}
function loaded(data: EmbyAccountLibraries) {
  cache.set(selected.value, data)
  emit('librariesUpdated', data)
}
function saved(data: EmbyAccountLibraries) {
  loaded(data)
  notice.value = '可见媒体库已保存。'
}
function submit() {
  if (!canSave.value) return
  if (add.value) void add.value.submit()
  else void libraries.value?.save()
}
function discard() {
  note.value?.cancel()
  confirming.value = false
  notice.value = ''; error.value = ''
  workspace.value++
}
const workspace = ref(0)
defineExpose({ dirty, saveText, canSave, hint, submit, discard })
onBeforeUnmount(() => lifecycle.abort())
</script>

<template>
  <div ref="panel" class="account-panel">
    <SegmentedControl label="名下 Emby 账号" :options="options" :model-value="selected" appearance="choices" :disabled="disabled" @update:model-value="switchAccount">
      <template #option="{ option }">
        <IconPlus v-if="option.dashed" aria-hidden="true" :size="14" stroke="2.1" />
        <span class="truncate">{{ option.label }}</span>
      </template>
    </SegmentedControl>
    <MemberEmbyBindings v-if="selected === 'add'" :key="workspace" ref="add" :token="token" :member="member" :members="members" :secondaries="secondaries" :disabled="disabled"
      @busy="emit('busy', $event)" @added="added" />
    <section v-else-if="selected === 'main' || binding" :key="selected + ':' + workspace" class="member-focus" :aria-label="name">
      <header>
        <div class="account-name">
          <strong>{{ name }}</strong>
          <span :class="{ secondary }">{{ binding ? serverTitle(binding) : '主服' }}</span>
          <template v-if="binding">
            <InlineNoteEditor ref="note" label="编辑关联备注" :note="binding.note" :disabled="disabled || confirming" :save="saveNote">
              <span v-if="binding.note">{{ binding.note }}</span>
            </InlineNoteEditor>
            <span>{{ secondary ? '跨服仅播放' : binding.loginAllowed ? '可登个人中心' : '仅播放' }}</span>
            <button v-if="!secondary && binding.loginAllowed" type="button" :disabled="disabled || confirming" @click="update({ method: 'PATCH', binding, loginAllowed: false })">关闭登录</button>
          </template>
          <span v-else>主号</span>
        </div>
        <button v-if="binding && !confirming" type="button" class="unbind" :disabled="disabled || dirty" @click="confirming = true">解除关联</button>
      </header>
      <p v-if="binding && dirty" class="account-name">请先保存或放弃当前修改，再解除关联。</p>
      <div v-if="confirming && binding" class="unbind-confirm">
        <span>仅解除本地关联，不会删除 Emby 账号。{{ secondary ? '将改用副服的未关联用户策略。' : '将停止共享播放来源并使关联登录失效。' }}</span>
        <button type="button" :disabled="disabled" @click="confirming = false">取消</button>
        <button type="button" :disabled="disabled" @click="update({ method: 'DELETE', binding })">确认解绑</button>
      </div>
      <p v-if="error" role="alert">{{ error }}</p>
      <MemberAccountLibraries ref="libraries" :token="token" :server-id="binding ? binding.serverId : member.serverId || ''" :secondary="secondary"
        :emby-user-id="binding?.embyUserId || member.embyId" :administrator="!binding && member.administrator"
        :cached="cache.get(selected)" :disabled="disabled || confirming" @busy="emit('busy', $event)"
        @loaded="loaded" @saved="saved" @invalidate="cache.delete(selected); notice = ''" />
    </section>
  </div>
</template>

<style scoped>
.account-panel { display: grid; grid-template-columns: minmax(0,1fr); gap: 16px; }
.member-focus { display: flex; flex-direction: column; gap: 14px; border-radius: 16px; padding: 16px; background: var(--member-soft); font-size: 13px; overflow-wrap: anywhere; }
header, .account-name, .unbind-confirm { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; font-size: 12px; }
header { justify-content: space-between; }
.account-name { color: var(--member-muted); min-width: 0; }
.account-name strong { color: var(--member-text); font-size: 15px; font-weight: 650; }
.secondary { color: var(--member-blue-text); font-weight: 600; }
button { color: var(--member-blue-text); font-weight: 600; min-height: 28px; cursor: pointer; }
button:disabled { opacity: .5; cursor: default; }
.unbind { border-radius: 8px; padding-inline: 10px; color: var(--member-muted); }
.unbind:hover, .unbind-confirm { background: var(--member-error-bg); color: var(--member-error); }
.unbind-confirm { padding: 10px 12px; border-radius: 10px; }
.unbind-confirm span { flex: 1 1 210px; }
.unbind-confirm button { padding-inline: 10px; border-radius: 8px; background: var(--member-bg); color: var(--member-text); }
.unbind-confirm button:last-child { background: var(--member-error); color: white; }
[role=alert] { color: var(--member-error); }
@media (max-width: 639px) { .member-focus { padding: 12px; } }
</style>
