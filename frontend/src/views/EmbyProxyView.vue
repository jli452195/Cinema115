<script setup lang="ts">
import { IconPlus, IconRefresh } from '@tabler/icons-vue'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import PlaybackDevicePolicy from '../components/PlaybackDevicePolicy.vue'
import EmbyForeignServerNotice from '../components/EmbyForeignServerNotice.vue'
import ManagementLayout from '../components/ManagementLayout.vue'
import P115PrimaryStatus from '../components/P115PrimaryStatus.vue'
import PrimaryEmbyProxyEditor from '../components/PrimaryEmbyProxyEditor.vue'
import ProxyServerCard from '../components/ProxyServerCard.vue'
import SecondaryEmbyPanel from '../components/SecondaryEmbyPanel.vue'
import type { P115Account } from '../types/p115Accounts'
import { p115Request } from '../lib/p115-api'
import { primaryProxy, type EmbyProxyStatus } from '../types/embyProxy'
import '../styles/emby-proxy.css'

const props = defineProps<{ token: string }>()
defineEmits<{ logout: [] }>()
const status = ref<EmbyProxyStatus>()
const primaryEditor = ref<InstanceType<typeof PrimaryEmbyProxyEditor>>()
const devicePolicy = ref<InstanceType<typeof PlaybackDevicePolicy>>()
const secondaryPanel = ref<InstanceType<typeof SecondaryEmbyPanel>>()
const foreignNotice = ref<InstanceType<typeof EmbyForeignServerNotice>>()
const archiving = ref(false), refreshing = ref(false), editing = ref(false)
const readingPrimary = ref(false), readingAccounts = ref(false)
const accounts = ref<P115Account[]>()
const readError = ref(''), accountError = ref(''), notice = ref('')
const lifecycle = new AbortController()
const loading = computed(() => refreshing.value || readingPrimary.value || readingAccounts.value)
const busy = computed(() => loading.value || archiving.value || !!primaryEditor.value?.busy || !!secondaryPanel.value?.busy || !!devicePolicy.value?.busy)
const primaryPort = computed(() => readingPrimary.value || readError.value ? undefined : status.value?.config.port)
const savedWithoutListener = computed(() => status.value?.config.enabled && !status.value.listening)
const cacheSummary = computed(() => {
  const config = status.value?.config
  if (!config) return '待核实'
  const duration = config.directLinkCacheMinutes ? config.directLinkCacheMinutes + ' 分钟' : '已关闭'
  return duration + (config.debug ? ' · 调试日志' : '')
})
const ready = computed(() => !loading.value && accounts.value?.some(a => a.primary && a.configured) && !readError.value && !accountError.value && !status.value?.error && !savedWithoutListener.value)
const hasUnfinishedWork = computed(() => primaryEditor.value?.dirty || devicePolicy.value?.dirty || secondaryPanel.value?.dirty)
const addHint = computed(() => secondaryPanel.value?.full ? '已达 10 台副 Emby 上限' : archiving.value ? '正在清理旧服务记录' : secondaryPanel.value?.busy ? '正在处理副 Emby 请求' : undefined)

async function readPrimary() {
  if (readingPrimary.value || archiving.value || editing.value) return
  readingPrimary.value = true
  readError.value = ''
  try {
    const result = await primaryProxy(props.token, lifecycle.signal)
    if (!lifecycle.signal.aborted) status.value = result
  } catch (e) {
    if (!lifecycle.signal.aborted) readError.value = e instanceof Error ? e.message : '加载反代配置失败'
  } finally { readingPrimary.value = false }
}
async function readAccounts() {
  if (readingAccounts.value || archiving.value) return
  readingAccounts.value = true
  accountError.value = ''
  try {
    const result = await p115Request<{ accounts: P115Account[] }>(props.token, 'accounts', { signal: lifecycle.signal })
    if (!lifecycle.signal.aborted) accounts.value = result.accounts
  } catch (e) {
    if (!lifecycle.signal.aborted) accountError.value = e instanceof Error ? e.message : '加载网盘账号失败'
  } finally { readingAccounts.value = false }
}

async function load() {
  if (busy.value) return
  refreshing.value = true
  notice.value = ''
  // 异服提示独立读取，远端超时不阻塞反代配置。
  void foreignNotice.value?.refresh()
  try {
    // 各区独立回填并解锁，整批请求仅用于防止重复刷新和归档。
    await Promise.all([readPrimary(), readAccounts(), secondaryPanel.value?.refresh(), devicePolicy.value?.refresh()])
  } finally { refreshing.value = false }
}
function saved(result: EmbyProxyStatus) {
  status.value = result
  editing.value = false
  notice.value = '主 Emby 反代配置已保存。'
}
function beforeUnload(event: BeforeUnloadEvent) {
  if (hasUnfinishedWork.value) { event.preventDefault(); event.returnValue = '' }
}
onBeforeRouteLeave(() => !hasUnfinishedWork.value || window.confirm('有未保存的设置。确定放弃修改并离开？'))
onMounted(() => { void load(); window.addEventListener('beforeunload', beforeUnload) })
onBeforeUnmount(() => { lifecycle.abort(); window.removeEventListener('beforeunload', beforeUnload) })
</script>

<template>
  <ManagementLayout class="proxy-ui" title="Emby 302 与媒体访问"
    description="按 Emby 权限和网盘绑定提供原文件直链播放，始终禁止转码与重新封装。"
    :parent="{ label: 'Emby', to: '/emby' }" @logout="$emit('logout')">
    <template #actions>
      <button type="button" class="proxy-refresh-button" :disabled="busy" @click="load">
        <IconRefresh :size="16" :class="{ 'animate-spin motion-reduce:animate-none': loading }" aria-hidden="true" />
        刷新状态
      </button>
      <button type="button" class="proxy-soft-button" aria-haspopup="dialog" :disabled="!secondaryPanel?.canAdd" :title="addHint" @click="secondaryPanel?.add()">
        <IconPlus :size="16" aria-hidden="true" />添加副 Emby
      </button>
    </template>
    <div class="proxy-page">
      <EmbyForeignServerNotice ref="foreignNotice" :token="token" :disabled="busy" @busy="archiving = $event" @archived="load" />
      <P115PrimaryStatus v-if="accounts && !accountError" :accounts="accounts" />
      <p v-if="readError" role="alert" class="proxy-alert is-error">
        {{ status ? '刷新失败，当前显示上次读取的状态。' : '' }}{{ readError }}
        <button type="button" :disabled="archiving || readingPrimary" class="underline" @click="readPrimary">重试读取</button>
      </p>
      <p v-if="accountError" role="alert" class="proxy-alert is-error">
        网盘状态读取失败：{{ accountError }}
        <button type="button" :disabled="archiving || readingAccounts" class="underline" @click="readAccounts">重试读取</button>
      </p>
      <p v-if="notice" role="status" class="proxy-alert proxy-inline-success">{{ notice }}</p>
      <SecondaryEmbyPanel ref="secondaryPanel" :token="token" :primary-port="primaryPort" :disabled="archiving" @notice="notice = $event">
        <template #status><span v-if="ready" class="proxy-help ml-auto">主 115 账号已就绪</span></template>
        <ProxyServerCard name="主 Emby" subtitle="主服 · 索引、追更与邀请共用" :port="status?.config.port" :url="status?.config.url"
          :listening="status?.listening" :error="status?.error" :pending-label="status ? '' : readError ? '状态未读取' : '读取中…'"
          :disabled="archiving || readingPrimary || !status || !!readError" @configure="notice = ''; editing = true">
          <template #warning>
            <p v-if="savedWithoutListener" class="proxy-pending">配置已启用，当前未监听。</p>
          </template>
          <div><dt>原文件下载</dt><dd>{{ status ? status.allowDownload ? '已开放' : '已关闭' : '待核实' }}</dd></div>
          <div><dt>直链缓存</dt><dd>{{ cacheSummary }}</dd></div>
          <template #actions><span class="proxy-help truncate">遵循各用户 115 来源配置</span></template>
        </ProxyServerCard>
      </SecondaryEmbyPanel>
      <PlaybackDevicePolicy ref="devicePolicy" :token="token" :disabled="archiving" />
      <PrimaryEmbyProxyEditor v-if="editing && status" ref="primaryEditor" :token="token" :status="status"
        :occupied="secondaryPanel?.ports ?? []" @close="editing = false" @saved="saved" />
    </div>
  </ManagementLayout>
</template>
