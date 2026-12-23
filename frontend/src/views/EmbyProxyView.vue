<script setup lang="ts">
import { IconPlus, IconRefresh } from '@tabler/icons-vue'
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import PlaybackDevicePolicy from '../components/PlaybackDevicePolicy.vue'
import EmbyForeignServerNotice from '../components/EmbyForeignServerNotice.vue'
import ManagementLayout from '../components/ManagementLayout.vue'
import P115PrimaryStatus from '../components/P115PrimaryStatus.vue'
import PrimaryEmbyCard from '../components/PrimaryEmbyCard.vue'
import EmbyCardHeader from '../components/EmbyCardHeader.vue'
import SettingSwitch from '../components/SettingSwitch.vue'
import SecondaryEmbyPanel from '../components/SecondaryEmbyPanel.vue'
import type { P115Account } from '../types/p115Accounts'
import { p115Request } from '../lib/p115-api'
import { primaryProxy, setProxyDebug, type EmbyProxyStatus } from '../types/embyProxy'
import { primaryConnection, type EmbyConfig } from '../types/emby'
import { invalidateEmbyMissingCache } from '../composables/useEmbyMissingSession'
import '../styles/emby-proxy.css'

const props = defineProps<{ token: string }>()
defineEmits<{ logout: [] }>()
const status = ref<EmbyProxyStatus>()
const embyConfig = ref<EmbyConfig>()
const memberSyncError = ref('')
const readingConnection = ref(false), connectionError = ref('')
const debugBusy = ref(false), debugError = ref('')
const debugHint = '新请求详情仅存内存（非 DEBUG 摘要写入日志文件），隐藏敏感头，主/副 Emby 共用。'
const addButton = ref<HTMLButtonElement>()
const pendingLabel = computed(() => readError.value ? '状态未读取' : readingPrimary.value || !status.value ? '读取中…' : '')
const primaryCard = ref<InstanceType<typeof PrimaryEmbyCard>>()
const devicePolicy = ref<InstanceType<typeof PlaybackDevicePolicy>>()
const secondaryPanel = ref<InstanceType<typeof SecondaryEmbyPanel>>()
const foreignNotice = ref<InstanceType<typeof EmbyForeignServerNotice>>()
const archiving = ref(false), refreshing = ref(false)
const readingPrimary = ref(false), readingAccounts = ref(false)
const accounts = ref<P115Account[]>()
const readError = ref(''), accountError = ref(''), notice = ref('')
const lifecycle = new AbortController()
const loading = computed(() => refreshing.value || readingPrimary.value || readingConnection.value || readingAccounts.value)
const busy = computed(() => loading.value || debugBusy.value || archiving.value || !!primaryCard.value?.busy || !!secondaryPanel.value?.busy || !!devicePolicy.value?.busy)
const primaryPort = computed(() => readingPrimary.value || readError.value ? undefined : status.value?.config.port)
const ready = computed(() => !accountError.value && !!accounts.value?.some(a => a.primary && a.configured))
const primaryLocked = computed(() => archiving.value || readingPrimary.value || readingConnection.value || !!readError.value || !!connectionError.value || debugBusy.value)
const debugLocked = computed(() => archiving.value || readingPrimary.value || !!readError.value || !status.value || debugBusy.value || !!primaryCard.value?.busy)
const hasUnfinishedWork = computed(() => primaryCard.value?.dirty || devicePolicy.value?.dirty || secondaryPanel.value?.dirty)
const addHint = computed(() => secondaryPanel.value?.full ? '已达 10 台副 Emby 上限' : archiving.value ? '正在清理旧服务记录' : secondaryPanel.value?.busy ? '正在处理副 Emby 请求' : undefined)

async function toggleDebug(debug: boolean) {
  if (debugLocked.value) return
  debugBusy.value = true
  debugError.value = ''; notice.value = ''
  try {
    // 只在服务端确认后更新开关，失败保留上次已确认的状态。
    const result = await setProxyDebug(props.token, lifecycle.signal, debug)
    if (lifecycle.signal.aborted) return
    status.value = result
    notice.value = result.config.debug ? '已开启全站反代调试日志。' + debugHint : '已关闭全站反代调试日志。'
  } catch (e) {
    if (!lifecycle.signal.aborted) debugError.value = e instanceof Error ? e.message : '切换反代调试日志失败。'
  } finally { debugBusy.value = false }
}
async function readConnection() {
  if (readingConnection.value || archiving.value) return
  readingConnection.value = true
  connectionError.value = ''
  try {
    const result = await primaryConnection(props.token, lifecycle.signal)
    if (lifecycle.signal.aborted) return
    if (!result.configured || result.serverId !== embyConfig.value?.serverId || result.url !== embyConfig.value?.url) memberSyncError.value = ''
    embyConfig.value = result
  } catch (e) {
    if (!lifecycle.signal.aborted) connectionError.value = e instanceof Error ? e.message : '请重新读取主 Emby 连接。'
  } finally { readingConnection.value = false }
}
function connected(config: EmbyConfig, syncError: string) {
  // 使用保存接口返回的新基线，异服提示不等待后续 302 保存。
  embyConfig.value = config
  memberSyncError.value = syncError
  invalidateEmbyMissingCache()
  void foreignNotice.value?.refresh()
}
async function readPrimary() {
  if (readingPrimary.value || archiving.value) return
  readingPrimary.value = true
  debugError.value = ''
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
    await Promise.all([readConnection(), readPrimary(), readAccounts(), secondaryPanel.value?.refresh(), devicePolicy.value?.refresh()])
  } finally { refreshing.value = false }
}
async function checkSnapshot() {
  notice.value = ''
  await Promise.all([readConnection(), readPrimary()])
  // 等待主卡完成两份快照的字段合并及冲突检查。
  await nextTick()
  return !connectionError.value && !readError.value
}
function saved(result: EmbyProxyStatus) {
  memberSyncError.value = ''
  status.value = result
  notice.value = '主 Emby 配置已保存。'
}
function beforeUnload(event: BeforeUnloadEvent) {
  if (hasUnfinishedWork.value) { event.preventDefault(); event.returnValue = '' }
}
onBeforeRouteLeave(() => !hasUnfinishedWork.value || window.confirm('有未保存的设置。确定放弃修改并离开？'))
onMounted(() => { void load(); window.addEventListener('beforeunload', beforeUnload) })
onBeforeUnmount(() => { lifecycle.abort(); window.removeEventListener('beforeunload', beforeUnload) })
</script>

<template>
  <ManagementLayout class="proxy-ui" title="Emby 助手"
    description="管理主/副 Emby 连接与 302 原文件直链播放，始终禁止转码与重新封装。"
    :parent="{ label: 'Emby', to: '/emby' }" @logout="$emit('logout')">
    <template #actions>
      <button type="button" class="proxy-refresh-button" :disabled="busy" @click="load">
        <IconRefresh :size="16" :class="{ 'animate-spin motion-reduce:animate-none': loading }" aria-hidden="true" />
        刷新状态
      </button>
      <button type="button" ref="addButton" class="proxy-button" aria-haspopup="dialog" :disabled="!secondaryPanel?.canAdd" :title="addHint" @click="secondaryPanel?.add()">
        <IconPlus :size="16" aria-hidden="true" />添加副 Emby
      </button>
    </template>
    <div class="proxy-page">
      <EmbyForeignServerNotice ref="foreignNotice" :token="token" :disabled="busy" @busy="archiving = $event" @archived="load" />
      <P115PrimaryStatus v-if="accounts && !accountError" :accounts="accounts" />
      <p v-if="connectionError" role="alert" class="proxy-alert is-error">
        主 Emby 连接读取失败：{{ connectionError }}
        <button type="button" :disabled="archiving || readingConnection" class="underline" @click="readConnection">重试读取</button>
      </p>
      <p v-if="readError" role="alert" class="proxy-alert is-error">
        {{ status ? '刷新失败，当前显示上次读取的状态。' : '' }}{{ readError }}
        <button type="button" :disabled="archiving || readingPrimary" class="underline" @click="readPrimary">重试读取</button>
      </p>
      <p v-if="accountError" role="alert" class="proxy-alert is-error">
        网盘状态读取失败：{{ accountError }}
        <button type="button" :disabled="archiving || readingAccounts" class="underline" @click="readAccounts">重试读取</button>
      </p>
      <p v-if="notice" role="status" class="proxy-alert proxy-inline-success">{{ notice }}</p>
      <p v-if="debugError" role="alert" class="proxy-alert is-error">{{ debugError }}</p>
      <SecondaryEmbyPanel ref="secondaryPanel" :token="token" :primary-port="primaryPort" :disabled="archiving"
        @notice="notice = $event" @removed="addButton?.focus()">
        <template #controls>
          <PlaybackDevicePolicy ref="devicePolicy" :token="token" :disabled="archiving">
            <SettingSwitch label="反代调试日志" trailing deferred :model-value="!!status?.config.debug" :busy="debugBusy" :disabled="debugLocked"
              :title="debugHint" @update:model-value="toggleDebug" />
          </PlaybackDevicePolicy>
        </template>
        <PrimaryEmbyCard v-if="status && embyConfig" ref="primaryCard" :token="token" :status="status" :connection="embyConfig"
          :member-sync-error="memberSyncError" :ready="ready" :pending="pendingLabel" :disabled="primaryLocked"
          :occupied="secondaryPanel?.ports ?? []" :check-snapshot="checkSnapshot" @connected="connected" @saved="saved" />
        <article v-else class="proxy-card proxy-server" aria-label="主 Emby">
          <EmbyCardHeader primary name="主 Emby" :tag="connectionError ? '连接未读取' : '主服'" :pending="pendingLabel"
            :port="status?.config.port" :error="status?.error" :listening="status?.listening" />
          <p class="proxy-help p-4">{{ readError || connectionError ? '请重试读取配置。' : '正在读取主 Emby 配置…' }}</p>
        </article>
      </SecondaryEmbyPanel>
    </div>
  </ManagementLayout>
</template>
