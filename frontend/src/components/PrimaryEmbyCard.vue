<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { EmbyConnectionSavedError, primaryConnection, testEmbyConnection, type EmbyConfig } from '../types/emby'
import { primaryProxy, type EmbyProxyStatus, type EmbyProxyDraft } from '../types/embyProxy'
import { mergeEmbySettings, normalizeEmbyUrl } from '../lib/emby-settings'
import SettingSwitch from './SettingSwitch.vue'
import EmbyCardHeader from './EmbyCardHeader.vue'

const props = defineProps<{
  token: string; status: EmbyProxyStatus; connection: EmbyConfig; memberSyncError: string; occupied: number[]
  disabled: boolean; ready: boolean; pending: string; checkSnapshot: () => Promise<boolean>
}>()
const emit = defineEmits<{ connected: [config: EmbyConfig, syncError: string]; saved: [status: EmbyProxyStatus] }>()
const lifecycle = new AbortController()
const savedConnection = ref(props.connection)
function settings(status: EmbyProxyStatus): EmbyProxyDraft & { allowDownload: boolean } {
  const { enabled, directLinkCacheMinutes, port, accountId, url } = status.config
  return { enabled, directLinkCacheMinutes, port, accountId, url, allowDownload: status.allowDownload }
}
const baseline = ref(settings(props.status)), draft = ref({ ...baseline.value })
const initialUrl = computed(() => savedConnection.value.configured ? savedConnection.value.url : baseline.value.url || savedConnection.value.url || '')
const url = ref(initialUrl.value), apiKey = ref('')
const urlField = ref<HTMLInputElement>(), keyField = ref<HTMLInputElement>()
const normalizedUrl = computed(() => normalizeEmbyUrl(url.value))
const urlChanged = computed(() => normalizedUrl.value !== normalizeEmbyUrl(initialUrl.value))
const keyRequired = computed(() => !savedConnection.value.configured || urlChanged.value)
const connectionDirty = computed(() => keyRequired.value || !!apiKey.value.trim())
const retryProxy = ref(false)
const operation = ref<'test' | 'check' | 'save'>(), error = ref(''), verified = ref('')
const busy = computed(() => !!operation.value)
const conflict = computed(() => props.occupied.includes(draft.value.port))
const downloadDirty = computed(() => draft.value.allowDownload !== baseline.value.allowDownload)
const proxyDirty = computed(() => draft.value.enabled !== baseline.value.enabled || draft.value.port !== baseline.value.port ||
  draft.value.directLinkCacheMinutes !== baseline.value.directLinkCacheMinutes)
// 首次空表单尚未输入时可直接退出。已保存的连接不随反代草稿一起撤销。
const memberSyncPending = computed(() => !!props.memberSyncError)
const draftDirty = computed(() => urlChanged.value || !!apiKey.value.trim() || downloadDirty.value || proxyDirty.value)
const dirty = computed(() => memberSyncPending.value || draftDirty.value || retryProxy.value)
const addressMismatch = computed(() => props.connection.configured && props.status.config.url !== props.connection.url)
const needsApply = computed(() => !!props.status.error || (props.status.config.enabled && !props.status.listening) || addressMismatch.value)
const connectionSaved = ref(false)
const locked = computed(() => props.disabled || busy.value)
const stale = ref(false)
const canSave = computed(() => !stale.value && !conflict.value && (dirty.value || needsApply.value))
const syncWarning = computed(() => {
  if (!memberSyncPending.value || busy.value || connectionDirty.value) return ''
  return '主 Emby 连接已保存，但成员地址同步尚未完成：' + props.memberSyncError + ' 请直接再次保存重试，无需重新填写 API Key。'
})
watch([url, apiKey], () => { verified.value = ''; error.value = '' }, { flush: 'sync' })

function reset(config: EmbyConfig, status: EmbyProxyStatus) {
  savedConnection.value = config
  baseline.value = settings(status)
  url.value = initialUrl.value
  apiKey.value = ''
  draft.value = { ...baseline.value }
  stale.value = false
  connectionSaved.value = false
  retryProxy.value = false
  error.value = ''; verified.value = ''
}
// 只回填本地没有修改的字段。服务身份或地址变化时，不能将本地草稿带到另一台服务器。
watch([() => props.connection, () => props.status], ([connection, status]) => {
  // 两步保存之间的连接回传已由 applyConnection 处理，不能清掉第二步的重试状态。
  if (stale.value || operation.value === 'save') return
  if (!dirty.value && operation.value !== 'check') return reset(connection, status)
  if (connection.serverId !== savedConnection.value.serverId || connection.url !== savedConnection.value.url ||
    connection.configured !== savedConnection.value.configured || status.config.url !== baseline.value.url) {
    stale.value = true
    return
  }
  const latest = settings(status)
  stale.value = mergeEmbySettings(baseline.value, draft.value, latest)
  baseline.value = latest
  savedConnection.value = connection
})
function restore() {
  reset(props.connection, props.status)
}
function validateConnection() {
  if (!urlField.value?.reportValidity() || !keyField.value?.reportValidity()) return false
  try {
    const address = new URL(normalizedUrl.value)
    if (!['http:', 'https:'].includes(address.protocol) || address.username || address.password) throw new Error()
  } catch { error.value = '请填写不含账号密码的 HTTP 或 HTTPS 原服务器地址。'; return false }
  if (keyRequired.value && !apiKey.value.trim()) { error.value = '请填写此服务器的 API Key。'; return false }
  return true
}
async function test() {
  if (locked.value || stale.value || !validateConnection()) return
  operation.value = 'test'; error.value = ''; verified.value = ''
  try {
    const { server } = await testEmbyConnection(props.token, lifecycle.signal, { url: normalizedUrl.value, apiKey: apiKey.value.trim() })
    if (!lifecycle.signal.aborted) verified.value = '连接成功，' + server.ServerName + '（服务 ID ' + server.Id + '）'
  } catch (e) {
    if (!lifecycle.signal.aborted) error.value = e instanceof Error ? e.message : '测试连接失败'
  } finally { operation.value = undefined }
}
function applyConnection(config: EmbyConfig, syncError = '') {
  savedConnection.value = config
  apiKey.value = ''
  url.value = config.url
  connectionSaved.value = true
  emit('connected', config, syncError)
}
async function save() {
  if (locked.value || !canSave.value || !validateConnection()) return
  operation.value = 'check'; error.value = ''; verified.value = ''
  let savingProxy = false
  try {
    // 主反代接口按整份配置保存，提交前再读取一次，避免未手动刷新时覆盖其他窗口的修改。
    if (!await props.checkSnapshot() || lifecycle.signal.aborted || !canSave.value) return
    operation.value = 'save'
    // 迁址时旧端口可能已不可用。变更反代后由 ApplyProxy 一并完成迁址和端口切换。
    if (connectionDirty.value || (memberSyncPending.value && !proxyDirty.value)) {
      const config = await primaryConnection(props.token, lifecycle.signal, { url: normalizedUrl.value, apiKey: apiKey.value.trim() })
      if (lifecycle.signal.aborted) return
      applyConnection(config)
    }
    // 两步写入独立生效，失败重试只提交尚未生效的反代设置。
    const effectiveUrl = savedConnection.value.url
    let result = props.status
    if (needsApply.value || retryProxy.value || proxyDirty.value || downloadDirty.value || (connectionSaved.value && draft.value.enabled) || props.status.config.url !== effectiveUrl) {
      savingProxy = true
      result = await primaryProxy(props.token, lifecycle.signal, {
        ...draft.value, url: effectiveUrl,
        allowDownload: downloadDirty.value ? draft.value.allowDownload : undefined,
      })
    }
    if (!lifecycle.signal.aborted) {
      reset(savedConnection.value, result)
      emit('saved', result)
    }
  } catch (e) {
    if (lifecycle.signal.aborted) return
    if (e instanceof EmbyConnectionSavedError) {
      applyConnection(e.config, e.message)
      return
    }
    if (savingProxy) retryProxy.value = true
    const reason = e instanceof Error ? e.message : '保存主 Emby 配置失败'
    error.value = savingProxy && connectionSaved.value ? '主 Emby 连接已保存，但 302 设置尚未生效：' + reason : reason
  } finally { operation.value = undefined }
}
defineExpose({ dirty, busy })
onBeforeUnmount(() => { lifecycle.abort(); apiKey.value = '' })
</script>

<template>
  <article class="proxy-server proxy-card" aria-label="主 Emby">
    <EmbyCardHeader primary name="主 Emby" :tag="connection.configured ? connection.serverName || '主服' : '未连接'"
      :port="status.config.port" :listening="status.listening" :error="status.error" :pending="pending" />
    <form @submit.prevent="save">
      <fieldset class="proxy-fields" :disabled="locked">
        <p v-if="status.error" role="alert" class="proxy-error">{{ status.error }}</p>
        <p v-if="status.config.enabled && !status.listening" class="proxy-pending">配置已启用，当前未监听。</p>
        <p v-if="stale" role="alert" class="proxy-error">主服配置已在其他位置变更，请还原后重新编辑。</p>
        <p v-else-if="error || syncWarning" role="alert" class="proxy-error">{{ error || syncWarning }}</p>
        <p v-else-if="addressMismatch" class="proxy-pending">反代地址与主服连接不一致，应用后将同步到当前主服。</p>
        <p v-if="verified" role="status" class="proxy-inline-success">{{ verified }}</p>
        <div class="proxy-field">
          <label for="proxy-url">Emby 原服务器地址</label>
          <input id="proxy-url" ref="urlField" v-model.trim="url" type="url" required placeholder="http://192.168.0.3:8096" class="proxy-input font-mono" />
        </div>
        <div class="proxy-field">
          <label for="proxy-api-key">API Key</label>
          <div class="proxy-input-row">
            <input id="proxy-api-key" ref="keyField" v-model="apiKey" type="password" autocomplete="new-password" class="proxy-input"
              :required="keyRequired" :placeholder="keyRequired ? '填写此服务器的 API Key' : '已保存，留空保留原密钥'" />
            <button type="button" class="proxy-refresh-button" :disabled="stale" @click="test">{{ operation === 'test' ? '测试中…' : '测试' }}</button>
          </div>
        </div>
        <div class="proxy-field-grid">
          <div class="proxy-field">
            <label for="proxy-port">反代监听端口</label>
            <input id="proxy-port" v-model.number="draft.port" type="number" min="1024" max="65535" step="1" required class="proxy-input font-mono"
              :aria-invalid="conflict" :aria-describedby="conflict ? 'proxy-port-help' : undefined" />
          </div>
          <div class="proxy-field">
            <label for="proxy-cache-minutes">直链缓存（分钟）</label>
            <input id="proxy-cache-minutes" v-model.number="draft.directLinkCacheMinutes" type="number" min="0" max="30" step="1" required class="proxy-input font-mono" title="默认 9 分钟，0 为关闭。命中不续期。" />
          </div>
          <p v-if="conflict" id="proxy-port-help" role="alert" class="proxy-error col-span-full">该端口已由副 Emby 使用。</p>
        </div>
        <div class="proxy-switch-list">
          <SettingSwitch v-model="draft.enabled" trailing label="启用 302 并接管播放">
            <p v-if="draft.enabled !== status.config.enabled" class="proxy-pending">{{ draft.enabled ? '待保存后启动入口' : '待保存后停止入口' }}</p>
          </SettingSwitch>
          <SettingSwitch v-model="draft.allowDownload" trailing label="允许下载原文件" title="仍需 Emby 下载权限及有效网盘绑定。" />
        </div>
      </fieldset>
      <footer class="proxy-server-foot">
        <span v-if="ready" class="proxy-state" data-tone="success">主 115 就绪</span>
        <span v-else class="proxy-help">主 115 待确认</span>
        <div class="proxy-footer-actions">
          <button v-if="draftDirty || stale || retryProxy" type="button" :disabled="locked" class="proxy-quiet-button" @click="restore">还原</button>
          <button type="submit" class="proxy-button" :disabled="locked || !canSave">{{ operation === 'save' || operation === 'check' ? '保存中…' : needsApply && !dirty ? '重新应用' : '保存' }}</button>
        </div>
      </footer>
    </form>
  </article>
</template>
