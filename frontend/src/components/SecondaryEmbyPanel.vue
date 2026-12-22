<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref } from 'vue'
import { IconPlus } from '@tabler/icons-vue'
import { secondaryEmby, type SecondaryEmbyView } from '../types/embySecondary'
import ConfirmCard from './ConfirmCard.vue'
import SecondaryEmbyEditor from './SecondaryEmbyEditor.vue'

const props = defineProps<{ token: string; primaryPort?: number }>()
const lifecycle = new AbortController()
const api = secondaryEmby(props.token, lifecycle.signal)
const items = ref<SecondaryEmbyView[]>([])
const editing = ref<SecondaryEmbyView>(), opened = ref(false)
const editor = ref<InstanceType<typeof SecondaryEmbyEditor>>()
const addButton = ref<HTMLButtonElement>()
const deleting = ref(''), busy = ref(false), error = ref(''), notice = ref('')
const sources = { primary: '未关联走主网盘', assigned: '未关联走共享池', deny: '仅限已关联用户' }
const occupied = computed(() => [props.primaryPort ?? 8097, ...items.value.filter(s => s.id !== editing.value?.id).map(s => s.proxyPort)])
const dirty = computed(() => !!editor.value?.dirty)
let deleteTrigger: HTMLButtonElement | undefined

async function run(action: () => Promise<void>) {
  if (busy.value || opened.value) return
  busy.value = true; error.value = ''; notice.value = ''
  try { await action() }
  catch (e) { if (!lifecycle.signal.aborted) error.value = e instanceof Error ? e.message : '副 Emby 请求失败' }
  finally { busy.value = false }
}
function refresh() {
  return run(async () => {
    deleting.value = ''
    items.value = (await api.list()).secondaries ?? []
  })
}
function edit(item?: SecondaryEmbyView) {
  editing.value = item
  error.value = ''; notice.value = ''; deleting.value = ''
  opened.value = true
}
function saved(list: SecondaryEmbyView[]) {
  items.value = list ?? []
  opened.value = false
  notice.value = '副 Emby 设置已保存。'
}
function confirmDelete(item: SecondaryEmbyView, event: MouseEvent) {
  deleteTrigger = event.currentTarget as HTMLButtonElement
  deleting.value = item.id
  error.value = ''; notice.value = ''
}
async function cancelDelete() {
  deleting.value = ''
  await nextTick()
  deleteTrigger?.focus()
}
async function remove(item: SecondaryEmbyView) {
  if (deleting.value !== item.id || busy.value) return
  await run(async () => {
    items.value = (await api.remove(item.id)).secondaries ?? []
    deleting.value = ''
    notice.value = '已删除副 Emby 配置。'
  })
  await nextTick()
  if (!deleting.value) addButton.value?.focus()
}
function clear(item: SecondaryEmbyView) {
  if (!item.listening) return
  void run(async () => {
    const result = await api.clearLinks(item.id)
    if (result.secondaries) items.value = result.secondaries
    notice.value = `已清空“${item.name}”的直链缓存。`
  })
}
defineExpose({ refresh, dirty })
onBeforeUnmount(() => lifecycle.abort())
</script>

<template>
  <section class="proxy-card space-y-3" aria-labelledby="secondary-heading">
    <header class="proxy-card-heading flex-wrap">
      <h2 id="secondary-heading" class="proxy-card-title">副 Emby 302 服务</h2>
      <button ref="addButton" type="button" class="proxy-button" aria-haspopup="dialog" :disabled="busy" @click="edit()">
        <IconPlus :size="16" aria-hidden="true" />添加副 Emby
      </button>
    </header>
    <p class="proxy-help">适用于限制级、4K 或家庭独立 Emby。每台使用独立 302 端口，可跨服关联主成员共享 115 播放来源，不影响主 Emby 的同步、追更与邀请。</p>
    <p v-if="error" role="alert" class="proxy-alert is-error">{{ error }} <button type="button" class="underline" :disabled="busy" @click="refresh">重新读取</button></p>
    <p v-else-if="notice" role="status" class="proxy-inline-success">{{ notice }}</p>
    <article v-for="item in items" :key="item.id" class="min-w-0 space-y-2 border-t border-slate-200 pt-4 dark:border-slate-700" :aria-label="item.name">
      <div class="proxy-status-title">
        <h3 class="break-all text-sm font-semibold">{{ item.name }}</h3>
        <span class="proxy-help">{{ item.serverName }}</span>
        <span class="proxy-chip" :data-tone="item.error ? 'danger' : item.listening ? 'success' : undefined">
          {{ item.error ? '运行异常' : item.listening ? '监听端口 ' + item.proxyPort : '已停止' }}
        </span>
      </div>
      <p class="proxy-help">{{ item.url }}</p>
      <p v-if="item.error" role="alert" class="proxy-alert is-error">{{ item.error }}</p>
      <div class="flex flex-wrap gap-2">
        <span class="proxy-chip">{{ sources[item.defaultSource] }}</span>
        <span class="proxy-chip">已关联 {{ item.bindingCount }} 个账号</span>
        <span v-if="item.allowDownload" class="proxy-chip">原文件下载</span>
        <span v-if="item.refreshAfterOrganize" class="proxy-chip">整理后刷新</span>
      </div>
      <ConfirmCard v-if="deleting === item.id" autofocus @keydown.esc.prevent="!busy && cancelDelete()"
        :message="`确认删除“${item.name}”？将${item.bindingCount ? '同步解除 ' + item.bindingCount + ' 个本地跨服关联并' : ''}停止 302 监听，不会删除该 Emby 中的账号。`"
        cancel-label="取消" confirm-label="确认删除" :cancel-disabled="busy" :confirm-disabled="busy" @cancel="cancelDelete" @confirm="remove(item)" />
      <div v-show="deleting !== item.id" class="flex flex-wrap justify-end gap-1">
        <button type="button" class="proxy-secondary-button" :disabled="busy" aria-haspopup="dialog" @click="edit(item)">编辑</button>
        <button type="button" class="proxy-secondary-button" :disabled="busy || !item.listening" @click="clear(item)">清空直链缓存</button>
        <button type="button" class="proxy-secondary-button !text-red-700 dark:!text-red-300" :disabled="busy" @click="confirmDelete(item, $event)">删除</button>
      </div>
    </article>
    <SecondaryEmbyEditor v-if="opened" ref="editor" :token="token" :item="editing" :occupied="occupied" @close="opened = false" @saved="saved" />
  </section>
</template>
