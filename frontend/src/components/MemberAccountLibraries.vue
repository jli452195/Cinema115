<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { accountLibraries, saveAccountLibraries, type EmbyAccountLibraries } from '../types/memberPlayback'
import SettingSwitch from './SettingSwitch.vue'

const props = defineProps<{
  token: string; serverId: string; embyUserId: string; administrator?: boolean
  disabled: boolean; secondary?: boolean; cached?: EmbyAccountLibraries
}>()
const emit = defineEmits<{
  busy: [value: boolean]; invalidate: []; loaded: [data: EmbyAccountLibraries]; saved: [data: EmbyAccountLibraries]
}>()
const lifecycle = new AbortController()
const account = ref<EmbyAccountLibraries>(), all = ref(false), selected = ref<string[]>([])
const reading = ref(false), saving = ref(false), error = ref('')
const admin = computed(() => props.administrator || account.value?.administrator)
const editable = computed(() => !!account.value && !admin.value)
const dirty = computed(() => {
  const saved = account.value
  if (!editable.value || !saved) return false
  if (saved.all !== all.value) return true
  if (all.value) return false
  const draft = new Set(selected.value)
  return draft.size !== saved.enabledGuids.length || saved.enabledGuids.some(guid => !draft.has(guid))
})

function currentGuids(libraries: EmbyAccountLibraries['libraries'], guids: string[]) {
  const available = new Set(libraries.map(l => l.guid).filter(guid => guid?.trim()))
  return [...new Set(guids.filter(guid => available.has(guid)))]
}

function normalize(data: EmbyAccountLibraries, writeServer?: string) {
  // 仅查询响应可由当前账号补齐服务编号，写入结果必须独立证明目标服务。
  const expectedServer = writeServer || props.serverId?.trim()
  const returnedServer = data.serverId?.trim()
  if (writeServer && !returnedServer) throw new Error('媒体库写入未确认，请重新读取后核实。')
  const serverId = returnedServer || expectedServer
  if (!serverId) throw new Error('缺少 Emby 服务 ID，请刷新页面后重试。')
  if (data.embyUserId !== props.embyUserId || (expectedServer && serverId !== expectedServer)) {
    throw new Error('Emby 账号身份已变更，请刷新用户目录。')
  }
  if (!Array.isArray(data.libraries) || !Array.isArray(data.enabledGuids) || typeof data.all !== 'boolean' || !data.libraryAccess) {
    throw new Error('未返回完整的媒体库信息，请重新读取。')
  }
  const libraries = data.libraries.filter(l => l.guid?.trim())
  return { ...data, serverId, libraries, enabledGuids: currentGuids(libraries, data.enabledGuids) }
}
function apply(data: EmbyAccountLibraries) {
  account.value = data
  all.value = data.all
  selected.value = [...data.enabledGuids]
}
async function read() {
  reading.value = true
  error.value = ''
  try {
    // 副服缺少服务编号时连读取也不得回落到主服的同 ID 账号。
    if (props.secondary && !props.serverId?.trim()) throw new Error('缺少副 Emby 服务 ID，请刷新页面后重试。')
    const data = normalize(await accountLibraries(props.token, lifecycle.signal, props.serverId, props.embyUserId))
    if (lifecycle.signal.aborted) return
    apply(data)
    emit('loaded', data)
  } catch (e) {
    if (!lifecycle.signal.aborted) error.value = e instanceof Error ? e.message : '读取媒体库失败。'
  } finally { reading.value = false }
}
async function save() {
  const current = account.value
  if (!current || !dirty.value || props.disabled || saving.value) return
  saving.value = true
  emit('busy', true)
  error.value = ''
  try {
    const serverId = current.serverId || props.serverId
    if (!serverId?.trim()) throw new Error('缺少 Emby 服务 ID，请刷新页面后重试。')
    const enabledGuids = all.value ? [] : currentGuids(current.libraries, selected.value)
    const data = normalize(await saveAccountLibraries(props.token, lifecycle.signal, {
      serverId, embyUserId: current.embyUserId, all: all.value, enabledGuids,
    }), serverId)
    if (lifecycle.signal.aborted) return
    const confirmed = new Set(data.enabledGuids)
    if (data.all !== all.value || !data.libraryAccess.known || data.libraryAccess.all !== data.all ||
      (!all.value && (confirmed.size !== enabledGuids.length || enabledGuids.some(guid => !confirmed.has(guid))))) {
      throw new Error('媒体库写入未确认，请重新读取后核实。')
    }
    apply(data)
    emit('saved', data)
  } catch (e) {
    if (lifecycle.signal.aborted) return
    // 保留当前勾选供核对，放弃草稿后必须重新读取，不能复用提交前的缓存。
    emit('invalidate')
    error.value = e instanceof Error ? e.message : '保存媒体库失败。'
  } finally {
    saving.value = false
    emit('busy', false)
  }
}

// 切换账号时由父层按完整身份重建组件，旧请求不能回写当前草稿。
onMounted(() => props.cached ? apply(props.cached) : void read())
onBeforeUnmount(() => lifecycle.abort())
defineExpose({ dirty, editable, save })
</script>

<template>
  <p v-if="reading" class="hint" role="status">正在读取媒体库…</p>
  <p v-if="error" role="alert" class="library-error">
    {{ error }}
    <button v-if="!account" type="button" :disabled="disabled" @click="read">重试读取</button>
  </p>
  <template v-if="account">
    <div v-if="admin" class="library-strip">
      <strong>全部媒体库（Emby 管理员）</strong>
      <p class="hint">默认拥有全部访问权限，无需在此勾选。</p>
    </div>
    <template v-else>
      <SettingSwitch v-model="all" class="library-strip" trailing label="允许访问全部媒体库" description="开启后自动包含该 Emby 新增媒体库" :disabled="disabled" />
      <div>
        <div class="library-heading hint">
          <span>可见媒体库（已选 {{ all ? account.libraries.length : selected.length }} / {{ account.libraries.length }}）</span>
          <template v-if="!all">
            <button type="button" :disabled="disabled" @click="selected = account.libraries.map(l => l.guid)">全选</button>
            <button type="button" :disabled="disabled" @click="selected = []">清空</button>
          </template>
        </div>
        <div class="library-grid">
          <label v-for="library in account.libraries" :key="library.guid" :class="{ muted: all }">
            <input v-if="all" type="checkbox" checked disabled />
            <input v-else v-model="selected" type="checkbox" :value="library.guid" :disabled="disabled" />
            <span>{{ library.name }}</span>
          </label>
          <p v-if="!account.libraries.length" class="hint">此服务暂无媒体库。</p>
        </div>
      </div>
      <p class="hint">仅更新此账号在 Emby 中的可见媒体库，不改动分级、播放或下载权限，并继续禁止转码和重新封装。</p>
    </template>
  </template>
</template>

<style scoped>
.library-strip, .library-grid { border-radius: 12px; background: var(--member-bg); padding: 11px 14px; }
.library-heading { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; margin-bottom: 6px; }
.library-heading > span { margin-right: auto; }
.hint { font-size: 12px; color: var(--member-muted); }
.library-error { color: var(--member-error); }
button { color: var(--member-blue-text); cursor: pointer; font-weight: 600; }
.library-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 4px 10px; padding: 10px 12px; }
.library-grid p { grid-column: 1 / -1; }
label { display: flex; align-items: center; gap: 8px; padding: 7px 8px; border-radius: 8px; cursor: pointer; transition: background-color 120ms ease; }
label:hover { background: var(--member-soft); }
label.muted { opacity: .55; cursor: default; }
input { width: 15px; height: 15px; flex: none; accent-color: var(--member-blue); }
@media (max-width: 639px) {
  .library-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 4px; padding: 6px; }
  label { min-height: 40px; }
}
</style>
