<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref } from 'vue'
import { secondaryEmby, type SecondaryEmbyView } from '../types/embySecondary'
import SecondaryEmbyCard from './SecondaryEmbyCard.vue'
import SecondaryEmbyEditor from './SecondaryEmbyEditor.vue'

const props = defineProps<{ token: string; primaryPort?: number; disabled: boolean }>()
const emit = defineEmits<{ notice: [message: string]; removed: [] }>()
const lifecycle = new AbortController()
const api = secondaryEmby(props.token, lifecycle.signal)
const items = ref<SecondaryEmbyView[]>([])
const missing = ref<SecondaryEmbyView[]>([])
const opened = ref(false)
const editor = ref<InstanceType<typeof SecondaryEmbyEditor>>()
const cards = ref<InstanceType<typeof SecondaryEmbyCard>[]>([])
const grid = ref<HTMLElement>()
const requesting = ref(false), error = ref(''), loaded = ref(false)
// 只使用实际读到的端口，未知时由后端最终校验。
const ports = computed(() => loaded.value ? items.value.map(s => s.proxyPort) : [])
function occupied(id?: string) {
  const other = items.value.filter(s => s.id !== id).map(s => s.proxyPort)
  return props.primaryPort === undefined ? other : [props.primaryPort, ...other]
}
const dirty = computed(() => !!editor.value?.dirty || cards.value.some(card => card.dirty))
const busy = computed(() => requesting.value || !!editor.value?.busy || cards.value.some(card => card.busy))
const locked = computed(() => props.disabled || busy.value)
const full = computed(() => items.value.length >= 10)
const canAdd = computed(() => loaded.value && !locked.value && !full.value)
function updateList(list: SecondaryEmbyView[], removedId?: string) {
  // 其他窗口可能刚删除正在编辑的副服。保留只读草稿，但不再占用端口或名额。
  const editing = new Set(cards.value.filter(card => card.dirty).map(card => card.id))
  missing.value = [...items.value, ...missing.value].filter(item =>
    item.id !== removedId && editing.has(item.id) && !list.some(server => server.id === item.id))
  items.value = list
}
async function discardMissing(id: string) {
  missing.value = missing.value.filter(item => item.id !== id)
  await nextTick()
  emit('removed')
}
async function run(action: () => Promise<void>) {
  if (locked.value || opened.value) return
  requesting.value = true; error.value = ''; emit('notice', '')
  try { await action() }
  catch (e) { if (!lifecycle.signal.aborted) error.value = e instanceof Error ? e.message : '副 Emby 请求失败' }
  finally { requesting.value = false }
}
function refresh() {
  return run(async () => {
    loaded.value = false
    updateList((await api.list()).secondaries ?? [])
    loaded.value = true
  })
}
function add() {
  if (!canAdd.value) return
  error.value = ''; emit('notice', '')
  opened.value = true
}
async function saved(list: SecondaryEmbyView[], addedId?: string) {
  updateList(list)
  opened.value = false
  error.value = ''
  emit('notice', '副 Emby 设置已保存。')
  if (addedId) {
    await nextTick()
    grid.value?.querySelector<HTMLInputElement>(`[data-server-id="${CSS.escape(addedId)}"] input`)?.focus()
  }
}
async function remove(item: SecondaryEmbyView) {
  await run(async () => {
    updateList((await api.remove(item.id)).secondaries ?? [], item.id)
    emit('notice', '已删除副 Emby 配置。')
  })
  await nextTick()
  if (!items.value.some(s => s.id === item.id)) emit('removed')
}
function clear(item: SecondaryEmbyView) {
  if (!item.listening) return
  void run(async () => {
    const result = await api.clearLinks(item.id)
    if (result.secondaries) updateList(result.secondaries)
    emit('notice', '已清空“' + item.name + '”的直链缓存。')
  })
}
defineExpose({ refresh, dirty, busy, full, canAdd, ports, add })
onBeforeUnmount(() => lifecycle.abort())
</script>

<template>
  <p v-if="error" role="alert" class="proxy-alert is-error">{{ !loaded && items.length ? '副服刷新失败，当前显示上次读取的状态。' : '' }}{{ error }}
    <button type="button" class="underline" :disabled="locked" @click="refresh">重试读取</button>
  </p>
  <p v-if="full" class="proxy-help">已达 10 台副 Emby 上限</p>
  <slot name="controls" />
  <section ref="grid" aria-label="302 监听入口" class="proxy-server-grid">
    <slot />
    <SecondaryEmbyCard v-for="item in [...items, ...missing]" :key="item.id" ref="cards" :token="token" :item="item" :occupied="occupied(item.id)"
      :disabled="locked || !loaded" :missing="missing.includes(item)" @dismiss="discardMissing(item.id)"
      @saved="saved" @clear="clear(item)" @remove="remove(item)" />
  </section>
  <SecondaryEmbyEditor v-if="opened" ref="editor" :token="token" :occupied="occupied()" @close="opened = false" @saved="saved" />
</template>
