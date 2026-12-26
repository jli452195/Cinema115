<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { IconCloudDownload, IconFolderPlus, IconMagnet, IconShare } from '@tabler/icons-vue'
import ManagementLayout from '../components/ManagementLayout.vue'
import P115PrimaryStatus from '../components/P115PrimaryStatus.vue'
import CloudDownloadDirectory from '../components/CloudDownloadDirectory.vue'
import ED2KRelayJobsPanel from '../components/ED2KRelayJobsPanel.vue'
import P115TransferTargetSettings from '../components/P115TransferTargetSettings.vue'
import { p115Request } from '../lib/p115-api'
import { cloudDownloadFeedback, isCloudDownloadUncertain, isCloudTargetChangedError, loadCloudDownloadConfig, submitCloudDownload, type CloudDownloadTargetSnapshot } from '../lib/cloud-download'
import { createCloudSubmissionHistory, submitCloudBatch, trackCloudBatch } from '../lib/cloud-download-batch'
import { useCloudDownloadTarget } from '../composables/useCloudDownloadTarget'
import type { P115Account } from '../types/p115Accounts'

type TransferTab = 'magnet' | 'share'

const props = defineProps<{ token: string }>()
defineEmits<{ logout: [] }>()
const lifecycle = new AbortController()
const route = useRoute()
const activeTab = ref<TransferTab>(route.query.tab === 'share' ? 'share' : 'magnet')
const accounts = ref<P115Account[]>([])
const accountsLoaded = ref(false)
const url = ref('')
const submitting = ref(false)
const linkInput = ref<HTMLTextAreaElement>()
const relayPanel = ref<InstanceType<typeof ED2KRelayJobsPanel>>()
// 面板切换页签时会卸载，提交回执和待核对状态跟随当前转存页面。
const latestRelayJobId = ref<string>()
const pendingCheckCount = ref(0)
function showLatest(id?: string, pending = 0) {
  latestRelayJobId.value = id
  pendingCheckCount.value = pending
  relayPanel.value?.refreshLatest()
}

const submission = createCloudSubmissionHistory()
const checkBoth = '请先核对近期转存记录与 115 云下载，避免重复提交。'
const warning = ref('')
const error = ref('')
const notice = ref('')
const importingLegacy = ref(false)
const legacyConfig = ref<{ accountId: string; targetCID: string; targetPath: string }>()
const cloudTarget = useCloudDownloadTarget(props.token, lifecycle.signal, { autoLoad: false })
const directoryList = computed(() => ({
  profiles: cloudTarget.allProfiles.value,
  loading: cloudTarget.loading.value,
  error: cloudTarget.error.value,
}))

const configuredPrimary = computed(() => accounts.value.find(account => account.primary && account.configured))
const canSubmit = computed(() => !!configuredPrimary.value && cloudTarget.canSubmit.value && !!url.value.trim() && !submitting.value)
// 仅在当前主账号下列表为空、旧配置确实绑定当前主账号且尚未存在同账号同 CID 条目时提供显式导入。
const importableLegacy = computed(() => {
  const primary = configuredPrimary.value
  const legacy = legacyConfig.value
  if (!primary || !legacy || !cloudTarget.loaded.value || cloudTarget.loading.value || cloudTarget.error.value || cloudTarget.targets.value.length) return undefined
  if (legacy.accountId !== primary.id || !legacy.targetCID || !legacy.targetPath) return undefined
  if (cloudTarget.allProfiles.value.some(item => item.accountId === legacy.accountId && item.targetCID === legacy.targetCID)) return undefined
  return legacy
})

async function loadAccounts() {
  const data = await p115Request<{ accounts: P115Account[] }>(props.token, 'accounts', { signal: AbortSignal.any([lifecycle.signal, AbortSignal.timeout(15000)]) })
  accounts.value = data.accounts
  accountsLoaded.value = true
}

async function loadLegacyConfig() {
  try {
    const config = await loadCloudDownloadConfig(props.token, lifecycle.signal)
    if (!lifecycle.signal.aborted) legacyConfig.value = config
  } catch {
    /* 读取旧配置失败不影响正常目录列表管理。 */
  }
}

async function importLegacyDirectory() {
  const legacy = importableLegacy.value
  if (!legacy || importingLegacy.value || submitting.value) return
  importingLegacy.value = true
  warning.value = ''
  error.value = ''
  notice.value = ''
  try {
    const path = legacy.targetCID === '0' ? '/' : legacy.targetPath
    await p115Request(props.token, 'cloud-download/profiles', {
      method: 'POST',
      body: JSON.stringify({ name: '默认下载目录', accountId: legacy.accountId, targetCID: legacy.targetCID, targetPath: path }),
      signal: AbortSignal.any([lifecycle.signal, AbortSignal.timeout(15000)]),
    })
    await cloudTarget.load()
    notice.value = '已将原下载目录导入为转存目录。'
  } catch (reason) {
    if (!lifecycle.signal.aborted) error.value = reason instanceof Error ? reason.message : '导入原下载目录失败'
  } finally {
    importingLegacy.value = false
  }
}

async function submit() {
  if (!canSubmit.value) return
  const snapshot = cloudTarget.snapshot()
  if (!snapshot) return
  submitting.value = true
  pendingCheckCount.value = 0
  warning.value = ''
  error.value = ''
  notice.value = ''
  const urls = url.value.split(/\r?\n/).map(line => line.trim()).filter(Boolean)
  const request = submission(snapshot, urls)
  try {
    if (request.blocked.size) {
      url.value = urls.filter((_, i) => !request.blocked.has(i)).join('\n')
      warning.value = `已移除 ${request.blocked.size} 条其他请求中待核对的链接，本次未提交。${checkBoth}`
      showLatest(undefined, request.blocked.size)
      return
    }
    if (urls.length === 1) {
      const receipt = await submitCloudDownload(props.token, snapshot, urls[0]!, lifecycle.signal, request.id)
      request.finish()
      const feedback = cloudDownloadFeedback(snapshot.targetPath, receipt)
      if (feedback.kind === 'error') error.value = feedback.message
      else if (feedback.kind === 'warning') warning.value = feedback.message
      else notice.value = feedback.message
      if (receipt.relayed || receipt.job || receipt.relayJobId) showLatest(receipt.relayJobId || receipt.job?.id)
      url.value = ''
    } else {
      request.finish(await submitBatch(urls, snapshot, request.id, request.previouslyUnknown))
    }
  } catch (reason) {
    if (!lifecycle.signal.aborted) {
      const message = reason instanceof Error ? reason.message : '提交云下载失败'
      if (urls.length === 1 && isCloudDownloadUncertain(reason)) {
        // 原请求可能已经入队，只保留原编号供核对，避免换号重复提交。
        request.finish([0])
        url.value = ''
        warning.value = `提交结果尚未确认，已移除这条链接。${checkBoth}`
        showLatest(undefined, 1)
      } else {
        if (isCloudTargetChangedError(reason)) await cloudTarget.handleTargetChanged(snapshot, message)
        error.value = message
      }
    }
  } finally {
    submitting.value = false
  }
}

async function submitBatch(urls: string[], target: CloudDownloadTargetSnapshot, requestId: string, previouslyUnknown: number[]) {
  const receipts = trackCloudBatch(urls.length, previouslyUnknown)
  const rejected = new Set<number>()
  let accepted = 0
  let relayed = 0
  let relayJobId: string | undefined
  let firstFailure = ''
  try {
    await submitCloudBatch(props.token, target, urls, lifecycle.signal, event => {
      receipts.accept(event)
      if (event.type !== 'result' || receipts.uncertain.has(event.index)) return
      if (event.accepted) {
        accepted++
        if (event.relayed) relayed++
        relayJobId ||= event.relayJobId
      } else {
        rejected.add(event.index)
        firstFailure ||= event.error || '提交失败'
      }
    }, requestId)
  } catch (reason) {
    if (lifecycle.signal.aborted) throw reason
    if (isCloudTargetChangedError(reason)) throw reason
    if ((reason as { beforeStart?: boolean })?.beforeStart) {
      notice.value = '已提交 0 条'
      throw reason
    }
  }
  const unknown = receipts.unknownIndexes()
  // 已接收和接收结果不明的链接从输入框移除，保留明确失败或尚未提交的链接。
  const retryable = urls.filter((_, index) => rejected.has(index) || (receipts.done && !receipts.completed.has(index) && !receipts.uncertain.has(index)))
  if (unknown.length) warning.value = `${unknown.length} 条提交结果待核对，已移出输入框。${checkBoth}`
  if (rejected.size) error.value += `${rejected.size} 条提交失败。首条错误为「${firstFailure}」。`
  const unsent = retryable.length - rejected.size
  if (unsent) error.value += `${unsent} 条尚未提交。`
  url.value = retryable.join('\n')
  if (accepted) notice.value = `已提交 ${accepted} 条` + (relayed ? `（其中 ${relayed} 条可在近期转存记录核对）` : '')
  if (relayed || relayJobId || unknown.length) showLatest(relayJobId, unknown.length)
  return unknown
}

async function loadMagnetDirectories() {
  await cloudTarget.load()
  if (cloudTarget.accountID.value && !cloudTarget.targets.value.length && !cloudTarget.error.value) await loadLegacyConfig()
}

watch(activeTab, tab => {
  if (!pendingCheckCount.value) warning.value = ''
  if (tab === 'magnet' && !cloudTarget.loaded.value) void loadMagnetDirectories()
}, { immediate: true })
onMounted(() => {
  void loadAccounts().catch(reason => {
    if (!lifecycle.signal.aborted) error.value = reason instanceof Error ? reason.message : '读取 115 配置失败'
  })
})
onBeforeUnmount(() => lifecycle.abort())
</script>

<template>
  <ManagementLayout title="115 云转存" description="管理磁力下载和 Telegram 分享链接的接收目录。" :parent="{ label: '115 网盘', to: '/115' }" @logout="$emit('logout')">
    <div class="max-w-4xl">
      <div class="border-b border-slate-200 dark:border-slate-700" role="tablist" aria-label="115 转存类型">
        <button id="magnet-tab" type="button" role="tab" :aria-selected="activeTab === 'magnet'" aria-controls="magnet-panel" class="mr-5 inline-flex items-center gap-2 border-b-2 px-1 py-3 text-sm font-medium transition" :class="activeTab === 'magnet' ? 'border-blue-600 text-blue-700 dark:border-blue-400 dark:text-blue-300' : 'border-transparent text-slate-500 hover:text-slate-800 dark:text-slate-400 dark:hover:text-slate-200'" @click="activeTab = 'magnet'; error = ''; notice = ''"><IconMagnet :size="17" aria-hidden="true" />磁力/ED2K 转存</button>
        <button id="share-tab" type="button" role="tab" :aria-selected="activeTab === 'share'" aria-controls="share-panel" class="inline-flex items-center gap-2 border-b-2 px-1 py-3 text-sm font-medium transition" :class="activeTab === 'share' ? 'border-blue-600 text-blue-700 dark:border-blue-400 dark:text-blue-300' : 'border-transparent text-slate-500 hover:text-slate-800 dark:text-slate-400 dark:hover:text-slate-200'" @click="activeTab = 'share'; error = ''; notice = ''"><IconShare :size="17" aria-hidden="true" />115 链接转存</button>
      </div>

      <section v-if="activeTab === 'magnet'" id="magnet-panel" role="tabpanel" aria-labelledby="magnet-tab" class="space-y-5 pt-5">
        <section class="rounded-xl border border-slate-200 bg-white p-5 shadow-sm dark:border-slate-700 dark:bg-slate-900 sm:p-6">
          <div class="flex items-start gap-3"><span class="grid h-9 w-9 shrink-0 place-items-center rounded-lg bg-blue-50 text-blue-700 dark:bg-blue-950/60 dark:text-blue-300"><IconCloudDownload :size="19" aria-hidden="true" /></span><h2 class="text-base font-semibold text-slate-900 dark:text-slate-100">手动提交磁力或 ED2K</h2></div>
          <P115PrimaryStatus v-if="accountsLoaded" :accounts="accounts" class="mt-4" />
          <label class="mt-4 block text-sm font-medium text-slate-700 dark:text-slate-300">磁力或 ED2K 链接<textarea ref="linkInput" v-model="url" rows="3" :readonly="submitting" placeholder="每行一条链接" class="mt-2 block w-full resize-y rounded-lg border border-slate-200 bg-white p-3 text-sm text-slate-700 outline-none focus:border-blue-500 focus:ring-2 focus:ring-blue-100 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-200" /></label>
          <div class="mt-4 rounded-lg border border-slate-200 bg-slate-50 p-3 dark:border-slate-700 dark:bg-slate-950">
            <CloudDownloadDirectory :controller="cloudTarget" label="下载到" variant="panel" :disabled="submitting" />
            <div v-if="importableLegacy" class="mt-3 flex flex-wrap items-center justify-between gap-2 border-t border-slate-200 pt-3 dark:border-slate-800">
              <p class="min-w-0 text-xs leading-5 text-slate-500 dark:text-slate-400">检测到此前保存的下载目录：<span class="font-medium text-slate-700 dark:text-slate-200">{{ importableLegacy.targetCID === '0' ? '115 根目录' : importableLegacy.targetPath }}</span>（{{ importableLegacy.targetCID }}）</p>
              <button type="button" :disabled="importingLegacy || submitting" class="inline-flex shrink-0 items-center gap-1.5 rounded-lg border border-blue-200 bg-blue-50 px-3 py-1.5 text-xs font-medium text-blue-700 hover:bg-blue-100 disabled:opacity-40 dark:border-blue-800/60 dark:bg-blue-950/50 dark:text-blue-300 dark:hover:bg-blue-900/50" @click="importLegacyDirectory"><IconFolderPlus :size="15" aria-hidden="true" />{{ importingLegacy ? '导入中…' : '导入为转存目录' }}</button>
            </div>
          </div>
          <p v-if="error" role="alert" class="mt-4 break-words rounded-lg bg-status-danger-surface p-3 text-sm leading-6 text-status-danger">{{ warning }}{{ error }}</p>
          <p v-else-if="warning" role="alert" class="mt-4 break-words rounded-lg bg-status-warning-surface p-3 text-sm leading-6 text-status-warning">{{ warning }}</p>
          <p v-if="notice" role="status" class="mt-4 break-words rounded-lg bg-status-success-surface p-3 text-sm leading-6 text-status-success">{{ notice }}</p>
          <div class="mt-4 flex justify-end"><button type="button" :disabled="!canSubmit" class="inline-flex min-h-10 items-center gap-2 rounded-lg bg-blue-600 px-4 text-sm font-medium text-white hover:bg-blue-700 disabled:cursor-not-allowed disabled:opacity-40" @click="submit"><IconCloudDownload :size="17" aria-hidden="true" />{{ submitting ? '正在提交…' : '提交' }}</button></div>
        </section>
        <ED2KRelayJobsPanel ref="relayPanel" :token="token" default-source-module="cloud_download" :latest-id="latestRelayJobId" :pending-check-count="pendingCheckCount"
          @deleted="id => { if (id === latestRelayJobId) latestRelayJobId = undefined }"
          @checked="pendingCheckCount = 0; warning = ''" @restore-focus="linkInput?.focus({ preventScroll: true })" />
        <P115TransferTargetSettings :token="token" endpoint="cloud-download/profiles" :account-id="configuredPrimary?.id || ''" :account-ready="!!configuredPrimary" :directory-list="directoryList" title="磁力/ED2K 转存目录" description="手动提交和网页资源搜索共用。可在 Telegram 配置中分配给 Bot。" empty-text="还没有磁力/ED2K 转存目录" @change="loadMagnetDirectories" />
      </section>

      <section v-else id="share-panel" role="tabpanel" aria-labelledby="share-tab" class="space-y-5 pt-5">
        <section class="rounded-xl border border-slate-200 bg-white p-5 dark:border-slate-700 dark:bg-slate-900 sm:p-6">
          <div class="flex items-start gap-3"><span class="grid h-9 w-9 shrink-0 place-items-center rounded-lg bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-200"><IconShare :size="18" aria-hidden="true" /></span><div><h2 class="text-base font-semibold text-slate-900 dark:text-slate-100">115 分享链接接收目录</h2><p class="mt-1 text-sm leading-6 text-slate-500 dark:text-slate-400">网页资源搜索与 Telegram 共用转存目录，直接保存分享内容，不生成 STRM。网页只有一个有效目录时自动使用；多个目录选择一次后继续复用。</p></div></div>
          <P115PrimaryStatus v-if="accountsLoaded" :accounts="accounts" class="mt-4" />
        </section>
        <P115TransferTargetSettings :token="token" endpoint="share-transfer/profiles" :account-id="configuredPrimary?.id || ''" :account-ready="!!configuredPrimary" title="115 链接转存目录" description="创建后即可在网页搜索结果中选择；也可在 Telegram Bot 配置页将目录分配给 Bot，无需绑定 Bot 即可用于网页。" empty-text="还没有 115 链接转存目录" />
      </section>
    </div>
  </ManagementLayout>
</template>
