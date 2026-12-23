<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref } from 'vue'
import { IconPlus } from '@tabler/icons-vue'
import { secondaryEmby, type SecondaryEmbyView } from '../types/embySecondary'
import ConfirmCard from './ConfirmCard.vue'
import ProxyServerCard from './ProxyServerCard.vue'
import SecondaryEmbyEditor from './SecondaryEmbyEditor.vue'

const props = defineProps<{ token: string; primaryPort?: number; disabled: boolean }>()
const emit = defineEmits<{ notice: [message: string] }>()
const lifecycle = new AbortController()
const api = secondaryEmby(props.token, lifecycle.signal)
const items = ref<SecondaryEmbyView[]>([])
const editing = ref<SecondaryEmbyView>(), opened = ref(false)
const editor = ref<InstanceType<typeof SecondaryEmbyEditor>>()
const addButton = ref<HTMLButtonElement>()
const grid = ref<HTMLElement>()
const confirmations = ref<InstanceType<typeof ConfirmCard>[]>([])
const deleting = ref(''), requesting = ref(false), error = ref(''), loaded = ref(false)
const sources = { primary: '管理员主网盘', assigned: '管理员动态共享池', deny: '仅限已关联用户' }
// 读取期间或读取失败时，旧卡片只用于展示，不作为端口冲突的依据。
const ports = computed(() => loaded.value ? items.value.map(s => s.proxyPort) : [])
const occupied = computed(() => {
  const otherPorts = items.value.filter(s => s.id !== editing.value?.id).map(s => s.proxyPort)
  return props.primaryPort === undefined ? otherPorts : [props.primaryPort, ...otherPorts]
})
const dirty = computed(() => !!editor.value?.dirty)
const busy = computed(() => requesting.value || !!editor.value?.busy)
const locked = computed(() => props.disabled || busy.value)
const full = computed(() => items.value.length >= 10)
const canAdd = computed(() => loaded.value && !locked.value && !full.value)
let deleteTrigger: HTMLButtonElement | undefined

function features(item: SecondaryEmbyView) {
  return item.bindingCount + ' 个' + (item.allowDownload ? ' · 原文件下载' : '') + (item.refreshAfterOrganize ? ' · 整理后刷新' : '')
}
async function run(action: () => Promise<void>) {
  if (busy.value || opened.value) return
  requesting.value = true; error.value = ''; emit('notice', '')
  try { await action() }
  catch (e) { if (!lifecycle.signal.aborted) error.value = e instanceof Error ? e.message : '副 Emby 请求失败' }
  finally { requesting.value = false }
}
function refresh() {
  return run(async () => {
    deleting.value = ''
    loaded.value = false
    items.value = (await api.list()).secondaries ?? []
    loaded.value = true
  })
}
function edit(item?: SecondaryEmbyView) {
  if (locked.value || !loaded.value || (!item && full.value)) return
  editing.value = item
  error.value = ''; emit('notice', ''); deleting.value = ''
  opened.value = true
}
async function saved(list: SecondaryEmbyView[]) {
  const added = list?.find(item => !items.value.some(previous => previous.id === item.id))
  items.value = list ?? []
  opened.value = false
  emit('notice', '副 Emby 设置已保存。')
  // 达到上限时，新增入口会消失或禁用，改为聚焦新配置。
  if (added && !editing.value && full.value) {
    await nextTick()
    grid.value?.querySelector<HTMLButtonElement>(`[data-server-id="${CSS.escape(added.id)}"] .proxy-soft-button`)?.focus()
  }
}
function confirmDelete(item: SecondaryEmbyView, event: MouseEvent) {
  deleteTrigger = event.currentTarget as HTMLButtonElement
  deleting.value = item.id
  error.value = ''; emit('notice', '')
  void nextTick(() => confirmations.value[0]?.focusCancel())
}
async function cancelDelete() {
  deleting.value = ''
  await nextTick()
  deleteTrigger?.focus()
}
async function remove(item: SecondaryEmbyView) {
  if (deleting.value !== item.id || locked.value) return
  await run(async () => {
    items.value = (await api.remove(item.id)).secondaries ?? []
    deleting.value = ''
    emit('notice', '已删除副 Emby 配置。')
  })
  await nextTick()
  if (!deleting.value) addButton.value?.focus()
}
function clear(item: SecondaryEmbyView) {
  if (!item.listening || locked.value) return
  void run(async () => {
    const result = await api.clearLinks(item.id)
    if (result.secondaries) items.value = result.secondaries
    emit('notice', '已清空“' + item.name + '”的直链缓存。')
  })
}
defineExpose({ refresh, dirty, busy, full, canAdd, ports, add: () => edit() })
onBeforeUnmount(() => lifecycle.abort())
</script>

<template>
  <section aria-labelledby="proxy-entry-title">
    <p v-if="error" role="alert" class="proxy-alert is-error mb-3">{{ !loaded && items.length ? '副服刷新失败，当前显示上次读取的状态。' : '' }}{{ error }}
      <button type="button" class="underline" :disabled="locked" @click="refresh">重试读取</button>
    </p>
    <header class="proxy-section-head">
      <h2 id="proxy-entry-title" class="proxy-card-title">302 监听入口</h2>
      <span class="proxy-help">主服 1{{ items.length ? ' · 副服 ' + items.length : '' }}</span>
      <span v-if="full" class="proxy-help">已达 10 台副 Emby 上限</span>
      <slot v-if="!error" name="status" />
    </header>
    <div ref="grid" class="proxy-server-grid" :class="{ 'is-pair': !items.length }">
      <slot />
      <ProxyServerCard v-for="item in items" :key="item.id" :data-server-id="item.id" secondary :name="item.name" :subtitle="'副服 · ' + item.serverName"
        :listening="item.listening" :port="item.proxyPort" :url="item.url" :error="item.error" :disabled="locked || !loaded" @configure="edit(item)">
        <div><dt>未关联策略</dt><dd>{{ sources[item.defaultSource] }}</dd></div>
        <div><dt>已关联账号</dt><dd :title="features(item)">{{ features(item) }}</dd></div>
        <template v-if="deleting === item.id" #confirm>
          <ConfirmCard ref="confirmations" autofocus @keydown.esc.prevent="!locked && cancelDelete()"
            :message="`确认删除“${item.name}”？将${item.bindingCount ? '同步解除 ' + item.bindingCount + ' 个本地跨服关联并' : ''}停止 302 监听，不会删除该 Emby 中的账号。`"
            cancel-label="取消" confirm-label="确认删除" :cancel-disabled="locked" :confirm-disabled="locked" @cancel="cancelDelete" @confirm="remove(item)" />
        </template>
        <template #actions>
          <div class="flex">
            <button type="button" class="proxy-quiet-button" :disabled="locked || !loaded || !item.listening" @click="clear(item)">清缓存</button>
            <button type="button" class="proxy-quiet-button danger" :disabled="locked || !loaded" @click="confirmDelete(item, $event)">删除</button>
          </div>
        </template>
      </ProxyServerCard>
      <button v-if="!full" ref="addButton" type="button" class="proxy-add-card" aria-haspopup="dialog" aria-label="添加副 Emby" :disabled="!canAdd" @click="edit()">
        <span class="proxy-service-icon"><IconPlus :size="21" aria-hidden="true" /></span>
        <strong>添加副 Emby</strong>
        <span class="proxy-help">为 4K、限制级或家庭独立 Emby 分配独立 302 端口。未关联用户可走主网盘或共享池，也可跨服关联共享 115。</span>
      </button>
    </div>
    <SecondaryEmbyEditor v-if="opened" ref="editor" :token="token" :item="editing" :occupied="occupied" @close="opened = false" @saved="saved" />
  </section>
</template>
