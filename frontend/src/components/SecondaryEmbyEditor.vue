<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { IconChevronDown } from '@tabler/icons-vue'
import { secondaryEmby, type SecondaryDefaultSource, type SecondaryDraft, type SecondaryEmbyView, type SecondaryIdentity } from '../types/embySecondary'
import ProxyConfigDialog from './ProxyConfigDialog.vue'
import SelectMenu from './SelectMenu.vue'
import SettingSwitch from './SettingSwitch.vue'

const props = defineProps<{ token: string; item?: SecondaryEmbyView; occupied: number[] }>()
const emit = defineEmits<{ close: []; saved: [items: SecondaryEmbyView[]] }>()
const lifecycle = new AbortController()
const advanced = ref<HTMLDetailsElement>(), mappings = ref<HTMLTextAreaElement>()
const item = props.item
const initial: SecondaryDraft = {
  name: item?.name ?? '', url: item?.url ?? '', apiKey: '',
  proxyEnabled: item?.proxyEnabled ?? false, proxyPort: item?.proxyPort ?? nextPort(),
  defaultSource: item?.defaultSource ?? 'primary', allowDownload: item?.allowDownload ?? false,
  directLinkCacheMinutes: item?.directLinkCacheMinutes ?? 9, debug: item?.debug ?? false,
  refreshAfterOrganize: item?.refreshAfterOrganize ?? false, refreshPathMappings: item?.refreshPathMappings ?? '',
}
function nextPort() {
  let port = 8098
  while (props.occupied.includes(port)) port++
  return port
}
const sources: { label: string; value: SecondaryDefaultSource }[] = [
  { label: '管理员主网盘', value: 'primary' },
  { label: '管理员动态共享池', value: 'assigned' },
  { label: '仅限已关联主成员的账号', value: 'deny' },
]
const draft = ref({ ...initial })
const operation = ref<'test' | 'save'>(), verified = ref<SecondaryIdentity>()
const error = ref('')
const dirty = computed(() => JSON.stringify(draft.value) !== JSON.stringify(initial))
const conflict = computed(() => props.occupied.includes(draft.value.proxyPort))
const keyRequired = !item?.hasApiKey
const busy = computed(() => !!operation.value)
const retainedMappings = computed(() => !draft.value.refreshAfterOrganize && !!draft.value.refreshPathMappings.trim())
const mappingError = computed(() => /路径替换|路径映射/.test(error.value))
watch([advanced, retainedMappings], ([details, retained]) => {
  if (details && retained) details.open = true
})
watch(() => [draft.value.url, draft.value.apiKey], () => { verified.value = undefined; error.value = '' })
defineExpose({ dirty, busy })

async function submit(action: 'test' | 'save') {
  if (busy.value) return
  const api = secondaryEmby(props.token, lifecycle.signal)
  error.value = ''
  if (!draft.value.url || (keyRequired && !draft.value.apiKey)) { error.value = '请填写原服务器地址和 API Key。'; return }
  try {
    const url = new URL(draft.value.url)
    if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password) throw new Error()
  } catch { error.value = '请填写不含账号密码的 HTTP 或 HTTPS 原服务器地址。'; return }
  if (action === 'save' && (!draft.value.name || conflict.value)) return
  operation.value = action
  try {
    if (action === 'test') {
      verified.value = undefined
      verified.value = await api.test(item?.id, draft.value)
    } else {
      const result = await api.save(item?.id, draft.value, initial.allowDownload)
      if (!lifecycle.signal.aborted) emit('saved', result.secondaries)
    }
  } catch (e) {
    if (!lifecycle.signal.aborted) error.value = e instanceof Error ? e.message : '副 Emby 请求失败，请重试。'
  } finally { operation.value = undefined }
  if (action === 'save' && mappingError.value && advanced.value) {
    // 关闭刷新后后端仍会校验映射，确保用户能直接定位和修正错误。
    advanced.value.open = true
    await nextTick()
    mappings.value?.focus()
  }
}
onBeforeUnmount(() => { lifecycle.abort(); draft.value.apiKey = '' })
</script>

<template>
  <ProxyConfigDialog editor-class="secondary-editor" :title="item ? '配置副 Emby · ' + item.name : '添加副 Emby'"
    description="独立 302 端口与加密 API 密钥，可跨服关联主成员共享 115。"
    close-label="关闭副 Emby 设置" discard-message="有未保存的副 Emby 设置，是否放弃修改？"
    :dirty="dirty" :busy="busy" :error="error" :save-disabled="conflict || !draft.name"
    :success="verified ? '连接成功，' + verified.serverName + '（服务 ID ' + verified.serverId + '）' : ''"
    :save-label="operation === 'save' ? '正在保存…' : '保存副 Emby'" @close="emit('close')" @save="submit('save')">
    <div class="proxy-field-grid">
      <label class="proxy-field proxy-field-label">名称（别名）
        <input v-model.trim="draft.name" required class="proxy-input" placeholder="例如 家庭影院" />
      </label>
      <label class="proxy-field proxy-field-label">反代监听端口
        <input v-model.number="draft.proxyPort" required class="proxy-input" type="number" min="1024" max="65535" step="1" :aria-invalid="conflict" aria-describedby="secondary-port-help" />
      </label>
      <p id="secondary-port-help" class="col-span-full" :class="conflict ? 'proxy-error' : 'proxy-help'" :role="conflict ? 'alert' : undefined">
        {{ conflict ? '该端口已由主 302 或其他副 Emby 使用。' : '端口范围 1024 至 65535，不能与主服务、主 302 或其他副 Emby 端口冲突。' }}
      </p>
    </div>
    <label class="proxy-field proxy-field-label">Emby 原服务器地址
      <input v-model.trim="draft.url" required class="proxy-input" type="url" placeholder="http://192.168.0.4:8096" />
    </label>
    <label class="proxy-field proxy-field-label">API Key
      <input v-model.trim="draft.apiKey" class="proxy-input" type="password" autocomplete="off" :required="keyRequired" :placeholder="keyRequired ? '输入副 Emby API Key' : '留空保留已保存的密钥'" />
    </label>
    <div class="proxy-switch-list">
      <SettingSwitch v-model="draft.proxyEnabled" trailing label="启用独立 302" description="遵循该副服的用户权限，始终禁止转码和重新封装。" />
      <SettingSwitch v-model="draft.allowDownload" trailing label="允许下载原文件" description="仍需此副 Emby 的用户下载权限。" />
    </div>
    <div class="proxy-field">
      <span class="proxy-field-label">未关联用户默认来源</span>
      <SelectMenu v-model="draft.defaultSource" label="未关联用户默认来源" class="w-full" :options="sources" />
      <p v-if="draft.defaultSource === 'assigned'" class="proxy-help">共享池不可用时不会回退到主网盘。</p>
    </div>
    <details ref="advanced" class="proxy-details">
      <summary class="proxy-summary">高级设置与整理刷新<IconChevronDown class="proxy-chevron" :size="17" aria-hidden="true" /></summary>
      <div class="proxy-details-body">
        <label class="proxy-field proxy-field-label">直链缓存时间（分钟）
          <input v-model.number="draft.directLinkCacheMinutes" required class="proxy-input" type="number" min="0" max="30" step="1" />
        </label>
        <p class="proxy-help">默认 9 分钟，0 为关闭，最长 30 分钟。</p>
        <SettingSwitch v-model="draft.debug" trailing label="启用调试日志" />
        <SettingSwitch v-model="draft.refreshAfterOrganize" trailing label="媒体整理完成后通知刷新此副 Emby" />
        <div class="proxy-field">
          <label class="proxy-field proxy-field-label">路径替换
            <textarea ref="mappings" v-model="draft.refreshPathMappings" class="proxy-input resize-y" rows="3" placeholder="/media/movies => /movies"
              :aria-invalid="mappingError" @input="mappingError && (error = '')" />
          </label>
          <p v-if="retainedMappings" class="proxy-pending">整理刷新已关闭。保存时仍会校验这些路径，不再使用时可清空。</p>
          <p class="proxy-help">每行一条“Cinema115 中的路径 =&gt; Emby 中的路径”。左边填整理目标目录，右边填 Emby 中同一目录的路径。两端一致可留空。</p>
        </div>
      </div>
    </details>
    <template #leading>
      <button type="button" class="proxy-refresh-button" :disabled="busy" @click="submit('test')">{{ operation === 'test' ? '正在测试…' : '测试连接' }}</button>
    </template>
  </ProxyConfigDialog>
</template>
